package rigs

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"uuid"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

// Skin pairs a mesh's baked vertex weights with its mod rig. The vertex
// palette order need not be the order of either the rig or the model nodes.
type Skin struct {
	mesh     string
	rig      *skeleton
	order    []int // binding palette index -> rig palette index
	inverse  []Matrix
	data     gfx.MeshData
	fallback map[uint32][4]float32
}

// Bind converts the decoded mesh and validates the model binding for this
// appearance. Callers resolve both assets by GUID and check their identities
// when decoding. The decoded objects do not retain their own file GUIDs.
func (l *Library) Bind(appearanceID string, model *assets.Model, mesh *assets.Mesh) (*Skin, error) {
	look, ok := l.looks[appearanceID]
	if !ok {
		return nil, fmt.Errorf("rigs: unknown appearance %q", appearanceID)
	}
	if model == nil || mesh == nil {
		return nil, errors.New("rigs: missing skin model or mesh")
	}
	lim := assets.DefaultLimits()
	if len(model.Nodes) > lim.MaxNodes || len(model.Bindings) > len(model.Nodes) {
		return nil, errors.New("rigs: excessive model nodes or bindings")
	}
	// Validate also enforces node order, joint indices, finite inverse
	// matrices, normalized vertex weights and valid influences in all lanes.
	if err := model.Validate(); err != nil {
		return nil, fmt.Errorf("rigs: invalid skin model: %w", err)
	}
	if err := mesh.Validate(lim); err != nil {
		return nil, fmt.Errorf("rigs: invalid skin mesh: %w", err)
	}
	var binding *assets.Binding
	for i := range model.Bindings {
		b := &model.Bindings[i]
		if model.Nodes[b.Node].Mesh.String() != look.mesh {
			continue
		}
		if binding != nil {
			return nil, fmt.Errorf("rigs: ambiguous bindings for mesh %s", look.mesh)
		}
		binding = b
	}
	if binding == nil {
		return nil, fmt.Errorf("rigs: no skin binding for mesh %s", look.mesh)
	}
	root := model.Nodes[binding.Node]
	if root.Parent != -1 || !matchesBind(root, transform{q: quat{0, 0, 0, 1}, s: 1}) {
		return nil, errors.New("rigs: bound mesh needs an identity root node")
	}
	if len(binding.Vertices) != int(mesh.VertexCount) || mesh.IndexCount() == 0 {
		return nil, errors.New("rigs: skin vertex count differs from mesh or mesh has no triangles")
	}
	for i, sub := range mesh.Submeshes {
		if sub.IndexCount == 0 {
			return nil, fmt.Errorf("rigs: empty submesh %d", i)
		}
	}
	r := look.rig
	n := len(binding.Joints)
	if n != len(r.ids) || n > gfx.MaxPaletteJoints {
		return nil, fmt.Errorf("rigs: mesh has %d joints, rig has %d, renderer supports %d", n, len(r.ids), gfx.MaxPaletteJoints)
	}
	s := &Skin{mesh: look.mesh, rig: r, order: make([]int, n), inverse: make([]Matrix, n)}
	nodes := make([]int, n)
	for i := range nodes {
		nodes[i] = -1
	}
	for j, node := range binding.Joints {
		name := model.Nodes[node].Name
		i, exists := r.index[name]
		if !exists || nodes[i] >= 0 {
			return nil, fmt.Errorf("rigs: unknown or duplicate bound joint %q", name)
		}
		nodes[i], s.order[j] = int(node), i
	}
	for j, i := range s.order {
		b := r.bones[i]
		node := model.Nodes[nodes[i]]
		parent := -1
		if b.parent >= 0 {
			parent = nodes[b.parent]
		}
		if int(node.Parent) != parent || !matchesBind(node, b.bind) {
			return nil, fmt.Errorf("rigs: %s parent or rest transform differs from rig", node.Name)
		}
		s.inverse[i] = b.inverse.matrix()
		for k, v := range binding.InverseBind[j] {
			if !closeSkin(v, float64(s.inverse[i][k])) {
				return nil, fmt.Errorf("rigs: %s inverse bind differs from rig", node.Name)
			}
		}
	}
	data, err := mesh.MeshData()
	if err != nil {
		return nil, err
	}
	// Baked meshlet bounds describe rigid geometry. Pose deformation can
	// move vertices outside those bounds at any level of detail.
	data.Meshlets = nil
	for i := range data.LODs {
		data.LODs[i].Meshlets = nil
	}
	for _, v := range data.Vertices {
		if !finiteSkin(v) {
			return nil, errors.New("rigs: non-finite vertex data")
		}
	}
	data.Skin = make([]gfx.Influence, len(binding.Vertices))
	for i, v := range binding.Vertices {
		data.Skin[i] = gfx.Influence{Joints: v.Joints, Weights: v.Weights}
	}
	s.data = data
	return s, nil
}

func finiteSkin(v float32) bool { return v >= -math.MaxFloat32 && v <= math.MaxFloat32 }

func closeSkin(v float32, want float64) bool {
	return math.Abs(float64(v)-want) <= 1e-5*max(1, math.Abs(want))
}

func matchesBind(node assets.ModelNode, bind transform) bool {
	for i := range 3 {
		if !closeSkin(node.Translation[i], bind.p[i]) || !closeSkin(node.Scale[i], bind.s) {
			return false
		}
	}
	// q and -q represent the same orientation.
	same, opposite := true, true
	for i, v := range node.Rotation {
		same = same && closeSkin(v, bind.q[i])
		opposite = opposite && closeSkin(v, -bind.q[i])
	}
	return same || opposite
}

// MeshData returns the upload data for Renderer.CreateMesh. Treat it as
// read-only and keep the uploaded mesh handle for subsequent calls to Apply.
func (s *Skin) MeshData() *gfx.MeshData { return &s.data }

// Apply substitutes the uploaded skinned mesh for every extracted submesh of
// entity, sharing one palette. An absent entity is a no-op. No packet slices
// or instances are touched until the entire operation has been validated.
func (s *Skin) Apply(packet *gfx.FramePacket, entity uuid.UUID, mesh gfx.MeshID, pose Pose) (int, error) {
	if s == nil || s.rig == nil || packet == nil || entity == (uuid.UUID{}) || mesh == 0 {
		return 0, errors.New("rigs: missing skin, packet, entity or uploaded mesh")
	}
	count := 0
	for i := range packet.Instances {
		in := &packet.Instances[i]
		if in.Entity != entity {
			continue
		}
		if uint64(in.Submesh) >= uint64(max(1, len(s.data.Submeshes))) {
			return 0, fmt.Errorf("rigs: unknown submesh %d for entity %s", in.Submesh, entity)
		}
		count++
	}
	if count == 0 {
		return 0, nil
	}
	n := len(s.order)
	if len(packet.Joints) > gfx.MaxFrameJoints-n || len(packet.Palettes) >= gfx.MaxFrameJoints {
		return 0, errors.New("rigs: frame joint budget exceeded")
	}
	if pose.Mesh != s.mesh || !slices.Equal(pose.Joints, s.rig.ids) || len(pose.Skin) != n || len(pose.Model) != n {
		return 0, errors.New("rigs: incompatible mesh or joint palette")
	}
	for i := range pose.Skin {
		if !validPalette(pose.Model[i], s.inverse[i], pose.Skin[i]) {
			return 0, fmt.Errorf("rigs: invalid skin transform for %s", pose.Joints[i])
		}
	}
	palette, dst := packet.AddPalette(n)
	for j, i := range s.order {
		copy(dst[j][:], pose.Skin[i][:])
	}
	for i := range packet.Instances {
		in := &packet.Instances[i]
		if in.Entity == entity {
			in.Mesh, in.Palette = mesh, palette
		}
	}
	return count, nil
}

// Check affine matrices and skin = model × inverse bind. Account for
// float32 rounding of the input matrices, including cancellation of large
// bind translations near the rest pose.
func validPalette(model, inverse, skin Matrix) bool {
	for _, m := range []Matrix{model, skin} {
		if m[3] != 0 || m[7] != 0 || m[11] != 0 || m[15] != 1 {
			return false
		}
		for _, v := range m {
			if !finiteSkin(v) {
				return false
			}
		}
		for i := 0; i < 12; i += 4 {
			if m[i] == 0 && m[i+1] == 0 && m[i+2] == 0 {
				return false
			}
		}
	}
	for col := range 4 {
		for row := range 3 {
			var sum, magnitude float64
			for k := range 4 {
				v := float64(model[4*k+row]) * float64(inverse[4*col+k])
				sum += v
				magnitude += math.Abs(v)
			}
			if math.Abs(sum-float64(skin[4*col+row])) > 1e-5*max(1, magnitude) {
				return false
			}
		}
	}
	return true
}

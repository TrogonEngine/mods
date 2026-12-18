package rigs_test

import (
	"encoding/binary"
	"math"
	"reflect"
	"slices"
	"testing"
	"uuid"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/mods/rigs"
)

// A triangle extracted as two material ranges. Binding order is hand, root,
// shoulder while the mod palette is root, shoulder, hand.
func weightedMesh(t *testing.T, lib *rigs.Library) (*assets.Model, *assets.Mesh) {
	t.Helper()
	joints, _ := lib.Skeleton("scout:bones")
	p, err := lib.Sample("scout:trail", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	root := assets.ModelNode{Parent: -1, Scale: [3]float32{1, 1, 1}, Rotation: [4]float32{0, 0, 0, 1}, Mesh: assets.MustParseGUID(p.Mesh)}
	binding := assets.Binding{
		Node: 0, Joints: []uint32{3, 1, 2},
		InverseBind: [][16]float32{joints[2].InverseBind, joints[0].InverseBind, joints[1].InverseBind},
		Vertices: []assets.Influence{
			{Joints: [4]uint16{0, 1}, Weights: [4]float32{.75, .25}},
			{Joints: [4]uint16{1}, Weights: [4]float32{1}},
			{Joints: [4]uint16{2}, Weights: [4]float32{1}},
		},
	}
	model := &assets.Model{Nodes: []assets.ModelNode{root}, Bindings: []assets.Binding{binding}}
	for _, j := range joints {
		parent := int32(-1)
		if j.Parent >= 0 {
			parent = int32(j.Parent + 1)
		}
		model.Nodes = append(model.Nodes, assets.ModelNode{Name: j.ID, Parent: parent, Translation: j.Position, Rotation: j.Rotation, Scale: [3]float32{j.Scale, j.Scale, j.Scale}})
	}
	mesh := &assets.Mesh{Layout: assets.AttrPosition | assets.AttrNormal, VertexCount: 3, IndexFormat: assets.Index16,
		Indices: []byte{0, 0, 1, 0, 2, 0, 0, 0, 2, 0, 1, 0}, Materials: []assets.GUID{{}, {}},
		Submeshes: []assets.Submesh{{IndexCount: 3}, {FirstIndex: 3, IndexCount: 3, Material: 1}},
	}
	for _, f := range []float32{2, 2, 0, 0, 0, 1, 2, 1, 0, 0, 0, 1, 1, 2, 0, 0, 0, 1} {
		mesh.Vertices = binary.LittleEndian.AppendUint32(mesh.Vertices, math.Float32bits(f))
	}
	return model, mesh
}

func TestSkinDeformsWeightedVertex(t *testing.T) {
	lib := library(t, "")
	model, mesh := weightedMesh(t, lib)
	model.Nodes[2].Rotation[3] = -1 // equivalent unit quaternion
	s, err := lib.Bind("scout:trail", model, mesh)
	if err != nil {
		t.Fatal(err)
	}
	pose, err := lib.Sample("scout:trail", "scout:wave", 1)
	if err != nil {
		t.Fatal(err)
	}
	entity := uuid.MustParse("0193a000-0000-7000-8000-000000000003")
	packet := gfx.FramePacket{Instances: []gfx.Instance{
		{Entity: entity, Mesh: 3, Submesh: 1, Material: 8},
		{Mesh: 5, Palette: 1},
		{Entity: entity, Mesh: 3, Submesh: 0, Material: 9},
	}}
	packet.AddPalette(2)
	before := slices.Clone(packet.Instances)
	if n, err := s.Apply(&packet, entity, 7, pose); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	for _, i := range []int{0, 2} {
		before[i].Palette, before[i].Mesh = 2, 7
	}
	if !slices.Equal(packet.Instances, before) || len(packet.Palettes) != 2 || packet.Palettes[1] != (gfx.Palette{First: 2, Count: 3}) {
		t.Fatal(packet.Instances, packet.Palettes)
	}
	// Evaluate one vertex exactly as the shader does. The original (2,2,0)
	// follows the rotated hand to (1,3,0) at 75% and the unmoved root at 25%.
	data := s.MeshData()
	if len(data.Skin) != 3 || len(data.Submeshes) != 2 {
		t.Fatal(data)
	}
	v := data.Skin[0]
	var x, y float32
	for lane, w := range v.Weights {
		m := packet.Joints[packet.Palettes[1].First+uint32(v.Joints[lane])]
		x += w * (m[0]*data.Vertices[0] + m[4]*data.Vertices[1] + m[12])
		y += w * (m[1]*data.Vertices[0] + m[5]*data.Vertices[1] + m[13])
	}
	if !near(x, 1.25) || !near(y, 2.75) {
		t.Fatal("bad remapping", x, y)
	}
	model.Bindings[0].Vertices[0].Weights[0] = 0
	pose.Skin[2][12] = 42
	if data.Skin[0].Weights[0] != .75 || packet.Joints[2][12] == 42 {
		t.Fatal("upload aliases input buffers")
	}
}

func TestSkinRejectsInvalidBindings(t *testing.T) {
	l := library(t, "")
	for _, tc := range []struct {
		name string
		edit func(*assets.Model, *assets.Mesh)
	}{
		{"missing", func(m *assets.Model, _ *assets.Mesh) { m.Bindings = nil }},
		{"ambiguous", func(m *assets.Model, _ *assets.Mesh) {
			b := m.Bindings[0]
			b.Node = uint32(len(m.Nodes))
			m.Nodes = append(m.Nodes, m.Nodes[0])
			m.Bindings = append(m.Bindings, b)
		}},
		{"wrong mesh", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[0].Mesh[15] = 99 }},
		{"mesh transform", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[0].Translation[0] = 1 }},
		{"parent order", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[1].Parent = 2 }},
		{"missing parent", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[2].Parent = -1 }},
		{"duplicate joint", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[3].Name = m.Nodes[1].Name }},
		{"unknown joint", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[3].Name = "wrong" }},
		{"rest translation", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[2].Translation[0] = .5 }},
		{"nonfinite scale", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[2].Scale[1] = float32(math.NaN()) }},
		{"bad rotation", func(m *assets.Model, _ *assets.Mesh) { m.Nodes[2].Rotation[2] = .1 }},
		{"inverse bind", func(m *assets.Model, _ *assets.Mesh) { m.Bindings[0].InverseBind[1][12] += 1 }},
		{"short skin", func(m *assets.Model, _ *assets.Mesh) { m.Bindings[0].Vertices = m.Bindings[0].Vertices[:2] }},
		{"invalid index", func(m *assets.Model, _ *assets.Mesh) { m.Bindings[0].Vertices[0].Joints[1] = 3 }},
		{"invalid weights", func(m *assets.Model, _ *assets.Mesh) { m.Bindings[0].Vertices[0].Weights[0] = .99 }},
		{"bad vertex", func(_ *assets.Model, m *assets.Mesh) {
			binary.LittleEndian.PutUint32(m.Vertices, math.Float32bits(float32(math.Inf(1))))
		}},
		{"invalid triangle", func(_ *assets.Model, m *assets.Mesh) { m.Indices[0] = 9 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mesh := weightedMesh(t, l)
			tc.edit(m, mesh)
			if _, err := l.Bind("scout:trail", m, mesh); err == nil {
				t.Fatal("accepted invalid binding")
			}
		})
	}
}

func TestSkinApplyAtomic(t *testing.T) {
	l := library(t, "")
	m, mesh := weightedMesh(t, l)
	s, err := l.Bind("scout:trail", m, mesh)
	if err != nil {
		t.Fatal(err)
	}
	entity := uuid.MustParse("0193a000-0000-7000-8000-000000000004")
	for _, tc := range []struct {
		name string
		edit func(*gfx.FramePacket, *rigs.Pose)
	}{
		{"mesh", func(_ *gfx.FramePacket, p *rigs.Pose) { p.Mesh = "other" }},
		{"joint", func(_ *gfx.FramePacket, p *rigs.Pose) { p.Joints[0] = "other" }},
		{"short", func(_ *gfx.FramePacket, p *rigs.Pose) { p.Skin = p.Skin[:1] }},
		{"bad matrix", func(_ *gfx.FramePacket, p *rigs.Pose) { p.Skin[0][3] = .1 }},
		{"wrong translation", func(_ *gfx.FramePacket, p *rigs.Pose) { p.Skin[1][12] = 15 }},
		{"nonfinite", func(_ *gfx.FramePacket, p *rigs.Pose) { p.Model[2][5] = float32(math.NaN()) }},
		{"invalid submesh", func(p *gfx.FramePacket, _ *rigs.Pose) { p.Instances[1].Submesh = 2 }},
		{"full frame", func(p *gfx.FramePacket, _ *rigs.Pose) {
			for left := gfx.MaxFrameJoints - 2 - len(p.Joints); left > 0; left -= gfx.MaxPaletteJoints {
				p.AddPalette(min(left, gfx.MaxPaletteJoints))
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pose, err := l.Sample("scout:trail", "", 0)
			if err != nil {
				t.Fatal(err)
			}
			packet := gfx.FramePacket{Instances: []gfx.Instance{{Entity: entity, Mesh: 1}, {Entity: entity, Mesh: 1, Submesh: 1}}}
			packet.AddPalette(1)
			tc.edit(&packet, &pose)
			before := packet
			before.Instances = slices.Clone(packet.Instances)
			before.Palettes = slices.Clone(packet.Palettes)
			before.Joints = slices.Clone(packet.Joints)
			if n, err := s.Apply(&packet, entity, 9, pose); n != 0 || err == nil || !reflect.DeepEqual(packet, before) {
				t.Fatal("not atomic", n, err)
			}
		})
	}
	var packet gfx.FramePacket
	if n, err := s.Apply(&packet, entity, 7, rigs.Pose{}); err != nil || n != 0 || len(packet.Joints) > 0 {
		t.Fatal("no geometry", n, err)
	}
}

func TestSkinMeshletsAndFloatPrecision(t *testing.T) {
	lib := library(t, `
		{"kind":"joint","id":"scout:root","fields":{"x":173.75,"y":-5.125,"pitch":21.47,"roll":7.5,"scale":1.3}},
		{"kind":"joint","id":"scout:shoulder","fields":{"yaw":38.25,"scale":0.81}},
		{"kind":"joint","id":"scout:hand","fields":{"z":0.27,"roll":10}},
		{"kind":"bone_key","id":"scout:up","fields":{"pitch":13,"scale":1.5,"y":0.34}}
	`)
	model, mesh := weightedMesh(t, lib)
	// One ULP of rounding with a nontrivial scale and rotated bind chain.
	inv := &model.Bindings[0].InverseBind[0]
	inv[12] = math.Nextafter32(inv[12], 0)
	mesh.Submeshes = nil
	mesh.Meshlets = []gfx.Meshlet{{IndexCount: 6}}
	mesh.LODs = []assets.MeshLOD{{Indices: mesh.Indices[:6], Error: 1, Meshlets: []gfx.Meshlet{{IndexCount: 3}}}}
	s, err := lib.Bind("scout:trail", model, mesh)
	if err != nil {
		t.Fatal(err)
	}
	data := s.MeshData()
	if len(data.Meshlets) != 0 || len(data.LODs) != 1 || len(data.LODs[0].Meshlets) != 0 || len(data.LODs[0].Indices) != 3 || len(mesh.Meshlets) != 1 || len(mesh.LODs[0].Meshlets) != 1 {
		t.Fatal("rigid meshlets survived, or source mesh changed")
	}
	entity := uuid.MustParse("0193a000-0000-7000-8000-000000000005")
	var packet gfx.FramePacket
	for tick := range 240 {
		packet.Reset()
		packet.Instances = append(packet.Instances, gfx.Instance{Entity: entity})
		pose, err := lib.Sample("scout:trail", "scout:wave", float64(tick)/120)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Apply(&packet, entity, 1, pose); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
	}
}

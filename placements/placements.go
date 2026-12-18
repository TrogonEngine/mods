// Package placements turns mod records into stable, streamable world cells.
// The host chooses when to load each cell and how to render its objects.
package placements

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"uuid"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/mods/records"
)

// Schema returns the definitions to merge into a game's content contract.
// A cell has an origin. Instances are placed relative to it. Models can be
// shared by any number of instances, including those in other mods.
func Schema() records.Schema {
	coord := records.Field{Type: records.Number, Min: -1e6, Max: 1e6}
	tint := records.Field{Type: records.Number, Max: 1, Optional: true}
	scale := records.Field{Type: records.Number, Min: 0.001, Max: 1e4, Optional: true}
	hidden := records.Field{Type: records.Flag, Optional: true}
	return records.Schema{
		"cell":  {"x": coord, "y": coord, "z": coord, "disabled": hidden},
		"model": {"mesh": {Type: records.Asset}, "red": tint, "green": tint, "blue": tint},
		"placement": {
			"cell":  {Type: records.Ref, Target: "cell"},
			"model": {Type: records.Ref, Target: "model"},
			"x":     coord, "y": coord, "z": coord, "width": scale, "height": scale, "depth": scale,
			"yaw": {Type: records.Number, Min: -360, Max: 360, Optional: true}, "disabled": hidden,
		},
	}
}

// EntityID gives a record a deterministic UUID independent of load order.
func EntityID(id string) uuid.UUID {
	digest := sha256.Sum256([]byte("trogon/mods/record/" + id))
	u := uuid.UUID(digest[:16])
	u[6] = u[6]&15 | 128
	u[8] = u[8]&63 | 128
	return u
}

type Instance struct {
	ID, Model string
	Mesh      assets.GUID
	Color     [4]float32
	Transform world.Transform
}

type Cell struct {
	ID        string
	Instances []Instance
}

func number(e records.Entry, field string, fallback float64) float32 {
	if n, ok := e.Fields[field].(float64); ok {
		return float32(n)
	}
	return float32(fallback)
}

// NewInstance resolves the same mesh and tint for a dynamic entity as for
// a static placement. The host supplies the ID and adjusts the transform.
func NewInstance(c *records.Catalog, id, modelID string) (Instance, error) {
	model, ok := c.Get(modelID)
	if !ok || model.Kind != "model" {
		return Instance{}, fmt.Errorf("%s: missing model %q", id, modelID)
	}
	raw, _ := model.Fields["mesh"].(string)
	mesh, err := assets.ParseGUID(raw)
	if err != nil || mesh.IsZero() {
		return Instance{}, fmt.Errorf("%s: invalid mesh for %q", id, modelID)
	}
	return Instance{
		ID: id, Model: modelID, Mesh: mesh, Transform: world.IdentityTransform(),
		Color: [4]float32{number(model, "red", 1), number(model, "green", 1), number(model, "blue", 1), 1},
	}, nil
}

// Compile produces a detached, deterministically ordered snapshot. The host
// can add fields to any of the three kinds and read them from the catalog.
func Compile(c *records.Catalog) ([]Cell, error) {
	if c == nil {
		return nil, errors.New("no placement schema")
	}
	schema := c.Schema()
	for kind, required := range Schema() {
		for key, field := range required {
			if schema[kind][key] != field {
				return nil, fmt.Errorf("invalid placement schema %s.%s", kind, key)
			}
		}
	}
	cells := map[string]*Cell{}
	origins := map[string]records.Entry{}
	for _, e := range c.List("cell") {
		if e.Fields["disabled"] == true {
			continue
		}
		cells[e.ID] = &Cell{ID: e.ID}
		origins[e.ID] = e
	}
	for _, e := range c.List("placement") {
		cellID, ok := e.Fields["cell"].(string)
		if !ok {
			return nil, fmt.Errorf("%s: missing cell reference", e.ID)
		}
		cell := cells[cellID]
		if cell == nil || e.Fields["disabled"] == true {
			continue
		}
		modelID, _ := e.Fields["model"].(string)
		item, err := NewInstance(c, e.ID, modelID)
		if err != nil {
			return nil, err
		}
		origin := origins[cell.ID]
		for axis, k := range []string{"x", "y", "z"} {
			item.Transform.Position[axis] = number(origin, k, 0) + number(e, k, 0)
		}
		item.Transform.Scale = [3]float32{number(e, "width", 1), number(e, "height", 1), number(e, "depth", 1)}
		sin, cos := math.Sincos(float64(number(e, "yaw", 0)) * math.Pi / 360)
		item.Transform.Rotation.V[1] = float32(sin)
		item.Transform.Rotation.W = float32(cos)
		cell.Instances = append(cell.Instances, item)
	}
	out := make([]Cell, 0, len(cells))
	for _, id := range slices.Sorted(maps.Keys(cells)) {
		out = append(out, *cells[id])
	}
	return out, nil
}

type Object struct {
	Instance
	Entity world.Entity
}

// Spawn creates transforms in a structural edit phase. On failure it removes
// only the entities created by this call, preserving the previous world.
func (c Cell) Spawn(store world.Store) ([]Object, error) {
	spawned := make([]Object, 0, len(c.Instances))
	rollback := func(cause error) ([]Object, error) {
		for i := len(spawned) - 1; i >= 0; i-- {
			cause = errors.Join(cause, store.Destroy(spawned[i].Entity))
		}
		return nil, cause
	}
	for _, item := range c.Instances {
		entity, err := store.Spawn(EntityID(item.ID))
		if err != nil {
			return rollback(err)
		}
		spawned = append(spawned, Object{Instance: item, Entity: entity})
		t, err := store.Add(entity, world.TransformComponentID)
		if err != nil {
			return rollback(err)
		}
		*t.(*world.Transform) = item.Transform
	}
	return spawned, nil
}

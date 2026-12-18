package actors

import (
	"errors"
	"fmt"
	"math"

	"github.com/trogonengine/mods/records"
	nav "github.com/trogonengine/navigation"
)

const (
	MaxBarriers     = 4096
	MaxGridCells    = 4 << 20 // across all floors
	MaxBarrierCells = 8 << 20 // overlapping rectangles count separately
)

// ObstacleSchema lets mods block inclusive rectangles on host-defined floors.
// Supply world coordinates for both corners, at cell centres.
func ObstacleSchema() records.Schema {
	coord := records.Field{Type: records.Number, Min: -1e6, Max: 1e6}
	return records.Schema{
		"barrier": {
			"x": coord, "z": coord, "end_x": coord, "end_z": coord, "y": coord,
			"disabled": {Type: records.Flag, Optional: true},
		},
	}
}

// BakeWorld builds immutable walkable grids, in the supplied elevation order.
// Origin is the world centre of cell (0,0). Rectangles include both endpoints
// and should already account for clearance. Call World.Validate on the result
// to check patrols and doors against the same baked geometry.
func BakeWorld(c *records.Catalog, width, height int, origin nav.Point, elevations []float64) (World, error) {
	if c == nil {
		return World{}, errors.New("actors: missing barrier catalog")
	}
	if width < 1 || width > 4096 || height < 1 || height > 4096 || len(elevations) < 1 || len(elevations) > MaxPlanes ||
		width*height*len(elevations) > MaxGridCells {
		return World{}, errors.New("actors: invalid grid dimensions or world exceeds cell budget")
	}
	if !(math.Abs(origin.X) <= 1e6 && math.Abs(origin.Z) <= 1e6) {
		return World{}, errors.New("actors: invalid grid origin")
	}
	kind := c.Schema()["barrier"]
	required := ObstacleSchema()["barrier"]
	for _, key := range []string{"x", "z", "end_x", "end_z", "y", "disabled"} {
		if kind[key] != required[key] {
			return World{}, fmt.Errorf("actors: missing or incompatible barrier.%s", key)
		}
	}
	floors := make(map[float64]int, len(elevations))
	for i, y := range elevations {
		if _, ok := floors[y]; ok || !(math.Abs(y) <= 1e6) {
			return World{}, fmt.Errorf("actors: invalid or duplicate elevation %g", y)
		}
		floors[y] = i
	}
	barriers := c.List("barrier")
	if len(barriers) > MaxBarriers {
		return World{}, fmt.Errorf("actors: more than %d barriers", MaxBarriers)
	}
	blocked := make([][]nav.Rect, len(elevations))
	budget := MaxBarrierCells
	for _, e := range barriers {
		y := e.Fields["y"].(float64)
		i, ok := floors[y]
		if !ok {
			return World{}, fmt.Errorf("actors: %s has no floor at y=%g", e.ID, y)
		}
		corner := func(xKey, zKey string) (nav.Cell, bool) {
			x, z := e.Fields[xKey].(float64), e.Fields[zKey].(float64)
			col, row := math.Round(x-origin.X), math.Round(z-origin.Z)
			if col < 0 || col >= float64(width) || row < 0 || row >= float64(height) ||
				x != origin.X+col || z != origin.Z+row {
				return nav.Cell{}, false
			}
			return nav.Cell{X: int(col), Z: int(row)}, true
		}
		start, okStart := corner("x", "z")
		end, okEnd := corner("end_x", "end_z")
		if !okStart || !okEnd {
			return World{}, fmt.Errorf("actors: %s needs corners at cell centres inside the grid", e.ID)
		}
		if start.X > end.X || start.Z > end.Z {
			return World{}, fmt.Errorf("actors: %s has inverted barrier bounds", e.ID)
		}
		if e.Fields["disabled"] == true {
			continue
		}
		budget -= (end.X - start.X + 1) * (end.Z - start.Z + 1)
		if budget < 0 {
			return World{}, fmt.Errorf("actors: %s exceeds barrier cell budget", e.ID)
		}
		blocked[i] = append(blocked[i], nav.Rect{Min: start, Max: end})
	}
	world := World{Planes: make([]Plane, len(elevations))}
	for i, y := range elevations {
		grid, err := nav.Bake(width, height, 0, blocked[i])
		if err != nil {
			return World{}, fmt.Errorf("actors: bake y=%g: %w", y, err)
		}
		world.Planes[i] = Plane{Grid: grid, Origin: origin, Y: y}
	}
	return world, nil
}

// Clear checks a continuous walk or sight line in world coordinates. Both
// endpoints must be on the same known floor. Doors require explicit traversal.
func (w World) Clear(fromX, fromY, fromZ, toX, toY, toZ float64) bool {
	if fromY != toY {
		return false
	}
	for i := range w.Planes {
		p := &w.Planes[i]
		if p.Y == fromY {
			from, to := p.local(fromX, fromZ), p.local(toX, toZ)
			return p.walkable(from) && p.walkable(to) && p.Grid.ClearLine(from, to)
		}
	}
	return false
}

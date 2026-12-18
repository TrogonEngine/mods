package actors

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/placements"
	"github.com/trogonengine/mods/records"
	nav "github.com/trogonengine/navigation"
)

const (
	MaxPlanes   = 16
	MaxDoors    = 64
	MaxSegments = 8192
	searchLimit = 128 * 1024
)

// Schema adds optional door records. Merge Fields separately into the game's
// npc kind. Door endpoints are existing locations on different elevations.
func Schema() records.Schema {
	return records.Schema{
		"door": {
			"from":     {Type: records.Ref, Target: "location"},
			"to":       {Type: records.Ref, Target: "location"},
			"cost":     {Type: records.Number, Min: .001, Max: 1e6, Optional: true},
			"one_way":  {Type: records.Flag, Optional: true},
			"disabled": {Type: records.Flag, Optional: true},
		},
	}
}

// World binds authored patrols to host-owned immutable grids. Each floor
// has a distinct Y. Origins can differ, including by fractional cells.
type World struct {
	Planes []Plane
}

// Validate is suitable for manager.Options.ValidateContent.
func (w World) Validate(c *records.Catalog) error {
	_, err := w.compile(c)
	return err
}

// New starts all moving NPCs at home at midnight. Static NPCs remain host-owned.
func (w World) New(m *manager.Manager) (*Simulation, error) {
	if m == nil {
		return nil, errors.New("actors: missing manager")
	}
	s, err := w.compile(m.Records())
	if err != nil {
		return nil, err
	}
	s.manager = m
	return s, nil
}

type landing struct {
	floor int
	point nav.Point // local to floor
}

type segment struct {
	floor int
	path  nav.Trail
}

type door struct{ from, to landing }

type planner struct {
	planes           []Plane
	surfaces         []nav.LevelID
	stops            map[string]landing
	doors            []door
	links            []nav.Access
	budget, segments int
}

func (w World) compile(c *records.Catalog) (*Simulation, error) {
	if c == nil || len(w.Planes) == 0 || len(w.Planes) > MaxPlanes {
		return nil, fmt.Errorf("actors: expected a catalog and 1 to %d planes", MaxPlanes)
	}
	schema := c.Schema()
	expected := records.Schema{"npc": Fields()}
	if _, ok := schema["door"]; ok {
		maps.Copy(expected, Schema())
	}
	for _, kind := range slices.Sorted(maps.Keys(expected)) {
		for _, k := range slices.Sorted(maps.Keys(expected[kind])) {
			if schema[kind][k] != expected[kind][k] {
				return nil, fmt.Errorf("actors: missing or incompatible %s.%s", kind, k)
			}
		}
	}
	p := planner{planes: slices.Clone(w.Planes), stops: make(map[string]landing), budget: searchLimit}
	slices.SortFunc(p.planes, func(a, b Plane) int { return cmp.Compare(a.Y, b.Y) })
	floors := map[float64]int{}
	for i, floor := range p.planes {
		if !(math.Abs(floor.Origin.X) <= 1e6 && math.Abs(floor.Origin.Z) <= 1e6 && math.Abs(floor.Y) <= 1e6) {
			return nil, errors.New("actors: invalid plane origin")
		}
		if _, exists := floors[floor.Y]; exists {
			return nil, fmt.Errorf("actors: duplicate plane at y=%g", floor.Y)
		}
		floors[floor.Y] = i
		p.surfaces = append(p.surfaces, nav.LevelID{Region: "patrol", Level: strconv.Itoa(i)})
	}
	for _, e := range c.List("location") {
		x, okX := e.Fields["x"].(float64)
		y, okY := e.Fields["y"].(float64)
		z, okZ := e.Fields["z"].(float64)
		if !okX || !okY || !okZ {
			return nil, fmt.Errorf("actors: %s needs x, y and z", e.ID)
		}
		// Locations that are not door endpoints or patrol stops need not
		// have a corresponding navigation floor.
		if i, ok := floors[y]; ok {
			p.stops[e.ID] = landing{i, p.planes[i].local(x, z)}
		}
	}
	if err := p.addDoors(c.List("door")); err != nil {
		return nil, err
	}
	crowd, err := nav.NewCrowd(nav.CrowdConfig{})
	if err != nil {
		return nil, err
	}
	s := &Simulation{planes: p.planes, crowd: crowd, index: make(map[string]int)}
	remaining := MaxLegs
	for _, e := range c.List("npc") {
		shift, err := readShift(e)
		if err != nil {
			return nil, err
		}
		route, _ := e.Fields["patrol"].([]string)
		if len(route) == 0 {
			continue
		}
		if len(s.bodies) >= MaxAgents {
			return nil, fmt.Errorf("actors: more than %d moving NPCs", MaxAgents)
		}
		home, _ := e.Fields["home"].(string)
		start, err := p.stop(home)
		if err != nil {
			return nil, fmt.Errorf("actors: %s home: %w", e.ID, err)
		}
		if route[len(route)-1] != home {
			route = append(route, home)
		}
		remaining -= len(route)
		if remaining < 0 {
			return nil, fmt.Errorf("actors: more than %d patrol legs", MaxLegs)
		}
		a := nav.Agent{
			ID: placements.EntityID(e.ID), Position: start.point,
			Radius: number(e, "walk_radius", .2), MaxSpeed: number(e, "walk_speed", 1.5), Acceleration: 12,
		}
		r := patrol{id: e.ID, pause: number(e, "pause", 1), shift: shift}
		from := start
		for _, id := range route {
			to, err := p.stop(id)
			if err != nil {
				return nil, fmt.Errorf("actors: %s: %w", e.ID, err)
			}
			steps, err := p.plan(from, to)
			if err != nil {
				return nil, fmt.Errorf("actors: %s cannot reach %s: %w", e.ID, id, err)
			}
			p.segments += len(steps)
			if p.segments > MaxSegments {
				return nil, fmt.Errorf("actors: more than %d walking segments", MaxSegments)
			}
			r.legs = append(r.legs, leg{id, steps})
			from = to
		}
		a.Follow(r.current().path)
		s.index[e.ID] = len(s.bodies)
		s.bodies = append(s.bodies, a)
		s.patrols = append(s.patrols, r)
	}
	s.scratch = make([]nav.Agent, len(s.bodies))
	s.order = make([]int, len(s.bodies))
	return s, nil
}

func number(e records.Entry, key string, fallback float64) float64 {
	if v, ok := e.Fields[key].(float64); ok {
		return v
	}
	return fallback
}

func (p Plane) local(x, z float64) nav.Point {
	return nav.Point{X: x - p.Origin.X, Z: z - p.Origin.Z}
}

func (p *planner) stop(id string) (landing, error) {
	v, ok := p.stops[id]
	if !ok {
		return landing{}, fmt.Errorf("no navigation plane for %q", id)
	}
	if !p.planes[v.floor].walkable(v.point) {
		return landing{}, fmt.Errorf("%s blocked or outside navigation grid", id)
	}
	return v, nil
}

func (p *planner) point(v landing) nav.LevelPoint {
	return nav.LevelPoint{Surface: p.surfaces[v.floor], Cell: v.point.Cell()}
}

func (p *planner) addDoors(entries []records.Entry) error {
	if len(entries) > MaxDoors {
		return fmt.Errorf("actors: more than %d doors", MaxDoors)
	}
	// Entries arrive in stable ID order, the tie-break used by LevelPlan.
	for _, e := range entries {
		from, err := p.stop(e.Fields["from"].(string))
		if err != nil {
			return fmt.Errorf("actors: %s from: %w", e.ID, err)
		}
		to, err := p.stop(e.Fields["to"].(string))
		if err != nil {
			return fmt.Errorf("actors: %s to: %w", e.ID, err)
		}
		if from.floor == to.floor {
			return fmt.Errorf("actors: %s must join distinct floors", e.ID)
		}
		oneWay, _ := e.Fields["one_way"].(bool)
		disabled, _ := e.Fields["disabled"].(bool)
		p.doors = append(p.doors, door{from, to})
		p.links = append(p.links, nav.Access{
			From: p.point(from), To: p.point(to), Kind: "door", Cost: number(e, "cost", 1),
			TwoWay: !oneWay, Disabled: disabled, ClearanceCM: 1,
		})
	}
	return nil
}

func (p *planner) plan(from, to landing) ([]segment, error) {
	if from.floor == to.floor && (len(p.links) == 0 || p.planes[from.floor].Grid.ClearLine(from.point, to.point)) {
		path, err := p.planes[from.floor].trail(from.point, to.point, &p.budget)
		if err != nil {
			return nil, err
		}
		return []segment{{from.floor, path}}, nil
	}
	if p.budget <= 0 {
		return nil, errors.New("patrol search budget exhausted")
	}
	// The baker owns clearance. The unit height here permits all authored doors.
	query := nav.LevelQuery{Start: p.point(from), Goal: p.point(to), HeightCM: 1, Limit: min(nav.MaxExpansions, p.budget)}
	plan, err := nav.NewLevelPlan(query, p.links)
	if err != nil {
		return nil, err
	}
	for i, plane := range p.planes {
		if err := plan.SetRoom(p.surfaces[i], nav.Room{Grid: plane.Grid}); err != nil {
			return nil, err
		}
	}
	route := plan.Find()
	p.budget -= route.Expanded
	if route.Reason != nav.Complete {
		return nil, fmt.Errorf("no path through doors (%s)", route.Reason)
	}
	steps := make([]segment, 0, len(route.Legs))
	for _, part := range route.Legs {
		end, next := to, to
		if part.Exit >= 0 {
			d := p.doors[part.Exit]
			end, next = d.from, d.to
			if end.floor != from.floor {
				end, next = next, end
			}
		}
		if len(part.Path.Hops) > 0 {
			return nil, errors.New("unsupported traversal link on floor")
		}
		path, err := p.planes[from.floor].Grid.Smooth(part.Path, nav.Profile{}, from.point, end.point)
		if err != nil {
			return nil, err
		}
		steps = append(steps, segment{from.floor, path})
		from = next
	}
	return steps, nil
}

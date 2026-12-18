// Package actors runs optional patrols authored on NPC records. One simulation
// owns a crowd, advances all its members together, and dispatches arrivals
// after the step. The host supplies terrain and owns the world entities.
package actors

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/placements"
	"github.com/trogonengine/mods/records"
	nav "github.com/trogonengine/navigation"
)

const (
	MaxAgents = 256
	MaxLegs   = 4096
	MinSpeed  = 0.05
	MaxSpeed  = 12
)

// Fields extends a game's npc kind. A nonempty patrol visits each location
// in order and returns home, repeating until held by the game.
func Fields() records.Kind {
	return records.Kind{
		"patrol":      {Type: records.Refs, Target: "location", Optional: true},
		"walk_speed":  {Type: records.Number, Min: MinSpeed, Max: MaxSpeed, Optional: true},
		"walk_radius": {Type: records.Number, Min: .05, Max: 2, Optional: true},
		"pause":       {Type: records.Number, Max: 3600, Optional: true},
	}
}

// Plane maps one walkable elevation onto the host's navigation grid.
// Origin is the world position of cell (0,0). One cell is one world unit.
// Bake adequate clearance for the largest NPC into the grid.
type Plane struct {
	Grid   nav.Grid
	Origin nav.Point
	Y      float64 // elevation of this floor
}

type leg struct {
	goal string
	path nav.Trail
}

type patrol struct {
	id    string
	pause float64
	legs  []leg
	leg   int
	wait  float64
	held  bool
}

// Simulation belongs to a single game thread. Actor order is stable by ID.
type Simulation struct {
	manager *manager.Manager
	plane   Plane
	crowd   *nav.Crowd
	index   map[string]int
	patrols []patrol
	bodies  []nav.Agent
	scratch []nav.Agent
}

// Validate can be used as manager.Options.ValidateContent to block an
// unreachable route before publishing its mod's records or scripts.
func (p Plane) Validate(c *records.Catalog) error {
	_, err := p.compile(c)
	return err
}

// New starts all moving NPCs at home. Static NPCs remain host-owned.
func (p Plane) New(m *manager.Manager) (*Simulation, error) {
	s, err := p.compile(m.Records())
	if err != nil {
		return nil, err
	}
	s.manager = m
	return s, nil
}

func (p Plane) compile(c *records.Catalog) (*Simulation, error) {
	if c == nil || !(math.Abs(p.Origin.X) <= 1e6 && math.Abs(p.Origin.Z) <= 1e6 && math.Abs(p.Y) <= 1e6) {
		return nil, errors.New("actors: missing catalog or invalid plane origin")
	}
	schema := c.Schema()
	fields := Fields()
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		if schema["npc"][k] != fields[k] {
			return nil, fmt.Errorf("actors: missing or incompatible npc.%s", k)
		}
	}
	crowd, err := nav.NewCrowd(nav.CrowdConfig{})
	if err != nil {
		return nil, err
	}
	s := &Simulation{plane: p, crowd: crowd, index: make(map[string]int)}
	type stop struct {
		point nav.Point
		y     float64
	}
	stops := map[string]stop{}
	for _, e := range c.List("location") {
		x, okX := e.Fields["x"].(float64)
		y, okY := e.Fields["y"].(float64)
		z, okZ := e.Fields["z"].(float64)
		if !okX || !okY || !okZ {
			return nil, fmt.Errorf("actors: %s needs x, y and z", e.ID)
		}
		stops[e.ID] = stop{nav.Point{X: x - p.Origin.X, Z: z - p.Origin.Z}, y}
	}
	remaining := MaxLegs
	searchBudget := 128 * 1024
	for _, e := range c.List("npc") {
		route, _ := e.Fields["patrol"].([]string)
		if len(route) == 0 {
			continue
		}
		if len(s.bodies) >= MaxAgents {
			return nil, fmt.Errorf("actors: more than %d moving NPCs", MaxAgents)
		}
		home, _ := e.Fields["home"].(string)
		start, ok := stops[home]
		if !ok || start.y != p.Y {
			return nil, fmt.Errorf("actors: %s needs a home on the navigation plane", e.ID)
		}
		if route[len(route)-1] != home {
			route = append(route, home)
		}
		remaining -= len(route)
		if remaining < 0 {
			return nil, fmt.Errorf("actors: more than %d patrol legs", MaxLegs)
		}
		number := func(k string, fallback float64) float64 {
			if v, ok := e.Fields[k].(float64); ok {
				return v
			}
			return fallback
		}
		a := nav.Agent{
			ID: placements.EntityID(e.ID), Position: start.point,
			Radius: number("walk_radius", .2), MaxSpeed: number("walk_speed", 1.5), Acceleration: 12,
		}
		r := patrol{id: e.ID, pause: number("pause", 1)}
		from := start.point
		for _, id := range route {
			to, ok := stops[id]
			if !ok || to.y != start.y {
				return nil, fmt.Errorf("actors: %s needs a stop on its home floor at %s", e.ID, id)
			}
			path, err := p.trail(from, to.point, &searchBudget)
			if err != nil {
				return nil, fmt.Errorf("actors: %s cannot reach %s: %w", e.ID, id, err)
			}
			r.legs = append(r.legs, leg{id, path})
			from = to.point
		}
		a.Follow(r.legs[0].path)
		s.index[e.ID] = len(s.bodies)
		s.bodies = append(s.bodies, a)
		s.patrols = append(s.patrols, r)
	}
	s.scratch = make([]nav.Agent, len(s.bodies))
	return s, nil
}

func (p Plane) trail(from, to nav.Point, budget *int) (nav.Trail, error) {
	if !p.Grid.Open(from.Cell()) || !p.Grid.Open(to.Cell()) {
		return nav.Trail{}, errors.New("blocked or outside navigation grid")
	}
	if p.Grid.ClearLine(from, to) {
		return nav.Trail{Points: []nav.Point{from, to}}, nil
	}
	if *budget <= 0 {
		return nav.Trail{}, errors.New("patrol search budget exhausted")
	}
	path := p.Grid.Query(nav.Query{Start: from.Cell(), Goal: to.Cell(), Limit: min(nav.MaxExpansions, *budget)})
	*budget -= path.Expanded
	if path.Partial {
		return nav.Trail{}, fmt.Errorf("no path (%s)", path.Failure.Reason)
	}
	if len(path.Hops) > 0 {
		return nav.Trail{}, errors.New("patrol needs a walkable path without traversal links")
	}
	return p.Grid.Smooth(path, nav.Profile{}, from, to)
}

// Status is a detached view in world coordinates. Goal is the next stop.
type Status struct {
	ID, Goal            string
	X, Y, Z             float64
	Speed, Radius, Wait float64
	Held, Stuck         bool
}

func (s *Simulation) Len() int { return len(s.bodies) }

func (s *Simulation) At(i int) Status {
	a, r := &s.bodies[i], &s.patrols[i]
	return Status{
		ID: r.id, Goal: r.legs[r.leg].goal,
		X: a.Position.X + s.plane.Origin.X, Y: s.plane.Y, Z: a.Position.Z + s.plane.Origin.Z,
		Speed: a.MaxSpeed, Radius: a.Radius, Wait: r.wait, Held: r.held, Stuck: a.State == nav.Stuck,
	}
}

func (s *Simulation) Lookup(id string) (Status, bool) {
	i, ok := s.index[id]
	if !ok {
		return Status{}, false
	}
	return s.At(i), true
}

// Hold pauses a patrol and its wait timer. Other agents still avoid it.
func (s *Simulation) Hold(id string, held bool) error {
	i, ok := s.index[id]
	if !ok {
		return fmt.Errorf("no patrol for %q", id)
	}
	s.patrols[i].held = held
	if held {
		s.bodies[i].Velocity = nav.Point{}
	}
	return nil
}

func (s *Simulation) SetSpeed(id string, speed float64) error {
	i, ok := s.index[id]
	if !ok || !(speed >= MinSpeed && speed <= MaxSpeed) {
		return fmt.Errorf("invalid patrol or speed for %q", id)
	}
	s.bodies[i].MaxSpeed = speed
	return nil
}

type Arrival struct {
	NPC, Location string
	Stop          int // zero-based index in the patrol, including the return home
}

// Step advances the entire crowd together. It returns at most one arrival
// per NPC, in stable ID order. Dispatch scripts only after Step returns.
func (s *Simulation) Step(dt float64) ([]Arrival, error) {
	if !(dt >= 1e-6 && dt <= 1) {
		return nil, fmt.Errorf("invalid step %v", dt)
	}
	if len(s.bodies) == 0 {
		return nil, nil
	}
	copy(s.scratch, s.bodies)
	for i, r := range s.patrols {
		if r.held || r.wait > 0 {
			a := &s.scratch[i]
			a.State = nav.Idle
			a.MaxSpeed = 0
			a.Velocity = nav.Point{}
		}
	}
	if err := s.crowd.Step(s.plane.Grid, dt, s.scratch); err != nil {
		return nil, err
	}
	var out []Arrival
	for i := range s.patrols {
		r := &s.patrols[i]
		if r.held {
			continue
		}
		if r.wait > 0 {
			r.wait = max(0, r.wait-dt)
			continue
		}
		a := &s.bodies[i]
		*a = s.scratch[i]
		a.Advance(dt)
		if a.State != nav.Arrived {
			continue
		}
		out = append(out, Arrival{r.id, r.legs[r.leg].goal, r.leg})
		r.wait = r.pause
		r.leg = (r.leg + 1) % len(r.legs)
		a.Velocity = nav.Point{}
		a.Follow(r.legs[r.leg].path)
	}
	return out, nil
}

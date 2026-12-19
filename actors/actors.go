// Package actors runs optional patrols authored on NPC records. One simulation
// owns a crowd, advances all its members together, and dispatches arrivals
// after the step. The host supplies terrain and owns the world entities.
package actors

import (
	"errors"
	"fmt"
	"math"

	"github.com/trogonengine/mods/manager"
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
	minute := records.Field{Type: records.Number, Max: 1439, Optional: true}
	return records.Kind{
		"shift_start": minute,
		"shift_end":   minute,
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
	goal  string
	steps []segment
}

type patrol struct {
	id      string
	pause   float64
	legs    []leg
	leg     int
	wait    float64
	held    bool
	segment int
	shift   shift
	detour  diversion
}

func (r *patrol) current() *segment {
	return &r.legs[r.leg].steps[r.segment]
}

func (r *patrol) frozen(minute int) bool {
	return r.held || !r.shift.active(minute)
}

type shift struct{ start, end int }

func readShift(e records.Entry) (shift, error) {
	a, start := e.Fields["shift_start"].(float64)
	b, end := e.Fields["shift_end"].(float64)
	if start != end || a != math.Trunc(a) || b != math.Trunc(b) {
		return shift{}, fmt.Errorf("actors: %s needs both shift_start and shift_end in whole minutes", e.ID)
	}
	return shift{int(a), int(b)}, nil
}

func (w shift) active(minute int) bool {
	if w.start < w.end {
		return minute >= w.start && minute < w.end
	}
	return minute >= w.start || minute < w.end
}

// Simulation belongs to a single game thread. Actor order is stable by ID.
type Simulation struct {
	manager *manager.Manager
	planes  []Plane
	minute  int
	order   []int
	crowd   *nav.Crowd
	index   map[string]int
	patrols []patrol
	bodies  []nav.Agent
	scratch []nav.Agent
}

// Validate can be used as manager.Options.ValidateContent to block an
// unreachable route before publishing its mod's records or scripts.
func (p Plane) Validate(c *records.Catalog) error {
	return World{Planes: []Plane{p}}.Validate(c)
}

// New starts all moving NPCs at home. Static NPCs remain host-owned.
func (p Plane) New(m *manager.Manager) (*Simulation, error) {
	return World{Planes: []Plane{p}}.New(m)
}

// Minute reports the current game time, in minutes since midnight.
func (s *Simulation) Minute() int { return s.minute }

// SetMinute updates the host-controlled clock, independently of Step and Hold.
// Shift ends are exclusive. Equal start and end mean the patrol runs all day.
func (s *Simulation) SetMinute(minute int) error {
	if minute < 0 || minute >= 1440 {
		return fmt.Errorf("actors: invalid minute %d", minute)
	}
	if minute == s.minute {
		return nil
	}
	s.minute = minute
	for i := range s.patrols {
		if !s.patrols[i].shift.active(minute) {
			s.bodies[i].Velocity = nav.Point{}
		}
	}
	return nil
}

func (p Plane) walkable(v nav.Point) bool {
	return math.Abs(v.X) <= 1e6 && math.Abs(v.Z) <= 1e6 && p.Grid.Open(v.Cell())
}

func (p Plane) trail(from, to nav.Point, budget *int) (nav.Trail, error) {
	if !p.walkable(from) || !p.walkable(to) {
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
	ID, Goal                                 string
	X, Y, Z                                  float64
	Speed, Radius, Wait                      float64
	Held, Stuck, OnDuty, Pursuing, Returning bool
}

func (s *Simulation) Len() int { return len(s.bodies) }

func (s *Simulation) At(i int) Status {
	a, r := &s.bodies[i], &s.patrols[i]
	p := &s.planes[r.current().floor]
	return Status{
		OnDuty: r.shift.active(s.minute), Pursuing: r.detour.Mode == pursuing, Returning: r.detour.Mode == returning,
		ID: r.id, Goal: r.legs[r.leg].goal,
		X: a.Position.X + p.Origin.X, Y: p.Y, Z: a.Position.Z + p.Origin.Z,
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
	// Group agents by floor in scratch space. All floor steering must
	// succeed before committing any positions, timers or transfers.
	n := 0
	for floor := range s.planes {
		first := n
		for i := range s.patrols {
			r := &s.patrols[i]
			if r.current().floor != floor {
				continue
			}
			s.order[i] = n
			a := &s.scratch[n]
			*a = s.bodies[i]
			n++
			if r.frozen(s.minute) || (r.wait > 0 && r.detour.Mode == "") {
				a.State = nav.Idle
				a.MaxSpeed = 0
				a.Velocity = nav.Point{}
			}
		}
		if first < n {
			if err := s.crowd.Step(s.planes[floor].Grid, dt, s.scratch[first:n]); err != nil {
				return nil, err
			}
		}
	}
	var out []Arrival
	var moves []transfer
	for i := range s.patrols {
		r := &s.patrols[i]
		if r.frozen(s.minute) {
			continue
		}
		if r.wait > 0 && r.detour.Mode == "" {
			r.wait = max(0, r.wait-dt)
			continue
		}
		a := &s.bodies[i]
		*a = s.scratch[s.order[i]]
		a.Advance(dt)
		if a.State != nav.Arrived {
			continue
		}
		if r.detour.Mode != "" {
			if r.detour.Mode == returning {
				r.resume(a)
			}
			continue
		}
		steps := r.legs[r.leg].steps
		if r.segment+1 < len(steps) {
			// Crowd may report arrival at the back of a queue. Require
			// the actual threshold before crossing between floors.
			end := a.Route.Points[len(a.Route.Points)-1]
			a.State, a.Velocity = nav.Stuck, nav.Point{}
			if math.Hypot(end.X-a.Position.X, end.Z-a.Position.Z) <= .05 {
				to := &steps[r.segment+1]
				moves = append(moves, transfer{i, landing{to.floor, to.path.Points[0]}})
			}
			continue
		}
		out = append(out, Arrival{r.id, r.legs[r.leg].goal, r.leg})
		r.wait = r.pause
		r.leg = (r.leg + 1) % len(r.legs)
		r.segment = 0
		a.Velocity = nav.Point{}
		a.Follow(r.current().path)
	}
	if len(moves) > 0 {
		s.cross(moves)
	}
	return out, nil
}

type transfer struct {
	actor int
	to    landing
}

// Resolve occupied landings simultaneously, allowing opposite travelers to
// exchange places. Earlier IDs win ties. A blocked exit can in turn block
// other crossings, so propagate each stationary occupant once.
func (s *Simulation) cross(moves []transfer) {
	var accepted [MaxAgents]bool
	overlap := func(move transfer, j int, other landing) bool {
		return move.to.floor == other.floor &&
			math.Hypot(move.to.point.X-other.point.X, move.to.point.Z-other.point.Z) < s.bodies[move.actor].Radius+s.bodies[j].Radius
	}
	for i, m := range moves {
		accepted[m.actor] = true
		for _, prev := range moves[:i] {
			if accepted[prev.actor] && overlap(m, prev.actor, prev.to) {
				accepted[m.actor] = false
				break
			}
		}
	}
	var queue [MaxAgents]int
	n := 0
	for i := range s.patrols {
		if !accepted[i] {
			queue[n] = i
			n++
		}
	}
	for k := 0; k < n; k++ {
		i := queue[k]
		here := landing{s.patrols[i].current().floor, s.bodies[i].Position}
		for _, m := range moves {
			if accepted[m.actor] && overlap(m, i, here) {
				accepted[m.actor] = false
				queue[n] = m.actor
				n++
			}
		}
	}
	for _, m := range moves {
		if accepted[m.actor] {
			r, a := &s.patrols[m.actor], &s.bodies[m.actor]
			r.segment++
			a.Position = m.to.point
			a.Follow(r.current().path)
		}
	}
}

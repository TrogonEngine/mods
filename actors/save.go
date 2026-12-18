package actors

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/trogonengine/core"
	nav "github.com/trogonengine/navigation"
)

// Routes and fixed properties come from the catalog, never from the save.
type savedActor struct {
	ID                            string
	Position, Velocity            nav.Point
	Leg, Segment, Next            int
	Y                             float64
	Detour                        diversion
	State                         nav.AgentState
	Speed, Nearest, Stalled, Wait float64
	Held                          bool
}
type snapshot struct {
	Fingerprint string
	Minute      int
	Actors      []savedActor
}

// Save returns a bounded JSON chunk. The game should save its own map/build
// identity and the quest journal alongside it.
func (s *Simulation) Save() ([]byte, error) {
	key, err := s.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	snap := snapshot{Fingerprint: key, Minute: s.minute, Actors: make([]savedActor, s.Len())}
	for i, r := range s.patrols {
		a := &s.bodies[i]
		snap.Actors[i] = savedActor{
			ID: r.id, Position: a.Position, Velocity: a.Velocity,
			Leg: r.leg, Segment: r.segment, Y: s.planes[r.current().floor].Y,
			Detour: r.detour, Next: a.Next, State: a.State, Speed: a.MaxSpeed,
			Nearest: a.Nearest, Stalled: a.Stalled, Wait: r.wait, Held: r.held,
		}
	}
	return json.Marshal(snap)
}

// Restore stages the entire crowd before committing. Invalid positions,
// references and progress cannot leave a partially restored simulation.
func (s *Simulation) Restore(data []byte) error {
	if len(data) > 1<<20 {
		return errors.New("patrol snapshot exceeds 1 MiB")
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	key, err := s.manager.Fingerprint()
	if err != nil {
		return err
	}
	if snap.Fingerprint != key || snap.Actors == nil || len(snap.Actors) != s.Len() {
		return errors.New("patrol snapshot does not match content")
	}
	if snap.Minute < 0 || snap.Minute >= 1440 {
		return errors.New("invalid patrol clock")
	}
	patrols, bodies := slices.Clone(s.patrols), slices.Clone(s.bodies)
	for i, v := range snap.Actors {
		r, a := &patrols[i], &bodies[i]
		if v.ID != r.id || v.Leg < 0 || v.Leg >= len(r.legs) ||
			v.Segment < 0 || v.Segment >= len(r.legs[v.Leg].steps) {
			return fmt.Errorf("invalid patrol leg for %q", r.id)
		}
		r.leg, r.segment, r.wait, r.held, r.detour = v.Leg, v.Segment, v.Wait, v.Held, v.Detour
		p := s.planes[r.current().floor]
		path, err := r.detour.path(p, r.current().path)
		if err != nil || p.Y != v.Y || v.Next < 0 || v.Next >= len(path.Points) ||
			(v.State != nav.Moving && v.State != nav.Stuck && !(v.State == nav.Arrived && r.detour.Mode == pursuing)) ||
			v.Speed < MinSpeed || v.Speed > MaxSpeed || v.Nearest < 0 ||
			v.Stalled < 0 || v.Wait < 0 || v.Wait > r.pause ||
			!p.walkable(v.Position) || math.Hypot(v.Velocity.X, v.Velocity.Z) > MaxSpeed+1e-6 ||
			((r.frozen(snap.Minute) || (v.Wait > 0 && r.detour.Mode == "")) && v.Velocity != (nav.Point{})) {
			return fmt.Errorf("invalid patrol state for %q", r.id)
		}
		a.Follow(path)
		a.Position, a.Velocity, a.MaxSpeed = v.Position, v.Velocity, v.Speed
		a.Next, a.State, a.Nearest, a.Stalled = v.Next, v.State, v.Nearest, v.Stalled
	}
	s.patrols, s.bodies, s.minute = patrols, bodies, snap.Minute
	return nil
}

// HashState adds every mutable patrol and steering value in stable order.
func (s *Simulation) HashState(h *core.StateHasher) {
	h.Int64(int64(s.minute))
	h.Int64(int64(s.Len()))
	for i, r := range s.patrols {
		a := &s.bodies[i]
		h.String(r.id)
		h.Int64(int64(r.leg))
		h.Int64(int64(r.segment))
		h.Float64(s.planes[r.current().floor].Y)
		h.String(r.detour.Mode)
		if d := r.detour; d.Mode != "" {
			h.Int64(int64(d.ResumeNext))
			h.Float64(d.Anchor.X)
			h.Float64(d.Anchor.Z)
			h.Float64(d.From.X)
			h.Float64(d.From.Z)
			h.Float64(d.Target.X)
			h.Float64(d.Target.Z)
		}
		h.Float64(r.wait)
		h.Bool(r.held)
		h.Float64(a.Position.X)
		h.Float64(a.Position.Z)
		h.Float64(a.Velocity.X)
		h.Float64(a.Velocity.Z)
		h.Float64(a.MaxSpeed)
		h.Int64(int64(a.Next))
		h.Int64(int64(a.State))
		h.Float64(a.Nearest)
		h.Float64(a.Stalled)
	}
}

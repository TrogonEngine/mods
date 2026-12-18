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
	Leg, Next                     int
	State                         nav.AgentState
	Speed, Nearest, Stalled, Wait float64
	Held                          bool
}
type snapshot struct {
	Fingerprint string
	Actors      []savedActor
}

// Save returns a bounded JSON chunk. The game should save its own map/build
// identity and the quest journal alongside it.
func (s *Simulation) Save() ([]byte, error) {
	key, err := s.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	snap := snapshot{Fingerprint: key, Actors: make([]savedActor, s.Len())}
	for i, r := range s.patrols {
		a := &s.bodies[i]
		snap.Actors[i] = savedActor{
			ID: r.id, Position: a.Position, Velocity: a.Velocity,
			Leg: r.leg, Next: a.Next, State: a.State, Speed: a.MaxSpeed,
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
	patrols, bodies := slices.Clone(s.patrols), slices.Clone(s.bodies)
	for i, v := range snap.Actors {
		r, a := &patrols[i], &bodies[i]
		if v.ID != r.id || v.Leg < 0 || v.Leg >= len(r.legs) ||
			v.Next < 0 || v.Next >= len(r.legs[v.Leg].path.Points) ||
			(v.State != nav.Moving && v.State != nav.Stuck) ||
			v.Speed < MinSpeed || v.Speed > MaxSpeed || v.Nearest < 0 ||
			v.Stalled < 0 || v.Wait < 0 || v.Wait > r.pause ||
			!s.plane.Grid.Open(v.Position.Cell()) || math.Hypot(v.Velocity.X, v.Velocity.Z) > MaxSpeed+1e-6 ||
			((v.Wait > 0 || v.Held) && v.Velocity != (nav.Point{})) {
			return fmt.Errorf("invalid patrol state for %q", r.id)
		}
		r.leg, r.wait, r.held = v.Leg, v.Wait, v.Held
		a.Follow(r.legs[v.Leg].path)
		a.Position, a.Velocity, a.MaxSpeed = v.Position, v.Velocity, v.Speed
		a.Next, a.State, a.Nearest, a.Stalled = v.Next, v.State, v.Nearest, v.Stalled
	}
	s.patrols, s.bodies = patrols, bodies
	return nil
}

// HashState adds every mutable patrol and steering value in stable order.
func (s *Simulation) HashState(h *core.StateHasher) {
	h.Int64(int64(s.Len()))
	for i, r := range s.patrols {
		a := &s.bodies[i]
		h.String(r.id)
		h.Int64(int64(r.leg))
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

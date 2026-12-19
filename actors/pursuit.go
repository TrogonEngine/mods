package actors

import (
	"errors"
	"fmt"

	nav "github.com/trogonengine/navigation"
)

const (
	pursuing       = "pursuit"
	returning      = "return"
	diversionLimit = 4096
)

// Save just the endpoints and interrupted waypoint. Rebuild the trail on the
// host grid when loading instead of trusting waypoints supplied by a save.
type diversion struct {
	Mode                 string
	Anchor, From, Target nav.Point
	ResumeNext           int
}

func (d diversion) path(p Plane, normal nav.Trail) (nav.Trail, error) {
	if d.Mode == "" && d == (diversion{}) {
		return normal, nil
	}
	if (d.Mode != pursuing && d.Mode != returning) ||
		(d.Mode == returning && d.Target != d.Anchor) ||
		!p.walkable(d.Anchor) || d.ResumeNext < 0 || d.ResumeNext >= len(normal.Points) {
		return nav.Trail{}, errors.New("invalid patrol diversion")
	}
	budget := diversionLimit
	return p.trail(d.From, d.Target, &budget)
}

// Pursue steers a moving NPC to a host-selected point on the current floor.
// Reissue when its target moves. A rejected target leaves the old intent
// unchanged. Hold and the daily schedule still take precedence.
func (s *Simulation) Pursue(id string, x, y, z float64) error {
	i, ok := s.index[id]
	if !ok {
		return fmt.Errorf("no patrol for %q", id)
	}
	r, a := &s.patrols[i], &s.bodies[i]
	p := s.planes[r.current().floor]
	if y != p.Y {
		return fmt.Errorf("actors: %s cannot pursue across floors", id)
	}
	target := p.local(x, z)
	d := r.detour
	if d.Mode == pursuing && d.Target == target {
		return nil
	}
	if d.Mode == "" {
		d.Anchor, d.ResumeNext = a.Position, a.Next
	}
	d.Mode, d.From, d.Target = pursuing, a.Position, target
	path, err := d.path(p, r.current().path)
	if err != nil {
		return fmt.Errorf("actors: %s cannot pursue: %w", id, err)
	}
	r.detour = d
	a.Follow(path)
	return nil
}

// ResumePatrol walks the actor back to its interrupted position, continuing
// the same stop and pause. Repeated calls are harmless while returning.
func (s *Simulation) ResumePatrol(id string) error {
	i, ok := s.index[id]
	if !ok {
		return fmt.Errorf("no patrol for %q", id)
	}
	r, a := &s.patrols[i], &s.bodies[i]
	d := r.detour
	if d.Mode != pursuing {
		return nil
	}
	if a.Position == d.Anchor {
		r.resume(a)
		return nil
	}
	d.Mode, d.From, d.Target = returning, a.Position, d.Anchor
	path, err := d.path(s.planes[r.current().floor], r.current().path)
	if err != nil {
		return fmt.Errorf("actors: %s cannot rejoin patrol: %w", id, err)
	}
	r.detour = d
	a.Follow(path)
	return nil
}

func (r *patrol) resume(a *nav.Agent) {
	a.Follow(r.current().path)
	a.Next = r.detour.ResumeNext
	a.Velocity = nav.Point{}
	r.detour = diversion{}
}

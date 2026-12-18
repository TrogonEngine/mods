package poses

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/mods/placements"
)

// Sample evaluates the current pose relative to obj.Transform, which must
// remain the placement's authored rest transform. The bool is true for every
// managed placement, including stopped clips that have returned to rest.
func (s *Simulation) Sample(obj placements.Object) (world.Transform, bool) {
	i, ok := s.targets[obj.ID]
	if !ok {
		return obj.Transform, false
	}
	t := s.tracks[i]
	if t.selected == "" {
		return obj.Transform, true
	}
	a := &s.clips[s.index[t.selected]]
	return a.sample(t.elapsed, obj.Transform), true
}

func (a *clip) sample(at int64, rest world.Transform) world.Transform {
	// Find the last frame at or before the requested time, including exact
	// boundaries when using step interpolation.
	i := sort.Search(len(a.frames), func(i int) bool { return a.frames[i].at > at }) - 1
	left, right := a.frames[i], a.frames[i]
	u := 0.0
	if i+1 < len(a.frames) && a.interpolation != "step" {
		right = a.frames[i+1]
		u = float64(at-left.at) / float64(right.at-left.at)
		if a.interpolation == "smooth" {
			u = u * u * (3 - 2*u)
		}
	}
	lerp := func(a, b float64) float64 { return a + u*(b-a) }
	for axis := range 3 {
		rest.Position[axis] += float32(lerp(left.offset[axis], right.offset[axis]))
		rest.Scale[axis] *= float32(lerp(left.scale[axis], right.scale[axis]))
	}
	// Interpolate authored angles before creating the quaternion. This
	// preserves turns of 360 degrees or more without taking a shortcut.
	yaw := lerp(left.yaw, right.yaw)
	if yaw != 0 {
		sin, cos := math.Sincos(yaw * math.Pi / 360)
		delta := world.IdentityTransform().Rotation
		delta.V[1], delta.W = float32(sin), float32(cos)
		rest.Rotation = rest.Rotation.Mul(delta).Normalize()
	}
	return rest
}

type write struct {
	dst   *world.Transform
	value world.Transform
}

// Apply writes transforms for the supplied set of loaded placements. Missing,
// stale or duplicate handles fail the whole batch before any transform changes.
// A host using typed write views can call Sample directly instead.
func (s *Simulation) Apply(store world.Store, objects []placements.Object) error {
	if store == nil {
		return errors.New("poses: missing world store")
	}
	defer clear(s.writes)
	for _, obj := range objects {
		i, ok := s.targets[obj.ID]
		if !ok {
			continue
		}
		if s.writes[i].dst != nil || store.ID(obj.Entity) != s.tracks[i].entity {
			return fmt.Errorf("poses: duplicate or mismatched entity for %q", obj.ID)
		}
		dst, _ := store.Get(obj.Entity, world.TransformComponentID).(*world.Transform)
		if dst == nil {
			return fmt.Errorf("poses: missing transform for %q", obj.ID)
		}
		value, _ := s.Sample(obj)
		s.writes[i] = write{dst, value}
	}
	for _, w := range s.writes {
		if w.dst != nil {
			*w.dst = w.value
		}
	}
	return nil
}

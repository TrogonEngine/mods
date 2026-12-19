// Package poses animates placed objects using shared, data-driven keyframes.
// Placement records supply the rest transform. The host owns the entities.
package poses

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"uuid"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/placements"
	"github.com/trogonengine/mods/records"
)

const (
	MaxClips    = 1024
	MaxFrames   = 16384
	MaxDuration = 3600
	nanos       = 1e9
	minInterval = 1_000_000 // nanoseconds
)

// Schema adds clips and keyframes to a game that exposes placement records.
func Schema() records.Schema {
	flag := records.Field{Type: records.Flag, Optional: true}
	offset := records.Field{Type: records.Number, Min: -1e4, Max: 1e4, Optional: true}
	factor := records.Field{Type: records.Number, Min: .01, Max: 100, Optional: true}
	return records.Schema{
		"clip": {
			"target":   {Type: records.Ref, Target: "placement"},
			"frames":   {Type: records.Refs, Target: "keyframe"},
			"autoplay": flag, "loop": flag, "interpolation": {Type: records.Text, Optional: true},
		},
		"keyframe": {
			"time": {Type: records.Number, Max: MaxDuration},
			"x":    offset, "y": offset, "z": offset,
			"width": factor, "height": factor, "depth": factor,
			"yaw": {Type: records.Number, Min: -3600, Max: 3600, Optional: true},
		},
	}
}

type keyframe struct {
	at            int64
	offset, scale [3]float64
	yaw           float64
}

type clip struct {
	id, interpolation string
	track             int
	loop              bool
	duration          int64
	frames            []keyframe
}

// A placement selects at most one clip. A finished one-shot holds its pose.
type track struct {
	target   string
	entity   uuid.UUID
	selected string
	elapsed  int64
	fraction float64
}

// Simulation is advanced on one game thread. Clips and playback time stay
// available as the host streams objects in and out of its world.
type Simulation struct {
	manager        *manager.Manager
	index, targets map[string]int
	clips          []clip
	tracks         []track
	writes         []write
}

// Validate checks clip timing, interpolation and competing autoplay requests
// before accepting an entire mod via manager.Options.ValidateContent.
func Validate(c *records.Catalog) error {
	_, err := compile(c)
	return err
}

// New creates a playthrough and selects each target's optional autoplay clip.
func New(m *manager.Manager) (*Simulation, error) {
	if m == nil {
		return nil, errors.New("poses: missing manager")
	}
	s, err := compile(m.Records())
	if err != nil {
		return nil, err
	}
	s.manager = m
	return s, nil
}

func compile(c *records.Catalog) (*Simulation, error) {
	if c == nil {
		return nil, errors.New("poses: missing catalog")
	}
	schema, required := c.Schema(), Schema()
	for _, kind := range []string{"keyframe", "clip"} {
		for _, key := range slices.Sorted(maps.Keys(required[kind])) {
			if schema[kind][key] != required[kind][key] {
				return nil, fmt.Errorf("poses: missing or incompatible %s.%s", kind, key)
			}
		}
	}
	frames := c.List("keyframe")
	entries := c.List("clip")
	if len(frames) > MaxFrames || len(entries) > MaxClips {
		return nil, fmt.Errorf("poses: maximum %d clips and %d keyframes", MaxClips, MaxFrames)
	}
	keys := make(map[string]keyframe, len(frames))
	for _, e := range frames {
		time, ok := e.Fields["time"].(float64)
		if !ok {
			return nil, fmt.Errorf("poses: %s needs time", e.ID)
		}
		k := keyframe{at: int64(math.Round(time * nanos)), scale: [3]float64{1, 1, 1}}
		k.yaw, _ = e.Fields["yaw"].(float64)
		for axis, key := range []string{"x", "y", "z"} {
			k.offset[axis], _ = e.Fields[key].(float64)
		}
		for axis, key := range []string{"width", "height", "depth"} {
			if v, ok := e.Fields[key].(float64); ok {
				k.scale[axis] = v
			}
		}
		keys[e.ID] = k
	}
	s := &Simulation{index: map[string]int{}, targets: map[string]int{}}
	budget := MaxFrames
	for _, e := range entries {
		target, _ := e.Fields["target"].(string)
		if p, ok := c.Get(target); !ok || p.Kind != "placement" {
			return nil, fmt.Errorf("poses: %s needs a placement target", e.ID)
		}
		i, ok := s.targets[target]
		if !ok {
			i = len(s.tracks)
			s.targets[target] = i
			s.tracks = append(s.tracks, track{target: target, entity: placements.EntityID(target)})
		}
		if e.Fields["autoplay"] == true {
			if other := s.tracks[i].selected; other != "" {
				return nil, fmt.Errorf("poses: %s and %s both autoplay on %s", other, e.ID, target)
			}
			s.tracks[i].selected = e.ID
		}
		mode := "linear"
		if v, ok := e.Fields["interpolation"].(string); ok {
			mode = v
		}
		if mode != "linear" && mode != "step" && mode != "smooth" {
			return nil, fmt.Errorf("poses: %s has unknown interpolation %q", e.ID, mode)
		}
		ids, _ := e.Fields["frames"].([]string)
		if len(ids) < 2 {
			return nil, fmt.Errorf("poses: %s needs at least two keyframes", e.ID)
		}
		budget -= len(ids)
		if budget < 0 {
			return nil, fmt.Errorf("poses: more than %d total frame references", MaxFrames)
		}
		a := clip{id: e.ID, track: i, loop: e.Fields["loop"] == true, interpolation: mode, frames: make([]keyframe, len(ids))}
		for j, id := range ids {
			k, ok := keys[id]
			if !ok {
				return nil, fmt.Errorf("poses: %s missing keyframe %s", e.ID, id)
			}
			if j == 0 && k.at != 0 || j > 0 && k.at-a.duration < minInterval {
				return nil, fmt.Errorf("poses: %s at %s must start at zero and advance by at least 1 ms per keyframe", e.ID, id)
			}
			a.frames[j], a.duration = k, k.at
		}
		s.index[e.ID] = len(s.clips)
		s.clips = append(s.clips, a)
	}
	s.writes = make([]write, len(s.tracks))
	return s, nil
}

// Status reports a clip's time in seconds. A finished clip is selected but
// no longer playing. Unselected clips report a zero time.
type Status struct {
	ID, Target              string
	Time, Duration          float64
	Loop, Selected, Playing bool
}

func (s *Simulation) Len() int { return len(s.clips) }

func (s *Simulation) Status(id string) (Status, bool) {
	i, ok := s.index[id]
	if !ok {
		return Status{}, false
	}
	a := s.clips[i]
	t := s.tracks[a.track]
	state := Status{ID: id, Target: t.target, Duration: float64(a.duration) / nanos, Loop: a.loop}
	if t.selected == id {
		state.Selected = true
		state.Playing = t.elapsed < a.duration
		state.Time = float64(t.elapsed) / nanos
	}
	return state, true
}

// Start restarts a clip at its first frame, replacing any selection for
// this target. The game can expose this to scripts as an action on "clip".
func (s *Simulation) Start(id string) error { return s.selectClip(id, true) }

// Stop returns the selected clip's target to rest. Stopping an inactive
// clip does not interrupt a different clip on the same placement.
func (s *Simulation) Stop(id string) error { return s.selectClip(id, false) }

func (s *Simulation) selectClip(id string, play bool) error {
	i, ok := s.index[id]
	if !ok {
		return fmt.Errorf("poses: unknown clip %q", id)
	}
	t := &s.tracks[s.clips[i].track]
	if play {
		t.selected = id
	} else if t.selected == id {
		t.selected = ""
	} else {
		return nil
	}
	t.elapsed, t.fraction = 0, 0
	return nil
}

// Step accepts 0 to MaxDuration seconds. It advances looping clips in
// constant time, even if multiple periods elapsed in one step.
func (s *Simulation) Step(dt float64) error {
	if !(dt >= 0 && dt <= MaxDuration) {
		return fmt.Errorf("poses: invalid step %g", dt)
	}
	if dt == 0 {
		return nil
	}
	ns := float64(dt * nanos)
	for i := range s.tracks {
		t := &s.tracks[i]
		if t.selected == "" {
			continue
		}
		a := &s.clips[s.index[t.selected]]
		if t.elapsed == a.duration {
			continue
		}
		// Carry fractional nanoseconds across fixed ticks and saves.
		total := ns + t.fraction
		advance := math.RoundToEven(total)
		t.fraction = total - advance
		t.elapsed += int64(advance)
		if a.loop {
			t.elapsed %= a.duration
		} else if t.elapsed >= a.duration {
			t.elapsed, t.fraction = a.duration, 0
		}
	}
	return nil
}

package poses

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"

	"github.com/trogonengine/core"
)

type savedTrack struct {
	Target   string   `json:"target"`
	Clip     *string  `json:"clip"`
	Elapsed  *int64   `json:"elapsed_ns"`
	Fraction *float64 `json:"fraction_ns"`
}

type snapshot struct {
	Fingerprint string       `json:"fingerprint"`
	Tracks      []savedTrack `json:"tracks"`
}

// Save records selections and timing, never entity handles or transforms.
func (s *Simulation) Save() ([]byte, error) {
	key, err := s.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	snap := snapshot{Fingerprint: key, Tracks: make([]savedTrack, len(s.tracks))}
	for i := range s.tracks {
		t := &s.tracks[i]
		snap.Tracks[i] = savedTrack{t.target, &t.selected, &t.elapsed, &t.fraction}
	}
	return json.Marshal(snap)
}

// Restore stages and validates the entire timeline. Call Apply or Sample to
// make the restored pose visible on currently loaded placements.
func (s *Simulation) Restore(data []byte) error {
	if len(data) > 1<<20 {
		return errors.New("poses: snapshot exceeds 1 MiB")
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	key, err := s.manager.Fingerprint()
	if err != nil {
		return err
	}
	if key != snap.Fingerprint || snap.Tracks == nil || len(snap.Tracks) != len(s.tracks) {
		return errors.New("poses: snapshot does not match active content")
	}
	for i, v := range snap.Tracks {
		t := &s.tracks[i]
		if v.Target != t.target || v.Clip == nil || v.Elapsed == nil || v.Fraction == nil || *v.Elapsed < 0 || math.Abs(*v.Fraction) > .5 {
			return fmt.Errorf("poses: invalid saved track for %q", t.target)
		}
		if *v.Clip == "" && *v.Elapsed == 0 && *v.Fraction == 0 {
			continue
		}
		j, ok := s.index[*v.Clip]
		if !ok || s.clips[j].track != i {
			return fmt.Errorf("poses: invalid saved clip for %q", t.target)
		}
		a := &s.clips[j]
		if *v.Elapsed > a.duration || *v.Elapsed == a.duration && (a.loop || *v.Fraction != 0) {
			return fmt.Errorf("poses: invalid playback time for %q", a.id)
		}
	}
	for i, v := range snap.Tracks {
		t := &s.tracks[i]
		t.selected, t.elapsed, t.fraction = *v.Clip, *v.Elapsed, *v.Fraction
	}
	return nil
}

// HashState appends the mutable timeline in deterministic record order.
// Check the content fingerprint separately before replay.
func (s *Simulation) HashState(h *core.StateHasher) {
	h.Int64(int64(len(s.tracks)))
	for _, t := range s.tracks {
		h.String(t.target)
		h.String(t.selected)
		h.Int64(t.elapsed)
		h.Float64(t.fraction)
	}
}

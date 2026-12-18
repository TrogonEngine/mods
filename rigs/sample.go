package rigs

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
)

// Attachment supplies a rigid mesh's final socket transform in model space.
type Attachment struct {
	ID, Slot, Mesh string
	Model          Matrix
}

// Pose uses the authored rig.joints order for both palettes. Skin[i] is
// Model[i] times the inverse global bind transform. Mesh is an asset GUID.
type Pose struct {
	Mesh        string
	Color       [3]float32
	Joints      []string
	Model, Skin []Matrix
	Attachments []Attachment
}

// Joint contains rest data for adapters to a game's own animation runtime.
// Parent is a palette index or -1. Rotation uses quaternion order x, y, z, w.
type Joint struct {
	ID          string
	Parent      int
	Position    [3]float32
	Rotation    [4]float32
	Scale       float32
	InverseBind Matrix
}

// Skeleton returns a detached copy in mesh palette order. For runtimes that
// require parent indices first, supply the rig's joints in that order.
func (l *Library) Skeleton(id string) ([]Joint, bool) {
	r, ok := l.rigs[id]
	if !ok {
		return nil, false
	}
	out := make([]Joint, len(r.bones))
	for i, b := range r.bones {
		j := Joint{ID: r.ids[i], Parent: b.parent, Scale: float32(b.bind.s), InverseBind: b.inverse.matrix()}
		for n, v := range b.bind.p {
			j.Position[n] = float32(v)
		}
		for n, v := range b.bind.q {
			j.Rotation[n] = float32(v)
		}
		out[i] = j
	}
	return out, true
}

// Duration returns a motion's duration in seconds.
func (l *Library) Duration(id string) (float64, bool) {
	m, ok := l.motions[id]
	return m.duration, ok
}

// Sample evaluates the preset's appearance and motion at an absolute time.
// An empty motion ID requests the bind pose. The host owns playback time.
func (l *Library) Sample(appearanceID, motionID string, seconds float64) (Pose, error) {
	return l.SampleWith(appearanceID, motionID, seconds, nil)
}

// SampleWith overrides individual equipment slots for this sample. An empty
// attachment ID unequips a slot. Presets and other samples stay unchanged.
func (l *Library) SampleWith(appearanceID, motionID string, seconds float64, overrides map[string]string) (Pose, error) {
	look, ok := l.looks[appearanceID]
	if !ok {
		return Pose{}, fmt.Errorf("rigs: unknown appearance %q", appearanceID)
	}
	if !(seconds >= 0) || math.IsInf(seconds, 0) {
		return Pose{}, errors.New("rigs: expected finite nonnegative seconds")
	}
	r := look.rig
	var anim motion
	if motionID != "" {
		anim, ok = l.motions[motionID]
		if !ok || anim.rig != r {
			return Pose{}, fmt.Errorf("rigs: unknown or incompatible motion %q", motionID)
		}
		if anim.loop {
			seconds = math.Mod(seconds, anim.duration)
		}
	}
	slots := look.slots
	if len(overrides) > MaxAttachments {
		return Pose{}, errors.New("rigs: too many slot overrides")
	}
	if len(overrides) > 0 {
		slots = maps.Clone(slots)
		for _, slot := range slices.Sorted(maps.Keys(overrides)) {
			id := overrides[slot]
			if id == "" {
				delete(slots, slot)
				continue
			}
			p, exists := l.parts[id]
			_, member := r.index[p.joint]
			if !exists || p.slot != slot || !member {
				return Pose{}, fmt.Errorf("rigs: invalid attachment %q for slot %q", id, slot)
			}
			slots[slot] = p
		}
		if len(slots) > MaxAttachments {
			return Pose{}, errors.New("rigs: too many attachments")
		}
	}
	n := len(r.bones)
	out := Pose{Mesh: look.mesh, Color: look.color, Joints: slices.Clone(r.ids), Model: make([]Matrix, n), Skin: make([]Matrix, n), Attachments: make([]Attachment, 0, len(slots))}
	model := make([]transform, n)
	for _, i := range r.order {
		b := r.bones[i]
		v := b.bind
		if ch := anim.channels[i]; ch != nil {
			delta := ch.at(seconds)
			for axis := range 3 {
				v.p[axis] += delta.p[axis]
			}
			v.q = v.q.mul(delta.q)
			v.s *= delta.s
		}
		if b.parent >= 0 {
			v = model[b.parent].mul(v)
		}
		model[i] = v
		out.Model[i] = v.matrix()
		out.Skin[i] = v.mul(b.inverse).matrix()
	}
	for _, slot := range slices.Sorted(maps.Keys(slots)) {
		p := slots[slot]
		out.Attachments = append(out.Attachments, Attachment{p.id, slot, p.mesh, model[r.index[p.joint]].mul(p.offset).matrix()})
	}
	return out, nil
}

func (ch *channel) at(t float64) transform {
	i := sort.Search(len(ch.keys), func(i int) bool { return ch.keys[i].time > t }) - 1
	a := ch.keys[i]
	if ch.step || i+1 == len(ch.keys) || t == a.time {
		return a.value
	}
	b := ch.keys[i+1]
	return mix(a.value, b.value, (t-a.time)/(b.time-a.time))
}

// Package rigs samples mod-authored joint hierarchies and modular appearances
// at host-supplied times. It has no renderer, world or clock of its own.
package rigs

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	MaxDepth       = 32
	MaxRecords     = 16384
	MaxLinks       = 32768
	MaxAttachments = 64
)

// Schema returns independent record definitions. A mesh value is an asset
// GUID. The host checks the decoded mesh and its vertex joint mapping.
func Schema() records.Schema {
	ref := func(kind string) records.Field { return records.Field{Type: records.Ref, Target: kind} }
	list := func(kind string) records.Field { return records.Field{Type: records.Refs, Target: kind} }
	number := func(lo, hi float64) records.Field {
		return records.Field{Type: records.Number, Min: lo, Max: hi, Optional: true}
	}
	coord, angle := number(-1000, 1000), number(-360, 360)
	local := func(fields records.Kind) records.Kind {
		fields["x"], fields["y"], fields["z"] = coord, coord, coord
		fields["pitch"], fields["yaw"], fields["roll"] = angle, angle, angle
		fields["scale"] = number(.5, 2)
		return fields
	}
	mesh := records.Field{Type: records.Asset}
	flag := records.Field{Type: records.Flag, Optional: true}
	tint := number(0, 1)
	return records.Schema{
		"joint":      local(records.Kind{"parent": {Type: records.Ref, Target: "joint", Optional: true}}),
		"rig":        {"joints": list("joint")},
		"bone_key":   local(records.Kind{"time": {Type: records.Number, Max: 3600}}),
		"channel":    {"joint": ref("joint"), "keys": list("bone_key"), "step": flag},
		"motion":     {"rig": ref("rig"), "channels": list("channel"), "loop": flag},
		"attachment": local(records.Kind{"slot": {Type: records.Text}, "mesh": mesh, "joint": ref("joint")}),
		"appearance": {"rig": ref("rig"), "mesh": mesh, "skin": {Type: records.Asset, Optional: true}, "attachments": {Type: records.Refs, Target: "attachment", Optional: true},
			"red": tint, "green": tint, "blue": tint},
	}
}

type bone struct {
	parent        int
	bind, inverse transform
}
type skeleton struct {
	ids   []string
	index map[string]int
	order []int
	bones []bone
}
type key struct {
	time  float64
	value transform
}
type channel struct {
	joint string
	step  bool
	keys  []key
}
type motion struct {
	rig      *skeleton
	channels map[int]*channel
	duration float64
	loop     bool
}
type part struct {
	id, slot, mesh, joint string
	offset                transform
}
type appearance struct {
	rig   *skeleton
	mesh  string
	skin  string
	color [3]float32
	slots map[string]part
}

// Library is immutable after construction. Sample results belong to callers.
type Library struct {
	rigs    map[string]*skeleton
	motions map[string]motion
	parts   map[string]part
	looks   map[string]appearance
}

// Validate rejects inconsistent rigs before a mod is activated.
func Validate(c *records.Catalog) error {
	_, err := compile(c)
	return err
}

// New compiles a resolved catalog into a reusable library.
func New(m *manager.Manager) (*Library, error) {
	if m == nil {
		return nil, errors.New("rigs: missing manager")
	}
	return compile(m.Records())
}

func num(e records.Entry, key string, fallback float64) float64 {
	if v, ok := e.Fields[key].(float64); ok {
		return v
	}
	return fallback
}
func text(e records.Entry, key string) string   { v, _ := e.Fields[key].(string); return v }
func refs(e records.Entry, key string) []string { v, _ := e.Fields[key].([]string); return v }
func local(e records.Entry) transform {
	return transform{
		vector{num(e, "x", 0), num(e, "y", 0), num(e, "z", 0)},
		rotation(num(e, "pitch", 0), num(e, "yaw", 0), num(e, "roll", 0)),
		num(e, "scale", 1),
	}
}

func compile(c *records.Catalog) (*Library, error) {
	if c == nil {
		return nil, errors.New("rigs: missing catalog")
	}
	schema, required := c.Schema(), Schema()
	for _, k := range slices.Sorted(maps.Keys(required)) {
		for _, f := range slices.Sorted(maps.Keys(required[k])) {
			if schema[k][f] != required[k][f] {
				return nil, fmt.Errorf("rigs: incompatible %s.%s", k, f)
			}
		}
	}
	groups := map[string][]records.Entry{}
	count, links := 0, 0
	for _, e := range c.List("") {
		if required[e.Kind] == nil {
			continue
		}
		count++
		for _, key := range []string{"joints", "channels", "keys", "attachments"} {
			links += len(refs(e, key))
		}
		if count > MaxRecords || links > MaxLinks {
			return nil, errors.New("rigs: record or reference budget exceeded")
		}
		groups[e.Kind] = append(groups[e.Kind], e)
	}
	rigs, err := skeletons(groups)
	if err != nil {
		return nil, err
	}
	l := &Library{rigs: rigs, motions: map[string]motion{}, parts: map[string]part{}, looks: map[string]appearance{}}
	if err := l.compileMotions(groups, rigs); err != nil {
		return nil, err
	}
	for _, e := range groups["attachment"] {
		slot := text(e, "slot")
		if slot == "" || len(slot) > 64 || strings.TrimSpace(slot) != slot {
			return nil, fmt.Errorf("rigs: %s needs a valid slot", e.ID)
		}
		l.parts[e.ID] = part{e.ID, slot, text(e, "mesh"), text(e, "joint"), local(e)}
	}
	for _, e := range groups["appearance"] {
		look := appearance{rig: rigs[text(e, "rig")], mesh: text(e, "mesh"), skin: text(e, "skin"), slots: map[string]part{}}
		if look.rig == nil {
			return nil, fmt.Errorf("rigs: %s needs a rig", e.ID)
		}
		for i, field := range []string{"red", "green", "blue"} {
			look.color[i] = float32(num(e, field, 1))
		}
		for _, id := range refs(e, "attachments") {
			p := l.parts[id]
			if _, ok := look.rig.index[p.joint]; !ok {
				return nil, fmt.Errorf("rigs: %s cannot mount %s outside its rig", e.ID, id)
			}
			if _, ok := look.slots[p.slot]; ok {
				return nil, fmt.Errorf("rigs: %s repeats slot %s", e.ID, p.slot)
			}
			look.slots[p.slot] = p
		}
		if len(look.slots) > MaxAttachments {
			return nil, fmt.Errorf("rigs: %s has too many attachments", e.ID)
		}
		l.looks[e.ID] = look
	}
	return l, nil
}

func skeletons(groups map[string][]records.Entry) (map[string]*skeleton, error) {
	joints := map[string]records.Entry{}
	for _, e := range groups["joint"] {
		joints[e.ID] = e
	}
	depth := map[string]int{}
	for _, e := range groups["joint"] {
		// Check even unassigned joints. The fixed bound prevents a hostile
		// parent chain from recursing through the entire catalog.
		path := map[string]bool{}
		for id := e.ID; id != ""; id = text(joints[id], "parent") {
			if path[id] {
				return nil, fmt.Errorf("rigs: joint cycle at %s", id)
			}
			if len(path) == MaxDepth || joints[id].ID == "" {
				return nil, fmt.Errorf("rigs: %s exceeds depth %d or has a missing parent", e.ID, MaxDepth)
			}
			path[id] = true
		}
		depth[e.ID] = len(path)
	}
	out := map[string]*skeleton{}
	for _, e := range groups["rig"] {
		ids := refs(e, "joints")
		r := &skeleton{ids: ids, index: map[string]int{}, bones: make([]bone, len(ids))}
		for i, id := range ids {
			if _, ok := r.index[id]; ok || joints[id].ID == "" {
				return nil, fmt.Errorf("rigs: %s has duplicate or missing joint %s", e.ID, id)
			}
			r.index[id] = i
			r.order = append(r.order, i)
		}
		// Preserve the author's palette order while evaluating parents first.
		slices.SortStableFunc(r.order, func(i, j int) int { return cmp.Compare(depth[ids[i]], depth[ids[j]]) })
		roots := 0
		for _, i := range r.order {
			joint := joints[ids[i]]
			b := bone{parent: -1, bind: local(joint)}
			b.inverse = b.bind.inverse()
			if parent := text(joint, "parent"); parent != "" {
				j, ok := r.index[parent]
				if !ok {
					return nil, fmt.Errorf("rigs: %s omits parent %s", e.ID, parent)
				}
				b.parent = j
				b.inverse = b.inverse.mul(r.bones[j].inverse)
			} else {
				roots++
			}
			r.bones[i] = b
		}
		if roots != 1 {
			return nil, fmt.Errorf("rigs: %s must have exactly one root", e.ID)
		}
		out[e.ID] = r
	}
	return out, nil
}

func (l *Library) compileMotions(groups map[string][]records.Entry, rigs map[string]*skeleton) error {
	keys := map[string]key{}
	for _, e := range groups["bone_key"] {
		keys[e.ID] = key{num(e, "time", -1), local(e)}
	}
	channels := map[string]*channel{}
	for _, e := range groups["channel"] {
		ch := &channel{joint: text(e, "joint"), step: e.Fields["step"] == true}
		for i, id := range refs(e, "keys") {
			k, ok := keys[id]
			if !ok || i == 0 && k.time != 0 || i > 0 && k.time <= ch.keys[i-1].time {
				return fmt.Errorf("rigs: %s needs ordered keys starting at zero", e.ID)
			}
			ch.keys = append(ch.keys, k)
		}
		if len(ch.keys) < 2 {
			return fmt.Errorf("rigs: %s needs at least two keys", e.ID)
		}
		channels[e.ID] = ch
	}
	for _, e := range groups["motion"] {
		m := motion{rig: rigs[text(e, "rig")], channels: map[int]*channel{}, loop: e.Fields["loop"] == true}
		if m.rig == nil || len(refs(e, "channels")) == 0 {
			return fmt.Errorf("rigs: %s needs a rig and channels", e.ID)
		}
		for _, id := range refs(e, "channels") {
			ch := channels[id]
			if ch == nil {
				return fmt.Errorf("rigs: %s missing channel %s", e.ID, id)
			}
			i, ok := m.rig.index[ch.joint]
			if !ok || m.channels[i] != nil {
				return fmt.Errorf("rigs: %s joint %s is outside the rig or already animated", e.ID, ch.joint)
			}
			m.channels[i] = ch
			m.duration = max(m.duration, ch.keys[len(ch.keys)-1].time)
		}
		l.motions[e.ID] = m
	}
	return nil
}

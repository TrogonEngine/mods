// Package quests is an optional, presentation-independent adventure system.
// Games drive Talk and Visit from their own world or interaction systems.
// The journal belongs to one simulation thread and one playthrough.
package quests

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

// Schema returns fresh definitions. Games can extend them with extra fields.
func Schema() records.Schema {
	text := records.Field{Type: records.Text}
	coord := records.Field{Type: records.Number, Min: -1000000, Max: 1000000}
	return records.Schema{
		"location": {"name": text, "x": coord, "y": coord, "z": coord, "radius": {Type: records.Number, Min: 0.1, Max: 1000}},
		"npc":      {"name": text, "greeting": text, "thanks": text, "home": {Type: records.Ref, Target: "location"}},
		"item":     {"name": text, "value": {Type: records.Number, Max: 1000000}},
		"quest":    {"title": text, "giver": {Type: records.Ref, Target: "npc"}, "route": {Type: records.Refs, Target: "location"}, "reward": {Type: records.Ref, Target: "item"}},
	}
}

type Location struct {
	ID, Name        string
	X, Y, Z, Radius float64
}
type NPC struct {
	ID, Name, Home, Greeting, Thanks string
}
type Item struct {
	ID, Name string
	Value    float64
}
type Quest struct {
	ID, Title, Giver, Reward string
	Route                    []string
}

// Progress reports the next location or the NPC to return to. Completed
// quests stay in the journal and cannot pay their reward twice.
type Progress struct {
	Started, Complete bool
	Visited           int
	Next              string
}

type Journal struct {
	session   *manager.Session
	locations []Location
	npcs      []NPC
	items     map[string]Item
	quests    []Quest
	stages    map[string]int
	inventory map[string]int
}

// New creates independent quest, inventory and script state. No gameplay
// event is dispatched until the host starts or restores the playthrough.
func New(m *manager.Manager) (*Journal, error) {
	catalog := m.Records()
	if catalog == nil {
		return nil, errors.New("missing quest schema")
	}
	schema := catalog.Schema()
	for kind, fields := range Schema() {
		for k, f := range fields {
			if schema[kind][k] != f {
				return nil, fmt.Errorf("unexpected quest field %s.%s", kind, k)
			}
		}
	}
	j := &Journal{session: m.NewSession(), items: map[string]Item{}, stages: map[string]int{}, inventory: map[string]int{}}
	for _, e := range catalog.List("") {
		v := e.Fields
		switch e.Kind {
		case "location":
			j.locations = append(j.locations, Location{e.ID, v["name"].(string), v["x"].(float64), v["y"].(float64), v["z"].(float64), v["radius"].(float64)})
		case "npc":
			j.npcs = append(j.npcs, NPC{e.ID, v["name"].(string), v["home"].(string), v["greeting"].(string), v["thanks"].(string)})
		case "item":
			j.items[e.ID] = Item{e.ID, v["name"].(string), v["value"].(float64)}
		case "quest":
			j.quests = append(j.quests, Quest{e.ID, v["title"].(string), v["giver"].(string), v["reward"].(string), v["route"].([]string)})
		}
	}
	return j, nil
}

func (j *Journal) Session() *manager.Session { return j.session }
func (j *Journal) Locations() []Location     { return slices.Clone(j.locations) }
func (j *Journal) NPCs() []NPC               { return slices.Clone(j.npcs) }
func (j *Journal) Quests() []Quest {
	out := slices.Clone(j.quests)
	for i := range out {
		out[i].Route = slices.Clone(out[i].Route)
	}
	return out
}
func (j *Journal) Item(id string) (Item, bool) { it, ok := j.items[id]; return it, ok }
func (j *Journal) Inventory() map[string]int   { return maps.Clone(j.inventory) }
func (j *Journal) Count(id string) int         { return j.inventory[id] }

const maxStack = 1000000

// Give validates item IDs and counts even for requests submitted by a host.
func (j *Journal) Give(id string, n int) error {
	if _, ok := j.items[id]; !ok || n < 1 || n > maxStack-j.inventory[id] {
		return fmt.Errorf("cannot give %d of %q", n, id)
	}
	j.inventory[id] += n
	return nil
}

func (j *Journal) Status(id string) (Progress, bool) {
	for _, q := range j.quests {
		if q.ID != id {
			continue
		}
		stage := j.stages[id]
		p := Progress{Started: stage > 0, Complete: stage == len(q.Route)+2, Visited: max(0, min(stage-1, len(q.Route)))}
		switch {
		case p.Complete:
		case stage == 0 || stage > len(q.Route):
			p.Next = q.Giver
		default:
			p.Next = q.Route[stage-1]
		}
		return p, true
	}
	return Progress{}, false
}

// Talk starts offered quests on first contact and turns in finished routes
// on a later contact. The game can display the line and handle completion IDs.
func (j *Journal) Talk(id string) (line string, completed []string, err error) {
	for _, n := range j.npcs {
		if n.ID != id {
			continue
		}
		line = n.Greeting
		for _, q := range j.quests {
			if q.Giver != id {
				continue
			}
			switch j.stages[q.ID] {
			case 0:
				j.stages[q.ID] = 1
			case len(q.Route) + 1:
				if e := j.Give(q.Reward, 1); e != nil {
					err = errors.Join(err, e)
					continue
				}
				j.stages[q.ID]++
				completed = append(completed, q.ID)
				line = n.Thanks
			}
		}
		return line, completed, err
	}
	return "", nil, fmt.Errorf("unknown NPC %q", id)
}

// Visit advances at most one objective per quest for each arrival.
func (j *Journal) Visit(id string) []string {
	var changed []string
	for _, q := range j.quests {
		stage := j.stages[q.ID]
		if stage >= 1 && stage <= len(q.Route) && q.Route[stage-1] == id {
			j.stages[q.ID]++
			changed = append(changed, q.ID)
		}
	}
	return changed
}

type save struct {
	Mods      json.RawMessage `json:"mods"`
	Stages    map[string]int  `json:"stages"`
	Inventory map[string]int  `json:"inventory"`
}

// Save embeds the script snapshot and content fingerprint alongside quest data.
func (j *Journal) Save() ([]byte, error) {
	state, err := j.session.Save()
	if err != nil {
		return nil, err
	}
	return json.Marshal(save{state, j.stages, j.inventory})
}

// Restore validates every ID, count and stage before changing any live state.
func (j *Journal) Restore(data []byte) error {
	if len(data) > 16<<20 {
		return errors.New("quest save exceeds 16 MiB")
	}
	var s save
	if err := jsonv2.Unmarshal(data, &s, jsonv2.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if s.Stages == nil || s.Inventory == nil {
		return errors.New("missing journal data")
	}
	limits := make(map[string]int, len(j.quests))
	for _, q := range j.quests {
		limits[q.ID] = len(q.Route) + 2
	}
	for id, v := range s.Stages {
		if v < 1 || v > limits[id] {
			return fmt.Errorf("invalid stage of %q", id)
		}
	}
	for id, n := range s.Inventory {
		if _, ok := j.items[id]; !ok || n < 1 || n > maxStack {
			return fmt.Errorf("invalid inventory entry %q", id)
		}
	}
	if err := j.session.Restore(s.Mods); err != nil {
		return err
	}
	j.inventory, j.stages = s.Inventory, s.Stages
	return nil
}

// HashState adds the journal, inventory and script variables to a world hash.
func (j *Journal) HashState(h *core.StateHasher) {
	j.session.HashState(h)
	for _, q := range j.quests {
		h.String(q.ID)
		h.Int64(int64(j.stages[q.ID]))
	}
	for _, id := range slices.Sorted(maps.Keys(j.inventory)) {
		h.String(id)
		h.Int64(int64(j.inventory[id]))
	}
}

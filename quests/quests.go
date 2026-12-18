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
	ref := func(target string) records.Field {
		return records.Field{Type: records.Ref, Target: target, Optional: true}
	}
	flag := records.Field{Type: records.Flag, Optional: true}
	count := records.Field{Type: records.Number, Min: 1, Max: maxStack}
	amount := count
	amount.Optional = true
	bonus := records.Field{Type: records.Number, Max: 10000, Optional: true}
	return records.Schema{
		"location": {"name": text, "x": coord, "y": coord, "z": coord, "radius": {Type: records.Number, Min: 0.1, Max: 1000}},
		"npc":      {"name": text, "greeting": text, "thanks": text, "home": {Type: records.Ref, Target: "location"}, "dialogue": ref("dialogue")},
		"item": {
			"name": text, "value": {Type: records.Number, Max: 1000000},
			"slot": {Type: records.Text, Optional: true}, "damage": bonus, "armor": bonus, "heal": amount,
		},
		"ingredient": {"item": {Type: records.Ref, Target: "item"}, "count": count},
		"recipe": {
			"ingredients": {Type: records.Refs, Target: "ingredient"},
			"output":      {Type: records.Ref, Target: "item"}, "count": amount, "completed": ref("quest"),
		},
		"quest":    {"title": text, "giver": {Type: records.Ref, Target: "npc"}, "route": {Type: records.Refs, Target: "location"}, "reward": {Type: records.Ref, Target: "item"}, "manual": flag},
		"dialogue": {"line": text, "choices": {Type: records.Refs, Target: "choice", Optional: true}},
		"choice": {
			"text": text, "next": ref("dialogue"), "once": flag,
			"requires": ref("item"), "take": ref("item"), "give": ref("item"),
			"completed": ref("quest"), "start": ref("quest"),
			"active": ref("quest"), "failed": ref("quest"), "fail": ref("quest"),
		},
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
	ID, Name            string
	Value               float64
	Slot                string
	Damage, Armor, Heal int
}
type Quest struct {
	ID, Title, Giver, Reward string
	Route                    []string
}

// Progress reports the next location or the NPC to return to. Completed
// and failed quests stay in the journal, with no further objectives.
type Progress struct {
	Started, Complete, Failed bool
	Visited                   int
	Next                      string
}

type Journal struct {
	manager    *manager.Manager
	session    *manager.Session
	locations  []Location
	npcs       []NPC
	items      map[string]Item
	quests     []Quest
	questIndex map[string]int
	manual     map[string]bool
	stages     map[string]int
	inventory  map[string]int
	equipment  map[string]string
	recipes    map[string]Recipe
	dialogues  conversations
}

// New creates independent quest, inventory and script state. No gameplay
// event is dispatched until the host starts or restores the playthrough.
func New(m *manager.Manager) (*Journal, error) {
	j, err := compile(m.Records())
	if err != nil {
		return nil, err
	}
	j.manager, j.session = m, m.NewSession()
	return j, nil
}

// Validate can be used as manager.Options.ValidateContent to catch invalid
// conversations, gear or recipes before a mod becomes active.
func Validate(catalog *records.Catalog) error {
	_, err := compile(catalog)
	return err
}

func compile(catalog *records.Catalog) (*Journal, error) {
	if catalog == nil {
		return nil, errors.New("missing quest schema")
	}
	schema := catalog.Schema()
	required := Schema()
	for _, kind := range slices.Sorted(maps.Keys(required)) {
		for _, k := range slices.Sorted(maps.Keys(required[kind])) {
			if schema[kind][k] != required[kind][k] {
				return nil, fmt.Errorf("unexpected quest field %s.%s", kind, k)
			}
		}
	}
	j := &Journal{
		items: map[string]Item{}, stages: map[string]int{}, inventory: map[string]int{},
		equipment: map[string]string{}, recipes: map[string]Recipe{},
		questIndex: map[string]int{}, manual: map[string]bool{}, dialogues: newConversations(),
	}
	ingredients := map[string]Ingredient{}
	var recipes []records.Entry
	for _, e := range catalog.List("") {
		v := e.Fields
		switch e.Kind {
		case "location":
			j.locations = append(j.locations, Location{e.ID, v["name"].(string), v["x"].(float64), v["y"].(float64), v["z"].(float64), v["radius"].(float64)})
		case "npc":
			j.npcs = append(j.npcs, NPC{e.ID, v["name"].(string), v["home"].(string), v["greeting"].(string), v["thanks"].(string)})
			if id, ok := v["dialogue"].(string); ok {
				j.dialogues.roots[e.ID] = id
			}
		case "dialogue":
			choices, _ := v["choices"].([]string)
			seen := map[string]bool{}
			for _, id := range choices {
				if seen[id] {
					return nil, fmt.Errorf("%s: repeated choice %q", e.ID, id)
				}
				seen[id] = true
			}
			j.dialogues.nodes[e.ID] = node{line: v["line"].(string), choices: choices}
		case "choice":
			c := readChoice(e)
			if err := c.validate(); err != nil {
				return nil, err
			}
			j.dialogues.choices[e.ID] = c
		case "item":
			item, err := readItem(e)
			if err != nil {
				return nil, err
			}
			j.items[e.ID] = item
		case "ingredient":
			count, err := whole(e, "count", 0)
			if err != nil {
				return nil, err
			}
			ingredients[e.ID] = Ingredient{Item: v["item"].(string), Count: count}
		case "recipe":
			recipes = append(recipes, e)
		case "quest":
			j.questIndex[e.ID] = len(j.quests)
			if v["manual"] == true {
				j.manual[e.ID] = true
			}
			j.quests = append(j.quests, Quest{e.ID, v["title"].(string), v["giver"].(string), v["reward"].(string), v["route"].([]string)})
		}
	}
	for _, e := range recipes {
		r, err := readRecipe(e, ingredients)
		if err != nil {
			return nil, err
		}
		j.recipes[r.ID] = r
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
	i, ok := j.questIndex[id]
	if !ok {
		return Progress{}, false
	}
	q := j.quests[i]
	stage := j.stages[id]
	p := Progress{Started: stage != 0, Complete: stage == len(q.Route)+2, Failed: stage < 0}
	p.Visited = max(0, min(max(stage, -stage)-1, len(q.Route)))
	switch {
	case p.Complete, p.Failed:
	case stage == 0 || stage > len(q.Route):
		p.Next = q.Giver
	default:
		p.Next = q.Route[stage-1]
	}
	return p, true
}

func (j *Journal) active(id string) bool {
	p, ok := j.Status(id)
	return ok && p.Started && !p.Complete && !p.Failed
}

// Fail ends an active quest permanently without paying the reward.
// A negative stage preserves how many locations were visited before failure.
func (j *Journal) Fail(id string) error {
	if !j.active(id) {
		return fmt.Errorf("quest %q is not active", id)
	}
	j.stages[id] = -j.stages[id]
	return nil
}

// Talk starts automatic quests on first contact and turns in finished routes
// on a later contact. Manual quests start through Choose. Talk never advances
// a dialogue branch.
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
				if !j.manual[q.ID] {
					j.stages[q.ID] = 1
				}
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
	Mods      json.RawMessage   `json:"mods"`
	Stages    map[string]int    `json:"stages"`
	Inventory map[string]int    `json:"inventory"`
	Equipment map[string]string `json:"equipment"`
	Cursors   map[string]string `json:"cursors"`
	Used      map[string]bool   `json:"used"`
}

// Save embeds the script snapshot and content fingerprint alongside quest data.
func (j *Journal) Save() ([]byte, error) {
	state, err := j.session.Save()
	if err != nil {
		return nil, err
	}
	return json.Marshal(save{
		Mods: state, Stages: j.stages, Inventory: j.inventory, Equipment: j.equipment,
		Cursors: j.dialogues.cursors, Used: j.dialogues.used,
	})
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
	if s.Stages == nil || s.Inventory == nil || s.Equipment == nil || s.Cursors == nil || s.Used == nil {
		return errors.New("missing journal data")
	}
	for _, id := range slices.Sorted(maps.Keys(s.Stages)) {
		i, ok := j.questIndex[id]
		stage := s.Stages[id]
		if !ok || stage == 0 || stage < -len(j.quests[i].Route)-1 || stage > len(j.quests[i].Route)+2 {
			return fmt.Errorf("invalid stage of %q", id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(s.Inventory)) {
		if _, ok := j.items[id]; !ok || s.Inventory[id] < 1 || s.Inventory[id] > maxStack {
			return fmt.Errorf("invalid inventory entry %q", id)
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(s.Equipment)) {
		id := s.Equipment[slot]
		if slot == "" || j.items[id].Slot != slot || s.Inventory[id] < 1 {
			return fmt.Errorf("invalid equipment in slot %q", slot)
		}
	}
	if err := j.validateDialogue(s); err != nil {
		return err
	}
	if err := j.session.Restore(s.Mods); err != nil {
		return err
	}
	j.inventory, j.stages, j.equipment = s.Inventory, s.Stages, s.Equipment
	j.dialogues.cursors, j.dialogues.used = s.Cursors, s.Used
	return nil
}

// HashState adds quest, inventory, dialogue and script state to a world hash.
func (j *Journal) HashState(h *core.StateHasher) {
	j.session.HashState(h)
	for _, q := range j.quests {
		h.String(q.ID)
		h.Int64(int64(j.stages[q.ID]))
	}
	h.Int64(int64(len(j.inventory)))
	for _, id := range slices.Sorted(maps.Keys(j.inventory)) {
		h.String(id)
		h.Int64(int64(j.inventory[id]))
	}
	h.Int64(int64(len(j.equipment)))
	for _, slot := range slices.Sorted(maps.Keys(j.equipment)) {
		h.String(slot)
		h.String(j.equipment[slot])
	}
	h.Int64(int64(len(j.dialogues.cursors)))
	for _, npc := range slices.Sorted(maps.Keys(j.dialogues.cursors)) {
		h.String(npc)
		h.String(j.dialogues.cursors[npc])
	}
	h.Int64(int64(len(j.dialogues.used)))
	for _, id := range slices.Sorted(maps.Keys(j.dialogues.used)) {
		h.String(id)
	}
}

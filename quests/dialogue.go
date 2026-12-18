package quests

import (
	"fmt"
	"maps"
	"slices"

	"github.com/trogonengine/mods/records"
)

// Dialogue is a detached snapshot of one NPC line and its available replies
// in authored order. An empty ID returned by Choose means the exchange ended.
type Dialogue struct {
	ID, Line string
	Choices  []Choice
}

// Choice describes a reply. Requires checks an item without consuming it.
// Take and Give transfer one item each. Completed, Active and Failed check
// quest state. Fail ends an active quest and Start activates an unstarted one.
// Once is shared across uses of this ID.
type Choice struct {
	ID, Text, Next       string
	Requires, Take, Give string
	Completed, Start     string
	Active, Failed, Fail string
	Once                 bool
}

type node struct {
	line    string
	choices []string
}

type conversations struct {
	roots   map[string]string
	nodes   map[string]node
	choices map[string]Choice
	cursors map[string]string
	used    map[string]bool
}

func newConversations() conversations {
	return conversations{
		roots: map[string]string{}, nodes: map[string]node{}, choices: map[string]Choice{},
		cursors: map[string]string{}, used: map[string]bool{},
	}
}

func readChoice(e records.Entry) Choice {
	field := func(key string) string {
		id, _ := e.Fields[key].(string)
		return id
	}
	return Choice{
		ID: e.ID, Text: field("text"), Next: field("next"),
		Requires: field("requires"), Take: field("take"), Give: field("give"),
		Completed: field("completed"), Start: field("start"), Once: e.Fields["once"] == true,
		Active: field("active"), Failed: field("failed"), Fail: field("fail"),
	}
}

func (c Choice) validate() error {
	// One quest cannot be in two different states before a reply.
	// Fail requires an active quest, so Active and Fail may share an ID.
	if c.Fail == c.Active {
		c.Fail = ""
	}
	seen := map[string]bool{}
	for _, id := range []string{c.Completed, c.Start, c.Failed, c.Active, c.Fail} {
		if id == "" {
			continue
		}
		if seen[id] {
			return fmt.Errorf("%s: contradictory requirements for quest %q", c.ID, id)
		}
		seen[id] = true
	}
	return nil
}

func (c *conversations) current(npc string) string {
	if id := c.cursors[npc]; id != "" {
		return id
	}
	return c.roots[npc]
}

func (j *Journal) available(c Choice) bool {
	if j.dialogues.used[c.ID] || c.Start != "" && j.stages[c.Start] != 0 {
		return false
	}
	if c.Completed != "" {
		if p, _ := j.Status(c.Completed); !p.Complete {
			return false
		}
	}
	if c.Active != "" && !j.active(c.Active) || c.Fail != "" && !j.active(c.Fail) || c.Failed != "" && j.stages[c.Failed] >= 0 {
		return false
	}
	if c.Requires != "" && j.Count(c.Requires) == 0 || c.Take != "" && j.Available(c.Take) == 0 {
		return false
	}
	return c.Give == "" || c.Give == c.Take || j.Count(c.Give) < maxStack
}

// Dialogue reads a conversation without triggering Talk or changing state.
// It returns false for an unknown NPC or an NPC without a dialogue record.
func (j *Journal) Dialogue(npc string) (Dialogue, bool) {
	id := j.dialogues.current(npc)
	if id == "" {
		return Dialogue{}, false
	}
	n := j.dialogues.nodes[id]
	out := Dialogue{ID: id, Line: n.line}
	for _, id := range n.choices {
		c := j.dialogues.choices[id]
		if j.available(c) {
			out.Choices = append(out.Choices, c)
		}
	}
	return out, true
}

// Choose applies one currently available reply. It checks membership and
// all conditions again so stale input cannot spend missing items, overflow
// inventory or grant the same one-time reward twice. Cycles are allowed and
// only advance on an explicit choice.
func (j *Journal) Choose(npc, choiceID string) (Dialogue, error) {
	d := &j.dialogues
	n, ok := d.nodes[d.current(npc)]
	if !ok {
		return Dialogue{}, fmt.Errorf("no dialogue for NPC %q", npc)
	}
	c := d.choices[choiceID]
	if !slices.Contains(n.choices, choiceID) || !j.available(c) {
		return Dialogue{}, fmt.Errorf("choice %q unavailable for NPC %q", choiceID, npc)
	}
	if c.Take != "" {
		j.spend(c.Take, 1)
	}
	if c.Give != "" {
		j.inventory[c.Give]++
	}
	if c.Fail != "" {
		j.stages[c.Fail] = -j.stages[c.Fail]
	}
	if c.Start != "" {
		j.stages[c.Start] = 1
	}
	if c.Once {
		d.used[c.ID] = true
	}
	if c.Next == "" {
		j.EndDialogue(npc)
		return Dialogue{}, nil
	}
	if c.Next == d.roots[npc] {
		j.EndDialogue(npc)
	} else {
		d.cursors[npc] = c.Next
	}
	next, _ := j.Dialogue(npc)
	return next, nil
}

// EndDialogue resets this NPC to its opening line. It never reverses effects.
func (j *Journal) EndDialogue(npc string) {
	delete(j.dialogues.cursors, npc)
}

// canHaveChosen checks persistent evidence only. Items may have been spent
// since a reply was chosen, but quest stages and once-only flags never reset.
func (j *Journal) canHaveChosen(c Choice, s save) bool {
	if c.Once && !s.Used[c.ID] || c.Start != "" && s.Stages[c.Start] == 0 {
		return false
	}
	if c.Active != "" && s.Stages[c.Active] == 0 || c.Fail != "" && s.Stages[c.Fail] >= 0 || c.Failed != "" && s.Stages[c.Failed] >= 0 {
		return false
	}
	if c.Completed != "" {
		q := j.quests[j.questIndex[c.Completed]]
		return s.Stages[c.Completed] == len(q.Route)+2
	}
	return true
}

func (j *Journal) validateDialogue(s save) error {
	d := &j.dialogues
	for _, id := range slices.Sorted(maps.Keys(s.Used)) {
		c := d.choices[id]
		if !c.Once || !j.canHaveChosen(c, s) {
			return fmt.Errorf("invalid one-time choice %q", id)
		}
	}
	// Group NPCs that share an opening line. Walk each needed tree once,
	// ignoring current costs since an earlier choice may have spent them.
	targets := map[string]map[string]bool{}
	for _, npc := range slices.Sorted(maps.Keys(s.Cursors)) {
		root, target := d.roots[npc], s.Cursors[npc]
		if _, ok := d.nodes[target]; !ok || root == "" || root == target {
			return fmt.Errorf("invalid dialogue cursor for NPC %q", npc)
		}
		if targets[root] == nil {
			targets[root] = map[string]bool{}
		}
		targets[root][target] = true
	}
	for _, root := range slices.Sorted(maps.Keys(targets)) {
		pending := targets[root]
		seen := map[string]bool{root: true}
		queue := []string{root}
		for len(queue) > 0 && len(pending) > 0 {
			id := queue[0]
			queue = queue[1:]
			for _, option := range d.nodes[id].choices {
				c := d.choices[option]
				if next := c.Next; next != "" && !seen[next] && j.canHaveChosen(c, s) {
					delete(pending, next)
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
		if len(pending) != 0 {
			return fmt.Errorf("unreachable dialogue from %q", root)
		}
	}
	return nil
}

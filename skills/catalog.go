// Package skills adds per-character experience, perk trees and equipment-
// independent combat bonuses to a game's record catalog.
package skills

import (
	"errors"
	"fmt"
	"maps"
	"math/bits"
	"slices"
	"strings"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	MaxSkills        = 256
	MaxPerks         = 2048
	MaxPrerequisites = 32
	MaxLevel         = 1000
	MaxRanks         = 100
	MaxBonus         = 1_000_000
)

// Schema returns fresh definitions for both record kinds.
func Schema() records.Schema {
	name := records.Field{Type: records.Text}
	limit := records.Field{Type: records.Number, Min: 1, Max: MaxLevel, Optional: true}
	bonus := records.Field{Type: records.Number, Max: 10000, Optional: true}
	return records.Schema{
		"skill": {
			"name": name, "xp_per_level": {Type: records.Number, Min: 1, Max: 1_000_000}, "max_level": limit,
		},
		"perk": {
			"name": name, "skill": {Type: records.Ref, Target: "skill"},
			"level": limit, "cost": limit, "ranks": {Type: records.Number, Min: 1, Max: MaxRanks, Optional: true},
			"requires": {Type: records.Refs, Target: "perk", Optional: true},
			"damage":   bonus, "armor": bonus,
		},
	}
}

type skill struct {
	id                 string
	perLevel, maxLevel int
}

type perk struct {
	id                        string
	skill, level, cost, ranks int
	damage, armor             int
	requires                  []int
}

// Validate checks a fully resolved catalog before a mod becomes active.
// Pass it to manager.Options.ValidateContent alongside the game's other checks.
func Validate(c *records.Catalog) error {
	_, err := compile(c)
	return err
}

// New starts one character at zero XP and no learned ranks.
func New(m *manager.Manager) (*Tree, error) {
	if m == nil {
		return nil, errors.New("skills: missing manager")
	}
	t, err := compile(m.Records())
	if err != nil {
		return nil, err
	}
	t.manager = m
	t.progress = t.empty()
	return t, nil
}

func compile(c *records.Catalog) (*Tree, error) {
	if c == nil {
		return nil, errors.New("skills: missing catalog")
	}
	got, want := c.Schema(), Schema()
	for _, kind := range []string{"skill", "perk"} {
		for _, key := range slices.Sorted(maps.Keys(want[kind])) {
			if got[kind][key] != want[kind][key] {
				return nil, fmt.Errorf("skills: missing or incompatible %s.%s", kind, key)
			}
		}
	}
	skills, perks := c.List("skill"), c.List("perk")
	if len(skills) > MaxSkills || len(perks) > MaxPerks {
		return nil, fmt.Errorf("skills: expected at most %d skills and %d perks", MaxSkills, MaxPerks)
	}
	t := &Tree{skillIndex: map[string]int{}, perkIndex: map[string]int{}}
	for i, e := range skills {
		if err := checkFields(e, "xp_per_level", "max_level"); err != nil {
			return nil, err
		}
		t.skillIndex[e.ID] = i
		t.skills = append(t.skills, skill{id: e.ID, perLevel: integer(e, "xp_per_level", 0), maxLevel: integer(e, "max_level", 100)})
	}
	// Assign indices before resolving links so a perk can name a later record.
	for i, e := range perks {
		t.perkIndex[e.ID] = i
	}
	for _, e := range perks {
		if err := checkFields(e, "level", "cost", "ranks", "damage", "armor"); err != nil {
			return nil, err
		}
		skillID, _ := e.Fields["skill"].(string)
		i, ok := t.skillIndex[skillID]
		if !ok {
			return nil, fmt.Errorf("skills: %s needs a valid skill", e.ID)
		}
		p := perk{
			id: e.ID, skill: i, level: integer(e, "level", 1), cost: integer(e, "cost", 1),
			ranks: integer(e, "ranks", 1), damage: integer(e, "damage", 0), armor: integer(e, "armor", 0),
		}
		if p.level > t.skills[i].maxLevel {
			return nil, fmt.Errorf("skills: %s exceeds the level cap of %s", e.ID, skillID)
		}
		links, _ := e.Fields["requires"].([]string)
		if len(links) > MaxPrerequisites {
			return nil, fmt.Errorf("skills: %s exceeds %d prerequisites", e.ID, MaxPrerequisites)
		}
		for _, id := range links {
			parent, ok := t.perkIndex[id]
			if !ok || id == e.ID || slices.Contains(p.requires, parent) {
				return nil, fmt.Errorf("skills: %s has invalid or repeated prerequisite %q", e.ID, id)
			}
			p.requires = append(p.requires, parent)
		}
		t.perks = append(t.perks, p)
	}
	if err := t.orderPerks(); err != nil {
		return nil, err
	}
	return t, nil
}

// The record layer already enforces the schema's numeric bounds.
func checkFields(e records.Entry, keys ...string) error {
	name, _ := e.Fields["name"].(string)
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("skills: %s needs a name", e.ID)
	}
	for _, key := range keys {
		v, ok := e.Fields[key].(float64)
		if !ok && key != "xp_per_level" {
			continue
		}
		if !ok || float64(int(v)) != v {
			return fmt.Errorf("skills: %s.%s needs a whole number", e.ID, key)
		}
	}
	return nil
}

func integer(e records.Entry, key string, fallback int) int {
	if n, ok := e.Fields[key].(float64); ok {
		return int(n)
	}
	return fallback
}

// Keep a deterministic topological order for restoring saves. Validate each
// perk independently so mutually exclusive spending choices remain possible.
func (t *Tree) orderPerks() error {
	waiting := make([]int, len(t.perks))
	children := make([][]int, len(t.perks))
	for i, p := range t.perks {
		waiting[i] = len(p.requires)
		if waiting[i] == 0 {
			t.order = append(t.order, i)
		}
		for _, parent := range p.requires {
			children[parent] = append(children[parent], i)
		}
	}
	for n := 0; n < len(t.order); n++ {
		for _, child := range children[t.order[n]] {
			waiting[child]--
			if waiting[child] == 0 {
				t.order = append(t.order, child)
			}
		}
	}
	if len(t.order) != len(t.perks) {
		for i, count := range waiting {
			if count != 0 {
				return fmt.Errorf("skills: %s depends on a prerequisite cycle", t.perks[i].id)
			}
		}
	}

	// Track each prerequisite once, even where multiple paths share an
	// ancestor. Bit sets bound the work and memory for large, dense trees.
	words := (len(t.perks) + 63) / 64
	ancestors := make([]uint64, len(t.perks)*words)
	for _, i := range t.order {
		p := t.perks[i]
		set := ancestors[i*words : (i+1)*words]
		for _, parent := range p.requires {
			set[parent/64] |= 1 << (parent % 64)
			for k := range set {
				set[k] |= ancestors[parent*words+k]
			}
		}
		var spent [MaxSkills]int
		spent[p.skill] = p.ranks * p.cost
		for k, word := range set {
			for word != 0 {
				parent := t.perks[k*64+bits.TrailingZeros64(word)]
				spent[parent.skill] += parent.cost
				word &= word - 1
			}
		}
		for k, s := range t.skills {
			if spent[k] > s.maxLevel {
				return fmt.Errorf("skills: %s needs %d points in %s, cap is %d", p.id, spent[k], s.id, s.maxLevel)
			}
		}
	}
	return nil
}

package skills

import (
	"fmt"

	"github.com/trogonengine/mods/manager"
)

// Tree belongs to a single character on one simulation thread. Use a new
// Tree for each character sharing the manager.
type Tree struct {
	manager               *manager.Manager
	skillIndex, perkIndex map[string]int
	skills                []skill
	perks                 []perk
	order                 []int
	progress
}

type progress struct {
	xp, spent, ranks []int
	damage, armor    int
}

func (t *Tree) empty() progress {
	return progress{xp: make([]int, len(t.skills)), spent: make([]int, len(t.skills)), ranks: make([]int, len(t.perks))}
}

// Gain awards a positive amount of XP. Excess XP beyond the level cap
// is discarded. Every full level earns one point in this skill only.
func (t *Tree) Gain(id string, xp int) error {
	i, ok := t.skillIndex[id]
	if !ok || xp <= 0 {
		return fmt.Errorf("skills: cannot award %d XP to %q", xp, id)
	}
	s := t.skills[i]
	t.xp[i] += min(xp, s.maxLevel*s.perLevel-t.xp[i])
	return nil
}

// XP reports total XP. XP, Level, Points and Rank return zero for unknown IDs.
func (t *Tree) XP(id string) int {
	if i, ok := t.skillIndex[id]; ok {
		return t.xp[i]
	}
	return 0
}

// Level reports fully earned levels, starting at zero.
func (t *Tree) Level(id string) int {
	if i, ok := t.skillIndex[id]; ok {
		return t.xp[i] / t.skills[i].perLevel
	}
	return 0
}

// Points reports unspent points belonging to this skill.
func (t *Tree) Points(id string) int {
	if i, ok := t.skillIndex[id]; ok {
		return t.xp[i]/t.skills[i].perLevel - t.spent[i]
	}
	return 0
}

// Rank reports the number of ranks learned in a perk.
func (t *Tree) Rank(id string) int {
	if i, ok := t.perkIndex[id]; ok {
		return t.ranks[i]
	}
	return 0
}

// Bonuses returns total additive damage and armor, each capped at MaxBonus.
func (t *Tree) Bonuses() (damage, armor int) { return t.damage, t.armor }

// CanLearn checks the same conditions as Learn without spending points.
func (t *Tree) CanLearn(id string) bool {
	i, ok := t.perkIndex[id]
	return ok && t.check(i, 1) == nil
}

// Learn buys one rank after checking every condition. A failed attempt
// leaves XP, ranks, remaining points and bonuses untouched.
func (t *Tree) Learn(id string) error {
	i, ok := t.perkIndex[id]
	if !ok {
		return fmt.Errorf("skills: unknown perk %q", id)
	}
	return t.buy(i, 1)
}

func (t *Tree) check(i, n int) error {
	p := t.perks[i]
	if n < 1 || n > p.ranks-t.ranks[i] {
		return fmt.Errorf("skills: invalid rank for %q", p.id)
	}
	level := t.xp[p.skill] / t.skills[p.skill].perLevel
	if level < p.level {
		return fmt.Errorf("skills: %s needs level %d in %s", p.id, p.level, t.skills[p.skill].id)
	}
	for _, parent := range p.requires {
		if t.ranks[parent] < 1 {
			return fmt.Errorf("skills: %s requires %s", p.id, t.perks[parent].id)
		}
	}
	if n*p.cost > level-t.spent[p.skill] {
		return fmt.Errorf("skills: insufficient points for %q", p.id)
	}
	return nil
}

func (t *Tree) buy(i, n int) error {
	if err := t.check(i, n); err != nil {
		return err
	}
	p := t.perks[i]
	t.ranks[i] += n
	t.spent[p.skill] += n * p.cost
	t.damage = min(MaxBonus, t.damage+n*p.damage)
	t.armor = min(MaxBonus, t.armor+n*p.armor)
	return nil
}

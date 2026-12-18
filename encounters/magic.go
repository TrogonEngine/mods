package encounters

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/trogonengine/mods/records"
)

const (
	MaxSpells  = 64 // per fighter
	MaxEffects = 16 // active on a single fighter
	Self       = "self"
	Healing    = "healing"
)

// Spell describes one learned spell. Impact is signed HP, independent of armor.
// Effect, if present, starts on a surviving target after the impact.
type Spell struct {
	ID, Name, Target, Effect      string
	Cost, Cooldown, Range, Impact float64
}

// Effect is a timed status. Pulse applies signed HP every Interval seconds.
type Effect struct {
	ID                                       string
	Duration, Pulse, Interval, Damage, Armor float64
	Stun                                     bool
}

type activeEffect struct {
	Effect
	source, spell string
	elapsed       float64
}

type magic struct {
	spells []Spell
	wait   []float64
	active []activeEffect
	regen  float64
}

func number(v records.Entry, key string, fallback float64) float64 {
	if value, ok := v.Fields[key].(float64); ok {
		return value
	}
	return fallback
}

func (s *Simulation) loadMagic(c *records.Catalog) error {
	s.spells = map[string]Spell{}
	s.effects = map[string]Effect{}
	for _, e := range c.List("effect") {
		status := Effect{
			ID: e.ID, Duration: number(e, "duration", 0), Pulse: number(e, "pulse", 0), Interval: number(e, "interval", 0),
			Damage: number(e, "damage", 0), Armor: number(e, "armor", 0), Stun: e.Fields["stun"] == true,
		}
		if (status.Pulse == 0) != (status.Interval == 0) || status.Interval > status.Duration {
			return fmt.Errorf("encounters: %s needs pulse and interval together, with interval <= duration", e.ID)
		}
		if status.Pulse == 0 && status.Damage == 0 && status.Armor == 0 && !status.Stun {
			return fmt.Errorf("encounters: empty effect %s", e.ID)
		}
		s.effects[e.ID] = status
	}
	for _, e := range c.List("spell") {
		sp := Spell{ID: e.ID, Cost: number(e, "cost", 0), Cooldown: number(e, "cooldown", 1), Range: number(e, "range", 8), Impact: number(e, "impact", 0)}
		sp.Target, _ = e.Fields["target"].(string)
		sp.Name, _ = e.Fields["name"].(string)
		sp.Effect, _ = e.Fields["effect"].(string)
		if strings.TrimSpace(sp.Name) == "" || (sp.Target != Self && sp.Target != Enemy && sp.Target != Ally) || (sp.Impact == 0 && sp.Effect == "") {
			return fmt.Errorf("encounters: %s needs a name, self/ally/enemy target and impact or effect", e.ID)
		}
		s.spells[e.ID] = sp
	}
	return nil
}

func (s *Simulation) teach(f *fighter, e records.Entry) error {
	f.MaxMana = number(e, "mana", 100)
	f.Mana = f.MaxMana
	f.regen = number(e, "regen", 1)
	ids, _ := e.Fields["spells"].([]string)
	if len(ids) > MaxSpells {
		return fmt.Errorf("encounters: %s knows more than %d spells", f.ID, MaxSpells)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		sp, ok := s.spells[id]
		if !ok || seen[id] || sp.Cost > f.MaxMana {
			return fmt.Errorf("encounters: %s has a repeated or unusable spell %q", f.ID, id)
		}
		seen[id] = true
		f.spells = append(f.spells, sp)
	}
	f.wait = make([]float64, len(ids))
	f.active = []activeEffect{}
	return nil
}

// Spell returns the authored parameters and remaining cooldown for a known spell.
func (s *Simulation) Spell(caster, id string) (Spell, float64, bool) {
	if i, ok := s.index[caster]; ok {
		f := &s.fighters[i]
		for j, sp := range f.spells {
			if sp.ID == id {
				return sp, f.wait[j], true
			}
		}
	}
	return Spell{}, 0, false
}

// Remaining returns the remaining seconds of a status, or zero if absent.
func (s *Simulation) Remaining(target, id string) float64 {
	if i, ok := s.index[target]; ok {
		for _, a := range s.fighters[i].active {
			if a.ID == id {
				return a.Duration - a.elapsed
			}
		}
	}
	return 0
}

// Dispel removes a status, with no further pulses.
func (s *Simulation) Dispel(target, id string) bool {
	if i, ok := s.index[target]; ok {
		f := &s.fighters[i]
		for j, a := range f.active {
			if a.ID == id {
				f.active = slices.Delete(f.active, j, j+1)
				return true
			}
		}
	}
	return false
}

func (s *Simulation) allowed(a, b *fighter, sp Spell) bool {
	return (sp.Target == Self && a == b) || (sp.Target != Self && a != b && s.Relation(a.Faction, b.Faction) == sp.Target)
}

// Cast checks knowledge, resources, faction, range and the host's sight test
// before spending mana. A second application refreshes the same effect ID.
// Process the returned damage, healing, death and lost events like Step events.
func (s *Simulation) Cast(caster, target, id string, positions map[string]Position, visible func(string, string) bool) ([]Event, error) {
	i, ok := s.index[caster]
	j, found := s.index[target]
	if !ok || !found {
		return nil, fmt.Errorf("encounters: unknown caster or target")
	}
	f, t := &s.fighters[i], &s.fighters[j]
	k := slices.IndexFunc(f.spells, func(sp Spell) bool { return sp.ID == id })
	if k < 0 {
		return nil, fmt.Errorf("encounters: %s does not know %s", caster, id)
	}
	sp := f.spells[k]
	if f.HP == 0 || t.HP == 0 || f.stunned() || f.wait[k] > 0 || sp.Cost > f.Mana || !s.allowed(f, t, sp) {
		return nil, fmt.Errorf("encounters: %s cannot cast %s on %s", caster, id, target)
	}
	from, here := positions[caster]
	to, there := positions[target]
	if !here || !there || !validPosition(from) || !validPosition(to) || distance2(from, to) > sp.Range*sp.Range || (caster != target && visible != nil && !visible(caster, target)) {
		return nil, fmt.Errorf("encounters: %s is out of reach", target)
	}
	slot := slices.IndexFunc(t.active, func(a activeEffect) bool { return a.ID == sp.Effect })
	if sp.Effect != "" && slot < 0 && len(t.active) >= MaxEffects {
		return nil, fmt.Errorf("encounters: too many effects on %s", target)
	}
	f.Mana -= sp.Cost
	f.wait[k] = sp.Cooldown
	events := s.impact(nil, caster, t, sp.Impact)
	if sp.Effect != "" && t.HP > 0 {
		a := activeEffect{Effect: s.effects[sp.Effect], source: caster, spell: id}
		if slot < 0 {
			t.active = append(t.active, a)
		} else {
			t.active[slot] = a
		}
	}
	return events, nil
}

func validPosition(p Position) bool {
	return math.Abs(p.X) <= 1e6 && math.Abs(p.Y) <= 1e6 && math.Abs(p.Z) <= 1e6
}

func (f *fighter) stunned() bool {
	for _, a := range f.active {
		if a.Stun {
			return true
		}
	}
	return false
}

func (f *fighter) power() float64 {
	d := f.damage + float64(f.bonusDamage)
	for _, a := range f.active {
		d += a.Damage
	}
	return max(0, d)
}
func (f *fighter) defense() float64 {
	d := f.armor + float64(f.bonusArmor)
	for _, a := range f.active {
		d += a.Armor
	}
	return max(0, d)
}

func (f *fighter) die() {
	f.Mode, f.Target, f.Cooldown = Dead, "", 0
	f.active = []activeEffect{}
}

func (s *Simulation) impact(events []Event, source string, f *fighter, hp float64) []Event {
	before := f.HP
	f.HP = min(f.MaxHP, max(0, f.HP+hp))
	if f.HP == before {
		return events
	}
	if f.HP > before {
		return append(events, Event{Healing, source, f.ID, f.HP - before})
	}
	events = append(events, Event{Damage, source, f.ID, before - f.HP})
	if f.HP == 0 {
		f.die()
		events = append(events, Event{Death, source, f.ID, before})
		for i := range s.fighters {
			a := &s.fighters[i]
			if a.Target == f.ID {
				a.Target, a.Mode = "", Idle
				events = append(events, Event{Lost, a.ID, f.ID, 0})
			}
		}
	}
	return events
}

// Advance in fighter ID order, then application order. Count interval boundaries
// rather than resetting a timer, including the final pulse on expiry.
func (s *Simulation) advanceMagic(dt float64) []Event {
	var events []Event
	for i := range s.fighters {
		f := &s.fighters[i]
		if f.HP == 0 {
			continue
		}
		f.Mana = min(f.MaxMana, f.Mana+f.regen*dt)
		for j, c := range f.wait {
			f.wait[j] = max(0, c-dt)
			if f.wait[j] < 1e-9 {
				f.wait[j] = 0
			}
		}
		keep := f.active[:0]
		for _, a := range f.active {
			end := min(a.elapsed+dt, a.Duration)
			if a.Interval > 0 {
				n := int((end+1e-9)/a.Interval) - int((a.elapsed+1e-9)/a.Interval)
				for range n {
					events = s.impact(events, a.source, f, a.Pulse)
					if f.HP == 0 {
						break
					}
				}
			}
			if f.HP == 0 {
				break
			}
			if end+1e-9 < a.Duration {
				a.elapsed = end
				keep = append(keep, a)
			}
		}
		if f.HP > 0 {
			f.active = keep
		}
	}
	return events
}

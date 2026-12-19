package encounters

import (
	"fmt"

	"github.com/trogonengine/mods/manager"
)

const (
	Idle   = "idle"
	Chase  = "chase"
	Attack = "attack"
	Dead   = "dead"

	Alert  = "alert"
	Lost   = "lost"
	Damage = "damage"
	Death  = "death"
)

// Position is a point in the game's world, in the same units as sight and attack_range.
type Position struct{ X, Y, Z float64 }

// Status is a detached view of a participant. Cooldown is in seconds.
type Status struct {
	ID, Faction, Target, Mode string
	HP, MaxHP, Cooldown       float64
	Mana, MaxMana             float64
}

// Event is emitted after a simulation step. Actor is the decision maker or
// attacker. Target is the other participant. Amount is the actual health
// lost for Attack, Damage and Death, zero for Alert, Chase and Lost.
type Event struct {
	Kind, Actor, Target string
	Amount              float64
}

// Simulation belongs to one playthrough on one game thread. Fixed record
// data comes from the manager, and world positions are supplied each step.
type Simulation struct {
	manager          *manager.Manager
	factions, index  map[string]int
	friends, enemies [MaxFactions]uint64
	fighters         []fighter
	steps            []intent
	spells           map[string]Spell
	effects          map[string]Effect
}

type fighter struct {
	magic
	Status
	team                                    int
	damage, armor, reach2, sight2, interval float64
	bonusDamage, bonusArmor                 int
}

type intent struct {
	p              Position
	active, strike bool
	victim         int
	fatal          Event
}

// Len counts all combatants, including dead ones, in stable record ID order.
func (s *Simulation) Len() int        { return len(s.fighters) }
func (s *Simulation) At(i int) Status { return s.fighters[i].Status }
func (s *Simulation) Lookup(id string) (Status, bool) {
	if i, ok := s.index[id]; ok {
		return s.At(i), true
	}
	return Status{}, false
}

// SetBonuses replaces both equipment modifiers. Pass zeros to unequip.
func (s *Simulation) SetBonuses(id string, damage, armor int) error {
	i, ok := s.index[id]
	if !ok || damage < 0 || armor < 0 || damage > MaxBonus || armor > MaxBonus {
		return fmt.Errorf("encounters: invalid fighter or equipment for %q", id)
	}
	s.fighters[i].bonusDamage, s.fighters[i].bonusArmor = damage, armor
	return nil
}

// Heal restores a living participant up to its authored health limit.
func (s *Simulation) Heal(id string, amount float64) error {
	i, ok := s.index[id]
	if !ok || s.fighters[i].HP <= 0 || !(amount > 0 && amount <= 1e6) {
		return fmt.Errorf("encounters: cannot heal %q by %g", id, amount)
	}
	f := &s.fighters[i]
	f.HP = min(f.MaxHP, f.HP+amount)
	return nil
}

// Step advances combat for participants whose positions the host supplied.
// Omitted fighters cannot attack or be targeted. Cooldowns still elapse.
// Target selection uses the same snapshot for everyone, even on lethal turns.
func (s *Simulation) Step(dt float64, positions map[string]Position) ([]Event, error) {
	return s.StepVisible(dt, positions, nil)
}

// StepVisible additionally lets the host block sight and attacks through
// walls. visible must be deterministic and must not mutate the simulation.
// It is called only for in-range enemies that could become the next target.
func (s *Simulation) StepVisible(dt float64, positions map[string]Position, visible func(from, to string) bool) ([]Event, error) {
	if !(dt >= 1e-6 && dt <= 1) {
		return nil, fmt.Errorf("encounters: invalid step %g", dt)
	}
	// Validate every participating position before touching playthrough state.
	for i, f := range s.fighters {
		p, present := positions[f.ID]
		if present && !validPosition(p) {
			return nil, fmt.Errorf("encounters: invalid position for %q", f.ID)
		}
		s.steps[i] = intent{p: p, active: present && f.HP > 0}
	}
	events := s.advanceMagic(dt)
	for i, f := range s.fighters {
		s.steps[i].active = s.steps[i].active && f.HP > 0
	}
	for i, f := range s.fighters {
		if f.HP > 0 {
			s.steps[i].victim = s.nearest(i, visible)
		}
	}

	for i := range s.fighters {
		f, step := &s.fighters[i], &s.steps[i]
		if f.HP == 0 {
			continue
		}
		f.Cooldown = max(0, f.Cooldown-dt)
		if f.Cooldown < 1e-9 {
			f.Cooldown = 0
		}
		target, mode := "", Idle
		if j := step.victim; j >= 0 {
			target = s.fighters[j].ID
			mode = Chase
			if distance2(step.p, s.steps[j].p) <= f.reach2 {
				mode = Attack
				if f.Cooldown == 0 {
					step.strike = true
					f.Cooldown = f.interval
				}
			}
		}
		if f.Target != target {
			if f.Target != "" {
				events = append(events, Event{Lost, f.ID, f.Target, 0})
			}
			if target != "" {
				events = append(events, Event{Alert, f.ID, target, 0})
			}
		}
		if mode == Chase && (f.Mode != Chase || f.Target != target) {
			events = append(events, Event{Chase, f.ID, target, 0})
		}
		f.Target, f.Mode = target, mode
	}

	// All strikes selected this turn land. Multiple hits on the same target
	// spend its remaining HP in actor ID order and credit one lethal strike.
	for i, step := range s.steps {
		if !step.strike {
			continue
		}
		attacker, victim := &s.fighters[i], &s.fighters[step.victim]
		hit := attacker.power() - victim.defense()
		amount := min(victim.HP, max(0, hit))
		events = append(events, Event{Attack, attacker.ID, victim.ID, amount})
		if amount > 0 {
			victim.HP -= amount
			events = append(events, Event{Damage, attacker.ID, victim.ID, amount})
			if victim.HP == 0 {
				s.steps[step.victim].fatal = Event{Death, attacker.ID, victim.ID, amount}
			}
		}
	}
	for i := range s.fighters {
		f := &s.fighters[i]
		if fatal := s.steps[i].fatal; fatal.Kind != "" {
			f.die()
			events = append(events, fatal)
		} else if f.Target != "" && s.fighters[s.index[f.Target]].HP == 0 {
			events = append(events, Event{Lost, f.ID, f.Target, 0})
			f.Mode, f.Target = Idle, ""
		}
	}
	return events, nil
}

func distance2(a, b Position) float64 {
	x, y, z := a.X-b.X, a.Y-b.Y, a.Z-b.Z
	return x*x + y*y + z*z
}

func (s *Simulation) nearest(i int, visible func(from, to string) bool) int {
	f := &s.fighters[i]
	if !s.steps[i].active || f.stunned() || f.power() == 0 {
		return -1
	}
	best, limit := -1, f.sight2
	for j := range s.fighters {
		other := &s.fighters[j]
		if !s.steps[j].active || s.enemies[f.team]&(1<<other.team) == 0 {
			continue
		}
		d := distance2(s.steps[i].p, s.steps[j].p)
		// Stable ID iteration breaks exact ties, including at the sight radius.
		if d > limit || (best >= 0 && d == limit) || (visible != nil && !visible(f.ID, other.ID)) {
			continue
		}
		best, limit = j, d
	}
	return best
}

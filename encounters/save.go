package encounters

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/trogonengine/core"
)

// Pointers distinguish zero values from absent or null fields on restore.
type savedEffect struct {
	Source, Spell string
	Elapsed       *float64
}

type savedFighter struct {
	Mana                    *float64
	Wait                    []*float64
	Effects                 []savedEffect
	ID, Mode                string
	Target                  *string
	HP, Cooldown            *float64
	BonusDamage, BonusArmor *int
}

type snapshot struct {
	Fingerprint string
	Fighters    []savedFighter
}

// Save stores combat state. Positions and map state belong to the host.
func (s *Simulation) Save() ([]byte, error) {
	key, err := s.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	snap := snapshot{Fingerprint: key, Fighters: make([]savedFighter, s.Len())}
	for i := range s.fighters {
		f := &s.fighters[i]
		wait := make([]*float64, len(f.wait))
		for j := range wait {
			wait[j] = &f.wait[j]
		}
		list := make([]savedEffect, len(f.active))
		for j, a := range f.active {
			list[j] = savedEffect{a.source, a.spell, &f.active[j].elapsed}
		}
		snap.Fighters[i] = savedFighter{
			Mana: &f.Mana, Wait: wait, Effects: list,
			ID: f.ID, Mode: f.Mode, Target: &f.Target, HP: &f.HP, Cooldown: &f.Cooldown,
			BonusDamage: &f.bonusDamage, BonusArmor: &f.bonusArmor,
		}
	}
	return json.Marshal(snap)
}

// Restore validates the complete roster and its targets before committing.
// Maximum health, faction and other fixed attributes always come from data.
func (s *Simulation) Restore(data []byte) error {
	if len(data) > 8<<20 {
		return errors.New("encounters: snapshot exceeds 8 MiB")
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	key, err := s.manager.Fingerprint()
	if err != nil {
		return err
	}
	if key != snap.Fingerprint || snap.Fighters == nil || len(snap.Fighters) != s.Len() {
		return errors.New("encounters: snapshot does not match active content")
	}
	next := slices.Clone(s.fighters)
	for i, v := range snap.Fighters {
		f := &next[i]
		if v.ID != f.ID || v.Target == nil ||
			v.HP == nil || *v.HP < 0 || *v.HP > f.MaxHP ||
			v.Cooldown == nil || *v.Cooldown < 0 || *v.Cooldown > f.interval ||
			v.BonusDamage == nil || *v.BonusDamage < 0 || *v.BonusDamage > MaxBonus ||
			v.BonusArmor == nil || *v.BonusArmor < 0 || *v.BonusArmor > MaxBonus {
			return fmt.Errorf("encounters: invalid saved state for %q", f.ID)
		}
		f.Mode, f.Target, f.HP, f.Cooldown = v.Mode, *v.Target, *v.HP, *v.Cooldown
		f.bonusDamage, f.bonusArmor = *v.BonusDamage, *v.BonusArmor
		if v.Mana == nil || *v.Mana < 0 || *v.Mana > f.MaxMana || v.Wait == nil || len(v.Wait) != len(f.spells) || v.Effects == nil || len(v.Effects) > MaxEffects || (f.HP == 0 && len(v.Effects) > 0) {
			return fmt.Errorf("encounters: invalid magic state for %s", f.ID)
		}
		f.Mana = *v.Mana
		f.wait = make([]float64, len(v.Wait))
		for j, w := range v.Wait {
			if w == nil || *w < 0 || *w > f.spells[j].Cooldown {
				return fmt.Errorf("encounters: invalid cooldown for %s", f.ID)
			}
			f.wait[j] = *w
		}
		f.active = make([]activeEffect, 0, len(v.Effects))
		seen := map[string]bool{}
		for _, a := range v.Effects {
			sp, _, ok := s.Spell(a.Source, a.Spell)
			effect := s.effects[sp.Effect]
			if !ok || effect.ID == "" || seen[effect.ID] || a.Elapsed == nil || *a.Elapsed < 0 || *a.Elapsed >= effect.Duration || !s.allowed(&next[s.index[a.Source]], f, sp) {
				return fmt.Errorf("encounters: invalid saved effect from %q on %s", a.Spell, f.ID)
			}
			seen[effect.ID] = true
			f.active = append(f.active, activeEffect{effect, a.Source, a.Spell, *a.Elapsed})
		}
	}
	for _, f := range next {
		switch f.Mode {
		case Dead:
			if f.HP == 0 && f.Cooldown == 0 && f.Target == "" {
				continue
			}
		case Idle:
			if f.HP > 0 && f.Target == "" {
				continue
			}
		case Chase, Attack:
			j, ok := s.index[f.Target]
			if ok && f.HP > 0 && next[j].HP > 0 && s.Relation(f.Faction, next[j].Faction) == Enemy &&
				(f.Mode == Chase || f.Cooldown > 0) {
				continue
			}
		}
		return fmt.Errorf("encounters: invalid combat mode or target for %q", f.ID)
	}
	s.fighters = next
	return nil
}

// HashState appends the mutable state of every combatant in stable ID order.
func (s *Simulation) HashState(h *core.StateHasher) {
	h.Int64(int64(s.Len()))
	for _, f := range s.fighters {
		h.String(f.ID)
		h.String(f.Mode)
		h.String(f.Target)
		h.Float64(f.HP)
		h.Float64(f.Mana)
		h.Int64(int64(len(f.wait)))
		for _, w := range f.wait {
			h.Float64(w)
		}
		h.Int64(int64(len(f.active)))
		for _, a := range f.active {
			h.String(a.source)
			h.String(a.spell)
			h.Float64(a.elapsed)
		}
		h.Float64(f.Cooldown)
		h.Int64(int64(f.bonusDamage))
		h.Int64(int64(f.bonusArmor))
	}
}

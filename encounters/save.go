package encounters

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/trogonengine/core"
)

// Pointers distinguish zero values from absent or null fields on restore.
type savedFighter struct {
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
		snap.Fighters[i] = savedFighter{
			ID: f.ID, Mode: f.Mode, Target: &f.Target, HP: &f.HP, Cooldown: &f.Cooldown,
			BonusDamage: &f.bonusDamage, BonusArmor: &f.bonusArmor,
		}
	}
	return json.Marshal(snap)
}

// Restore validates the complete roster and its targets before committing.
// Maximum health, faction and other fixed attributes always come from data.
func (s *Simulation) Restore(data []byte) error {
	if len(data) > 1<<20 {
		return errors.New("encounters: snapshot exceeds 1 MiB")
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
		h.Float64(f.Cooldown)
		h.Int64(int64(f.bonusDamage))
		h.Int64(int64(f.bonusArmor))
	}
}

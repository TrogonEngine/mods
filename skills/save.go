package skills

import (
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/trogonengine/core"
)

// Zero is valid progression, so distinguish it from absent and null entries.
type snapshot struct {
	Fingerprint string          `json:"fingerprint"`
	XP          map[string]*int `json:"xp"`
	Ranks       map[string]*int `json:"ranks"`
}

// Save returns a deterministic, content-bound JSON chunk. Derived levels,
// point balances and bonuses are never taken from a save.
func (t *Tree) Save() ([]byte, error) {
	key, err := t.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	s := snapshot{Fingerprint: key, XP: make(map[string]*int, len(t.skills)), Ranks: make(map[string]*int, len(t.perks))}
	for i, v := range t.skills {
		s.XP[v.id] = &t.xp[i]
	}
	for i, v := range t.perks {
		s.Ranks[v.id] = &t.ranks[i]
	}
	return json.Marshal(s, json.Deterministic(true))
}

// Restore rebuilds a separate character in prerequisite order. It commits
// only after all XP, rank limits, prerequisites and expenses check out.
func (t *Tree) Restore(data []byte) error {
	if len(data) > 1<<20 {
		return errors.New("skills: snapshot exceeds 1 MiB")
	}
	var s snapshot
	if err := json.Unmarshal(data, &s, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	key, err := t.manager.Fingerprint()
	if err != nil {
		return err
	}
	if key != s.Fingerprint || s.XP == nil || s.Ranks == nil || len(s.XP) != len(t.skills) || len(s.Ranks) != len(t.perks) {
		return errors.New("skills: snapshot does not match active content")
	}
	next := *t
	next.progress = t.empty()
	for i, v := range t.skills {
		xp := s.XP[v.id]
		if xp == nil || *xp < 0 || *xp > v.maxLevel*v.perLevel {
			return fmt.Errorf("skills: invalid XP for %q", v.id)
		}
		next.xp[i] = *xp
	}
	for _, i := range t.order {
		p := t.perks[i]
		rank := s.Ranks[p.id]
		if rank == nil {
			return fmt.Errorf("skills: missing rank for %q", p.id)
		}
		if *rank != 0 {
			if err := next.buy(i, *rank); err != nil {
				return err
			}
		}
	}
	t.progress = next.progress
	return nil
}

// HashState appends character progress in stable ID order. Compare the mod
// fingerprint separately when checking a replay or multiplayer peer.
func (t *Tree) HashState(h *core.StateHasher) {
	h.Int64(int64(len(t.skills)))
	for i, s := range t.skills {
		h.String(s.id)
		h.Int64(int64(t.xp[i]))
	}
	h.Int64(int64(len(t.perks)))
	for i, p := range t.perks {
		h.String(p.id)
		h.Int64(int64(t.ranks[i]))
	}
}

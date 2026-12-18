package quests

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/loot"
)

// Pointers distinguish a legitimate zero value from missing or null state.
type savedContainer struct {
	ID      string       `json:"id"`
	Opened  *bool        `json:"opened"`
	Level   *int         `json:"level"`
	Cycle   *uint64      `json:"cycle"`
	Elapsed *float64     `json:"elapsed"`
	Stacks  []loot.Stack `json:"stacks"`
}

type containerSnapshot struct {
	Fingerprint string           `json:"fingerprint"`
	Seed        *uint64          `json:"seed"`
	Boxes       []savedContainer `json:"containers"`
}

// Save stores all containers, including unopened ones. Save the journal
// alongside this snapshot at the same simulation boundary.
func (c *Containers) Save() ([]byte, error) {
	key, err := c.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	snap := containerSnapshot{key, &c.seed, make([]savedContainer, len(c.boxes))}
	for i := range c.boxes {
		b := &c.boxes[i]
		snap.Boxes[i] = savedContainer{b.ID, &b.Opened, &b.Level, &b.cycle, &b.elapsed, b.stacks}
	}
	return json.Marshal(snap)
}

func (v savedContainer) valid(b *chest) bool {
	if v.ID != b.ID || v.Opened == nil || v.Level == nil || v.Cycle == nil || v.Elapsed == nil ||
		v.Stacks == nil || len(v.Stacks) > MaxContainerStacks || *v.Level < 0 || *v.Level > loot.MaxLevel {
		return false
	}
	if !*v.Opened && (*v.Level != 0 || len(v.Stacks) != 0) || b.Restock == 0 && *v.Cycle != 0 {
		return false
	}
	return *v.Elapsed == 0 || (*v.Opened && len(v.Stacks) == 0 && *v.Cycle < math.MaxUint64 &&
		*v.Elapsed > 0 && *v.Elapsed < b.Restock-restockTolerance)
}

// Restore checks the entire snapshot against this world before changing any
// container. Access is checked again on interaction, never required at load.
func (c *Containers) Restore(data []byte) error {
	if len(data) > 8<<20 {
		return errors.New("container save exceeds 8 MiB")
	}
	var snap containerSnapshot
	if err := json.Unmarshal(data, &snap, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	key, err := c.manager.Fingerprint()
	if err != nil {
		return err
	}
	if snap.Fingerprint != key || snap.Seed == nil || *snap.Seed != c.seed || snap.Boxes == nil || len(snap.Boxes) != len(c.boxes) {
		return errors.New("container save does not match world or content")
	}
	total := 0
	for i, v := range snap.Boxes {
		b := &c.boxes[i]
		total += len(v.Stacks)
		if !v.valid(b) || total > MaxStoredStacks {
			return fmt.Errorf("invalid container state for %q", b.ID)
		}
		last := ""
		for _, s := range v.Stacks {
			if _, ok := c.journal.items[s.Item]; !ok || s.Item <= last || s.Count < 1 || s.Count > maxStack {
				return fmt.Errorf("invalid stack in %q", b.ID)
			}
			last = s.Item
		}
	}
	for i, v := range snap.Boxes {
		b := &c.boxes[i]
		b.Opened, b.Level, b.cycle, b.elapsed, b.stacks = *v.Opened, *v.Level, *v.Cycle, *v.Elapsed, v.Stacks
	}
	c.stored = total
	return nil
}

// HashState includes the seed and future roll counters. Hash the journal separately.
func (c *Containers) HashState(h *core.StateHasher) {
	h.Uint64(c.seed)
	h.Int64(int64(len(c.boxes)))
	for _, b := range c.boxes {
		h.String(b.ID)
		h.Bool(b.Opened)
		h.Int64(int64(b.Level))
		h.Uint64(b.cycle)
		h.Float64(b.elapsed)
		h.Int64(int64(len(b.stacks)))
		for _, s := range b.stacks {
			h.String(s.Item)
			h.Int64(int64(s.Count))
		}
	}
}

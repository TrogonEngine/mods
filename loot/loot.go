// Package loot compiles mod records into deterministic weighted item tables.
// The host supplies the item kind and owns inventories and roll counters.
package loot

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/records"
)

const (
	MaxLevel   = 1000
	MaxCount   = 1_000_000 // across all items in one call to Roll
	MaxRolls   = 256
	maxEntries = 16384
	maxTables  = 4096
	maxLinks   = 65536
)

// Schema supplies the loot kinds. Merge it into a schema with an item kind.
func Schema() records.Schema {
	count := records.Field{Type: records.Number, Min: 1, Max: MaxCount, Optional: true}
	return records.Schema{
		"loot_entry": {
			"item":   {Type: records.Ref, Target: "item"},
			"weight": count, "min": count, "max": count,
			"level":      {Type: records.Number, Max: MaxLevel, Optional: true},
			"guaranteed": {Type: records.Flag, Optional: true},
		},
		"loot_table": {
			"entries": {Type: records.Refs, Target: "loot_entry"},
			"rolls":   {Type: records.Number, Min: 1, Max: MaxRolls, Optional: true},
			"unique":  {Type: records.Flag, Optional: true},
		},
	}
}

// Stack is one item's combined award across every draw.
type Stack struct {
	Item  string
	Count int
}

type entry struct {
	item                     string
	weight, low, high, level int
	guaranteed               bool
}

type table struct {
	entries []entry
	rolls   int
	unique  bool
}

// Tables is immutable. Independent callers can share a compiled catalog.
type Tables struct{ byID map[string]table }

// Validate can be used in manager.Options.ValidateContent.
func Validate(c *records.Catalog) error {
	_, err := Compile(c)
	return err
}

// Compile validates integer fields, item references and the worst possible
// combined award before exposing the resolved loadout's tables.
func Compile(c *records.Catalog) (*Tables, error) {
	if c == nil {
		return nil, errors.New("loot: missing catalog")
	}
	schema, required := c.Schema(), Schema()
	for _, kind := range []string{"loot_entry", "loot_table"} {
		for _, name := range slices.Sorted(maps.Keys(required[kind])) {
			if schema[kind][name] != required[kind][name] {
				return nil, fmt.Errorf("loot: missing or incompatible %s.%s", kind, name)
			}
		}
	}
	items, groups := c.List("loot_entry"), c.List("loot_table")
	if len(items) > maxEntries || len(groups) > maxTables {
		return nil, fmt.Errorf("loot: limit of %d entries and %d tables", maxEntries, maxTables)
	}
	entries := make(map[string]entry, len(items))
	for _, e := range items {
		id, _ := e.Fields["item"].(string)
		if item, ok := c.Get(id); !ok || item.Kind != "item" {
			return nil, fmt.Errorf("loot: %s needs an item", e.ID)
		}
		v := entry{item: id, guaranteed: e.Fields["guaranteed"] == true}
		var err error
		if v.weight, err = whole(e, "weight", 1); err != nil {
			return nil, err
		}
		if v.level, err = whole(e, "level", 0); err != nil {
			return nil, err
		}
		if v.low, err = whole(e, "min", 1); err != nil {
			return nil, err
		}
		if v.high, err = whole(e, "max", v.low); err != nil {
			return nil, err
		}
		if v.low > v.high {
			return nil, fmt.Errorf("loot: %s min exceeds max", e.ID)
		}
		entries[e.ID] = v
	}
	t := &Tables{byID: make(map[string]table, len(groups))}
	left := maxLinks
	for _, e := range groups {
		ids, _ := e.Fields["entries"].([]string)
		if len(ids) == 0 || len(ids) > 256 {
			return nil, fmt.Errorf("loot: %s needs 1 to 256 entries", e.ID)
		}
		left -= len(ids)
		if left < 0 {
			return nil, fmt.Errorf("loot: more than %d table entries across tables", maxLinks)
		}
		rolls, err := whole(e, "rolls", 1)
		if err != nil {
			return nil, err
		}
		group := table{rolls: rolls, unique: e.Fields["unique"] == true, entries: make([]entry, 0, len(ids))}
		seen := map[string]bool{}
		for _, id := range ids {
			v, ok := entries[id]
			if seen[id] || !ok {
				return nil, fmt.Errorf("loot: %s repeats or cannot find entry %s", e.ID, id)
			}
			seen[id] = true
			group.entries = append(group.entries, v)
		}
		if group.maximum() > MaxCount {
			return nil, fmt.Errorf("loot: %s could award more than %d items", e.ID, MaxCount)
		}
		t.byID[e.ID] = group
	}
	return t, nil
}

// The catalog normalizes and bounds the numbers. All fit into a 32-bit int.
func whole(e records.Entry, name string, fallback int) (int, error) {
	n, ok := e.Fields[name].(float64)
	if !ok {
		return fallback, nil
	}
	if n != float64(int(n)) {
		return 0, fmt.Errorf("loot: %s.%s must be a whole number", e.ID, name)
	}
	return int(n), nil
}

func (t table) maximum() int {
	// At MaxLevel all entries can drop. With replacement even the rarest
	// entry could win every draw. Without replacement take the largest k.
	high := make([]int, 0, len(t.entries))
	total := 0
	for _, e := range t.entries {
		if e.guaranteed {
			total += e.high
		} else {
			high = append(high, e.high)
		}
	}
	if len(high) == 0 {
		return total
	}
	if !t.unique {
		return total + slices.Max(high)*t.rolls
	}
	slices.Sort(high)
	for _, n := range high[max(0, len(high)-t.rolls):] {
		total += n
	}
	return total
}

// Seed derives an independent roll key for a stable source, such as
// "chest/village:hall", and its opening, respawn or death number.
func Seed(world uint64, source string, cycle uint64) uint64 {
	h := core.NewStateHasher(world)
	h.String("trogon.mods.loot")
	h.String(source)
	h.Uint64(cycle)
	return h.Sum64()
}

// Roll returns merged stacks in item ID order. Eligible guaranteed entries
// pay once, outside the weighted draws. Unique tables remove the selected
// entry after a draw, retaining the order of all remaining entries.
func (t *Tables) Roll(id string, level int, seed uint64) ([]Stack, error) {
	if t == nil {
		return nil, errors.New("loot: missing tables")
	}
	group, ok := t.byID[id]
	if !ok {
		return nil, fmt.Errorf("loot: unknown table %q", id)
	}
	if level < 0 || level > MaxLevel {
		return nil, fmt.Errorf("loot: expected level 0 to %d", MaxLevel)
	}
	// Use a separate stream for guaranteed counts so unlocking a quest
	// reward leaves the weighted draws for the same seed unchanged.
	key := core.SystemKey(id)
	rng := core.NewRand(seed, 0, key, uuid.UUID{})
	grants := core.NewRand(seed, 1, key, uuid.UUID{})
	counts := map[string]int{}
	// Working storage is private to this call. Even at 256 maximum weights
	// the ticket total fits in a signed 32-bit int.
	active := make([]entry, 0, len(group.entries))
	total := 0
	for _, e := range group.entries {
		if e.level > level {
			continue
		}
		if e.guaranteed {
			counts[e.item] += e.low + grants.IntN(e.high-e.low+1)
		} else {
			active = append(active, e)
			total += e.weight
		}
	}
	for range group.rolls {
		if total == 0 {
			break
		}
		ticket := rng.IntN(total)
		for i, e := range active {
			if ticket >= e.weight {
				ticket -= e.weight
				continue
			}
			counts[e.item] += e.low + rng.IntN(e.high-e.low+1)
			if group.unique {
				active = slices.Delete(active, i, i+1)
				total -= e.weight
			}
			break
		}
	}
	out := make([]Stack, 0, len(counts))
	for _, item := range slices.Sorted(maps.Keys(counts)) {
		out = append(out, Stack{item, counts[item]})
	}
	return out, nil
}

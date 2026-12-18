package quests

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/trogonengine/mods/loot"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	MaxContainers      = 1024
	MaxContainerStacks = loot.MaxRolls
	MaxStoredStacks    = 32768
	restockTolerance   = 1e-9
)

// ContainerSchema adds storage to a game that exposes Schema and loot.Schema.
func ContainerSchema() records.Schema {
	return records.Schema{"container": {
		"name":      {Type: records.Text},
		"location":  {Type: records.Ref, Target: "location"},
		"table":     {Type: records.Ref, Target: "loot_table"},
		"key":       {Type: records.Ref, Target: "item", Optional: true},
		"completed": {Type: records.Ref, Target: "quest", Optional: true},
		"restock":   {Type: records.Number, Max: maxSeconds, Optional: true},
	}}
}

// Container describes a location-bound inventory. Level records the first
// successful roll of this cycle while Opened is true. Restock is in seconds.
type Container struct {
	ID, Name, Location, Table, Key, Completed string
	Restock                                   float64
	Opened                                    bool
	Level                                     int
}

type chest struct {
	Container
	cycle   uint64
	elapsed float64
	stacks  []loot.Stack // unique item IDs in ascending order
}

// Containers belongs to one world and journal on a single game thread.
// The game decides which locations are reachable before each interaction.
type Containers struct {
	manager *manager.Manager
	journal *Journal
	tables  *loot.Tables
	seed    uint64
	boxes   []chest
	index   map[string]int
	stored  int
}

// ValidateContainers checks the container catalog and all loot tables.
// Combine this with Validate in manager.Options.ValidateContent.
func ValidateContainers(c *records.Catalog) error {
	_, err := compileContainers(c)
	return err
}

func NewContainers(m *manager.Manager, j *Journal, seed uint64) (*Containers, error) {
	if m == nil || j == nil || j.manager != m || j.session == nil {
		return nil, errors.New("containers need a journal from the same manager")
	}
	out, err := compileContainers(m.Records())
	if err != nil {
		return nil, err
	}
	out.manager, out.journal, out.seed = m, j, seed
	return out, nil
}

func compileContainers(c *records.Catalog) (*Containers, error) {
	if c == nil {
		return nil, errors.New("missing container catalog")
	}
	fields, want := c.Schema()["container"], ContainerSchema()["container"]
	for _, key := range slices.Sorted(maps.Keys(want)) {
		if fields[key] != want[key] {
			return nil, fmt.Errorf("unexpected container field %q", key)
		}
	}
	tables, err := loot.Compile(c)
	if err != nil {
		return nil, err
	}
	entries := c.List("container")
	if len(entries) > MaxContainers {
		return nil, fmt.Errorf("more than %d containers", MaxContainers)
	}
	out := &Containers{tables: tables, index: make(map[string]int, len(entries)), boxes: make([]chest, len(entries))}
	for i, e := range entries {
		field := func(key string) string { s, _ := e.Fields[key].(string); return s }
		b := Container{ID: e.ID, Name: field("name"), Location: field("location"), Table: field("table"), Key: field("key"), Completed: field("completed")}
		b.Restock, _ = e.Fields["restock"].(float64)
		if strings.TrimSpace(b.Name) == "" || b.Table == "" || b.Location == "" {
			return nil, fmt.Errorf("%s: container needs a name, location and loot table", e.ID)
		}
		if b.Restock > 0 && b.Restock < .01 {
			return nil, fmt.Errorf("%s: restock must be zero or at least 0.01 seconds", e.ID)
		}
		out.boxes[i].Container = b
		out.index[e.ID] = i
	}
	return out, nil
}

// Tables exposes immutable rolls for other sources such as NPC drops.
func (c *Containers) Tables() *loot.Tables { return c.tables }

// List returns detached metadata in stable container ID order.
func (c *Containers) List() []Container {
	out := make([]Container, len(c.boxes))
	for i := range c.boxes {
		out[i] = c.boxes[i].Container
	}
	return out
}

func (c *Containers) Get(id string) (Container, bool) {
	i, ok := c.index[id]
	if !ok {
		return Container{}, false
	}
	return c.boxes[i].Container, true
}

func (c *Containers) access(id string, opening bool) (*chest, error) {
	i, ok := c.index[id]
	if !ok {
		return nil, fmt.Errorf("unknown container %q", id)
	}
	b := &c.boxes[i]
	if !opening && !b.Opened {
		return nil, fmt.Errorf("open %q first", id)
	}
	if b.Key != "" && c.journal.Count(b.Key) < 1 {
		return nil, fmt.Errorf("%s: missing key %q", id, b.Key)
	}
	if b.Completed != "" {
		if p, _ := c.journal.Status(b.Completed); !p.Complete {
			return nil, fmt.Errorf("%s: complete %q first", id, b.Completed)
		}
	}
	return b, nil
}

// Open returns detached stacks. A box rolls only on the first successful
// open of a cycle, even if the eligible set is empty or the player's level changes.
func (c *Containers) Open(id string, level int) ([]loot.Stack, error) {
	b, err := c.access(id, true)
	if err != nil {
		return nil, err
	}
	if level < 0 || level > loot.MaxLevel {
		return nil, fmt.Errorf("expected level 0 to %d", loot.MaxLevel)
	}
	if !b.Opened {
		stacks, err := c.tables.Roll(b.Table, level, loot.Seed(c.seed, "chest/"+id, b.cycle))
		if err != nil {
			return nil, err
		}
		if len(stacks) > MaxContainerStacks || c.stored+len(stacks) > MaxStoredStacks {
			return nil, errors.New("container storage budget exceeded")
		}
		b.stacks, b.Opened, b.Level = stacks, true, level
		c.stored += len(stacks)
	}
	return slices.Clone(b.stacks), nil
}

// GiveStacks grants a complete drop or nothing. Repeated IDs are combined
// for capacity checks. The caller retains ownership of the input.
func (j *Journal) GiveStacks(stacks []loot.Stack) error {
	if len(stacks) > loot.MaxRolls {
		return fmt.Errorf("expected at most %d stacks", loot.MaxRolls)
	}
	totals := make(map[string]int, len(stacks))
	for _, v := range stacks {
		if _, ok := j.items[v.Item]; !ok || v.Count < 1 || v.Count > maxStack-j.Count(v.Item)-totals[v.Item] {
			return fmt.Errorf("cannot give %d of %q", v.Count, v.Item)
		}
		totals[v.Item] += v.Count
	}
	for _, v := range stacks {
		j.inventory[v.Item] += v.Count
	}
	return nil
}

// TakeAll rechecks the lock and every destination stack before moving
// anything. Returned stacks belong to the caller.
func (c *Containers) TakeAll(id string) ([]loot.Stack, error) {
	b, err := c.access(id, false)
	if err != nil {
		return nil, err
	}
	if err := c.journal.GiveStacks(b.stacks); err != nil {
		return nil, err
	}
	out := b.stacks
	c.stored -= len(out)
	b.stacks = []loot.Stack{}
	return out, nil
}

func (b *chest) find(item string) (int, bool) {
	return slices.BinarySearchFunc(b.stacks, item, func(v loot.Stack, id string) int { return cmp.Compare(v.Item, id) })
}

// Take moves units from an opened container to the journal.
func (c *Containers) Take(id, item string, n int) error {
	b, err := c.access(id, false)
	if err != nil {
		return err
	}
	i, ok := b.find(item)
	if !ok || n < 1 || n > b.stacks[i].Count {
		return fmt.Errorf("%s: insufficient %q", id, item)
	}
	if err := c.journal.Give(item, n); err != nil {
		return err
	}
	b.stacks[i].Count -= n
	if b.stacks[i].Count == 0 {
		b.stacks = slices.Delete(b.stacks, i, i+1)
		c.stored--
	}
	return nil
}

// Put deposits unequipped units. A container cannot lock away the last
// copy of its own key. Deposits reset the empty-container restock clock.
func (c *Containers) Put(id, item string, n int) error {
	b, err := c.access(id, false)
	if err != nil {
		return err
	}
	i, exists := b.find(item)
	if n < 1 || n > maxStack || exists && n > maxStack-b.stacks[i].Count {
		return fmt.Errorf("%s: invalid stack size for %q", id, item)
	}
	if !exists && (len(b.stacks) >= MaxContainerStacks || c.stored >= MaxStoredStacks) {
		return errors.New("container storage budget exceeded")
	}
	if item == b.Key && n >= c.journal.Count(item) {
		return fmt.Errorf("%s: keep one key", id)
	}
	if err := c.journal.Take(item, n); err != nil {
		return err
	}
	if exists {
		b.stacks[i].Count += n
	} else {
		b.stacks = slices.Insert(b.stacks, i, loot.Stack{Item: item, Count: n})
		c.stored++
	}
	b.elapsed = 0
	return nil
}

// Step advances empty opened containers only. One full interval makes
// the next Open eligible for a new roll. Untouched contents never expire.
func (c *Containers) Step(dt float64) error {
	if !(dt >= 0 && dt <= maxSeconds) {
		return fmt.Errorf("invalid container step %g", dt)
	}
	if dt == 0 {
		return nil
	}
	for i := range c.boxes {
		b := &c.boxes[i]
		if !b.Opened || b.Restock == 0 || len(b.stacks) != 0 || b.cycle == math.MaxUint64 {
			continue
		}
		b.elapsed += dt
		if b.elapsed >= b.Restock-restockTolerance {
			b.cycle++
			b.Opened, b.Level, b.elapsed = false, 0, 0
		}
	}
	return nil
}

package quests_test

import (
	"bytes"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/loot"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/quests"
	"github.com/trogonengine/mods/records"
)

const (
	boxID  = "@game:crate"
	lockID = "@game:vault"
	keyID  = "@game:key"
)

func storageBase() *records.Definition {
	d := marketBase()
	maps.Copy(d.Schema, loot.Schema())
	maps.Copy(d.Schema, quests.ContainerSchema())
	d.Base = append(d.Base,
		records.Record{ID: keyID, Kind: "item", Fields: map[string]any{"name": "Key", "value": 0}},
		records.Record{ID: "@game:errand", Kind: "quest", Fields: map[string]any{"title": "Errand", "giver": "@game:trader", "route": []string{"@game:port"}, "reward": keyID}},
		records.Record{ID: "@game:grant", Kind: "loot_entry", Fields: map[string]any{"item": coin, "min": 3, "guaranteed": true}},
		records.Record{ID: "@game:gear", Kind: "loot_entry", Fields: map[string]any{"item": blade, "level": 2}},
		records.Record{ID: "@game:treasure", Kind: "loot_table", Fields: map[string]any{"entries": []string{"@game:grant", "@game:gear"}}},
		records.Record{ID: boxID, Kind: "container", Fields: map[string]any{"name": "Crate", "location": "@game:port", "table": "@game:treasure", "restock": 5}},
		records.Record{ID: lockID, Kind: "container", Fields: map[string]any{"name": "Vault", "location": "@game:port", "table": "@game:treasure", "key": keyID, "completed": "@game:errand"}},
	)
	return d
}

func storage(t *testing.T, d *records.Definition) (*manager.Manager, *quests.Journal, *quests.Containers) {
	t.Helper()
	m, err := manager.Base(manager.Options{Content: d, ValidateContent: quests.ValidateContainers})
	check(t, err)
	t.Cleanup(func() { m.Close() })
	j, err := quests.New(m)
	check(t, err)
	c, err := quests.NewContainers(m, j, 123)
	check(t, err)
	return m, j, c
}

func storageHash(c *quests.Containers) uint64 {
	h := core.NewStateHasher(0)
	c.HashState(&h)
	return h.Sum64()
}

func storageSave(t *testing.T, c *quests.Containers) []byte {
	t.Helper()
	data, err := c.Save()
	check(t, err)
	return data
}

func unlock(t *testing.T, j *quests.Journal) {
	t.Helper()
	_, _, err := j.Talk("@game:trader")
	check(t, err)
	j.Visit("@game:port")
	_, _, err = j.Talk("@game:trader")
	check(t, err)
}

func TestContainerGates(t *testing.T) {
	_, j, c := storage(t, storageBase())
	before := storageHash(c)
	for _, level := range []int{-1, loot.MaxLevel + 1} {
		if _, err := c.Open(boxID, level); err == nil {
			t.Fatal("invalid level")
		}
	}
	if _, err := c.Open("unknown", 0); err == nil {
		t.Fatal("unknown box")
	}
	if _, ok := c.Get("unknown"); ok {
		t.Fatal("unknown box")
	}
	check(t, j.Give(keyID, 1))
	if _, err := c.Open(lockID, 0); err == nil {
		t.Fatal("quest gate")
	}
	check(t, j.Take(keyID, 1))
	unlock(t, j)
	if _, err := c.TakeAll(lockID); err == nil || c.Take(lockID, coin, 1) == nil || c.Put(lockID, keyID, 1) == nil || storageHash(c) != before {
		t.Fatal("unopened transfer")
	}
	got, err := c.Open(lockID, 1)
	check(t, err)
	if !slices.Equal(got, []loot.Stack{{Item: coin, Count: 3}}) || j.Count(keyID) != 1 || c.Put(lockID, keyID, 1) == nil {
		t.Fatal("last key consumed", got)
	}
	list := c.List()
	if len(list) != 2 || list[1].Location != "@game:port" || list[1].Name != "Vault" {
		t.Fatal(list)
	}
	list[1].Level = 5
	got[0].Count = 99
	v, _ := c.Get(lockID)
	if !v.Opened || v.Level != 1 {
		t.Fatal(v)
	}
	before = storageHash(c)
	check(t, j.Take(keyID, 1))
	check(t, j.Give(coin, 2))
	if _, err := c.Open(lockID, 5); err == nil {
		t.Fatal("missing key")
	}
	if _, err := c.TakeAll(lockID); err == nil || c.Take(lockID, coin, 1) == nil || c.Put(lockID, coin, 1) == nil || storageHash(c) != before {
		t.Fatal("lost key bypassed")
	}
	check(t, j.Give(keyID, 2))
	check(t, c.Put(lockID, keyID, 1))
	got, err = c.TakeAll(lockID)
	check(t, err)
	if !slices.Equal(got, []loot.Stack{{Item: coin, Count: 3}, {Item: keyID, Count: 1}}) || j.Count(keyID) != 2 {
		t.Fatal("mutated contents", got)
	}
	check(t, c.Step(1000))
	got, err = c.Open(lockID, 9)
	check(t, err)
	if len(got) > 0 {
		t.Fatal("restocked without interval", got)
	}
}

func TestContainerAtomicTransfers(t *testing.T) {
	_, j, c := storage(t, storageBase())
	check(t, j.Give(coin, 999999))
	first, err := c.Open(boxID, 2)
	check(t, err)
	ch, jh := storageHash(c), hash(j)
	if _, err := c.TakeAll(boxID); err == nil || c.Take(boxID, coin, 2) == nil || ch != storageHash(c) || jh != hash(j) {
		t.Fatal("partial transfer")
	}
	got, err := c.Open(boxID, 1)
	check(t, err)
	if !slices.Equal(first, got) || len(got) != 2 {
		t.Fatal("rerolled", got)
	}
	if b, _ := c.Get(boxID); b.Level != 2 {
		t.Fatal(b)
	}
	for _, n := range []int{0, -1, math.MaxInt} {
		if c.Take(boxID, coin, n) == nil || c.Put(boxID, coin, n) == nil {
			t.Fatal("invalid quantity", n)
		}
	}
	if c.Put(boxID, coin, 999998) == nil || c.Take(boxID, coin, 4) == nil || c.Take(boxID, keyID, 1) == nil || c.Put(boxID, "bad", 1) == nil || ch != storageHash(c) || jh != hash(j) {
		t.Fatal("changed on rejection")
	}
	check(t, j.Take(coin, 2))
	check(t, c.Take(boxID, blade, 1))
	check(t, j.Equip(blade))
	if c.Put(boxID, blade, 1) == nil {
		t.Fatal("spent equipped gear")
	}
	check(t, j.Give(blade, 1))
	check(t, c.Put(boxID, blade, 1))
	check(t, c.Take(boxID, coin, 1))
	check(t, c.Put(boxID, coin, 1))
	got, err = c.TakeAll(boxID)
	check(t, err)
	if !slices.Equal(first, got) || j.Count(coin) != 1000000 || j.Count(blade) != 2 || j.Available(blade) != 1 {
		t.Fatal(got, j.Inventory())
	}
}

func TestJournalGiveStacks(t *testing.T) {
	_, j, _ := storage(t, storageBase())
	check(t, j.GiveStacks(nil))
	check(t, j.GiveStacks([]loot.Stack{{Item: coin, Count: 1}, {Item: coin, Count: 2}}))
	if j.Count(coin) != 3 {
		t.Fatal(j.Inventory())
	}
	before := hash(j)
	for _, bad := range []loot.Stack{{Item: "bad", Count: 1}, {Item: blade}, {Item: coin, Count: -1}, {Item: coin, Count: math.MaxInt}, {Item: coin, Count: 999997}} {
		if j.GiveStacks([]loot.Stack{{Item: blade, Count: 1}, {Item: coin, Count: 1}, bad}) == nil || hash(j) != before {
			t.Fatal("partial drop", bad)
		}
	}
	large := slices.Repeat([]loot.Stack{{Item: coin, Count: 1}}, loot.MaxRolls+1)
	if j.GiveStacks(large) == nil || hash(j) != before {
		t.Fatal("oversize drop")
	}
}

func TestContainerRestockAndReplay(t *testing.T) {
	d := storageBase()
	for _, r := range d.Base {
		if r.ID == "@game:grant" {
			r.Fields["level"] = 2
			r.Fields["max"] = 100
		}
	}
	m, j, c := storage(t, d)
	empty, err := c.Open(boxID, 0)
	check(t, err)
	if len(empty) != 0 {
		t.Fatal(empty)
	}
	check(t, c.Step(4))
	check(t, j.Give(coin, 2))
	check(t, c.Put(boxID, coin, 2))
	check(t, c.Step(300))
	check(t, c.Take(boxID, coin, 2))
	check(t, c.Step(4))
	saved := storageSave(t, c)
	other, err := quests.NewContainers(m, j, 123)
	check(t, err)
	check(t, other.Restore(saved))
	if storageHash(other) != storageHash(c) || !bytes.Equal(saved, storageSave(t, other)) {
		t.Fatal("restore diverged")
	}
	for _, world := range []*quests.Containers{c, other} {
		before := storageHash(world)
		for _, dt := range []float64{-1, 1e15, math.NaN(), math.Inf(1)} {
			if world.Step(dt) == nil || before != storageHash(world) {
				t.Fatal("bad step", dt)
			}
		}
		check(t, world.Step(0))
		empty, err = world.Open(boxID, 7)
		check(t, err)
		if len(empty) > 0 || before != storageHash(world) {
			t.Fatal("early restock")
		}
		check(t, world.Step(100))
		if b, _ := world.Get(boxID); b.Opened || b.Level != 0 {
			t.Fatal(b)
		}
		got, err := world.Open(boxID, 7)
		check(t, err)
		want, err := world.Tables().Roll("@game:treasure", 7, loot.Seed(123, "chest/"+boxID, 1))
		check(t, err)
		if len(got) != 2 || !slices.Equal(got, want) {
			t.Fatal(got, want)
		}
	}
	if storageHash(other) != storageHash(c) {
		t.Fatal("future roll diverged")
	}
}

func TestContainerCrossMod(t *testing.T) {
	o := manager.Options{Dir: t.TempDir(), Content: storageBase(), ValidateContent: quests.ValidateContainers}
	writeMod := func(id, manifest, recordsJSON string) {
		path := filepath.Join(o.Dir, id)
		check(t, os.MkdirAll(path, 0755))
		check(t, os.WriteFile(filepath.Join(path, "mod.json"), []byte(manifest), 0644))
		check(t, os.WriteFile(filepath.Join(path, "records.json"), []byte(recordsJSON), 0644))
	}
	writeMod("pier", `{"id":"pier"}`, `{"records":[
		{"kind":"loot_table","id":"pier:stash","fields":{"entries":["@game:grant"]}},
		{"kind":"container","id":"pier:box","fields":{"name":"Box","location":"@game:port","table":"pier:stash"}}
	]}`)
	for _, restock := range []string{"2", "0.001"} {
		writeMod("patch", `{"id":"patch","requires":["pier"]}`, fmt.Sprintf(`{"records":[{"kind":"container","id":"pier:box","fields":{"restock":%s}}]}`, restock))
		m, err := manager.Open(o)
		check(t, err)
		t.Cleanup(func() { m.Close() })
		j, err := quests.New(m)
		check(t, err)
		c, err := quests.NewContainers(m, j, 123)
		check(t, err)
		b, ok := c.Get("pier:box")
		if !ok || b.Table != "pier:stash" {
			t.Fatal(b, m.List())
		}
		if restock == "2" {
			check(t, m.Verify())
			if b.Restock != 2 {
				t.Fatal(b)
			}
		} else if m.Verify() == nil || b.Restock != 0 {
			t.Fatal("failed patch leaked", b)
		}
		got, err := c.Open(b.ID, 0)
		check(t, err)
		if !slices.Equal(got, []loot.Stack{{Item: coin, Count: 3}}) {
			t.Fatal(got)
		}
	}
}

func TestContainerRestoreAtomic(t *testing.T) {
	m, j, c := storage(t, storageBase())
	unlock(t, j)
	_, err := c.Open(boxID, 1)
	check(t, err)
	_, err = c.Open(lockID, 2)
	check(t, err)
	check(t, j.Take(keyID, 1))
	data := storageSave(t, c)
	other, err := quests.NewContainers(m, j, 123)
	check(t, err)
	before := storageHash(other)
	for _, change := range [][2]string{
		{`"seed":123`, `"seed":null`},
		{`"seed":123`, `"seed":123,"seed":123`},
		{`"seed":123`, `"seed":123,"other":1`},
		{lockID, boxID},
		{`"level":2`, `"level":1001`},
		{`"level":2`, `"level":null`},
		{`"opened":true,"level":2`, `"opened":false,"level":2`},
		{`"cycle":0`, `"cycle":1`}, // permanent vault
		{`"elapsed":0`, `"elapsed":1`},
		{`"Count":3`, `"Count":1000001`},
		{blade, "@game:unknown"},
		{blade, coin},
		{blade, keyID}, // valid item but breaks sorted order
	} {
		bad := bytes.ReplaceAll(data, []byte(change[0]), []byte(change[1]))
		if bytes.Equal(data, bad) || other.Restore(bad) == nil || storageHash(other) != before {
			t.Fatal("accepted or partially applied", change, string(data))
		}
	}
	if other.Restore(make([]byte, 8<<20+1)) == nil {
		t.Fatal("oversize save")
	}
	check(t, other.Restore(data))
	if storageHash(other) != storageHash(c) || j.Count(keyID) != 0 {
		t.Fatal("restore with lost key")
	}
	if _, err := other.TakeAll(lockID); err == nil {
		t.Fatal("restored without lock")
	}
	wrongSeed, err := quests.NewContainers(m, j, 124)
	check(t, err)
	if wrongSeed.Restore(data) == nil || storageHash(wrongSeed) == before {
		t.Fatal("seed not bound")
	}
	d := storageBase()
	d.Base[0].Fields["name"] = "Moved"
	_, j2, incompatible := storage(t, d)
	if incompatible.Restore(data) == nil {
		t.Fatal("wrong content")
	}
	for _, invalid := range []*quests.Journal{nil, new(quests.Journal), j2} {
		if _, err := quests.NewContainers(m, invalid, 123); err == nil {
			t.Fatal("invalid journal")
		}
	}
	if _, err := quests.NewContainers(nil, j, 123); err == nil {
		t.Fatal("missing manager")
	}
}

func TestContainerValidation(t *testing.T) {
	if quests.ValidateContainers(nil) == nil {
		t.Fatal("nil catalog")
	}
	fields := func(d *records.Definition, id string) map[string]any {
		for _, r := range d.Base {
			if r.ID == id {
				return r.Fields
			}
		}
		t.Fatalf("missing fixture %q", id)
		return nil
	}
	for _, change := range []func(*records.Definition){
		func(d *records.Definition) { fields(d, lockID)["name"] = " \t " },
		func(d *records.Definition) { fields(d, lockID)["restock"] = 0.001 },
		func(d *records.Definition) { fields(d, "@game:grant")["max"] = 1 },
		func(d *records.Definition) {
			delete(d.Schema["container"], "key")
			delete(fields(d, lockID), "key")
		},
		func(d *records.Definition) {
			for i := range quests.MaxContainers - 1 {
				d.Base = append(d.Base, records.Record{ID: fmt.Sprintf("@game:extra%d", i), Kind: "container", Fields: map[string]any{"name": "Chest", "location": "@game:port", "table": "@game:treasure"}})
			}
		},
	} {
		d := storageBase()
		change(d)
		cat, err := records.New(*d)
		check(t, err)
		if quests.ValidateContainers(cat) == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
}

func TestContainerCapacity(t *testing.T) {
	d := storageBase()
	var entries []string
	for i := range quests.MaxContainerStacks {
		item, entry := fmt.Sprintf("@game:token%d", i), fmt.Sprintf("@game:grant%d", i)
		d.Base = append(d.Base,
			records.Record{ID: item, Kind: "item", Fields: map[string]any{"name": "Token", "value": 1}},
			records.Record{ID: entry, Kind: "loot_entry", Fields: map[string]any{"item": item, "guaranteed": true}},
		)
		entries = append(entries, entry)
	}
	d.Base = append(d.Base, records.Record{ID: "@game:all", Kind: "loot_table", Fields: map[string]any{"entries": entries}})
	const groups = quests.MaxStoredStacks / quests.MaxContainerStacks
	for i := range groups {
		d.Base = append(d.Base, records.Record{ID: fmt.Sprintf("@game:full%d", i), Kind: "container", Fields: map[string]any{"name": "Chest", "location": "@game:port", "table": "@game:all"}})
	}
	_, j, c := storage(t, d)
	check(t, j.Give(coin, 2))
	for i := range groups {
		got, err := c.Open(fmt.Sprintf("@game:full%d", i), 0)
		check(t, err)
		if len(got) != quests.MaxContainerStacks {
			t.Fatal(len(got))
		}
		if i == 0 && c.Put("@game:full0", coin, 1) == nil {
			t.Fatal("per-box limit")
		}
	}
	check(t, c.Restore(storageSave(t, c)))
	if _, err := c.Open(boxID, 0); err == nil {
		t.Fatal("global limit")
	}
	if v, _ := c.Get(boxID); v.Opened {
		t.Fatal("opened an unpopulated chest")
	}
	check(t, c.Take("@game:full0", "@game:token0", 1))
	_, err := c.Open(boxID, 0)
	check(t, err)
	if c.Put("@game:full0", coin, 1) == nil || j.Count(coin) != 2 {
		t.Fatal("lost deposit when full")
	}
	check(t, c.Put(boxID, coin, 1)) // merges without using another slot
}

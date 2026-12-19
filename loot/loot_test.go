package loot_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/trogonengine/mods/loot"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const chest = `{"records":[
	{"kind":"loot_table","id":"port:chest","fields":{"entries":["port:key","port:coin","port:fruit"]}},
	{"kind":"loot_entry","id":"port:key","fields":{"item":"@game:ring","level":2,"guaranteed":true}},
	{"kind":"loot_entry","id":"port:coin","fields":{"item":"@game:coin","min":2,"max":5,"weight":3}},
	{"kind":"loot_entry","id":"port:fruit","fields":{"item":"@game:apple"}},
	{"kind":"loot_table","id":"port:treasure","fields":{"entries":["port:key"]}}
]}`

func definition() records.Definition {
	schema := records.Schema{"item": {"name": {Type: records.Text}}}
	maps.Copy(schema, loot.Schema())
	d := records.Definition{Schema: schema}
	for _, id := range []string{"coin", "apple", "ring"} {
		d.Base = append(d.Base, records.Record{ID: "@game:" + id, Kind: "item", Fields: map[string]any{"name": id}})
	}
	return d
}

func tables(src string) (*loot.Tables, error) {
	c, err := records.New(definition())
	if err != nil {
		return nil, err
	}
	c, _, err = c.Apply("port", nil, []byte(src), false)
	if err != nil {
		return nil, err
	}
	return loot.Compile(c)
}

func TestLeveledDrops(t *testing.T) {
	tables, err := tables(chest)
	if err != nil {
		t.Fatal(err)
	}
	coins := 0
	seen := map[int]bool{}
	for cycle := range uint64(1024) {
		seed := loot.Seed(567, "chest/port:dock", cycle)
		low, err := tables.Roll("port:chest", 1, seed)
		if err != nil || len(low) != 1 {
			t.Fatal(low, err)
		}
		high, err := tables.Roll("port:chest", 2, seed)
		if err != nil || len(high) != 2 || high[0] != low[0] || high[1] != (loot.Stack{Item: "@game:ring", Count: 1}) {
			t.Fatal("guaranteed drop replaced the weighted result", high, low, err)
		}
		switch v := low[0]; v.Item {
		case "@game:coin":
			coins++
			seen[v.Count] = true
			if v.Count < 2 || v.Count > 5 {
				t.Fatal(v)
			}
		case "@game:apple":
			if v.Count != 1 {
				t.Fatal(v)
			}
		default:
			t.Fatal(v)
		}
	}
	// The inputs above are fixed. A 3:1 weight should strongly favor coins.
	if coins < 690 || coins > 840 || len(seen) != 4 {
		t.Fatal("weights or inclusive count range", coins, seen)
	}
	if got, err := tables.Roll("port:treasure", 0, 1); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if got, err := tables.Roll("port:treasure", loot.MaxLevel, 1); err != nil || !slices.Equal(got, []loot.Stack{{Item: "@game:ring", Count: 1}}) {
		t.Fatal(got, err)
	}
	for _, level := range []int{-1, loot.MaxLevel + 1} {
		if _, err := tables.Roll("port:chest", level, 0); err == nil {
			t.Fatal(level)
		}
	}
	if _, err := tables.Roll("unknown", 1, 0); err == nil {
		t.Fatal("accepted unknown table")
	}
}

func TestRepeatableIndependentSources(t *testing.T) {
	seed := loot.Seed(42, "drop/port:captain", 0)
	if seed == loot.Seed(42, "drop/port:captain", 1) || seed == loot.Seed(43, "drop/port:captain", 0) || seed == loot.Seed(42, "chest/port:captain", 0) {
		t.Fatal("seed omitted source, cycle or world")
	}
	g, err := tables(strings.Replace(chest, `"entries":`, `"rolls":12,"entries":`, 1))
	if err != nil {
		t.Fatal(err)
	}
	want, err := g.Roll("port:chest", 10, seed)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			_, _ = g.Roll("port:chest", 10, uint64(i))
			got, err := g.Roll("port:chest", 10, seed)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("order-dependent %v %v", got, err)
				return
			}
			got[0].Count = 0
		})
	}
	wg.Wait()
	if got, _ := g.Roll("port:chest", 10, seed); !slices.Equal(got, want) {
		t.Fatal("shared mutable stacks", got)
	}
}

func TestExternalTablePatch(t *testing.T) {
	d := definition()
	o := manager.Options{Dir: t.TempDir(), Content: &d, ValidateContent: loot.Validate}
	add := func(name, manifest, content string) {
		dir := filepath.Join(o.Dir, name)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for file, data := range map[string]string{"mod.json": manifest, "records.json": content} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("port", `{"id":"port"}`, chest)
	add("bonus", `{"id":"bonus","requires":["port"]}`, `{"records":[
		{"kind":"loot_table","id":"port:chest","fields":{"rolls":256,"unique":true,"entries":{"add":["bonus:extra"]}}},
		{"kind":"loot_entry","id":"bonus:extra","fields":{"item":"@game:coin","min":10}},
		{"kind":"loot_entry","id":"port:coin","fields":{"min":3,"max":3}}
	]}`)
	m, err := manager.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	tables, err := loot.Compile(m.Records())
	if err != nil {
		t.Fatal(err)
	}
	want := []loot.Stack{{Item: "@game:apple", Count: 1}, {Item: "@game:coin", Count: 13}, {Item: "@game:ring", Count: 1}}
	for seed := range uint64(50) {
		got, err := tables.Roll("port:chest", 2, seed)
		if err != nil || !slices.Equal(got, want) {
			t.Fatal("expected unique entries and merged sorted items", got, err)
		}
	}
}

func TestBudgetAndValidation(t *testing.T) {
	if loot.Validate(nil) == nil {
		t.Fatal("nil catalog")
	}
	for _, pair := range [][2]string{
		{`"weight":3`, `"weight":0`},
		{`"weight":3`, `"weight":1.5`},
		{`"level":2`, `"level":1001`},
		{`"level":2`, `"level":0.5`},
		{`"min":2`, `"min":2.1`},
		{`"max":5`, `"max":5.7`},
		{`"min":2`, `"min":6`},
		{`"entries":`, `"rolls":1.5,"entries":`},
		{`"entries":`, `"rolls":257,"entries":`},
		{`"port:key","port:coin"`, `"port:key","port:key"`},
		{`"max":5`, `"max":1000000`}, // plus the level 2 guaranteed entry
		{`"entries":["port:key"]`, `"entries":[]`},
	} {
		if _, err := tables(strings.Replace(chest, pair[0], pair[1], 1)); err == nil {
			t.Fatal("accepted", pair)
		}
	}
	const capacity = `{"records":[
		{"kind":"loot_entry","id":"port:a","fields":{"item":"@game:coin","min":999999}},
		{"kind":"loot_entry","id":"port:b","fields":{"item":"@game:apple"}},
		{"kind":"loot_table","id":"port:test","fields":{"rolls":2,"unique":%t,"entries":["port:a","port:b"]}}
	]}`
	if _, err := tables(fmt.Sprintf(capacity, false)); err == nil {
		t.Fatal("ignored repeated maximum")
	}
	group, err := tables(fmt.Sprintf(capacity, true))
	if err != nil {
		t.Fatal(err)
	}
	drops, err := group.Roll("port:test", 0, 0)
	if err != nil || len(drops) != 2 || drops[0].Count+drops[1].Count != loot.MaxCount {
		t.Fatal(drops, err)
	}
}

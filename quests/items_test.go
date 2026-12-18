package quests_test

import (
	"bytes"
	"math"
	"slices"
	"testing"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/quests"
	"github.com/trogonengine/mods/records"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func forge(t *testing.T) *quests.Journal {
	t.Helper()
	o := manager.Options{Dir: t.TempDir(), Content: &records.Definition{Schema: quests.Schema()}, ValidateContent: quests.Validate}
	check(t, o.Install("examples/forge"))
	check(t, o.Install("testdata/port"))
	m, err := manager.Open(o)
	check(t, err)
	t.Cleanup(func() { _ = m.Close() })
	j, err := quests.New(m)
	check(t, err)
	if len(j.Recipes()) != 3 {
		t.Fatal(m.List())
	}
	return j
}

func TestCraftAndEquip(t *testing.T) {
	j := forge(t)
	check(t, j.Give("forge:ore", 4))
	check(t, j.Give("port:coin", 1))
	before := snapshot(t, j)
	for _, n := range []int{-1, 0, 2, 1_000_000, math.MaxInt} {
		if j.CanCraft("forge:smith", n) || j.Craft("forge:smith", n) == nil || !bytes.Equal(before, snapshot(t, j)) {
			t.Fatal("invalid batch changed inventory", n)
		}
	}
	r := j.Recipes()
	if r[2].ID != "forge:smith" || r[2].Count != 1 || r[2].Ingredients[0].Count != 2 {
		t.Fatal(r)
	}
	r[2].Ingredients[0].Count = 99
	check(t, j.Give("port:coin", 1))
	if !j.CanCraft("forge:smith", 2) {
		t.Fatal("recipe mutated")
	}
	check(t, j.Craft("forge:smith", 2))
	if j.Count("forge:sword") != 2 || len(j.Inventory()) != 1 {
		t.Fatal(j.Inventory())
	}
	check(t, j.Equip("forge:sword"))
	check(t, j.Craft("forge:salvage", 1))
	if j.Available("forge:sword") != 0 || j.Count("forge:sword") != 1 || j.Stats().Damage != 8 {
		t.Fatal(j.Inventory(), j.Stats())
	}
	before = snapshot(t, j)
	if j.Equip("forge:ore") == nil || j.Equip("forge:coat") == nil || j.Craft("forge:salvage", 1) == nil || j.Take("forge:sword", 1) == nil {
		t.Fatal("allowed missing gear or spent equipped unit")
	}
	if _, err := j.Choose("port:guard", "forge:sell"); err == nil || !bytes.Equal(before, snapshot(t, j)) {
		t.Fatal("sold equipped item")
	}
	check(t, j.Give("forge:knife", 1))
	check(t, j.Equip("forge:knife"))
	check(t, j.Give("forge:coat", 1))
	check(t, j.Equip("forge:coat"))
	if j.Available("forge:sword") != 1 || j.Stats() != (quests.Stats{Damage: 2, Armor: 4}) {
		t.Fatal(j.Stats())
	}
	_, err := j.Choose("port:guard", "forge:sell")
	check(t, err)
	j.Equipment()["hand"] = "forge:sword"
	if j.Equipment()["hand"] != "forge:knife" || j.Count("forge:sword") != 0 {
		t.Fatal(j.Equipment())
	}
	before = snapshot(t, j)
	other := forge(t)
	check(t, other.Restore(before))
	if hash(j) != hash(other) || j.Stats() != other.Stats() {
		t.Fatal("equipment lost")
	}
	check(t, other.Unequip("hand"))
	if hash(j) == hash(other) || other.Unequip("hand") == nil || other.Available("forge:knife") != 1 {
		t.Fatal("unequip")
	}
	saved := snapshot(t, other)
	for _, bad := range []string{`"hand":"forge:sword"`, `"head":"forge:knife"`, `"hand":"forge:ore"`} {
		corrupt := bytes.Replace(before, []byte(`"hand":"forge:knife"`), []byte(bad), 1)
		if other.Restore(corrupt) == nil || !bytes.Equal(snapshot(t, other), saved) {
			t.Fatal("accepted damaged equipment", bad)
		}
	}
}

func TestQuestDiversionAndHealing(t *testing.T) {
	j := forge(t)
	if j.Fail("port:signal") == nil || j.Fail("unknown") == nil {
		t.Fatal("failed unstarted quest")
	}
	if _, err := j.Choose("port:guard", "forge:divert"); err == nil {
		t.Fatal("diverted without active quest")
	}
	check(t, j.Give("port:coin", 2))
	check(t, j.Give("port:pass", 1))
	_, err := j.Choose("port:keeper", "port:accept")
	check(t, err)
	j.Visit("port:lantern")
	_, err = j.Choose("port:guard", "forge:divert")
	check(t, err)
	if p, _ := j.Status("port:signal"); !p.Started || !p.Failed || p.Complete || p.Visited != 1 || p.Next != "" {
		t.Fatal(p)
	}
	if p, _ := j.Status("forge:repair"); !p.Started || p.Next != "port:pier" {
		t.Fatal(p)
	}
	if j.CanCraft("forge:brew", 1) || j.Craft("forge:brew", 1) == nil {
		t.Fatal("unearned recipe")
	}
	d, err := j.Choose("port:guard", "forge:return")
	check(t, err)
	if d.ID != "forge:report" {
		t.Fatal(d)
	}
	data := snapshot(t, j)
	other := forge(t)
	check(t, other.Restore(data))
	if hash(j) != hash(other) {
		t.Fatal("failure did not persist")
	}
	for _, stage := range []string{"-3", "0", "2", "3"} {
		bad := bytes.Replace(data, []byte(`"port:signal":-2`), []byte(`"port:signal":`+stage), 1)
		if other.Restore(bad) == nil || hash(j) != hash(other) {
			t.Fatal("accepted invalid failure", stage)
		}
	}
	check(t, j.Fail("forge:repair"))
	if j.Fail("forge:repair") == nil || len(j.Visit("port:pier")) != 0 {
		t.Fatal("failed quest resumed")
	}
	if !slices.Equal(other.Visit("port:pier"), []string{"forge:repair"}) {
		t.Fatal("diversion did not advance")
	}
	if _, done, err := other.Talk("port:keeper"); err != nil || len(done) != 0 || other.Count("port:badge") != 0 {
		t.Fatal("failed quest rewarded", done, err)
	}
	if _, done, err := other.Talk("port:guard"); err != nil || !slices.Equal(done, []string{"forge:repair"}) || other.Fail("forge:repair") == nil {
		t.Fatal(done, err)
	}
	check(t, other.Craft("forge:brew", 2))
	if other.Count("forge:tonic") != 4 || other.Count("port:coin") != 0 {
		t.Fatal(other.Inventory())
	}
	if n, err := other.Use("forge:tonic"); err != nil || n != 20 || other.Count("forge:tonic") != 3 {
		t.Fatal(n, err)
	}
	if _, err := other.Use("forge:coat"); err == nil || other.Count("forge:coat") != 1 {
		t.Fatal("used equipment as tonic")
	}
	check(t, other.Take("forge:tonic", 3))
	if _, err := other.Use("forge:tonic"); err == nil {
		t.Fatal("consumed missing tonic")
	}
}

func TestCraftOutputBounds(t *testing.T) {
	j := forge(t)
	check(t, j.Give("forge:sword", 1000000))
	check(t, j.Give("forge:ore", 2))
	check(t, j.Give("port:coin", 1))
	data := snapshot(t, j)
	if j.Craft("forge:smith", 1) == nil || !bytes.Equal(data, snapshot(t, j)) {
		t.Fatal("overflow consumed ingredients")
	}
}

func TestItemValidation(t *testing.T) {
	for _, fields := range []map[string]any{
		{"slot": ""}, {"slot": "bad slot"}, {"slot": "hand", "damage": 2.5},
		{"slot": "body", "armor": 1.25}, {"damage": 2}, {"heal": 2.5}, {"heal": 2, "slot": "hand"},
	} {
		fields["name"] = "Test"
		fields["value"] = 1
		c, err := records.New(records.Definition{Schema: quests.Schema(), Base: []records.Record{{Kind: "item", ID: "@game:test", Fields: fields}}})
		check(t, err)
		if quests.Validate(c) == nil {
			t.Fatal("accepted invalid item", fields)
		}
	}
}

func TestRecipeValidation(t *testing.T) {
	for _, bad := range []struct {
		inputs       []string
		cost, output float64
	}{
		{[]string{}, 1, 1},
		{[]string{"@game:one", "@game:two"}, 1, 1},
		{[]string{"@game:one"}, 1.5, 1},
		{[]string{"@game:one"}, 1, 1.5},
	} {
		c, err := records.New(records.Definition{Schema: quests.Schema(), Base: []records.Record{
			{Kind: "item", ID: "@game:test", Fields: map[string]any{"name": "Test", "value": 1}},
			{Kind: "ingredient", ID: "@game:one", Fields: map[string]any{"item": "@game:test", "count": bad.cost}},
			{Kind: "ingredient", ID: "@game:two", Fields: map[string]any{"item": "@game:test", "count": 2}},
			{Kind: "recipe", ID: "@game:mix", Fields: map[string]any{"ingredients": bad.inputs, "output": "@game:test", "count": bad.output}},
		}})
		check(t, err)
		if quests.Validate(c) == nil {
			t.Fatal("accepted invalid recipe", bad)
		}
	}
}

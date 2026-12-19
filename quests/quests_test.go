package quests_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/quests"
	"github.com/trogonengine/mods/records"
)

func TestQuestSave(t *testing.T) {
	o := manager.Options{Dir: filepath.Join(t.TempDir(), "empty"), Content: &records.Definition{
		Schema: quests.Schema(),
		Base: []records.Record{
			{ID: "@game:guide", Kind: "npc", Fields: map[string]any{"name": "Ada", "home": "@game:a", "greeting": "Hello", "thanks": "Thanks"}},
			{ID: "@game:quest", Kind: "quest", Fields: map[string]any{"title": "Round trip", "giver": "@game:guide", "reward": "@game:star", "route": []string{"@game:a", "@game:b"}}},
			{ID: "@game:star", Kind: "item", Fields: map[string]any{"name": "Star", "value": 2}},
			{ID: "@game:a", Kind: "location", Fields: map[string]any{"name": "Home", "x": -1, "y": 0, "z": 0, "radius": 1}},
			{ID: "@game:b", Kind: "location", Fields: map[string]any{"name": "Tower", "x": 1, "y": 0, "z": 0, "radius": 1}},
		}}}
	m, err := manager.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	j, err := quests.New(m)
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Visit("@game:a")) != 0 {
		t.Fatal("quest started without giver")
	}
	if line, _, err := j.Talk("@game:guide"); err != nil || line != "Hello" {
		t.Fatal(line, err)
	}
	if len(j.Visit("@game:b")) != 0 || len(j.Visit("@game:a")) != 1 {
		t.Fatal("route order")
	}
	save, err := j.Save()
	if err != nil {
		t.Fatal(err)
	}
	other, err := quests.New(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = other.Restore(save); err != nil {
		t.Fatal(err)
	}
	if p, ok := other.Status("@game:quest"); !ok || p.Next != "@game:b" {
		t.Fatal(p)
	}
	other.Visit("@game:b")
	if line, done, err := other.Talk("@game:guide"); err != nil || line != "Thanks" || len(done) != 1 {
		t.Fatal(line, done, err)
	}
	other.Talk("@game:guide")
	if other.Count("@game:star") != 1 || j.Count("@game:star") != 0 {
		t.Fatal("duplicate or shared loot")
	}
	if err := other.Restore(bytes.ReplaceAll(save, []byte(`"@game:quest":2`), []byte(`"@game:quest":99`))); err == nil || other.Count("@game:star") != 1 {
		t.Fatal("invalid restore")
	}
}

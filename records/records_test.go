package records_test

import (
	"github.com/trogonengine/mods/records"
	"strings"
	"testing"
)

func base(t *testing.T) *records.Catalog {
	t.Helper()
	c, err := records.New(records.Definition{
		Schema: records.Schema{
			"item":  {"name": {Type: records.Text}, "price": {Type: records.Number, Max: 100}},
			"quest": {"reward": {Type: records.Ref, Target: "item"}, "needs": {Type: records.Refs, Target: "item"}, "repeat": {Type: records.Flag}},
		},
		Base: []records.Record{{ID: "@game:iron", Kind: "item", Fields: map[string]any{"name": "Iron", "price": 5}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestForwardLinksAndPatchHistory(t *testing.T) {
	c := base(t)
	a, n, err := c.Apply("forge", nil, []byte(`{"records":[
 {"kind":"quest","id":"forge:build","fields":{"reward":"forge:helm","needs":["@game:iron"],"repeat":true}},
 {"kind":"item","id":"forge:helm","fields":{"name":"Iron helm","price":25}},
 {"kind":"item","id":"@game:iron","fields":{"price":10}}]}`), false)
	if err != nil || n != 3 {
		t.Fatal(err, n)
	}
	patch := []byte(`{"records":[{"kind":"item","id":"forge:helm","fields":{"price":30}}]}`)
	if _, _, err := a.Apply("rebalance", nil, patch, false); err == nil {
		t.Fatal("missing requirement")
	}
	b, _, err := a.Apply("rebalance", []string{"forge"}, patch, false)
	if err != nil {
		t.Fatal(err)
	}
	current, ok := b.Get("forge:helm")
	if !ok || current.Fields["name"] != "Iron helm" || current.Fields["price"] != 30.0 || strings.Join(current.Sources["price"], ",") != "forge,rebalance" {
		t.Fatal(current)
	}
	old, _ := a.Get("forge:helm")
	if old.Fields["price"] != 25.0 {
		t.Fatal(old)
	}
	data, _ := b.Get("forge:build")
	data.Fields["needs"].([]string)[0] = "bad"
	data.Sources["needs"][0] = "bad"
	data, _ = b.Get("forge:build")
	if data.Fields["needs"].([]string)[0] != "@game:iron" || data.Sources["needs"][0] != "forge" {
		t.Fatal("aliased snapshot")
	}
	if len(c.List("")) != 1 || len(b.List("item")) != 2 {
		t.Fatal("bad lists")
	}
}

func TestInvalidBatch(t *testing.T) {
	c := base(t)
	for _, entry := range []string{
		`{"kind":"item","id":"mine:x","fields":{"price":2}}`,
		`{"kind":"item","id":"mine:x","fields":{"price":101,"name":"x"}}`,
		`{"kind":"item","id":"mine:x","fields":{"price":0,"name":"x","name":"y"}}`,
		`{"kind":"item","id":"mine:x","fields":{"price":0,"name":"x"},"typo":0}`,
		`{"kind":"item","id":"mine:x","fields":{"price":"1","name":"x"}}`,
		`{"kind":"item","id":"@game:x","fields":{"price":0,"name":"x"}}`,
		`{"kind":"quest","id":"mine:x","fields":{"reward":"mine:x","needs":[],"repeat":true}}`,
		`{"kind":"quest","id":"mine:x","fields":{"reward":"mine:absent","needs":[],"repeat":true}}`,
		`{"kind":"quest","id":"mine:x","fields":{"reward":"@game:iron","needs":[5],"repeat":true}}`,
	} {
		data := []byte(`{"records":[{"id":"@game:iron","kind":"item","fields":{"price":10}},` + entry + `]}`)
		if _, _, err := c.Apply("mine", nil, data, false); err == nil {
			t.Errorf("accepted %s", entry)
		}
		if e, _ := c.Get("@game:iron"); e.Fields["price"] != 5.0 {
			t.Fatal("partially applied")
		}
	}
}

package records_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/mods/records"
)

func quest(t *testing.T, needs string) *records.Catalog {
	t.Helper()
	c, _, err := base(t).Apply("forge", nil, []byte(`{"records":[
		{"kind":"item","id":"forge:helm","fields":{"name":"Helm","price":10}},
		{"kind":"item","id":"forge:ore","fields":{"name":"Ore","price":1}},
		{"kind":"quest","id":"forge:build","fields":{"reward":"forge:helm","needs":`+needs+`,"repeat":false}}
	]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func needsPatch(value string) []byte {
	return []byte(`{"records":[{"kind":"quest","id":"forge:build","fields":{"needs":` + value + `}}]}`)
}

func checkNeeds(t *testing.T, c *records.Catalog, values, authors []string) {
	t.Helper()
	e, ok := c.Get("forge:build")
	if !ok || !slices.Equal(e.Fields["needs"].([]string), values) || !slices.Equal(e.Sources["needs"], authors) {
		t.Fatalf("unexpected field or contributor list: %+v", e)
	}
	if !slices.Equal(e.Sources["reward"], []string{"forge"}) {
		t.Fatalf("unrelated field changed: %+v", e)
	}
}

func TestReferenceEditOrderAndHistory(t *testing.T) {
	c := quest(t, `["@game:iron","forge:ore","@game:iron","forge:ore"]`)
	a, n, err := c.Apply("gold", []string{"forge"}, []byte(`{"records":[
		{"kind":"quest","id":"forge:build","fields":{"needs":{"add":["gold:bar","forge:ore","forge:helm"],"remove":["@game:iron"]}}},
		{"kind":"item","id":"gold:bar","fields":{"name":"Gold","price":20}}
	]}`), false)
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	// Silver does not depend on gold. Retain gold:bar, and allow another mod
	// to have already removed iron and added helm.
	b, _, err := a.Apply("silver", []string{"forge"}, needsPatch(`{"remove":["@game:iron","forge:ore"],"add":["forge:helm"]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := b.Apply("reset", []string{"forge"}, needsPatch(`[]`), false)
	if err != nil {
		t.Fatal(err)
	}
	checkNeeds(t, c, []string{"@game:iron", "forge:ore", "@game:iron", "forge:ore"}, []string{"forge"})
	checkNeeds(t, a, []string{"forge:ore", "forge:ore", "gold:bar", "forge:helm"}, []string{"forge", "gold"})
	checkNeeds(t, b, []string{"gold:bar", "forge:helm"}, []string{"forge", "gold", "silver"})
	checkNeeds(t, d, []string{}, []string{"forge", "gold", "silver", "reset"})
}

func TestRejectBadEditAtomically(t *testing.T) {
	c := quest(t, `["forge:ore"]`)
	for _, edit := range []string{
		`{}`, `{"add":[]}`, `{"remove":[],"add":[]}`,
		`{"remove":null}`, `{"add":"forge:helm"}`, `{"remove":[1]}`,
		`{"replace":[]}`, `{"add":["forge:helm"],"extra":[]}`,
		`{"add":["forge:ore"],"add":["forge:helm"]}`,
		`{"add":["forge:helm","forge:helm"]}`, `{"remove":["forge:ore","forge:ore"]}`,
		`{"add":["forge:ore"],"remove":["forge:ore"]}`,
		`{"add":["forge:build"]}`, `{"remove":["forge:build"]}`,
		`{"add":["@game:unknown"]}`, `{"remove":["patch:missing"]}`,
		`{"remove":["bad"]}`, `{"add":["other:ore"]}`,
	} {
		data := []byte(`{"records":[{"kind":"item","id":"@game:iron","fields":{"price":50}},
			{"kind":"quest","id":"forge:build","fields":{"needs":` + edit + `}}]}`)
		for _, installing := range []bool{true, false} {
			if next, n, err := c.Apply("patch", []string{"forge"}, data, installing); err == nil || next != nil || n != 0 {
				t.Errorf("accepted %s, installing=%t", edit, installing)
			}
		}
	}
	for _, data := range []string{
		`{"records":[{"kind":"quest","id":"patch:new","fields":{"reward":"forge:helm","repeat":false,"needs":{"add":["@game:iron"]}}}]}`,
		`{"records":[{"kind":"quest","id":"forge:build","fields":{"reward":{"add":["@game:iron"]}}}]}`,
	} {
		if _, _, err := c.Apply("patch", []string{"forge"}, []byte(data), false); err == nil {
			t.Errorf("accepted edit on a new record or scalar: %s", data)
		}
	}
	checkNeeds(t, c, []string{"forge:ore"}, []string{"forge"})
	if e, _ := c.Get("@game:iron"); e.Fields["price"] != 5.0 {
		t.Fatalf("failed edit committed another record: %+v", e)
	}
}

func TestEditWithoutDependencyAtInstall(t *testing.T) {
	c := base(t)
	p := needsPatch(`{"add":["forge:helm"],"remove":["forge:ore"]}`)
	if _, _, err := c.Apply("patch", []string{"forge"}, p, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Apply("patch", []string{"forge"}, p, false); err == nil {
		t.Fatal("missing patch target on load")
	}
	for _, edit := range []string{
		`{"add":["other:ore"]}`, `{"add":["@game:missing"]}`, `{"remove":["forge:build"]}`,
		`{"remove":[false]}`, `{"remove":["forge:ore","forge:ore"]}`,
	} {
		if _, _, err := c.Apply("patch", []string{"forge"}, needsPatch(edit), true); err == nil {
			t.Errorf("accepted %s during installation", edit)
		}
	}
}

func TestMergedReferenceLimit(t *testing.T) {
	c := quest(t, `[`+strings.Repeat(`"forge:ore",`, 255)+`"forge:helm"]`)
	if _, _, err := c.Apply("patch", []string{"forge"}, needsPatch(`{"add":["@game:iron"]}`), false); err == nil {
		t.Fatal("accepted too many merged IDs")
	}
	a, _, err := c.Apply("patch", []string{"forge"}, needsPatch(`{"add":["@game:iron"],"remove":["forge:helm"]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := a.Get("forge:build")
	if list := e.Fields["needs"].([]string); len(list) != 256 || list[255] != "@game:iron" {
		t.Fatal(e)
	}
}

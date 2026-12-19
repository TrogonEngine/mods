package records_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/records"
)

func TestExtendsUsesPreviousSnapshot(t *testing.T) {
	c := quest(t, `["@game:iron","forge:ore"]`)
	next, _, err := c.Apply("smith", []string{"forge"}, []byte(`{"records":[
		{"kind":"quest","id":"forge:build","fields":{"needs":[]}},
		{"kind":"quest","id":"smith:practice","extends":"forge:build","fields":{"needs":{"remove":["forge:ore"],"add":["smith:helm"]}}},
		{"kind":"item","id":"smith:helm","extends":"forge:helm","fields":{"price":12}},
		{"kind":"item","id":"smith:iron","extends":"@game:iron"}
	]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	checkNeeds(t, c, []string{"@game:iron", "forge:ore"}, []string{"forge"})
	checkNeeds(t, next, []string{}, []string{"forge", "smith"})
	q, _ := next.Get("smith:practice")
	if q.Extends != "forge:build" || q.Fields["reward"] != "forge:helm" || !slices.Equal(q.Fields["needs"].([]string), []string{"@game:iron", "smith:helm"}) {
		t.Fatalf("bad inheritance: %+v", q)
	}
	for key := range q.Fields {
		if !slices.Equal(q.Sources[key], []string{"smith"}) {
			t.Fatalf("wrong contributor for %s: %v", key, q.Sources)
		}
	}
	if helm, _ := next.Get("smith:helm"); helm.Fields["price"] != 12.0 || helm.Fields["name"] != "Helm" {
		t.Fatal(helm)
	}
	if iron, _ := next.Get("smith:iron"); iron.Fields["price"] != 5.0 || iron.Fields["name"] != "Iron" {
		t.Fatal(iron)
	}
	patched, _, err := next.Apply("rebalance", []string{"smith"}, []byte(`{"records":[
		{"kind":"quest","id":"smith:practice","fields":{"needs":{"remove":["smith:helm"]}}}
	]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := patched.Get("smith:practice")
	if p.Extends != q.Extends || !slices.Equal(p.Sources["needs"], []string{"smith", "rebalance"}) {
		t.Fatal(p)
	}
}

func TestExtendsParentValidation(t *testing.T) {
	child := []byte(`{"records":[{"kind":"item","id":"smith:helm","extends":"forge:helm","fields":{"price":20}}]}`)
	c := base(t)
	if _, _, err := c.Apply("smith", []string{"forge"}, child, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Apply("smith", []string{"forge"}, child, false); err == nil {
		t.Fatal("loaded unresolved parent")
	}
	for _, rec := range []string{
		`{"kind":"item","id":"smith:helm","extends":"other:unknown"}`,
		`{"kind":"item","id":"smith:helm","extends":"@game:missing"}`,
		`{"kind":"quest","id":"smith:copy","extends":"@game:iron"}`,
		`{"kind":"item","id":"smith:helm","extends":"smith:helm"}`,
		`{"kind":"item","id":"smith:helm","extends":"forge:helm","fields":{"price":200}}`,
		`{"kind":"item","id":"@game:iron","extends":"forge:helm"}`,
		`{"kind":"item","id":"smith:helm","extends":"forge:helm"},{"kind":"quest","id":"forge:helm","fields":{"repeat":false}}`,
	} {
		if _, _, err := c.Apply("smith", []string{"forge"}, []byte(`{"records":[`+rec+`]}`), true); err == nil {
			t.Errorf("accepted %s", rec)
		}
	}
}

func TestExtendsValidatesInheritedReferences(t *testing.T) {
	c := quest(t, `["@game:iron"]`)
	next, _, err := c.Apply("ore", []string{"forge"}, []byte(`{"records":[
		{"kind":"quest","id":"forge:build","fields":{"needs":{"add":["ore:bar"]}}},
		{"kind":"item","id":"ore:bar","extends":"@game:iron"}
	]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	child := []byte(`{"records":[{"kind":"quest","id":"smith:build","extends":"forge:build","fields":{"needs":{"add":["forge:helm"]}}}]}`)
	// During installation, the currently loaded ore patch may come after
	// smith in the new order. Resolve inherited fields only at activation.
	if _, _, err := next.Apply("smith", []string{"forge"}, child, true); err != nil {
		t.Fatalf("install used a later patch: %v", err)
	}
	if _, _, err := c.Apply("smith", []string{"forge"}, child, false); err != nil {
		t.Fatalf("load before ore: %v", err)
	}
	if _, _, err := next.Apply("smith", []string{"forge"}, child, false); err == nil {
		t.Fatal("copied a reference to an undeclared mod")
	}
	if _, _, err := next.Apply("smith", []string{"forge", "ore"}, child, false); err != nil {
		t.Fatal(err)
	}
}

func TestExtendsLimitsExpandedData(t *testing.T) {
	parent, _, err := base(t).Apply("forge", nil, []byte(`{"records":[{"kind":"item","id":"forge:helm","fields":{"price":1,"name":"`+strings.Repeat("x", 4096)+`"}}]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	copies := make([]string, 512)
	for i := range copies {
		copies[i] = fmt.Sprintf(`{"kind":"item","id":"smith:helm%d","extends":"forge:helm"}`, i)
	}
	if _, _, err := parent.Apply("smith", []string{"forge"}, []byte(`{"records":[`+strings.Join(copies, ",")+`]}`), false); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("expected expansion budget error, got %v", err)
	}
	if _, ok := parent.Get("smith:helm0"); ok {
		t.Fatal("incomplete copies leaked into previous catalog")
	}
}

func TestExtendsChecksInheritedAssets(t *testing.T) {
	c, err := records.New(records.Definition{Schema: records.Schema{
		"model": {"mesh": {Type: records.Asset}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	original, _, err := c.Apply("forge", nil, []byte(`{"records":[
		{"kind":"model","id":"forge:mesh","fields":{"mesh":"0193a000-0000-7000-8000-000000000001"}}
	]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	derived, _, err := original.Apply("smith", []string{"forge"}, []byte(`{"records":[
		{"kind":"model","id":"smith:mesh","extends":"forge:mesh"}
	]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := derived.CheckAssets(func(assets.GUID) bool { return false }); err == nil {
		t.Fatal("missing asset accepted")
	}
}

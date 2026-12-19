package extensions_test

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/mods/extensions"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

func TestSwitchAndLamp(t *testing.T) {
	// These maps stand in for two game-owned component stores.
	pressed := map[string]bool{}
	brightness := map[string]float64{}
	switches := extensions.Feature{
		Name:    "switches",
		Kinds:   records.Schema{"switch": {"name": {Type: records.Text}}},
		Events:  scripting.API{"use": {"power": {ReadOnly: true}}},
		Actions: scripting.Actions{"press": {Target: "switch", Max: 1, Whole: true}},
		Handlers: map[string]extensions.Handler{"press": func(c *records.Catalog, q scripting.Request) error {
			pressed[q.Target] = q.Value == 1
			return nil
		}},
	}
	lights := extensions.Feature{
		Name:    "lights",
		Kinds:   records.Schema{"lamp": {"limit": {Type: records.Number, Max: 100}}},
		Fields:  records.Schema{"switch": {"lamp": {Type: records.Ref, Target: "lamp"}}},
		Actions: scripting.Actions{"light": {Target: "lamp", Max: 100}},
		Handlers: map[string]extensions.Handler{"light": func(c *records.Catalog, q scripting.Request) error {
			for _, e := range c.List("switch") {
				if e.Fields["lamp"] == q.Target && pressed[e.ID] {
					lamp, _ := c.Get(q.Target)
					brightness[q.Target] = min(q.Value, lamp.Fields["limit"].(float64))
					return nil
				}
			}
			return errors.New("switch off")
		}},
		Validate: func(c *records.Catalog) error {
			for _, e := range c.List("lamp") {
				if e.Fields["limit"] == 0.0 {
					return errors.New("zero brightness limit")
				}
			}
			return nil
		},
	}
	base := manager.Options{Dir: t.TempDir(), BuildID: "town"}
	dir := filepath.Join(base.Dir, "street")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"mod.json": `{"id":"street"}`,
		"records.json": `{"records":[
			{"kind":"switch","id":"street:gate","fields":{"name":"Night","lamp":"street:porch"}},
			{"kind":"lamp","id":"street:porch","fields":{"limit":70}}
		]}`,
		"game.tmod": `func use(){if subject("street:gate"){press("street:gate",1);light("street:porch",power)}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var first string
	for _, features := range [][]extensions.Feature{{lights, switches}, {switches, lights}} {
		clear(pressed)
		clear(brightness)
		r, err := extensions.New(base, features...)
		if err != nil {
			t.Fatal(err)
		}
		m, err := manager.Open(r.Options())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { m.Close() })
		if err = m.Verify(); err != nil {
			t.Fatal(err)
		}
		hash, err := m.Fingerprint()
		if err != nil || first != "" && first != hash {
			t.Fatal("registration order changed fingerprint", err)
		}
		first = hash
		req, err := m.Session().DispatchAt("use", "street:gate", scripting.Values{"power": 80})
		if err != nil || len(req) != 2 {
			t.Fatal(req, err)
		}
		if err = r.Route(m.Records(), req); err != nil || brightness["street:porch"] != 70 {
			t.Fatal(brightness, err)
		}
	}
	if len(switches.Kinds["switch"]) != 1 {
		t.Fatal("extended the caller's map")
	}
	if err := os.WriteFile(filepath.Join(dir, "records.json"), []byte(`{"records":[{"kind":"lamp","id":"street:porch","fields":{"limit":0}}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := extensions.New(base, switches, lights)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manager.Open(r.Options())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.Verify(); err == nil || !strings.Contains(err.Error(), "lights: zero brightness limit") || m.Handles("use") {
		t.Fatal("validator let a bad mod activate", err)
	}
}

func TestContractCollisions(t *testing.T) {
	base := manager.Options{
		Content: &records.Definition{Schema: records.Schema{"item": {"name": {Type: records.Text}}}},
		API:     scripting.API{"start": {}},
	}
	nilHandler := map[string]extensions.Handler{"set": nil}
	act := scripting.Actions{"set": {Target: "item", Max: 10}}
	for _, features := range [][]extensions.Feature{
		{{Name: "one"}, {Name: "one"}},
		{{Name: "one", Kinds: base.Content.Schema}},
		{{Name: "one", Fields: base.Content.Schema}},
		{{Name: "one", Fields: records.Schema{"unknown": {}}}},
		{{Name: "one", Events: base.API}},
		{{Name: "one", Events: scripting.API{"for": {}}}},
		{{Name: "one", Actions: act}, {Name: "two", Actions: act}},
		{{Name: "one", Handlers: nilHandler}, {Name: "two", Handlers: nilHandler}},
		{{Name: "one", Handlers: nilHandler}},
		{{Name: "one", Handlers: nilHandler, Actions: act}},
		{{Name: "one", Actions: act}},
	} {
		if _, err := extensions.New(base, features...); err == nil {
			t.Fatalf("accepted %+v", features)
		}
	}
}

func TestBaseBindingsAndErrorOrder(t *testing.T) {
	var order []string
	check := func(name string) func(*records.Catalog) error {
		return func(*records.Catalog) error { order = append(order, name); return nil }
	}
	base := manager.Options{
		Content: &records.Definition{
			Schema: records.Schema{"item": {"name": {Type: records.Text}}},
			Base:   []records.Record{{Kind: "item", ID: "@game:key", Fields: map[string]any{"name": "key"}}},
		},
		Actions: scripting.Actions{"set": {Target: "item", Max: 1, Whole: true}}, ValidateContent: check("game"),
	}
	blocked := errors.New("locked")
	handle := func(_ *records.Catalog, q scripting.Request) error {
		order = append(order, q.Mod)
		if q.Value == 0 {
			return blocked
		}
		return nil
	}
	r, err := extensions.New(base, extensions.Feature{Name: "z", Validate: check("z")}, extensions.Feature{Name: "a", Handlers: map[string]extensions.Handler{"set": handle}, Validate: check("a")})
	if err != nil {
		t.Fatal(err)
	}
	o := r.Options()
	delete(base.Actions, "set")
	delete(o.Content.Schema, "item")
	m, err := manager.Base(r.Options())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	err = r.Route(m.Records(), []scripting.Request{
		{Mod: "first", Name: "set", Target: "@game:key"},
		{Mod: "fake", Name: "danger", Target: "@game:key"},
		{Mod: "bad", Name: "set", Target: "missing"},
		{Mod: "invalid", Name: "set", Target: "@game:key", Value: math.NaN()},
		{Mod: "fraction", Name: "set", Target: "@game:key", Value: .5},
		{Mod: "last", Name: "set", Target: "@game:key", Value: 1},
	})
	if !errors.Is(err, blocked) || !strings.Contains(err.Error(), "danger") || !strings.Contains(err.Error(), "missing") ||
		!slices.Equal(order, []string{"game", "a", "z", "first", "last"}) {
		t.Fatal(order, err)
	}
}

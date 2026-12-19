package manager_test

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

func options(t *testing.T) manager.Options {
	return manager.Options{Dir: t.TempDir(), API: api, OpenPack: openFixture,
		Content: &records.Definition{Schema: records.Schema{"item": {"value": {Type: records.Number, Max: 50}}}, Base: []records.Record{{ID: "@game:coin", Kind: "item", Fields: map[string]any{"value": 1}}}},
		Actions: scripting.Actions{"give": {Target: "item", Min: 1, Max: 10}}}
}

func TestStackAndProfiles(t *testing.T) {
	o := options(t)
	for _, id := range []string{"one", "two"} {
		src := filepath.Join(t.TempDir(), id)
		folder(t, src, fmt.Sprintf(`{"id":%q}`, id), "")
		value := 2
		if id == "two" {
			value = 4
		}
		write(t, filepath.Join(src, "records.json"), fmt.Appendf(nil, `{"records":[{"id":"@game:coin","kind":"item","fields":{"value":%d}}]}`, value))
		pack(t, filepath.Join(src, "assets.pak"), id)
		run(t, o, "install", src)
	}
	if s := run(t, o, "conflicts"); strings.Count(s, `"winner": "two"`) != 2 {
		t.Fatal(s)
	}
	if s := run(t, o, "records", "@game:coin"); !strings.Contains(s, `"value": 4`) {
		t.Fatal(s)
	}
	run(t, o, "profile", "save", "normal")
	if !strings.Contains(run(t, o, "profile", "list"), "normal") {
		t.Fatal("missing profile")
	}
	run(t, o, "order", "two", "one")
	if s := run(t, o, "conflicts"); strings.Count(s, `"winner": "one"`) != 2 {
		t.Fatal(s)
	}
	folder(t, filepath.Join(o.Dir, "extra"), `{"id":"extra"}`, "func tick(){}")
	run(t, o, "profile", "use", "normal")
	if s := run(t, o, "list"); !strings.Contains(s, `off  "extra"`) || !strings.Contains(s, `2  "two"`) {
		t.Fatal(s)
	}
	run(t, o, "disable", "one")
	before := run(t, o, "fingerprint")
	pack(t, filepath.Join(o.Dir, "one", "assets.pak"), "different")
	if o.UseProfile("normal") == nil || o.SaveProfile("../outside") == nil {
		t.Fatal("accepted invalid profile")
	}
	if run(t, o, "fingerprint") != before {
		t.Fatal("changed active selection")
	}
}

func TestSaveProfileVerifiesPayloadBeforeOverwrite(t *testing.T) {
	o := options(t)
	dir := filepath.Join(o.Dir, "one")
	folder(t, dir, `{"id":"one"}`, "")
	path := filepath.Join(dir, "assets.pak")
	pack(t, path, "good")
	if err := o.SaveProfile("normal"); err != nil {
		t.Fatal(err)
	}
	write(t, path, []byte("damaged payload"))
	if err := o.SaveProfile("normal"); err == nil {
		t.Fatal("replaced profile with unusable payload")
	}
	pack(t, path, "good")
	if err := o.UseProfile("normal"); err != nil {
		t.Fatalf("original profile lost: %v", err)
	}
}

func TestRestoreReportsFirstMissingVariable(t *testing.T) {
	o := options(t)
	folder(t, filepath.Join(o.Dir, "one"), `{"id":"one"}`, "var zed = 1\nvar alpha = 2\nfunc tick(){}")
	s := open(t, o).NewSession()
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	bad := []byte(strings.NewReplacer(`"alpha"`, `"a"`, `"zed"`, `"z"`).Replace(string(data)))
	for range 32 {
		if err := s.Restore(bad); err == nil || !strings.Contains(err.Error(), `missing variable "alpha"`) {
			t.Fatalf("unstable restore error: %v", err)
		}
	}
}

func TestPrivateStateAndActions(t *testing.T) {
	o := options(t)
	for _, id := range []string{"a", "b"} {
		folder(t, filepath.Join(o.Dir, id), fmt.Sprintf(`{"id":%q}`, id), `
  var count = 0
  func tick(){ count=count+1;give("@game:coin",count);speed=3/lit }`)
	}
	m := open(t, o)
	s := m.NewSession()
	v := scripting.Values{"speed": 1, "lit": 0}
	if req, err := s.Dispatch("tick", v); err == nil || len(req) != 0 || s.State()["a"]["count"] != 0 || v["speed"] != 1 {
		t.Fatal(req, err, v, s.State())
	}
	v["lit"] = 1
	req, err := s.Dispatch("tick", v)
	if err != nil || len(req) != 2 || req[0].Mod != "a" || req[1].Mod != "b" || req[1].Value != 1 || v["speed"] != 3 {
		t.Fatal(req, err)
	}
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	other := open(t, o).NewSession()
	if other.State()["a"]["count"] != 0 {
		t.Fatal("shared state")
	}
	if err := other.Restore(data); err != nil {
		t.Fatal(err)
	}
	if req, err = other.Dispatch("tick", v); err != nil || req[1].Value != 2 {
		t.Fatal(req, err)
	}
	if err := other.Restore(bytes.ReplaceAll(data, []byte("count"), []byte("other"))); err == nil || other.State()["a"]["count"] != 2 {
		t.Fatal("corrupt restore")
	}
	run(t, o, "order", "b", "a")
	if open(t, o).NewSession().Restore(data) == nil {
		t.Fatal("changed order accepted")
	}
	run(t, o, "reset")
	write(t, filepath.Join(o.Dir, "a", "game.tmod"), []byte("var count=0;func tick(){}"))
	if open(t, o).NewSession().Restore(data) == nil {
		t.Fatal("changed script accepted")
	}
}

func TestAtomicInstallAndDependencies(t *testing.T) {
	o := options(t)
	src := filepath.Join(t.TempDir(), "patch")
	folder(t, src, `{"id":"patch","requires":["forge"]}`, `func tick(){give("forge:key",1)}`)
	write(t, filepath.Join(src, "records.json"), []byte(`{"records":[{"kind":"item","id":"forge:key","fields":{"value":5}}]}`))
	run(t, o, "install", src)
	if o.Command(io.Discard, "verify") == nil {
		t.Fatal("missing master")
	}
	master := filepath.Join(o.Dir, "forge")
	folder(t, master, `{"id":"forge"}`, "")
	write(t, filepath.Join(master, "records.json"), []byte(`{"records":[{"kind":"item","id":"forge:key","fields":{"value":4}}]}`))
	run(t, o, "verify")
	if e, _ := open(t, o).Records().Get("forge:key"); e.Fields["value"] != 5.0 {
		t.Fatal(e)
	}
	bad := filepath.Join(t.TempDir(), "bad")
	folder(t, bad, `{"id":"bad"}`, `func tick(){give("forge:key",1)}`)
	write(t, filepath.Join(bad, "records.json"), []byte(`{"records":[{"kind":"item","id":"@game:coin","fields":{"value":5}}]}`))
	if o.Install(bad) == nil {
		t.Fatal("allowed undeclared action")
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "bad")); !os.IsNotExist(err) {
		t.Fatal("left failed install")
	}
	write(t, filepath.Join(master, "game.tmod"), []byte("func tick(){for{}}"))
	m := open(t, o)
	if _, ok := m.Records().Get("forge:key"); ok || m.Verify() == nil {
		t.Fatal("partially mounted broken mod")
	}
}

func TestLargeList(t *testing.T) {
	o := options(t)
	for i := range 1024 {
		id := fmt.Sprintf("m%04d", i)
		folder(t, filepath.Join(o.Dir, id), fmt.Sprintf(`{"id":%q}`, id), "func tick(){}")
	}
	m := open(t, o)
	if err := m.Verify(); err != nil || m.List()[1023].Order != 1024 {
		t.Fatal(err)
	}
}

func TestOrderingHints(t *testing.T) {
	o := options(t)
	for id, manifest := range map[string]string{
		"a": `{"id":"a","load_after":["b","absent"]}`,
		"b": `{"id":"b"}`,
		"c": `{"id":"c","load_before":["b"]}`,
		"d": `{"id":"d","requires":["a"],"load_before":["a"]}`,
	} {
		folder(t, filepath.Join(o.Dir, id), manifest, "func tick(){}")
	}
	m := open(t, o)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	for i, c := range m.List() {
		if c.Order != []int{3, 2, 1, 4}[i] {
			t.Fatal(m.List())
		}
	}
	run(t, o, "disable", "c")
	if p := open(t, o).List(); p[1].Order != 1 || p[0].Order != 2 {
		t.Fatal(p)
	}
}

func TestBoundedCommands(t *testing.T) {
	o := options(t)
	o.Actions["give"] = scripting.Action{Target: "item", Min: 1, Max: 2, Whole: true}
	for _, amount := range []string{"3", "1.5", "1/lit"} {
		folder(t, filepath.Join(o.Dir, "a"), `{"id":"a"}`, "var count=0;func tick(){count=1;speed=8;give(\"@game:coin\","+amount+")}")
		m := open(t, o)
		if err := m.Verify(); err != nil {
			t.Fatal(err)
		}
		v := scripting.Values{"speed": 1, "lit": 0}
		if requests, err := m.Session().Dispatch("tick", v); err == nil || len(requests) != 0 || v["speed"] != 1 || m.Session().State()["a"]["count"] != 0 {
			t.Fatal(amount, err, requests)
		}
	}
}

func TestRecordAssetOwnership(t *testing.T) {
	o := options(t)
	o.Content.Schema["model"] = records.Kind{"mesh": {Type: records.Asset}}
	pack(t, filepath.Join(o.Dir, "library.pak"), "mesh data")
	src := filepath.Join(o.Dir, "scene")
	folder(t, src, `{"id":"scene"}`, "")
	write(t, filepath.Join(src, "records.json"), []byte(`{"records":[{"kind":"model","id":"scene:house","fields":{"mesh":"01000000-0000-0000-0000-000000000000"}}]}`))
	m := open(t, o)
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatal("accepted undeclared provider", err)
	}
	if _, ok := m.Records().Get("scene:house"); ok {
		t.Fatal("invalid model escaped")
	}
	folder(t, src, `{"id":"scene","requires":["library"]}`, "")
	if err := open(t, o).Verify(); err != nil {
		t.Fatal(err)
	}
	folder(t, src, `{"id":"scene"}`, "")
	pack(t, filepath.Join(src, "assets.pak"), "own data")
	if err := open(t, o).Verify(); err != nil {
		t.Fatal(err)
	}
}

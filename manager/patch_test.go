package manager_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

func patchStack(t *testing.T) manager.Options {
	t.Helper()
	o := manager.Options{Dir: t.TempDir(), OpenPack: openFixture, Content: &records.Definition{
		Schema: records.Schema{"place": {
			"name":  {Type: records.Text},
			"open":  {Type: records.Flag, Optional: true},
			"exit":  {Type: records.Ref, Target: "place", Optional: true},
			"route": {Type: records.Refs, Target: "place", Optional: true},
			"mesh":  {Type: records.Asset, Optional: true},
		}},
		Base: []records.Record{{Kind: "place", ID: "@game:gate", Fields: map[string]any{"name": "Town gate", "route": []string{"@game:gate"}}}},
	}}
	add := func(id, manifest, changes string) {
		dir := filepath.Join(o.Dir, id)
		folder(t, dir, manifest, "")
		write(t, filepath.Join(dir, "records.json"), []byte(`{"records":[`+changes+`]}`))
	}
	add("station", `{"id":"station"}`, `{"kind":"place","id":"station:town","fields":{"name":"Town"}}`)
	add("roads", `{"id":"roads"}`, `{"kind":"place","id":"roads:path","fields":{"name":"Path"}}`)
	add("island", `{"id":"island"}`, `{"kind":"place","id":"island:port","fields":{"name":"Port"}}`)
	pack(t, filepath.Join(o.Dir, "art.pak"), "art")
	pack(t, filepath.Join(o.Dir, "zskin.pak"), "skin")
	guid := (assets.GUID{1}).String()
	add("one", `{"id":"one","requires":["art","roads","station"],"conflicts":["blocked"]}`, fmt.Sprintf(`
		{"id":"@game:gate","kind":"place","fields":{"exit":"station:town","route":{"add":["roads:path"]},"mesh":%q,"open":true}},
		{"id":"station:town","kind":"place","fields":{"name":"unused:text"}}`, guid))
	add("two", `{"id":"two","requires":["art","island","station"]}`, fmt.Sprintf(`
		{"id":"@game:gate","kind":"place","fields":{"exit":"island:port","route":{"add":["station:town"]},"mesh":%q}}`, guid))
	return o
}

func TestPatchWinningFields(t *testing.T) {
	o := patchStack(t)
	m := open(t, o)
	before := m.Records().List("")
	dest := filepath.Join(t.TempDir(), "aaa")
	if err := m.WritePatch(dest); err != nil {
		t.Fatal(err, m.List())
	}
	if !reflect.DeepEqual(before, m.Records().List("")) {
		t.Fatal("patch changed live records")
	}
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	read := func(path, name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(path, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var header manager.Manifest
	if err := json.Unmarshal(read(dest, "mod.json"), &header); err != nil {
		t.Fatal(err)
	}
	if header.ID != "aaa" || !slices.Equal(header.Requires, []string{"island", "one", "roads", "station", "two", "zskin"}) {
		t.Fatal(header)
	}
	second := filepath.Join(t.TempDir(), "aaa")
	run(t, o, "patch", second)
	for _, name := range []string{"mod.json", "records.json"} {
		if !bytes.Equal(read(dest, name), read(second, name)) {
			t.Fatal("unstable output", name)
		}
	}
	var file struct {
		Records []records.Record `json:"records"`
	}
	if err := json.Unmarshal(read(dest, "records.json"), &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Records) != 2 || file.Records[0].ID != "@game:gate" || file.Records[1].ID != "station:town" || file.Records[1].Fields["name"] != "unused:text" {
		t.Fatal(file)
	}
	fields := file.Records[0].Fields
	if len(fields) != 3 || fields["exit"] != "island:port" || fields["mesh"] != (assets.GUID{1}).String() ||
		!reflect.DeepEqual(fields["route"], []any{"@game:gate", "roads:path", "station:town"}) {
		t.Fatal(fields)
	}
	if err := o.Install(dest); err != nil {
		t.Fatal(err)
	}
	run(t, o, "order", "aaa", "two", "one")
	patched := open(t, o)
	if err := patched.Verify(); err != nil {
		t.Fatal(err)
	}
	e, _ := patched.Records().Get("@game:gate")
	if !reflect.DeepEqual(e.Fields, before[0].Fields) || !slices.Equal(e.Sources["exit"], []string{"two", "one", "aaa"}) || !slices.Equal(e.Sources["open"], []string{"one"}) {
		t.Fatal("patch did not pin winners without touching other fields", e)
	}
}

func TestPatchRejectsUnsafeOutput(t *testing.T) {
	o := patchStack(t)
	m := open(t, o)
	parent := t.TempDir()
	for _, name := range []string{"one", "blocked", "bad name", "inactive.disabled"} {
		if err := m.WritePatch(filepath.Join(parent, name)); err == nil {
			t.Fatal(name)
		}
	}
	reject := errors.New("patch forbidden by game")
	o.ValidateContent = func(c *records.Catalog) error {
		e, _ := c.Get("@game:gate")
		if slices.Contains(e.Sources["exit"], "review") {
			return reject
		}
		return nil
	}
	if err := open(t, o).WritePatch(filepath.Join(parent, "review")); !errors.Is(err, reject) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(parent); err != nil || len(files) != 0 {
		t.Fatal("left partial output", files, err)
	}
	existing := filepath.Join(parent, "existing")
	if err := os.Mkdir(existing, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.WritePatch(existing); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(existing); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	link := filepath.Join(parent, "link")
	if err := os.Symlink(existing, link); err == nil {
		if err := m.WritePatch(link); !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
}

func TestPatchIgnoresAssetOnlyConflicts(t *testing.T) {
	o := options(t)
	pack(t, filepath.Join(o.Dir, "a.pak"), "first")
	pack(t, filepath.Join(o.Dir, "b.pak"), "second")
	m := open(t, o)
	dest := filepath.Join(t.TempDir(), "patch")
	if len(m.Overrides()) != 1 || m.WritePatch(dest) == nil {
		t.Fatal("generated empty patch")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

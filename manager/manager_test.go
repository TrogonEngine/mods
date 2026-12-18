package manager_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contract "github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/scripting"
)

var api = scripting.API{"tick": {"speed": {Min: 0, Max: 10}, "lit": {ReadOnly: true}}}

func write(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func folder(t *testing.T, path, manifest, script string) {
	t.Helper()
	write(t, filepath.Join(path, "mod.json"), []byte(manifest))
	if script != "" {
		write(t, filepath.Join(path, "game.tmod"), []byte(script))
	}
}

// One baked blob per fixture. The real archive format is tested by assets.
type fixture []byte

func (f fixture) Len() int               { return 1 }
func (f fixture) GUIDs() []contract.GUID { return []contract.GUID{{1}} }
func (f fixture) EntrySize(g contract.GUID) (int64, bool) {
	return int64(len(f)), g == (contract.GUID{1})
}
func (f fixture) Read(g contract.GUID) ([]byte, error) { return f, nil }
func openFixture(r io.ReaderAt, size int64, remaining int, limit int64) (manager.Pack, error) {
	b := make(fixture, size)
	_, err := r.ReadAt(b, 0)
	return b, err
}
func pack(t *testing.T, path, value string) {
	t.Helper()
	write(t, path, contract.EncodeBlob(contract.GUID{1}, []byte(value)))
}

func open(t *testing.T, o manager.Options) *manager.Manager {
	t.Helper()
	m, err := manager.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}

func run(t *testing.T, o manager.Options, args ...string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := o.Command(&buf, args...); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return buf.String()
}

func TestLoadout(t *testing.T) {
	o := manager.Options{OpenPack: openFixture, Dir: t.TempDir(), API: api}
	folder(t, filepath.Join(o.Dir, "a"), `{"id":"a","requires":["base"]}`, `func tick(){ speed = speed * 2 }`)
	folder(t, filepath.Join(o.Dir, "z"), `{"id":"base"}`, `func tick(){ speed = speed + 2 }`)
	folder(t, filepath.Join(o.Dir, "b"), `{"id":"b"}`, `func tick(){ speed = speed + 1 }`)
	pack(t, filepath.Join(o.Dir, "a", "assets.pak"), "a")
	pack(t, filepath.Join(o.Dir, "b", "assets.pak"), "b")
	check := func(want float64, asset string) {
		t.Helper()
		m := open(t, o)
		v := scripting.Values{"speed": 1, "lit": 1}
		if err := m.Emit("tick", v); err != nil || v["speed"] != want {
			t.Fatalf("got %v, %v, want %v. %+v", v, err, want, m.List())
		}
		got, found, err := m.Read(contract.GUID{1})
		if err != nil || !found || !bytes.Equal(got, contract.EncodeBlob(contract.GUID{1}, []byte(asset))) {
			t.Fatalf("expected %s override: %v", asset, err)
		}
	}
	check(8, "a")
	run(t, o, "order", "base", "a", "b")
	check(7, "b")
	run(t, o, "disable", "base")
	check(2, "b")
	if err := o.Command(io.Discard, "verify"); err == nil || !strings.Contains(err.Error(), "requires") {
		t.Fatalf("dependent verified: %v", err)
	}
	run(t, o, "enable", "base")
	check(7, "b")
	for _, args := range [][]string{{"order", "b", "b"}, {"disable", "base", "missing"}, {"enable"}, {"unknown"}} {
		if o.Command(io.Discard, args...) == nil {
			t.Fatal(args)
		}
	}
	check(7, "b")
	run(t, o, "reset")
	check(8, "a")
	run(t, o, "verify")
}

func TestFailuresAreLocal(t *testing.T) {
	o := manager.Options{OpenPack: openFixture, Dir: t.TempDir(), API: api}
	for name, manifest := range map[string]string{
		"a": `{"id":"a","conflicts":["b"]}`,
		"b": `{"id":"b"}`,
		"c": `{"id":"c","requires":["d"]}`,
		"d": `{"id":"d","requires":["c"]}`,
		"e": `{"id":"e","requires":["nothing"]}`,
		"f": `{"id":"twice"}`,
		"g": `{"id":"twice"}`,
		"h": `{"id":"h","typo":true}`,
		"i": `{"id":"../bad"}`,
	} {
		folder(t, filepath.Join(o.Dir, name), manifest, `func tick(){speed=1}`)
	}
	m := open(t, o)
	for _, c := range m.List() {
		if c.ID == "a" && c.Order == 1 {
			continue
		}
		if c.Problem == "" || c.Order != 0 {
			t.Fatalf("expected rejection: %+v", c)
		}
	}
	for _, reason := range []string{"conflicts", "cycle", "unavailable", "duplicate", "unknown field", "invalid manifest"} {
		if !strings.Contains(run(t, o, "list"), reason) {
			t.Fatal(reason)
		}
	}
	run(t, o, "disable", "a")
	if got := open(t, o).List()[1]; got.ID != "b" || got.Order != 1 {
		t.Fatal(got)
	}
}

func TestInstall(t *testing.T) {
	o := manager.Options{OpenPack: openFixture, Dir: filepath.Join(t.TempDir(), "mods"), API: api}
	src := filepath.Join(t.TempDir(), "example")
	folder(t, src, `{"id":"example"}`, `func tick(){speed=2}`)
	pack(t, filepath.Join(src, "assets.pak"), "v1")
	write(t, filepath.Join(src, "extra.txt"), []byte("ignored"))
	run(t, o, "install", src)
	if _, err := os.Stat(filepath.Join(o.Dir, "example", "extra.txt")); !os.IsNotExist(err) {
		t.Fatal("copied unrelated file")
	}
	if err := o.Install(src); err == nil {
		t.Fatal("duplicate install")
	}
	f := filepath.Join(t.TempDir(), "art.pak")
	pack(t, f, "art")
	run(t, o, "install", f)
	run(t, o, "verify")
	run(t, o, "disable", "art")
	if !open(t, o).List()[0].Disabled {
		t.Fatal("pack toggle did not persist")
	}
	bad := filepath.Join(t.TempDir(), "bad")
	folder(t, bad, `{"id":"bad"}`, "func tick(){ for {} }")
	if o.Install(bad) == nil {
		t.Fatal("installed bad script")
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "bad")); !os.IsNotExist(err) {
		t.Fatal("failed install left a partial mod")
	}
}

func TestNoEscapesAndBadSettings(t *testing.T) {
	o := manager.Options{OpenPack: openFixture, Dir: t.TempDir(), API: api}
	path := filepath.Join(t.TempDir(), "external.pak")
	pack(t, path, "outside")
	folder(t, filepath.Join(o.Dir, "test"), `{"id":"test"}`, "")
	if err := os.Symlink(path, filepath.Join(o.Dir, "test", "assets.pak")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(path, filepath.Join(o.Dir, "link.pak")); err != nil {
		t.Fatal(err)
	}
	if list := open(t, o).List(); len(list) != 1 || list[0].Order != 0 {
		t.Fatal(list)
	}
	write(t, filepath.Join(o.Dir, "loadout.json"), []byte(`{"disabled":"bad"}`))
	if _, err := manager.Open(o); err == nil {
		t.Fatal("invalid settings silently enabled mods")
	}
}

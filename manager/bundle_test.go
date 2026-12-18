package manager_test

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trogonengine/mods/manager"
)

func TestBundleAndSync(t *testing.T) {
	o := options(t)
	o.BuildID = "meadow"
	folder(t, filepath.Join(o.Dir, "nested"), `{"id":"route","requires":["winter"]}`, `func tick(){speed=2}`)
	write(t, filepath.Join(o.Dir, "nested", "records.json"), []byte(`{"records":[{"kind":"item","id":"@game:coin","fields":{"value":2}}]}`))
	pack(t, filepath.Join(o.Dir, "winter.pak"), "snow")
	pack(t, filepath.Join(o.Dir, "nested", "assets.pak"), "tree")
	folder(t, filepath.Join(o.Dir, "extra"), `{"id":"extra"}`, `func tick(){}`)
	run(t, o, "disable", "extra")
	dst := t.TempDir()
	lock := filepath.Join(dst, "setup.json")
	write(t, lock, []byte(run(t, o, "lock")))
	run(t, o, "check", lock)
	bundle := filepath.Join(dst, "adventure.tmods")
	run(t, o, "bundle", bundle)
	if err := o.Bundle(bundle); err == nil {
		t.Fatal("overwrote bundle")
	}
	copy := o
	copy.Dir = filepath.Join(dst, "mods")
	run(t, copy, "unpack", bundle, copy.Dir)
	if err := copy.Unpack(bundle, copy.Dir); err == nil {
		t.Fatal("overwrote installation")
	}
	run(t, copy, "check", lock)
	if got := run(t, copy, "lock"); got != run(t, o, "lock") || strings.Contains(got, "extra") {
		t.Fatal(got)
	}
	m := open(t, copy)
	if len(m.List()) != 2 || m.List()[0].ID != "winter" || m.List()[1].ID != "route" {
		t.Fatal(m.List())
	}
	k, err := m.Lock()
	if err != nil {
		t.Fatal(err)
	}
	k.Mods[0].Hash = strings.Repeat("0", 64)
	if err = m.CheckLock(k); err == nil || !strings.Contains(err.Error(), "winter") {
		t.Fatal(err)
	}
	folder(t, filepath.Join(copy.Dir, "new"), `{"id":"new"}`, `func tick(){}`)
	if copy.Command(io.Discard, "check", lock) == nil {
		t.Fatal("extra mod allowed")
	}
	run(t, copy, "sync", lock)
	run(t, copy, "check", lock)
	run(t, copy, "disable", "winter")
	run(t, copy, "sync", lock)
	run(t, copy, "check", lock)
	before := run(t, copy, "lock")
	if copy.Sync(k) == nil || before != run(t, copy, "lock") {
		t.Fatal("mismatch changed loadout")
	}
	other := copy
	other.BuildID = "island"
	if other.Command(io.Discard, "check", lock) == nil || other.Command(io.Discard, "sync", lock) == nil {
		t.Fatal("accepted another build")
	}
}

func TestBundleRejectsInvalidContent(t *testing.T) {
	o := options(t)
	folder(t, filepath.Join(o.Dir, "a"), `{"id":"a"}`, `func tick(){}`)
	lock := run(t, o, "lock")
	for _, bad := range []string{lock + lock, strings.Repeat(" ", manager.MaxLockBytes+1), `{"mods":null}`, strings.Replace(lock, `"id"`, `"id":"a","id"`, 1)} {
		if _, err := manager.ReadLock(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted malformed lock")
		}
	}
	for _, name := range []string{"mod0001/game.tmod", "../other", "mod0001/../../something", "mod0001/mod.json", "loadout.json", "mod0001/main.exe"} {
		dir := t.TempDir()
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for _, entry := range [][2]string{{"lock.json", lock}, {"mod0001/mod.json", `{"id":"a"}`}, {name, `func tick(){speed=2}`}} {
			w, err := z.CreateHeader(&zip.FileHeader{Name: entry[0], Method: zip.Store})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(w, entry[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "bad.tmods")
		write(t, path, b.Bytes())
		if o.Unpack(path, filepath.Join(dir, "mods")) == nil {
			t.Fatal("accepted", name)
		}
		if list, _ := os.ReadDir(dir); len(list) != 1 {
			t.Fatal("partial extraction", list)
		}
	}
}

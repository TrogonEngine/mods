package manager_test

import (
	"path/filepath"
	"strings"
	"testing"

	contract "github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/scripting"
)

func TestScriptBoundary(t *testing.T) {
	o := manager.Options{OpenPack: openFixture, Dir: t.TempDir(), API: api}
	dir := filepath.Join(o.Dir, "mod")
	pack(t, filepath.Join(dir, "assets.pak"), "blocked")
	for _, source := range []string{
		"func tick(){ for {} }",
		"func tick(){ speed = 1e10000 }",
		"func tick(){ speed = unknown }",
		"func tick(){ lit = 2 }",
		"func tick(){ speed = call() }",
		"func tick(){ speed = 1 << 4 }",
		"func tick(){ speed = 1; os.Exit(1) }",
		"func tick(){ go tick() }",
		"func tick(){};func tick(){}",
		"func unknown(){}",
		"func tick(a int){}",
		"import \"os\"",
		"func tick(){" + strings.Repeat("speed=1;", 200) + "}",
		"func tick(){speed=" + strings.Repeat("(", 40) + "1" + strings.Repeat(")", 40) + "}",
		strings.Repeat(" ", 17000),
	} {
		folder(t, dir, `{"id":"bad"}`, source)
		m := open(t, o)
		if m.Verify() == nil {
			t.Fatalf("accepted invalid script %.90q %+v", source, m.List())
		}
		if _, found, _ := m.Read(contract.GUID{1}); found {
			t.Fatal("mounted only part of mod")
		}
	}
	folder(t, dir, `{"id":"bad"}`, "func tick(){}")
	o.API = nil
	if open(t, o).Verify() == nil {
		t.Fatal("scripts must require host support")
	}
}

func TestHandlers(t *testing.T) {
	o := manager.Options{OpenPack: openFixture, Dir: t.TempDir(), API: api}
	folder(t, filepath.Join(o.Dir, "first"), `{"id":"first"}`, `func tick(){
  speed=2
  if lit != 0 && 1/lit > 0 {speed=speed+lit} else {speed=99}
 }`)
	folder(t, filepath.Join(o.Dir, "second"), `{"id":"second"}`, `func tick(){speed=5; speed=1/lit}`)
	folder(t, filepath.Join(o.Dir, "third"), `{"id":"third"}`, `func tick(){speed=speed-1}`)
	m := open(t, o)
	if !m.Handles("tick") || m.Handles("start") {
		t.Fatal("incorrect subscriptions")
	}
	v := scripting.Values{"speed": 0, "lit": 0}
	if err := m.Emit("tick", v); err == nil || !strings.Contains(err.Error(), "second") || v["speed"] != 9 {
		t.Fatalf("expected rollback and continuation: %v %v", v, err)
	}
	v["lit"] = 1
	if err := m.Emit("tick", v); err != nil || v["speed"] != 0 {
		t.Fatalf("%v %v", v, err)
	}
	if err := m.Emit("tick", nil); err == nil {
		t.Fatal("accepted missing fields")
	}
}

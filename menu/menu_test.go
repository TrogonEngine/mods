package menu

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/trogonengine/core/contracts/platform"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/scripting"
)

func TestMenu(t *testing.T) {
	o := manager.Options{Dir: t.TempDir(), API: scripting.API{"start": {}}}
	m := New(nil, o)
	if err := m.Init(nil); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(nil)
	m.key(platform.KeyF1)
	if !m.Visible || m.paint() == nil || len(m.items) != 0 {
		t.Fatal("empty menu")
	}
	for i := range visibleRows + 2 {
		name := fmt.Sprintf("item%d", i)
		dir := filepath.Join(o.Dir, name)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for file, s := range map[string]string{"mod.json": fmt.Sprintf(`{"id":%q}`, name), "game.tmod": "func start(){}"} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(s), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	m.key(platform.KeyR)
	if len(m.items) != 8 {
		t.Fatal(m.items)
	}
	for range 10 {
		m.key(platform.KeyDown)
	}
	if m.top != 2 || m.selected != 7 {
		t.Fatalf("end: %d/%d", m.top, m.selected)
	}
	m.pointer(row(1).Min.Add(image.Pt(4, 4)), true)
	if m.selected != 3 {
		t.Fatal("wrong row after scroll")
	}
	m.pointer(image.Pt(640, 330), true)
	if !m.items[3].Disabled {
		t.Fatal("click failed")
	}
	m.key(platform.KeyEnter)
	m.key(platform.KeyPageUp)
	if m.items[2].ID != "item3" || m.selected != 2 || m.items[2].Disabled {
		t.Fatal(m.items)
	}
	m.key(platform.KeyEscape)
	if m.Visible {
		t.Fatal("failed to close")
	}
	m.key(platform.KeyF1)
	if m.items[2].ID != "item3" {
		t.Fatal("order did not persist")
	}
	if err := os.WriteFile(filepath.Join(o.Dir, "loadout.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	m.key(platform.KeyR)
	if !m.failed || m.paint() == nil || len(m.items) != 0 {
		t.Fatal("invalid loadout kept stale results")
	}
}

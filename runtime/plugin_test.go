package runtime_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/runtime"
	"github.com/trogonengine/mods/scripting"
)

type game struct {
	core.BasePlugin
	speed float64
}

func (*game) ID() string                  { return "game" }
func (*game) Requires() []core.Capability { return []core.Capability{runtime.CapMods} }
func (g *game) Init(app *core.App) error {
	m := app.MustResource[*manager.Manager]()
	v := scripting.Values{"speed": 4}
	if err := m.Emit("start", v); err != nil {
		return err
	}
	g.speed = v["speed"]
	return nil
}

func TestHeadlessLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sprint")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"mod.json": `{"id":"sprint"}`, "game.tmod": "func start() { speed = speed * 2 }"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	o := manager.Options{Dir: dir, API: scripting.API{"start": {"speed": {Min: 1, Max: 10}}}}
	run := func(want float64) {
		t.Helper()
		g := new(game)
		app := core.NewApp(g, runtime.NewPlugin(o))
		if err := app.Start(); err != nil {
			t.Fatal(err)
		}
		if g.speed != want {
			t.Errorf("speed %g, want %g", g.speed, want)
		}
		if err := app.Shutdown(); err != nil {
			t.Fatal(err)
		}
		if app.HasResource[*manager.Manager]() {
			t.Fatal("resource survived shutdown")
		}
	}
	run(8)
	if err := o.SetEnabled("sprint", false); err != nil {
		t.Fatal(err)
	}
	run(4)
	if err := os.WriteFile(filepath.Join(dir, "loadout.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	run(4)
}

package manager_test

import (
	"io"
	"path/filepath"
	"testing"
)

func TestEnableTree(t *testing.T) {
	o := options(t)
	mod := func(id, manifest string) { folder(t, filepath.Join(o.Dir, id), manifest, "func tick(){}") }
	mod("core", `{"id":"core"}`)
	mod("world", `{"id":"world","requires":["core"]}`)
	mod("route", `{"id":"route","requires":["world"],"load_after":["hint"]}`)
	mod("hint", `{"id":"hint","conflicts":["core"]}`)
	run(t, o, "disable", "core", "world", "route", "hint")
	run(t, o, "enable-tree", "route")
	run(t, o, "verify")
	list := open(t, o).List()
	for _, item := range list {
		if item.Disabled != (item.ID == "hint") {
			t.Fatal(list)
		}
	}
	before := run(t, o, "lock")
	for _, ids := range [][]string{{"enable-tree", "hint"}, {"enable-tree", "missing"}, {"enable-tree"}} {
		if err := o.Command(io.Discard, ids...); err == nil {
			t.Fatalf("accepted %v", ids)
		}
		if before != run(t, o, "lock") {
			t.Fatalf("bad selection changed prior setup %v", ids)
		}
	}
}

package rigs_test

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/rigs"
)

func options() manager.Options {
	schema := rigs.Schema()
	schema["model"] = records.Kind{"mesh": {Type: records.Asset}}
	return manager.Options{Dir: "examples", ValidateContent: rigs.Validate, Content: &records.Definition{
		Schema: schema, Base: []records.Record{
			{Kind: "model", ID: "@game:cube", Fields: map[string]any{"mesh": "0193a000-0000-7000-8000-000000000001"}},
			{Kind: "model", ID: "@game:sphere", Fields: map[string]any{"mesh": "0193a000-0000-7000-8000-000000000002"}},
		},
	}}
}

func ExampleLibrary_Sample() {
	m, err := manager.Open(options())
	if err != nil {
		panic(err)
	}
	defer m.Close()
	lib, err := rigs.New(m)
	if err != nil {
		panic(err)
	}
	for _, time := range []float64{0, 1, 2} {
		p, err := lib.Sample("scout:trail", "scout:wave", time)
		if err != nil {
			panic(err)
		}
		lamp := p.Attachments[0]
		fmt.Printf("%s at %.2f, %.2f\n", lamp.Slot, lamp.Model[12], lamp.Model[13])
	}
	// Output:
	// hand at 2.25, 2.00
	// hand at 1.00, 3.25
	// hand at 2.25, 2.00
}

func withPatch(t *testing.T, patch string) *manager.Manager {
	t.Helper()
	o := options()
	if patch != "" {
		o.Dir = t.TempDir()
		if err := o.Install("examples/scout"); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(o.Dir, "extra")
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for file, data := range map[string]string{"mod.json": `{"id":"extra","requires":["scout"]}`, "records.json": `{"records":[` + patch + `]}`} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	m, err := manager.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	return m
}

func library(t *testing.T, patch string) *rigs.Library {
	t.Helper()
	m := withPatch(t, patch)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	l, err := rigs.New(m)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 1e-5 }

func TestMeshPaletteAndEquipment(t *testing.T) {
	l := library(t, "")
	p, err := l.Sample("scout:trail", "scout:wave", .5)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := l.Duration("scout:wave"); !ok || n != 2 || p.Color != [3]float32{1, .8, 1} || p.Joints[2] != "scout:hand" {
		t.Fatal(n, p)
	}
	// The hand's bind point (2,2,0) must follow its parent's 45-degree turn.
	m := p.Skin[2]
	x, y := 2*m[0]+2*m[4]+m[12], 2*m[1]+2*m[5]+m[13]
	if !near(x, 1.7071068) || !near(y, 2.7071068) || !near(p.Model[2][12], x) || !near(p.Model[2][13], y) {
		t.Fatal(m, p.Model[2])
	}
	p.Joints[2] = "corrupt"
	other, err := l.SampleWith("scout:trail", "", 0, map[string]string{"hand": "scout:orb"})
	if err != nil || other.Attachments[0].ID != "scout:orb" || other.Joints[2] != "scout:hand" {
		t.Fatal(other, err)
	}
	empty, err := l.SampleWith("scout:trail", "", 0, map[string]string{"hand": ""})
	if err != nil || len(empty.Attachments) > 0 {
		t.Fatal(empty, err)
	}
	if _, err = l.SampleWith("scout:trail", "", 0, map[string]string{"wrong": "scout:orb"}); err == nil {
		t.Fatal("accepted wrong slot")
	}
	p, err = l.Sample("scout:trail", "", 0)
	if err != nil || p.Attachments[0].ID != "scout:lamp" {
		t.Fatal("preset mutated", err)
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), -1} {
		if _, err := l.Sample("scout:trail", "scout:wave", v); err == nil {
			t.Fatal(v)
		}
	}
}

func TestOutOfOrderBindAndStep(t *testing.T) {
	l := library(t, `
	{"kind":"rig","id":"scout:bones","fields":{"joints":["scout:hand","scout:root","scout:shoulder"]}},
	{"kind":"joint","id":"scout:root","fields":{"pitch":17,"scale":1.5}},
	{"kind":"joint","id":"scout:shoulder","fields":{"yaw":60,"scale":0.75}},
	{"kind":"channel","id":"scout:lift","fields":{"step":true}},
	{"kind":"motion","id":"scout:wave","fields":{"loop":false}}`)
	joints, ok := l.Skeleton("scout:bones")
	if !ok || joints[0].Parent != 2 || joints[1].Parent != -1 || joints[2].Parent != 1 {
		t.Fatal(joints)
	}
	for _, time := range []float64{0, .9, 10} {
		p, err := l.Sample("scout:trail", "scout:wave", time)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range p.Skin {
			for i, x := range m {
				want := float32(0)
				if i%5 == 0 {
					want = 1
				}
				if !near(x, want) {
					t.Fatalf("bind not identity %v", m)
				}
			}
		}
	}
	p, err := l.Sample("scout:trail", "scout:wave", 1)
	if err != nil || near(p.Skin[0][0], 1) {
		t.Fatal(p, err)
	}
}

func TestInvalidModsAreAtomic(t *testing.T) {
	for _, tc := range []struct{ patch, want string }{
		{`{"kind":"joint","id":"scout:root","fields":{"parent":"scout:hand"}}`, "cycle"},
		{`{"kind":"rig","id":"scout:bones","fields":{"joints":["scout:hand"]}}`, "omits parent"},
		{`{"kind":"rig","id":"scout:bones","fields":{"joints":["scout:root","scout:root"]}}`, "duplicate"},
		{`{"kind":"bone_key","id":"scout:up","fields":{"time":0}}`, "ordered keys"},
		{`{"kind":"motion","id":"scout:wave","fields":{"channels":["scout:lift","scout:lift"]}}`, "already animated"},
		{`{"kind":"appearance","id":"scout:trail","fields":{"attachments":["scout:orb","scout:lamp"]}}`, "repeats slot"},
		{`{"kind":"joint","id":"extra:heel","fields":{"x":0}},{"kind":"attachment","id":"scout:lamp","fields":{"joint":"extra:heel"}}`, "outside its rig"},
		{`{"kind":"joint","id":"extra:heel","fields":{"x":0}},{"kind":"channel","id":"scout:lift","fields":{"joint":"extra:heel"}}`, "outside the rig"},
	} {
		m := withPatch(t, tc.patch)
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.patch, err)
		}
		if _, err := rigs.New(m); err != nil {
			t.Fatal("invalid mod escaped", err)
		}
	}
}

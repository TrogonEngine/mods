package actors_test

import (
	"bytes"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/actors"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/quests"
	"github.com/trogonengine/mods/records"
	nav "github.com/trogonengine/navigation"
)

func scene(t *testing.T) (manager.Options, actors.Plane) {
	t.Helper()
	grid, err := nav.Bake(12, 9, 0, []nav.Rect{{Min: nav.Cell{X: 5, Z: 3}, Max: nav.Cell{X: 6, Z: 5}}})
	if err != nil {
		t.Fatal(err)
	}
	plane := actors.Plane{Grid: grid, Origin: nav.Point{X: -5, Z: -4}}
	schema := quests.Schema()
	maps.Copy(schema["npc"], actors.Fields())
	base := []records.Record{
		{ID: "@game:l", Kind: "location", Fields: map[string]any{"name": "West", "x": -4, "y": 0, "z": 0, "radius": 1}},
		{ID: "@game:r", Kind: "location", Fields: map[string]any{"name": "East", "x": 5, "y": 0, "z": 0, "radius": 1}},
		{ID: "@game:b", Kind: "npc", Fields: map[string]any{"name": "B", "greeting": "Hi", "thanks": "Bye", "home": "@game:r", "patrol": []string{"@game:l"}, "pause": .25}},
		{ID: "@game:a", Kind: "npc", Fields: map[string]any{"name": "A", "greeting": "Hi", "thanks": "Bye", "home": "@game:l", "patrol": []string{"@game:r"}, "pause": .25}},
	}
	return manager.Options{Dir: t.TempDir(), Content: &records.Definition{Schema: schema, Base: base}, ValidateContent: plane.Validate}, plane
}

func newSim(t *testing.T, o manager.Options, p actors.Plane) *actors.Simulation {
	t.Helper()
	m, err := manager.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	s, err := p.New(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func step(t *testing.T, s *actors.Simulation) []actors.Arrival {
	t.Helper()
	got, err := s.Step(1.0 / 60)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func hash(s *actors.Simulation) uint64 {
	h := core.NewStateHasher(0)
	s.HashState(&h)
	return h.Sum64()
}

func TestPassingPatrolsAndReplay(t *testing.T) {
	o, p := scene(t)
	s := newSim(t, o, p)
	if s.Len() != 2 || s.At(0).ID != "@game:a" || s.At(1).ID != "@game:b" {
		t.Fatal("incorrect crowd order")
	}
	if err := s.Hold("@game:a", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSpeed("@game:b", 1.75); err != nil {
		t.Fatal(err)
	}
	for range 30 {
		step(t, s)
	}
	if s.At(0).X != -4 || s.At(1).X >= 5 {
		t.Fatal(s.At(0), s.At(1))
	}
	save, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	other := newSim(t, o, p)
	if err := other.Restore(save); err != nil || hash(other) != hash(s) {
		t.Fatal("restore", err)
	}
	for _, sim := range []*actors.Simulation{s, other} {
		if err := sim.Hold("@game:a", false); err != nil {
			t.Fatal(err)
		}
	}
	stops := map[string][]string{}
	for tick := range 1500 {
		a, b := step(t, s), step(t, other)
		if !slices.Equal(a, b) || hash(s) != hash(other) {
			t.Fatalf("replay mismatch at %d", tick)
		}
		for _, ev := range a {
			stops[ev.NPC] = append(stops[ev.NPC], ev.Location)
		}
		for i := range s.Len() {
			v := s.At(i)
			if !p.Grid.Open((nav.Point{X: v.X + 5, Z: v.Z + 4}).Cell()) {
				t.Fatal("walked through wall", v)
			}
		}
		if len(a) > 0 {
			data, err := s.Save()
			if err != nil {
				t.Fatal(err)
			}
			if err = other.Restore(data); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, id := range []string{"@game:a", "@game:b"} {
		if len(stops[id]) < 2 || stops[id][0] == stops[id][1] {
			t.Fatalf("missing round trip %v %+v %+v", stops, s.At(0), s.At(1))
		}
	}
}

func TestRejectedChangesAreAtomic(t *testing.T) {
	o, p := scene(t)
	s := newSim(t, o, p)
	save, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		step(t, s)
	}
	before := hash(s)
	if s.Hold("@game:ghost", true) == nil || s.SetSpeed("@game:a", math.NaN()) == nil {
		t.Fatal("invalid command")
	}
	if _, err := s.Step(0); err == nil {
		t.Fatal("invalid delta")
	}
	for _, bad := range [][]byte{
		bytes.Replace(save, []byte("@game:b"), []byte("@game:a"), 1),
		bytes.Replace(save, []byte(`"Leg":0`), []byte(`"Leg":20`), 1),
		bytes.Replace(save, []byte(`"Next":0`), []byte(`"Next":-1`), 1),
		bytes.Replace(save, []byte(`"X":1,`), []byte(`"X":5,`), 1),
	} {
		if s.Restore(bad) == nil || hash(s) != before {
			t.Fatalf("accepted or mutated state %s", bad)
		}
	}
	o.Content.Base[0].Fields["name"] = "Renamed"
	if newSim(t, o, p).Restore(save) == nil {
		t.Fatal("accepted other catalog")
	}
}

func TestBadPatchBlocked(t *testing.T) {
	o, p := scene(t)
	dir := filepath.Join(o.Dir, "wall")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{"mod.json": `{"id":"wall"}`, "records.json": `{"records":[{"kind":"location","id":"@game:r","fields":{"x":0}}]}`} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := manager.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err = m.Verify(); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatal("bad mod was not blocked", err)
	}
	s, err := p.New(m)
	if err != nil || s.At(1).X != 5 {
		t.Fatal("patch leaked into base catalog", err)
	}
	o.Content.Base[1].Fields["y"] = 5
	if _, err = manager.Base(o); err == nil {
		t.Fatal("accepted cross-floor patrol")
	}
}

func TestFullCrowd(t *testing.T) {
	o, _ := scene(t)
	grid, err := nav.Bake(64, 64, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	plane := actors.Plane{Grid: grid}
	o.ValidateContent = plane.Validate
	o.Content.Base = nil
	for i := range actors.MaxAgents {
		x, z := 4*(i%16), 4*(i/16)
		home, target := fmt.Sprintf("@game:h%d", i), fmt.Sprintf("@game:t%d", i)
		o.Content.Base = append(o.Content.Base,
			records.Record{ID: home, Kind: "location", Fields: map[string]any{"name": "home", "x": x, "y": 0, "z": z, "radius": .2}},
			records.Record{ID: target, Kind: "location", Fields: map[string]any{"name": "stop", "x": x + 2, "y": 0, "z": z + 1, "radius": .2}},
			records.Record{ID: fmt.Sprintf("@game:n%d", i), Kind: "npc", Fields: map[string]any{"name": "walker", "home": home, "greeting": "", "thanks": "", "patrol": []string{target}}},
		)
	}
	s := newSim(t, o, plane)
	total := 0
	for range 130 {
		total += len(step(t, s))
	}
	if total != actors.MaxAgents {
		t.Fatalf("only %d arrivals", total)
	}
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	resumed := newSim(t, o, plane)
	if err = resumed.Restore(data); err != nil || hash(s) != hash(resumed) {
		t.Fatal("full crowd restore", err)
	}
	extra := o.Content.Base[2]
	extra.ID = "@game:overflow"
	o.Content.Base = append(o.Content.Base, extra)
	if _, err := manager.Base(o); err == nil {
		t.Fatal("crowd limit ignored")
	}
}

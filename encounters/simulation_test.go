package encounters_test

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
	"github.com/trogonengine/mods/encounters"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	player = "@game:player"
	guard  = "@game:guard"
	foe    = "@game:raider"
)

func scene() manager.Options {
	schema := encounters.Schema()
	schema["npc"], schema["player"] = encounters.Fields(), encounters.Fields()
	schema["npc"]["name"] = records.Field{Type: records.Text, Optional: true}
	base := []records.Record{
		{ID: "@game:town", Kind: "faction", Fields: map[string]any{"name": "Town", "enemies": []string{"@game:band"}}},
		{ID: "@game:watch", Kind: "faction", Fields: map[string]any{"name": "Watch", "allies": []string{"@game:town"}}},
		{ID: "@game:pilgrims", Kind: "faction", Fields: map[string]any{"name": "Pilgrims", "allies": []string{"@game:watch"}}},
		{ID: "@game:band", Kind: "faction", Fields: map[string]any{"name": "Bandits"}},
		{ID: foe, Kind: "npc", Fields: map[string]any{"faction": "@game:band", "health": 15, "damage": 5}},
		{ID: player, Kind: "player", Fields: map[string]any{"faction": "@game:town", "damage": 4, "armor": 1}},
		{ID: guard, Kind: "npc", Fields: map[string]any{"faction": "@game:watch"}},
		{ID: "@game:merchant", Kind: "npc", Fields: map[string]any{"name": "Merchant"}},
	}
	return manager.Options{Content: &records.Definition{Schema: schema, Base: base}, ValidateContent: encounters.Validate}
}

func simulation(t *testing.T, o manager.Options) *encounters.Simulation {
	t.Helper()
	m, err := manager.Base(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	s, err := encounters.New(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func step(t *testing.T, s *encounters.Simulation, dt float64, p map[string]encounters.Position) []encounters.Event {
	t.Helper()
	out, err := s.Step(dt, p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func state(t *testing.T, s *encounters.Simulation, id string) encounters.Status {
	t.Helper()
	f, ok := s.Lookup(id)
	if !ok {
		t.Fatal("unknown", id)
	}
	return f
}

func digest(s *encounters.Simulation) uint64 {
	h := core.NewStateHasher(0)
	s.HashState(&h)
	return h.Sum64()
}

func TestAcquireChaseAndLoseTarget(t *testing.T) {
	s := simulation(t, scene())
	if s.Len() != 3 || s.At(0).ID != guard || s.Relation("@game:watch", "@game:town") != encounters.Ally ||
		s.Relation("@game:band", "@game:watch") != encounters.Enemy || s.Relation("@game:band", "@game:pilgrims") != encounters.Neutral ||
		s.Relation("@game:town", "unknown") != "" {
		t.Fatal("unexpected faction relationships or roster")
	}
	p := map[string]encounters.Position{guard: {X: -8}, player: {X: 8}, foe: {}}
	out := step(t, s, .1, p)
	if !slices.Contains(out, encounters.Event{Kind: "alert", Actor: foe, Target: guard}) || !slices.Contains(out, encounters.Event{Kind: "chase", Actor: guard, Target: foe}) || state(t, s, guard).Mode != encounters.Chase {
		t.Fatal("expected ally defense, inclusive radius, stable tie-break", out)
	}
	if out = step(t, s, .1, p); len(out) != 0 {
		t.Fatal("repeated transition", out)
	}
	p[player] = encounters.Position{Y: 2}
	out = step(t, s, .1, p)
	if !slices.Contains(out, encounters.Event{Kind: "lost", Actor: foe, Target: guard}) || state(t, s, foe).Target != player {
		t.Fatal(out)
	}
	if _, err := s.StepVisible(.1, p, func(a, b string) bool { return a != player && b != player }); err != nil || state(t, s, foe).Target != guard || state(t, s, player).Mode != "idle" {
		t.Fatal("line of sight", err)
	}
	delete(p, foe)
	out = step(t, s, .1, p)
	if len(out) != 2 || state(t, s, guard).Target != "" || state(t, s, foe).Mode != "idle" {
		t.Fatal("off-duty target", out)
	}
}

func TestEquipmentCooldownAndHealing(t *testing.T) {
	s := simulation(t, scene())
	p := map[string]encounters.Position{player: {X: 1}, foe: {}}
	if err := s.SetBonuses(player, 4, 2); err != nil {
		t.Fatal(err)
	}
	out := step(t, s, .1, p)
	if !slices.Contains(out, encounters.Event{Kind: "attack", Actor: player, Target: foe, Amount: 8}) ||
		!slices.Contains(out, encounters.Event{Kind: "damage", Actor: foe, Target: player, Amount: 2}) || state(t, s, player).HP != 98 || state(t, s, foe).HP != 7 {
		t.Fatal(out)
	}
	if err := s.Heal(player, 99); err != nil || state(t, s, player).HP != 100 {
		t.Fatal("heal cap", err)
	}
	for range 59 {
		if got := step(t, s, 1.0/60, p); len(got) > 0 {
			t.Fatal("attacked before ready", got)
		}
	}
	out = step(t, s, 1.0/60, p)
	if !slices.Contains(out, encounters.Event{Kind: "death", Actor: player, Target: foe, Amount: 7}) ||
		state(t, s, foe).Mode != "dead" || state(t, s, player).Target != "" || state(t, s, player).HP != 98 || s.Heal(foe, 1) == nil {
		t.Fatal("expected a lethal strike and the same turn's counterstrike", out)
	}
	if got := step(t, s, 1, p); len(got) > 0 {
		t.Fatal("repeated kill", got)
	}
}

func TestSimultaneousAttacks(t *testing.T) {
	o := scene()
	o.Content.Base[4].Fields["damage"] = 120
	o.Content.Base[5].Fields["damage"] = 20
	s := simulation(t, o)
	p := map[string]encounters.Position{player: {}, foe: {}, guard: {}}
	out := step(t, s, .1, p)
	deaths := []encounters.Event{}
	for _, e := range out {
		if e.Kind == "death" {
			deaths = append(deaths, e)
		}
	}
	if !slices.Equal(deaths, []encounters.Event{{Kind: "death", Actor: foe, Target: guard, Amount: 100}, {Kind: "death", Actor: player, Target: foe, Amount: 5}}) {
		t.Fatal(out)
	}
	o = scene()
	o.Content.Base[4].Fields["damage"] = 0
	s = simulation(t, o)
	out = step(t, s, 1, p)
	if state(t, s, foe).Mode != "idle" || state(t, s, guard).HP != 100 || state(t, s, foe).HP != 1 {
		t.Fatal("passive", out)
	}
}

func TestValidationAndRejectedInputs(t *testing.T) {
	for _, tc := range []struct {
		i     int
		name  string
		value any
	}{
		{0, "name", " "}, {0, "allies", []string{"@game:town"}}, {0, "enemies", []string{"@game:watch"}},
		{0, "enemies", []string{"@game:band", "@game:band"}}, {4, "attack_range", 9}, {7, "damage", 1},
	} {
		o := scene()
		o.Content.Base[tc.i].Fields[tc.name] = tc.value
		if _, err := manager.Base(o); err == nil {
			t.Fatalf("accepted %v", tc)
		}
	}
	for _, kind := range []string{"faction", "npc"} {
		o := scene()
		for i := 0; i <= encounters.MaxFighters; i++ {
			fields := map[string]any{"faction": "@game:town"}
			if kind == "faction" {
				fields = map[string]any{"name": "F"}
			}
			o.Content.Base = append(o.Content.Base, records.Record{ID: fmt.Sprintf("@game:extra%d", i), Kind: kind, Fields: fields})
		}
		if _, err := manager.Base(o); err == nil {
			t.Fatal("accepted too many", kind)
		}
	}
	s := simulation(t, scene())
	before := digest(s)
	if s.Heal(player, math.NaN()) == nil || s.Heal(guard, -1) == nil || s.SetBonuses(player, -3, 0) == nil || s.SetBonuses(foe, 0, encounters.MaxBonus+1) == nil || s.SetBonuses("unknown", 0, 0) == nil {
		t.Fatal("accepted invalid command")
	}
	p := map[string]encounters.Position{player: {}, guard: {}, foe: {Z: math.Inf(1)}}
	if _, err := s.Step(.1, p); err == nil {
		t.Fatal("accepted bad position")
	}
	if _, err := s.Step(math.NaN(), nil); err == nil || before != digest(s) {
		t.Fatal("bad input mutated combat")
	}
}

func TestModValidationBeforeActivation(t *testing.T) {
	o := scene()
	o.Dir = t.TempDir()
	dir := filepath.Join(o.Dir, "bad")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{
		"mod.json":     `{"id":"bad"}`,
		"records.json": `{"records":[{"kind":"faction","id":"@game:watch","fields":{"enemies":["@game:town"]}}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := manager.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "both ally and enemy") {
		t.Fatal(err)
	}
	s, err := encounters.New(m)
	if err != nil || s.Relation("@game:town", "@game:watch") != encounters.Ally {
		t.Fatal("partial faction patch", err)
	}
}

func TestSaveResumeAndRollback(t *testing.T) {
	s := simulation(t, scene())
	p := map[string]encounters.Position{player: {}, foe: {}, guard: {X: 4}}
	if err := s.SetBonuses(player, 4, 2); err != nil {
		t.Fatal(err)
	}
	step(t, s, .2, p)
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	resumed := simulation(t, scene())
	if err := resumed.Restore(data); err != nil || digest(resumed) != digest(s) {
		t.Fatal("resume", err)
	}
	for range 6 {
		if !slices.Equal(step(t, s, .2, p), step(t, resumed, .2, maps.Clone(p))) || digest(resumed) != digest(s) {
			t.Fatal("diverged")
		}
	}
	before := digest(s)
	for _, pair := range [][2]string{
		{`"Target":"@game:raider"`, `"Target":"@game:player"`},
		{`"Cooldown":1`, `"Cooldown":-1`},
		{`"HP":7`, `"HP":null`},
		{`"HP":7`, `"HP":0`},
		{`"Mode":"attack"`, `"Mode":"dead"`},
		{`"ID":"@game:player"`, `"ID":"@game:guard"`},
		{`"BonusDamage":4`, `"BonusDamage":-1`},
	} {
		bad := bytes.Replace(data, []byte(pair[0]), []byte(pair[1]), 1)
		if bytes.Equal(bad, data) || s.Restore(bad) == nil || digest(s) != before {
			t.Fatalf("invalid restore %v: %s", pair, bad)
		}
	}
	o := scene()
	o.Content.Base[5].Fields["armor"] = 2
	if simulation(t, o).Restore(data) == nil {
		t.Fatal("ignored fingerprint")
	}
}

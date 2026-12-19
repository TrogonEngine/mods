package timers_test

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/timers"
)

func setup(t *testing.T, delay float64) *timers.Simulation {
	t.Helper()
	o := manager.Options{Content: &records.Definition{Schema: timers.Schema(), Base: []records.Record{
		{ID: "@game:once", Kind: "timer", Fields: map[string]any{"delay": delay}},
		{ID: "@game:watch", Kind: "timer", Fields: map[string]any{"delay": 0.25, "enabled": false}},
		{ID: "@game:bell", Kind: "timer", Fields: map[string]any{"delay": 1, "repeat": true}},
	}}, ValidateContent: timers.Validate}
	m, err := manager.Base(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	s, err := timers.New(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func step(t *testing.T, s *timers.Simulation, dt float64, want ...string) {
	t.Helper()
	got, err := s.Step(dt)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("step %g: got %v, %v, want %v", dt, got, err, want)
	}
}

func hash(s *timers.Simulation) uint64 {
	h := core.NewStateHasher(0)
	s.HashState(&h)
	return h.Sum64()
}

func TestStep(t *testing.T) {
	s := setup(t, 1)
	if x, ok := s.Status("@game:watch"); !ok || x.Enabled || x.Delay != .25 || x.Remaining != 0 || s.Len() != 3 {
		t.Fatal(x)
	}
	step(t, s, 0)
	for range 29 {
		step(t, s, 1.0/30)
	}
	step(t, s, 1.0/30, "@game:bell", "@game:once")
	if x, _ := s.Status("@game:once"); x.Enabled || x.Repeat {
		t.Fatal(x)
	}
	step(t, s, 4.75, "@game:bell")
	if x, _ := s.Status("@game:bell"); !x.Enabled || !x.Repeat || x.Remaining != .25 {
		t.Fatal(x)
	}
	if err := s.Reset("@game:watch"); err != nil {
		t.Fatal(err)
	}
	step(t, s, .25, "@game:bell", "@game:watch")
	if s.Stop("@game:bell") != nil || s.Stop("@game:bell") != nil {
		t.Fatal("stop failed")
	}
	step(t, s, 86400)
	if err := s.Reset("@game:once"); err != nil {
		t.Fatal(err)
	}
	step(t, s, .9)
	if err := s.Reset("@game:once"); err != nil {
		t.Fatal(err)
	}
	step(t, s, .9)
	step(t, s, .1, "@game:once")
	if _, ok := s.Status("absent"); ok || s.Reset("absent") == nil || s.Stop("absent") == nil {
		t.Fatal("unknown timer")
	}
	before := hash(s)
	for _, dt := range []float64{-1, 86401, math.NaN(), math.Inf(1)} {
		if _, err := s.Step(dt); err == nil || before != hash(s) {
			t.Fatalf("invalid dt %g", dt)
		}
	}
}

func TestRestore(t *testing.T) {
	s := setup(t, 2)
	step(t, s, 1.0/60)
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	other := setup(t, 2)
	before := hash(other)
	for from, to := range map[string]string{
		`"@game:watch"`:             `"@game:once"`,
		`"remaining_ns":0`:          `"remaining_ns":-1`,
		`"fraction_ns":0`:           `"fraction_ns":0.4`,
		`"remaining_ns":983333333`:  `"remaining_ns":1000000001`,
		`"remaining_ns":1983333333`: `"remaining_ns":null`,
		`"id":`:                     `"typo":`,
		`"timers":`:                 `"timers":[],"timers":`,
	} {
		bad := bytes.Replace(data, []byte(from), []byte(to), 1)
		if bytes.Equal(data, bad) || other.Restore(bad) == nil || before != hash(other) {
			t.Fatalf("corrupt progress accepted: %s", bad)
		}
	}
	if other.Restore(make([]byte, (1<<20)+1)) == nil || setup(t, 3).Restore(data) == nil {
		t.Fatal("accepted oversized or incompatible save")
	}
	if err := other.Restore(data); err != nil || hash(s) != hash(other) || hash(other) == before {
		t.Fatal(err, "bad restored hash")
	}
	again, err := other.Save()
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("snapshot not deterministic", err)
	}
	for range 120 {
		a, e1 := s.Step(1.0 / 60)
		b, e2 := other.Step(1.0 / 60)
		if e1 != nil || e2 != nil || !slices.Equal(a, b) || hash(s) != hash(other) {
			t.Fatal("diverged after restore")
		}
	}
}

func TestBudget(t *testing.T) {
	def := records.Definition{Schema: timers.Schema()}
	for i := range timers.MaxTimers + 1 {
		def.Base = append(def.Base, records.Record{ID: fmt.Sprintf("@game:%04d", i), Kind: "timer", Fields: map[string]any{"delay": timers.MinDelay, "repeat": true}})
	}
	o := manager.Options{Content: &def, ValidateContent: timers.Validate}
	if _, err := manager.Base(o); err == nil {
		t.Fatal("timer budget exceeded")
	}
	def.Base = def.Base[:timers.MaxTimers]
	m, err := manager.Base(o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s, err := timers.New(m)
	if err != nil {
		t.Fatal(err)
	}
	due, err := s.Step(timers.MaxDelay)
	if err != nil || len(due) != timers.MaxTimers || !slices.IsSorted(due) {
		t.Fatal(len(due), err)
	}
	if x, _ := s.Status("@game:0000"); x.Remaining != timers.MinDelay {
		t.Fatal(x)
	}
	def.Base[0].Fields["delay"] = 0
	if _, err := manager.Base(o); err == nil {
		t.Fatal("accepted zero delay")
	}
}

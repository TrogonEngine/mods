// Package timers runs bounded, data-driven timers on the game's simulation
// clock. No goroutines or wall-clock events are used. Advance and handle
// events on one game thread.
package timers

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	MaxTimers = 1024
	MinDelay  = 0.001
	MaxDelay  = 86400
	nanos     = 1e9
)

// Schema returns fresh fields to merge into a game's record definition.
func Schema() records.Schema {
	flag := records.Field{Type: records.Flag, Optional: true}
	return records.Schema{"timer": {
		"delay":  {Type: records.Number, Min: MinDelay, Max: MaxDelay},
		"repeat": flag, "enabled": flag,
	}}
}

// Status reports seconds. Disabled timers have zero remaining time.
type Status struct {
	ID               string
	Delay, Remaining float64
	Enabled, Repeat  bool
}

type timer struct {
	id                string
	repeat            bool
	period, remaining int64
	fraction          float64
}

// Simulation belongs to one playthrough.
type Simulation struct {
	manager *manager.Manager
	timers  []timer
	index   map[string]int
}

// Validate checks the timer budget in manager.Options.ValidateContent.
func Validate(c *records.Catalog) error {
	_, err := compile(c)
	return err
}

func New(m *manager.Manager) (*Simulation, error) {
	s, err := compile(m.Records())
	if err != nil {
		return nil, err
	}
	s.manager = m
	return s, nil
}

func compile(c *records.Catalog) (*Simulation, error) {
	if c == nil {
		return nil, errors.New("timers: missing catalog")
	}
	fields, required := c.Schema()["timer"], Schema()["timer"]
	for _, key := range []string{"delay", "repeat", "enabled"} {
		if fields[key] != required[key] {
			return nil, fmt.Errorf("timers: incompatible timer.%s", key)
		}
	}
	entries := c.List("timer")
	if len(entries) > MaxTimers {
		return nil, fmt.Errorf("timers: more than %d timers", MaxTimers)
	}
	s := &Simulation{index: make(map[string]int, len(entries)), timers: make([]timer, len(entries))}
	for i, e := range entries {
		t := timer{id: e.ID, repeat: e.Fields["repeat"] == true, period: int64(math.Round(e.Fields["delay"].(float64) * nanos))}
		if e.Fields["enabled"] != false {
			t.remaining = t.period
		}
		s.timers[i], s.index[e.ID] = t, i
	}
	return s, nil
}

func (s *Simulation) Len() int { return len(s.timers) }

func (s *Simulation) Status(id string) (Status, bool) {
	i, ok := s.index[id]
	if !ok {
		return Status{}, false
	}
	t := s.timers[i]
	return Status{ID: t.id, Delay: float64(t.period) / nanos, Remaining: float64(t.remaining) / nanos, Enabled: t.remaining > 0, Repeat: t.repeat}, true
}

// Reset enables a timer and restarts its full authored delay.
func (s *Simulation) Reset(id string) error { return s.set(id, true) }

// Stop disables a timer until Reset. Stopping a stopped timer is harmless.
func (s *Simulation) Stop(id string) error { return s.set(id, false) }

func (s *Simulation) set(id string, enabled bool) error {
	i, ok := s.index[id]
	if !ok {
		return fmt.Errorf("timers: unknown timer %q", id)
	}
	t := &s.timers[i]
	t.remaining, t.fraction = 0, 0
	if enabled {
		t.remaining = t.period
	}
	return nil
}

// Step accepts 0 to 86400 simulated seconds. IDs arrive in stable record
// order, once each even when many periods elapsed. Repeats retain phase.
// Reset and Stop during event handling affect future steps only.
func (s *Simulation) Step(dt float64) ([]string, error) {
	if !(dt >= 0 && dt <= MaxDelay) {
		return nil, errors.New("timers: invalid simulation time step")
	}
	if dt == 0 {
		return nil, nil
	}
	stepNanos := float64(dt * nanos) // Round before addition on hosts with fused multiply-add.
	var due []string
	for i := range s.timers {
		t := &s.timers[i]
		if t.remaining == 0 {
			continue
		}
		// Carry fractional nanoseconds so 30 steps of 1/30 fire at one second.
		ns := stepNanos + t.fraction
		advance := math.RoundToEven(ns)
		t.fraction = ns - advance
		t.remaining -= int64(advance)
		if t.remaining > 0 {
			continue
		}
		due = append(due, t.id)
		if t.repeat {
			t.remaining = t.period - (-t.remaining)%t.period
		} else {
			t.remaining, t.fraction = 0, 0
		}
	}
	return due, nil
}

type savedTimer struct {
	ID        string   `json:"id"`
	Remaining *int64   `json:"remaining_ns"`
	Fraction  *float64 `json:"fraction_ns"`
}

type snapshot struct {
	Fingerprint string       `json:"fingerprint"`
	Timers      []savedTimer `json:"timers"`
}

// Save records progress and the resolved content fingerprint. Timer
// definitions always come from the catalog.
func (s *Simulation) Save() ([]byte, error) {
	key, err := s.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	snap := snapshot{Fingerprint: key, Timers: make([]savedTimer, len(s.timers))}
	for i := range s.timers {
		t := &s.timers[i]
		snap.Timers[i] = savedTimer{t.id, &t.remaining, &t.fraction}
	}
	return json.Marshal(snap)
}

// Restore checks all timers before changing any live state.
func (s *Simulation) Restore(data []byte) error {
	if len(data) > 1<<20 {
		return errors.New("timers: snapshot exceeds 1 MiB")
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	key, err := s.manager.Fingerprint()
	if err != nil {
		return err
	}
	if snap.Fingerprint != key || snap.Timers == nil || len(snap.Timers) != len(s.timers) {
		return errors.New("timers: snapshot does not match content")
	}
	for i, v := range snap.Timers {
		t := s.timers[i]
		if v.ID != t.id || v.Remaining == nil || v.Fraction == nil ||
			*v.Remaining < 0 || *v.Remaining > t.period || !(math.Abs(*v.Fraction) <= 0.5) ||
			*v.Remaining == 0 && *v.Fraction != 0 {
			return fmt.Errorf("timers: invalid progress for %q", t.id)
		}
	}
	for i, v := range snap.Timers {
		s.timers[i].remaining, s.timers[i].fraction = *v.Remaining, *v.Fraction
	}
	return nil
}

// HashState appends mutable progress in stable ID order. Compare the
// manager's fingerprint separately before replaying a simulation.
func (s *Simulation) HashState(h *core.StateHasher) {
	h.Int64(int64(len(s.timers)))
	for _, t := range s.timers {
		h.String(t.id)
		h.Int64(t.remaining)
		h.Float64(t.fraction)
	}
}

package encounters_test

import (
	"bytes"
	"math"
	"slices"
	"testing"

	"github.com/trogonengine/mods/encounters"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	spark = "@game:spark"
	burn  = "@game:burn"
	ward  = "@game:ward"
	glow  = "@game:glow"
	mend  = "@game:mend"
)

func mage() manager.Options {
	o := scene()
	o.Content.Base[5].Fields["spells"] = []string{spark, ward, mend}
	o.Content.Base[5].Fields["mana"] = 20
	o.Content.Base[5].Fields["regen"] = 2
	o.Content.Base = append(o.Content.Base,
		records.Record{ID: burn, Kind: "effect", Fields: map[string]any{"duration": 1, "interval": .25, "pulse": -3, "stun": true}},
		records.Record{ID: spark, Kind: "spell", Fields: map[string]any{"name": "Spark", "target": "enemy", "effect": burn, "impact": -3, "cost": 12, "cooldown": .5, "range": 4}},
		records.Record{ID: glow, Kind: "effect", Fields: map[string]any{"duration": 1, "armor": 3, "damage": 1}},
		records.Record{ID: ward, Kind: "spell", Fields: map[string]any{"name": "Ward", "target": "self", "effect": glow, "cooldown": .1}},
		records.Record{ID: mend, Kind: "spell", Fields: map[string]any{"name": "Mend", "target": "ally", "impact": 4}},
	)
	return o
}

func TestMagicChecksAndReplays(t *testing.T) {
	s := simulation(t, mage())
	p := map[string]encounters.Position{player: {}, guard: {X: 8}, foe: {X: 4}}
	reject := func(a, b, spell string, visible func(string, string) bool) {
		t.Helper()
		before := digest(s)
		if events, err := s.Cast(a, b, spell, p, visible); err == nil || len(events) > 0 || before != digest(s) {
			t.Fatal("invalid cast committed", a, b, spell, events, err)
		}
	}
	reject(player, foe, spark, func(string, string) bool { return false })
	reject(player, guard, spark, nil)
	reject(guard, foe, spark, nil)
	reject(player, guard, ward, nil)
	reject(player, player, mend, nil)
	reject(player, foe, mend, nil)
	for _, x := range []float64{4.01, math.NaN(), math.Inf(1)} {
		p[foe] = encounters.Position{X: x}
		reject(player, foe, spark, nil)
	}
	delete(p, foe)
	reject(player, foe, spark, nil)
	p[foe] = encounters.Position{X: 4}
	events, err := s.Cast(player, foe, spark, p, nil)
	if err != nil || !slices.Equal(events, []encounters.Event{{Kind: "damage", Actor: player, Target: foe, Amount: 3}}) || state(t, s, player).Mana != 8 {
		t.Fatal(events, err)
	}
	reject(player, foe, spark, nil)
	step(t, s, .375, p)
	if state(t, s, foe).HP != 9 || state(t, s, foe).Target != "" || s.Remaining(foe, burn) != .625 || state(t, s, player).Mana != 8.75 {
		t.Fatal("status pulse or stun")
	}
	data, err := s.Save()
	if err != nil {
		t.Fatal(err)
	}
	resumed := simulation(t, mage())
	if err = resumed.Restore(data); err != nil || digest(s) != digest(resumed) {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{`"Source":"@game:player"`, `"Source":"@game:guard"`},
		{`"Elapsed":0.375`, `"Elapsed":1`},
		{`"Mana":8.75`, `"Mana":30`},
		{`"Wait":[0.125`, `"Wait":[null`},
	} {
		bad := bytes.Replace(data, []byte(pair[0]), []byte(pair[1]), 1)
		if bytes.Equal(data, bad) || resumed.Restore(bad) == nil || digest(resumed) != digest(s) {
			t.Fatal(pair)
		}
	}
	events = step(t, s, .625, p)
	if other := step(t, resumed, .625, p); !slices.Equal(events, other) || digest(s) != digest(resumed) {
		t.Fatal("replay diverged")
	}
	if !slices.Contains(events, encounters.Event{Kind: "death", Actor: player, Target: foe, Amount: 3}) || state(t, s, player).Target != "" || s.Remaining(foe, burn) != 0 {
		t.Fatal(events)
	}
	if events = step(t, s, 1, p); len(events) > 0 {
		t.Fatal("repeated death", events)
	}
}

func TestMagicRefreshDispelHealAndExpiry(t *testing.T) {
	s := simulation(t, mage())
	p := map[string]encounters.Position{player: {}, foe: {}}
	cast := func() {
		t.Helper()
		if _, err := s.Cast(player, player, ward, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	cast()
	step(t, s, .5, p)
	step(t, s, .25, p)
	cast()
	if s.Remaining(player, glow) != 1 || state(t, s, player).HP != 99 || state(t, s, foe).HP != 10 {
		t.Fatal("buff")
	}
	step(t, s, .75, p)
	if state(t, s, player).HP != 98 || state(t, s, foe).HP != 5 {
		t.Fatal("refresh stacked")
	}
	if !s.Dispel(player, glow) || s.Dispel(player, glow) {
		t.Fatal("dispel")
	}
	step(t, s, 1, p)
	if state(t, s, player).HP != 94 || state(t, s, foe).HP != 1 {
		t.Fatal("buff persisted")
	}
	step(t, s, 1, map[string]encounters.Position{guard: {}, foe: {}})
	p[guard] = encounters.Position{}
	out, err := s.Cast(player, guard, mend, p, nil)
	if err != nil || len(out) != 1 || out[0].Kind != "healing" || out[0].Amount != 4 {
		t.Fatal(out, err)
	}
	cast()
	step(t, s, 1, p)
	if s.Remaining(player, glow) != 0 {
		t.Fatal("expired effect")
	}
}

func TestRejectInvalidMagicRecords(t *testing.T) {
	for _, tc := range []struct {
		i int
		k string
		v any
	}{
		{8, "interval", 2}, {8, "pulse", 0}, {9, "target", "any"}, {9, "cost", 21}, {5, "spells", []string{spark, spark}},
	} {
		o := mage()
		o.Content.Base[tc.i].Fields[tc.k] = tc.v
		if _, err := manager.Base(o); err == nil {
			t.Fatal(tc)
		}
	}
}

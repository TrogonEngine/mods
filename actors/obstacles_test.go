package actors_test

import (
	"fmt"
	"maps"
	"math"
	"strings"
	"testing"

	"github.com/trogonengine/mods/actors"
	"github.com/trogonengine/mods/records"
	nav "github.com/trogonengine/navigation"
)

func barrier(id string, x, y, z, endX, endZ float64) records.Record {
	return records.Record{ID: id, Kind: "barrier", Fields: map[string]any{
		"x": x, "y": y, "z": z, "end_x": endX, "end_z": endZ,
	}}
}

func barriers(t *testing.T, entries ...records.Record) *records.Catalog {
	t.Helper()
	c, err := records.New(records.Definition{Schema: actors.ObstacleSchema(), Base: entries})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBarrierFloorsAndVisibility(t *testing.T) {
	c := barriers(t, barrier("@game:wall", -1.25, 3, -.5, -.25, .5))
	origin := nav.Point{X: -2.25, Z: -1.5}
	w, err := actors.BakeWorld(c, 5, 4, origin, []float64{3, 0})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Planes) != 2 || w.Planes[0].Y != 3 || w.Planes[1].Y != 0 {
		t.Fatal("floor order")
	}
	for col := range 5 {
		for row := range 4 {
			x, z := origin.X+float64(col), origin.Z+float64(row)
			blocked := col >= 1 && col <= 2 && row >= 1 && row <= 2
			if w.Clear(x, 3, z, x, 3, z) == blocked || !w.Clear(x, 0, z, x, 0, z) {
				t.Fatalf("unexpected collision at %g,%g", x, z)
			}
		}
	}
	if w.Clear(-2.25, 3, 0, 1.75, 3, 0) || w.Clear(-2.25, 3, -.5, -1.25, 3, -1.5) ||
		w.Clear(-2.25, 0, 0, 1.75, 3, 0) || w.Clear(0, 2, 0, 1, 2, 0) ||
		w.Clear(-3, 0, 0, 1, 0, 0) || w.Clear(0, 0, 0, math.NaN(), 0, 0) {
		t.Fatal("accepted blocked, corner-clipping, cross-floor or invalid line")
	}
	if !w.Clear(-2.25, 3, 1.4, 1.75, 3, 1.5) || !w.Clear(-2.25, 0, 0, 1.75, 0, 0) {
		t.Fatal("open line blocked")
	}
	changed, _, err := c.Apply("open", nil, []byte(`{"records":[{"kind":"barrier","id":"@game:wall","fields":{"disabled":true}}]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := actors.BakeWorld(changed, 5, 4, origin, []float64{3, 0})
	if err != nil || !opened.Clear(-2.25, 3, 0, 1.75, 3, 0) || w.Clear(-2.25, 3, 0, 1.75, 3, 0) {
		t.Fatal("barrier patch changed the wrong snapshot", err)
	}
}

func TestBarriersDrivePatrolPlanning(t *testing.T) {
	o, _ := scene(t)
	maps.Copy(o.Content.Schema, actors.ObstacleSchema())
	delete(o.Content.Base[2].Fields, "patrol")
	o.Content.Base = append(o.Content.Base, barrier("@game:wall", 0, 0, -1, 1, 1))
	c, err := records.New(*o.Content)
	if err != nil {
		t.Fatal(err)
	}
	bake := func(c *records.Catalog) actors.World {
		t.Helper()
		w, err := actors.BakeWorld(c, 12, 9, nav.Point{X: -5, Z: -4}, []float64{0})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := bake(c)
	o.ValidateContent = w.Validate
	s := worldSim(t, o, w)
	for tick := range 800 {
		before := s.At(0)
		arrivals := step(t, s)
		after := s.At(0)
		if !w.Clear(before.X, before.Y, before.Z, after.X, after.Y, after.Z) {
			t.Fatalf("walked through barrier at tick %d", tick)
		}
		if len(arrivals) > 0 {
			break
		}
	}
	if s.At(0).X < 4.9 {
		t.Fatal("did not route around barrier", s.At(0))
	}
	patched, _, err := c.Apply("seal", nil, []byte(`{"records":[{"kind":"barrier","id":"@game:wall","fields":{"z":-4,"end_z":4}}]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := bake(patched).Validate(patched); err == nil {
		t.Fatal("sealed patrol accepted")
	}
}

func TestBarrierValidation(t *testing.T) {
	for key, value := range map[string]float64{"x": .25, "y": 2, "z": -1, "end_x": 4, "end_z": 0} {
		e := barrier("@game:bad", 1, 0, 1, 3, 3)
		e.Fields[key] = value
		e.Fields["disabled"] = true
		w, err := actors.BakeWorld(barriers(t, e), 4, 4, nav.Point{}, []float64{0})
		if err == nil || len(w.Planes) != 0 || !strings.Contains(err.Error(), "@game:bad") {
			t.Fatalf("invalid %s: %v", key, err)
		}
	}
	c := barriers(t)
	for _, bad := range []struct {
		width, height int
		origin        nav.Point
		levels        []float64
	}{
		{0, 10, nav.Point{}, []float64{0}},
		{4097, 1, nav.Point{}, []float64{0}},
		{4096, 1024, nav.Point{}, []float64{0, 3}},
		{10, 10, nav.Point{X: math.Inf(1)}, []float64{0}},
		{10, 10, nav.Point{}, nil},
		{10, 10, nav.Point{}, []float64{2, 2}},
		{10, 10, nav.Point{}, []float64{math.NaN()}},
	} {
		if _, err := actors.BakeWorld(c, bad.width, bad.height, bad.origin, bad.levels); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if _, err := actors.BakeWorld(nil, 1, 1, nav.Point{}, []float64{0}); err == nil {
		t.Fatal("accepted nil catalog")
	}
}

func TestBarrierWorkLimits(t *testing.T) {
	entries := make([]records.Record, actors.MaxBarriers+1)
	for i := range entries {
		entries[i] = barrier(fmt.Sprintf("@game:b%d", i), 0, 0, 0, 0, 0)
	}
	if _, err := actors.BakeWorld(barriers(t, entries...), 1, 1, nav.Point{}, []float64{0}); err == nil {
		t.Fatal("barrier count limit ignored")
	}
	c := barriers(t, barrier("@game:a", 0, 0, 0, 4095, 1023), barrier("@game:b", 0, 0, 0, 4095, 1023), barrier("@game:c", 0, 0, 0, 0, 0))
	if _, err := actors.BakeWorld(c, 4096, 1024, nav.Point{}, []float64{0}); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatal("overlapping barrier work limit ignored", err)
	}
}

package rigs_test

import (
	"math"
	"reflect"
	"testing"

	"github.com/trogonengine/mods/rigs"
)

func playerOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func assertSample(t *testing.T, l *rigs.Library, p *rigs.Player, clip string, seconds float64) {
	t.Helper()
	want, err := l.Sample("scout:trail", clip, seconds)
	playerOK(t, err)
	if got := p.Pose(); !reflect.DeepEqual(got, want) {
		t.Fatalf("pose differs from %q at %g\ngot %+v\nwant %+v", clip, seconds, got, want)
	}
}

func TestPlayerClockAndSeek(t *testing.T) {
	l := library(t, "")
	p, err := l.NewPlayer("scout:trail", "scout:wave")
	playerOK(t, err)
	assertSample(t, l, p, "scout:wave", 0)
	other, err := l.NewPlayer("scout:trail", "scout:wave")
	playerOK(t, err)
	view := p.Pose()
	playerOK(t, p.Step(.5))
	playerOK(t, p.Play("scout:wave", .5))
	playerOK(t, p.Step(.25))
	assertSample(t, l, p, "scout:wave", .75)
	if &p.Pose().Model[0] != &view.Model[0] || &other.Pose().Skin[0] == &view.Skin[0] {
		t.Fatal("pose storage not player-local")
	}
	assertSample(t, l, other, "scout:wave", 0)
	playerOK(t, p.Step(2.25))
	assertSample(t, l, p, "scout:wave", 1)
	playerOK(t, p.Play("", 1))
	playerOK(t, p.Step(.25))
	playerOK(t, p.Play("scout:wave", .5))
	playerOK(t, p.Seek(6.5))
	assertSample(t, l, p, "scout:wave", .5)
	playerOK(t, p.Step(.25))
	assertSample(t, l, p, "scout:wave", .75)
	playerOK(t, p.Play("", 0))
	assertSample(t, l, p, "", 0)
}

func TestPlayerMovingFadeAndInterruption(t *testing.T) {
	l := library(t, "")
	p, err := l.NewPlayer("scout:trail", "scout:wave")
	playerOK(t, err)
	playerOK(t, p.Step(.25))
	playerOK(t, p.Play("", .5))
	playerOK(t, p.Step(0))
	assertSample(t, l, p, "scout:wave", .25)
	playerOK(t, p.Play("", 0)) // same destination must not restart or cancel the fade
	playerOK(t, p.Step(.25))
	// The outgoing wave reached 45 degrees. Halfway to bind is 22.5 degrees.
	assertSample(t, l, p, "scout:wave", .25)
	playerOK(t, p.Play("scout:wave", 1))
	assertSample(t, l, p, "scout:wave", .25)
	playerOK(t, p.Step(.5))
	// The displayed source is frozen at 22.5 and the new wave reached 45.
	assertSample(t, l, p, "scout:wave", .375)
	playerOK(t, p.Play("", 1))
	playerOK(t, p.Step(.5))
	assertSample(t, l, p, "scout:wave", .1875)
	playerOK(t, p.Step(1))
	assertSample(t, l, p, "", 0)
	playerOK(t, p.Play("scout:wave", 1))
	playerOK(t, p.Step(.25))
	// Smoothstep(1/4) = 5/32.
	assertSample(t, l, p, "scout:wave", .25*5/32)
	playerOK(t, p.Step(.75))
	assertSample(t, l, p, "scout:wave", 1)
}

func TestPlayerBlendsLocalTransforms(t *testing.T) {
	l := library(t, `
	{"kind":"rig","id":"scout:bones","fields":{"joints":["scout:hand","scout:root","scout:shoulder"]}},
	{"kind":"bone_key","id":"extra:a","fields":{"time":0,"roll":170}},
	{"kind":"bone_key","id":"extra:b","fields":{"time":0,"roll":-170,"scale":2,"x":2}},
	{"kind":"channel","id":"extra:first","fields":{"joint":"scout:shoulder","keys":["extra:a","scout:up"],"step":true}},
	{"kind":"channel","id":"extra:second","fields":{"joint":"scout:shoulder","keys":["extra:b","scout:up"],"step":true}},
	{"kind":"motion","id":"extra:left","fields":{"rig":"scout:bones","channels":["extra:first"]}},
	{"kind":"motion","id":"extra:right","fields":{"rig":"scout:bones","channels":["extra:second"]}}`)
	p, err := l.NewPlayer("scout:trail", "extra:left")
	playerOK(t, err)
	playerOK(t, p.Play("extra:right", 1))
	playerOK(t, p.Step(.5))
	pose := p.Pose()
	// The shorter arc crosses 180 degrees. Move the shoulder to x=2 and
	// apply its blended scale 1.5 to the hand before the socket offset.
	if pose.Joints[0] != "scout:hand" || !near(pose.Model[0][0], -1.5) || !near(pose.Model[0][12], .5) ||
		!near(pose.Model[0][13], 2) || !near(pose.Skin[0][0], -1.5) || !near(pose.Attachments[0].Model[12], .125) ||
		!near(pose.Attachments[0].Model[13], 2) {
		t.Fatal(pose)
	}
	playerOK(t, p.Step(.5))
	assertSample(t, l, p, "extra:right", 1)
	playerOK(t, p.Step(math.MaxFloat64))
	assertSample(t, l, p, "extra:right", 1)
}

func TestPlayerRejectsInvalidInput(t *testing.T) {
	l := library(t, `
	{"kind":"rig","id":"extra:solo","fields":{"joints":["scout:root"]}},
	{"kind":"channel","id":"extra:other","fields":{"joint":"scout:root","keys":["scout:rest","scout:up"]}},
	{"kind":"motion","id":"extra:foreign","fields":{"rig":"extra:solo","channels":["extra:other"]}}`)
	for _, ids := range [][2]string{{"missing", ""}, {"scout:trail", "missing"}, {"scout:trail", "extra:foreign"}} {
		if _, err := l.NewPlayer(ids[0], ids[1]); err == nil {
			t.Fatal(ids)
		}
	}
	p, err := l.NewPlayer("scout:trail", "")
	playerOK(t, err)
	playerOK(t, p.Play("scout:wave", 1))
	playerOK(t, p.Step(.25))
	for _, v := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if p.Step(v) == nil || p.Seek(v) == nil || p.Play("", v) == nil || p.Play("scout:wave", v) == nil {
			t.Fatal(v)
		}
	}
	if p.Play("missing", 0) == nil || p.Play("extra:foreign", 1) == nil {
		t.Fatal("invalid motion")
	}
	assertSample(t, l, p, "scout:wave", .25*5/32)
	playerOK(t, p.Step(.25))
	assertSample(t, l, p, "scout:wave", .25)
}

func TestPlayerSteadyStateAllocations(t *testing.T) {
	l := library(t, "")
	p, err := l.NewPlayer("scout:trail", "scout:wave")
	playerOK(t, err)
	var pose rigs.Pose
	if got := testing.AllocsPerRun(1000, func() {
		if err := p.Step(1.0 / 60); err != nil {
			panic(err)
		}
		pose = p.Pose()
	}); got != 0 {
		t.Fatalf("steady playback allocated %g times per step", got)
	}
	if got := testing.AllocsPerRun(1000, func() {
		if p.Play("", .25) != nil || p.Step(.125) != nil || p.Play("scout:wave", .25) != nil || p.Step(.125) != nil || p.Seek(.5) != nil {
			panic("unexpected player failure")
		}
		pose = p.Pose()
	}); got != 0 {
		t.Fatalf("transition allocated %g times", got)
	}
	if len(pose.Attachments) != 1 || !near(pose.Model[2][12], 1.7071068) {
		t.Fatal(pose)
	}
}

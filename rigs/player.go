package rigs

import (
	"errors"
	"fmt"
)

// Player owns one character's clock, pose buffers and transition state. Use
// on a single simulation thread. A library can serve many independent players.
type Player struct {
	lib               *Library
	palette           palette
	id                string
	current, previous playhead
	elapsed, blend    float64
	frozen            bool
	source            []transform
}

type playhead struct {
	clip motion
	time float64
}

func (h *playhead) advance(dt float64) {
	h.time = h.clip.timeAt(h.time + dt)
}

// NewPlayer samples the initial pose immediately. An empty motion ID means
// the bind pose. The player uses the appearance's preset attachments.
func (l *Library) NewPlayer(appearanceID, motionID string) (*Player, error) {
	if l == nil {
		return nil, errors.New("rigs: missing library")
	}
	look, ok := l.looks[appearanceID]
	if !ok {
		return nil, fmt.Errorf("rigs: unknown appearance %q", appearanceID)
	}
	clip, err := l.motionFor(look.rig, motionID)
	if err != nil {
		return nil, err
	}
	p := &Player{
		lib: l, palette: newPalette(look, look.slots), id: motionID,
		current: playhead{clip: clip}, source: make([]transform, len(look.rig.bones)),
	}
	p.sample()
	return p, nil
}

// Pose borrows read-only slices until the next Play, Seek or Step. Copy
// the slices if a renderer needs to retain a pose across simulation frames.
func (p *Player) Pose() Pose { return p.palette.pose }

// Play starts a new motion at zero. Repeating the current ID preserves its
// playhead and any fade in progress. A zero-length fade switches immediately.
// Both motions advance during a fade. Interrupting a fade instead takes the
// displayed local pose as a fixed source, bounding the number of live clips.
func (p *Player) Play(motionID string, blendSeconds float64) error {
	if !validSeconds(blendSeconds) {
		return errors.New("rigs: expected a finite nonnegative blend duration")
	}
	if motionID == p.id {
		return nil
	}
	clip, err := p.lib.motionFor(p.palette.rig, motionID)
	if err != nil {
		return err
	}
	if blendSeconds > 0 && p.blend > 0 {
		weight := p.weight()
		for i := range p.source {
			p.source[i] = p.joint(i, weight)
		}
		p.frozen = true
	} else {
		p.previous = p.current
		p.frozen = false
	}
	p.id, p.current = motionID, playhead{clip: clip}
	p.elapsed, p.blend = 0, blendSeconds
	if blendSeconds == 0 {
		p.sample()
	}
	return nil
}

// Seek sets the current motion's absolute time and cancels any fade.
// Looping clips wrap. Other clips hold their last frame.
func (p *Player) Seek(seconds float64) error {
	if !validSeconds(seconds) {
		return errors.New("rigs: expected finite nonnegative seconds")
	}
	p.current.time = p.current.clip.timeAt(seconds)
	p.elapsed, p.blend, p.frozen = 0, 0, false
	p.sample()
	return nil
}

// Step advances by a simulation delta in seconds. Zero leaves the pose
// unchanged. Valid steps and transitions reuse the initial buffers.
func (p *Player) Step(seconds float64) error {
	if !validSeconds(seconds) {
		return errors.New("rigs: expected finite nonnegative seconds")
	}
	if seconds == 0 {
		return nil
	}
	p.current.advance(seconds)
	if p.blend > 0 {
		if seconds >= p.blend-p.elapsed {
			p.elapsed, p.blend, p.frozen = 0, 0, false
		} else {
			p.elapsed += seconds
			if !p.frozen {
				p.previous.advance(seconds)
			}
		}
	}
	p.sample()
	return nil
}

func (p *Player) weight() float64 {
	if p.blend == 0 {
		return 1
	}
	u := p.elapsed / p.blend
	return u * u * (3 - 2*u)
}

func (p *Player) joint(i int, weight float64) transform {
	bind := p.palette.rig.bones[i].bind
	target := p.current.clip.joint(i, bind, p.current.time)
	if weight >= 1 {
		return target
	}
	from := p.source[i]
	if !p.frozen {
		from = p.previous.clip.joint(i, bind, p.previous.time)
	}
	if weight == 0 {
		return from
	}
	return mix(from, target, weight)
}

func (p *Player) sample() {
	weight := p.weight()
	for _, i := range p.palette.rig.order {
		p.palette.put(i, p.joint(i, weight))
	}
	p.palette.attach()
}

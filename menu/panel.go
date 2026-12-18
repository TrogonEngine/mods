package menu

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"strings"

	"github.com/trogonengine/core/contracts/platform"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

type faces struct{ title, heading, body, small font.Face }

func (f *faces) open() error {
	for _, s := range []struct {
		target *font.Face
		data   []byte
		size   float64
	}{
		{&f.title, gobold.TTF, 32}, {&f.heading, gobold.TTF, 19}, {&f.body, goregular.TTF, 17}, {&f.small, goregular.TTF, 15},
	} {
		tf, err := opentype.Parse(s.data)
		if err != nil {
			f.close()
			return err
		}
		*s.target, err = opentype.NewFace(tf, &opentype.FaceOptions{Size: s.size, DPI: 72, Hinting: font.HintingFull})
		if err != nil {
			f.close()
			return err
		}
	}
	return nil
}
func (f *faces) close() {
	for _, face := range []font.Face{f.title, f.heading, f.body, f.small} {
		if face != nil {
			face.Close()
		}
	}
}

type button struct {
	key     platform.Key
	box     image.Rectangle
	label   string
	enabled bool
}

func (m *Menu) buttons() []button {
	buttons := []button{
		{platform.KeyR, image.Rect(566, 22, 678, 58), "Refresh [R]", true},
		{platform.KeyEscape, image.Rect(688, 22, 804, 58), "Close [Esc]", true},
	}
	if len(m.items) == 0 {
		return buttons
	}
	c := m.items[m.selected]
	action := "Disable"
	if c.Disabled {
		action = "Enable"
	}
	return append(buttons,
		button{platform.KeyEnter, image.Rect(436, 304, 804, 348), action + " mod  [Enter]", c.ID != ""},
		button{platform.KeyPageUp, image.Rect(436, 358, 615, 397), "Earlier [PgUp]", m.selected > 0 && c.ID != ""},
		button{platform.KeyPageDown, image.Rect(625, 358, 804, 397), "Later [PgDn]", m.selected+1 < len(m.items) && c.ID != ""})
}
func row(i int) image.Rectangle { return image.Rect(25, 107+49*i, 401, 153+49*i) }

func (m *Menu) paint() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 836, 482))
	// Match the blue player and the yellow of a lit beacon.
	const (
		bg      = 0x111c30
		fg      = 0xf2f7ff
		muted   = 0xb4c5db
		line    = 0x34445e
		accent  = 0x82d2ff
		amber   = 0xffce63
		warning = 0xffa88f
	)
	ink := func(rgb int) *image.Uniform {
		return image.NewUniform(color.RGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), 255})
	}
	fill := func(r image.Rectangle, rgb int) { draw.Draw(img, r, ink(rgb), image.Point{}, draw.Src) }
	text := func(face font.Face, x, y, width, rgb int, s string) {
		s = strings.Join(strings.Fields(s), " ")
		d := font.Drawer{Dst: img, Src: ink(rgb), Face: face, Dot: fixed.P(x, y)}
		if d.MeasureString(s).Ceil() > width {
			// Cut on a rune boundary, including for translated mod names.
			n := 0
			for i := range s {
				if d.MeasureString(s[:i]+"…").Ceil() > width {
					break
				}
				n = i
			}
			s = s[:n] + "…"
		}
		d.DrawString(s)
	}
	f := m.fonts
	fill(img.Bounds(), bg)
	fill(image.Rect(0, 0, 836, 3), accent)
	text(f.title, 32, 52, 250, fg, "Mods")
	fill(image.Rect(32, 74, 804, 75), line)
	fill(image.Rect(32, 418, 804, 419), line)
	if len(m.items) == 0 {
		if m.failed {
			text(f.heading, 32, 192, 760, warning, "Couldn’t read mods")
			text(f.body, 32, 230, 760, fg, "Check the folder and loadout.json, then refresh.")
		} else {
			text(f.heading, 32, 192, 760, fg, "No mods installed")
			text(f.body, 32, 230, 760, muted, "Add a .pak or a mod folder here, then refresh.")
			dir, _ := m.options.Directory()
			text(f.body, 32, 266, 760, accent, dir)
		}
	} else {
		active := 0
		for _, c := range m.items {
			if c.Order > 0 {
				active++
			}
		}
		text(f.body, 136, 49, 410, muted, fmt.Sprintf("%d active next launch   /   %d installed", active, len(m.items)))
		text(f.small, 34, 98, 360, muted, fmt.Sprintf("Priority list   (%d of %d)", m.selected+1, len(m.items)))
		text(f.small, 306, 98, 94, muted, "Load order")
		fill(image.Rect(417, 94, 418, 396), line)
		for i := 0; i < visibleRows && i+m.top < len(m.items); i++ {
			item := m.items[i+m.top]
			box := row(i)
			if i+m.top == m.selected {
				fill(box, 0x254668)
			}
			name := item.Name
			if name == "" {
				name = item.File
			}
			y := box.Min.Y + 29
			state, col := "Off", muted
			if item.Order > 0 {
				state, col = fmt.Sprintf("#%d", item.Order), amber
			} else if !item.Disabled {
				state, col = "Issue", warning
			}
			text(f.body, 39, y, 263, fg, name)
			text(f.body, 327, y, 68, col, state)
		}
		c := m.items[m.selected]
		name := c.Name
		if name == "" {
			name = c.File
		}
		if c.Version != "" {
			name += "   " + c.Version
		}
		text(f.heading, 436, 124, 368, fg, name)
		text(f.small, 436, 150, 368, muted, c.File)
		detail, col := c.Description, fg
		if c.Problem != "" && !c.Disabled {
			detail, col = c.Problem, warning
		}
		if detail == "" {
			detail = "Later mods take priority when they replace the same asset."
		}
		words := strings.Fields(detail)
		for i := 0; i < 3 && len(words) > 0; i++ {
			n := 1
			for n < len(words) && font.MeasureString(f.body, strings.Join(words[:n+1], " ")).Ceil() <= 368 {
				n++
			}
			if i == 2 {
				n = len(words)
			}
			text(f.body, 436, 189+i*23, 368, col, strings.Join(words[:n], " "))
			words = words[n:]
		}
		kind := "Asset pack"
		if c.Script {
			kind = "Gameplay script"
		}
		if c.Entries > 0 {
			kind = fmt.Sprintf("%d assets", c.Entries)
			if c.Entries == 1 {
				kind = "1 asset"
			}
			if c.Script {
				kind += "  +  gameplay script"
			}
		}
		if c.Content {
			label := "Game data"
			if c.Records > 0 {
				label = fmt.Sprintf("%d records", c.Records)
			}
			if c.Entries == 0 && !c.Script {
				kind = label
			} else {
				kind = label + "  +  " + kind
			}
		}
		text(f.small, 436, 282, 368, accent, kind)
	}
	for _, b := range m.buttons() {
		back, label := 0x283952, fg
		if b.key == platform.KeyEnter {
			back, label = accent, bg
		}
		if !b.enabled {
			back, label = 0x1b293d, 0x8396b0
		} else if m.hover == b.key {
			back, label = fg, bg
		}
		fill(b.box, back)
		x := b.box.Min.X + (b.box.Dx()-font.MeasureString(f.body, b.label).Ceil())/2
		text(f.body, x, b.box.Min.Y+b.box.Dy()/2+6, b.box.Dx(), label, b.label)
	}
	msg, col := m.message, accent
	if msg == "" {
		msg = "Use Up and Down to select. Dependencies load first. Changes apply after restart."
		if len(m.items) == 0 {
			msg = "Press F1 to return to the game."
		}
		col = muted
	}
	if m.failed {
		col = warning
	}
	text(f.body, 32, 456, 770, col, msg)
	return img
}

package manager

import (
	"fmt"
	"os"

	"github.com/trogonengine/mods/scripting"
)

// Select the first ready candidate on each pass. A dependency must have
// mounted successfully, including its script, before any dependent can run.
func (m *Manager) resolve(root *os.Root, o Options) {
	remaining := maxEntries
	byID := make(map[string]*candidate)
	for _, c := range m.discovered {
		byID[c.ID] = c
	}
	blocked := map[string]string{}
	for {
		progress := false
		for _, c := range m.discovered {
			if c.Disabled || c.Problem != "" || c.Order != 0 {
				continue
			}
			waiting := false
			for _, id := range c.Requires {
				dep := byID[id]
				if dep == nil || dep.Disabled || dep.Problem != "" {
					c.Problem = fmt.Sprintf("requires unavailable mod %q", id)
					progress = true
					break
				}
				if dep.Order == 0 {
					waiting = true
				}
			}
			if waiting || c.Problem != "" {
				continue
			}
			progress = true
			conflict := blocked[c.ID]
			for _, id := range c.Conflicts {
				if other := byID[id]; other != nil && other.Order != 0 {
					conflict = id
					break
				}
			}
			switch {
			case conflict != "":
				c.Problem = fmt.Sprintf("conflicts with %q", conflict)
			case len(m.active) >= maxMods:
				c.Problem = "active mod limit reached"
			default:
				a, err := c.mount(root, o, remaining)
				if err != nil {
					c.Problem = err.Error()
					continue
				}
				m.active = append(m.active, a)
				c.Order = len(m.active)
				if a.reader != nil {
					c.Entries = a.reader.Len()
					remaining -= c.Entries
				}
				for _, id := range c.Conflicts {
					blocked[id] = c.ID
				}
			}
			break
		}
		if !progress {
			break
		}
	}
	for _, c := range m.discovered {
		if !c.Disabled && c.Problem == "" && c.Order == 0 {
			c.Problem = "dependency cycle or depends on a cycle"
		}
	}
}

func (c *candidate) mount(root *os.Root, o Options, remaining int) (mounted, error) {
	a := mounted{id: c.ID}
	if c.script != "" {
		b, err := readSmall(root, c.script, scripting.MaxBytes)
		if err != nil {
			return a, err
		}
		a.handlers, err = scripting.Compile(b, o.API)
		if err != nil {
			return a, fmt.Errorf("game.tmod: %w", err)
		}
	}
	if c.pack != "" {
		f, err := regular(root, c.pack)
		if err != nil {
			return a, err
		}
		st, err := f.Stat()
		if err == nil {
			switch {
			case o.OpenPack == nil:
				err = fmt.Errorf("no pack decoder configured")
			case st.Size() > maxPackBytes:
				err = fmt.Errorf("pack exceeds size limit")
			default:
				a.reader, err = o.OpenPack(f, st.Size(), remaining, o.MaxEntryBytes)
				if err == nil && (a.reader == nil || a.reader.Len() < 0 || a.reader.Len() > remaining) {
					err = fmt.Errorf("invalid pack index size")
				}
			}
		}
		if err != nil {
			f.Close()
			return a, fmt.Errorf("%s: %w", c.pack, err)
		}
		a.file = f
	}
	return a, nil
}

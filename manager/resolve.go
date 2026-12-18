package manager

import (
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

// Required dependencies must finish first and mount successfully. The
// remaining edges are ordering hints. If those form a cycle we pick the
// first candidate whose hard dependencies are ready, in profile order.
func (m *Manager) resolve(root *os.Root, o Options) {
	byID := make(map[string]*candidate)
	for _, c := range m.discovered {
		if !c.Disabled && c.Problem == "" {
			byID[c.ID] = c
		}
	}
	type edge struct {
		target   int
		required bool
	}
	index := map[*candidate]int{}
	for i, c := range m.discovered {
		index[c] = i
	}
	followers := make([][]edge, len(m.discovered))
	hard := make([]int, len(m.discovered))
	soft := make([]int, len(m.discovered))
	link := func(a, b *candidate, required bool) {
		if a == nil || b == nil {
			return
		}
		i, j := index[a], index[b]
		followers[i] = append(followers[i], edge{j, required})
		if required {
			hard[j]++
		} else {
			soft[j]++
		}
	}
	for _, c := range m.discovered {
		if c.Disabled || c.Problem != "" {
			continue
		}
		for _, id := range c.Requires {
			link(byID[id], c, true)
		}
		for _, id := range c.After {
			link(byID[id], c, false)
		}
		for _, id := range c.Before {
			link(c, byID[id], false)
		}
	}
	remaining := maxEntries
	blocked := map[string]string{}
	for {
		pick := -1
		for i, c := range m.discovered {
			if c.Disabled || c.Problem != "" || c.Order != 0 || hard[i] > 0 {
				continue
			}
			if pick < 0 {
				pick = i
			}
			if soft[i] == 0 {
				pick = i
				break
			}
		}
		if pick < 0 {
			break
		}
		c := m.discovered[pick]
		for _, e := range followers[pick] {
			if e.required {
				hard[e.target]--
			} else {
				soft[e.target]--
			}
		}
		for _, id := range c.Requires {
			if dep := byID[id]; dep == nil || dep.Order == 0 {
				c.Problem = fmt.Sprintf("requires unavailable mod %q", id)
				break
			}
		}
		if c.Problem != "" {
			continue
		}
		conflict := blocked[c.ID]
		for _, id := range c.Conflicts {
			if other := byID[id]; other != nil && other.Order != 0 {
				conflict = id
				break
			}
		}
		if conflict != "" {
			c.Problem = fmt.Sprintf("conflicts with %q", conflict)
			continue
		}
		if c.pack != "" && len(m.packs) >= maxPacks {
			c.Problem = "active pack limit reached"
			continue
		}
		a, catalog, err := m.mount(c, root, o, remaining, false)
		if err != nil {
			c.Problem = err.Error()
			continue
		}
		m.catalog = catalog
		m.active = append(m.active, a)
		c.Order = len(m.active)
		if a.reader != nil {
			m.packs = append(m.packs, len(m.active)-1)
			c.Entries = a.reader.Len()
			remaining -= c.Entries
		}
		for _, id := range c.Conflicts {
			blocked[id] = c.ID
		}
	}
	for _, c := range m.discovered {
		if !c.Disabled && c.Problem == "" && c.Order == 0 {
			c.Problem = "dependency cycle or depends on a cycle"
		}
	}
}

func (m *Manager) mount(c *candidate, root *os.Root, o Options, remaining int, installing bool) (mounted, *records.Catalog, error) {
	catalog := m.catalog
	a := mounted{id: c.ID, manifest: c.Manifest}
	if c.content != "" {
		b, err := readSmall(root, c.content, records.MaxBytes)
		if err != nil {
			return a, nil, err
		}
		catalog, c.Records, err = catalog.Apply(c.ID, c.Requires, b, installing)
		// An installation can precede its dependencies. Only resolved
		// catalogs are complete enough for cross-record game rules.
		if err == nil && !installing && o.ValidateContent != nil {
			err = o.ValidateContent(catalog)
		}
		if err != nil {
			return a, nil, fmt.Errorf("records.json: %w", err)
		}
		a.dataHash = sha256.Sum256(b)
	}
	if c.script != "" {
		b, err := readSmall(root, c.script, scripting.MaxBytes)
		if err != nil {
			return a, nil, err
		}
		a.scriptHash = sha256.Sum256(b)
		a.handlers, err = scripting.CompileActions(b, o.API, o.Actions, func(id, kind string) bool {
			ns, name, ok := strings.Cut(id, ":")
			if !ok || !validID.MatchString(name) || (ns != records.Game && !validID.MatchString(ns)) || catalog == nil {
				return false
			}
			external := ns != records.Game && ns != c.ID
			if external && !slices.Contains(c.Requires, ns) {
				return false
			}
			e, exists := catalog.Get(id)
			return exists && (kind == "" || e.Kind == kind) || !exists && installing && external
		})
		if err != nil {
			return a, nil, fmt.Errorf("game.tmod: %w", err)
		}
	}
	if c.pack != "" {
		f, err := regular(root, c.pack)
		if err != nil {
			return a, nil, err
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
			return a, nil, fmt.Errorf("%s: %w", c.pack, err)
		}
		a.file = f
	}
	if c.content != "" {
		if err := catalog.CheckAssets(func(id assets.GUID) bool {
			if a.reader != nil {
				if _, ok := a.reader.EntrySize(id); ok {
					return true
				}
			}
			// An optional ordering hint never grants access to another pack.
			for _, i := range m.packs {
				provider := &m.active[i]
				if _, ok := provider.reader.EntrySize(id); ok && slices.Contains(c.Requires, provider.id) {
					return true
				}
			}
			// Permit installing a patch before its masters. Resolution and
			// verification always require the actual assets to be available.
			if installing {
				for _, required := range c.Requires {
					if !slices.ContainsFunc(m.active, func(mod mounted) bool { return mod.id == required }) {
						return true
					}
				}
			}
			return false
		}); err != nil {
			if a.file != nil {
				a.file.Close()
			}
			return mounted{}, nil, fmt.Errorf("records.json: %w", err)
		}
	}
	// Include the proposed pack without publishing it. A pack-only override
	// can invalidate a binding even when no record has changed.
	if !installing && o.ValidateAssets != nil && (c.content != "" || a.reader != nil) {
		read := func(id assets.GUID) ([]byte, bool, error) {
			if a.reader != nil {
				if _, present := a.reader.EntrySize(id); present {
					data, err := a.reader.Read(id)
					return data, true, err
				}
			}
			return m.Read(id)
		}
		if err := o.ValidateAssets(catalog, read); err != nil {
			if a.file != nil {
				a.file.Close()
			}
			return mounted{}, nil, fmt.Errorf("asset validation: %w", err)
		}
	}
	return a, catalog, nil
}

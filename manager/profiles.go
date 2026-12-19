package manager

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/trogonengine/mods/records"
)

const (
	profilePrefix = ".profile-"
	maxPrefs      = 256 << 10
)

type profile struct {
	Active      []string `json:"active"`
	Fingerprint string   `json:"fingerprint"`
}

func profileFile(name string) (string, error) {
	if !validID.MatchString(name) {
		return "", fmt.Errorf("invalid profile name %q", name)
	}
	return profilePrefix + name + ".json", nil
}

// Profiles lists saved names in lexical order.
func (o Options) Profiles() ([]string, error) {
	dir, err := o.Directory()
	if err != nil {
		return nil, err
	}
	list, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	names := []string{}
	for _, entry := range list {
		id := strings.TrimSuffix(strings.TrimPrefix(entry.Name(), profilePrefix), ".json")
		if f, err := profileFile(id); err == nil && entry.Name() == f && entry.Type().IsRegular() {
			names = append(names, id)
		}
	}
	slices.Sort(names)
	return names, nil
}

// SaveProfile saves resolved order and exact content, replacing a named
// profile atomically. A broken loadout cannot replace a working profile.
func (o Options) SaveProfile(name string) error {
	path, err := profileFile(name)
	if err != nil {
		return err
	}
	m, err := Open(o)
	if err != nil {
		return err
	}
	defer m.Close()
	if err = m.Verify(); err != nil {
		return err
	}
	digest, err := m.Fingerprint()
	if err != nil {
		return err
	}
	p := profile{Active: []string{}, Fingerprint: digest}
	for _, a := range m.active {
		p.Active = append(p.Active, a.id)
	}
	return saveJSON(m.dir, path, p)
}

// UseProfile previews a saved choice and disables later additions. Missing,
// changed or blocked requirements leave the current selection untouched.
func (o Options) UseProfile(name string) error {
	path, err := profileFile(name)
	if err != nil {
		return err
	}
	dir, err := o.Directory()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var p profile
	if err = readJSON(root, path, &p); err != nil {
		return err
	}
	return o.applySelection(dir, p, nil)
}

func (o Options) applySelection(dir string, p profile, lock *Lock) error {
	if p.Active == nil || len(p.Active) > maxMods {
		return errors.New("invalid profile")
	}
	ids := map[string]bool{}
	for _, id := range p.Active {
		if id == "" || ids[id] {
			return errors.New("empty or repeated mod ID in profile")
		}
		ids[id] = true
	}
	next := loadout{Order: p.Active}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		c := discover(root, entry)
		if c == nil {
			continue
		}
		if !ids[c.ID] && c.ID != "" {
			next.Disabled = append(next.Disabled, c.ID)
		}
	}
	trial, err := openWith(o, &next)
	if err != nil {
		return err
	}
	defer trial.Close()
	if err = trial.ready(); err != nil {
		return err
	}
	for i, id := range p.Active {
		if i >= len(trial.active) || trial.active[i].id != id {
			return fmt.Errorf("profile needs %q at position %d", id, i+1)
		}
	}
	if lock != nil {
		if err := trial.Verify(); err != nil {
			return err
		}
		if err := trial.CheckLock(*lock); err != nil {
			return err
		}
	}
	digest, err := trial.Fingerprint()
	if err != nil {
		return err
	}
	if digest != p.Fingerprint {
		return errors.New("profile content changed")
	}
	return save(dir, next)
}

// Override lists all providers of one contested resource in load order.
type Override struct {
	Type      string   `json:"type"`
	ID        string   `json:"id"`
	Field     string   `json:"field,omitempty"`
	Providers []string `json:"providers"`
	Winner    string   `json:"winner"`
}

// Overrides includes every asset or field written by at least two mods.
// Edits of different fields on the same record compose without a conflict.
func (m *Manager) Overrides() []Override {
	out := []Override{}
	packs := map[string][]string{}
	for _, a := range m.active {
		if a.reader == nil {
			continue
		}
		for _, guid := range a.reader.GUIDs() {
			id := guid.String()
			packs[id] = append(packs[id], a.id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(packs)) {
		if owners := packs[id]; len(owners) > 1 {
			out = append(out, Override{"asset", id, "", owners, owners[len(owners)-1]})
		}
	}
	if m.catalog != nil {
		for _, e := range m.catalog.List("") {
			for _, field := range slices.Sorted(maps.Keys(e.Sources)) {
				owners := e.Sources[field]
				if owners[0] == records.Game {
					owners = owners[1:]
				}
				if len(owners) > 1 {
					out = append(out, Override{"record", e.ID, field, owners, owners[len(owners)-1]})
				}
			}
		}
	}
	return out
}

package manager

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/records"
)

// WritePatch creates an editable mod folder from the winning values of
// contested record fields. Its basename is the new mod's ID. A list is
// frozen as its effective ordered IDs. No pack payloads or scripts are copied.
func (m *Manager) WritePatch(dir string) error {
	dest, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	id := filepath.Base(dest)
	if !validID.MatchString(id) || strings.HasSuffix(id, ".disabled") {
		return fmt.Errorf("invalid patch folder name %q", id)
	}
	if _, err = os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("patch destination %q: %w", dest, os.ErrExist)
		}
		return err
	}
	if err := m.ready(); err != nil {
		return err
	}
	for _, c := range m.discovered {
		if c.ID == id {
			return fmt.Errorf("patch ID %q is already installed", id)
		}
		if c.Order != 0 && slices.Contains(c.Conflicts, id) {
			return fmt.Errorf("active mod %q conflicts with patch %q", c.ID, id)
		}
	}
	manifest, data, err := m.patchData(id)
	if err != nil {
		return err
	}
	// Stage beside the destination so a load during generation cannot see
	// a partial mod, even if the destination is inside the mods directory.
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".patch-*.disabled")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.WriteFile(filepath.Join(stage, "records.json"), data, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "mod.json"), manifest, 0600); err != nil {
		return err
	}
	return os.Rename(stage, dest)
}

func (m *Manager) patchData(id string) ([]byte, []byte, error) {
	if m.catalog == nil {
		return nil, nil, errors.New("game does not expose records")
	}
	schema := m.catalog.Schema()
	required := map[string]bool{}
	requireOwner := func(ref string) {
		owner, _, _ := strings.Cut(ref, ":")
		if owner != records.Game {
			required[owner] = true
		}
	}
	var file struct {
		Records []records.Record `json:"records"`
	}
	var e records.Entry
	// Overrides groups fields by stable record ID and excludes uncontested
	// fields. A patch targets the live record, never its extends parent.
	for _, o := range m.Overrides() {
		if o.Type != "record" {
			continue
		}
		if o.ID != e.ID {
			e, _ = m.catalog.Get(o.ID)
			file.Records = append(file.Records, records.Record{ID: e.ID, Kind: e.Kind, Fields: map[string]any{}})
			requireOwner(e.ID)
		}
		for _, provider := range o.Providers {
			required[provider] = true
		}
		v := e.Fields[o.Field]
		file.Records[len(file.Records)-1].Fields[o.Field] = v
		switch schema[e.Kind][o.Field].Type {
		case records.Ref:
			requireOwner(v.(string))
		case records.Refs:
			for _, target := range v.([]string) {
				requireOwner(target)
			}
		}
	}
	if len(file.Records) == 0 {
		return nil, nil, errors.New("no contested record fields to patch")
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	data = append(data, '\n')
	next, _, err := m.catalog.Apply(id, slices.Sorted(maps.Keys(required)), data, false)
	if err != nil {
		return nil, nil, fmt.Errorf("generated patch: %w", err)
	}
	if m.validateContent != nil {
		if err = m.validateContent(next); err != nil {
			return nil, nil, fmt.Errorf("generated patch: %w", err)
		}
	}
	// CheckAssets skips base GUIDs. For any other asset field require its
	// winning pack explicitly, including providers outside the field history.
	err = next.CheckAssets(func(g assets.GUID) bool {
		for i := len(m.packs) - 1; i >= 0; i-- {
			a := &m.active[m.packs[i]]
			if _, ok := a.reader.EntrySize(g); ok {
				required[a.id] = true
				return true
			}
		}
		return false
	})
	if err != nil {
		return nil, nil, fmt.Errorf("generated patch: %w", err)
	}
	header, err := json.MarshalIndent(Manifest{ID: id, Requires: slices.Sorted(maps.Keys(required))}, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	header = append(header, '\n')
	if len(header) > maxJSON {
		return nil, nil, errors.New("generated patch manifest exceeds 64 KiB")
	}
	return header, data, nil
}

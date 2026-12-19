package rigs

import (
	"errors"
	"fmt"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

// CheckSkin checks the selected appearance against the proposed load order.
// Use this from manager.Options.ValidateAssets. Rigid appearances need no pack reads.
func CheckSkin(c *records.Catalog, id string, read manager.AssetReader) error {
	if c == nil {
		return errors.New("rigs: missing catalog")
	}
	entry, ok := c.Get(id)
	if !ok || entry.Kind != "appearance" {
		return fmt.Errorf("rigs: unknown appearance %q", id)
	}
	if entry.Fields["skin"] == nil {
		return nil
	}
	l, err := compile(c)
	if err != nil {
		return err
	}
	_, err = l.LoadSkin(id, read)
	return err
}

// LoadSkin reads the preset's baked model, mesh and material declarations.
// It returns nil,nil for rigid appearances. Supply a reader that resolves
// built-in assets after mod overrides if the game supports built-in skins.
func (l *Library) LoadSkin(id string, read manager.AssetReader) (*Skin, error) {
	look, ok := l.looks[id]
	if !ok {
		return nil, fmt.Errorf("rigs: unknown appearance %q", id)
	}
	if look.skin == "" {
		return nil, nil
	}
	if read == nil {
		return nil, errors.New("rigs: missing skin asset reader")
	}
	lim := assets.DefaultLimits()
	readFile := func(key assets.GUID) ([]byte, error) {
		data, found, err := read(key)
		if err != nil {
			return nil, fmt.Errorf("rigs: %s: %w", id, err)
		}
		if !found {
			return nil, fmt.Errorf("rigs: %s missing asset %s", id, key)
		}
		if int64(len(data)) > lim.MaxFileBytes {
			return nil, fmt.Errorf("rigs: %s file exceeds asset limit", key)
		}
		return data, nil
	}
	modelID, err := assets.ParseGUID(look.skin)
	if err != nil {
		return nil, err
	}
	data, err := readFile(modelID)
	if err != nil {
		return nil, err
	}
	actual, model, err := assets.DecodeModel(data, lim)
	if err != nil {
		return nil, fmt.Errorf("rigs: %s model: %w", id, err)
	}
	if actual != modelID {
		return nil, fmt.Errorf("rigs: %s model GUID mismatch", id)
	}
	meshID, err := assets.ParseGUID(look.mesh)
	if err != nil {
		return nil, err
	}
	data, err = readFile(meshID)
	if err != nil {
		return nil, err
	}
	actual, mesh, err := assets.DecodeMesh(data, lim)
	if err != nil {
		return nil, fmt.Errorf("rigs: %s mesh: %w", id, err)
	}
	if actual != meshID {
		return nil, fmt.Errorf("rigs: %s mesh GUID mismatch", id)
	}
	// The renderer's skin pipeline supports the built-in PBR shader.
	colors := map[assets.GUID][4]float32{}
	for _, part := range mesh.Submeshes {
		key := mesh.Materials[part.Material]
		if _, seen := colors[key]; key.IsZero() || seen {
			continue
		}
		b, err := readFile(key)
		if err != nil {
			return nil, err
		}
		guid, material, err := assets.DecodeMaterial(b, lim)
		if err != nil {
			return nil, fmt.Errorf("rigs: %s material: %w", id, err)
		}
		if guid != key || material.Shader != assets.ShaderPBR {
			return nil, fmt.Errorf("rigs: %s needs PBR material %s", id, key)
		}
		colors[key] = material.BaseColor
	}
	s, err := l.Bind(id, model, mesh)
	if err != nil {
		return nil, err
	}
	s.fallback = map[uint32][4]float32{}
	for i, part := range mesh.Submeshes {
		if color, ok := colors[mesh.Materials[part.Material]]; ok {
			s.fallback[uint32(i)] = color
		}
	}
	return s, nil
}

// BaseColor returns the baked factor for a submesh loaded with LoadSkin.
// It can stand in while the scene renderer prepares the material.
func (s *Skin) BaseColor(submesh uint32) ([4]float32, bool) {
	color, ok := s.fallback[submesh]
	return color, ok
}

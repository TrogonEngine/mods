package rigs_test

import (
	"errors"
	"maps"
	"testing"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/rigs"
)

func TestLoadSkinChecksWinningBytes(t *testing.T) {
	const look = "scout:trail"
	m := withPatch(t, `{"kind":"appearance","id":"scout:trail","fields":{"skin":"0193a000-0000-7000-8000-000000000001"}}`)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	lib, err := rigs.New(m)
	if err != nil {
		t.Fatal(err)
	}
	model, mesh := weightedMesh(t, lib)
	modelID := assets.MustParseGUID("0193a000-0000-7000-8000-000000000001")
	meshID := model.Nodes[0].Mesh
	materialID := assets.MustParseGUID("0193a000-0000-7000-8000-000000000003")
	mesh.Materials[0], mesh.Materials[1] = materialID, materialID
	mat := assets.DefaultMaterial()
	mat.BaseColor = [4]float32{.2, .7, .6, 1}
	files := map[assets.GUID][]byte{
		modelID:    assets.EncodeModel(modelID, model),
		meshID:     assets.EncodeMesh(meshID, mesh),
		materialID: assets.EncodeMaterial(materialID, &mat),
	}
	original := maps.Clone(files)
	calls := map[assets.GUID]int{}
	read := func(g assets.GUID) ([]byte, bool, error) { calls[g]++; b, found := files[g]; return b, found, nil }
	skin, err := lib.LoadSkin(look, read)
	if err != nil {
		t.Fatal(err)
	}
	if color, ok := skin.BaseColor(1); !ok || color != mat.BaseColor || calls[materialID] != 1 {
		t.Fatal(color, calls)
	}
	if err = rigs.CheckSkin(m.Records(), look, read); err != nil {
		t.Fatal(err)
	}
	for _, id := range []assets.GUID{modelID, meshID, materialID} {
		delete(files, id)
		if err = rigs.CheckSkin(m.Records(), look, read); err == nil {
			t.Fatal("missing", id)
		}
		files[id] = []byte("corrupt")
		if _, err = lib.LoadSkin(look, read); err == nil {
			t.Fatal("corrupt", id)
		}
		files = maps.Clone(original)
	}
	mat.Shader = "custom"
	for id, b := range map[assets.GUID][]byte{
		modelID:    assets.EncodeModel(meshID, model),
		meshID:     assets.EncodeMesh(modelID, mesh),
		materialID: assets.EncodeMaterial(materialID, &mat),
	} {
		files[id] = b
		if _, err = lib.LoadSkin(look, read); err == nil {
			t.Fatal("unexpected asset", id)
		}
		files = maps.Clone(original)
	}
	bad := errors.New("unreadable")
	if _, err = lib.LoadSkin(look, func(assets.GUID) ([]byte, bool, error) { return nil, true, bad }); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	if s, err := library(t, "").LoadSkin(look, nil); s != nil || err != nil {
		t.Fatal("rigid appearance needs no reader", err)
	}
}

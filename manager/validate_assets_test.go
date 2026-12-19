package manager_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

func TestValidateWinningPackBeforePublishing(t *testing.T) {
	o := options(t)
	key := assets.GUID{1}
	want := assets.EncodeBlob(key, []byte("bound"))
	o.ValidateAssets = func(c *records.Catalog, read manager.AssetReader) error {
		data, found, err := read(key)
		if err != nil {
			return err
		}
		if !found || !bytes.Equal(data, want) {
			return errors.New("bad skin")
		}
		if _, ok := c.Get("c:invalid"); ok {
			return errors.New("invalid rig")
		}
		return nil
	}
	pack(t, filepath.Join(o.Dir, "a.pak"), "bound")
	pack(t, filepath.Join(o.Dir, "b.pak"), "incompatible replacement")
	folder(t, filepath.Join(o.Dir, "c"), `{"id":"c"}`, `func tick(){ speed = 5 }`)
	write(t, filepath.Join(o.Dir, "c", "records.json"), []byte(`{"records":[{"kind":"item","id":"c:invalid","fields":{"value":3}}]}`))
	folder(t, filepath.Join(o.Dir, "d"), `{"id":"d","requires":["c"]}`, `func tick(){ speed = 7 }`)
	m := open(t, o)
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "bad skin") || !strings.Contains(err.Error(), "invalid rig") || !strings.Contains(err.Error(), "requires unavailable") {
		t.Fatal(err)
	}
	if data, ok, err := m.Read(key); err != nil || !ok || !bytes.Equal(data, want) {
		t.Fatal("bad override leaked", err)
	}
	if _, ok := m.Records().Get("c:invalid"); ok || m.Handles("tick") {
		t.Fatal("rejected content or scripts leaked")
	}
}

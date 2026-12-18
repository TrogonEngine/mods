package manager

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

// Install copies a local .pak or mod directory without overwriting installed
// files. Only recognized files are copied. Dependency resolution
// runs on the next Open, so packs may be installed in any order.
func (o Options) Install(path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	src, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer src.Close()
	c := discover(src, fs.FileInfoToDirEntry(info))
	if c == nil {
		return errors.New("expected a .pak or a folder with mod.json")
	}
	if c.Problem != "" {
		return errors.New(c.Problem)
	}
	m, err := Open(o)
	if err != nil {
		return err
	}
	defer m.Close()
	if len(m.discovered) >= maxMods {
		return errors.New("installed mod limit reached")
	}
	for _, installed := range m.discovered {
		if installed.ID == c.ID {
			return fmt.Errorf("mod %q is already installed", c.ID)
		}
	}
	if err = os.MkdirAll(m.dir, 0755); err != nil {
		return err
	}
	dst, err := os.OpenRoot(m.dir)
	if err != nil {
		return err
	}
	defer dst.Close()
	// Keep the manifest out of discovery until all assets have been copied.
	var created []string
	ok := false
	defer func() {
		if !ok {
			for i := len(created) - 1; i >= 0; i-- {
				dst.Remove(created[i])
			}
		}
	}()

	if info.IsDir() {
		if err = dst.Mkdir(c.File, 0755); err != nil {
			return err
		}
		created = append(created, c.File)
	}
	copyFile := func(name string, limit int64) error {
		if name == "" {
			return nil
		}
		from, err := regular(src, name)
		if err != nil {
			return err
		}
		defer from.Close()
		to, err := dst.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		created = append(created, name)
		n, err := io.Copy(to, io.LimitReader(from, limit+1))
		if err = errors.Join(err, to.Close()); err != nil {
			return err
		}
		if n > limit {
			return fmt.Errorf("%q exceeds file limit", name)
		}
		return nil
	}
	if err = copyFile(c.pack, maxPackBytes); err != nil {
		return err
	}
	if err = copyFile(c.script, scripting.MaxBytes); err != nil {
		return err
	}
	if err = copyFile(c.content, records.MaxBytes); err != nil {
		return err
	}
	a, _, err := m.mount(c, dst, o, maxEntries, true)
	if err != nil {
		return err
	}
	if a.file != nil {
		if err = errors.Join(a.verify(), a.file.Close()); err != nil {
			return err
		}
	}
	if info.IsDir() {
		if err = copyFile(filepath.Join(c.File, "mod.json"), maxJSON); err != nil {
			return err
		}
	}
	ok = true
	return nil
}

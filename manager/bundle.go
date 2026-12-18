package manager

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

const maxBundleBytes = int64(8 << 30)

func bundleFolder(index int) string { return fmt.Sprintf("mod%04d", index+1) }

// Bundle copies only active mod inputs into a portable, uncompressed ZIP.
// Never distribute content without its author's permission. A lock detects
// accidental changes but does not authenticate the sender.
func (o Options) Bundle(path string) error {
	m, err := Open(o)
	if err != nil {
		return err
	}
	defer m.Close()
	if err = m.Verify(); err != nil {
		return err
	}
	lock, err := m.Lock()
	if err != nil {
		return err
	}
	if len(lock.Mods) == 0 {
		return errors.New("no active mods to bundle")
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	z := zip.NewWriter(out)
	err = m.writeBundle(z, lock, root)
	err = errors.Join(err, z.Close(), out.Close())
	if err != nil {
		os.Remove(path)
	}
	return err
}

func (m *Manager) writeBundle(z *zip.Writer, lock Lock, root *os.Root) error {
	create := func(name string) (io.Writer, error) {
		return z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	}
	w, err := create("lock.json")
	if err != nil {
		return err
	}
	if err = json.NewEncoder(w).Encode(lock); err != nil {
		return err
	}
	byID := map[string]*candidate{}
	for _, c := range m.discovered {
		byID[c.ID] = c
	}
	left := maxBundleBytes
	for i, a := range m.active {
		c := byID[a.id]
		if !validID.MatchString(a.id) {
			return fmt.Errorf("mod %q needs a portable ID to bundle", a.id)
		}
		prefix := bundleFolder(i) + "/"
		w, err = create(prefix + "mod.json")
		if err != nil {
			return err
		}
		// Normalize bare packs to folder mods, preserving the effective manifest.
		header, err := json.Marshal(a.manifest)
		if err != nil {
			return err
		}
		if len(header) > maxJSON {
			return fmt.Errorf("%q: expanded manifest exceeds 64 KiB", a.id)
		}
		if _, err = w.Write(header); err != nil {
			return err
		}
		left -= int64(len(header))
		if left < 0 {
			return errors.New("bundle exceeds 8 GiB")
		}
		for _, entry := range []struct {
			input, name string
			limit       int64
		}{
			{c.content, "records.json", records.MaxBytes}, {c.script, "game.tmod", scripting.MaxBytes}, {c.pack, "assets.pak", maxPackBytes},
		} {
			if entry.input == "" {
				continue
			}
			w, err = create(prefix + entry.name)
			if err != nil {
				return err
			}
			src, err := regular(root, entry.input)
			if err != nil {
				return err
			}
			limit := min(left, entry.limit)
			n, err := io.Copy(w, io.LimitReader(src, limit+1))
			if err = errors.Join(err, src.Close()); err != nil {
				return err
			}
			if n > limit {
				return fmt.Errorf("%s exceeds file or bundle budget", entry.input)
			}
			left -= n
		}
	}
	return nil
}

// Unpack stages and verifies a complete bundle before exposing the requested
// new mods directory. No existing installation, preferences or saves change.
func (o Options) Unpack(path, destination string) error {
	dest, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("destination already exists: %s", dest)
		}
		return err
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) < 2 || len(z.File) > 4*maxMods+1 || z.File[0].Name != "lock.json" {
		return errors.New("expected a mod bundle with lock.json first")
	}
	r, err := z.File[0].Open()
	if err != nil {
		return err
	}
	lock, err := ReadLock(r)
	if err = errors.Join(err, r.Close()); err != nil {
		return err
	}
	if len(lock.Mods) == 0 || lock.Build != o.BuildID {
		return errors.New("empty bundle or wrong game build")
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".trogon-*.disabled")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = extractBundle(stage, z.File[1:], lock); err != nil {
		return err
	}
	o.Dir = stage
	if err = o.Sync(lock); err != nil {
		return fmt.Errorf("bundle verification: %w", err)
	}
	return os.Rename(stage, dest)
}

func extractBundle(stage string, files []*zip.File, lock Lock) error {
	// Only write names built here. No archive-controlled paths, modes,
	// symlinks, user preferences or executables are accepted.
	allowed := map[string]int64{}
	for i := range lock.Mods {
		dir := bundleFolder(i)
		if err := os.Mkdir(filepath.Join(stage, dir), 0700); err != nil {
			return err
		}
		allowed[dir+"/mod.json"] = maxJSON
		allowed[dir+"/records.json"] = records.MaxBytes
		allowed[dir+"/game.tmod"] = scripting.MaxBytes
		allowed[dir+"/assets.pak"] = maxPackBytes
	}
	left := maxBundleBytes
	for _, f := range files {
		limit, ok := allowed[f.Name]
		delete(allowed, f.Name)
		if !ok || !f.Mode().IsRegular() || f.Method != zip.Store || f.UncompressedSize64 > uint64(min(left, limit)) {
			return fmt.Errorf("unexpected, repeated or oversized bundle member %q", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(filepath.Join(stage, filepath.FromSlash(f.Name)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			r.Close()
			return err
		}
		n, err := io.Copy(dst, io.LimitReader(r, int64(f.UncompressedSize64)+1))
		if err = errors.Join(err, r.Close(), dst.Close()); err != nil {
			return err
		}
		if uint64(n) != f.UncompressedSize64 {
			return fmt.Errorf("invalid size of %q", f.Name)
		}
		left -= n
	}
	for i := range lock.Mods {
		if _, missing := allowed[bundleFolder(i)+"/mod.json"]; missing {
			return fmt.Errorf("missing manifest for mod %d", i+1)
		}
	}
	return nil
}

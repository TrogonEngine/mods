// Package manager discovers, validates and orders installed Trogon mods.
package manager

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/mods/scripting"
)

const (
	maxMods = 128
	maxJSON = 64 << 10

	preferences = "loadout.json"
)

// Pack is a validated index over a file owned by the manager.
type Pack interface {
	Len() int
	GUIDs() []assets.GUID
	EntrySize(assets.GUID) (int64, bool)
	Read(assets.GUID) ([]byte, error)
}

// PackOpener must enforce both limits before allocating untrusted data.
// The host supplies the pack decoder, keeping the asset plugin optional.
type PackOpener func(r io.ReaderAt, size int64, maxEntries int, maxEntryBytes int64) (Pack, error)

const maxEntries = 1 << 20
const maxPackBytes = 4 << 30

// Options describes the game's mod directory and available gameplay hooks.
type Options struct {
	OpenPack      PackOpener    // nil accepts script-only mods
	Dir           string        // empty selects mods beside the executable
	API           scripting.API // nil accepts only asset packs
	MaxEntryBytes int64         // zero selects the standard asset limit
}

// Directory resolves the same directory for the runtime and manager commands.
func (o Options) Directory() (string, error) {
	if o.Dir != "" {
		return filepath.Abs(o.Dir)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), "mods"), nil
}

// Manifest is the contents of a mod folder's mod.json. Requires and
// Conflicts contain IDs, never paths. A bare pack uses its filename stem.
type Manifest struct {
	ID          string   `json:"id"`
	Name        string   `json:"name,omitempty"`
	Version     string   `json:"version,omitempty"`
	Description string   `json:"description,omitempty"`
	Requires    []string `json:"requires,omitempty"`
	Conflicts   []string `json:"conflicts,omitempty"`
}

// Info describes one discovered mod. Order is one-based, or zero for
// inactive mods. Problem explains why an enabled mod could not load.
type Info struct {
	Manifest
	File     string
	Disabled bool
	Problem  string
	Order    int
	Entries  int
	Script   bool
}

type loadout struct {
	Disabled []string `json:"disabled,omitempty"`
	Order    []string `json:"order,omitempty"`
}

type candidate struct {
	Info
	pack   string
	script string
}

type mounted struct {
	id       string
	file     *os.File
	reader   Pack
	handlers *scripting.Program
}

// Manager owns the mounted packs and compiled handlers for one launch.
// Call Close on managers returned by Open after
// all loaders stop. Read and Emit are safe with separate event values.
type Manager struct {
	dir        string
	loadout    loadout
	discovered []*candidate
	active     []mounted
	closeOnce  sync.Once
	closeErr   error
}

// List returns a snapshot including disabled and rejected mods.
func (m *Manager) List() []Info {
	out := make([]Info, 0, len(m.discovered))
	for _, c := range m.discovered {
		info := c.Info
		info.Requires = slices.Clone(info.Requires)
		info.Conflicts = slices.Clone(info.Conflicts)
		out = append(out, info)
	}
	return out
}

// Close releases pack handles. Script-only mods have no open files.
func (m *Manager) Close() error {
	// Leave the immutable index in place. A loader may still be unwinding
	// when a plugin shutdown deadline expires. os.File handles a racing Close.
	m.closeOnce.Do(func() {
		for _, a := range m.active {
			if a.file != nil {
				m.closeErr = errors.Join(m.closeErr, a.file.Close())
			}
		}
	})
	return m.closeErr
}

// Read returns found even for a corrupt winning entry. Never silently
// substitute lower-priority content when a selected override fails.
func (m *Manager) Read(g assets.GUID) (data []byte, found bool, err error) {
	for i := len(m.active) - 1; i >= 0; i-- {
		a := &m.active[i]
		if a.reader == nil {
			continue
		}
		if _, ok := a.reader.EntrySize(g); ok {
			data, err = a.reader.Read(g)
			if err != nil {
				err = fmt.Errorf("mod %q: %w", a.id, err)
			}
			return data, true, err
		}
	}
	return nil, false, nil
}

// Open loads preferences, resolves dependencies and opens indexes. A missing
// directory is an empty loadout. Per-mod failures are reported by List.
func Open(o Options) (*Manager, error) {
	dir, err := o.Directory()
	if err != nil {
		return nil, err
	}
	m := &Manager{dir: dir}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err = readJSON(root, preferences, &m.loadout); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", preferences, err)
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, e := range entries {
		c := discover(root, e)
		if c == nil {
			continue
		}
		if len(m.discovered) >= 1024 {
			return nil, errors.New("more than 1024 installed mods")
		}
		m.discovered = append(m.discovered, c)
		counts[c.ID]++
	}
	rank := map[string]int{}
	for i, id := range m.loadout.Order {
		rank[id] = i + 1
	}
	disabled := map[string]bool{}
	for _, id := range m.loadout.Disabled {
		disabled[id] = true
	}
	for _, c := range m.discovered {
		if c.ID != "" && counts[c.ID] > 1 {
			c.Problem = "duplicate ID"
		}
		c.Disabled = c.ID != "" && disabled[c.ID]
	}
	// Unlisted mods retain filename order. Explicitly ordered mods come last.
	slices.SortStableFunc(m.discovered, func(a, b *candidate) int {
		return rank[a.ID] - rank[b.ID]
	})
	m.resolve(root, o)
	return m, nil
}

func regular(root *os.Root, path string) (*os.File, error) {
	st, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", path)
	}
	return root.Open(path)
}

func readSmall(root *os.Root, path string, limit int64) ([]byte, error) {
	f, err := regular(root, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	return b, err
}

func readJSON(root *os.Root, path string, dst any) error {
	b, err := readSmall(root, path, maxJSON)
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) || !json.Valid(b) {
		return errors.New("expected one JSON object")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(dst)
}

var validID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}$")

func discover(root *os.Root, e fs.DirEntry) *candidate {
	name := e.Name()
	c := &candidate{Info: Info{File: name}}
	if !e.IsDir() {
		if !e.Type().IsRegular() || !strings.EqualFold(filepath.Ext(name), ".pak") {
			return nil
		}
		c.ID = strings.TrimSuffix(name, filepath.Ext(name))
		c.Name = c.ID
		c.pack = name
		if c.ID == "" {
			c.Problem = "empty pack name"
		}
		return c
	}
	if strings.HasSuffix(name, ".disabled") {
		return nil
	}
	path := filepath.Join(name, "mod.json")
	if err := readJSON(root, path, &c.Manifest); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		c.Manifest = Manifest{}
		c.Problem = fmt.Sprintf("mod.json: %v", err)
		return c
	}
	if !validID.MatchString(c.ID) {
		c.Problem = "invalid manifest ID"
		c.ID = ""
		return c
	}
	if len(c.Requires) > maxMods || len(c.Conflicts) > maxMods {
		c.Problem = "too many dependencies or conflicts"
		return c
	}
	for _, ids := range [][]string{c.Requires, c.Conflicts} {
		for _, id := range ids {
			if id == "" || id == c.ID {
				c.Problem = "empty or self-referencing dependency or conflict"
				return c
			}
		}
	}
	if c.Name == "" {
		c.Name = c.ID
	}
	for _, file := range []string{"assets.pak", "game.tmod"} {
		path := filepath.Join(name, file)
		st, err := root.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !st.Mode().IsRegular() {
			c.Problem = file + " must be a regular file"
			return c
		}
		if file == "assets.pak" {
			c.pack = path
		} else {
			c.script = path
			c.Script = true
		}
	}
	if c.pack == "" && c.script == "" {
		c.Problem = "missing assets.pak or game.tmod"
	}
	return c
}

// verify checks payloads explicitly during installation and verification.
// Starting a game only reads the index and validates assets on demand.
func (a mounted) verify() error {
	if a.reader == nil {
		return nil
	}
	for _, id := range a.reader.GUIDs() {
		data, err := a.reader.Read(id)
		if err != nil {
			return err
		}
		got, _, err := assets.Decode(data, assets.DefaultLimits())
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		if got != id {
			return fmt.Errorf("%w: asset %s holds GUID %s", assets.ErrCorrupt, id, got)
		}
	}
	return nil
}

// Handles reports whether an active mod subscribes to event.
func (m *Manager) Handles(event string) bool {
	for _, a := range m.active {
		if a.handlers.Handles(event) {
			return true
		}
	}
	return false
}

// Emit runs scripts in load order. One handler's numeric fault does not
// prevent later mods from processing the same event.
func (m *Manager) Emit(event string, v scripting.Values) error {
	var errs error
	for _, a := range m.active {
		if err := a.handlers.Emit(event, v); err != nil {
			errs = errors.Join(errs, fmt.Errorf("mod %q: %w", a.id, err))
		}
	}
	return errs
}

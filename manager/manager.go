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
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

const (
	maxMods  = 1024
	maxPacks = 128
	maxJSON  = 64 << 10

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

// AssetReader resolves bytes in load order. A corrupt winning entry reports
// found=true with an error. The caller supplies any fallback for built-ins.
type AssetReader func(assets.GUID) (data []byte, found bool, err error)

// Options describes the game's mod directory and available gameplay hooks.
type Options struct {
	// BuildID identifies the game's simulation, map and base assets for
	// saves and multiplayer. Change it when that content changes.
	BuildID string
	// ValidateContent checks game-specific invariants on the base and after
	// each resolved record batch. A failure rejects that whole mod. It must
	// be deterministic and side-effect free, including during verification.
	ValidateContent func(*records.Catalog) error
	// ValidateAssets checks the effective records against the winning pack
	// bytes before each content or pack mount commits. Only inspect the
	// assets required by the host. Do not retain the reader after return.
	// Resolution runs this check once dependencies are present.
	ValidateAssets func(*records.Catalog, AssetReader) error
	Content        *records.Definition // base records and fields the game exposes
	Actions        scripting.Actions   // explicit, game-defined action requests
	OpenPack       PackOpener          // nil accepts script-only mods
	Dir            string              // empty selects mods beside the executable
	API            scripting.API       // nil accepts only asset packs
	MaxEntryBytes  int64               // zero selects the standard asset limit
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
	After       []string `json:"load_after,omitempty"`
	Before      []string `json:"load_before,omitempty"`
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
	Content  bool
	Records  int
}

type loadout struct {
	Disabled []string `json:"disabled,omitempty"`
	Order    []string `json:"order,omitempty"`
}

type candidate struct {
	Info
	pack    string
	script  string
	content string
}

type mounted struct {
	id                   string
	file                 *os.File
	reader               Pack
	handlers             *scripting.Program
	manifest             Manifest
	dataHash, scriptHash [32]byte
}

// Manager owns the mounted packs and compiled handlers for one launch.
// Call Close on managers returned by Open after
// all loaders stop. Read and Emit are safe with separate event values.
type Manager struct {
	dir             string
	loadout         loadout
	discovered      []*candidate
	active          []mounted
	packs           []int
	actions         bool
	catalog         *records.Catalog
	validateContent func(*records.Catalog) error
	gameHash        [32]byte
	buildID         string
	locked          []LockedMod
	lockOnce        sync.Once
	lock            string
	lockErr         error
	sessionOnce     sync.Once
	session         *Session
	closeOnce       sync.Once
	closeErr        error
}

// Records exposes the immutable, merged game data for this launch.
// It returns nil when the host supplies no definition.
func (m *Manager) Records() *records.Catalog { return m.catalog }

// List returns a snapshot including disabled and rejected mods.
func (m *Manager) List() []Info {
	out := make([]Info, 0, len(m.discovered))
	for _, c := range m.discovered {
		info := c.Info
		info.Requires = slices.Clone(info.Requires)
		info.Conflicts = slices.Clone(info.Conflicts)
		info.After = slices.Clone(info.After)
		info.Before = slices.Clone(info.Before)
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
	for i := len(m.packs) - 1; i >= 0; i-- {
		a := &m.active[m.packs[i]]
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
func Open(o Options) (*Manager, error) { return openWith(o, nil) }

// Base constructs the game catalog without inspecting a mod directory.
// It also lets a game run with its original records after a loadout error.
func Base(o Options) (*Manager, error) {
	if len(o.BuildID) > 256 {
		return nil, errors.New("build ID exceeds 256 bytes")
	}
	m := &Manager{actions: len(o.Actions) > 0, buildID: o.BuildID, validateContent: o.ValidateContent}
	var err error
	if o.Content != nil {
		m.catalog, err = records.New(*o.Content)
		if err == nil && o.ValidateContent != nil {
			err = o.ValidateContent(m.catalog)
		}
		if err != nil {
			return nil, fmt.Errorf("base records: %w", err)
		}
	}
	if m.gameHash, err = gameDigest(o); err != nil {
		return nil, err
	}

	return m, nil
}

func openWith(o Options, override *loadout) (*Manager, error) {
	dir, err := o.Directory()
	if err != nil {
		return nil, err
	}
	m, err := Base(o)
	if err != nil {
		return nil, err
	}
	m.dir = dir
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if override != nil {
		m.loadout = *override
	} else if err = readJSON(root, preferences, &m.loadout); err != nil && !errors.Is(err, fs.ErrNotExist) {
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
		if len(m.discovered) >= maxMods {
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
	limit := int64(maxJSON)
	if path == preferences || (strings.HasPrefix(path, profilePrefix) && filepath.Base(path) == path) {
		limit = maxPrefs
	}
	b, err := readSmall(root, path, limit)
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
	if len(c.Requires)+len(c.Conflicts)+len(c.Before)+len(c.After) > maxMods {
		c.Problem = "too many dependencies or conflicts"
		return c
	}
	for _, ids := range [][]string{c.Requires, c.Conflicts, c.Before, c.After} {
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
	for _, file := range []string{"assets.pak", "game.tmod", "records.json"} {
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
		} else if file == "records.json" {
			c.content = path
			c.Content = true
		} else {
			c.script = path
			c.Script = true
		}
	}
	if c.pack == "" && c.script == "" && c.content == "" {
		c.Problem = "missing assets.pak, records.json or game.tmod"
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
	return len(m.Session().handlers[event]) > 0
}

package manager

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
)

func (m *Manager) ready() error {
	var err error
	for _, c := range m.discovered {
		if !c.Disabled && c.Problem != "" {
			err = errors.Join(err, fmt.Errorf("%q: %s", c.File, c.Problem))
		}
	}
	return err
}

// Verify checks enabled mods, including payloads that normally load on demand.
func (m *Manager) Verify() error {
	err := m.ready()
	for _, a := range m.active {
		if e := a.verify(); e != nil {
			err = errors.Join(err, fmt.Errorf("%q: %w", a.id, e))
		}
	}
	return err
}

// Command implements a game's "mods" subcommands without starting a renderer.
// Changes persist for future launches. No command edits a mod's own files.
func (o Options) Command(w io.Writer, args ...string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	const usage = "usage: mods list | verify | install PATH | enable ID... | enable-tree ID... | disable ID... | order [ID...] | reset | records [ID] | refs ID | schema | conflicts | fingerprint | lock | check FILE | sync FILE | patch DIR | bundle FILE | unpack FILE NEW_DIR | profile list|save NAME|use NAME"
	action, ids := args[0], args[1:]
	switch action {
	case "enable-tree":
		if err := o.EnableTree(ids...); err != nil {
			return err
		}
	case "bundle":
		if len(ids) != 1 {
			return errors.New(usage)
		}
		return o.Bundle(ids[0])
	case "unpack":
		if len(ids) != 2 {
			return errors.New(usage)
		}
		return o.Unpack(ids[0], ids[1])
	case "check", "sync":
		if len(ids) != 1 {
			return errors.New(usage)
		}
		l, err := readLockFile(ids[0])
		if err != nil {
			return err
		}
		if action == "sync" {
			return o.Sync(l)
		}
		m, err := Open(o)
		if err != nil {
			return err
		}
		defer m.Close()
		return m.CheckLock(l)
	case "profile":
		if len(ids) == 1 && ids[0] == "list" {
			names, err := o.Profiles()
			if err != nil {
				return err
			}
			return printJSON(w, names)
		}
		if len(ids) != 2 {
			return errors.New(usage)
		}
		switch ids[0] {
		case "save":
			if err := o.SaveProfile(ids[1]); err != nil {
				return err
			}
		case "use":
			if err := o.UseProfile(ids[1]); err != nil {
				return err
			}
		default:
			return errors.New(usage)
		}
	case "schema":
		if len(ids) != 0 {
			return errors.New(usage)
		}
		return printJSON(w, map[string]any{"content": o.Content, "events": o.API, "actions": o.Actions})
	case "records":
		if len(ids) > 1 {
			return errors.New(usage)
		}
	case "patch":
		if len(ids) != 1 {
			return errors.New(usage)
		}
	case "refs":
		if len(ids) != 1 || ids[0] == "" {
			return errors.New("usage: mods refs ID")
		}
	case "install":
		if len(ids) != 1 {
			return errors.New(usage)
		}
		if err := o.Install(ids[0]); err != nil {
			return err
		}
	case "list", "verify", "reset", "conflicts", "fingerprint", "lock":
		if len(ids) != 0 {
			return errors.New(usage)
		}
	case "enable", "disable":
		if len(ids) == 0 {
			return errors.New(usage)
		}
	case "order":
	default:
		return errors.New(usage)
	}
	switch action {
	case "enable", "disable", "order", "reset":
		if err := o.change(action, ids); err != nil {
			return err
		}
	}
	m, err := Open(o)
	if err != nil {
		return err
	}
	defer m.Close()
	switch action {
	case "records":
		if m.catalog == nil {
			return errors.New("game does not expose records")
		}
		if len(ids) == 0 {
			return printJSON(w, m.catalog.List(""))
		}
		entry, ok := m.catalog.Get(ids[0])
		if !ok {
			return fmt.Errorf("unknown record %q", ids[0])
		}
		return printJSON(w, entry)
	case "patch":
		return m.WritePatch(ids[0])
	case "refs":
		report, err := m.References(ids[0])
		if err != nil {
			return err
		}
		return printJSON(w, report)
	case "conflicts":
		return printJSON(w, m.Overrides())
	case "lock":
		l, err := m.Lock()
		if err != nil {
			return err
		}
		return printJSON(w, l)
	case "fingerprint":
		if err := m.ready(); err != nil {
			return err
		}
		digest, err := m.Fingerprint()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, digest)
		return err
	}
	fmt.Fprintf(w, "Mods in %s\n", m.dir)
	list := m.List()
	slices.SortStableFunc(list, func(a, b Info) int {
		if a.Order == 0 && b.Order > 0 {
			return 1
		}
		if b.Order == 0 && a.Order > 0 {
			return -1
		}
		return a.Order - b.Order
	})
	if len(list) == 0 {
		fmt.Fprintln(w, "No mods installed.")
	}
	for _, c := range list {
		state := fmt.Sprintf("%3d", c.Order)
		if c.Disabled {
			state = "off"
		} else if c.Problem != "" {
			state = " ! "
		}
		fmt.Fprintf(w, "%s  %q", state, c.ID)
		if c.Name != c.ID {
			fmt.Fprintf(w, "  %q", c.Name)
		}
		if c.Version != "" {
			fmt.Fprintf(w, " %q", c.Version)
		}
		fmt.Fprintf(w, "  (%q", c.File)
		if c.Entries == 1 {
			fmt.Fprint(w, ", 1 asset")
		} else if c.Entries > 0 {
			fmt.Fprintf(w, ", %d assets", c.Entries)
		}
		if c.Content {
			fmt.Fprintf(w, ", %d records", c.Records)
		}
		if c.Script {
			fmt.Fprint(w, ", script")
		}
		fmt.Fprint(w, ")")
		if !c.Disabled && c.Problem != "" {
			fmt.Fprintf(w, "  %q", c.Problem)
		}
		fmt.Fprintln(w)
	}
	if action == "verify" {
		if err := m.Verify(); err != nil {
			return err
		}
		fmt.Fprintln(w, "Enabled mods verified.")
	}
	return nil
}

// SetEnabled persists a single switch for the next launch. The active
// session keeps its original asset indexes and gameplay hooks.
func (o Options) SetEnabled(id string, enabled bool) error {
	action := "disable"
	if enabled {
		action = "enable"
	}
	return o.change(action, []string{id})
}

// SetOrder puts the listed IDs after unlisted mods, in the specified
// order. Dependencies take precedence. An empty list restores name order.
func (o Options) SetOrder(ids []string) error { return o.change("order", ids) }

func (o Options) change(action string, ids []string) error {
	m, err := Open(o)
	if err != nil {
		return err
	}
	defer m.Close()
	return m.change(action, ids)
}

func (m *Manager) change(action string, ids []string) error {
	known := map[string]bool{}
	for _, c := range m.discovered {
		if c.ID != "" {
			known[c.ID] = true
		}
	}
	for _, id := range ids {
		if !known[id] {
			return fmt.Errorf("unknown or repeated mod ID %q", id)
		}
		delete(known, id)
	}
	next := m.loadout
	switch action {
	case "reset":
		next = loadout{}
	case "order":
		next.Order = ids
	case "enable", "disable":
		for _, id := range ids {
			next.Disabled = slices.DeleteFunc(next.Disabled, func(s string) bool { return s == id })
			if action == "disable" {
				next.Disabled = append(next.Disabled, id)
			}
		}
		slices.Sort(next.Disabled)
	}
	return save(m.dir, next)
}

func printJSON(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

func save(dir string, prefs loadout) error { return saveJSON(dir, preferences, prefs) }

func saveJSON(dir, name string, prefs any) error {
	b, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if len(b) > maxPrefs {
		return errors.New("loadout too large")
	}
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	temp := ".loadout-" + rand.Text()
	f, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(temp, name)
}

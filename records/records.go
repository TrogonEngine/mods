// Package records composes named game data in resolved mod order.
// Each catalog is a read-only snapshot. Applying a mod returns a new snapshot
// only after validating the entire batch, including forward references.
package records

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/trogonengine/core/contracts/assets"
)

const (
	Game          = "@game"
	MaxBytes      = 2 << 20
	maxChanges    = 4096
	maxRecords    = 32768
	maxFields     = 64
	maxRefs       = 256
	maxTotalBytes = 32 << 20
)

// Field describes one property. Number bounds are inclusive. References
// name a target kind. Every field is required on creation unless Optional.
type Field struct {
	Type     string  `json:"type"`
	Min      float64 `json:"min,omitempty"`
	Max      float64 `json:"max,omitempty"`
	Target   string  `json:"target,omitempty"`
	Optional bool    `json:"optional,omitempty"`
}

const (
	Number = "number"
	Text   = "text"
	Flag   = "bool"
	Ref    = "ref"
	Refs   = "refs"
	Asset  = "asset"
)

type Kind map[string]Field
type Schema map[string]Kind

// A Record defines an object in its author's namespace, or supplies
// partial changes to an existing object in base or a required mod.
// Extends copies a previous record's fields into a new ID before overrides.
type Record struct {
	ID      string         `json:"id"`
	Kind    string         `json:"kind"`
	Extends string         `json:"extends,omitempty"`
	Fields  map[string]any `json:"fields"`
}

type Definition struct {
	Schema Schema   `json:"schema"`
	Base   []Record `json:"base"`
}

// Entry records the contributors to each field, oldest first.
type Entry struct {
	Record
	Sources map[string][]string `json:"sources"`
}

type assetRef struct {
	record, field string
	guid          assets.GUID
}

type Catalog struct {
	builtins map[assets.GUID]bool
	written  []assetRef
	schema   Schema
	entries  map[string]Entry
	bytes    int
}

var token = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}$")

// New validates the game's field definitions and all base data.
func New(d Definition) (*Catalog, error) {
	c := &Catalog{schema: make(Schema), entries: make(map[string]Entry)}
	for _, kind := range slices.Sorted(maps.Keys(d.Schema)) {
		fields := d.Schema[kind]
		if !token.MatchString(kind) || len(fields) == 0 || len(fields) > maxFields {
			return nil, fmt.Errorf("invalid record kind %q", kind)
		}
		for _, key := range slices.Sorted(maps.Keys(fields)) {
			f := fields[key]
			if !token.MatchString(key) {
				return nil, fmt.Errorf("invalid field name %q", key)
			}
			switch f.Type {
			case Number:
				if !(f.Min <= f.Max) || math.IsInf(f.Min, 0) || math.IsInf(f.Max, 0) {
					return nil, fmt.Errorf("%s.%s: invalid bounds", kind, key)
				}
			case Ref, Refs:
				if _, ok := d.Schema[f.Target]; !ok {
					return nil, fmt.Errorf("%s.%s: unknown target kind %q", kind, key, f.Target)
				}
			case Flag, Text, Asset:
			default:
				return nil, fmt.Errorf("%s.%s: unknown type %q", kind, key, f.Type)
			}
		}
		c.schema[kind] = maps.Clone(fields)
	}
	base, err := c.apply(Game, nil, d.Base, false, 0)
	if err != nil {
		return nil, err
	}
	base.builtins = map[assets.GUID]bool{}
	for _, a := range base.written {
		base.builtins[a.guid] = true
	}
	return base, nil
}

func cloneValue(v any) any {
	if list, ok := v.([]string); ok {
		return slices.Clone(list)
	}
	return v
}

func (c *Catalog) Get(id string) (Entry, bool) {
	e, ok := c.entries[id]
	if !ok {
		return Entry{}, false
	}
	e.Fields = maps.Clone(e.Fields)
	e.Sources = maps.Clone(e.Sources)
	for k, v := range e.Fields {
		e.Fields[k] = cloneValue(v)
		e.Sources[k] = slices.Clone(e.Sources[k])
	}
	return e, true
}

// List returns independent entries sorted by stable ID. An empty kind selects all.
func (c *Catalog) List(kind string) []Entry {
	out := make([]Entry, 0)
	for _, id := range slices.Sorted(maps.Keys(c.entries)) {
		if kind == "" || c.entries[id].Kind == kind {
			e, _ := c.Get(id)
			out = append(out, e)
		}
	}
	return out
}

func (c *Catalog) Schema() Schema {
	s := make(Schema)
	for kind, fields := range c.schema {
		s[kind] = maps.Clone(fields)
	}
	return s
}

// Apply resolves one records.json. During installation only, callers may
// defer lookups into missing dependencies so install order does not matter.
func (c *Catalog) Apply(owner string, requires []string, data []byte, installing bool) (*Catalog, int, error) {
	if c == nil || len(c.schema) == 0 {
		return nil, 0, errors.New("game does not expose record types")
	}
	if !token.MatchString(owner) {
		return nil, 0, fmt.Errorf("reserved or invalid record owner %q", owner)
	}
	if len(data) > MaxBytes || len(data)+c.bytes > maxTotalBytes {
		return nil, 0, errors.New("record data exceeds budget")
	}
	var file struct {
		Records []Record `json:"records"`
	}
	if err := json.Unmarshal(data, &file, json.RejectUnknownMembers(true)); err != nil {
		return nil, 0, err
	}
	if len(file.Records) == 0 || len(file.Records) > maxChanges {
		return nil, 0, fmt.Errorf("expected 1 to %d records", maxChanges)
	}
	next, err := c.apply(owner, requires, file.Records, installing, len(data))
	if err != nil {
		return nil, 0, err
	}
	return next, len(file.Records), nil
}

func (c *Catalog) apply(owner string, requires []string, changes []Record, installing bool, size int) (*Catalog, error) {
	next := &Catalog{schema: c.schema, entries: maps.Clone(c.entries), bytes: c.bytes + size, builtins: c.builtins}
	seen := make(map[string]bool)
	allowed := func(id string) (string, error) {
		ns, name, ok := strings.Cut(id, ":")
		if !ok || (ns != Game && !token.MatchString(ns)) || !token.MatchString(name) {
			return "", fmt.Errorf("expected owner:name, got %q", id)
		}
		if ns != Game && ns != owner && !slices.Contains(requires, ns) {
			return "", fmt.Errorf("declare %q in requires to use %q", ns, id)
		}
		return ns, nil
	}
	// Declare first, so an author can put related objects in either order.
	for _, r := range changes {
		ns, err := allowed(r.ID)
		if err != nil {
			return nil, err
		}
		if seen[r.ID] {
			return nil, fmt.Errorf("duplicate record %q", r.ID)
		}
		seen[r.ID] = true
		if _, ok := c.schema[r.Kind]; !ok {
			return nil, fmt.Errorf("%s: unknown kind %q", r.ID, r.Kind)
		}
		old, exists := c.entries[r.ID]
		if exists && (old.Kind != r.Kind || ns == owner) {
			return nil, fmt.Errorf("%s: cannot redefine record or change its kind", r.ID)
		}
		if !exists && ns != owner && !(installing && ns != Game) {
			return nil, fmt.Errorf("%s: missing patch target", r.ID)
		}
		if !exists {
			next.entries[r.ID] = Entry{Record: Record{ID: r.ID, Kind: r.Kind, Fields: map[string]any{}}, Sources: map[string][]string{}}
		}
	}
	if len(next.entries) > maxRecords {
		return nil, errors.New("record limit reached")
	}
	for _, r := range changes {
		if (len(r.Fields) == 0 && r.Extends == "") || len(r.Fields) > maxFields {
			return nil, fmt.Errorf("%s: invalid field count", r.ID)
		}
		e, _ := next.Get(r.ID)
		patch := !strings.HasPrefix(r.ID, owner+":")
		previous := e.Fields
		partial := false
		if r.Extends != "" {
			ns, err := allowed(r.Extends)
			if err != nil {
				return nil, fmt.Errorf("%s: extends: %w", r.ID, err)
			}
			if patch || ns == owner {
				return nil, fmt.Errorf("%s: extends requires a new ID and a parent from a previous mod or game", r.ID)
			}
			// Always use the snapshot before this batch, even if the mod
			// also patches its parent. This rules out inheritance cycles.
			parent, exists := c.entries[r.Extends]
			partial = !exists && installing && ns != Game
			// A patch in this batch can declare the parent's kind even
			// if that parent is unavailable at installation time.
			declared, known := next.entries[r.Extends]
			if (!exists && !partial) || (known && declared.Kind != r.Kind) {
				return nil, fmt.Errorf("%s: expected %s parent, got %q", r.ID, r.Kind, r.Extends)
			}
			// Install sees the current final catalog, not this mod’s eventual predecessors.
			// Validate the declaration and explicit edits here. Resolve inherited fields at load.
			if installing {
				partial = true
			} else if exists {
				budget := min(MaxBytes-(next.bytes-c.bytes), maxTotalBytes-next.bytes)
				charge, err := r.inherit(parent, budget)
				if err != nil {
					return nil, err
				}
				next.bytes += charge
				previous = parent.Fields
			}
			e.Extends = r.Extends
		}
		fields := c.schema[r.Kind]
		for _, k := range slices.Sorted(maps.Keys(r.Fields)) {
			f, ok := fields[k]
			if !ok {
				return nil, fmt.Errorf("%s: unknown field %q", r.ID, k)
			}
			check := func(ref string) error {
				ns, err := allowed(ref)
				if err != nil {
					return err
				}
				target, exists := next.entries[ref]
				if !exists && installing && ns != owner && ns != Game {
					return nil
				}
				if !exists || target.Kind != f.Target {
					return fmt.Errorf("expected %s reference, got %q", f.Target, ref)
				}
				return nil
			}
			var v any
			var err error
			if edits, ok := r.Fields[k].(map[string]any); ok && (patch || r.Extends != "") && f.Type == Refs {
				old, _ := previous[k].([]string)
				v, err = editRefs(old, edits, check)
				if err == nil && !patch {
					// A new record owns every retained reference too.
					v, err = f.normalize(v, check)
				}
			} else {
				v, err = f.normalize(r.Fields[k], check)
			}
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", r.ID, k, err)
			}
			if f.Type == Asset {
				next.written = append(next.written, assetRef{r.ID, k, assets.MustParseGUID(v.(string))})
			}
			e.Fields[k] = v
			e.Sources[k] = append(e.Sources[k], owner)
		}
		if !patch && !partial {
			for _, k := range slices.Sorted(maps.Keys(fields)) {
				if _, ok := e.Fields[k]; !ok && !fields[k].Optional {
					return nil, fmt.Errorf("%s: missing field %q", r.ID, k)
				}
			}
		}
		next.entries[r.ID] = e
	}
	return next, nil
}

// Charge each copy against both limits to bound the expansion of short
// records into many long lists. Field normalization detaches list storage.
func (r *Record) inherit(parent Entry, budget int) (int, error) {
	data, err := json.Marshal(parent.Fields)
	if err != nil {
		return 0, err
	}
	if len(data) > budget {
		return 0, fmt.Errorf("%s: inherited record data exceeds budget", r.ID)
	}
	merged := maps.Clone(parent.Fields)
	maps.Copy(merged, r.Fields)
	r.Fields = merged
	return len(data), nil
}

func (f Field) normalize(value any, check func(string) error) (any, error) {
	switch f.Type {
	case Number:
		if i, ok := value.(int); ok {
			value = float64(i)
		}
		n, ok := value.(float64)
		if !ok || !(n >= f.Min && n <= f.Max) {
			return nil, fmt.Errorf("expected number in [%g, %g]", f.Min, f.Max)
		}
		return n, nil
	case Asset:
		if s, ok := value.(string); ok {
			if guid, err := assets.ParseGUID(s); err == nil && !guid.IsZero() {
				return guid.String(), nil
			}
		}
		return nil, errors.New("expected a nonzero asset GUID")
	case Text:
		if s, ok := value.(string); ok && len(s) <= 4096 {
			return s, nil
		}
	case Flag:
		if b, ok := value.(bool); ok {
			return b, nil
		}
	case Ref:
		if s, ok := value.(string); ok {
			return s, check(s)
		}
	case Refs:
		return references(value, check)
	}
	return nil, fmt.Errorf("expected %s", f.Type)
}

func references(value any, check func(string) error) ([]string, error) {
	var result []string
	switch list := value.(type) {
	case []string:
		if len(list) > maxRefs {
			return nil, errors.New("too many references")
		}
		result = append([]string{}, list...)
	case []any:
		if len(list) > maxRefs {
			return nil, errors.New("too many references")
		}
		result = make([]string, 0, len(list))
		for _, item := range list {
			id, ok := item.(string)
			if !ok {
				return nil, errors.New("expected reference list")
			}
			result = append(result, id)
		}
	default:
		return nil, errors.New("expected reference list")
	}
	for _, id := range result {
		if err := check(id); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// Validate only the IDs named by this edit. An earlier mod may have added
// references from its own namespace that the current mod need not depend on.
func editRefs(old []string, edits map[string]any, check func(string) error) ([]string, error) {
	for op := range edits {
		if op != "remove" && op != "add" {
			return nil, errors.New("expected only remove and add in reference edit")
		}
	}
	operations := make(map[string]string)
	var add []string
	for _, op := range []string{"remove", "add"} {
		input, ok := edits[op]
		if !ok {
			continue
		}
		ids, err := references(input, check)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		for _, id := range ids {
			if operations[id] != "" {
				return nil, fmt.Errorf("repeated reference %q in edit", id)
			}
			operations[id] = op
		}
		if op == "add" {
			add = ids
		}
	}
	if len(operations) == 0 {
		return nil, errors.New("empty reference edit")
	}
	// Preserve retained duplicates (e.g. a quest revisiting the same room).
	result := make([]string, 0, len(old)+len(add))
	for _, id := range old {
		if operations[id] != "remove" {
			result = append(result, id)
			delete(operations, id) // already present, no need to append
		}
	}
	for _, id := range add {
		if operations[id] == "add" {
			result = append(result, id)
		}
	}
	if len(result) > maxRefs {
		return nil, errors.New("too many references")
	}
	return result, nil
}

// CheckAssets checks only the asset references written by the latest batch.
// GUIDs in the host's base records are supplied by the game. The manager
// resolves all other references against the mod and its required packs.
func (c *Catalog) CheckAssets(available func(assets.GUID) bool) error {
	for _, a := range c.written {
		if !c.builtins[a.guid] && !available(a.guid) {
			return fmt.Errorf("%s.%s: asset %s is missing from the game, this mod and its requirements", a.record, a.field, a.guid)
		}
	}
	return nil
}

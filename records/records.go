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
type Record struct {
	ID     string         `json:"id"`
	Kind   string         `json:"kind"`
	Fields map[string]any `json:"fields"`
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
	base, err := c.apply(Game, nil, d.Base, false)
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
	next, err := c.apply(owner, requires, file.Records, installing)
	if err != nil {
		return nil, 0, err
	}
	next.bytes += len(data)
	return next, len(file.Records), nil
}

func (c *Catalog) apply(owner string, requires []string, changes []Record, installing bool) (*Catalog, error) {
	next := &Catalog{schema: c.schema, entries: maps.Clone(c.entries), bytes: c.bytes, builtins: c.builtins}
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
		if len(r.Fields) == 0 || len(r.Fields) > maxFields {
			return nil, fmt.Errorf("%s: invalid field count", r.ID)
		}
		e, _ := next.Get(r.ID)
		fields := c.schema[r.Kind]
		for _, k := range slices.Sorted(maps.Keys(r.Fields)) {
			f, ok := fields[k]
			if !ok {
				return nil, fmt.Errorf("%s: unknown field %q", r.ID, k)
			}
			v, err := f.normalize(r.Fields[k], func(ref string) error {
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
			})
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", r.ID, k, err)
			}
			if f.Type == Asset {
				next.written = append(next.written, assetRef{r.ID, k, assets.MustParseGUID(v.(string))})
			}
			e.Fields[k] = v
			e.Sources[k] = append(e.Sources[k], owner)
		}
		if strings.HasPrefix(r.ID, owner+":") {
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
		result := []string{}
		switch list := value.(type) {
		case []string:
			result = append(result, list...)
		case []any:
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
		if len(result) > 256 {
			return nil, errors.New("too many references")
		}
		for _, id := range result {
			if err := check(id); err != nil {
				return nil, err
			}
		}
		return result, nil
	}
	return nil, fmt.Errorf("expected %s", f.Type)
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

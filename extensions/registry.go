// Package extensions assembles the mod contract from trusted Go features
// built into a game. Mod files can request actions but cannot add callbacks.
package extensions

import (
	"cmp"
	"errors"
	"fmt"
	"go/token"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

// Handler applies a committed request to game-owned state. Close over the
// current world's component writer or command queue when building the game.
type Handler func(*records.Catalog, scripting.Request) error

// Feature owns new Kinds and can add Fields to kinds supplied by the game
// or another feature. Validate must be deterministic and side-effect free.
// Handlers can bind actions already declared in the base manager options.
type Feature struct {
	Name          string
	Kinds, Fields records.Schema
	Events        scripting.API
	Actions       scripting.Actions
	Handlers      map[string]Handler
	Validate      func(*records.Catalog) error
}

// Registry holds one game's contract and its trusted action handlers.
type Registry struct {
	options  manager.Options
	handlers map[string]Handler
}

// New merges without editing the base or feature maps. Declare all kinds
// before adding fields, allowing features to arrive in any order. Validation
// runs on the base game first, then in lexical feature name order.
func New(base manager.Options, features ...Feature) (*Registry, error) {
	features = slices.Clone(features)
	slices.SortFunc(features, func(a, b Feature) int { return cmp.Compare(a.Name, b.Name) })
	o := clone(base)
	r := &Registry{}
	var checks []func(*records.Catalog) error
	if base.ValidateContent != nil {
		checks = append(checks, base.ValidateContent)
	}
	for i, f := range features {
		if strings.TrimSpace(f.Name) == "" || i > 0 && features[i-1].Name == f.Name {
			return nil, fmt.Errorf("extensions: empty or duplicate feature %q", f.Name)
		}
		if len(f.Kinds) > 0 || len(f.Fields) > 0 {
			if o.Content == nil {
				o.Content = &records.Definition{}
			}
			if err := merge(&o.Content.Schema, f.Kinds, f.Name, "kind"); err != nil {
				return nil, err
			}
			for k, v := range f.Kinds {
				o.Content.Schema[k] = maps.Clone(v)
			}
		}
		if err := merge(&o.API, f.Events, f.Name, "event"); err != nil {
			return nil, err
		}
		for k, v := range f.Events {
			o.API[k] = maps.Clone(v)
		}
		if err := merge(&o.Actions, f.Actions, f.Name, "action"); err != nil {
			return nil, err
		}
		if err := merge(&r.handlers, f.Handlers, f.Name, "handler"); err != nil {
			return nil, err
		}
		if name, validate := f.Name, f.Validate; validate != nil {
			checks = append(checks, func(c *records.Catalog) error {
				if err := validate(c); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
				return nil
			})
		}
	}
	for _, f := range features {
		for _, kind := range slices.Sorted(maps.Keys(f.Fields)) {
			fields, ok := o.Content.Schema[kind]
			if !ok {
				return nil, fmt.Errorf("%s: cannot extend missing kind %q", f.Name, kind)
			}
			if err := merge(&fields, f.Fields[kind], f.Name, kind+" field"); err != nil {
				return nil, err
			}
			o.Content.Schema[kind] = fields
		}
	}
	if len(checks) > 0 {
		if o.Content == nil {
			return nil, errors.New("extensions: content validators need a record schema")
		}
		o.ValidateContent = func(c *records.Catalog) error {
			for _, check := range checks {
				if err := check(c); err != nil {
					return err
				}
			}
			return nil
		}
	}
	if o.Content != nil {
		if _, err := records.New(*o.Content); err != nil {
			return nil, fmt.Errorf("extensions: %w", err)
		}
	}
	r.options = o
	if err := r.checkScripts(); err != nil {
		return nil, err
	}
	return r, nil
}

func merge[M ~map[string]V, V any](dst *M, src M, owner, group string) error {
	if len(src) > 0 && *dst == nil {
		*dst = make(M)
	}
	for _, key := range slices.Sorted(maps.Keys(src)) {
		if _, exists := (*dst)[key]; exists {
			return fmt.Errorf("%s: duplicate %s %q", owner, group, key)
		}
		(*dst)[key] = src[key]
	}
	return nil
}

func bounds(lo, hi float64) bool { return lo <= hi && !math.IsInf(lo, 0) && !math.IsInf(hi, 0) }

func (r *Registry) checkScripts() error {
	o := r.options
	for _, event := range slices.Sorted(maps.Keys(o.API)) {
		if !token.IsIdentifier(event) || event == "_" || len(o.API[event]) > 64 {
			return fmt.Errorf("extensions: invalid event %q or too many fields", event)
		}
		for _, name := range slices.Sorted(maps.Keys(o.API[event])) {
			field := o.API[event][name]
			if !token.IsIdentifier(name) || name == "_" || !bounds(field.Min, field.Max) {
				return fmt.Errorf("extensions: invalid field %s.%s", event, name)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(o.Actions)) {
		a := o.Actions[name]
		if !token.IsIdentifier(name) || name == "_" || !bounds(a.Min, a.Max) || o.Content == nil || o.Content.Schema[a.Target] == nil {
			return fmt.Errorf("extensions: invalid action %q or unavailable target kind %q", name, a.Target)
		}
		if r.handlers[name] == nil {
			return fmt.Errorf("extensions: missing handler for %q", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.handlers)) {
		if _, ok := o.Actions[name]; !ok {
			return fmt.Errorf("extensions: handler for undeclared action %q", name)
		}
	}
	return nil
}

// Options returns a detached contract suitable for manager.Open or the CLI.
func (r *Registry) Options() manager.Options { return clone(r.options) }

func clone(o manager.Options) manager.Options {
	o.API = maps.Clone(o.API)
	for event, fields := range o.API {
		o.API[event] = maps.Clone(fields)
	}
	o.Actions = maps.Clone(o.Actions)
	if o.Content != nil {
		d := *o.Content
		d.Schema = maps.Clone(d.Schema)
		for kind, fields := range d.Schema {
			d.Schema[kind] = maps.Clone(fields)
		}
		d.Base = slices.Clone(d.Base)
		for i := range d.Base {
			fields := maps.Clone(d.Base[i].Fields)
			for key, v := range fields {
				switch values := v.(type) {
				case []string:
					fields[key] = slices.Clone(values)
				case []any:
					fields[key] = slices.Clone(values)
				}
			}
			d.Base[i].Fields = fields
		}
		o.Content = &d
	}
	return o
}

// Route applies requests returned by Session.Dispatch or DispatchAt, in
// order. Pass the same manager's catalog. Errors include the originating
// mod and action. Later requests still run. Effects are not rolled back.
func (r *Registry) Route(c *records.Catalog, requests []scripting.Request) error {
	var errs error
	for _, q := range requests {
		if err := r.apply(c, q); err != nil {
			errs = errors.Join(errs, fmt.Errorf("mod %q action %q on %q: %w", q.Mod, q.Name, q.Target, err))
		}
	}
	return errs
}

func (r *Registry) apply(c *records.Catalog, q scripting.Request) error {
	spec, ok := r.options.Actions[q.Name]
	if !ok {
		return errors.New("unknown action")
	}
	if !(q.Value >= spec.Min && q.Value <= spec.Max) || spec.Whole && math.Trunc(q.Value) != q.Value {
		return errors.New("invalid action argument")
	}
	if c == nil {
		return errors.New("missing catalog")
	}
	target, ok := c.Get(q.Target)
	if !ok || target.Kind != spec.Target {
		return fmt.Errorf("expected %s target", spec.Target)
	}
	return r.handlers[q.Name](c, q)
}

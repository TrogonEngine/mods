package manager

import (
	"errors"
	"fmt"
	"slices"
)

// EnableTree enables installed roots and their transitive hard requirements
// for the next launch. Other selections and the user's priorities stay intact.
// Invalid dependencies and conflicts leave the original loadout untouched.
func (o Options) EnableTree(ids ...string) error {
	if len(ids) == 0 {
		return errors.New("select at least one mod")
	}
	current, err := Open(o)
	if err != nil {
		return err
	}
	defer current.Close()
	known := map[string]*candidate{}
	for _, c := range current.discovered {
		if c.ID != "" {
			known[c.ID] = c
		}
	}
	pending := slices.Clone(ids)
	want := map[string]bool{}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if want[id] {
			continue
		}
		c := known[id]
		if c == nil {
			return fmt.Errorf("mod %q is not installed", id)
		}
		want[id] = true
		pending = append(pending, c.Requires...)
	}
	next := current.loadout
	next.Disabled = slices.DeleteFunc(slices.Clone(next.Disabled), func(id string) bool { return want[id] })
	trial, err := openWith(o, &next)
	if err != nil {
		return err
	}
	defer trial.Close()
	if err = trial.Verify(); err != nil {
		return err
	}
	for _, a := range trial.active {
		delete(want, a.id)
	}
	if len(want) != 0 {
		return errors.New("unresolved mod selection")
	}
	return save(current.dir, next)
}

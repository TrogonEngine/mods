package placements

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/trogonengine/core/contracts/world"
)

// Diff reports changes in cell ID then instance ID order. Removed handles
// are no longer live. Use Object.ID for render or physics resource cleanup.
type Diff struct {
	Added, Removed []Object
}

// Stream owns the entities in a game's current set of loaded cells. Call it
// on the world's thread, outside Store.Each, in a structural edit phase.
type Stream struct {
	store world.Store
	cells map[string]Cell
	live  map[string][]Object
}

// NewStream snapshots the cells, normally from Compile. It spawns nothing.
func NewStream(store world.Store, cells []Cell) (*Stream, error) {
	if store == nil {
		return nil, errors.New("placements: missing world store")
	}
	s := &Stream{store: store, cells: make(map[string]Cell, len(cells)), live: make(map[string][]Object)}
	seen := map[string]bool{}
	for _, cell := range cells {
		if _, ok := s.cells[cell.ID]; ok || cell.ID == "" {
			return nil, fmt.Errorf("placements: empty or duplicate cell %q", cell.ID)
		}
		cell.Instances = slices.Clone(cell.Instances)
		for _, instance := range cell.Instances {
			if instance.ID == "" || seen[instance.ID] {
				return nil, fmt.Errorf("placements: empty or duplicate instance %q", instance.ID)
			}
			seen[instance.ID] = true
		}
		slices.SortFunc(cell.Instances, func(a, b Instance) int { return cmp.Compare(a.ID, b.ID) })
		s.cells[cell.ID] = cell
	}
	return s, nil
}

// Loaded lists the IDs of loaded cells in stable order, including empty cells.
func (s *Stream) Loaded() []string { return slices.Sorted(maps.Keys(s.live)) }

// Objects returns a detached list of spawn data and handles for this cell.
// Read current gameplay transforms from the store.
func (s *Stream) Objects(id string) []Object { return slices.Clone(s.live[id]) }

// Load adds one cell to the interest set. Loading a live cell is a no-op.
func (s *Stream) Load(id string) (Diff, error) {
	if _, ok := s.live[id]; ok {
		return Diff{}, nil
	}
	return s.Sync(append(s.Loaded(), id))
}

// Unload releases one cell. Unloading a known inactive cell is a no-op.
func (s *Stream) Unload(id string) (Diff, error) {
	if _, ok := s.cells[id]; !ok {
		return Diff{}, fmt.Errorf("placements: unknown cell %q", id)
	}
	if _, ok := s.live[id]; !ok {
		return Diff{}, nil
	}
	return s.Sync(slices.DeleteFunc(s.Loaded(), func(v string) bool { return v == id }))
}

// Sync replaces the interest set. Repeated IDs count once. Shared cells
// keep their handles and all gameplay state. All new cells must spawn before
// any old cell is retired. Pass nil to unload everything.
func (s *Stream) Sync(ids []string) (Diff, error) {
	want := make(map[string]bool)
	for _, id := range ids {
		if _, ok := s.cells[id]; !ok {
			return Diff{}, fmt.Errorf("placements: unknown cell %q", id)
		}
		want[id] = true
	}
	var diff Diff
	pending := make(map[string][]Object)
	for _, id := range slices.Sorted(maps.Keys(want)) {
		if _, ok := s.live[id]; ok {
			continue
		}
		objects, err := s.cells[id].Spawn(s.store)
		if err != nil {
			// Spawn already rolled back the failing cell. Undo the rest
			// of the incoming set in reverse creation order.
			for i := len(diff.Added) - 1; i >= 0; i-- {
				err = errors.Join(err, s.store.Destroy(diff.Added[i].Entity))
			}
			return Diff{}, fmt.Errorf("placements: loading %q: %w", id, err)
		}
		pending[id] = objects
		diff.Added = append(diff.Added, objects...)
	}
	var err error
	for _, id := range s.Loaded() {
		if want[id] {
			continue
		}
		old := s.live[id]
		keep := old[:0]
		for _, obj := range old {
			if s.store.Alive(obj.Entity) {
				if e := s.store.Destroy(obj.Entity); e != nil {
					// A custom backend may reject a live handle. Keep it
					// tracked for a retry and report only actual changes.
					err = errors.Join(err, fmt.Errorf("placements: removing %q: %w", obj.ID, e))
					keep = append(keep, obj)
					continue
				}
			}
			diff.Removed = append(diff.Removed, obj)
		}
		if len(keep) > 0 {
			s.live[id] = keep
		} else {
			delete(s.live, id)
		}
	}
	maps.Copy(s.live, pending)
	return diff, err
}

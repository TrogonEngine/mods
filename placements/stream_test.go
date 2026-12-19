package placements_test

import (
	"errors"
	"slices"
	"testing"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/mods/placements"
)

// Exercise the store contract without binding the plugin to an ECS backend.
type streamStore struct {
	world.Store
	live   map[world.Entity]uuid.UUID
	poses  map[world.Entity]*world.Transform
	next   uint32
	refuse world.Entity
}

func newStore() *streamStore {
	return &streamStore{live: map[world.Entity]uuid.UUID{}, poses: map[world.Entity]*world.Transform{}}
}

func (s *streamStore) Spawn(id uuid.UUID) (world.Entity, error) {
	for _, other := range s.live {
		if other == id {
			return world.Entity{}, errors.New("duplicate entity")
		}
	}
	s.next++
	e := world.MakeEntity(s.next, 1)
	s.live[e] = id
	return e, nil
}

func (s *streamStore) Add(e world.Entity, id core.ComponentID) (any, error) {
	if !s.Alive(e) || id != world.TransformComponentID {
		return nil, errors.New("invalid component")
	}
	s.poses[e] = new(world.Transform)
	return s.poses[e], nil
}

func (s *streamStore) Alive(e world.Entity) bool {
	_, ok := s.live[e]
	return ok
}

func (s *streamStore) Destroy(e world.Entity) error {
	if !s.Alive(e) || s.refuse == e {
		return errors.New("cannot remove entity")
	}
	delete(s.live, e)
	delete(s.poses, e)
	return nil
}

func streamCells() []placements.Cell {
	return []placements.Cell{
		{ID: "town:port", Instances: []placements.Instance{{ID: "town:rope"}, {ID: "town:boat"}}},
		{ID: "town:arch", Instances: []placements.Instance{{ID: "town:gate"}}},
		{ID: "town:empty"},
		{ID: "town:mill", Instances: []placements.Instance{{ID: "town:wheel"}}},
	}
}

func ids(objects []placements.Object) []string {
	out := make([]string, len(objects))
	for i, o := range objects {
		out[i] = o.ID
	}
	return out
}

func TestStreamPreservesRetainedCells(t *testing.T) {
	store := newStore()
	cells := streamCells()
	stream, err := placements.NewStream(store, cells)
	if err != nil {
		t.Fatal(err)
	}
	cells[0].Instances[0].ID = "changed"
	d, err := stream.Sync([]string{"town:port", "town:empty", "town:arch", "town:port"})
	if err != nil || !slices.Equal(ids(d.Added), []string{"town:gate", "town:boat", "town:rope"}) ||
		!slices.Equal(stream.Loaded(), []string{"town:arch", "town:empty", "town:port"}) {
		t.Fatal(d, stream.Loaded(), err)
	}
	old := d.Added[0]
	boat := d.Added[1]
	store.poses[boat.Entity].Position[0] = 99
	d.Added[1].ID = "changed"
	stream.Objects("town:port")[0].ID = "changed too"
	d, err = stream.Sync([]string{"town:mill", "town:port"})
	if err != nil || !slices.Equal(ids(d.Added), []string{"town:wheel"}) ||
		!slices.Equal(d.Removed, []placements.Object{old}) || store.Alive(old.Entity) {
		t.Fatal(d, err)
	}
	if now := stream.Objects("town:port")[0]; now != boat || store.poses[now.Entity].Position[0] != 99 {
		t.Fatal("retained state lost", now)
	}
	if d, err = stream.Load("town:mill"); err != nil || len(d.Added) != 0 || len(d.Removed) != 0 {
		t.Fatal(d, err)
	}
	if d, err = stream.Unload("town:port"); err != nil || len(d.Removed) != 2 || store.Alive(boat.Entity) {
		t.Fatal(d, err)
	}
	if d, err = stream.Unload("town:port"); err != nil || len(d.Removed) != 0 {
		t.Fatal(d, err)
	}
	if d, err = stream.Load("town:port"); err != nil || len(d.Added) != 2 || d.Added[0].Entity == boat.Entity || store.live[d.Added[0].Entity] != placements.EntityID(boat.ID) {
		t.Fatal(d, err)
	}
	d, err = stream.Sync(nil)
	if err != nil || !slices.Equal(ids(d.Removed), []string{"town:wheel", "town:boat", "town:rope"}) || len(store.live) != 0 || len(stream.Loaded()) != 0 {
		t.Fatal(d, err)
	}
}

func TestStreamRollsBackFailedInterestChange(t *testing.T) {
	store := newStore()
	stream, err := placements.NewStream(store, streamCells())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Load("town:mill"); err != nil {
		t.Fatal(err)
	}
	mill := stream.Objects("town:mill")[0]
	conflict, err := store.Spawn(placements.EntityID("town:rope"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range [][]string{{"town:arch", "unknown"}, {"town:port", "town:arch"}} {
		d, err := stream.Sync(target)
		if err == nil || len(d.Added)+len(d.Removed) != 0 ||
			!slices.Equal(stream.Loaded(), []string{"town:mill"}) ||
			len(store.live) != 2 || !store.Alive(conflict) || !store.Alive(mill.Entity) {
			t.Fatal("failed sync changed world", store.live, d, err)
		}
	}
	if err := store.Destroy(conflict); err != nil {
		t.Fatal(err)
	}
	d, err := stream.Sync([]string{"town:arch", "town:port"})
	if err != nil || len(d.Added) != 3 || !slices.Equal(d.Removed, []placements.Object{mill}) {
		t.Fatal(d, err)
	}
}

func TestStreamTracksReleaseFailure(t *testing.T) {
	store := newStore()
	stream, err := placements.NewStream(store, streamCells())
	if err != nil {
		t.Fatal(err)
	}
	d, err := stream.Load("town:port")
	if err != nil {
		t.Fatal(err)
	}
	store.refuse = d.Added[0].Entity
	d, err = stream.Unload("town:port")
	if err == nil || !slices.Equal(ids(d.Removed), []string{"town:rope"}) || !slices.Equal(ids(stream.Objects("town:port")), []string{"town:boat"}) {
		t.Fatal(d, err)
	}
	store.refuse = world.Entity{}
	if d, err = stream.Unload("town:port"); err != nil || len(d.Removed) != 1 || len(store.live) != 0 {
		t.Fatal(d, err)
	}
}

func TestStreamRejectsBadInput(t *testing.T) {
	if _, err := placements.NewStream(nil, nil); err == nil {
		t.Fatal("accepted nil store")
	}
	for _, cells := range [][]placements.Cell{
		{{ID: "a"}, {ID: "a"}}, {{}}, {{ID: "a", Instances: []placements.Instance{{}}}},
		{{ID: "a", Instances: []placements.Instance{{ID: "x"}}}, {ID: "b", Instances: []placements.Instance{{ID: "x"}}}},
	} {
		if _, err := placements.NewStream(newStore(), cells); err == nil {
			t.Fatal(cells)
		}
	}
}

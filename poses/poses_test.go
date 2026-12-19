package poses_test

import (
	"bytes"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/placements"
	"github.com/trogonengine/mods/poses"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

const (
	gate = "@game:gate"
	lift = "@game:lift"
	spin = "@game:spin"
)

func scene() manager.Options {
	schema := placements.Schema()
	maps.Copy(schema, poses.Schema())
	base := []records.Record{
		{ID: "@game:cell", Kind: "cell", Fields: map[string]any{"x": 10, "y": 2, "z": 1}},
		{ID: "@game:box", Kind: "model", Fields: map[string]any{"mesh": "0193a000-0000-7000-8000-000000000001"}},
		{ID: gate, Kind: "placement", Fields: map[string]any{"cell": "@game:cell", "model": "@game:box", "x": 2, "y": 1, "z": 3, "width": 2, "height": 3, "yaw": 90}},
		{ID: "@game:start", Kind: "keyframe", Fields: map[string]any{"time": 0}},
		{ID: "@game:end", Kind: "keyframe", Fields: map[string]any{"time": 1, "x": 4, "y": 2, "z": -2, "width": 2, "height": 3, "depth": .5, "yaw": 180}},
		{ID: lift, Kind: "clip", Fields: map[string]any{"target": gate, "frames": []string{"@game:start", "@game:end"}, "autoplay": true}},
		{ID: "@game:turn", Kind: "keyframe", Fields: map[string]any{"time": 1, "yaw": 360}},
		{ID: spin, Kind: "clip", Fields: map[string]any{"target": gate, "frames": []string{"@game:start", "@game:turn"}, "loop": true}},
	}
	return manager.Options{Content: &records.Definition{Schema: schema, Base: base}, ValidateContent: poses.Validate}
}

func setup(t *testing.T, o manager.Options) (*poses.Simulation, placements.Object) {
	t.Helper()
	m, err := manager.Base(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	s, err := poses.New(m)
	if err != nil {
		t.Fatal(err)
	}
	cells, err := placements.Compile(m.Records())
	if err != nil {
		t.Fatal(err)
	}
	return s, placements.Object{Instance: cells[0].Instances[0], Entity: world.MakeEntity(3, 1)}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func digest(s *poses.Simulation) uint64 {
	h := core.NewStateHasher(17)
	s.HashState(&h)
	return h.Sum64()
}

func TestRelativePoseAndRestart(t *testing.T) {
	s, o := setup(t, scene())
	if s.Len() != 2 {
		t.Fatal(s.Len())
	}
	before := o
	if pose, ok := s.Sample(o); !ok || pose != o.Transform {
		t.Fatal("initial pose", pose)
	}
	check(t, s.Step(.5))
	pose, ok := s.Sample(o)
	if !ok || pose.Position != [3]float32{14, 4, 3} || pose.Scale != [3]float32{3, 6, .75} || math.Abs(float64(pose.Rotation.W)) > 1e-6 || math.Abs(float64(pose.Rotation.V[1])-1) > 1e-6 {
		t.Fatal("relative movement, scale and rotation", pose)
	}
	if next, _ := s.Sample(o); next != pose || o != before {
		t.Fatal("sample changed rest transform")
	}
	check(t, s.Step(4))
	if status, ok := s.Status(lift); !ok || !status.Selected || status.Playing || status.Time != 1 {
		t.Fatal(status)
	}
	if pose, _ := s.Sample(o); pose.Position[0] != 16 {
		t.Fatal("one-shot did not hold", pose)
	}
	check(t, s.Start(lift))
	if st, _ := s.Status(lift); !st.Playing || st.Time != 0 {
		t.Fatal("restart", st)
	}
	check(t, s.Start(spin))
	check(t, s.Stop(lift))
	check(t, s.Step(99.5))
	if st, _ := s.Status(spin); st.Time != .5 || !st.Playing {
		t.Fatal(st)
	}
	pose, _ = s.Sample(o)
	if pose.Rotation.V[1] < .70 || pose.Rotation.W > -.70 {
		t.Fatal("full turn interpolated through wrong side", pose)
	}
	check(t, s.Step(.5))
	if pose, _ := s.Sample(o); pose != o.Transform {
		t.Fatal("loop wrap", pose)
	}
	check(t, s.Step(.75))
	check(t, s.Stop(spin))
	if pose, ok := s.Sample(o); !ok || pose != o.Transform {
		t.Fatal("stop failed to restore rest pose", pose)
	}
	o.ID = "@game:unrelated"
	if _, ok := s.Sample(o); ok {
		t.Fatal("claimed unmanaged placement")
	}
}

func TestInterpolation(t *testing.T) {
	for _, tc := range []struct {
		mode string
		x    float32
	}{{"linear", 13}, {"smooth", 12.625}, {"step", 12}} {
		o := scene()
		o.Content.Base[5].Fields["interpolation"] = tc.mode
		s, obj := setup(t, o)
		check(t, s.Step(.25))
		got, _ := s.Sample(obj)
		if got.Position[0] != tc.x {
			t.Fatalf("%s: %v", tc.mode, got)
		}
		check(t, s.Step(.75))
		got, _ = s.Sample(obj)
		if got.Position[0] != 16 {
			t.Fatalf("%s: didn't reach final frame", tc.mode)
		}
	}
}

func TestFailedValidation(t *testing.T) {
	for _, tc := range []struct {
		i   int
		key string
		v   any
	}{
		{5, "frames", []string{"@game:start"}},
		{5, "frames", []string{"@game:end", "@game:start"}},
		{5, "frames", []string{"@game:start", "@game:end", "@game:end"}},
		{4, "time", .0001}, {4, "time", 3601}, {4, "width", 0}, {5, "interpolation", "unknown"},
		{7, "autoplay", true}, {5, "target", "@game:box"},
	} {
		o := scene()
		o.Content.Base[tc.i].Fields[tc.key] = tc.v
		if _, err := manager.Base(o); err == nil {
			t.Errorf("accepted %v", tc)
		}
	}
	s, _ := setup(t, scene())
	before := digest(s)
	if s.Step(-1) == nil || s.Step(math.NaN()) == nil || s.Step(poses.MaxDuration+1) == nil || s.Start("missing") == nil || s.Stop("missing") == nil || digest(s) != before {
		t.Fatal("invalid command accepted or altered playback")
	}
}

func TestTimelineSave(t *testing.T) {
	s, obj := setup(t, scene())
	check(t, s.Start(spin))
	check(t, s.Step(1.0/30))
	data, err := s.Save()
	check(t, err)
	resumed, _ := setup(t, scene())
	check(t, resumed.Restore(data))
	for range 29 {
		check(t, s.Step(1.0/30))
		check(t, resumed.Step(1.0/30))
		a, _ := s.Sample(obj)
		b, _ := resumed.Sample(obj)
		if a != b || digest(s) != digest(resumed) {
			t.Fatal("diverged after resume")
		}
	}
	if st, _ := s.Status(spin); st.Time != 0 {
		t.Fatal("loop lost fractional time", st)
	}
	before := digest(s)
	for _, pair := range [][2]string{
		{`"elapsed_ns":33333333`, `"elapsed_ns":1000000000`},
		{`"elapsed_ns":33333333`, `"elapsed_ns":null`},
		{`"clip":"@game:spin"`, `"clip":"@game:missing"`},
		{`"target":"@game:gate"`, `"target":"@game:missing"`},
		{`"fraction_ns":`, `"extra":0,"fraction_ns":`},
	} {
		bad := bytes.Replace(data, []byte(pair[0]), []byte(pair[1]), 1)
		if bytes.Equal(bad, data) || s.Restore(bad) == nil || digest(s) != before {
			t.Fatalf("accepted or mutated on %v: %s", pair, bad)
		}
	}
	o := scene()
	o.Content.Base[2].Fields["yaw"] = 5
	other, _ := setup(t, o)
	if other.Restore(data) == nil {
		t.Fatal("accepted different fingerprint")
	}
}

func TestScriptActions(t *testing.T) {
	o := scene()
	o.Dir = t.TempDir()
	o.API = scripting.API{"talk": {}, "visit": {}}
	action := scripting.Action{Target: "clip", Min: 1, Max: 1, Whole: true}
	o.Actions = scripting.Actions{"play": action, "stop": action}
	dir := filepath.Join(o.Dir, "mod")
	check(t, os.Mkdir(dir, 0755))
	check(t, os.WriteFile(filepath.Join(dir, "mod.json"), []byte(`{"id":"mod"}`), 0600))
	check(t, os.WriteFile(filepath.Join(dir, "game.tmod"), []byte(`
		func talk(){play("@game:spin",1)}
		func visit(){stop("@game:spin",1)}
	`), 0600))
	m, err := manager.Open(o)
	check(t, err)
	defer m.Close()
	check(t, m.Verify())
	s, err := poses.New(m)
	check(t, err)
	for _, event := range []string{"talk", "visit"} {
		req, err := m.Session().Dispatch(event, nil)
		check(t, err)
		if len(req) != 1 {
			t.Fatal(req)
		}
		if req[0].Name == "play" {
			check(t, s.Start(req[0].Target))
		} else {
			check(t, s.Stop(req[0].Target))
		}
		if st, _ := s.Status(spin); st.Playing != (event == "talk") {
			t.Fatal(event, st)
		}
	}
}

// The simulation only needs ID and Get. Keep renderer and storage backend
// dependencies outside the mod runtime.
type testStore struct {
	world.Store
	id        uuid.UUID
	component *world.Transform
}

func (s testStore) ID(world.Entity) uuid.UUID              { return s.id }
func (s testStore) Get(world.Entity, core.ComponentID) any { return s.component }

func TestApplyStagedWrites(t *testing.T) {
	s, obj := setup(t, scene())
	check(t, s.Step(.5))
	transform := obj.Transform
	store := testStore{id: placements.EntityID(gate), component: &transform}
	objects := []placements.Object{obj}
	if s.Apply(store, slices.Concat(objects, objects)) == nil || transform != obj.Transform {
		t.Fatal("partial write on duplicate")
	}
	check(t, s.Apply(store, objects))
	if got, _ := s.Sample(obj); transform != got {
		t.Fatal("apply", transform)
	}
	check(t, s.Stop(lift))
	check(t, s.Apply(store, objects))
	if transform != obj.Transform {
		t.Fatal("rest pose not restored")
	}
	store.component = nil
	if s.Apply(store, objects) == nil {
		t.Fatal("accepted missing component")
	}
	store.id = uuid.UUID{}
	if s.Apply(store, objects) == nil {
		t.Fatal("accepted invalid ID")
	}
}

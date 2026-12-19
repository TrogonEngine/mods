package quests_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/quests"
	"github.com/trogonengine/mods/records"
)

func port(t *testing.T) *quests.Journal {
	t.Helper()
	m, err := manager.Open(manager.Options{
		Dir: "testdata", Content: &records.Definition{Schema: quests.Schema()}, ValidateContent: quests.Validate,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	j, err := quests.New(m)
	if err != nil || len(j.NPCs()) != 2 {
		t.Fatal(err, m.List())
	}
	return j
}

func replies(t *testing.T, j *quests.Journal, actor, line string, want ...string) {
	t.Helper()
	d, ok := j.Dialogue("port:" + actor)
	if !ok || d.ID != "port:"+line || d.Line == "" {
		t.Fatalf("%s: %+v", actor, d)
	}
	var got []string
	for _, c := range d.Choices {
		got = append(got, c.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: got %v, want %v", line, got, want)
	}
}

func hash(j *quests.Journal) uint64 {
	h := core.NewStateHasher(0)
	j.HashState(&h)
	return h.Sum64()
}

func snapshot(t *testing.T, j *quests.Journal) []byte {
	t.Helper()
	b, err := j.Save()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDialogueBranch(t *testing.T) {
	j := port(t)
	if _, ok := j.Dialogue("port:missing"); ok {
		t.Fatal("unknown NPC")
	}
	if _, _, err := j.Talk("port:keeper"); err != nil {
		t.Fatal(err)
	}
	if p, ok := j.Status("port:signal"); !ok || p.Started {
		t.Fatal("manual quest started without consent", p)
	}
	replies(t, j, "keeper", "offer", "port:ask", "port:leave")
	d, _ := j.Dialogue("port:keeper")
	d.Choices[0].ID = "port:trade"
	replies(t, j, "keeper", "offer", "port:ask", "port:leave")
	for _, id := range []string{"port:trade", "port:accept", "port:claim", "port:back", "port:missing"} {
		if _, err := j.Choose("port:keeper", id); err == nil {
			t.Fatalf("accepted invalid option %q", id)
		}
	}
	if err := j.Give("port:coin", 1); err != nil {
		t.Fatal(err)
	}
	replies(t, j, "keeper", "offer", "port:ask", "port:trade", "port:leave")
	next, err := j.Choose("port:keeper", "port:trade")
	if err != nil || next.ID != "port:ready" || j.Count("port:pass") != 1 {
		t.Fatal(next, err, j.Inventory())
	}
	if _, ok := j.Inventory()["port:coin"]; ok {
		t.Fatal("empty stacks must be removed")
	}
	if _, err := j.Choose("port:guard", "port:ask"); err != nil {
		t.Fatal(err)
	}
	saved := snapshot(t, j)
	resumed := port(t)
	if err := resumed.Restore(saved); err != nil || !bytes.Equal(saved, snapshot(t, resumed)) || hash(j) != hash(resumed) {
		t.Fatal("conversation did not round-trip", err)
	}
	j.EndDialogue("port:keeper")
	if hash(j) == hash(resumed) {
		t.Fatal("cursor missing from hash")
	}
	replies(t, resumed, "keeper", "ready", "port:accept", "port:back")
	replies(t, resumed, "guard", "story", "port:leave")
	if _, err = resumed.Choose("port:keeper", "port:back"); err != nil {
		t.Fatal(err)
	}
	if err := resumed.Give("port:coin", 1); err != nil {
		t.Fatal(err)
	}
	replies(t, resumed, "keeper", "offer", "port:ask", "port:accept", "port:leave")
	if _, err := resumed.Choose("port:keeper", "port:trade"); err == nil {
		t.Fatal("repeated one-time trade")
	}
	next, err = resumed.Choose("port:keeper", "port:accept")
	if err != nil || next.ID != "" || resumed.Count("port:pass") != 1 {
		t.Fatal(next, err, resumed.Inventory())
	}
	if p, _ := resumed.Status("port:signal"); !p.Started || p.Next != "port:lantern" {
		t.Fatal(p)
	}
	resumed.Visit("port:lantern")
	replies(t, resumed, "keeper", "offer", "port:ask", "port:leave")
	if _, done, err := resumed.Talk("port:keeper"); err != nil || !slices.Equal(done, []string{"port:signal"}) {
		t.Fatal(err, done)
	}
	replies(t, resumed, "keeper", "offer", "port:ask", "port:claim", "port:leave")
	resumed.EndDialogue("port:guard")
	if _, err := resumed.Choose("port:guard", "port:claim"); err != nil {
		t.Fatal(err)
	}
	replies(t, resumed, "keeper", "offer", "port:ask", "port:leave")
	if resumed.Count("port:coin") != 2 || resumed.Count("port:badge") != 1 {
		t.Fatal(resumed.Inventory())
	}
	if err := j.Restore(snapshot(t, resumed)); err != nil || hash(j) != hash(resumed) {
		t.Fatal("lost completed quest", err)
	}
}

func TestDialogueAtomic(t *testing.T) {
	j := port(t)
	if err := j.Give("port:coin", 1); err != nil {
		t.Fatal(err)
	}
	// A displayed option becomes invalid when the reward stack fills.
	replies(t, j, "keeper", "offer", "port:ask", "port:trade", "port:leave")
	if err := j.Give("port:pass", 1000000); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, j)
	if _, err := j.Choose("port:keeper", "port:trade"); err == nil || !bytes.Equal(before, snapshot(t, j)) {
		t.Fatal("failed trade changed journal")
	}
	good := port(t)
	if err := good.Give("port:coin", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := good.Choose("port:keeper", "port:trade"); err != nil {
		t.Fatal(err)
	}
	save := snapshot(t, good)
	for from, to := range map[string]string{
		`"port:ready"`:        `"port:watch"`,
		`"port:keeper"`:       `"port:guard"`,
		`"port:trade"`:        `"port:claim"`,
		`"port:trade":true`:   `"port:ask":true`,
		`{"port:trade":true}`: `{}`,
		`true`:                `false`,
		`"cursors":`:          `"cursors":{},"cursors":`,
	} {
		bad := bytes.Replace(save, []byte(from), []byte(to), 1)
		if bytes.Equal(save, bad) || j.Restore(bad) == nil || !bytes.Equal(before, snapshot(t, j)) {
			t.Fatalf("bad restore %s", bad)
		}
	}
	good.EndDialogue("port:keeper")
	unspent := port(t)
	if err := unspent.Give("port:pass", 1); err != nil || hash(unspent) == hash(good) {
		t.Fatal("one-time flags missing from hash", err)
	}
}

func TestDialoguePatchValidation(t *testing.T) {
	for _, change := range []string{
		`{"id":"port:offer","kind":"dialogue","fields":{"choices":["port:ask","port:ask"]}}`,
		`{"id":"port:accept","kind":"choice","fields":{"completed":"port:signal"}}`,
		`{"id":"port:accept","kind":"choice","fields":{"requires":"port:keeper"}}`,
	} {
		o := manager.Options{Dir: t.TempDir(), Content: &records.Definition{Schema: quests.Schema()}, ValidateContent: quests.Validate}
		if err := o.Install("testdata/port"); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(o.Dir, "patch")
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "mod.json"), []byte(`{"id":"patch","requires":["port"]}`), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "records.json"), []byte(`{"records":[`+change+`]}`), 0644); err != nil {
			t.Fatal(err)
		}
		m, err := manager.Open(o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		j, err := quests.New(m)
		if err != nil {
			t.Fatal(err)
		}
		replies(t, j, "keeper", "offer", "port:ask", "port:leave")
		found := false
		for _, info := range m.List() {
			if info.ID == "patch" && info.Problem != "" {
				found = true
			}
		}
		if !found {
			t.Fatal(m.List(), change)
		}
	}
}

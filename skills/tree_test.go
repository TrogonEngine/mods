package skills_test

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/skills"
)

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func watch(t *testing.T, build string) *skills.Tree {
	t.Helper()
	m, err := manager.Open(manager.Options{Dir: "testdata", BuildID: build, Content: &records.Definition{Schema: skills.Schema()}, ValidateContent: skills.Validate})
	ok(t, err)
	t.Cleanup(func() { _ = m.Close() })
	ok(t, m.Verify())
	tree, err := skills.New(m)
	ok(t, err)
	return tree
}

func saved(t *testing.T, tree *skills.Tree) []byte {
	t.Helper()
	b, err := tree.Save()
	ok(t, err)
	return b
}

func hash(tree *skills.Tree) uint64 {
	h := core.NewStateHasher(0)
	tree.HashState(&h)
	return h.Sum64()
}

func TestLearn(t *testing.T) {
	tr := watch(t, "game")
	initial := hash(tr)
	if tr.CanLearn("missing") || tr.Learn("missing") == nil || tr.Gain("missing", 1) == nil ||
		tr.Gain("watch:blade", 0) == nil || tr.Gain("watch:blade", -1) == nil ||
		tr.Level("missing") != 0 || tr.XP("missing") != 0 || tr.Points("missing") != 0 || tr.Rank("missing") != 0 {
		t.Fatal("invalid input accepted")
	}
	if initial != hash(tr) {
		t.Fatal("invalid input changed state")
	}
	ok(t, tr.Gain("watch:blade", 9))
	if tr.Level("watch:blade") != 0 || tr.CanLearn("watch:strike") || tr.Learn("watch:strike") == nil || hash(tr) == initial {
		t.Fatal("partial XP")
	}
	ok(t, tr.Gain("watch:blade", 21))
	ok(t, tr.Learn("watch:strike"))
	if tr.CanLearn("watch:counter") || tr.Learn("watch:counter") == nil {
		t.Fatal("missing cross-skill prerequisite")
	}
	ok(t, tr.Gain("watch:guard", math.MaxInt))
	if tr.XP("watch:guard") != 80 || tr.Level("watch:guard") != 4 {
		t.Fatal("XP did not saturate")
	}
	ok(t, tr.Learn("watch:brace"))
	if !tr.CanLearn("watch:counter") {
		t.Fatal("missing available perk")
	}
	ok(t, tr.Learn("watch:strike"))
	before := saved(t, tr)
	if tr.Learn("watch:strike") == nil || tr.Learn("watch:counter") == nil || tr.Points("watch:blade") != 1 || tr.Points("watch:guard") != 3 ||
		!bytes.Equal(before, saved(t, tr)) {
		t.Fatal("overspending or exceeding rank cap changed state")
	}
	ok(t, tr.Gain("watch:blade", 10))
	ok(t, tr.Learn("watch:counter"))
	if damage, armor := tr.Bonuses(); damage != 10 || armor != 3 || tr.Points("watch:blade") != 0 || tr.Rank("watch:strike") != 2 {
		t.Fatal(damage, armor)
	}
}

func TestSaveRestore(t *testing.T) {
	source := watch(t, "demo")
	ok(t, source.Gain("watch:blade", 45))
	ok(t, source.Gain("watch:guard", 20))
	ok(t, source.Learn("watch:strike"))
	ok(t, source.Learn("watch:strike"))
	ok(t, source.Learn("watch:brace"))
	ok(t, source.Learn("watch:counter"))
	data := saved(t, source)
	resumed := watch(t, "demo")
	ok(t, resumed.Restore(data))
	if d, a := resumed.Bonuses(); d != 10 || a != 3 || resumed.Points("watch:blade") != 0 || hash(source) != hash(resumed) || !bytes.Equal(data, saved(t, resumed)) {
		t.Fatal("restore failed", d, a, string(data))
	}
	if watch(t, "other").Restore(data) == nil || resumed.Restore(make([]byte, 1<<20+1)) == nil {
		t.Fatal("accepted incompatible snapshot")
	}
	ok(t, resumed.Gain("watch:blade", 5))
	before := hash(resumed)
	if before == hash(source) {
		t.Fatal("characters share progression")
	}
	for _, tc := range [][2]string{
		{`"watch:guard":20`, `"watch:guard":null`},
		{`"watch:blade":45`, `"watch:blade":61`},
		{`"watch:blade":45`, `"watch:blade":-1`},
		{`"watch:blade":45`, `"watch:blade":30`},
		{`"watch:brace":1`, `"watch:brace":0`},
		{`"watch:counter":1`, `"watch:counter":null`},
		{`"watch:counter":1`, `"watch:counter":-1`},
		{`"watch:strike":2`, `"watch:strike":3`},
		{`"watch:strike":2`, `"watch:strike":1.5`},
		{`"watch:strike":2`, `"watch:unknown":2`},
		{`"watch:strike":2`, `"watch:strike":1,"watch:strike":2`},
		{`"ranks":`, `"extra":1,"ranks":`},
	} {
		bad := bytes.Replace(data, []byte(tc[0]), []byte(tc[1]), 1)
		if bytes.Equal(data, bad) || resumed.Restore(bad) == nil || hash(resumed) != before || resumed.Points("watch:blade") != 1 {
			t.Fatal("non-atomic or invalid restore", string(bad))
		}
	}
}

func skill(id string, level int) records.Record {
	return records.Record{ID: id, Kind: "skill", Fields: map[string]any{"name": id, "xp_per_level": 1, "max_level": level}}
}

func perk(id string, parents ...string) records.Record {
	return records.Record{ID: id, Kind: "perk", Fields: map[string]any{"name": id, "skill": "@game:s", "requires": parents}}
}

func validate(base ...records.Record) error {
	c, err := records.New(records.Definition{Schema: skills.Schema(), Base: base})
	if err != nil {
		return err
	}
	return skills.Validate(c)
}

func TestPerkGraph(t *testing.T) {
	// Only four purchases are needed because the two paths share D.
	base := []records.Record{skill("@game:s", 4), perk("@game:a", "@game:b", "@game:c"), perk("@game:b", "@game:d"), perk("@game:c", "@game:d"), perk("@game:d")}
	ok(t, validate(base...))
	base[0] = skill("@game:s", 3)
	if err := validate(base...); err == nil || !strings.Contains(err.Error(), "4 points") {
		t.Fatal("unreachable perk", err)
	}
	base[0] = skill("@game:s", 4)
	for _, invalid := range []records.Record{
		perk("@game:d", "@game:a"), perk("@game:d", "@game:d"), perk("@game:d", "@game:c", "@game:c"),
	} {
		base[4] = invalid
		if validate(base...) == nil {
			t.Fatal("invalid prerequisite", invalid)
		}
	}
	for key, value := range map[string]any{"name": " ", "cost": 1.5, "level": 5, "damage": 0.2, "armor": 1.1, "ranks": 5} {
		base[4] = perk("@game:d")
		base[4].Fields[key] = value
		if validate(base...) == nil {
			t.Fatal("invalid field", key, value)
		}
	}
	base[0].Fields["xp_per_level"] = 1.5
	if validate(base[0]) == nil {
		t.Fatal("fractional XP")
	}
	if _, err := skills.New(nil); err == nil || skills.Validate(nil) == nil {
		t.Fatal("nil inputs")
	}
}

func TestModCycleRejected(t *testing.T) {
	o := manager.Options{Dir: t.TempDir(), Content: &records.Definition{Schema: skills.Schema()}, ValidateContent: skills.Validate}
	ok(t, o.Install("testdata/watch"))
	dir := filepath.Join(o.Dir, "loop")
	ok(t, os.Mkdir(dir, 0700))
	ok(t, os.WriteFile(filepath.Join(dir, "mod.json"), []byte(`{"id":"loop","requires":["watch"]}`), 0600))
	ok(t, os.WriteFile(filepath.Join(dir, "records.json"), []byte(`{"records":[{"kind":"perk","id":"watch:brace","fields":{"requires":["watch:counter"]}}]}`), 0600))
	if err := o.Command(io.Discard, "verify"); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatal(err)
	}
	m, err := manager.Open(o)
	ok(t, err)
	defer m.Close()
	tr, err := skills.New(m)
	ok(t, err)
	ok(t, tr.Gain("watch:guard", 20))
	ok(t, tr.Learn("watch:brace"))
}

func TestLimits(t *testing.T) {
	base := []records.Record{skill("@game:s", skills.MaxLevel)}
	for i := range skills.MaxPerks {
		base = append(base, perk(fmt.Sprintf("@game:p%04d", i)))
	}
	ok(t, validate(base...))
	if validate(append(base, perk("@game:oneMore"))...) == nil {
		t.Fatal("oversized tree")
	}
	var needs []string
	for i := range skills.MaxPrerequisites + 1 {
		needs = append(needs, base[i+2].ID)
	}
	base[1].Fields["requires"] = needs
	if validate(base...) == nil {
		t.Fatal("too many prerequisites")
	}
	base = nil
	for i := range skills.MaxSkills + 1 {
		base = append(base, skill(fmt.Sprintf("@game:s%03d", i), 1))
	}
	if validate(base...) == nil {
		t.Fatal("too many skills")
	}
}

func TestBonusCap(t *testing.T) {
	base := []records.Record{skill("@game:s", skills.MaxLevel), perk("@game:one"), perk("@game:two")}
	for _, p := range base[1:] {
		p.Fields["ranks"] = 100
		p.Fields["damage"] = 10000
		p.Fields["armor"] = 10000
	}
	m, err := manager.Base(manager.Options{Content: &records.Definition{Schema: skills.Schema(), Base: base}})
	ok(t, err)
	defer m.Close()
	tr, err := skills.New(m)
	ok(t, err)
	ok(t, tr.Gain("@game:s", math.MaxInt))
	for range 100 {
		ok(t, tr.Learn("@game:one"))
	}
	ok(t, tr.Learn("@game:two"))
	if d, a := tr.Bonuses(); d != skills.MaxBonus || a != skills.MaxBonus {
		t.Fatal(d, a)
	}
}

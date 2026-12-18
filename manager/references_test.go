package manager_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

func TestEffectiveReferences(t *testing.T) {
	o := manager.Options{Dir: t.TempDir(), Content: &records.Definition{
		Schema: records.Schema{"place": {
			"label": {Type: records.Text},
			"exit":  {Type: records.Ref, Target: "place", Optional: true},
			"route": {Type: records.Refs, Target: "place", Optional: true},
		}},
		Base: []records.Record{
			{Kind: "place", ID: "@game:port", Fields: map[string]any{
				"label": "Harbor", "exit": "@game:camp", "route": []string{"@game:port", "@game:camp", "@game:port"},
			}},
			{Kind: "place", ID: "@game:camp", Fields: map[string]any{"label": "@game:port", "exit": "@game:port"}},
		},
	}}
	dir := filepath.Join(o.Dir, "stations")
	folder(t, dir, `{"id":"stations"}`, "")
	write(t, filepath.Join(dir, "records.json"), []byte(`{"records":[
		{"kind":"place","id":"stations:landing","fields":{"label":"Pier","exit":"@game:port"}},
		{"kind":"place","id":"@game:camp","fields":{"exit":"@game:camp"}},
		{"kind":"place","id":"@game:port","fields":{"exit":"@game:port","route":{"remove":["@game:camp"],"add":["stations:landing"]}}}
	]}`))
	want := `{
		"id":"@game:port",
		"incoming":[
			{"from":"@game:port","field":"exit","to":"@game:port"},
			{"from":"@game:port","field":"route","index":0,"to":"@game:port"},
			{"from":"@game:port","field":"route","index":1,"to":"@game:port"},
			{"from":"stations:landing","field":"exit","to":"@game:port"}
		],
		"outgoing":[
			{"from":"@game:port","field":"exit","to":"@game:port"},
			{"from":"@game:port","field":"route","index":0,"to":"@game:port"},
			{"from":"@game:port","field":"route","index":1,"to":"@game:port"},
			{"from":"@game:port","field":"route","index":2,"to":"stations:landing"}
		]
	}`
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, []byte(want), "", "  "); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if got := run(t, o, "refs", "@game:port"); got != pretty.String()+"\n" {
			t.Fatalf("unexpected refs report %s", got)
		}
	}
	m := open(t, o)
	before := m.Records().List("")
	report, err := m.References("@game:port")
	if err != nil {
		t.Fatal(err)
	}
	*report.Incoming[1].Index = 9
	report.Outgoing[1].To = "altered"
	if *report.Outgoing[1].Index != 0 {
		t.Fatal("two directions of a self-reference shared index storage")
	}
	again, err := m.References("@game:port")
	if err != nil || *again.Incoming[1].Index != 0 || again.Outgoing[1].To != "@game:port" || !reflect.DeepEqual(before, m.Records().List("")) {
		t.Fatalf("mutated catalog or shared results: %+v %v", again, err)
	}
	run(t, o, "disable", "stations")
	base, err := open(t, o).References("@game:port")
	if err != nil || len(base.Incoming) != 3 || base.Incoming[0].From != "@game:camp" || base.Outgoing[0].To != "@game:camp" {
		t.Fatalf("disabled override remained: %+v %v", base, err)
	}
}

func TestReferenceCommandArguments(t *testing.T) {
	o := options(t)
	if got := run(t, o, "refs", "@game:coin"); !strings.Contains(got, `"incoming": []`) || !strings.Contains(got, `"outgoing": []`) {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		opts manager.Options
		args []string
		want string
	}{
		{o, []string{"refs"}, "usage: mods refs ID"},
		{o, []string{"refs", ""}, "usage: mods refs ID"},
		{o, []string{"refs", "a", "b"}, "usage: mods refs ID"},
		{o, []string{"refs", "@game:unknown"}, `unknown record "@game:unknown"`},
		{manager.Options{Dir: t.TempDir()}, []string{"refs", "mod:id"}, "game does not expose records"},
	} {
		var out bytes.Buffer
		if err := tc.opts.Command(&out, tc.args...); err == nil || err.Error() != tc.want || out.Len() > 0 {
			t.Errorf("args %v: unexpected error %v or output %s", tc.args, err, out.String())
		}
	}
}

package placements_test

import (
	"testing"

	"github.com/trogonengine/mods/placements"
	"github.com/trogonengine/mods/records"
)

func TestSharedModelAndCellPatch(t *testing.T) {
	c, err := records.New(records.Definition{Schema: placements.Schema()})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err = c.Apply("town", nil, []byte(`{"records":[
       {"kind":"placement","id":"town:a","fields":{"model":"town:oak","cell":"town:port","x":2,"y":0,"z":1,"yaw":180}},
       {"kind":"placement","id":"town:b","fields":{"model":"town:oak","cell":"town:port","x":1,"y":0,"z":-1}},
       {"kind":"cell","id":"town:port","fields":{"x":3,"y":1,"z":0}},
       {"kind":"model","id":"town:oak","fields":{"mesh":"0193a000-0000-7000-8000-000000000001","red":0.5}}
    ]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	cells, err := placements.Compile(c)
	if err != nil || len(cells) != 1 || len(cells[0].Instances) != 2 {
		t.Fatal(cells, err)
	}
	a := cells[0].Instances[0]
	if a.Transform.Position != [3]float32{5, 1, 1} || a.Transform.Rotation.V[1] != 1 || a.Color != [4]float32{.5, 1, 1, 1} {
		t.Fatal(a)
	}
	patch, _, err := c.Apply("move", []string{"town"}, []byte(`{"records":[
       {"kind":"cell","id":"town:port","fields":{"x":10}},
       {"kind":"placement","id":"town:b","fields":{"disabled":true}},
       {"kind":"model","id":"town:oak","fields":{"green":0.25}}
    ]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := placements.Compile(patch)
	if err != nil || len(moved) != 1 || len(moved[0].Instances) != 1 {
		t.Fatal(moved, err)
	}
	b := moved[0].Instances[0]
	if placements.EntityID(a.ID) != placements.EntityID(b.ID) || b.Transform.Position[0] != 12 || b.Color[1] != 0.25 {
		t.Fatal(b)
	}
}

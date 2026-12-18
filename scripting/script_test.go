package scripting_test

import (
	"strings"
	"testing"

	"github.com/trogonengine/mods/scripting"
)

func TestAtomicHandler(t *testing.T) {
	api := scripting.API{"step": {"input": {ReadOnly: true}, "speed": {Min: 1, Max: 8}}}
	p, err := scripting.Compile([]byte("func step(){ speed = 2; speed = 12 / input }"), api)
	if err != nil {
		t.Fatal(err)
	}
	state := scripting.Values{"input": 0, "speed": 4}
	if err := p.Emit("step", state); err == nil || state["speed"] != 4 {
		t.Fatal("failed handler changed state")
	}
	state["input"] = 1
	if err := p.Emit("step", state); err != nil || state["speed"] != 8 {
		t.Fatalf("bounds: %v %v", state, err)
	}
	for _, src := range []string{"func step(){input=1}", "func step(){for{}}", strings.Repeat(" ", scripting.MaxBytes+1) + "func step(){}"} {
		if _, err := scripting.Compile([]byte(src), api); err == nil {
			t.Fatal("accepted invalid program")
		}
	}
}

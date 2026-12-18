package scripting_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/mods/scripting"
)

var numericAPI = scripting.API{"step": {"input": {ReadOnly: true}, "speed": {Min: 1, Max: 8}}}

func TestNumericHelpers(t *testing.T) {
	p, err := scripting.Compile([]byte(`
		func step() {
			delta := abs(input)
			adjusted := change(speed, max(delta, floorSpeed()))
			if input < 0 {
				n := min(1, adjusted)
				speed = n
			} else {
				n := adjusted
				speed = n
			}
			delta = delta + 2
		}
		func change(base, amount number) number {
			result := base + amount
			if amount > 2 { result = result + 2 }
			return clamp(result, 1, 15)
		}
		func floorSpeed() number { return 1 }
	`), numericAPI)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Events(), []string{"step"}) || p.Handles("change") || len(p.Initial()) != 0 {
		t.Fatal("a helper became an event or a local became persistent")
	}
	for _, tc := range []struct{ input, want float64 }{{0, 3}, {2, 4}, {3, 7}, {99, 8}, {-3, 1}} {
		values := scripting.Values{"speed": 2, "input": tc.input}
		err := p.Emit("step", values)
		if err != nil || !maps.Equal(values, scripting.Values{"input": tc.input, "speed": tc.want}) {
			t.Errorf("input %v: %v %v", tc.input, values, err)
		}
	}
}

func TestNestedHelperArgumentsAndSlotReuse(t *testing.T) {
	p, err := scripting.Compile([]byte(`
		var runs = 0
		func step() {
			runs = runs + 1
			original := 2
			speed = add(add(original, input), add(input, 1))
			speed = speed + original
		}
		func add(original number, b number) number {
			original = original + b
			return original
		}
	`), numericAPI)
	if err != nil {
		t.Fatal(err)
	}
	state := p.Initial()
	v := scripting.Values{"input": 1, "speed": 1}
	for i := 1; i < 4; i++ {
		_, err = p.Run("step", v, state)
		if err != nil || v["speed"] != 7 || !maps.Equal(state, scripting.Values{"runs": float64(i)}) {
			t.Fatalf("run %d: values %v, state %v, err %v", i, v, state, err)
		}
	}
}

func TestHelperFaultRollsBackAllOutputs(t *testing.T) {
	actions := scripting.Actions{"give": {Target: "item", Min: 1, Max: 8, Whole: true}}
	matches := func(id, target string) bool {
		return id == "kit:coin" && target == "item" || id == "kit:npc" && target == ""
	}
	for _, fault := range []string{"1 / x", "1e300 * 1e300", "clamp(x, 2, x)"} {
		p, err := scripting.CompileActions([]byte(`
			var runs = 0
			func fail(x number) number { return `+fault+` }
			func step() {
				speed = 7
				runs = runs + 1
				if subject("kit:npc") { give("kit:coin", abs(-2)) }
				if input == 0 && fail(input) { speed = 1 }
			}`), numericAPI, actions, matches)
		if err != nil {
			t.Fatal(err)
		}
		state := p.Initial()
		v := scripting.Values{"input": 0, "speed": 4}
		req, err := p.RunAt("step", "kit:npc", v, state)
		if err == nil || len(req) > 0 || v["speed"] != 4 || state["runs"] != 0 {
			t.Errorf("%s: partial commit %+v %v %v %v", fault, req, v, state, err)
		}
		v["input"] = 1
		req, err = p.RunAt("step", "kit:npc", v, state)
		if err != nil || len(req) != 1 || req[0].Value != 2 || v["speed"] != 7 || state["runs"] != 1 {
			t.Errorf("%s: short circuit %+v %v %v %v", fault, req, v, state, err)
		}
	}
}

func TestInvalidNumericDeclarations(t *testing.T) {
	for _, decl := range []string{
		"func a() number { return a() }",
		"func a() number { return b() }; func b() number { return a() }",
		"func a() number { return input }",
		"func a() number { speed = 2; return 0 }",
		"var runs = 0; func a() number { return runs }",
		"func a() number { return subject(\"kit:npc\") }",
		"func a() number { give(\"kit:coin\", 1); return 0 }",
		"func a() number { return step() }",
		"func a() number { if 1 { return 3 }; return 4 }",
		"func a() number { return 2, 3 }",
		"func a() number {}",
		"func a() number",
		"func a() (v number) { return 1 }",
		"func a() (number, number) { return 1, 2 }",
		"func a() float64 { return 1 }",
		"func a(x string) number { return 2 }",
		"func a(...number) number { return 1 }",
		"func a(x, x number) number { return x }",
		"func a(a,b,c,d,e,f,g,h,i number) number { return 1 }",
		"func a(_ number) number { return 2 }",
		"func a(number) number { return 1 }",
		"func a() number { return 1 }; func a() number { return 2 }",
		"func clamp() number { return 1 }",
		"func step() number { return 1 }",
		"func give() number { return 1 }",
		"func subject() number { return 1 }",
	} {
		actions := scripting.Actions{"give": {Target: "item", Min: 1, Max: 10}}
		if _, err := scripting.CompileActions([]byte("func step() {}\n"+decl), numericAPI, actions, func(string, string) bool { return true }); err == nil {
			t.Errorf("accepted %q", decl)
		}
	}
	for _, stmt := range []string{
		"if input { x := 2 }; speed = x",
		"x := x",
		"x := 1; x := 2",
		"x := 1; if 1 { x := 2 }",
		"runs := 2",
		"input := 2",
		"speed := 1",
		"_ := 1",
		"x, y := 1, 2",
		"x := f()",
		"x := f(1, 2)",
		"x := f(input...)",
		"x := min(2)",
		"x := clamp(1, 2)",
		"x := abs(1,2)",
		"x := os.Exit(1)",
		"x := func() number {return 1}()",
	} {
		src := "var runs = 0; func f(v number) number {return v}; func step(){" + stmt + "}"
		if _, err := scripting.Compile([]byte(src), numericAPI); err == nil {
			t.Errorf("accepted %q", stmt)
		}
	}
}

func TestStaticHelperLimits(t *testing.T) {
	chain := func(depth, fanout int) string {
		var src strings.Builder
		src.WriteString("func step(){speed = f0(input)}\n")
		for i := 0; i < depth-1; i++ {
			next := fmt.Sprintf("f%d(x)", i+1)
			fmt.Fprintf(&src, "func f%d(x number) number {return %s}\n", i, next+strings.Repeat("+"+next, fanout-1))
		}
		fmt.Fprintf(&src, "func f%d(x number) number {return x}", depth-1)
		return src.String()
	}
	for _, tc := range []struct {
		source  string
		wantErr bool
	}{
		{chain(8, 1), false},
		{chain(9, 1), true},
		{chain(5, 2), false},
		{chain(7, 3), true},
	} {
		_, err := scripting.Compile([]byte(tc.source), numericAPI)
		if tc.wantErr && (err == nil || !strings.Contains(err.Error(), "expanded nodes")) || !tc.wantErr && err != nil {
			t.Fatalf("unexpected result for %q: %v", tc.source, err)
		}
	}
	// Count helper parameters and locals together with event fields, including
	// the caller's live locals. Reject overflows before invoking the handler.
	fields := make(map[string]scripting.Field)
	v := make(scripting.Values)
	for i := range 61 {
		name := fmt.Sprintf("in%d", i)
		fields[name] = scripting.Field{ReadOnly: true}
		v[name] = 0
	}
	api := scripting.API{"step": fields}
	src := []byte("func step(){ a := 2; a = f(a) }; func f(x number) number { b := x; return b }")
	p, err := scripting.Compile(src, api)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Emit("step", v); err != nil {
		t.Fatal(err)
	}
	fields["extra"] = scripting.Field{ReadOnly: true}
	if _, err := scripting.Compile(src, api); err == nil {
		t.Fatal("accepted 65 live slots")
	}
}

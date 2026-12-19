package scripting

import (
	"errors"
	"fmt"
	"go/ast"
	"maps"
	"math"
	"slices"
)

const (
	maxArgs          = 8
	maxCallDepth     = 8
	maxExpandedNodes = 2048
)

// limits tracks a conservative upper bound on one invocation. Count both
// branches, even for a constant test. Counting the expanded body prevents a
// small acyclic graph of repeated calls from doing exponential work.
type limits struct {
	slots, depth, nodes int
}

func bodyLimits(body *ast.BlockStmt, slots int) limits {
	l := limits{slots: slots}
	ast.Inspect(body, func(n ast.Node) bool {
		if n != nil {
			l.nodes++
		}
		return true
	})
	return l
}

type helper struct {
	body   *ast.BlockStmt
	params []string
	busy   bool
	run    expression
	limits
}

func numeric(t ast.Expr) bool {
	id, ok := t.(*ast.Ident)
	return ok && id.Name == "number"
}

// Register every signature first so calls can refer to later declarations.
// Compile unused helpers too, including their full graphs and numeric bounds.
func compileHelpers(file *ast.File, api API, actions Actions, initial Values) (map[string]*helper, error) {
	helpers := map[string]*helper{}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Type.Results == nil {
			continue
		}
		name := fn.Name.Name
		_, event := api[name]
		_, action := actions[name]
		_, variable := initial[name]
		if event || action || variable || name == "_" || len(name) > 64 || name == "subject" || builtinArity(name) > 0 || helpers[name] != nil {
			return nil, fmt.Errorf("invalid, reserved or duplicate helper %q", name)
		}
		results := fn.Type.Results.List
		if fn.Recv != nil || fn.Type.TypeParams != nil || fn.Body == nil || len(results) != 1 || len(results[0].Names) != 0 || !numeric(results[0].Type) {
			return nil, fmt.Errorf("%s: expected func helper(args number) number { ... }", name)
		}
		helper := &helper{body: fn.Body}
		for _, param := range fn.Type.Params.List {
			if !numeric(param.Type) || len(param.Names) == 0 || len(helper.params)+len(param.Names) > maxArgs {
				return nil, fmt.Errorf("%s: expected up to %d named number parameters", name, maxArgs)
			}
			for _, id := range param.Names {
				if id.Name == "_" || len(id.Name) > 64 || slices.Contains(helper.params, id.Name) {
					return nil, fmt.Errorf("%s: invalid or duplicate parameter %q", name, id.Name)
				}
				helper.params = append(helper.params, id.Name)
			}
		}
		helpers[name] = helper
	}
	for _, name := range slices.Sorted(maps.Keys(helpers)) {
		if err := helpers[name].compile(helpers); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return helpers, nil
}

func (h *helper) compile(helpers map[string]*helper) error {
	if h.run != nil {
		return nil
	}
	if h.busy {
		return errors.New("recursive helper call")
	}
	h.busy = true
	body := h.body.List
	var ret *ast.ReturnStmt
	if len(body) > 0 {
		ret, _ = body[len(body)-1].(*ast.ReturnStmt)
	}
	if ret == nil || len(ret.Results) != 1 {
		return errors.New("numeric helper must end with a single return value")
	}
	// Only the parameters, locals and other pure helpers are in scope.
	c := compiler{names: h.params, helpers: helpers, limits: bodyLimits(h.body, len(h.params))}
	steps, err := c.sequence(body[:len(body)-1])
	if err != nil {
		return err
	}
	result, err := c.expr(ret.Results[0])
	if err != nil {
		return err
	}
	h.run = func(f *frame) float64 {
		steps(f)
		return result(f)
	}
	h.limits = c.limits
	h.busy = false
	return nil
}

func builtinArity(name string) int {
	switch name {
	case "abs":
		return 1
	case "min", "max":
		return 2
	case "clamp":
		return 3
	}
	return 0
}

func (h *compiler) numericCall(name string, list []ast.Expr) (expression, error) {
	arity := builtinArity(name)
	fn := h.helpers[name]
	if fn != nil {
		arity = len(fn.params)
	} else if arity == 0 {
		return nil, fmt.Errorf("unknown numeric function %q", name)
	}
	if len(list) != arity {
		return nil, fmt.Errorf("%s expects %d arguments", name, arity)
	}
	args := make([]expression, arity)
	for i, e := range list {
		x, err := h.expr(e)
		if err != nil {
			return nil, err
		}
		args[i] = x
	}
	switch name {
	case "abs":
		return func(f *frame) float64 { return math.Abs(args[0](f)) }, nil
	case "min":
		return func(f *frame) float64 { return min(args[0](f), args[1](f)) }, nil
	case "max":
		return func(f *frame) float64 { return max(args[0](f), args[1](f)) }, nil
	case "clamp":
		return func(f *frame) float64 {
			value, lo, hi := args[0](f), args[1](f), args[2](f)
			if lo > hi {
				f.invalid = true
				return 0
			}
			return min(max(value, lo), hi)
		}, nil
	}

	if err := fn.compile(h.helpers); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	offset := len(h.names)
	h.depth = max(h.depth, 1+fn.depth)
	h.slots = max(h.slots, offset+fn.slots)
	h.nodes += fn.nodes
	if h.depth > maxCallDepth || h.slots > len(frame{}.slots) || h.nodes > maxExpandedNodes {
		return nil, fmt.Errorf("%s: call exceeds %d levels, %d slots or %d expanded nodes", name, maxCallDepth, len(frame{}.slots), maxExpandedNodes)
	}
	run := fn.run
	return func(f *frame) float64 {
		// Arguments may themselves call helpers using the same free slots.
		// Evaluate them all before writing the callee's parameters.
		var values [maxArgs]float64
		for i, arg := range args {
			values[i] = arg(f)
		}
		f.base += offset
		copy(f.slots[f.base:], values[:len(args)])
		result := run(f)
		f.base -= offset
		return result
	}, nil
}

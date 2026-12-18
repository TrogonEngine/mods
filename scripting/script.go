// Package scripting compiles and evaluates bounded gameplay event handlers.
package scripting

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"slices"
	"strconv"
)

// API maps event names to the numeric fields exposed by a game. A nil API
// disables gameplay mods. A handler has no access to the host's Go objects.
type API map[string]map[string]Field

// Field defines an input or an output clamped on each assignment.
type Field struct {
	ReadOnly bool
	Min, Max float64
}

// Values carries an event's inputs and outputs. A game owns its state and
// decides which outputs persist across events.
type Values map[string]float64

// Program holds the immutable handlers for one mod.
type Program struct{ handlers map[string]handler }
type handler struct {
	names  []string
	fields []Field
	run    statement
}

type frame struct {
	slots   [32]float64
	invalid bool
}
type statement func(*frame)
type expression func(*frame) float64

// Handles reports whether the program subscribes to event.
func (p *Program) Handles(event string) bool {
	if p == nil {
		return false
	}
	_, ok := p.handlers[event]
	return ok
}

// Emit commits writes only after the entire handler succeeds.
func (p *Program) Emit(event string, v Values) error {
	if p == nil {
		return nil
	}
	h, ok := p.handlers[event]
	if !ok {
		return nil
	}
	var f frame
	for i, name := range h.names {
		x, ok := v[name]
		if !ok || !finite(x) {
			return fmt.Errorf("%s: missing or invalid input %q", event, name)
		}
		f.slots[i] = x
	}
	h.run(&f)
	if f.invalid {
		return fmt.Errorf("%s: invalid arithmetic", event)
	}
	for i, name := range h.names {
		if !h.fields[i].ReadOnly {
			v[name] = f.slots[i]
		}
	}
	return nil
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// MaxBytes bounds script source before parsing.
const MaxBytes = 16 << 10

// Compile accepts only the event names and fields declared in api.
// Only syntax is parsed. Calls, loops and imports are rejected.
func Compile(source []byte, api API) (*Program, error) {
	if len(source) > MaxBytes {
		return nil, errors.New("script exceeds 16 KiB")
	}
	if len(api) == 0 {
		return nil, errors.New("game does not expose gameplay hooks")
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "game.tmod", append([]byte("package mod; "), source...), parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	nodes, depth := 0, 0
	tooLarge := false
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			depth--
			return true
		}
		nodes++
		depth++
		if nodes > 512 || depth > 32 {
			tooLarge = true
			return false
		}
		return true
	})
	if tooLarge {
		return nil, errors.New("script exceeds 512 nodes or 32 levels")
	}
	out := map[string]handler{}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Type.TypeParams != nil || fn.Type.Params.NumFields() != 0 || fn.Type.Results != nil || fn.Body == nil {
			return nil, errors.New("only func event() { ... } handlers are supported")
		}
		event := fn.Name.Name
		fields, ok := api[event]
		if !ok {
			return nil, fmt.Errorf("unknown event %q", event)
		}
		if _, exists := out[event]; exists {
			return nil, fmt.Errorf("duplicate event %q", event)
		}
		var h handler
		if len(fields) > len(frame{}.slots) {
			return nil, fmt.Errorf("too many fields for %s", event)
		}
		for name := range fields {
			h.names = append(h.names, name)
		}
		slices.Sort(h.names)
		for _, name := range h.names {
			field := fields[name]
			if !field.ReadOnly && (!finite(field.Min) || !finite(field.Max) || field.Min > field.Max) {
				return nil, fmt.Errorf("invalid bounds for %s", name)
			}
			h.fields = append(h.fields, field)
		}
		h.run, err = h.stmt(fn.Body)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", event, err)
		}
		out[event] = h
	}
	if len(out) == 0 {
		return nil, errors.New("no handlers")
	}
	return &Program{handlers: out}, nil
}

func (h *handler) stmt(s ast.Stmt) (statement, error) {
	switch s := s.(type) {
	case *ast.BlockStmt:
		var steps []statement
		for _, child := range s.List {
			step, err := h.stmt(child)
			if err != nil {
				return nil, err
			}
			steps = append(steps, step)
		}
		return func(f *frame) {
			for _, step := range steps {
				step(f)
			}
		}, nil
	case *ast.IfStmt:
		if s.Init != nil {
			break
		}
		test, err := h.expr(s.Cond)
		if err != nil {
			return nil, err
		}
		yes, err := h.stmt(s.Body)
		if err != nil {
			return nil, err
		}
		var no statement
		if s.Else != nil {
			no, err = h.stmt(s.Else)
			if err != nil {
				return nil, err
			}
		}
		return func(f *frame) {
			if test(f) != 0 {
				yes(f)
			} else if no != nil {
				no(f)
			}
		}, nil
	case *ast.AssignStmt:
		if s.Tok != token.ASSIGN || len(s.Lhs) != 1 || len(s.Rhs) != 1 {
			break
		}
		name, ok := s.Lhs[0].(*ast.Ident)
		if !ok {
			break
		}
		i := slices.Index(h.names, name.Name)
		if i < 0 || h.fields[i].ReadOnly {
			return nil, fmt.Errorf("cannot write %q", name.Name)
		}
		field := h.fields[i]
		rhs, err := h.expr(s.Rhs[0])
		if err != nil {
			return nil, err
		}
		return func(f *frame) { f.slots[i] = max(field.Min, min(field.Max, rhs(f))) }, nil
	}
	return nil, errors.New("expected an assignment or if statement")
}

func truth(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func (h *handler) expr(e ast.Expr) (expression, error) {
	switch e := e.(type) {
	case *ast.ParenExpr:
		return h.expr(e.X)
	case *ast.BasicLit:
		if e.Kind != token.INT && e.Kind != token.FLOAT {
			break
		}
		x, err := strconv.ParseFloat(e.Value, 64)
		if err != nil || !finite(x) {
			return nil, errors.New("invalid number")
		}
		return func(*frame) float64 { return x }, nil
	case *ast.Ident:
		i := slices.Index(h.names, e.Name)
		if i < 0 {
			return nil, fmt.Errorf("unknown field %q", e.Name)
		}
		return func(f *frame) float64 { return f.slots[i] }, nil
	case *ast.UnaryExpr:
		x, err := h.expr(e.X)
		if err != nil {
			return nil, err
		}
		switch e.Op {
		case token.SUB:
			return func(f *frame) float64 { return -x(f) }, nil
		case token.NOT:
			return func(f *frame) float64 { return truth(x(f) == 0) }, nil
		}
	case *ast.BinaryExpr:
		x, err := h.expr(e.X)
		if err != nil {
			return nil, err
		}
		y, err := h.expr(e.Y)
		if err != nil {
			return nil, err
		}
		op := e.Op
		if op == token.LAND {
			return func(f *frame) float64 { return truth(x(f) != 0 && y(f) != 0) }, nil
		}
		if op == token.LOR {
			return func(f *frame) float64 { return truth(x(f) != 0 || y(f) != 0) }, nil
		}
		binary := operators[op]
		if binary == nil {
			break
		}
		return func(f *frame) float64 {
			z := binary(x(f), y(f))
			if !finite(z) {
				f.invalid = true
				return 0
			}
			return z
		}, nil
	}
	return nil, errors.New("expected a number, field, arithmetic or comparison")
}

var operators = map[token.Token]func(float64, float64) float64{
	token.ADD: func(a, b float64) float64 { return a + b },
	token.SUB: func(a, b float64) float64 { return a - b },
	token.MUL: func(a, b float64) float64 { return a * b },
	token.QUO: func(a, b float64) float64 { return a / b },
	token.EQL: func(a, b float64) float64 { return truth(a == b) },
	token.NEQ: func(a, b float64) float64 { return truth(a != b) },
	token.LSS: func(a, b float64) float64 { return truth(a < b) },
	token.GTR: func(a, b float64) float64 { return truth(a > b) },
	token.LEQ: func(a, b float64) float64 { return truth(a <= b) },
	token.GEQ: func(a, b float64) float64 { return truth(a >= b) },
}

// Package scripting compiles and evaluates bounded gameplay event handlers.
package scripting

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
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

// Actions is the complete allowlist of host commands. A command takes a
// literal record ID of the specified kind and one bounded numeric argument.
type Actions map[string]Action
type Action struct {
	Target   string
	Min, Max float64
	Whole    bool
}

// Request is data for the game to interpret after the handler commits.
// No mod code or callback runs inside the game's command processor.
type Request struct {
	Mod, Name, Target string
	Value             float64
}

// Program holds the immutable handlers for one mod.
type Program struct {
	handlers   map[string]handler
	initial    Values
	hasActions bool
}

// Initial returns independent, private storage for one playthrough.
func (p *Program) Initial() Values {
	if p == nil {
		return nil
	}
	return maps.Clone(p.initial)
}

type handler struct {
	names  []string
	fields []Field
	run    statement
	inputs int
}

// compiler resolves names and validates calls for one handler or pure helper.
// Only event fields and private variables have entries in fields. Other
// names denote the current function's parameters and block-scoped locals.
type compiler struct {
	names   []string
	fields  []Field
	actions Actions
	matches func(string, string) bool
	helpers map[string]*helper
	limits
}

type frame struct {
	slots    [64]float64
	base     int
	subject  string
	requests []Request
	invalid  bool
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

// Emit runs a stateless handler. Use Run for a stateful game.
func (p *Program) Emit(event string, v Values) error {
	if p != nil && (len(p.initial) != 0 || p.hasActions) {
		return errors.New("stateful or action-enabled scripts require Run")
	}
	_, err := p.Run(event, v, nil)
	return err
}

// Run commits event outputs, private state and requests together. State must
// be a dedicated map returned by Initial, reused across events in this save.
func (p *Program) Run(event string, v, state Values) ([]Request, error) {
	return p.RunAt(event, "", v, state)
}

// Events lists subscriptions once at session creation.
func (p *Program) Events() []string {
	if p == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(p.handlers))
}

// RunAt supplies the stable record ID that caused the event, or an empty ID.
func (p *Program) RunAt(event, subject string, v, state Values) ([]Request, error) {
	if p == nil {
		return nil, nil
	}
	h, ok := p.handlers[event]
	if !ok {
		return nil, nil
	}
	f := frame{subject: subject}
	for i, name := range h.names {
		src := v
		if i >= h.inputs {
			src = state
		}
		x, ok := src[name]
		if !ok || !finite(x) {
			return nil, fmt.Errorf("%s: missing or invalid input %q", event, name)
		}
		f.slots[i] = x
	}
	h.run(&f)
	if f.invalid {
		return nil, fmt.Errorf("%s: invalid arithmetic or action argument", event)
	}
	for i, name := range h.names {
		if h.fields[i].ReadOnly {
			continue
		}
		if i < h.inputs {
			v[name] = f.slots[i]
		} else {
			state[name] = f.slots[i]
		}
	}
	return f.requests, nil
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// MaxBytes bounds script source before parsing.
const MaxBytes = 16 << 10

// Compile accepts pure numeric helpers and handlers for events declared in
// api. Host calls, unbounded control flow and imports are rejected.
func Compile(source []byte, api API) (*Program, error) {
	return CompileActions(source, api, nil, nil)
}

// CompileActions resolves game-defined command targets at mount time.
func CompileActions(source []byte, api API, actions Actions, matches func(string, string) bool) (*Program, error) {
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
	initial := Values{}
	for _, d := range file.Decls {
		decl, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		if decl.Tok != token.VAR || len(decl.Specs) != 1 {
			return nil, errors.New("expected var name = number")
		}
		spec := decl.Specs[0].(*ast.ValueSpec)
		if len(spec.Names) != 1 || len(spec.Values) != 1 || spec.Type != nil || len(initial) >= 16 {
			return nil, errors.New("expected up to 16 numeric variables")
		}
		name := spec.Names[0].Name
		if _, exists := initial[name]; exists || name == "_" || len(name) > 64 {
			return nil, fmt.Errorf("invalid or duplicate variable %q", name)
		}
		for _, event := range api {
			if _, exists := event[name]; exists {
				return nil, fmt.Errorf("variable shadows game field %q", name)
			}
		}
		sign := 1.0
		val := spec.Values[0]
		if unary, ok := val.(*ast.UnaryExpr); ok && unary.Op == token.SUB {
			sign = -1
			val = unary.X
		}
		literal, ok := val.(*ast.BasicLit)
		if !ok || (literal.Kind != token.FLOAT && literal.Kind != token.INT) {
			return nil, errors.New("expected numeric initializer")
		}
		n, err := strconv.ParseFloat(literal.Value, 64)
		if err != nil || !finite(n) {
			return nil, errors.New("invalid variable initializer")
		}
		initial[name] = sign * n
	}
	helpers, err := compileHelpers(file, api, actions, initial)
	if err != nil {
		return nil, err
	}
	out := map[string]handler{}
	for _, d := range file.Decls {
		if _, ok := d.(*ast.GenDecl); ok {
			continue
		}
		fn, ok := d.(*ast.FuncDecl)
		if ok && fn.Type.Results != nil {
			continue // validated by compileHelpers
		}
		if !ok || fn.Recv != nil || fn.Type.TypeParams != nil || fn.Type.Params.NumFields() != 0 || fn.Body == nil {
			return nil, errors.New("expected func event() { ... }")
		}
		event := fn.Name.Name
		fields, ok := api[event]
		if !ok {
			return nil, fmt.Errorf("unknown event %q", event)
		}
		if _, exists := out[event]; exists {
			return nil, fmt.Errorf("duplicate event %q", event)
		}
		h := handler{inputs: len(fields)}
		if len(fields)+len(initial) > len(frame{}.slots) {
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
		for _, name := range slices.Sorted(maps.Keys(initial)) {
			h.names = append(h.names, name)
			h.fields = append(h.fields, Field{Min: -math.MaxFloat64, Max: math.MaxFloat64})
		}
		c := compiler{
			names: h.names, fields: h.fields, actions: actions, matches: matches,
			helpers: helpers, limits: bodyLimits(fn.Body, len(h.names)),
		}
		h.run, err = c.stmt(fn.Body)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", event, err)
		}
		out[event] = h
	}
	if len(out) == 0 {
		return nil, errors.New("no handlers")
	}
	return &Program{handlers: out, initial: initial, hasActions: len(actions) > 0}, nil
}

func (h *compiler) sequence(list []ast.Stmt) (statement, error) {
	var steps []statement
	for _, child := range list {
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
}

func (h *compiler) stmt(s ast.Stmt) (statement, error) {
	switch s := s.(type) {
	case *ast.BlockStmt:
		n := len(h.names)
		run, err := h.sequence(s.List)
		h.names = h.names[:n]
		return run, err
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
	case *ast.ExprStmt:
		call, ok := s.X.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 || call.Ellipsis.IsValid() {
			break
		}
		fn, ok := call.Fun.(*ast.Ident)
		if !ok {
			break
		}
		name := fn.Name
		spec, ok := h.actions[name]
		if !ok || h.matches == nil || !finite(spec.Min) || !finite(spec.Max) || spec.Min > spec.Max {
			return nil, fmt.Errorf("invalid or unknown action %q", name)
		}
		literal, ok := call.Args[0].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return nil, errors.New("expected a literal action target")
		}
		target, err := strconv.Unquote(literal.Value)
		if err != nil || !h.matches(target, spec.Target) {
			return nil, fmt.Errorf("%s: invalid %s target %q", name, spec.Target, target)
		}
		rhs, err := h.expr(call.Args[1])
		if err != nil {
			return nil, err
		}
		return func(f *frame) {
			value := rhs(f)
			if value < spec.Min || value > spec.Max || (spec.Whole && math.Trunc(value) != value) || len(f.requests) >= 16 {
				f.invalid = true
				return
			}
			f.requests = append(f.requests, Request{Name: name, Target: target, Value: value})
		}, nil
	case *ast.AssignStmt:
		if (s.Tok != token.ASSIGN && s.Tok != token.DEFINE) || len(s.Lhs) != 1 || len(s.Rhs) != 1 {
			break
		}
		name, ok := s.Lhs[0].(*ast.Ident)
		if !ok {
			break
		}
		i := slices.Index(h.names, name.Name)
		declare := s.Tok == token.DEFINE
		if declare {
			if i >= 0 || name.Name == "_" || len(name.Name) > 64 {
				return nil, fmt.Errorf("invalid local or shadowed name %q", name.Name)
			}
			if len(h.names) == len(frame{}.slots) {
				return nil, errors.New("local exceeds 64 slots")
			}
		} else if i < 0 || (i < len(h.fields) && h.fields[i].ReadOnly) {
			return nil, fmt.Errorf("cannot write %q", name.Name)
		}
		rhs, err := h.expr(s.Rhs[0])
		if err != nil {
			return nil, err
		}
		if declare {
			i = len(h.names)
			h.names = append(h.names, name.Name)
			h.slots = max(h.slots, len(h.names))
		}
		if i >= len(h.fields) {
			return func(f *frame) { f.slots[f.base+i] = rhs(f) }, nil
		}
		field := h.fields[i]
		return func(f *frame) { f.slots[i] = max(field.Min, min(field.Max, rhs(f))) }, nil
	}
	return nil, errors.New("expected an assignment, game action or if statement")
}

func truth(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func (h *compiler) expr(e ast.Expr) (expression, error) {
	switch e := e.(type) {
	case *ast.CallExpr:
		name, ok := e.Fun.(*ast.Ident)
		if !ok || e.Ellipsis.IsValid() {
			break
		}
		if name.Name != "subject" {
			return h.numericCall(name.Name, e.Args)
		}
		if len(e.Args) != 1 || h.matches == nil {
			break
		}
		literal, ok := e.Args[0].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			break
		}
		id, err := strconv.Unquote(literal.Value)
		if err != nil || !h.matches(id, "") {
			return nil, fmt.Errorf("invalid event subject %q", id)
		}
		return func(f *frame) float64 { return truth(f.subject == id) }, nil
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
		return func(f *frame) float64 { return f.slots[f.base+i] }, nil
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

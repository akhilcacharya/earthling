// Package compiler turns source text into core, checking every type on the way.
package compiler

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/akhilcacharya/earthling/core"
	"github.com/akhilcacharya/earthling/named"
	"github.com/akhilcacharya/earthling/std"
)

// constantBudget bounds the work of a top-level value, which is done once, here.
const constantBudget = 100_000_000

// Program is a compiled module. Each definition is in a box, held by Boxes, which
// also has everything the module uses.
type Program struct {
	Name        string
	Definitions map[string]core.Box
	Types       map[string]string
	// Stamps say which of the types a package can stand for a definition has.
	Stamps map[string]string
	// Exposed are the names other modules may use.
	Exposed map[string]bool
	Boxes   map[core.Hash][]byte
}

// Compile compiles a module that imports only the standard library. A mistake in
// the source gives an *Error.
func Compile(src string) (*Program, error) { return compile(src, nil, constantBudget, false) }

// CompileStd compiles one of the modules that come with Earthling, such as the
// kernel. Only these may use the core operations directly.
func CompileStd(name string) (*Program, error) {
	src, ok := std.Modules()[name]
	if !ok {
		return nil, fmt.Errorf("there is no standard module called %s", name)
	}
	return compile(src, nil, constantBudget, true)
}

// CompileWith compiles a module, finding the source of those it imports with read.
func CompileWith(src string, read func(name string) (string, bool)) (*Program, error) {
	return compile(src, read, constantBudget, false)
}

func compile(src string, read func(string) (string, bool), budget int64, isStd bool) (p *Program, err error) {
	module := "Main"
	defer func() {
		if r := recover(); r != nil {
			bad, ok := r.(*Error)
			if !ok {
				panic(r)
			}
			// Names are shown the way the module itself writes them.
			bad.Text = strings.ReplaceAll(bad.Text, "`"+module+".", "`")
			if bad.File == "Main.earth" {
				bad.File = ""
			}
			p, err = nil, bad
		}
	}()
	l := &loader{read: read, exports: map[string]*exports{}, state: map[string]int{}, clear: map[string]bool{}}
	root := l.load("Main", src, isStd)
	if _, taken := std.Modules()[root.name]; taken && !isStd {
		fail(Pos{1, 1}, "The standard library already has a module called `%s`. Pick another name.", root.name)
	}
	module = root.name
	c := newChecker()
	g := newGenerator(c, budget)
	for _, m := range l.order {
		func() {
			file := fileOf(m.name)
			if m == root {
				file = "Main.earth"
			}
			defer inFile(file)
			module = m.name
			c.declareTypes(m.types)
			c.definitions(m.values)
			c.writeCodecs(m, l)
			g.define(m.values)
		}()
	}
	p = &Program{Name: root.name, Exposed: root.exported.values, Boxes: g.ev.New, Types: map[string]string{}, Definitions: map[string]core.Box{}, Stamps: map[string]string{}}
	for _, d := range root.values {
		name := short(d.name)
		p.Definitions[name] = g.done[d.name]
		p.Types[name] = typeNames{}.show(c.names[d.name].typ)
		p.Stamps[name] = c.stamp(c.names[d.name])
	}
	return p, nil
}

// stamp says what a definition can be installed as, or gives its type.
func (c *checker) stamp(s *scheme) string {
	for _, k := range []struct{ alias, stamp string }{{"App.App", "app 1"}, {"Kernel.Kernel", "kernel 1"}} {
		d := c.types[k.alias]
		if d == nil {
			continue
		}
		t := &typeName{name: k.alias}
		for range d.vars {
			t.args = append(t.args, &typeVar{fmt.Sprint("v", len(t.args))})
		}
		c.level++
		want := c.convert(t, map[string]ty{}, func(string) ty { return c.fresh(0) }, nil)
		ok := unify(c.instantiate(s), want)
		c.level--
		if ok {
			return k.stamp
		}
	}
	return typeNames{}.show(s.typ)
}

// helpers are functions that operators need. Programs cannot name them.
const helpers = `
append a b =
    case a of
        [] -> b
        x :: xs -> x :: append xs b

power base n =
    if n <= 0 then
        if n == 0 then 1 else 0
    else
        let
            half = power base (n // 2)
        in
        if n - n // 2 * 2 == 0 then half * half else half * half * base
`

type generator struct {
	constructors map[string]*constructor
	records      map[any]ty          // from the checker
	done         map[string]core.Box // finished top-level definitions
	scope        map[string]bool     // every other name in view
	counter      int
	budget       int64 // for each top-level value
	ev           *core.Evaluator
	opt          *optimizer
}

// fresh makes a name no source program can contain.
func (g *generator) fresh() string {
	g.counter++
	return fmt.Sprintf("$%d", g.counter)
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func newGenerator(c *checker, budget int64) *generator {
	g := &generator{
		constructors: c.constructors,
		records:      c.records,
		done:         map[string]core.Box{},
		scope:        map[string]bool{},
		budget:       budget,
		ev:           &core.Evaluator{New: map[core.Hash][]byte{}},
	}
	g.opt = &optimizer{fresh: g.fresh, defs: map[core.Hash]*definition{}, fired: map[string]int{}}
	builtin := parse(helpers).values
	g.define(builtin)
	for _, d := range builtin {
		g.done["$"+d.name] = g.done[d.name]
		delete(g.done, d.name)
	}
	g.run(&valueDecl{name: "halt"}, named.Fn{Function: named.Function{Args: []string{"$why"},
		Body: named.Match{Subject: named.Var{Name: "$why"}}}})
	return g
}

// run works out a definition and puts it in a box.
func (g *generator) run(d *valueDecl, e named.Expr) {
	better := g.opt.optimize(e)
	converted, err := named.Convert(better)
	if err != nil { // it may only nest too deeply by now
		better = e
		converted, err = named.Convert(e)
	}
	if err != nil {
		fail(d.pos, "I could not compile `%s`: %v.", d.name, err)
	}
	box, _, err := g.ev.Eval(&core.Op{Code: mustOp("put"), Args: []core.Expr{converted}}, g.budget)
	if err != nil {
		fail(d.pos, "I could not work out the value of `%s`: %v.", d.name, err)
	}
	g.done[d.name] = box.(core.Box)
	v, err := g.ev.Open(box.(core.Box).Hash)
	if err != nil {
		panic(err) // it was made just now
	}
	g.opt.define(box.(core.Box).Hash, better, v)
}

func (g *generator) define(decls []*valueDecl) {
	g.enterAll(decls)
	for _, group := range sortDecls(decls, false) {
		if len(group[0].args) == 0 {
			g.run(group[0], g.expr(group[0].body))
			delete(g.scope, group[0].name)
			continue
		}
		functions := g.functions(group)
		for _, d := range group {
			g.run(d, named.LetRec{Functions: functions, Body: named.Var{Name: d.name}})
			delete(g.scope, d.name)
		}
	}
}

// declared is the names a definition gives.
func declared(d *valueDecl) []string {
	if d.pattern != nil {
		return boundNames(d.pattern)
	}
	return []string{d.name}
}

// enterAll brings the names of a block of definitions into view.
func (g *generator) enterAll(decls []*valueDecl) {
	for _, d := range decls {
		g.enter(declared(d))
	}
}

func (g *generator) enter(names []string) {
	for _, n := range names {
		g.scope[n] = true
	}
}

func (g *generator) leave(names []string) {
	for _, n := range names {
		delete(g.scope, n)
	}
}

// sortDecls puts definitions in an order where each comes after those it uses, with
// functions that use each other in one group (Tarjan's algorithm). With typed, those
// that have a type written down do not hold others in their group.
func sortDecls(decls []*valueDecl, typed bool) [][]*valueDecl {
	owner := map[string]int{}
	for i, d := range decls {
		if typed && d.declared != nil {
			continue
		}
		for _, n := range declared(d) {
			owner[n] = i
		}
	}
	uses := make([][]int, len(decls))
	for i, d := range decls {
		mentions(d.body, func(name string) {
			if j, ok := owner[name]; ok && !slices.Contains(uses[i], j) {
				uses[i] = append(uses[i], j)
			}
		})
	}
	var groups [][]*valueDecl
	order := make([]int, len(decls)) // when each was first visited, from 1
	low := make([]int, len(decls))
	onStack := make([]bool, len(decls))
	var stack []int
	time := 0
	var visit func(int)
	visit = func(i int) {
		time++
		order[i], low[i] = time, time
		stack, onStack[i] = append(stack, i), true
		for _, j := range uses[i] {
			if order[j] == 0 {
				visit(j)
				low[i] = min(low[i], low[j])
			} else if onStack[j] {
				low[i] = min(low[i], order[j])
			}
		}
		if low[i] != order[i] {
			return
		}
		at := slices.Index(stack, i)
		members := slices.Clone(stack[at:])
		stack = stack[:at]
		slices.Sort(members)
		var group []*valueDecl
		for _, j := range members {
			onStack[j] = false
			if len(decls[j].args) == 0 && (len(members) > 1 || slices.Contains(uses[j], j)) {
				fail(decls[j].pos, "`%s` is defined in terms of itself, so it could never be worked out.", declared(decls[j])[0])
			}
			group = append(group, decls[j])
		}
		groups = append(groups, group)
	}
	for i := range decls {
		if order[i] == 0 {
			visit(i)
		}
	}
	return groups
}

// mentions reports every name used in e. Names cannot be hidden, so a name that
// matches a definition in view always means that definition.
func mentions(e expr, f func(string)) {
	switch e := e.(type) {
	case *nameExpr:
		if e.is != nil {
			mentions(e.is, f)
			return
		}
		f(e.name)
	case *listExpr:
		for _, i := range e.items {
			mentions(i, f)
		}
	case *tupleExpr:
		for _, i := range e.items {
			mentions(i, f)
		}
	case *callExpr:
		mentions(e.fn, f)
		for _, a := range e.args {
			mentions(a, f)
		}
	case *opExpr:
		mentions(e.left, f)
		mentions(e.right, f)
	case *lambdaExpr:
		mentions(e.body, f)
	case *ifExpr:
		mentions(e.test, f)
		mentions(e.then, f)
		mentions(e.other, f)
	case *letExpr:
		for _, d := range e.decls {
			mentions(d.body, f)
		}
		mentions(e.body, f)
	case *recordExpr:
		for _, v := range e.fields {
			mentions(v.value, f)
		}
	case *updateExpr:
		f(e.record.name)
		for _, v := range e.fields {
			mentions(v.value, f)
		}
	case *fieldExpr:
		mentions(e.record, f)
	case *caseExpr:
		mentions(e.subject, f)
		for _, b := range e.branches {
			mentions(b.body, f)
		}
	}
}

func (g *generator) functions(decls []*valueDecl) []named.Function {
	var out []named.Function
	for _, d := range decls {
		f := g.function(d.pos, d.args, d.body)
		f.Name = d.name
		out = append(out, f)
	}
	return out
}

func (g *generator) function(at Pos, args []pattern, body expr) named.Function {
	var f named.Function
	var names []string
	simple := true
	for _, a := range args {
		names = append(names, boundNames(a)...)
		if n, ok := a.(*namePattern); ok {
			f.Args = append(f.Args, n.name)
		} else {
			f.Args = append(f.Args, g.fresh())
			simple = false
		}
	}
	g.enter(names)
	if simple {
		f.Body = g.expr(body)
	} else {
		subjects := make([]string, len(args))
		for i := range args {
			// A plain name is its own subject, so binding it again is harmless.
			subjects[i] = f.Args[i]
		}
		f.Body = g.match(at, subjects, [][]pattern{args}, func(int) named.Expr { return g.expr(body) })
	}
	g.leave(names)
	return f
}

func mustOp(name string) core.OpCode {
	code, ok := core.OpNamed(name)
	if !ok {
		panic("compiler: no operation " + name)
	}
	return code
}

func op(name string, args ...named.Expr) named.Expr {
	return named.Op{Code: mustOp(name), Args: args}
}

func choose(test, yes, no named.Expr) named.Expr {
	return named.Match{Subject: test, Cases: []named.Case{{Tag: 1, Body: yes}, {Tag: 0, Body: no}}}
}

func integer(n int64) named.Expr { return named.Lit{Value: core.Int(n)} }

func (g *generator) exprs(es []expr) []named.Expr {
	var out []named.Expr
	for _, e := range es {
		out = append(out, g.expr(e))
	}
	return out
}

func (g *generator) expr(e expr) named.Expr {
	switch e := e.(type) {
	case *nameExpr:
		return g.name(e)
	case *intExpr:
		return named.Lit{Value: core.Number{Int: e.num}}
	case *charExpr:
		return named.Lit{Value: core.Number{Int: e.code}}
	case *textExpr:
		return named.Lit{Value: core.Bytes(e.text)}
	case *listExpr:
		var list named.Expr = named.Tag{Tag: 0}
		items := g.exprs(e.items)
		for i := len(items) - 1; i >= 0; i-- {
			list = named.Tag{Tag: 1, Fields: []named.Expr{items[i], list}}
		}
		return list
	case *tupleExpr:
		return named.Tag{Fields: g.exprs(e.items)}
	case *callExpr:
		if n, ok := e.fn.(*nameExpr); ok {
			if code, args := coreOp(n.name); args > 0 && args == len(e.args) {
				if code == nil {
					return g.expr(e.args[0])
				}
				return named.Op{Code: *code, Args: g.exprs(e.args)}
			}
			if c := g.constructors[n.name]; c != nil && c.fields == nil {
				if len(e.args) == c.arity {
					return named.Tag{Tag: c.tag, Fields: g.exprs(e.args)}
				}
			}
		}
		return named.Call{Func: g.expr(e.fn), Args: g.exprs(e.args)}
	case *opExpr:
		return g.operator(e)
	case *lambdaExpr:
		return named.Fn{Function: g.function(e.pos, e.args, e.body)}
	case *recordExpr:
		return g.fieldValues(e.fields, func(byName map[string]named.Expr) named.Expr { return inOrder(byName) })
	case *updateExpr:
		return g.fieldValues(e.fields, func(byName map[string]named.Expr) named.Expr {
			k := named.Case{}
			for _, name := range g.fieldNames(e.pos, e) {
				old := g.fresh()
				k.Names = append(k.Names, old)
				if byName[name] == nil {
					byName[name] = named.Var{Name: old}
				}
			}
			k.Body = inOrder(byName)
			return named.Match{Subject: g.name(e.record), Cases: []named.Case{k}}
		})
	case *fieldExpr:
		return g.field(e.pos, e, g.expr(e.record), e.name)
	case *accessorExpr:
		x := g.fresh()
		return named.Fn{Function: named.Function{Args: []string{x},
			Body: g.field(e.pos, e, named.Var{Name: x}, e.name)}}
	case *ifExpr:
		return choose(g.expr(e.test), g.expr(e.then), g.expr(e.other))
	case *letExpr:
		return g.let(e)
	case *caseExpr:
		subject := g.fresh()
		var patterns [][]pattern
		for _, b := range e.branches {
			patterns = append(patterns, []pattern{b.pattern})
		}
		value := g.expr(e.subject)
		return named.Let{Name: subject, Value: value, Body: g.match(e.pos, []string{subject}, patterns, func(i int) named.Expr {
			b := e.branches[i]
			names := boundNames(b.pattern)
			g.enter(names)
			body := g.expr(b.body)
			g.leave(names)
			return body
		})}
	}
	panic(fmt.Sprintf("compiler: unknown expression %T", e))
}

// A record is a tag 0 whose fields are in order of their names.
func inOrder(byName map[string]named.Expr) named.Tag {
	t := named.Tag{}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		t.Fields = append(t.Fields, byName[name])
	}
	return t
}

// fieldNames is every field of the record at a node, in order.
func (g *generator) fieldNames(at Pos, node any) []string {
	r, ok := prune(g.records[node]).(*trec)
	if !ok || r.rest != nil {
		fail(at, "I cannot tell which record this is, only that it is `%s`. Add a type to this definition.",
			typeNames{}.show(g.records[node]))
	}
	return slices.Sorted(maps.Keys(r.fields))
}

func (g *generator) field(at Pos, node any, record named.Expr, name string) named.Expr {
	fields := g.fieldNames(at, node)
	names := make([]string, len(fields))
	for i := range names {
		names[i] = g.fresh()
	}
	return named.Match{Subject: record, Cases: []named.Case{{Names: names,
		Body: named.Var{Name: names[slices.Index(fields, name)]}}}}
}

// fieldValues works out field values in the order written, then calls build with
// what stands for each.
func (g *generator) fieldValues(fields []fieldValue, build func(map[string]named.Expr) named.Expr) named.Expr {
	byName := map[string]named.Expr{}
	var names []string
	var values []named.Expr
	for _, f := range fields {
		name := g.fresh()
		names = append(names, name)
		values = append(values, g.expr(f.value))
		byName[f.name] = named.Var{Name: name}
	}
	out := build(byName)
	for i := len(names) - 1; i >= 0; i-- {
		out = named.Let{Name: names[i], Value: values[i], Body: out}
	}
	return out
}

// coreOp finds the operation behind a name such as Core.length. It is nil, taking
// one argument, for Core.cast. Other names take no arguments.
func coreOp(name string) (*core.OpCode, int) {
	name, ok := strings.CutPrefix(name, "Core.")
	if !ok {
		return nil, 0
	}
	if name == "cast" {
		return nil, 1
	}
	code := mustOp(name)
	return &code, code.Args()
}

func (g *generator) name(e *nameExpr) named.Expr {
	if e.is != nil {
		return g.expr(e.is)
	}
	if code, n := coreOp(e.name); n > 0 {
		f := named.Function{}
		var args []named.Expr
		for range n {
			f.Args = append(f.Args, g.fresh())
			args = append(args, named.Var{Name: f.Args[len(f.Args)-1]})
		}
		if code == nil {
			f.Body = args[0]
		} else {
			f.Body = named.Op{Code: *code, Args: args}
		}
		return named.Fn{Function: f}
	}
	if g.scope[e.name] {
		return named.Var{Name: e.name}
	}
	if box, ok := g.done[e.name]; ok {
		return op("get", named.Lit{Value: box})
	}
	if c := g.constructors[e.name]; c != nil {
		tag := named.Tag{Tag: c.tag}
		if c.arity == 0 {
			return tag
		}
		f := named.Function{}
		for range c.arity {
			arg := g.fresh()
			f.Args = append(f.Args, arg)
			tag.Fields = append(tag.Fields, named.Var{Name: arg})
		}
		if c.fields != nil {
			byName := map[string]named.Expr{}
			for i, name := range c.fields {
				byName[name] = tag.Fields[i]
			}
			tag = inOrder(byName)
		}
		f.Body = tag
		return named.Fn{Function: f}
	}
	fail(e.pos, "I cannot find anything called `%s`.", e.name)
	return nil
}

func (g *generator) let(e *letExpr) named.Expr {
	g.enterAll(e.decls)
	groups := sortDecls(e.decls, false)
	// Build from the inside out, but generate in order.
	var wrap []func(named.Expr) named.Expr
	for _, group := range groups {
		d := group[0]
		switch {
		case d.pattern != nil:
			value, subject := g.expr(d.body), g.fresh()
			wrap = append(wrap, func(body named.Expr) named.Expr {
				return named.Let{Name: subject, Value: value, Body: g.match(d.pos, []string{subject},
					[][]pattern{{d.pattern}}, func(int) named.Expr { return body })}
			})
		case len(d.args) == 0:
			value := g.expr(d.body)
			wrap = append(wrap, func(body named.Expr) named.Expr {
				return named.Let{Name: d.name, Value: value, Body: body}
			})
		default:
			functions := g.functions(group)
			wrap = append(wrap, func(body named.Expr) named.Expr {
				return named.LetRec{Functions: functions, Body: body}
			})
		}
	}
	out := g.expr(e.body)
	for i := len(wrap) - 1; i >= 0; i-- {
		out = wrap[i](out)
	}
	for _, d := range e.decls {
		g.leave(declared(d))
	}
	return out
}

func (g *generator) helper(name string) named.Expr {
	return op("get", named.Lit{Value: g.done["$"+name]})
}

func (g *generator) operator(e *opExpr) named.Expr {
	a, b := g.expr(e.left), g.expr(e.right)
	// compared tests the result of cmp against one tag.
	compared := func(tag uint32, yes bool) named.Expr {
		result := func(b bool) named.Expr {
			if b {
				return named.Tag{Tag: 1}
			}
			return named.Tag{Tag: 0}
		}
		return named.Match{Subject: op("cmp", a, b),
			Cases: []named.Case{{Tag: tag, Body: result(yes)}}, Else: result(!yes)}
	}
	switch e.op {
	case "+":
		return op("add", a, b)
	case "-":
		return op("sub", a, b)
	case "*":
		return op("mul", a, b)
	case "//":
		// As in Elm: round towards zero, and dividing by zero gives zero.
		x, y := g.fresh(), g.fresh()
		vx, vy := named.Var{Name: x}, named.Var{Name: y}
		down := op("div", vx, vy)
		up := op("sub", integer(0), op("div", op("sub", integer(0), vx), vy))
		return named.Let{Name: x, Value: a, Body: named.Let{Name: y, Value: b, Body: named.Match{Subject: vy,
			Cases: []named.Case{{Number: &core.Number{Int: core.Int(0).Int}, Body: integer(0)}},
			Else: named.Match{Subject: op("cmp", op("mul", vx, vy), integer(0)),
				Cases: []named.Case{{Tag: 0, Body: up}}, Else: down}}}}
	case "==":
		return op("equal", a, b)
	case "/=":
		return choose(op("equal", a, b), named.Tag{Tag: 0}, named.Tag{Tag: 1})
	case "<":
		return compared(0, true)
	case ">":
		return compared(2, true)
	case "<=":
		return compared(2, false)
	case ">=":
		return compared(0, false)
	case "&&":
		return choose(a, b, named.Tag{Tag: 0})
	case "||":
		return choose(a, named.Tag{Tag: 1}, b)
	case "^":
		return named.Call{Func: g.helper("power"), Args: []named.Expr{a, b}}
	case "++":
		if t, ok := prune(g.records[e]).(*tcon); ok {
			if t.name == "List" {
				return named.Call{Func: g.helper("append"), Args: []named.Expr{a, b}}
			}
			return op("join", a, b)
		}
		// This is for text and lists alike, so tell them apart as the program runs.
		x, y := g.fresh(), g.fresh()
		vx, vy := named.Var{Name: x}, named.Var{Name: y}
		return named.Let{Name: x, Value: a, Body: named.Let{Name: y, Value: b, Body: named.Match{Subject: vx,
			Cases: []named.Case{{Tag: 0, Body: vy}, {Tag: 1, Names: []string{g.fresh(), g.fresh()},
				Body: named.Call{Func: g.helper("append"), Args: []named.Expr{vx, vy}}}},
			Else: op("join", vx, vy)}}}
	case "::":
		return named.Tag{Tag: 1, Fields: []named.Expr{a, b}}
	case "<|":
		return named.Call{Func: a, Args: []named.Expr{b}}
	case "|>":
		// The left side is worked out first, as it is written first.
		x := g.fresh()
		return named.Let{Name: x, Value: a, Body: named.Call{Func: b, Args: []named.Expr{named.Var{Name: x}}}}
	case "<<", ">>":
		f, h, x := g.fresh(), g.fresh(), g.fresh()
		first, second := f, h
		if e.op == "<<" {
			first, second = h, f
		}
		inner := named.Call{Func: named.Var{Name: first}, Args: []named.Expr{named.Var{Name: x}}}
		body := named.Call{Func: named.Var{Name: second}, Args: []named.Expr{inner}}
		return named.Let{Name: f, Value: a, Body: named.Let{Name: h, Value: b,
			Body: named.Fn{Function: named.Function{Args: []string{x}, Body: body}}}}
	}
	panic("compiler: unknown operator " + e.op)
}

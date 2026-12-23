package compiler

import (
	"math/big"
	"slices"

	"github.com/akhilcacharya/earthling/core"
	"github.com/akhilcacharya/earthling/named"
)

// optimizer rewrites a definition so that it takes fewer steps. It knows nothing of
// types, but relies on the program having passed the type checker.
//
// Each rule keeps what a program gives, and how it halts if it does, except that a
// program may now finish within a budget that it used to pass. TestRules checks each one
// by itself on random programs.
type optimizer struct {
	fresh func() string
	defs  map[core.Hash]*definition
	fired map[string]int // how often each rule was used
	only  string         // in tests, the one rule to use

	counting bool // which half of a pass this is
	branch   int  // in count, how many cases and functions this is inside of
	uses     map[string]*use
	known    map[string]named.Expr // what a name in view stands for: a Tag of atoms, a Lit or a Fn
	grown    int                   // how much more may be added by copying
}

// definition is a finished top-level definition, for use in later ones.
type definition struct {
	// atom is its value if that is as small as a name.
	atom named.Expr
	// function is set if copying it in place of a call is worthwhile.
	function *named.Function
}

// use says where a name is used.
type use struct {
	level  int  // how many functions the name was bound inside of
	count  int  // of all uses
	calls  int  // uses that call it
	opened int  // uses that match on it
	inside bool // some use is in a function within that one, which may run many times
	own    int  // uses by the functions of its own group

	// For a record: the matches that take out its fields, and how many certainly run.
	branch  int
	certain int
	fields  int
}

const (
	// smallFunction is the most parts that a function copied to each call may have.
	smallFunction = 14
	// smallArm is the same for a case of a match that would be needed twice.
	smallArm = 4
	// smallText is the longest text to repeat in code.
	smallText = 16
	mostGrown = 2000
	// Rules make way for each other, so they are used until none fits.
	mostPasses = 12
)

func (o *optimizer) optimize(e named.Expr) named.Expr {
	o.grown = mostGrown
	e = o.copy(e, map[string]string{})
	for range mostPasses {
		before := 0
		for _, n := range o.fired {
			before += n
		}
		// The first half goes by how often names are used, which the second half changes.
		for _, o.counting = range []bool{true, false} {
			o.uses, o.known = map[string]*use{}, map[string]named.Expr{}
			o.count(e, 0)
			e = o.rewrite(e)
		}
		after := 0
		for _, n := range o.fired {
			after += n
		}
		if after == before {
			break
		}
	}
	return e
}

// rules says for each rule whether it goes by how often names are used.
var rules = map[string]bool{
	"unused": true, "once": true, "fields": true, "flatten": true, "open": true,
	"alias": false, "constant": false, "known": false, "sign": false,
	"call": false, "some": false, "together": false, "local": false, "inline": false,
	"chosen": false, "nested": false,
}

// may says whether to use a rule, and counts it if so.
func (o *optimizer) may(rule string, fits bool) bool {
	if !fits || o.counting != rules[rule] || o.only != "" && o.only != rule {
		return false
	}
	o.fired[rule]++
	return true
}

// copy gives e with a new name for everything it binds, so that no two are the same.
func (o *optimizer) copy(e named.Expr, names map[string]string) named.Expr {
	bind := func(old []string) []string {
		out := make([]string, len(old))
		for i, n := range old {
			out[i] = o.fresh()
			names[n] = out[i]
		}
		return out
	}
	// The names of e hide the same ones around it, but only within e.
	within := func(old []string, f func()) {
		saved := map[string]string{}
		for _, n := range old {
			if s, ok := names[n]; ok {
				saved[n] = s
			}
		}
		f()
		for _, n := range old {
			if s, ok := saved[n]; ok {
				names[n] = s
			} else {
				delete(names, n)
			}
		}
	}
	function := func(f named.Function) (out named.Function) {
		within(f.Args, func() {
			out.Args = bind(f.Args)
			out.Body = o.copy(f.Body, names)
		})
		return out
	}
	all := func(es []named.Expr) []named.Expr {
		out := make([]named.Expr, len(es))
		for i, e := range es {
			out[i] = o.copy(e, names)
		}
		return out
	}
	switch e := e.(type) {
	case named.Var:
		if n, ok := names[e.Name]; ok {
			return named.Var{Name: n}
		}
		return e
	case named.Let:
		out := named.Let{Value: o.copy(e.Value, names)}
		within([]string{e.Name}, func() {
			out.Name = bind([]string{e.Name})[0]
			out.Body = o.copy(e.Body, names)
		})
		return out
	case named.LetRec:
		out := named.LetRec{}
		old := functionNames(e.Functions)
		within(old, func() {
			fresh := bind(old)
			for i, f := range e.Functions {
				g := function(f)
				g.Name = fresh[i]
				out.Functions = append(out.Functions, g)
			}
			out.Body = o.copy(e.Body, names)
		})
		return out
	case named.Fn:
		var out named.Function
		if e.Function.Name == "" {
			return named.Fn{Function: function(e.Function)}
		}
		within([]string{e.Function.Name}, func() {
			name := bind([]string{e.Function.Name})[0]
			out = function(e.Function)
			out.Name = name
		})
		return named.Fn{Function: out}
	case named.Call:
		return named.Call{Func: o.copy(e.Func, names), Args: all(e.Args)}
	case named.Tag:
		return named.Tag{Tag: e.Tag, Fields: all(e.Fields)}
	case named.Op:
		return named.Op{Code: e.Code, Args: all(e.Args)}
	case named.Match:
		out := named.Match{Subject: o.copy(e.Subject, names)}
		for _, c := range e.Cases {
			within(c.Names, func() {
				k := named.Case{Number: c.Number, Tag: c.Tag, Names: bind(c.Names)}
				k.Body = o.copy(c.Body, names)
				out.Cases = append(out.Cases, k)
			})
		}
		if e.Else != nil {
			out.Else = o.copy(e.Else, names)
		}
		return out
	}
	return e
}

func functionNames(fs []named.Function) []string {
	var names []string
	for _, f := range fs {
		names = append(names, f.Name)
	}
	return names
}

// eachPart calls f on each expression directly inside e.
func eachPart(e named.Expr, f func(named.Expr)) {
	switch e := e.(type) {
	case named.Let:
		f(e.Value)
		f(e.Body)
	case named.LetRec:
		for _, g := range e.Functions {
			f(g.Body)
		}
		f(e.Body)
	case named.Fn:
		f(e.Function.Body)
	case named.Call:
		f(e.Func)
		for _, a := range e.Args {
			f(a)
		}
	case named.Tag:
		for _, a := range e.Fields {
			f(a)
		}
	case named.Op:
		for _, a := range e.Args {
			f(a)
		}
	case named.Match:
		f(e.Subject)
		for _, c := range e.Cases {
			f(c.Body)
		}
		if e.Else != nil {
			f(e.Else)
		}
	}
}

// larger says whether e has more than n parts. It looks no further than it has to.
func larger(e named.Expr, n int) bool { return sizeUpTo(e, n) > n }

func sizeUpTo(e named.Expr, most int) int {
	n := 1
	eachPart(e, func(p named.Expr) {
		if n <= most {
			n += sizeUpTo(p, most-n)
		}
	})
	return n
}

// count notes how every name in e is used. level is how many functions e is inside of.
func (o *optimizer) count(e named.Expr, level int) {
	bind := func(names ...string) {
		for _, n := range names {
			o.uses[n] = &use{level: level, branch: o.branch}
		}
	}
	see := func(e named.Expr) *use {
		if v, ok := e.(named.Var); ok && o.uses[v.Name] != nil {
			return o.uses[v.Name]
		}
		return &use{}
	}
	function := func(f named.Function) {
		o.branch++
		for _, n := range f.Args {
			o.uses[n] = &use{level: level + 1, branch: o.branch}
		}
		o.count(f.Body, level+1)
		o.branch--
	}
	switch e := e.(type) {
	case named.Var:
		if u := o.uses[e.Name]; u != nil {
			u.count++
			u.inside = u.inside || level > u.level
		}
		return
	case named.Let:
		bind(e.Name)
	case named.LetRec:
		names := functionNames(e.Functions)
		bind(names...)
		for _, f := range e.Functions {
			function(f)
		}
		for _, n := range names {
			o.uses[n].own = o.uses[n].count
			o.uses[n].inside = false
		}
		o.count(e.Body, level)
		return
	case named.Fn:
		if e.Function.Name != "" {
			bind(e.Function.Name)
		}
		function(e.Function)
		return
	case named.Call:
		see(e.Func).calls++
	case named.Match:
		u := see(e.Subject)
		u.opened++
		if isRecordMatch(e) && o.branch == u.branch {
			u.certain++
			u.fields = len(e.Cases[0].Names)
		}
		o.count(e.Subject, level)
		for _, c := range e.Cases {
			o.branch++
			bind(c.Names...)
			o.count(c.Body, level)
			o.branch--
		}
		if e.Else != nil {
			o.branch++
			o.count(e.Else, level)
			o.branch--
		}
		return
	}
	eachPart(e, func(p named.Expr) { o.count(p, level) })
}

// isRecordMatch says whether e takes out the fields of a record or tuple.
func isRecordMatch(e named.Match) bool {
	return len(e.Cases) == 1 && e.Else == nil && e.Cases[0].Number == nil && len(e.Cases[0].Names) > 0
}

// open takes out the fields of each name that is a record once, at the start of body, if
// body would do so more often.
func (o *optimizer) open(names []string, body named.Expr) named.Expr {
	for _, n := range names {
		if u := o.uses[n]; o.may("open", u != nil && u.certain > 1) {
			k := named.Case{Body: body}
			for range u.fields {
				k.Names = append(k.Names, o.fresh())
			}
			body = named.Match{Subject: named.Var{Name: n}, Cases: []named.Case{k}}
		}
	}
	return body
}

// rewrite uses the rules on every part of e, the innermost first.
func (o *optimizer) rewrite(e named.Expr) named.Expr {
	all := func(es []named.Expr) []named.Expr {
		out := make([]named.Expr, len(es))
		for i, e := range es {
			out[i] = o.rewrite(e)
		}
		return out
	}
	switch e := e.(type) {
	case named.Var:
		return o.variable(e)
	case named.Let:
		e.Value = o.rewrite(e.Value)
		o.known[e.Name] = e.Value
		e.Body = o.open([]string{e.Name}, o.rewrite(e.Body))
		return o.let(e)
	case named.LetRec:
		fs := slices.Clone(e.Functions)
		for i := range fs {
			fs[i].Body = o.open(fs[i].Args, o.rewrite(fs[i].Body))
			if o.uses[fs[i].Name].own == 0 {
				o.known[fs[i].Name] = named.Fn{Function: named.Function{Args: fs[i].Args, Body: fs[i].Body}}
			}
		}
		e = named.LetRec{Functions: fs, Body: o.rewrite(e.Body)}
		unused := !slices.ContainsFunc(fs, func(f named.Function) bool { return o.uses[f.Name].count > o.uses[f.Name].own })
		if o.may("unused", unused) {
			return e.Body
		}
		return e
	case named.Fn:
		e.Function.Body = o.open(e.Function.Args, o.rewrite(e.Function.Body))
		return e
	case named.Call:
		return o.call(named.Call{Func: o.callee(e.Func, len(e.Args)), Args: all(e.Args)})
	case named.Tag:
		e.Fields = all(e.Fields)
		return e
	case named.Op:
		e.Args = all(e.Args)
		return o.op(e)
	case named.Match:
		return o.match(e)
	}
	return e
}

// isAtom says whether e is as cheap as a name, wherever it stands.
func isAtom(e named.Expr) bool {
	switch e := e.(type) {
	case named.Var:
		return true
	case named.Tag:
		return len(e.Fields) == 0
	case named.Lit:
		switch v := e.Value.(type) {
		case core.Number:
			return v.Int.BitLen() <= 64
		case core.Bytes:
			return len(v) <= smallText
		}
	}
	return false
}

func getsBox(e named.Expr) (core.Hash, bool) {
	if o, ok := e.(named.Op); ok && o.Code == opGet {
		if l, ok := o.Args[0].(named.Lit); ok {
			if b, ok := l.Value.(core.Box); ok {
				return b.Hash, true
			}
		}
	}
	return core.Hash{}, false
}

var (
	opGet = mustOp("get")
	opCmp = mustOp("cmp")
	opMul = mustOp("mul")
	// safeOps never halt when they are given what their types say.
	safeOps = opSet("add", "sub", "mul", "and", "or", "xor", "length", "join", "tonumber", "sha256")
	// divisions halt only for a second number of 0.
	divisions = opSet("div", "rem")
	// textOps give text or bytes.
	textOps = opSet("join", "slice", "tobytes", "sha256")
	// knownOps are worked out now if everything they are given is written down.
	knownOps = opSet("add", "sub", "mul", "div", "rem", "cmp", "and", "or", "xor", "shift", "length", "slice", "join", "read", "tonumber", "tobytes", "equal")
)

func opSet(names ...string) map[core.OpCode]bool {
	set := map[core.OpCode]bool{}
	for _, n := range names {
		set[mustOp(n)] = true
	}
	return set
}

// isSafe says whether e always gives a value, and soon. Then nobody can tell whether,
// or when, it is worked out.
func isSafe(e named.Expr) bool {
	switch e := e.(type) {
	case named.Var, named.Lit, named.Fn:
		return true
	case named.Call:
		return false
	case named.LetRec:
		return isSafe(e.Body)
	case named.Match:
		if len(e.Cases) == 0 {
			return false // this is how halt is written
		}
	case named.Op:
		if _, ok := getsBox(e); ok {
			return true
		}
		if divisions[e.Code] {
			l, ok := e.Args[1].(named.Lit)
			if !ok {
				return false
			}
			if n, ok := l.Value.(core.Number); !ok || n.Int.Sign() == 0 {
				return false
			}
		} else if !safeOps[e.Code] {
			// Functions and boxes cannot be compared, but what is written down can.
			_, first := e.Args[0].(named.Lit)
			if !first && (len(e.Args) < 2 || !isLit(e.Args[1])) || e.Code != opCmp && e.Code != mustOp("equal") {
				return false
			}
		}
	}
	safe := true
	eachPart(e, func(p named.Expr) { safe = safe && isSafe(p) })
	return safe
}

func isLit(e named.Expr) bool { _, ok := e.(named.Lit); return ok }

// NAMES

func (o *optimizer) variable(e named.Var) named.Expr {
	v, ok := o.known[e.Name]
	if !ok {
		return e
	}
	if isAtom(v) && o.may("alias", true) {
		return v
	}
	return e
}

func (o *optimizer) let(e named.Let) named.Expr {
	u := o.uses[e.Name]
	if o.may("unused", u.count == 0 && isSafe(e.Value)) {
		return e.Body
	}
	// let x = (let y = a in b) in c
	if v, ok := e.Value.(named.Let); ok && o.may("flatten", true) {
		return named.Let{Name: v.Name, Value: v.Value, Body: named.Let{Name: e.Name, Value: v.Body, Body: e.Body}}
	}
	if v, ok := e.Value.(named.LetRec); ok && o.may("flatten", true) {
		return named.LetRec{Functions: v.Functions, Body: named.Let{Name: e.Name, Value: v.Body, Body: e.Body}}
	}
	// A tuple that is only taken apart need not be made. Its fields need names for that.
	if t, ok := e.Value.(named.Tag); ok && u.opened == u.count && !allAtoms(t.Fields) && o.may("fields", true) {
		fields := make([]named.Expr, len(t.Fields))
		out := func(body named.Expr) named.Expr { return body }
		for i, f := range t.Fields {
			if isAtom(f) {
				fields[i] = f
				continue
			}
			name, outer := o.fresh(), out
			fields[i] = named.Var{Name: name}
			out = func(body named.Expr) named.Expr { return outer(named.Let{Name: name, Value: f, Body: body}) }
		}
		return out(named.Let{Name: e.Name, Value: named.Tag{Tag: t.Tag, Fields: fields}, Body: e.Body})
	}
	if u.count == 1 && !u.inside && !isAtom(e.Value) {
		if o.may("once", isSafe(e.Value) || firstUse(e.Body, e.Name) == found) {
			return replace(e.Body, e.Name, e.Value)
		}
	}
	return e
}

func allAtoms(es []named.Expr) bool {
	return !slices.ContainsFunc(es, func(e named.Expr) bool { return !isAtom(e) })
}

type search int

const (
	notYet search = iota
	found
	blocked
)

// firstUse says whether name is used for certain in e, with nothing before it that could
// halt.
func firstUse(e named.Expr, name string) search {
	inTurn := func(es ...named.Expr) search {
		for _, e := range es {
			if s := firstUse(e, name); s != notYet {
				return s
			}
		}
		return notYet
	}
	switch e := e.(type) {
	case named.Var:
		if e.Name == name {
			return found
		}
	case named.Let:
		return inTurn(e.Value, e.Body)
	case named.LetRec:
		return inTurn(e.Body)
	case named.Tag:
		return inTurn(e.Fields...)
	case named.Call:
		if s := inTurn(append([]named.Expr{e.Func}, e.Args...)...); s != notYet {
			return s
		}
		return blocked
	case named.Op:
		if s := inTurn(e.Args...); s != notYet {
			return s
		}
		if !isSafe(e) {
			return blocked
		}
	case named.Match:
		if s := inTurn(e.Subject); s != notYet {
			return s
		}
		return blocked
	}
	return notYet
}

// replace puts v where name is used.
func replace(e named.Expr, name string, v named.Expr) named.Expr {
	all := func(es []named.Expr) []named.Expr {
		out := make([]named.Expr, len(es))
		for i, e := range es {
			out[i] = replace(e, name, v)
		}
		return out
	}
	switch e := e.(type) {
	case named.Var:
		if e.Name == name {
			return v
		}
	case named.Let:
		e.Value, e.Body = replace(e.Value, name, v), replace(e.Body, name, v)
		return e
	case named.LetRec:
		e.Functions = slices.Clone(e.Functions)
		for i := range e.Functions {
			e.Functions[i].Body = replace(e.Functions[i].Body, name, v)
		}
		e.Body = replace(e.Body, name, v)
		return e
	case named.Fn:
		e.Function.Body = replace(e.Function.Body, name, v)
		return e
	case named.Call:
		return named.Call{Func: replace(e.Func, name, v), Args: all(e.Args)}
	case named.Tag:
		e.Fields = all(e.Fields)
		return e
	case named.Op:
		e.Args = all(e.Args)
		return e
	case named.Match:
		e.Subject = replace(e.Subject, name, v)
		e.Cases = slices.Clone(e.Cases)
		for i := range e.Cases {
			e.Cases[i].Body = replace(e.Cases[i].Body, name, v)
		}
		if e.Else != nil {
			e.Else = replace(e.Else, name, v)
		}
		return e
	}
	return e
}

// CALLS

// callee rewrites what is called with n arguments. A small function is copied there.
func (o *optimizer) callee(e named.Expr, n int) named.Expr {
	if v, ok := e.(named.Var); ok {
		f, isFn := o.known[v.Name].(named.Fn)
		if isFn && f.Function.Name == "" && len(f.Function.Args) <= n {
			u := o.uses[v.Name]
			if o.may("local", u.count == 1 || o.afford(f.Function.Body)) {
				return o.copy(f, map[string]string{})
			}
		}
	}
	e = o.rewrite(e)
	if h, ok := getsBox(e); ok {
		if d := o.defs[h]; d != nil && d.function != nil && len(d.function.Args) <= n && o.may("inline", o.afford(d.function.Body)) {
			return o.copy(named.Fn{Function: *d.function}, map[string]string{})
		}
	}
	return e
}

// afford says whether a function is small enough to copy, and keeps count.
func (o *optimizer) afford(body named.Expr) bool {
	size := sizeUpTo(body, smallFunction)
	if size > smallFunction || size > o.grown {
		return false
	}
	o.grown -= size
	return true
}

func (o *optimizer) call(e named.Call) named.Expr {
	// (f a) b, where f takes more than a.
	if first, ok := e.Func.(named.Call); ok {
		if f, ok := first.Func.(named.Fn); ok && len(f.Function.Args) > len(first.Args) && o.may("together", true) {
			return o.call(named.Call{Func: first.Func, Args: append(slices.Clone(first.Args), e.Args...)})
		}
	}
	f, ok := e.Func.(named.Fn)
	if !ok || f.Function.Name != "" {
		return e
	}
	takes := len(f.Function.Args)
	switch {
	case len(e.Args) == takes:
		if o.may("call", true) {
			return lets(f.Function.Args, e.Args, f.Function.Body)
		}
	case len(e.Args) < takes:
		// Fewer steps now, and the function that is left may be small enough to copy.
		if allAtoms(e.Args) && o.may("some", true) {
			return named.Fn{Function: named.Function{Args: f.Function.Args[len(e.Args):],
				Body: lets(f.Function.Args[:len(e.Args)], e.Args, f.Function.Body)}}
		}
	default:
		// The rest are worked out before the function runs.
		if allAtoms(e.Args[takes:]) && o.may("call", true) {
			return named.Call{Func: lets(f.Function.Args, e.Args[:takes], f.Function.Body), Args: e.Args[takes:]}
		}
	}
	return e
}

// lets names values in order. The values cannot use the names, which are new.
func lets(names []string, values []named.Expr, body named.Expr) named.Expr {
	for i := len(names) - 1; i >= 0; i-- {
		body = named.Let{Name: names[i], Value: values[i], Body: body}
	}
	return body
}

// MATCHES

func (o *optimizer) match(e named.Match) named.Expr {
	e.Subject = o.rewrite(e.Subject)
	subject, isVar := e.Subject.(named.Var)
	outer, had := o.known[subject.Name]
	cases := make([]named.Case, len(e.Cases))
	for i, c := range e.Cases {
		// Within a case, it is known what was matched.
		if isVar && !had {
			if c.Number != nil {
				o.known[subject.Name] = named.Lit{Value: *c.Number}
			} else {
				t := named.Tag{Tag: c.Tag}
				for _, n := range c.Names {
					t.Fields = append(t.Fields, named.Var{Name: n})
				}
				o.known[subject.Name] = opened{t}
			}
		}
		c.Body = o.open(c.Names, o.rewrite(c.Body))
		cases[i] = c
		if isVar && !had {
			delete(o.known, subject.Name)
		}
	}
	e.Cases = cases
	if e.Else != nil {
		e.Else = o.rewrite(e.Else)
	}
	if out, ok := choice(e, e.Subject); ok && o.may("chosen", true) {
		return out
	}
	if had {
		if t, ok := outer.(opened); ok {
			outer = t.Tag
		}
		if op, ok := outer.(named.Op); ok && textOps[op.Code] {
			outer = named.Lit{Value: core.Bytes("")} // the name has its value, so any text will do
		}
		if t, ok := outer.(named.Tag); !ok || allAtoms(t.Fields) {
			if out, ok := choice(e, outer); ok && o.may("chosen", true) {
				return out
			}
		}
	}
	switch s := e.Subject.(type) {
	case named.Let:
		if o.may("flatten", true) {
			e.Subject = s.Body
			return named.Let{Name: s.Name, Value: s.Value, Body: e}
		}
	case named.LetRec:
		if o.may("flatten", true) {
			e.Subject = s.Body
			return named.LetRec{Functions: s.Functions, Body: e}
		}
	case named.Match:
		if out, ok := o.nested(s, e); ok {
			return out
		}
	}
	return e
}

// opened is what a name is known to be because of the match around it. The name itself
// is still the cheapest way to say it.
type opened struct{ named.Tag }

// choice gives what e does if its subject is v, when that can be seen from v.
func choice(e named.Match, v named.Expr) (named.Expr, bool) {
	switch v := v.(type) {
	case named.Tag:
		for _, c := range e.Cases {
			if c.Number == nil && c.Tag == v.Tag && len(c.Names) == len(v.Fields) {
				return lets(c.Names, v.Fields, c.Body), true
			}
		}
		// What does not run could still halt.
		if e.Else != nil && allAtoms(v.Fields) {
			return e.Else, true
		}
	case named.Op:
		// ++ asks whether what it has is text.
		if textOps[v.Code] && e.Else != nil && isSafe(v) {
			return e.Else, true
		}
	case named.Lit:
		n, ok := v.Value.(core.Number)
		if !ok {
			return e.Else, e.Else != nil
		}
		for _, c := range e.Cases {
			if c.Number != nil && c.Number.Int.Cmp(n.Int) == 0 {
				return c.Body, true
			}
		}
		if e.Else != nil {
			return e.Else, true
		}
	}
	return nil, false
}

// nested turns a match on what another match gives into one match, as for if a < b. The
// outer cases move into the inner ones.
func (o *optimizer) nested(inner, outer named.Match) (named.Expr, bool) {
	bodies := make([]named.Expr, 0, len(inner.Cases)+1)
	for _, c := range inner.Cases {
		bodies = append(bodies, c.Body)
	}
	if inner.Else != nil {
		bodies = append(bodies, inner.Else)
	}
	// Count how often each outer case would be needed. The last is the fallback.
	needed := make([]int, len(outer.Cases)+1)
	seen := false
	for _, b := range bodies {
		if m, ok := b.(named.Match); ok && len(m.Cases) == 0 && m.Else == nil {
			continue // it halts here
		}
		t, ok := b.(named.Tag)
		if !ok {
			for i := range needed {
				needed[i]++
			}
			continue
		}
		seen = true
		i := slices.IndexFunc(outer.Cases, func(c named.Case) bool {
			return c.Number == nil && c.Tag == t.Tag && len(c.Names) == len(t.Fields)
		})
		if i < 0 {
			i = len(needed) - 1
		}
		needed[i]++
	}
	copies := false
	for i, n := range needed {
		body := outer.Else
		if i < len(outer.Cases) {
			body = outer.Cases[i].Body
		}
		if n > 1 && body != nil {
			copies = true
			if larger(body, smallArm) {
				return nil, false
			}
		}
	}
	if !seen || !o.may("nested", true) {
		return nil, false
	}
	move := func(b named.Expr) named.Expr {
		if m, ok := b.(named.Match); ok && len(m.Cases) == 0 && m.Else == nil {
			return b
		}
		m := outer
		m.Subject = named.Tag{}
		if copies {
			m = o.copy(m, map[string]string{}).(named.Match)
		}
		m.Subject = b
		if out, ok := choice(m, b); ok {
			return out
		}
		return m
	}
	out := named.Match{Subject: inner.Subject}
	for _, c := range inner.Cases {
		c.Body = move(c.Body)
		out.Cases = append(out.Cases, c)
	}
	if inner.Else != nil {
		out.Else = move(inner.Else)
	}
	return out, true
}

// OPERATIONS

func (o *optimizer) op(e named.Op) named.Expr {
	if h, ok := getsBox(e); ok {
		if d := o.defs[h]; d != nil && d.atom != nil && o.may("constant", true) {
			return d.atom
		}
		return e
	}
	if knownOps[e.Code] && !slices.ContainsFunc(e.Args, func(a named.Expr) bool { return !isLit(a) }) {
		if v := workOut(e); v != nil && o.may("known", true) {
			return v
		}
	}
	// The sign of x * 10 is that of x. Dividing by what is written down needs only this.
	if e.Code == opCmp {
		if m, ok := e.Args[0].(named.Op); ok && m.Code == opMul && isNumber(e.Args[1], 0) && isNumber(m.Args[1], 1) && o.may("sign", true) {
			return named.Op{Code: opCmp, Args: []named.Expr{m.Args[0], e.Args[1]}}
		}
	}
	return e
}

// isNumber says whether e is a number that is written down and has this sign.
func isNumber(e named.Expr, sign int) bool {
	l, ok := e.(named.Lit)
	if !ok {
		return false
	}
	n, ok := l.Value.(core.Number)
	return ok && n.Int.Sign() == sign
}

// workOut runs an operation on what is written down. It gives nil if that halts or the
// result is long.
func workOut(e named.Op) named.Expr {
	c, err := named.Convert(e)
	if err != nil {
		return nil
	}
	v, _, err := new(core.Evaluator).Eval(c, 1000)
	if err != nil {
		return nil
	}
	return written(v)
}

// written gives a value as an atom, or nil if it is not that small.
func written(v core.Value) named.Expr {
	var e named.Expr
	switch v := v.(type) {
	case core.Number:
		e = named.Lit{Value: core.Number{Int: new(big.Int).Set(v.Int)}}
	case core.Bytes:
		e = named.Lit{Value: v}
	case *core.Tagged:
		if len(v.Fields) == 0 {
			e = named.Tag{Tag: v.Tag}
		}
	}
	if e == nil || !isAtom(e) {
		return nil
	}
	return e
}

// DEFINITIONS

// define notes what a finished definition is, for those that use it.
func (o *optimizer) define(h core.Hash, e named.Expr, v core.Value) {
	d := &definition{atom: written(v)}
	if r, ok := e.(named.LetRec); ok && len(r.Functions) == 1 {
		f := r.Functions[0]
		o.uses = map[string]*use{}
		o.count(e, 0)
		if u := o.uses[f.Name]; u.own == 0 && !larger(f.Body, smallFunction) {
			d.function = &named.Function{Args: f.Args, Body: f.Body}
		}
	}
	if f, ok := e.(named.Fn); ok && f.Function.Name == "" && !larger(f.Function.Body, smallFunction) {
		d.function = &f.Function
	}
	o.defs[h] = d
}

package compiler

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/akhilcacharya/earthling/core"
	"github.com/akhilcacharya/earthling/named"
)

// writer makes programs at random that a type checker would accept. The rules rely on
// that. They may still halt.
type writer struct {
	*rand.Rand
	names []typedName
	left  int
	next  int
	halts bool // often, so that it matters which halt comes first
}

type typedName struct {
	name string
	typ  sort
}

type sort int

const (
	aNumber sort = iota
	aText
	aFlag
	aRecord   // of a number, a text and a number
	aMaybe    // of a number
	aList     // of numbers
	aFunction // from a number to a number
	aCurried  // from a text and a number to a record
	sorts
)

func (w *writer) fresh() string { w.next++; return fmt.Sprint("v", w.next) }

func (w *writer) with(t sort, name string, f func() named.Expr) named.Expr {
	w.names = append(w.names, typedName{name, t})
	defer func() { w.names = w.names[:len(w.names)-1] }()
	return f()
}

func (w *writer) function(result sort, args ...sort) named.Function {
	var f named.Function
	n := len(w.names)
	for _, a := range args {
		f.Args = append(f.Args, w.fresh())
		w.names = append(w.names, typedName{f.Args[len(f.Args)-1], a})
	}
	f.Body = w.expr(result)
	w.names = w.names[:n]
	return f
}

func (w *writer) leaf(t sort) named.Expr {
	var fit []string
	for _, n := range w.names {
		if n.typ == aRecord && t <= aText && w.IntN(3) == 0 { // record.field
			k := named.Case{Names: []string{w.fresh(), w.fresh(), w.fresh()}}
			k.Body = named.Var{Name: k.Names[t]}
			return named.Match{Subject: named.Var{Name: n.name}, Cases: []named.Case{k}}
		}
		if n.typ == t {
			fit = append(fit, n.name)
		}
	}
	if len(fit) > 0 && w.IntN(5) > 0 {
		return named.Var{Name: fit[w.IntN(len(fit))]}
	}
	switch t {
	case aNumber:
		return integer(w.Int64N(30) - 4)
	case aText:
		return named.Lit{Value: core.Bytes("a text of some length"[:w.IntN(22)])}
	case aFlag:
		return named.Tag{Tag: uint32(w.IntN(2))}
	case aRecord:
		return named.Tag{Fields: []named.Expr{w.leaf(aNumber), w.leaf(aText), w.leaf(aNumber)}}
	case aMaybe:
		return named.Tag{Tag: 1}
	case aList:
		return named.Tag{}
	case aFunction:
		return named.Fn{Function: w.function(aNumber, aNumber)}
	}
	return named.Fn{Function: w.function(aRecord, aText, aNumber)}
}

func (w *writer) expr(t sort) named.Expr {
	w.left--
	if w.left <= 0 || w.IntN(5) == 0 {
		if w.halts && w.IntN(6) == 0 {
			if w.IntN(2) == 0 {
				return named.Match{Subject: w.leaf(aText)}
			}
			return named.Let{Name: w.fresh(), Value: op("div", w.leaf(aNumber), integer(0)), Body: w.leaf(t)}
		}
		return w.leaf(t)
	}
	switch w.IntN(14) {
	case 0, 1:
		other, name := sort(w.IntN(int(sorts))), w.fresh()
		return named.Let{Name: name, Value: w.expr(other), Body: w.with(other, name, func() named.Expr { return w.expr(t) })}
	case 2:
		return choose(w.expr(aFlag), w.expr(t), w.expr(t))
	case 3, 4:
		k := named.Case{Names: []string{w.fresh(), w.fresh(), w.fresh()}}
		subject := w.expr(aRecord)
		k.Body = w.with(aNumber, k.Names[0], func() named.Expr {
			return w.with(aText, k.Names[1], func() named.Expr {
				return w.with(aNumber, k.Names[2], func() named.Expr { return w.expr(t) })
			})
		})
		return named.Match{Subject: subject, Cases: []named.Case{k}}
	case 5:
		switch w.IntN(6) {
		case 0:
			return named.Match{Subject: w.expr(aMaybe), Cases: []named.Case{{Tag: 1, Body: w.expr(t)}}, Else: w.expr(t)}
		case 1: // part of ++
			return named.Match{Subject: w.expr(aText), Cases: []named.Case{{Body: w.expr(t)}}, Else: w.expr(t)}
		}
		x := w.fresh()
		return named.Match{Subject: w.expr(aMaybe), Cases: []named.Case{
			{Names: []string{x}, Body: w.with(aNumber, x, func() named.Expr { return w.expr(t) })}}, Else: w.expr(t)}
	case 6:
		x, rest := w.fresh(), w.fresh()
		subject := w.expr(aList)
		return named.Match{Subject: subject, Cases: []named.Case{{Body: w.expr(t)}, {Tag: 1, Names: []string{x, rest},
			Body: w.with(aNumber, x, func() named.Expr {
				return w.with(aList, rest, func() named.Expr { return w.expr(t) })
			})}}}
	case 7:
		m := named.Match{Subject: w.expr(aNumber), Else: w.expr(t)}
		for n := range w.Int64N(4) {
			v := core.Int(n)
			m.Cases = append(m.Cases, named.Case{Number: &v, Body: w.expr(t)})
		}
		return m
	case 8: // a function that calls itself with less, or does not
		f, n := w.fresh(), w.fresh()
		g := named.Function{Name: f, Args: []string{n}}
		g.Body = w.with(aNumber, n, func() named.Expr { return w.expr(aNumber) })
		if w.IntN(3) > 0 {
			again := named.Call{Func: named.Var{Name: f}, Args: []named.Expr{op("sub", named.Var{Name: n}, integer(1+w.Int64N(3)))}}
			g.Body = named.Match{Subject: op("cmp", named.Var{Name: n}, integer(1)), Cases: []named.Case{{Tag: 0, Body: g.Body}}, Else: op("add", again, integer(1))}
		}
		return named.LetRec{Functions: []named.Function{g}, Body: w.with(aFunction, f, func() named.Expr { return w.expr(t) })}
	case 9: // a small function with a name
		f, x := w.fresh(), w.fresh()
		body := op("add", named.Var{Name: x}, w.leaf(aNumber))
		return named.Let{Name: f, Value: named.Fn{Function: named.Function{Args: []string{x}, Body: body}},
			Body: w.with(aFunction, f, func() named.Expr { return w.expr(t) })}
	case 11:
		if w.IntN(6) == 0 {
			return named.Match{Subject: w.expr(aText)} // halt
		}
	case 10: // what is given to too few or too many at once
		f := named.Fn{Function: w.function(t, aNumber, aText)}
		if w.IntN(2) == 0 {
			return named.Call{Func: named.Call{Func: f, Args: []named.Expr{w.expr(aNumber)}}, Args: []named.Expr{w.expr(aText)}}
		}
		var body named.Expr = f
		if w.IntN(2) == 0 { // the rest are worked out before this
			body = named.Let{Name: w.fresh(), Value: w.expr(aNumber), Body: f}
		}
		g := named.Fn{Function: named.Function{Args: []string{w.fresh()}, Body: body}}
		return named.Call{Func: g, Args: []named.Expr{w.expr(aFlag), w.expr(aNumber), w.expr(aText)}}
	}
	return w.made(t)
}

func (w *writer) made(t sort) named.Expr {
	switch t {
	case aNumber:
		switch w.IntN(13) {
		case 12: // a value that is used only after a call
			x, f := w.fresh(), w.function(aNumber, aNumber)
			f.Name = w.fresh()
			call := named.Call{Func: named.Var{Name: f.Name}, Args: []named.Expr{w.leaf(aNumber)}}
			return named.LetRec{Functions: []named.Function{f}, Body: named.Let{Name: x, Value: w.expr(aNumber),
				Body: op("sub", call, named.Var{Name: x})}}
		case 0, 1:
			return named.Call{Func: w.expr(aFunction), Args: []named.Expr{w.expr(aNumber)}}
		case 2:
			return op("length", w.expr(aText))
		case 6: // one record, two of its fields
			r := w.fresh()
			field := func(i int) named.Expr {
				k := named.Case{Names: []string{w.fresh(), w.fresh(), w.fresh()}}
				k.Body = named.Var{Name: k.Names[i]}
				return named.Match{Subject: named.Var{Name: r}, Cases: []named.Case{k}}
			}
			return named.Let{Name: r, Value: w.expr(aRecord), Body: op("sub", field(0), field(2))}
		case 7:
			return named.Call{Func: w.leaf(aFunction), Args: []named.Expr{w.expr(aNumber)}}
		case 3:
			return op("read", w.expr(aText), w.expr(aNumber))
		case 4: // as // is compiled
			x, k := w.expr(aNumber), integer(w.Int64N(9)-1)
			n := w.fresh()
			v := named.Var{Name: n}
			return named.Let{Name: n, Value: x, Body: named.Match{Subject: op("cmp", op("mul", v, k), integer(0)),
				Cases: []named.Case{{Tag: 0, Body: op("sub", integer(0), v)}}, Else: op("div", v, k)}}
		case 5: // whatever halts in here has the same result
			err := w.fresh()
			ok := w.fresh()
			return named.Match{Subject: op("attempt", integer(1<<40), named.Fn{Function: named.Function{Args: []string{w.fresh()}, Body: w.expr(aNumber)}}),
				Cases: []named.Case{{Names: []string{ok}, Body: named.Var{Name: ok}}, {Tag: 1, Names: []string{err}, Body: named.Var{Name: err}}}}
		}
		return op([]string{"add", "sub", "mul", "div", "rem", "and"}[w.IntN(6)], w.expr(aNumber), w.expr(aNumber))
	case aText:
		if w.IntN(3) == 0 {
			return op("slice", w.expr(aText), w.leaf(aNumber), w.expr(aNumber))
		}
		if w.IntN(3) == 0 { // as ++ is compiled where the type is not known
			x, y := w.fresh(), w.fresh()
			return named.Let{Name: x, Value: w.expr(aText), Body: named.Let{Name: y, Value: w.expr(aText), Body: named.Match{
				Subject: named.Var{Name: x}, Cases: []named.Case{{Tag: 0, Body: named.Var{Name: y}}},
				Else: op("join", named.Var{Name: x}, named.Var{Name: y})}}}
		}
		return op("join", w.expr(aText), w.expr(aText))
	case aFlag:
		if w.IntN(2) == 0 {
			tag := uint32(w.IntN(3))
			return named.Match{Subject: op("cmp", w.expr(aNumber), w.expr(aNumber)),
				Cases: []named.Case{{Tag: tag, Body: named.Tag{Tag: 1}}}, Else: named.Tag{Tag: 0}}
		}
		some := sort(w.IntN(int(aFunction)))
		return op("equal", w.expr(some), w.expr(some))
	case aRecord:
		if w.IntN(3) == 0 {
			return named.Call{Func: w.expr(aCurried), Args: []named.Expr{w.expr(aText), w.expr(aNumber)}}
		}
		return named.Tag{Fields: []named.Expr{w.expr(aNumber), w.expr(aText), w.expr(aNumber)}}
	case aMaybe:
		return named.Tag{Fields: []named.Expr{w.expr(aNumber)}}
	case aList:
		return named.Tag{Tag: 1, Fields: []named.Expr{w.expr(aNumber), w.expr(aList)}}
	case aFunction:
		if w.IntN(3) == 0 { // one more argument than it gets
			f := named.Fn{Function: w.function(aNumber, aText, aNumber)}
			return named.Call{Func: f, Args: []named.Expr{w.expr(aText)}}
		}
	}
	return w.leaf(t)
}

// program is a few definitions, each of which can use those before it.
type program []typedDefinition

type typedDefinition struct {
	name string
	body named.Expr
}

func randomProgram(seed uint64) program {
	w := &writer{Rand: rand.New(rand.NewPCG(seed, 2)), halts: seed%3 == 0}
	var p program
	for i := range 4 {
		w.left = 2 + w.IntN(35)
		t := sort(w.IntN(int(sorts)))
		if i == 3 {
			t = sort(w.IntN(int(aFunction))) // something that can be compared
		}
		name := fmt.Sprint("top", i)
		var e named.Expr
		if t >= aFunction {
			var f named.Function
			if t == aFunction {
				f = w.function(aNumber, aNumber)
			} else {
				f = w.function(aRecord, aText, aNumber)
			}
			f.Name = name
			e = named.LetRec{Functions: []named.Function{f}, Body: named.Var{Name: name}}
		} else {
			e = w.expr(t)
		}
		p = append(p, typedDefinition{name, e})
		w.names = append(w.names, typedName{name, t})
	}
	return p
}

// run works out the last definition, with or without the optimizer.
func (p program) run(o *optimizer, budget int64) (v core.Value, cost int64, err error) {
	ev := &core.Evaluator{New: map[core.Hash][]byte{}}
	names := 0
	fresh := func() string { names++; return fmt.Sprintf("$%d", names) }
	if o != nil {
		o.fresh, o.defs = fresh, map[core.Hash]*definition{}
	}
	done := map[string]named.Expr{}
	for i, d := range p {
		e := d.body
		for name, get := range done {
			e = replace(e, name, get)
		}
		if o != nil {
			e = o.optimize(e)
		}
		c, err := named.Convert(e)
		if err != nil {
			return nil, 0, fmt.Errorf("not a program: %w", err)
		}
		if i == len(p)-1 {
			return ev.Eval(c, budget)
		}
		box, _, err := ev.Eval(&core.Op{Code: mustOp("put"), Args: []core.Expr{c}}, budget)
		if err != nil {
			return nil, 0, err
		}
		h := box.(core.Box).Hash
		v, err := ev.Open(h)
		if err != nil {
			return nil, 0, err
		}
		if o != nil {
			o.define(h, e, v)
		}
		done[d.name] = op("get", named.Lit{Value: box})
	}
	return nil, 0, nil
}

// checkProgram compares a random program with what the optimizer makes of it.
func checkProgram(t testing.TB, seed uint64, o *optimizer) (before, after int64) {
	t.Helper()
	const budget = 20_000
	p := randomProgram(seed)
	want, before, wantErr := p.run(nil, budget)
	var halt *core.Halt
	if errors.As(wantErr, &halt) && halt.Reason == core.OutOfBudget {
		return 0, 0 // it may finish now
	} else if wantErr != nil && halt == nil {
		t.Fatalf("seed %d: %v", seed, wantErr)
	}
	got, after, err := p.run(o, budget)
	if fmt.Sprint(err) != fmt.Sprint(wantErr) {
		t.Fatalf("seed %d, rule %q: %v, want %v", seed, o.only, err, wantErr)
	}
	if err != nil {
		return 0, 0
	}
	if !bytes.Equal(core.Encode(got), core.Encode(want)) {
		t.Fatalf("seed %d, rule %q: %s, want %s", seed, o.only, core.Show(got), core.Show(want))
	}
	return before, after
}

// Each rule has to be right by itself, and is not used unless it is listed and tested.
func TestRules(t *testing.T) {
	t.Parallel()
	for _, rule := range slices.Sorted(maps.Keys(rules)) {
		t.Run(rule, func(t *testing.T) {
			t.Parallel()
			o := &optimizer{only: rule, fired: map[string]int{}}
			const enough = 300
			seed := uint64(0)
			for ; seed < 2_000 || o.fired[rule] < enough; seed++ {
				if seed == 30_000 {
					t.Fatalf("used only %d times, so this tests little", o.fired[rule])
				}
				checkProgram(t, seed, o)
			}
		})
	}
}

func TestRulesTogether(t *testing.T) {
	t.Parallel()
	o := &optimizer{fired: map[string]int{}}
	var before, after int64
	seeds := uint64(20_000)
	if testing.Short() {
		seeds = 6_000
	}
	for seed := range seeds {
		b, a := checkProgram(t, seed, o)
		before, after = before+b, after+a
	}
	if after > before*3/4 {
		t.Errorf("%d steps became %d", before, after)
	}
	for rule := range rules {
		if o.fired[rule] < 100 {
			t.Errorf("%s was used only %d times", rule, o.fired[rule])
		}
	}
}

func FuzzOptimizer(f *testing.F) {
	f.Add(uint64(1))
	f.Fuzz(func(t *testing.T, seed uint64) { checkProgram(t, seed, &optimizer{fired: map[string]int{}}) })
}

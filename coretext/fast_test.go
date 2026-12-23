package coretext

import (
	"bytes"
	"fmt"
	"maps"
	"math/big"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

// same runs e on both evaluators and checks that nobody could tell them apart.
func same(t testing.TB, e core.Expr, budget int64) (cost int64, err error) {
	t.Helper()
	plain, fast := &core.Evaluator{Plain: true}, &core.Evaluator{}
	want, wantCost, wantErr := plain.Eval(e, budget)
	got, gotCost, gotErr := fast.Eval(e, budget)
	if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || gotCost != wantCost {
		t.Fatalf("budget %d: cost %d, %v; want %d, %v\n%s", budget, gotCost, gotErr, wantCost, wantErr, describe(e))
	}
	if wantErr == nil && !bytes.Equal(core.Encode(got), core.Encode(want)) {
		t.Fatalf("budget %d: got %s, want %s\n%s", budget, core.Show(got), core.Show(want), describe(e))
	}
	keys := func(m map[core.Hash][]byte) []string {
		var out []string
		for h := range maps.Keys(m) {
			out = append(out, string(h[:]))
		}
		slices.Sort(out)
		return out
	}
	if !slices.Equal(keys(fast.New), keys(plain.New)) {
		t.Fatalf("budget %d: made other boxes\n%s", budget, describe(e))
	}
	return wantCost, wantErr
}

func sameAtEveryBudget(t testing.TB, e core.Expr) {
	t.Helper()
	cost, _ := same(t, e, 100_000)
	for b := int64(0); b <= min(cost+1, 60); b++ {
		same(t, e, b)
	}
	for _, b := range []int64{cost - 1, cost, cost + 1, cost / 2, cost * 3 / 4} {
		same(t, e, b)
	}
}

func TestBothEvaluators(t *testing.T) {
	t.Parallel()
	for _, src := range append(slices.Clone(savedPrograms),
		`(letrec ((fib (n) (match (cmp n 2) ((tag 0) n) (else (add (fib (sub n 1)) (fib (sub n 2))))))) (fib 12))`,
		fmt.Sprintf(build, `(sum (build 50 (tag 0)))`),
		// A test inside a test, on a value that may have fields.
		`(match (match (tag 0 5) ((tag 1) (tag 1)) (else (tag 0))) ((tag 1) "none") ((tag 0) "some"))`,
		`(match (match (tag 1) ((tag 1) (tag 1)) (else (tag 0))) ((tag 1) "none") ((tag 0) "some"))`,
		`(let x 9223372036854775807 (tag 0 (add x x) (mul x x) (sub 0 x) (sub (sub 0 x) 2) (sub (sub 0 x) 1)))`,
		`(let x -9223372036854775808 (tag 0 (add x x) (mul x x) (mul x -1) (div x -1) (rem x 7) (cmp x 0) (equal x x)))`,
		`(attempt 40 (fn (u) (attempt 20 (fn (u) ((fn f (n) (f (add n 1))) 0)))))`,
		`(attempt 40 (fn (u) (tag 0 (put 5) (attempt 9999 (fn (u) (put (div 1 0)))))))`,
		`(match 1 ((tag 0) 1) (1 2) (else 3))`,
		`(match (tag 0) (1 2) ((tag 0) 1) (else 3))`,
		`((fn (a) (fn (b c) (fn (d) (tag 0 a b c d)))) 1 2 3 4)`,
		`(((fn (a b c) (fn (d) (tag 0 a b c d))) 1) 2 3 4)`,
	) {
		sameAtEveryBudget(t, parse(t, src))
	}
}

// Whatever fast.go cannot take on is left to the other evaluator, not to Go's stack.
func TestVeryDeep(t *testing.T) {
	t.Parallel()
	var nested core.Expr = &core.Var{}
	for range 9_000 {
		nested = &core.Op{Code: 0, Args: []core.Expr{&core.Lit{Value: core.Int(1)}, nested}}
	}
	// f n = match n (0 0) (else 1 + 1 + ... + f (n - 1))
	inner := nested
	for {
		op := inner.(*core.Op)
		if _, ok := op.Args[1].(*core.Var); ok {
			op.Args[1] = &core.Call{Func: &core.Var{Index: 1}, Args: []core.Expr{
				&core.Op{Code: 1, Args: []core.Expr{&core.Var{}, &core.Lit{Value: core.Int(1)}}}}}
			break
		}
		inner = op.Args[1]
	}
	zero := core.Int(0)
	body := &core.Match{Subject: &core.Var{}, Cases: []core.Case{{Number: &zero, Body: &core.Lit{Value: zero}}}, Else: nested}
	e := &core.Call{Func: &core.Fn{Member: []core.Member{{Args: 1, Body: body}}}, Args: []core.Expr{&core.Lit{Value: core.Int(1000)}}}
	v, _, err := new(core.Evaluator).Eval(e, plenty)
	if err != nil || core.Show(v) != "9000000" {
		t.Error(v, err)
	}

	// Matches within the subjects of matches must not take longer and longer to compile.
	src := strings.Repeat("(match ", 2000) + "(tag 0)" + strings.Repeat(" ((tag 0) (tag 0)) (else (tag 1 1)))", 2000)
	same(t, parse(t, src), plenty)
	src = strings.Repeat("(match ", 2000) + "(tag 0)" + strings.Repeat(" ((tag 0) (tag 0)) (else (tag 1)))", 2000)
	same(t, parse(t, src), plenty)
}

// writer makes programs at random. Most run into something wrong sooner or later, so it
// leans towards what would work.
type writer struct {
	*rand.Rand
	kinds []kind // of the variables in view
	left  int    // roughly how much more to write
}

type kind int

const (
	aNumber kind = iota
	aText
	aTag
	aFunction // of one number, giving a number
	aFlag
	kindCount
)

func (w *writer) lit(v core.Value) core.Expr { return &core.Lit{Value: v} }

func (w *writer) op(name string, args ...core.Expr) core.Expr {
	code, ok := core.OpNamed(name)
	if !ok {
		panic(name)
	}
	return &core.Op{Code: code, Args: args}
}

// with writes a body that sees more variables.
func (w *writer) with(ks []kind, f func() core.Expr) core.Expr {
	n := len(w.kinds)
	w.kinds = append(w.kinds, ks...)
	defer func() { w.kinds = w.kinds[:n] }()
	return f()
}

// function writes a member that captures some of what is in view. The group's own
// functions are in view too, and call each other with less each time.
func (w *writer) group(n int) ([]int, []core.Member) {
	outer := w.kinds
	var captures []int
	var inside []kind
	for i, k := range outer {
		if w.IntN(3) > 0 {
			captures = append(captures, len(outer)-1-i)
			inside = append(inside, k)
		}
	}
	for range n {
		inside = append(inside, aFunction)
	}
	var ms []core.Member
	for range n {
		w.kinds = append(slices.Clone(inside), aNumber)
		self := 1 + w.IntN(n)
		again := &core.Call{Func: &core.Var{Index: self}, Args: []core.Expr{w.op("sub", &core.Var{}, w.lit(core.Int(1+w.Int64N(3))))}}
		var body core.Expr
		switch w.IntN(3) {
		case 0:
			body = w.expr(aNumber)
		case 1:
			body = &core.Match{Subject: w.op("cmp", &core.Var{}, w.lit(core.Int(1))), Cases: []core.Case{{Tag: 0, Body: w.expr(aNumber)}}, Else: again}
		default:
			body = &core.Match{Subject: w.op("cmp", &core.Var{}, w.lit(core.Int(1))), Cases: []core.Case{{Tag: 0, Body: w.expr(aNumber)}}, Else: w.op("add", w.expr(aNumber), again)}
		}
		ms = append(ms, core.Member{Args: 1, Body: body})
	}
	w.kinds = outer
	return captures, ms
}

func (w *writer) expr(k kind) core.Expr {
	w.left--
	if w.IntN(60) == 0 {
		k = kind(w.IntN(int(kindCount))) // the wrong kind
	}
	if w.left <= 0 || w.IntN(4) == 0 {
		return w.leaf(k)
	}
	switch w.IntN(9) {
	case 0:
		other := kind(w.IntN(int(kindCount)))
		value := w.expr(other)
		return &core.Let{Value: value, Body: w.with([]kind{other}, func() core.Expr { return w.expr(k) })}
	case 1:
		n := 1 + w.IntN(2)
		captures, ms := w.group(n)
		return &core.LetRec{Captures: captures, Members: ms, Body: w.with(slices.Repeat([]kind{aFunction}, n), func() core.Expr { return w.expr(k) })}
	case 2:
		m := &core.Match{Subject: w.expr(aFlag)}
		for tag := range uint32(2) {
			if w.IntN(5) > 0 {
				m.Cases = append(m.Cases, core.Case{Tag: tag, Body: w.expr(k)})
			}
		}
		if len(m.Cases) < 2 || w.IntN(4) == 0 {
			m.Else = w.expr(k)
		}
		return m
	case 3:
		m := &core.Match{Subject: w.expr(aTag)}
		for range 1 + w.IntN(4) {
			fields := widths[w.IntN(len(widths))]
			ks := slices.Repeat([]kind{aNumber}, fields)
			m.Cases = append(m.Cases, core.Case{Tag: 0, Fields: fields, Body: w.with(ks, func() core.Expr { return w.expr(k) })})
		}
		m.Else = w.expr(k)
		return m
	case 4:
		m := &core.Match{Subject: w.expr(aNumber)}
		for range 1 + w.IntN(3) {
			n := w.number()
			m.Cases = append(m.Cases, core.Case{Number: &n, Body: w.expr(k)})
		}
		if w.IntN(8) > 0 {
			m.Else = w.expr(k)
		}
		return m
	case 5: // more or fewer arguments at once than the function takes
		n := 1 + w.IntN(4)
		w.kinds = append(w.kinds, slices.Repeat([]kind{aNumber}, n)...)
		var captures []int
		for i := range w.kinds[:len(w.kinds)-n] {
			captures = append(captures, len(w.kinds)-n-1-i)
		}
		outer := w.kinds[:len(w.kinds)-n]
		w.kinds = append(append(slices.Clone(outer), aFunction), slices.Repeat([]kind{aNumber}, n)...)
		body := w.expr(k)
		w.kinds = outer
		var f core.Expr = &core.Fn{Captures: captures, Member: []core.Member{{Args: n, Body: body}}}
		for n > 0 {
			some := 1 + w.IntN(n)
			c := &core.Call{Func: f}
			for range some {
				c.Args = append(c.Args, w.expr(aNumber))
			}
			f, n = c, n-some
		}
		return f
	case 6:
		captures, ms := w.group(1)
		f := &core.Fn{Captures: captures, Member: ms}
		if k == aNumber {
			return &core.Match{Subject: w.op("attempt", w.lit(core.Int(w.Int64N(200))), &core.Fn{Member: []core.Member{{Args: 1, Body: w.closed(aNumber)}}}),
				Cases: []core.Case{{Tag: 0, Fields: 1, Body: &core.Var{}}}, Else: &core.Call{Func: f, Args: []core.Expr{w.expr(aNumber)}}}
		}
		return w.leaf(k)
	}
	return w.made(k)
}

// closed writes an expression that sees only one number.
func (w *writer) closed(k kind) core.Expr {
	outer := w.kinds
	defer func() { w.kinds = outer }()
	w.kinds = []kind{aFunction, aTag}
	return w.expr(k)
}

// widths are the numbers of fields that tags have. Copying 8 or more costs extra.
var widths = [4]int{1, 2, 3, 9}

func (w *writer) made(k kind) core.Expr {
	switch k {
	case aNumber:
		switch w.IntN(6) {
		case 0:
			return &core.Call{Func: w.expr(aFunction), Args: []core.Expr{w.expr(aNumber)}}
		case 1:
			return w.op("length", w.expr(aText))
		case 2:
			return w.op("get", w.op("put", w.expr(aNumber)))
		case 3:
			return w.op("shift", w.expr(aNumber), w.lit(core.Int(w.Int64N(80)-40)))
		}
		return w.op([]string{"add", "sub", "mul", "div", "rem", "and", "xor"}[w.IntN(7)], w.expr(aNumber), w.expr(aNumber))
	case aText:
		if w.IntN(2) == 0 {
			return w.op("tobytes", w.expr(aNumber))
		}
		return w.op("join", w.expr(aText), w.expr(aText))
	case aTag:
		m := &core.MakeTag{Tag: uint32(w.IntN(8) / 7)}
		for range widths[w.IntN(len(widths))] {
			m.Fields = append(m.Fields, w.expr(aNumber))
		}
		return m
	case aFunction:
		captures, ms := w.group(1)
		return &core.Fn{Captures: captures, Member: ms}
	}
	same := kind(w.IntN(3))
	return w.op([]string{"cmp", "equal"}[w.IntN(2)], w.expr(same), w.expr(same))
}

func (w *writer) number() core.Number {
	switch w.IntN(12) {
	case 0:
		return core.Number{Int: new(big.Int).Lsh(big.NewInt(1), uint(55+w.IntN(20)))}
	case 1:
		return core.Number{Int: new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), uint(55+w.IntN(20))))}
	case 2:
		return core.Int(w.Int64() - w.Int64())
	}
	return core.Int(w.Int64N(12) - 3)
}

func (w *writer) leaf(k kind) core.Expr {
	var in []int
	for i, have := range w.kinds {
		if have == k {
			in = append(in, len(w.kinds)-1-i)
		}
	}
	if len(in) > 0 && w.IntN(4) > 0 {
		return &core.Var{Index: in[w.IntN(len(in))]}
	}
	switch k {
	case aNumber:
		return w.lit(w.number())
	case aText:
		return w.lit(core.Bytes("some text"[:w.IntN(10)]))
	case aFunction:
		return &core.Fn{Member: []core.Member{{Args: 1, Body: &core.Var{}}}}
	}
	return &core.MakeTag{Tag: uint32(w.IntN(2))}
}

func compareRandom(t testing.TB, seed uint64) (finished bool) {
	w := &writer{Rand: rand.New(rand.NewPCG(seed, 1)), left: 60}
	e := w.expr(kind(w.IntN(int(kindCount))))
	if err := core.Check(e, 0); err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	cost, err := same(t, e, 20_000)
	for _, b := range []int64{cost - 1, cost, w.Int64N(cost + 1), w.Int64N(cost + 1)} {
		same(t, e, b)
	}
	return err == nil
}

func TestRandomPrograms(t *testing.T) {
	t.Parallel()
	const count = 20_000
	finished := 0
	for seed := range uint64(count) {
		if compareRandom(t, seed) {
			finished++
		}
	}
	if finished < count/3 {
		t.Errorf("only %d of %d programs finished, so this tests little", finished, count)
	}
}

func FuzzBothEvaluators(f *testing.F) {
	f.Add(uint64(1))
	f.Fuzz(func(t *testing.T, seed uint64) { compareRandom(t, seed) })
}

func describe(e core.Expr) string {
	f := core.Encode(must(new(core.Evaluator).Eval(&core.Fn{Member: []core.Member{{Args: 1, Body: e}}}, 1000)))
	return fmt.Sprintf("%#v\nsaved form of a function with it: %x", e, f)
}

func must(v core.Value, _ int64, err error) core.Value {
	if err != nil {
		panic(err)
	}
	return v
}

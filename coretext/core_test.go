package coretext

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

const plenty = 100_000_000

func parse(t testing.TB, src string) core.Expr {
	t.Helper()
	e, err := Parse(src)
	if err != nil {
		t.Fatalf("%s\n%v", src, err)
	}
	return e
}

func eval(t testing.TB, src string, budget int64) (core.Value, int64, error) {
	t.Helper()
	return new(core.Evaluator).Eval(parse(t, src), budget)
}

func TestResults(t *testing.T) {
	t.Parallel()
	const base = "#0900000000000000000000000000000000000000000000000000000000000000"
	tests := []struct{ src, want string }{
		{`(letrec ((fact (n) (match n (0 1) (else (mul n (fact (sub n 1))))))) (fact 25))`, "15511210043330985984000000"},
		{`((fn f (n) (match n (0 "done") (else (f (sub n 1))))) 100000)`, `"done"`},
		{`(letrec ((even (n) (match n (0 "even") (else (odd (sub n 1)))))
		           (odd (n) (match n (0 "odd") (else (even (sub n 1)))))) (even 7))`, `"odd"`},
		// Captures, including through two functions and past a hidden name.
		{`(let x 1 (let y 2 ((fn (a) ((fn (b) (sub (add x (add a b)) y)) 10)) 100)))`, "109"},
		{`(let x 1 (let x 2 ((fn (a) (add a x)) 0)))`, "2"},
		{`(let a 5 (letrec ((f (n) (match n (0 a) (else (g (sub n 1))))) (g (n) (add a (f n)))) (f 3)))`, "20"},
		// Too few and too many arguments.
		{`(let add3 (fn (a b c) (add a (add b c))) (let p (add3 1) (add ((p 10) 100) (p 20 200))))`, "332"},
		{`((fn (a) (fn (b) (sub a b))) 9 4)`, "5"},
		{`(sub (let x 5 x) (let y 3 y))`, "2"},
		{`(match (tag 1 7 8) ((tag 1 a) a) ((tag 1 a b) (tag 0 b a)))`, "(tag 0 8 7)"},
		{`(match -3 (3 "no") (-3 "yes"))`, `"yes"`},

		{`(div -7 2)`, "-4"}, {`(rem -7 2)`, "1"}, {`(div 7 -2)`, "-4"}, {`(rem 7 -2)`, "-1"}, {`(rem -8 2)`, "0"},
		{`(shift 3 70)`, "3541774862152233910272"}, {`(shift -5 -1)`, "-3"}, {`(shift -5 -999)`, "-1"},
		{`(shift 5 -99999999999999999999999)`, "0"}, {`(shift 0 9)`, "0"},
		{`(and -1 255)`, "255"}, {`(or -256 1)`, "-255"}, {`(xor -1 1)`, "-2"},
		{`(cmp 1 2)`, "(tag 0)"}, {`(cmp 2 2)`, "(tag 1)"}, {`(cmp "b" "a")`, "(tag 2)"}, {`(cmp "ab" "b")`, "(tag 0)"},
		{`(cmp (tag 1 2 (tag 0)) (tag 1 2 (tag 1 0 (tag 0))))`, "(tag 0)"}, {`(cmp (tag 0) (tag 1 9))`, "(tag 0)"},
		{`(match "x" (1 2) (else "other"))`, `"other"`},
		{`(length "héllo")`, "6"}, {`(slice "hello" 1 3)`, `"el"`}, {`(slice "" 0 0)`, `""`}, {`(join "ab" "cd")`, `"abcd"`},
		{`(read "abc" 1)`, "98"}, {`(tonumber #000100)`, "256"}, {`(tobytes 256)`, `"\x01\x00"`}, {`(tobytes 0)`, `""`},
		{`(equal (tag 1 2 "x") (tag 1 2 "x"))`, "(tag 1)"}, {`(equal (tag 1 2) (tag 1 3))`, "(tag 0)"},
		{`(equal (put (tag 3)) (put (tag 3)))`, "(tag 1)"},
		{`(equal (tag 0 (fn (x) x)) (tag 1 (fn (x) x)))`, "(tag 0)"},
		{`(get (put (tag 4 "kept")))`, `(tag 4 "kept")`},
		{`(let k 3 ((get (put (fn (a b) (add k (mul a b))))) 4 5))`, "23"},

		{`(equal (sha256 "abc") #ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad)`, "(tag 1)"},
		// RFC 8032, test 1.
		{`(equal (signpublic #9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60)
		         #d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a)`, "(tag 1)"},
		{`(let s #9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60
		   (tag 0 (verify (signpublic s) "hi" (sign s "hi")) (verify (signpublic s) "ho" (sign s "hi")) (verify "" "" "")))`,
			"(tag 0 (tag 1) (tag 0) (tag 0))"},
		// Both sides of a key exchange agree.
		{`(let base ` + base + ` (let a (sha256 "a") (let b (sha256 "b")
		   (match (shared a base) ((tag 0 pa) (match (shared b base) ((tag 0 pb) (equal (shared a pb) (shared b pa)))))))))`, "(tag 1)"},
		{`(shared (sha256 "a") #` + strings.Repeat("00", 32) + `)`, "(tag 1)"},
		{`(let k (sha256 "k") (let n (slice k 0 12) (let c (seal k n "extra" "secret")
		   (tag 0 (open k n "extra" c) (open k n "other" c) (length c)))))`, `(tag 0 (tag 0 "secret") (tag 1) 22)`},

		{`(attempt 100 (fn (u) (add 1 2)))`, "(tag 0 3)"},
		{`(attempt 100 (fn (u) (div 1 0)))`, "(tag 1 3)"},
		{`(attempt 100 (fn (u) (add 1 "x")))`, "(tag 1 2)"},
		{`(attempt 100 (fn (u) (match 1 (2 3))))`, "(tag 1 1)"},
		{`(attempt 100 (fn (u) ((fn f (n) (f n)) 0)))`, "(tag 1 0)"},
		{`(attempt -5 (fn (u) 1))`, "(tag 1 0)"},
		{`(attempt 1000 (fn (u) (attempt 100 (fn (u) (div 1 0)))))`, "(tag 0 (tag 1 3))"},
		// The outer budget is the smaller, so the outer attempt is the one to fail.
		{`(attempt 100 (fn (u) (attempt 1000 (fn (u) ((fn f (n) (f n)) 0)))))`, "(tag 1 0)"},
		{`(attempt 100 (fn (u) (attempt 50 (fn (u) (shift 1 999999999)))))`, "(tag 0 (tag 1 0))"},
		{`(attempt 1000 (fn (u) (attempt 50 (fn (u) (shift 1 9999)))))`, "(tag 0 (tag 0 " + twoTo(9999) + "))"},
		{`(attempt 1000 (fn (u) (attempt 5 (fn (u) (shift 1 9999)))))`, "(tag 0 (tag 1 0))"},
	}
	for _, tt := range tests {
		v, _, err := eval(t, tt.src, plenty)
		if err != nil {
			t.Errorf("%s\n%v", tt.src, err)
		} else if got := core.Show(v); got != tt.want {
			t.Errorf("%s\ngot  %s\nwant %s", tt.src, got, tt.want)
		}
	}
}

func twoTo(n uint) string {
	v, _, err := new(core.Evaluator).Eval(&core.Op{Code: 6, Args: []core.Expr{
		&core.Lit{Value: core.Int(1)}, &core.Lit{Value: core.Int(int64(n))}}}, plenty)
	if err != nil {
		panic(err)
	}
	return core.Show(v)
}

func TestHalts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		src  string
		want core.Reason
	}{
		{`(match (tag 1 2) ((tag 1) 0) ((tag 2 x) 0))`, core.NoCase},
		{`(match "x")`, core.NoCase},
		{`(cmp (put 1) (put 1))`, core.WrongKind},
		{`(cmp 1 "1")`, core.WrongKind},
		{`(call 3 4)`, core.WrongKind},
		{`(equal (fn (x) x) (fn (x) x))`, core.WrongKind},
		{`(equal 1 "1")`, core.WrongKind},
		{`(get 1)`, core.WrongKind},
		{`(attempt 1 2)`, core.WrongKind},
		{`(rem 1 0)`, core.BadValue},
		{`(slice "abc" 2 1)`, core.BadValue},
		{`(slice "abc" 0 4)`, core.BadValue},
		{`(read "abc" 3)`, core.BadValue},
		{`(tobytes -1)`, core.BadValue},
		{`(sign "short" "m")`, core.BadValue},
		{`(shift 1 99999999999999999999999999)`, core.OutOfBudget},
		{`((fn f (n) (f n)) 0)`, core.OutOfBudget},
	}
	for _, tt := range tests {
		_, cost, err := eval(t, tt.src, 10_000)
		var halt *core.Halt
		if !errors.As(err, &halt) || halt.Reason != tt.want {
			t.Errorf("%s\ngot %v, want %v", tt.src, err, tt.want)
		}
		if tt.want == core.OutOfBudget && cost != 10_000 {
			t.Errorf("%s\ncost %d, want the whole budget", tt.src, cost)
		}
	}
}

// Costs here are counted by hand from docs/core.md.
func TestCost(t *testing.T) {
	t.Parallel()
	k := strings.Repeat("x", 65)
	tests := []struct {
		src  string
		want int64
	}{
		{`1`, 1},
		{`(tag 0)`, 2},
		{`(tag 0 1 2)`, 4},
		{`(let x 1 x)`, 3},
		{`(fn (x) x)`, 2},
		{`((fn (x) x) 1)`, 5},   // call, fn 2, lit, var
		{`((fn (x y) x) 1)`, 5}, // call, fn 2, lit, new function
		{`(letrec ((f (x) x) (g (x) x)) 1)`, 4},
		{`(match 5 (5 1))`, 3},
		{`(add 1 2)`, 5}, // op form, two lits, operation, 2 bytes
		{`(add 0 0)`, 4},
		{`(length "` + k + `")`, 3},
		{`(sha256 "` + k + `")`, 5}, // 65 bytes is 2 units
		{`(mul #00 1)`, 4},          // wrong kind stops before the bytes
		{`(equal (tag 0 1) (tag 0 1))`, 1 + 3 + 3 + 1 + 1 + 2},
		{`(put 1)`, 4},
		{`(get (put 1))`, 7},
		{`(shift 1 1024)`, 7}, // 1 + 128 bytes is 3 units
		{`(attempt 9 (fn (u) 1))`, 1 + 1 + 2 + 1 + 1},
		{`(attempt 9 (fn (u) ((fn f (n) (f n)) 0)))`, 5 + 9}, // the whole inner budget
		// Copying 8 values costs 1: into a function, out of it when it runs, and out of
		// a tag. Copying 7 costs nothing.
		{`(match (tag 0 1 2 3 4 5 6 7) ((tag 0 a b c d e f g) (fn (x) a)))`, 1 + 9 + 2},
		{`(match (tag 0 1 2 3 4 5 6 7 8) ((tag 0 a b c d e f g h) (fn (x) a)))`, 1 + 10 + 1 + 2},
		{`(match (tag 0 1 2 3 4 5 6 7 8) ((tag 0 a b c d e f g h) (fn (x) (tag 0 a b c d e f g h))))`, 1 + 10 + 1 + 2 + 1},
		{`(match (tag 0 1 2 3 4 5 6 7 8) ((tag 0 a b c d e f g h) ((fn (x) (tag 0 a b c d e f g h)) 0)))`, 1 + 10 + 1 + 1 + 3 + 1 + 1 + 10},
		{`(((fn (a b c d e f g h i j) 1) 1 2 3 4 5 6 7 8) 9)`, 1 + 1 + 2 + 8 + 1 + 1 + 1 + 1}, // still one short
		{`(shared "` + k[:32] + `" "` + k[:32] + `")`, 1 + 2 + 1 + 1000 + 1},
		{`(signpublic "` + k[:32] + `")`, 1 + 1 + 1 + 1000 + 1},
	}
	for _, tt := range tests {
		_, cost, err := eval(t, tt.src, plenty)
		if cost != tt.want {
			t.Errorf("%s\ncost %d, want %d (%v)", tt.src, cost, tt.want, err)
		}
		if err != nil {
			continue
		}
		if _, _, err := eval(t, tt.src, tt.want); err != nil {
			t.Errorf("%s\nfails with exactly its cost as budget: %v", tt.src, err)
		}
		if _, _, err := eval(t, tt.src, tt.want-1); err == nil {
			t.Errorf("%s\npasses with less than its cost", tt.src)
		}
	}
}

const build = `(letrec ((build (n xs) (match n (0 xs) (else (build (sub n 1) (tag 1 n xs))))))
  (letrec ((sum (xs) (match xs ((tag 0) 0) ((tag 1 x rest) (add x (sum rest))))))
    %s))`

// Deep recursion and deep values must not use the Go stack.
func TestDeep(t *testing.T) {
	t.Parallel()
	v, _, err := eval(t, fmt.Sprintf(build, `(let xs (build 1000000 (tag 0))
	    (tag 0 (sum xs) (equal xs (get (put xs)))))`), plenty)
	if err != nil {
		t.Fatal(err)
	}
	if got := core.Show(v); got != "(tag 0 500000500000 (tag 1))" {
		t.Error(got)
	}
	v, _, err = eval(t, fmt.Sprintf(build, `(build 1000000 (tag 0))`), plenty)
	if err != nil {
		t.Fatal(err)
	}
	data := core.Encode(v)
	back, err := core.Decode(data)
	if err != nil || !bytes.Equal(core.Encode(back), data) {
		t.Error("a deep value changed when saved", err)
	}
}

// A value can share parts so heavily that its saved form would never fit.
func TestHugeSavedForm(t *testing.T) {
	t.Parallel()
	src := `(let big ((fn f (n v) (match n (0 v) (else (f (sub n 1) (tag 0 v v))))) 200 1) %s)`
	for _, op := range []string{`(put big)`, `(equal big big)`} {
		_, cost, err := eval(t, fmt.Sprintf(src, op), 100_000)
		var halt *core.Halt
		if !errors.As(err, &halt) || halt.Reason != core.OutOfBudget || cost != 100_000 {
			t.Errorf("%s: cost %d, %v", op, cost, err)
		}
	}
	// However large the charge, only the tightest budget fails.
	v, _, err := eval(t, fmt.Sprintf(src, `(attempt 1000 (fn (u) (attempt 10 (fn (u) (put big)))))`), 100_000)
	if err != nil || core.Show(v) != "(tag 0 (tag 1 0))" {
		t.Error(v, err)
	}
}

func TestBoxes(t *testing.T) {
	t.Parallel()
	first := new(core.Evaluator)
	box, _, err := first.Eval(parse(t, `(put (fn (a) (add a 1)))`), plenty)
	if err != nil {
		t.Fatal(err)
	}
	use := &core.Call{Func: &core.Op{Code: 25, Args: []core.Expr{&core.Lit{Value: box}}},
		Args: []core.Expr{&core.Lit{Value: core.Int(41)}}}
	load := func(h core.Hash) ([]byte, error) {
		if data, ok := first.New[h]; ok {
			return data, nil
		}
		return nil, errors.New("missing")
	}
	second := &core.Evaluator{Load: load}
	v, cold, err := second.Eval(use, plenty)
	if err != nil || core.Show(v) != "42" {
		t.Fatal(v, err)
	}
	if _, warm, _ := second.Eval(use, plenty); warm != cold {
		t.Errorf("cost depends on the cache: %d then %d", cold, warm)
	}

	// A box is offered for saving again if the step that first made it failed.
	clear(first.New)
	if _, _, err := first.Eval(parse(t, `(put (fn (a) (add a 1)))`), plenty); err != nil || len(first.New) != 1 {
		t.Error("the box was forgotten", err)
	}

	// A missing box is a fault that attempt cannot hide.
	f, _, err := new(core.Evaluator).Eval(parse(t, `(fn (b) (attempt 1000 (fn (u) (get b))))`), plenty)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = new(core.Evaluator).Apply(f, []core.Value{box}, plenty)
	var halt *core.Halt
	if err == nil || errors.As(err, &halt) {
		t.Errorf("got %v, want a fault", err)
	}
}

var savedPrograms = []string{
	`0`, `-1`, `256`, `"text"`, `(tag 300 1 "a" (tag 0))`, `(put 1)`,
	`(let k 3 (fn (a b) (add k (mul a b))))`,
	`((fn (a b c) (tag 0 a b c)) 1 2)`,
	`(let k "k" (letrec ((f (n) (match n (0 k) ((tag 1 x) x) (else (g n)))) (g (n) (let m (f n) (fn (z) (tag 2 m z k))))) g))`,
}

func TestSavedForm(t *testing.T) {
	t.Parallel()
	for _, src := range savedPrograms {
		v, _, err := eval(t, src, plenty)
		if err != nil {
			t.Fatal(err)
		}
		data := core.Encode(v)
		back, err := core.Decode(data)
		if err != nil {
			t.Errorf("%s\n%x\n%v", src, data, err)
		} else if !bytes.Equal(core.Encode(back), data) {
			t.Errorf("%s changed when saved", src)
		}
	}
	for _, tt := range []struct{ src, want string }{
		{`0`, "000000"}, {`-256`, "0001020100"}, {`"hi"`, "01026869"}, {`(tag 300 0)`, "02ac0201000000"},
		{`(fn (x) x)`, "0301010100000000"},
	} {
		v, _, _ := eval(t, tt.src, plenty)
		if got := fmt.Sprintf("%x", core.Encode(v)); got != tt.want {
			t.Errorf("%s saved as %s, want %s", tt.src, got, tt.want)
		}
	}
	for _, bad := range []string{
		"", "05", "000001", "00000100", "000100", "0000020001", "018000", "0105", "00000000",
		"0200", "0201", "0301010105000000", "0301000100000000", "0301010100010000",
	} {
		var data []byte
		fmt.Sscanf(bad, "%x", &data)
		if v, err := core.Decode(data); err == nil {
			t.Errorf("%s was accepted as %s", bad, core.Show(v))
		}
	}
}

func TestSyntaxErrors(t *testing.T) {
	t.Parallel()
	for _, src := range []string{``, `(`, `)`, `x`, `(add 1)`, `(foo 1)`, `1 2`, `"open`, `(let 1 2 3)`,
		`(fn () 1)`, `(match 1 (else 1) (2 3))`, `(match)`, `(tag)`, `#abc`, `()`, `(match 1 () )`, `(match 1 (() 1))`} {
		if _, err := Parse(src); err == nil {
			t.Errorf("%q was accepted", src)
		}
	}
}

// Whatever Decode accepts must have one saved form and be safe to run.
func FuzzDecode(f *testing.F) {
	for _, src := range savedPrograms {
		v, _, err := eval(f, src, plenty)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(core.Encode(v))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := core.Decode(data)
		if err != nil {
			return
		}
		if !bytes.Equal(core.Encode(v), data) {
			t.Fatalf("%x decodes and encodes to something else", data)
		}
		ev := new(core.Evaluator)
		_, cost, err := ev.Apply(v, []core.Value{core.Int(3)}, 2_000)
		_, again, err2 := new(core.Evaluator).Apply(v, []core.Value{core.Int(3)}, 2_000)
		if cost != again || fmt.Sprint(err) != fmt.Sprint(err2) || cost > 2_000 {
			t.Fatalf("two runs differ: %d %v, %d %v", cost, err, again, err2)
		}
	})
}

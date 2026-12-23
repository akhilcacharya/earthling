package core

import (
	"math"
	"math/big"
	"math/bits"
)

// This is the evaluator that normally runs. It turns the body of each function into Go
// closures the first time it is called, with every variable's place worked out.
//
// It only has to be right about programs that finish. When one halts, meets a fault or
// recurses very deeply, it gives up, and the evaluator in eval.go runs it again from the
// start. So eval.go alone decides how programs halt, and what is left to match here is
// the value and the cost.
//
// That also lets it charge for a stretch of code before running it. The total is the
// same, and if the budget does not cover it, eval.go finds where it ran out.

// fast is one evaluation. It uses the budget and boxes of run, but not its frames.
type fast struct {
	run
	// stack holds the variables of every function being run, each from its own place on.
	stack []Value
	depth int // how deep the Go calls go, or a little more

	// A call in tail position is left here for invoke, with its arguments already at
	// the start of the caller's variables.
	next     *Function
	nextArgs int
}

const (
	// Each takes about 150 bytes of Go's stack, and Go stops the whole program at 1 GB.
	maxDepth = 500_000
	maxStack = 4 << 20 // variables
	// Keep a stack of this size for the next evaluation.
	usualStack = 4096
)

// giveUp is what fast panics with to leave a program to eval.go.
type giveUp struct{}

func quit() { panic(giveUp{}) }

// code works out one expression, for a function whose variables start at base. In tail
// position it may give nil, which means that a call is waiting in next.
type code func(r *fast, base int, c *closure) Value

// flagCode is code for an expression that always gives a tag without fields.
type flagCode func(r *fast, base int, c *closure) uint32

// compiled is a function body that is ready to run.
type compiled struct {
	run   code
	args  int
	cost  int64 // of the part that always runs
	slots int   // variables it needs
	depth int   // Go calls it nests

	// Whether calls can be remembered, and whether that has been of use.
	plain bool
	habit habit
}

// fastRun runs start with room for n variables. It is false if it gave up.
func (ev *Evaluator) fastRun(budget int64, start func(r *fast) Value) (v Value, used int64, ok bool) {
	r := &fast{run: run{ev: ev, limit: max(budget, 0)}, stack: ev.stack}
	if r.stack == nil {
		r.stack = make([]Value, usualStack)
	}
	ev.stack = nil
	defer func() {
		ev.memo.ran(r.used + r.moved/memoBytesPerUnit)
		if len(r.stack) == usualStack {
			clear(r.stack)
			ev.stack = r.stack
		}
		if x := recover(); x != nil {
			if _, is := x.(giveUp); !is {
				panic(x)
			}
			v, used, ok = nil, 0, false
		}
	}()
	return start(r), r.used, true
}

func (ev *Evaluator) fastEval(e Expr, budget int64) (Value, int64, bool) {
	return ev.fastRun(budget, func(r *fast) Value {
		k := compile(&Member{Body: e}, 0, 0)
		r.enter(k, 0, 0)
		v := k.run(r, 0, nil)
		if v == nil {
			v = r.invoke(r.next, 0, r.nextArgs)
		}
		return v
	})
}

func (ev *Evaluator) fastApply(f Value, args []Value, budget int64) (Value, int64, bool) {
	return ev.fastRun(budget, func(r *fast) Value {
		r.charge(int64(2 + len(args))) // for the call and its parts
		r.room(len(args))
		copy(r.stack, args)
		return r.invoke(f, 0, len(args))
	})
}

func (r *fast) charge(n int64) {
	r.used += n
	if r.used > r.limit {
		quit()
	}
}

// room makes sure there is space for n variables in all.
func (r *fast) room(n int) {
	if n > len(r.stack) {
		if n > maxStack {
			quit()
		}
		r.stack = append(r.stack, make([]Value, 2*n-len(r.stack))...)
	}
}

func (r *fast) enter(k *compiled, base, depth int) {
	r.charge(k.cost)
	r.room(base + k.slots)
	r.depth = depth + k.depth
	if r.depth > maxDepth {
		quit()
	}
}

// invoke calls v with the n arguments at base, and then whatever that leaves in next.
func (r *fast) invoke(v Value, base, n int) Value {
	depth := r.depth
	// Calls that may be remembered. What each of them gives is what this gives.
	var open *noted
	for {
		f, ok := v.(*Function)
		if !ok {
			quit()
		}
		c := f.closure
		m := &c.members[f.index]
		k := m.compiled
		if k == nil {
			k = compile(m, len(c.captures), len(c.members))
			m.compiled = k
		}
		had := len(f.applied)
		if had+n < k.args {
			r.charge(int64(1 + had/8))
			applied := make([]Value, had+n)
			copy(applied, f.applied)
			copy(applied[had:], r.stack[base:base+n])
			r.depth = depth
			return &Function{c, f.index, applied}
		}
		var rest []Value
		if had+n > k.args {
			rest = append(rest, r.stack[base+k.args-had:base+n]...)
			n = k.args - had
		}
		if k.plain && rest == nil && (open == nil || open.outer == nil) && k.habit.wanted(r.ev.memo.runs) {
			if key, ok := memoKeyOf(m, f.applied, r.stack[base:base+n]); ok {
				if hit, ok := r.ev.memo.find(key); ok {
					k.habit.saved += hit.cost
					r.charge(hit.cost)
					r.done(open, hit.value)
					r.depth = depth
					return hit.value
				}
				open = r.note(key, open)
			}
		}
		if had > 0 {
			r.room(base + k.args)
			copy(r.stack[base+had:], r.stack[base:base+n])
			copy(r.stack[base:], f.applied)
		}
		r.used += int64(len(c.captures)+len(c.members)+had) / 8
		r.enter(k, base, depth)
		out := k.run(r, base, c)
		if rest != nil {
			if out == nil {
				out = r.invoke(r.next, base, r.nextArgs)
			}
			r.room(base + len(rest))
			copy(r.stack[base:], rest)
			v, n = out, len(rest)
			continue
		}
		if out != nil {
			if open != nil {
				r.done(open, out)
			}
			r.depth = depth
			return out
		}
		v, n = r.next, r.nextArgs
	}
}

// place is where a variable is while its function runs.
type place struct {
	in   int // one of the three below
	n    int
	used bool
}

const (
	inStack = iota // counted from the function's base
	inCaptures
	inSelves
)

// body compiles one function body.
type body struct {
	env     []place // variables in view, oldest first
	slots   int     // the most used so far
	depth   int     // of the expression being compiled
	deepest int
}

func compile(m *Member, captures, selves int) *compiled {
	b := &body{}
	for i := range captures {
		b.env = append(b.env, place{in: inCaptures, n: i})
	}
	for i := range selves {
		b.env = append(b.env, place{in: inSelves, n: i})
	}
	b.bind(0, m.Args)
	run, cost := b.expr(m.Body, m.Args, true)
	return &compiled{run: run, args: m.Args, cost: cost, slots: b.slots, depth: b.deepest + 2,
		plain: captures == 0 && m.Args <= memoArgs}
}

// bind adds n variables that are in the stack from slot top on.
func (b *body) bind(top, n int) {
	for i := range n {
		b.env = append(b.env, place{in: inStack, n: top + i})
	}
	b.slots = max(b.slots, top+n)
}

func (b *body) find(index int) *place {
	p := &b.env[len(b.env)-1-index]
	p.used = true
	return p
}

// expr compiles e. The slots from top on are free. It also gives the cost of the parts
// that run whenever e does, which whoever runs the code has to charge.
func (b *body) expr(e Expr, top int, tail bool) (code, int64) {
	b.depth++
	b.deepest = max(b.deepest, b.depth)
	defer func(vars int) {
		b.depth--
		b.env = b.env[:vars]
	}(len(b.env))
	switch x := e.(type) {
	case *Lit:
		v := x.Value
		return func(*fast, int, *closure) Value { return v }, 1
	case *Var:
		p := b.find(x.Index)
		n := p.n
		switch p.in {
		case inCaptures:
			return func(_ *fast, _ int, c *closure) Value { return c.captures[n] }, 1
		case inSelves:
			return func(_ *fast, _ int, c *closure) Value { return c.selves[n] }, 1
		}
		return func(r *fast, base int, _ *closure) Value { return r.stack[base+n] }, 1
	case *Let:
		value, cost1 := b.expr(x.Value, top, false)
		b.bind(top, 1)
		rest, cost2 := b.expr(x.Body, top+1, tail)
		return func(r *fast, base int, c *closure) Value {
			v := value(r, base, c)
			r.stack[base+top] = v
			return rest(r, base, c)
		}, 1 + cost1 + cost2
	case *LetRec:
		captures := b.captures(x.Captures)
		n := len(x.Members)
		b.bind(top, n)
		rest, cost := b.expr(x.Body, top+n, tail)
		return func(r *fast, base int, c *closure) Value {
			copy(r.stack[base+top:], newClosure(x.Members, captures(r, base, c)).selves)
			return rest(r, base, c)
		}, 1 + int64(n+len(x.Captures)/8) + cost
	case *Fn:
		captures := b.captures(x.Captures)
		return func(r *fast, base int, c *closure) Value {
			return newClosure(x.Member, captures(r, base, c)).selves[0]
		}, 2 + int64(len(x.Captures)/8)
	case *Call:
		return b.call(x, top, tail)
	case *MakeTag:
		return b.tag(x, top)
	case *Match:
		return b.match(x, top, tail)
	case *Op:
		return b.op(x, top)
	}
	return func(*fast, int, *closure) Value { quit(); return nil }, 0
}

func (b *body) captures(indexes []int) func(*fast, int, *closure) []Value {
	if len(indexes) == 0 {
		return func(*fast, int, *closure) []Value { return nil }
	}
	places := make([]place, len(indexes))
	for i, index := range indexes {
		places[i] = *b.find(index)
	}
	return func(r *fast, base int, c *closure) []Value {
		vs := make([]Value, len(places))
		for i, p := range places {
			switch p.in {
			case inStack:
				vs[i] = r.stack[base+p.n]
			case inCaptures:
				vs[i] = c.captures[p.n]
			case inSelves:
				vs[i] = c.selves[p.n]
			}
		}
		return vs
	}
}

// parts compiles expressions so that the value of each can be put in the next slot from
// top on while the later ones run.
func (b *body) parts(es []Expr, top int) ([]code, int64) {
	parts := make([]code, len(es))
	total := int64(0)
	for i, e := range es {
		var cost int64
		parts[i], cost = b.expr(e, top+i, false)
		total += cost
	}
	b.slots = max(b.slots, top+len(es))
	return parts, total
}

func (b *body) call(x *Call, top int, tail bool) (code, int64) {
	f, cost1 := b.expr(x.Func, top, false)
	args, cost2 := b.parts(x.Args, top)
	n := len(args)
	cost := 1 + cost1 + cost2
	if tail {
		return func(r *fast, base int, c *closure) Value {
			next, ok := f(r, base, c).(*Function)
			if !ok {
				quit()
			}
			at := base + top
			for i, arg := range args {
				v := arg(r, base, c)
				r.stack[at+i] = v
			}
			copy(r.stack[base:], r.stack[at:at+n])
			r.next, r.nextArgs = next, n
			return nil
		}, cost
	}
	return func(r *fast, base int, c *closure) Value {
		v := f(r, base, c)
		at := base + top
		for i, arg := range args {
			v := arg(r, base, c)
			r.stack[at+i] = v
		}
		return r.invoke(v, at, n)
	}, cost
}

func (b *body) tag(x *MakeTag, top int) (code, int64) {
	tag := x.Tag
	if len(x.Fields) == 0 {
		v := Tag(tag)
		return func(*fast, int, *closure) Value { return v }, 2
	}
	fields, cost := b.parts(x.Fields, top)
	cost += 2
	// A value and its fields in one piece take half as long to make.
	switch len(fields) {
	case 1:
		first := fields[0]
		return func(r *fast, base int, c *closure) Value {
			v := &struct {
				Tagged
				fields [1]Value
			}{}
			v.fields[0] = first(r, base, c)
			v.Tagged = Tagged{tag, v.fields[:]}
			return &v.Tagged
		}, cost
	case 2:
		first, second := fields[0], fields[1]
		return func(r *fast, base int, c *closure) Value {
			v := &struct {
				Tagged
				fields [2]Value
			}{}
			v.fields[0] = first(r, base, c)
			v.fields[1] = second(r, base, c)
			v.Tagged = Tagged{tag, v.fields[:]}
			return &v.Tagged
		}, cost
	}
	return func(r *fast, base int, c *closure) Value {
		vs := make([]Value, len(fields))
		for i, field := range fields {
			vs[i] = field(r, base, c)
		}
		return &Tagged{tag, vs}
	}, cost
}

// arm is one case of a match. Only one of run and flag is set.
type arm struct {
	number *big.Int // or nil for a tag
	tag    uint32
	fields int
	used   []int // the fields its body reads
	run    code
	flag   flagCode
	cost   int64
}

// arms compiles the cases of a match, and last its fallback, if there is one.
func (b *body) arms(x *Match, top int, tail, flags bool) (arms []arm, other *arm) {
	add := func(a arm, e Expr) arm {
		if flags {
			a.flag, a.cost = b.flag(e, top+a.fields)
		} else {
			a.run, a.cost = b.expr(e, top+a.fields, tail)
		}
		a.cost += int64(a.fields / 8)
		return a
	}
	for _, c := range x.Cases {
		a := arm{tag: c.Tag, fields: c.Fields}
		if c.Number != nil {
			a = arm{number: c.Number.Int}
		}
		vars := len(b.env)
		b.bind(top, a.fields)
		a = add(a, c.Body)
		for i, p := range b.env[vars : vars+a.fields] {
			if p.used {
				a.used = append(a.used, i)
			}
		}
		b.env = b.env[:vars]
		arms = append(arms, a)
	}
	if x.Else != nil {
		a := add(arm{}, x.Else)
		other = &a
	}
	return arms, other
}

// choose finds the case for v, charges for it and puts its fields in place.
func (r *fast) choose(arms []arm, other *arm, v Value, at int) *arm {
	switch v := v.(type) {
	case *Tagged:
		for i := range arms {
			a := &arms[i]
			if a.tag == v.Tag && a.fields == len(v.Fields) && a.number == nil {
				for _, i := range a.used {
					r.stack[at+i] = v.Fields[i]
				}
				r.charge(a.cost)
				return a
			}
		}
	case Number:
		for i := range arms {
			a := &arms[i]
			if a.number != nil && a.number.Cmp(v.Int) == 0 {
				r.charge(a.cost)
				return a
			}
		}
	}
	return r.orElse(other)
}

// chooseFlag is choose for a tag without fields.
func (r *fast) chooseFlag(arms []arm, other *arm, tag uint32) *arm {
	for i := range arms {
		a := &arms[i]
		if a.tag == tag && a.fields == 0 && a.number == nil {
			r.charge(a.cost)
			return a
		}
	}
	return r.orElse(other)
}

func (r *fast) orElse(other *arm) *arm {
	if other == nil {
		quit()
	}
	r.charge(other.cost)
	return other
}

func (b *body) match(x *Match, top int, tail bool) (code, int64) {
	if isFlag(x.Subject) {
		subject, cost := b.flag(x.Subject, top)
		arms, other := b.arms(x, top, tail, false)
		return func(r *fast, base int, c *closure) Value {
			return r.chooseFlag(arms, other, subject(r, base, c)).run(r, base, c)
		}, 1 + cost
	}
	subject, cost := b.expr(x.Subject, top, false)
	arms, other := b.arms(x, top, tail, false)
	return func(r *fast, base int, c *closure) Value {
		return r.choose(arms, other, subject(r, base, c), base+top).run(r, base, c)
	}, 1 + cost
}

// isFlag says whether e can only give a tag without fields, as a test does. There is no
// need to make a value for one that is matched at once.
func isFlag(e Expr) bool {
	switch x := e.(type) {
	case *MakeTag:
		return len(x.Fields) == 0
	case *Op:
		return x.Code == opCmp || x.Code == opEqual
	case *Match:
		for _, c := range x.Cases {
			if !isFlag(c.Body) {
				return false
			}
		}
		return x.Else == nil || isFlag(x.Else)
	}
	return false
}

// flag compiles an expression that isFlag is true of.
func (b *body) flag(e Expr, top int) (flagCode, int64) {
	b.depth++
	b.deepest = max(b.deepest, b.depth)
	defer func() { b.depth-- }()
	switch x := e.(type) {
	case *MakeTag:
		tag := x.Tag
		return func(*fast, int, *closure) uint32 { return tag }, 2
	case *Op:
		parts, cost := b.parts(x.Args, top)
		first, second, ordered := parts[0], parts[1], x.Code == opCmp
		return func(r *fast, base int, c *closure) uint32 {
			v := first(r, base, c)
			d := r.order(v, second(r, base, c), ordered)
			if ordered {
				return uint32(d + 1)
			}
			if d == 0 {
				return 1
			}
			return 0
		}, 2 + cost
	}
	x := e.(*Match)
	if isFlag(x.Subject) {
		subject, cost := b.flag(x.Subject, top)
		arms, other := b.arms(x, top, false, true)
		return func(r *fast, base int, c *closure) uint32 {
			return r.chooseFlag(arms, other, subject(r, base, c)).flag(r, base, c)
		}, 1 + cost
	}
	subject, cost := b.expr(x.Subject, top, false)
	arms, other := b.arms(x, top, false, true)
	return func(r *fast, base int, c *closure) uint32 {
		return r.choose(arms, other, subject(r, base, c), base+top).flag(r, base, c)
	}, 1 + cost
}

// order compares as compare does, with a shorter way for small numbers.
func (r *fast) order(v, w Value, ordered bool) int {
	if a, ok := v.(Number); ok {
		if b, ok := w.(Number); ok && a.Int.IsInt64() && b.Int.IsInt64() {
			x, y := a.Int.Int64(), b.Int.Int64()
			if x == 0 || y == 0 {
				r.charge(1)
			} else {
				r.charge(2)
			}
			switch {
			case x < y:
				return -1
			case x > y:
				return 1
			}
			return 0
		}
	}
	d, err := r.compare(v, w, ordered)
	if err != nil {
		quit()
	}
	return d
}

func (b *body) op(x *Op, top int) (code, int64) {
	switch x.Code {
	case opCmp:
		order, cost := b.flag(x, top)
		return func(r *fast, base int, c *closure) Value { return orders[order(r, base, c)] }, cost
	case opEqual:
		equal, cost := b.flag(x, top)
		return func(r *fast, base int, c *closure) Value { return truths[equal(r, base, c)] }, cost
	case opGet:
		if l, ok := x.Args[0].(*Lit); ok {
			if box, ok := l.Value.(Box); ok {
				return getAlways(box), 3
			}
		}
	}
	parts, cost := b.parts(x.Args, top)
	cost += 2
	if x.Code == opAttempt {
		return func(r *fast, base int, c *closure) Value {
			budget := parts[0](r, base, c)
			return r.try(budget, parts[1](r, base, c), base+top)
		}, cost
	}
	op, n := ops[x.Code].run, len(parts)
	general := func(r *fast, at int) Value {
		v, err := op(&r.run, r.stack[at:at+n:at+n])
		if err != nil {
			quit()
		}
		return v
	}
	if x.Code <= opRem {
		op, first, second := x.Code, parts[0], parts[1]
		return func(r *fast, base int, c *closure) Value {
			v := first(r, base, c)
			r.stack[base+top] = v
			w := second(r, base, c)
			if a, ok := v.(Number); ok {
				if b, ok := w.(Number); ok && a.Int.IsInt64() && b.Int.IsInt64() {
					x, y := a.Int.Int64(), b.Int.Int64()
					if z, ok := calculate(op, x, y); ok {
						if x|y != 0 {
							r.charge(1)
						}
						return number(z)
					}
				}
			}
			r.stack[base+top+1] = w
			return general(r, base+top)
		}, cost
	}
	return func(r *fast, base int, c *closure) Value {
		at := base + top
		for i, part := range parts {
			v := part(r, base, c)
			r.stack[at+i] = v
		}
		return general(r, at)
	}, cost
}

// getAlways reads one box, which is how code refers to other definitions. It holds on to
// the value, so what is kept this way is never more than the code in use refers to.
func getAlways(box Box) code {
	var v Value
	var cost int64
	return func(r *fast, _ int, _ *closure) Value {
		if v == nil {
			c, err := r.ev.box(box.Hash)
			if err != nil {
				quit()
			}
			v, cost = c.value, int64(c.size+63)/64
		}
		r.charge(cost)
		return v
	}
}

func (r *fast) try(budget, f Value, at int) Value {
	n, ok := budget.(Number)
	if !ok {
		quit()
	}
	outer := r.limit
	r.limit = min(outer, r.ownLimit(n))
	r.stack[at] = unit
	v := r.invoke(f, at, 1)
	r.limit = outer
	return Tag(0, v)
}

// calculate works out one of the first five operations, if the numbers are small and it
// is simple. Each then costs 1, or nothing if both are 0.
func calculate(op OpCode, x, y int64) (int64, bool) {
	switch op {
	case opAdd:
		z := x + y
		return z, (x^z)&(y^z) >= 0 && z != math.MinInt64
	case opSub:
		z := x - y
		return z, (x^y)&(x^z) >= 0 && z != math.MinInt64
	case opMul:
		if x == math.MinInt64 || y == math.MinInt64 {
			return 0, false
		}
		hi, lo := bits.Mul64(uint64(max(x, -x)), uint64(max(y, -y)))
		return x * y, hi == 0 && lo <= math.MaxInt64
	case opDiv:
		if x >= 0 && y > 0 {
			return x / y, true
		}
	case opRem:
		if x >= 0 && y > 0 {
			return x % y, true
		}
	}
	return 0, false
}

// number makes a Number in one piece. n is never the smallest int64.
func number(n int64) Value {
	if n >= 0 && n < int64(len(small)) {
		return small[n]
	}
	v := &struct {
		big.Int
		word [1]big.Word
	}{}
	v.word[0] = big.Word(max(n, -n))
	v.Int.SetBits(v.word[:])
	if n < 0 {
		v.Int.Neg(&v.Int)
	}
	return Number{&v.Int}
}

package core

import (
	"container/list"
	"fmt"
	"math"
)

// Reason says why a program halted.
type Reason int64

// Version names the rules in docs/core.md. A change to any of them, even to what an
// operation costs, makes a new one, as the same program may then give another result.
const Version = 2

const (
	OutOfBudget Reason = iota
	NoCase
	WrongKind
	BadValue
)

func (r Reason) String() string {
	return [...]string{"budget passed", "no case fits", "wrong kind of value", "impossible value"}[r]
}

// Halt is the error for a program that stopped. Every machine halts at the same
// point, unlike any other error, which means this machine is broken.
type Halt struct{ Reason Reason }

func (h *Halt) Error() string { return "halted: " + h.Reason.String() }

// Evaluator runs core programs and remembers the boxes they make. Functions keep notes
// for fast.go, so two evaluators may not run the same ones at once.
type Evaluator struct {
	// Load finds the saved form of a box made in an earlier run. It may be nil.
	Load func(Hash) ([]byte, error)
	// New holds the saved form of every box made since it was last cleared.
	New map[Hash][]byte
	// CacheLimit bounds the saved size of the boxes kept in memory. 0 is no limit.
	CacheLimit int
	// Plain leaves fast.go out. It is slower and makes no other difference.
	Plain bool
	// Eager remembers even calls that are too cheap for it to pay, as tests need. It
	// makes no other difference.
	Eager bool

	stack     []Value                // for fast.go
	memo      memo                   // for fast.go
	cache     map[Hash]*list.Element // of *cached
	recent    list.List              // the most recently used first
	cacheSize int
}

// CacheSize is the saved size of the boxes in memory.
func (ev *Evaluator) CacheSize() int { return ev.cacheSize }

type cached struct {
	hash  Hash
	value Value
	size  int
}

// Eval works out a closed expression. It returns the cost even when it fails.
func (ev *Evaluator) Eval(e Expr, budget int64) (Value, int64, error) {
	if err := Check(e, 0); err != nil {
		return nil, 0, err
	}
	if !ev.Plain {
		if v, cost, ok := ev.fastEval(e, budget); ok {
			return v, cost, nil
		}
	}
	r := &run{ev: ev, limit: max(budget, 0)}
	return r.loop(e, nil)
}

// Apply calls a function value.
func (ev *Evaluator) Apply(f Value, args []Value, budget int64) (Value, int64, error) {
	env := append([]Value{f}, args...)
	call := &Call{Func: &Var{len(args)}}
	for i := range args {
		call.Args = append(call.Args, &Var{len(args) - 1 - i})
	}
	if err := Check(call, len(env)); err != nil {
		return nil, 0, err
	}
	if !ev.Plain {
		if v, cost, ok := ev.fastApply(f, args, budget); ok {
			return v, cost, nil
		}
	}
	r := &run{ev: ev, limit: max(budget, 0)}
	return r.loop(call, env)
}

// run is one evaluation. It keeps its own stack of frames so that deep recursion
// is bounded by the budget and never by the Go stack.
type run struct {
	ev     *Evaluator
	used   int64
	limit  int64 // the tightest budget in force, as a value of used
	puts   int   // boxes made so far
	moved  int64 // bytes read or copied so far
	frames []frame
	parts  []Value // parts worked out so far, for every frame in turn
}

// frame is what to do with the next value worked out.
type frame struct {
	expr Expr    // Let, Match, Call, MakeTag or Op; nil for the two below
	env  []Value // variables, oldest first
	base int     // where the parts of expr begin

	args       []Value // arguments still to be applied to the next value
	attempt    bool    // a running attempt
	ownLimit   int64   // the attempt's own budget, as a value of used
	outerLimit int64   // the limit to restore after the attempt
}

// spend charges for work, or halts if the budget cannot cover it.
func (r *run) spend(n int64) error {
	if n > r.limit-r.used {
		return &Halt{OutOfBudget}
	}
	r.used += n
	return nil
}

// spendBytes charges one unit per 64 bytes, rounded up.
func (r *run) spendBytes(n int64) error {
	r.moved += n
	units := n / 64
	if n%64 != 0 {
		units++
	}
	return r.spend(units)
}

func (r *run) loop(e Expr, env []Value) (Value, int64, error) {
	for {
		v, err := r.eval(e, env)
		// Hand the value back through the frames until one gives more to evaluate.
		for {
			if err != nil {
				if v, err = r.caught(err); err != nil {
					return nil, r.used, err
				}
			}
			if len(r.frames) == 0 {
				return v, r.used, nil
			}
			e, env, v, err = r.resume(v)
			if err == nil && e != nil {
				break
			}
		}
	}
}

// caught unwinds to the attempt that handles err and gives its Err result. When a
// budget is passed that is the attempt with the tightest budget, so one app can
// never use up more than its own share.
func (r *run) caught(err error) (Value, error) {
	halt, ok := err.(*Halt)
	if !ok {
		return nil, err
	}
	overBudget := halt.Reason == OutOfBudget
	if overBudget {
		r.used = r.limit
	}
	for i := len(r.frames) - 1; i >= 0; i-- {
		f := r.frames[i]
		if !f.attempt || overBudget && f.ownLimit > r.limit {
			continue
		}
		r.limit = f.outerLimit
		r.drop(f.base)
		clear(r.frames[i:])
		r.frames = r.frames[:i]
		return Tag(1, Int(int64(halt.Reason))), nil
	}
	return nil, err
}

func at(env []Value, index int) Value { return env[len(env)-1-index] }

// bind adds variables. Two expressions in the same body may write to the same
// spare space, but only one after the other, once nothing can read the first's.
func bind(env []Value, vs ...Value) []Value { return append(env, vs...) }

// drop forgets the parts from base on.
func (r *run) drop(base int) {
	clear(r.parts[base:])
	r.parts = r.parts[:base]
}

// simple gives the value of an expression that has no parts, and charges for it.
func (r *run) simple(e Expr, env []Value) (Value, bool, error) {
	switch x := e.(type) {
	case *Var:
		return at(env, x.Index), true, r.spend(1)
	case *Lit:
		return x.Value, true, r.spend(1)
	}
	return nil, false, nil
}

// gather works out parts for as long as they are simple. This only saves pushing a
// frame for each. It gives how many it did.
func (r *run) gather(es []Expr, env []Value) (int, error) {
	for i, e := range es {
		v, ok, err := r.simple(e, env)
		if err != nil {
			return i, err
		}
		if !ok {
			return i, nil
		}
		r.parts = append(r.parts, v)
	}
	return len(es), nil
}

// eval works on e until it has a value, pushing a frame for each part it enters.
func (r *run) eval(e Expr, env []Value) (Value, error) {
	for {
		if err := r.spend(1); err != nil {
			return nil, err
		}
		var v Value
		var err error
		switch x := e.(type) {
		case *Lit:
			return x.Value, nil
		case *Var:
			return at(env, x.Index), nil
		case *Let:
			v, ok, err := r.simple(x.Value, env)
			if err != nil {
				return nil, err
			}
			if ok {
				e, env = x.Body, bind(env, v)
				continue
			}
			r.frames = append(r.frames, frame{expr: x, env: env})
			e = x.Value
			continue
		case *Match:
			v, ok, err := r.simple(x.Subject, env)
			if err != nil {
				return nil, err
			}
			if ok {
				if e, env, err = r.choose(x, env, v); err != nil {
					return nil, err
				}
				continue
			}
			r.frames = append(r.frames, frame{expr: x, env: env})
			e = x.Subject
			continue
		case *LetRec:
			if err := r.spend(int64(len(x.Members) + len(x.Captures)/8)); err != nil {
				return nil, err
			}
			c := newClosure(x.Members, capture(env, x.Captures))
			env = bind(env, c.selves...)
			e = x.Body
			continue
		case *Fn:
			if err := r.spend(int64(1 + len(x.Captures)/8)); err != nil {
				return nil, err
			}
			return newClosure(x.Member, capture(env, x.Captures)).selves[0], nil
		case *Call:
			base := len(r.parts)
			f, ok, err := r.simple(x.Func, env)
			if err != nil {
				return nil, err
			}
			if !ok {
				r.frames = append(r.frames, frame{expr: x, env: env, base: base})
				e = x.Func
				continue
			}
			r.parts = append(r.parts, f)
			e, env, v, err = r.more(x, x.Args, env, base, false)
			if err != nil || e == nil {
				return v, err
			}
			continue
		case *MakeTag:
			e, env, v, err = r.more(x, x.Fields, env, len(r.parts), false)
		case *Op:
			e, env, v, err = r.more(x, x.Args, env, len(r.parts), false)
		default:
			return nil, fmt.Errorf("core: unknown expression %T", e)
		}
		if err != nil || e == nil {
			return v, err
		}
	}
}

// more goes on with the parts of e that are left. If one is not simple, e needs a
// frame, which it has already if framed is set. Otherwise e is finished.
func (r *run) more(e Expr, left []Expr, env []Value, base int, framed bool) (Expr, []Value, Value, error) {
	n, err := r.gather(left, env)
	if err != nil {
		return nil, nil, nil, err
	}
	if n < len(left) {
		if !framed {
			r.frames = append(r.frames, frame{expr: e, env: env, base: base})
		}
		return left[n], env, nil, nil
	}
	if framed {
		r.pop()
	}
	return r.finish(e, base)
}

// finish does what e says with its parts, which are all there.
func (r *run) finish(e Expr, base int) (Expr, []Value, Value, error) {
	parts := r.parts[base:]
	defer r.drop(base)
	switch x := e.(type) {
	case *Call:
		return r.apply(parts[0], parts[1:])
	case *MakeTag:
		if err := r.spend(1); err != nil {
			return nil, nil, nil, err
		}
		return nil, nil, &Tagged{x.Tag, append([]Value(nil), parts...)}, nil
	case *Op:
		if err := r.spend(1); err != nil {
			return nil, nil, nil, err
		}
		if x.Code == opAttempt {
			return r.attempt(parts[0], parts[1], base)
		}
		v, err := ops[x.Code].run(r, parts)
		return nil, nil, v, err
	}
	return nil, nil, nil, fmt.Errorf("core: unknown frame %T", e)
}

func (r *run) pop() {
	top := len(r.frames) - 1
	r.frames[top] = frame{}
	r.frames = r.frames[:top]
}

func capture(env []Value, indexes []int) []Value {
	vs := make([]Value, len(indexes))
	for i, index := range indexes {
		vs[i] = at(env, index)
	}
	return vs
}

// resume gives v to the top frame. The result is either an expression to work
// out next, or, if that is nil, a value.
func (r *run) resume(v Value) (Expr, []Value, Value, error) {
	f := r.frames[len(r.frames)-1]
	switch x := f.expr.(type) {
	case nil:
		r.pop()
		if f.attempt {
			r.limit = f.outerLimit
			return nil, nil, Tag(0, v), nil
		}
		return r.apply(v, f.args)
	case *Let:
		r.pop()
		return x.Body, bind(f.env, v), nil, nil
	case *Match:
		r.pop()
		e, env, err := r.choose(x, f.env, v)
		return e, env, nil, err
	case *Call:
		r.parts = append(r.parts, v)
		return r.more(x, x.Args[len(r.parts)-f.base-1:], f.env, f.base, true)
	case *MakeTag:
		r.parts = append(r.parts, v)
		return r.more(x, x.Fields[len(r.parts)-f.base:], f.env, f.base, true)
	case *Op:
		r.parts = append(r.parts, v)
		return r.more(x, x.Args[len(r.parts)-f.base:], f.env, f.base, true)
	}
	return nil, nil, nil, fmt.Errorf("core: unknown frame %T", f.expr)
}

// choose picks the case for a value. Like every copy of many values at once, taking
// its fields costs 1 for each 8.
func (r *run) choose(m *Match, env []Value, v Value) (Expr, []Value, error) {
	switch v := v.(type) {
	case *Tagged:
		for _, c := range m.Cases {
			if c.Number == nil && c.Tag == v.Tag && c.Fields == len(v.Fields) {
				if err := r.spend(int64(len(v.Fields) / 8)); err != nil {
					return nil, nil, err
				}
				return c.Body, bind(env, v.Fields...), nil
			}
		}
	case Number:
		for _, c := range m.Cases {
			if c.Number != nil && c.Number.Int.Cmp(v.Int) == 0 {
				return c.Body, env, nil
			}
		}
	}
	if m.Else != nil {
		return m.Else, env, nil
	}
	return nil, nil, &Halt{NoCase}
}

// apply enters a function's body, or makes a function that waits for the rest of
// its arguments. It pushes a frame only when there are arguments left over. It does
// not keep args itself.
func (r *run) apply(v Value, args []Value) (Expr, []Value, Value, error) {
	f, ok := v.(*Function)
	if !ok {
		return nil, nil, nil, &Halt{WrongKind}
	}
	missing := f.missing()
	if len(args) < missing {
		if err := r.spend(int64(1 + len(f.applied)/8)); err != nil {
			return nil, nil, nil, err
		}
		applied := append(f.applied[:len(f.applied):len(f.applied)], args...)
		return nil, nil, &Function{f.closure, f.index, applied}, nil
	}
	if len(args) > missing {
		r.frames = append(r.frames, frame{args: append([]Value(nil), args[missing:]...)})
		args = args[:missing]
	}
	c := f.closure
	if err := r.spend(int64(len(c.captures)+len(c.selves)+len(f.applied)) / 8); err != nil {
		return nil, nil, nil, err
	}
	env := make([]Value, 0, len(c.captures)+len(c.selves)+f.member().Args+4)
	env = append(env, c.captures...)
	env = append(env, c.selves...)
	env = append(env, f.applied...)
	env = append(env, args...)
	return f.member().Body, env, nil, nil
}

func (r *run) attempt(budget, f Value, base int) (Expr, []Value, Value, error) {
	n, ok := budget.(Number)
	if _, isFunction := f.(*Function); !ok || !isFunction {
		return nil, nil, nil, &Halt{WrongKind}
	}
	own := r.ownLimit(n)
	r.frames = append(r.frames, frame{attempt: true, base: base, ownLimit: own, outerLimit: r.limit})
	r.limit = min(r.limit, own)
	return r.apply(f, []Value{unit})
}

// ownLimit is what used may come to in an attempt that gets n.
func (r *run) ownLimit(n Number) int64 {
	if n.Int.Sign() < 0 {
		return r.used
	}
	if n.Int.IsInt64() && n.Int.Int64() < math.MaxInt64-r.used {
		return r.used + n.Int.Int64()
	}
	return math.MaxInt64
}

func (r *run) put(v Value) (Value, error) {
	// Never build more than the budget can pay for.
	room := r.limit - r.used
	limit := math.MaxInt
	if room < math.MaxInt/64 {
		limit = int(room * 64)
	}
	data, err := encodeUpTo(v, limit)
	if err != nil {
		return nil, &Halt{OutOfBudget}
	}
	if err := r.spendBytes(int64(len(data))); err != nil {
		return nil, err
	}
	hash := HashOf(data)
	r.puts++
	// Being in the cache does not mean a box was saved: its step may have failed.
	if r.ev.New == nil {
		r.ev.New = map[Hash][]byte{}
	}
	r.ev.New[hash] = data
	r.ev.remember(hash, v, len(data))
	return Box{hash}, nil
}

func (r *run) get(b Box) (Value, error) {
	c, err := r.ev.box(b.Hash)
	if err != nil {
		return nil, err
	}
	return c.value, r.spendBytes(int64(c.size))
}

// Open reads a box, outside of any program.
func (ev *Evaluator) Open(h Hash) (Value, error) {
	c, err := ev.box(h)
	if err != nil {
		return nil, err
	}
	return c.value, nil
}

func (ev *Evaluator) box(h Hash) (*cached, error) {
	if e, ok := ev.cache[h]; ok {
		ev.recent.MoveToFront(e)
		return e.Value.(*cached), nil
	}
	data, ok := ev.New[h]
	if !ok {
		if ev.Load == nil {
			return nil, fmt.Errorf("box %x is not in the store", h)
		}
		var err error
		if data, err = ev.Load(h); err != nil {
			return nil, fmt.Errorf("loading box %x: %w", h, err)
		}
		if HashOf(data) != h {
			return nil, fmt.Errorf("box %x is damaged in the store", h)
		}
	}
	v, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("box %x: %w", h, err)
	}
	return ev.remember(h, v, len(data)), nil
}

func (ev *Evaluator) remember(h Hash, v Value, size int) *cached {
	if e, ok := ev.cache[h]; ok {
		ev.recent.MoveToFront(e)
		return e.Value.(*cached)
	}
	if ev.cache == nil {
		ev.cache = map[Hash]*list.Element{}
	}
	c := &cached{h, v, size}
	ev.cache[h] = ev.recent.PushFront(c)
	ev.cacheSize += size
	for ev.CacheLimit > 0 && ev.cacheSize > ev.CacheLimit && ev.recent.Len() > 1 {
		old := ev.recent.Remove(ev.recent.Back()).(*cached)
		delete(ev.cache, old.hash)
		ev.cacheSize -= old.size
	}
	return c
}

package core

import (
	"container/list"
	"fmt"
	"math"
)

// Reason says why a program halted.
type Reason int64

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

// Evaluator runs core programs and remembers the boxes they make.
type Evaluator struct {
	// Load finds the saved form of a box made in an earlier run. It may be nil.
	Load func(Hash) ([]byte, error)
	// New holds the saved form of every box made since it was last cleared.
	New map[Hash][]byte
	// CacheLimit bounds the saved size of the boxes kept in memory. 0 is no limit.
	CacheLimit int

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
	r := &run{ev: ev, limit: max(budget, 0)}
	return r.loop(call, env)
}

// run is one evaluation. It keeps its own stack of frames so that deep recursion
// is bounded by the budget and never by the Go stack.
type run struct {
	ev     *Evaluator
	used   int64
	limit  int64 // the tightest budget in force, as a value of used
	frames []frame
}

// frame is what to do with the next value worked out.
type frame struct {
	expr Expr    // Let, Match, Call, MakeTag or Op; nil for the two below
	env  []Value // variables, oldest first
	done []Value // parts of expr worked out so far

	attempt    bool  // a running attempt; done is unused
	ownLimit   int64 // the attempt's own budget, as a value of used
	outerLimit int64 // the limit to restore after the attempt
	// With expr nil and attempt false, done holds arguments still to be applied.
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

// eval works on e until it has a value, pushing a frame for each part it enters.
func (r *run) eval(e Expr, env []Value) (Value, error) {
	for {
		if err := r.spend(1); err != nil {
			return nil, err
		}
		switch x := e.(type) {
		case *Lit:
			return x.Value, nil
		case *Var:
			return at(env, x.Index), nil
		case *Let:
			r.frames = append(r.frames, frame{expr: x, env: env})
			e = x.Value
		case *Match:
			r.frames = append(r.frames, frame{expr: x, env: env})
			e = x.Subject
		case *LetRec:
			if err := r.spend(int64(len(x.Members))); err != nil {
				return nil, err
			}
			c := newClosure(x.Members, capture(env, x.Captures))
			env = bind(env, c.selves...)
			e = x.Body
		case *Fn:
			if err := r.spend(1); err != nil {
				return nil, err
			}
			return newClosure(x.Member, capture(env, x.Captures)).selves[0], nil
		case *Call:
			r.frames = append(r.frames, frame{expr: x, env: env, done: make([]Value, 0, len(x.Args)+1)})
			e = x.Func
		case *MakeTag:
			if len(x.Fields) == 0 {
				if err := r.spend(1); err != nil {
					return nil, err
				}
				return &Tagged{Tag: x.Tag}, nil
			}
			r.frames = append(r.frames, frame{expr: x, env: env, done: make([]Value, 0, len(x.Fields))})
			e = x.Fields[0]
		case *Op: // every operation takes at least one argument
			r.frames = append(r.frames, frame{expr: x, env: env, done: make([]Value, 0, len(x.Args))})
			e = x.Args[0]
		default:
			return nil, fmt.Errorf("core: unknown expression %T", e)
		}
	}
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
	top := len(r.frames) - 1
	f := &r.frames[top]
	pop := func() {
		r.frames[top] = frame{}
		r.frames = r.frames[:top]
	}
	switch x := f.expr.(type) {
	case nil:
		if f.attempt {
			r.limit = f.outerLimit
			pop()
			return nil, nil, Tag(0, v), nil
		}
		args := f.done
		pop()
		return r.apply(v, args)
	case *Let:
		env := f.env
		pop()
		return x.Body, bind(env, v), nil, nil
	case *Match:
		env := f.env
		pop()
		return choose(x, env, v)
	case *Call:
		f.done = append(f.done, v)
		if n := len(f.done); n <= len(x.Args) {
			return x.Args[n-1], f.env, nil, nil
		}
		done := f.done
		pop()
		return r.apply(done[0], done[1:])
	case *MakeTag:
		f.done = append(f.done, v)
		if n := len(f.done); n < len(x.Fields) {
			return x.Fields[n], f.env, nil, nil
		}
		done := f.done
		pop()
		return nil, nil, &Tagged{x.Tag, done}, r.spend(1)
	case *Op:
		f.done = append(f.done, v)
		if n := len(f.done); n < len(x.Args) {
			return x.Args[n], f.env, nil, nil
		}
		done := f.done
		pop()
		if err := r.spend(1); err != nil {
			return nil, nil, nil, err
		}
		if x.Code == opAttempt {
			return r.attempt(done[0], done[1])
		}
		v, err := ops[x.Code].run(r, done)
		return nil, nil, v, err
	}
	return nil, nil, nil, fmt.Errorf("core: unknown frame %T", f.expr)
}

func choose(m *Match, env []Value, v Value) (Expr, []Value, Value, error) {
	switch v := v.(type) {
	case *Tagged:
		for _, c := range m.Cases {
			if c.Number == nil && c.Tag == v.Tag && c.Fields == len(v.Fields) {
				return c.Body, bind(env, v.Fields...), nil, nil
			}
		}
	case Number:
		for _, c := range m.Cases {
			if c.Number != nil && c.Number.Int.Cmp(v.Int) == 0 {
				return c.Body, env, nil, nil
			}
		}
	}
	if m.Else != nil {
		return m.Else, env, nil, nil
	}
	return nil, nil, nil, &Halt{NoCase}
}

// apply enters a function's body, or makes a function that waits for the rest of
// its arguments. It pushes a frame only when there are arguments left over.
func (r *run) apply(v Value, args []Value) (Expr, []Value, Value, error) {
	f, ok := v.(*Function)
	if !ok {
		return nil, nil, nil, &Halt{WrongKind}
	}
	missing := f.missing()
	if len(args) < missing {
		applied := append(f.applied[:len(f.applied):len(f.applied)], args...)
		return nil, nil, &Function{f.closure, f.index, applied}, r.spend(1)
	}
	if len(args) > missing {
		r.frames = append(r.frames, frame{done: args[missing:]})
		args = args[:missing]
	}
	c := f.closure
	env := make([]Value, 0, len(c.captures)+len(c.selves)+f.member().Args+4)
	env = append(env, c.captures...)
	env = append(env, c.selves...)
	env = append(env, f.applied...)
	env = append(env, args...)
	return f.member().Body, env, nil, nil
}

func (r *run) attempt(budget, f Value) (Expr, []Value, Value, error) {
	n, ok := budget.(Number)
	if _, isFunction := f.(*Function); !ok || !isFunction {
		return nil, nil, nil, &Halt{WrongKind}
	}
	own := int64(math.MaxInt64)
	if n.Int.Sign() < 0 {
		own = r.used
	} else if n.Int.IsInt64() && n.Int.Int64() < math.MaxInt64-r.used {
		own = r.used + n.Int.Int64()
	}
	r.frames = append(r.frames, frame{attempt: true, ownLimit: own, outerLimit: r.limit})
	r.limit = min(r.limit, own)
	return r.apply(f, []Value{unit})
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

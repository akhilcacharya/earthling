package core

// A function called with the same arguments always gives the same value, at the same
// cost. So the fast evaluator remembers some calls and does not run them again, such as
// those that show the rows of a list of which one has changed. The whole cost is still
// charged, so nobody can tell but by the clock.
//
// Two things keep this right. Only calls that finished are remembered, so how a program
// halts never depends on it. And a call that put something in a box is not remembered,
// as the box has to be made again for the evaluator to list it in New.
//
// Arguments count as the same if they are the same thing in memory, since comparing them
// in full could take longer than the call.

const (
	memoArgs = 3 // the most arguments of a function that is remembered
	memoText = 256

	// Calls cheaper than leastSaved are not worth remembering, and ones above mostSaved
	// may hold too much.
	leastSaved = 100
	mostSaved  = memoAge / 2

	// What was not used again for one to two of these units of work is forgotten. A
	// value can only be large if it took a lot of work to make, so this bounds the
	// memory. One unit can copy 64 bytes, though, so every memoBytesPerUnit bytes count
	// as one more.
	memoAge          = 2_000_000
	memoBytesPerUnit = 16
)

// memo is what an Evaluator remembers.
type memo struct {
	young, old map[memoKey]memoResult
	age        int64 // the work since old was young
	runs       int64 // evaluations so far
}

// ran notes the end of an evaluation. What it made can be held here as an argument, so
// its work counts too.
func (m *memo) ran(work int64) {
	m.runs++
	m.grow(work)
}

func (m *memo) grow(work int64) {
	if m.age += work; m.age > memoAge {
		m.young, m.old, m.age = nil, m.young, 0
	}
}

type memoKey struct {
	member *Member
	args   [memoArgs]memoArg
}

// memoArg stands for a value: what it is, or where.
type memoArg struct {
	kind memoKind
	n    int64
	text string
	at   any // a pointer
}

type memoKind uint8

const (
	memoNumber memoKind = iota + 1
	memoBytes
	memoTag
	memoPointer
)

type memoResult struct {
	value Value
	cost  int64
	work  int64 // as counted for memoAge
}

// noted is a call that is being run and may be remembered once it is done.
type noted struct {
	key   memoKey
	start int64  // r.used before it
	moved int64  // r.moved before it
	puts  int    // r.puts before it
	outer *noted // one that ends when this does, as this is its tail call
}

// note begins a call that was looked up in vain.
func (r *fast) note(key memoKey, outer *noted) *noted {
	return &noted{key, r.used, r.moved, r.puts, outer}
}

// done remembers what the noted calls gave.
func (r *fast) done(n *noted, v Value) {
	for ; n != nil; n = n.outer {
		if cost := r.used - n.start; r.puts == n.puts && (cost >= leastSaved || r.ev.Eager) && cost <= mostSaved {
			r.ev.memo.keep(n.key, memoResult{v, cost, cost + (r.moved-n.moved)/memoBytesPerUnit})
		}
	}
}

// habit is whether remembering the calls of one function has been of use.
type habit struct {
	tries, saved int64
	since        int64 // the run in which this trial began
	pause        int64 // no more trials for this many runs
	wait         int64 // the run in which the next one begins
}

const (
	trialRuns = 4
	mostTries = 4096
	// What looking a call up takes, as the work that takes as long.
	tryCost = 15
)

// wanted says whether to look up a call.
func (h *habit) wanted(run int64) bool {
	if run < h.wait {
		return false
	}
	if h.tries == 0 {
		h.since = run
	}
	h.tries++
	if h.tries < 64 || run < h.since+trialRuns && h.tries < mostTries {
		return true
	}
	useful := h.saved > h.tries*tryCost
	h.tries, h.saved = 0, 0
	if useful {
		h.pause = 0
		return true
	}
	h.pause = min(max(2*h.pause, 30), 2000)
	h.wait = run + h.pause
	return false
}

// memoKeyOf is false if the call cannot be remembered.
func memoKeyOf(m *Member, applied, args []Value) (key memoKey, ok bool) {
	key.member = m
	for i, v := range applied {
		if !key.args[i].set(v) {
			return key, false
		}
	}
	for i, v := range args {
		if !key.args[len(applied)+i].set(v) {
			return key, false
		}
	}
	return key, true
}

func (a *memoArg) set(v Value) bool {
	switch v := v.(type) {
	case Number:
		a.kind, a.n = memoNumber, v.Int.Int64()
		return v.Int.IsInt64()
	case Bytes:
		a.kind, a.text = memoBytes, string(v)
		return len(v) <= memoText
	case *Tagged:
		if len(v.Fields) == 0 {
			a.kind, a.n = memoTag, int64(v.Tag)
		} else {
			a.kind, a.at = memoPointer, v
		}
		return true
	case *Function:
		a.kind, a.at = memoPointer, v
		if len(v.closure.captures) == 0 && len(v.applied) == 0 {
			// It is made anew each time, but from the same code.
			a.at = &v.closure.members[v.index]
		}
		return true
	}
	return false
}

func (m *memo) find(key memoKey) (memoResult, bool) {
	if r, ok := m.young[key]; ok {
		return r, true
	}
	r, ok := m.old[key]
	if ok {
		m.keep(key, r)
	}
	return r, ok
}

func (m *memo) keep(key memoKey, r memoResult) {
	m.grow(r.work)
	if m.young == nil {
		m.young = map[memoKey]memoResult{}
	}
	m.young[key] = r
}

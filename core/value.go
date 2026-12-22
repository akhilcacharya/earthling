// Package core is the frozen part of Earthling: values, expressions, their saved
// form and the evaluator. docs/core.md is its specification.
package core

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"strings"
)

// Value is one of Number, Bytes, *Tagged, *Function or Box. Values never change
// once made.
type Value interface{ isValue() }

type Number struct{ Int *big.Int }

// Bytes holds its data in a Go string because strings cannot be modified.
type Bytes string

type Tagged struct {
	Tag    uint32
	Fields []Value
}

// Function is one member of a closure, with any arguments given so far.
type Function struct {
	closure *closure
	index   int
	applied []Value
}

// closure is a group of functions made together. selves holds the group's own
// functions so that calls need not rebuild them; it is never encoded.
type closure struct {
	members  []Member
	captures []Value
	selves   []Value
}

type Hash [sha256.Size]byte

type Box struct{ Hash Hash }

func (Number) isValue()    {}
func (Bytes) isValue()     {}
func (*Tagged) isValue()   {}
func (*Function) isValue() {}
func (Box) isValue()       {}

// small holds the numbers used most, so that they need not be made each time.
var small = func() (ns [1024]Number) {
	for i := range ns {
		ns[i] = Number{big.NewInt(int64(i))}
	}
	return ns
}()

func Int(n int64) Number {
	if n >= 0 && n < int64(len(small)) {
		return small[n]
	}
	return Number{big.NewInt(n)}
}

func Tag(tag uint32, fields ...Value) *Tagged { return &Tagged{tag, fields} }

func Bool(b bool) *Tagged {
	if b {
		return Tag(1)
	}
	return Tag(0)
}

var unit = Tag(0)

func newClosure(members []Member, captures []Value) *closure {
	if len(members) == 1 { // almost always, so make it in one piece
		one := &struct {
			c    closure
			f    Function
			self [1]Value
		}{}
		one.f.closure = &one.c
		one.self[0] = &one.f
		one.c = closure{members, captures, one.self[:]}
		return &one.c
	}
	c := &closure{members: members, captures: captures}
	c.selves = make([]Value, len(members))
	for i := range members {
		c.selves[i] = &Function{closure: c, index: i}
	}
	return c
}

func (f *Function) member() Member { return f.closure.members[f.index] }

// missing is how many more arguments f waits for.
func (f *Function) missing() int { return f.member().Args - len(f.applied) }

// numberSize is the length of the shortest big-endian form.
func numberSize(n Number) int { return (n.Int.BitLen() + 7) / 8 }

// Show writes a value for people. Deep values are cut short.
func Show(v Value) string {
	var b strings.Builder
	show(&b, v, 0)
	return b.String()
}

func show(b *strings.Builder, v Value, depth int) {
	switch v := v.(type) {
	case Number:
		b.WriteString(v.Int.String())
	case Bytes:
		fmt.Fprintf(b, "%q", string(v))
	case *Tagged:
		if depth > 100 {
			b.WriteString("...")
			return
		}
		fmt.Fprintf(b, "(tag %d", v.Tag)
		for _, f := range v.Fields {
			b.WriteByte(' ')
			show(b, f, depth+1)
		}
		b.WriteByte(')')
	case *Function:
		fmt.Fprintf(b, "<function waiting for %d>", v.missing())
	case Box:
		fmt.Fprintf(b, "<box %x>", v.Hash[:6])
	}
}

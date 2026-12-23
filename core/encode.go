package core

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/big"
)

var errTooLong = errors.New("saved form is too long")

// Encode gives the one saved form of a value.
func Encode(v Value) []byte {
	b, _ := encodeUpTo(v, math.MaxInt)
	return b
}

func HashOf(encoded []byte) Hash { return sha256.Sum256(encoded) }

// encodeUpTo stops once the result passes limit. Shared values can have a saved
// form far larger than their size in memory, so the evaluator needs a bound. It
// keeps its own stack because a long list nests as deep as it is long.
func encodeUpTo(v Value, limit int) ([]byte, error) {
	var b []byte
	todo := []Value{v}
	push := func(vs []Value) {
		for i := len(vs) - 1; i >= 0; i-- {
			todo = append(todo, vs[i])
		}
	}
	for len(todo) > 0 {
		v := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		switch v := v.(type) {
		case Number:
			b = appendNumber(b, v)
		case Bytes:
			b = appendCount(append(b, 1), len(v))
			if len(v) > limit-len(b) {
				return nil, errTooLong
			}
			b = append(b, v...)
		case *Tagged:
			b = binary.AppendUvarint(append(b, 2), uint64(v.Tag))
			b = appendCount(b, len(v.Fields))
			push(v.Fields)
		case *Function:
			b = appendMembers(append(b, 3), v.closure.members)
			b = appendCount(b, v.index)
			b = appendCount(b, len(v.closure.captures))
			b = appendCount(b, len(v.applied))
			push(v.applied)
			push(v.closure.captures)
		case Box:
			b = append(append(b, 4), v.Hash[:]...)
		}
		if len(b) > limit {
			return nil, errTooLong
		}
	}
	return b, nil
}

func appendCount(b []byte, n int) []byte { return binary.AppendUvarint(b, uint64(n)) }

func appendNumber(b []byte, n Number) []byte {
	sign := byte(0)
	if n.Int.Sign() < 0 {
		sign = 1
	}
	data := n.Int.Bytes()
	return append(appendCount(append(b, 0, sign), len(data)), data...)
}

func appendMembers(b []byte, members []Member) []byte {
	b = appendCount(b, len(members))
	for _, m := range members {
		b = appendExpr(appendCount(b, m.Args), m.Body)
	}
	return b
}

func appendIndexes(b []byte, indexes []int) []byte {
	b = appendCount(b, len(indexes))
	for _, i := range indexes {
		b = appendCount(b, i)
	}
	return b
}

func appendExprs(b []byte, es []Expr) []byte {
	b = appendCount(b, len(es))
	for _, e := range es {
		b = appendExpr(b, e)
	}
	return b
}

func appendExpr(b []byte, e Expr) []byte {
	switch e := e.(type) {
	case *Lit:
		return append(append(b, 0), Encode(e.Value)...)
	case *Var:
		return appendCount(append(b, 1), e.Index)
	case *Let:
		return appendExpr(appendExpr(append(b, 2), e.Value), e.Body)
	case *LetRec:
		b = appendIndexes(append(b, 3), e.Captures)
		return appendExpr(appendMembers(b, e.Members), e.Body)
	case *Fn:
		b = appendIndexes(append(b, 4), e.Captures)
		return appendExpr(appendCount(b, e.Member[0].Args), e.Member[0].Body)
	case *Call:
		return appendExprs(appendExpr(append(b, 5), e.Func), e.Args)
	case *MakeTag:
		return appendExprs(binary.AppendUvarint(append(b, 6), uint64(e.Tag)), e.Fields)
	case *Match:
		b = appendCount(appendExpr(append(b, 7), e.Subject), len(e.Cases))
		for _, c := range e.Cases {
			if c.Number != nil {
				b = appendNumber(append(b, 1), *c.Number)
			} else {
				b = binary.AppendUvarint(append(b, 0), uint64(c.Tag))
				b = appendCount(b, c.Fields)
			}
			b = appendExpr(b, c.Body)
		}
		if e.Else == nil {
			return append(b, 0)
		}
		return appendExpr(append(b, 1), e.Else)
	case *Op:
		return appendExprs(appendCount(append(b, 8), int(e.Code)), e.Args)
	}
	panic("core: unknown expression")
}

// Decode reads a saved form. It accepts only what Encode would write.
func Decode(data []byte) (v Value, err error) {
	d := &decoder{rest: data}
	defer func() {
		if r := recover(); r != nil {
			bad, ok := r.(decodeError)
			if !ok {
				panic(r)
			}
			v, err = nil, fmt.Errorf("bad saved form at byte %d: %s", len(data)-len(d.rest), string(bad))
		}
	}()
	v = d.value()
	if len(d.rest) > 0 {
		d.fail("extra bytes at the end")
	}
	return v, nil
}

type decodeError string

type decoder struct{ rest []byte }

func (d *decoder) fail(why string) { panic(decodeError(why)) }

func (d *decoder) take(n int) []byte {
	if n > len(d.rest) {
		d.fail("ends too soon")
	}
	b := d.rest[:n]
	d.rest = d.rest[n:]
	return b
}

func (d *decoder) byte() byte { return d.take(1)[0] }

func (d *decoder) count() int {
	n, size := binary.Uvarint(d.rest)
	if size <= 0 || n > math.MaxUint32 || (size > 1 && d.rest[size-1] == 0) {
		d.fail("bad count")
	}
	d.rest = d.rest[size:]
	return int(n)
}

// partial is a Tagged or Function still waiting for some of its parts.
type partial struct {
	want  int
	parts []Value
	build func([]Value) Value
}

func (d *decoder) value() Value {
	var stack []*partial
	for {
		v, p := d.head()
		if p != nil {
			stack = append(stack, p)
		} else {
			if len(stack) == 0 {
				return v
			}
			top := stack[len(stack)-1]
			top.parts = append(top.parts, v)
		}
		for {
			top := stack[len(stack)-1]
			if len(top.parts) < top.want {
				break
			}
			done := top.build(top.parts)
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return done
			}
			parent := stack[len(stack)-1]
			parent.parts = append(parent.parts, done)
		}
	}
}

// head reads a whole simple value, or the start of one that has parts.
func (d *decoder) head() (Value, *partial) {
	switch d.byte() {
	case 0:
		return d.number(), nil
	case 1:
		return Bytes(d.take(d.count())), nil
	case 2:
		tag := uint32(d.count())
		return nil, &partial{want: d.count(), build: func(parts []Value) Value {
			return &Tagged{tag, parts}
		}}
	case 3:
		members := d.members(d.count(), 0)
		index, captures, applied := d.count(), d.count(), d.count()
		if err := checkMembers(members, captures, 0); err != nil {
			d.fail(err.Error())
		}
		if index >= len(members) || applied >= members[index].Args {
			d.fail("impossible function")
		}
		return nil, &partial{want: captures + applied, build: func(parts []Value) Value {
			c := newClosure(members, parts[:captures:captures])
			if applied == 0 {
				return c.selves[index]
			}
			return &Function{c, index, parts[captures:]}
		}}
	case 4:
		return Box{Hash(d.take(sha256.Size))}, nil
	}
	d.fail("unknown kind of value")
	return nil, nil
}

func (d *decoder) number() Number {
	sign := d.byte()
	data := d.take(d.count())
	if sign > 1 || (len(data) == 0 && sign == 1) || (len(data) > 0 && data[0] == 0) {
		d.fail("number is not in its shortest form")
	}
	n := new(big.Int).SetBytes(data)
	if sign == 1 {
		n.Neg(n)
	}
	return Number{n}
}

func (d *decoder) members(n, depth int) []Member {
	var ms []Member
	for range n {
		args := d.count()
		ms = append(ms, Member{Args: args, Body: d.expr(depth)})
	}
	return ms
}

func (d *decoder) indexes() []int {
	var is []int
	for range d.count() {
		is = append(is, d.count())
	}
	return is
}

func (d *decoder) exprs(depth int) []Expr {
	var es []Expr
	for range d.count() {
		es = append(es, d.expr(depth))
	}
	return es
}

// expr reads an expression. Scope is checked later, once the whole body is read.
func (d *decoder) expr(depth int) Expr {
	if depth > maxNesting {
		d.fail("expression nests too deep")
	}
	depth++
	switch d.byte() {
	case 0:
		v, p := d.head()
		if p != nil {
			d.fail("a literal must be a number, bytes or a box")
		}
		return &Lit{v}
	case 1:
		return &Var{d.count()}
	case 2:
		value := d.expr(depth)
		return &Let{value, d.expr(depth)}
	case 3:
		captures := d.indexes()
		members := d.members(d.count(), depth)
		return &LetRec{captures, members, d.expr(depth)}
	case 4:
		captures := d.indexes()
		return &Fn{captures, d.members(1, depth)}
	case 5:
		f := d.expr(depth)
		return &Call{f, d.exprs(depth)}
	case 6:
		tag := uint32(d.count())
		return &MakeTag{tag, d.exprs(depth)}
	case 7:
		m := &Match{Subject: d.expr(depth)}
		for range d.count() {
			var c Case
			switch d.byte() {
			case 0:
				c.Tag = uint32(d.count())
				c.Fields = d.count()
			case 1:
				if d.byte() != 0 {
					d.fail("a case must be a tag or a number")
				}
				n := d.number()
				c.Number = &n
			default:
				d.fail("unknown kind of case")
			}
			c.Body = d.expr(depth)
			m.Cases = append(m.Cases, c)
		}
		switch d.byte() {
		case 0:
		case 1:
			m.Else = d.expr(depth)
		default:
			d.fail("bad fallback marker")
		}
		return m
	case 8:
		code := d.count()
		if code >= len(ops) {
			d.fail("unknown operation")
		}
		return &Op{OpCode(code), d.exprs(depth)}
	}
	d.fail("unknown kind of expression")
	return nil
}

// Package coretext reads core programs written by hand, for tests and
// experiments. Variables have names, and captures are worked out automatically.
//
//	12  -3  "text"  #ff00  name        literals and variables
//	(let x VALUE BODY)
//	(letrec ((f (a b) BODY) ...) BODY)
//	(fn (a b) BODY)
//	(fn self (a b) BODY)               a function that can call itself
//	(tag 1 FIELD ...)
//	(match E ((tag 1 x xs) BODY) (0 BODY) (else BODY))
//	(add A B)                          any operation in docs/core.md
//	(call F ARG ...)  or  (F ARG ...)
//
// A variable hides an operation of the same name. Comments run from ; to the end
// of the line.
package coretext

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/akhilcacharya/earthling/core"
)

// Parse reads one closed expression.
func Parse(src string) (e core.Expr, err error) {
	defer func() {
		if r := recover(); r != nil {
			bad, ok := r.(syntaxError)
			if !ok {
				panic(r)
			}
			e, err = nil, bad
		}
	}()
	r := &reader{src: src, line: 1}
	n := r.node()
	if r.skip(); r.pos < len(r.src) {
		r.fail("there is more after the end of the program")
	}
	e = (&scope{}).expr(n)
	return e, core.Check(e, 0)
}

type syntaxError struct {
	line int
	why  string
}

func (e syntaxError) Error() string { return fmt.Sprintf("line %d: %s", e.line, e.why) }

// node is an atom, or a list if atom is empty.
type node struct {
	atom string
	list []node
	line int
}

func (n node) fail(format string, args ...any) {
	panic(syntaxError{n.line, fmt.Sprintf(format, args...)})
}

type reader struct {
	src       string
	pos, line int
}

func (r *reader) fail(why string) { panic(syntaxError{r.line, why}) }

func (r *reader) skip() {
	for ; r.pos < len(r.src); r.pos++ {
		switch r.src[r.pos] {
		case '\n':
			r.line++
		case ' ', '\t', '\r':
		case ';':
			for r.pos+1 < len(r.src) && r.src[r.pos+1] != '\n' {
				r.pos++
			}
		default:
			return
		}
	}
}

func (r *reader) node() node {
	r.skip()
	if r.pos >= len(r.src) {
		r.fail("the program ends too soon")
	}
	n := node{line: r.line}
	start := r.pos
	switch r.src[r.pos] {
	case ')':
		r.fail("unexpected )")
	case '(':
		r.pos++
		for {
			r.skip()
			if r.pos < len(r.src) && r.src[r.pos] == ')' {
				r.pos++
				return n
			}
			n.list = append(n.list, r.node())
		}
	case '"':
		for r.pos++; ; r.pos++ {
			if r.pos >= len(r.src) || r.src[r.pos] == '\n' {
				r.fail("text is missing its closing quote")
			}
			if r.src[r.pos] == '\\' {
				r.pos++
			} else if r.src[r.pos] == '"' {
				r.pos++
				break
			}
		}
	default:
		for r.pos < len(r.src) && !strings.ContainsRune(" \t\r\n();\"", rune(r.src[r.pos])) {
			r.pos++
		}
	}
	n.atom = r.src[start:r.pos]
	return n
}

// scope is the variables of one function body. Captures come before locals, and
// how many there are is known only at the end, so uses of them are fixed later.
type scope struct {
	outer    *scope
	captures []string
	locals   []string
	fixes    []func(captures int)
}

func (s *scope) knows(name string) bool {
	for ; s != nil; s = s.outer {
		for _, l := range s.locals {
			if l == name {
				return true
			}
		}
	}
	return false
}

// use writes the index of a known variable to index, now or in finish.
func (s *scope) use(name string, index *int) {
	size := len(s.locals)
	for i := size - 1; i >= 0; i-- {
		if s.locals[i] == name {
			*index = size - 1 - i
			return
		}
	}
	at := -1
	for i, c := range s.captures {
		if c == name {
			at = i
		}
	}
	if at < 0 {
		at = len(s.captures)
		s.captures = append(s.captures, name)
	}
	s.fixes = append(s.fixes, func(captures int) { *index = size + captures - 1 - at })
}

func (s *scope) with(names []string, f func()) {
	size := len(s.locals)
	s.locals = append(s.locals, names...)
	f()
	s.locals = s.locals[:size]
}

type function struct {
	name string
	args []string
	body node
}

// group builds functions that share captures and can see each other.
func (s *scope) group(fs []function) ([]int, []core.Member) {
	in := &scope{outer: s}
	for _, f := range fs {
		in.locals = append(in.locals, f.name)
	}
	var members []core.Member
	for _, f := range fs {
		in.with(f.args, func() {
			members = append(members, core.Member{Args: len(f.args), Body: in.expr(f.body)})
		})
	}
	for _, fix := range in.fixes {
		fix(len(in.captures))
	}
	captures := make([]int, len(in.captures))
	for i, name := range in.captures {
		s.use(name, &captures[i])
	}
	return captures, members
}

func names(n node) []string {
	if n.atom != "" {
		n.fail("expected a list of names")
	}
	var out []string
	for _, a := range n.list {
		out = append(out, a.name())
	}
	return out
}

func (n node) name() string {
	if n.atom == "" || strings.ContainsRune("\"#-0123456789", rune(n.atom[0])) {
		n.fail("expected a name")
	}
	return n.atom
}

func (n node) count() uint32 {
	v, err := strconv.ParseUint(n.atom, 10, 32)
	if err != nil {
		n.fail("expected a tag number")
	}
	return uint32(v)
}

func (n node) want(size int, shape string) {
	if len(n.list) != size {
		n.fail("expected %s", shape)
	}
}

func (s *scope) exprs(ns []node) []core.Expr {
	var es []core.Expr
	for _, n := range ns {
		es = append(es, s.expr(n))
	}
	return es
}

func (s *scope) expr(n node) core.Expr {
	if n.atom != "" {
		return s.atom(n)
	}
	if len(n.list) == 0 {
		n.fail("empty list")
	}
	head, rest := n.list[0].atom, n.list[1:]
	if s.knows(head) {
		return s.call(n, n.list)
	}
	switch head {
	case "let":
		n.want(4, "(let name value body)")
		e := &core.Let{Value: s.expr(rest[1])}
		s.with([]string{rest[0].name()}, func() { e.Body = s.expr(rest[2]) })
		return e
	case "letrec":
		n.want(3, "(letrec ((name (args) body) ...) body)")
		var fs []function
		var fnames []string
		for _, f := range rest[0].list {
			f.want(3, "(name (args) body)")
			fs = append(fs, function{f.list[0].name(), names(f.list[1]), f.list[2]})
			fnames = append(fnames, f.list[0].atom)
		}
		e := &core.LetRec{}
		e.Captures, e.Members = s.group(fs)
		s.with(fnames, func() { e.Body = s.expr(rest[1]) })
		return e
	case "fn":
		f := function{}
		if len(rest) == 3 {
			f.name, rest = rest[0].name(), rest[1:]
		}
		if len(rest) != 2 {
			n.fail("expected (fn (args) body)")
		}
		f.args, f.body = names(rest[0]), rest[1]
		e := &core.Fn{}
		e.Captures, e.Member = s.group([]function{f})
		return e
	case "tag":
		if len(rest) == 0 {
			n.fail("expected (tag number fields...)")
		}
		return &core.MakeTag{Tag: rest[0].count(), Fields: s.exprs(rest[1:])}
	case "match":
		if len(rest) == 0 {
			n.fail("expected (match subject cases...)")
		}
		e := &core.Match{Subject: s.expr(rest[0])}
		for i, c := range rest[1:] {
			c.want(2, "(pattern body)")
			pattern, body := c.list[0], c.list[1]
			if pattern.atom == "else" {
				if i != len(rest)-2 {
					c.fail("else must be the last case")
				}
				e.Else = s.expr(body)
			} else if pattern.atom != "" {
				num, ok := new(big.Int).SetString(pattern.atom, 10)
				if !ok {
					pattern.fail("expected a number, (tag ...) or else")
				}
				e.Cases = append(e.Cases, core.Case{Number: &core.Number{Int: num}, Body: s.expr(body)})
			} else {
				if len(pattern.list) < 2 || pattern.list[0].atom != "tag" {
					pattern.fail("expected (tag number names...)")
				}
				k := core.Case{Tag: pattern.list[1].count(), Fields: len(pattern.list) - 2}
				s.with(names(node{list: pattern.list[2:]}), func() { k.Body = s.expr(body) })
				e.Cases = append(e.Cases, k)
			}
		}
		return e
	case "call":
		return s.call(n, rest)
	}
	if code, ok := core.OpNamed(head); ok {
		return &core.Op{Code: code, Args: s.exprs(rest)}
	}
	if head != "" {
		n.fail("%s is not defined", head)
	}
	return s.call(n, n.list)
}

func (s *scope) call(n node, parts []node) core.Expr {
	if len(parts) < 2 {
		n.fail("a call needs a function and an argument")
	}
	return &core.Call{Func: s.expr(parts[0]), Args: s.exprs(parts[1:])}
}

func (s *scope) atom(n node) core.Expr {
	switch c := n.atom[0]; {
	case c == '"':
		text, err := strconv.Unquote(n.atom)
		if err != nil {
			n.fail("bad text %s", n.atom)
		}
		return &core.Lit{Value: core.Bytes(text)}
	case c == '#':
		data, err := hex.DecodeString(n.atom[1:])
		if err != nil {
			n.fail("bad hex %s", n.atom)
		}
		return &core.Lit{Value: core.Bytes(data)}
	case c == '-' || c >= '0' && c <= '9':
		num, ok := new(big.Int).SetString(n.atom, 10)
		if !ok {
			n.fail("bad number %s", n.atom)
		}
		return &core.Lit{Value: core.Number{Int: num}}
	}
	if !s.knows(n.atom) {
		n.fail("%s is not defined", n.atom)
	}
	v := &core.Var{}
	s.use(n.atom, &v.Index)
	return v
}

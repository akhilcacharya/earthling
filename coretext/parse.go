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
	"slices"
	"strconv"
	"strings"

	"github.com/akhilcacharya/earthling/core"
	"github.com/akhilcacharya/earthling/named"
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
	return named.Convert((&scope{}).expr(n))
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

// scope is the names in view, which decide whether a list is a call.
type scope struct{ names []string }

func (s *scope) knows(name string) bool { return slices.Contains(s.names, name) }

func (s *scope) with(names []string, body node) named.Expr {
	size := len(s.names)
	s.names = append(s.names, names...)
	e := s.expr(body)
	s.names = s.names[:size]
	return e
}

func (s *scope) function(name string, args []string, body node) named.Function {
	return named.Function{Name: name, Args: args, Body: s.with(append([]string{name}, args...), body)}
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

func (s *scope) exprs(ns []node) []named.Expr {
	var es []named.Expr
	for _, n := range ns {
		es = append(es, s.expr(n))
	}
	return es
}

func (s *scope) expr(n node) named.Expr {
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
		name := rest[0].name()
		return named.Let{Name: name, Value: s.expr(rest[1]), Body: s.with([]string{name}, rest[2])}
	case "letrec":
		n.want(3, "(letrec ((name (args) body) ...) body)")
		var group []string
		for _, f := range rest[0].list {
			f.want(3, "(name (args) body)")
			group = append(group, f.list[0].name())
		}
		e := named.LetRec{Body: s.with(group, rest[1])}
		size := len(s.names)
		s.names = append(s.names, group...)
		for _, f := range rest[0].list {
			e.Functions = append(e.Functions, s.function(f.list[0].atom, names(f.list[1]), f.list[2]))
		}
		s.names = s.names[:size]
		return e
	case "fn":
		name := ""
		if len(rest) == 3 {
			name, rest = rest[0].name(), rest[1:]
		}
		if len(rest) != 2 {
			n.fail("expected (fn (args) body)")
		}
		return named.Fn{Function: s.function(name, names(rest[0]), rest[1])}
	case "tag":
		if len(rest) == 0 {
			n.fail("expected (tag number fields...)")
		}
		return named.Tag{Tag: rest[0].count(), Fields: s.exprs(rest[1:])}
	case "match":
		if len(rest) == 0 {
			n.fail("expected (match subject cases...)")
		}
		e := named.Match{Subject: s.expr(rest[0])}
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
				e.Cases = append(e.Cases, named.Case{Number: &core.Number{Int: num}, Body: s.expr(body)})
			} else {
				if len(pattern.list) < 2 || pattern.list[0].atom != "tag" {
					pattern.fail("expected (tag number names...)")
				}
				fields := names(node{list: pattern.list[2:], line: pattern.line})
				e.Cases = append(e.Cases, named.Case{Tag: pattern.list[1].count(),
					Names: fields, Body: s.with(fields, body)})
			}
		}
		return e
	case "call":
		return s.call(n, rest)
	}
	if code, ok := core.OpNamed(head); ok {
		return named.Op{Code: code, Args: s.exprs(rest)}
	}
	if head != "" {
		n.fail("%s is not defined", head)
	}
	return s.call(n, n.list)
}

func (s *scope) call(n node, parts []node) named.Expr {
	if len(parts) < 2 {
		n.fail("a call needs a function and an argument")
	}
	return named.Call{Func: s.expr(parts[0]), Args: s.exprs(parts[1:])}
}

func (s *scope) atom(n node) named.Expr {
	switch c := n.atom[0]; {
	case c == '"':
		text, err := strconv.Unquote(n.atom)
		if err != nil {
			n.fail("bad text %s", n.atom)
		}
		return named.Lit{Value: core.Bytes(text)}
	case c == '#':
		data, err := hex.DecodeString(n.atom[1:])
		if err != nil {
			n.fail("bad hex %s", n.atom)
		}
		return named.Lit{Value: core.Bytes(data)}
	case c == '-' || c >= '0' && c <= '9':
		num, ok := new(big.Int).SetString(n.atom, 10)
		if !ok {
			n.fail("bad number %s", n.atom)
		}
		return named.Lit{Value: core.Number{Int: num}}
	}
	if !s.knows(n.atom) {
		n.fail("%s is not defined", n.atom)
	}
	return named.Var{Name: n.atom}
}

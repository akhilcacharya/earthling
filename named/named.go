// Package named is core with names for variables. Convert replaces the names with
// indexes and works out what each function captures.
package named

import (
	"fmt"

	"github.com/akhilcacharya/earthling/core"
)

type Expr interface{ isExpr() }

type (
	Lit struct{ Value core.Value }
	Var struct{ Name string }
	Let struct {
		Name        string
		Value, Body Expr
	}
	LetRec struct {
		Functions []Function
		Body      Expr
	}
	Fn   struct{ Function Function }
	Call struct {
		Func Expr
		Args []Expr
	}
	Tag struct {
		Tag    uint32
		Fields []Expr
	}
	Match struct {
		Subject Expr
		Cases   []Case
		Else    Expr // nil if there is no fallback
	}
	Op struct {
		Code core.OpCode
		Args []Expr
	}
)

// Function can call itself by Name, if it has one.
type Function struct {
	Name string
	Args []string
	Body Expr
}

// Case fits Number if that is set, and otherwise Tag with one field per name.
type Case struct {
	Number *core.Number
	Tag    uint32
	Names  []string
	Body   Expr
}

func (Lit) isExpr()    {}
func (Var) isExpr()    {}
func (Let) isExpr()    {}
func (LetRec) isExpr() {}
func (Fn) isExpr()     {}
func (Call) isExpr()   {}
func (Tag) isExpr()    {}
func (Match) isExpr()  {}
func (Op) isExpr()     {}

// Convert turns a closed expression into core. Inner names hide outer ones.
func Convert(e Expr) (core.Expr, error) {
	s := &scope{}
	out := s.expr(e)
	if len(s.captures) > 0 {
		return nil, fmt.Errorf("%s is not defined", s.captures[0])
	}
	return out, core.Check(out, 0)
}

// scope is the variables of one function body. Captures come before locals, and
// how many there are is known only at the end, so uses of them are fixed then.
type scope struct {
	captures []string
	locals   []string
	fixes    []func(captures int)
}

// use writes the index of a variable to index, now or when the scope is finished.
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

func (s *scope) with(names []string, body Expr) core.Expr {
	size := len(s.locals)
	s.locals = append(s.locals, names...)
	out := s.expr(body)
	s.locals = s.locals[:size]
	return out
}

func (s *scope) group(fs []Function) ([]int, []core.Member) {
	in := &scope{locals: functionNames(fs)}
	var members []core.Member
	for _, f := range fs {
		members = append(members, core.Member{Args: len(f.Args), Body: in.with(f.Args, f.Body)})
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

func functionNames(fs []Function) []string {
	var names []string
	for _, f := range fs {
		names = append(names, f.Name)
	}
	return names
}

func (s *scope) exprs(es []Expr) []core.Expr {
	var out []core.Expr
	for _, e := range es {
		out = append(out, s.expr(e))
	}
	return out
}

func (s *scope) expr(e Expr) core.Expr {
	switch e := e.(type) {
	case Lit:
		return &core.Lit{Value: e.Value}
	case Var:
		v := &core.Var{}
		s.use(e.Name, &v.Index)
		return v
	case Let:
		value := s.expr(e.Value)
		return &core.Let{Value: value, Body: s.with([]string{e.Name}, e.Body)}
	case LetRec:
		captures, members := s.group(e.Functions)
		return &core.LetRec{Captures: captures, Members: members,
			Body: s.with(functionNames(e.Functions), e.Body)}
	case Fn:
		captures, members := s.group([]Function{e.Function})
		return &core.Fn{Captures: captures, Member: members}
	case Call:
		return &core.Call{Func: s.expr(e.Func), Args: s.exprs(e.Args)}
	case Tag:
		return &core.MakeTag{Tag: e.Tag, Fields: s.exprs(e.Fields)}
	case Match:
		m := &core.Match{Subject: s.expr(e.Subject)}
		for _, c := range e.Cases {
			m.Cases = append(m.Cases, core.Case{Number: c.Number, Tag: c.Tag,
				Fields: len(c.Names), Body: s.with(c.Names, c.Body)})
		}
		if e.Else != nil {
			m.Else = s.expr(e.Else)
		}
		return m
	case Op:
		return &core.Op{Code: e.Code, Args: s.exprs(e.Args)}
	}
	panic(fmt.Sprintf("named: unknown expression %T", e))
}

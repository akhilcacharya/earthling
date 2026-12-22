package compiler

import "math/big"

// The syntax tree. Every node knows where it came from.

type module struct {
	name     string
	header   bool // starts with a module line
	std      bool
	exposing exposing
	imports  []importDecl
	exported *exports
	types    []*typeDecl
	values   []*valueDecl
}

type typeDecl struct {
	pos      Pos
	name     string
	vars     []string
	alias    typ // nil unless this is an alias
	variants []variantDecl
}

type variantDecl struct {
	pos  Pos
	name string
	args []typ
}

// valueDecl defines a name, or takes a value apart if pattern is set.
type valueDecl struct {
	pos      Pos
	name     string
	args     []pattern
	body     expr
	declared typ // nil without an annotation
	pattern  pattern
}

type typ interface{}

type (
	typeVar  struct{ name string }
	typeName struct {
		pos  Pos
		name string // "List", or "," and "()" for tuples and unit
		args []typ
	}
	typeFunc   struct{ from, to typ }
	typeRecord struct{ fields []typeField }
)

type typeField struct {
	pos  Pos
	name string
	typ  typ
}

type expr interface{ at() Pos }

type (
	nameExpr struct { // a variable, or a constructor if it starts with a capital
		pos  Pos
		name string
		is   expr // what the compiler wrote in its place, as for Codec.auto
	}
	intExpr struct {
		pos Pos
		num *big.Int
	}
	charExpr struct {
		pos  Pos
		code *big.Int
	}
	textExpr struct {
		pos  Pos
		text string
	}
	listExpr struct {
		pos   Pos
		items []expr
	}
	tupleExpr struct { // no items is unit
		pos   Pos
		items []expr
	}
	callExpr struct {
		pos  Pos
		fn   expr
		args []expr
	}
	opExpr struct {
		pos         Pos // of the operator
		op          string
		left, right expr
	}
	lambdaExpr struct {
		pos  Pos
		args []pattern
		body expr
	}
	ifExpr struct {
		pos               Pos
		test, then, other expr
	}
	letExpr struct {
		pos   Pos
		decls []*valueDecl
		body  expr
	}
	caseExpr struct {
		pos      Pos
		subject  expr
		branches []branch
	}
)

type (
	recordExpr struct {
		pos    Pos
		fields []fieldValue
	}
	updateExpr struct { // { record | field = value }
		pos    Pos
		record *nameExpr
		fields []fieldValue
	}
	fieldExpr struct { // record.name
		pos    Pos
		record expr
		name   string
	}
	accessorExpr struct { // .name, a function
		pos  Pos
		name string
	}
)

type fieldValue struct {
	pos   Pos
	name  string
	value expr
}

type branch struct {
	pattern pattern
	body    expr
}

func (e *nameExpr) at() Pos     { return e.pos }
func (e *intExpr) at() Pos      { return e.pos }
func (e *charExpr) at() Pos     { return e.pos }
func (e *textExpr) at() Pos     { return e.pos }
func (e *listExpr) at() Pos     { return e.pos }
func (e *tupleExpr) at() Pos    { return e.pos }
func (e *callExpr) at() Pos     { return e.pos }
func (e *opExpr) at() Pos       { return e.pos }
func (e *lambdaExpr) at() Pos   { return e.pos }
func (e *ifExpr) at() Pos       { return e.pos }
func (e *letExpr) at() Pos      { return e.pos }
func (e *caseExpr) at() Pos     { return e.pos }
func (e *recordExpr) at() Pos   { return e.pos }
func (e *updateExpr) at() Pos   { return e.pos }
func (e *fieldExpr) at() Pos    { return e.pos }
func (e *accessorExpr) at() Pos { return e.pos }

type pattern interface{ at() Pos }

type (
	anyPattern  struct{ pos Pos }
	namePattern struct {
		pos  Pos
		name string
	}
	aliasPattern struct { // inner as name
		pos   Pos
		inner pattern
		name  string
	}
	intPattern struct {
		pos  Pos
		num  *big.Int
		char bool
	}
	textPattern struct {
		pos  Pos
		text string
	}
	recordPattern struct { // { a, b }
		pos    Pos
		fields []string
	}
	// variantPattern also stands for lists ("[]" and "::"), tuples and unit.
	variantPattern struct {
		pos  Pos
		name string
		args []pattern
	}
)

func (p *anyPattern) at() Pos     { return p.pos }
func (p *namePattern) at() Pos    { return p.pos }
func (p *aliasPattern) at() Pos   { return p.pos }
func (p *intPattern) at() Pos     { return p.pos }
func (p *textPattern) at() Pos    { return p.pos }
func (p *recordPattern) at() Pos  { return p.pos }
func (p *variantPattern) at() Pos { return p.pos }

// tupleName is the constructor of a tuple with n parts, or unit for 0.
func tupleName(n int) string {
	switch n {
	case 0:
		return "()"
	case 2:
		return "(,)"
	}
	return "(,,)"
}

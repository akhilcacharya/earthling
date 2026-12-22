package compiler

import (
	"math/big"
	"strings"
)

// parser reads tokens with Elm's layout rule: a part of the code goes on for as
// long as its tokens sit further right than the column in indent.
type parser struct {
	tokens []token
	next   int
	indent int
	first  int // the token that starts the current block item, exempt from indent
}

func (p *parser) peek() token {
	t := p.tokens[p.next]
	if t.kind != end && t.pos.Col <= p.indent && p.next != p.first {
		return token{kind: end, pos: t.pos}
	}
	return t
}

func (p *parser) take() token {
	t := p.peek()
	if t.kind != end {
		p.next++
	}
	return t
}

func (p *parser) sees(k kind, text string) bool {
	t := p.peek()
	return t.kind == k && t.text == text
}

func (p *parser) accept(k kind, text string) bool {
	if p.sees(k, text) {
		p.next++
		return true
	}
	return false
}

func (p *parser) expect(k kind, text, where string) Pos {
	t := p.peek()
	if !p.accept(k, text) {
		fail(t.pos, "I was expecting `%s` %s, but found %s.", text, where, t.describe())
	}
	return t.pos
}

func (p *parser) name(k kind, what string) token {
	t := p.take()
	if t.kind != k {
		fail(t.pos, "I was expecting %s, but found %s.", what, t.describe())
	}
	return t
}

// item parses one entry of a block whose entries all start in the same column.
func (p *parser) item(f func()) {
	indent, first := p.indent, p.first
	p.indent, p.first = p.tokens[p.next].pos.Col, p.next
	f()
	p.indent, p.first = indent, first
}

func (p *parser) block(f func()) {
	col := p.peek().pos.Col
	for t := p.peek(); t.kind != end && t.pos.Col == col; t = p.peek() {
		if t.kind == word && t.text == "in" {
			return
		}
		p.item(f)
	}
}

func parse(src string) *module {
	p := &parser{tokens: lex(src), first: -1}
	m := &module{}
	annotations := map[string]annotation{}
	start := true
	for p.peek().kind != end {
		if t := p.peek(); t.pos.Col != 1 {
			fail(t.pos, "I did not expect %s here. A new definition must start at the left edge.", t.describe())
		}
		p.item(func() {
			switch t := p.peek(); {
			case p.accept(word, "module"):
				if !start {
					fail(t.pos, "The module line must come first.")
				}
				m.name = p.name(upper, "a module name").text
				m.header = true
				p.expect(word, "exposing", "after the module name")
				m.exposing = p.exposing()
			case p.accept(word, "import"):
				if len(m.types)+len(m.values)+len(annotations) > 0 {
					fail(t.pos, "Imports must come before every definition.")
				}
				i := importDecl{pos: t.pos, name: p.name(upper, "a module name").text}
				i.as = i.name
				if p.accept(lower, "as") {
					i.as = p.name(upper, "a short name for the module").text
				}
				if p.accept(word, "exposing") {
					i.exposing = p.exposing()
				}
				p.done("this import")
				m.imports = append(m.imports, i)
			case p.accept(word, "type"):
				m.types = append(m.types, p.typeDecl(t.pos))
			default:
				if d := p.valueDecl(annotations, false); d != nil {
					m.values = append(m.values, d)
				}
			}
		})
		start = false
	}
	checkAnnotations(annotations)
	return m
}

func (p *parser) exposing() exposing {
	var x exposing
	p.expect(symbol, "(", "after `exposing`")
	if p.accept(symbol, "..") {
		p.expect(symbol, ")", "after `..`")
		return exposing{all: true}
	}
	for {
		switch t := p.take(); t.kind {
		case lower:
			x.values = append(x.values, t)
		case upper:
			open := p.accept(symbol, "(")
			if open {
				p.expect(symbol, "..", "to expose every variant")
				p.expect(symbol, ")", "after `..`")
			}
			x.types = append(x.types, exposedType{t, open})
		default:
			fail(t.pos, "I was expecting a name to expose, but found %s.", t.describe())
		}
		if p.accept(symbol, ")") {
			return x
		}
		p.expect(symbol, ",", "or `)` in this list")
	}
}

func (p *parser) typeDecl(pos Pos) *typeDecl {
	alias := p.accept(word, "alias")
	name := p.name(upper, "the name of the type")
	if strings.Contains(name.text, ".") || builtinTypes[name.text] {
		fail(name.pos, "I cannot define a type called `%s`. Pick another name.", name.text)
	}
	d := &typeDecl{pos: name.pos, name: name.text}
	for p.peek().kind == lower {
		d.vars = append(d.vars, p.take().text)
	}
	p.expect(symbol, "=", "after the name of the type")
	if alias {
		d.alias = p.typ()
		p.done("this type alias")
		return d
	}
	for {
		v := p.name(upper, "the name of a variant")
		if strings.Contains(v.text, ".") {
			fail(v.pos, "I cannot define a variant called `%s`.", v.text)
		}
		variant := variantDecl{pos: v.pos, name: v.text}
		for p.startsType() {
			variant.args = append(variant.args, p.typeAtom())
		}
		d.variants = append(d.variants, variant)
		if !p.accept(symbol, "|") {
			p.done("this type")
			return d
		}
	}
}

func (p *parser) done(what string) {
	if t := p.peek(); t.kind != end {
		fail(t.pos, "I thought %s was finished, but then I found %s.", what, t.describe())
	}
}

func (p *parser) startsType() bool {
	return p.peek().kind == lower || p.peek().kind == upper || p.sees(symbol, "(") || p.sees(symbol, "{")
}

func (p *parser) typ() typ {
	var t typ
	if p.peek().kind == upper {
		name := p.take()
		n := &typeName{pos: name.pos, name: name.text}
		for p.startsType() {
			n.args = append(n.args, p.typeAtom())
		}
		t = n
	} else {
		t = p.typeAtom()
	}
	if p.accept(symbol, "->") {
		return &typeFunc{t, p.typ()}
	}
	return t
}

func (p *parser) typeAtom() typ {
	t := p.take()
	switch {
	case t.kind == lower:
		return &typeVar{t.text}
	case t.kind == upper:
		return &typeName{pos: t.pos, name: t.text}
	case t.kind == symbol && t.text == "{":
		r := &typeRecord{}
		for !p.accept(symbol, "}") {
			if len(r.fields) > 0 {
				p.expect(symbol, ",", "or `}` in this record type")
			}
			name := p.name(lower, "the name of a field")
			if p.sees(symbol, "|") {
				fail(t.pos, "Types for records with extra fields are not supported. List every field.")
			}
			p.expect(symbol, ":", "after the name of the field")
			r.fields = append(r.fields, typeField{name.pos, name.text, p.typ()})
		}
		return r
	case t.kind == symbol && t.text == "(":
		var items []typ
		for !p.accept(symbol, ")") {
			if len(items) > 0 {
				p.expect(symbol, ",", "or `)` in this type")
			}
			items = append(items, p.typ())
		}
		if len(items) == 1 {
			return items[0]
		}
		checkTuple(t.pos, len(items))
		return &typeName{pos: t.pos, name: tupleName(len(items)), args: items}
	}
	fail(t.pos, "I was expecting a type, but found %s.", t.describe())
	return nil
}

func checkTuple(at Pos, n int) {
	if n > 3 {
		fail(at, "A tuple can have at most three parts. Use a custom type for more.")
	}
}

type annotation struct {
	pos Pos
	typ typ
}

func checkAnnotations(left map[string]annotation) {
	var found *Error
	for name, a := range left {
		if found == nil || a.pos.Line < found.Pos.Line {
			found = &Error{"", a.pos, "There is a type for `" + name + "` but no definition after it."}
		}
	}
	if found != nil {
		panic(found)
	}
}

// valueDecl reads a definition. For a type annotation it returns nil and keeps
// the type for the definition that follows.
func (p *parser) valueDecl(annotations map[string]annotation, inLet bool) *valueDecl {
	t := p.peek()
	if t.kind == lower && strings.Contains(t.text, ".") {
		fail(t.pos, "I cannot define `%s`. A definition has a plain name.", t.text)
	}
	d := &valueDecl{pos: t.pos}
	if t.kind != lower {
		if !inLet {
			fail(t.pos, "I was expecting a definition, but found %s.", t.describe())
		}
		d.pattern = p.patternAtom()
	} else {
		d.name = p.take().text
		if p.accept(symbol, ":") {
			if _, twice := annotations[d.name]; twice {
				fail(t.pos, "`%s` has two types.", d.name)
			}
			annotations[d.name] = annotation{t.pos, p.typ()}
			p.done("this type")
			return nil
		}
		if a, ok := annotations[d.name]; ok {
			d.declared = a.typ
			delete(annotations, d.name)
		}
		for !p.sees(symbol, "=") {
			d.args = append(d.args, p.patternAtom())
		}
	}
	p.expect(symbol, "=", "in this definition")
	d.body = p.expr()
	if t := p.peek(); !inLet || !p.sees(word, "in") {
		if t.kind != end {
			fail(t.pos, "I thought this definition was finished, but then I found %s.", t.describe())
		}
	}
	return d
}

type precedence struct {
	level int
	right bool
}

var operators = map[string]precedence{
	"<|": {0, true}, "|>": {0, false}, "||": {2, true}, "&&": {3, true},
	"==": {4, false}, "/=": {4, false}, "<": {4, false}, ">": {4, false}, "<=": {4, false}, ">=": {4, false},
	"::": {5, true}, "++": {5, true}, "+": {6, false}, "-": {6, false}, "*": {7, false}, "//": {7, false},
	"^": {8, true}, "<<": {9, false}, ">>": {9, true},
}

func (p *parser) expr() expr { return p.binary(0) }

func (p *parser) binary(level int) expr {
	left := p.unary()
	compared := false
	for {
		t := p.peek()
		if t.kind != symbol {
			return left
		}
		op, ok := operators[t.text]
		if !ok || op.level < level {
			if t.text == "/" {
				fail(t.pos, "There is no `/` operator, as there are no decimal numbers. Use `//`.")
			}
			return left
		}
		if op.level == 4 {
			if compared {
				fail(t.pos, "Comparisons cannot be chained. Add parentheses to show which goes first.")
			}
			compared = true
		}
		p.next++
		tighter := op.level + 1
		if op.right {
			tighter = op.level
		}
		left = &opExpr{t.pos, t.text, left, p.binary(tighter)}
	}
}

func (p *parser) unary() expr {
	t := p.peek()
	switch {
	case t.kind == negate:
		p.next++
		inner := p.atom()
		if n, ok := inner.(*intExpr); ok {
			return &intExpr{t.pos, new(big.Int).Neg(n.num)}
		}
		return &opExpr{t.pos, "-", &intExpr{t.pos, new(big.Int)}, inner}
	case p.accept(symbol, "\\"):
		e := &lambdaExpr{pos: t.pos}
		for !p.sees(symbol, "->") {
			e.args = append(e.args, p.patternAtom())
		}
		arrow := p.expect(symbol, "->", "in this function")
		if len(e.args) == 0 {
			fail(arrow, "This function needs at least one argument.")
		}
		e.body = p.expr()
		return e
	case p.accept(word, "if"):
		e := &ifExpr{pos: t.pos}
		e.test = p.expr()
		p.expect(word, "then", "after the condition")
		e.then = p.expr()
		p.expect(word, "else", "so this `if` always has an answer")
		e.other = p.expr()
		return e
	case p.accept(word, "let"):
		e := &letExpr{pos: t.pos}
		annotations := map[string]annotation{}
		p.block(func() {
			if d := p.valueDecl(annotations, true); d != nil {
				e.decls = append(e.decls, d)
			}
		})
		checkAnnotations(annotations)
		in := p.expect(word, "in", "after these definitions")
		if len(e.decls) == 0 {
			fail(in, "This `let` defines nothing.")
		}
		e.body = p.expr()
		return e
	case p.accept(word, "case"):
		e := &caseExpr{pos: t.pos}
		e.subject = p.expr()
		p.expect(word, "of", "after the value to look at")
		p.block(func() {
			b := branch{pattern: p.pattern()}
			p.expect(symbol, "->", "after this pattern")
			b.body = p.expr()
			e.branches = append(e.branches, b)
		})
		if len(e.branches) == 0 {
			fail(p.peek().pos, "This `case` has no branches.")
		}
		return e
	}
	e := p.atom()
	var args []expr
	for p.startsAtom() {
		args = append(args, p.atom())
	}
	if args == nil {
		return e
	}
	return &callExpr{e.at(), e, args}
}

func (p *parser) startsAtom() bool {
	switch t := p.peek(); t.kind {
	case lower, upper, number, text, char, negate, accessor:
		return true
	case symbol:
		return t.text == "(" || t.text == "[" || t.text == "{"
	}
	return false
}

// atom reads one value and any fields taken from it.
func (p *parser) atom() expr {
	e := p.value()
	for p.peek().kind == field {
		t := p.take()
		e = &fieldExpr{t.pos, e, t.text}
	}
	return e
}

func (p *parser) value() expr {
	t := p.take()
	switch t.kind {
	case accessor:
		return &accessorExpr{t.pos, t.text}
	case lower, upper:
		return &nameExpr{pos: t.pos, name: t.text}
	case number:
		return &intExpr{t.pos, t.num}
	case text:
		return &textExpr{t.pos, t.text}
	case char:
		return &charExpr{t.pos, t.num}
	case negate:
		p.next--
		return p.unary()
	case symbol:
		switch t.text {
		case "(":
			// An operator on its own, such as (+), is a function.
			if op := p.peek(); op.kind == symbol {
				if _, ok := operators[op.text]; ok {
					p.next++
					p.expect(symbol, ")", "after this operator")
					a, b := &nameExpr{pos: op.pos, name: "$left"}, &nameExpr{pos: op.pos, name: "$right"}
					return &lambdaExpr{op.pos, []pattern{&namePattern{op.pos, "$left"}, &namePattern{op.pos, "$right"}},
						&opExpr{op.pos, op.text, a, b}}
				}
			}
			items := p.items(")")
			if len(items) == 1 {
				return items[0]
			}
			checkTuple(t.pos, len(items))
			return &tupleExpr{t.pos, items}
		case "[":
			return &listExpr{t.pos, p.items("]")}
		case "{":
			return p.record(t.pos)
		}
	}
	fail(t.pos, "I was expecting a value, but found %s.", t.describe())
	return nil
}

func (p *parser) record(at Pos) expr {
	if p.accept(symbol, "}") {
		return &recordExpr{pos: at}
	}
	name := p.name(lower, "the name of a field")
	var fields []fieldValue
	value := func(name token) {
		p.expect(symbol, "=", "after the name of the field")
		fields = append(fields, fieldValue{name.pos, name.text, p.expr()})
	}
	update := p.accept(symbol, "|")
	if update {
		value(p.name(lower, "the name of a field"))
	} else {
		value(name)
	}
	for !p.accept(symbol, "}") {
		p.expect(symbol, ",", "or `}` in this record")
		value(p.name(lower, "the name of a field"))
	}
	if update {
		return &updateExpr{at, &nameExpr{pos: name.pos, name: name.text}, fields}
	}
	return &recordExpr{at, fields}
}

func (p *parser) items(closer string) []expr {
	var items []expr
	for !p.accept(symbol, closer) {
		if len(items) > 0 {
			p.expect(symbol, ",", "or `"+closer+"`")
		}
		items = append(items, p.expr())
	}
	return items
}

func (p *parser) pattern() pattern {
	var left pattern
	if t := p.peek(); t.kind == upper {
		p.next++
		v := &variantPattern{pos: t.pos, name: t.text}
		for p.startsPattern() {
			v.args = append(v.args, p.patternAtom())
		}
		left = v
	} else {
		left = p.patternAtom()
	}
	if t := p.peek(); p.accept(symbol, "::") {
		// The alias, if any, belongs to the whole list.
		rest := p.pattern()
		if a, ok := rest.(*aliasPattern); ok && p.tokens[p.next-1].text != ")" {
			return &aliasPattern{a.pos, &variantPattern{t.pos, "::", []pattern{left, a.inner}}, a.name}
		}
		return &variantPattern{t.pos, "::", []pattern{left, rest}}
	}
	if t := p.peek(); t.kind == lower && t.text == "as" {
		p.next++
		return &aliasPattern{t.pos, left, p.name(lower, "a name after `as`").text}
	}
	return left
}

func (p *parser) startsPattern() bool {
	t := p.peek()
	switch t.kind {
	case lower:
		return t.text != "as"
	case upper, number, text, char, negate:
		return true
	}
	return t.kind == symbol && (t.text == "(" || t.text == "[" || t.text == "_" || t.text == "{")
}

func (p *parser) patternAtom() pattern {
	t := p.take()
	switch t.kind {
	case lower:
		if strings.Contains(t.text, ".") {
			fail(t.pos, "I was expecting a pattern, but found `%s`.", t.text)
		}
		return &namePattern{t.pos, t.text}
	case upper:
		return &variantPattern{pos: t.pos, name: t.text}
	case number:
		return &intPattern{t.pos, t.num, false}
	case char:
		return &intPattern{t.pos, t.num, true}
	case negate:
		n := p.name(number, "a number after the minus sign")
		return &intPattern{t.pos, new(big.Int).Neg(n.num), false}
	case text:
		return &textPattern{t.pos, t.text}
	case symbol:
		switch t.text {
		case "_":
			return &anyPattern{t.pos}
		case "(", "[":
			closer := map[string]string{"(": ")", "[": "]"}[t.text]
			var items []pattern
			for !p.accept(symbol, closer) {
				if len(items) > 0 {
					p.expect(symbol, ",", "or `"+closer+"` in this pattern")
				}
				items = append(items, p.pattern())
			}
			if t.text == "[" {
				var list pattern = &variantPattern{pos: t.pos, name: "[]"}
				for i := len(items) - 1; i >= 0; i-- {
					list = &variantPattern{items[i].at(), "::", []pattern{items[i], list}}
				}
				return list
			}
			if len(items) == 1 {
				return items[0]
			}
			checkTuple(t.pos, len(items))
			return &variantPattern{t.pos, tupleName(len(items)), items}
		case "{":
			r := &recordPattern{pos: t.pos}
			for !p.accept(symbol, "}") {
				if len(r.fields) > 0 {
					p.expect(symbol, ",", "or `}` in this pattern")
				}
				r.fields = append(r.fields, p.name(lower, "the name of a field").text)
			}
			return r
		}
	}
	fail(t.pos, "I was expecting a pattern, but found %s.", t.describe())
	return nil
}

package compiler

import (
	"fmt"
	"strings"
)

// checker works out the type of everything, in the style of Hindley and Milner,
// and makes sure that every name means something.
type checker struct {
	constructors map[string]*constructor
	types        map[string]*typeDecl
	arity        map[string]int     // how many arguments each type takes
	names        map[string]*scheme // every value in view
	rigid        map[string]ty      // type variables of the annotations around here
	level        int
	inside       string     // the top-level definition being checked
	records      map[any]ty // the type at each node that is compiled in more than one way
	autos        []auto     // codecs to write once every type is known
}

func newChecker() *checker {
	c := &checker{
		constructors: map[string]*constructor{},
		types:        map[string]*typeDecl{},
		arity: map[string]int{"Int": 0, "String": 0, "Bytes": 0, "Char": 0, "Box": 1, "Bool": 0, "Order": 0, "List": 1,
			"Maybe": 1, "Result": 2, "()": 0, "(,)": 2, "(,,)": 3},
		names:   map[string]*scheme{},
		rigid:   map[string]ty{},
		records: map[any]ty{},
	}
	a, b, d := &tvar{}, &tvar{}, &tvar{}
	variant := func(name string, args ...ty) variantOf { return variantOf{name, args} }
	c.addVariants(nil, tBool, variant("False"), variant("True"))
	c.addVariants(nil, con("Order"), variant("LT"), variant("EQ"), variant("GT"))
	c.addVariants([]*tvar{a}, con("Maybe", a), variant("Just", a), variant("Nothing"))
	c.addVariants([]*tvar{a, b}, con("Result", a, b), variant("Ok", b), variant("Err", a))
	c.addVariants([]*tvar{a}, con("List", a), variant("[]"), variant("::", a, con("List", a)))
	c.addVariants(nil, con("()"), variant("()"))
	c.addVariants([]*tvar{a, b}, con("(,)", a, b), variant("(,)", a, b))
	c.addVariants([]*tvar{a, b, d}, con("(,,)", a, b, d), variant("(,,)", a, b, d))
	for _, d := range parseTypes(coreTypes) {
		c.names["Core."+d.name] = c.annotation(d)
	}
	c.names["halt"] = &scheme{[]*tvar{a}, fn(tString, a)}
	return c
}

// parseTypes reads a list of names with their types.
func parseTypes(src string) []*valueDecl {
	p := &parser{tokens: lex(src), first: -1}
	var out []*valueDecl
	for p.peek().kind != end {
		p.item(func() {
			d := &valueDecl{name: p.take().text}
			p.take()
			d.declared = p.typ()
			out = append(out, d)
		})
	}
	return out
}

type variantOf struct {
	name string
	args []ty
}

func (c *checker) addVariants(vars []*tvar, result ty, variants ...variantOf) {
	var all []*constructor
	for i, v := range variants {
		t := result
		for j := len(v.args) - 1; j >= 0; j-- {
			t = fn(v.args[j], t)
		}
		all = append(all, &constructor{name: v.name, tag: uint32(i), arity: len(v.args), typ: &scheme{vars, t}})
	}
	for _, v := range all {
		v.all = all
		c.constructors[v.name] = v
	}
}

func (c *checker) fresh(needs constraint) *tvar { return &tvar{level: c.level, needs: needs} }

func (c *checker) instantiate(s *scheme) ty {
	if len(s.vars) == 0 {
		return s.typ
	}
	with := map[*tvar]ty{}
	for _, v := range s.vars {
		with[v] = c.fresh(v.needs)
	}
	return substitute(s.typ, with)
}

func substitute(t ty, with map[*tvar]ty) ty {
	switch t := prune(t).(type) {
	case *tvar:
		if to, ok := with[t]; ok {
			return to
		}
		return t
	case *tcon:
		if len(t.args) == 0 {
			return t
		}
		args := make([]ty, len(t.args))
		for i, a := range t.args {
			args[i] = substitute(a, with)
		}
		return &tcon{t.name, args}
	case *trec:
		fields := map[string]ty{}
		for name, f := range t.fields {
			fields[name] = substitute(f, with)
		}
		return &trec{fields, t.rest}
	}
	panic("compiler: unknown type")
}

// generalize lets the unknown types of a finished definition differ at each use.
// Unknown record fields are the exception: code has to be generated for one
// record, so its uses must agree on which.
func (c *checker) generalize(t ty) *scheme {
	s := &scheme{typ: t}
	seen := map[*tvar]bool{}
	var walk func(ty)
	walk = func(t ty) {
		t = prune(t)
		if v, ok := t.(*tvar); ok {
			if v.row {
				v.level = min(v.level, c.level)
			} else if v.rigid == "" && v.level > c.level && !seen[v] {
				seen[v] = true
				s.vars = append(s.vars, v)
			}
		}
		for _, p := range parts(t) {
			walk(p)
		}
	}
	walk(t)
	return s
}

// want reports a mismatch. format takes the type found, then the type needed.
func want(at Pos, found, needed ty, format string, args ...any) {
	if unify(found, needed) {
		return
	}
	names := typeNames{}
	text := fmt.Sprintf(format, append(args, "`"+names.show(found)+"`", "`"+names.show(needed)+"`")...)
	if inside(found, needed) || inside(needed, found) {
		text += " That would be a type that contains itself."
	}
	panic(&Error{"", at, text})
}

// inside reports whether t is an unknown type that is part of whole.
func inside(t, whole ty) bool {
	t = prune(t)
	if v, ok := t.(*tvar); !ok || v.rigid != "" {
		return false
	}
	for _, p := range parts(prune(whole)) {
		if prune(p) == t || inside(t, p) {
			return true
		}
	}
	return false
}

// declareTypes adds the types of a module.
func (c *checker) declareTypes(decls []*typeDecl) {
	for _, d := range decls {
		if _, ok := c.arity[d.name]; ok {
			fail(d.pos, "There is already a type called `%s`.", d.name)
		}
		c.arity[d.name] = len(d.vars)
		c.types[d.name] = d
	}
	for _, d := range decls {
		vars := map[string]ty{}
		var list []*tvar
		var args []ty
		for _, name := range d.vars {
			if vars[name] != nil {
				fail(d.pos, "The type `%s` has two variables called `%s`.", d.name, name)
			}
			v := &tvar{needs: needsOf(name)}
			vars[name] = v
			list = append(list, v)
			args = append(args, v)
		}
		unknown := func(name string) ty {
			fail(d.pos, "The type `%s` uses `%s`. Add it after the name: `%s %s`.", d.name, name, d.name, name)
			return nil
		}
		if d.alias != nil {
			t := c.convert(d.alias, vars, unknown, []string{d.name})
			if r, ok := d.alias.(*typeRecord); ok {
				// A record alias also makes a function that builds the record.
				var order []string
				for i := len(r.fields) - 1; i >= 0; i-- {
					t = fn(c.convert(r.fields[i].typ, vars, unknown, nil), t)
				}
				for _, f := range r.fields {
					order = append(order, f.name)
				}
				k := &constructor{name: d.name, arity: len(order), typ: &scheme{list, t}, fields: order}
				k.all = []*constructor{k}
				c.constructors[d.name] = k
			}
			continue
		}
		var variants []variantOf
		seen := map[string]bool{}
		for _, v := range d.variants {
			if seen[v.name] {
				fail(v.pos, "There is already a variant called `%s`.", v.name)
			}
			seen[v.name] = true
			out := variantOf{name: v.name}
			for _, a := range v.args {
				out.args = append(out.args, c.convert(a, vars, unknown, nil))
			}
			variants = append(variants, out)
		}
		c.addVariants(list, &tcon{d.name, args}, variants...)
	}
}

func needsOf(name string) constraint {
	switch strings.TrimRight(name, "0123456789") {
	case "comparable":
		return comparable
	case "appendable":
		return appendable
	case "compappend":
		return comparable | appendable
	}
	return 0
}

// convert turns written types into ty. inside lists the aliases being expanded.
func (c *checker) convert(t typ, vars map[string]ty, unknown func(string) ty, inside []string) ty {
	next := func(t typ) ty { return c.convert(t, vars, unknown, inside) }
	switch t := t.(type) {
	case *typeVar:
		if vars[t.name] == nil {
			vars[t.name] = unknown(t.name)
		}
		return vars[t.name]
	case *typeFunc:
		from := next(t.from)
		return fn(from, next(t.to))
	case *typeRecord:
		fields := map[string]ty{}
		for _, f := range t.fields {
			if fields[f.name] != nil {
				fail(f.pos, "This record has two fields called `%s`.", f.name)
			}
			fields[f.name] = next(f.typ)
		}
		return &trec{fields: fields}
	case *typeName:
		n, ok := c.arity[t.name]
		if !ok {
			fail(t.pos, "I cannot find a type called `%s`.", t.name)
		}
		if len(t.args) != n {
			fail(t.pos, "The type `%s` takes %s, but it is given %d.", t.name, count(n, "argument"), len(t.args))
		}
		var args []ty
		for _, a := range t.args {
			args = append(args, next(a))
		}
		d := c.types[t.name]
		if d == nil || d.alias == nil {
			return &tcon{t.name, args}
		}
		for _, name := range inside {
			if name == t.name {
				fail(t.pos, "The type alias `%s` contains itself. Use a custom type instead.", t.name)
			}
		}
		own := map[string]ty{}
		for i, v := range d.vars {
			own[v] = args[i]
		}
		return c.convert(d.alias, own, func(name string) ty {
			fail(d.pos, "The type `%s` uses `%s`. Add it after the name: `%s %s`.", d.name, name, d.name, name)
			return nil
		}, append(inside[:len(inside):len(inside)], t.name))
	}
	panic("compiler: unknown written type")
}

// enter adds names. As in Elm, a name may not hide another.
func (c *checker) enter(at Pos, names []string) {
	for _, n := range names {
		if c.names[n] != nil && n[0] != '$' {
			fail(at, "The name `%s` is already in use here. Pick another name.", n)
		}
		c.names[n] = mono(c.fresh(0))
	}
}

func (c *checker) leave(names []string) {
	for _, n := range names {
		delete(c.names, n)
	}
}

// definitions checks a block. Its names stay in view.
func (c *checker) definitions(decls []*valueDecl) {
	for _, d := range decls {
		c.enter(d.pos, declared(d))
	}
	for _, d := range decls {
		if d.declared != nil {
			c.names[d.name] = c.annotation(d)
		}
	}
	for _, group := range sortDecls(decls, true) {
		c.level++
		if d := group[0]; d.pattern != nil {
			// Taking a value apart does not generalize, so stay at this level.
			c.level--
			found := c.expr(d.body)
			want(d.pattern.at(), c.pattern(d.pattern), found, "This pattern is for %s, but the value is %s.")
			continue
		}
		types := make([]ty, len(group))
		for i, d := range group {
			if d.declared == nil {
				types[i] = c.fresh(0)
				c.names[d.name] = mono(types[i])
			}
		}
		for i, d := range group {
			if c.level == 1 {
				c.inside = d.name
			}
			if d.declared != nil {
				c.annotated(d)
			} else {
				want(d.pos, c.function(d.pos, d.args, d.body), types[i],
					"`%s` is defined as %[2]s, but it is used as %[3]s.", d.name)
			}
		}
		c.level--
		for i, d := range group {
			if d.declared == nil {
				c.names[d.name] = c.generalize(types[i])
			}
		}
	}
}

// annotation is the type others see for a definition with a written type.
func (c *checker) annotation(d *valueDecl) *scheme {
	s := &scheme{}
	vars := map[string]ty{}
	for name, t := range c.rigid {
		vars[name] = t
	}
	s.typ = c.convert(d.declared, vars, func(name string) ty {
		v := &tvar{needs: needsOf(name)}
		s.vars = append(s.vars, v)
		return v
	}, nil)
	return s
}

// annotated checks a definition against its written type.
func (c *checker) annotated(d *valueDecl) {
	outer := c.rigid
	defer func() { c.rigid = outer }()
	c.rigid = map[string]ty{}
	for name, t := range outer {
		c.rigid[name] = t
	}
	declared := c.convert(d.declared, c.rigid, func(name string) ty {
		return &tvar{level: c.level, needs: needsOf(name), rigid: name}
	}, nil)
	var names []string
	rest := declared
	for i, a := range d.args {
		f, ok := prune(rest).(*tcon)
		if !ok || f.name != "->" {
			fail(a.at(), "`%s` has %s here, but its type allows only %d.", d.name, count(len(d.args), "argument"), i)
		}
		names = append(names, boundNames(a)...)
		c.enter(a.at(), boundNames(a))
		want(a.at(), c.pattern(a), f.args[0], "This pattern is for %[2]s, but the type of `%[1]s` says %[3]s.", d.name)
		rest = f.args[1]
	}
	want(d.body.at(), c.expr(d.body), rest, "The body of `%s` is %s, but its type says %s.", d.name)
	c.leave(names)
}

func (c *checker) function(at Pos, args []pattern, body expr) ty {
	var names []string
	var types []ty
	for _, a := range args {
		names = append(names, boundNames(a)...)
		c.enter(a.at(), boundNames(a))
		types = append(types, c.pattern(a))
	}
	t := c.expr(body)
	c.leave(names)
	for i := len(types) - 1; i >= 0; i-- {
		t = fn(types[i], t)
	}
	return t
}

// pattern gives the type of values a pattern is for. Its names are in view.
func (c *checker) pattern(p pattern) ty {
	switch p := p.(type) {
	case *anyPattern:
		return c.fresh(0)
	case *namePattern:
		return c.names[p.name].typ
	case *aliasPattern:
		t := c.pattern(p.inner)
		unify(c.names[p.name].typ, t)
		return t
	case *intPattern:
		if p.char {
			return tChar
		}
		return tInt
	case *textPattern:
		return tString
	case *recordPattern:
		fields := map[string]ty{}
		for _, name := range p.fields {
			fields[name] = c.names[name].typ
		}
		r := &trec{fields, &tvar{level: c.level, row: true}}
		c.records[p] = r
		return r
	case *variantPattern:
		k := c.constructors[p.name]
		if k == nil || k.fields != nil {
			fail(p.pos, "I cannot find a variant called `%s`.", p.name)
		}
		if len(p.args) != k.arity {
			fail(p.pos, "`%s` holds %s, but this pattern has %d.", p.name, count(k.arity, "value"), len(p.args))
		}
		t := c.instantiate(k.typ)
		for _, a := range p.args {
			f := prune(t).(*tcon)
			want(a.at(), c.pattern(a), f.args[0], "This pattern is for %[2]s, but `%[1]s` holds %[3]s here.", p.name)
			t = f.args[1]
		}
		return t
	}
	panic(fmt.Sprintf("compiler: unknown pattern %T", p))
}

func (c *checker) lookup(e *nameExpr) ty {
	if s := c.names[e.name]; s != nil {
		t := c.instantiate(s)
		if e.name == codecAuto || e.name == codecAutoFrom {
			c.autos = append(c.autos, auto{e, t, c.inside})
		}
		return t
	}
	if k := c.constructors[e.name]; k != nil {
		return c.instantiate(k.typ)
	}
	fail(e.pos, "I cannot find anything called `%s`.", e.name)
	return nil
}

func ordinal(n int) string {
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		return fmt.Sprint(n, "st")
	case n%10 == 2:
		return fmt.Sprint(n, "nd")
	case n%10 == 3:
		return fmt.Sprint(n, "rd")
	}
	return fmt.Sprint(n, "th")
}

func (c *checker) expr(e expr) ty {
	switch e := e.(type) {
	case *nameExpr:
		return c.lookup(e)
	case *intExpr:
		return tInt
	case *textExpr:
		return tString
	case *charExpr:
		return tChar
	case *listExpr:
		var item ty = c.fresh(0)
		for _, i := range e.items {
			want(i.at(), c.expr(i), item, "This item is %s, but the ones before it are %s.")
		}
		return con("List", item)
	case *tupleExpr:
		var items []ty
		for _, i := range e.items {
			items = append(items, c.expr(i))
		}
		return &tcon{tupleName(len(items)), items}
	case *callExpr:
		return c.call(e)
	case *opExpr:
		return c.operator(e)
	case *lambdaExpr:
		return c.function(e.pos, e.args, e.body)
	case *ifExpr:
		want(e.test.at(), c.expr(e.test), tBool, "The condition of this `if` is %s, but it must be %s.")
		t := c.expr(e.then)
		want(e.other.at(), c.expr(e.other), t, "The `else` branch is %s, but the `then` branch is %s.")
		return t
	case *letExpr:
		c.definitions(e.decls)
		t := c.expr(e.body)
		for _, d := range e.decls {
			c.leave(declared(d))
		}
		return t
	case *caseExpr:
		subject := c.expr(e.subject)
		var result ty = c.fresh(0)
		for _, b := range e.branches {
			names := boundNames(b.pattern)
			c.enter(b.pattern.at(), names)
			want(b.pattern.at(), c.pattern(b.pattern), subject, "This pattern is for %s, but the value is %s.")
			want(b.body.at(), c.expr(b.body), result, "This branch is %s, but the ones before it are %s.")
			c.leave(names)
		}
		return result
	case *recordExpr:
		r := &trec{fields: map[string]ty{}}
		for _, f := range e.fields {
			if r.fields[f.name] != nil {
				fail(f.pos, "This record has two fields called `%s`.", f.name)
			}
			r.fields[f.name] = c.expr(f.value)
		}
		return r
	case *updateExpr:
		t := c.lookup(e.record)
		seen := map[string]bool{}
		for _, f := range e.fields {
			if seen[f.name] {
				fail(f.pos, "This changes the field `%s` twice.", f.name)
			}
			seen[f.name] = true
			field := c.field(f.pos, t, f.name)
			want(f.value.at(), c.expr(f.value), field, "This value is %[2]s, but the field `%[1]s` is %[3]s.", f.name)
		}
		c.records[e] = t
		return t
	case *fieldExpr:
		t := c.expr(e.record)
		c.records[e] = t
		return c.field(e.pos, t, e.name)
	case *accessorExpr:
		t := c.fresh(0)
		c.records[e] = t
		return fn(t, c.field(e.pos, t, e.name))
	}
	panic(fmt.Sprintf("compiler: unknown expression %T", e))
}

// field is the type of one field of a record.
func (c *checker) field(at Pos, record ty, name string) ty {
	t := c.fresh(0)
	if !unify(record, &trec{map[string]ty{name: t}, &tvar{level: c.level, row: true}}) {
		fail(at, "There is no field `%s` in `%s`.", name, typeNames{}.show(record))
	}
	return t
}

func (c *checker) call(e *callExpr) ty {
	what := "this function"
	if n, ok := e.fn.(*nameExpr); ok {
		what = "`" + n.name + "`"
	}
	t := c.expr(e.fn)
	for i, a := range e.args {
		if v, ok := prune(t).(*tvar); ok && v.rigid == "" {
			unify(v, fn(c.fresh(0), c.fresh(0)))
		}
		f, ok := prune(t).(*tcon)
		if !ok || f.name != "->" {
			if i == 0 {
				fail(e.pos, "I cannot call %s. It is `%s`, not a function.", what, typeNames{}.show(t))
			}
			fail(a.at(), "%s takes %s, but it is given %d.", upperFirst(what), count(i, "argument"), len(e.args))
		}
		want(a.at(), c.expr(a), f.args[0], "The %s argument to %s is %s, but it should be %s.", ordinal(i+1), what)
		t = f.args[1]
	}
	return t
}

func upperFirst(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func isName(t ty, name string) bool {
	k, ok := t.(*tcon)
	return ok && k.name == name
}

func (c *checker) operator(e *opExpr) ty {
	left, right := c.expr(e.left), c.expr(e.right)
	both := func(l, r ty) {
		want(e.left.at(), left, l, "The left side of `%s` is %s, but it should be %s.", e.op)
		want(e.right.at(), right, r, "The right side of `%s` is %s, but it should be %s.", e.op)
	}
	// allow explains in words what the types of comparable and appendable would not.
	allow := func(needs constraint, why string) {
		for _, side := range []struct {
			name string
			e    expr
			t    ty
		}{{"left", e.left, left}, {"right", e.right, right}} {
			t := prune(side.t)
			if _, open := t.(*tvar); open || satisfy(t, needs) {
				continue
			}
			hint := ""
			if isName(t, "Int") {
				hint = " `String.fromInt` turns a number into text."
			}
			fail(side.e.at(), "The %s side of `%s` is `%s`, but %s.%s", side.name, e.op, typeNames{}.show(t), why, hint)
		}
	}
	switch e.op {
	case "+", "-", "*", "//", "^":
		both(tInt, tInt)
		return tInt
	case "&&", "||":
		both(tBool, tBool)
		return tBool
	case "==", "/=":
		t := c.fresh(0)
		both(t, t)
		return tBool
	case "<", ">", "<=", ">=":
		allow(comparable, "only numbers, text, bytes and characters can be compared, and lists and pairs of those")
		t := c.fresh(comparable)
		both(t, t)
		return tBool
	case "++":
		allow(appendable, "`++` joins text, bytes or lists")
		t := c.fresh(appendable)
		both(t, t)
		c.records[e] = t
		return t
	case "::":
		t := c.fresh(0)
		both(t, con("List", t))
		return right
	case "|>":
		result := c.fresh(0)
		both(left, fn(left, result))
		return result
	case "<|":
		result := c.fresh(0)
		both(fn(right, result), right)
		return result
	case ">>", "<<":
		x, y, z := c.fresh(0), c.fresh(0), c.fresh(0)
		if e.op == ">>" {
			both(fn(x, y), fn(y, z))
		} else {
			both(fn(y, z), fn(x, y))
		}
		return fn(x, z)
	}
	panic("compiler: unknown operator " + e.op)
}

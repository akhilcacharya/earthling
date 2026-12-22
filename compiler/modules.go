package compiler

import (
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/akhilcacharya/earthling/std"
)

// importDecl is one import line.
type importDecl struct {
	pos      Pos
	name     string
	as       string
	exposing exposing
}

type exposing struct {
	all    bool
	values []token
	types  []exposedType
}

type exposedType struct {
	token
	open bool // with its variants
}

// exports is what other modules can see of a module, by short name.
type exports struct {
	values   map[string]bool
	types    map[string]bool
	variants map[string][]string // by type; a record alias has itself
	hidden   *module             // all that the module has, seen or not
}

func (m *module) variantsOf(d *typeDecl) []string {
	if d.alias != nil {
		if _, ok := d.alias.(*typeRecord); ok {
			return []string{d.name}
		}
		return nil
	}
	var names []string
	for _, v := range d.variants {
		names = append(names, v.name)
	}
	return names
}

func (m *module) exports() *exports {
	e := &exports{map[string]bool{}, map[string]bool{}, map[string][]string{}, m}
	values, types := map[string]*valueDecl{}, map[string]*typeDecl{}
	for _, d := range m.values {
		values[d.name] = d
	}
	for _, d := range m.types {
		types[d.name] = d
	}
	value := func(at Pos, name string) {
		d := values[name]
		if d == nil {
			fail(at, "This module exposes `%s` but does not define it.", name)
		}
		if d.declared == nil && m.header {
			fail(d.pos, "`%s` is exposed, so it needs a type annotation.", name)
		}
		e.values[name] = true
	}
	if m.exposing.all || !m.header {
		for _, d := range m.values {
			value(d.pos, d.name)
		}
		for _, d := range m.types {
			e.types[d.name] = true
			e.variants[d.name] = m.variantsOf(d)
		}
		return e
	}
	for _, t := range m.exposing.values {
		value(t.pos, t.text)
	}
	for _, t := range m.exposing.types {
		d := types[t.text]
		if d == nil {
			fail(t.pos, "This module exposes `%s` but does not define it.", t.text)
		}
		e.types[t.text] = true
		if t.open || d.alias != nil {
			e.variants[t.text] = m.variantsOf(d)
		}
	}
	return e
}

// Imported everywhere without being asked for. Every other standard module can
// be used by its full name, such as List.map.
var exposedByDefault = map[string]exposing{
	"Basics":  {all: true},
	"App":     {all: true},
	"Html":    {types: []exposedType{{token{text: "Html"}, false}}},
	"Codec":   {types: []exposedType{{token{text: "Codec"}, false}}},
	"Value":   {types: []exposedType{{token{text: "Value"}, true}}},
	"Time":    {types: []exposedType{{token{text: "Time"}, false}}},
	"Dict":    {types: []exposedType{{token{text: "Dict"}, false}}},
	"Set":     {types: []exposedType{{token{text: "Set"}, false}}},
	"BigDict": {types: []exposedType{{token{text: "BigDict"}, false}}},
	"Http":    {types: []exposedType{{token{text: "Request"}, false}, {token{text: "Response"}, false}, {token{text: "FetchError"}, true}}},
}

var stdExports = sync.OnceValue(func() map[string]*exports {
	out := map[string]*exports{}
	for name, src := range std.Modules() {
		func() {
			defer inFile(name + ".earth")
			out[name] = parse(src).exports()
		}()
	}
	return out
})

// inFile, when deferred, says which file an error is in.
func inFile(file string) {
	if r := recover(); r != nil {
		if e, ok := r.(*Error); ok && e.File == "" {
			e.File = file
		}
		panic(r)
	}
}

// loader finds every module a program needs, in an order where each comes after
// those it uses.
type loader struct {
	read    func(name string) (string, bool)
	exports map[string]*exports
	state   map[string]int // 1 while loading, 2 when done
	order   []*module
	clear   map[string]bool // standard modules that no file here is named after
}

func (l *loader) load(name, src string, isStd bool) *module {
	defer inFile(fileOf(name))
	l.state[name] = 1
	m := parse(src)
	m.std = isStd
	if m.name == "" {
		m.name = name
	} else if m.name != name && name != "Main" {
		fail(Pos{1, 1}, "This file holds the module `%s`, but I expected `%s`.", m.name, name)
	}
	// The core's own operations go by names that start like this.
	if !isStd && (m.name == "Core" || strings.HasPrefix(m.name, "Core.")) {
		fail(Pos{1, 1}, "A module may not be called `%s`. Pick another name.", m.name)
	}
	m.exported = m.exports() // before names become full ones
	newResolver(m, l).module()
	l.state[name] = 2
	l.order = append(l.order, m)
	return m
}

func fileOf(name string) string { return strings.ReplaceAll(name, ".", "/") + ".earth" }

// need makes sure a module's exports are known, or reports that it is missing.
func (l *loader) need(at Pos, name string) *exports {
	if e := stdExports()[name]; e != nil {
		return e
	}
	if e := l.exports[name]; e != nil {
		return e
	}
	src, ok := "", false
	if l.read != nil {
		src, ok = l.read(name)
	}
	if !ok {
		fail(at, "I cannot find a module called `%s`.", name)
	}
	if l.state[name] == 1 {
		fail(at, "The module `%s` ends up importing itself.", name)
	}
	l.exports[name] = l.load(name, src, false).exported
	return l.exports[name]
}

// clash reports a file that is named after a standard module. The name means that
// module, so the file would do nothing, and its author would never learn why.
func (l *loader) clash(at Pos, name string) {
	if l.read == nil || l.clear[name] || name == "Core" || stdExports()[name] == nil {
		return
	}
	if _, ok := l.read(name); ok {
		fail(at, "There is a file `%s` here, but the standard library already has a module called `%s`. Give the file and its module another name.", fileOf(name), name)
	}
	l.clear[name] = true
}

// use makes sure a module is compiled before the one that uses it.
func (l *loader) use(at Pos, name string) {
	if l.state[name] == 2 || name == "Core" {
		return
	}
	if l.state[name] == 1 {
		fail(at, "The module `%s` ends up using itself.", name)
	}
	if src, ok := std.Modules()[name]; ok {
		l.load(name, src, true)
	}
}

// resolver replaces the names in a module with full ones, such as List.map, so
// that later steps never have to think about modules.
type resolver struct {
	m      *module
	l      *loader
	values map[string][]string // each name as written, to all it could mean
	ctors  map[string][]string
	types  map[string][]string
	local  map[string]bool
}

func newResolver(m *module, l *loader) *resolver {
	r := &resolver{m, l, map[string][]string{}, map[string][]string{}, map[string][]string{}, map[string]bool{}}
	bring := func(e *exports, name, as string, x exposing) {
		add := func(to map[string][]string, short, full string, exposed bool) {
			if !slices.Contains(to[as+"."+short], full) {
				to[as+"."+short] = append(to[as+"."+short], full)
			}
			if exposed && !slices.Contains(to[short], full) {
				to[short] = append(to[short], full)
			}
		}
		for v := range e.values {
			add(r.values, v, name+"."+v, x.all || slices.ContainsFunc(x.values, func(t token) bool { return t.text == v }))
		}
		for t := range e.types {
			at := slices.IndexFunc(x.types, func(o exposedType) bool { return o.text == t })
			add(r.types, t, name+"."+t, x.all || at >= 0)
			for _, v := range e.variants[t] {
				add(r.ctors, v, name+"."+v, x.all || at >= 0 && (x.types[at].open || v == t))
			}
		}
	}
	for name, e := range stdExports() {
		if name != m.name {
			bring(e, name, name, exposedByDefault[name])
		}
	}
	// What a module imports itself wins over what everyone gets.
	defaults := *r
	r.values, r.ctors, r.types = map[string][]string{}, map[string][]string{}, map[string][]string{}
	for _, i := range m.imports {
		if !m.std {
			l.clash(i.pos, i.name)
		}
		e := l.need(i.pos, i.name)
		for _, t := range i.exposing.values {
			if !e.values[t.text] {
				fail(t.pos, "The module `%s` does not expose `%s`.", i.name, t.text)
			}
		}
		for _, t := range i.exposing.types {
			if !e.types[t.text] {
				fail(t.pos, "The module `%s` does not expose a type called `%s`.", i.name, t.text)
			}
		}
		bring(e, i.name, i.as, i.exposing)
		if stdExports()[i.name] == nil {
			l.use(i.pos, i.name)
		}
	}
	fill := func(to, from map[string][]string) {
		for k, v := range from {
			if to[k] == nil {
				to[k] = v
			}
		}
	}
	fill(r.values, defaults.values)
	fill(r.ctors, defaults.ctors)
	fill(r.types, defaults.types)
	for _, d := range m.values {
		r.values[d.name] = []string{m.name + "." + d.name}
	}
	for _, d := range m.types {
		r.types[d.name] = []string{m.name + "." + d.name}
		for _, v := range m.variantsOf(d) {
			r.ctors[v] = []string{m.name + "." + v}
		}
	}
	return r
}

func moduleOf(full string) string { return full[:strings.LastIndexByte(full, '.')] }

// short is a full name without its module.
func short(full string) string { return full[strings.LastIndexByte(full, '.')+1:] }

func (r *resolver) find(at Pos, table map[string][]string, name, what string) string {
	found := table[name]
	if len(found) == 0 {
		r.hidden(at, name)
		fail(at, "I cannot find %s called `%s`.", what, name)
	}
	if len(found) > 1 {
		fail(at, "`%s` could mean %s. Write the one you want in full.", name, strings.Join(found, " or "))
	}
	if module := moduleOf(found[0]); module != r.m.name {
		if !r.m.std {
			r.l.clash(at, module)
		}
		r.l.use(at, module)
	}
	return found[0]
}

// hidden reports a name that its module does have, but keeps to itself.
func (r *resolver) hidden(at Pos, full string) {
	if !strings.Contains(full, ".") {
		return
	}
	module, name := moduleOf(full), short(full)
	e := stdExports()[module]
	for _, i := range r.m.imports {
		if i.as == module {
			e, module = r.l.need(i.pos, i.name), i.name
		}
	}
	if e == nil || module == "Core" {
		return
	}
	for _, d := range e.hidden.values {
		if d.name == name || d.name == module+"."+name {
			fail(at, "The module `%s` has `%s`, but does not expose it.", module, name)
		}
	}
	for _, d := range e.hidden.types {
		if (d.name == name || d.name == module+"."+name) && !e.types[name] {
			fail(at, "The module `%s` has a type `%s`, but does not expose it.", module, name)
		}
		for _, v := range d.variants {
			if v.name == name || v.name == module+"."+name {
				fail(at, "The module `%s` keeps the variant `%s` to itself. To share it, the module can expose `%s(..)`.", module, name, strings.TrimPrefix(d.name, module+"."))
			}
		}
	}
}

func (r *resolver) module() {
	own := map[string]bool{}
	for _, d := range r.m.values {
		if own[d.name] {
			fail(d.pos, "The name `%s` is already in use here. Pick another name.", d.name)
		}
		own[d.name] = true
	}
	for _, d := range r.m.types {
		r.typ(d.alias)
		for i := range d.variants {
			for _, a := range d.variants[i].args {
				r.typ(a)
			}
			d.variants[i].name = r.m.name + "." + d.variants[i].name
		}
		d.name = r.m.name + "." + d.name
	}
	for _, d := range r.m.values {
		r.definition(d)
		d.name = r.m.name + "." + d.name
	}
}

func (r *resolver) definition(d *valueDecl) {
	r.typ(d.declared)
	r.scoped(d.args, func() { r.expr(d.body) })
}

func (r *resolver) typ(t typ) {
	switch t := t.(type) {
	case *typeFunc:
		r.typ(t.from)
		r.typ(t.to)
	case *typeRecord:
		for _, f := range t.fields {
			r.typ(f.typ)
		}
	case *typeName:
		if !builtinTypes[t.name] {
			t.name = r.find(t.pos, r.types, t.name, "a type")
		}
		for _, a := range t.args {
			r.typ(a)
		}
	}
}

var builtinTypes = map[string]bool{"Int": true, "String": true, "Bytes": true, "Char": true, "Bool": true,
	"Order": true, "List": true, "Maybe": true, "Result": true, "Box": true, "()": true, "(,)": true, "(,,)": true}

func (r *resolver) enter(at Pos, names []string) {
	for _, n := range names {
		own := slices.Contains(r.values[n], r.m.name+"."+n)
		if (own || r.local[n]) && n[0] != '$' {
			fail(at, "The name `%s` is already in use here. Pick another name.", n)
		}
		r.local[n] = true
	}
}

func (r *resolver) scoped(patterns []pattern, f func()) {
	var names []string
	for _, p := range patterns {
		r.pattern(p)
		r.enter(p.at(), boundNames(p))
		names = append(names, boundNames(p)...)
	}
	f()
	for _, n := range names {
		delete(r.local, n)
	}
}

func (r *resolver) pattern(p pattern) {
	switch p := p.(type) {
	case *aliasPattern:
		r.pattern(p.inner)
	case *variantPattern:
		p.name = r.constructor(p.pos, p.name)
		for _, a := range p.args {
			r.pattern(a)
		}
	}
}

// constructor resolves a variant. The few that syntax depends on have no module.
func (r *resolver) constructor(at Pos, name string) string {
	switch name {
	case "True", "False", "LT", "EQ", "GT", "Just", "Nothing", "Ok", "Err", "[]", "::", "()", "(,)", "(,,)":
		if _, ok := r.ctors[name]; !ok {
			return name
		}
	}
	return r.find(at, r.ctors, name, "a variant")
}

func (r *resolver) expr(e expr) {
	fields := func(fs []fieldValue) {
		for _, f := range fs {
			r.expr(f.value)
		}
	}
	all := func(es []expr) {
		for _, e := range es {
			r.expr(e)
		}
	}
	switch e := e.(type) {
	case *nameExpr:
		first, _ := utf8.DecodeRuneInString(short(e.name))
		switch {
		case r.local[e.name] || e.name == "halt" && r.values["halt"] == nil:
		case r.m.std && strings.HasPrefix(e.name, "Core."):
		case unicode.IsUpper(first):
			e.name = r.constructor(e.pos, e.name)
		default:
			e.name = r.find(e.pos, r.values, e.name, "anything")
		}
	case *listExpr:
		all(e.items)
	case *tupleExpr:
		all(e.items)
	case *callExpr:
		r.expr(e.fn)
		all(e.args)
	case *opExpr:
		r.expr(e.left)
		r.expr(e.right)
	case *lambdaExpr:
		r.scoped(e.args, func() { r.expr(e.body) })
	case *ifExpr:
		all([]expr{e.test, e.then, e.other})
	case *letExpr:
		for _, d := range e.decls {
			if d.pattern != nil {
				r.pattern(d.pattern)
			}
			r.enter(d.pos, declared(d))
		}
		for _, d := range e.decls {
			r.definition(d)
		}
		r.expr(e.body)
		for _, d := range e.decls {
			for _, n := range declared(d) {
				delete(r.local, n)
			}
		}
	case *caseExpr:
		r.expr(e.subject)
		for _, b := range e.branches {
			r.scoped([]pattern{b.pattern}, func() { r.expr(b.body) })
		}
	case *recordExpr:
		fields(e.fields)
	case *updateExpr:
		r.expr(e.record)
		fields(e.fields)
	case *fieldExpr:
		r.expr(e.record)
	}
}

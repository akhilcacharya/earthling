package compiler

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	codecAuto     = "Codec.auto"
	codecAutoFrom = "Codec.autoFrom"
)

// auto is a place where the compiler is to write a codec.
type auto struct {
	at     *nameExpr
	typ    ty     // of the name there
	inside string // the top-level definition it is part of
}

// writeCodecs writes the codecs that a module asked for. What it writes is ordinary
// source, and is checked like all other.
func (c *checker) writeCodecs(m *module, l *loader) {
	autos := c.autos
	c.autos = nil
	if m.name == "Codec" {
		return // where they are defined
	}
	for _, a := range autos {
		w := &codecWriter{c: c, m: m, l: l, pos: a.at.pos, inside: a.inside}
		if a.at.name == codecAuto {
			a.at.is = w.codec(prune(prune(a.typ).(*trec).fields["encode"]).(*tcon).args[0])
		} else {
			a.at.is = w.from(prune(a.typ).(*tcon).args[0])
		}
		want(a.at.pos, c.expr(a.at.is), a.typ, "The codec written here is %s, not %s.")
	}
}

type codecWriter struct {
	c       *checker
	m       *module
	l       *loader
	pos     Pos
	inside  string
	within  []*open // the types that are being written, from the outside in
	counter int
}

// open is a type whose codec is being written. If it turns up inside itself, the codec
// becomes a function, so that it can be used before it is complete.
type open struct {
	typ  ty
	name string // of that function, once needed
}

func (w *codecWriter) fresh() string {
	w.counter++
	return fmt.Sprintf("$c%d_%d_%d", w.pos.Line, w.pos.Col, w.counter)
}

// Short ways to write source.

func (w *codecWriter) name(s string) expr { return &nameExpr{pos: w.pos, name: s} }
func (w *codecWriter) text(s string) expr { return &textExpr{w.pos, s} }
func (w *codecWriter) call(f string, args ...expr) expr {
	return &callExpr{w.pos, w.name(f), args}
}
func (w *codecWriter) lambda(body expr, args ...string) expr {
	l := &lambdaExpr{pos: w.pos, body: body}
	for _, a := range args {
		l.args = append(l.args, w.bound(a))
	}
	return l
}
func (w *codecWriter) bound(name string) pattern { return &namePattern{w.pos, name} }
func (w *codecWriter) record(names []string, value func(string) expr) expr {
	r := &recordExpr{pos: w.pos}
	for _, n := range names {
		r.fields = append(r.fields, fieldValue{w.pos, n, value(n)})
	}
	return r
}

func (w *codecWriter) list(items []pattern) pattern {
	var p pattern = &variantPattern{pos: w.pos, name: "[]"}
	for _, i := range slices.Backward(items) {
		p = &variantPattern{w.pos, "::", []pattern{i, p}}
	}
	return p
}

// simple are the types with a codec of their own in the library. Their arguments, if
// any, need codecs too.
var simple = map[string]string{
	"Int": "int", "String": "string", "Bytes": "bytes", "Bool": "bool", "Char": "char", "()": "unit",
	"List": "list", "Maybe": "maybe", "Box": "box", "(,)": "pair", "(,,)": "triple",
	"Dict.Dict": "dict", "Set.Set": "set", "BigDict.BigDict": "bigDict", "Value.Value": "value",
}

func (w *codecWriter) codec(t ty) expr {
	t = prune(t)
	if len(w.within) > 50 {
		fail(w.pos, "I cannot write a codec for a type that goes on without end.")
	}
	for i, o := range w.within {
		if sameType(o.typ, t) {
			if o.name == "" {
				w.within[i].name = w.fresh()
			}
			unit := w.fresh()
			return w.call("Codec.lazy", w.lambda(w.call(o.name, w.name(unit)), unit))
		}
	}
	switch t := t.(type) {
	case *tvar:
		if t.rigid != "" {
			fail(w.pos, "I cannot write a codec here, as `%s` could be any type. Take a codec for it as an argument.", t.rigid)
		}
		fail(w.pos, "I cannot tell which type this codec is for. Give this definition a type annotation.")
	case *trec:
		if t.rest != nil {
			fail(w.pos, "I cannot tell every field of `%s`. Give this definition a type annotation.", typeNames{}.show(t))
		}
		if own := w.written(t); own != nil {
			return own
		}
		return w.whole(t, func() expr { return w.fields(t, "") })
	case *tcon:
		if f := simple[t.name]; f != "" {
			var args []expr
			for _, a := range t.args {
				args = append(args, w.codec(a))
			}
			if len(args) == 0 {
				return w.name("Codec." + f)
			}
			return w.call("Codec."+f, args...)
		}
		if t.name == "->" {
			fail(w.pos, "I cannot write a codec for `%s`, as a function cannot be saved.", typeNames{}.show(t))
		}
		if own := w.written(t); own != nil {
			return own
		}
		return w.whole(t, func() expr { return w.variants(t) })
	}
	panic("compiler: unknown type")
}

// whole writes the codec of a type that may be part of itself.
func (w *codecWriter) whole(t ty, write func() expr) expr {
	o := &open{typ: t}
	w.within = append(w.within, o)
	out := write()
	w.within = w.within[:len(w.within)-1]
	if o.name == "" {
		return out
	}
	unit := &variantPattern{pos: w.pos, name: "()"}
	return &letExpr{w.pos, []*valueDecl{{pos: w.pos, name: o.name, args: []pattern{unit}, body: out}},
		w.call(o.name, &tupleExpr{pos: w.pos})}
}

// written finds a codec that the programmer wrote for just this type.
func (w *codecWriter) written(t ty) expr {
	if len(w.within) == 0 && w.isItself(t) {
		return nil
	}
	var found []string
	look := func(name string) {
		s := w.c.names[name]
		if s == nil || len(s.vars) > 0 || slices.Contains(found, name) {
			return
		}
		if k, ok := prune(s.typ).(*tcon); ok && k.name == "->" {
			return
		} else if r, ok := prune(s.typ).(*trec); ok && r.rest == nil && sameType(r, w.codecOf(t)) {
			found = append(found, name)
		}
	}
	for _, d := range w.m.values {
		// One that is all Codec.auto would say the same as this one.
		n, isName := d.body.(*nameExpr)
		if d.declared != nil && d.name != w.inside && !(isName && n.name == codecAuto) {
			look(d.name)
		}
	}
	from := func(module string) {
		if e := w.l.exports[module]; e != nil {
			for _, v := range slices.Sorted(maps.Keys(e.values)) {
				look(module + "." + v)
			}
		}
	}
	for _, i := range w.m.imports {
		from(i.name)
	}
	if k, ok := t.(*tcon); ok && strings.Contains(k.name, ".") && moduleOf(k.name) != w.m.name {
		from(moduleOf(k.name))
	}
	if len(found) > 1 {
		fail(w.pos, "Both `%s` and `%s` are codecs for `%s`, so I cannot tell which one to use here.", found[0], found[1], typeNames{}.show(t))
	}
	if len(found) == 0 {
		return nil
	}
	return w.name(found[0])
}

// isItself is whether the definition being written is a codec for t. It then asks for a
// new one, and not for another that there may be.
func (w *codecWriter) isItself(t ty) bool {
	s := w.c.names[w.inside]
	if s == nil {
		return false
	}
	r, ok := prune(s.typ).(*trec)
	return ok && sameType(r, w.codecOf(t))
}

func (w *codecWriter) codecOf(t ty) ty {
	return &trec{fields: map[string]ty{"encode": fn(t, con("Value.Value")), "decode": fn(con("Value.Value"), con("Result", tString, t))}}
}

// from writes a codec that takes what is missing from a record.
func (w *codecWriter) from(t ty) expr {
	r, ok := prune(t).(*trec)
	if !ok || r.rest != nil {
		fail(w.pos, "`Codec.autoFrom` needs a whole record, but this is `%s`.", typeNames{}.show(t))
	}
	w.within = []*open{{typ: r}} // a record holds itself only through a custom type
	start := w.fresh()
	body := w.fields(r, start)
	if name := w.within[0].name; name != "" {
		unit := &variantPattern{pos: w.pos, name: "()"}
		body = &letExpr{w.pos, []*valueDecl{{pos: w.pos, name: name, args: []pattern{unit}, body: body}},
			w.call(name, &tupleExpr{pos: w.pos})}
	}
	w.within = nil
	return w.lambda(body, start)
}

// fields writes the codec of a record. start is the name of the one that has what is
// missing, or empty if nothing may be.
func (w *codecWriter) fields(r *trec, start string) expr {
	names := slices.Sorted(maps.Keys(r.fields))
	args := map[string]string{}
	var order []string
	for _, n := range names {
		args[n] = w.fresh()
		order = append(order, args[n])
	}
	made := w.record(names, func(n string) expr { return w.name(args[n]) })
	if len(names) > 0 {
		made = w.lambda(made, order...)
	}
	out := w.call("Codec.record", made)
	for _, n := range names {
		parts := []expr{w.text(n), &accessorExpr{w.pos, n}, w.codec(r.fields[n])}
		if start == "" {
			out = w.call("Codec.field", append(parts, out)...)
		} else {
			out = w.call("Codec.fieldOr", append(parts, &fieldExpr{w.pos, w.name(start), n}, out)...)
		}
	}
	out = w.call("Codec.done", out)
	if start != "" {
		all := &listExpr{pos: w.pos}
		for _, n := range names {
			all.items = append(all.items, w.text(n))
		}
		out = w.call("Codec.checked", all, out)
	}
	return out
}

// variants writes the codec of a custom type.
func (w *codecWriter) variants(t *tcon) expr {
	module := ""
	if strings.Contains(t.name, ".") {
		module = moduleOf(t.name)
	}
	if module != "" && module != w.m.name {
		e := w.l.exports[module]
		if e == nil {
			e = stdExports()[module]
		}
		if e == nil || len(e.variants[short(t.name)]) == 0 {
			fail(w.pos, "I cannot write a codec for `%s`, as the module `%s` keeps its inside to itself. That module could expose a codec for it.", typeNames{}.show(t), module)
		}
	}
	var all []*constructor
	for _, k := range w.c.constructors {
		if k.fields == nil && resultName(k) == t.name {
			all = k.all
			break
		}
	}
	if all == nil {
		fail(w.pos, "I cannot write a codec for `%s`.", typeNames{}.show(t))
	}

	let := &letExpr{pos: w.pos}
	take := func(from expr, field string) string {
		name := w.fresh()
		let.decls = append(let.decls, &valueDecl{pos: w.pos, name: name, body: &fieldExpr{w.pos, from, field}})
		return name
	}
	encode, decode := &caseExpr{pos: w.pos}, &caseExpr{pos: w.pos}
	var names []string
	for _, k := range all {
		names = append(names, short("."+k.name))
		var parts, saved []pattern
		var written, made []expr
		var steps []func(expr) expr
		typ := w.c.instantiate(k.typ)
		var types []ty
		for range k.arity {
			f := prune(typ).(*tcon)
			types = append(types, f.args[0])
			typ = f.args[1]
		}
		unify(typ, t)
		for _, a := range types {
			codec := w.fresh()
			let.decls = append(let.decls, &valueDecl{pos: w.pos, name: codec, body: w.codec(a)})
			encoder, decoder := take(w.name(codec), "encode"), take(w.name(codec), "decode")
			part, value, result := w.fresh(), w.fresh(), w.fresh()
			parts, saved = append(parts, w.bound(part)), append(saved, w.bound(value))
			written = append(written, w.call(encoder, w.name(part)))
			made = append(made, w.name(result))
			steps = append(steps, func(rest expr) expr {
				return w.call("Result.andThen", w.lambda(rest, result), w.call(decoder, w.name(value)))
			})
		}
		tag := names[len(names)-1]
		encode.branches = append(encode.branches, branch{&variantPattern{w.pos, k.name, parts},
			w.call("Value.VVariant", w.text(tag), &listExpr{w.pos, written})})
		var value expr = w.name(k.name)
		if len(made) > 0 {
			value = &callExpr{w.pos, value, made}
		}
		out := w.call("Ok", value)
		for _, step := range slices.Backward(steps) {
			out = step(out)
		}
		decode.branches = append(decode.branches, branch{&variantPattern{w.pos, "Value.VVariant", []pattern{&textPattern{w.pos, tag}, w.list(saved)}}, out})
	}
	from, to := w.fresh(), w.fresh()
	encode.subject, decode.subject = w.name(from), w.name(to)
	decode.branches = append(decode.branches, branch{&anyPattern{w.pos}, w.call("Codec.misfit", w.text(either(names)), w.name(to))})
	let.body = &recordExpr{w.pos, []fieldValue{{w.pos, "encode", w.lambda(encode, from)}, {w.pos, "decode", w.lambda(decode, to)}}}
	if len(let.decls) == 0 {
		return let.body
	}
	return let
}

func either(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// resultName is the type that a variant belongs to.
func resultName(k *constructor) string {
	t := prune(k.typ.typ)
	for range k.arity {
		t = prune(t.(*tcon).args[1])
	}
	if t, ok := t.(*tcon); ok {
		return t.name
	}
	return ""
}

// sameType is whether two types are equal as they are, with nothing left open.
func sameType(a, b ty) bool {
	a, b = prune(a), prune(b)
	switch a := a.(type) {
	case *tcon:
		b, ok := b.(*tcon)
		return ok && a.name == b.name && slices.EqualFunc(a.args, b.args, sameType)
	case *trec:
		b, ok := b.(*trec)
		return ok && a.rest == nil && b.rest == nil && maps.EqualFunc(a.fields, b.fields, sameType)
	}
	return a == b
}

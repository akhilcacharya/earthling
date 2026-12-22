package compiler

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ty is a type while it is being worked out: *tvar, *tcon or *trec.
type ty interface{}

type constraint int

const (
	comparable constraint = 1 << iota
	appendable
)

// tvar is a type not known yet, or, if rigid, one that an annotation says could
// be anything.
type tvar struct {
	is    ty // what it turned out to be, or nil
	level int
	needs constraint
	rigid string // its name in the annotation
	row   bool   // stands for the unknown fields of a record
}

// tcon is a named type. Functions are "->" with two arguments.
type tcon struct {
	name string
	args []ty
}

// trec is a record. rest is nil once every field is known.
type trec struct {
	fields map[string]ty
	rest   ty
}

// scheme is a type that can be used at any choice of its vars.
type scheme struct {
	vars []*tvar
	typ  ty
}

func con(name string, args ...ty) ty { return &tcon{name, args} }
func fn(from, to ty) ty              { return con("->", from, to) }
func mono(t ty) *scheme              { return &scheme{typ: t} }

var (
	tInt    = con("Int")
	tString = con("String")
	tBool   = con("Bool")
	tChar   = con("Char")
)

func prune(t ty) ty {
	for {
		v, ok := t.(*tvar)
		if !ok || v.is == nil {
			break
		}
		t = v.is
	}
	if r, ok := t.(*trec); ok && r.rest != nil {
		// Fold in fields found since.
		if more, ok := prune(r.rest).(*trec); ok {
			all := maps.Clone(r.fields)
			maps.Copy(all, more.fields)
			return &trec{all, more.rest}
		}
	}
	return t
}

func parts(t ty) []ty {
	switch t := t.(type) {
	case *tcon:
		return t.args
	case *trec:
		var out []ty
		for _, name := range slices.Sorted(maps.Keys(t.fields)) {
			out = append(out, t.fields[name])
		}
		if t.rest != nil {
			out = append(out, t.rest)
		}
		return out
	}
	return nil
}

func unify(a, b ty) bool {
	a, b = prune(a), prune(b)
	if a == b {
		return true
	}
	if v, ok := a.(*tvar); ok && v.rigid == "" {
		return bind(v, b)
	}
	if v, ok := b.(*tvar); ok && v.rigid == "" {
		return bind(v, a)
	}
	switch a := a.(type) {
	case *tcon:
		b, ok := b.(*tcon)
		if !ok || a.name != b.name || len(a.args) != len(b.args) {
			return false
		}
		for i := range a.args {
			if !unify(a.args[i], b.args[i]) {
				return false
			}
		}
		return true
	case *trec:
		b, ok := b.(*trec)
		return ok && unifyRecords(a, b)
	}
	return false
}

func unifyRecords(a, b *trec) bool {
	onlyA, onlyB := map[string]ty{}, map[string]ty{}
	for _, name := range slices.Sorted(maps.Keys(a.fields)) {
		if other, ok := b.fields[name]; !ok {
			onlyA[name] = a.fields[name]
		} else if !unify(a.fields[name], other) {
			return false
		}
	}
	for name, t := range b.fields {
		if _, ok := a.fields[name]; !ok {
			onlyB[name] = t
		}
	}
	// A shared field may have led back to one of these records and told more of it.
	if a2, b2 := prune(a).(*trec), prune(b).(*trec); a2 != a || b2 != b {
		return unifyRecords(a2, b2)
	}
	switch {
	case a.rest == nil && b.rest == nil:
		return len(onlyA) == 0 && len(onlyB) == 0
	case a.rest == nil:
		return len(onlyB) == 0 && unify(b.rest, &trec{onlyA, nil})
	case b.rest == nil:
		return len(onlyA) == 0 && unify(a.rest, &trec{onlyB, nil})
	}
	va, vb := prune(a.rest).(*tvar), prune(b.rest).(*tvar)
	if va == vb {
		return len(onlyA) == 0 && len(onlyB) == 0
	}
	rest := &tvar{level: min(va.level, vb.level), row: true}
	return unify(va, &trec{onlyB, rest}) && unify(vb, &trec{onlyA, rest})
}

func bind(v *tvar, t ty) bool {
	if o, ok := t.(*tvar); ok && o.rigid == "" {
		o.level = min(o.level, v.level)
		o.needs |= v.needs
		o.row = o.row || v.row
		v.is = o
		return true
	}
	if !fits(v, t) || !satisfy(t, v.needs) {
		return false
	}
	v.is = t
	return true
}

// fits checks that v does not occur in t, and that t holds nothing private to a
// definition inside the place v belongs to.
func fits(v *tvar, t ty) bool {
	t = prune(t)
	if o, ok := t.(*tvar); ok {
		if o == v || o.rigid != "" && o.level > v.level {
			return false
		}
		if o.rigid == "" {
			o.level = min(o.level, v.level)
		}
		return true
	}
	for _, p := range parts(t) {
		if !fits(v, p) {
			return false
		}
	}
	return true
}

func satisfy(t ty, needs constraint) bool {
	if needs == 0 {
		return true
	}
	switch t := prune(t).(type) {
	case *tvar:
		if t.rigid != "" {
			return t.needs&needs == needs
		}
		t.needs |= needs
		return true
	case *tcon:
		switch t.name {
		case "Int", "Char":
			return needs == comparable
		case "String", "Bytes":
			return true
		case "List":
			return satisfy(t.args[0], needs&comparable)
		case "(,)", "(,,)":
			if needs != comparable {
				return false
			}
			for _, a := range t.args {
				if !satisfy(a, comparable) {
					return false
				}
			}
			return true
		}
	}
	return false
}

// typeNames gives the unknown types in one message their letters.
type typeNames map[*tvar]string

func (n typeNames) show(t ty) string { return n.write(t, false) }

func (n typeNames) write(t ty, inner bool) string {
	wrap := func(s string) string {
		if inner {
			return "(" + s + ")"
		}
		return s
	}
	switch t := prune(t).(type) {
	case *tvar:
		if t.rigid != "" {
			return t.rigid
		}
		if n[t] == "" {
			base := [...]string{"", "comparable", "appendable", "compappend"}[t.needs]
			if base == "" {
				base = string(rune('a' + len(n)%26))
			}
			name := base
			for i := 1; slices.Contains(slices.Collect(maps.Values(n)), name); i++ {
				name = fmt.Sprint(base, i)
			}
			n[t] = name
		}
		return n[t]
	case *trec:
		var fields []string
		for _, name := range slices.Sorted(maps.Keys(t.fields)) {
			fields = append(fields, name+" : "+n.write(t.fields[name], false))
		}
		if t.rest != nil {
			fields = append(fields, "...")
		}
		if len(fields) == 0 {
			return "{}"
		}
		return "{ " + strings.Join(fields, ", ") + " }"
	case *tcon:
		switch t.name {
		case "->":
			from := prune(t.args[0])
			c, isCon := from.(*tcon)
			return wrap(n.write(from, isCon && c.name == "->") + " -> " + n.write(t.args[1], false))
		case "()":
			return "()"
		case "(,)", "(,,)":
			var items []string
			for _, a := range t.args {
				items = append(items, n.write(a, false))
			}
			return "( " + strings.Join(items, ", ") + " )"
		}
		s := short("." + t.name)
		for _, a := range t.args {
			s += " " + n.write(a, true)
		}
		if len(t.args) > 0 {
			return wrap(s)
		}
		return s
	}
	panic("compiler: unknown type")
}

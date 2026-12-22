package compiler

import (
	"fmt"
	"strings"

	"github.com/akhilcacharya/earthling/core"
	"github.com/akhilcacharya/earthling/named"
)

// constructor is one variant of a type.
type constructor struct {
	name  string
	tag   uint32
	arity int
	all   []*constructor // every variant of the type, by tag
	typ   *scheme
	// fields is set for the function a record alias makes: the fields it takes.
	fields []string
}

// row is a branch part way through matching: one pattern per subject still to be
// looked at, and the names bound so far.
type row struct {
	branch   int
	patterns []pattern
	names    []binding
}

// binding says what a name stands for.
type binding struct {
	name  string
	value named.Expr
}

// matcher turns nested patterns into matches that look at one level at a time.
type matcher struct {
	g    *generator
	at   Pos
	uses []int // how many places each branch is reached from
	leaf func(row) named.Expr
}

// match compiles branches over subjects, which are variables. Each branch body is
// built by body, once.
func (g *generator) match(at Pos, subjects []string, branches [][]pattern, body func(int) named.Expr) named.Expr {
	m := &matcher{g: g, at: at, uses: make([]int, len(branches))}
	var rows []row
	for i, ps := range branches {
		rows = append(rows, row{branch: i, patterns: ps})
	}
	m.leaf = func(r row) named.Expr {
		m.uses[r.branch]++
		return nil
	}
	m.rows(subjects, rows, func(missing string) string { return missing })
	for i, n := range m.uses {
		if n == 0 {
			fail(branches[i][0].at(), "This pattern can never be reached. The ones before it cover every value it fits.")
		}
	}

	// A branch reached from several places becomes a function called from each.
	bodies := make([]named.Expr, len(branches))
	for i := range branches {
		bodies[i] = body(i)
	}
	shared := map[int]string{}
	names := map[int][]string{}
	m.leaf = func(r row) named.Expr {
		if m.uses[r.branch] == 1 {
			e := bodies[r.branch]
			for _, b := range r.names {
				e = named.Let{Name: b.name, Value: b.value, Body: e}
			}
			return e
		}
		if shared[r.branch] == "" {
			shared[r.branch] = g.fresh()
			for _, b := range branches[r.branch] {
				names[r.branch] = append(names[r.branch], boundNames(b)...)
			}
			if names[r.branch] == nil {
				names[r.branch] = []string{"$none"}
			}
		}
		call := named.Call{Func: named.Var{Name: shared[r.branch]}}
		for _, name := range names[r.branch] {
			var arg named.Expr = named.Tag{}
			for _, b := range r.names {
				if b.name == name {
					arg = b.value
				}
			}
			call.Args = append(call.Args, arg)
		}
		return call
	}
	e := m.rows(subjects, rows, func(missing string) string { return missing })
	for i := range branches {
		if shared[i] != "" {
			f := named.Function{Args: names[i], Body: bodies[i]}
			e = named.Let{Name: shared[i], Value: named.Fn{Function: f}, Body: e}
		}
	}
	return e
}

func boundNames(p pattern) []string {
	switch p := p.(type) {
	case *namePattern:
		return []string{p.name}
	case *aliasPattern:
		return append(boundNames(p.inner), p.name)
	case *recordPattern:
		return p.fields
	case *variantPattern:
		var names []string
		for _, a := range p.args {
			names = append(names, boundNames(a)...)
		}
		return names
	}
	return nil
}

// settle binds names in r's pattern for a subject and returns what is left to
// check, or nil if anything fits.
func (m *matcher) settle(r *row, i int, subject string) pattern {
	value := named.Var{Name: subject}
	for {
		switch p := r.patterns[i].(type) {
		case *anyPattern:
			return nil
		case *namePattern:
			r.bind(p.name, value)
			r.patterns[i] = &anyPattern{p.pos}
			return nil
		case *aliasPattern:
			r.bind(p.name, value)
			r.patterns[i] = p.inner
		case *recordPattern:
			for _, name := range p.fields {
				r.bind(name, m.g.field(p.pos, p, value, name))
			}
			r.patterns[i] = &anyPattern{p.pos}
			return nil
		default:
			return p
		}
	}
}

func (r *row) bind(name string, value named.Expr) {
	r.names = append(r.names[:len(r.names):len(r.names)], binding{name, value})
}

func (r row) without(i int, extra ...pattern) row {
	r.patterns = without(r.patterns, i, extra...)
	return r
}

// without removes item i and puts extra in its place.
func without[T any](items []T, i int, extra ...T) []T {
	out := append([]T{}, items[:i]...)
	out = append(out, extra...)
	return append(out, items[i+1:]...)
}

// rows compiles the first row that fits. example completes a missing pattern for
// the subjects into one for the whole value, written as a comma separated list.
func (m *matcher) rows(subjects []string, rows []row, example func(string) string) named.Expr {
	if len(rows) == 0 {
		blanks := strings.TrimSuffix(strings.Repeat("_\x00", len(subjects)), "\x00")
		missing := strings.ReplaceAll(example(blanks), "\x00", " ")
		fail(m.at, "This does not cover every possibility. For example, nothing here fits: %s", missing)
	}
	// Copy, as settle changes patterns in place.
	fresh := make([]row, len(rows))
	column := -1
	for i, r := range rows {
		r.patterns = append([]pattern{}, r.patterns...)
		for c := range r.patterns {
			if m.settle(&r, c, subjects[c]) != nil && i == 0 && column < 0 {
				column = c
			}
		}
		fresh[i] = r
	}
	rows = fresh
	if column < 0 {
		return m.leaf(rows[0])
	}
	subject := named.Var{Name: subjects[column]}

	// others are the rows that fit when the value is none of those tested for.
	others := func() []row {
		var out []row
		for _, r := range rows {
			if _, ok := r.patterns[column].(*anyPattern); ok {
				out = append(out, r.without(column))
			}
		}
		return out
	}
	rest := without(subjects, column)
	fill := func(shown string) func(string) string {
		return func(missing string) string {
			parts := strings.Split(missing, "\x00")
			if missing == "" {
				parts = nil
			}
			return example(strings.Join(append(append(append([]string{}, parts[:column]...), shown), parts[column:]...), "\x00"))
		}
	}

	switch p := rows[0].patterns[column].(type) {
	case *variantPattern:
		all := m.g.constructors[p.name].all
		match := named.Match{Subject: subject}
		tested := map[uint32]bool{}
		for _, r := range rows {
			if v, ok := r.patterns[column].(*variantPattern); ok {
				tested[m.g.constructors[v.name].tag] = true
			}
		}
		for _, c := range all {
			if !tested[c.tag] {
				continue
			}
			var fields []string
			for range c.arity {
				fields = append(fields, m.g.fresh())
			}
			var fit []row
			for _, r := range rows {
				switch q := r.patterns[column].(type) {
				case *variantPattern:
					if q.name == c.name {
						fit = append(fit, r.without(column, q.args...))
					}
				case *anyPattern:
					blanks := make([]pattern, c.arity)
					for i := range blanks {
						blanks[i] = &anyPattern{q.pos}
					}
					fit = append(fit, r.without(column, blanks...))
				}
			}
			body := m.rows(without(subjects, column, fields...), fit, func(missing string) string {
				parts := strings.Split(missing, "\x00")
				if missing == "" {
					parts = nil
				}
				shown := showVariant(c, parts[column:column+c.arity])
				return example(strings.Join(without(append(parts[:column:column], append([]string{""}, parts[column+c.arity:]...)...), column, shown), "\x00"))
			})
			match.Cases = append(match.Cases, named.Case{Tag: c.tag, Names: fields, Body: body})
		}
		for _, c := range all {
			if !tested[c.tag] {
				blanks := strings.Split(strings.TrimSuffix(strings.Repeat("_,", c.arity), ","), ",")
				match.Else = m.rows(rest, others(), fill(showVariant(c, blanks[:c.arity])))
				break
			}
		}
		return match

	case *intPattern:
		match := named.Match{Subject: subject}
		tested := map[string]bool{}
		for _, r := range rows {
			q, ok := r.patterns[column].(*intPattern)
			if !ok || tested[q.num.String()] {
				continue
			}
			tested[q.num.String()] = true
			var fit []row
			for _, r := range rows {
				o, isInt := r.patterns[column].(*intPattern)
				if !isInt || o.num.Cmp(q.num) == 0 {
					fit = append(fit, r.without(column))
				}
			}
			match.Cases = append(match.Cases, named.Case{Number: &core.Number{Int: q.num},
				Body: m.rows(rest, fit, fill(q.num.String()))})
		}
		match.Else = m.rows(rest, others(), fill("_"))
		return match

	case *textPattern:
		var fit, unfit []row
		for _, r := range rows {
			q, isText := r.patterns[column].(*textPattern)
			if !isText || q.text == p.text {
				fit = append(fit, r.without(column))
			}
			if !isText || q.text != p.text {
				unfit = append(unfit, r)
			}
		}
		test := op("equal", subject, named.Lit{Value: core.Bytes(p.text)})
		return choose(test, m.rows(rest, fit, fill(fmt.Sprintf("%q", p.text))), m.rows(subjects, unfit, example))
	}
	panic("compiler: unknown pattern")
}

func showVariant(c *constructor, args []string) string {
	wrapped := make([]string, len(args))
	for i, a := range args {
		if strings.Contains(a, " ") && !strings.HasPrefix(a, "(") {
			a = "(" + a + ")"
		}
		wrapped[i] = a
	}
	switch c.name {
	case "::":
		return wrapped[0] + " :: " + args[1]
	case "()", "(,)", "(,,)":
		return "(" + strings.Join(args, ", ") + ")"
	}
	return strings.Join(append([]string{short("." + c.name)}, wrapped...), " ")
}

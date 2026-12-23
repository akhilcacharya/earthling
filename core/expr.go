package core

import "fmt"

// Expr is one of the nine expression forms.
type Expr interface{ isExpr() }

type (
	// Lit holds a Number, Bytes or Box.
	Lit struct{ Value Value }
	// Var counts back from the most recently bound variable.
	Var struct{ Index int }
	Let struct{ Value, Body Expr }
	// LetRec makes a group of functions that can all see each other.
	LetRec struct {
		Captures []int
		Members  []Member
		Body     Expr
	}
	Fn struct {
		Captures []int
		Member   []Member // always one
	}
	Call struct {
		Func Expr
		Args []Expr
	}
	MakeTag struct {
		Tag    uint32
		Fields []Expr
	}
	Match struct {
		Subject Expr
		Cases   []Case
		Else    Expr // nil if there is no fallback
	}
	Op struct {
		Code OpCode
		Args []Expr
	}
)

// Member is one function body and how many arguments it takes.
type Member struct {
	Args int
	Body Expr

	compiled *compiled // set when it first runs, and never saved
}

// Case fits a number if Number is set, and otherwise a tag and field count.
type Case struct {
	Number *Number
	Tag    uint32
	Fields int
	Body   Expr
}

func (*Lit) isExpr()     {}
func (*Var) isExpr()     {}
func (*Let) isExpr()     {}
func (*LetRec) isExpr()  {}
func (*Fn) isExpr()      {}
func (*Call) isExpr()    {}
func (*MakeTag) isExpr() {}
func (*Match) isExpr()   {}
func (*Op) isExpr()      {}

const maxNesting = 10_000

// Check reports whether e is well formed with the given number of variables in
// scope. The evaluator relies on this and does no checks of its own.
func Check(e Expr, scope int) error { return check(e, scope, 0) }

func check(e Expr, scope, depth int) error {
	if depth > maxNesting {
		return fmt.Errorf("expression nests more than %d deep", maxNesting)
	}
	sub := func(e Expr, scope int) error { return check(e, scope, depth+1) }
	all := func(es []Expr) error {
		for _, e := range es {
			if err := sub(e, scope); err != nil {
				return err
			}
		}
		return nil
	}
	group := func(captures []int, members []Member) error {
		for _, c := range captures {
			if c < 0 || c >= scope {
				return fmt.Errorf("captured variable %d is not in scope", c)
			}
		}
		return checkMembers(members, len(captures), depth+1)
	}
	switch e := e.(type) {
	case *Lit:
		switch e.Value.(type) {
		case Number, Bytes, Box:
			return nil
		}
		return fmt.Errorf("a literal must be a number, bytes or a box")
	case *Var:
		if e.Index < 0 || e.Index >= scope {
			return fmt.Errorf("variable %d is not in scope", e.Index)
		}
		return nil
	case *Let:
		if err := sub(e.Value, scope); err != nil {
			return err
		}
		return sub(e.Body, scope+1)
	case *LetRec:
		if err := group(e.Captures, e.Members); err != nil {
			return err
		}
		return sub(e.Body, scope+len(e.Members))
	case *Fn:
		if len(e.Member) != 1 {
			return fmt.Errorf("fn must have one body")
		}
		return group(e.Captures, e.Member)
	case *Call:
		if len(e.Args) == 0 {
			return fmt.Errorf("a call needs an argument")
		}
		if err := sub(e.Func, scope); err != nil {
			return err
		}
		return all(e.Args)
	case *MakeTag:
		return all(e.Fields)
	case *Match:
		if err := sub(e.Subject, scope); err != nil {
			return err
		}
		for _, c := range e.Cases {
			bound := c.Fields
			if c.Number != nil {
				bound = 0
			}
			if err := sub(c.Body, scope+bound); err != nil {
				return err
			}
		}
		if e.Else != nil {
			return sub(e.Else, scope)
		}
		return nil
	case *Op:
		if int(e.Code) >= len(ops) {
			return fmt.Errorf("there is no operation %d", e.Code)
		}
		if want := ops[e.Code].args; len(e.Args) != want {
			return fmt.Errorf("%s takes %d arguments, not %d", ops[e.Code].name, want, len(e.Args))
		}
		return all(e.Args)
	}
	return fmt.Errorf("missing expression")
}

func checkMembers(members []Member, captures, depth int) error {
	if len(members) == 0 {
		return fmt.Errorf("a function group is empty")
	}
	for _, m := range members {
		if m.Args < 1 {
			return fmt.Errorf("a function must take an argument")
		}
		if err := check(m.Body, captures+len(members)+m.Args, depth); err != nil {
			return err
		}
	}
	return nil
}

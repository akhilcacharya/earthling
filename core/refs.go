package core

// Refs calls f for every box a value refers to, including those in the code of
// its functions. It does not look inside the boxes.
func Refs(v Value, f func(Hash)) {
	todo := []Value{v}
	seen := map[*Member]bool{} // code shared by many functions is read once
	for len(todo) > 0 {
		v := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		switch v := v.(type) {
		case Box:
			f(v.Hash)
		case *Tagged:
			todo = append(todo, v.Fields...)
		case *Function:
			todo = append(todo, v.closure.captures...)
			todo = append(todo, v.applied...)
			if first := &v.closure.members[0]; !seen[first] {
				seen[first] = true
				memberRefs(v.closure.members, f)
			}
		}
	}
}

func memberRefs(ms []Member, f func(Hash)) {
	for _, m := range ms {
		exprRefs(m.Body, f)
	}
}

func exprRefs(e Expr, f func(Hash)) {
	all := func(es []Expr) {
		for _, e := range es {
			exprRefs(e, f)
		}
	}
	switch e := e.(type) {
	case *Lit:
		if b, ok := e.Value.(Box); ok {
			f(b.Hash)
		}
	case *Let:
		exprRefs(e.Value, f)
		exprRefs(e.Body, f)
	case *LetRec:
		memberRefs(e.Members, f)
		exprRefs(e.Body, f)
	case *Fn:
		memberRefs(e.Member, f)
	case *Call:
		exprRefs(e.Func, f)
		all(e.Args)
	case *MakeTag:
		all(e.Fields)
	case *Match:
		exprRefs(e.Subject, f)
		for _, c := range e.Cases {
			exprRefs(c.Body, f)
		}
		if e.Else != nil {
			exprRefs(e.Else, f)
		}
	case *Op:
		all(e.Args)
	}
}

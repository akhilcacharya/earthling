package core

import (
	"cmp"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha256"
	"math/big"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

// OpCode is an operation's number in the saved form. Never renumber these.
type OpCode uint32

type operation struct {
	name string
	args int
	run  func(*run, []Value) (Value, error)
}

// The operations that an evaluator treats in a way of its own.
const (
	opAdd     OpCode = 0
	opSub     OpCode = 1
	opMul     OpCode = 2
	opDiv     OpCode = 3
	opRem     OpCode = 4
	opCmp     OpCode = 5
	opEqual   OpCode = 16
	opGet     OpCode = 25
	opAttempt OpCode = 26
)

var ops [27]operation

// OpNamed finds an operation by the name used in docs/core.md.
func OpNamed(name string) (OpCode, bool) {
	for i, op := range ops {
		if op.name == name {
			return OpCode(i), true
		}
	}
	return 0, false
}

// Args is how many arguments an operation takes.
func (c OpCode) Args() int { return ops[c].args }

func init() {
	ops = [27]operation{
		{"add", 2, numbers(linear, func(a, b *big.Int) (Value, error) {
			if fits(a) && fits(b) {
				return Int(a.Int64() + b.Int64()), nil
			}
			return Number{new(big.Int).Add(a, b)}, nil
		})},
		{"sub", 2, numbers(linear, func(a, b *big.Int) (Value, error) {
			if fits(a) && fits(b) {
				return Int(a.Int64() - b.Int64()), nil
			}
			return Number{new(big.Int).Sub(a, b)}, nil
		})},
		{"mul", 2, numbers(product, func(a, b *big.Int) (Value, error) { return Number{new(big.Int).Mul(a, b)}, nil })},
		{"div", 2, numbers(product, func(a, b *big.Int) (Value, error) {
			q, _, err := divide(a, b)
			return Number{q}, err
		})},
		{"rem", 2, numbers(product, func(a, b *big.Int) (Value, error) {
			_, m, err := divide(a, b)
			return Number{m}, err
		})},
		{"cmp", 2, func(r *run, a []Value) (Value, error) {
			c, err := r.compare(a[0], a[1], true)
			return order(c), err
		}},
		{"shift", 2, shift},
		{"and", 2, numbers(linear, func(a, b *big.Int) (Value, error) { return Number{new(big.Int).And(a, b)}, nil })},
		{"or", 2, numbers(linear, func(a, b *big.Int) (Value, error) { return Number{new(big.Int).Or(a, b)}, nil })},
		{"xor", 2, numbers(linear, func(a, b *big.Int) (Value, error) { return Number{new(big.Int).Xor(a, b)}, nil })},

		{"length", 1, length},
		{"slice", 3, slice},
		{"join", 2, bytesOp(func(b []Bytes) (Value, error) { return b[0] + b[1], nil })},
		{"read", 2, read},
		{"tonumber", 1, bytesOp(func(b []Bytes) (Value, error) {
			return Number{new(big.Int).SetBytes([]byte(b[0]))}, nil
		})},
		{"tobytes", 1, toBytes},

		{"equal", 2, func(r *run, a []Value) (Value, error) {
			c, err := r.compare(a[0], a[1], false)
			return Bool(c == 0), err
		}},

		{"sha256", 1, bytesOp(func(b []Bytes) (Value, error) {
			h := sha256.Sum256([]byte(b[0]))
			return Bytes(h[:]), nil
		})},
		{"signpublic", 1, slowOp(func(b []Bytes) (Value, error) {
			if len(b[0]) != ed25519.SeedSize {
				return nil, &Halt{BadValue}
			}
			key := ed25519.NewKeyFromSeed([]byte(b[0]))
			return Bytes(key.Public().(ed25519.PublicKey)), nil
		})},
		{"sign", 2, slowOp(func(b []Bytes) (Value, error) {
			if len(b[0]) != ed25519.SeedSize {
				return nil, &Halt{BadValue}
			}
			return Bytes(ed25519.Sign(ed25519.NewKeyFromSeed([]byte(b[0])), []byte(b[1]))), nil
		})},
		{"verify", 3, slowOp(func(b []Bytes) (Value, error) {
			// Go panics on a key of the wrong length.
			return Bool(len(b[0]) == ed25519.PublicKeySize &&
				ed25519.Verify([]byte(b[0]), []byte(b[1]), []byte(b[2]))), nil
		})},
		{"shared", 2, slowOp(shared)},
		{"seal", 4, bytesOp(func(b []Bytes) (Value, error) {
			if len(b[0]) != chacha20poly1305.KeySize || len(b[1]) != chacha20poly1305.NonceSize {
				return nil, &Halt{BadValue}
			}
			aead, err := chacha20poly1305.New([]byte(b[0]))
			if err != nil {
				return nil, err
			}
			return Bytes(aead.Seal(nil, []byte(b[1]), []byte(b[3]), []byte(b[2]))), nil
		})},
		{"open", 4, bytesOp(func(b []Bytes) (Value, error) {
			if len(b[0]) != chacha20poly1305.KeySize || len(b[1]) != chacha20poly1305.NonceSize {
				return nil, &Halt{BadValue}
			}
			aead, err := chacha20poly1305.New([]byte(b[0]))
			if err != nil {
				return nil, err
			}
			plain, err := aead.Open(nil, []byte(b[1]), []byte(b[3]), []byte(b[2]))
			if err != nil {
				return nothing(), nil
			}
			return just(Bytes(plain)), nil
		})},

		{"put", 1, func(r *run, a []Value) (Value, error) { return r.put(a[0]) }},
		{"get", 1, func(r *run, a []Value) (Value, error) {
			b, ok := a[0].(Box)
			if !ok {
				return nil, &Halt{WrongKind}
			}
			return r.get(b)
		}},
		opAttempt: {"attempt", 2, nil}, // handled by the evaluator, as it runs code
	}
}

func just(v Value) Value { return Tag(0, v) }
func nothing() Value     { return Tag(1) }

var (
	orders = [3]Value{Tag(0), Tag(1), Tag(2)}
	truths = [2]Value{Tag(0), Tag(1)}
)

func order(c int) Value { return orders[c+1] }

// fits says whether a number is small enough that adding two cannot overflow.
func fits(n *big.Int) bool { return n.BitLen() < 63 }

func linear(a, b int64) int64 { return a + b }

// product grows with the work long multiplication does.
func product(a, b int64) int64 { return a + b + a*b/8 }

func numbers(handled func(a, b int64) int64, f func(a, b *big.Int) (Value, error)) func(*run, []Value) (Value, error) {
	return func(r *run, args []Value) (Value, error) {
		a, ok1 := args[0].(Number)
		b, ok2 := args[1].(Number)
		if !ok1 || !ok2 {
			return nil, &Halt{WrongKind}
		}
		if err := r.spendBytes(handled(int64(numberSize(a)), int64(numberSize(b)))); err != nil {
			return nil, err
		}
		return f(a.Int, b.Int)
	}
}

// slowOp is for signatures and shared secrets, each of which takes about as long as
// a thousand steps.
func slowOp(f func([]Bytes) (Value, error)) func(*run, []Value) (Value, error) {
	g := bytesOp(f)
	return func(r *run, args []Value) (Value, error) {
		if err := r.spend(1000); err != nil {
			return nil, err
		}
		return g(r, args)
	}
}

func bytesOp(f func([]Bytes) (Value, error)) func(*run, []Value) (Value, error) {
	return func(r *run, args []Value) (Value, error) {
		bs := make([]Bytes, len(args))
		total := int64(0)
		for i, a := range args {
			b, ok := a.(Bytes)
			if !ok {
				return nil, &Halt{WrongKind}
			}
			bs[i] = b
			total += int64(len(b))
		}
		if err := r.spendBytes(total); err != nil {
			return nil, err
		}
		return f(bs)
	}
}

// divide rounds down, so the remainder takes the sign of b.
func divide(a, b *big.Int) (*big.Int, *big.Int, error) {
	if b.Sign() == 0 {
		return nil, nil, &Halt{BadValue}
	}
	if a.Sign() >= 0 && b.Sign() > 0 && fits(a) && fits(b) {
		x, y := a.Int64(), b.Int64()
		return Int(x / y).Int, Int(x % y).Int, nil
	}
	q, m := new(big.Int).QuoRem(a, b, new(big.Int))
	if m.Sign() != 0 && m.Sign() != b.Sign() {
		q.Sub(q, big.NewInt(1))
		m.Add(m, b)
	}
	return q, m, nil
}

func shift(r *run, args []Value) (Value, error) {
	a, ok1 := args[0].(Number)
	n, ok2 := args[1].(Number)
	if !ok1 || !ok2 {
		return nil, &Halt{WrongKind}
	}
	size := int64(numberSize(a))
	if n.Int.Sign() <= 0 {
		if err := r.spendBytes(size); err != nil {
			return nil, err
		}
		// Shifting by the whole length already leaves only 0 or -1.
		by := uint(a.Int.BitLen())
		if m := new(big.Int).Neg(n.Int); m.IsUint64() && m.Uint64() < uint64(by) {
			by = uint(m.Uint64())
		}
		return Number{new(big.Int).Rsh(a.Int, by)}, nil
	}
	if !n.Int.IsInt64() {
		return nil, &Halt{OutOfBudget}
	}
	by := n.Int.Int64()
	if err := r.spendBytes(size + by/8); err != nil {
		return nil, err
	}
	if a.Int.Sign() == 0 {
		return a, nil
	}
	return Number{new(big.Int).Lsh(a.Int, uint(by))}, nil
}

func length(_ *run, args []Value) (Value, error) {
	b, ok := args[0].(Bytes)
	if !ok {
		return nil, &Halt{WrongKind}
	}
	return Int(int64(len(b))), nil
}

func slice(r *run, args []Value) (Value, error) {
	b, ok1 := args[0].(Bytes)
	start, ok2 := args[1].(Number)
	end, ok3 := args[2].(Number)
	if !ok1 || !ok2 || !ok3 {
		return nil, &Halt{WrongKind}
	}
	if start.Int.Sign() < 0 || start.Int.Cmp(end.Int) > 0 || end.Int.Cmp(big.NewInt(int64(len(b)))) > 0 {
		return nil, &Halt{BadValue}
	}
	from, to := start.Int.Int64(), end.Int.Int64()
	if err := r.spendBytes(to - from); err != nil {
		return nil, err
	}
	// Copy, so a small slice does not keep a large value in memory.
	return Bytes(strings.Clone(string(b[from:to]))), nil
}

func read(_ *run, args []Value) (Value, error) {
	b, ok1 := args[0].(Bytes)
	i, ok2 := args[1].(Number)
	if !ok1 || !ok2 {
		return nil, &Halt{WrongKind}
	}
	if i.Int.Sign() < 0 || i.Int.Cmp(big.NewInt(int64(len(b)))) >= 0 {
		return nil, &Halt{BadValue}
	}
	return Int(int64(b[i.Int.Int64()])), nil
}

func toBytes(r *run, args []Value) (Value, error) {
	n, ok := args[0].(Number)
	if !ok {
		return nil, &Halt{WrongKind}
	}
	if err := r.spendBytes(int64(numberSize(n))); err != nil {
		return nil, err
	}
	if n.Int.Sign() < 0 {
		return nil, &Halt{BadValue}
	}
	return Bytes(n.Int.Bytes()), nil
}

func shared(b []Bytes) (Value, error) {
	secret, err1 := ecdh.X25519().NewPrivateKey([]byte(b[0]))
	public, err2 := ecdh.X25519().NewPublicKey([]byte(b[1]))
	if err1 != nil || err2 != nil {
		return nil, &Halt{BadValue}
	}
	out, err := secret.ECDH(public)
	if err != nil { // only when the result is all zero
		return nothing(), nil
	}
	return just(Bytes(out)), nil
}

// compare gives the order of the first difference between two values, charging for
// each pair as it is visited. Boxes can be told apart but have no order.
func (r *run) compare(a, b Value, ordered bool) (int, error) {
	todo := [][2]Value{{a, b}}
	for len(todo) > 0 {
		pair := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		kinds, handled, result := false, 0, 0
		switch a := pair[0].(type) {
		case Number:
			if b, ok := pair[1].(Number); ok {
				kinds, handled = true, min(numberSize(a), numberSize(b))
				result = a.Int.Cmp(b.Int)
			}
		case Bytes:
			if b, ok := pair[1].(Bytes); ok {
				kinds, handled = true, min(len(a), len(b))
				result = strings.Compare(string(a), string(b))
			}
		case *Tagged:
			if b, ok := pair[1].(*Tagged); ok {
				kinds = true
				result = cmp.Or(cmp.Compare(a.Tag, b.Tag), cmp.Compare(len(a.Fields), len(b.Fields)))
				if result == 0 {
					for i := len(a.Fields) - 1; i >= 0; i-- {
						todo = append(todo, [2]Value{a.Fields[i], b.Fields[i]})
					}
				}
			}
		case Box:
			if b, ok := pair[1].(Box); ok && !ordered {
				kinds = true
				result = strings.Compare(string(a.Hash[:]), string(b.Hash[:]))
			}
		}
		if !kinds {
			return 0, &Halt{WrongKind}
		}
		if err := r.spendBytes(64 + int64(handled)); err != nil {
			return 0, err
		}
		if result != 0 {
			return result, nil
		}
	}
	return 0, nil
}

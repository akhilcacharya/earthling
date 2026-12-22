package compiler

import (
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

const lists = `
{- The list functions, {- in a nested comment -} too. -}

type Tree a
    = Leaf
    | Node (Tree a) a (Tree a)

map : (a -> b) -> List a -> List b
map f list =
    case list of
        [] ->
            []

        x :: xs ->
            f x :: map f xs

foldl : (a -> b -> b) -> b -> List a -> b
foldl f start list =
    case list of
        [] -> start
        x :: xs -> foldl f (f x start) xs

filter keep list =
    case list of
        [] -> []
        x :: xs ->
            if keep x then
                x :: filter keep xs
            else
                filter keep xs

range low high =
    let
        go n acc =
            if n < low then acc else go (n - 1) (n :: acc)
    in
    go high []

sum = foldl (+) 0

zip a b =
    case ( a, b ) of
        ( x :: xs, y :: ys ) -> ( x, y ) :: zip xs ys
        _ -> []

insert x tree =
    case tree of
        Leaf -> Node Leaf x Leaf
        Node l y r ->
            if x < y then
                Node (insert x l) y r
            else
                Node l y (insert x r)

toList tree =
    let
        walk t rest =
            case t of
                Leaf -> rest
                Node l x r -> walk l (x :: walk r rest)
    in
    walk tree []

factorial n =
    if n <= 1 then
        1
    else
        n * factorial (n - 1)

isEven n = if n == 0 then True else isOdd (n - 1)
isOdd n = if n == 0 then False else isEven (n - 1)
`

func value(t *testing.T, src string) (string, error) {
	t.Helper()
	p, err := Compile(src)
	if err != nil {
		return "", err
	}
	v, err := core.Decode(p.Boxes[p.Definitions["main"].Hash])
	if err != nil {
		t.Fatal(err)
	}
	return core.Show(v), nil
}

// list shows numbers the way core.Show does.
func list(items ...string) string {
	s := "(tag 0)"
	for i := len(items) - 1; i >= 0; i-- {
		s = "(tag 1 " + items[i] + " " + s + ")"
	}
	return s
}

func TestPrograms(t *testing.T) {
	t.Parallel()
	tests := []struct{ src, want string }{
		{`main = factorial 25`, "15511210043330985984000000"},
		{`main = map (\x -> x * x) (range 1 4)`, list("1", "4", "9", "16")},
		{`main = range 1 100000 |> filter isEven2 |> sum
isEven2 n = n - n // 2 * 2 == 0`, "2500050000"},
		{`main = zip [1, 2, 3] ["a", "b"]`, list(`(tag 0 1 "a")`, `(tag 0 2 "b")`)},
		{`main = [3, 1, 2, 5, 4] |> foldl insert Leaf |> toList`, list("1", "2", "3", "4", "5")},
		{`main = ( isEven 10, isOdd 10 )`, "(tag 0 (tag 1) (tag 0))"},
		{`main = map Just [1]`, list("(tag 0 1)")},
		{`main = [ -7 // 2, 7 // -2, 7 // 0, 7 - 2, 7-2, -(3) ]`, list("-3", "-3", "0", "5", "5", "-3")},
		{`main = 2 + 3 * 4 - 5 - 1`, "8"},
		{`main = (map ((+) 1) << map ((*) 2)) [1, 2]`, list("3", "5")},
		{`main = (map ((+) 1) >> map ((*) 2)) [1, 2]`, list("4", "6")},
		{`main = [1 <= 1, 1 >= 2, 1 > 0, 1 /= 1, True && False, False || True]`,
			list("(tag 1)", "(tag 0)", "(tag 1)", "(tag 0)", "(tag 0)", "(tag 1)")},
		{`main = False && loop 1
loop n = loop n`, "(tag 0)"},
		{`main =
    let
        ( a, b ) = pair
        pair = ( c, 2 )
        c = 1
        f ( x, _ ) y = x + y
    in
    f pair (a + b)`, "4"},
		{`main = let x = 1 in x`, "1"},
		// A branch reached two ways runs with the right names each time.
		{`pick p =
    case p of
        ( Just x, Just 0 ) -> [ x ]
        ( whole, Just y ) -> [ y, y ]
        ( _, _ ) as all -> [ 9 ]
main = ( pick ( Just 1, Just 0 ), pick ( Just 1, Just 5 ), pick ( Nothing, Just 6 ) )`,
			"(tag 0 " + list("1") + " " + list("5", "5") + " " + list("6", "6") + ")"},
		{`pick x =
    case x of
        "a" -> 1
        "b" -> 2
        _ -> 3
main = [ pick "a", pick "b", pick "\u{63}" ]`, list("1", "2", "3")},
		{`pick x =
    case x of
        [ 1, y ] -> y
        a :: (b :: _ as rest) -> b
        -1 :: _ -> 7
        _ -> 0
main = [ pick [ 1, 5 ], pick [ 1, 2, 3 ], pick [ -1 ], pick [] ]`, list("5", "2", "7", "0")},
		{`main = [ "ab" ++ "c", "" ++ "" ]`, list(`"abc"`, `""`)},
		{`main = [ 1, 2 ] ++ [] ++ [ 3 ]`, list("1", "2", "3")},
		{`main = [ 2 ^ 10, 3 ^ 0, 2 ^ -1, 2 ^ 3 ^ 2 ]`, list("1024", "1", "0", "512")},
		{`main = [ "a" < "b", [ 1, 2 ] < [ 1 ], ( 1, "z" ) < ( 2, "a" ) ]`, list("(tag 1)", "(tag 0)", "(tag 1)")},
		{`biggest : comparable -> comparable -> comparable
biggest a b = if a < b then b else a
main = ( biggest 1 2, biggest "x" "a" )`, `(tag 0 2 "x")`},
		// Records are in order of field name, whatever order they are written in.
		{`type alias Note = { text : String, id : Int }
rename : String -> Note -> Note
rename text note = { note | text = text }
main = [ rename "new" (Note "old" 1), { text = "b", id = 2 } ]`, list(`(tag 0 1 "new")`, `(tag 0 2 "b")`)},
		{`type alias Pair a = { left : a, right : a }
swap : Pair a -> Pair a
swap { left, right } = { left = right, right = left }
main = [ (swap { left = 1, right = 2 }).left, (swap (Pair 5 6)).right ]`, list("2", "5")},
		{`main = map .x [ { x = 1, y = "a" }, { y = "b", x = 2 } ]`, list("1", "2")},
		// The record is known only from how the function is used.
		{`getY r = r.inner.y
main = getY { inner = { x = 1, y = 2 } }`, "2"},
		{`pickFirst p =
    case p of
        ( { a }, Just { b } ) -> a + b
        ( { a, b }, Nothing ) -> a - b
main = [ pickFirst ( { a = 5, b = 1 }, Just { a = 0, b = 2 } ), pickFirst ( { a = 5, b = 1 }, Nothing ) ]`, list("7", "4")},
		// A local function may be used at two types.
		{`main = let twice g x = g (g x) in ( twice ((+) 1) 0, twice ((++) "a") "" )`, `(tag 0 2 "aa")`},
		// An inner annotation can use the type variables of the outer one.
		{`pairUp : a -> List a
pairUp x =
    let
        both : a -> List a
        both y = [ x, y ]
    in
    both x
main = pairUp 1`, list("1", "1")},
		{`main =
    case (case 1 of
        1 -> 2
        _ -> 3
    ) of
        2 -> "yes"
        _ -> "no"`, `"yes"`},
		// A field that both records share may hold more of the records themselves.
		{`inner p = p.pos
deep q = q.pos.pos + q.pos.tag
twice p = inner (inner p)
both w = ( twice w, deep w )
main = both { pos = { pos = 7, tag = 3 }, tag = 5 }`, "(tag 0 7 10)"},
		// A type that is written down counts within the group too.
		{`same : a -> a
same x = if 1 == 1 then x else other x
other y = same y
main = ( other 1, other "a" )`, `(tag 0 1 "a")`},
		{`type T = Élan | B
main = [ ( Élan, { é = 1 }.é ), ( B, { 文 = 2 }.文 ) ]`, list("(tag 0 (tag 0) 1)", "(tag 0 (tag 1) 2)")},
	}
	for _, tt := range tests {
		got, err := value(t, lists+"\n"+tt.src)
		if err != nil {
			t.Errorf("%s\n%v", tt.src, err)
		} else if got != tt.want {
			t.Errorf("%s\ngot  %s\nwant %s", tt.src, got, tt.want)
		}
	}
}

func TestTypes(t *testing.T) {
	t.Parallel()
	p, err := Compile(lists + `
lookup key pairs =
    case pairs of
        [] -> Nothing
        ( k, v ) :: rest -> if k == key then Just v else lookup key rest
top a b = if a < b then b else a
point x = { x = x, y = 1 }
both a = a ++ a
`)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"map":       "(a -> b) -> List a -> List b",
		"filter":    "(a -> Bool) -> List a -> List a",
		"sum":       "List Int -> Int",
		"zip":       "List a -> List b -> List ( a, b )",
		"insert":    "comparable -> Tree comparable -> Tree comparable",
		"toList":    "Tree a -> List a",
		"factorial": "Int -> Int",
		"isOdd":     "Int -> Bool",
		"lookup":    "a -> List ( a, b ) -> Maybe b",
		"top":       "comparable -> comparable -> comparable",
		"point":     "a -> { x : a, y : Int }",
		"both":      "appendable -> appendable",
	} {
		if got := p.Types[name]; got != want {
			t.Errorf("%s : %s\nwant %s", name, got, want)
		}
	}
}

func TestMistakes(t *testing.T) {
	t.Parallel()
	tests := []struct{ src, want string }{
		{"main = x", "1:8: I cannot find anything called `x`."},
		{"main = 1.5", "whole numbers only"},
		{"main = 4 / 2", "Use `//`"},
		{"main = (1", "1:10: I was expecting `,` or `)`"},
		{"main = \"abc", "closing quote"},
		{"main = 1\n 2 = 3", "I thought this definition was finished"},
		{"main = 1\nmain = 2", "2:1: The name `main` is already in use"},
		{"f x = let x = 1 in x", "already in use"},
		{"f x x = 1", "already in use"},
		{"main = main + 1", "defined in terms of itself"},
		{"a = b\nb = a", "defined in terms of itself"},
		{"main = 1 == 1 == True", "cannot be chained"},
		{"type A = B | B", "already a variant called `B`"},
		{"main = Just 1 2", "`Just` takes 1 argument, but it is given 2."},
		{"f x = case x of\n  Just -> 1", "`Just` holds 1 value, but this pattern has 0."},
		{"f x = case x of\n  Just y -> 1", "nothing here fits: Nothing"},
		{"f x = case x of\n  Just (Just y) -> 1\n  Nothing -> 1", "nothing here fits: Just Nothing"},
		{"f x = case x of\n  ( [], _ ) -> 1\n  ( _, Just 1 ) -> 1\n  ( _, Nothing ) -> 1", "nothing here fits: (_ :: _, Just _)"},
		{"f x = case x of\n  1 -> 1", "nothing here fits: _"},
		{"f (Just x) = x", "nothing here fits: Nothing"},
		{"f x = case x of\n  y -> 1\n  1 -> 1", "3:3: This pattern can never be reached"},
		{"f x = case x of\n  Just y -> 1\n  LT -> 1", "This pattern is for `Order`, but the value is `Maybe a`."},
		{"f x = case x of\n  1 -> 1\n  \"a\" -> 1\n  _ -> 2", "This pattern is for `String`, but the value is `Int`."},
		{"main = f 1\nf x = x + \"a\"", "2:11: The right side of `+` is `String`, but it should be `Int`."},
		{"main = halt \"stop\"", "no case fits"},
		{"main = [ 1, \"a\" ]", "This item is `String`, but the ones before it are `Int`."},
		{"main = if 1 then 2 else 3", "condition of this `if` is `Int`"},
		{"main = if True then 2 else \"a\"", "`else` branch is `String`"},
		{"f x = x x", "contains itself"},
		{"main = 1 2", "It is `Int`, not a function"},
		{"f : Int -> String\nf x = x", "The body of `f` is `Int`, but its type says `String`."},
		{"f : a -> b\nf x = x", "The body of `f` is `a`, but its type says `b`."},
		{"f : a -> Int\nf x = x", "The body of `f` is `a`"},
		{"f : a -> a -> Bool\nf x y = x < y", "should be `comparable`"},
		{"f : Int -> Int\nf x y = x", "its type allows only 1"},
		{"main = (\\x -> x) < (\\x -> x)", "can be compared"},
		{"main = 1 ++ 2", "joins text, bytes or lists. `String.fromInt`"},
		{"main = \"a\" ++ 2", "1:15: The right side of `++` is `Int`"},
		{"f x = x ++ [ 1 ]\nmain = f \"a\"", "should be `List Int`"},
		{"f : Foo\nf = 1", "cannot find a type called `Foo`"},
		{"f : Maybe\nf = Nothing", "`Maybe` takes 1 argument, but it is given 0"},
		{"type A = B c", "uses `c`"},
		{"type alias A = List A", "contains itself"},
		{"f g = ( g 1, g \"a\" )", "The 1st argument to `g` is `String`, but it should be `Int`."},
		{"main = { a = 1 }.b", "There is no field `b` in `{ a : Int }`."},
		{"f r = r.a", "I cannot tell which record this is"},
		{"f r = { r | a = 1 }\nmain = f { a = \"x\" }", "The 1st argument to `f`"},
		{"main = { a = 1, a = 2 }", "two fields called `a`"},
		{"f : { a : Int } -> Int\nf { b } = 1", "This pattern is for"},
		{"f : Int", "no definition after it"},
		{"\tmain = 1", "tab"},
		{"f : { age : Int } -> { age : Int }\nf r = { r | age = \"x\" }", "This value is `String`, but the field `age` is `Int`."},
		{"f : Int -> Int\nf \"a\" = 1", "This pattern is for `String`, but the type of `f` says `Int`."},
		{"type W = W Int\nf w = case w of\n  W \"a\" -> 1\n  _ -> 2", "This pattern is for `String`, but `W` holds `Int` here."},
		{"both w = ( twice w, deep w )\ninner p = p.pos\ndeep q = q.pos.pos + q.pos.tag\ntwice p = inner (inner p)\nmain = both { pos = { pos = 7, tag = \"a\" }, tag = 5 }", "The 1st argument to `both`"},
		{"x : Int\nx = f 1\nf n = x", "defined in terms of itself"},
	}
	for _, tt := range tests {
		_, err := Compile(tt.src)
		if err == nil {
			t.Errorf("%q was accepted", tt.src)
		} else if !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q\ngot  %v\nwant %s", tt.src, err, tt.want)
		}
	}
}

// No input may crash the compiler.
func FuzzCompile(f *testing.F) {
	f.Add(lists)
	f.Add("type alias R a = { a : Int, b : a }\nf : R a -> comparable -> Int\nf r x = { r | a = 1 }.a\ng = .b (R 1 \"x\") ++ \"y\"")
	f.Add("f x = case x of\n  ( [], _ ) -> 1\n  ( _, Just 1 ) -> let y = \"a\" in 2\n  _ -> 3")
	f.Add("type T a = L | N { l : T a, x : ( Int, a ) }\ntype alias R = { t : T (Maybe Int), d : Dict String R2 }\ntype alias R2 = { b : List Bytes }\nc : Codec R\nc = Codec.autoFrom { t = L, d = Dict.empty }\nm = Codec.auto.encode (N { l = L, x = ( 1, 'a' ) })")
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) < 4000 {
			_, _ = compile(src, nil, 10_000, false)
		}
	})
}

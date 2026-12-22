package compiler

import (
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

// Each line must be True.
const libraryChecks = `
List.sort [ 3, 1, 2 ] == [ 1, 2, 3 ]
List.sortBy Tuple.second [ ( "a", 2 ), ( "b", 1 ), ( "c", 2 ) ] == [ ( "b", 1 ), ( "a", 2 ), ( "c", 2 ) ]
List.sort (List.range 1 500 |> List.map (\n -> modBy 503 (n * 211))) |> List.map2 (\a b -> a <= b) (List.sort (List.range 1 1)) |> List.all identity
List.partition (\n -> n > 2) [ 1, 2, 3, 4 ] == ( [ 3, 4 ], [ 1, 2 ] )
List.intersperse 0 [ 1, 2, 3 ] == [ 1, 0, 2, 0, 3 ]
List.maximum [ 2, 9, 4 ] == Just 9
( modBy 3 -1, remainderBy 3 -1, -7 // 2 ) == ( 2, -1, -3 )
String.length "héllo 🎉" == 7
String.fromList (String.toList "héllo 🎉 €") == "héllo 🎉 €"
List.map Char.toCode (String.toList "é€🎉") == [ 0xE9, 0x20AC, 0x1F389 ]
String.split ", " "a, b, , c" == [ "a", "b", "", "c" ]
String.replace "ab" "x" "abcab" == "xcx"
String.trim "  a b \n" == "a b"
String.trim "   " == ""
( String.fromInt -120, String.fromInt 0 ) == ( "-120", "0" )
( String.toInt "-42", String.toInt "4x", String.toInt "" ) == ( Just -42, Nothing, Nothing )
String.toInt "-" == Nothing
String.padLeft 3 '0' "7" == "007"
String.contains "lo w" "hello world" && not (String.contains "x" "hello")
Bytes.toHex (Bytes.fromInt 4 258) == "00000102"
Maybe.map Bytes.toHex (Bytes.fromHex "00fFa1") == Just "00ffa1"
Bytes.fromHex "0g" == Nothing && Bytes.fromHex "" == Just Bytes.empty && Maybe.map Bytes.toHex (Bytes.fromHex (String.repeat 70 "00" ++ String.repeat 70 "9F")) == Just (String.repeat 70 "00" ++ String.repeat 70 "9f") && Bytes.fromHex "abc" == Nothing
Bytes.toString (Bytes.fromList [ 0xC0, 0x80 ]) == Nothing
Bytes.toString (Bytes.fromList [ 0xED, 0xA0, 0x80 ]) == Nothing
Bytes.toString (Bytes.fromString "é€🎉") == Just "é€🎉"
Bytes.toString (Bytes.fromString (String.repeat 300 "a" ++ "é€🎉" ++ String.repeat 300 "b")) == Just (String.repeat 300 "a" ++ "é€🎉" ++ String.repeat 300 "b")
Bytes.toString (Bytes.fromString (String.repeat 128 "a") ++ Bytes.fromList [ 128 ] ++ Bytes.fromString (String.repeat 200 "b")) == Nothing
Bytes.toString (Bytes.fromString (String.repeat 255 "a") ++ Bytes.fromList [ 0xC3 ]) == Nothing
Html.toText (Html.p [ Html.class "a\"b", Html.onClick 1 ] [ Html.text "<i>&'" ]) == "<p class=\"a&quot;b\">&lt;i&gt;&amp;&#39;</p>"
Html.toText (Html.node "script" [] [ Html.text "x<y" ]) == "x&lt;y"
Html.toText (Html.a [ Html.href "javascript:alert(1)", Html.attribute "onclick" "x" ] []) == "<a></a>"
Html.toText (Html.input [ Html.attribute "name" "who" ] []) == "<input name=\"who\">"
Http.formFields (Bytes.fromString "a=1&b=x%20y+z%C3%A9&c&d=1=2") == [ ( "a", "1" ), ( "b", "x y zé" ), ( "c", "" ), ( "d", "1=2" ) ]
Http.formFields (Bytes.fromString "a=%ff&b=%4&c=%zz&d=%&%41=1") == [ ( "A", "1" ) ]
Http.formFields Bytes.empty == []
Bytes.concat (List.map (Bytes.fromInt 1) [ 1, 2, 3 ]) == Bytes.fromList [ 1, 2, 3 ]
Bytes.slice 2 99 (Bytes.fromString "abcd") == Bytes.fromString "cd"
Dict.toList (List.foldl (\n d -> Dict.insert (modBy 101 (n * 37)) n d) Dict.empty (List.range 1 100)) |> List.map Tuple.first |> (==) (List.range 1 100)
Dict.size (List.foldl Dict.remove (Dict.fromList (List.map (\n -> ( n, n )) (List.range 1 200))) (List.range 50 149)) == 100
Dict.get "b" (Dict.fromList [ ( "a", 1 ), ( "b", 2 ) ]) == Just 2
Dict.keys (Dict.union (Dict.singleton 1 "a") (Dict.fromList [ ( 1, "b" ), ( 2, "c" ) ])) == [ 1, 2 ]
Set.toList (Set.fromList [ 3, 1, 3 ]) == [ 1, 3 ]
List.map Tuple.first (BigDict.toList big) == List.range 0 999
BigDict.get 637 big == Just (637 * 2)
BigDict.get 1000 big == Nothing
BigDict.toList (List.foldl BigDict.remove big (List.range 0 998)) == [ ( 999, 1998 ) ]
BigDict.toList (List.foldl BigDict.remove big (List.range 0 999)) == []
Value.fromBytes (Value.toBytes sample) == Just sample
Value.fromBytes (Value.toBytes sample ++ Bytes.fromInt 1 0) == Nothing
List.all (\n -> Value.fromBytes (Bytes.left n (Value.toBytes sample)) == Nothing) (List.range 0 (Bytes.length (Value.toBytes sample) - 1))
Value.fromBytes (Bytes.fromInt 1 4 ++ Bytes.fromInt 4 -1) == Nothing
Json.encode sample == "{\"n\":-5,\"t\":\"a\\\"\\n\\u0001é\",\"l\":[1,\"00ff\"],\"b\":[true,null,[\"V\",3]]}"
Time.toText 1798152367000 == "2026-12-24 22:46:07"
Time.toText 951782400000 == "2000-02-29 00:00:00"
Time.toText -1000 == "1969-12-31 23:59:59"
Bytes.toHex (Hash.hmac (Bytes.fromString "Jefe") (Bytes.fromString "what do ya want for nothing?")) == "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"
Codec.bool.decode (Codec.bool.encode True) == Ok True
(Codec.dict Codec.string Codec.int).decode ((Codec.dict Codec.string Codec.int).encode (Dict.singleton "a" 1)) == Ok (Dict.singleton "a" 1)
new.decode (old.encode { a = 1 }) == Ok { a = 1, b = "none" }
new.decode (VRecord [ ( "b", VText "x" ) ]) == Err "missing field a"
Result.map BigDict.toList (table.decode (table.encode big)) == Ok (BigDict.toList big)
Result.map BigDict.toList (table.decode (list.encode (BigDict.toList big))) == Ok (BigDict.toList big)
Result.map BigDict.toList (table.decode (list.encode (List.reverse (BigDict.toList big)))) == Ok (BigDict.toList big)
Result.map BigDict.toList (table.decode (list.encode [])) == Ok []
BigDict.get 637 kept == Just (637 * 2) && BigDict.get 1000 kept == Nothing && BigDict.member 0 kept && not (BigDict.member -1 kept)
BigDict.toList (BigDict.insert 637 1 kept) == BigDict.toList (BigDict.insert 637 1 big)
BigDict.toList (List.foldl BigDict.remove kept (List.range 0 998)) == [ ( 999, 1998 ) ]
BigDict.toList (List.foldl BigDict.remove kept (List.range 0 999)) == []
BigDict.toList (List.foldl (\n d -> BigDict.insert n n d) (List.foldl BigDict.remove kept (List.range 0 999)) (List.range 0 99)) == List.map (\n -> ( n, n )) (List.range 0 99)
table.encode kept == table.encode (Result.withDefault BigDict.empty (table.decode (table.encode kept)))
Value.toBytes (table.encode kept) == Value.toBytes (list.encode (BigDict.toList big))
Json.encode (table.encode (BigDict.fromList [ ( 1, 2 ) ])) == "[[1,2]]"
Result.map BigDict.toList (words.decode (table.encode big)) == Ok (Dict.toList (Dict.fromList (List.map (\( k, v ) -> ( String.fromInt k, v )) (BigDict.toList big))))
(Codec.bigDict Codec.int Codec.string).decode (table.encode big) == Err "expected text"
(Codec.bigDict Codec.string Codec.int).decode (table.encode big) == Err "expected text"
List.length (Table.sample 5 (Table.fromSorted (List.range 0 9999 |> List.map (\n -> ( n, n ))))) >= 12
List.map Tuple.first (Table.sample 9999 (Table.fromSorted (List.range 0 9999 |> List.map (\n -> ( n, n ))))) == List.range 0 9999
(Codec.oneOf [ new, Codec.map (\n -> { a = n, b = "" }) .a Codec.int ]).decode (VInt 7) == Ok { a = 7, b = "" }
`

const libraryNames = `
big = List.foldl (\n d -> BigDict.insert (modBy 1000 (n * 607)) (modBy 1000 (n * 607) * 2) d) BigDict.empty (List.range 0 999)

sample =
    VRecord
        [ ( "n", VInt -5 )
        , ( "t", VText "a\"\n\u{1}é" )
        , ( "l", VList [ VInt 1, VBytes (Bytes.fromList [ 0, 255 ]) ] )
        , ( "b", VList [ VVariant "True" [], VVariant "Nothing" [], VVariant "V" [ VInt 3 ] ] )
        ]

table : Codec (BigDict Int Int)
table = Codec.bigDict Codec.int Codec.int

list : Codec (List ( Int, Int ))
list = Codec.list (Codec.pair Codec.int Codec.int)

-- The same keys as text, which sort in another way.
words : Codec (BigDict String Int)
words = Codec.bigDict (Codec.map String.fromInt (\_ -> 0) Codec.int) Codec.int

kept : BigDict Int Int
kept = Result.withDefault BigDict.empty (table.decode (table.encode big))

old : Codec { a : Int }
old = Codec.record (\a -> { a = a }) |> Codec.field "a" .a Codec.int |> Codec.done

new : Codec { a : Int, b : String }
new =
    Codec.record (\a b -> { a = a, b = b })
        |> Codec.field "a" .a Codec.int
        |> Codec.fieldOr "b" .b Codec.string "none"
        |> Codec.done
`

func TestLibrary(t *testing.T) {
	t.Parallel()
	checks := strings.Split(strings.TrimSpace(libraryChecks), "\n")
	p, err := Compile(libraryNames + "\nmain = [ " + strings.Join(checks, "\n    , ") + " ]\n")
	if err != nil {
		t.Fatal(err)
	}
	v, err := core.Decode(p.Boxes[p.Definitions["main"].Hash])
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range checks {
		cons := v.(*core.Tagged)
		if cons.Fields[0].(*core.Tagged).Tag != 1 {
			t.Errorf("False: %s", check)
		}
		v = cons.Fields[1]
	}
}

func TestModules(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"Shapes":     "module Shapes exposing (Shape(..), Hidden, area, Size)\nimport Deep.Maths as M exposing (double)\ntype Shape = Square Int | Other\ntype Hidden = Secret\ntype alias Size = { w : Int }\narea : Shape -> Int\narea s = case s of\n  Square n -> M.square n\n  Other -> double inner\ninner = 4\n",
		"Deep.Maths": "module Deep.Maths exposing (..)\nsquare : Int -> Int\nsquare n = n * n\ndouble : Int -> Int\ndouble n = n + n\n",
		"Loop":       "module Loop exposing (..)\nimport Loop\n",
		"Bad":        "module Bad exposing (x)\nx = 1\n",
		"Wrong":      "module Wrong exposing (x)\nx : Int\nx = \"a\"\n",
		"Core":       "mul : Int -> Int -> Int\nmul a b = a + b\n",
		"Core.Util":  "x : Int\nx = 1\n",
		"Two":        "module Two exposing (area)\narea : Int\narea = 1\ntype Private = P\n",
		"Table":      "module Table exposing (..)\n",
	}
	read := func(name string) (string, bool) { src, ok := files[name]; return src, ok }
	for _, tt := range []struct{ src, want string }{
		{"import Shapes exposing (Shape(..), Size)\nmain = [ Shapes.area (Square 3), Shapes.area Other, (Size 5).w ]", ""},
		{"import Shapes as S\nmain = S.area (S.Square 3)", ""},
		{"import Shapes\nmain = Shapes.inner", "The module `Shapes` has `inner`, but does not expose it."},
		{"import Shapes exposing (inner)\nmain = 1", "does not expose `inner`"},
		{"import Shapes\nmain = Shapes.Secret", "The module `Shapes` keeps the variant `Secret` to itself. To share it, the module can expose `Hidden(..)`."},
		{"import Shapes as S\nmain = S.Secret", "The module `Shapes` keeps"},
		{"import Shapes as S\nmain = S.nothing", "cannot find anything called `S.nothing`"},
		{"import Two\nx : Two.Private\nx = 1\nmain = 1", "The module `Two` has a type `Private`, but does not expose it."},
		{"main = Codec.before", "The module `Codec` has `before`, but does not expose it."},
		{"import Table\nmain = 1", "There is a file `Table.earth` here, but the standard library already has a module called `Table`. Give the file and its module another name."},
		{"main = Table.empty", "There is a file `Table.earth` here"},
		{"import Nowhere\nmain = 1", "1:1: I cannot find a module called `Nowhere`."},
		{"import Loop\nmain = 1", "importing itself"},
		{"import Bad\nmain = 1", "Bad.earth:2:1: `x` is exposed, so it needs a type annotation."},
		{"import Wrong\nmain = 1", "Wrong.earth:3:5: The body of `x` is `String`"},
		{"import Shapes exposing (area)\nimport Two exposing (area)\nmain = area", "could mean"},
		{"import Core.Util\nmain = 1", "Core/Util.earth:1:1: A module may not be called `Core.Util`."},
		{"module Core exposing (..)\nmul : Int -> Int -> Int\nmul a b = a + b", "A module may not be called `Core`."},
		{"import Core\nmain = Core.mul 6 7", "Core.earth:1:1: A module may not be called `Core`."},
		{"main = Core.length", "cannot find anything called `Core.length`"},
		{"module List exposing (..)\nx : Int\nx = 1", "already has a module called `List`"}, {"module List exposing (..)\nx : Int\nx = Core.length", "Core.length"},
		{"map f = f\nmain = map 1 + List.length [ 1 ]", ""},
		{"main = \"a\" |> String.toInt |> Maybe.map ((+) 1)", ""},
		{"main = List.map String.fromInt [ \"a\" ]", "`List.map`"},
	} {
		_, err := CompileWith(tt.src, read)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s\ngot  %v\nwant %s", tt.src, err, tt.want)
		}
	}
}

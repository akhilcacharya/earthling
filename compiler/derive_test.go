package compiler

import (
	"os"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

func TestCodecsForEverything(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("testdata/Everything.earth")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Compile(string(src))
	if err != nil {
		t.Fatal(err)
	}
	v, err := core.Decode(p.Boxes[p.Definitions["checks"].Hash])
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; ; i++ {
		cons := v.(*core.Tagged)
		if len(cons.Fields) == 0 {
			break
		}
		if cons.Fields[0].(*core.Tagged).Tag != 1 {
			t.Errorf("check %d is False", i)
		}
		v = cons.Fields[1]
	}
}

func TestCodecChoices(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"Money": "module Money exposing (Money, codec, make)\ntype Money = Money Int\nmake : Int -> Money\nmake n = Money n\ncodec : Codec Money\ncodec = Codec.map Money (\\(Money n) -> n) Codec.int\n",
		"Shut":  "module Shut exposing (Shut, shut)\ntype Shut = Shut Int\nshut : Shut\nshut = Shut 1\n",
		"Open":  "module Open exposing (Pair(..), Money, usd)\nimport Money\ntype Pair a = Pair a a\ntype alias Money = Money.Money\nusd : Money\nusd = Money.make 3\n",
	}
	read := func(name string) (string, bool) { src, ok := files[name]; return src, ok }
	const plain = "main = ok (all.encode value == VRecord [ ( \"m\", VInt 3 ) ])\nok : Bool -> Int\nok b = if b then 1 else halt \"different\"\n"
	for _, tt := range []struct{ src, want string }{
		// A codec for the type inside, from another module, even one that is not imported here.
		{"import Money exposing (Money)\nvalue = { m = Money.make 3 }\nall : Codec { m : Money }\nall = Codec.auto\n" + plain, ""},
		{"import Open\nvalue = { m = Open.usd }\nall : Codec { m : Open.Money }\nall = Codec.auto\n" + plain, ""},
		// One from this module, for a custom type and for a record.
		{"type T = T\nvalue = { m = T }\nall : Codec { m : T }\nall = Codec.auto\nt : Codec T\nt = Codec.map (\\_ -> T) (\\_ -> 3) Codec.int\n" + plain, ""},
		{"type alias T = { x : Int }\nvalue = { m = { x = 3 } }\nall : Codec { m : T }\nall = Codec.auto\nt : Codec T\nt = Codec.map T .x Codec.int\n" + plain, ""},
		// It must not be used for itself, or for plain types such as Int.
		{"type alias T = { x : Int }\nt : Codec T\nt = Codec.auto\nu : Codec T\nu = Codec.autoFrom { x = 1 }\nmain = u.decode (VRecord [])", ""},
		{"value = { m = 3 }\nall : Codec { m : Int }\nall = Codec.auto\nodd : Codec Int\nodd = Codec.map (\\n -> n) (\\n -> n + 1) Codec.int\n" + plain, ""},
		{"type T = T\na : Codec T\na = Codec.map (\\_ -> T) (\\_ -> 3) Codec.int\nb : Codec T\nb = Codec.map (\\_ -> T) (\\_ -> 4) Codec.int\nmain : Codec (List T)\nmain = Codec.auto", "Both `a` and `b` are codecs for `T`"},
		{"import Open\nmain : Codec (Open.Pair Int)\nmain = Codec.auto", ""},
		{"type alias T = { x : Int }\nvalue = { x = 3 }\nt : Codec T\nt = Codec.map T .x Codec.int\nmain = if save value == VInt 3 then 1 else halt \"different\"\nsave : T -> Value\nsave v = Codec.auto.encode v", ""},
		{"type alias T = { x : Int }\na : Codec T\na = Codec.renamed \"y\" \"x\" Codec.auto\nb : Codec T\nb = Codec.renamed \"z\" \"x\" Codec.auto\nmain = 1", ""},
		// In the middle of an expression.
		{"type alias T = { x : Int }\nsave : T -> Value\nsave t = Codec.auto.encode t\nmain = save { x = 1 }", ""},
		{"type A = A (List B)\ntype B = B (Maybe A) A | C\nmain : Codec ( A, B )\nmain = Codec.auto", ""},

		{"import Shut\nmain : Codec (Maybe Shut.Shut)\nmain = Codec.auto", "3:8: I cannot write a codec for `Shut`, as the module `Shut` keeps its inside to itself."},
		{"main : Codec { f : Int -> Int }\nmain = Codec.auto", "as a function cannot be saved"},
		{"main : Codec (List (Html Int))\nmain = Codec.auto", "I cannot write a codec for `Html"},
		{"main = Codec.auto", "I cannot tell which type this codec is for"},
		{"main = Codec.auto.encode { a = 1, b = [] }", "I cannot tell which type"},
		{"main : Codec a -> Codec (List a)\nmain _ = Codec.auto", "as `a` could be any type"},
		{"type N a = N (Maybe (N (List a)))\nmain : Codec (N Int)\nmain = Codec.auto", "goes on without end"},
		{"main : Codec Int\nmain = Codec.autoFrom 1", "needs a whole record, but this is `Int`"},
		{"type alias T = { x : Int }\nmain : Codec T\nmain = Codec.autoFrom { y = 1 }", "but"},
	} {
		_, err := CompileWith(tt.src, read)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s\ngot  %v\nwant %s", tt.src, err, tt.want)
		}
	}
}

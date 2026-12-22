package compiler

import (
	"math/rand"
	"testing"
	"unicode/utf8"

	"github.com/akhilcacharya/earthling/core"
)

// Text from outside is checked in the language, so compare that with Go's rules.
func TestValidText(t *testing.T) {
	p, err := Compile("module Test exposing (check)\n\ncheck : Bytes -> Bool\ncheck bytes =\n    Bytes.toString bytes /= Nothing\n")
	if err != nil {
		t.Fatal(err)
	}
	ev := core.Evaluator{New: p.Boxes}
	f, err := ev.Open(p.Definitions["check"].Hash)
	if err != nil {
		t.Fatal(err)
	}
	check := func(b []byte) {
		v, _, err := ev.Apply(f, []core.Value{core.Bytes(b)}, 10_000_000)
		if err != nil {
			t.Fatalf("%x: %v", b, err)
		}
		if got := v.(*core.Tagged).Tag == core.Bool(true).Tag; got != utf8.Valid(b) {
			t.Fatalf("%x: got %v", b, got)
		}
	}
	edges := []byte{0, 0x7f, 0x80, 0x8f, 0x90, 0x9f, 0xa0, 0xbf, 0xc0, 0xc1, 0xc2, 0xdf, 0xe0, 0xe1, 0xec, 0xed, 0xee, 0xef, 0xf0, 0xf1, 0xf3, 0xf4, 0xf5, 0xff}
	for _, a := range edges {
		check([]byte{a})
		for _, b := range edges {
			check([]byte{a, b})
			for _, c := range edges {
				check([]byte{a, b, c})
				check([]byte{a, b, c, 0x80})
				check([]byte{a, b, c, 0xbf, 'x'})
			}
		}
	}
	// Long mixtures, with places where the quick check for ASCII starts and stops.
	r := rand.New(rand.NewSource(1))
	pieces := []string{"a", "é", "漢", "🎉", "\u07ff", "\u0800", "\ud7ff", "\ue000", "\U0010ffff"}
	for range 300 {
		var b []byte
		for range r.Intn(8) {
			for range r.Intn(200) {
				b = append(b, 'a')
			}
			b = append(b, pieces[r.Intn(len(pieces))]...)
		}
		check(b)
		if len(b) > 0 {
			b[r.Intn(len(b))] = edges[r.Intn(len(edges))]
			check(b)
			check(b[:r.Intn(len(b))])
		}
	}
}

package apps

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
)

// This file runs one app without a node, and reads and clicks its screen.

// The order of variants in std/App.earth and std/Value.earth.
const (
	inStarted, inTimer, inTold, inPacket, inWoke           = 0, 1, 4, 5, 7
	outSetTimer, outCancelTimer, outTell, outPrint, outPkt = 0, 1, 4, 5, 6
	vInt, vBytes, vText, vList, vRecord, vVariant          = 0, 1, 2, 3, 4, 5
)

func list(items ...core.Value) core.Value {
	out := core.Tag(0)
	for _, item := range slices.Backward(items) {
		out = core.Tag(1, item, out)
	}
	return out
}

func items(v core.Value) (out []core.Value) {
	for t := v.(*core.Tagged); t.Tag == 1; t = t.Fields[1].(*core.Tagged) {
		out = append(out, t.Fields[0])
	}
	return out
}

func textValue(s string) core.Value { return core.Tag(vText, core.Bytes(s)) }

func variant(name string, fields ...core.Value) core.Value {
	return core.Tag(vVariant, core.Bytes(name), list(fields...))
}

func fields(v core.Value) []core.Value { return v.(*core.Tagged).Fields }
func text(v core.Value) string         { return string(v.(core.Bytes)) }

// instance is an app on a pretend node. Whoever makes it says what its effects do.
type instance struct {
	t        *testing.T
	p        *program
	name     string
	app      core.Value
	count    int64
	now      func() int64
	effect   func(*core.Tagged)
	mostCost int64
}

// loadApp compiles an app from this folder.
// loadApp compiles an app. Pairs of old and new text change its source first.
func loadApp(t *testing.T, module string, changes ...string) *program {
	t.Helper()
	src := fmt.Sprintf(`module Harness exposing (reload, start)

import %[1]s


start : Running
start =
    App.run (Box.put %[1]s.app) %[1]s.app.init


reload : Value -> Result String Running
reload saved =
    Result.map (App.run (Box.put %[1]s.app)) (%[1]s.app.codec.decode saved)
`, module)
	p, err := compiler.CompileWith(src, func(name string) (string, bool) {
		src, err := os.ReadFile(name + ".earth")
		out := string(src)
		if name == module {
			for i := 0; i < len(changes); i += 2 {
				if strings.Count(out, changes[i]) != 1 {
					t.Fatalf("%q is not in %s once", changes[i], module)
				}
				out = strings.Replace(out, changes[i], changes[i+1], 1)
			}
		}
		return out, err == nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &program{t: t, p: p, ev: core.Evaluator{New: p.Boxes}}
}

// newInstance starts an app, without telling it so yet.
func newInstance(p *program, name string, now func() int64, effect func(*core.Tagged)) *instance {
	p.t.Helper()
	v, err := p.ev.Open(p.p.Definitions["start"].Hash)
	if err != nil {
		p.t.Fatal(err)
	}
	return &instance{t: p.t, p: p, name: name, app: v, now: now, effect: effect}
}

func (n *instance) context() core.Value {
	n.count++
	h := sha256.Sum256(binary.BigEndian.AppendUint64([]byte(n.name), uint64(n.count)))
	return core.Tag(0, core.Bytes(h[:]), core.Int(n.now()))
}

// The functions of a running app, in order of name.
func (n *instance) part(i int) core.Value { return fields(fields(n.app)[0])[i] }

func (n *instance) apply(f core.Value, args ...core.Value) core.Value {
	n.t.Helper()
	v, cost, err := n.p.ev.Apply(f, args, 5_000_000)
	if err != nil {
		n.t.Fatalf("%s: %v after %d", n.name, err, cost)
	}
	n.mostCost = max(n.mostCost, cost)
	return v
}

func (n *instance) step(v core.Value) {
	n.t.Helper()
	f := fields(v)
	n.app = f[0]
	for _, e := range items(f[1]) {
		n.effect(e.(*core.Tagged))
	}
}

func (n *instance) give(incoming core.Value) {
	n.t.Helper()
	n.step(n.apply(n.part(1), n.context(), incoming))
}

func (n *instance) save() core.Value {
	n.t.Helper()
	v, _, err := n.p.ev.Apply(n.part(2), []core.Value{core.Tag(0)}, 25_000_000)
	if err != nil {
		n.t.Fatal(err)
	}
	return v
}

func (n *instance) restore(saved core.Value) {
	n.t.Helper()
	f, err := n.p.ev.Open(n.p.p.Definitions["reload"].Hash)
	if err != nil {
		n.t.Fatal(err)
	}
	v, _, err := n.p.ev.Apply(f, []core.Value{saved}, 25_000_000)
	if err != nil {
		n.t.Fatal(err)
	}
	if r := v.(*core.Tagged); r.Tag == 0 {
		n.app = r.Fields[0]
	} else {
		n.t.Fatalf("%s cannot read what it saved: %s", n.name, core.Show(r))
	}
}

// spot says which child of the screen something is, and of that and so on.
type spot struct {
	path []int
	on   string
}

func (s *spot) value() core.Value {
	var path []core.Value
	for _, n := range s.path {
		path = append(path, core.Int(int64(n)))
	}
	return core.Tag(0, core.Bytes(s.on), list(path...)) // the fields go in order of name
}

// element is part of a screen.
type element struct {
	tag, text    string
	attrs        map[string]string
	click, input *spot // where to press or type, if it listens
	children     []*element
}

func (n *instance) screen() *element {
	n.t.Helper()
	v, cost, err := n.p.ev.Apply(n.part(3), []core.Value{core.Tag(0)}, 2_000_000)
	if err != nil {
		n.t.Fatalf("the screen of %s: %v after %d", n.name, err, cost)
	}
	return readElement(v.(*core.Tagged), nil)
}

func readElement(v *core.Tagged, path []int) *element {
	if v.Tag == vText {
		return &element{text: text(v.Fields[0])}
	}
	e := &element{attrs: map[string]string{}}
	for _, f := range items(v.Fields[0]) {
		value := fields(f)[1].(*core.Tagged)
		switch text(fields(f)[0]) {
		case "tag":
			e.tag = text(value.Fields[0])
		case "attrs":
			for _, a := range items(value.Fields[0]) {
				e.attrs[text(fields(a)[0])] = text(fields(fields(a)[1])[0])
			}
		case "on":
			for _, a := range items(value.Fields[0]) {
				if at := (&spot{path, text(fields(a)[0])}); at.on == "click" {
					e.click = at
				} else {
					e.input = at
				}
			}
		case "children":
			for i, c := range items(value.Fields[0]) {
				e.children = append(e.children, readElement(c.(*core.Tagged), append(slices.Clip(path), i)))
			}
		}
	}
	return e
}

func (e *element) words() string {
	out := e.text
	for _, c := range e.children {
		out += " " + c.words()
	}
	return strings.Join(strings.Fields(out), " ")
}

func (e *element) find(match func(*element) bool) *element {
	if match(e) {
		return e
	}
	for _, c := range e.children {
		if found := c.find(match); found != nil {
			return found
		}
	}
	return nil
}

func (n *instance) press(at *spot, words string) {
	n.t.Helper()
	n.step(n.apply(n.part(0), n.context(), at.value(), core.Bytes(words)))
}

// row is the part of the screen about one peer.
func (n *instance) row(peer string) *element {
	n.t.Helper()
	e := n.screen().find(func(e *element) bool {
		return e.tag == "li" && len(e.children) > 0 && e.children[0].words() == peer
	})
	if e == nil {
		n.t.Fatalf("%s shows no peer %q: %s", n.name, peer, n.screen().words())
	}
	return e
}

func (n *instance) clickIn(e *element, label string) {
	n.t.Helper()
	b := e.find(func(e *element) bool { return e.click != nil && e.words() == label })
	if b == nil {
		n.t.Fatalf("%s shows no button %q: %s", n.name, label, e.words())
	}
	n.press(b.click, "")
}

func (n *instance) click(label string) {
	n.t.Helper()
	n.clickIn(n.screen(), label)
}

func (n *instance) typeIn(e *element, place, words string) {
	n.t.Helper()
	b := e.find(func(e *element) bool { return e.input != nil && e.attrs["placeholder"] == place })
	if b == nil {
		n.t.Fatalf("%s shows no field %q", n.name, place)
	}
	n.press(b.input, words)
}

func (n *instance) typ(place, words string) {
	n.t.Helper()
	n.typeIn(n.screen(), place, words)
}

// code is the long text on the screen that starts with a word.
func (n *instance) code(start string) string {
	n.t.Helper()
	e := n.screen().find(func(e *element) bool { return e.tag == "code" && strings.HasPrefix(e.words(), start) })
	if e == nil {
		n.t.Fatalf("%s shows no %s: %s", n.name, start, n.screen().words())
	}
	return e.words()
}

func (n *instance) banner() string {
	return n.screen().find(func(e *element) bool { return e.attrs["class"] == "banner" }).words()
}

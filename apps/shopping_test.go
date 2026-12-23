package apps

import (
	"bytes"
	"fmt"
	"math/big"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
)

// The tests of Shopping are also those of std/Together.earth, which does all of its
// sharing.

// shoppingChanged compiles the app with a piece of its source replaced.
func shoppingChanged(t *testing.T, old, new string) *program {
	t.Helper()
	p, err := compiler.CompileWith(`module Harness exposing (reload, start)

import Shopping


start : Running
start =
    App.run (Box.put Shopping.app) Shopping.app.init


reload : Value -> Result String Running
reload saved =
    Result.map (App.run (Box.put Shopping.app)) (Shopping.app.codec.decode saved)
`, func(name string) (string, bool) {
		src, err := os.ReadFile(name + ".earth")
		if name == "Shopping" && !bytes.Contains(src, []byte(old)) {
			t.Fatalf("Shopping.earth no longer has %q", old)
		}
		return strings.Replace(string(src), old, new, 1), err == nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &program{t: t, p: p, ev: core.Evaluator{New: p.Boxes}}
}

func shoppingAdd(m *friend, words string) {
	m.t.Helper()
	screen := m.screen()
	m.typeIn(screen, "Add something", words)
	m.clickIn(screen, "Add")
}

func shoppingRename(m *friend, from, to string) {
	m.t.Helper()
	m.clickIn(m.row(from), "Change")
	m.typeIn(m.row(from), "What to get instead", to)
	m.clickIn(m.row(from), "Save")
}

// shoppingRows are the rows with something to get.
func shoppingRows(e *element) (out []*element) {
	if e.tag == "li" {
		if last := e.children[len(e.children)-1]; last.find(func(b *element) bool { return b.words() == "Change" }) != nil {
			out = append(out, e)
		}
		return out
	}
	for _, c := range e.children {
		out = append(out, shoppingRows(c)...)
	}
	return out
}

// shoppingList is what the list on the screen says, with a star after what is in the
// basket.
func shoppingList(m *friend) string {
	m.t.Helper()
	var out []string
	for _, row := range shoppingRows(m.screen()) {
		words := row.children[0].words()
		if row.children[1].words() != "" {
			words += " *"
		}
		out = append(out, words)
	}
	return strings.Join(out, ", ")
}

// shoppingSheet is what a node has saved about a list, by field. A negative place
// counts from the last.
func shoppingSheet(m *friend, place int) map[string]core.Value {
	m.t.Helper()
	sheets := items(fields(shoppingFields(m.save())["sheets"])[0])
	if place < 0 {
		place += len(sheets)
	}
	return shoppingFields(sheets[place])
}

func shoppingFields(v core.Value) map[string]core.Value {
	out := map[string]core.Value{}
	for _, f := range items(fields(v)[0]) {
		out[text(fields(f)[0])] = fields(f)[1]
	}
	return out
}

func shoppingID(m *friend, place int) core.Value { return shoppingSheet(m, place)["id"] }

func shoppingInt(n int64) core.Value { return core.Tag(vInt, core.Int(n)) }

func shoppingWire(name string, parts ...core.Value) core.Value {
	return core.Tag(vList, list(variant(name, parts...)))
}

// shoppingPair is two nodes that share one list, which has the things given.
func shoppingPair(t *testing.T, start ...string) (f *friends, ana, ben *friend) {
	t.Helper()
	f = newFriends(t, "Shopping")
	ana, ben = f.join("Ana"), f.join("Ben")
	shoppingShare(f, ana, ben, start...)
	return f, ana, ben
}

func shoppingShare(f *friends, ana, ben *friend, start ...string) {
	f.t.Helper()
	f.meet(ana, ben)
	for _, words := range start {
		shoppingAdd(ana, words)
	}
	ana.clickIn(ana.row("Ben"), "Share")
	f.settle()
	ben.click("Join")
	f.settle()
}

// shoppingGreet makes two nodes say hello again, as when they become peers again.
func shoppingGreet(f *friends, a, b *friend) {
	f.t.Helper()
	for _, m := range []*friend{a, b} {
		peers := m.peers
		m.peers = nil
		m.announce()
		m.peers = peers
		m.announce()
	}
	f.settle()
}

// shoppingSame checks that both have the same list, and that nothing is waiting.
func shoppingSame(t *testing.T, what string, ana, ben *friend) {
	t.Helper()
	a, b := shoppingSheet(ana, 0), shoppingSheet(ben, -1)
	if one, two := shoppingList(ana), shoppingList(ben); one != two {
		t.Fatalf("%s: Ana has\n%s\nand Ben has\n%s", what, one, two)
	}
	for _, field := range []string{"id", "agreed", "upTo"} {
		if core.Show(a[field]) != core.Show(b[field]) {
			t.Fatalf("%s: %s is %s for Ana and %s for Ben", what, field, core.Show(a[field]), core.Show(b[field]))
		}
	}
	for _, m := range []*friend{ana, ben} {
		if words := m.screen().words(); !strings.Contains(words, "You agree on") || strings.Contains(words, "on the way") {
			t.Fatalf("%s: %s is not up to date: %s", what, m.name, words)
		}
		s := shoppingSheet(m, map[*friend]int{ana: 0, ben: -1}[m])
		if n := len(items(fields(s["since"])[0])) + len(items(fields(s["unheard"])[0])); n != 0 {
			t.Fatalf("%s: %s still holds %d changes", what, m.name, n)
		}
	}
}

func shoppingSays(t *testing.T, m *friend, words string) {
	t.Helper()
	if s := m.screen().words(); !strings.Contains(s, words) {
		t.Fatalf("%s does not say %q: %s", m.name, words, s)
	}
}

func TestShoppingAlone(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Shopping")
	ana := f.join("Ana") // with no network app, so nobody ever answers
	shoppingSays(t, ana, "Nothing to get yet.")
	shoppingSays(t, ana, "install the network app")
	for _, words := range []string{"eggs", "  ", "milk", " bread "} {
		shoppingAdd(ana, words)
	}
	ana.clickIn(ana.row("eggs"), "Got it")
	shoppingRename(ana, "milk", "oat milk")
	want := "oat milk, bread, eggs *"
	if got := shoppingList(ana); got != want {
		t.Fatalf("the list is %q, not %q", got, want)
	}
	// While a new text is empty, the field for it stays.
	ana.clickIn(ana.row("bread"), "Change")
	ana.typeIn(ana.row("bread"), "What to get instead", "")
	ana.clickIn(ana.row("bread"), "Save")
	ana.restart()
	if got := shoppingList(ana); got != want {
		t.Fatalf("after a restart the list is %q, not %q", got, want)
	}
	ana.clickIn(ana.row("eggs"), "Not yet")
	ana.clickIn(ana.row("eggs"), "Got it")
	ana.click("Remove all that is in the basket")
	ana.clickIn(ana.row("bread"), "Remove")
	if got := shoppingList(ana); got != "oat milk" {
		t.Fatalf("the list is %q", got)
	}

	ana.typ("Name of a new list", "Party")
	ana.click("Make it")
	shoppingAdd(ana, "balloons")
	if got := shoppingList(ana); got != "balloons" {
		t.Fatalf("the new list is %q", got)
	}
	ana.clickIn(ana.row("Party"), "Remove")
	ana.click("Keep it")
	ana.clickIn(ana.row("Party"), "Remove")
	ana.click("Really remove it")
	if got := shoppingList(ana); got != "oat milk" {
		t.Fatalf("after removing the new list there is %q", got)
	}
	ana.clickIn(ana.row("Shopping"), "Remove")
	ana.click("Really remove it")
	shoppingSays(t, ana, "No list yet")
	ana.click("Make it")
	shoppingSays(t, ana, "Give the new list a name first.")
	if len(ana.others) > 0 {
		t.Errorf("it asked for %v", ana.others)
	}
}

// TestShoppingScene is what one would show a friend.
func TestShoppingScene(t *testing.T) {
	t.Parallel()
	f, ana, ben := shoppingPair(t)
	shoppingAdd(ana, "eggs")
	f.settle()
	if got := shoppingList(ben); got != "eggs" {
		t.Fatalf("Ben has %q", got)
	}
	ben.away = true
	shoppingAdd(ana, "milk")
	ana.clickIn(ana.row("eggs"), "Got it")
	shoppingSays(t, ana, "2 changes on the way")
	shoppingAdd(ben, "bread")
	shoppingRename(ben, "eggs", "six eggs")
	f.settle()
	ben.away = false
	f.settle()
	shoppingSame(t, "together again", ana, ben)
	for _, m := range []*friend{ana, ben} {
		shoppingSays(t, m, "You agree on 5 changes")
		if got := shoppingList(m); got != "milk, bread, six eggs *" {
			t.Errorf("%s has %q", m.name, got)
		}
	}
}

// shoppingChange makes some change to the list.
func shoppingChange(m *friend, r *rand.Rand) {
	m.t.Helper()
	word := fmt.Sprint("thing ", r.IntN(1_000_000)) // never the same twice, as rows are found by it
	rows := shoppingRows(m.screen())
	kind := r.IntN(5)
	if len(rows) == 0 || kind < 2 {
		shoppingAdd(m, word)
		return
	}
	row := rows[r.IntN(len(rows))]
	switch kind {
	case 2:
		label := "Got it"
		if strings.Contains(row.words(), "Not yet") {
			label = "Not yet"
		}
		m.clickIn(row, label)
	case 3:
		m.clickIn(row, "Change")
		name := row.children[0].words()
		m.typeIn(m.row(name), "What to get instead", word)
		m.clickIn(m.row(name), "Save")
	default:
		m.clickIn(row, "Remove")
	}
}

func TestShoppingRandom(t *testing.T) {
	t.Parallel()
	for name, bad := range map[string]func(f *friends, to *friend, r *rand.Rand){
		"plain": func(*friends, *friend, *rand.Rand) {},
		"lost": func(_ *friends, to *friend, _ *rand.Rand) {
			to.waiting = to.waiting[1:]
		},
		"twice": func(_ *friends, to *friend, _ *rand.Rand) {
			to.waiting = append(to.waiting[:1:1], to.waiting...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for seed := range uint64(3) {
				f := newFriends(t, "Shopping")
				ana, ben := f.join("Ana"), f.join("Ben")
				shoppingShare(f, ana, ben, "eggs")
				r := rand.New(rand.NewPCG(seed, 1))
				for range 100 {
					m := f.members[r.IntN(2)]
					switch r.IntN(6) {
					case 0, 1:
						shoppingChange(m, r)
					case 2, 3, 4:
						if len(m.waiting) > 0 {
							p := m.waiting[0]
							m.waiting = m.waiting[1:]
							m.hear(variant("Peers.From", peerValue(p.from.id, p.from.name), p.value))
						}
					case 5:
						if len(m.waiting) > 0 {
							bad(f, m, r)
						}
					}
					if r.IntN(20) == 0 {
						m.restart()
					}
				}
				f.settle()
				if name == "lost" {
					shoppingGreet(f, ana, ben)
				}
				shoppingSame(t, fmt.Sprint(name, " ", seed), ana, ben)
			}
		})
	}
}

// Lost messages are also mended by the next changes, without a new hello.
func TestShoppingMends(t *testing.T) {
	t.Parallel()
	f, ana, ben := shoppingPair(t, "eggs")
	lose := 0
	ben.drop = func(core.Value) bool { lose--; return lose >= 0 }
	for _, lost := range []int{1, 2} {
		lose = lost
		for range 4 << lost {
			shoppingAdd(ana, fmt.Sprint(lost, " lost"))
			f.settle()
		}
		shoppingSame(t, fmt.Sprint(lost, " lost"), ana, ben)
	}
	// Only an answer was lost. Ben's next change brings another.
	ana.drop, ben.drop = ben.drop, nil
	lose = 1
	shoppingAdd(ana, "milk")
	f.settle()
	shoppingSays(t, ana, "1 change on the way")
	shoppingAdd(ben, "bread")
	f.settle()
	shoppingSame(t, "a lost answer", ana, ben)

	// Or Ana does not wait for that.
	lose = 1
	shoppingAdd(ana, "salt")
	f.settle()
	ana.click("Try again")
	f.settle()
	shoppingSame(t, "after trying again", ana, ben)
}

func TestShoppingApart(t *testing.T) {
	t.Parallel()
	f, ana, ben := shoppingPair(t, "eggs")
	r := rand.New(rand.NewPCG(3, 3))
	ana.away = true
	for range 60 {
		shoppingChange(ana, r)
		shoppingChange(ben, r)
	}
	f.settle()
	shoppingSays(t, ana, "60 changes on the way")
	ana.away = false
	f.settle()
	shoppingSame(t, "60 changes each while apart", ana, ben)
}

func TestShoppingOffers(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Shopping")
	ana, ben := f.join("Ana"), f.join("Ben")
	f.meet(ana, ben)
	shoppingAdd(ana, "eggs")
	ana.clickIn(ana.row("eggs"), "Got it")
	ana.clickIn(ana.row("Ben"), "Share")
	shoppingAdd(ana, "milk")
	f.settle()
	shoppingSays(t, ben, "Ana would like to share this with you.")
	shoppingAdd(ana, "bread")
	f.settle()
	ben.click("No thanks")
	f.settle()
	shoppingSays(t, ana, `Ben did not want to share "Shopping".`)

	ana.clickIn(ana.row("Ben"), "Share")
	shoppingAdd(ana, "rice")
	f.settle()
	ben.restart()
	ana.restart()
	shoppingAdd(ana, "salt")
	// Ben can join while Ana is away, and carry on.
	ana.away = true
	ben.click("Join")
	if got := shoppingList(ben); got != "milk, bread, eggs *" {
		t.Fatalf("Ben has %q", got)
	}
	shoppingAdd(ben, "tea")
	ana.away = false
	f.settle()
	shoppingSame(t, "changes before and after the offer", ana, ben)
	if got := shoppingList(ana); got != "milk, bread, rice, tea, salt, eggs *" && got != "milk, bread, rice, salt, tea, eggs *" {
		t.Fatalf("Ana has %q", got)
	}

	// Both go their own way.
	ana.clickIn(ana.row("Ben"), "Stop sharing")
	f.settle()
	shoppingSays(t, ben, `Ana no longer shares "Shopping" with you. This copy is yours.`)
	shoppingAdd(ana, "for Ana")
	shoppingAdd(ben, "for Ben")
	f.settle()
	if strings.Contains(shoppingList(ana), "for Ben") || strings.Contains(shoppingList(ben), "for Ana") {
		t.Fatal("they still share")
	}
	if core.Show(shoppingID(ana, 0)) == core.Show(shoppingID(ben, -1)) {
		t.Fatal("the two copies have the same id")
	}
	// And together again, from Ben's copy, with items of both.
	ben.clickIn(ben.row("Ana"), "Share")
	f.settle()
	ana.click("Join")
	f.settle()
	shoppingAdd(ana, "together")
	f.settle()
	if one, two := shoppingList(ana), shoppingList(ben); one != two || !strings.Contains(one, "for Ben") {
		t.Fatalf("Ana has %q and Ben has %q", one, two)
	}

	// No more than a few offers at a time from one peer.
	for i := range 7 {
		id := core.Tag(vBytes, core.Bytes(fmt.Sprintf("%016d", i)))
		f.forge(ana, ben, shoppingWire("Start", id, textValue(strings.Repeat("x", 100)), shoppingInt(1), shoppingInt(0), shoppingInt(0), core.Tag(vList, list())))
	}
	if n := len(items(fields(shoppingFields(ben.save())["offers"])[0])); n != 5 {
		t.Errorf("Ben keeps %d offers", n)
	}
	// A list that is too long to show is refused.
	ben.click("No thanks")
	item := shoppingRecord("id", core.Tag(vBytes, core.Bytes("12345678")), "text", textValue("x"), "done", variant("False"))
	var long []core.Value
	for range 101 {
		long = append(long, item)
	}
	before := shoppingList(ben)
	f.forge(ana, ben, shoppingWire("Start", core.Tag(vBytes, core.Bytes("0123456789abcdef")), textValue("Long"), shoppingInt(1), shoppingInt(0), shoppingInt(0), core.Tag(vList, list(long...))))
	ben.clickIn(ben.row("Long"), "Join")
	shoppingSays(t, ben, `"Long" could not be read`)
	if got := shoppingList(ben); got != before {
		t.Errorf("Ben now has %q", got)
	}
	// So is one with an id that we would never make, as its screen could be too dear.
	item = shoppingRecord("id", core.Tag(vBytes, core.Bytes(strings.Repeat("x", 50_000))), "text", textValue("x"), "done", variant("False"))
	f.forge(ana, ben, shoppingWire("Start", core.Tag(vBytes, core.Bytes("0123456789abcdef")), textValue("Odd"), shoppingInt(1), shoppingInt(0), shoppingInt(0), core.Tag(vList, list(item))))
	ben.clickIn(ben.row("Odd"), "Join")
	shoppingSays(t, ben, `"Odd" could not be read`)

	// Offers go when who made them is no longer a peer.
	f.forge(ana, ben, shoppingWire("Start", core.Tag(vBytes, core.Bytes("0123456789abcdef")), textValue("Late"), shoppingInt(1), shoppingInt(0), shoppingInt(0), core.Tag(vList, list())))
	shoppingSays(t, ben, "Late")
	ben.peers = nil
	ben.announce()
	if words := ben.screen().words(); strings.Contains(words, "Late") {
		t.Errorf("the offer is still there: %s", words)
	}
}

// Someone without the app gets the offer once they install it.
func TestShoppingLateInstall(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Shopping")
	ana, ben := f.join("Ana"), f.join("Ben")
	ben.drop = func(core.Value) bool { return true }
	f.meet(ana, ben)
	shoppingAdd(ana, "eggs")
	ana.clickIn(ana.row("Ben"), "Share")
	shoppingAdd(ana, "milk")
	f.settle()
	ben.drop = nil
	ben.instance = newInstance(f.p, "Ben 2", func() int64 { return f.now }, ben.act)
	ben.give(core.Tag(inStarted))
	f.settle()
	ben.click("Join")
	f.settle()
	shoppingSame(t, "after a late install", ana, ben)

	// He installs it once more, and has nothing left.
	ben.instance = newInstance(f.p, "Ben 3", func() int64 { return f.now }, ben.act)
	ben.give(core.Tag(inStarted))
	f.settle()
	shoppingSays(t, ana, "This copy is yours.")
	if got := shoppingList(ana); got != "eggs, milk" {
		t.Errorf("Ana has %q", got)
	}
}

func shoppingParted(t *testing.T, ana, ben *friend) {
	t.Helper()
	for _, m := range []*friend{ana, ben} {
		shoppingSays(t, m, "You no longer agree on this list")
	}
}

// shoppingCount counts the messages that arrive from now on.
func shoppingCount(members ...*friend) *int {
	count := new(int)
	for _, m := range members {
		m.drop = func(core.Value) bool { *count++; return false }
	}
	return count
}

func TestShoppingLostForGood(t *testing.T) {
	t.Parallel()
	f, ana, ben := shoppingPair(t, "eggs")
	saved := ana.save()
	for i := range 3 {
		shoppingAdd(ana, fmt.Sprint("thing ", i))
		f.settle()
	}
	// Ana's node goes back to an old copy of its state.
	ana.restore(saved)
	count := shoppingCount(ana, ben)
	shoppingAdd(ana, "milk")
	f.settle()
	shoppingParted(t, ana, ben)
	if *count > 10 {
		t.Errorf("%d messages followed", *count)
	}
	// Nothing is passed on now, and both can still use what they have.
	shoppingAdd(ana, "only here")
	shoppingAdd(ben, "only there")
	f.settle()
	shoppingParted(t, ana, ben)
	if got := shoppingList(ben); got != "eggs, thing 0, thing 1, thing 2, only there" {
		t.Errorf("Ben has %q", got)
	}
	ben.clickIn(ben.row("Ana"), "Start again from my copy")
	f.settle()
	shoppingSays(t, ana, "This copy is yours.")
	ana.click("Join")
	f.settle()
	shoppingAdd(ana, "together")
	f.settle()
	if one, two := shoppingList(ana), shoppingList(ben); one != two || !strings.Contains(one, "only there, together") {
		t.Errorf("Ana has %q and Ben has %q", one, two)
	}

	// Asking for a change that never was.
	id := shoppingID(ben, -1)
	*count = 0
	f.forge(ana, ben, shoppingWire("Again", id, shoppingInt(1), shoppingInt(-3)))
	shoppingSays(t, ben, "You no longer agree on this list")
	shoppingSays(t, ana, "You no longer agree on this list")
	if *count > 10 {
		t.Errorf("%d messages followed", *count)
	}
	ben.clickIn(ben.row("Ana"), "Keep mine and stop")
	f.settle()
	shoppingSays(t, ana, "This copy is yours.")
}

func TestShoppingOtherRules(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Shopping")
	ana := f.join("Ana")
	f.p = shoppingChanged(t, "text = words, done = False", "text = words, done = True")
	ben := f.join("Ben")
	shoppingShare(f, ana, ben)
	count := shoppingCount(ana, ben)
	shoppingAdd(ana, "eggs")
	f.settle()
	shoppingParted(t, ana, ben)
	if *count > 10 {
		t.Errorf("%d messages followed", *count)
	}
}

func TestShoppingVersions(t *testing.T) {
	t.Parallel()
	newer := shoppingChanged(t, "version = 1", "version = 2")
	f, ana, ben := shoppingPair(t, "eggs")
	upgrade := func(m *friend, p *program) {
		saved := m.save()
		m.p = p
		m.restore(saved)
	}
	upgrade(ana, newer)
	shoppingAdd(ben, "bread")
	f.settle()
	// Ben is told why nothing comes back, though Ana does nothing.
	shoppingSays(t, ben, "Has version 2 of this app and you have 1")
	shoppingAdd(ana, "milk")
	f.settle()
	shoppingSays(t, ana, "Has version 1 of this app and you have 2")
	shoppingSays(t, ben, "Has version 2 of this app and you have 1")
	ana.click("Try again")
	f.settle()
	shoppingSays(t, ana, "Has version 1 of this app and you have 2")
	upgrade(ben, newer)
	shoppingSays(t, ben, "Now you both have the same version of this app")
	ben.click("Try again")
	f.settle()
	shoppingSame(t, "after both upgraded", ana, ben)
	if got := shoppingList(ana); got != "eggs, milk, bread" {
		t.Errorf("Ana has %q", got)
	}

	// An offer made with another version cannot be joined until they match.
	f.p = shoppingChanged(t, "version = 1", "version = 3")
	cat := f.join("Cat")
	f.meet(cat, ben)
	cat.clickIn(cat.row("Ben"), "Share")
	f.settle()
	shoppingSays(t, ben, "but has version 3 of this app and you have 2")
	if ben.screen().find(func(e *element) bool { return e.click != nil && e.words() == "Join" }) != nil {
		t.Error("Ben can join it")
	}
	// Now Ben has a later one than the offer was made with, though Cat does too.
	latest := shoppingChanged(t, "version = 1", "version = 4")
	upgrade(ben, latest)
	shoppingSays(t, ben, "but has version 3 of this app and you have 4")
	upgrade(cat, latest)
	ben.click("Try again")
	f.settle()
	ben.click("Join")
	f.settle()
	shoppingSame(t, "an offer made with an older version", cat, ben)
}

func TestShoppingLies(t *testing.T) {
	t.Parallel()
	huge := core.Tag(vInt, core.Number{Int: new(big.Int).Lsh(big.NewInt(1), 200)})
	// So long that the screen could not show it.
	long := core.Tag(vInt, core.Number{Int: new(big.Int).Lsh(big.NewInt(1), 400_000)})
	add := variant("Add", textValue("a lie"))
	move := func(number, count core.Value, change core.Value) core.Value {
		return core.Tag(vList, list(core.Tag(vList, list(number, count, change))))
	}
	for name, lie := range map[string]func(id core.Value) core.Value{
		"a settled point": func(id core.Value) core.Value {
			return shoppingWire("Moves", id, shoppingInt(1), shoppingInt(0), move(shoppingInt(3), shoppingInt(1), add))
		},
		"a huge count": func(id core.Value) core.Value {
			return shoppingWire("Moves", id, shoppingInt(1), shoppingInt(0), move(shoppingInt(3), huge, add))
		},
		"nonsense": func(id core.Value) core.Value {
			return shoppingWire("Moves", id, shoppingInt(1), shoppingInt(0), move(shoppingInt(3), shoppingInt(100), textValue("a lie")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, ana, ben := shoppingPair(t, "eggs", "milk")
			before := shoppingList(ben)
			f.forge(ana, ben, lie(shoppingID(ben, -1)))
			if got := shoppingList(ben); got != before {
				t.Errorf("Ben now has %q", got)
			}
			shoppingParted(t, ana, ben)
		})
	}

	f, ana, ben := shoppingPair(t, "eggs", "milk")
	cat := f.join("Cat")
	f.meet(cat, ben)
	id := shoppingID(ben, -1)
	other := core.Tag(vBytes, core.Bytes("0123456789abcdef"))
	saved := core.Show(ben.save())
	one := shoppingInt(1)
	for _, lie := range []core.Value{
		// About a list that is shared with someone else.
		shoppingWire("Moves", id, one, shoppingInt(0), move(shoppingInt(3), shoppingInt(9), add)),
		shoppingWire("Again", id, one, shoppingInt(0)),
		shoppingWire("Heard", id, one, shoppingInt(2), shoppingInt(2), shoppingInt(0), core.Tag(vBytes, core.Bytes("x"))),
		shoppingWire("Differ", id),
		shoppingWire("Left", id),
		shoppingWire("Hello", one, core.Tag(vList, list(core.Tag(vList, list(id, one, one, one)))), core.Tag(vList, list()), core.Tag(vList, list())),
		shoppingWire("Start", id, textValue("mine"), one, one, one, core.Tag(vList, list())),
		// And things that say nothing at all.
		shoppingWire("Moves", id),
		shoppingWire("Dance"),
		textValue("hello"),
		// Offers with a number that is too long, or no title.
		shoppingWire("Start", other, textValue("mine"), long, one, one, core.Tag(vList, list())),
		shoppingWire("Start", other, textValue("mine"), one, long, one, core.Tag(vList, list())),
		shoppingWire("Start", other, textValue("mine"), one, one, long, core.Tag(vList, list())),
		shoppingWire("Start", other, textValue("  "), one, one, one, core.Tag(vList, list())),
	} {
		f.forge(cat, ben, lie)
		if core.Show(ben.save()) != saved {
			t.Fatalf("%s changed what Ben has", core.Show(lie))
		}
	}
	f.forge(ana, ben, shoppingWire("Again", id, long, shoppingInt(0)))
	if core.Show(ben.save()) != saved {
		t.Fatal("a long version changed what Ben has")
	}
	shoppingAdd(ben, "bread")
	f.settle()
	shoppingSame(t, "after the lies", ana, ben)
	if s := cat.screen().words(); strings.Contains(s, "eggs") {
		t.Errorf("Cat can see the list: %s", s)
	}
}

// shoppingSet changes what a node has saved about its lists: for each, change gives the
// new value of some fields.
func shoppingSet(m *friend, change func(sheet map[string]core.Value) map[string]core.Value) {
	m.t.Helper()
	set := func(record core.Value, change map[string]core.Value) core.Value {
		var out []core.Value
		for _, f := range items(fields(record)[0]) {
			if v := change[text(fields(f)[0])]; v != nil {
				f = core.Tag(0, fields(f)[0], v)
			}
			out = append(out, f)
		}
		return core.Tag(vRecord, list(out...))
	}
	saved := m.save()
	var sheets []core.Value
	for _, sheet := range items(fields(shoppingFields(saved)["sheets"])[0]) {
		sheets = append(sheets, set(sheet, change(shoppingFields(sheet))))
	}
	m.restore(set(saved, map[string]core.Value{"sheets": core.Tag(vList, list(sheets...))}))
}

func shoppingItem(i int) core.Value {
	return core.Tag(vBytes, core.Bytes(fmt.Sprintf("item%04d", i%100)))
}

// shoppingFull fills every list of a node with 100 things.
func shoppingFull(m *friend, name string) {
	m.t.Helper()
	var full []core.Value
	for i := range 100 {
		full = append(full, shoppingRecord("id", shoppingItem(i), "text", textValue(fmt.Sprint(name, " ", i)), "done", variant("False")))
	}
	shoppingSet(m, func(map[string]core.Value) map[string]core.Value {
		return map[string]core.Value{"agreed": core.Tag(vList, list(full...))}
	})
}

// shoppingWait makes it as if in every list, changes by a node were waiting for the
// other. Making them by clicking would take minutes.
func shoppingWait(m *friend, count int) {
	m.t.Helper()
	shoppingSet(m, func(s map[string]core.Value) map[string]core.Value {
		clock, sent := fields(s["clock"])[0].(core.Number).Int.Int64(), fields(s["sent"])[0].(core.Number).Int.Int64()
		var moves []core.Value
		for i := range int64(count) {
			change := variant("Rename", shoppingItem(int(i*7+clock)), textValue(fmt.Sprintf("%-99d.", i)))
			if i%5 == 0 {
				change = variant("Tick", shoppingItem(int(i+clock)), variant("True"))
			}
			moves = append(moves, shoppingRecord("number", shoppingInt(sent+i+1), "count", shoppingInt(clock+i+1), "starter", s["starter"], "msg", change))
		}
		all := core.Tag(vList, list(moves...))
		return map[string]core.Value{"since": all, "unheard": all, "clock": shoppingInt(clock + int64(count)), "sent": shoppingInt(sent + int64(count))}
	})
}

func shoppingRecord(parts ...any) core.Value {
	var out []core.Value
	for i := 0; i < len(parts); i += 2 {
		out = append(out, core.Tag(0, core.Bytes(parts[i].(string)), parts[i+1].(core.Value)))
	}
	return core.Tag(vRecord, list(out...))
}

// TestShoppingCost is about the dearest things that can happen: a full list, and as
// many changes waiting on both sides as there can be.
func TestShoppingCost(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Shopping")
	ana, ben := f.join("Ana"), f.join("Ben")
	shoppingFull(ana, "some words that are about as long as they get")
	shoppingShare(f, ana, ben)
	shoppingAdd(ana, "one more")
	shoppingSays(t, ana, "This list is full.")

	cost := func(what string, m *friend, most int64, f func()) {
		t.Helper()
		m.mostCost = 0
		f()
		t.Logf("%s: %d", what, m.mostCost)
		if m.mostCost > most {
			t.Errorf("%s cost %d, more than %d", what, m.mostCost, most)
		}
	}
	ana.away = true
	shoppingWait(ana, 199)
	cost("the last change that can wait", ana, 2_500_000, func() { ana.click("Got it") })
	shoppingSays(t, ana, "200 changes on the way")
	before := shoppingList(ana)
	ana.click("Got it")
	shoppingSays(t, ana, "Ben has not had your last 200 changes yet, and no more can wait. Until Ben is back, you can change this only if you stop sharing it.")
	if shoppingList(ana) != before {
		t.Error("a change was made that Ben will never hear of")
	}
	_, screen, err := ana.p.ev.Apply(ana.part(3), []core.Value{core.Tag(0)}, 2_000_000)
	if t.Logf("the screen: %d", screen); err != nil || screen > 1_500_000 {
		t.Errorf("the screen cost %d: %v", screen, err)
	}
	ben.click("Got it")
	ben.waiting = nil
	ana.away = false
	cost("one change against 200 waiting ones", ana, 2_000_000, func() { f.deliverOne() })
	f.settle()
	shoppingGreet(f, ana, ben)
	shoppingSame(t, "one change against 200", ana, ben)

	shoppingWait(ana, 200)
	shoppingWait(ben, 200)
	ben.mostCost = 0
	cost("200 changes in one message against 200 waiting ones", ana, 4_000_000, func() { shoppingGreet(f, ana, ben) })
	t.Logf("and for Ben: %d", ben.mostCost)
	shoppingSame(t, "200 changes against 200", ana, ben)
}

// TestShoppingManyLists has more to mend at once than one event could, so the nodes have
// to do it list by list.
func TestShoppingManyLists(t *testing.T) {
	t.Parallel()
	const lists = 5
	f := newFriends(t, "Shopping")
	ana, ben := f.join("Ana"), f.join("Ben")
	// Ben has the app only once all lists have been offered. They are too long to come in
	// one message.
	ben.drop = func(core.Value) bool { return true }
	f.meet(ana, ben)
	for i := range lists - 1 {
		ana.typ("Name of a new list", fmt.Sprint("List ", i))
		ana.click("Make it")
	}
	shoppingFull(ana, strings.Repeat("\U0001F600", 75))
	ana.clickIn(ana.row("Ben"), "Share")
	for range lists - 1 {
		for _, row := range shoppingSheetRows(ana) {
			if strings.Contains(row.words(), "Only yours") {
				ana.clickIn(row, "Open")
				break
			}
		}
		ana.clickIn(ana.row("Ben"), "Share")
	}
	f.settle()
	ben.drop = nil
	shoppingGreet(f, ana, ben)
	for range lists {
		ben.click("Join")
	}
	f.settle()

	// Now both change every list, and the other hears of none of it.
	shoppingWait(ana, 200)
	shoppingWait(ben, 200)
	ana.mostCost = 0
	shoppingGreet(f, ana, ben)
	t.Logf("the dearest event: %d", ana.mostCost)
	theirs := map[string]map[string]core.Value{}
	for i := range lists {
		s := shoppingSheet(ben, i)
		theirs[core.Show(s["id"])] = s
	}
	for i := range lists {
		a := shoppingSheet(ana, i)
		b := theirs[core.Show(a["id"])]
		for _, field := range []string{"agreed", "upTo", "since", "unheard"} {
			if core.Show(a[field]) != core.Show(b[field]) {
				t.Errorf("list %d has another %s for each", i, field)
			}
		}
		if n := core.Show(a["got"]); n != core.Show(shoppingInt(200)) {
			t.Errorf("Ana got %s changes of list %d", n, i)
		}
	}
}

// shoppingSheetRows are the rows with a list.
func shoppingSheetRows(m *friend) []*element {
	m.t.Helper()
	sections := m.screen().children
	return sections[len(sections)-1].children[1].children
}

// TestShoppingPasted types more than fits, and opens every field there is.
func TestShoppingPasted(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Shopping")
	ana := f.join("Ana")
	for _, words := range []string{strings.Repeat("x", 500_000), strings.Repeat(" ", 500_000), strings.Repeat("\u00e9", 250_000)} {
		ana.typ("Add something", words)
		ana.click("Add")
	}
	if got, want := shoppingList(ana), strings.Repeat("x", 100)+", "+strings.Repeat("\u00e9", 100); got != want {
		t.Fatalf("the list is %q", got)
	}
	shoppingFull(ana, strings.Repeat("\U0001F600", 95))
	saved := ana.save()
	var open []core.Value
	for i := range 100 {
		name := fmt.Sprintf("rename %x", fields(shoppingItem(i))[0].(core.Bytes))
		open = append(open, core.Tag(vList, list(textValue(name), textValue(strings.Repeat("\U0001F600", 200)))))
	}
	for _, f := range items(fields(saved)[0]) {
		if text(fields(f)[0]) == "fields" {
			f.(*core.Tagged).Fields[1] = core.Tag(vList, list(open...))
		}
	}
	ana.restore(saved)
	ana.clickIn(ana.screen(), "Save") // which draws it
	if n := len(shoppingRows(ana.screen())); n != 1 {
		t.Errorf("%d rows are back as they were", n)
	}
}

// TestShoppingAnything presses anything anywhere, twice at times, with messages lost and
// restarts in between. In the end, whatever is shared must be the same on both sides.
func TestShoppingAnything(t *testing.T) {
	t.Parallel()
	for seed := range uint64(4) {
		r := rand.New(rand.NewPCG(seed, 7))
		f := newFriends(t, "Shopping")
		ana, ben, cat := f.join("Ana"), f.join("Ben"), f.join("Cat")
		f.meet(ana, ben)
		f.meet(ben, cat)
		for range 200 {
			m := f.members[r.IntN(3)]
			switch r.IntN(12) {
			case 0, 1, 2:
				buttons := shoppingButtons(m.screen())
				b := buttons[r.IntN(len(buttons))]
				if words := b.words(); (words == "Stop sharing" || words == "Really remove it") && r.IntN(3) > 0 {
					continue
				}
				m.press(b.click, "")
				if r.IntN(5) == 0 && slices.ContainsFunc(shoppingButtons(m.screen()), func(e *element) bool { return reflect.DeepEqual(e.click, b.click) }) {
					m.press(b.click, "")
				}
			case 3, 4:
				if len(shoppingSheetRows(m)) > 0 {
					shoppingAdd(m, fmt.Sprint("thing ", r.IntN(1000)))
				}
			case 5:
				m.typ("Name of a new list", fmt.Sprint("List ", r.IntN(30)))
				m.click("Make it")
			case 6:
				if r.IntN(3) == 0 {
					m.restart()
				}
			case 7:
				if len(m.waiting) > 0 && m.waiting[0].from != nil {
					m.waiting = m.waiting[1:]
				}
			default:
				if len(m.waiting) > 0 {
					p := m.waiting[0]
					m.waiting = m.waiting[1:]
					if p.from == nil {
						m.announce()
					} else {
						m.hear(variant("Peers.From", peerValue(p.from.id, p.from.name), p.value))
					}
				}
			}
		}
		f.settle()
		shoppingGreet(f, ana, ben)
		shoppingGreet(f, ben, cat)
		for _, m := range f.members {
			for slices.ContainsFunc(shoppingButtons(m.screen()), func(e *element) bool { return e.words() == "Join" }) {
				m.click("Join")
				shoppingAdd(m, "one more")
			}
		}
		f.settle()
		shared := map[string][]string{}
		for _, m := range f.members {
			for i := range shoppingSheetRows(m) {
				s := shoppingSheet(m, i)
				switch with := core.Show(fields(s["with"])[0]); with {
				case `"Shared"`:
					id := core.Show(s["id"])
					shared[id] = append(shared[id], core.Show(s["agreed"])+core.Show(s["upTo"])+core.Show(s["since"])+core.Show(s["unheard"]))
				case `"Parted"`:
					t.Errorf("seed %d: %s no longer agrees on list %d", seed, m.name, i)
				}
			}
		}
		for id, copies := range shared {
			if len(copies) != 2 || copies[0] != copies[1] {
				t.Errorf("seed %d: %d copies of %s, not two that are the same", seed, len(copies), id)
			}
		}
		t.Logf("seed %d: %d lists are shared", seed, len(shared))
	}
}

func shoppingButtons(e *element) (out []*element) {
	if e.click != nil {
		out = append(out, e)
	}
	for _, c := range e.children {
		out = append(out, shoppingButtons(c)...)
	}
	return out
}

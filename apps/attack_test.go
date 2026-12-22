package apps

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

// This file is about peers and strangers that mean harm, and about bad luck that
// looks the same.

func anaAndBo(t *testing.T, seed int64) (*world, *node, *node) {
	t.Parallel()
	w := newWorld(t, seed)
	return w, w.node("Ana", "198.51.100.1:7000", nil).settings(), w.node("Bo", "198.51.100.2:7000", nil).settings()
}

type caught struct {
	from, to string
	packet   []byte
}

// tap collects all that goes over the wire.
func (w *world) tap() *[]caught {
	all := new([]caught)
	w.seen = nil
	w.blocked = func(from, to string) bool {
		if len(w.seen) > 0 {
			*all = append(*all, caught{from, to, w.seen[len(w.seen)-1]})
		}
		w.seen = nil
		return false
	}
	return all
}

func (n *node) accepts(code string) {
	n.typ("Paste an invitation", code)
	n.click("Accept")
}

func (n *node) removes(peer string) {
	n.clickIn(n.row(peer), "Remove")
	n.clickIn(n.row(peer), "Really remove it")
}

func (n *node) renames(called string) {
	n.t.Helper()
	b := n.screen().find(func(e *element) bool { return e.input >= 0 && e.attrs["placeholder"] == "What you call it" })
	if b == nil {
		n.t.Fatal("no field for a name")
	}
	n.press(b.input, called)
}

// A peer that changed its copy of the app, to send more at once than it should.
func (w *world) cheat(name, addr string, changes ...string) *node {
	good := w.p
	w.p = loadApp(w.t, "Network", append([]string{
		"partSize =\n    900", "partSize =\n    3000",
		"roomForParts =\n    1020", "roomForParts =\n    3300",
		"window =\n    16", "window =\n    32",
	}, changes...)...)
	n := w.node(name, addr, nil).settings()
	w.p = good
	return n
}

// A stranger sends the first message of one peer again, under the id that another peer
// has just chosen.
func TestStolenSessionId(t *testing.T) {
	w, a, b := anaAndBo(t, 22)
	all := w.tap()
	p := w.node("Pia", "198.51.100.3:7000", nil).settings()
	a.invites(p)
	var hello []byte
	for _, c := range *all {
		if c.from == p.addr && c.to == a.addr && c.packet[0] == 1 {
			hello = c.packet
		}
	}
	a.invites(b)
	done := map[string]bool{}
	w.blocked = func(from, to string) bool {
		packet := w.seen[len(w.seen)-1]
		w.seen = nil
		if id := string(packet[1:9]); from == b.addr && to == a.addr && !done[id] {
			done[id] = true
			fake := slices.Clone(hello)
			copy(fake[1:9], id)
			w.after(0, func() { w.deliver("203.0.113.99:1", a.addr, fake) })
		}
		return false
	}
	b.stop()
	b.start()
	want := numbered("m", 5)
	for _, m := range want {
		b.says("Ana", m)
		w.run(5)
	}
	if len(done) == 0 {
		t.Error("nothing was tried")
	}
	w.expect(a, b, want)
}

// Old first messages come without end, under new ids or their own.
func TestOldGreetings(t *testing.T) {
	for _, own := range []bool{false, true} {
		t.Run(fmt.Sprint(own), func(t *testing.T) {
			w, a, b := anaAndBo(t, 23)
			all := w.tap()
			a.invites(b)
			b.stop()
			b.start()
			w.run(5)
			a.stop()
			a.start()
			w.run(10)
			hello := map[string][]byte{}
			for _, c := range *all {
				if c.packet[0] == 1 {
					hello[c.to] = c.packet
				}
			}
			if len(hello) != 2 {
				t.Fatal("not a greeting for each")
			}
			w.blocked = nil
			b.stop()
			b.start()
			for at := int64(1); at < 8000; at += 10 {
				w.after(at, func() {
					for to, h := range hello {
						fake := slices.Clone(h)
						if !own {
							w.r.Read(fake[1:9])
						}
						w.deliver("203.0.113.99:1", to, fake)
					}
				})
			}
			w.run(1)
			b.says("Ana", "after")
			a.says("Bo", "after")
			w.run(5)
			if got := fmt.Sprint(a.from(b), b.from(a)); got != "[after] [after]" {
				t.Errorf("heard %s", got)
			}
		})
	}
}

// A node may change its keys as often as the app lets it, and still meet others.
func TestManyKeyChanges(t *testing.T) {
	w, a, b := anaAndBo(t, 24)
	hub := w.node("Hub", "198.51.100.9:7000", nil).settings()
	a.invites(b)
	hub.invites(a)
	a.click("Make a recovery key")
	a.click("I have kept it")
	for range 59 {
		a.click("Change the keys")
		w.run(3)
	}
	a.click("Change the keys")
	if !strings.Contains(a.banner(), "as often as it can") {
		t.Errorf("Ana reads: %s", a.banner())
	}
	c := w.node("Cy", "198.51.100.3:7000", nil).settings()
	a.invites(c)
	a.says("Cy", "hello")
	w.expect(c, a, []string{"hello"})
	// After a long silence a node sends all its keys again.
	b.stop()
	a.says("Bo", "while off")
	w.run(600)
	b.start()
	w.run(600)
	w.expect(b, a, []string{"while off"})
	t.Logf("largest packet %d, highest cost %d", w.largest, w.mostCost())
}

// News that comes in one packet with new keys must not count as heard before it is.
func TestNewKeysWithNewAddress(t *testing.T) {
	w, a, b := anaAndBo(t, 26)
	a.invites(b)
	w.blocked = func(string, string) bool { return true }
	a.typ("Your name", "Ana Maria")
	a.typ("Address others can reach this node at", "198.51.100.77:7000")
	a.click("Save")
	w.blocked = nil
	a.click("Change the keys")
	w.routes["198.51.100.77:7000"] = a
	w.until("Bo knows the new name", 600, func() bool { return slices.Contains(b.roster, "Ana Maria") })
	if !strings.Contains(core.Show(b.save()), "198.51.100.77") {
		t.Error("Bo has not heard the new address")
	}
}

// Once two nodes claim one name, another change by either proves nothing. The recovery
// key does.
func TestDisputeStays(t *testing.T) {
	w, a, b := anaAndBo(t, 27)
	a.invites(b)
	a.click("Make a recovery key")
	w.run(5)
	code := a.code("earthling-recovery:")
	a.click("I have kept it")
	stolen := a.save()
	a.stop()
	thief := w.node("Thief", "198.51.100.66:7000", nil)
	thief.restore(stolen)
	thief.start()
	thief.click("Change the keys")
	w.run(20)
	thief.stop()
	a.start()
	a.click("Change the keys")
	w.run(300)
	a.stop()
	thief.start()
	thief.click("Change the keys")
	thief.says("", "send money")
	w.run(300)
	if got := b.from(a); len(got) > 0 {
		t.Errorf("Bo heard %q", got)
	}
	n := w.node("New", "198.51.100.5:7000", nil)
	n.typ("Paste a recovery key to take over from a lost node", code)
	n.click("Take over")
	n.tell(variant("Peers.Ask"))
	w.run(60)
	n.says("", "it is me")
	w.expect(b, a, []string{"it is me"})
}

// An invitation works once, also when the one who used it was known already.
func TestUsedInvitation(t *testing.T) {
	w, a, b := anaAndBo(t, 28)
	a.invites(b)
	a.click("Make an invitation")
	code := a.code("earthling:")
	b.accepts(code)
	w.run(60)
	a.removes("Bo")
	b.accepts(code)
	c := w.node("Cy", "198.51.100.3:7000", nil).settings()
	c.accepts(code)
	w.run(60)
	if len(a.roster) > 0 {
		t.Errorf("let in: %v", a.roster)
	}
}

// A node that has forgotten new keys gets them again.
func TestForgottenKeys(t *testing.T) {
	for _, how := range []string{"removed", "restored"} {
		t.Run(how, func(t *testing.T) {
			w, a, b := anaAndBo(t, 29)
			a.click("Make an invitation")
			code := a.code("earthling:")
			b.accepts(code)
			w.run(10)
			copied := b.save()
			a.click("Change the keys")
			w.run(10)
			if how == "removed" {
				b.removes("Ana")
				b.accepts(code)
			} else {
				b.stop()
				b.restore(copied)
				b.start()
			}
			b.says("Ana", "hello?")
			w.expect(a, b, []string{"hello?"})
		})
	}
}

// After a node was restored from a copy, what it says is new even though it has used
// the same numbers before.
func TestRestoredFromCopy(t *testing.T) {
	for _, off := range []bool{false, true} {
		for _, copies := range []int{0, 2} {
			t.Run(fmt.Sprint(off, copies), func(t *testing.T) {
				w, a, b := anaAndBo(t, 30)
				a.invites(b)
				w.run(5)
				name := func(s string) { a.typ("Your name", s); a.click("Save"); w.run(3) }
				var want []string
				say := func(what string, n int) {
					for _, m := range numbered(what, n) {
						a.says("Bo", m)
						want = append(want, m)
					}
				}
				say("copied", copies)
				copied := a.save()
				w.run(2)
				say("before", 3)
				w.run(2)
				name("Ana1")
				name("Ana2")
				a.stop()
				if off {
					b.stop()
				}
				a.restore(copied)
				a.start()
				say("after", 5)
				name("Ana3")
				w.run(30)
				if off {
					b.start()
				}
				w.expect(b, a, want)
				w.until("the new name", 60, func() bool { return slices.Contains(b.roster, "Ana3") })
			})
		}
	}
}

// Nobody can take the name that the owner gave to another.
func TestSameName(t *testing.T) {
	for _, called := range []string{"Cy", "Cy ", " Cy"} {
		w := newWorld(t, 31)
		a := w.node("Ana", "198.51.100.1:7000", nil).settings()
		b := w.node("Bo", "198.51.100.2:7000", nil).settings()
		a.invites(b)
		a.renames(called)
		c := w.node("Cy", "198.51.100.3:7000", nil).settings()
		a.click("Make an invitation")
		c.accepts(a.code("earthling:"))
		w.until("both are there", 60, func() bool { return len(a.roster) == 2 })
		if a.roster[0] == a.roster[1] {
			t.Errorf("%q: two nodes are called %s", called, a.roster[0])
		}
	}
}

// A message that takes most of the budget to read comes just when several peers must be
// tried again. If both fell into one event, that would fail for good, and with it the
// timer that everything else waits for.
func TestHardMessageWhenBusy(t *testing.T) {
	w := newWorld(t, 41)
	t.Parallel()
	w.delay = 5
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	var friends []*node
	for i := range 8 {
		n := w.node(fmt.Sprint("N", i), fmt.Sprintf("198.51.101.%d:7000", i), nil).settings()
		a.invites(n)
		friends = append(friends, n)
	}
	ok := w.node("Ok", "198.51.100.8:7000", nil).settings()
	a.invites(ok)
	m := w.cheat("Mal", "198.51.100.66:7000")
	a.invites(m)
	w.run(5)
	for _, n := range friends {
		n.stop()
	}
	a.says("", "to all")
	w.run(20)
	tries := a.timers["next"]
	w.lag = 60
	a.mostCost = 0
	// Mal's first packet is held back until just before the friends are due.
	var held []byte
	count := 0
	w.blocked = func(from, to string) bool {
		if from != m.addr {
			return false
		}
		count++
		if count == 1 {
			held = w.seen[len(w.seen)-1]
		}
		return count == 1 || w.now > tries-600 && w.now < tries+200
	}
	w.after(tries-600-w.now, func() {
		w.seen = nil
		m.says("", "small")
		m.tell(variant("Peers.ToAll", textValue(strings.Repeat("é", 36_000))))
	})
	w.after(tries-20-w.now, func() { w.deliver(m.addr, a.addr, held) })
	w.run(60)
	if got := a.from(m); len(got) == 0 || got[0] != "small" {
		t.Errorf("%d messages from Mal", len(got))
	}
	w.blocked = nil
	a.says("Ok", "still here")
	w.expect(ok, a, []string{"to all", "still here"})
	t.Logf("highest cost %d", a.mostCost)
}

// One peer sends far more than the apps can take. The others still get through, and
// what waits stays within limits.
func TestFloodByPeer(t *testing.T) {
	w := newWorld(t, 42)
	t.Parallel()
	w.delay = 20
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	m := w.cheat("Mal", "198.51.100.66:7000",
		"            List.map cut (List.range 0 (count - 1))", "            List.map (\\i -> let c = cut 0 in { place = i, kind = c.kind, bytes = c.bytes }) (List.range 0 31)",
		"if peer.sentUpTo + count - acked peer > mostWaiting then", "if peer.sentUpTo + 32 - acked peer > mostWaiting then",
		"| sentUpTo = peer.sentUpTo + count\n", "| sentUpTo = peer.sentUpTo + 32\n")
	a.invites(m)
	c := w.node("Cy", "198.51.100.3:7000", nil).settings()
	a.invites(c)
	for at := int64(0); at < 20_000; at += 25 {
		w.after(at, func() { m.says("", "") })
	}
	w.lag = 10
	w.run(3)
	want := numbered("m", 20)
	for _, s := range want {
		c.says("Ana", s)
	}
	took := w.until("Cy is heard", 14, func() bool { return len(a.from(c)) == 20 })
	if got := a.from(c); !slices.Equal(got, want) {
		t.Errorf("heard %q", got)
	}
	saved := len(core.Show(a.save()))
	w.run(10)
	t.Logf("Cy's messages took %d s, %d came from Mal, saved size %d then %d, highest cost %d", took, len(a.from(m)), saved, len(core.Show(a.save())), a.mostCost)
}

// What an earlier version of the app saved can still be read.
func TestEarlierState(t *testing.T) {
	w, a, b := anaAndBo(t, 44)
	a.invites(b)
	saved := core.Show(a.save())
	old := without(a.save(), "calledAt", "wokeAt")
	if core.Show(old) == saved {
		t.Fatal("nothing was left out")
	}
	a.stop()
	a.restore(old)
	a.start()
	a.says("Bo", "hello")
	b.says("Ana", "hello")
	w.expect(b, a, []string{"hello"})
	w.expect(a, b, []string{"hello"})
}

func without(v core.Value, names ...string) core.Value {
	t, ok := v.(*core.Tagged)
	if !ok {
		return v
	}
	if t.Tag == 1 && len(t.Fields) == 2 {
		if pair, ok := t.Fields[0].(*core.Tagged); ok && len(pair.Fields) == 2 {
			if name, ok := pair.Fields[0].(core.Bytes); ok && slices.Contains(names, string(name)) {
				return without(t.Fields[1], names...)
			}
		}
	}
	out := make([]core.Value, len(t.Fields))
	for i, f := range t.Fields {
		out[i] = without(f, names...)
	}
	return core.Tag(t.Tag, out...)
}

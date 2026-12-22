package apps

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

func numbered(what string, n int) (out []string) {
	for i := range n {
		out = append(out, fmt.Sprint(what, " ", i))
	}
	return out
}

func TestTwoNodes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 1)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	a.invites(b)
	a.says("Bo", "hello")
	b.says("", "hi all")
	b.tell(textValue("plain"))
	w.run(3)
	w.expect(b, a, []string{"hello"})
	w.expect(a, b, []string{"hi all"})
	if last := a.heard[len(a.heard)-1]; last != (heard{words: "plain"}) {
		t.Errorf("a plain message came as %q", last)
	}
	if a.heard[0].name != "Bo" {
		t.Errorf("the sender is called %q", a.heard[0].name)
	}
	// With nothing to say, nothing is sent.
	before := w.packets
	w.run(100_000)
	if w.packets != before {
		t.Errorf("%d packets while idle", w.packets-before)
	}
	t.Logf("largest packet %d, highest cost %d", w.largest, w.mostCost())
}

func TestBadWire(t *testing.T) {
	for seed := range int64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, seed)
			w.loss, w.repeat, w.delay = 0.25, 0.1, 400
			a := w.node("Ana", "198.51.100.1:7000", nil).settings()
			b := w.node("Bo", "198.51.100.2:7000", nil).settings()
			a.invites(b)
			fromA, fromB := numbered("a", 60), numbered("b", 40)
			fromA[20] = strings.Repeat("a long one ", 2000)
			fromB[10] = strings.Repeat("another ", 1500)
			for i, words := range fromA {
				a.says("Bo", words)
				if i < len(fromB) {
					b.says("Ana", fromB[i])
				}
				if w.r.Intn(4) == 0 {
					w.run(1)
				}
				if w.r.Intn(15) == 0 {
					n := []*node{a, b}[w.r.Intn(2)]
					n.stop()
					w.run(w.r.Int63n(20))
					n.start()
				}
			}
			w.expect(b, a, fromA)
			w.expect(a, b, fromB)
			w.run(400)
			w.expect(b, a, fromA)
			w.expect(a, b, fromB)
			if w.largest > 1232 {
				t.Errorf("a packet of %d bytes", w.largest)
			}
			t.Logf("%d packets, largest %d, highest cost %d", w.packets, w.largest, w.mostCost())
		})
	}
}

func TestLongAbsence(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	a.invites(b)
	b.stop()
	want := numbered("while away", 50)
	for _, words := range want {
		a.says("Bo", words)
		w.run(3600)
	}
	before := w.packets
	w.run(7 * 86400)
	if perDay := (w.packets - before) / 7; perDay > 200 {
		t.Errorf("%d packets a day to a node that is away", perDay)
	}
	b.start()
	took := w.until("Bo has caught up", 60, func() bool { return len(b.from(a)) == len(want) })
	w.expect(b, a, want)
	t.Logf("caught up in %d seconds", took)
}

// A peer that never comes back must not stop the others.
func TestFullOutbox(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 13)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	c := w.node("Cy", "198.51.100.3:7000", nil).settings()
	a.invites(b)
	a.invites(c)
	c.stop()
	big := strings.Repeat("x", 60_000)
	for range 75 {
		a.says("Cy", big)
	}
	a.says("Cy", "one too many")
	a.instance.mostCost = 0
	a.says("", "still here")
	w.expect(b, a, []string{"still here"})
	if s := a.row("Cy").words(); !strings.Contains(s, "not kept") {
		t.Errorf("the screen says %q", s)
	}
	a.save()
	t.Logf("highest cost with a full outbox %d", a.instance.mostCost)
	c.start()
	w.until("Cy has caught up", 900, func() bool { return len(c.from(a)) >= 75 })
	a.says("Cy", "back to normal")
	w.until("the last one", 60, func() bool { return c.from(a)[len(c.from(a))-1] == "back to normal" })
}

// Both are hidden, and only the third can be reached.
func TestRelayAndMeeting(t *testing.T) {
	t.Parallel()
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprint("strict ", strict), func(t *testing.T) {
			w := newWorld(t, 3)
			w.loss = 0.05
			r := w.node("Rie", "198.51.100.9:7000", nil).settings()
			a := w.node("Ana", "192.168.1.2:7000", w.router("203.0.113.1", strict)).settings()
			b := w.node("Bo", "192.168.1.2:7000", w.router("203.0.113.2", strict)).settings()
			r.invites(a)
			r.invites(b)
			a.click("Make an invitation")
			if !strings.Contains(a.banner(), "relay") {
				t.Errorf("Ana says %q", a.banner())
			}
			a.clickIn(a.row("Rie"), "Use as my relay")
			b.clickIn(b.row("Rie"), "Use as my relay")
			r.click("Pass packets on between my peers")
			w.run(5)
			a.invites(b)
			a.says("Bo", "through a third")
			b.says("Ana", "same here")
			w.expect(b, a, []string{"through a third"})
			w.expect(a, b, []string{"same here"})
			w.run(200)
			way := "directly"
			if strict {
				way = "through Rie"
			}
			if s := a.row("Bo").words() + b.row("Ana").words(); strings.Count(s, way) != 2 {
				t.Errorf("not %s: %s", way, s)
			}
			long := strings.Repeat("long ", 5000)
			a.says("Bo", long)
			w.expect(b, a, []string{"through a third", long})
			for _, h := range r.heard {
				t.Errorf("the relay heard %q", h)
			}
			if !strict {
				// Once they talk directly, they do without the relay.
				r.stop()
				a.says("Bo", "alone")
				w.expect(b, a, []string{"through a third", long, "alone"})
			}
			if w.largest > 1232 {
				t.Errorf("a packet of %d bytes", w.largest)
			}
		})
	}
}

func TestHiddenNodeHearsAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	home := w.router("203.0.113.1", false)
	b := w.node("Bo", "192.168.1.2:7000", home).settings()
	a.invites(b)
	w.run(3 * 3600)
	a.says("Bo", "still there?")
	w.run(2)
	w.expect(b, a, []string{"still there?"})

	// The router starts again and forgets everything.
	home.inside, home.ports, home.open = map[int]*node{}, map[string]int{}, map[string]int64{}
	home.next = 50000
	w.run(30)
	a.says("Bo", "and now?")
	w.run(2)
	w.expect(b, a, []string{"still there?", "and now?"})
}

func TestMovingHouse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 5)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	c := w.node("Cy", "198.51.100.3:7000", nil).settings()
	a.invites(b)
	a.invites(c)
	c.stop()
	delete(w.routes, a.addr)
	a.addr = "198.51.100.77:7000"
	w.routes[a.addr] = a
	a.settings()
	w.run(5)
	b.says("Ana", "found you")
	w.expect(a, b, []string{"found you"})
	c.start()
	w.run(20)
	c.says("Ana", "so did I")
	w.expect(a, c, []string{"so did I"})
}

func TestKeyChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 6)
	w.loss = 0.1
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	c := w.node("Cy", "198.51.100.3:7000", nil).settings()
	a.invites(b)
	a.invites(c)
	stolen := a.save()
	c.stop()
	id := a.me
	var want []string
	for i := range 7 {
		a.click("Change the keys")
		want = append(want, fmt.Sprint("key ", i))
		a.says("Bo", want[i])
		w.run(20)
	}
	w.expect(b, a, want)
	// Both change while they are apart.
	b.stop()
	a.click("Change the keys")
	a.stop()
	b.start()
	b.click("Change the keys")
	b.says("Ana", "me too")
	a.start()
	w.expect(a, b, []string{"me too"})
	// Cy slept through all of it.
	c.says("Ana", "did I miss anything?")
	c.start()
	w.expect(a, c, []string{"did I miss anything?"})
	if a.me != id || w.largest > 1700 {
		t.Errorf("the id changed, or a packet of %d bytes", w.largest)
	}
	// The old keys are of no use any more.
	w.loss = 0
	a.stop()
	w.run(100)
	thief := w.node("Thief", "198.51.100.66:7000", nil)
	thief.restore(stolen)
	thief.start()
	thief.says("", "send money")
	w.run(1000)
	for _, n := range []*node{b, c} {
		if slices.Contains(n.from(a), "send money") {
			t.Errorf("%s believed the thief", n.name)
		}
	}
	a.start()
	a.says("Bo", "I am here")
	w.expect(b, a, append(want, "I am here"))
}

func TestStolenKeysAndRecovery(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 7)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	c := w.node("Cy", "198.51.100.3:7000", nil).settings()
	a.invites(b)
	a.invites(c)
	a.click("Make a recovery key")
	recovery := a.code("earthling-recovery:")
	a.click("I have kept it")
	w.run(10)
	stolen := a.save()

	// The thief changes the keys, and Bo hears of it first.
	a.stop()
	thief := w.node("Thief", "198.51.100.66:7000", nil)
	thief.restore(stolen)
	thief.start()
	thief.click("Change the keys")
	w.run(20)

	// Ana takes the name back on a new machine.
	d := w.node("Ana", "198.51.100.4:7000", nil)
	d.typ("Paste a recovery key to take over from a lost node", recovery)
	d.click("Take over")
	if !strings.Contains(d.banner(), "taken over") {
		t.Fatalf("says %q", d.banner())
	}
	d.settings()
	if d.me != a.me || !slices.Equal(d.roster, []string{"Bo", "Cy"}) {
		t.Fatalf("another id, or peers %v", d.roster)
	}
	d.says("", "back again")
	w.expect(b, d, []string{"back again"})
	w.expect(c, d, []string{"back again"})
	b.says("Ana", "welcome")
	w.expect(d, b, []string{"welcome"})
	thief.says("", "it is me")
	w.run(1000)
	if got := append(b.from(d), c.from(d)...); slices.Contains(got, "it is me") {
		t.Errorf("believed the thief: %q", got)
	}

	// The recovery key works once.
	e := w.node("Second", "198.51.100.5:7000", nil)
	e.typ("Paste a recovery key to take over from a lost node", recovery)
	e.click("Take over")
	w.run(60)
	e.says("", "also me")
	w.run(1000)
	if slices.Contains(b.from(d), "also me") {
		t.Error("a second recovery was believed")
	}
	if !strings.Contains(b.row("Ana").words(), "someone else has this node's keys") {
		t.Errorf("the dispute does not show: %s", b.row("Ana").words())
	}
}

// Without a recovery key, two different changes cannot be settled.
func TestDispute(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 8)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	a.invites(b)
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
	a.says("Bo", "real")
	w.run(1000)
	if !strings.Contains(b.row("Ana").words(), "someone else has this node's keys") || len(b.from(a)) != 0 {
		t.Fatalf("%s, heard %q", b.row("Ana").words(), b.from(a))
	}
	// Bo asks Ana in person, and starts again from a new invitation.
	b.clickIn(b.row("Ana"), "Remove")
	b.clickIn(b.row("Ana"), "Really remove it")
	a.invites(b)
	w.expect(b, a, []string{"real"})
	b.says("Ana", "good")
	w.expect(a, b, []string{"good"})
}

func TestRemovedAndRestored(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 9)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	a.invites(b)
	a.says("Bo", "one")
	b.says("Ana", "uno")
	w.run(5)
	copied := a.save()
	b.clickIn(b.row("Ana"), "Remove")
	b.clickIn(b.row("Ana"), "Really remove it")
	a.says("Bo", "two")
	w.run(60)
	if len(b.from(a)) != 1 {
		t.Error("Bo still hears Ana")
	}
	a.invites(b)
	w.expect(b, a, []string{"one", "two"})

	// Ana's node is set back to a copy, and numbers messages as it did before.
	a.says("Bo", "three")
	w.run(5)
	a.stop()
	a.restore(copied)
	a.start()
	w.run(10)
	a.says("Bo", "four")
	b.says("Ana", "dos")
	w.expect(b, a, []string{"one", "two", "three", "four"})
	w.expect(a, b, []string{"uno", "dos"})
}

// Strangers can send anything, also copies of real packets.
func TestStrangers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 10)
	var seen [][]byte
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	w.blocked = func(from, to string) bool { return false }
	a.invites(b)
	tap := w.node("Tap", "198.51.100.9:7000", nil).settings()
	want := numbered("m", 10)
	for _, words := range want {
		a.says("Bo", words)
		w.run(1)
	}
	seen = w.seen
	for range 600 {
		packet := slices.Clone(seen[w.r.Intn(len(seen))])
		switch w.r.Intn(4) {
		case 0:
			packet[w.r.Intn(len(packet))] ^= byte(1 + w.r.Intn(255))
		case 1:
			packet = packet[:w.r.Intn(len(packet))]
		case 2:
			w.r.Read(packet[w.r.Intn(len(packet)):])
		}
		w.deliver(tap.addr, []string{a.addr, b.addr}[w.r.Intn(2)], packet)
	}
	w.expect(b, a, want)
	a.says("Bo", "after all that")
	b.says("Ana", "still fine")
	w.expect(b, a, append(want, "after all that"))
	w.expect(a, b, []string{"still fine"})
	if len(tap.heard) > 0 || slices.Contains(a.roster, "Tap") {
		t.Error("a stranger got in")
	}
}

func TestLargeMessages(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 11)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	a.invites(b)
	var want []string
	for _, letter := range []string{"é", "漢", "🎉"} {
		big := strings.Repeat(letter, 62_000/len(letter))
		want = append(want, big)
		a.says("Bo", big)
		took := w.until("the large message", 120, func() bool { return len(b.from(a)) == len(want) })
		w.expect(b, a, want)
		t.Logf("%s took %d seconds, highest cost %d", letter, took, w.mostCost())
	}
	a.says("Bo", want[0]+"!!"+strings.Repeat(" ", 1500))
	if !strings.Contains(a.banner(), "too large") {
		t.Errorf("says %q", a.banner())
	}
}

// Packets that overtake each other or get lost must not set off many more.
func TestPacketCount(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		loss float64
		most float64 // packets for each part, at least one there and one back
	}{{0, 2.6}, {0.1, 3.5}} {
		w := newWorld(t, 14)
		a := w.node("Ana", "198.51.100.1:7000", nil).settings()
		b := w.node("Bo", "198.51.100.2:7000", nil).settings()
		a.invites(b)
		w.loss, w.delay = c.loss, 60
		before, start := w.packets, w.now
		for range 5 {
			a.says("Bo", strings.Repeat("x", 60_000))
		}
		w.until("all five", 120, func() bool { return len(b.from(a)) == 5 })
		perPart := float64(w.packets-before) / (5 * 67)
		t.Logf("losing %v: %.1f packets for each part, %.0f seconds", c.loss, perPart, float64(w.now-start)/1000)
		if perPart > c.most {
			t.Errorf("losing %v: %.1f packets for each part", c.loss, perPart)
		}
	}
}

// A peer may send the values that are hardest to read. They must never stop the app.
func TestHardMessages(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 15)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	b := w.node("Bo", "198.51.100.2:7000", nil).settings()
	a.invites(b)
	many := func(n int, v core.Value) core.Value {
		all := make([]core.Value, n)
		for i := range all {
			all[i] = v
		}
		return core.Tag(vList, list(all...))
	}
	deep := core.Value(textValue(""))
	for range 6000 {
		deep = core.Tag(vList, list(deep))
	}
	record := core.Tag(vRecord, list(core.Tag(0, core.Bytes(""), core.Tag(vInt, core.Int(0)))))
	for what, v := range map[string]core.Value{
		"numbers": many(11_000, core.Tag(vInt, core.Int(0))), "empty lists": many(11_000, core.Tag(vList, list())),
		"records": many(4_000, record), "variants": many(5_000, variant("")), "depth": deep,
	} {
		b.instance.mostCost = 0
		a.tell(variant("Peers.ToAll", v))
		b.others = 0
		w.until(what, 60, func() bool { return b.others == 1 })
		t.Logf("%s: highest cost %d", what, b.instance.mostCost)
	}
	a.says("Bo", "fine")
	w.expect(b, a, []string{"fine"})
}

func TestManyPeers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 12)
	a := w.node("Ana", "198.51.100.1:7000", nil).settings()
	var others []*node
	for i := range 30 {
		n := w.node(fmt.Sprint("N", i), fmt.Sprintf("198.51.101.%d:7000", i), nil).settings()
		a.invites(n)
		others = append(others, n)
	}
	a.says("", "everyone")
	a.stop()
	w.run(100)
	a.start()
	w.run(30)
	a.says("", "again")
	for _, n := range others {
		w.expect(n, a, []string{"everyone", "again"})
	}
	t.Logf("highest cost %d", w.mostCost())
}

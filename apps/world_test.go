package apps

import (
	"container/heap"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

// This file is a small world for the network app: nodes, routers and a wire that
// loses, repeats and reorders packets, all on a clock of its own. The same seed
// always gives the same run.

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

type event struct {
	at, seq int64
	do      func()
}

type events []event

func (q events) Len() int { return len(q) }
func (q events) Less(i, j int) bool {
	return q[i].at < q[j].at || q[i].at == q[j].at && q[i].seq < q[j].seq
}
func (q events) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *events) Push(x any)   { *q = append(*q, x.(event)) }
func (q *events) Pop() any {
	old := *q
	x := old[len(old)-1]
	*q = old[:len(old)-1]
	return x
}

type world struct {
	t      *testing.T
	p      *program
	r      *rand.Rand
	now    int64
	seq    int64
	queue  events
	nodes  []*node
	routes map[string]*node
	nats   map[string]*nat

	loss, repeat float64
	delay        int64 // the longest; packets overtake each other below it
	blocked      func(from, to string) bool

	packets, largest int
	seen             [][]byte
	mostCost         int64
}

func newWorld(t *testing.T, seed int64) *world {
	return &world{
		t: t, p: load(t, "testdata/Harness.earth"), r: rand.New(rand.NewSource(seed)),
		now: 1_800_000_000_000, delay: 40, routes: map[string]*node{}, nats: map[string]*nat{},
	}
}

func (w *world) after(ms int64, do func()) {
	w.seq++
	heap.Push(&w.queue, event{w.now + ms, w.seq, do})
}

// run lets some seconds pass.
func (w *world) run(seconds int64) {
	end := w.now + seconds*1000
	for len(w.queue) > 0 && w.queue[0].at <= end {
		e := heap.Pop(&w.queue).(event)
		w.now = e.at
		e.do()
	}
	w.now = end
}

// until runs until something holds, and gives the seconds it took.
func (w *world) until(what string, limit int64, holds func() bool) int64 {
	w.t.Helper()
	start := w.now
	for !holds() {
		if w.now-start > limit*1000 {
			for _, n := range w.nodes {
				w.t.Logf("%s: %s", n.name, n.screen().words())
			}
			w.t.Fatalf("after %d seconds, still not: %s", limit, what)
		}
		w.run(1)
	}
	return (w.now - start) / 1000
}

// nat is a home router. It lets a packet in only as an answer. A strict one also
// uses another port for each address it sends to.
type nat struct {
	ip     string
	strict bool
	next   int
	ports  map[string]int   // node, or node and address, to the outer port
	inside map[int]*node    // outer port to node
	open   map[string]int64 // outer port and address to when it was last used
}

func (w *world) router(ip string, strict bool) *nat {
	r := &nat{ip: ip, strict: strict, next: 40000, ports: map[string]int{}, inside: map[int]*node{}, open: map[string]int64{}}
	w.nats[ip] = r
	return r
}

type heard struct{ from, name, words string }

type node struct {
	w      *world
	name   string
	addr   string
	nat    *nat
	up     bool
	app    core.Value
	timers map[string]int64
	count  int64
	heard  []heard
	roster []string // names of peers, once asked for
	ids    map[string]string
	me     string
}

func (w *world) node(name, addr string, behind *nat) *node {
	v, err := w.p.ev.Open(w.p.p.Definitions["start"].Hash)
	if err != nil {
		w.t.Fatal(err)
	}
	n := &node{w: w, name: name, addr: addr, nat: behind, up: true, app: v, timers: map[string]int64{}}
	w.nodes = append(w.nodes, n)
	if behind == nil {
		w.routes[addr] = n
	}
	n.give(core.Tag(inStarted))
	n.tell(variant("Peers.Ask"))
	return n
}

func (n *node) context() core.Value {
	n.count++
	h := sha256.Sum256(binary.BigEndian.AppendUint64([]byte(n.name), uint64(n.count)))
	return core.Tag(0, core.Bytes(h[:]), core.Int(n.w.now))
}

// The functions of a running app, in order of name.
func (n *node) part(i int) core.Value { return fields(fields(n.app)[0])[i] }

func (n *node) apply(f core.Value, args ...core.Value) core.Value {
	n.w.t.Helper()
	v, cost, err := n.w.p.ev.Apply(f, args, 5_000_000)
	if err != nil {
		n.w.t.Fatalf("%s: %v after %d", n.name, err, cost)
	}
	n.w.mostCost = max(n.w.mostCost, cost)
	return v
}

func (n *node) step(v core.Value) {
	n.w.t.Helper()
	f := fields(v)
	n.app = f[0]
	for _, e := range items(f[1]) {
		n.effect(e.(*core.Tagged))
	}
}

func (n *node) give(incoming core.Value) {
	n.w.t.Helper()
	n.step(n.apply(n.part(1), n.context(), incoming))
}

// tell gives the network app something from the app called chat.
func (n *node) tell(v core.Value) {
	n.w.t.Helper()
	n.give(core.Tag(inTold, core.Bytes("chat"), v))
}

func (n *node) effect(e *core.Tagged) {
	switch e.Tag {
	case outSetTimer:
		label, at := text(e.Fields[0]), e.Fields[1].(core.Number).Int.Int64()
		n.timers[label] = at
		n.arm(label, at)
	case outPkt:
		if n.up {
			n.w.wire(n, text(e.Fields[0]), []byte(text(e.Fields[1])))
		}
	case outTell:
		n.told(text(e.Fields[0]), e.Fields[1].(*core.Tagged))
	default:
		n.w.t.Errorf("%s gave the effect %d", n.name, e.Tag)
	}
}

func (n *node) arm(label string, at int64) {
	n.w.after(max(at-n.w.now, 0), func() {
		if n.up && n.timers[label] == at {
			delete(n.timers, label)
			n.give(core.Tag(inTimer, core.Bytes(label)))
		}
	})
}

func (n *node) told(app string, v *core.Tagged) {
	if app != "chat" {
		n.w.t.Errorf("a message for %q", app)
	}
	switch {
	case v.Tag == vText:
		n.heard = append(n.heard, heard{words: text(v.Fields[0])})
	case v.Tag == vVariant && text(v.Fields[0]) == "Peers.From":
		in := items(v.Fields[1])
		who := items(fields(in[0])[0])
		n.heard = append(n.heard, heard{text(fields(who[0])[0]), text(fields(who[1])[0]), text(fields(in[1])[0])})
	case v.Tag == vVariant && text(v.Fields[0]) == "Peers.Everyone":
		in := items(v.Fields[1])
		n.me = text(fields(items(fields(in[0])[0])[0])[0])
		n.roster, n.ids = nil, map[string]string{}
		for _, p := range items(fields(in[1])[0]) {
			who := items(fields(p)[0])
			name := text(fields(who[1])[0])
			n.roster = append(n.roster, name)
			n.ids[name] = text(fields(who[0])[0])
		}
	default:
		n.w.t.Errorf("chat was told %s", core.Show(v))
	}
}

func (w *world) wire(n *node, to string, packet []byte) {
	w.packets++
	w.largest = max(w.largest, len(packet))
	if len(w.seen) < 200 {
		w.seen = append(w.seen, packet)
	}
	from := n.addr
	if r := n.nat; r != nil {
		key := n.name
		if r.strict {
			key += " " + to
		}
		if r.ports[key] == 0 {
			r.next++
			r.ports[key] = r.next
			r.inside[r.next] = n
		}
		r.open[fmt.Sprint(r.ports[key], " ", to)] = w.now
		from = fmt.Sprintf("%s:%d", r.ip, r.ports[key])
	}
	if w.blocked != nil && w.blocked(from, to) {
		return
	}
	copies := 1
	if w.r.Float64() < w.repeat {
		copies = 2
	}
	for range copies {
		if w.r.Float64() < w.loss {
			continue
		}
		w.after(1+w.r.Int63n(max(w.delay, 1)), func() { w.deliver(from, to, packet) })
	}
}

func (w *world) deliver(from, to string, packet []byte) {
	n := w.routes[to]
	if n == nil {
		ip, port, _ := strings.Cut(to, ":")
		if r := w.nats[ip]; r != nil {
			var p int
			fmt.Sscan(port, &p)
			if last, ok := r.open[fmt.Sprint(p, " ", from)]; ok && w.now-last < 30_000 {
				n = r.inside[p]
			}
		}
	}
	if n != nil && n.up {
		n.give(core.Tag(inPacket, core.Bytes(from), core.Bytes(packet)))
	}
}

// stop and start are a crash and a restart: everything saved is kept, and is read
// back through the codec now and then as an upgrade would.
func (n *node) stop() { n.up = false }

func (n *node) start() {
	n.w.t.Helper()
	n.up = true
	n.restore(n.save())
	n.give(core.Tag(inWoke))
	for label, at := range n.timers {
		n.arm(label, at)
	}
}

func (n *node) save() core.Value {
	n.w.t.Helper()
	v, _, err := n.w.p.ev.Apply(n.part(2), []core.Value{core.Tag(0)}, 25_000_000)
	if err != nil {
		n.w.t.Fatal(err)
	}
	return v
}

func (n *node) restore(saved core.Value) {
	n.w.t.Helper()
	f, err := n.w.p.ev.Open(n.w.p.p.Definitions["reload"].Hash)
	if err != nil {
		n.w.t.Fatal(err)
	}
	v, _, err := n.w.p.ev.Apply(f, []core.Value{saved}, 25_000_000)
	if err != nil {
		n.w.t.Fatal(err)
	}
	if r := v.(*core.Tagged); r.Tag == 0 {
		n.app = r.Fields[0]
	} else {
		n.w.t.Fatalf("%s cannot read what it saved: %s", n.name, core.Show(r))
	}
}

// element is part of a screen.
type element struct {
	tag, text    string
	attrs        map[string]string
	click, input int64
	children     []*element
}

func (n *node) screen() *element {
	n.w.t.Helper()
	v, cost, err := n.w.p.ev.Apply(n.part(3), []core.Value{core.Tag(0)}, 2_000_000)
	if err != nil {
		n.w.t.Fatalf("the screen of %s: %v after %d", n.name, err, cost)
	}
	return readElement(v.(*core.Tagged))
}

func readElement(v *core.Tagged) *element {
	if v.Tag == vText {
		return &element{text: text(v.Fields[0])}
	}
	e := &element{attrs: map[string]string{}, click: -1, input: -1}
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
				number := fields(fields(a)[1])[0].(core.Number).Int.Int64()
				if text(fields(a)[0]) == "click" {
					e.click = number
				} else {
					e.input = number
				}
			}
		case "children":
			for _, c := range items(value.Fields[0]) {
				e.children = append(e.children, readElement(c.(*core.Tagged)))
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

func (n *node) press(number int64, words string) {
	n.w.t.Helper()
	n.step(n.apply(n.part(0), n.context(), core.Int(number), core.Bytes(words)))
}

// row is the part of the screen about one peer.
func (n *node) row(peer string) *element {
	n.w.t.Helper()
	e := n.screen().find(func(e *element) bool {
		return e.tag == "li" && len(e.children) > 0 && e.children[0].words() == peer
	})
	if e == nil {
		n.w.t.Fatalf("%s shows no peer %q: %s", n.name, peer, n.screen().words())
	}
	return e
}

func (n *node) clickIn(e *element, label string) {
	n.w.t.Helper()
	b := e.find(func(e *element) bool { return e.click >= 0 && e.words() == label })
	if b == nil {
		n.w.t.Fatalf("%s shows no button %q: %s", n.name, label, e.words())
	}
	n.press(b.click, "")
}

func (n *node) click(label string) {
	n.w.t.Helper()
	n.clickIn(n.screen(), label)
}

func (n *node) typeIn(e *element, place, words string) {
	n.w.t.Helper()
	b := e.find(func(e *element) bool { return e.input >= 0 && e.attrs["placeholder"] == place })
	if b == nil {
		n.w.t.Fatalf("%s shows no field %q", n.name, place)
	}
	n.press(b.input, words)
}

func (n *node) typ(place, words string) {
	n.w.t.Helper()
	n.typeIn(n.screen(), place, words)
}

// code is the long text on the screen that starts with a word.
func (n *node) code(start string) string {
	n.w.t.Helper()
	e := n.screen().find(func(e *element) bool { return e.tag == "code" && strings.HasPrefix(e.words(), start) })
	if e == nil {
		n.w.t.Fatalf("%s shows no %s: %s", n.name, start, n.screen().words())
	}
	return e.words()
}

func (n *node) banner() string {
	return n.screen().find(func(e *element) bool { return e.attrs["class"] == "banner" }).words()
}

// settings gives a node a name and, unless it is hidden, its address.
func (n *node) settings() *node {
	n.w.t.Helper()
	n.typ("Your name", n.name)
	if n.nat == nil {
		n.typ("Address others can reach this node at", n.addr)
	}
	n.click("Save")
	return n
}

func (n *node) invites(other *node) {
	n.w.t.Helper()
	n.click("Make an invitation")
	other.typ("Paste an invitation", n.code("earthling:"))
	other.click("Accept")
	if b := other.banner(); b != "" {
		n.w.t.Fatalf("%s says: %s", other.name, b)
	}
	n.w.until(fmt.Sprintf("%s and %s know each other", n.name, other.name), 120, func() bool {
		return slices.Contains(n.roster, other.name) && slices.Contains(other.roster, n.name) && other.isUpToDate(n.name) && n.isUpToDate(other.name)
	})
}

func (n *node) isUpToDate(peer string) bool {
	return strings.Contains(n.row(peer).words(), "up to date")
}

// says sends to one peer, or to all if the name is empty.
func (n *node) says(peer, words string) {
	n.w.t.Helper()
	if peer == "" {
		n.tell(variant("Peers.ToAll", textValue(words)))
		return
	}
	id, ok := n.ids[peer]
	if !ok {
		n.w.t.Fatalf("%s has no peer %s: %v", n.name, peer, n.roster)
	}
	n.tell(variant("Peers.To", core.Tag(vBytes, core.Bytes(id)), textValue(words)))
}

// from gives everything heard from one node, in order.
func (n *node) from(other *node) (out []string) {
	for _, h := range n.heard {
		if h.from == other.me {
			out = append(out, h.words)
		}
	}
	return out
}

func (w *world) expect(n, other *node, want []string) {
	w.t.Helper()
	w.until(fmt.Sprintf("%s has all from %s", n.name, other.name), 900, func() bool { return len(n.from(other)) >= len(want) })
	if got := n.from(other); !slices.Equal(got, want) {
		w.t.Fatalf("%s heard from %s\n%.300q\nwant\n%.300q", n.name, other.name, got, want)
	}
}

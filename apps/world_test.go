package apps

import (
	"container/heap"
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
	lag          int64 // how late timers go off
	blocked      func(from, to string) bool

	packets, largest int
	seen             [][]byte
}

func newWorld(t *testing.T, seed int64) *world {
	return &world{
		t: t, p: loadApp(t, "Network"), r: rand.New(rand.NewSource(seed)),
		now: 1_800_000_000_000, delay: 40, routes: map[string]*node{}, nats: map[string]*nat{},
	}
}

func (w *world) after(ms int64, do func()) {
	w.seq++
	heap.Push(&w.queue, event{w.now + ms, w.seq, do})
}

// mostCost is the most that one event has cost any node.
func (w *world) mostCost() (most int64) {
	for _, n := range w.nodes {
		most = max(most, n.instance.mostCost)
	}
	return most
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
	*instance
	w      *world
	addr   string
	nat    *nat
	up     bool
	timers map[string]int64
	heard  []heard
	roster []string // names of peers, once asked for
	ids    map[string]string
	me     string
	others int // messages that are not text
}

func (w *world) node(name, addr string, behind *nat) *node {
	n := &node{w: w, addr: addr, nat: behind, up: true, timers: map[string]int64{}}
	n.instance = newInstance(w.p, name, func() int64 { return w.now }, n.act)
	w.nodes = append(w.nodes, n)
	if behind == nil {
		w.routes[addr] = n
	}
	n.give(core.Tag(inStarted))
	n.tell(variant("Peers.Ask"))
	return n
}

// tell gives the network app something from the app called chat.
func (n *node) tell(v core.Value) {
	n.w.t.Helper()
	n.give(core.Tag(inTold, core.Bytes("chat"), v))
}

func (n *node) act(e *core.Tagged) {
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
	n.w.after(max(at-n.w.now, 0)+n.w.lag, func() {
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
		if in[1].(*core.Tagged).Tag != vText {
			n.others++
			return
		}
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
	if len(packet) > 12<<10 {
		w.t.Errorf("%s sent %d bytes, more than a node lets through", n.name, len(packet))
		return
	}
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

package apps

import (
	"crypto/sha256"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

// This file is for testing apps that talk to the same app on other nodes. The network
// between them is a pretend one that keeps the promises of the real network app:
// messages come once and in order, however long the other side was away.

const inWeb, outFetch, outRespond = 3, 2, 3

type friends struct {
	t       *testing.T
	p       *program
	now     int64
	members []*friend
}

type friend struct {
	*instance
	f        *friends
	id       []byte
	peers    []*friend
	names    map[*friend]string // what this one calls the others
	asked    bool
	away     bool // cut off: nothing comes in or goes out until false again
	waiting  []parcel
	timers   map[string]int64
	response *core.Tagged                // the last answer to a web request
	others   []*core.Tagged              // all other effects, for the test to look at
	drop     func(value core.Value) bool // if set, says which messages to lose on the way in
}

type parcel struct {
	from  *friend
	value core.Value
}

func newFriends(t *testing.T, module string) *friends {
	t.Helper()
	return &friends{t: t, p: loadApp(t, module), now: 1_800_000_000_000}
}

// join adds a node with the app installed and started, but no peers.
func (f *friends) join(name string) *friend {
	f.t.Helper()
	id := sha256.Sum256([]byte("id of " + name))
	m := &friend{f: f, id: id[:], names: map[*friend]string{}, timers: map[string]int64{}}
	m.instance = newInstance(f.p, name, func() int64 { return f.now }, m.act)
	f.members = append(f.members, m)
	m.give(core.Tag(inStarted))
	return m
}

// meet makes peers of two nodes.
func (f *friends) meet(a, b *friend) {
	f.t.Helper()
	a.peers, b.peers = append(a.peers, b), append(b.peers, a)
	a.names[b], b.names[a] = b.name, a.name
	a.announce()
	b.announce()
	f.settle()
}

func peerValue(id []byte, name string) core.Value {
	return core.Tag(vList, list(core.Tag(vBytes, core.Bytes(id)), textValue(name)))
}

func (m *friend) announce() {
	m.t.Helper()
	if !m.asked {
		return
	}
	var all []core.Value
	for _, p := range m.peers {
		all = append(all, peerValue(p.id, m.names[p]))
	}
	m.hear(variant("Peers.Everyone", peerValue(m.id, m.name), core.Tag(vList, list(all...))))
}

func (m *friend) hear(v core.Value) {
	m.t.Helper()
	m.give(core.Tag(inTold, core.Bytes("network"), v))
}

func (m *friend) act(e *core.Tagged) {
	switch e.Tag {
	case outSetTimer:
		m.timers[text(e.Fields[0])] = e.Fields[1].(core.Number).Int.Int64()
	case outCancelTimer:
		delete(m.timers, text(e.Fields[0]))
	case outRespond:
		m.response = e.Fields[1].(*core.Tagged)
	case outTell:
		if text(e.Fields[0]) == "network" {
			m.request(e.Fields[1].(*core.Tagged))
			return
		}
		m.others = append(m.others, e)
	default:
		m.others = append(m.others, e)
	}
}

func (m *friend) request(v *core.Tagged) {
	in := items(v.Fields[1])
	switch name := text(v.Fields[0]); name {
	case "Peers.Ask":
		m.asked = true
		// The answer comes after this event, as it does on a node.
		m.waiting = append(m.waiting, parcel{})
	case "Peers.To":
		id := text(fields(in[0])[0])
		for _, p := range m.peers {
			if string(p.id) == id {
				p.waiting = append(p.waiting, parcel{m, in[1]})
			}
		}
	case "Peers.ToAll":
		for _, p := range m.peers {
			p.waiting = append(p.waiting, parcel{m, in[0]})
		}
	default:
		m.t.Errorf("%s asked the network for %s", m.name, name)
	}
}

// settle delivers messages until there are none left, except to and from nodes that
// are away.
func (f *friends) settle() {
	f.t.Helper()
	for count := 0; ; count++ {
		if count > 10_000 {
			f.t.Fatal("the nodes never stop sending each other messages")
		}
		if !f.deliverOne() {
			return
		}
	}
}

func (f *friends) deliverOne() bool {
	f.t.Helper()
	for _, m := range f.members {
		for i, p := range m.waiting {
			if p.from != nil && (m.away || p.from.away) {
				continue
			}
			m.waiting = append(m.waiting[:i:i], m.waiting[i+1:]...)
			switch {
			case p.from == nil:
				m.announce()
			case m.drop != nil && m.drop(p.value):
			default:
				m.hear(variant("Peers.From", peerValue(p.from.id, m.names[p.from]), p.value))
			}
			return true
		}
	}
	return false
}

// forge gives a node a message as if another had sent it.
func (f *friends) forge(from, to *friend, value core.Value) {
	f.t.Helper()
	to.hear(variant("Peers.From", peerValue(from.id, to.names[from]), value))
	f.settle()
}

// pass lets time go by, and fires the timers that come due.
func (f *friends) pass(seconds int64) {
	f.t.Helper()
	end := f.now + seconds*1000
	for {
		var next *friend
		label, at := "", end+1
		for _, m := range f.members {
			for l, when := range m.timers {
				if when < at || when == at && next == m && l < label {
					next, label, at = m, l, when
				}
			}
		}
		if next == nil {
			break
		}
		f.now = max(f.now, at)
		delete(next.timers, label)
		next.give(core.Tag(inTimer, core.Bytes(label)))
		f.settle()
	}
	f.now = end
}

// restart saves an app and loads it again, as an upgrade does.
func (m *friend) restart() {
	m.t.Helper()
	m.restore(m.save())
}

// web sends a request from a browser, and gives the status, the headers and the text
// of the answer.
func (m *friend) web(method, url, body string) (status int64, headers map[string]string, words string) {
	m.t.Helper()
	m.response = nil
	m.give(core.Tag(inWeb, core.Int(1), core.Tag(0, core.Bytes(body), core.Tag(0), core.Bytes(method), core.Bytes(url))))
	if m.response == nil {
		m.t.Fatalf("%s did not answer %s %s", m.name, method, url)
	}
	headers = map[string]string{}
	for _, h := range items(m.response.Fields[0]) {
		headers[text(fields(h)[0])] = text(fields(h)[1])
	}
	return m.response.Fields[1].(core.Number).Int.Int64(), headers, text(m.response.Fields[2])
}

package demo

import (
	"strings"
	"testing"
	"time"
)

// A message for an app that this node does not have is nothing its owner did, so it
// must not put a notice on their screen.
func TestAppThePeerLacks(t *testing.T) {
	a, b := newServer(t, "a", "--peers", "127.0.0.1:0"), newServer(t, "b", "--peers", "127.0.0.1:0")
	for _, s := range []*server{a, b} {
		s.start()
		s.do("install", s.dir, "../apps/Network.earth", "--grant", "PeerLink", "--grant", "Timers")
	}
	an, bn := a.browse("network"), b.browse("network")
	an.typ("Address others can reach this node at", a.now().Peers)
	an.click("Save")
	an.click("Make an invitation")
	code := an.View.find(func(e *element) bool { return strings.HasPrefix(e.words(), "earthling:") && e.Tag == "code" })
	bn.typ("Paste an invitation", code.words())
	bn.click("Accept")
	an.until("the peer is up to date", func() bool { return strings.Contains(an.View.words(), "up to date") })

	a.do("install", a.dir, "Guestbook.earth", "--grant", "Talk network", "--grant", "Timers", "--grant", "WebServe")
	ag := a.browse("guestbook")
	ag.typ("Say something", "Anyone there?")
	ag.click("Sign")
	bn.until("the entry arrives", func() bool { return strings.Contains(bn.View.words(), "1 received") })
	time.Sleep(100 * time.Millisecond)
	if len(bn.noticed) != 0 || strings.Contains(b.log(), "Refused") {
		t.Errorf("the notices are %q and the log is\n%s", bn.noticed, b.log())
	}
}

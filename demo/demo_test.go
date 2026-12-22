// Package demo holds the guestbook and its scripted run, which is the acceptance
// test for the whole system: 19 checks against real nodes in their own processes.
package demo

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akhilcacharya/earthling/node"
)

const banner = "Lovely weather on planet Earth"

var guestbookGrants = []string{"--grant", "Timers", "--grant", "WebServe", "--grant", "WebFetch localhost", "--grant", "Talk network"}

func numbered(word string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s %d", word, i+1)
	}
	return out
}

// tally counts how often each text appears, and checks that no id does so twice.
func tally(t *testing.T, es []entry) map[string]int {
	t.Helper()
	texts, ids := map[string]int{}, map[string]bool{}
	for _, e := range es {
		if ids[e.ID] {
			t.Errorf("the id %s is there twice", e.ID)
		}
		ids[e.ID] = true
		texts[e.Text]++
	}
	return texts
}

func once(t *testing.T, got map[string]int, want []string) {
	t.Helper()
	wrong := 0
	for _, w := range want {
		if got[w] != 1 {
			wrong++
		}
	}
	if wrong > 0 {
		t.Errorf("%d of %d entries are not there exactly once", wrong, len(want))
	}
}

func TestDemo(t *testing.T) {
	many := 10_000
	if testing.Short() {
		many = 500
	}

	// The address is part of the guestbook, so nothing else may be using it.
	stub, err := net.Listen("tcp", "127.0.0.1:9000")
	if err != nil {
		t.Fatalf("the guestbook gets its banner from port 9000: %v", err)
	}
	var said atomic.Value
	said.Store("Old news")
	web := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, said.Load()) })}
	go web.Serve(stub)
	defer web.Close()

	// Every check builds on the ones before, so stop at the first that fails.
	check := func(name string, f func(t *testing.T)) {
		t.Helper()
		start := time.Now()
		if !t.Run(name, f) {
			t.FailNow()
		}
		t.Logf("%-32s %6.2f s", name, time.Since(start).Seconds())
	}

	check("1 compile", func(t *testing.T) {
		p, err := node.BuildFile("Guestbook.earth")
		if err != nil {
			t.Fatal(err)
		}
		if p.Name != "Guestbook" {
			t.Errorf("the package is called %s", p.Name)
		}
		if p.Stamps["app"] != "app 1" {
			t.Errorf("the stamps are %q", p.Stamps)
		}
	})

	a := newServer(t, "a", "--peers", "127.0.0.1:0", "--box-cache", "1000000")
	check("2 install", func(t *testing.T) {
		a.start()
		a.do(append([]string{"install", a.dir, "Guestbook.earth"}, guestbookGrants...)...)
		a.get("/apps/guestbook")
	})
	b := a.browse("guestbook")

	check("3 banner after a minute", func(t *testing.T) {
		// It was also fetched on installing, so change what the stub says.
		said.Store(banner)
		a.advance(60)
		b.until("the banner", func() bool { return strings.Contains(b.View.words(), banner) })
	})

	check("4 entries as JSON", func(t *testing.T) {
		if es := a.entries(""); len(es) != 0 {
			t.Errorf("there are %d entries already", len(es))
		}
	})

	check("5 sign in and first view", func(t *testing.T) {
		if r, err := http.Get("http://" + a.status.Web + "/"); err != nil || r.StatusCode != 403 {
			t.Errorf("without the link the page should be refused: %v %v", r, err)
		}
		if !strings.Contains(b.View.words(), "Guestbook") {
			t.Errorf("the first view says %s", b.View.words())
		}
	})

	check("6 sign", func(t *testing.T) {
		b.typ("Your name", "Ada")
		b.typ("Say something", "Hello, Earth")
		b.click("Sign")
		es := a.entries("")
		if len(es) != 1 || es[0].Name != "Ada" || es[0].Text != "Hello, Earth" || es[0].At == 0 {
			t.Fatalf("the entries are %+v", es)
		}
		if id, err := hex.DecodeString(es[0].ID); err != nil || len(id) != 8 {
			t.Errorf("the id is %q", es[0].ID)
		}
		if !strings.Contains(b.View.words(), "Hello, Earth") {
			t.Error("the entry does not show")
		}
	})

	check("7 forbidden", func(t *testing.T) {
		b.click("Forbidden")
		const want = "Refused: guestbook has no grant to fetch from example.com."
		if len(b.noticed) != 1 || b.noticed[0] != want {
			t.Errorf("the notices are %q", b.noticed)
		}
		if !strings.Contains(a.log(), want) {
			t.Error("the refusal is not in the log")
		}
	})

	check("8 crash", func(t *testing.T) {
		b.click("Crash")
		if b.Failures != 1 {
			t.Errorf("the failure count is %d", b.Failures)
		}
		if es := a.entries(""); len(es) != 1 {
			t.Errorf("there are now %d entries", len(es))
		}
		b.typ("Say something", "Still here")
		b.click("Sign")
		if es := a.entries(""); len(es) != 2 || es[0].Text != "Still here" {
			t.Errorf("the next click gave %+v", es)
		}
	})

	check("9 spin", func(t *testing.T) {
		before := a.now().Cost
		b.click("Spin")
		// An app may use a twentieth of the budget, which is 100 million.
		if used := a.now().Cost - before; used < 5_000_000 || used > 6_000_000 || b.Failures != 2 {
			t.Errorf("it cost %d and the failure count is %d", used, b.Failures)
		}
		if err := sameAfterReplay(a.dir, a.now()); err != nil {
			t.Error(err)
		}
	})

	texts := []string{"Hello, Earth", "Still here"}
	check(fmt.Sprintf("10 sign %d entries", many), func(t *testing.T) {
		start := time.Now()
		more := numbered("Entry", many)
		if n, err := b.signAll(more); n != many || err != nil {
			t.Fatalf("only %d were signed: %v", n, err)
		}
		texts = append(texts, more...)
		s := a.now()
		t.Logf("%.0f signatures a second; %d MB at most; %d bytes of boxes cached", float64(many)/time.Since(start).Seconds(), a.memory()>>20, s.BoxCache)
		if s.BoxCache > 1_000_000 {
			t.Errorf("the box cache holds %d bytes", s.BoxCache)
		}
		if m := a.memory(); m > 256<<20 {
			t.Errorf("the node used %d MB", m>>20)
		}
	})

	check("11 kill while signing", func(t *testing.T) {
		more := numbered("Hurried", 100_000)
		cmd := a.cmd
		go func() {
			time.Sleep(700 * time.Millisecond)
			cmd.Process.Kill()
		}()
		n, err := b.signAll(more)
		if err == nil || n == 0 {
			t.Fatalf("%d were signed before the node died: %v", n, err)
		}
		cmd.Wait()
		t.Logf("%d signatures were acknowledged before the kill", n)
		texts = append(texts, more[:n]...)
	})
	a.start()
	b = a.browse("guestbook")

	// This takes about as long as all the steps so far did, so do it on a copy while
	// the next checks go on.
	replayed := make(chan error, 1)
	go func(copy string, live *node.Status) { replayed <- sameAfterReplay(copy, live) }(a.copy(), a.now())

	check("13 upgrade", func(t *testing.T) {
		// However many entries there are, the budget need not be raised for this.
		a.do("upgrade", a.dir, "guestbook", "v2/Guestbook.earth")
		// But this page has every entry on it.
		a.do("set-budget", a.dir, "4000000000")
		es := a.entries("/all")
		once(t, tally(t, es), texts)
		for _, e := range es {
			if e.Pinned == nil || *e.Pinned {
				t.Fatalf("an entry has pinned %v", e.Pinned)
			}
		}
		// The kill may have caught some that were saved but not yet acknowledged.
		if extra := len(es) - len(texts); extra < 0 || extra > 60 {
			t.Errorf("there are %d entries, and %d were acknowledged", len(es), len(texts))
		}
		if n := a.now().BoxCache; n > 1_000_000 {
			t.Errorf("the box cache holds %d bytes", n)
		}
	})

	count := len(a.entries("/all"))
	check("14 refuse a bad upgrade", func(t *testing.T) {
		out, err := command("upgrade", a.dir, "guestbook", "v3/Guestbook.earth")
		if err == nil || !strings.Contains(out, "cannot read the saved data") {
			t.Errorf("the upgrade gave %v: %s", err, out)
		}
		if n := len(a.entries("/all")); n != count {
			t.Errorf("there are now %d entries, not %d", n, count)
		}
	})

	check("15 replace the kernel", func(t *testing.T) {
		out, err := command("replace-kernel", a.dir)
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if n := len(a.entries("/all")); n != count {
			t.Errorf("there are now %d entries, not %d", n, count)
		}
		if out, err := command("replace-kernel", a.dir, "Guestbook.earth"); err == nil {
			t.Errorf("an app was taken for a kernel: %s", out)
		}
	})

	network := []string{"../apps/Network.earth", "--grant", "PeerLink", "--grant", "Timers", "--grant", "Talk guestbook"}
	a.do(append([]string{"install", a.dir}, network...)...)
	other := newServer(t, "b", "--peers", "127.0.0.1:0")
	other.start()
	early := other.connect()
	other.do(append([]string{"install", other.dir, "Guestbook.earth"}, guestbookGrants...)...)
	early.until("news of the app", func() bool { return slices.Contains(early.apps, "guestbook") })
	other.do(append([]string{"install", other.dir}, network...)...)

	an, bn := a.browse("network"), other.browse("network")
	check("16 invite a peer", func(t *testing.T) {
		an.typ("Address others can reach this node at", a.status.Peers)
		an.click("Make an invitation")
		invitation := an.View.find(func(e *element) bool { return e.Tag == "code" }).words()
		bn.typ("Paste an invitation", invitation)
		bn.click("Accept")
		for _, x := range []*browser{an, bn} {
			x.until("the peer", func() bool { return strings.Contains(x.View.words(), "up to date") })
		}
		name := func(x *browser) string {
			return x.View.find(func(e *element) bool { return e.Tag == "strong" }).words()
		}
		if !strings.Contains(bn.View.words(), name(an)+"up to date") || !strings.Contains(an.View.words(), name(bn)+"up to date") {
			t.Errorf("the screens say\n%s\n%s", an.View.words(), bn.View.words())
		}
	})

	b = a.browse("guestbook")
	check("17 an entry reaches the peer", func(t *testing.T) {
		b.typ("Your name", "Ada")
		b.typ("Say something", "Hello from A")
		b.click("Sign")
		wait(t, 10*time.Second, "the entry on B", func() bool { return len(other.entries("")) > 0 })
		if es := other.entries(""); len(es) != 1 || es[0].Text != "Hello from A" {
			t.Errorf("B has %+v", es)
		}
	})

	hundred := numbered("Parcel", 100)
	check("18 kill the peer mid-send", func(t *testing.T) {
		if n, err := b.signAll(hundred[:40]); n != 40 {
			t.Fatal(err)
		}
		other.kill()
		if n, err := b.signAll(hundred[40:]); n != 60 {
			t.Fatal(err)
		}
		// Its peers address was chosen by the system, so ask for the same one again.
		other.args = []string{"--peers", other.status.Peers}
		other.start()
		x := other.browse("guestbook")
		wait(t, 60*time.Second, "all 101 entries on B", func() bool {
			a.advance(2) // so that A tries again
			x.write(map[string]any{"open": "guestbook"})
			x.read()
			return strings.Contains(x.View.words(), "101 signed")
		})
		other.do("set-budget", other.dir, "1000000000")
		other.do("upgrade", other.dir, "guestbook", "v2/Guestbook.earth")
		es := other.entries("/all")
		if len(es) != 101 {
			t.Errorf("B has %d entries", len(es))
		}
		once(t, tally(t, es), append(hundred, "Hello from A"))
	})

	check("19 replay both", func(t *testing.T) {
		done := make(chan error, 2)
		for _, s := range []*server{a, other} {
			live := s.settled()
			s.stop()
			go func() { done <- sameAfterReplay(s.dir, live) }()
		}
		if err := errors.Join(<-done, <-done); err != nil {
			t.Error(err)
		}
	})
	check("12 replay after the kill", func(t *testing.T) {
		if err := <-replayed; err != nil {
			t.Error(err)
		}
	})
}

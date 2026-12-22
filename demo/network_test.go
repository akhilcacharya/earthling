//go:build linux

package demo

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// host is a machine of its own as far as the network can tell: a Linux network
// namespace, with real interfaces, routes and address translation.
type host struct {
	t    *testing.T
	name string
}

func (h *host) command(name string, args ...string) *exec.Cmd {
	return exec.Command("ip", append([]string{"netns", "exec", h.name, name}, args...)...)
}

func (h *host) sh(script string) {
	h.t.Helper()
	if out, err := h.command("sh", "-ec", script).CombinedOutput(); err != nil {
		h.t.Fatalf("%s: %v\n%s\n%s", h.name, err, script, out)
	}
}

func newHost(t *testing.T, name string) *host {
	t.Helper()
	if out, err := exec.Command("ip", "netns", "add", name).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	h := &host{t, name}
	h.sh("ip link set lo up")
	return h
}

// wire joins two hosts, each side with the name given.
func wire(a *host, aName string, b *host, bName string) {
	a.t.Helper()
	a.sh(fmt.Sprintf("ip link add %s type veth peer name %s netns %s; ip link set %s up", aName, bName, b.name, aName))
	b.sh("ip link set " + bName + " up")
}

// dial opens a connection inside the host.
func (h *host) dial(_ context.Context, _, address string) (net.Conn, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	here, err := os.Open("/proc/thread-self/ns/net")
	if err != nil {
		return nil, err
	}
	defer here.Close()
	there, err := os.Open("/run/netns/" + h.name)
	if err != nil {
		return nil, err
	}
	defer there.Close()
	at, err := net.ResolveTCPAddr("tcp", address)
	if err != nil {
		return nil, err
	}
	if err := unix.Setns(int(there.Fd()), unix.CLONE_NEWNET); err != nil {
		return nil, err
	}
	defer func() {
		if err := unix.Setns(int(here.Fd()), unix.CLONE_NEWNET); err != nil {
			panic(err) // this thread must not serve anyone else
		}
	}()
	return net.DialTCP("tcp", nil, at)
}

// bad makes an interface lose, delay and reorder what it sends.
const bad = "tc qdisc replace dev %s root netem delay 40ms 15ms loss 5%% duplicate 1%%; "

// home is a router with one machine behind it. A strict router uses another port
// for each address.
func home(internet *host, n int, strict bool) (router, machine *host) {
	t := internet.t
	router, machine = newHost(t, fmt.Sprint("router", n)), newHost(t, fmt.Sprint("home", n))
	wire(internet, fmt.Sprint("port", n), router, "wan")
	wire(router, "lan", machine, "eth0")
	internet.sh(fmt.Sprintf("ip link set port%d master br0; "+bad, n, fmt.Sprint("port", n)))
	masquerade := "masquerade"
	if strict {
		masquerade = "masquerade fully-random"
	}
	router.sh(fmt.Sprintf(`echo 1 > /proc/sys/net/ipv4/ip_forward
		ip addr add 198.51.100.%d/24 dev wan; ip addr add 192.168.1.1/24 dev lan
		nft 'table ip nat { chain leaving { type nat hook postrouting priority 100; oifname wan %s; }; }
		table ip filter { chain arriving { type filter hook input priority 0; iifname wan ct state new drop; }
			chain pass { type filter hook forward priority 0; policy drop; iifname lan accept; ct state established accept; }; }'
		`+bad, 10+n, masquerade, "wan"))
	machine.sh("ip addr add 192.168.1.2/24 dev eth0; ip route add default via 192.168.1.1")
	return router, machine
}

func serverOn(h *host, name string) *server {
	h.t.Helper()
	s := newServer(h.t, name, "--peers", ":7000")
	s.host = h
	s.local = &http.Client{Transport: &http.Transport{DialContext: h.dial}, Timeout: 20 * time.Second}
	s.start()
	s.do("install", s.dir, "../apps/Network.earth", "--grant", "PeerLink", "--grant", "Timers")
	s.do(append([]string{"install", s.dir, "v3/Guestbook.earth"}, guestbookGrants...)...)
	return s
}

// TestRealNetwork runs nodes on a small internet inside the kernel: a public host
// and three homes behind routers, on lines that lose and reorder packets. It needs
// Linux with user namespaces, and touches nothing outside its own.
func TestRealNetwork(t *testing.T) {
	if testing.Short() {
		t.Skip("takes a minute")
	}
	if os.Getenv("EARTHLING_BINARY") == "" {
		os.Setenv("PATH", os.Getenv("PATH")+":/usr/sbin:/sbin")
		if out, err := exec.Command("unshare", "-Urnm", "sh", "-c", "mount -t tmpfs none /run && ip link add probe type veth && tc qdisc add dev probe root netem loss 1% && nft list ruleset").CombinedOutput(); err != nil {
			t.Skipf("this machine cannot make networks for tests: %v: %s", err, out)
		}
		t.Parallel()
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("unshare", "-Urnm", "--kill-child", "sh", "-c", `mount -t tmpfs none /run && mkdir /run/netns && exec "$0" -test.run '^TestRealNetwork$' -test.v`, self)
		cmd.Env = append(os.Environ(), "EARTHLING_BINARY="+binary)
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}

	internet, public := newHost(t, "internet"), newHost(t, "public")
	internet.sh("ip link add br0 type bridge; ip link set br0 up")
	wire(internet, "port0", public, "eth0")
	internet.sh(fmt.Sprintf("ip link set port0 master br0; "+bad, "port0"))
	public.sh(fmt.Sprintf("ip addr add 198.51.100.1/24 dev eth0; "+bad, "eth0"))
	_, home1 := home(internet, 1, false)
	router2, home2 := home(internet, 2, false)
	_, home3 := home(internet, 3, true)
	// The second line only takes small packets, as many tunnels do.
	router2.sh("ip link set wan mtu 1280")

	started := time.Now()
	step := func(format string, args ...any) {
		t.Logf("%5.1fs  %s", time.Since(started).Seconds(), fmt.Sprintf(format, args...))
	}
	pub, one, two, three := serverOn(public, "pub"), serverOn(home1, "one"), serverOn(home2, "two"), serverOn(home3, "three")
	views := map[*server]*browser{}
	for _, s := range []*server{pub, one, two, three} {
		b := s.browse("network")
		b.typ("Your name", map[*server]string{pub: "Public", one: "One", two: "Two", three: "Three"}[s])
		if s == pub {
			b.typ("Address others can reach this node at", "198.51.100.1:7000")
		}
		b.click("Save")
		views[s] = b
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for s, b := range views {
			if s.now(); b != nil {
				b.settle(-1)
				t.Logf("%s: %s\n%.2000s", s.dir, b.View.words(), s.log())
			}
		}
	})
	row := func(s *server, peer string) *element {
		b := views[s]
		b.settle(-1)
		return b.View.find(func(e *element) bool {
			return e.Tag == "li" && len(e.Children) > 0 && e.Children[0].words() == peer
		})
	}
	shows := func(s *server, peer, words string, seconds int) {
		t.Helper()
		wait(t, time.Duration(seconds)*time.Second, fmt.Sprintf("%s: %s", peer, words), func() bool {
			return strings.Contains(row(s, peer).words(), words)
		})
	}
	invite := func(from, to *server, fromName, toName string) {
		t.Helper()
		a, b := views[from], views[to]
		a.click("Make an invitation")
		b.typ("Paste an invitation", a.View.find(func(e *element) bool { return e.Tag == "code" }).words())
		b.click("Accept")
		shows(from, toName, "up to date", 60)
		shows(to, fromName, "up to date", 60)
	}
	press := func(s *server, peer, label string) {
		t.Helper()
		for b := views[s]; ; {
			version, handler := b.Version, int64(-1)
			if e := row(s, peer).find(func(e *element) bool { _, ok := e.On["click"]; return ok && e.words() == label }); e != nil {
				handler, version = e.On["click"], b.Version
			} else {
				t.Fatalf("no %q beside %s", label, peer)
			}
			b.write(map[string]any{"app": "network", "version": version, "handler": handler, "value": ""})
			if !b.settle(version) {
				return
			}
		}
	}
	signs := func(s *server, texts ...string) {
		t.Helper()
		b := s.browse("guestbook")
		defer b.conn.CloseNow()
		if n, err := b.signAll(texts); n != len(texts) {
			t.Fatal(err)
		}
	}
	has := func(s *server, texts []string, seconds int) {
		t.Helper()
		var got map[string]int
		wait(t, time.Duration(seconds)*time.Second, fmt.Sprintf("%d entries", len(texts)), func() bool {
			got = tally(t, s.entries("/all"))
			return !slices.ContainsFunc(texts, func(text string) bool { return got[text] == 0 })
		})
		once(t, got, texts)
	}

	invite(pub, one, "Public", "One")
	invite(pub, two, "Public", "Two")
	invite(pub, three, "Public", "Three")
	step("three hidden nodes know the public one")

	views[pub].click("Pass packets on between my peers")
	for _, s := range []*server{one, two, three} {
		press(s, "Public", "Use as my relay")
		shows(s, "Public", "up to date", 30)
	}
	invite(one, two, "One", "Two")
	step("two hidden nodes met through the relay")
	shows(one, "Two", "directly", 60)
	shows(two, "One", "directly", 60)
	step("and now talk directly, through both routers")
	invite(one, three, "One", "Three")
	step("a third met them from behind a strict router: %s", row(one, "Three").words())

	first := numbered("From one", 40)
	signs(one, first...)
	signs(two, "From two")
	has(two, first, 60)
	has(three, first, 60)
	has(one, []string{"From two"}, 60)
	step("40 entries crossed lines that lose 1 packet in 10")

	pub.kill()
	signs(one, "Without the relay")
	has(two, []string{"Without the relay"}, 60)
	step("the relay is gone and two hidden nodes still talk")

	pub.start()
	views[pub] = pub.browse("network")
	has(pub, []string{"Without the relay"}, 90)
	step("the public node is back and has caught up")

	// Two hidden nodes can only find each other again through the relay.
	// The second home gets another address from its provider, and later the line is cut.
	router2.sh("ip addr add 198.51.100.99/24 dev wan; ip addr del 198.51.100.12/24 dev wan; ip addr add 198.51.100.99/24 dev wan 2>/dev/null || true")
	signs(two, "From a new address")
	has(one, []string{"From a new address"}, 60)
	signs(one, "To a new address")
	has(two, []string{"To a new address"}, 60)
	step("one home changed its address")

	router2.sh("ip link set wan down")
	cut := numbered("While cut off", 20)
	signs(one, cut...)
	two.kill()
	two.start()
	views[two] = two.browse("network")
	router2.sh("ip link set wan up")
	has(two, cut, 90)
	step("a cut line and a crash lost nothing")

	for _, s := range []*server{one, two, three, pub} {
		live := s.settled()
		s.stop()
		if err := sameAfterReplay(s.dir, live); err != nil {
			t.Error(err)
		}
	}
	step("all four replay to the same state")
}

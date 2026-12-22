package node

import (
	"bytes"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/akhilcacharya/earthling/core"
)

func TestPeerPackets(t *testing.T) {
	t.Parallel()
	n := &Node{inputs: make(chan input, 100)}
	p, err := newPeers(n, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer p.stop()
	other, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	port := other.LocalAddr().(*net.UDPAddr).Port
	// By number or by name, packets keep their order, also while a name is looked up.
	for _, host := range []string{"127.0.0.1", "localhost"} {
		to := fmt.Sprintf("%s:%d", host, port)
		for i := range 20 {
			p.send(to, []byte{byte(i)})
		}
		p.send(to, make([]byte, maxPacket+1))
		b := make([]byte, 100)
		other.SetReadDeadline(time.Now().Add(10 * time.Second))
		for i := range 20 {
			size, _, err := other.ReadFromUDP(b)
			if err != nil || !bytes.Equal(b[:size], []byte{byte(i)}) {
				t.Fatalf("%s: packet %d was %x, %v", host, i, b[:size], err)
			}
		}
	}
	p.send("nowhere", []byte("x"))
	p.send("", []byte("x"))

	other.WriteToUDPAddrPort([]byte("hello"), p.conn.LocalAddr().(*net.UDPAddr).AddrPort())
	select {
	case in := <-n.inputs:
		want := body(bodyPeerBytes, core.Bytes(fmt.Sprintf("127.0.0.1:%d", port)), core.Bytes("hello"))
		if core.Show(in.body) != core.Show(want) {
			t.Errorf("got %s", core.Show(in.body))
		}
	case <-time.After(10 * time.Second):
		t.Error("nothing came")
	}
}

func TestPacketLimits(t *testing.T) {
	t.Parallel()
	l := limiter{perSource: packetsPerSource, inAll: packetsInAll}
	now := time.Unix(1000, 0)
	count := func(addr func(i int) string, tries int) (n int) {
		for i := range tries {
			if l.allow(netip.MustParseAddr(addr(i)), now, 0) {
				n++
			}
		}
		return n
	}
	if n := count(func(int) string { return "192.0.2.1" }, 1000); n != packetsPerSource {
		t.Errorf("%d from one address", n)
	}
	if n := count(func(i int) string { return fmt.Sprintf("2001:db8::%x", i) }, 1000); n != packetsPerSource {
		t.Errorf("%d from one IPv6 network", n)
	}
	if n := count(func(i int) string { return fmt.Sprintf("198.51.%d.%d", i/250, i%250) }, 5000); n != packetsInAll-2*packetsPerSource {
		t.Errorf("%d from everywhere", n)
	}
	now = now.Add(time.Second)
	if n := count(func(int) string { return "192.0.2.1" }, 1); n != 1 {
		t.Error("the next second starts full")
	}
}

package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akhilcacharya/earthling/core"
)

// fresh makes and starts a node with nothing on it.
func fresh(t *testing.T) (*Node, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "n")
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, kernel); err != nil {
		t.Fatal(err)
	}
	return start(t, dir), dir
}

func install(t *testing.T, dir, name, src string, grants ...string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "A.earth")
	if err := os.WriteFile(file, []byte("module A exposing (app)\n\n"+src), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := BuildFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Send(dir, Command{Do: "install", Name: name, Grants: grants, Package: p.Encode()}); err != nil {
		t.Fatal(err)
	}
}

// keeper keeps all that is sent to it, in one piece.
const keeper = `
type Msg = Got Id Bytes

app : App (List Bytes) Msg
app =
    { init = []
    , incoming = \event ->
        case event of
            Web id request -> Just (Got id request.body)
            _ -> Nothing
    , update = \_ (Got id body) model -> ( body :: model, [ Respond id (Http.text 201 "kept") ] )
    , view = \model -> Html.text (String.fromInt (List.length model))
    , codec = Codec.list Codec.bytes
    }
`

// An event that names a box nobody has would stop the node, now and at every start.
func TestCommandsNeedAPackage(t *testing.T) {
	t.Parallel()
	n, dir := fresh(t)
	for _, do := range []string{"install", "upgrade", "replace-kernel"} {
		for _, data := range [][]byte{nil, {}} {
			if _, err := Send(dir, Command{Do: do, Name: "x", Package: data}); err == nil || !strings.Contains(err.Error(), "needs a package") {
				t.Errorf("%s: %v", do, err)
			}
		}
	}
	stop(t, n)
	stop(t, start(t, dir))
}

// Whoever sent something must not be told that all is well when the node stops first.
func TestNoAnswerWhenStopping(t *testing.T) {
	t.Parallel()
	n, _ := fresh(t)
	free := make(chan struct{})
	go n.ask(func() { <-free }) // it does nothing else meanwhile
	time.Sleep(50 * time.Millisecond)
	status := make(chan int)
	for range 10 {
		go func() {
			resp, err := http.Post("http://"+n.web.listener.Addr().String()+"/apps/x", "text/plain", strings.NewReader("hello"))
			if err != nil {
				t.Error(err)
				status <- 0
				return
			}
			resp.Body.Close()
			status <- resp.StatusCode
		}()
	}
	time.Sleep(200 * time.Millisecond)
	stopping := make(chan struct{})
	go func() { n.Stop(); close(stopping) }()
	for range 10 {
		if got := <-status; got != http.StatusServiceUnavailable {
			t.Errorf("status %d", got)
		}
	}
	close(free)
	<-stopping
	n.Close()
}

func TestHugeScreen(t *testing.T) {
	t.Parallel()
	text := func(s string) core.Value { return core.Tag(2, core.Bytes(s)) }
	record := func(view core.Value) core.Value {
		pair := func(name string, v core.Value) core.Value { return core.Tag(0, core.Bytes(name), v) }
		return core.Tag(4, listValue(pair("app", text("big")), pair("version", core.Tag(0, core.Int(7))), pair("view", view)))
	}
	leaf := map[string]core.Value{
		"text":   text(strings.Repeat("x", 1000)),
		"empty":  core.Tag(3, listValue()),
		"bytes":  core.Tag(1, core.Bytes(strings.Repeat("x", 1000))),
		"number": core.Tag(0, core.Number{Int: new(big.Int).Lsh(big.NewInt(1), 5000)}),
		"name":   core.Tag(5, core.Bytes(strings.Repeat("x", 1000)), listValue()),
	}
	for name, v := range leaf {
		for range 60 {
			v = core.Tag(3, listValue(v, v))
		}
		var r reader
		out, err := json.Marshal(r.message(record(v)))
		if want := `{"app":"big","version":7,"view":"This screen is too large to show."}`; err != nil || r.err != nil || string(out) != want {
			t.Errorf("%s: %.200s, %v, %v", name, out, err, r.err)
		}
	}
	var r reader
	if out, _ := json.Marshal(r.message(record(text(strings.Repeat("x", 1<<20))))); r.err != nil || len(out) < 1<<20 {
		t.Errorf("a megabyte came out as %d bytes, %v", len(out), r.err)
	}
}

func TestOnlySoManyConnections(t *testing.T) {
	t.Parallel()
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	l := &limitedListener{inner, make(chan struct{}, 2)}
	accepted := make(chan net.Conn, 10)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		return conn
	}
	defer dial().Close()
	defer dial().Close()
	one, two := <-accepted, <-accepted
	third := dial()
	if _, err := third.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a third connection was not closed: %v", err)
	}
	one.Close()
	one.Close() // counts once
	defer dial().Close()
	<-accepted
	if len(l.open) != 2 {
		t.Errorf("%d are open", len(l.open))
	}
	two.Close()
}

// An app that keeps one large value makes a copy of all of it with every event.
func TestDeadBoxesAreForgotten(t *testing.T) {
	t.Parallel()
	n, dir := fresh(t)
	install(t, dir, "a", keeper, "WebServe")
	n.web.mu.Lock()
	n.web.limit = limiter{perSource: 1 << 30, inAll: 1 << 30}
	n.web.mu.Unlock()
	n.ask(func() { n.m.most, n.m.least = 1<<20, 1<<20; n.savedAt = time.Now().Add(time.Hour) })
	most := 0
	for i := range 40 {
		resp, err := http.Post("http://"+n.web.listener.Addr().String()+"/apps/a", "", bytes.NewReader(append([]byte{byte(i)}, make([]byte, 30_000)...)))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Body.Close(); resp.StatusCode != 201 {
			t.Fatal(resp.Status)
		}
		n.ask(func() {
			sum := 0
			for _, data := range n.m.pending {
				sum += len(data)
			}
			most = max(most, sum)
		})
	}
	// It holds 1.2 MB in the end. All copies together would be 25 MB.
	if most > 5<<20 {
		t.Errorf("%d bytes were held at once", most)
	}
	stop(t, n)
	if r, err := Replay(dir, false); err != nil || !r.SnapshotMatch {
		t.Errorf("replay gave %+v, %v", r, err)
	}
	n = start(t, dir)
	if resp, err := http.Post("http://"+n.web.listener.Addr().String()+"/apps/a", "", nil); err != nil || resp.StatusCode != 201 {
		t.Errorf("after a restart: %v %v", resp, err)
	}
	stop(t, n)
}

func TestFetchKeepsOutOfTheHome(t *testing.T) {
	t.Parallel()
	inside, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inside.Close()
	go http.Serve(inside, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "private") }))
	// As when a stranger's name leads here.
	if conn, err := dialerFor("pictures.example").Dial("tcp", inside.Addr().String()); err == nil {
		conn.Close()
		t.Error("a public name reached this computer")
	} else if !strings.Contains(err.Error(), "pictures.example leads to a private address") {
		t.Error(err)
	}
	if conn, err := dialOut(context.Background(), "tcp", inside.Addr().String()); err != nil {
		t.Errorf("by number: %v", err)
	} else {
		conn.Close()
	}
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST.": true, "printer": true, "nas.local": true, "box.home.arpa": true, "10.0.0.1": true, "::1": true,
		"example.com": false, "example.com.": false, "local.example.com": false, "nas.local.example": false, "127.0.0.1.example": false,
	} {
		if isHomeName(host) != want {
			t.Errorf("isHomeName(%q) is %v", host, !want)
		}
	}
	for address, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "::ffff:127.0.0.1": true, "10.1.2.3": true, "172.16.0.1": true, "192.168.1.1": true, "169.254.169.254": true,
		"100.64.0.1": true, "0.0.0.0": true, "0.1.2.3": true, "::": true, "fe80::1": true, "fd00::1": true, "224.0.0.1": true, "255.255.255.255": true,
		"93.184.216.34": false, "100.128.0.1": false, "2606:2800:220:1::1": false,
	} {
		if isPrivate(netip.MustParseAddr(address)) != want {
			t.Errorf("isPrivate(%s) is %v", address, !want)
		}
	}
}

// Packets from addresses that we never sent to must not keep out those of friends.
func TestStrangePackets(t *testing.T) {
	t.Parallel()
	n := &Node{inputs: make(chan input, 1000)}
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
	to := p.conn.LocalAddr().(*net.UDPAddr).AddrPort()
	send := func() int {
		time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second + 10*time.Millisecond))) // a new second
		before := len(n.inputs)
		for range 100 {
			other.WriteToUDPAddrPort([]byte("hello"), to)
		}
		time.Sleep(200 * time.Millisecond)
		return len(n.inputs) - before
	}
	if got := send(); got != strangePerSource {
		t.Errorf("%d packets of a stranger came through", got)
	}
	p.send(other.LocalAddr().String(), []byte("hi"))
	other.Read(make([]byte, 10))
	if got := send(); got != 100 {
		t.Errorf("only %d packets of a friend came through", got)
	}

	l := limiter{perSource: strangePerSource, inAll: strangeInAll, bytes: strangeBytes}
	size, now := 0, time.Unix(1000, 0)
	for i := range 200 {
		if l.allow(netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}), now, 4096) {
			size += 4096
		}
	}
	if size != strangeBytes {
		t.Errorf("%d bytes from strangers in a second", size)
	}
}

// After the computer's clock was ahead for a while, timers must still go off, and time
// must not go back, also not after a restart.
func TestClockThatWasAhead(t *testing.T) {
	t.Parallel()
	ahead := time.Now().Add(24 * time.Hour).UnixMilli()
	n := &Node{inputs: make(chan input, 10), quit: make(chan struct{})}
	c := newClock(n, false, ahead)
	defer c.stop()
	if now := c.now(); now < ahead || now > ahead+5000 {
		t.Errorf("the time is %d after %d", now, ahead)
	}
	c.set(1, c.now()+100)
	c.set(2, -1<<63)
	for range 2 {
		select {
		case <-n.inputs:
		case <-time.After(10 * time.Second):
			t.Fatal("a timer did not go off")
		}
	}
	if now := c.now(); now < ahead+100 {
		t.Errorf("a timer went off %d ms early", ahead+100-now)
	}
	if real := newClock(n, false, 5); real.now() < time.Now().Add(-time.Minute).UnixMilli() {
		t.Error("the clock did not catch up with the computer's")
	}

	node, dir := fresh(t)
	if _, err := Send(dir, Command{Do: "advance", Number: 5_000_000}); err != nil {
		t.Fatal(err)
	}
	Send(dir, Command{Do: "remove", Name: "nothing"})
	before := node.clock.now()
	stop(t, node)
	node = start(t, dir)
	if now := node.clock.now(); now < before {
		t.Errorf("time went back by %d ms", before-now)
	}
	stop(t, node)
}

func TestOldSnapshotFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "snapshot"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hash := strings.Repeat("ab", 32)
	write(hash + " 12 345\n")
	if s, err := readSnapshot(dir); err != nil || s.Number != 12 || s.Cost != 345 || s.Time != 0 {
		t.Errorf("%+v, %v", s, err)
	}
	write(hash + " 12 345 6789\n")
	if s, err := readSnapshot(dir); err != nil || s.Time != 6789 {
		t.Errorf("%+v, %v", s, err)
	}
	for _, bad := range []string{"", "ab 1 2", hash + " 1", hash + " 1 x", hash + " 1 2 3 4", hash + "ab 1 2"} {
		write(bad)
		if _, err := readSnapshot(dir); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// What is cut from the end of a log stays beside it, as it may be more than a crash left.
func TestCutLogIsKept(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	if err := os.Remove(filepath.Join(dir, "snapshot")); err != nil {
		t.Fatal(err)
	}
	path := lastSegmentOf(t, filepath.Join(dir, "log"))
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	size := len(whole) // of the last event
	readLog(filepath.Join(dir, "log"), 1, func(_ int64, data []byte) error { size = len(data) + 8; return nil })
	at := len(whole) - size
	damaged := bytes.Clone(whole)
	damaged[at+2] ^= 1 << 5 // its length is now 2 MB more
	if err := os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	n.Close()
	kept, err := filepath.Glob(filepath.Join(dir, "log", "*.cut"))
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept %v, %v", kept, err)
	}
	if data, err := os.ReadFile(kept[0]); err != nil || !bytes.Equal(data, damaged[at:]) {
		t.Errorf("%d bytes were kept of %d, %v", len(data), size, err)
	}
	if n, err = Open(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	n.Close()
	if again, _ := filepath.Glob(filepath.Join(dir, "log", "*.cut")); len(again) != 1 {
		t.Errorf("a whole log was cut: %v", again)
	}
}

func TestRepair(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	logDir := filepath.Join(dir, "log")
	path := lastSegmentOf(t, logDir)
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ends []int
	readLog(logDir, 1, func(_ int64, data []byte) error {
		last := 0
		if len(ends) > 0 {
			last = ends[len(ends)-1]
		}
		ends = append(ends, last+len(data)+8)
		return nil
	})
	if last, cut, err := Repair(dir); err != nil || cut != 0 || last != int64(len(ends)) {
		t.Errorf("a whole log: %d, %d, %v", last, cut, err)
	}
	// Part of the write before the last never reached the disk, and more came after it.
	keep := len(ends) - 3
	holed := bytes.Clone(whole)
	clear(holed[ends[keep-1] : ends[keep-1]+20])
	os.WriteFile(path, holed, 0o600)
	if _, _, err := Repair(dir); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("with a newer snapshot: %v", err)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, holed) {
		t.Error("that changed the log")
	}
	os.Remove(filepath.Join(dir, "snapshot"))
	if _, err := Open(dir, Options{}); err == nil || !strings.Contains(err.Error(), "earthling repair") {
		t.Errorf("a damaged log: %v", err)
	}
	last, cut, err := Repair(dir)
	if err != nil || last != int64(keep) || cut != len(whole)-ends[keep-1] {
		t.Fatalf("event %d, %d bytes, %v", last, cut, err)
	}
	n, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if n.m.number != int64(keep) {
		t.Errorf("it went on from event %d, not %d", n.m.number, keep)
	}
	n.Close()
}

func TestReplayOfAShortLog(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	path := lastSegmentOf(t, filepath.Join(dir, "log"))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, info.Size()-10); err != nil {
		t.Fatal(err)
	}
	if r, err := Replay(dir, false); err == nil || !strings.Contains(err.Error(), "before the snapshot") {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestInitThatFails(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "n")
	notes, err := BuildFile("../demo/Notes.earth")
	if err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, notes); err == nil {
		t.Fatal("notes is not a kernel")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("it left a folder behind")
	}
	if _, err := Open(dir, Options{}); err == nil || !strings.Contains(err.Error(), "does not hold a node") {
		t.Errorf("opening nothing: %v", err)
	}
	// As when the disk was full, or it was stopped before it wrote anything.
	os.MkdirAll(filepath.Join(dir, "log"), 0o700)
	os.WriteFile(segmentPath(filepath.Join(dir, "log"), 1), nil, 0o600)
	if _, err := Open(dir, Options{}); err == nil || !strings.Contains(err.Error(), "does not hold a node") {
		t.Errorf("opening an empty log: %v", err)
	}
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, kernel); err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, kernel); err == nil || !strings.Contains(err.Error(), "already holds a node") {
		t.Errorf("a second time: %v", err)
	}
	stop(t, start(t, dir))
}

func TestPrintable(t *testing.T) {
	t.Parallel()
	if got := printable("a\x1b[2J\x1b]0;x\x07\u009b1m\r\n\tüb 🌍"); got != "a[2J]0;x1m\n\tüb 🌍" {
		t.Error(fmt.Sprintf("%q", got))
	}
}

// The network app gives up old sessions when it hears of a new start. A packet that came
// before that would be answered with numbers that were used already.
func TestBootedComesFirst(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	before, err := readSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	free, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	at := free.LocalAddr().(*net.UDPAddr)
	free.Close()
	out, err := net.DialUDP("udp", nil, at)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			default:
				out.Write([]byte("x"))
				time.Sleep(100 * time.Microsecond)
			}
		}
	}()
	n, err := Open(dir, Options{Web: "127.0.0.1:0", Peers: at.String(), TestClock: true})
	if err != nil {
		t.Fatal(err)
	}
	go n.Run()
	time.Sleep(300 * time.Millisecond)
	stop(t, n)
	var tags []uint32
	readLog(filepath.Join(dir, "log"), before.Number+1, func(_ int64, data []byte) error {
		v, _ := core.Decode(data)
		tags = append(tags, v.(*core.Tagged).Fields[0].(*core.Tagged).Fields[0].(*core.Tagged).Tag)
		return nil
	})
	if len(tags) < 2 || tags[0] != bodyBooted {
		t.Errorf("events %v", tags)
	}
}

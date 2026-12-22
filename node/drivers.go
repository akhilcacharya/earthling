package node

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/akhilcacharya/earthling/core"
)

func (n *Node) startDrivers() error {
	n.clock = newClock(n, n.opt.TestClock, n.last)
	var err error
	if n.opt.Peers != "" {
		if n.peers, err = newPeers(n, n.opt.Peers); err != nil {
			return err
		}
	}
	if n.web, err = newWeb(n, n.opt.Web); err != nil {
		return err
	}
	if n.commands, err = newControl(n); err != nil {
		return err
	}
	if n.opt.Console != nil {
		go func() {
			lines := bufio.NewScanner(n.opt.Console)
			for lines.Scan() {
				n.submit(body(bodyConsoleLine, core.Bytes(clean(lines.Text()))))
			}
		}()
	}
	return nil
}

func (n *Node) stopDrivers() {
	n.clock.stop()
	if n.web != nil {
		n.web.stop()
	}
	if n.peers != nil {
		n.peers.stop()
	}
	if n.commands != nil {
		n.commands.stop()
	}
}

// clock tells the node's time and fires timers. That time never goes back, not even if
// the computer's clock was ahead for a while. It then runs on from there, at the usual
// speed, until the computer's clock has caught up. A test clock stands still until it
// is told to advance.
type clock struct {
	n      *Node
	test   bool
	mu     sync.Mutex
	time   int64     // the latest time told
	told   time.Time // when that was
	timers map[int64]*timer
}

type timer struct {
	at   int64
	real *time.Timer // nil if it waits for a test clock to advance
}

func newClock(n *Node, test bool, last int64) *clock {
	if test {
		last = max(last, 1_798_000_000_000)
	}
	return &clock{n: n, test: test, time: last, told: time.Now(), timers: map[int64]*timer{}}
}

func (c *clock) now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.read()
}

func (c *clock) read() int64 {
	if !c.test {
		now := time.Now()
		// Less than a millisecond is not lost, as told only moves with time.
		if passed := now.Sub(c.told).Milliseconds(); passed > 0 {
			c.time, c.told = c.time+passed, c.told.Add(time.Duration(passed)*time.Millisecond)
		}
		c.time = max(c.time, now.UnixMilli())
	}
	return c.time
}

func (c *clock) set(id, at int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &timer{at: at}
	now := c.read()
	// One that is due already goes off by itself on a test clock too.
	if !c.test || at <= now {
		wait := min(max(at, now)-now, int64(24*time.Hour/time.Millisecond)*365)
		t.real = time.AfterFunc(time.Duration(wait)*time.Millisecond, func() {
			c.mu.Lock()
			current := c.timers[id] == t
			if current {
				delete(c.timers, id)
			}
			c.mu.Unlock()
			if current {
				c.n.submit(body(bodyTimerFired, core.Int(id)))
			}
		})
	}
	c.timers[id] = t
}

func (c *clock) cancel(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t := c.timers[id]; t != nil {
		if t.real != nil {
			t.real.Stop()
		}
		delete(c.timers, id)
	}
}

// advance moves a test clock on, firing each timer it passes in order. Each is
// handled before the clock moves again, so timers can set timers.
func (c *clock) advance(ms int64) {
	c.mu.Lock()
	end := c.time + ms
	for {
		var next int64
		for id, t := range c.timers {
			if t.at <= end && (next == 0 || t.at < c.timers[next].at || t.at == c.timers[next].at && id < next) {
				next = id
			}
		}
		if next == 0 {
			break
		}
		c.time = max(c.time, c.timers[next].at)
		delete(c.timers, next)
		c.mu.Unlock()
		c.n.submitWait(body(bodyTimerFired, core.Int(next)), nil)
		c.mu.Lock()
	}
	c.time = end
	c.mu.Unlock()
}

func (c *clock) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.timers {
		if t.real != nil {
			t.real.Stop()
		}
	}
}

const (
	maxFetch  = 1 << 20
	mostFetch = 32 // at once
)

// The kernel checks the host of each request, so redirects are left to the app. There
// is no proxy, as that would hide which address a name leads to.
var fetcher = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		DialContext:           dialOut,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          mostFetch,
		IdleConnTimeout:       time.Minute,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	},
}

var fetching = make(chan struct{}, mostFetch)

// dialOut connects for a fetch. Whoever owns a public name can make it lead to a private
// address, and the app would reach what only this computer or this home should. So it
// refuses that, unless the owner allowed a name or number that is plainly a private one.
func dialOut(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	return dialerFor(host).DialContext(ctx, network, address)
}

func dialerFor(host string) *net.Dialer {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !isHomeName(host) {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			at, err := netip.ParseAddrPort(address)
			if err != nil || isPrivate(at.Addr()) {
				return fmt.Errorf("%s leads to a private address", host)
			}
			return nil
		}
	}
	return d
}

// isHomeName is whether no stranger can say where a name leads.
func isHomeName(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !strings.Contains(host, ".") {
		return true
	}
	for _, end := range []string{".local", ".lan", ".internal", ".home.arpa", ".localhost"} {
		if strings.HasSuffix(host, end) {
			return true
		}
	}
	return false
}

var (
	carrier = netip.MustParsePrefix("100.64.0.0/10") // shared by a provider's customers, or a private network laid over the internet
	here    = netip.MustParsePrefix("0.0.0.0/8")
)

func isPrivate(a netip.Addr) bool {
	a = a.Unmap()
	return !a.IsGlobalUnicast() || a.IsPrivate() || carrier.Contains(a) || here.Contains(a)
}

func (n *Node) fetch(id int64, req webRequest) {
	done := func(result core.Value) { n.submit(body(bodyFetchDone, core.Int(id), result)) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-n.quit:
			cancel()
		case <-ctx.Done():
		}
	}()
	select {
	case fetching <- struct{}{}:
		defer func() { <-fetching }()
	case <-ctx.Done():
		return // the next start tells the app
	}
	r, err := http.NewRequestWithContext(ctx, req.method, req.url, strings.NewReader(req.body))
	if err != nil {
		done(bad(core.Tag(0)))
		return
	}
	for _, h := range req.headers {
		r.Header.Add(h.name, h.value)
	}
	resp, err := fetcher.Do(r)
	if err != nil {
		done(bad(core.Tag(1, core.Bytes(clean(err.Error())))))
		return
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetch))
	if err != nil {
		done(bad(core.Tag(1, core.Bytes(clean(err.Error())))))
		return
	}
	done(ok(webResponse{resp.StatusCode, headersOf(resp.Header), string(data)}.value()))
}

// peers moves raw packets. The language does all the encryption. Packets leave in
// the order they were sent, and one that cannot leave at once is dropped, as the
// network would do.
type peers struct {
	conn *net.UDPConn
	out  chan packet
	done chan struct{}

	mu    sync.Mutex
	names map[string]*resolved     // addresses with a host name in them
	known map[netip.Addr]time.Time // those we sent to, and when that was
}

type packet struct {
	to   netip.AddrPort
	data []byte
}

type resolved struct {
	at      netip.AddrPort
	until   time.Time
	waiting [][]byte // packets for when the first answer comes; nil if none is awaited
}

const (
	maxPacket = 12 << 10 // only a long history of keys takes more than 1200 bytes
	maxNames  = 1000

	// Each packet costs a disk write, so there are limits for one sender and for all,
	// for each second. Honest nodes stay far below those for addresses we have sent to.
	packetsPerSource = 400
	packetsInAll     = 2000

	// Anyone can send from an address that we do not know, or pretend to, and most of
	// it is of no use. All that has to come through is a first greeting. These have
	// limits of their own, so that they cannot take up those of the others.
	strangePerSource = 20
	strangeInAll     = 100
	strangeBytes     = 64 << 10

	knownFor  = 5 * time.Minute
	mostKnown = 10_000
)

func newPeers(n *Node, address string) (*peers, error) {
	at, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", at)
	if err != nil {
		return nil, err
	}
	conn.SetReadBuffer(1 << 20) // more is better, but the default will do
	p := &peers{conn: conn, out: make(chan packet, 1024), done: make(chan struct{}), names: map[string]*resolved{}, known: map[netip.Addr]time.Time{}}
	go p.receive(n)
	go p.write()
	return p, nil
}

func (p *peers) stop() {
	close(p.done)
	p.conn.Close()
}

func (p *peers) receive(n *Node) {
	limit := limiter{perSource: packetsPerSource, inAll: packetsInAll}
	strange := limiter{perSource: strangePerSource, inAll: strangeInAll, bytes: strangeBytes}
	b := make([]byte, maxPacket+1)
	for {
		size, from, err := p.conn.ReadFromUDPAddrPort(b)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(time.Millisecond) // so that no lasting error keeps us busy
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		now := time.Now()
		if size > maxPacket {
			continue
		} else if p.knows(from.Addr(), now) {
			if !limit.allow(from.Addr(), now, size) {
				continue
			}
		} else if len(n.inputs) > cap(n.inputs)/2 || !strange.allow(from.Addr(), now, size) {
			continue
		}
		packet := core.Bytes(b[:size])
		// Losing a packet is better than falling behind.
		select {
		case n.inputs <- input{body: body(bodyPeerBytes, core.Bytes(from.String()), packet)}:
		default:
		}
	}
}

// remember notes that we sent to an address.
func (p *peers) remember(to netip.Addr) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if len(p.known) >= mostKnown {
		maps.DeleteFunc(p.known, func(_ netip.Addr, at time.Time) bool { return now.Sub(at) > knownFor })
		if len(p.known) >= mostKnown {
			clear(p.known)
		}
	}
	p.known[to.Unmap()] = now
}

func (p *peers) knows(from netip.Addr, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	at, ok := p.known[from]
	return ok && now.Sub(at) <= knownFor
}

// limiter counts packets or requests in each second.
type limiter struct {
	perSource, inAll int
	bytes            int // in all; 0 for no limit

	second int64
	all    int
	size   int
	from   map[netip.Addr]int
}

func (l *limiter) allow(from netip.Addr, now time.Time, size int) bool {
	if s := now.Unix(); s != l.second {
		l.second, l.all, l.size, l.from = s, 0, 0, map[netip.Addr]int{}
	}
	if from.Is6() {
		// One subscriber has at least a whole /64.
		if prefix, err := from.Prefix(64); err == nil {
			from = prefix.Addr()
		}
	}
	if l.all >= l.inAll || l.from[from] >= l.perSource || l.bytes > 0 && l.size+size > l.bytes {
		return false
	}
	l.all++
	l.size += size
	l.from[from]++
	return true
}

func (p *peers) write() {
	for {
		select {
		case <-p.done:
			return
		case out := <-p.out:
			p.remember(out.to.Addr())
			p.conn.WriteToUDPAddrPort(out.data, out.to)
		}
	}
}

func (p *peers) queue(to netip.AddrPort, data []byte) {
	select {
	case p.out <- packet{to, data}:
	default:
	}
}

func (p *peers) send(to string, data []byte) {
	if len(data) > maxPacket {
		return
	}
	if at, err := netip.ParseAddrPort(to); err == nil {
		p.queue(at, data)
		return
	}
	// A host name. Looking it up can take long, so nothing waits for that but its
	// own packets, and an old answer serves until there is a new one.
	p.mu.Lock()
	defer p.mu.Unlock()
	name := p.names[to]
	if name == nil {
		if len(p.names) >= maxNames {
			clear(p.names)
		}
		name = &resolved{waiting: [][]byte{}}
		p.names[to] = name
	}
	if name.at.IsValid() {
		p.queue(name.at, data)
	} else if len(name.waiting) < 32 {
		name.waiting = append(name.waiting, data)
	}
	if time.Now().After(name.until) {
		name.until = time.Now().Add(time.Minute)
		go p.resolve(to, name)
	}
}

func (p *peers) resolve(to string, name *resolved) {
	at, err := net.ResolveUDPAddr("udp", to)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		name.at = at.AddrPort()
	} else if !name.at.IsValid() {
		name.until = time.Now().Add(5 * time.Second)
	}
	waiting := name.waiting
	name.waiting = nil
	if name.at.IsValid() {
		for _, data := range waiting {
			p.queue(name.at, data)
		}
	}
}

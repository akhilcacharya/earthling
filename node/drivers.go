package node

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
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

// clock fires timers. A test clock stands still until it is told to advance.
type clock struct {
	n      *Node
	test   bool
	mu     sync.Mutex
	time   int64 // for a test clock
	timers map[int64]*timer
}

type timer struct {
	at   int64
	real *time.Timer // nil if it waits for a test clock to advance
}

func newClock(n *Node, test bool, last int64) *clock {
	// A test clock starts at a fixed moment, or goes on from the last event.
	return &clock{n: n, test: test, time: max(last, 1_798_000_000_000), timers: map[int64]*timer{}}
}

func (c *clock) now() int64 {
	if !c.test {
		return time.Now().UnixMilli()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.time
}

func (c *clock) set(id, at int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &timer{at: at}
	now := c.time
	if !c.test {
		now = time.Now().UnixMilli()
	}
	// One that is due already goes off by itself on a test clock too.
	if !c.test || at <= now {
		wait := min(max(at-now, 0), int64(24*time.Hour/time.Millisecond)*365)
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

// The kernel checks the host of each request, so redirects are left to the app.
var fetcher = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

const maxFetch = 1 << 20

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
	r, err := http.NewRequestWithContext(ctx, req.method, req.url, strings.NewReader(string(req.body)))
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
	names map[string]*resolved // addresses with a host name in them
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
	maxPacket = 4096
	maxNames  = 1000

	// A stranger's packets cost a disk write each, so there is a limit for one
	// sender and one for all. Honest nodes stay far below both.
	packetsPerSource = 400 // each second
	packetsInAll     = 2000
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
	p := &peers{conn: conn, out: make(chan packet, 1024), done: make(chan struct{}), names: map[string]*resolved{}}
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
		if size > maxPacket || !limit.allow(from.Addr(), time.Now()) {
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

// limiter counts packets in each second.
type limiter struct {
	perSource, inAll int

	second int64
	all    int
	from   map[netip.Addr]int
}

func (l *limiter) allow(from netip.Addr, now time.Time) bool {
	if s := now.Unix(); s != l.second {
		l.second, l.all, l.from = s, 0, map[netip.Addr]int{}
	}
	if from.Is6() {
		// One subscriber has at least a whole /64.
		if prefix, err := from.Prefix(64); err == nil {
			from = prefix.Addr()
		}
	}
	if l.all >= l.inAll || l.from[from] >= l.perSource {
		return false
	}
	l.all++
	l.from[from]++
	return true
}

func (p *peers) write() {
	for {
		select {
		case <-p.done:
			return
		case out := <-p.out:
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

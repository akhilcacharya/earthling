package node

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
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
		n.peers.conn.Close()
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
	real *time.Timer // nil for a test clock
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
	if !c.test {
		wait := min(max(at-time.Now().UnixMilli(), 0), int64(24*time.Hour/time.Millisecond)*365)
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

// peers moves raw packets. The language does all the encryption.
type peers struct{ conn *net.UDPConn }

const maxPacket = 60_000

func newPeers(n *Node, address string) (*peers, error) {
	at, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", at)
	if err != nil {
		return nil, err
	}
	go func() {
		b := make([]byte, 1<<16)
		for {
			size, from, err := conn.ReadFromUDPAddrPort(b)
			if err != nil {
				select {
				case <-n.quit:
					return
				default:
				}
				if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
					if strings.Contains(err.Error(), "closed") {
						return
					}
				}
				continue
			}
			packet := core.Bytes(b[:size])
			// Losing a packet is better than falling behind.
			select {
			case n.inputs <- input{body: body(bodyPeerBytes, core.Bytes(from.String()), packet)}:
			default:
			}
		}
	}()
	return &peers{conn}, nil
}

func (p *peers) send(to string, data []byte) {
	if len(data) > maxPacket {
		return
	}
	go func() {
		if at, err := net.ResolveUDPAddr("udp", to); err == nil {
			p.conn.WriteToUDP(data, at)
		}
	}()
}

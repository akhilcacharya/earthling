package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/akhilcacharya/earthling/core"
)

// Command is what the command line asks of a running node.
type Command struct {
	Do      string   // install, upgrade, remove, replace-kernel, set-budget, status, advance, link
	Name    string   `json:",omitempty"`
	Grants  []string `json:",omitempty"`
	Package []byte   `json:",omitempty"`
	Number  int64    `json:",omitempty"`
}

// Reply is its answer.
type Reply struct {
	Text   string  `json:",omitempty"`
	Error  string  `json:",omitempty"`
	Status *Status `json:",omitempty"`
}

// Status describes a running node.
type Status struct {
	Event    int64
	Hash     string
	Cost     int64
	BoxCache int // bytes of boxes in memory
	Web      string
	Peers    string
}

// control answers commands on a socket in the node's folder, which only the
// owner's own account can reach.
type control struct {
	n        *Node
	listener net.Listener
	mu       sync.Mutex
	nextID   int64
	waiting  map[int64]chan Reply
}

func controlPath(dir string) string { return filepath.Join(dir, "control") }

// shorten calls f with a path that a socket can use. The system allows about 100
// bytes, so for a longer path it goes by way of a link with a short name.
func shorten(path string, f func(string) error) error {
	if len(path) <= 100 {
		return f(path)
	}
	full, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "e")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) // removes the link, not what it leads to
	if err := os.Symlink(full, filepath.Join(dir, "n")); err != nil {
		return err
	}
	return f(filepath.Join(dir, "n", filepath.Base(path)))
}

func newControl(n *Node) (*control, error) {
	os.Remove(controlPath(n.dir)) // left by a crash; the store's lock shows we are alone
	var listener net.Listener
	err := shorten(controlPath(n.dir), func(path string) (err error) {
		listener, err = net.Listen("unix", path)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(controlPath(n.dir), 0o600); err != nil {
		return nil, err
	}
	c := &control{n: n, listener: listener, nextID: time.Now().UnixMicro(), waiting: map[int64]chan Reply{}}
	go func() {
		for {
			conn, err := listener.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			} else if err != nil {
				time.Sleep(100 * time.Millisecond) // such as having too many files open
				continue
			}
			go func() {
				defer conn.Close()
				var cmd Command
				if json.NewDecoder(conn).Decode(&cmd) != nil {
					return
				}
				reply, err := c.do(cmd)
				if err != nil {
					reply.Error = err.Error()
				}
				json.NewEncoder(conn).Encode(reply)
			}()
		}
	}()
	return c, nil
}

func (c *control) stop() { c.listener.Close() }

func (c *control) do(cmd Command) (Reply, error) {
	name := core.Bytes(clean(cmd.Name))
	pkg := &Package{}
	switch cmd.Do {
	case "install", "restore", "upgrade", "replace-kernel":
		// An event that names a box nobody has would stop the node for good.
		if len(cmd.Package) == 0 {
			return Reply{}, errors.New("this command needs a package")
		}
		var err error
		if pkg, err = DecodePackage(cmd.Package); err != nil {
			return Reply{}, err
		}
	}
	box := core.Box{Hash: pkg.Root}
	switch cmd.Do {
	case "install":
		grants, err := grantValues(cmd.Grants)
		if err != nil {
			return Reply{}, err
		}
		return c.command(core.Tag(0, name, box, grants), pkg.Boxes)
	case "upgrade":
		return c.command(core.Tag(1, name, box), pkg.Boxes)
	case "remove":
		return c.command(core.Tag(2, name), nil)
	case "replace-kernel":
		return c.command(core.Tag(3, box), pkg.Boxes)
	case "purge":
		return c.command(core.Tag(5, name), nil)
	case "restore":
		grants, err := grantValues(cmd.Grants)
		if err != nil {
			return Reply{}, err
		}
		return c.command(core.Tag(6, name, box, grants), pkg.Boxes)
	case "set-budget":
		return c.command(core.Tag(4, core.Int(cmd.Number)), nil)
	case "status":
		s := &Status{Web: c.n.web.listener.Addr().String()}
		if c.n.peers != nil {
			s.Peers = c.n.peers.conn.LocalAddr().String()
		}
		if !c.n.ask(func() {
			hash, _ := c.n.m.hash()
			s.Event, s.Hash, s.Cost, s.BoxCache = c.n.m.number, fmt.Sprintf("%x", hash), c.n.m.cost, c.n.m.ev.CacheSize()
		}) {
			return Reply{}, errors.New("the node is stopping")
		}
		return Reply{Status: s}, nil
	case "advance":
		if !c.n.opt.TestClock {
			return Reply{}, errors.New("this node runs on real time. Start it with --test-clock")
		}
		c.n.clock.advance(cmd.Number)
		return Reply{Text: "The clock has moved."}, nil
	case "link":
		return Reply{Text: c.n.web.link()}, nil
	}
	return Reply{}, fmt.Errorf("there is no command %q", cmd.Do)
}

func grantValues(grants []string) (core.Value, error) {
	var out []core.Value
	for _, g := range grants {
		v, err := grantValue(g)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return listValue(out...), nil
}

// command sends the kernel a command and waits for its answer.
func (c *control) command(v core.Value, boxes map[core.Hash][]byte) (Reply, error) {
	answer := make(chan Reply, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.waiting[id] = answer
	c.mu.Unlock()
	c.n.submitWait(body(bodyCommanded, core.Int(id), v), boxes)
	select {
	case r := <-answer:
		return r, nil
	default:
		return Reply{}, errors.New("the node did not answer. If it was made with an older version of Earthling, use replace-kernel first")
	}
}

func (c *control) done(id int64, text string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if answer := c.waiting[id]; answer != nil {
		delete(c.waiting, id)
		r := Reply{Text: text}
		if err != nil {
			r.Error = err.Error()
		}
		answer <- r
	}
}

// Send gives a command to the node running in a folder.
func Send(dir string, cmd Command) (*Reply, error) {
	var conn net.Conn
	err := shorten(controlPath(dir), func(path string) (err error) {
		conn, err = net.Dial("unix", path)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("no node is running in %s", dir)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(cmd); err != nil {
		return nil, err
	}
	var r Reply
	if err := json.NewDecoder(conn).Decode(&r); err != nil {
		return nil, errors.New("the node stopped before it answered")
	}
	if r.Error != "" {
		return nil, errors.New(r.Error)
	}
	return &r, nil
}

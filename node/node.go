// Package node is the runtime: the part of Earthling that owns the disk, the
// clock and the network. It knows nothing about apps.
package node

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/akhilcacharya/earthling/core"
)

const (
	startBudget    = 100_000_000 // for starting a kernel, before it has set its own
	maxEvent       = 16 << 20
	maxBatch       = 64
	snapshotEvents = 1000
	snapshotEvery  = 10 * time.Second
)

// machine runs the pure part: events in, effects out. A live node and a replay
// share it, so they cannot differ.
type machine struct {
	ev      *core.Evaluator
	value   core.Value           // the Machine, once created
	pending map[core.Hash][]byte // boxes not yet in the store
	number  int64                // of the last event
	cost    int64                // of every event so far
}

func newMachine(cache int, load func(core.Hash) ([]byte, error)) *machine {
	m := &machine{pending: map[core.Hash][]byte{}}
	m.ev = &core.Evaluator{CacheLimit: cache, Load: func(h core.Hash) ([]byte, error) {
		if data, ok := m.pending[h]; ok {
			return data, nil
		}
		return load(h)
	}}
	return m
}

func noStore(core.Hash) ([]byte, error) { return nil, errors.New("it was never made") }

// record is an event as logged, with the boxes it brings along.
func encodeRecord(event core.Value, boxes map[core.Hash][]byte) []byte {
	return core.Encode(core.Tag(0, append([]core.Value{event}, attached(boxes)...)...))
}

// step runs one logged event. halted is set if the machine refused it, which
// leaves the machine as it was. An err means this node is broken and must stop.
func (m *machine) step(number int64, record []byte) (effects []core.Value, halted, err error) {
	v, err := core.Decode(record)
	if err != nil {
		return nil, nil, err
	}
	t, isTagged := v.(*core.Tagged)
	if !isTagged || len(t.Fields) == 0 {
		return nil, nil, errors.New("this event has no body")
	}
	boxes, err := detach(t.Fields[1:])
	if err != nil {
		return nil, nil, err
	}
	for h, data := range boxes {
		m.pending[h] = data
	}
	m.number = number
	if m.value == nil {
		return nil, nil, m.create(t.Fields[0])
	}
	var r reader
	parts := r.tagged(r.tagged(m.value, 1)[0], 2) // budget, step
	budget := r.int(parts[0])
	if r.err != nil {
		return nil, nil, fmt.Errorf("the machine has the wrong shape: %w", r.err)
	}
	clear(m.ev.New)
	out, cost, err := m.ev.Apply(parts[1], []core.Value{t.Fields[0]}, budget)
	m.cost += cost
	var halt *core.Halt
	if errors.As(err, &halt) {
		clear(m.ev.New)
		return nil, halt, nil
	}
	if err != nil {
		return nil, nil, err
	}
	pair := r.tagged(out, 2)
	effects = r.list(pair[1])
	if r.err != nil {
		return nil, nil, fmt.Errorf("a step gave the wrong shape: %w", r.err)
	}
	m.value = pair[0]
	for h, data := range m.ev.New {
		m.pending[h] = data
	}
	clear(m.ev.New)
	return effects, nil, nil
}

// create starts the kernel named by the first event.
func (m *machine) create(event core.Value) error {
	var r reader
	first := r.tagged(event, 4)[0]
	if t, ok := first.(*core.Tagged); !ok || t.Tag != bodyCreated {
		return errors.New("the first event does not hold a kernel")
	}
	box, isBox := r.tagged(first, 1)[0].(core.Box)
	if !isBox {
		return errors.New("the first event does not hold a package")
	}
	pkg, err := m.ev.Open(box.Hash)
	if err != nil {
		return err
	}
	for _, e := range r.list(r.tagged(pkg, 3)[0]) {
		f := r.tagged(e, 3) // name, stamp, value
		if r.text(f[0]) != "kernel" || r.text(f[1]) != "kernel 1" {
			continue
		}
		kernel, err := m.ev.Open(f[2].(core.Box).Hash)
		if err != nil {
			return err
		}
		start := r.tagged(kernel, 2)[1] // restore, start
		if r.err != nil {
			break
		}
		v, cost, err := m.ev.Apply(start, []core.Value{core.Tag(0)}, startBudget)
		if err != nil {
			return fmt.Errorf("starting the kernel: %w", err)
		}
		m.cost += cost
		m.value = v
		return nil
	}
	return errors.Join(errors.New("the boot package does not hold a kernel"), r.err)
}

// hash names the whole state. It also gives the state's saved form.
func (m *machine) hash() (core.Hash, []byte) {
	data := core.Encode(m.value)
	return core.HashOf(data), data
}

// snapshot is the state after an event.
type snapshot struct {
	Number int64
	Hash   core.Hash
	Cost   int64
}

func readSnapshot(dir string) (*snapshot, error) {
	data, err := os.ReadFile(filepath.Join(dir, "snapshot"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := &snapshot{}
	var text string
	if _, err := fmt.Sscanf(string(data), "%s %d %d\n", &text, &s.Number, &s.Cost); err != nil {
		return nil, fmt.Errorf("the snapshot file is damaged: %w", err)
	}
	if n, err := hex.Decode(s.Hash[:], []byte(text)); err != nil || n != len(s.Hash) {
		return nil, errors.New("the snapshot file is damaged")
	}
	return s, nil
}

// Init makes a new node whose first event holds the kernel.
func Init(dir string, kernel *Package) error {
	if _, err := os.Stat(filepath.Join(dir, "log")); err == nil {
		return fmt.Errorf("%s already holds a node", dir)
	}
	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o700); err != nil {
		return err
	}
	event := eventValue(1, time.Now().UnixMilli(), randomBytes(), body(bodyCreated, core.Box{Hash: kernel.Root}))
	record := encodeRecord(event, kernel.Boxes)
	// Try it before keeping it.
	if _, _, err := newMachine(0, noStore).step(1, record); err != nil {
		return err
	}
	l, err := openLog(filepath.Join(dir, "log"), 1, 0)
	if err != nil {
		return err
	}
	return errors.Join(l.append(1, [][]byte{record}), l.file.Close(), syncDir(dir))
}

func randomBytes() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
}

// Options are the settings of a running node.
type Options struct {
	Web       string // address to serve browsers on
	Peers     string // address for packets from peers, or empty for none
	BoxCache  int    // most bytes of boxes to keep in memory
	TestClock bool   // time moves only when told to
	Program   string // the earthling program, which builds apps that others give; if empty, this one
	Console   io.Reader
	Out       io.Writer
	Log       *log.Logger
}

// input is an event on its way in.
type input struct {
	body  core.Value
	boxes map[core.Hash][]byte
	done  chan struct{} // closed once its effects are out, if set
}

// Node is a running machine and its drivers.
type Node struct {
	dir      string
	opt      Options
	m        *machine
	log      *eventLog
	store    *store
	inputs   chan input
	quit     chan struct{}
	stopped  chan struct{}
	failed   error
	asks     chan func()
	last     int64 // time of the last event
	saved    snapshot
	savedAt  time.Time
	clock    *clock
	web      *web
	peers    *peers
	commands *control

	buildLimit time.Duration // for an app that someone gave
}

// Open loads a node: its last snapshot, then every event since.
func Open(dir string, opt Options) (*Node, error) {
	if opt.Log == nil {
		opt.Log = log.New(io.Discard, "", 0)
	}
	if opt.Out == nil {
		opt.Out = io.Discard
	}
	n := &Node{dir: dir, opt: opt, inputs: make(chan input, 256), quit: make(chan struct{}),
		stopped: make(chan struct{}), asks: make(chan func()), savedAt: time.Now(), buildLimit: buildLimit}
	if _, err := os.Stat(filepath.Join(dir, "log")); err != nil {
		return nil, fmt.Errorf("%s does not hold a node. Make one with earthling init", dir)
	}
	var err error
	if n.store, err = openStore(filepath.Join(dir, "store.db")); err != nil {
		return nil, err
	}
	n.m = newMachine(opt.BoxCache, n.store.get)
	snap, err := readSnapshot(dir)
	if err != nil {
		return nil, err
	}
	from := int64(1)
	if snap != nil {
		data, err := n.store.get(snap.Hash)
		if err != nil {
			return nil, fmt.Errorf("the state in the snapshot: %w", err)
		}
		if core.HashOf(data) != snap.Hash {
			return nil, errors.New("the saved state is damaged. Delete the file named snapshot to rebuild it from the log")
		}
		if n.m.value, err = core.Decode(data); err != nil {
			return nil, err
		}
		n.m.number, n.m.cost = snap.Number, snap.Cost
		n.saved = *snap
		from = snap.Number + 1
	}
	next, good, err := readLog(filepath.Join(dir, "log"), from, func(number int64, data []byte) error {
		n.last = eventTime(data)
		_, _, err := n.m.step(number, data)
		return err
	})
	if err != nil {
		return nil, err
	}
	if next < from {
		return nil, fmt.Errorf("the log ends at event %d, before the snapshot at %d", next-1, from-1)
	}
	if n.log, err = openLog(filepath.Join(dir, "log"), next, good); err != nil {
		return nil, err
	}
	return n, nil
}

func eventTime(record []byte) int64 {
	v, err := core.Decode(record)
	if err != nil {
		return 0
	}
	var r reader
	if t, ok := v.(*core.Tagged); ok && len(t.Fields) > 0 {
		return r.int(r.tagged(t.Fields[0], 4)[3])
	}
	return 0
}

// submit hands in an event. It gives up if the node is stopping.
func (n *Node) submit(body core.Value) { n.submitInput(input{body: body}) }

func (n *Node) submitInput(in input) bool {
	select {
	case n.inputs <- in:
		return true
	case <-n.quit:
		return false
	}
}

// submitWait hands in an event and waits until its effects are out.
func (n *Node) submitWait(body core.Value, boxes map[core.Hash][]byte) {
	in := input{body, boxes, make(chan struct{})}
	if n.submitInput(in) {
		select {
		case <-in.done:
		case <-n.stopped:
		}
	}
}

// ask runs f between steps, when nothing else touches the machine.
func (n *Node) ask(f func()) bool {
	done := make(chan struct{})
	select {
	case n.asks <- func() { f(); close(done) }:
		<-done
		return true
	case <-n.stopped:
		return false
	}
}

// Run starts the drivers and handles events until Stop or a fault.
func (n *Node) Run() error {
	defer close(n.stopped)
	if err := n.startDrivers(); err != nil {
		n.stopDrivers()
		return err
	}
	defer n.stopDrivers()
	go n.submit(body(bodyBooted))
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case in := <-n.inputs:
			batch := []input{in}
		drain:
			for len(batch) < maxBatch {
				select {
				case in := <-n.inputs:
					batch = append(batch, in)
				default:
					break drain
				}
			}
			if err := n.handle(batch); err != nil {
				return err
			}
			if n.m.number-n.saved.Number >= snapshotEvents {
				if err := n.snapshot(); err != nil {
					return err
				}
			}
		case f := <-n.asks:
			f()
		case <-tick.C:
			if time.Since(n.savedAt) >= snapshotEvery && n.m.number > n.saved.Number {
				if err := n.snapshot(); err != nil {
					return err
				}
			}
		case <-n.quit:
			return n.snapshot()
		}
	}
}

// Stop saves a snapshot and ends Run.
func (n *Node) Stop() {
	select {
	case <-n.quit:
	default:
		close(n.quit)
	}
	<-n.stopped
}

// handle logs a batch of events with one sync, then runs each.
func (n *Node) handle(batch []input) error {
	first := n.m.number + 1
	var records [][]byte
	var kept []input
	for _, in := range batch {
		n.last = max(n.last, n.clock.now())
		number := first + int64(len(records))
		record := encodeRecord(eventValue(number, n.last, randomBytes(), in.body), in.boxes)
		if len(record) > maxEvent {
			n.opt.Log.Printf("dropped an event of %d bytes, more than the limit of %d", len(record), maxEvent)
			if in.done != nil {
				close(in.done)
			}
			continue
		}
		records = append(records, record)
		kept = append(kept, in)
	}
	if len(records) == 0 {
		return nil
	}
	if err := n.log.append(first, records); err != nil {
		return fmt.Errorf("writing the log: %w", err)
	}
	for i, record := range records {
		number := first + int64(i)
		effects, halted, err := n.m.step(number, record)
		if err != nil {
			return fmt.Errorf("event %d: %w", number, err)
		}
		if halted != nil {
			n.opt.Log.Printf("event %d changed nothing: %v", number, halted)
			n.refused(kept[i].body)
		}
		for _, e := range effects {
			if err := n.release(e); err != nil {
				n.opt.Log.Printf("event %d gave an effect that makes no sense: %v", number, err)
			}
		}
		if kept[i].done != nil {
			close(kept[i].done)
		}
	}
	return nil
}

// refused lets whoever is waiting for a reply to an event know there is none.
func (n *Node) refused(b core.Value) {
	var r reader
	t, isTagged := b.(*core.Tagged)
	if !isTagged || len(t.Fields) == 0 {
		return
	}
	switch t.Tag {
	case bodyWebRequest:
		n.web.respond(r.int(t.Fields[0]), webResponse{status: 500, text: "The node could not handle this request."})
	case bodyCommanded:
		n.commands.done(r.int(t.Fields[0]), "", errors.New("the kernel halted, so nothing was changed"))
	}
}

func (n *Node) release(e core.Value) error {
	t, isTagged := e.(*core.Tagged)
	if !isTagged {
		return fmt.Errorf("%s is not an effect", core.Show(e))
	}
	var r reader
	fields := func(want int) []core.Value { return r.tagged(t, want) }
	switch t.Tag {
	case effectSetTimer:
		f := fields(2)
		if id, at := r.int(f[0]), r.int(f[1]); r.err == nil {
			n.clock.set(id, at)
		}
	case effectCancelTimer:
		if id := r.int(fields(1)[0]); r.err == nil {
			n.clock.cancel(id)
		}
	case effectWebResponse:
		f := fields(2)
		if id, resp := r.int(f[0]), r.response(f[1]); r.err == nil {
			n.web.respond(id, resp)
		}
	case effectSocketSend:
		f := fields(2)
		if id, message := r.int(f[0]), r.json(f[1]); r.err == nil {
			n.web.send(id, message)
		}
	case effectSocketClose:
		if id := r.int(fields(1)[0]); r.err == nil {
			n.web.closeSocket(id)
		}
	case effectFetch:
		f := fields(2)
		if id, req := r.int(f[0]), r.request(f[1]); r.err == nil {
			go n.fetch(id, req)
		}
	case effectSendBytes:
		f := fields(2)
		if to, data := r.text(f[0]), r.text(f[1]); r.err == nil && n.peers != nil {
			n.peers.send(to, []byte(data))
		}
	case effectPrint:
		if words := r.text(fields(1)[0]); r.err == nil {
			fmt.Fprintln(n.opt.Out, words)
		}
	case effectCommandDone:
		f := fields(2)
		id, result := r.int(f[0]), r.tagged(f[1], 1)
		words := r.text(result[0])
		if r.err != nil {
			break
		}
		if f[1].(*core.Tagged).Tag == 0 {
			n.commands.done(id, words, nil)
		} else {
			n.commands.done(id, "", errors.New(words))
		}
	case effectBuild:
		f := fields(2)
		if id, source := r.int(f[0]), r.text(f[1]); r.err == nil {
			go n.build(id, source)
		}
	default:
		return fmt.Errorf("there is no effect %d", t.Tag)
	}
	return r.err
}

// snapshot saves the state and every new box it needs, and forgets the rest.
func (n *Node) snapshot() error {
	n.savedAt = time.Now()
	hash, data := n.m.hash()
	if n.saved.Number == n.m.number && n.saved.Hash == hash {
		return nil
	}
	n.m.pending[hash] = data
	keep := map[core.Hash][]byte{}
	// Anything a saved box leads to was saved with it, so stop at boxes that are
	// not pending.
	err := reach(hash, keep, func(h core.Hash) ([]byte, error) { return n.m.pending[h], nil })
	if err != nil {
		return err
	}
	if err := n.store.put(keep); err != nil {
		return fmt.Errorf("writing the store: %w", err)
	}
	s := snapshot{n.m.number, hash, n.m.cost}
	if err := writeFile(filepath.Join(n.dir, "snapshot"), fmt.Appendf(nil, "%x %d %d\n", s.Hash, s.Number, s.Cost)); err != nil {
		return fmt.Errorf("writing the snapshot: %w", err)
	}
	clear(n.m.pending)
	n.saved = s
	return nil
}

// Close releases the files of a node that is not running.
func (n *Node) Close() error { return errors.Join(n.log.file.Close(), n.store.db.Close()) }

// ReplayResult compares a replay with what the node itself had.
type ReplayResult struct {
	Events        int64
	Hash          core.Hash
	Cost          int64
	SnapshotAt    int64 // 0 if there is no snapshot
	SnapshotMatch bool
}

// Replay rebuilds the state from the log alone, and checks it against the
// snapshot on the way. It changes nothing.
func Replay(dir string) (*ReplayResult, error) {
	snap, err := readSnapshot(dir)
	if err != nil {
		return nil, err
	}
	m := newMachine(0, noStore)
	out := &ReplayResult{}
	_, _, err = readLog(filepath.Join(dir, "log"), 1, func(number int64, data []byte) error {
		if _, _, err := m.step(number, data); err != nil {
			return fmt.Errorf("event %d: %w", number, err)
		}
		if snap != nil && snap.Number == number {
			hash, _ := m.hash()
			out.SnapshotAt = number
			out.SnapshotMatch = hash == snap.Hash && m.cost == snap.Cost
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if m.value == nil {
		return nil, errors.New("the log is empty")
	}
	out.Events, out.Cost = m.number, m.cost
	out.Hash, _ = m.hash()
	return out, nil
}

// Sweep deletes boxes that the snapshot cannot reach. The node must be stopped.
func Sweep(dir string) (int, error) {
	n, err := Open(dir, Options{})
	if err != nil {
		return 0, err
	}
	defer n.Close()
	if err := n.snapshot(); err != nil {
		return 0, err
	}
	found := map[core.Hash][]byte{}
	if err := reach(n.saved.Hash, found, n.store.get); err != nil {
		return 0, err
	}
	keep := map[core.Hash]bool{}
	for h := range found {
		keep[h] = true
	}
	return n.store.sweep(keep)
}

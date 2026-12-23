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
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/akhilcacharya/earthling/core"
)

const (
	startBudget    = 100_000_000 // for starting a kernel, before it has set its own
	maxEvent       = 16 << 20
	maxBatch       = 64
	snapshotEvents = 1000
	snapshotEvery  = 10 * time.Second

	mostPending = 64 << 20 // bytes of boxes to hold before looking for dead ones
)

// machine runs the pure part: events in, effects out. A live node and a replay
// share it, so they cannot differ.
type machine struct {
	ev      *core.Evaluator
	value   core.Value           // the Machine, once created
	pending map[core.Hash][]byte // boxes not yet in the store
	held    int                  // bytes of those, or a little more
	most    int                  // look for dead boxes once held passes this
	least   int                  // most never goes below this
	number  int64                // of the last event
	cost    int64                // of every event so far
}

func newMachine(cache int, load func(core.Hash) ([]byte, error)) *machine {
	m := &machine{pending: map[core.Hash][]byte{}, most: mostPending, least: mostPending}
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
	m.hold(boxes)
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
	m.hold(m.ev.New)
	clear(m.ev.New)
	if m.held > m.most {
		err = m.forget()
	}
	return effects, nil, err
}

func (m *machine) hold(boxes map[core.Hash][]byte) {
	for h, data := range boxes {
		m.pending[h] = data
		m.held += len(data)
	}
}

// living gives the state's hash, and its saved form and every pending box it leads to.
// Anything a saved box leads to was saved with it, so it stops at boxes that are not
// pending.
func (m *machine) living() (core.Hash, map[core.Hash][]byte, error) {
	hash, data := m.hash()
	keep := map[core.Hash][]byte{}
	err := reach(hash, keep, func(h core.Hash) ([]byte, error) {
		if h == hash {
			return data, nil
		}
		return m.pending[h], nil
	})
	return hash, keep, err
}

// forget drops pending boxes that the state has no more use for. An app that keeps a
// large value in one piece makes a new copy with every event.
func (m *machine) forget() error {
	hash, keep, err := m.living()
	if err != nil {
		return err
	}
	delete(keep, hash)
	m.pending, m.held = map[core.Hash][]byte{}, 0
	m.hold(keep)
	m.most = max(m.least, 2*m.held)
	return nil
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
	Time   int64 // of that event; 0 in a snapshot from before this was kept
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
	damaged := errors.New("the snapshot file is damaged")
	fields := strings.Fields(string(data))
	if len(fields) < 3 || len(fields) > 4 || len(fields[0]) != 2*len(s.Hash) {
		return nil, damaged
	}
	if _, err := hex.Decode(s.Hash[:], []byte(fields[0])); err != nil {
		return nil, damaged
	}
	for i, to := range []*int64{&s.Number, &s.Cost, &s.Time}[:len(fields)-1] {
		if *to, err = strconv.ParseInt(fields[i+1], 10, 64); err != nil {
			return nil, damaged
		}
	}
	return s, nil
}

// Init makes a new node whose first event holds the kernel.
func Init(dir string, kernel *Package) error {
	if empty, err := logIsEmpty(filepath.Join(dir, "log")); err != nil {
		return err
	} else if !empty {
		return fmt.Errorf("%s already holds a node", dir)
	}
	event := eventValue(1, time.Now().UnixMilli(), randomBytes(), body(bodyCreated, core.Box{Hash: kernel.Root}))
	record := encodeRecord(event, kernel.Boxes)
	// Try it before keeping it.
	if _, _, err := newMachine(0, noStore).step(1, record); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o700); err != nil {
		return err
	}
	l, err := openLog(filepath.Join(dir, "log"), 1, 0)
	if err != nil {
		return err
	}
	v := versions{core: core.Version, contract: contractVersion}
	return errors.Join(v.write(dir), l.append(1, [][]byte{record}), l.file.Close(), syncDir(dir))
}

// logIsEmpty is whether nothing was ever written to a log. One that has a damaged first
// event is not empty.
func logIsEmpty(dir string) (bool, error) {
	starts, err := segments(dir)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	for _, first := range starts {
		info, err := os.Stat(segmentPath(dir, first))
		if err != nil || info.Size() > 0 {
			return false, err
		}
	}
	return err == nil, err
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
	versions *versions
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
	if empty, err := logIsEmpty(filepath.Join(dir, "log")); err != nil {
		return nil, err
	} else if empty {
		return nil, fmt.Errorf("%s does not hold a node. Make one with earthling init", dir)
	}
	var err error
	if n.versions, err = readVersions(dir); err != nil {
		return nil, err
	}
	if n.store, err = openStore(filepath.Join(dir, "store.db")); err != nil {
		return nil, err
	}
	defer func() {
		if n.log == nil { // it did not open
			n.store.db.Close()
		}
	}()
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
		n.m.number, n.m.cost, n.last = snap.Number, snap.Cost, snap.Time
		n.saved = *snap
		from = snap.Number + 1
	}
	next, good, err := readLog(filepath.Join(dir, "log"), from, func(number int64, data []byte) error {
		n.last = eventTime(data)
		_, _, err := n.m.step(number, data)
		return err
	})
	if bad := (*damage)(nil); errors.As(err, &bad) {
		return nil, fmt.Errorf("%w. To go on from the event before it, use earthling repair", err)
	} else if err != nil {
		return nil, err
	}
	if next < from {
		return nil, fmt.Errorf("the log ends at event %d, before the snapshot at %d", next-1, from-1)
	}
	if n.m.value == nil {
		return nil, fmt.Errorf("%s does not hold a node, as its first event was never written in full", dir)
	}
	starts, err := segments(filepath.Join(dir, "log"))
	if err != nil {
		return nil, err
	}
	if cut, err := setAside(segmentPath(filepath.Join(dir, "log"), starts[len(starts)-1]), good, next); err != nil {
		return nil, err
	} else if cut > 0 {
		opt.Log.Printf("the log ends in %d bytes that are not a whole event, as after a crash. They are now in a file beside it, and event %d is the last", cut, next-1)
	}
	was := n.versions.core
	if err := n.versions.takeOver(dir, snap); err != nil {
		return nil, err
	}
	if was != n.versions.core {
		opt.Log.Printf("this node moves from core version %d to %d. A replay now starts from event %d", was, n.versions.core, n.versions.base.Number)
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
	// Before anything else can come in, as apps get ready for a new start when they hear
	// of it. The network app must not use sessions from before.
	n.inputs <- input{body: body(bodyBooted)}
	if err := n.startDrivers(); err != nil {
		n.stopDrivers()
		return err
	}
	defer n.stopDrivers()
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
				if err := n.trySnapshot(); err != nil {
					return err
				}
			}
		case f := <-n.asks:
			f()
		case <-tick.C:
			if time.Since(n.savedAt) >= snapshotEvery && n.m.number > n.saved.Number {
				if err := n.trySnapshot(); err != nil {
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
		n.last = n.clock.now()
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
	case bodySocketMessage:
		n.web.send(r.int(t.Fields[0]), map[string]any{"failed": true})
	case bodyCommanded:
		// A kernel has no case for a command that came after it.
		n.commands.done(r.int(t.Fields[0]), "", errors.New("the kernel halted, so nothing was changed. If it is older than this program, use earthling replace-kernel first"))
	}
}

func (n *Node) release(e core.Value) error {
	t, isTagged := e.(*core.Tagged)
	if !isTagged {
		return fmt.Errorf("%s is not an effect", brief(e))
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
		if id, message := r.int(f[0]), r.message(f[1]); r.err == nil {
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
			fmt.Fprintln(n.opt.Out, printable(words))
		}
	case effectCommandDone:
		f := fields(2)
		id, result := r.int(f[0]), r.tagged(f[1], 1)
		words := printable(r.text(result[0]))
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

// printable takes out what could give a terminal orders.
func printable(words string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && c != '\n' && c != '\t' {
			return -1
		}
		return c
	}, words)
}

// trySnapshot is for a node that goes on running. When too many files are open there
// will be a better time.
func (n *Node) trySnapshot() error {
	err := n.snapshot()
	if errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) {
		n.opt.Log.Printf("no snapshot for now: %v", err)
		return nil
	}
	return err
}

// snapshot saves the state and every new box it needs, and forgets the rest.
func (n *Node) snapshot() error {
	n.savedAt = time.Now()
	if n.saved.Number == n.m.number {
		return nil
	}
	hash, keep, err := n.m.living()
	if err != nil {
		return err
	}
	if err := n.store.put(keep); err != nil {
		return fmt.Errorf("writing the store: %w", err)
	}
	s := snapshot{n.m.number, hash, n.m.cost, n.last}
	if err := writeFile(filepath.Join(n.dir, "snapshot"), fmt.Appendf(nil, "%x %d %d %d\n", s.Hash, s.Number, s.Cost, s.Time)); err != nil {
		return fmt.Errorf("writing the snapshot: %w", err)
	}
	clear(n.m.pending)
	n.m.held = 0
	n.saved = s
	return nil
}

// Close releases the files of a node that is not running.
func (n *Node) Close() error { return errors.Join(n.log.file.Close(), n.store.db.Close()) }

// ReplayResult compares a replay with what the node itself had.
type ReplayResult struct {
	From          int64 // the event whose saved state it started from; 0 if it ran them all
	Events        int64
	Hash          core.Hash
	Cost          int64
	SnapshotAt    int64 // 0 if there is no snapshot
	SnapshotMatch bool
}

// Replay rebuilds the state from the log, and checks it against the snapshot on the
// way. It starts from the first event, or from the state in which this core version took
// over. It changes nothing.
func Replay(dir string, plain bool) (*ReplayResult, error) {
	snap, err := readSnapshot(dir)
	if err != nil {
		return nil, err
	}
	v, err := readVersions(dir)
	if err != nil {
		return nil, err
	}
	if v.core != core.Version {
		return nil, fmt.Errorf("this node last ran on core version %d, and this program has version %d, which would not give the same state. Run the node with it once; after that a replay starts from there", v.core, core.Version)
	}
	m := newMachine(0, noStore)
	out := &ReplayResult{From: v.base.Number}
	if out.From > 0 {
		store, err := openStore(filepath.Join(dir, "store.db"))
		if err != nil {
			return nil, fmt.Errorf("this replay needs a state from the store: %w", err)
		}
		defer store.db.Close()
		m = newMachine(0, store.get)
		data, err := store.get(v.base.Hash)
		if err != nil {
			return nil, fmt.Errorf("the state after event %d: %w", out.From, err)
		}
		if m.value, err = core.Decode(data); err != nil {
			return nil, err
		}
		m.number, m.cost = v.base.Number, v.base.Cost
		if snap != nil && *snap == v.base {
			out.SnapshotAt, out.SnapshotMatch = snap.Number, true
		}
	}
	m.ev.Plain = plain
	_, _, err = readLog(filepath.Join(dir, "log"), out.From+1, func(number int64, data []byte) error {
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
	if snap != nil && out.SnapshotAt == 0 {
		return nil, fmt.Errorf("the log ends at event %d, before the snapshot at %d", m.number, snap.Number)
	}
	out.Events, out.Cost = m.number, m.cost
	out.Hash, _ = m.hash()
	return out, nil
}

// Sweep deletes boxes that neither the snapshot nor the start of a replay can reach. The
// node must be stopped.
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
	if n.versions.base.Number > 0 {
		if err := reach(n.versions.base.Hash, found, n.store.get); err != nil {
			return 0, err
		}
	}
	keep := map[core.Hash]bool{}
	for h := range found {
		keep[h] = true
	}
	return n.store.sweep(keep)
}

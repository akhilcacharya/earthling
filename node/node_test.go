package node

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
)

func start(t *testing.T, dir string) *Node {
	t.Helper()
	n, err := Open(dir, Options{Web: "127.0.0.1:0", TestClock: true, BoxCache: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	go n.Run()
	for range 500 {
		if _, err := Send(dir, Command{Do: "status"}); err == nil {
			return n
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the node did not start")
	return nil
}

func stop(t *testing.T, n *Node) {
	t.Helper()
	n.Stop()
	if err := errors.Join(n.failed, n.Close()); err != nil {
		t.Fatal(err)
	}
}

// stopped makes a node that has run the notes app for a while and then stopped.
func stopped(t *testing.T) string {
	t.Helper()
	// Longer than the 108 bytes that the address of a socket may have.
	dir := filepath.Join(t.TempDir(), strings.Repeat("long", 30))
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, kernel); err != nil {
		t.Fatal(err)
	}
	n := start(t, dir)
	notes, err := BuildFile("../demo/Notes.earth")
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []Command{
		{Do: "install", Name: "one", Package: notes.Encode()},
		{Do: "install", Name: "two", Package: notes.Encode(), Grants: []string{"Timers", "Talk one"}},
		{Do: "set-budget", Number: 200_000_000},
		{Do: "remove", Name: "one"},
	} {
		if cmd.Do == "remove" { // so that a state from before this is saved too
			stop(t, n)
			n = start(t, dir)
		}
		if _, err := Send(dir, cmd); err != nil {
			t.Fatalf("%s: %v", cmd.Do, err)
		}
	}
	if _, err := Send(dir, Command{Do: "remove", Name: "one"}); err == nil {
		t.Error("removed an app twice")
	}
	stop(t, n)
	return dir
}

func TestReplayGivesTheSavedState(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	for _, plain := range []bool{false, true} {
		r, err := Replay(dir, plain)
		if err != nil {
			t.Fatal(err)
		}
		if !r.SnapshotMatch || r.SnapshotAt != r.Events {
			t.Errorf("the replay gave %+v", r)
		}
	}
}

// A crash can cut the last write anywhere. Whatever is left, the node must start
// with exactly the whole records.
func TestTornLog(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l, err := openLog(dir, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	records := [][]byte{[]byte("one"), []byte("two and more"), []byte("three")}
	if err := l.append(1, records); err != nil {
		t.Fatal(err)
	}
	l.file.Close()
	path := lastSegmentOf(t, dir)
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	read := func() (got []string, next, good int64, err error) {
		next, good, err = readLog(dir, 1, func(_ int64, data []byte) error {
			got = append(got, string(data))
			return nil
		})
		return
	}
	for cut := range len(whole) + 1 {
		for _, zeros := range []int{0, 1, 5000} {
			data := append(bytes.Clone(whole[:cut]), make([]byte, zeros)...)
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			want, size := 0, 0
			for _, r := range records {
				// Zeros after the cut may happen to be the bytes that were cut off.
				if size+len(r)+8 > len(data) || !bytes.HasPrefix(data, whole[:size+len(r)+8]) {
					break
				}
				want, size = want+1, size+len(r)+8
			}
			got, next, good, err := read()
			if err != nil || len(got) != want || next != int64(want+1) || good != int64(size) {
				t.Fatalf("cut at %d with %d zeros: got %q, next %d, good %d, %v", cut, zeros, got, next, good, err)
			}
			l, err := openLog(dir, next, good)
			if err != nil {
				t.Fatal(err)
			}
			if err := l.append(next, [][]byte{[]byte("after")}); err != nil {
				t.Fatal(err)
			}
			l.file.Close()
			if got, _, _, err := read(); err != nil || len(got) != want+1 || got[want] != "after" {
				t.Fatalf("after going on from a cut at %d: %q, %v", cut, got, err)
			}
		}
	}
	// Damage before the end is not a crash, so it must not pass in silence.
	for i := range len(records[0]) + 8 {
		data := bytes.Clone(whole)
		data[i] ^= 0x40
		os.WriteFile(path, data, 0o600)
		if got, _, _, err := read(); err == nil && len(got) > 0 {
			t.Errorf("a change to byte %d went unnoticed: %q", i, got)
		} else if err == nil && i >= 4 {
			t.Errorf("a change to byte %d lost every event in silence", i)
		}
	}
}

func lastSegmentOf(t *testing.T, dir string) string {
	t.Helper()
	starts, err := segments(dir)
	if err != nil {
		t.Fatal(err)
	}
	return segmentPath(dir, starts[len(starts)-1])
}

// Without its snapshot a node must rebuild the same state from the log.
func TestLostSnapshot(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	before, err := readSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "snapshot")); err != nil {
		t.Fatal(err)
	}
	n, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if hash, _ := n.m.hash(); hash != before.Hash || n.m.number != before.Number || n.m.cost != before.Cost {
		t.Errorf("the state is event %d, cost %d, not %+v", n.m.number, n.m.cost, before)
	}
}

func TestSweepKeepsWhatIsNeeded(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	deleted, err := Sweep(dir)
	if err != nil {
		t.Fatal(err)
	}
	if deleted == 0 {
		t.Error("the removed app and old states were still there")
	}
	if again, err := Sweep(dir); err != nil || again != 0 {
		t.Errorf("a second sweep deleted %d: %v", again, err)
	}
	n := start(t, dir)
	if _, err := Send(dir, Command{Do: "remove", Name: "two"}); err != nil {
		t.Errorf("after the sweep: %v", err)
	}
	stop(t, n)
	if r, err := Replay(dir, false); err != nil || !r.SnapshotMatch {
		t.Errorf("after the sweep, replay gave %+v: %v", r, err)
	}
}

func TestDamagedBoxIsNoticed(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	snap, err := readSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := openStore(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := s.get(snap.Hash)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Clone(data)
	data[len(data)/2] ^= 1
	if err := s.put(map[core.Hash][]byte{snap.Hash: data}); err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	if n, err := Open(dir, Options{}); err == nil {
		n.Close()
		t.Error("the node started from a damaged state")
	}
}

func TestOnlyOneProcess(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	n := start(t, dir)
	defer stop(t, n)
	if again, err := Open(dir, Options{}); err == nil {
		again.Close()
		t.Error("two nodes opened one folder")
	}
}

// The runtime writes JSON for browsers, and std/Json.earth for web requests. They
// must agree.
func TestJSONMatchesEarthling(t *testing.T) {
	t.Parallel()
	p, err := compiler.Compile("module T exposing (go)\n\ngo : Value -> String\ngo value =\n    Json.encode value\n")
	if err != nil {
		t.Fatal(err)
	}
	ev := &core.Evaluator{New: p.Boxes}
	f, err := ev.Open(p.Definitions["go"].Hash)
	if err != nil {
		t.Fatal(err)
	}
	text := func(s string) core.Value { return core.Tag(2, core.Bytes(s)) }
	custom := func(name string, vs ...core.Value) core.Value { return core.Tag(5, core.Bytes(name), listValue(vs...)) }
	for _, v := range []core.Value{
		core.Tag(0, core.Int(-42)),
		core.Tag(1, core.Bytes("\x00\xff\x10")),
		text("plain"), text("\"quotes\" \\ and\nlines\t\x01\x1f"), text("héllo 🌍 </script>"), text(""),
		core.Tag(3, listValue()), core.Tag(3, listValue(text("a"), core.Tag(0, core.Int(1)))),
		core.Tag(4, listValue()), core.Tag(4, listValue(core.Tag(0, core.Bytes("k\""), text("v")))),
		custom("True"), custom("False"), custom("Nothing"), custom("Just", text("x")), custom("Pair", text("x"), custom("Leaf")),
	} {
		out, _, err := ev.Apply(f, []core.Value{v}, 1_000_000)
		if err != nil {
			t.Fatalf("%s: %v", core.Show(v), err)
		}
		var r reader
		ours := r.message(v)
		if r.err != nil {
			t.Fatal(r.err)
		}
		a, _ := json.Marshal(ours)
		var x, y any
		if err := json.Unmarshal([]byte(out.(core.Bytes)), &x); err != nil {
			t.Errorf("Json.encode gave %q: %v", out, err)
			continue
		}
		json.Unmarshal(a, &y)
		b, _ := json.Marshal(x)
		c, _ := json.Marshal(y)
		if !slices.Equal(b, c) {
			t.Errorf("Json.encode gave %s, the runtime %s", b, c)
		}
	}
}

func FuzzValueFromJSON(f *testing.F) {
	f.Add([]byte(`{"a":[1,-2,null,true,"x"],"b":{}}`))
	f.Add([]byte(`"\ud800"`))
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := valueFromJSON(data)
		if err != nil {
			return
		}
		again, err := core.Decode(core.Encode(v))
		if err != nil || !bytes.Equal(core.Encode(again), core.Encode(v)) {
			t.Fatalf("%q does not survive being saved: %v", data, err)
		}
	})
}

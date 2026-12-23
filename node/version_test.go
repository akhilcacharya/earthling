package node

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

// A node from an older version goes on, and from then on a replay can be compared again.
func TestNodeFromAnOlderVersion(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	file := filepath.Join(dir, "version")
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	older := strings.Replace(string(good), fmt.Sprintf("core %d\n", core.Version), fmt.Sprintf("core %d\n", core.Version-1), 1)
	if err := os.WriteFile(file, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Replay(dir, false); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("core version %d", core.Version-1)) {
		t.Errorf("replaying the old node: %v", err)
	}
	// Its state is not one that this version would come to.
	snap, err := readSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap.Cost += 1000
	old := fmt.Sprintf("%x %d %d %d\n", snap.Hash, snap.Number, snap.Cost, snap.Time)
	if err := os.WriteFile(filepath.Join(dir, "snapshot"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(when string, atLeast int64) {
		t.Helper()
		r, err := Replay(dir, false)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if r.From != snap.Number || !r.SnapshotMatch || r.Events < atLeast || r.SnapshotAt != r.Events {
			t.Errorf("%s: %+v", when, r)
		}
	}
	n, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	n.Close()
	check("before any new event", snap.Number)
	n = start(t, dir)
	for range 2 {
		if _, err := Send(dir, Command{Do: "set-budget", Number: 100_000_000}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Send(dir, Command{Do: "remove", Name: "two"}); err != nil {
		t.Fatal(err)
	}
	stop(t, n)
	check("after some events", snap.Number+3)
	if deleted, err := Sweep(dir); err != nil || deleted == 0 {
		t.Errorf("a sweep deleted %d, %v", deleted, err)
	}
	check("after a sweep", snap.Number+3)

	// Without a snapshot this version runs every event itself.
	if err := os.Remove(filepath.Join(dir, "snapshot")); err != nil {
		t.Fatal(err)
	}
	if n, err = Open(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	n.Close()
	if r, err := Replay(dir, false); err != nil || r.From != 0 {
		t.Errorf("without a snapshot: %+v, %v", r, err)
	}
}

func TestNodeFromANewerVersion(t *testing.T) {
	t.Parallel()
	dir := stopped(t)
	file := filepath.Join(dir, "version")
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	now := fmt.Sprintf("core %d\ncontract %d\n", core.Version, contractVersion)
	for old, new := range map[string]string{
		now: fmt.Sprintf("core %d\ncontract %d\n", core.Version+1, contractVersion),
		"contract " + fmt.Sprint(contractVersion): "contract 99",
	} {
		if err := os.WriteFile(file, []byte(strings.Replace(string(good), old, new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		_, one := Open(dir, Options{})
		_, two := Replay(dir, false)
		_, three := Sweep(dir)
		for _, err := range []error{one, two, three} {
			if err == nil || !strings.Contains(err.Error(), "newer Earthling") {
				t.Errorf("%q: %v", new, err)
			}
		}
	}
	os.WriteFile(file, []byte("core"), 0o600)
	if _, err := Open(dir, Options{}); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("a damaged file: %v", err)
	}
	os.Remove(file)
	if _, err := Open(dir, Options{}); err == nil {
		t.Error("opened a node with no version file")
	}
}

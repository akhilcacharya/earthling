package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/akhilcacharya/earthling/core"
)

// contractVersion is the shape of events and effects in std/Driver.earth. New variants
// at the end of a type keep it, as an older machine still understands all the others.
const contractVersion = 1

// versions says what a node needs, and since when. Another core version may count work
// in another way, and then the same events no longer give the same state. So a replay
// starts from the state in which this version took over.
type versions struct {
	core, contract int
	base           snapshot // number 0 if that was the start
}

// readVersions gives version 1 for a node from before they were written down.
func readVersions(dir string) (*versions, error) {
	data, err := os.ReadFile(filepath.Join(dir, "version"))
	if errors.Is(err, os.ErrNotExist) {
		return &versions{core: 1, contract: 1}, nil
	}
	if err != nil {
		return nil, err
	}
	v := &versions{}
	var hash []byte
	b := &v.base
	if _, err := fmt.Sscanf(string(data), "core %d\ncontract %d\nsince %d %x %d %d\n", &v.core, &v.contract, &b.Number, &hash, &b.Cost, &b.Time); err != nil || len(hash) != len(b.Hash) {
		return nil, errors.New("the version file is damaged")
	}
	copy(b.Hash[:], hash)
	if v.core > core.Version || v.contract > contractVersion {
		return nil, fmt.Errorf("this node was last run by a newer Earthling. It needs core version %d and contract version %d, and this program has %d and %d", v.core, v.contract, core.Version, contractVersion)
	}
	return v, nil
}

func (v *versions) write(dir string) error {
	b := v.base
	return writeFile(filepath.Join(dir, "version"), fmt.Appendf(nil, "core %d\ncontract %d\nsince %d %x %d %d\n", v.core, v.contract, b.Number, b.Hash, b.Cost, b.Time))
}

// takeOver notes that this program runs the node from here on. from is the state it
// starts with, or nil if it has run every event itself.
func (v *versions) takeOver(dir string, from *snapshot) error {
	now := *v
	now.core, now.contract = core.Version, contractVersion
	if from == nil {
		now.base = snapshot{}
	} else if v.core != core.Version {
		now.base = *from
	}
	_, err := os.Stat(filepath.Join(dir, "version"))
	if now == *v && err == nil {
		return nil
	}
	*v = now
	return v.write(dir)
}

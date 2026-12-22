package node

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
	"github.com/akhilcacharya/earthling/std"
)

// Package is a compiled module in a box, with every box it needs.
type Package struct {
	Name   string
	Root   core.Hash
	Boxes  map[core.Hash][]byte
	Stamps map[string]string // of what it exposes; only set when just built
}

// BuildFile compiles a source file and what it imports from the same folder.
func BuildFile(path string) (*Package, error) {
	if filepath.Ext(path) != ".earth" {
		return nil, fmt.Errorf("%s: source files must end in .earth", path)
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	p, err := compiler.CompileWith(string(src), func(name string) (string, bool) {
		file := strings.ReplaceAll(name, ".", "/") + ".earth"
		// The name of the main file means nothing, so it may be that of a standard module.
		if _, isStd := std.Modules()[name]; isStd && file == filepath.Base(path) {
			return "", false
		}
		src, err := os.ReadFile(filepath.Join(filepath.Dir(path), file))
		if err == nil {
			files[file] = string(src)
		}
		return string(src), err == nil
	})
	if bad := (*compiler.Error)(nil); errors.As(err, &bad) && bad.File == "" {
		return nil, fmt.Errorf("%s:%w", path, err)
	} else if err != nil {
		return nil, err
	}
	all, clear := joinFiles(string(src), files)
	return newPackage(p, []byte(all), clear), nil
}

// BuildStd compiles a module that comes with Earthling, such as Kernel.
func BuildStd(name string) (*Package, error) {
	p, err := compiler.CompileStd(name)
	if err != nil {
		return nil, err
	}
	return newPackage(p, nil, false), nil
}

// newPackage puts what a program exposes in a package. With keep, the source goes in
// too, for giving the app to others. The name of that entry has a space, so nothing in
// a program can be called that.
func newPackage(p *compiler.Program, src []byte, keep bool) *Package {
	hash := core.HashOf(src)
	var exposed []core.Value
	for _, name := range slices.Sorted(maps.Keys(p.Exposed)) {
		exposed = append(exposed, core.Tag(0, core.Bytes(name), core.Bytes(p.Stamps[name]), p.Definitions[name]))
	}
	all := maps.Clone(p.Boxes)
	if keep {
		data := core.Encode(core.Bytes(src))
		all[core.HashOf(data)] = data
		exposed = append(exposed, core.Tag(0, core.Bytes("source text"), core.Bytes("source 1"), core.Box{Hash: core.HashOf(data)}))
	}
	root := core.Encode(core.Tag(0, listValue(exposed...), core.Bytes(p.Name), core.Bytes(hash[:])))
	out := &Package{Name: p.Name, Root: core.HashOf(root), Boxes: map[core.Hash][]byte{}, Stamps: p.Stamps}
	all[out.Root] = root
	if err := reach(out.Root, out.Boxes, func(h core.Hash) ([]byte, error) { return all[h], nil }); err != nil {
		panic(err) // the compiler made every box itself
	}
	return out
}

// reach adds a box and every box it leads to to found, reading them with load.
func reach(h core.Hash, found map[core.Hash][]byte, load func(core.Hash) ([]byte, error)) error {
	todo := []core.Hash{h}
	for len(todo) > 0 {
		h := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if _, ok := found[h]; ok {
			continue
		}
		data, err := load(h)
		if err != nil {
			return fmt.Errorf("box %x: %w", h, err)
		}
		if data == nil {
			continue
		}
		v, err := core.Decode(data)
		if err != nil {
			return fmt.Errorf("box %x: %w", h, err)
		}
		found[h] = data
		core.Refs(v, func(h core.Hash) { todo = append(todo, h) })
	}
	return nil
}

// Encode gives a package as a file: its root, then its boxes.
func (p *Package) Encode() []byte {
	fields := []core.Value{core.Bytes(p.Name), core.Box{Hash: p.Root}}
	return core.Encode(core.Tag(0, append(fields, attached(p.Boxes)...)...))
}

func attached(boxes map[core.Hash][]byte) []core.Value {
	hashes := slices.SortedFunc(maps.Keys(boxes), func(a, b core.Hash) int { return slices.Compare(a[:], b[:]) })
	var out []core.Value
	for _, h := range hashes {
		out = append(out, core.Bytes(boxes[h]))
	}
	return out
}

func detach(vs []core.Value) (map[core.Hash][]byte, error) {
	boxes := map[core.Hash][]byte{}
	for _, v := range vs {
		b, ok := v.(core.Bytes)
		if !ok {
			return nil, errors.New("an attached box is not bytes")
		}
		boxes[core.HashOf([]byte(b))] = []byte(b)
	}
	return boxes, nil
}

// DecodePackage reads what Encode wrote, checking that no box is missing.
func DecodePackage(data []byte) (*Package, error) {
	v, err := core.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("this is not a package: %w", err)
	}
	t, ok := v.(*core.Tagged)
	if !ok || len(t.Fields) < 2 {
		return nil, errors.New("this is not a package")
	}
	name, ok1 := t.Fields[0].(core.Bytes)
	root, ok2 := t.Fields[1].(core.Box)
	if !ok1 || !ok2 {
		return nil, errors.New("this is not a package")
	}
	all, err := detach(t.Fields[2:])
	if err != nil {
		return nil, err
	}
	p := &Package{Name: string(name), Root: root.Hash, Boxes: map[core.Hash][]byte{}}
	return p, reach(p.Root, p.Boxes, func(h core.Hash) ([]byte, error) {
		if all[h] == nil {
			return nil, errors.New("it is missing from the package")
		}
		return all[h], nil
	})
}

// LoadPackage reads a package file, or compiles a source file.
func LoadPackage(path string) (*Package, error) {
	if filepath.Ext(path) == ".earth" {
		return BuildFile(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, err := DecodePackage(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// sourceHash is that of the source that the package was built from, as the root has it.
func (p *Package) sourceHash() (h core.Hash) {
	v, err := core.Decode(p.Boxes[p.Root])
	if t, ok := v.(*core.Tagged); err == nil && ok && len(t.Fields) == 3 {
		b, _ := t.Fields[2].(core.Bytes)
		copy(h[:], b)
	}
	return h
}

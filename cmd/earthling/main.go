// Command earthling is the personal server. So far it can only work out a definition.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
)

func main() {
	if len(os.Args) != 4 || os.Args[1] != "eval" {
		fmt.Fprintln(os.Stderr, "usage: earthling eval <file.earth> <name>   show a definition's value and type")
		os.Exit(2)
	}
	if err := eval(os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func eval(path, name string) error {
	if filepath.Ext(path) != ".earth" {
		return fmt.Errorf("%s: source files must end in .earth", path)
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	p, err := compiler.Compile(string(src))
	if bad := (*compiler.Error)(nil); errors.As(err, &bad) {
		return fmt.Errorf("%s:%w", path, bad)
	} else if err != nil {
		return err
	}
	box, ok := p.Definitions[name]
	if !ok {
		return fmt.Errorf("%s does not define `%s`", path, name)
	}
	v, err := core.Decode(p.Boxes[box.Hash])
	if err != nil {
		return err
	}
	fmt.Println(core.Show(v), ":", p.Types[name])
	return nil
}

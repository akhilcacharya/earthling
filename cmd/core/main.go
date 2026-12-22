// Command core runs a hand-written core program and prints its result and cost.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/akhilcacharya/earthling/core"
	"github.com/akhilcacharya/earthling/coretext"
)

func main() {
	budget := flag.Int64("budget", 100_000_000, "cost at which to halt")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: core [-budget n] file   (use - for standard input)")
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *budget); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path string, budget int64) error {
	in := os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	src, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	e, err := coretext.Parse(string(src))
	if err != nil {
		return err
	}
	v, cost, err := new(core.Evaluator).Eval(e, budget)
	if err == nil {
		fmt.Println(core.Show(v))
	}
	fmt.Fprintln(os.Stderr, "cost:", cost)
	return err
}

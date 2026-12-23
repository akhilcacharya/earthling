// Command earthling is a personal server whose whole state is one saved value.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
	"github.com/akhilcacharya/earthling/node"
)

const usage = `usage:
  earthling init <dir>                     make a node
  earthling run <dir>                      run it
  earthling replay <dir>                   rebuild it from its log and compare hashes
  earthling sweep <dir>                    delete boxes nothing refers to; stop it first
  earthling repair <dir>                   cut a damaged log off before the damage

  earthling build <file.earth> <out.pkg>   compile a package
  earthling eval <file.earth> <name>       show the value and type of a definition

These need the node to be running. A package can also be a source file.
  earthling install <dir> <package>        install an app; see --name, --grant and --restore
  earthling upgrade <dir> <name> <package>
  earthling remove <dir> <name>            what it saved is kept
  earthling purge <dir> [name]             delete that; without a name, list it
  earthling replace-kernel <dir> [package] without a package, use the built-in kernel
  earthling set-budget <dir> <units>
  earthling status <dir>
  earthling link <dir>                     make a new link to sign in with
  earthling advance <dir> <seconds>        move a test clock on

Flags go after the command. For a list: earthling run --help
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	err := run(os.Args[1], os.Args[2:])
	switch {
	case errors.Is(err, errUsage):
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	case errors.Is(err, flag.ErrHelp):
		os.Exit(2)
	case err != nil:
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// beCareful ends this process if it takes too much time or memory. A node that starts
// a build has a limit on time too, but may be gone before the build is done. Ctrl-C in
// the window of the node comes here too, but is for the node, which ends the build.
func beCareful() {
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
	const most = 1 << 30
	debug.SetMemoryLimit(most / 2)
	debug.SetMaxStack(most / 4)
	giveUp := func(why string) {
		fmt.Fprintln(os.Stderr, why)
		os.Exit(1)
	}
	time.AfterFunc(20*time.Second, func() { giveUp("It took too long to build.") })
	go func() {
		held := []metrics.Sample{{Name: "/memory/classes/total:bytes"}}
		for range time.Tick(10 * time.Millisecond) {
			if metrics.Read(held); held[0].Value.Uint64() > most {
				giveUp("It took too much memory to build.")
			}
		}
	}()
}

var errUsage = errors.New("usage")

type list []string

func (l *list) String() string     { return strings.Join(*l, ", ") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

func run(command string, args []string) error {
	// Steps make many small values that soon die, so it pays to collect them seldom.
	debug.SetGCPercent(800)
	flags := flag.NewFlagSet("earthling "+command, flag.ContinueOnError)
	var opt node.Options
	var kernel, name string
	var grants list
	var console, careful, restore, plain bool
	switch command {
	case "build":
		flags.BoolVar(&careful, "careful", false, "give up if it takes much time or memory, as when the source is a stranger's")
	case "init":
		flags.StringVar(&kernel, "kernel", "", "boot package to use in place of the built-in kernel")
	case "run":
		flags.StringVar(&opt.Web, "web", "127.0.0.1:8080", "address to serve browsers on")
		flags.StringVar(&opt.Peers, "peers", "", "address to hear from peers on, such as :7000")
		flags.IntVar(&opt.BoxCache, "box-cache", 512<<20, "most bytes of boxes to keep in memory")
		flags.BoolVar(&opt.TestClock, "test-clock", false, "keep time still until earthling advance")
		flags.BoolVar(&console, "console", false, "pass lines typed here to the app with the Console grant")
	case "replay":
		flags.BoolVar(&plain, "plain", false, "use the simple evaluator, to check the fast one against it")
	case "install":
		flags.StringVar(&name, "name", "", "name for the app, if not that of its module")
		flags.Var(&grants, "grant", `something the app may do, such as Timers or "WebFetch localhost"; repeat for more`)
		flags.BoolVar(&restore, "restore", false, "carry on with what a removed app of this name had saved")
	}
	// Allow flags after the other arguments too.
	var rest []string
	for len(args) > 0 {
		if err := flags.Parse(args); err != nil {
			return err
		}
		args = flags.Args()
		if len(args) > 0 {
			rest = append(rest, args[0])
			args = args[1:]
		}
	}
	need := func(least, most int) error {
		if len(rest) < least || len(rest) > most {
			return errUsage
		}
		return nil
	}
	send := func(cmd node.Command, pkg string) error {
		if cmd.Do == "install" || cmd.Do == "restore" || cmd.Do == "upgrade" {
			p, err := node.LoadPackage(pkg)
			if err != nil {
				return err
			}
			cmd.Package = p.Encode()
			if cmd.Name == "" {
				cmd.Name = strings.ToLower(p.Name)
			}
		}
		r, err := node.Send(rest[0], cmd)
		if err != nil {
			return err
		}
		if s := r.Status; s != nil {
			fmt.Printf("event     %d\nhash      %s\ncost      %d\nbox cache %d bytes\nweb       %s\npeers     %s\n",
				s.Event, s.Hash, s.Cost, s.BoxCache, s.Web, s.Peers)
			return nil
		}
		fmt.Println(r.Text)
		return nil
	}
	number := func(s string) (int64, error) {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%q is not a number", s)
		}
		return n, nil
	}

	switch command {
	case "init":
		if err := need(1, 1); err != nil {
			return err
		}
		boot, err := load(kernel)
		if err != nil {
			return err
		}
		if err := node.Init(rest[0], boot); err != nil {
			return err
		}
		fmt.Println("Made a node in " + rest[0])
		return nil
	case "run":
		if err := need(1, 1); err != nil {
			return err
		}
		debug.SetMemoryLimit(int64(opt.BoxCache) + 160<<20)
		opt.Out = os.Stdout
		opt.Log = log.New(os.Stderr, "", log.LstdFlags)
		if console {
			opt.Console = os.Stdin
		}
		n, err := node.Open(rest[0], opt)
		if err != nil {
			return err
		}
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-stop
			n.Stop()
		}()
		return errors.Join(n.Run(), n.Close())
	case "replay":
		if err := need(1, 1); err != nil {
			return err
		}
		r, err := node.Replay(rest[0], plain)
		if err != nil {
			return err
		}
		fmt.Printf("event %d\nhash  %x\ncost  %d\n", r.Events, r.Hash, r.Cost)
		if r.From > 0 {
			fmt.Printf("started from event %d, where core version %d took over\n", r.From, core.Version)
		}
		if r.SnapshotAt > 0 {
			if !r.SnapshotMatch {
				return fmt.Errorf("the state after event %d is not the one the node saved", r.SnapshotAt)
			}
			fmt.Printf("matches the snapshot at event %d\n", r.SnapshotAt)
		}
		return nil
	case "sweep":
		if err := need(1, 1); err != nil {
			return err
		}
		deleted, err := node.Sweep(rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("Deleted %d boxes.\n", deleted)
		return nil
	case "repair":
		if err := need(1, 1); err != nil {
			return err
		}
		last, cut, err := node.Repair(rest[0])
		if err != nil {
			return err
		}
		if cut == 0 {
			fmt.Printf("There is no damage. The last event is %d.\n", last)
		} else {
			fmt.Printf("Cut %d bytes off the log. The last event is now %d. What was cut is in %s, in files that end in .cut.\n", cut, last, filepath.Join(rest[0], "log"))
		}
		return nil
	case "build":
		if err := need(2, 2); err != nil {
			return err
		}
		if careful {
			beCareful()
		}
		p, err := node.BuildFile(rest[0])
		if err != nil {
			return err
		}
		return os.WriteFile(rest[1], p.Encode(), 0o644)
	case "eval":
		if err := need(2, 2); err != nil {
			return err
		}
		return eval(rest[0], rest[1])
	case "install":
		if err := need(2, 2); err != nil {
			return err
		}
		if restore {
			command = "restore"
		}
		return send(node.Command{Do: command, Name: name, Grants: grants}, rest[1])
	case "upgrade":
		if err := need(3, 3); err != nil {
			return err
		}
		return send(node.Command{Do: command, Name: rest[1]}, rest[2])
	case "remove":
		if err := need(2, 2); err != nil {
			return err
		}
		return send(node.Command{Do: command, Name: rest[1]}, "")
	case "purge":
		if err := need(1, 2); err != nil {
			return err
		}
		if len(rest) == 1 {
			rest = append(rest, "")
		} else if rest[1] == "" {
			return errUsage
		}
		return send(node.Command{Do: command, Name: rest[1]}, "")
	case "replace-kernel":
		if err := need(1, 2); err != nil {
			return err
		}
		path := ""
		if len(rest) == 2 {
			path = rest[1]
		}
		p, err := load(path)
		if err != nil {
			return err
		}
		return send(node.Command{Do: command, Package: p.Encode()}, "")
	case "set-budget", "advance":
		if err := need(2, 2); err != nil {
			return err
		}
		n, err := number(rest[1])
		if err != nil {
			return err
		}
		if command == "advance" {
			n *= 1000
		}
		return send(node.Command{Do: command, Number: n}, "")
	case "status", "link":
		if err := need(1, 1); err != nil {
			return err
		}
		return send(node.Command{Do: command}, "")
	}
	return errUsage
}

// load reads a kernel package, or builds the one that comes with Earthling.
func load(path string) (*node.Package, error) {
	if path == "" {
		return node.BuildStd("Kernel")
	}
	return node.LoadPackage(path)
}

func eval(path, name string) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	p, err := compiler.CompileWith(string(src), func(module string) (string, bool) {
		src, err := os.ReadFile(filepath.Join(filepath.Dir(path), strings.ReplaceAll(module, ".", "/")+".earth"))
		return string(src), err == nil
	})
	if bad := (*compiler.Error)(nil); errors.As(err, &bad) && bad.File == "" {
		return fmt.Errorf("%s:%w", path, err)
	} else if err != nil {
		return err
	}
	box, found := p.Definitions[name]
	if !found {
		return fmt.Errorf("%s does not define `%s`", path, name)
	}
	v, err := core.Decode(p.Boxes[box.Hash])
	if err != nil {
		return err
	}
	fmt.Println(core.Show(v), ":", p.Types[name])
	return nil
}

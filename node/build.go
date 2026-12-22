package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/akhilcacharya/earthling/core"
)

const (
	buildLimit = 10 * time.Second
	maxSource  = 40_000 // as longestSource in std/App.earth
	maxBuilt   = 8 << 20
)

// turningMarks are characters that nobody sees, but that turn around the order of those
// beside them. With these the owner could read something else than what runs.
const turningMarks = "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069"

// build compiles an app that someone gave. What comes out goes in the log, so a replay
// has no need to do it again.
func (n *Node) build(id int64, source string) {
	p, err := n.compile(source)
	select {
	case <-n.quit:
		return // it may have been cut short, and is done again at the next start
	default:
	}
	if err != nil {
		n.submit(body(bodyBuildDone, core.Int(id), bad(core.Bytes(clean(err.Error())))))
		return
	}
	n.submitInput(input{body: body(bodyBuildDone, core.Int(id), ok(core.Box{Hash: p.Root})), boxes: p.Boxes})
}

// beginning keeps the first of what is written to it. An error may name a type that
// takes megabytes to write.
type beginning []byte

func (b *beginning) Write(p []byte) (int, error) {
	*b = append(*b, p[:min(len(p), 4000-len(*b))]...)
	return len(p), nil
}

// place is where an error is, as the compiler writes it.
var place = regexp.MustCompile(`^(\d+):(\d+): `)

// compile runs the compiler in a process of its own, in an empty folder. The source is
// a stranger's, and may be made to take for ever or all memory.
func (n *Node) compile(source string) (*Package, error) {
	if len(source) > maxSource {
		return nil, errors.New("Its source is too long.")
	}
	if strings.ContainsAny(source, turningMarks) {
		return nil, errors.New("Its source has hidden marks that make text read in another order than it runs.")
	}
	failed := func(err error) (*Package, error) {
		n.opt.Log.Printf("building an app: %v", err)
		return nil, errors.New("This node could not start the build.")
	}
	program := n.opt.Program
	if program == "" {
		var err error
		if program, err = os.Executable(); err != nil {
			return failed(err)
		}
	}
	dir, err := os.MkdirTemp("", "earthling-build")
	if err != nil {
		return failed(err)
	}
	defer os.RemoveAll(dir)
	// No module can be called App, so the source cannot import itself.
	in, out := filepath.Join(dir, "App.earth"), filepath.Join(dir, "app.pkg")
	if err := os.WriteFile(in, []byte(source), 0o600); err != nil {
		return failed(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), n.buildLimit)
	defer cancel()
	go func() {
		select {
		case <-n.quit:
			cancel()
		case <-ctx.Done():
		}
	}()
	var said beginning
	cmd := exec.CommandContext(ctx, program, "build", "--careful", in, out)
	cmd.Dir, cmd.Stderr, cmd.WaitDelay = dir, &said, time.Second
	err = cmd.Run()
	exit := (*exec.ExitError)(nil)
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("It took more than %v to build.", n.buildLimit)
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		words := strings.TrimSpace(strings.TrimPrefix(string(said), in+":"))
		return nil, errors.New(place.ReplaceAllString(words, "Line $1, column $2: "))
	case errors.As(err, &exit):
		return nil, errors.New("The compiler could not finish with it.")
	case err != nil:
		return failed(err)
	}
	if info, err := os.Stat(out); err != nil {
		return failed(err)
	} else if info.Size() > maxBuilt {
		return nil, errors.New("It is too large once built.")
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return failed(err)
	}
	p, err := DecodePackage(data)
	if err != nil {
		return failed(err)
	}
	return p, nil
}

package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/akhilcacharya/earthling/node"
)

var binary string

func TestMain(m *testing.M) {
	if binary = os.Getenv("EARTHLING_BINARY"); binary != "" {
		os.Exit(m.Run()) // the test of real networks has started us again
	}
	dir, err := os.MkdirTemp("", "earthling")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "earthling")
	out, err := exec.Command("go", "build", "-o", binary, "../cmd/earthling").CombinedOutput()
	if err != nil {
		fmt.Printf("%s", out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// server is a node running in a process of its own.
type server struct {
	t      *testing.T
	dir    string
	args   []string
	cmd    *exec.Cmd
	out    *os.File
	status *node.Status

	host  *host        // where it runs, if not here
	local *http.Client // for talking to its page
}

func newServer(t *testing.T, name string, args ...string) *server {
	t.Helper()
	s := &server{t: t, dir: filepath.Join(t.TempDir(), name), args: args, local: http.DefaultClient}
	s.do("init", s.dir)
	return s
}

func command(args ...string) (string, error) {
	out, err := exec.Command(binary, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// do runs an earthling command that must succeed.
func (s *server) do(args ...string) string {
	s.t.Helper()
	out, err := command(args...)
	if err != nil {
		s.t.Fatalf("earthling %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (s *server) start() {
	s.t.Helper()
	var err error
	if s.out, err = os.OpenFile(s.dir+".out", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		s.t.Fatal(err)
	}
	args := append([]string{"run", s.dir, "--web", "127.0.0.1:0"}, s.args...)
	if s.host == nil {
		s.cmd = exec.Command(binary, append(args, "--test-clock")...)
	} else {
		s.cmd = s.host.command(binary, args...)
	}
	s.cmd.Stdout, s.cmd.Stderr = s.out, s.out
	if err := s.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	cmd := s.cmd
	s.t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	wait(s.t, 60*time.Second, "the node to start", func() bool {
		r, err := node.Send(s.dir, node.Command{Do: "status"})
		if err != nil {
			return false
		}
		s.status = r.Status
		return true
	})
}

func (s *server) kill() {
	s.cmd.Process.Kill()
	s.cmd.Wait()
}

func (s *server) stop() {
	s.t.Helper()
	s.cmd.Process.Signal(syscall.SIGTERM)
	if err := s.cmd.Wait(); err != nil {
		s.t.Fatalf("the node stopped badly: %v\n%s", err, s.log())
	}
}

func (s *server) log() string {
	b, _ := os.ReadFile(s.dir + ".out")
	return string(b)
}

func (s *server) now() *node.Status {
	s.t.Helper()
	r, err := node.Send(s.dir, node.Command{Do: "status"})
	if err != nil {
		s.t.Fatalf("%v\n%s", err, s.log())
	}
	return r.Status
}

// settled is now, once no more packets are on their way to change it.
func (s *server) settled() *node.Status {
	s.t.Helper()
	last := s.now()
	for range 50 {
		time.Sleep(300 * time.Millisecond)
		next := s.now()
		if next.Event == last.Event {
			return next
		}
		last = next
	}
	return last
}

func (s *server) advance(seconds int) { s.t.Helper(); s.do("advance", s.dir, fmt.Sprint(seconds)) }

// memory is the most the process has held, in bytes.
func (s *server) memory() int64 {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", s.cmd.Process.Pid))
	for line := range strings.Lines(string(b)) {
		var kb int64
		if n, _ := fmt.Sscanf(line, "VmHWM: %d kB", &kb); n == 1 {
			return kb << 10
		}
	}
	return 0
}

// copy copies the node's folder as it is now, without stopping the node.
func (s *server) copy() string {
	s.t.Helper()
	to := filepath.Join(s.t.TempDir(), "copy")
	if err := os.CopyFS(to, onlyFiles{os.DirFS(s.dir)}); err != nil {
		s.t.Fatal(err)
	}
	return to
}

// onlyFiles leaves out the store, which a replay does not read, and the socket.
type onlyFiles struct{ fs.FS }

func (f onlyFiles) ReadDir(name string) ([]fs.DirEntry, error) {
	es, err := fs.ReadDir(f.FS, name)
	return slices.DeleteFunc(es, func(e fs.DirEntry) bool {
		return e.Name() == "store.db" || !e.IsDir() && !e.Type().IsRegular()
	}), err
}

// sameAfterReplay says how the state that the log alone gives differs from the one
// a live node had.
func sameAfterReplay(dir string, live *node.Status) error {
	out, err := command("replay", dir)
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	want := fmt.Sprintf("event %d\nhash  %s\ncost  %d", live.Event, live.Hash, live.Cost)
	if out != want && !strings.HasPrefix(out, want+"\n") {
		return fmt.Errorf("replay gave\n%s\nbut the live node had\n%s", out, want)
	}
	return nil
}

func (s *server) get(path string) string {
	s.t.Helper()
	r, err := s.local.Get("http://" + s.status.Web + path)
	if err != nil {
		s.t.Fatal(err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil || r.StatusCode != 200 {
		s.t.Fatalf("%s: status %d, %v: %.300s", path, r.StatusCode, err, b)
	}
	return string(b)
}

type entry struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Text   string `json:"text"`
	At     int64  `json:"at"`
	Pinned *bool  `json:"pinned"`
}

func (s *server) entries(path string) []entry {
	s.t.Helper()
	var es []entry
	body := s.get("/apps/guestbook/entries" + path)
	if err := json.Unmarshal([]byte(body), &es); err != nil {
		s.t.Fatalf("%v in %.300s", err, body)
	}
	return es
}

// screen is a message with the state of one app.
type screen struct {
	App      string
	Version  int64
	Failures int64
	View     *element
	Stale    *int64
	Notices  []string
	Apps     []string
}

type element struct {
	Text     string
	Tag      string
	Attrs    map[string]string
	On       []string
	Children []*element
	path     []int // which child of the screen this is, and of that and so on
}

// place notes where e and its parts are.
func (e *element) place(path []int) {
	e.path = path
	for i, c := range e.Children {
		c.place(append(slices.Clip(path), i))
	}
}

// event is a message that something happened to e.
func (e *element) event(app string, version int64, kind, value string) map[string]any {
	return map[string]any{"app": app, "version": version, "path": e.path, "on": kind, "value": value}
}

func (e *element) UnmarshalJSON(b []byte) error {
	if b[0] == '"' {
		return json.Unmarshal(b, &e.Text)
	}
	type plain element
	return json.Unmarshal(b, (*plain)(e))
}

func (e *element) words() string {
	if e == nil {
		return ""
	}
	out := e.Text
	for _, c := range e.Children {
		out += c.words()
	}
	return out
}

func (e *element) find(ok func(*element) bool) *element {
	if e == nil || ok(e) {
		return e
	}
	for _, c := range e.Children {
		if f := c.find(ok); f != nil {
			return f
		}
	}
	return nil
}

// browser does what the page does: watches one app, and clicks and types in it.
type browser struct {
	s    *server
	conn *websocket.Conn
	apps []string
	screen
	noticed []string
}

func (s *server) browse(app string) *browser {
	s.t.Helper()
	b := s.connect()
	b.write(map[string]any{"open": app})
	b.until("the first view of "+app, func() bool { return b.View != nil })
	return b
}

// connect signs in and opens the socket.
func (s *server) connect() *browser {
	s.t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Transport: s.local.Transport}
	r, err := client.Get(s.do("link", s.dir))
	if err != nil {
		s.t.Fatal(err)
	}
	page, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || !strings.Contains(string(page), "<html") {
		s.t.Fatalf("the login link gave status %d", r.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws://"+s.status.Web+"/socket", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		s.t.Fatal(err)
	}
	conn.SetReadLimit(1 << 24)
	b := &browser{s: s, conn: conn}
	s.t.Cleanup(func() { conn.CloseNow() })
	return b
}

func (b *browser) write(v any) error {
	data, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return b.conn.Write(ctx, websocket.MessageText, data)
}

// read takes in one message.
func (b *browser) read() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, data, err := b.conn.Read(ctx)
	if err != nil {
		return err
	}
	var m screen
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if m.App == "" {
		b.apps = m.Apps
		return nil
	}
	if m.View == nil {
		m.View = b.View
	} else {
		m.View.place([]int{})
	}
	b.screen = m
	b.noticed = append(b.noticed, m.Notices...)
	return nil
}

// until reads until something holds.
func (b *browser) until(what string, ok func() bool) {
	b.s.t.Helper()
	for !ok() {
		if err := b.read(); err != nil {
			b.s.t.Fatalf("waiting for %s: %v\nthe screen says: %.500s\n%s", what, err, b.View.words(), b.s.log())
		}
	}
}

func (b *browser) listener(kind, label string) *element {
	b.s.t.Helper()
	e := b.View.find(func(e *element) bool {
		return slices.Contains(e.On, kind) && (e.Attrs["placeholder"] == label || e.words() == label)
	})
	if e == nil {
		b.s.t.Fatalf("there is no %q to %s in: %.500s", label, kind, b.View.words())
	}
	return e
}

// settle reads everything the node has sent so far, and says whether it called the
// event sent for a version stale. It asks for an answer that can be told apart from
// all others, by sending an event for a version that never was.
func (b *browser) settle(version int64) (stale bool) {
	b.s.t.Helper()
	b.write((&element{path: []int{}}).event(b.App, -1, "click", ""))
	b.Stale = nil
	b.until("an answer", func() bool {
		if b.Stale != nil && *b.Stale == version {
			stale = true
		}
		return b.Stale != nil && *b.Stale == -1
	})
	return stale
}

// act sends one event and waits for the app to have handled it. The app may have
// moved on since we last heard, for instance because of a web request. The node
// then drops the event, and we send it again as the page does.
func (b *browser) act(kind, label, value string) {
	b.s.t.Helper()
	for {
		version := b.Version
		b.write(b.listener(kind, label).event(b.App, version, kind, value))
		if !b.settle(version) {
			return
		}
	}
}

func (b *browser) click(label string)      { b.s.t.Helper(); b.act("click", label, "") }
func (b *browser) typ(label, value string) { b.s.t.Helper(); b.act("input", label, value) }

// signAll signs once for each text. It sends many events ahead of the answers, as
// the versions they lead to are known. It gives how many signatures the node
// acknowledged, which are fewer than asked only if the connection broke.
func (b *browser) signAll(texts []string) (acknowledged int, err error) {
	b.s.t.Helper()
	field, sign := b.listener("input", "Say something"), b.listener("click", "Sign")
	b.settle(-1)
	first := b.Version
	const ahead = 60
	sent := int64(0)
	for sent < int64(2*len(texts)) || b.Version-first < sent {
		if sent < int64(2*len(texts)) && sent-(b.Version-first) < ahead {
			m := field.event(b.App, first+sent, "input", texts[sent/2])
			if sent%2 == 1 {
				m = sign.event(b.App, first+sent, "click", "")
			}
			if err := b.write(m); err != nil {
				return int(b.Version-first) / 2, err
			}
			sent++
			continue
		}
		if err := b.read(); err != nil {
			return int(b.Version-first) / 2, err
		}
		if b.Stale != nil && *b.Stale >= 0 {
			b.s.t.Fatalf("the node called version %d stale at version %d", *b.Stale, b.Version)
		}
	}
	return len(texts), nil
}

func wait(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	for start := time.Now(); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Since(start) > limit {
			t.Fatalf("gave up waiting for %s", what)
		}
	}
}

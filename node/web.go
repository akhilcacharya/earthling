package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/akhilcacharya/earthling/core"
)

//go:embed page
var pageFiles embed.FS

const (
	cookieName  = "earthling"
	maxBody     = 1 << 20
	answerLimit = 30 * time.Second

	// For web requests to apps, which anyone may send and which all go in the log.
	maxAppBody        = 64 << 10
	maxAddress        = 4 << 10 // working through one takes the kernel a while
	maxHeaders        = 32 << 10
	requestsPerSource = 30 // each second
	requestsInAll     = 60

	mostConnections = 400
)

// web serves the page to the owner, sockets for its screens, and web requests
// for apps.
type web struct {
	n        *Node
	listener net.Listener
	server   *http.Server

	mu       sync.Mutex
	nextID   int64
	waiting  map[int64]chan webResponse
	sockets  map[int64]*socket
	token    string // the link that has not been used yet
	sessions map[string]bool
	limit    limiter
}

type socket struct {
	conn  *websocket.Conn
	out   chan []byte
	views map[string][]byte // the last view of each app sent
	close context.CancelFunc
}

func secret() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func newWeb(n *Node, address string) (*web, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	// Ids from before a restart must never be mistaken for new ones.
	w := &web{n: n, listener: listener, nextID: time.Now().UnixMicro(), waiting: map[int64]chan webResponse{},
		sockets: map[int64]*socket{}, sessions: readSessions(n.dir), limit: limiter{perSource: requestsPerSource, inAll: requestsInAll}}
	page, err := fs.Sub(pageFiles, "page")
	if err != nil {
		return nil, err
	}
	files := http.FileServerFS(page)
	mux := http.NewServeMux()
	mux.HandleFunc("/apps/", w.app)
	mux.HandleFunc("GET /login", w.login)
	mux.HandleFunc("GET /socket", w.owner(w.socket))
	mux.HandleFunc("/", w.owner(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Security-Policy", "default-src 'self'; font-src 'self' data:; img-src 'none'; frame-ancestors 'none'")
		files.ServeHTTP(rw, r)
	}))
	// None of these limits are for a socket, which leaves the server's care.
	w.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30*time.Second + answerLimit, IdleTimeout: time.Minute, MaxHeaderBytes: maxHeaders}
	go w.server.Serve(&limitedListener{listener, make(chan struct{}, mostConnections)})
	fmt.Fprintf(n.opt.Out, "Open this link to sign in. It works once: %s\n", w.link())
	return w, nil
}

// limitedListener takes no more connections while there are many already. Each one
// costs memory and an open file, and anyone may make them.
type limitedListener struct {
	net.Listener
	open chan struct{}
}

type limitedConn struct {
	net.Conn
	once *sync.Once
	open chan struct{}
}

func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.open <- struct{}{}:
			return limitedConn{conn, new(sync.Once), l.open}, nil
		default:
			conn.Close()
		}
	}
}

func (c limitedConn) Close() error {
	c.once.Do(func() { <-c.open })
	return c.Conn.Close()
}

// link makes a new link to sign in with, replacing any unused one.
func (w *web) link() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.token = secret()
	host := w.listener.Addr().String()
	if name, port, err := net.SplitHostPort(host); err == nil && net.ParseIP(name).IsUnspecified() {
		host = "localhost:" + port
	}
	return "http://" + host + "/login?token=" + w.token
}

func (w *web) login(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	given := r.URL.Query().Get("token")
	good := w.token != "" && subtle.ConstantTimeCompare([]byte(given), []byte(w.token)) == 1
	session := secret()
	var err error
	if good {
		w.token = ""
		w.sessions[sessionHash(session)] = true
		err = writeSessions(w.n.dir, w.sessions)
	}
	w.mu.Unlock()
	if err != nil {
		w.n.opt.Log.Printf("this sign-in will not outlive a restart: %v", err)
	}
	if !good {
		http.Error(rw, "This link has been used or replaced. Run earthling link for a new one.", http.StatusForbidden)
		return
	}
	http.SetCookie(rw, &http.Cookie{Name: w.cookie(), Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600})
	http.Redirect(rw, r, "/", http.StatusSeeOther)
}

// cookie is the name of our cookie. Browsers share cookies between ports, so nodes on
// one machine need names of their own.
func (w *web) cookie() string {
	_, port, _ := net.SplitHostPort(w.listener.Addr().String())
	return cookieName + "-" + port
}

// Signed-in browsers stay so when the node restarts. Only hashes are kept, so that
// reading the file does not let anyone in.
func sessionHash(session string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(session))) }

func readSessions(dir string) map[string]bool {
	out := map[string]bool{}
	data, _ := os.ReadFile(filepath.Join(dir, "sessions"))
	for _, line := range strings.Fields(string(data)) {
		out[line] = true
	}
	return out
}

func writeSessions(dir string, sessions map[string]bool) error {
	lines := slices.Sorted(maps.Keys(sessions))
	return writeFile(filepath.Join(dir, "sessions"), []byte(strings.Join(lines, "\n")+"\n"))
}

func (w *web) owner(f http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(w.cookie())
		w.mu.Lock()
		good := err == nil && w.sessions[sessionHash(c.Value)]
		w.mu.Unlock()
		if !good {
			http.Error(rw, "Sign in with the link that earthling run printed.", http.StatusForbidden)
			return
		}
		f(rw, r)
	}
}

func (w *web) id() int64 {
	w.nextID++
	return w.nextID
}

func headersOf(h http.Header) []header {
	var out []header
	for _, name := range slices.Sorted(maps.Keys(h)) {
		for _, value := range h[name] {
			out = append(out, header{name, value})
		}
	}
	return out
}

// app passes a request to the machine and waits for the answer.
func (w *web) app(rw http.ResponseWriter, r *http.Request) {
	// Anyone may ask, and every request is written to the log.
	from, _ := netip.ParseAddrPort(r.RemoteAddr)
	w.mu.Lock()
	allowed := w.limit.allow(from.Addr().Unmap(), time.Now(), 0)
	w.mu.Unlock()
	if !allowed {
		rw.Header().Set("Retry-After", "1")
		http.Error(rw, "Too many requests. Try again in a moment.", http.StatusTooManyRequests)
		return
	}
	if len(r.URL.RequestURI()) > maxAddress {
		http.Error(rw, "This address is too long.", http.StatusRequestURITooLong)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, maxAppBody))
	if err != nil {
		http.Error(rw, "This request is too large.", http.StatusRequestEntityTooLarge)
		return
	}
	headers := r.Header.Clone()
	headers.Del("Cookie") // the owner's session is no business of an app
	answer := make(chan webResponse, 1)
	w.mu.Lock()
	id := w.id()
	w.waiting[id] = answer
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.waiting, id)
		w.mu.Unlock()
	}()
	req := webRequest{r.Method, r.URL.RequestURI(), headersOf(headers), string(data)}
	w.n.submit(body(bodyWebRequest, core.Int(id), req.value()))
	send := func(resp webResponse) {
		for _, h := range resp.headers {
			if !strings.EqualFold(h.name, "Set-Cookie") {
				rw.Header().Add(h.name, h.value)
			}
		}
		// App pages share an address with the owner's page, so keep them from
		// acting as the owner.
		rw.Header().Set("Content-Security-Policy", "sandbox allow-forms")
		rw.Header().Set("X-Content-Type-Options", "nosniff")
		if resp.status < 200 || resp.status > 599 {
			resp.status = 500
		}
		rw.WriteHeader(resp.status)
		io.WriteString(rw, resp.text)
	}
	select {
	case resp := <-answer:
		send(resp)
	case <-time.After(answerLimit):
		http.Error(rw, "The app did not answer.", http.StatusGatewayTimeout)
	case <-r.Context().Done():
	case <-w.n.quit:
		select {
		case resp := <-answer:
			send(resp)
		default:
			http.Error(rw, "This node is stopping. What you sent may not have been saved.", http.StatusServiceUnavailable)
		}
	}
}

func (w *web) respond(id int64, resp webResponse) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if answer := w.waiting[id]; answer != nil {
		delete(w.waiting, id)
		answer <- resp
	}
}

func (w *web) socket(rw http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(rw, r, nil) // refuses other origins
	if err != nil {
		return
	}
	conn.SetReadLimit(maxBody)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &socket{conn: conn, out: make(chan []byte, 256), views: map[string][]byte{}, close: cancel}
	w.mu.Lock()
	id := w.id()
	w.sockets[id] = s
	w.mu.Unlock()
	w.n.submit(body(bodySocketOpened, core.Int(id)))
	go func() {
		for {
			select {
			case data := <-s.out:
				if conn.Write(ctx, websocket.MessageText, data) != nil {
					cancel()
					return
				}
			case <-ctx.Done():
				conn.Close(websocket.StatusGoingAway, "")
				return
			}
		}
	}()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		v, err := valueFromJSON(data)
		if err != nil {
			break
		}
		w.n.submit(body(bodySocketMessage, core.Int(id), v))
	}
	w.mu.Lock()
	delete(w.sockets, id)
	w.mu.Unlock()
	w.n.submit(body(bodySocketClosed, core.Int(id)))
}

// send writes to a socket. A view the browser already has is left out, though it
// still hears of the new version.
func (w *web) send(id int64, message any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sockets[id]
	if s == nil {
		return
	}
	if m, isRecord := message.(map[string]any); isRecord {
		if _, isMenu := m["apps"]; isMenu {
			clear(s.views) // the browser may drop its view when the menu changes
		}
		if name, isScreen := m["app"].(string); isScreen {
			view, err := json.Marshal(m["view"])
			if err != nil {
				return
			}
			if bytes.Equal(s.views[name], view) {
				delete(m, "view")
			} else {
				s.views = map[string][]byte{name: view}
			}
		}
	}
	data, err := json.Marshal(message)
	if err != nil {
		return
	}
	select {
	case s.out <- data:
	default:
		s.close() // it is not keeping up; the browser will connect again
	}
}

func (w *web) closeSocket(id int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := w.sockets[id]; s != nil {
		s.close()
	}
}

func (w *web) stop() {
	w.mu.Lock()
	for _, s := range w.sockets {
		s.close()
	}
	w.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if w.server.Shutdown(ctx) != nil {
		w.server.Close()
	}
}

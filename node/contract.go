package node

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/akhilcacharya/earthling/core"
)

// This file is the Go side of std/Driver.earth and the types it uses. Variants
// have tags in the order they are written there, and records have their fields in
// order of name.

const (
	bodyCreated = iota
	bodyBooted
	bodyTimerFired
	bodyWebRequest
	bodySocketOpened
	bodySocketMessage
	bodySocketClosed
	bodyFetchDone
	bodyPeerBytes
	bodyConsoleLine
	bodyCommanded
	bodyBuildDone
)

const (
	effectSetTimer = iota
	effectCancelTimer
	effectWebResponse
	effectSocketSend
	effectSocketClose
	effectFetch
	effectSendBytes
	effectPrint
	effectCommandDone
	effectBuild
)

func body(tag uint32, fields ...core.Value) core.Value { return core.Tag(tag, fields...) }

func eventValue(number, time int64, random []byte, body core.Value) core.Value {
	return core.Tag(0, body, core.Int(number), core.Bytes(random), core.Int(time))
}

func listValue(items ...core.Value) core.Value {
	list := core.Tag(0)
	for _, item := range slices.Backward(items) {
		list = core.Tag(1, item, list)
	}
	return list
}

func ok(v core.Value) core.Value  { return core.Tag(0, v) }
func bad(v core.Value) core.Value { return core.Tag(1, v) }

type header struct{ name, value string }

func headersValue(hs []header) core.Value {
	var items []core.Value
	for _, h := range hs {
		items = append(items, core.Tag(0, core.Bytes(clean(h.name)), core.Bytes(clean(h.value))))
	}
	return listValue(items...)
}

type webRequest struct {
	method, url string
	headers     []header
	body        string
}

func (r webRequest) value() core.Value {
	return core.Tag(0, core.Bytes(r.body), headersValue(r.headers), core.Bytes(clean(r.method)), core.Bytes(clean(r.url)))
}

type webResponse struct {
	status  int
	headers []header
	text    string
}

func (r webResponse) value() core.Value {
	return core.Tag(0, headersValue(r.headers), core.Int(int64(r.status)), core.Bytes(clean(r.text)))
}

// clean makes sure text is valid UTF-8, as the language takes for granted.
func clean(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

// reader takes values apart. The first thing out of place is kept as err.
type reader struct {
	err  error
	room int // how many more bytes of JSON to make
}

const (
	maxScreen  = 8 << 20
	valueBytes = 8 // the least that a part of a screen counts for
)

var errTooLarge = errors.New("this is too large to send")

func (r *reader) fail(what string, v core.Value) {
	if r.err == nil {
		r.err = fmt.Errorf("expected %s, found %s", what, brief(v))
	}
}

// brief describes a value of any size in a few words.
func brief(v core.Value) string {
	switch v := v.(type) {
	case *core.Tagged:
		return fmt.Sprintf("tag %d with %d fields", v.Tag, len(v.Fields))
	case core.Bytes:
		return fmt.Sprintf("%d bytes", len(v))
	case core.Number:
		return "a number"
	}
	return fmt.Sprintf("%T", v)
}

func (r *reader) tagged(v core.Value, fields int) []core.Value {
	if t, ok := v.(*core.Tagged); ok && len(t.Fields) == fields {
		return t.Fields
	}
	r.fail(fmt.Sprintf("%d fields", fields), v)
	return make([]core.Value, fields)
}

func (r *reader) int(v core.Value) int64 {
	if n, ok := v.(core.Number); ok && n.Int.IsInt64() {
		return n.Int.Int64()
	}
	r.fail("a small number", v)
	return 0
}

func (r *reader) text(v core.Value) string {
	if b, ok := v.(core.Bytes); ok {
		return string(b)
	}
	r.fail("text", v)
	return ""
}

func (r *reader) list(v core.Value) []core.Value {
	var out []core.Value
	for {
		t, ok := v.(*core.Tagged)
		switch {
		case ok && t.Tag == 0 && len(t.Fields) == 0:
			return out
		case ok && t.Tag == 1 && len(t.Fields) == 2:
			out = append(out, t.Fields[0])
			v = t.Fields[1]
		default:
			r.fail("a list", v)
			return out
		}
	}
}

func (r *reader) headers(v core.Value) []header {
	var hs []header
	for _, h := range r.list(v) {
		pair := r.tagged(h, 2)
		hs = append(hs, header{r.text(pair[0]), r.text(pair[1])})
	}
	return hs
}

func (r *reader) request(v core.Value) webRequest {
	f := r.tagged(v, 4)
	return webRequest{r.text(f[2]), r.text(f[3]), r.headers(f[1]), r.text(f[0])}
}

func (r *reader) response(v core.Value) webResponse {
	f := r.tagged(v, 3)
	return webResponse{int(r.int(f[1])), r.headers(f[0]), r.text(f[2])}
}

// use takes from the room for JSON.
func (r *reader) use(bytes int) {
	if r.room -= bytes + valueBytes; r.room < 0 && r.err == nil {
		r.err = errTooLarge
	}
}

// message turns what goes to a browser into JSON. A small value may hold one part very
// many times, so a screen that would come out too large is left out.
func (r *reader) message(v core.Value) any {
	r.room = maxScreen
	out := r.json(v)
	if r.err != errTooLarge {
		return out
	}
	r.err, r.room = nil, maxScreen
	fields := map[string]any{}
	for _, f := range r.list(r.tagged(v, 1)[0]) {
		pair := r.tagged(f, 2)
		if name := r.text(pair[0]); name == "view" {
			fields[name] = "This screen is too large to show."
		} else {
			fields[name] = r.json(pair[1])
		}
	}
	return fields
}

// json turns a Value from std/Value.earth into JSON, the same way that
// std/Json.earth does. It stops once there is no room for more.
func (r *reader) json(v core.Value) any {
	if r.use(0); r.err != nil {
		return nil
	}
	t, isTagged := v.(*core.Tagged)
	if !isTagged || len(t.Fields) == 0 {
		r.fail("a Value", v)
		return nil
	}
	list := func(v core.Value) []any {
		out := []any{}
		for _, item := range r.list(v) {
			if out = append(out, r.json(item)); r.err != nil {
				break
			}
		}
		return out
	}
	switch t.Tag {
	case 0:
		if n, ok := t.Fields[0].(core.Number); ok {
			// Writing out a long number takes a while.
			if r.use(n.Int.BitLen() / 3); r.err != nil {
				return nil
			}
			return json.Number(n.Int.String())
		}
	case 1:
		data := r.text(t.Fields[0])
		if r.use(2 * len(data)); r.err != nil {
			return nil
		}
		return fmt.Sprintf("%x", data)
	case 2:
		words := r.text(t.Fields[0])
		r.use(len(words))
		return words
	case 3:
		return list(t.Fields[0])
	case 4:
		out := map[string]any{}
		for _, f := range r.list(t.Fields[0]) {
			pair := r.tagged(f, 2)
			name := r.text(pair[0])
			r.use(len(name))
			if out[name] = r.json(pair[1]); r.err != nil {
				break
			}
		}
		return out
	case 5:
		if len(t.Fields) != 2 {
			break
		}
		name, args := r.text(t.Fields[0]), list(t.Fields[1])
		r.use(len(name))
		switch {
		case name == "True" && len(args) == 0:
			return true
		case name == "False" && len(args) == 0:
			return false
		case name == "Nothing" && len(args) == 0:
			return nil
		case name == "Just" && len(args) == 1:
			return args[0]
		}
		return append([]any{name}, args...)
	}
	r.fail("a Value", v)
	return nil
}

// valueFromJSON is the way back. Numbers must be whole.
func valueFromJSON(data []byte) (core.Value, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var in any
	if err := d.Decode(&in); err != nil {
		return nil, err
	}
	return fromJSON(in, 0)
}

func fromJSON(in any, depth int) (core.Value, error) {
	if depth > 100 {
		return nil, errors.New("this JSON nests too deep")
	}
	switch in := in.(type) {
	case nil:
		return core.Tag(5, core.Bytes("Nothing"), listValue()), nil
	case bool:
		name := "False"
		if in {
			name = "True"
		}
		return core.Tag(5, core.Bytes(name), listValue()), nil
	case json.Number:
		n, ok := new(big.Int).SetString(in.String(), 10)
		if !ok {
			return nil, fmt.Errorf("%s is not a whole number", in)
		}
		return core.Tag(0, core.Number{Int: n}), nil
	case string:
		return core.Tag(2, core.Bytes(clean(in))), nil
	case []any:
		var items []core.Value
		for _, item := range in {
			v, err := fromJSON(item, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, v)
		}
		return core.Tag(3, listValue(items...)), nil
	case map[string]any:
		var names []string
		for name := range in {
			names = append(names, name)
		}
		slices.Sort(names)
		var fields []core.Value
		for _, name := range names {
			v, err := fromJSON(in[name], depth+1)
			if err != nil {
				return nil, err
			}
			fields = append(fields, core.Tag(0, core.Bytes(clean(name)), v))
		}
		return core.Tag(4, listValue(fields...)), nil
	}
	return nil, fmt.Errorf("unexpected JSON %T", in)
}

// grantValue reads a grant as written on the command line, such as
// "WebFetch localhost,example.com" or "Talk network".
func grantValue(s string) (core.Value, error) {
	name, arg, has := strings.Cut(s, " ")
	simple := map[string]uint32{"Timers": 0, "WebServe": 1, "PeerLink": 3, "Console": 4, "Admin": 6, "GiveApps": 7}
	if tag, ok := simple[name]; ok && !has {
		return core.Tag(tag), nil
	}
	switch {
	case name == "WebFetch" && has:
		var hosts []core.Value
		for _, h := range strings.Split(arg, ",") {
			hosts = append(hosts, core.Bytes(strings.TrimSpace(h)))
		}
		return core.Tag(2, listValue(hosts...)), nil
	case name == "Talk" && has:
		return core.Tag(5, core.Bytes(arg)), nil
	}
	return nil, fmt.Errorf("there is no grant %q. Use Timers, WebServe, \"WebFetch host,host\", PeerLink, Console, \"Talk app\", Admin or GiveApps", s)
}

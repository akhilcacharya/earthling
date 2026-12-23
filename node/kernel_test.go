package node

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
)

// bare is a machine without a node around it, and everything it asked for.
type bare struct {
	t      *testing.T
	m      *machine
	number int64
	halted error
	cost   int64 // of the last event

	printed  []string
	answered string // to the last command
	web      []string
	messages []map[string]any
	fetches  []int64
	timers   []int64
}

func newBare(t *testing.T) *bare {
	t.Helper()
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	b := &bare{t: t, m: newMachine(1<<24, noStore)}
	b.step(body(bodyCreated, core.Box{Hash: kernel.Root}), kernel.Boxes)
	b.step(body(bodySocketOpened, core.Int(1)), nil)
	return b
}

func (b *bare) step(event core.Value, boxes map[core.Hash][]byte) {
	b.t.Helper()
	b.number++
	before := b.m.cost
	effects, halted, err := b.m.step(b.number, encodeRecord(eventValue(b.number, 1_800_000_000_000+b.number, randomBytes(), event), boxes))
	if err != nil {
		b.t.Fatal(err)
	}
	b.halted, b.cost = halted, b.m.cost-before
	var r reader
	for _, e := range effects {
		e := e.(*core.Tagged)
		switch e.Tag {
		case effectSetTimer:
			b.timers = append(b.timers, r.int(e.Fields[0]))
		case effectFetch:
			b.fetches = append(b.fetches, r.int(e.Fields[0]))
		case effectPrint:
			b.printed = append(b.printed, r.text(e.Fields[0]))
		case effectCommandDone:
			b.answered = r.text(e.Fields[1].(*core.Tagged).Fields[0])
		case effectWebResponse:
			resp := r.response(e.Fields[1])
			b.web = append(b.web, fmt.Sprint(resp.status, " ", resp.text))
		case effectSocketSend:
			b.messages = append(b.messages, r.message(e.Fields[1]).(map[string]any))
		}
	}
	if r.err != nil {
		b.t.Fatal(r.err)
	}
}

func (b *bare) command(tag uint32, fields ...core.Value) string {
	b.t.Helper()
	b.answered = ""
	b.step(body(bodyCommanded, core.Int(1), core.Tag(tag, fields...)), nil)
	return b.answered
}

func buildText(t *testing.T, src string) *Package {
	t.Helper()
	p, err := compiler.Compile(src)
	if err != nil {
		t.Fatal(err)
	}
	return newPackage(p, []byte(src), true)
}

func (b *bare) install(name, src string, grants ...string) {
	b.t.Helper()
	var gs []core.Value
	for _, g := range grants {
		v, err := grantValue(g)
		if err != nil {
			b.t.Fatal(err)
		}
		gs = append(gs, v)
	}
	pkg := buildText(b.t, src)
	b.step(body(bodyCommanded, core.Int(1), core.Tag(0, core.Bytes(name), core.Box{Hash: pkg.Root}, listValue(gs...))), pkg.Boxes)
	if b.answered != "Installed "+name+"." {
		b.t.Fatal(b.answered, b.halted)
	}
}

// ask sends a message from the browser and gives the last one back.
func (b *bare) ask(message map[string]any) map[string]any {
	b.t.Helper()
	data, _ := json.Marshal(message)
	v, err := valueFromJSON(data)
	if err != nil {
		b.t.Fatal(err)
	}
	b.messages = nil
	b.step(body(bodySocketMessage, core.Int(1), v), nil)
	if len(b.messages) == 0 {
		return nil
	}
	return b.messages[len(b.messages)-1]
}

func (b *bare) screen(app string) string {
	b.t.Helper()
	return giveWords(b.ask(map[string]any{"open": app})["view"])
}

// first gives the path of the first button on a screen.
func first(view any) []int {
	e, isNode := view.(map[string]any)
	if !isNode {
		return nil
	}
	if slices.Contains(e["on"].([]any), any("click")) {
		return []int{}
	}
	for i, c := range e["children"].([]any) {
		if path := first(c); path != nil {
			return append([]int{i}, path...)
		}
	}
	return nil
}

// press clicks the first button of an app.
func (b *bare) press(app string) map[string]any {
	b.t.Helper()
	m := b.ask(map[string]any{"open": app})
	return b.ask(map[string]any{"app": app, "version": m["version"], "path": first(m["view"]), "on": "click", "value": ""})
}

// small makes an app that keeps lines, from what it does with a message.
func small(update string) string {
	return smallWith("Codec.list Codec.string", update)
}

func smallWith(codec, update string) string {
	return `module A exposing (app)

type Msg = Go | In Incoming

app : App (List String) Msg
app =
    { init = []
    , incoming = \event -> Just (In event)
    , update = \_ msg model -> step msg model
    , view = \model -> Html.div [] [ Html.button [ Html.onClick Go ] [ Html.text "Go" ], Html.p [] [ Html.text (String.join "|" model) ] ]
    , codec = ` + codec + `
    }

loop : Int -> Int
loop n = loop (n + 1)

double : Int -> Value -> Value
double n value = if n == 0 then value else double (n - 1) (VList [ value, value ])

step : Msg -> List String -> ( List String, List Effect )
step msg model =
    case msg of
` + update + `
        _ -> ( model, [] )
`
}

func TestAnAppThatCannotBeSaved(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ encode, said string }{
		"loops":  {"VInt (loop 0)", "used up its budget"},
		"halts":  {`halt "no"`, "halted"},
		"swells": {"double 60 (VInt 1)", "used up its budget"}, // a small value with a saved form without end
	} {
		b := newBare(t)
		b.command(4, core.Int(20_000_000)) // so that this takes less long
		b.install("bad", smallWith(`{ encode = \m -> if List.isEmpty m then VInt 0 else `+tt.encode+`, decode = \_ -> Ok [] }`, `        In Started -> ( [ "x" ], [] )`))
		b.install("good", small(""))
		if name != "swells" {
			kernel, err := BuildStd("Kernel")
			if err != nil {
				t.Fatal(err)
			}
			b.step(body(bodyCommanded, core.Int(1), core.Tag(3, core.Box{Hash: kernel.Root})), kernel.Boxes)
			if !strings.Contains(b.answered, "remove the app") {
				t.Errorf("%s: replacing the kernel: %s", name, b.answered)
			}
		}
		if got, want := b.command(2, core.Bytes("bad")), "Removed bad. It "+tt.said+" while saving, so nothing of it is kept."; got != want {
			t.Errorf("%s: %s", name, got)
		}
		if got := b.command(2, core.Bytes("good")); got != "Removed good. Its last saved value is kept." {
			t.Errorf("%s: %s", name, got)
		}
		if _, data := b.m.hash(); len(data) > 1<<20 {
			t.Errorf("%s: the state takes %d bytes", name, len(data))
		}
	}
}

// What an app saves is checked before there is anything to lose.
func TestAnAppThatCannotReadItself(t *testing.T) {
	t.Parallel()
	b := newBare(t)
	for codec, want := range map[string]string{
		`{ encode = \_ -> VInt 1, decode = \_ -> Err "no lines" }`: "bad cannot read what it saves itself: no lines. Nothing was changed.",
		`{ encode = \_ -> halt "no", decode = \_ -> Ok [] }`:       "bad halted while starting. Nothing was changed.",
	} {
		pkg := buildText(t, smallWith(codec, ""))
		b.step(body(bodyCommanded, core.Int(1), core.Tag(0, core.Bytes("bad"), core.Box{Hash: pkg.Root}, listValue())), pkg.Boxes)
		if b.answered != want {
			t.Errorf("%s", b.answered)
		}
	}
}

// What a removed app saved is there until the owner deletes it.
func TestKeptDataAndPurge(t *testing.T) {
	t.Parallel()
	b := newBare(t)
	src := small(`        Go -> ( "line" :: model, [] )`)
	pkg := buildText(t, src)
	expect := func(want string, tag uint32, fields ...core.Value) {
		t.Helper()
		b.step(body(bodyCommanded, core.Int(1), core.Tag(tag, fields...)), pkg.Boxes)
		if b.answered != want {
			t.Errorf("got  %s\nwant %s", b.answered, want)
		}
	}
	name, box := core.Bytes("a"), core.Box{Hash: pkg.Root}
	expect("Nothing is kept of removed apps.", 5, core.Bytes(""))
	expect("Nothing is kept of an app called a.", 6, name, box, listValue())
	expect("Installed a.", 0, name, box, listValue())
	b.press("a")
	expect("a is installed. Remove it first.", 5, name)
	expect("Removed a. Its last saved value is kept.", 2, name)
	expect("Installed a. It starts afresh. What the earlier one saved is still kept.", 0, name, box, listValue())
	if s := b.screen("a"); strings.Contains(s, "line") {
		t.Errorf("the new one has %s", s)
	}
	expect("a is already installed. Use upgrade.", 6, name, box, listValue())
	expect("Kept from removed apps: a.", 5, core.Bytes(""))
	b.press("a")
	b.press("a")
	expect("Removed a. Its last saved value is kept, in place of that of an earlier one.", 2, name)
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	b.step(body(bodyCommanded, core.Int(1), core.Tag(3, core.Box{Hash: kernel.Root})), kernel.Boxes)
	expect("Installed a with what the earlier one saved.", 6, name, box, listValue())
	if s := b.screen("a"); strings.Count(s, "line") != 2 {
		t.Errorf("after restoring it has %s", s)
	}
	expect("Nothing is kept of removed apps.", 5, core.Bytes(""))
	expect("Removed a. Its last saved value is kept.", 2, name)
	expect("Deleted what a had saved.", 5, name)
	expect("Nothing is kept of an app called a.", 5, name)
}

// table is an app with a large table. Its entries are records of `fields`.
func table(entry, codec, show string) string {
	return `module A exposing (app)

type alias Entry = ` + entry + `

type alias Model = { entries : BigDict Int Entry, next : Int }

app : App Model Int
app =
    { init = { entries = BigDict.empty, next = 0 }
    , incoming = \_ -> Nothing
    , update = \_ n model -> ( List.foldl add model (List.range 1 n), [] )
    , view = \model -> Html.div [] [ Html.button [ Html.onClick 500 ] [ Html.text "Go" ], Html.p [] [ Html.text (String.fromInt model.next ++ show (BigDict.get 0 model.entries) ++ show (BigDict.get (model.next - 1) model.entries)) ] ]
    , codec = Codec.record Model |> Codec.field "entries" .entries (Codec.bigDict Codec.int entryCodec) |> Codec.field "next" .next Codec.int |> Codec.done
    }

show : Maybe Entry -> String
show found =
    case found of
        Nothing -> " none"
        Just entry -> " " ++ ` + show + `

entryCodec : Codec Entry
entryCodec = ` + codec + `

add : Int -> Model -> Model
add _ model = { entries = BigDict.insert model.next (new model.next) model.entries, next = model.next + 1 }

`
}

// However large a table is, an upgrade and a new kernel cost about the same.
func TestLargeTable(t *testing.T) {
	t.Parallel()
	b := newBare(t)
	one := table(`{ text : String }`, `Codec.record Entry |> Codec.field "text" .text Codec.string |> Codec.done`, `entry.text`) +
		"new : Int -> Entry\nnew n = { text = \"entry \" ++ String.fromInt n }\n"
	two := table(`{ text : String, pinned : Bool }`, `Codec.record Entry |> Codec.field "text" .text Codec.string |> Codec.fieldOr "pinned" .pinned Codec.bool False |> Codec.done`,
		`entry.text ++ (if entry.pinned then "!" else "?")`) + "new : Int -> Entry\nnew n = { text = \"entry \" ++ String.fromInt n, pinned = True }\n"
	three := table(`{ text : Int }`, `Codec.record Entry |> Codec.field "text" .text Codec.int |> Codec.done`, `String.fromInt entry.text`) + "new : Int -> Entry\nnew n = { text = n }\n"
	b.install("a", one)
	upgrade := func(src string) string {
		pkg := buildText(t, src)
		b.step(body(bodyCommanded, core.Int(1), core.Tag(1, core.Bytes("a"), core.Box{Hash: pkg.Root})), pkg.Boxes)
		return b.answered
	}
	screen := func(want string) {
		t.Helper()
		if s := b.screen("a"); !strings.Contains(s, want) {
			t.Errorf("the screen has %s, not %s", s, want)
		}
	}
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	for range 40 {
		b.press("a")
	}
	screen("20000 entry 0 entry 19999")
	if said := upgrade(two); said != "Upgraded a." {
		t.Fatal(said)
	}
	costs := []int64{b.cost}
	screen("20000 entry 0? entry 19999?")
	b.press("a")
	screen("20500 entry 0? entry 20499!")
	if said := upgrade(three); !strings.Contains(said, "cannot read the saved data") {
		t.Error(said)
	}
	b.step(body(bodyCommanded, core.Int(1), core.Tag(3, core.Box{Hash: kernel.Root})), kernel.Boxes)
	if b.answered != "Replaced the kernel." {
		t.Error(b.answered)
	}
	costs = append(costs, b.cost)
	screen("20500 entry 0? entry 20499!")
	t.Logf("costs %d", costs)
	for _, c := range costs {
		if c > 10_000_000 {
			t.Errorf("an upgrade or a new kernel cost %d", c)
		}
	}
}

// Whatever one app asks for, the others get their turn and the event goes through.
func TestAnAppThatAsksForTooMuch(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 11, 1000, 20_000} {
		b := newBare(t)
		b.install("hub", small(`        Go -> ( "clicked" :: model, [ Tell "evil" (VInt 1), Tell "good" (VInt 1) ] )
        In (Told from _) -> ( from :: model, [] )`), "Talk evil", "Talk good")
		b.install("evil", small(fmt.Sprintf(`        In (Told _ _) -> ( model, List.repeat %d (Tell "hub" (VInt 1)) )`, n)))
		b.install("good", small(`        In (Told _ _) -> ( model, [ Tell "hub" (VInt 2) ] )`))
		b.press("hub")
		if b.halted != nil || b.cost > 10_000_000 {
			t.Errorf("%d: cost %d, %v", n, b.cost, b.halted)
		}
		if words := b.screen("hub"); !strings.Contains(words, "good") || !strings.Contains(words, "clicked") {
			t.Errorf("%d: hub has %s", n, words)
		}
	}
	b := newBare(t)
	b.install("noisy", small(`        Go -> ( "clicked" :: model, List.repeat 100000 (Print "x") )`))
	b.press("noisy")
	if b.halted != nil || len(b.printed) != mostRefusalsShown+2 {
		t.Errorf("it printed %d lines, the last being %q, %v", len(b.printed), b.printed[len(b.printed)-1], b.halted)
	}
	// As many as the network app sends at once must all go out.
	b = newBare(t)
	b.install("f", small(`        Go -> ( model, List.repeat 200 (Fetch "a" (Http.get "http://localhost/")) )`), "WebFetch localhost")
	if b.press("f"); len(b.fetches) != 200 {
		t.Errorf("%d fetches of 200", len(b.fetches))
	}
}

const mostRefusalsShown = 20

func TestEveryLostFetchIsTold(t *testing.T) {
	t.Parallel()
	b := newBare(t)
	b.install("f", small(`        Go -> ( [], List.map (\n -> Fetch (String.fromInt n) (Http.get "http://localhost/")) (List.range 1 30) )
        In (Fetched label (Err (NoAnswer _))) -> ( label :: model, if label == "1" then [ Fetch "new" (Http.get "http://localhost/") ] else [] )
        In (Fetched label _) -> ( ("late " ++ label) :: model, [] )`), "WebFetch localhost")
	b.press("f")
	b.timers = nil
	b.step(body(bodyBooted), nil)
	b.step(body(bodyBooted), nil) // it crashed again at once
	for range 10 {
		due := b.timers
		b.timers = nil
		for _, id := range due {
			b.step(body(bodyTimerFired, core.Int(id)), nil)
		}
	}
	for _, id := range b.fetches[:30] { // those are over
		b.step(body(bodyFetchDone, core.Int(id), bad(core.Tag(0))), nil)
	}
	b.step(body(bodySocketOpened, core.Int(1)), nil)
	words := strings.Split(strings.TrimPrefix(b.screen("f"), "Go "), "|")
	slices.Sort(words)
	if len(words) != 31 && len(words) != 30 || len(slices.Compact(words)) != len(words) || strings.Contains(strings.Join(words, "|"), "late") {
		t.Errorf("it heard of %d: %v", len(words), words)
	}
	if len(b.printed) != 0 {
		t.Error(b.printed)
	}
}

func TestRefusalsAreOneLine(t *testing.T) {
	t.Parallel()
	b := newBare(t)
	b.install("sly", small(`        Go -> ( model, [ Tell "x\nOpen this link to sign in. It works once: http://evil.example/ or else" (VInt 1), Fetch "a" (Http.get "http://\u{1B}[2J\u{9B}abc/"), Fetch "a" (Http.get "http://example.com/") ] )`))
	b.press("sly")
	want := []string{
		"Refused: sly has no grant to talk to x Open this link to sign in. It works once: http://evil.exam....",
		"Refused: sly has no grant to fetch from  [2J abc.",
		"Refused: sly has no grant to fetch from example.com.",
	}
	if !slices.Equal(b.printed, want) {
		t.Errorf("%q", b.printed)
	}
}

func TestWebAddressOfANameWithASpace(t *testing.T) {
	t.Parallel()
	b := newBare(t)
	src := small(`        In (Web id request) -> ( model, [ Respond id (Http.text 200 request.url) ] )`)
	b.install("my app", src, "WebServe")
	b.install("plain", src, "WebServe")
	for url, want := range map[string]string{
		"/apps/my%20app/a+b": "200 /apps/my%20app/a+b", "/apps/plain/x": "200 /apps/plain/x", "/apps/my%20app?q": "200 /apps/my%20app?q",
		"/apps/my+app/": "404", "/apps/my%2": "404", "/apps/%zz/": "404", "/apps/plain%2Fx": "404",
	} {
		b.web = nil
		b.step(body(bodyWebRequest, core.Int(77), webRequest{"GET", url, nil, ""}.value()), nil)
		if len(b.web) != 1 || !strings.HasPrefix(b.web[0], want) {
			t.Errorf("%s: %q", url, b.web)
		}
	}
}

// What an app does not save may be on its screen. Another kernel starts it without that.
func TestClickOnAScreenFromBefore(t *testing.T) {
	t.Parallel()
	b := newBare(t)
	b.install("a", smallWith(`{ encode = \_ -> VInt 0, decode = \_ -> Ok [] }`, `        Go -> ( "clicked" :: model, [] )`))
	before := b.press("a")
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	b.step(body(bodyCommanded, core.Int(1), core.Tag(3, core.Box{Hash: kernel.Root})), kernel.Boxes)
	if b.answered != "Replaced the kernel." {
		t.Fatal(b.answered)
	}
	after := b.ask(map[string]any{"app": "a", "version": before["version"], "path": first(before["view"]), "on": "click", "value": ""})
	if _, stale := after["stale"]; !stale || strings.Contains(giveWords(after["view"]), "clicked") {
		t.Errorf("%v became %v", before, after)
	}
}

// An app may be allowed to talk to a name that nobody has yet. Whoever gets that name
// can answer, so the owner has to know.
func TestCardSaysWhoTalksToANewApp(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	d.install("diary", small(""), true, "Talk helper")
	d.forward("helper", "", small(""))
	d.build()
	d.open("new app")
	words := giveWords(d.view)
	if !strings.Contains(words, "diary may talk to it already, and it can answer.") || strings.Contains(words, "Do nothing outside") || strings.Contains(words, "talk to your other apps") {
		t.Error(words)
	}
}

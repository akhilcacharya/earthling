package node

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
)

// A node builds the apps that others give with the program it runs in, which in these
// tests is the test itself.
func TestMain(m *testing.M) {
	if len(os.Args) == 5 && os.Args[1] == "build" && os.Args[2] == "--careful" {
		p, err := BuildFile(os.Args[3])
		if err == nil {
			err = os.WriteFile(os.Args[4], p.Encode(), 0o600)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// givePusher puts forward what is typed in it, as "name;grants;source", and shows what
// it hears. At its start it does so with what stands for START, if anything.
const givePusher = `module Pusher exposing (app)


type alias Model =
    { count : Int, heard : List String }


type Msg
    = Typed String
    | Heard String
    | ReadIt String


app : App Model Msg
app =
    { init = { count = 0, heard = [] }
    , incoming =
        \event ->
            case event of
                Started ->
                    if start == "" then
                        Nothing

                    else
                        Just (Typed start)

                Decided _ decision ->
                    Just (Heard (say decision))

                Apps infos ->
                    Just (Heard ("Apps: " ++ String.join ", " (List.map (\info -> info.name ++ " " ++ Maybe.withDefault "can be given" info.whyNot) infos)))

                SourceOf name source ->
                    Just (Heard (name ++ " is " ++ Maybe.withDefault "not to be read" source))

                _ ->
                    Nothing
    , update =
        \_ msg model ->
            case msg of
                Heard words ->
                    ( { model | heard = words :: model.heard }, [] )

                ReadIt name ->
                    ( model, [ ReadSource name ] )

                Typed words ->
                    case String.split ";" words of
                        name :: asks :: rest ->
                            ( { model | count = model.count + 1 }
                            , [ Propose (Bytes.fromInt 4 model.count) { name = name, source = String.join ";" rest, asks = List.map grantOf (List.filter (\ask -> ask /= "") (String.split "," asks)), from = "Ana" } ]
                            )

                        _ ->
                            ( model, [ Propose (Bytes.fromInt 4 0) { name = "again", source = "", asks = [], from = "Ana" } ] )
    , view =
        \model ->
            Html.div []
                [ Html.input [ Html.placeholder "Forward", Html.onInput Typed ] []
                , Html.input [ Html.placeholder "Read", Html.onInput ReadIt ] []
                , Html.ul [] (List.map (\words -> Html.li [] [ Html.text words ]) model.heard)
                ]
    , codec =
        Codec.record Model
            |> Codec.field "count" .count Codec.int
            |> Codec.field "heard" .heard (Codec.list Codec.string)
            |> Codec.done
    }


start : String
start =
    START


say : Decision -> String
say decision =
    case decision of
        Installed ->
            "installed"

        TurnedDown ->
            "turned down"

        DoesNotWork why ->
            "does not work: " ++ why

        Busy ->
            "busy"


grantOf : String -> Grant
grantOf words =
    case String.split " " words of
        [ "Timers" ] ->
            Timers

        [ "WebServe" ] ->
            WebServe

        [ "WebFetch", host ] ->
            WebFetch [ host ]

        [ "PeerLink" ] ->
            PeerLink

        [ "Console" ] ->
            Console

        [ "Talk", other ] ->
            Talk other

        [ "GiveApps" ] ->
            GiveApps

        _ ->
            Admin
`

// giveTab keeps lines, and tries to use what it may not have been allowed.
const giveTab = `module Tab exposing (app)


type Msg
    = Typed String
    | FetchClicked


app : App (List String) Msg
app =
    { init = []
    , incoming = \_ -> Nothing
    , update =
        \_ msg model ->
            case msg of
                Typed words ->
                    ( words :: model, [] )

                FetchClicked ->
                    ( model, [ Fetch "rate" (Http.get "http://example.com/") ] )
    , view =
        \model ->
            Html.div []
                [ Html.input [ Html.placeholder "Line", Html.onInput Typed ] []
                , Html.button [ Html.onClick FetchClicked ] [ Html.text "Fetch" ]
                , Html.p [] [ Html.text (String.join " and " model) ]
                ]
    , codec = CODEC
    }
`

var (
	giveTab1 = strings.Replace(giveTab, "CODEC", "Codec.list Codec.string", 1)
	giveTab2 = strings.Replace(giveTab1, " and ", " plus ", 1)
	// This one says that it cannot read the data, and puts the data in the reason.
	giveTab3 = strings.Replace(giveTab, "CODEC", `{ encode = \model -> VList (List.map VText model), decode = \saved -> Err ("it was " ++ Json.encode saved) }`, 1)
)

// desk is a machine without a node around it, and what one browser sees of it.
type desk struct {
	t       *testing.T
	m       *machine
	number  int64
	apps    []string
	app     string
	version int64
	view    any
	stale   bool
	notices []string
	builds  map[int64]string
	fetches int
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	d := &desk{t: t, m: newMachine(1<<20, noStore), builds: map[int64]string{}}
	d.step(body(bodyCreated, core.Box{Hash: kernel.Root}), kernel.Boxes)
	d.step(body(bodySocketOpened, core.Int(1)), nil)
	return d
}

func (d *desk) step(b core.Value, boxes map[core.Hash][]byte) {
	d.t.Helper()
	d.number++
	effects, halted, err := d.m.step(d.number, encodeRecord(eventValue(d.number, 1_800_000_000_000+d.number, randomBytes(), b), boxes))
	if halted != nil || err != nil {
		d.t.Fatal(halted, err)
	}
	var r reader
	for _, e := range effects {
		e := e.(*core.Tagged)
		switch e.Tag {
		case effectBuild:
			d.builds[r.int(e.Fields[0])] = r.text(e.Fields[1])
		case effectFetch:
			d.fetches++
		case effectCommandDone:
			if result := e.Fields[1].(*core.Tagged); result.Tag != 0 {
				d.t.Fatal(r.text(result.Fields[0]))
			}
		case effectSocketSend:
			m := r.message(e.Fields[1]).(map[string]any)
			if apps, isList := m["apps"].([]any); isList {
				d.apps = nil
				for _, app := range apps {
					d.apps = append(d.apps, app.(string))
				}
				continue
			}
			d.app, d.view = m["app"].(string), m["view"]
			d.version, _ = m["version"].(json.Number).Int64()
			_, d.stale = m["stale"]
			if notices, isList := m["notices"].([]any); isList {
				for _, words := range notices {
					d.notices = append(d.notices, words.(string))
				}
			}
		}
	}
	if r.err != nil {
		d.t.Fatal(r.err)
	}
}

func (d *desk) install(name, source string, keep bool, grants ...string) {
	d.t.Helper()
	p, err := compiler.Compile(source)
	if err != nil {
		d.t.Fatal(err)
	}
	pkg := newPackage(p, []byte(source), keep)
	var gs []core.Value
	for _, g := range grants {
		v, err := grantValue(g)
		if err != nil {
			d.t.Fatal(err)
		}
		gs = append(gs, v)
	}
	d.step(body(bodyCommanded, core.Int(1), core.Tag(0, core.Bytes(name), core.Box{Hash: pkg.Root}, listValue(gs...))), pkg.Boxes)
}

func (d *desk) socket(message map[string]any) {
	d.t.Helper()
	data, _ := json.Marshal(message)
	v, err := valueFromJSON(data)
	if err != nil {
		d.t.Fatal(err)
	}
	d.step(body(bodySocketMessage, core.Int(1), v), nil)
}

func (d *desk) open(app string) *desk {
	d.t.Helper()
	d.app, d.view = "", nil
	d.socket(map[string]any{"open": app})
	if d.app != app {
		d.t.Fatalf("%s did not open, of %q", app, d.apps)
	}
	return d
}

func giveWords(view any) string {
	if s, isText := view.(string); isText {
		return s
	}
	var out []string
	for _, c := range view.(map[string]any)["children"].([]any) {
		out = append(out, giveWords(c))
	}
	return strings.Join(strings.Fields(strings.Join(out, " ")), " ")
}

// find gives the path of a button or field, or nil. Label may start with the row it is in,
// as in "set timers: Allow".
func (d *desk) find(kind, label string) []int {
	row, button, inRow := strings.Cut(label, ": ")
	var found []int
	var look func(view any, path []int, here bool)
	look = func(view any, path []int, here bool) {
		e, isNode := view.(map[string]any)
		if !isNode {
			return
		}
		children := e["children"].([]any)
		if inRow && e["tag"] == "li" {
			here = giveWords(children[0]) == row
		}
		if slices.Contains(e["on"].([]any), any(kind)) && found == nil && here {
			if want := map[bool]string{true: button, false: label}[inRow]; giveWords(e) == want || e["attrs"].(map[string]any)["placeholder"] == want {
				found = path
			}
		}
		for i, c := range children {
			look(c, append(slices.Clip(path), i), here)
		}
	}
	look(d.view, []int{}, !inRow)
	return found
}

func (d *desk) act(kind, label, value string) {
	d.t.Helper()
	path := d.find(kind, label)
	if path == nil {
		d.t.Fatalf("%s has no %q: %s", d.app, label, giveWords(d.view))
	}
	d.socket(map[string]any{"app": d.app, "version": d.version, "path": path, "on": kind, "value": value})
}

func (d *desk) click(label string) { d.t.Helper(); d.act("click", label, "") }

func (d *desk) forward(name, asks, source string) {
	d.t.Helper()
	d.open("pusher").act("input", "Forward", name+";"+asks+";"+source)
}

// build does what the runtime does for the builds that were asked for.
func (d *desk) build() {
	d.t.Helper()
	n := &Node{quit: make(chan struct{}), buildLimit: buildLimit}
	for _, id := range slices.Sorted(maps.Keys(d.builds)) {
		p, err := n.compile(d.builds[id])
		if err != nil {
			d.step(body(bodyBuildDone, core.Int(id), bad(core.Bytes(err.Error()))), nil)
		} else {
			d.step(body(bodyBuildDone, core.Int(id), ok(core.Box{Hash: p.Root})), p.Boxes)
		}
	}
	clear(d.builds)
}

func (d *desk) shows(words ...string) {
	d.t.Helper()
	for _, w := range words {
		if got := giveWords(d.view); !strings.Contains(got, w) {
			d.t.Errorf("%s does not show %q: %s", d.app, w, got)
		}
	}
}

func (d *desk) lacks(labels ...string) {
	d.t.Helper()
	for _, l := range labels {
		if d.find("click", l) != nil {
			d.t.Errorf("%s has a button %q: %s", d.app, l, giveWords(d.view))
		}
	}
}

// heard is the last thing that the pusher heard, apart from lists of apps.
func (d *desk) heard() string {
	d.t.Helper()
	d.open("pusher")
	for _, row := range d.view.(map[string]any)["children"].([]any)[2].(map[string]any)["children"].([]any) {
		if words := giveWords(row); !strings.HasPrefix(words, "Apps: ") {
			return words
		}
	}
	return ""
}

func (d *desk) hears(want string) {
	d.t.Helper()
	if got := d.heard(); got != want {
		d.t.Errorf("the pusher heard %q, not %q", got, want)
	}
}

func newGiveDesk(t *testing.T) *desk {
	t.Helper()
	d := newDesk(t)
	d.install("pusher", strings.Replace(givePusher, "START", `""`, 1), true, "GiveApps")
	return d
}

func TestGivenAppIsInstalled(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	if slices.Contains(d.apps, "new app") {
		t.Errorf("the menu is %q", d.apps)
	}
	d.forward("tab", "Talk network,WebFetch example.com,Timers,Timers", giveTab1)
	if len(d.builds) != 1 || !slices.Equal(d.apps, []string{"pusher", "new app"}) {
		t.Fatalf("%d builds, and the menu is %q", len(d.builds), d.apps)
	}
	d.open("new app")
	d.lacks("Install")
	d.shows(`Your app pusher says that this one is from "Ana".`, "Building it...")
	d.build()
	d.shows("send to your peers and hear from them Allowed", "fetch from example.com Allowed", "It does not ask to: answer anyone on the web, talk to your other apps.",
		fmt.Sprintf("%d bytes of source", len(giveTab1)))
	if n := strings.Count(giveWords(d.view), "set timers"); n != 1 {
		t.Errorf("timers are there %d times", n)
	}
	if strings.Contains(giveWords(d.view), "module Tab") {
		t.Error("the source shows before anyone asked")
	}
	d.click("Read it")
	d.shows("module Tab exposing")
	d.click("Hide the source")
	d.click("fetch from example.com: Do not allow")
	d.shows("fetch from example.com Not allowed Allow")

	// A click for an older card does nothing.
	d.socket(map[string]any{"app": "new app", "version": d.version - 1, "path": d.find("click", "Install"), "on": "click", "value": ""})
	if !d.stale || slices.Contains(d.apps, "tab") {
		t.Errorf("a late click was taken, and the menu is %q", d.apps)
	}
	d.click("Install")
	d.shows("Installed tab. It is in the menu.")
	if !slices.Contains(d.apps, "tab") {
		t.Fatalf("the menu is %q", d.apps)
	}
	d.hears("installed")
	d.open("new app").click("Close")
	if slices.Contains(d.apps, "new app") {
		t.Errorf("the menu is still %q", d.apps)
	}

	// What was crossed out is refused.
	d.open("tab").click("Fetch")
	if d.fetches != 0 || !slices.Contains(d.notices, "Refused: tab has no grant to fetch from example.com.") {
		t.Errorf("%d fetches, and the notices are %q", d.fetches, d.notices)
	}

	// It is the same package as one installed from the file, and can be given on.
	d.open("pusher").act("input", "Read", "tab")
	if got := d.heard(); !strings.HasPrefix(got, "tab is module Tab") {
		t.Errorf("the source of tab came as %.100q", got)
	}
	path := filepath.Join(t.TempDir(), "Tab.earth")
	if err := os.WriteFile(path, []byte(giveTab1), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile, err := BuildFile(path)
	if err != nil {
		t.Fatal(err)
	}
	given, err := (&Node{quit: make(chan struct{}), buildLimit: buildLimit}).compile(giveTab1)
	if err != nil || given.Root != fromFile.Root {
		t.Errorf("the packages differ, or %v", err)
	}
	t.Logf("%d events cost %d", d.number, d.m.cost)
}

func TestGivenAppReplaces(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	d.install("tab", giveTab1, true, "Talk network")
	d.open("tab").act("input", "Line", "bread")

	d.forward("tab", "Talk network", giveTab1)
	d.build()
	d.open("new app").shows("You already have exactly this.")
	d.lacks("Install", "Replace")
	d.click("No thanks")
	d.click("Close")
	d.hears("installed")

	d.forward("tab", "Talk network,WebFetch example.com", giveTab2)
	d.build()
	d.open("new app").shows("This takes the place of your tab and gets everything saved in it.", "hear from them Allowed Do", "example.com Allowed. This is new.")
	d.click("fetch from example.com: Do not allow")
	d.click("Replace")
	d.shows("Replaced tab.")
	d.click("Close")
	d.open("tab").act("input", "Line", "milk")
	d.shows("milk plus bread")
	d.click("Fetch")
	if d.fetches != 0 {
		t.Error("it fetched")
	}

	// One that cannot read the data changes nothing, nor do its grants. The reason is
	// for the owner only.
	d.forward("tab", "Timers", giveTab3)
	d.build()
	d.open("new app").click("Replace")
	d.shows("cannot read the saved data", "bread", "Nothing was changed.")
	d.hears("does not work: It could not take the place of an app that is there already.")
	d.open("tab").shows("milk plus bread")
	d.open("new app").click("Close")

	// The old grants still hold, so the same version again shows one as new.
	d.forward("tab", "Timers,Talk network", giveTab1)
	d.build()
	d.open("new app").shows("set timers Allowed. This is new.", "hear from them Allowed Do")
	d.click("No thanks")
	d.click("Close")
	d.hears("turned down")

	// Nobody has to be stuck with what they crossed out: the same app can come again to
	// be allowed more.
	d.forward("tab", "Talk network,WebFetch example.com", giveTab2)
	d.build()
	d.open("new app").shows("example.com Allowed. This is new.")
	d.click("Replace")
	d.click("Close")
	d.open("tab").shows("milk plus bread")
	if d.click("Fetch"); d.fetches != 1 {
		t.Errorf("%d fetches", d.fetches)
	}

	d.step(body(bodyCommanded, core.Int(1), core.Tag(2, core.Bytes("tab"))), nil)
	d.forward("tab", "", giveTab1)
	d.build()
	d.open("new app").shows("You once had an app called tab. This one starts afresh, and what that one saved is still kept.", "Do nothing outside its own screen.")
}

func TestGivenAppGetsNoControl(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	d.install("network", giveTab1, true, "PeerLink")
	for i, c := range []struct{ name, asks, says string }{
		{"tab", "Admin", "It asks for control of a node."},
		{"tab", "Timers,Console", "It asks for control of a node."},
		{"tab", "PeerLink", "It asks for control of a node."},
		{"tab", "GiveApps", "It asks for control of a node."},
		{"network", "Timers", "Your network has control of this node."},
		{"pusher", "Timers", "Your pusher has control of this node."},
	} {
		d.forward(c.name, c.asks, giveTab2)
		d.build()
		d.open("new app").shows(c.says)
		d.lacks("Install", "Replace")
		d.click("No thanks")
		d.click("Close")
		if got := d.heard(); !strings.HasPrefix(got, "does not work: ") {
			t.Errorf("%d: the pusher heard %q", i, got)
		}
	}

	// Names and grants that could pass for something else never get a card.
	for _, bad := range []string{"new app;", "Tab;", ";", "a/b;", " tab;", "t\u0430b;", "tab;WebFetch no_host", "tab;WebFetch EXAMPLE.com", "tab;Talk Network"} {
		if !strings.Contains(bad[1:], ";") {
			bad += ";"
		}
		d.open("pusher").act("input", "Forward", bad+";"+giveTab1)
		if len(d.builds) != 0 || slices.Contains(d.apps, "new app") {
			t.Errorf("%q made a card", bad)
		}
	}

	// An app without the grant can do none of it.
	d.install("sly", strings.Replace(givePusher, "START", `""`, 1), true, "Talk pusher")
	d.open("sly").act("input", "Forward", "tab;;"+giveTab1)
	d.act("input", "Read", "network")
	want := []string{"Refused: sly has no grant to put new apps forward.", "Refused: sly has no grant to read the source of apps."}
	if !slices.Equal(d.notices, want) || len(d.builds) != 0 || slices.Contains(d.apps, "new app") {
		t.Errorf("the notices are %q and the menu %q", d.notices, d.apps)
	}
}

func TestGivenAppsWait(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	d.forward("one", "", giveTab1)
	d.forward("two", "", giveTab2)
	d.build()
	d.open("pusher").act("input", "Forward", "the first label again")
	d.open("new app").shows("New app: one", "1 more after this one.")

	// A double click decides about one, as the second finds no button.
	path, version := d.find("click", "Install"), d.version
	for range 2 {
		d.socket(map[string]any{"app": "new app", "version": version, "path": path, "on": "click", "value": ""})
	}
	if !d.stale || !slices.Contains(d.apps, "one") || slices.Contains(d.apps, "two") {
		t.Errorf("the menu is %q", d.apps)
	}
	d.shows("Installed one.")
	d.click("Next")
	d.shows("New app: two")
	d.lacks("Next")

	d.forward("three", "", giveTab1)
	d.forward("four", "", giveTab1)
	d.forward("five", "", giveTab1)
	d.hears("busy")

	// Another app of that name, installed meanwhile, makes a new card.
	version = d.open("new app").version
	d.install("two", giveTab1, true)
	if d.open("new app"); d.version == version || d.find("click", "Replace") == nil {
		t.Errorf("the card is still %s", giveWords(d.view))
	}

	// Whatever a removed app put forward goes with it.
	d.step(body(bodyCommanded, core.Int(1), core.Tag(2, core.Bytes("pusher"))), nil)
	if slices.Contains(d.apps, "new app") {
		t.Errorf("the menu is %q", d.apps)
	}
	d.build() // for apps that nobody waits for now
}

func TestGivenAppIsBroken(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	for name, c := range map[string]struct{ source, says string }{
		"not earthling": {"hello", "Line 1, column 6: "},
		"raw":           {"module Raw exposing (app)\n\napp : Int\napp =\n    Core.cast \"x\"\n", "Line 5, column 5: I cannot find anything called `Core.cast`."},
		"no app":        {"module No exposing (app)\n\napp : Int\napp =\n    3\n", "It does not hold an app."},
		"more files":    {"module More exposing (app)\n\nimport Keys\n\napp : Int\napp =\n    3\n", "I cannot find a module called `Keys`."},
		"turned":        {giveTab1 + "-- \u202e not so\n", "Its source has hidden marks"},
		"long":          {giveTab1 + strings.Repeat("--------\n", 5000), "Its source is longer than 40000 bytes."},
	} {
		d.forward(name, "", c.source)
		if name == "long" && len(d.builds) != 0 {
			t.Error("a source that is too long was sent to the compiler")
		}
		d.build()
		d.open("new app").shows("It does not work.", c.says)
		d.lacks("Install")
		d.click("No thanks")
		d.click("Close")
		if got := d.heard(); !strings.HasPrefix(got, "does not work: ") || !strings.Contains(got, c.says) {
			t.Errorf("the pusher heard %q", got)
		}
	}
}

// An app that talks a lot at its start uses up what one event may set off. Whoever gave
// it must hear that it was installed all the same.
func TestGivenAppTalksALot(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	loud := strings.Replace(giveTab1, "incoming = \\_ -> Nothing", `incoming =
        \event ->
            if event == Started then
                Just (Typed "started")

            else
                Nothing`, 1)
	loud = strings.Replace(loud, "( words :: model, [] )", `( words :: model, List.repeat 20 (Tell "pusher" (VText "hello")) )`, 1)
	d.forward("tab", "Talk pusher", loud)
	d.build()
	d.open("new app").click("Install")
	d.shows("Installed tab.")
	d.hears("installed")
	d.shows("Apps: pusher It has control of this node, so only the command line can install it., tab can be given")
}

// What a node would refuse to take must not be offered to it.
func TestGrantsThatCannotBeGiven(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	d.install("odd", giveTab1, true, "WebFetch NO_HOST")
	d.install("wide", giveTab1, true, "WebFetch "+strings.Repeat("a.example,", 10)+"b.example")
	d.install("fine", giveTab1, true, "WebFetch "+strings.Repeat("a.example,", 9)+"b.example")
	d.open("pusher").shows("fine can be given", "odd It is allowed something", "wide It is allowed something")
}

// Another kernel starts without the cards of the last one, which a browser may still show.
func TestCardAfterAnotherKernel(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	d.forward("tab", "", giveTab1)
	d.build()
	d.open("new app")
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	d.step(body(bodyCommanded, core.Int(1), core.Tag(3, core.Box{Hash: kernel.Root})), kernel.Boxes)
	d.apps = nil
	d.click("Install")
	if !slices.Equal(d.apps, []string{"pusher"}) {
		t.Errorf("the browser was not sent a new menu, and shows %v", d.view)
	}
	d.forward("tab", "", giveTab1)
	d.build()
	d.open("new app").click("Install")
	d.shows("Installed tab.")
}

// The largest source must fit in the budget for a screen, and the largest cost of all.
func TestLongestGivenApp(t *testing.T) {
	t.Parallel()
	d := newGiveDesk(t)
	d.install("bare", giveTab1, false)
	d.install("long", giveTab1+strings.Repeat("--------\n", 5000), true)
	d.open("pusher").shows("bare Its package does not hold its source.", "long Its source is too long to give.", "pusher It has control of this node")
	source := giveTab1 + "-- " + strings.Repeat("é", 18_000) + "\n"
	source += strings.Repeat("\n", 40_000-len(source))
	before := d.m.cost
	most := int64(0)
	each := func() { most, before = max(most, d.m.cost-before), d.m.cost }
	d.forward("tab", "Timers", source)
	each()
	d.build()
	d.open("new app")
	d.click("Read it")
	d.shows("éééé")
	each()
	d.click("Install")
	d.shows("Installed tab.")
	each()
	t.Logf("the highest cost was %d", most)
}

// giveNode is a real node with a pusher that has put an app forward.
func giveNode(t *testing.T, program string, limit time.Duration, source string) (*Node, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "node")
	kernel, err := BuildStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	if err := Init(dir, kernel); err != nil {
		t.Fatal(err)
	}
	n := giveOpen(t, dir, program, limit)
	first := `"tab;Timers;` + strings.NewReplacer("\\", `\\`, "\"", `\"`, "\n", `\n`).Replace(source) + `"`
	path := filepath.Join(t.TempDir(), "Pusher.earth")
	if err := os.WriteFile(path, []byte(strings.Replace(givePusher, "START", first, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := BuildFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Send(dir, Command{Do: "install", Name: "pusher", Package: p.Encode(), Grants: []string{"GiveApps"}}); err != nil {
		t.Fatal(err)
	}
	return n, dir
}

func giveOpen(t *testing.T, dir, program string, limit time.Duration) *Node {
	t.Helper()
	n, err := Open(dir, Options{Web: "127.0.0.1:0", TestClock: true, BoxCache: 1 << 20, Program: program})
	if err != nil {
		t.Fatal(err)
	}
	n.buildLimit = limit
	go n.Run()
	for range 500 {
		if _, err := Send(dir, Command{Do: "status"}); err == nil {
			return n
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the node did not start")
	return nil
}

// giveCard is what the card of a running node says, seen without disturbing the node.
func giveCard(t *testing.T, n *Node) string {
	t.Helper()
	d := &desk{t: t, builds: map[int64]string{}}
	var state []byte // a copy, as two machines may not run the same functions at once
	n.ask(func() {
		pending := maps.Clone(n.m.pending)
		d.m = newMachine(1<<20, func(h core.Hash) ([]byte, error) {
			if data := pending[h]; data != nil {
				return data, nil
			}
			return n.store.get(h)
		})
		state, d.number = core.Encode(n.m.value), n.m.number
	})
	var err error
	if d.m.value, err = core.Decode(state); err != nil {
		t.Fatal(err)
	}
	d.step(body(bodySocketOpened, core.Int(1)), nil)
	return giveWords(d.open("new app").view)
}

func giveWait(t *testing.T, n *Node, words string) {
	t.Helper()
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		card := giveCard(t, n)
		if strings.Contains(card, words) {
			return
		}
		if time.Since(start) > 20*time.Second {
			t.Fatalf("the card never said %q: %s", words, card)
		}
	}
}

// sleeper is a compiler that never comes to an end.
func sleeper(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sleeper")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nsleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// The compiler says what type something has, and a few lines can have one so large that
// it takes megabytes to write.
func TestBuildThatSaysTooMuch(t *testing.T) {
	t.Parallel()
	const depth = 16
	source := "module Large exposing (app)\n\n\nd x =\n    ( x, x )\n\n\napp : Int\napp =\n    " + strings.Repeat("d (", depth) + "1" + strings.Repeat(")", depth) + "\n"
	_, err := (&Node{quit: make(chan struct{}), buildLimit: buildLimit}).compile(source)
	if err == nil || !strings.HasPrefix(err.Error(), "Line 10, column 5: ") || len(err.Error()) > 5000 {
		t.Errorf("the error has %d bytes: %.100v", len(err.Error()), err)
	}
}

// A build that ends because the node stops says nothing about the app.
func TestStopDuringBuild(t *testing.T) {
	t.Parallel()
	n := &Node{inputs: make(chan input, 100), quit: make(chan struct{}), buildLimit: buildLimit, opt: Options{Program: sleeper(t), Log: log.New(io.Discard, "", 0)}}
	close(n.quit)
	for range 20 {
		n.build(1, giveTab1)
	}
	if len(n.inputs) > 0 {
		t.Errorf("%d of 20 builds were called broken", len(n.inputs))
	}
}

// A build that hangs is ended, and the node answers all the while.
func TestBuildThatHangs(t *testing.T) {
	t.Parallel()
	n, dir := giveNode(t, sleeper(t), 500*time.Millisecond, giveTab1)
	if card := giveCard(t, n); !strings.Contains(card, "Building it...") {
		t.Errorf("the card says %s", card)
	}
	if _, err := Send(dir, Command{Do: "status"}); err != nil {
		t.Error(err)
	}
	giveWait(t, n, "It took more than 500ms to build.")
	stop(t, n)
}

// After a crash part way through a build it is done again. A replay has no need of the
// compiler.
func TestCrashDuringBuild(t *testing.T) {
	t.Parallel()
	n, dir := giveNode(t, sleeper(t), time.Minute, giveTab1)
	// What a crash would leave is what is on the disk now.
	crashed := filepath.Join(t.TempDir(), "crashed")
	if err := os.CopyFS(filepath.Join(crashed, "log"), os.DirFS(filepath.Join(dir, "log"))); err != nil {
		t.Fatal(err)
	}
	version, err := os.ReadFile(filepath.Join(dir, "version"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(crashed, "version"), version, 0o600); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	stop(t, n)
	if time.Since(started) > 10*time.Second {
		t.Error("the node waited for the build")
	}

	n = giveOpen(t, crashed, "", buildLimit)
	giveWait(t, n, "Install")
	stop(t, n)
	n = giveOpen(t, crashed, "/there/is/no/compiler", buildLimit)
	giveWait(t, n, "Install")
	stop(t, n)
	if r, err := Replay(crashed, false); err != nil || !r.SnapshotMatch || r.SnapshotAt != r.Events {
		t.Errorf("the replay gave %+v, %v", r, err)
	}
}

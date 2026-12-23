package demo

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// giftSource is a small app that shares lines with the same app on other nodes. It
// also has a button to fetch something, which only its second version is meant to need.
const giftSource = `module Lines exposing (app)

import Parts.Title exposing (title)


type Msg
    = Typed String
    | AddClicked
    | FetchClicked
    | Came String


app : App ( String, List String ) Msg
app =
    { init = ( "", [] )
    , incoming =
        \event ->
            case event of
                Told "network" (VText line) ->
                    Just (Came line)

                _ ->
                    Nothing
    , update =
        \_ msg ( typed, lines ) ->
            case msg of
                Typed words ->
                    ( ( words, lines ), [] )

                AddClicked ->
                    ( ( "", typed :: lines ), [ Tell "network" (VText typed) ] )

                FetchClicked ->
                    ( ( typed, lines ), [ Fetch "rate" (Http.get "http://example.com/") ] )

                Came line ->
                    ( ( typed, line :: lines ), [] )
    , view =
        \( typed, lines ) ->
            Html.div []
                [ Html.h1 [] [ Html.text title ]
                , Html.input [ Html.placeholder "A line", Html.value typed, Html.onInput Typed ] []
                , Html.button [ Html.onClick AddClicked ] [ Html.text "Add" ]
                , Html.button [ Html.onClick FetchClicked ] [ Html.text "Fetch" ]
                , Html.ul [] (List.map (\line -> Html.li [] [ Html.text line ]) lines)
                ]
    , codec = Codec.pair Codec.string (Codec.list Codec.string)
    }
`

// TestGive hands an app from one real node to another, and then a new version of it.
func TestGive(t *testing.T) {
	t.Parallel()
	version := func(title string) string {
		// Of two files, as larger apps are.
		dir := t.TempDir()
		path, part := filepath.Join(dir, "Lines.earth"), filepath.Join(dir, "Parts", "Title.earth")
		err := errors.Join(
			os.Mkdir(filepath.Dir(part), 0o700),
			os.WriteFile(path, []byte(giftSource), 0o600),
			os.WriteFile(part, []byte(fmt.Sprintf("module Parts.Title exposing (title)\n\n\ntitle : String\ntitle =\n    %q\n", title)), 0o600))
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	ana, ben := newServer(t, "ana", "--peers", "127.0.0.1:0"), newServer(t, "ben", "--peers", "127.0.0.1:0")
	for _, s := range []*server{ana, ben} {
		s.start()
		s.do("install", s.dir, "../apps/Network.earth", "--grant", "PeerLink", "--grant", "Timers")
		s.do("install", s.dir, "../apps/Give.earth", "--grant", "Talk network", "--grant", "GiveApps")
	}
	ana.do("install", ana.dir, version("First"), "--grant", "Talk network")

	an, bn := ana.browse("network"), ben.browse("network")
	an.typ("Your name", "Ana")
	an.typ("Address others can reach this node at", ana.status.Peers)
	an.click("Save")
	bn.typ("Your name", "Ben")
	bn.click("Save")
	an.click("Make an invitation")
	bn.typ("Paste an invitation", an.View.find(func(e *element) bool { return e.Tag == "code" }).words())
	bn.click("Accept")
	for _, x := range []*browser{an, bn} {
		x.until("the peer", func() bool { return strings.Contains(x.View.words(), "up to date") })
	}

	ag, bg := ana.browse("give"), ben.browse("give")
	shows := func(b *browser, words string) {
		t.Helper()
		b.until(words, func() bool { return strings.Contains(b.View.words(), words) })
	}
	gives := func(note string) {
		t.Helper()
		ag.click("Choose") // the only app that can be given
		ag.click("Choose") // the only peer
		ag.typ("Add a note", note)
		ag.click("Give it")
		shows(bg, `Ana offers you this. "`+note+`"`)
		bg.click("Look at it")
	}
	shows(ag, "networkCannot be given. It has control of this node")
	gives("For the holiday money")

	card := ben.browse("new app")
	button := func(label string) func() bool {
		return func() bool {
			return card.View.find(func(e *element) bool { return slices.Contains(e.On, "click") && e.words() == label }) != nil
		}
	}
	card.until("the build", button("Install"))
	shows(card, "It does not ask to: answer anyone on the web, fetch from the web, talk to your other apps, set timers.")
	card.click("Read it")
	shows(card, "-------- FILE Parts/Title.earth --------")
	card.click("Install")
	shows(card, "Installed lines.")
	if !slices.Contains(card.apps, "lines") {
		t.Errorf("the menu is %q", card.apps)
	}
	shows(ag, "Installed.")
	card.click("Close")

	al, bl := ana.browse("lines"), ben.browse("lines")
	al.typ("A line", "Bread")
	al.click("Add")
	shows(bl, "Bread")

	// It is his now, whether her node is there or not.
	stopped := ana.settled()
	ana.stop()
	if err := sameAfterReplay(ana.dir, stopped); err != nil {
		t.Error(err)
	}
	bl.typ("A line", "Milk")
	bl.click("Add")
	shows(bl, "MilkBread")

	// A second version wants to fetch too.
	ana.args = []string{"--peers", ana.status.Peers}
	ana.start()
	ana.do("remove", ana.dir, "lines")
	ana.do("install", ana.dir, version("Second"), "--grant", "Talk network", "--grant", "WebFetch example.com")
	ag = ana.browse("give")
	bg = ben.browse("give")
	ag.click("Choose")
	ag.click("Choose")
	ag.click("Give it")
	wait(t, 30*time.Second, "the second gift", func() bool {
		ben.advance(2)
		ana.advance(2)
		bg.settle(-1)
		return strings.Contains(bg.View.words(), "Ana offers you this.")
	})
	bg.click("Look at it")
	card = ben.browse("new app")
	card.until("the second build", button("Replace"))
	shows(card, "fetch from example.comAllowed. This is new.")
	// The second of the two buttons with these words.
	first := card.listener("click", "Do not allow")
	second := card.View.find(func(e *element) bool {
		return e != first && slices.Contains(e.On, "click") && e.words() == first.words()
	})
	card.write(second.event("new app", card.Version, "click", ""))
	shows(card, "fetch from example.comNot allowed. This is new.")
	card.click("Replace")
	shows(card, "Replaced lines.")
	bl = ben.browse("lines")
	shows(bl, "Second")
	shows(bl, "MilkBread")
	bl.click("Fetch")
	if want := "Refused: lines has no grant to fetch from example.com."; !slices.Contains(bl.noticed, want) {
		t.Errorf("the notices are %q", bl.noticed)
	}

	for _, s := range []*server{ana, ben} {
		live := s.now()
		s.stop()
		if err := sameAfterReplay(s.dir, live); err != nil {
			t.Error(err)
		}
	}
}

// Ctrl-C in the window of a node also reaches a build that it has started, which must
// not end by itself then: the node would hear of it as a fault of the app.
func TestBuildOutlivesCtrlC(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	alone := strings.NewReplacer("import Parts.Title exposing (title)", "", "text title", `text "Slow"`).Replace(giftSource)
	slow := strings.Replace(alone, `init = ( "", [] )`, `init = ( String.fromInt (List.length (List.foldl (\n so -> List.map (\m -> m + n) so) [ 1 ] (List.range 0 9000000))), [] )`, 1)
	if err := os.WriteFile(filepath.Join(dir, "Lines.earth"), []byte(slow), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "build", "--careful", filepath.Join(dir, "Lines.earth"), filepath.Join(dir, "lines.pkg"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	time.Sleep(300 * time.Millisecond)
	cmd.Process.Signal(os.Interrupt)
	select {
	case <-ended:
		if cmd.ProcessState.ExitCode() < 0 {
			t.Error("the build was interrupted")
		} else {
			t.Errorf("the build was over too soon to tell: %v", cmd.ProcessState)
		}
	case <-time.After(300 * time.Millisecond):
		cmd.Process.Kill()
		<-ended
	}
}

package apps

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

// The effects and answers that only the holder of GiveApps has, and the grants and
// decisions in them, by the order in std/App.earth.
const (
	giveOutList, giveOutRead, giveOutPropose                    = 8, 9, 10
	giveInApps, giveInSource, giveInDecided                     = 8, 9, 10
	giveInstalled, giveTurnedDown, giveDoesNotWork, giveTooBusy = 0, 1, 2, 3
	giveTimers, giveTalk, giveAdmin                             = 0, 5, 6
)

// giver is a node with the app Give and a pretend kernel, which has some apps and keeps
// what Give puts forward.
type giver struct {
	*friend
	sources  map[string]string
	proposed []*core.Tagged // label and proposal
}

var giveSource = "module Tab exposing (app)\n" + strings.Repeat("-- a line about the tab\n", 100)

func giveNodes(t *testing.T, names ...string) (*friends, []*giver) {
	t.Helper()
	f := newFriends(t, "Give")
	var out []*giver
	for _, name := range names {
		g := &giver{friend: f.join(name), sources: map[string]string{}}
		out = append(out, g)
		g.serve()
	}
	return f, out
}

// giveTwo is Ana, who has the app tab, and Ben.
func giveTwo(t *testing.T) (f *friends, ana, ben *giver) {
	t.Helper()
	f, all := giveNodes(t, "Ana", "Ben")
	ana, ben = all[0], all[1]
	f.meet(ana.friend, ben.friend)
	ana.has("tab", giveSource)
	return f, ana, ben
}

func (g *giver) has(name, source string) {
	g.sources[name] = source
	g.others = append(g.others, core.Tag(giveOutList))
	g.serve()
}

func giveJust(v core.Value) core.Value { return core.Tag(0, v) }

func (g *giver) infos() core.Value {
	nothing := core.Tag(1)
	infos := []core.Value{core.Tag(0, list(core.Tag(giveAdmin)), core.Bytes(make([]byte, 32)), core.Bytes("boss"), core.Int(9), giveJust(core.Bytes("It has control.")))}
	for name, source := range g.sources {
		h := sha256.Sum256([]byte(source))
		infos = append(infos, core.Tag(0, list(core.Tag(giveTalk, core.Bytes("network"))), core.Bytes(h[:]), core.Bytes(name), core.Int(int64(len(source))), nothing))
	}
	return list(infos...)
}

// serve does what the kernel does for Give, until it asks for nothing more.
func (g *giver) serve() {
	g.t.Helper()
	for len(g.others) > 0 {
		e := g.others[0]
		g.others = g.others[1:]
		switch e.Tag {
		case giveOutList:
			g.give(core.Tag(giveInApps, g.infos()))
		case giveOutRead:
			name, found := text(e.Fields[0]), core.Value(core.Tag(1))
			if source, ok := g.sources[name]; ok {
				found = giveJust(core.Bytes(source))
			}
			g.give(core.Tag(giveInSource, core.Bytes(name), found))
		case giveOutPropose:
			g.proposed = append(g.proposed, e)
		default:
			g.t.Errorf("%s gave the effect %d", g.name, e.Tag)
		}
	}
	g.f.settle()
}

func (g *giver) presses(row, label string) {
	g.t.Helper()
	g.clickIn(g.row(row), label)
	g.serve()
}

func (g *giver) gives(app, person, note string) {
	g.t.Helper()
	g.presses(app, "Choose")
	g.presses(person, "Choose")
	g.typ("Add a note", note)
	g.click("Give it")
	g.serve()
}

// says checks a row, also after a restart, which every stage of a gift must outlive.
func (g *giver) says(row, words string) {
	g.t.Helper()
	g.restart()
	if got := g.row(row).words(); !strings.Contains(got, words) {
		g.t.Errorf("%s shows %q, not %q", g.name, got, words)
	}
}

// decides answers the last proposal, as the kernel does once its owner has clicked.
func (g *giver) decides(tag uint32, fields ...core.Value) {
	g.t.Helper()
	label := g.proposed[len(g.proposed)-1].Fields[0]
	g.give(core.Tag(giveInDecided, label, core.Tag(tag, fields...)))
	g.serve()
}

func (g *giver) rows(start string) (n int) {
	g.screen().find(func(e *element) bool {
		if e.tag == "li" && strings.HasPrefix(e.words(), start) {
			n++
		}
		return false
	})
	return n
}

func giveOffer(id, name, source, note string, asks ...core.Value) core.Value {
	return core.Tag(vList, list(variant("Offer", core.Tag(vBytes, core.Bytes(id)), textValue(name), textValue(source), core.Tag(vList, list(asks...)), textValue(note))))
}

func giveId(n int) string { return fmt.Sprintf("%016d", n) }

func TestGiveAnApp(t *testing.T) {
	t.Parallel()
	_, ana, ben := giveTwo(t)
	ana.says("boss", "Cannot be given. It has control.")
	h := sha256.Sum256([]byte(giveSource))
	ana.says("tab", fmt.Sprintf("Code %x %x %x %x", h[:2], h[2:4], h[4:6], h[6:8]))

	ana.gives("tab", "Ben", "For the holiday money")
	ana.says("tab to Ben", "has not decided yet")
	ben.says("tab from Ana", `Ana offers you this. "For the holiday money"`)

	ben.presses("tab from Ana", "Look at it")
	ben.says("tab from Ana", `Open "new app" in the menu`)
	if len(ben.proposed) != 1 {
		t.Fatalf("%d proposals", len(ben.proposed))
	}
	p := fields(ben.proposed[0].Fields[1]) // asks, from, name, source
	if text(p[1]) != "Ana" || text(p[2]) != "tab" || text(p[3]) != giveSource {
		t.Errorf("the proposal is %s", core.Show(ben.proposed[0]))
	}
	if asks := items(p[0]); len(asks) != 1 || text(fields(asks[0])[0]) != "network" {
		t.Errorf("it asks for %s", core.Show(p[0]))
	}

	// The kernel can lose what was put forward, so it can be done again.
	ben.presses("tab from Ana", "Look at it")
	ben.decides(giveInstalled)
	ben.says("tab from Ana", "Installed.")
	ana.says("tab to Ben", "Installed.")
	ben.decides(giveTurnedDown)
	ana.says("tab to Ben", "Installed.")
	for _, g := range []*giver{ana, ben} {
		if strings.Contains(core.Show(g.save()), "a line about") {
			t.Errorf("%s still keeps the source", g.name)
		}
	}
	t.Logf("highest cost %d", max(ana.mostCost, ben.mostCost))
}

func TestGiveWaitsAndComesOnce(t *testing.T) {
	t.Parallel()
	f, ana, ben := giveTwo(t)

	// Away for a while: it arrives later, and Ben can decide with Ana away.
	ben.away = true
	ana.gives("tab", "Ben", "")
	ana.says("tab to Ben", "On its way.")
	ben.away = false
	f.settle()
	ana.away = true
	ben.presses("tab from Ana", "No thanks")
	ben.says("tab from Ana", "Turned down.")
	ana.says("tab to Ben", "has not decided yet")
	ana.away = false
	f.settle()
	ana.says("tab to Ben", "Turned down.")

	// Lost on the way in, as when Give is not there yet. Later ones wait behind it.
	ana.has("pets", giveSource+"-- pets")
	ana.has("plants", giveSource+"-- plants")
	ben.drop = func(core.Value) bool { return true }
	ana.gives("pets", "Ben", "")
	ana.gives("plants", "Ben", "")
	ben.drop = nil
	ana.presses("pets to Ben", "Send it again")
	for _, name := range []string{"pets", "plants"} {
		ana.says(name+" to Ben", "has not decided yet")
		if n := ben.rows(name + " from Ana"); n != 1 {
			t.Errorf("%d offers of %s", n, name)
		}
	}

	// A hello has every gift without an answer sent again, one at a time.
	largest := 0
	ben.drop = func(v core.Value) bool {
		largest = max(largest, strings.Count(core.Show(v), "module Tab"))
		return false
	}
	f.forge(ben.friend, ana.friend, core.Tag(vList, list(variant("Hello"))))
	if largest != 1 || ben.rows("pets from Ana") != 1 || ben.rows("plants from Ana") != 1 {
		t.Errorf("%d gifts in one message, and Ben shows %s", largest, ben.screen().words())
	}
	ana.says("plants to Ben", "has not decided yet")
}

func TestGiveToSomeoneNew(t *testing.T) {
	t.Parallel()
	f, all := giveNodes(t, "Ana", "Ben", "Cleo")
	ana, ben, cleo := all[0], all[1], all[2]
	if !strings.Contains(ana.screen().words(), "You have no peers yet") {
		t.Errorf("Ana sees %s", ana.screen().words())
	}
	ana.has("tab", giveSource)
	f.meet(ana.friend, ben.friend)
	ben.drop = func(core.Value) bool { return true }
	ana.gives("tab", "Ben", "")
	ben.drop = nil

	// Ben starts over with nothing, and hears of the gift by saying hello.
	ben.instance.app = newInstance(f.p, "Ben", nil, nil).app
	ben.give(core.Tag(inStarted))
	ben.serve()
	ben.says("tab from Ana", "offers you this")

	// An answer from a third peer changes nothing.
	f.meet(ana.friend, cleo.friend)
	ben.presses("tab from Ana", "Look at it")
	label := ben.proposed[0].Fields[0]
	answer := core.Tag(vList, list(variant("Answer", core.Tag(vBytes, label), variant("Installed"))))
	f.forge(cleo.friend, ana.friend, answer)
	ana.says("tab to Ben", "has not decided yet")
	f.forge(ben.friend, ana.friend, answer)
	ana.says("tab to Ben", "Installed.")
	// Nor does a second answer from the right one.
	f.forge(ben.friend, ana.friend, core.Tag(vList, list(variant("Answer", core.Tag(vBytes, label), variant("TurnedDown")))))
	ana.says("tab to Ben", "Installed.")
}

// Without its grant it hears of no apps, and should say why it shows none.
func TestGiveWithoutItsGrant(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Give")
	ana, ben := f.join("Ana"), f.join("Ben")
	f.meet(ana, ben)
	if got := ana.screen().words(); !strings.Contains(got, "Give cannot see your apps.") {
		t.Errorf("Ana sees %s", got)
	}
}

func TestGiveBadOffers(t *testing.T) {
	t.Parallel()
	f, ana, ben := giveTwo(t)
	var answers []string
	ana.drop = func(v core.Value) bool {
		answers = append(answers, core.Show(v))
		return true
	}
	timers, talk := variant("Timers"), variant("Talk", textValue("network"))
	for i, offer := range []core.Value{
		giveOffer(giveId(1), "", "x", ""),
		giveOffer(giveId(2), "a/b", "x", ""),
		giveOffer(giveId(3), "Tab", "x", ""),
		giveOffer(giveId(4), "t\u0430b", "x", ""), // a letter that only looks like an a
		giveOffer(giveId(5), "new app", "x", ""),
		giveOffer(giveId(6), "tab", strings.Repeat("x", 40_001), ""),
		giveOffer(giveId(7), "tab", "x", strings.Repeat("y", 201)),
		giveOffer(giveId(8), "tab", "x", "", slices.Repeat([]core.Value{timers}, 11)...),
		giveOffer(giveId(9), "tab", "x", "", talk, variant("Admin")),
		giveOffer(giveId(10), "tab", "x", "", variant("Everything")),
		core.Tag(vList, list(variant("Offer", core.Tag(vBytes, core.Bytes(giveId(11))), textValue("tab")))),
	} {
		answers = nil
		f.forge(ana.friend, ben.friend, offer)
		if len(answers) != 1 || !strings.Contains(answers[0], "DoesNotWork") {
			t.Errorf("offer %d was answered with %q", i+1, answers)
		}
	}
	for _, odd := range []core.Value{
		textValue("hello"), core.Tag(vInt, core.Int(3)), core.Tag(vList, list()),
		core.Tag(vList, list(textValue("Offer"), variant("Offer"), variant("Answer", timers), variant("Got", timers), variant("Later", timers))),
		giveOffer("short", "tab", "x", ""),
	} {
		answers = nil
		f.forge(ana.friend, ben.friend, odd)
		if len(answers) != 0 {
			t.Errorf("%s was answered with %q", core.Show(odd), answers)
		}
	}
	if n := ben.rows("tab"); n != 0 {
		t.Errorf("Ben shows %s", ben.screen().words())
	}

	// The same offer twice is one, and there is room for five.
	for i := range 7 {
		f.forge(ana.friend, ben.friend, giveOffer(giveId(100+i), "tab", "x", "", timers))
		f.forge(ana.friend, ben.friend, giveOffer(giveId(100+i), "tab", "x", "", timers))
	}
	if n := ben.rows("tab from Ana"); n != 5 {
		t.Errorf("Ben keeps %d offers", n)
	}
	if !strings.Contains(answers[len(answers)-1], "Busy") {
		t.Errorf("the last answer was %s", answers[len(answers)-1])
	}
	t.Logf("highest cost %d", ben.mostCost)
}

func TestGiveToTheBusy(t *testing.T) {
	t.Parallel()
	f, ana, ben := giveTwo(t)
	ana.gives("tab", "Ben", "")
	ben.presses("tab from Ana", "Look at it")
	ben.decides(giveTooBusy)
	if !strings.Contains(ben.banner(), "three new apps") {
		t.Errorf("Ben is told %q", ben.banner())
	}
	ben.presses("tab from Ana", "Look at it")
	ben.decides(giveDoesNotWork, core.Bytes("Line 3, column 1: What is this?"))
	ana.says("tab to Ben", "It does not work there. Line 3, column 1: What is this?")

	// Someone who has too many offers can be asked again later.
	for i := range 5 {
		f.forge(ana.friend, ben.friend, giveOffer(giveId(i), "other", "x", ""))
	}
	ana.has("pets", giveSource)
	ana.gives("pets", "Ben", "")
	ana.says("pets to Ben", "Try again later")
	ben.presses("other from Ana", "No thanks")
	ana.presses("pets to Ben", "Send it again")
	ana.says("pets to Ben", "has not decided yet")

	// Ten may wait at once, until one is forgotten.
	ben.away = true
	for i := range 9 {
		name := fmt.Sprint("app ", i)
		ana.has(name, giveSource)
		ana.gives(name, "Ben", "")
	}
	ana.gives("tab", "Ben", "")
	if !strings.Contains(ana.banner(), "Ten gifts") {
		t.Errorf("Ana is told %q", ana.banner())
	}
	ana.presses("app 3 to Ben", "Forget")
	ana.click("Give it")
	ana.serve()
	if n := ana.rows("tab to Ben"); n != 2 {
		t.Errorf("Ana shows %s", ana.screen().words())
	}
}

// The largest screen and the largest messages must fit what an app may use.
func TestGiveWithALot(t *testing.T) {
	t.Parallel()
	f, ana, ben := giveTwo(t)
	long := strings.Repeat("é\n", 13_000)
	ana.has("tab", long)
	note := strings.Repeat("ü ", 100)
	for i := range 26 {
		if i == 3 { // the rest is about how many there are
			long = "short"
			ana.has("tab", long)
		}
		f.forge(ana.friend, ben.friend, giveOffer(giveId(i), "long name for an app of the longest kind", long, note, variant("WebFetch", core.Tag(vList, list(textValue("example.com"))))))
		ben.presses("long name for an app of the longest kind from Ana", "No thanks")
		ana.gives("tab", "Ben", note)
		ben.presses("tab from Ana", "No thanks")
	}
	if n := ben.rows("tab from Ana") + ben.rows("long name"); n != 50 {
		t.Errorf("Ben keeps %d offers", n)
	}
	_, cost, err := f.p.ev.Apply(ben.part(3), []core.Value{core.Tag(0)}, 2_000_000)
	t.Logf("highest cost of an event %d, of a screen %d, %v", max(ana.mostCost, ben.mostCost), cost, err)
}

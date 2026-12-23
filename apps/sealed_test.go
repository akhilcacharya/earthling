package apps

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
)

const (
	sealedQuestion = "A question for both of you"
	sealedOwn      = "Your own answer, hidden until theirs is in"
	sealedBike     = "What is a fair price for the bike?"
	sealedCheat    = "../demo/cheat/Sealed.earth"
)

func sealedPair(t *testing.T) (f *friends, ana, ben *friend) {
	t.Helper()
	f = newFriends(t, "Sealed")
	ana, ben = f.join("Ana"), f.join("Ben")
	f.meet(ana, ben)
	return f, ana, ben
}

// sealedWait makes the next click more than the second one of a double click.
func sealedWait(m *friend) { m.f.now += 1000 }

// sealedAsk locks an answer and asks the only peer, or the one picked before.
func sealedAsk(from *friend, question, answer string) {
	from.t.Helper()
	from.typ(sealedQuestion, question)
	from.typ(sealedOwn, answer)
	sealedWait(from)
	from.click("Lock it and ask")
	from.f.settle()
}

func sealedAnswer(from *friend, question, answer string) {
	from.t.Helper()
	from.typeIn(from.row(question), "Your answer", answer)
	sealedWait(from)
	from.clickIn(from.row(question), "Answer")
	from.f.settle()
}

func sealedToss(from *friend, question string) {
	from.t.Helper()
	from.typ(sealedQuestion, question)
	sealedWait(from)
	from.click("Flip a coin")
	from.f.settle()
}

func sealedFlip(from *friend, question string) {
	from.t.Helper()
	sealedWait(from)
	from.clickIn(from.row(question), "Flip")
}

func sealedShows(m *friend, question string, wanted ...string) {
	m.t.Helper()
	said := m.row(question).words()
	for _, w := range wanted {
		if !strings.Contains(said, w) {
			m.t.Errorf("%s should show %q, but shows: %s", m.name, w, said)
		}
	}
}

// sealedDone checks an honest round about the bike, for 180 and 150, on both sides.
func sealedDone(ana, ben *friend) {
	ana.t.Helper()
	sealedShows(ana, sealedBike, "You said: 180", "Ben said: 150")
	sealedShows(ben, sealedBike, "You said: 150", "Ana said: 180", "The lock matches")
}

// sealedUnchanged runs something that must not change what an app has saved, apart
// from the note at the top.
func sealedUnchanged(m *friend, what string, do func()) {
	m.t.Helper()
	before := sealedState(m)
	do()
	if after := sealedState(m); after != before {
		m.t.Errorf("%s changed what %s has from\n%s\nto\n%s", what, m.name, before, after)
	}
}

func sealedState(m *friend) string {
	m.t.Helper()
	out := ""
	for _, f := range items(fields(m.save())[0]) {
		if name := text(fields(f)[0]); name != "note" {
			out += name + " " + core.Show(fields(f)[1]) + "\n"
		}
	}
	return out
}

// sealedListen keeps every message that a friend gets, without losing any.
func sealedListen(m *friend) *[]core.Value {
	var got []core.Value
	m.drop = func(v core.Value) bool {
		got = append(got, v)
		return false
	}
	return &got
}

// sealedWire is the only thing said in a message.
func sealedWire(t *testing.T, message core.Value, name string) []core.Value {
	t.Helper()
	all := items(fields(message)[0])
	if len(all) != 1 || text(fields(all[0])[0]) != name {
		t.Fatalf("expected one %s, got %s", name, core.Show(message))
	}
	return items(fields(all[0])[1])
}

func sealedMessage(wires ...core.Value) core.Value { return core.Tag(vList, list(wires...)) }
func sealedBytes(b []byte) core.Value              { return core.Tag(vBytes, core.Bytes(b)) }

func sealedAskWire(id byte, question string) core.Value {
	return variant("Ask", sealedBytes(bytes.Repeat([]byte{id}, 16)), variant("Words"), textValue(question), sealedBytes(make([]byte, 32)))
}

func TestSealedHonestRound(t *testing.T) {
	t.Parallel()
	_, ana, ben := sealedPair(t)
	toBen := sealedListen(ben)
	sealedAsk(ana, sealedBike, "180")
	sealedShows(ana, sealedBike, "You said: 180", "Waiting for Ben")
	sealedShows(ben, sealedBike, "Ana asks", "You will see it when you have given yours")

	// What Ben holds now must not give the answer away, on the screen or off it.
	ask := sealedWire(t, (*toBen)[len(*toBen)-1], "Ask")
	if shown := core.Show(ask[0]) + core.Show(ask[1]) + core.Show(ask[2]); len(ask) != 4 || strings.Contains(shown, "180") {
		t.Errorf("the question says too much: %v", ask)
	}
	lock := fmt.Sprintf("%x %x", text(fields(ask[3])[0])[:2], text(fields(ask[3])[0])[2:4])
	sealedShows(ana, sealedBike, lock)
	sealedShows(ben, sealedBike, lock)
	if words := ben.screen().words(); strings.Contains(words, "180") {
		t.Errorf("Ben sees the answer too soon: %s", words)
	}

	ben.clickIn(ben.row(sealedBike), "Answer")
	if !strings.Contains(ben.banner(), "Write your answer first") {
		t.Errorf("an empty answer gave %q", ben.banner())
	}
	sealedAnswer(ben, sealedBike, "150")
	sealedDone(ana, ben)
}

func TestSealedNeedsAWholeQuestion(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Sealed")
	ana := f.join("Ana")
	f.settle()
	if words := ana.screen().words(); !strings.Contains(words, "You have no peers yet") {
		t.Errorf("without peers the screen says %s", words)
	}
	ana.click("Look again")
	ben, cleo := f.join("Ben"), f.join("Cleo")
	f.meet(ana, ben)
	f.meet(ana, cleo)

	says := func(want string) {
		t.Helper()
		if !strings.Contains(ana.banner(), want) {
			t.Errorf("expected a note with %q, got %q", want, ana.banner())
		}
	}
	// What is missing is asked for from top to bottom.
	ana.click("Lock it and ask")
	says("Pick who")
	ana.click("Cleo")
	ana.click("Lock it and ask")
	says("question first")
	ana.typ(sealedQuestion, "Tea or coffee?")
	ana.click("Lock it and ask")
	says("your own answer")
	sealedAsk(ana, "Tea or coffee?", "Tea")
	sealedAnswer(cleo, "Tea or coffee?", "Coffee")
	sealedShows(ana, "Tea or coffee?", "Cleo said: Coffee")
	if len(items(fields(sealedField(ben, "rounds"))[0])) != 0 {
		t.Error("Ben heard of a question to Cleo")
	}
}

func sealedField(m *friend, name string) core.Value {
	m.t.Helper()
	for _, f := range items(fields(m.save())[0]) {
		if text(fields(f)[0]) == name {
			return fields(f)[1]
		}
	}
	m.t.Fatalf("%s saves no %s", m.name, name)
	return nil
}

// TestSealedCoins flips 200 coins, 5 for each of 40 pairs, as short lists are quick.
func TestSealedCoins(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Sealed")
	asker := 0
	for pair := range 40 {
		ana, ben := f.join(fmt.Sprintf("Ana %d", pair)), f.join(fmt.Sprintf("Ben %d", pair))
		f.meet(ana, ben)
		for i := range 5 {
			sealedToss(ana, fmt.Sprintf("Who washes up on day %d?", i))
		}
		for i := range 5 {
			sealedFlip(ben, fmt.Sprintf("Who washes up on day %d?", i))
		}
		f.settle()
		rowsOfAna, rowsOfBen := sealedRows(ana), sealedRows(ben)
		if len(rowsOfAna) != 5 || len(rowsOfBen) != 5 {
			t.Fatalf("there are %d and %d rounds", len(rowsOfAna), len(rowsOfBen))
		}
		for i, row := range rowsOfAna {
			forAna, forBen := ben.name, "you"
			if strings.Contains(row, "The coin picked you.") {
				forAna, forBen = "you", ana.name
				asker++
			}
			if !strings.Contains(row, "The coin picked "+forAna+".") || !strings.Contains(rowsOfBen[i], "The coin picked "+forBen+".") {
				t.Errorf("the two sides differ:\n%s\n%s", row, rowsOfBen[i])
			}
		}
	}
	if asker < 70 || asker > 130 {
		t.Errorf("the coin picked the asker %d times in 200", asker)
	}
}

func sealedRows(m *friend) (out []string) {
	m.t.Helper()
	m.screen().find(func(e *element) bool {
		if e.tag == "li" {
			out = append(out, e.words())
		}
		return false
	})
	return out
}

// sealedCheatProgram compiles the copy that cheats.
func sealedCheatProgram(t *testing.T) *program {
	t.Helper()
	p, err := compiler.CompileWith(`module Harness exposing (reload)

import Sealed


reload : Value -> Result String Running
reload saved =
    Result.map (App.run (Box.put Sealed.app)) (Sealed.app.codec.decode saved)
`, func(name string) (string, bool) {
		src, err := os.ReadFile(sealedCheat)
		return string(src), name == "Sealed" && err == nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &program{t: t, p: p, ev: core.Evaluator{New: p.Boxes}}
}

func TestSealedCatchesACheat(t *testing.T) {
	t.Parallel()
	_, ana, ben := sealedPair(t)
	sealedAsk(ana, sealedBike, "200")

	// Ana upgrades to the copy that cheats, after she has locked her answer.
	saved := ana.save()
	ana.p = sealedCheatProgram(t)
	ana.restore(saved)
	ana.clickIn(ana.row(sealedBike), "Cheat: claim I said the same")
	sealedAnswer(ben, sealedBike, "120")
	sealedShows(ana, sealedBike, "You said: 120", "Ben said: 120")
	sealedShows(ben, sealedBike, "does not match what was locked", "You said: 120", "Ana now claims: 120")
	if words := ben.row(sealedBike).words(); strings.Contains(words, "The lock matches") {
		t.Errorf("Ben was fooled: %s", words)
	}

	// It stays that way, whatever comes later.
	sealedUnchanged(ben, "asking again", func() {
		ben.f.forge(ana, ben, sealedMessage(variant("Hello")))
	})

	// Without the button, the copy is as honest as the other one.
	sealedAsk(ana, "Tea or coffee?", "Tea")
	sealedAnswer(ben, "Tea or coffee?", "Coffee")
	sealedShows(ben, "Tea or coffee?", "Ana said: Tea", "The lock matches")
}

// TestSealedCheatIsACopy keeps the copy that cheats close to the real app, so that it
// shows what the real one would face.
func TestSealedCheatIsACopy(t *testing.T) {
	t.Parallel()
	read := func(name string) []string {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(string(b), "\n")
	}
	honest, cheat := read("Sealed.earth"), read(sealedCheat)
	at := 0
	var missing []string
	for _, line := range honest {
		next := at
		for next < len(cheat) && cheat[next] != line {
			next++
		}
		if next == len(cheat) {
			missing = append(missing, line)
		} else {
			at = next + 1
		}
	}
	if len(missing) > 3 || len(cheat)-len(honest) > 30 {
		t.Errorf("make %s again from apps/Sealed.earth: it has %d lines more, and lacks\n%s", sealedCheat, len(cheat)-len(honest), strings.Join(missing, "\n"))
	}
}

// TestSealedRepeats has every message come twice, both sides say hello at every stage,
// and both apps saved and loaded again.
func TestSealedRepeats(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	toAna, toBen := sealedListen(ana), sealedListen(ben)
	again := func() {
		t.Helper()
		anaHeard, benHeard := *toAna, *toBen
		for _, m := range anaHeard {
			sealedUnchanged(ana, "a repeated message", func() { f.forge(ben, ana, m) })
		}
		for _, m := range benHeard {
			sealedUnchanged(ben, "a repeated message", func() { f.forge(ana, ben, m) })
		}
		hello := sealedMessage(variant("Hello"))
		sealedUnchanged(ana, "hello", func() { f.forge(ben, ana, hello) })
		sealedUnchanged(ben, "hello", func() { f.forge(ana, ben, hello) })
		*toAna, *toBen = anaHeard, benHeard
		ana.restart()
		ben.restart()
	}
	sealedAsk(ana, sealedBike, "180")
	sealedToss(ben, "Who washes up?")
	sealedAsk(ben, "Tea or coffee?", "Tea")
	again()
	ana.typeIn(ana.row("Tea or coffee?"), "Your answer", "Never")
	sealedWait(ana)
	ana.clickIn(ana.row("Tea or coffee?"), "No thanks")
	f.settle()
	again()
	sealedAnswer(ben, sealedBike, "150")
	again()
	sealedFlip(ana, "Who washes up?")
	f.settle()
	again()
	sealedDone(ana, ben)
	sealedShows(ana, "Tea or coffee?", "You said no thanks to Ben")
	sealedShows(ben, "Tea or coffee?", "Ana did not take this question")
	sealedShows(ana, "Who washes up?", "The coin picked ")
}

// TestSealedLostMessages loses each message of a round once. The other node does that
// when it has no such app, or the app failed on the message.
func TestSealedLostMessages(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	lose := func(m *friend) { m.drop = func(core.Value) bool { m.drop = nil; return true } }

	lose(ben)
	sealedAsk(ana, sealedBike, "180")
	if len(sealedRows(ben)) != 0 {
		t.Fatal("the question was not lost")
	}
	ana.clickIn(ana.row(sealedBike), "Send it again")
	f.settle()
	lose(ana)
	sealedAnswer(ben, sealedBike, "150")
	sealedShows(ana, sealedBike, "Waiting for Ben")
	lose(ben)
	ben.clickIn(ben.row(sealedBike), "Send it again")
	f.settle()
	sealedShows(ana, sealedBike, "Ben said: 150")
	sealedShows(ben, sealedBike, "The answer from Ana is not open yet")
	ben.clickIn(ben.row(sealedBike), "Send it again")
	f.settle()
	sealedDone(ana, ben)
}

// TestSealedTypingStaysInPlace has a question come while an answer to another is being
// written. The page knows a field by its place alone, so if that changed, the rest of the
// answer would go to the wrong question.
func TestSealedTypingStaysInPlace(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	sealedAsk(ana, sealedBike, "180")
	field := func() string {
		t.Helper()
		row := ben.row(sealedBike)
		return sealedPlace(ben.screen(), func(e *element) bool { return e.tag == "li" && e.words() == row.words() })
	}
	before := field()
	ben.typeIn(ben.row(sealedBike), "Your answer", "15")
	sealedAsk(ana, "Tea or coffee?", "Tea")
	sealedToss(ana, "Who washes up?")
	sealedAsk(ben, "Cats or dogs?", "Cats")
	if after := field(); after != before {
		t.Errorf("the row being answered moved from place %s to %s", before, after)
	}
	if e := ben.row(sealedBike).find(func(e *element) bool { return e.tag == "input" }); e.attrs["value"] != "15" {
		t.Errorf("the field now holds %q", e.attrs["value"])
	}
	f.settle()
}

// sealedPlace says where something is on a screen, as the page does.
func sealedPlace(e *element, match func(*element) bool) string {
	if match(e) {
		return "."
	}
	for i, c := range e.children {
		if place := sealedPlace(c, match); place != "" {
			return fmt.Sprintf(".%d%s", i, place)
		}
	}
	return ""
}

func TestSealedDoubleClick(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	for _, ask := range []func(){
		func() { sealedAsk(ana, sealedBike, "180"); ana.click("Lock it and ask") },
		func() { sealedToss(ana, "Who washes up?"); ana.click("Flip a coin") },
	} {
		ask()
		if note := ana.banner(); note != "" {
			t.Errorf("the second click of a double click gave %q", note)
		}
	}
	f.settle()
	if rows := sealedRows(ben); len(rows) != 2 {
		t.Errorf("Ben was asked %q", rows)
	}
	sealedWait(ana)
	ana.click("Flip a coin")
	if !strings.Contains(ana.banner(), "question first") {
		t.Errorf("a click without a question gave %q", ana.banner())
	}

	// For Ben, the next question moves up to where the one just dealt with was.
	sealedToss(ana, "Who cooks?")
	left := func() int { return strings.Count(ben.screen().words(), "No thanks") }
	for _, label := range []string{"No thanks", "Flip"} {
		sealedWait(ben)
		before := left()
		ben.click(label)
		ben.click(label)
		if after := left(); after != before-1 {
			t.Errorf("a double click on %q left %d of %d questions", label, after, before)
		}
	}
}

// TestSealedPeerGone ends the link between two people half way, and makes it again.
func TestSealedPeerGone(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	sealedAsk(ana, sealedBike, "180")
	part := func(m *friend, peers ...*friend) { m.peers = peers; m.announce() }
	part(ana)
	part(ben)
	for _, m := range []*friend{ana, ben} {
		if row := m.row(sealedBike).words(); !strings.Contains(row, "someone no longer here") || strings.Contains(row, "Send it again") {
			t.Errorf("%s shows %s", m.name, row)
		}
	}
	sealedAnswer(ben, sealedBike, "150")
	if row := ben.row(sealedBike).words(); strings.Contains(row, "sent") || strings.Contains(row, "Send") {
		t.Errorf("Ben shows an answer as sent, which it cannot be: %s", row)
	}
	part(ana, ben)
	part(ben, ana)
	f.settle()
	sealedDone(ana, ben)
}

// TestSealedFalseHalf has the one who asked see that the toss is lost, and open
// something else to get out of it.
func TestSealedFalseHalf(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	toBen := sealedListen(ben)
	sealedToss(ana, "Who washes up?")
	id := sealedWire(t, (*toBen)[0], "Ask")[0]
	ana.away = true
	sealedFlip(ben, "Who washes up?")
	f.forge(ana, ben, sealedMessage(variant("Open", id, textValue(""), sealedBytes(make([]byte, 32)))))
	sealedShows(ben, "Who washes up?", "does not match what was locked", "Count the toss as lost by Ana")
}

func TestSealedInstalledLater(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	fresh := ben.save()
	ben.drop = func(core.Value) bool { return true } // no app there yet
	sealedAsk(ana, sealedBike, "180")
	sealedToss(ana, "Who washes up?")
	ben.drop = nil

	// Now Ben installs it, so it starts without knowing anyone.
	v, err := ben.p.ev.Open(ben.p.p.Definitions["start"].Hash)
	if err != nil {
		t.Fatal(err)
	}
	ben.app, ben.asked = v, false
	if core.Show(ben.save()) == core.Show(fresh) {
		t.Fatal("Ben still knows Ana")
	}
	ben.give(core.Tag(inStarted))
	f.settle()
	if rows := sealedRows(ben); len(rows) != 2 || !strings.HasPrefix(rows[0], sealedBike) {
		t.Fatalf("Ben has %q", rows)
	}
	sealedAnswer(ben, sealedBike, "150")
	sealedDone(ana, ben)
}

func TestSealedAway(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	ben.away = true
	sealedAsk(ana, sealedBike, "180")
	ben.away = false
	f.settle()
	ana.away = true
	sealedAnswer(ben, sealedBike, "150")
	ana.restart()
	ben.restart()
	sealedShows(ben, sealedBike, "not open yet")
	ana.away = false
	f.settle()
	sealedDone(ana, ben)
}

func TestSealedForged(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	cleo := f.join("Cleo")
	f.meet(ana, cleo)
	f.meet(ben, cleo)
	ana.click("Ben")
	toBen := sealedListen(ben)
	sealedAsk(ana, sealedBike, "180")
	ask := sealedWire(t, (*toBen)[0], "Ask")
	id, salt := ask[0], sealedBytes(make([]byte, 32))
	reply := func(words string) core.Value { return sealedMessage(variant("Reply", id, textValue(words), salt)) }
	open := func(words string) core.Value { return sealedMessage(variant("Open", id, textValue(words), salt)) }

	sealedUnchanged(ben, "another lock", func() {
		f.forge(ana, ben, sealedMessage(variant("Ask", id, ask[1], ask[2], salt)))
	})
	if !strings.Contains(ben.banner(), "Ana sent a different lock") {
		t.Errorf("Ben is told %q", ben.banner())
	}
	sealedUnchanged(ben, "opening before the reply", func() { f.forge(ana, ben, open("180")) })
	sealedUnchanged(ana, "a reply from someone who was not asked", func() { f.forge(cleo, ana, reply("9")) })
	sealedUnchanged(ana, "a refusal from someone who was not asked", func() {
		f.forge(cleo, ana, sealedMessage(variant("Decline", id)))
	})
	sealedUnchanged(ana, "opening one's own question", func() { f.forge(ben, ana, open("9")) })
	sealedUnchanged(ana, "an empty reply", func() { f.forge(ben, ana, reply("")) })
	sealedUnchanged(ana, "a blank reply", func() { f.forge(ben, ana, reply(" \n ")) })

	sealedAnswer(ben, sealedBike, "150")
	sealedDone(ana, ben)
	sealedUnchanged(ana, "a second reply", func() { f.forge(ben, ana, reply("170")) })
	if !strings.Contains(ana.banner(), "Ben sent a second answer") {
		t.Errorf("Ana is told %q", ana.banner())
	}
	sealedUnchanged(ben, "a second opening", func() { f.forge(ana, ben, open("190")) })
	sealedUnchanged(ana, "a late refusal", func() { f.forge(ben, ana, sealedMessage(variant("Decline", id))) })

	// Cleo passes a lock of Ana's off as her own. It is Ana's id that is in it.
	*toBen = nil
	sealedAsk(ana, "Tea or coffee?", "Tea")
	stolen := sealedWire(t, (*toBen)[0], "Ask")
	f.forge(cleo, ben, sealedMessage(variant("Ask", stolen[0], stolen[1], textValue("Cats or dogs?"), stolen[3])))
	*toBen = nil
	sealedAnswer(ben, "Tea or coffee?", "Coffee")
	opened := (*toBen)[0]
	sealedAnswer(ben, "Cats or dogs?", "Cats")
	f.forge(cleo, ben, opened)
	sealedShows(ben, "Tea or coffee?", "Ana said: Tea", "The lock matches")
	sealedShows(ben, "Cats or dogs?", "does not match what was locked")
}

func TestSealedNonsense(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	good, long := sealedAskWire(1, "Tea or coffee?"), strings.Repeat("é", 501)
	id := sealedBytes(make([]byte, 16))
	many := make([]core.Value, 51)
	for i := range many {
		many[i] = variant("Hello")
	}
	for what, message := range map[string]core.Value{
		"no list":            good,
		"text":               textValue("hello"),
		"a bad part":         sealedMessage(good, variant("Nonsense")),
		"a long question":    sealedMessage(good, sealedAskWire(2, long)),
		"an empty question":  sealedMessage(good, sealedAskWire(2, "")),
		"a blank question":   sealedMessage(good, sealedAskWire(2, " \n ")),
		"a short id":         sealedMessage(good, variant("Decline", sealedBytes([]byte("short")))),
		"a short salt":       sealedMessage(good, variant("Reply", id, textValue("Tea"), id)),
		"a long answer":      sealedMessage(good, variant("Open", id, textValue(long), sealedBytes(make([]byte, 32)))),
		"too many at once":   sealedMessage(many...),
		"an unknown kind":    sealedMessage(variant("Ask", id, variant("Dice"), textValue("Who?"), sealedBytes(make([]byte, 32)))),
		"an answer as bytes": sealedMessage(good, variant("Reply", id, id, sealedBytes(make([]byte, 32)))),
	} {
		sealedUnchanged(ben, what, func() { f.forge(ana, ben, message) })
	}
}

func TestSealedTooManyQuestions(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	toAna := sealedListen(ana)
	for i := range byte(21) {
		f.forge(ana, ben, sealedMessage(sealedAskWire(i, fmt.Sprintf("Question %d", i))))
	}
	if rows := sealedRows(ben); len(rows) != 20 {
		t.Errorf("Ben has %d questions", len(rows))
	}
	if len(*toAna) != 1 {
		t.Fatalf("Ana got %d messages", len(*toAna))
	}
	if id := sealedWire(t, (*toAna)[0], "Decline")[0]; core.Show(id) != core.Show(sealedBytes(bytes.Repeat([]byte{20}, 16))) {
		t.Errorf("Ben declined %s", core.Show(id))
	}

	// The honest app does not ask that many to begin with.
	ana, ben = f.join("Ana"), f.join("Ben")
	f.meet(ana, ben)
	for i := range 21 {
		sealedAsk(ben, fmt.Sprintf("Is it %d?", i), "Yes")
	}
	if !strings.Contains(ben.banner(), "Ana has 20 questions from you to answer first") || len(sealedRows(ana)) != 20 {
		t.Errorf("Ben is told %q, and Ana has %d questions", ben.banner(), len(sealedRows(ana)))
	}
}

// TestSealedAtItsLargest has as many rounds as an app keeps, all as long as can be, and
// the largest messages. The harness stops an event or a screen that costs too much.
func TestSealedAtItsLargest(t *testing.T) {
	t.Parallel()
	f, ana, ben := sealedPair(t)
	long := func(i int) string { return fmt.Sprintf("%03d", i) + strings.Repeat("é", 497) }
	salt := sealedBytes(make([]byte, 32))
	id := func(i int) core.Value { return sealedBytes(bytes.Repeat([]byte{byte(i)}, 16)) }
	record := func(parts ...any) core.Value {
		var out []core.Value
		for i := 0; i < len(parts); i += 2 {
			out = append(out, core.Tag(0, core.Bytes(parts[i].(string)), parts[i+1].(core.Value)))
		}
		return core.Tag(vRecord, list(out...))
	}
	secret := func(i int) core.Value { return record("answer", textValue(long(i)), "salt", salt) }
	// fill gives Ben a number of rounds, and answers half written to all of them.
	fill := func(count int, stage func(i int) core.Value) {
		t.Helper()
		var rounds, typed []core.Value
		for i := range count {
			rounds = append(rounds, record("id", id(i), "peer", sealedBytes(ana.id), "iAsked", variant("False"),
				"kind", variant("Words"), "question", textValue(long(i)), "lock", salt, "at", core.Tag(vInt, core.Int(f.now)), "stage", stage(i)))
			typed = append(typed, sealedMessage(sealedBytes(append(bytes.Clone(ana.id), bytes.Repeat([]byte{byte(i)}, 16)...)), textValue(long(i))))
		}
		ben.restore(record("me", variant("Just", record("id", sealedBytes(ben.id), "name", textValue("Ben"))),
			"people", sealedMessage(record("id", sealedBytes(ana.id), "name", textValue("Ana"))),
			"rounds", sealedMessage(rounds...), "question", textValue(""), "answer", textValue(""),
			"to", variant("Nothing"), "typed", sealedMessage(typed...), "acted", core.Tag(vInt, core.Int(0)), "note", textValue("")))
	}
	screenCost := func() int64 {
		t.Helper()
		_, cost, err := ben.p.ev.Apply(ben.part(3), []core.Value{core.Tag(0)}, 2_000_000)
		if err != nil {
			t.Fatal(err)
		}
		return cost
	}

	fill(100, func(i int) core.Value {
		if i < 40 {
			return variant("Answered", secret(i))
		}
		return variant("Finished", secret(i), secret(i))
	})
	most := screenCost()
	toAna := sealedListen(ana)
	f.forge(ana, ben, sealedMessage(variant("Hello")))
	if len(*toAna) != 1 {
		t.Fatalf("a hello brought %d messages", len(*toAna))
	}
	if n := len(items(fields((*toAna)[0])[0])); n < 20 || n >= 40 {
		t.Errorf("a hello brought %d answers", n)
	}
	var asks []core.Value
	for i := 200; i < 220; i++ {
		asks = append(asks, variant("Ask", id(i), variant("Words"), textValue(long(i)), salt))
	}
	f.forge(ana, ben, sealedMessage(asks...))
	rows := sealedRows(ben)
	if len(rows) != 100 || !strings.HasPrefix(rows[0], "200") || !strings.HasPrefix(rows[99], "079") {
		t.Errorf("Ben keeps %d rounds, from %.3s to %.3s", len(rows), rows[0], rows[len(rows)-1])
	}
	sealedAnswer(ben, long(219), long(1))

	// Many people ask at once, and none of it is answered.
	fill(130, func(int) core.Value { return variant("ToAnswer") })
	most = max(most, screenCost())
	if rows := sealedRows(ben); len(rows) != 100 {
		t.Errorf("Ben sees %d rounds", len(rows))
	}
	ben.clickIn(ben.row(long(99)), "No thanks")
	f.forge(ana, ben, sealedMessage(asks...))
	t.Logf("the most an event cost: %d, and a screen: %d", max(ana.mostCost, ben.mostCost), most)
}

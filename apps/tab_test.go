package apps

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/akhilcacharya/earthling/core"
)

// tabPair is two friends who have met.
func tabPair(t *testing.T) (f *friends, ana, ben *friend) {
	t.Helper()
	f = newFriends(t, "Tab")
	ana, ben = f.join("Ana"), f.join("Ben")
	f.meet(ana, ben)
	return f, ana, ben
}

// tabWrite fills in the form on the first screen. It does not press Add.
func tabWrite(m *friend, amount, what, how string, with ...string) {
	m.t.Helper()
	m.typ("Amount, such as 12.50", amount)
	m.typ("What for", what)
	m.click(how)
	for _, name := range with {
		m.click(name)
	}
}

func tabAdd(m *friend, amount, what, how string, with ...string) {
	m.t.Helper()
	tabWrite(m, amount, what, how, with...)
	m.click("Add")
	m.f.settle()
	m.f.now += 1000
}

func (m *friend) tabAnswer(what, answer string) {
	m.t.Helper()
	m.clickIn(m.row(what), answer)
	m.f.settle()
}

func (m *friend) tabRow(name, want string) {
	m.t.Helper()
	if got := m.row(name).words(); got != name+" "+want+" Open" {
		m.t.Errorf("%s shows %q, not %q", m.name, got, want)
	}
}

// tabOpen gives what the tab with a friend says, and goes back to the first screen.
func (m *friend) tabOpen(name string) string {
	m.t.Helper()
	m.clickIn(m.row(name), "Open")
	words := m.screen().words()
	m.click("All tabs")
	return words
}

func (m *friend) tabCheck(name string) string {
	m.t.Helper()
	words := m.tabOpen(name)
	_, after, found := strings.Cut(words, "Check: ")
	if !found {
		m.t.Fatalf("%s shows no check: %s", m.name, words)
	}
	return after[:9]
}

// tabSame checks that both sides hold the same lines.
func tabSame(a, b *friend) {
	a.t.Helper()
	one, two := a.tabCheck(b.name), b.tabCheck(a.name)
	if one != two || one == "0000 0000" {
		a.t.Errorf("%s has the check %s and %s has %s", a.name, one, b.name, two)
	}
}

func (m *friend) tabShows(want bool, words string) {
	m.t.Helper()
	if all := m.screen().words(); strings.Contains(all, words) != want {
		m.t.Errorf("%s should show %q: %v. It shows %s", m.name, words, want, all)
	}
}

func tabLine(id string, pence int64, what string, at int64) core.Value {
	h := sha256.Sum256([]byte(id))
	return variant("Propose", core.Tag(vBytes, core.Bytes(h[:16])), core.Tag(vInt, core.Int(pence)), textValue(what), core.Tag(vInt, core.Int(at)))
}

func tabYes(yes bool) core.Value {
	if yes {
		return variant("True")
	}
	return variant("False")
}

func tabMessage(items ...core.Value) core.Value { return core.Tag(vList, list(items...)) }

// tabItems counts the items of one kind in a message.
func tabItems(v core.Value, kind string) (n int) {
	for _, item := range items(fields(v)[0]) {
		if text(fields(item)[0]) == kind {
			n++
		}
	}
	return n
}

func TestTabMoney(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Tab")
	ana := f.join("Ana")
	f.settle()
	ana.tabShows(true, "You have no peers yet")
	ana.click("Look again")
	f.settle()
	for _, name := range []string{"Sam", "Kim", "Lee"} {
		ana.typ("Their name", name)
		ana.click("Keep a tab for them")
	}
	ana.typ("Their name", "Sam")
	ana.click("Keep a tab for them")
	if got := ana.banner(); got != "You already keep a tab for Sam." {
		t.Errorf("a second Sam gave %q", got)
	}
	tabWrite(ana, "", "Tea", "They owe it all", "Sam")
	for _, c := range [][2]string{
		{"12", "12.00"}, {"12.5", "12.50"}, {" 12.50 ", "12.50"}, {"0.01", "0.01"}, {"1000000", "1000000.00"},
		{"0", ""}, {"-3", ""}, {"1.234", ""}, {".5", ""}, {"a", ""}, {"", ""}, {"-0.50", ""}, {"5.-1", ""}, {"5.", ""},
		{"1.2.3", ""}, {"1000000.01", ""}, {strings.Repeat("9", 5000), ""},
	} {
		ana.typ("Amount, such as 12.50", c[0])
		ana.tabShows(c[1] != "", "Sam owes you "+c[1]+".")
		if c[1] == "" {
			ana.click("Add")
			if got := ana.banner(); !strings.HasPrefix(got, "Write the amount") {
				t.Errorf("%.20q gave %q", c[0], got)
			}
		}
	}
	ana.click("Sam")

	tabWrite(ana, "10.00", "Lunch", "Split evenly", "Sam", "Kim", "Lee")
	ana.tabShows(true, "Sam, Kim and Lee each owe you 2.50.")
	ana.typ("Amount, such as 12.50", "10.01")
	ana.click("Add")
	for _, name := range []string{"Sam", "Kim", "Lee"} {
		ana.tabRow(name, name+" owes you 2.50")
	}
	tabWrite(ana, "0.03", "Dust", "Split evenly", "Sam", "Kim", "Lee")
	ana.click("Add")
	if got := ana.banner(); !strings.HasPrefix(got, "That is too little") {
		t.Errorf("three among four gave %q", got)
	}
	for _, name := range []string{"Kim", "Lee"} {
		ana.click(name)
	}
	ana.typ("Amount, such as 12.50", "4.75")
	ana.click("I owe it all")
	ana.click("Add")
	ana.tabRow("Sam", "You owe Sam 2.25")
	if words := ana.tabOpen("Sam"); !strings.Contains(words, "Only you keep this one.") || strings.Contains(words, "Check:") {
		t.Errorf("a tab kept alone says %s", words)
	}
	ana.clickIn(ana.row("Sam"), "Open")
	ana.click("Settle up")
	ana.click("All tabs")
	ana.tabRow("Sam", "Even")
	ana.restart()
	ana.tabRow("Kim", "Kim owes you 2.50")
}

func TestTabAgree(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	tabAdd(ana, "60.00", "Dinner", "Split evenly", "Ben")
	ana.tabRow("Ben", "Even. 1 waiting for Ben")
	ben.tabRow("Ana", "Even. 1 waiting for you")
	ben.tabShows(true, "Dinner Ana says you owe 30.00 Agree Refuse")
	ben.tabAnswer("Dinner", "Agree")
	ana.tabRow("Ben", "Ben owes you 30.00")
	ben.tabRow("Ana", "You owe Ana 30.00")
	tabSame(ana, ben)
	before := ana.tabCheck("Ben")

	tabAdd(ben, "900", "Yacht", "They owe it all", "Ana")
	ana.tabAnswer("Yacht", "Refuse")
	ana.tabRow("Ben", "Ben owes you 30.00")
	ben.tabRow("Ana", "You owe Ana 30.00")
	tabSame(ana, ben)
	if ana.tabCheck("Ben") != before || !strings.Contains(ben.tabOpen("Ana"), "Refused Yacht Ana owes you 900.00") {
		t.Errorf("after refusing, Ben sees %s", ben.tabOpen("Ana"))
	}

	// What is sent while the other is away waits, and comes once.
	ben.away = true
	tabAdd(ana, "12.00", "Taxi", "They owe it all", "Ben")
	ben.restart()
	ana.restart()
	ana.tabRow("Ben", "Ben owes you 30.00. 1 waiting for Ben")
	ben.away = false
	f.settle()
	ben.tabRow("Ana", "You owe Ana 30.00. 1 waiting for you")
	ben.tabAnswer("Taxi", "Agree")

	ana.clickIn(ana.row("Ben"), "Open")
	ana.click("Settle up")
	f.settle()
	ana.click("All tabs")
	ben.tabShows(true, "Settled up Ana says you are owed 42.00, which makes you even")
	ben.tabAnswer("Settled up", "Agree")
	ana.tabRow("Ben", "Even")
	ben.tabRow("Ana", "Even")
	tabSame(ana, ben)
	t.Logf("highest cost %d", max(ana.mostCost, ben.mostCost))
}

func TestTabOrder(t *testing.T) {
	t.Parallel()
	_, ana, ben := tabPair(t)
	tabAdd(ana, "5", "First", "They owe it all", "Ben")
	tabAdd(ben, "7", "Second", "They owe it all", "Ana")
	ben.away = true
	ben.tabAnswer("First", "Agree")
	ana.tabAnswer("Second", "Agree")
	ben.away = false
	ana.f.settle()
	ana.tabRow("Ben", "You owe Ben 2.00")
	ben.tabRow("Ana", "Ana owes you 2.00")
	tabSame(ana, ben)
}

func TestTabTwice(t *testing.T) {
	t.Parallel()
	_, ana, ben := tabPair(t)
	for _, m := range []*friend{ana, ben} {
		other := map[*friend]*friend{ana: ben, ben: ana}[m]
		m.drop = func(v core.Value) bool {
			m.hear(variant("Peers.From", peerValue(other.id, m.names[other]), v))
			before := core.Show(m.save())
			m.hear(variant("Peers.From", peerValue(other.id, m.names[other]), v))
			if core.Show(m.save()) != before {
				t.Errorf("%s changed at the second of the same message", m.name)
			}
			return true
		}
	}
	tabAdd(ana, "5", "Tea", "They owe it all", "Ben")
	tabAdd(ben, "8", "Cake", "Split evenly", "Ana")
	tabAdd(ben, "9", "Boat", "They owe it all", "Ana")
	ben.tabRow("Ana", "Even. 1 waiting for you. 2 waiting for Ana")
	ana.tabAnswer("Boat", "Refuse")
	ana.tabAnswer("Cake", "Agree")
	ben.tabAnswer("Tea", "Agree")
	ana.tabRow("Ben", "Ben owes you 1.00")
	ben.tabRow("Ana", "You owe Ana 1.00")
	tabSame(ana, ben)
}

func TestTabLies(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	cat := f.join("Cat")
	f.meet(ana, cat)
	// Catch what Ana really sends, and Ben's true answer.
	var sent, answered core.Value
	ben.drop = func(v core.Value) bool { sent = v; return false }
	ana.drop = func(v core.Value) bool { answered = v; return false }
	tabAdd(ana, "5", "Tea", "They owe it all", "Ben")
	ben.tabAnswer("Tea", "Agree")
	answer := items(fields(answered)[0])[0]
	key := items(fields(answer)[1])[0]
	ana.drop, ben.drop = nil, nil

	still := func(why string) {
		t.Helper()
		ana.tabRow("Ben", "Ben owes you 5.00")
		tabSame(ana, ben)
		if t.Failed() {
			t.Fatal(why)
		}
	}
	// The same line with another amount is another line, and only a question.
	line := items(fields(items(fields(sent)[0])[0])[1])
	changed := variant("Propose", line[0], core.Tag(vInt, core.Int(90_000)), line[2], line[3])
	f.forge(ana, ben, tabMessage(changed))
	ben.tabRow("Ana", "You owe Ana 5.00. 1 waiting for you")
	ben.tabAnswer("Tea", "Refuse")
	still("another amount")

	// Ben goes back on his word.
	f.forge(ben, ana, tabMessage(variant("Answer", key, tabYes(false))))
	if got := ana.banner(); got != "Ben changed an answer about Tea. Nothing was changed here." {
		t.Errorf("the banner says %q", got)
	}
	still("a changed answer")

	// Ana's open question is answered by the wrong friend, or with the wrong mark.
	ben.away = true
	tabAdd(ana, "6", "Cake", "They owe it all", "Ben")
	open := items(fields(items(fields(ben.waiting[0].value)[0])[0])[1])
	mark := tabMark(ana.id, ben.id, open, 600)
	other := slices.Clone(mark)
	other[39] ^= 1
	f.forge(cat, ana, tabMessage(variant("Answer", core.Tag(vBytes, core.Bytes(mark)), tabYes(true))))
	f.forge(ben, ana, tabMessage(variant("Answer", core.Tag(vBytes, core.Bytes(other)), tabYes(true))))
	ana.tabRow("Ben", "Ben owes you 5.00. 1 waiting for Ben")
	ana.tabRow("Cat", "Even")
	// The right one from Ben counts, which shows that the two above were near misses.
	f.forge(ben, ana, tabMessage(variant("Answer", core.Tag(vBytes, core.Bytes(mark)), tabYes(true))))
	ana.tabRow("Ben", "Ben owes you 11.00")

	// Cat asks, and then answers herself.
	at := f.now
	f.forge(cat, ana, tabMessage(tabLine("cat", 900, "Hat", at)))
	h := sha256.Sum256([]byte("cat"))
	own := []core.Value{core.Tag(vBytes, core.Bytes(h[:16])), core.Tag(vInt, core.Int(0)), textValue("Hat"), core.Tag(vInt, core.Int(at))}
	f.forge(cat, ana, tabMessage(variant("Answer", core.Tag(vBytes, core.Bytes(tabMark(cat.id, ana.id, own, 900))), tabYes(true))))
	ana.tabRow("Cat", "Even. 1 waiting for you")

	// None of these make sense, and one bad item spoils the message.
	good := tabLine("good", 100, "Pen", at)
	before := core.Show(ana.save())
	for _, bad := range []core.Value{
		textValue("hello"),
		tabLine("x", 0, "Nothing", at),
		tabLine("x", 100_000_001, "Too much", at),
		tabLine("x", -100_000_001, "Too much", at),
		tabLine("x", 5, "", at),
		tabLine("x", 5, " ", at),
		tabLine("x", 5, strings.Repeat("é", 101), at),
		tabLine("x", 5, "Old", -1),
		tabLine("x", 5, "Future", at+100_000_000),
		variant("Propose", core.Tag(vBytes, core.Bytes("short")), core.Tag(vInt, core.Int(5)), textValue("Id"), core.Tag(vInt, core.Int(at))),
		variant("Answer", core.Tag(vBytes, core.Bytes("x")), textValue("yes")),
		variant("Standing", core.Tag(vInt, core.Int(-1)), core.Tag(vBytes, core.Bytes("x")), core.Tag(vInt, core.Int(0))),
	} {
		f.forge(cat, ana, tabMessage(good, bad))
	}
	f.forge(cat, ana, good)
	f.forge(cat, ana, tabMessage(slices.Repeat([]core.Value{good}, 501)...))
	if core.Show(ana.save()) != before {
		t.Errorf("Ana took in a message that makes no sense: %s", ana.screen().words())
	}
	// A longest line is fine, so the limits above are where they should be.
	f.forge(cat, ana, tabMessage(tabLine("x", 100_000_000, strings.Repeat("é", 100), at)))
	ana.tabRow("Cat", "Even. 2 waiting for you")
	// Nobody can write in the tab of a friend that Ana does not know.
	dan := f.join("Dan")
	ana.names[dan] = "Ben"
	f.forge(dan, ana, tabMessage(good))
	ana.tabRow("Ben", "Ben owes you 11.00")
	ana.tabRow("Cat", "Even. 2 waiting for you")
}

// tabMark is the mark of a line that `from` sent, worked out apart from the app.
// `owed` is what `to` would owe.
func tabMark(from, to []byte, line []core.Value, owed int64) []byte {
	low, high := from, to
	if string(low) > string(high) {
		low, high, owed = high, low, -owed
	}
	number := func(n int64) []byte {
		sign := byte(0)
		if n < 0 {
			sign, n = 1, -n
		}
		b := binary.BigEndian.AppendUint64(nil, uint64(n))
		for len(b) > 0 && b[0] == 0 {
			b = b[1:]
		}
		return append(binary.BigEndian.AppendUint32([]byte{sign}, uint32(len(b))), b...)
	}
	sized := func(tag byte, b string) []byte {
		return append(binary.BigEndian.AppendUint32([]byte{tag}, uint32(len(b))), b...)
	}
	at := fields(line[3])[0].(core.Number).Int.Int64()
	all := binary.BigEndian.AppendUint32([]byte{4}, 7)
	for _, part := range [][]byte{
		sized(3, "tab 1"), sized(2, string(low)), sized(2, string(high)), sized(2, text(fields(line[0])[0])),
		number(owed), sized(3, text(fields(line[2])[0])), number(at),
	} {
		all = append(all, part...)
	}
	h := sha256.Sum256(all)
	return append(binary.BigEndian.AppendUint64(nil, uint64(at)), h[:]...)
}

func TestTabLateApp(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	// Until Ben has the app, his node takes messages for it and drops them.
	ben.drop = func(core.Value) bool { return true }
	for _, what := range []string{"One", "Two", "Three"} {
		tabAdd(ana, "4", what, "They owe it all", "Ben")
	}
	var proposed []int
	ben.drop = func(v core.Value) bool {
		if n := tabItems(v, "Propose"); n > 0 {
			proposed = append(proposed, n)
		}
		return false
	}
	ben.instance = newInstance(f.p, "Ben", func() int64 { return f.now }, ben.act)
	ben.give(core.Tag(inStarted))
	f.settle()
	if !slices.Equal(proposed, []int{3}) {
		t.Errorf("the lines came as %v", proposed)
	}
	ben.tabRow("Ana", "Even. 3 waiting for you")
	for _, what := range []string{"Two", "One", "Three"} {
		ben.tabAnswer(what, "Agree")
	}
	tabSame(ana, ben)

	// If an answer is lost, asking again brings it.
	tabAdd(ana, "4", "Four", "They owe it all", "Ben")
	ana.drop = func(core.Value) bool { return true }
	ben.tabAnswer("Four", "Agree")
	ana.drop = nil
	ana.tabRow("Ben", "Ben owes you 12.00. 1 waiting for Ben")
	ana.clickIn(ana.row("Ben"), "Open")
	ana.click("Ask again")
	f.settle()
	ana.click("All tabs")
	tabSame(ana, ben)
	ana.tabRow("Ben", "Ben owes you 16.00")
}

// TestTabInstalledFirst has the app installed before the network app, so that nothing
// answers when it asks who the peers are.
func TestTabInstalledFirst(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Tab")
	ana, ben := f.join("Ana"), f.join("Ben")
	ana.waiting, ana.asked = nil, false
	f.meet(ana, ben)
	ana.tabRow("Ben", "Even")
	tabAdd(ben, "4", "Tea", "They owe it all", "Ana")
	ana.tabAnswer("Tea", "Agree")
	tabSame(ana, ben)
}

func TestTabManyFriends(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Tab")
	ana := f.join("Ana")
	var names []string
	for i := range 9 {
		name := fmt.Sprintf("Friend %d", i)
		names = append(names, name)
		f.meet(ana, f.join(name))
	}
	tabWrite(ana, "90", "Boat", "Split evenly", names...)
	ana.click("Add")
	if got := ana.banner(); got != "Pick 8 people or fewer at a time." {
		t.Errorf("nine friends gave %q", got)
	}
	ana.click(names[8])
	// The kernel lets one event run 12 apps: this one, and the network app each time.
	sent := 0
	act := ana.effect
	ana.effect = func(e *core.Tagged) { sent++; act(e) }
	ana.click("Add")
	f.settle()
	if sent != 8 {
		t.Errorf("a split among eight sent %d messages", sent)
	}
	for _, m := range f.members[1:9] {
		m.tabAnswer("Boat", "Agree")
		m.tabRow("Ana", "You owe Ana 10.00")
		tabSame(ana, m)
	}
	f.members[9].tabRow("Ana", "Even")
	t.Logf("highest cost %d", ana.mostCost)
}

func TestTabTooManyLines(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	var lines []core.Value
	for i := range 51 {
		lines = append(lines, tabLine(fmt.Sprint(i), 100, "Same", f.now))
	}
	f.forge(ben, ana, tabMessage(lines...))
	ana.tabRow("Ben", "Even. 50 waiting for you")
	f.forge(ben, ana, tabMessage(lines...))
	ana.tabRow("Ben", "Even. 50 waiting for you")
	// Lines that read the same must differ in something the page can see, or the
	// second half of a double click on Agree would land on the next one.
	ana.clickIn(ana.row("Ben"), "Open")
	seen := map[string]bool{}
	ana.screen().find(func(e *element) bool {
		if e.tag == "li" {
			seen[e.attrs["data-line"]] = true
		}
		return false
	})
	if len(seen) != 50 {
		t.Errorf("50 lines look like %d", len(seen))
	}
	t.Logf("highest cost %d", ana.mostCost)

	ben.away = true
	for i := range 50 {
		tabAdd(ben, "1", fmt.Sprint("Line ", i), "They owe it all", "Ana")
	}
	tabAdd(ben, "1", "One more", "They owe it all", "Ana")
	if got := ben.banner(); got != "Ana has 50 lines from you to answer first." {
		t.Errorf("the 51st line gave %q", got)
	}
}

func TestTabOlderCopy(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	tabAdd(ana, "5", "Tea", "They owe it all", "Ben")
	ben.tabAnswer("Tea", "Agree")
	tabAdd(ben, "7", "Asked", "They owe it all", "Ana")
	old := ben.save()
	ana.tabAnswer("Asked", "Agree")
	tabAdd(ana, "6", "Cake", "They owe it all", "Ben")
	ben.tabAnswer("Cake", "Agree")
	tabAdd(ben, "8", "Bread", "They owe it all", "Ana")
	ana.tabAnswer("Bread", "Agree")
	ana.tabRow("Ben", "You owe Ben 4.00")
	tabSame(ana, ben)

	ben.restore(old)
	ben.tabRow("Ana", "You owe Ana 5.00. 1 waiting for Ana")
	// Asking again mends the line that was open then, and shows that more is missing.
	ben.clickIn(ben.row("Ana"), "Open")
	ben.click("Ask again")
	f.settle()
	ben.tabShows(true, "You have 2 agreed lines, Ana has 4.")
	ben.click("All tabs")
	ben.tabRow("Ana", "Ana owes you 2.00. The two sides do not match")
	ana.tabRow("Ben", "You owe Ben 4.00. The two sides do not match")
	ana.clickIn(ana.row("Ben"), "Open")
	ana.tabShows(true, "You have 4 agreed lines, Ben has 2.")
	ana.click("Send Ben my agreed lines")
	f.settle()
	ana.click("All tabs")
	ben.tabRow("Ana", "Ana owes you 2.00. 2 waiting for you")
	ben.tabAnswer("Cake", "Agree")
	ben.tabAnswer("Bread", "Agree")
	ana.tabRow("Ben", "You owe Ben 4.00")
	ben.tabRow("Ana", "Ana owes you 4.00")
	tabSame(ana, ben)
}

func TestTabFriendLeaves(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	tabAdd(ana, "5", "Tea", "They owe it all", "Ben")
	ben.tabAnswer("Tea", "Agree")
	ana.peers = nil
	ana.announce()
	gone := fmt.Sprintf("someone no longer here (%x)", ben.id[:4])
	ana.tabRow(gone, gone+" owes you 5.00")
	if words := ana.tabOpen(gone); !strings.Contains(words, "can only be read") || strings.Contains(words, "Settle up") {
		t.Errorf("the tab of a friend who left says %s", words)
	}
	tabAdd(ben, "3", "Bun", "They owe it all", "Ana")
	ana.tabRow(gone, gone+" owes you 5.00")

	// When they meet again, both ask for what they missed.
	ben.peers = nil
	ben.announce()
	f.meet(ana, ben)
	ana.tabRow("Ben", "Ben owes you 5.00. 1 waiting for you")

	// An answer to someone who is gone would not reach them, so there is no asking.
	ana.peers = nil
	ana.announce()
	ana.tabRow(gone, gone+" owes you 5.00. 1 waiting for you")
	ana.tabShows(false, "Agree")
	if words := ana.tabOpen(gone); !strings.Contains(words, "Waiting for you Bun") || strings.Contains(words, "Agree Refuse") {
		t.Errorf("the tab of a friend who left says %s", words)
	}
	ben.peers = nil
	ben.announce()
	f.meet(ana, ben)
	ana.tabRow("Ben", "Ben owes you 5.00. 1 waiting for you")
	ana.tabAnswer("Bun", "Agree")
	tabSame(ana, ben)

	// Two friends of the same name can be told apart.
	other := f.join("Another Ben")
	f.meet(ana, other)
	ana.names[other] = "Ben"
	ana.announce()
	ana.tabRow(fmt.Sprintf("Ben (%x)", ben.id[:4]), fmt.Sprintf("Ben (%x) owes you 2.00", ben.id[:4]))
}

// tabFill gives Ana a tab with 5,000 lines, of which some wait for Ben. Their words are
// the longest there can be.
func tabFill(ana, ben *friend, open int64) {
	var lines []core.Value
	for i := range int64(5000) {
		at := ana.f.now - 1_000_000_000 + i*1000
		h := sha256.Sum256(fmt.Append(nil, i))
		id := core.Tag(vBytes, core.Bytes(h[:16]))
		what, mine, answer := textValue(fmt.Sprint("Lunch ", i)), i%2 == 0, variant("Just", tabYes(true))
		if i < open {
			what, mine, answer = textValue(strings.Repeat("\U0001F600", 100)), true, variant("Nothing")
		}
		key := tabMark(ben.id, ana.id, []core.Value{id, nil, what, core.Tag(vInt, core.Int(at))}, -100)
		lines = append(lines, tabMessage(core.Tag(vBytes, core.Bytes(key)), core.Tag(vRecord, list(
			core.Tag(0, core.Bytes("id"), id),
			core.Tag(0, core.Bytes("mine"), tabYes(mine)),
			core.Tag(0, core.Bytes("pence"), core.Tag(vInt, core.Int(100))),
			core.Tag(0, core.Bytes("what"), what),
			core.Tag(0, core.Bytes("at"), core.Tag(vInt, core.Int(at))),
			core.Tag(0, core.Bytes("answer"), answer),
		))))
	}
	saved := ana.save()
	for _, field := range items(fields(saved)[0]) {
		if text(fields(field)[0]) != "books" {
			continue
		}
		book := items(fields(fields(field)[1])[0])[0]
		for _, part := range items(fields(book)[0]) {
			if text(fields(part)[0]) == "lines" {
				fields(part)[1] = tabMessage(lines...)
			}
		}
	}
	ana.restore(saved)
}

// TestTabLongTab checks the cost of a tab with 5,000 lines.
func TestTabLongTab(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	tabFill(ana, ben, 0)
	ana.mostCost = 0
	// Two messages of about the greatest length, made to be costly.
	standing := variant("Standing", core.Tag(vInt, core.Int(5000)), core.Tag(vBytes, core.Bytes(make([]byte, 32))), core.Tag(vInt, core.Int(0)))
	ana.hear(variant("Peers.From", peerValue(ben.id, "Ben"), tabMessage(slices.Repeat([]core.Value{standing}, 500)...)))
	ana.tabRow("Ben", "Ben owes you 5000.00. The two sides do not match")
	var asked []core.Value
	for i := range 500 {
		asked = append(asked, tabLine(fmt.Sprint(i), 100, strings.Repeat("x", 50), f.now))
	}
	fresh := ana.save()
	ana.hear(variant("Peers.From", peerValue(ben.id, "Ben"), tabMessage(append(asked[1:], variant("Hello"))...)))
	ana.restore(fresh)
	t.Logf("highest cost of a hostile message %d", ana.mostCost)
	ana.mostCost = 0
	tabAdd(ana, "5", "Tea", "They owe it all", "Ben")
	ben.tabAnswer("Tea", "Agree")
	ana.tabRow("Ben", "Ben owes you 5005.00. The two sides do not match")
	ana.clickIn(ana.row("Ben"), "Open")
	ana.tabShows(true, "You have 5001 agreed lines, Ben has 1.")
	ana.tabShows(true, "And 4971 older.")
	ana.click("Send Ben my agreed lines")
	f.settle()
	ben.tabRow("Ana", "You owe Ana 5.00. 50 waiting for you")
	_, opened, _ := ana.p.ev.Apply(ana.part(3), []core.Value{core.Tag(0)}, 2_000_000)
	// The most that can wait both ways, in the longest words.
	tabFill(ana, ben, 50)
	for i := range 50 {
		asked[i] = tabLine(fmt.Sprint("long", i), 100, strings.Repeat("\U0001F600", 100), f.now)
	}
	ana.hear(variant("Peers.From", peerValue(ben.id, "Ben"), tabMessage(asked[:50]...)))
	ana.tabShows(true, "Ask again")
	_, full, _ := ana.p.ev.Apply(ana.part(3), []core.Value{core.Tag(0)}, 2_000_000)
	ana.click("All tabs")
	ana.tabRow("Ben", "Ben owes you 4950.00. 50 waiting for you. 50 waiting for Ben")
	_, first, _ := ana.p.ev.Apply(ana.part(3), []core.Value{core.Tag(0)}, 2_000_000)
	t.Logf("highest cost %d, for Ben %d; the screens %d, %d and %d", ana.mostCost, ben.mostCost, first, opened, full)
}

// TestTabHugeValues checks that no one, by mistake or not, can put something in that
// makes the screen too costly to draw. The tab could then never be opened again.
func TestTabHugeValues(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	tabAdd(ana, "5", "Tea", "They owe it all", "Ben")
	ben.tabAnswer("Tea", "Agree")
	ana.clickIn(ana.row("Ben"), "Open")
	huge := core.Tag(vInt, core.Number{Int: new(big.Int).Lsh(big.NewInt(1), 400_000)})
	none, sum := core.Tag(vInt, core.Int(0)), core.Tag(vBytes, core.Bytes(make([]byte, 32)))
	before := core.Show(ana.save())
	f.forge(ben, ana, tabMessage(variant("Standing", huge, sum, none)))
	f.forge(ben, ana, tabMessage(variant("Propose", sum, huge, textValue("Tea"), huge)))
	if core.Show(ana.save()) != before {
		t.Error("Ana took in a huge number")
	}
	for _, typed := range []string{"9", ".", " ", "é"} {
		ana.typ("Amount, such as 12.50", strings.Repeat(typed, 200_000))
		ana.typ("What for", strings.Repeat(typed, 200_000))
		ana.tabShows(true, "Ben owes you 5.00")
	}
}

// TestTabManyWaiting has very many friends, and ten of them asking as much as they can,
// in the most costly words.
func TestTabManyWaiting(t *testing.T) {
	t.Parallel()
	f := newFriends(t, "Tab")
	ana := f.join("Ana")
	var lines []core.Value
	for i := range 50 {
		lines = append(lines, tabLine(fmt.Sprint(i), 100_000_000, strings.Repeat("\U0001F600", 100), f.now))
	}
	for i := range 100 {
		id := sha256.Sum256([]byte{byte(i)})
		m := &friend{instance: &instance{name: fmt.Sprint("Friend Number ", i)}, id: id[:]}
		ana.peers, ana.names[m] = append(ana.peers, m), m.name
	}
	f.settle()
	for _, m := range ana.peers[90:] {
		ana.hear(variant("Peers.From", peerValue(m.id, m.name), tabMessage(lines...)))
	}
	ana.tabRow("Friend Number 99", "Even. 50 waiting for you")
	_, cost, _ := ana.p.ev.Apply(ana.part(3), []core.Value{core.Tag(0)}, 2_000_000)
	t.Logf("the screen costs %d", cost)
}

func TestTabDoubleClick(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	tabWrite(ana, "5", "Tea", "They owe it all", "Ben")
	ana.click("Add")
	ana.click("Add")
	f.settle()
	if got := ana.banner(); got != "Sent. It counts once they agree." {
		t.Errorf("after two clicks on Add it says %q", got)
	}
	ben.tabRow("Ana", "Even. 1 waiting for you")
	ana.typ("Their name", "Sam")
	ana.click("Keep a tab for them")
	ana.click("Keep a tab for them")
	if got := ana.banner(); got != "You now keep a tab for Sam." {
		t.Errorf("after two clicks on Keep it says %q", got)
	}
}

func TestTabRefused(t *testing.T) {
	t.Parallel()
	f, ana, ben := tabPair(t)
	tabAdd(ana, "5", "Tea", "They owe it all", "Ben")
	ben.tabAnswer("Tea", "Refuse")
	if got := ana.banner(); got != "Ben refused Tea, so it does not count." {
		t.Errorf("after Ben refused, Ana reads %q", got)
	}
	// Only the one who refused can go back on it.
	if words := ana.tabOpen("Ben"); strings.Contains(words, "after all") {
		t.Errorf("Ana can agree with herself: %s", words)
	}
	ben.clickIn(ben.row("Ana"), "Open")
	ben.click("Agree after all")
	f.settle()
	ben.click("All tabs")
	ben.tabRow("Ana", "Even. 1 waiting for Ana")
	ana.tabShows(true, "Tea Ben says you are owed 5.00")
	ana.tabAnswer("Tea", "Agree")
	if got := ben.banner(); got != "Ana agreed to Tea." {
		t.Errorf("after Ana agreed, Ben reads %q", got)
	}
	ben.tabRow("Ana", "You owe Ana 5.00")
	tabSame(ana, ben)

	// Ben goes back to an older copy and refuses what he once agreed to. The two sides
	// then differ, until he takes that back.
	tabAdd(ana, "6", "Cake", "They owe it all", "Ben")
	old := ben.save()
	ben.tabAnswer("Cake", "Agree")
	ben.restore(old)
	ben.tabAnswer("Cake", "Refuse")
	if got := ana.banner(); got != "Ben changed an answer about Cake. Nothing was changed here." {
		t.Errorf("Ana reads %q", got)
	}
	ana.tabRow("Ben", "Ben owes you 11.00. The two sides do not match")
	ben.tabRow("Ana", "You owe Ana 5.00. The two sides do not match")
	ben.clickIn(ben.row("Ana"), "Open")
	ben.click("Agree after all")
	f.settle()
	ben.click("All tabs")
	ben.tabRow("Ana", "You owe Ana 11.00")
	tabSame(ana, ben)

	// The same when his refusal never got to her.
	tabAdd(ana, "7", "Bun", "They owe it all", "Ben")
	ana.drop = func(core.Value) bool { return true }
	ben.tabAnswer("Bun", "Refuse")
	ana.drop = nil
	ben.clickIn(ben.row("Ana"), "Open")
	ben.click("Agree after all")
	f.settle()
	ben.click("All tabs")
	ben.tabRow("Ana", "You owe Ana 18.00")
	tabSame(ana, ben)
}

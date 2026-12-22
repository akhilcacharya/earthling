package apps

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

const potluckBread, potluckSalad = "1", "2"

// potluckParty is an owner with one list on the screen, and its address.
func potluckParty(t *testing.T, title string, dishes ...string) (owner *friend, list string) {
	t.Helper()
	owner = newFriends(t, "Potluck").join("Olga")
	owner.typ("What is the occasion?", title)
	owner.click("Make a list")
	for _, dish := range dishes {
		owner.typ("Something to bring", dish)
		owner.click("Add a dish")
	}
	return owner, potluckLink(owner)
}

func potluckLink(owner *friend) string {
	owner.t.Helper()
	a := owner.screen().find(func(e *element) bool { return e.tag == "a" })
	if a == nil {
		owner.t.Fatalf("there is no link for guests: %s", owner.screen().words())
	}
	return a.attrs["href"]
}

var potluckAction = regexp.MustCompile(`action="([^"]*)"`)

// potluckGuest opens the list as someone new, and gives the address that is theirs.
func potluckGuest(owner *friend, list string) string {
	owner.t.Helper()
	status, _, page := owner.web("GET", list, "")
	action := potluckAction.FindStringSubmatch(page)
	if status != 200 || action == nil {
		owner.t.Fatalf("a guest got status %d and no form: %s", status, page)
	}
	return action[1]
}

func potluckTake(name, slot string) string {
	return url.Values{"name": {name}, "take": {slot}}.Encode()
}

func potluckDrop(slot string) string { return url.Values{"drop": {slot}}.Encode() }

// potluckSend sends a form that must get a status, and gives the page. A redirect must
// lead back to the guest's own address.
func potluckSend(owner *friend, guest, form string, want int64) string {
	owner.t.Helper()
	status, headers, page := owner.web("POST", guest, form)
	if status != want {
		owner.t.Fatalf("%s got status %d, not %d: %s", form, status, want, page)
	}
	if status == 303 && headers["Location"] != guest {
		owner.t.Fatalf("%s led to %q, not %s", form, headers["Location"], guest)
	}
	return page
}

func potluckShows(owner *friend, address string, want ...string) {
	owner.t.Helper()
	status, _, page := owner.web("GET", address, "")
	for _, words := range want {
		if status != 200 || !strings.Contains(page, words) {
			owner.t.Fatalf("the page has status %d and no %q: %s", status, words, page)
		}
	}
}

// potluckRow checks what the owner's screen says about a dish.
func potluckRow(owner *friend, dish, want string) {
	owner.t.Helper()
	if got := owner.row(dish).words(); got != want {
		owner.t.Fatalf("the row says %q, not %q", got, want)
	}
}

func TestPotluckFillsIn(t *testing.T) {
	t.Parallel()
	owner, list := potluckParty(t, " Saturday supper ", "Bread", "Salad")
	sam := potluckGuest(owner, list)
	if !strings.HasPrefix(sam, list+"/") || potluckGuest(owner, list) == sam {
		t.Fatalf("a guest got the address %s", sam)
	}
	if words := owner.screen().words(); !strings.Contains(words, "works only on this computer") {
		t.Errorf("the owner is not told that a link to localhost is no use to others: %s", words)
	}
	potluckShows(owner, list, "<h1>Saturday supper</h1>", "<strong>Bread</strong>", "<strong>Salad</strong>", "I will bring it")
	potluckRow(owner, "Bread", "Bread free Remove")

	potluckSend(owner, sam, potluckTake(" Sam ", potluckBread), 303)
	potluckRow(owner, "Bread", "Bread Sam 2027-01-15 08:00 UTC Clear")
	potluckRow(owner, "Salad", "Salad free Remove")
	potluckShows(owner, sam, "You are bringing: Bread", "Let it go", `value="Sam"`, "Keep this page&#39;s address")
	potluckShows(owner, list, "<strong>Bread</strong>: Sam")

	owner.restart()
	potluckRow(owner, "Bread", "Bread Sam 2027-01-15 08:00 UTC Clear")
	potluckSend(owner, sam, potluckDrop(potluckBread), 303)
	potluckRow(owner, "Bread", "Bread free Remove")

	owner.click("Back")
	if got := owner.row("Saturday supper").words(); got != "Saturday supper 0 of 2 taken Open" {
		t.Fatalf("the list of lists says %q", got)
	}
}

func TestPotluckTwoGuestsWantOneDish(t *testing.T) {
	t.Parallel()
	owner, list := potluckParty(t, "Supper", "Bread", "Salad")
	mia, sam := potluckGuest(owner, list), potluckGuest(owner, list)
	potluckSend(owner, mia, potluckTake("Mia", potluckBread), 303)
	page := potluckSend(owner, sam, potluckTake("Sam", potluckBread), 409)
	for _, want := range []string{"Mia has just taken Bread.", "<strong>Salad</strong><form", `value="Sam"`} {
		if !strings.Contains(page, want) {
			t.Errorf("Sam's page has no %q: %s", want, page)
		}
	}

	// A form that is sent twice counts once, and keeps the time of the first.
	owner.f.pass(3600)
	potluckSend(owner, mia, potluckTake("Mia", potluckBread), 303)
	potluckRow(owner, "Bread", "Bread Mia 2027-01-15 08:00 UTC Clear")
	if n := strings.Count(owner.screen().words(), "Mia"); n != 1 {
		t.Errorf("the screen says Mia %d times", n)
	}

	potluckSend(owner, sam, potluckDrop(potluckBread), 303)
	potluckRow(owner, "Bread", "Bread Mia 2027-01-15 08:00 UTC Clear")
}

func TestPotluckRefusesBadForms(t *testing.T) {
	t.Parallel()
	owner, list := potluckParty(t, "Supper", "Bread", "Salad")
	sam := potluckGuest(owner, list)
	for _, c := range []struct {
		form   string
		status int64
		says   string
	}{
		{potluckTake("  ", potluckBread), 400, "Please write your name first."},
		{"take=1", 400, "Please write your name first."},
		{"name=%ff&take=1", 400, "Please write your name first."},
		{potluckTake("Sam", "9"), 409, "That dish is no longer on the list."},
		{potluckTake("Sam", "x"), 409, "That dish is no longer on the list."},
		{"name=Sam", 409, "That dish is no longer on the list."},
		{"", 400, "Please try again."},
		{potluckTake("Sam", potluckBread) + "&x=y", 400, "Please try again."},
		{potluckTake(strings.Repeat("a", 400), potluckBread), 400, "Please try again."},
	} {
		if page := potluckSend(owner, sam, c.form, c.status); !strings.Contains(page, c.says) {
			t.Errorf("%.40s does not say %q: %s", c.form, c.says, page)
		}
	}
	potluckSend(owner, sam, potluckDrop("9"), 303)
	potluckRow(owner, "Bread", "Bread free Remove")

	for _, c := range [][3]string{{"POST", list, "GET, HEAD"}, {"DELETE", sam, "GET, HEAD, POST"}} {
		if status, headers, _ := owner.web(c[0], c[1], potluckTake("Sam", potluckBread)); status != 405 || headers["Allow"] != c[2] {
			t.Errorf("%s got %d, allowing %q", c[0], status, headers["Allow"])
		}
	}
	potluckRow(owner, "Bread", "Bread free Remove")

	potluckSend(owner, sam, potluckTake(strings.Repeat("é", 50), potluckBread), 303)
	if who := owner.row("Bread").children[1].words(); who != strings.Repeat("é", 40) {
		t.Errorf("a long name was saved as %q", who)
	}
}

func TestPotluckSaysTheSameOfEveryWrongAddress(t *testing.T) {
	t.Parallel()
	owner, list := potluckParty(t, "Supper", "Bread")
	sam := potluckGuest(owner, list)
	last := list[len(list)-1:]
	other := strings.Replace("0123456789abcdef", last, "", 1)[:1]
	_, _, want := owner.web("GET", "/apps/potluck", "")
	if !strings.Contains(want, "There is no such list.") {
		t.Fatalf("a wrong address says %s", want)
	}
	for _, address := range []string{
		"/apps/potluck/", list + "/", list[:len(list)-1] + other, list[:len(list)-2], list + "00", list + "/zz",
		sam[:len(sam)-2], sam + "/", sam + "/x", sam + "00", list + "?" + strings.Repeat("x", 3000),
		strings.Replace(sam, list, "/apps/potluck/"+strings.Repeat("0", 32), 1),
	} {
		for _, method := range []string{"GET", "POST"} {
			status, headers, page := owner.web(method, address, potluckTake("Sam", potluckBread))
			if status != 404 || page != want || headers["Cache-Control"] != "no-store" {
				t.Errorf("%s %.90s got %d: %s", method, address, status, page)
			}
		}
	}
	potluckRow(owner, "Bread", "Bread free Remove")
	potluckShows(owner, list+"?from=chat", "I will bring it")
}

// The addresses are secret, so no answer may be stored or tell other sites of them.
func TestPotluckKeepsAddressesSecret(t *testing.T) {
	t.Parallel()
	owner, list := potluckParty(t, "Supper", "Bread")
	sam := potluckGuest(owner, list)
	for _, c := range [][3]string{
		{"GET", list, ""}, {"GET", sam, ""}, {"PUT", sam, ""}, {"GET", "/apps/potluck/x", ""},
		{"POST", sam, potluckTake("Sam", potluckBread)}, {"POST", sam, "take=9"},
	} {
		status, headers, _ := owner.web(c[0], c[1], c[2])
		if headers["Cache-Control"] != "no-store" || headers["Referrer-Policy"] != "no-referrer" {
			t.Errorf("%s with status %d has the headers %v", c[0], status, headers)
		}
	}
	_, _, page := owner.web("GET", list, "")
	if strings.Contains(page, sam[len(list)+1:]) || strings.Contains(owner.screen().words(), sam[len(list)+1:]) {
		t.Error("someone else is shown the number that is Sam's alone")
	}
}

func TestPotluckShowsTextAsText(t *testing.T) {
	t.Parallel()
	nasty := `<script>alert("1")</script>'&`
	owner, list := potluckParty(t, nasty, nasty, "Salad")
	sam := potluckGuest(owner, list)
	form := potluckTake(nasty, potluckBread)
	potluckSend(owner, sam, form, 303)
	pages := []string{potluckSend(owner, potluckGuest(owner, list), form, 409)}
	for _, address := range []string{list, sam} {
		_, _, page := owner.web("GET", address, "")
		pages = append(pages, page)
	}
	for _, page := range pages {
		if strings.Contains(page, "<script") || strings.Contains(page, `alert("`) || !strings.Contains(page, "&lt;script&gt;alert(&quot;1&quot;)&lt;/script&gt;&#39;&amp;") {
			t.Errorf("the page has raw text in it: %s", page)
		}
	}
	potluckRow(owner, nasty, nasty+" "+nasty+" 2027-01-15 08:00 UTC Clear")
}

func TestPotluckOwnerIsInCharge(t *testing.T) {
	t.Parallel()
	owner, list := potluckParty(t, "Supper", "Bread", "Salad", "Cake")
	sam := potluckGuest(owner, list)
	potluckSend(owner, sam, potluckTake("Sam", potluckBread), 303)
	potluckSend(owner, sam, potluckTake("Sam", potluckSalad), 303)

	owner.clickIn(owner.row("Bread"), "Clear")
	potluckRow(owner, "Bread", "Bread free Remove")
	owner.clickIn(owner.row("Bread"), "Remove")
	potluckSend(owner, sam, potluckTake("Sam", potluckBread), 409)
	owner.typ("Something to bring", "Soup")
	owner.click("Add a dish")
	// A new dish must not get the number of an old one, which a page may still show.
	potluckSend(owner, sam, potluckTake("Sam", potluckBread), 409)

	owner.click("Close the list")
	for _, slot := range []string{"3", "4"} {
		if page := potluckSend(owner, potluckGuestNumber(list, 1), potluckTake("Mia", slot), 403); !strings.Contains(page, "This list is closed.") || strings.Contains(page, "I will bring") {
			t.Errorf("a closed list says %s", page)
		}
	}
	potluckSend(owner, sam, potluckTake("Sam", potluckSalad), 303) // sent twice, late
	potluckSend(owner, sam, potluckDrop(potluckSalad), 303)
	potluckRow(owner, "Salad", "Salad free Remove")
	owner.click("Open it again")
	potluckSend(owner, sam, potluckTake("Sam", "4"), 303)
	potluckRow(owner, "Soup", "Soup Sam 2027-01-15 08:00 UTC Clear")

	owner.click("Delete")
	owner.click("Keep it")
	owner.click("Delete")
	potluckShows(owner, list, "Soup")
	owner.click("Yes, delete it")
	if status, _, _ := owner.web("GET", sam, ""); status != 404 {
		t.Errorf("a deleted list has status %d", status)
	}
	if words := owner.screen().words(); strings.Contains(words, "Supper") || !strings.Contains(words, "Make a list") {
		t.Errorf("after deleting, the screen says %s", words)
	}
}

func potluckGuestNumber(list string, n int) string { return fmt.Sprintf("%s/%032x", list, n) }

// The page of a guest who can take every dish must fit in what one event may cost, even
// with the texts that cost the most.
func TestPotluckLimits(t *testing.T) {
	t.Parallel()
	title, name := strings.Repeat("&", 60), strings.Repeat("&", 40)
	owner, list := potluckParty(t, title+"more")
	owner.click("Add a dish")
	if got := owner.banner(); got != "Write what someone could bring first." {
		t.Errorf("a dish without a name says %q", got)
	}
	for range 31 {
		owner.typ("Something to bring", title+"more")
		owner.click("Add a dish")
	}
	if got := owner.banner(); got != "A list can have at most 30 dishes." {
		t.Errorf("too many dishes says %q", got)
	}
	if n := strings.Count(owner.screen().words(), title+" free Remove"); n != 30 {
		t.Errorf("there are %d dishes", n)
	}
	mia, sam := potluckGuest(owner, list), potluckGuest(owner, list)
	potluckSend(owner, mia, potluckTake(name, "1"), 303)
	potluckSend(owner, sam, potluckTake(name, "1"), 409)
	// As much as a stranger can send, with the most to take apart.
	padded := "name=" + strings.Repeat("+", 400-len(potluckTake(name, "1"))) + strings.TrimPrefix(potluckTake(name, "1"), "name=")
	for size, want := range map[int]int64{500: 409, 501: 404, 2000: 404} {
		if status, _, _ := owner.web("POST", sam+strings.Repeat("?", size-len(sam)), padded); status != want {
			t.Errorf("an address of %d bytes got status %d", size, status)
		}
	}
	potluckSend(owner, sam, strings.Repeat("&", 400), 400)
	potluckSend(owner, sam, strings.Repeat("%26", 133), 409)
	for slot := 2; slot <= 30; slot++ {
		potluckSend(owner, sam, potluckTake(name, fmt.Sprint(slot)), 303)
		if slot == 15 {
			potluckSend(owner, sam, potluckTake(name, "1"), 409)
		}
	}
	potluckShows(owner, sam, "Let it go")
	potluckShows(owner, list, "Everything on this list is taken.")
	t.Logf("the dearest event cost %d", owner.mostCost)

	owner.click("Back")
	owner.click("Make a list")
	if got := owner.banner(); got != "Write what the occasion is first." {
		t.Errorf("a list without a title says %q", got)
	}
	for range 50 {
		owner.typ("What is the occasion?", "Another")
		owner.click("Make a list")
		if owner.banner() == "" {
			owner.click("Back")
		}
	}
	if got := owner.banner(); !strings.HasPrefix(got, "You have 50 lists") {
		t.Errorf("too many lists says %q", got)
	}
	if n := strings.Count(owner.screen().words(), "Another"); n != 49 {
		t.Errorf("there are %d more lists", n)
	}
}

// The second click of a double click lands on whatever the first has put there: another
// button of the same row, or the next row.
func TestPotluckIgnoresTheSecondOfTwoQuickClicks(t *testing.T) {
	t.Parallel()
	owner, list := potluckParty(t, "Supper", "Bread", "Salad", "Cake")
	sam, mia := potluckGuest(owner, list), potluckGuest(owner, list)
	potluckSend(owner, sam, potluckTake("Sam", potluckBread), 303)
	potluckSend(owner, mia, potluckTake("Mia", "3"), 303)

	owner.f.pass(1)
	owner.clickIn(owner.row("Bread"), "Clear")
	owner.f.now += 130
	owner.clickIn(owner.row("Bread"), "Remove")
	potluckRow(owner, "Bread", "Bread free Remove")

	owner.f.pass(1)
	owner.clickIn(owner.row("Salad"), "Remove")
	owner.f.now += 130
	owner.clickIn(owner.row("Cake"), "Clear")
	potluckRow(owner, "Cake", "Cake Mia 2027-01-15 08:00 UTC Clear")
	if words := owner.screen().words(); strings.Contains(words, "Salad") {
		t.Errorf("the first click did nothing: %s", words)
	}

	owner.typ("Something to bring", "Soup")
	owner.f.pass(1)
	owner.click("Add a dish")
	owner.f.now += 130
	owner.click("Add a dish")
	if got := owner.banner(); got != "" {
		t.Errorf("adding one dish with a double click says %q", got)
	}
	owner.f.pass(1)
	owner.click("Add a dish")
	if got := owner.banner(); got == "" {
		t.Error("a later click was ignored too")
	}
}

// A click that waits for the node goes to the button that is then in the same place on
// the screen (web/link.ts). So a quick "Delete" and "Back" must not mean "Yes".
func TestPotluckNeverDeletesByAccident(t *testing.T) {
	t.Parallel()
	owner, _ := potluckParty(t, "Supper", "Bread")
	before := potluckButtons(owner.screen(), "")
	owner.click("Delete")
	owner.restart()
	for place, label := range potluckButtons(owner.screen(), "") {
		if was := before[place]; was != "" && was != label {
			t.Errorf("%q takes the place of %q", label, was)
		}
	}
	owner.click("Keep it")
	if words := owner.screen().words(); strings.Contains(words, "Yes, delete it") || !strings.Contains(words, "Bread") {
		t.Errorf("after keeping the list, the screen says %s", words)
	}
}

// potluckButtons gives what each button says, by its place in the screen.
func potluckButtons(e *element, place string) map[string]string {
	out := map[string]string{}
	if e.tag == "button" {
		out[place] = e.words()
	}
	for i, c := range e.children {
		maps.Copy(out, potluckButtons(c, fmt.Sprint(place, "/", i)))
	}
	return out
}

// If a dish moved when a guest took it, the second click of a double click would fall
// on the button of another dish and take that too.
func TestPotluckKeepsDishesInPlaceForGuests(t *testing.T) {
	t.Parallel()
	owner, list := potluckParty(t, "Supper", "Bread", "Salad", "Cake")
	sam := potluckGuest(owner, list)
	potluckSend(owner, sam, potluckTake("Sam", "3"), 303)
	_, _, page := owner.web("GET", sam, "")
	bread, cake := strings.Index(page, "<strong>Bread"), strings.Index(page, "<strong>You are bringing: Cake")
	if bread < 0 || cake < bread {
		t.Errorf("the dishes are out of order: %s", page)
	}
	if !strings.Contains(page, "Thank you. You are bringing 1 of these.") {
		t.Errorf("the top of the page does not say that it worked: %s", page)
	}
}

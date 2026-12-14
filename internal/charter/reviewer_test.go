package charter

import (
	"strings"
	"testing"
)

// reviewerTable is a [reviewer] naming saasy's reviewer App's bot, with more
// keys after it.
func reviewerTable(more string) string {
	return "[reviewer]\nlogin = \"saasy-reviewer[bot]\"\nuser_id = 4242\n" + more
}

// The charter's [reviewer] names the reviewer App's bot by its login and its
// user ID, together or not at all, and takes unseen_requests, false where
// left out, written back only where set, and refused without the App named.
// A login not of a bot's form and a user ID of 0 or below are refused. It is
// no Builder's reviewers entry, which keeps its own check. The header says
// what each key is and what the opt-in allows.
func TestACharterTakesTheReviewerTable(t *testing.T) {
	named := parse(t, head+reviewerTable(""))
	if named.Reviewer != (Reviewer{Login: "saasy-reviewer[bot]", UserID: 4242}) || len(named.Builders) != 0 {
		t.Fatalf("[reviewer] read as %+v", named.Reviewer)
	}
	on := parse(t, head+reviewerTable("unseen_requests = true\n"))
	if !on.Reviewer.UnseenRequests {
		t.Fatal("unseen_requests = true read as false")
	}
	for name, c := range map[string]struct {
		contents *Contents
		written  bool
	}{"set": {on, true}, "left out": {named, false}, "none": {parse(t, head), false}} {
		raw, err := c.contents.Encode()
		body := string(raw)[strings.Index(string(raw), "schema_version = 1"):]
		if err != nil || strings.Contains(body, "unseen_requests") != c.written || parse(t, string(raw)).Reviewer != c.contents.Reviewer {
			t.Errorf("%s: written back as\n%s", name, body)
		}
	}
	for name, c := range map[string]struct{ text, want string }{
		"a login of a user":             {head + "[reviewer]\nlogin = \"mayor\"\nuser_id = 4242\n", `[reviewer] login "mayor" is not an App's bot's login: it is <slug>[bot]`},
		"a login with a bot's two ends": {head + "[reviewer]\nlogin = \"[bot]\"\nuser_id = 4242\n", "is not an App's bot's login"},
		"a user ID of 0":                {head + "[reviewer]\nlogin = \"saasy-reviewer[bot]\"\nuser_id = 0\n", "[reviewer] user_id is 0; it is the bot's numeric user ID, a whole number above 0"},
		"a user ID below 0":             {head + "[reviewer]\nlogin = \"saasy-reviewer[bot]\"\nuser_id = -4242\n", "[reviewer] user_id is -4242"},
		"a login alone":                 {head + "[reviewer]\nlogin = \"saasy-reviewer[bot]\"\n", "[reviewer] names login, the reviewer App's bot, and user_id, its user's numeric ID, together"},
		"a user ID alone":               {head + "[reviewer]\nuser_id = 4242\n", "together: give both, or leave both out"},
		"the opt-in alone":              {head + "[reviewer]\nunseen_requests = true\n", "[reviewer] unseen_requests = true lets the daemon post as saasy's reviewer App, and needs the App named"},
		"the opt-in not a bool":         {head + reviewerTable("unseen_requests = \"yes\"\n"), "cannot be read"},
		"a key it does not take":        {head + reviewerTable("reviewers = [\"mayor\"]\n"), "reviewer.reviewers"},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error holding %q, got %v", name, c.want, err)
		}
	}
	if _, err := Parse([]byte(head + reviewerTable("") + "\n" + apiBuilder + "reviewers = [\"saasy-reviewer[bot]\"]\n")); err == nil || !strings.Contains(err.Error(), "an App's bot is never a reviewer") {
		t.Errorf("a Builder's reviewers naming the App's bot: %v", err)
	}
	for _, want := range []string{"# [reviewer]", "login = \"<slug>[bot]\"", "user_id = 123456789", "unseen_requests = true", "as the\n#                                # daemon's log names it at its start", "with no person's look at it, on a\n#                                # private repository, in rounds 1 and 2"} {
		if !strings.Contains(header, want) {
			t.Errorf("the charter's header lacks %q", want)
		}
	}
}

// The opt-in's warning names the project, the key, and what it allows; none
// is said where the key is not set.
func TestTheUnseenRequestsWarningNamesTheProjectTheKeyAndWhatItAllows(t *testing.T) {
	r := Reviewer{Login: "saasy-reviewer[bot]", UserID: 4242, UnseenRequests: true}
	if got, want := r.Warning("town"), "project town: the charter's [reviewer] sets unseen_requests = true, an opt-in: the daemon posts the Architect's request for changes as saasy's reviewer App saasy-reviewer[bot] with no person's look at it, on a private repository, in rounds 1 and 2"; got != want {
		t.Errorf("the warning:\n%s\nwant:\n%s", got, want)
	}
	r.UnseenRequests = false
	if got := r.Warning("town"); got != "" {
		t.Errorf("a charter without the opt-in warns: %s", got)
	}
}

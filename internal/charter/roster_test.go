package charter

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The keys these tests' charters name: the Architect's of head, and the
// Builder's of testutil.CharterBuilder.
const (
	architectKey = "architect;design;claudecode;claude-opus-5-5;xhigh"
	builderKey   = "builder;code;claudecode;claude-fable-5-1;high"
)

// rosterWith is a roster.toml of the entries of keys, each turned on at tier
// 5 by saasy (testutil.RosterEntry), with each of changes made to its text.
func rosterWith(changes map[string]string, keys ...string) string {
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(testutil.RosterEntry(k))
	}
	text := b.String()
	for from, to := range changes {
		text = strings.Replace(text, from, to, 1)
	}
	return text
}

// charterOf is a charter.toml of head and one Builder's table on remote.
func charterOf(name, remote, extra string) string {
	return head + testutil.CharterBuilder(name, remote, "go") + extra
}

// A charter holding roster.toml is taken; each refusal at load names the
// entry, one row each; a project's own line is warned at every load, and so
// is a model its list dates to retire within 60 days, with the date. The
// commands' rows and the first commit's are
// TestTheRosterInTheCharterThroughItsCommands.
func TestTheRosterInTheCharter(t *testing.T) {
	text := charterOf("api", "git@example.invalid:town/api.git", "")
	if problems := checkLaid(t, text, map[string][]byte{RosterFile: []byte(rosterWith(nil, architectKey, builderKey))}); len(problems) > 0 {
		t.Fatalf("a charter holding its roster: %q", problems)
	}
	today := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	one := testutil.RosterEntry(builderKey)
	for name, c := range map[string]struct{ text, want string }{
		"a missing field":               {strings.Replace(one, "tier = 5\n", "", 1), "roster.toml: entry 1 (" + builderKey + ") has no tier"},
		"two missing fields":            {strings.Replace(strings.Replace(one, "active = true\n", "", 1), "by = \"saasy\"\n", "", 1), "has no active, by"},
		"an empty reason":               {strings.Replace(one, `reason = "a test's fixture"`, `reason = "  "`, 1), "has no reason"},
		"no since":                      {strings.Replace(one, "since = 2026-10-29\n", "", 1), "has no since"},
		"a since that is no date":       {strings.Replace(one, "since = 2026-10-29", `since = "2026-10-29"`, 1), "since is a date, written as 2026-10-29 with no quotes"},
		"a since with a time":           {strings.Replace(one, "since = 2026-10-29", "since = 2026-10-29T10:00:00Z", 1), "since is a date"},
		"a role saasy does not know":    {strings.Replace(one, `role = "builder"`, `role = "pilot"`, 1), `role "pilot" is not one saasy takes; it takes builder, architect, inspector`},
		"a kind the role does not take": {strings.Replace(one, `kind = "code"`, `kind = "review"`, 1), `kind "review" is not one the builder takes; it takes code, integration, contracts`},
		"a harness saasy does not know": {strings.Replace(one, `harness = "claudecode"`, `harness = "gemini"`, 1), `harness "gemini" is not one saasy knows`},
		"an effort saasy does not know": {strings.Replace(one, `effort = "high"`, `effort = "ultracode"`, 1), `effort "ultracode" is not one claudecode accepts`},
		"an alias":                      {strings.Replace(one, `model = "claude-fable-5-1"`, `model = "Opus[1m]"`, 1), `model "Opus[1m]" is an alias claudecode documents`},
		"two entries with one key":      {one + one, "roster.toml: entry 2 (" + builderKey + ") has the key of entry 1"},
		"the researcher":                {strings.Replace(one, `role = "builder"`, `role = "researcher"`, 1), `role "researcher" is not built yet, and no roster holds it until it is`},
		"the wrecker":                   {strings.Replace(one, `role = "builder"`, `role = "wrecker"`, 1), `role "wrecker" is not built yet`},
		"the surveyor":                  {strings.Replace(one, `role = "builder"`, `role = "surveyor"`, 1), `role "surveyor" is not built yet`},
		"by saasy, not in its list":     {strings.Replace(one, `model = "claude-fable-5-1"`, `model = "claude-opus-6"`, 1), `is by = "saasy", and its key is not in saasy's list`},
		"by saasy, an effort it lacks":  {strings.Replace(strings.Replace(one, `model = "claude-fable-5-1"`, `model = "claude-opus-4-6"`, 1), `effort = "high"`, `effort = "xhigh"`, 1), `effort "xhigh" is not one claude-opus-4-6 takes`},
		"by someone else":               {strings.Replace(one, `by = "saasy"`, `by = "example"`, 1), `has by = "example"; it is "saasy", a key of saasy's list, or "project"`},
		"a tier above 5":                {strings.Replace(one, "tier = 5", "tier = 6", 1), "has tier 6; a tier is 0 to 5, 0 retired"},
		"a key saasy does not know":     {one + "note = 1\n", "roster.toml has keys saasy does not know: entry.note"},
		"a key in another case":         {strings.Replace(one, "tier = 5", "Tier = 5", 1), "roster.toml: the key"},
	} {
		if _, _, err := ParseRoster([]byte(c.text), today); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}

	// A project's own line, a model too new for the list, is taken and warned
	// of at every load; a model within 60 days of its retirement is warned of
	// with its date, and not before.
	own := strings.Replace(strings.Replace(one, `model = "claude-fable-5-1"`, `model = "claude-opus-6"`, 1), `by = "saasy"`, `by = "project"`, 1)
	r, warnings, err := ParseRoster([]byte(own), today)
	if err != nil || len(r.Entries) != 1 || r.Entries[0].By != ByProject || len(warnings) != 1 || !strings.Contains(warnings[0], "builder;code;claudecode;claude-opus-6;high is the project's own line") {
		t.Errorf("a project's own line: %+v, %q, %v", r, warnings, err)
	}
	// None for an entry that takes no work, inactive or at tier 0; each said
	// once a command, however many times a charter is read; and past its date
	// a model is warned of as retired.
	for _, off := range []string{strings.Replace(own, "active = true", "active = false", 1), strings.Replace(own, "tier = 5", "tier = 0", 1)} {
		if _, warnings, err := ParseRoster([]byte(off), today); err != nil || len(warnings) != 0 {
			t.Errorf("an entry that takes no work warned of: %q, %v", warnings, err)
		}
	}
	var logged bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(logger) })
	// What this process has said, set aside for the row and put back after,
	// so that the row passes run twice in one process (-count=2).
	said.Lock()
	before := said.lines
	said.lines = map[string]bool{}
	said.Unlock()
	t.Cleanup(func() {
		said.Lock()
		said.lines = before
		said.Unlock()
	})
	for range 3 {
		sayOnce([]string{"a warning of this test's own"})
	}
	if n := strings.Count(logged.String(), "a warning of this test's own"); n != 1 {
		t.Errorf("a warning read three times was said %d times", n)
	}
	// Each names its project, so two projects' warnings alike are each said,
	// once.
	for range 2 {
		for _, project := range []string{"town", "city"} {
			sayOnce(ofProject(project, []string{"a warning two projects share"}))
		}
	}
	for _, project := range []string{"town", "city"} {
		if n := strings.Count(logged.String(), "project "+project+": a warning two projects share"); n != 1 {
			t.Errorf("project %s's warning was said %d times:\n%s", project, n, logged.String())
		}
	}
	old := strings.Replace(one, `model = "claude-fable-5-1"`, `model = "claude-opus-4-6"`, 1)
	within, retired := "its model claude-opus-4-6 retires no sooner than 2027-02-05, by its vendor's page, which is within 60 days", "its model claude-opus-4-6 is retired, its vendor's page dating it no sooner than 2027-02-05, which has passed"
	for day, want := range map[string]string{"2026-10-29": "", "2026-12-06": "", "2026-12-07": within, "2027-01-15": within, "2027-02-05": retired, "2027-03-01": retired} {
		at, _ := time.Parse(time.DateOnly, day)
		_, warnings, err := ParseRoster([]byte(old), at)
		if err != nil || want == "" && len(warnings) > 0 || want != "" && (len(warnings) != 1 || !strings.Contains(warnings[0], want)) {
			t.Errorf("on %s: %q, %v; want %q", day, warnings, err, want)
		}
	}

	// An encoded roster reads back.
	start := StartingRoster(DayOf(today), config.Key{Role: config.RoleBuilder, Kind: config.KindCode, Harness: config.VendorClaudeCode, Model: "claude-fable-5-1", Effort: "high"})
	raw, err := start.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, _, err := ParseRoster(raw, today)
	if err != nil || !slices.Equal(back.Entries, start.Entries) || len(back.Entries) != 8 || !strings.HasPrefix(string(raw), "# The roster of a saasy project") {
		t.Errorf("the starting roster read back: %+v, %v\n%s", back, err, raw)
	}
	if e, _ := back.Find(start.Entries[7].Key); !e.saasys() || e.Reason != "our estimate from Terminal-Bench 4.0, no results yet (saasy's starting tier 3)" || e.Since.String() != "2026-10-29" {
		t.Errorf("an entry saasy wrote: %+v", e)
	}
}

// inPlace changes a plain block's value on its own line, and refuses, as a
// roster for `charter apply` or `sync`, one whose changed key's value is a
// multi-line string, one written as inline tables, one whose header is
// spelled [[ entry ]], and one whose changed key is quoted, each of which
// reads as a roster. The commands' rows are
// TestTheRosterInTheCharterThroughItsCommands.
func TestTheRosterEditedInPlace(t *testing.T) {
	today := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	one := testutil.RosterEntry(builderKey)
	changed := func(r *Roster) []Entry {
		now := slices.Clone(r.Entries)
		now[0].Tier, now[0].Reason = 3, "another reason"
		return now
	}
	r, _, err := ParseRoster([]byte(one), today)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := inPlace([]byte(one), r.Entries, changed(r)); err != nil || !strings.Contains(string(got), "tier = 3\n") || !strings.Contains(string(got), `reason = "another reason"`) {
		t.Errorf("a plain block changed in place: %v\n%s", err, got)
	}
	for name, text := range map[string]string{
		"a multi-line string on the changed key": strings.Replace(one, `reason = "a test's fixture"`, "reason = \"\"\"\na test's\nfixture\"\"\"", 1),
		"an inline table":                        `entry = [{role = "builder", kind = "code", harness = "claudecode", model = "claude-fable-5-1", effort = "high", tier = 5, since = 2026-10-29, reason = "a test's fixture", active = true, by = "saasy"}]` + "\n",
		"a [[ entry ]] header":                   strings.Replace(one, "[[entry]]", "[[ entry ]]", 1),
		"a quoted key":                           strings.Replace(one, "tier = 5", `"tier" = 5`, 1),
	} {
		r, _, err := ParseRoster([]byte(text), today)
		if err != nil || len(r.Entries) != 1 {
			t.Fatalf("%s does not read as a roster: %v", name, err)
		}
		if got, err := inPlace([]byte(text), r.Entries, changed(r)); !errors.Is(err, errNotInPlace) {
			t.Errorf("%s: %v\n%s", name, err, got)
		}
	}
}

// The roster file's header shows an entry as saasy writes it: its example,
// read as a roster, is one entry at saasy's starting tier and reason for its
// key, with saasy's mark.
func TestTheRostersHeaderShowsAnEntryAsSaasyWritesIt(t *testing.T) {
	_, block, _ := strings.Cut(rosterHeader, "# [[entry]]\n")
	block, _, _ = strings.Cut(block, "#\n")
	text := "[[entry]]\n"
	for l := range strings.Lines(block) {
		text += strings.TrimPrefix(l, "#")
	}
	r, _, err := ParseRoster([]byte(text), time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	if err != nil || r == nil || len(r.Entries) != 1 {
		t.Fatalf("the header's example: %v\n%s", err, text)
	}
	e := r.Entries[0]
	tier, why, ok := config.StartingTier(e.Key)
	if !ok || e.Tier != tier || e.Reason != saasysReason(tier, why) || e.By != BySaasy || !e.saasys() {
		t.Errorf("the header's example: %+v; saasy's tier %d (%s), %v", e, tier, why, ok)
	}
}

// `saasy roster` gives saasy's tier only to a key saasy gives a starting
// tier: a key of a model that takes its tiers from one the list does not
// hold is left out of saasy's half, never printed at tier 0, and the roster's
// entry on it is listed once, as a key saasy gives none.
func TestTheRosterListingGivesNoTierWhereSaasyGivesNone(t *testing.T) {
	was := config.Models[config.VendorClaudeCode]
	t.Cleanup(func() { config.Models[config.VendorClaudeCode] = was })
	// claude-opus-5-6 alone, so the model it takes its tiers from is not
	// listed.
	taking, _ := config.ListedModel(config.VendorClaudeCode, "claude-opus-5-6")
	config.Models[config.VendorClaudeCode] = []config.Model{taking}
	k := config.Key{Role: config.RoleBuilder, Kind: config.KindCode, Harness: config.VendorClaudeCode, Model: "claude-opus-5-6", Effort: "xhigh"}
	if tier, reason, ok := config.StartingTier(k); ok {
		t.Fatalf("%s has a starting tier, %d (%s)", k, tier, reason)
	}
	ch := &Charter{Roster: &Roster{Entries: []Entry{{Key: k, Tier: 5, Reason: "a test's fixture", Active: true, By: BySaasy}}}}
	var on []RosterLine
	for _, l := range ch.RosterListing() {
		if l.Key.Harness != config.VendorClaudeCode {
			continue
		}
		if l.SaasyTier != nil {
			t.Errorf("%s is listed at saasy's tier %d (%s)", l.Key, *l.SaasyTier, l.SaasyReason)
		}
		on = append(on, l)
	}
	if len(on) != 1 || on[0].Key != k || on[0].Project == nil || on[0].Project.Tier != 5 {
		t.Errorf("the roster's entry on %s: %+v", k, on)
	}
}

// A Builder's table and the [architect] table are refused for an entry not
// in the roster, inactive, or at tier 0, naming the nearest listed key;
// [architect] without model or effort is refused; a charter without
// threat_level, or with one outside 1 to 5, is refused; a Builder's tags are
// held to the list and the project's own, two tables on one repository with
// different tags refused; a ticket's override is held to the roster as a
// table is. The filing, scheduling, update, and preflight rows are the
// ticket's and run's tests of this name, and `saasy architect`'s the
// architect's.
func TestTablesAndOverridesNameEntries(t *testing.T) {
	text := charterOf("api", "git@example.invalid:town/api.git", "")
	both := rosterWith(nil, architectKey, builderKey)
	check := func(text, roster string) []string {
		t.Helper()
		return checkLaid(t, text, map[string][]byte{RosterFile: []byte(roster)})
	}
	near := "builder;code;claudecode;claude-fable-5-1;medium"
	// The Builder's entry is the second of both: a change after its role line
	// is its own.
	builder := func(from, to string) string {
		at := strings.Index(both, `role = "builder"`)
		return both[:at] + strings.Replace(both[at:], from, to, 1) + testutil.RosterEntry(near)
	}
	if problems := checkFiles(place{project: "town", home: t.TempDir(), root: t.TempDir()}, []node{{Path: File, Kind: regular}}, map[string][]byte{File: []byte(text)}).problems; !slices.ContainsFunc(problems, func(p string) bool {
		return strings.Contains(p, "is not in the charter, which holds no roster.toml; the nearest listed in saasy's list is")
	}) {
		t.Errorf("no roster at all: %q", problems)
	}
	// The nearest key named is of the table's own role and kind, an
	// [architect] table's an Architect's.
	for name, c := range map[string]struct{ roster, want string }{
		"the Builder's entry not there":   {rosterWith(nil, architectKey, near), `builder "api": its entry ` + builderKey + " is not in roster.toml; the nearest listed in the roster is " + near + ". `saasy roster add '" + builderKey + "'` turns it on"},
		"the Builder's entry inactive":    {builder("active = true", "active = false"), `builder "api": its entry ` + builderKey + " is inactive in roster.toml, and an inactive entry takes no work; the nearest listed in the roster is " + near + ". `saasy roster add '" + builderKey + "'` turns it on"},
		"the Builder's entry retired":     {builder("tier = 5", "tier = 0"), `builder "api": its entry ` + builderKey + " is retired in roster.toml (tier 0), and a retired entry takes no work; the nearest listed in the roster is " + near},
		"the Architect's entry not there": {rosterWith(nil, builderKey), `[architect]: its entry ` + architectKey + " is not in roster.toml; the nearest listed in saasy's list is architect;design;claudecode;claude-opus-5-6;xhigh"},
		"the Architect's entry inactive":  {strings.Replace(both, "active = true", "active = false", 1), `[architect]: its entry ` + architectKey + " is inactive in roster.toml"},
		"the Architect's entry retired":   {strings.Replace(both, "tier = 5", "tier = 0", 1), `[architect]: its entry ` + architectKey + " is retired in roster.toml (tier 0)"},
	} {
		if problems := check(text, c.roster); !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, c.want) }) {
			t.Errorf("%s: %q; want %q", name, problems, c.want)
		}
	}
	if problems := check(text, both); len(problems) > 0 {
		t.Errorf("both entries there: %q", problems)
	}

	// [architect]'s model and effort required; the threat level required, 1
	// to 5.
	for name, c := range map[string]struct{ text, want string }{
		"[architect] without a model": {headBare + "[architect]\neffort = \"xhigh\"\n", "[architect] needs model and effort"},
		"[architect] without effort":  {headBare + "[architect]\nmodel = \"claude-opus-5-5\"\n", "[architect] needs model and effort"},
		"no [architect]":              {headBare, "[architect] needs model and effort"},
		"no threat level":             {strings.Replace(head, "threat_level = 5\n", "", 1), "threat_level is 0, and it is required, 1 to 5"},
		"a threat level of 0":         {strings.Replace(head, "threat_level = 5", "threat_level = 0", 1), "threat_level is 0"},
		"a threat level of 6":         {strings.Replace(head, "threat_level = 5", "threat_level = 6", 1), "threat_level is 6, and it is required, 1 to 5"},
		"a threat level that is text": {strings.Replace(head, "threat_level = 5", `threat_level = "5"`, 1), "cannot be read"},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
	for _, level := range []string{"1", "3", "5"} {
		if c, err := Parse([]byte(strings.Replace(head, "threat_level = 5", "threat_level = "+level, 1))); err != nil || c.ThreatLevel == 0 {
			t.Errorf("threat level %s: %v", level, err)
		}
	}

	// A Builder's tags: saasy's words, an alias written as its word, the
	// project's own; more than 10, a word of neither, or a project's word that
	// is saasy's refused; two tables on one repository, its remote spelled
	// another way, with different tags refused, and with the same tags taken;
	// and two on different repositories whose remotes end in one name refused,
	// naming both.
	tagged := func(tags string) string {
		return head + "[tags]\narea = [\"embedded\"]\n" + testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go") + "tags = " + tags + "\n"
	}
	second := func(remote, tags string) string {
		return "\n[builders.api2]\nremote = \"" + remote + "\"\nharness = \"claudecode\"\nmodel = \"claude-fable-5-1\"\neffort = \"high\"\npolicy = \"go\"\naccount = \"claude\"\ntags = " + tags + "\n"
	}
	if c, err := Parse([]byte(tagged(`["go", "cli"]`) + second("https://example.invalid/Town/api", `["cli", "golang"]`))); err != nil || len(c.Builders) != 2 {
		t.Errorf("two tables on one repository, the same tags: %v", err)
	}
	if c, err := Parse([]byte(tagged(`["golang", "cli", "embedded", "fix"]`))); err != nil || !slices.Equal(c.Builders["api"].Tags, []string{"golang", "cli", "embedded", "fix"}) || !slices.Equal(c.Tags.Area, []string{"embedded"}) {
		t.Errorf("tags of saasy's, an alias, and the project's own: %+v, %v", c, err)
	}
	for name, c := range map[string]struct{ text, want string }{
		"more than 10":               {tagged(`["go", "cli", "web", "api", "test", "docs", "ci", "perf", "build", "chore", "style"]`), `builder "api": tags names 11 tags, and a row carries at most 10`},
		"a word of neither":          {tagged(`["gopher"]`), `builder "api": tag "gopher" is neither saasy's`},
		"outside the format":         {tagged(`["Go"]`), `tag "Go" is not a tag`},
		"a project word saasy's":     {strings.Replace(tagged(`["go"]`), `area = ["embedded"]`, `area = ["web"]`, 1), `[tags] area: "web" is saasy's own, in its area group`},
		"two tables, other tags":     {tagged(`["go"]`) + second("https://example.invalid/Town/api", `["golang", "cli"]`), `builders "api" and "api2" are on one repository, example.invalid/town/api, and carry different tags (go and cli, go)`},
		"two repositories, one name": {tagged(`["go", "cli"]`) + second("git@example.invalid:elsewhere/api.git", `["cli", "golang"]`), `builders "api" and "api2" are on different repositories, git@example.invalid:town/api.git and git@example.invalid:elsewhere/api.git, whose remotes end in one name, api`},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}

	// A ticket's override makes an entry of its Builder's role, kind, and
	// harness, held to the roster as a table is.
	ch := charterWith(t, text, rosterWith(nil, architectKey, builderKey, "builder;code;claudecode;claude-opus-5-5;high"))
	for name, c := range map[string]struct{ model, effort, want string }{
		"none":                      {"", "", ""},
		"a model of the roster's":   {"claude-opus-5-5", "", ""},
		"an alias":                  {"opus", "", `model "opus" is an alias claudecode documents`},
		"a model not in the roster": {"claude-sonnet-5-5", "", "its entry builder;code;claudecode;claude-sonnet-5-5;high is not in roster.toml; the nearest listed in the roster is"},
		"an effort alone not there": {"", "max", "its entry builder;code;claudecode;claude-fable-5-1;max is not in roster.toml"},
		"both, not there":           {"claude-opus-5-5", "low", "builder;code;claudecode;claude-opus-5-5;low is not in roster.toml"},
	} {
		_, err := ch.Place("api", c.model, c.effort)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
	// The one lookup returns the entry, and has none for a Builder the
	// charter does not register: it names it (the addressee's check still
	// comes first at filing).
	if _, err := ch.Place("ghost", "opus", ""); err == nil || !strings.Contains(err.Error(), `builder "ghost" is not registered`) {
		t.Errorf("a Builder the charter does not register: %v", err)
	}
}

// charterWith is the Charter a commit of text and roster reads as, its check
// passed: what Open gives a command.
func charterWith(t *testing.T, text, roster string) *Charter {
	t.Helper()
	got := checked{}
	got.judge(place{project: "town", home: t.TempDir(), root: t.TempDir()}, map[string][]byte{File: []byte(text), RosterFile: []byte(roster)})
	if len(got.problems) > 0 {
		t.Fatalf("the charter does not check: %q", got.problems)
	}
	return &Charter{Project: "town", TicketPrefix: got.contents.TicketPrefix, Builders: got.contents.Builders, Architect: got.contents.Architect, ThreatLevel: got.contents.ThreatLevel, Tags: got.contents.Tags, Roster: got.roster}
}

// An effort a model lacks is refused for the [architect] table and for a
// ticket's override (xhigh on claude-opus-4-6, ultra on gpt-6-astra); an
// unknown model is refused unless the roster has it by = "project". The list
// itself is config's test of this name.
func TestSaasysModelListRefusesWhatItDoesNotHold(t *testing.T) {
	if _, err := Parse([]byte(headBare + "[architect]\nmodel = \"claude-opus-4-6\"\neffort = \"xhigh\"\n")); err == nil || !strings.Contains(err.Error(), `[architect] effort "xhigh" is not one claude-opus-4-6 takes; it takes low, medium, high, max`) {
		t.Errorf("xhigh on claude-opus-4-6 in [architect]: %v", err)
	}
	codex := strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `account = "claude"`, `account = "plan"`, `model = "claude-fable-5-1"`, `model = "gpt-6-astra"`, `effort = "high"`, `effort = "max"`).Replace(testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go"))
	ch := charterWith(t, head+codex, rosterWith(nil, architectKey, "builder;code;codex;gpt-6-astra;max"))
	if _, err := ch.Place("api", "", "ultra"); err == nil || !strings.Contains(err.Error(), `effort "ultra" is not one codex accepts`) {
		t.Errorf("ultra on gpt-6-astra in an override: %v", err)
	}
	claude := charterWith(t, charterOf("api", "git@example.invalid:town/api.git", ""), rosterWith(nil, architectKey, builderKey))
	if _, err := claude.Place("api", "claude-opus-4-6", "xhigh"); err == nil || !strings.Contains(err.Error(), `effort "xhigh" is not one claude-opus-4-6 takes`) {
		t.Errorf("xhigh on claude-opus-4-6 in an override: %v", err)
	}

	// An unknown model: refused at the table and the roster unless the roster
	// holds it by = "project".
	text := strings.Replace(charterOf("api", "git@example.invalid:town/api.git", ""), `model = "claude-fable-5-1"`, `model = "claude-opus-6"`, 1)
	unknown := "builder;code;claudecode;claude-opus-6;high"
	if problems := checkLaid(t, text, map[string][]byte{RosterFile: []byte(rosterWith(nil, architectKey))}); !slices.ContainsFunc(problems, func(p string) bool {
		return strings.Contains(p, "its entry "+unknown+" is not in roster.toml") && strings.Contains(p, `the project's own line, by = "project"`)
	}) {
		t.Errorf("an unknown model with no line: %q", problems)
	}
	if problems := checkLaid(t, text, map[string][]byte{RosterFile: []byte(rosterWith(nil, architectKey, unknown))}); !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, `is by = "saasy", and its key is not in saasy's list`) }) {
		t.Errorf("an unknown model by saasy: %q", problems)
	}
	own := rosterWith(map[string]string{`model = "claude-opus-6"` + "\neffort = \"high\"\ntier = 5\nsince = 2026-10-29\nreason = \"a test's fixture\"\nactive = true\nby = \"saasy\"": `model = "claude-opus-6"` + "\neffort = \"high\"\ntier = 3\nsince = 2026-10-29\nreason = \"too new for the list\"\nactive = true\nby = \"project\""}, architectKey, unknown)
	if problems := checkLaid(t, text, map[string][]byte{RosterFile: []byte(own)}); len(problems) > 0 {
		t.Errorf("an unknown model the roster has by = project: %q", problems)
	}
}

// `saasy tags` prints the tag list by group, each word with its aliases, and
// the project's own words; --json too. The list itself is config's test of
// this name.
func TestSaasysTagListIsCheckedAndPrinted(t *testing.T) {
	groups := TagListing(config.ProjectTags{Area: []string{"embedded"}})
	var printed bytes.Buffer
	printTags(&printed, cli.Palette{}, groups)
	text := printed.String()
	for _, want := range []string{"language\n", "area\n", "task\n", "  go ", "golang, golang-examples", "  bug-fix ", "fix, bugfix, bug", "the project's own: embedded"} {
		if !strings.Contains(text, want) {
			t.Errorf("saasy tags does not print %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "language\n") > strings.Index(text, "area\n") || strings.Index(text, "area\n") > strings.Index(text, "task\n") {
		t.Errorf("the groups are not in order:\n%s", text)
	}

	// Through the command, with no project registered: saasy's list alone.
	testutil.TempHome(t)
	for _, asJSON := range []bool{false, true} {
		var stdout bytes.Buffer
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		RegisterRosterCommands(root, &cli.Output{Stdout: &stdout, Stderr: io.Discard, JSON: asJSON})
		root.SetArgs([]string{"tags"})
		root.SetContext(t.Context())
		if err := root.Execute(); err != nil {
			t.Fatalf("saasy tags: %v", err)
		}
		if !asJSON {
			if !strings.Contains(stdout.String(), "language\n") || !strings.Contains(stdout.String(), "  revert") {
				t.Errorf("saasy tags:\n%s", stdout.String())
			}
			continue
		}
		var got []TagGroup
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || len(got) != 3 || got[0].Group != "language" || len(got[2].Words) != 11 || got[1].Own == nil {
			t.Errorf("saasy tags --json: %+v, %v", got, err)
		}
	}
}

//go:build integration

package charter

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The roster's warnings at every load each name their project, so two
// projects whose rosters warn alike each have theirs said, once however
// often each charter is opened, and on the Charter too. The rows of sayOnce
// are TestTheRosterInTheCharter.
func TestEachProjectsRosterWarningNamesIt(t *testing.T) {
	said.Lock()
	before := said.lines
	said.lines = map[string]bool{}
	said.Unlock()
	t.Cleanup(func() {
		said.Lock()
		said.lines = before
		said.Unlock()
	})
	var logged bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(logger) })
	p := config.Paths{Root: t.TempDir()}
	own := "builder;code;claudecode;claude-opus-6;high"
	text := head + strings.Replace(testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go"), `model = "claude-fable-5-1"`, `model = "claude-opus-6"`, 1)
	roster := testutil.RosterEntry(architectKey) + strings.Replace(testutil.RosterEntry(own), `by = "saasy"`, `by = "project"`, 1)
	for _, project := range []string{"town", "city"} {
		testutil.CharterWith(t, p.Charter(project), text, map[string]string{RosterFile: roster})
		for range 2 {
			ch, err := At(p, project, config.Project{}).Open(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(ch.Warnings) != 1 || !strings.HasPrefix(ch.Warnings[0], "project "+project+": roster.toml entry "+own+" is the project's own line") {
				t.Errorf("project %s's warnings: %q", project, ch.Warnings)
			}
		}
	}
	for _, project := range []string{"town", "city"} {
		if n := strings.Count(logged.String(), "project "+project+": roster.toml entry "+own); n != 1 {
			t.Errorf("project %s's warning was said %d times:\n%s", project, n, logged.String())
		}
	}
}

// roster runs `saasy roster` with args against the machine's root, and
// returns what it printed.
func (m *machine) roster(asJSON bool, args ...string) (string, error) {
	m.t.Helper()
	m.t.Setenv(config.EnvHome, m.p.Root)
	m.t.Setenv(config.EnvSession, "")
	var stdout bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterRosterCommands(root, &cli.Output{Stdout: &stdout, Stderr: &bytes.Buffer{}, JSON: asJSON})
	root.SetArgs(append([]string{"roster"}, args...))
	root.SetContext(m.t.Context())
	err := root.Execute()
	return stdout.String(), err
}

// change runs a roster change with the given answer on a stand-in terminal,
// and returns the result, the error, and what was shown.
func (m *machine) change(do func(Clone, RosterOptions) (RosterResult, error), answer string, isTerminal bool) (RosterResult, error, string) {
	m.t.Helper()
	var shown strings.Builder
	res, err := do(m.c, RosterOptions{In: strings.NewReader(answer), Out: &shown, IsTerminal: func() bool { return isTerminal }})
	return res, err, shown.String()
}

// `saasy roster` prints saasy's list beside the project's lines;
// `saasy roster add` and `update` show the change and commit on yes, do
// nothing on any other answer, and are refused from a session and without a
// terminal; `update` without a key passes over an entry whose tier is the
// project's; and a new project's first commit holds the seven entries, its
// [architect], and threat_level 5. Add and update change the roster's lines in
// place, comments and layout kept, update without a key leaving a reason
// edited at saasy's tier as written; add takes several keys in one commit; a
// missing entry's refusal names both ways and prints the block; and roster and
// tags print saasy's lists under a charter that fails. The load is
// TestTheRosterInTheCharter.
func TestTheRosterInTheCharterThroughItsCommands(t *testing.T) {
	m, remote := seeded(t, base+api)
	day := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	rosterToday = func() time.Time { return day }
	t.Cleanup(func() { rosterToday = time.Now })

	// saasy roster: every key of saasy's list with its starting tier and
	// reason, the project's tier beside the keys the roster holds.
	out, err := m.roster(false)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	lineOf := func(key string) string {
		for _, l := range lines {
			if strings.HasPrefix(l, key+" ") {
				return l
			}
		}
		return ""
	}
	if l := lineOf(builderKey); !strings.Contains(l, "3 "+config.ReasonBoard+" | tier 5 since 2026-10-29, active, by saasy") {
		t.Errorf("the Builder's key: %q", l)
	}
	if l := lineOf("builder;code;claudecode;claude-opus-5-5;xhigh"); !strings.Contains(l, "5 our results") || strings.Contains(l, "|") {
		t.Errorf("a key the roster does not hold: %q", l)
	}
	if n := len(config.ListedKeys()) + 2; len(lines) != n {
		t.Errorf("saasy roster printed %d lines, want %d: the heading and each key", len(lines), n)
	}
	raw, err := m.roster(true)
	var listed []RosterLine
	if err != nil || json.Unmarshal([]byte(raw), &listed) != nil || len(listed) != len(config.ListedKeys()) {
		t.Fatalf("saasy roster --json: %d lines, %v", len(listed), err)
	}

	// roster add: refused from a session and without a terminal, nothing on
	// any other answer, and on yes committed as the person and pushed.
	before := m.git("rev-parse", "HEAD")
	key := "builder;code;claudecode;claude-opus-5-5;xhigh"
	add := func(c Clone, o RosterOptions) (RosterResult, error) {
		return c.RosterAdd(t.Context(), []string{key}, o)
	}
	if _, err, _ := m.change(add, "yes\n", false); err == nil || !strings.Contains(err.Error(), "asks yes or no on a terminal") {
		t.Errorf("roster add with no terminal: %v", err)
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	if _, err, _ := m.change(add, "yes\n", true); err == nil || !strings.Contains(err.Error(), "is not run from a session") {
		t.Errorf("roster add from a session: %v", err)
	}
	t.Setenv(config.EnvSession, "")
	for _, answer := range []string{"no\n", "y\n", ""} {
		res, err, shown := m.change(add, answer, true)
		if err != nil || !res.Declined || m.git("rev-parse", "HEAD") != before || !strings.Contains(shown, "Nothing was changed.") {
			t.Errorf("roster add answered %q: %+v, %v", answer, res, err)
		}
		if !strings.Contains(shown, key+" added at saasy's starting tier 5 (our results (saasy's starting tier 5)), since 2026-11-02, active, by saasy") || !strings.Contains(shown, `+ model = "claude-opus-5-5"`) {
			t.Errorf("roster add does not show the change:\n%s", shown)
		}
	}
	res, err, shown := m.change(add, "yes\n", true)
	if err != nil || res.Declined || !res.Pushed || res.Commit == before || testutil.GitOut(t, remote, "rev-parse", "main") != res.Commit {
		t.Fatalf("roster add on yes: %+v, %v\n%s", res, err, shown)
	}
	ch := m.open()
	if e, ok := ch.Roster.Find(mustKey(t, key)); !ok || e.Tier != 5 || !e.Active || e.By != BySaasy || e.Since.String() != "2026-11-02" || !e.saasys() {
		t.Errorf("the entry added: %+v, %v", e, ok)
	}
	if len(ch.Uncommitted) != 0 {
		t.Errorf("the folder is not the commit: %q", ch.Uncommitted)
	}
	if _, err, _ := m.change(add, "yes\n", true); err == nil || !strings.Contains(err.Error(), "is active already") {
		t.Errorf("an entry active already: %v", err)
	}
	other := func(c Clone, o RosterOptions) (RosterResult, error) {
		return c.RosterAdd(t.Context(), []string{"builder;code;claudecode;claude-opus-6;high"}, o)
	}
	if _, err, _ := m.change(other, "yes\n", true); err == nil || !strings.Contains(err.Error(), "is not a key of saasy's list") || !strings.Contains(err.Error(), `by = "project"`) {
		t.Errorf("a key not in saasy's list: %v", err)
	}

	// An inactive entry is turned on, its tier kept.
	held := readFile(t, filepath.Join(m.c.Dir, RosterFile))
	m.write(RosterFile, held+strings.Replace(testutil.RosterEntry("builder;code;claudecode;claude-sonnet-5-5;high"), "active = true", "active = false", 1))
	m.commit("an inactive entry")
	m.git("push", "-q", "origin", "HEAD:main")
	on := func(c Clone, o RosterOptions) (RosterResult, error) {
		return c.RosterAdd(t.Context(), []string{"builder;code;claudecode;claude-sonnet-5-5;high"}, o)
	}
	if res, err, _ := m.change(on, "yes\n", true); err != nil || len(res.Changes) != 1 || !strings.Contains(res.Changes[0], "turned on, its tier 5 kept") {
		t.Errorf("an inactive entry turned on: %+v, %v", res, err)
	}

	// roster update: without a key, saasy's newer tiers for each entry whose
	// tier is still saasy's, and none for one the project moved; with a key,
	// that entry's whatever its tier.
	stale := strings.NewReplacer("tier = 5", "tier = 2", `reason = "a test's fixture"`, `reason = "an older estimate (saasy's starting tier 2)"`).Replace(testutil.RosterEntry("builder;code;claudecode;claude-sonnet-5-5;max"))
	moved := strings.NewReplacer("tier = 5", "tier = 4", `reason = "a test's fixture"`, `reason = "promoted after five runs (saasy's starting tier 3)"`).Replace(testutil.RosterEntry("builder;code;claudecode;claude-sonnet-5-5;xhigh"))
	m.write(RosterFile, readFile(t, filepath.Join(m.c.Dir, RosterFile))+stale+moved)
	m.commit("an older release's entry, and one the project moved")
	m.git("push", "-q", "origin", "HEAD:main")
	update := func(key string) func(Clone, RosterOptions) (RosterResult, error) {
		return func(c Clone, o RosterOptions) (RosterResult, error) {
			var keys []string
			if key != "" {
				keys = []string{key}
			}
			return c.RosterUpdate(t.Context(), keys, o)
		}
	}
	if res, err, _ := m.change(update(""), "no\n", true); err != nil || !res.Declined || len(res.Changes) != 1 || !strings.HasPrefix(res.Changes[0], "builder;code;claudecode;claude-sonnet-5-5;max: tier 2 to 3") {
		t.Errorf("roster update, answered no: %+v, %v", res, err)
	}
	res, err, shown = m.change(update(""), "yes\n", true)
	if err != nil || len(res.Changes) != 1 || !res.Pushed {
		t.Fatalf("roster update: %+v, %v\n%s", res, err, shown)
	}
	ch = m.open()
	if e, _ := ch.Roster.Find(mustKey(t, "builder;code;claudecode;claude-sonnet-5-5;max")); e.Tier != 3 || e.Reason != config.ReasonBoard+" (saasy's starting tier 3)" || e.Since.String() != "2026-11-02" {
		t.Errorf("the older release's entry: %+v", e)
	}
	if e, _ := ch.Roster.Find(mustKey(t, "builder;code;claudecode;claude-sonnet-5-5;xhigh")); e.Tier != 4 || e.Since.String() != "2026-10-29" {
		t.Errorf("the entry the project moved was taken: %+v", e)
	}
	if _, err, _ := m.change(update(""), "yes\n", true); err == nil || !strings.Contains(err.Error(), "there is nothing to update") {
		t.Errorf("roster update with nothing to take: %v", err)
	}
	if res, err, _ := m.change(update("builder;code;claudecode;claude-sonnet-5-5;xhigh"), "yes\n", true); err != nil || len(res.Changes) != 1 || !strings.Contains(res.Changes[0], "tier 4 to 3") {
		t.Errorf("roster update with a key: %+v, %v", res, err)
	}
	if _, err, _ := m.change(update("builder;code;claudecode;claude-haiku-5-5;high"), "yes\n", true); err == nil || !strings.Contains(err.Error(), "the roster holds no entry") {
		t.Errorf("roster update of an entry not there: %v", err)
	}
	t.Setenv(config.EnvSession, "builder")
	if _, err, _ := m.change(update(""), "yes\n", true); err == nil || !strings.Contains(err.Error(), "is not run from a session") {
		t.Errorf("roster update from a session: %v", err)
	}
	t.Setenv(config.EnvSession, "")
	if _, err, _ := m.change(update(""), "yes\n", false); err == nil || !strings.Contains(err.Error(), "asks yes or no on a terminal") {
		t.Errorf("roster update with no terminal: %v", err)
	}

	// In place: a roster the person commented and laid out keeps every line
	// but the values changed; update without a key moves an older release's
	// tier, its tier, since, and reason alone, and leaves a reason edited at
	// saasy's tier as written; add turns two keys on in one commit, each block
	// after the rest; and what is shown is what is committed.
	older := "[[entry]]   # an older release's\n  role = \"builder\"\n  kind = \"code\"\n  harness = \"claudecode\"\n  model = \"claude-haiku-5-5\"\n  effort = \"high\"\n" +
		"  tier = 1    # saasy's then\n  since = 2026-10-29\n  reason = \"an older estimate # one (saasy's starting tier 1)\"   # kept\n  active = true\n  by = \"saasy\"\n"
	edited := strings.Replace(testutil.RosterEntry("builder;code;claudecode;claude-haiku-5-5;max"), "tier = 5\n", "tier = 2\n", 1)
	edited = strings.Replace(edited, `reason = "a test's fixture"`, `reason = "our own words for it (saasy's starting tier 2)"`, 1)
	was := "# Our roster, kept by hand.\n\n" + readFile(t, filepath.Join(m.c.Dir, RosterFile)) + "# The haiku entries.\n" + older + "\n" + edited
	m.write(RosterFile, was)
	m.commit("a commented roster")
	m.git("push", "-q", "origin", "HEAD:main")
	res, err, shown = m.change(update(""), "yes\n", true)
	if err != nil || len(res.Changes) != 1 || !strings.HasPrefix(res.Changes[0], "builder;code;claudecode;claude-haiku-5-5;high: tier 1 to 2") {
		t.Fatalf("roster update of a commented roster: %+v, %v\n%s", res, err, shown)
	}
	want := strings.NewReplacer("tier = 1    # saasy's then", "tier = 2    # saasy's then", "since = 2026-10-29\n  reason = \"an older estimate # one (saasy's starting tier 1)\"   # kept",
		"since = 2026-11-02\n  reason = \""+config.ReasonEstimate+" (saasy's starting tier 2)\"   # kept").Replace(was)
	if got := readFile(t, filepath.Join(m.c.Dir, RosterFile)); got != want || m.git("show", "HEAD:"+RosterFile) != strings.TrimSpace(want) {
		t.Errorf("the roster after update, in place:\n%q\nwant:\n%q", got, want)
	}
	if !strings.Contains(shown, `-   tier = 1    # saasy's then`) || !strings.Contains(shown, `+   tier = 2    # saasy's then`) || strings.Contains(shown, "Our roster") {
		t.Errorf("the change shown is not the lines changed alone:\n%s", shown)
	}
	before = m.git("rev-parse", "HEAD")
	two := func(c Clone, o RosterOptions) (RosterResult, error) {
		return c.RosterAdd(t.Context(), []string{"builder;code;claudecode;claude-haiku-5-5;low", "builder;code;claudecode;claude-haiku-5-5;medium"}, o)
	}
	if res, err, _ = m.change(two, "yes\n", true); err != nil || len(res.Changes) != 2 || m.git("rev-list", "--count", before+"..HEAD") != "1" {
		t.Fatalf("roster add of two keys: %+v, %v", res, err)
	}
	if got := readFile(t, filepath.Join(m.c.Dir, RosterFile)); !strings.HasPrefix(got, want+"[[entry]]\nrole = \"builder\"") || strings.Count(got, "[[entry]]") != strings.Count(want, "[[entry]]")+2 {
		t.Errorf("the two entries added after the rest:\n%s", got)
	}

	// A table refused for a missing entry names both ways and prints the
	// entry's block; roster and tags print saasy's lists under a charter that
	// fails, with the warning.
	missing := "builder;code;claudecode;claude-opus-4-8;high"
	m.write(File, base+api+strings.Replace(web, `model = "claude-fable-5-1"`, `model = "claude-opus-4-8"`, 1))
	_, err = m.c.Sync(t.Context(), SyncOptions{})
	block := "[[entry]]\nrole = \"builder\"\nkind = \"code\"\nharness = \"claudecode\"\nmodel = \"claude-opus-4-8\"\neffort = \"high\"\ntier = 2\nsince = 2026-11-02\nreason = \"" + config.ReasonEstimate + " (saasy's starting tier 2)\"\nactive = true\nby = \"saasy\"\n"
	if err == nil || !strings.Contains(err.Error(), "`saasy roster add '"+missing+"'` turns it on with saasy's starting tier where no other change to the charter is pending; where one is, its [[entry]] block") || !strings.Contains(err.Error(), block) {
		t.Errorf("a table naming an entry the roster lacks:\n%v", err)
	}
	m.commit("a table with no entry")
	var stderr bytes.Buffer
	cmd := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	var stdout bytes.Buffer
	RegisterRosterCommands(cmd, &cli.Output{Stdout: &stdout, Stderr: &stderr})
	for _, args := range [][]string{{"roster"}, {"tags"}} {
		stdout.Reset()
		stderr.Reset()
		cmd.SetArgs(args)
		cmd.SetContext(t.Context())
		if err := cmd.Execute(); err != nil || !strings.Contains(stderr.String(), "does not check") || !strings.Contains(stderr.String(), "saasy's list is printed without") ||
			(args[0] == "roster" && len(strings.Split(stdout.String(), "\n")) != len(config.ListedKeys())+2) || (args[0] == "tags" && !strings.Contains(stdout.String(), "golang")) {
			t.Errorf("%v under a charter that fails: %v\n%s\n%s", args, err, stdout.String(), stderr.String())
		}
	}

	// A new project's first commit: saasy's seven starting entries, which it
	// turns on, its [architect] on claude-opus-5-6 at xhigh pointing to the
	// Architect's entry, and threat level 5.
	config.SetCharterSetup(Setup)
	t.Cleanup(func() { config.SetCharterSetup(nil) })
	root := filepath.Join(t.TempDir(), "saasy")
	if _, err := config.Init(root); err != nil {
		t.Fatal(err)
	}
	fresh := testutil.BareRemote(t)
	if _, err := config.AddProject(t.Context(), root, config.AddProjectOptions{Name: "town", TicketPrefix: "tw", CharterRemote: fresh}, vcs.CLI{}); err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	first, err := At(p, "town", cfg.Projects["town"]).OpenForRun(t.Context())
	if err != nil {
		t.Fatalf("the new project's charter: %v", err)
	}
	if first.ThreatLevel != 5 || first.Architect.Model != "claude-opus-5-6" || first.Architect.Effort != "xhigh" || len(first.Roster.Entries) != 7 {
		t.Errorf("the first commit: threat level %d, [architect] %+v, %d entries", first.ThreatLevel, first.Architect, len(first.Roster.Entries))
	}
	for _, s := range config.SaasyvilleEntries {
		tier, _, _ := config.StartingTier(mustKey(t, s))
		if e, ok := first.Roster.Find(mustKey(t, s)); !ok || !e.Active || e.Tier != tier || e.By != BySaasy || !e.saasys() {
			t.Errorf("the first commit's %s: %+v, %v", s, e, ok)
		}
	}
	if e, ok := first.ArchitectEntry(); !ok || e.Tier != 5 {
		t.Errorf("the Architect's entry: %+v, %v", e, ok)
	}
}

// `saasy roster add` of a key of claude-opus-5-6 and one of claude-fable-5-2
// writes each at the tier and reason saasy gives it, the model it comes from
// named, as an entry still at saasy's starting tier; and `saasy roster
// update` takes such an entry as one: an older release's tier on a key of
// claude-opus-5-6 moved to saasy's, the two added passed over.
func TestANewVersionsEntriesAreAddedAndUpdatedAtTheirStartingTiers(t *testing.T) {
	m, _ := seeded(t, base+api)
	day := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	rosterToday = func() time.Time { return day }
	t.Cleanup(func() { rosterToday = time.Now })
	const (
		opus  = "builder;code;claudecode;claude-opus-5-6;xhigh"
		fable = "inspector;review;claudecode;claude-fable-5-2;high"
		older = "inspector;review;claudecode;claude-opus-5-6;high"
	)
	add := func(c Clone, o RosterOptions) (RosterResult, error) {
		return c.RosterAdd(t.Context(), []string{opus, fable}, o)
	}
	res, err, shown := m.change(add, "yes\n", true)
	if err != nil || len(res.Changes) != 2 || !res.Pushed {
		t.Fatalf("roster add: %+v, %v\n%s", res, err, shown)
	}
	// Each entry's reason is saasy's for its key with saasy's mark, naming the
	// model the tier comes from, and roster add's line of it says the key,
	// added, the tier, that model, and the mark.
	ch := m.open()
	for key, want := range map[string]struct {
		tier int
		says []string
	}{
		opus:  {5, []string{"claude-opus-5-5"}},
		fable: {4, []string{"claude-opus-5-6", "educated guess"}},
	} {
		tier, why, _ := config.StartingTier(mustKey(t, key))
		mark := "(saasy's starting tier " + strconv.Itoa(want.tier) + ")"
		says := append([]string{key, " added ", "tier " + strconv.Itoa(want.tier), mark}, want.says...)
		var line string
		for l := range strings.Lines(shown) {
			if strings.Contains(l, key+" added ") {
				line = l
			}
		}
		for _, s := range says {
			if !strings.Contains(line, s) {
				t.Errorf("roster add's line of %s does not say %q:\n%s", key, s, shown)
			}
		}
		e, ok := ch.Roster.Find(mustKey(t, key))
		if !ok || e.Tier != want.tier || tier != want.tier || e.Reason != saasysReason(tier, why) || !e.Active || e.By != BySaasy || !e.saasys() {
			t.Errorf("the entry added: %+v, %v; saasy's tier %d (%s)", e, ok, tier, why)
		}
		for _, s := range append(want.says, mark) {
			if !strings.Contains(e.Reason, s) {
				t.Errorf("the entry added's reason does not say %q: %+v", s, e)
			}
		}
	}
	stale := strings.NewReplacer("tier = 5", "tier = 3", `reason = "a test's fixture"`, `reason = "an older estimate (saasy's starting tier 3)"`).Replace(testutil.RosterEntry(older))
	m.write(RosterFile, readFile(t, filepath.Join(m.c.Dir, RosterFile))+stale)
	m.commit("an older release's entry")
	m.git("push", "-q", "origin", "HEAD:main")
	update := func(c Clone, o RosterOptions) (RosterResult, error) {
		return c.RosterUpdate(t.Context(), nil, o)
	}
	res, err, shown = m.change(update, "yes\n", true)
	if err != nil || len(res.Changes) != 1 || !strings.HasPrefix(res.Changes[0], older+": tier 3 to 4") || !res.Pushed {
		t.Fatalf("roster update: %+v, %v\n%s", res, err, shown)
	}
	tier, why, _ := config.StartingTier(mustKey(t, older))
	if e, _ := m.open().Roster.Find(mustKey(t, older)); e.Tier != 4 || tier != 4 || e.Reason != saasysReason(tier, why) || !strings.Contains(e.Reason, "claude-opus-5-5") || e.Since.String() != "2026-12-22" || !e.saasys() {
		t.Errorf("the older release's entry: %+v; saasy's tier %d (%s)", e, tier, why)
	}
	if _, err, _ := m.change(update, "yes\n", true); err == nil || !strings.Contains(err.Error(), "there is nothing to update") {
		t.Errorf("roster update with every entry at saasy's tier: %v", err)
	}
}

func mustKey(t *testing.T, s string) config.Key {
	t.Helper()
	k, err := config.ParseKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

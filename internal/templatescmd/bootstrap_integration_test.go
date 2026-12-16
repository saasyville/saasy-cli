//go:build integration

package templatescmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// runCommandSaying is runCommand with what reached standard error beside what
// reached standard output.
func runCommandSaying(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var o, e bytes.Buffer
	out := &cli.Output{Stdout: &o, Stderr: &e}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	RegisterCommands(root, out)
	root.SetArgs(args)
	root.SetContext(t.Context())
	err = root.Execute()
	return o.String(), e.String(), err
}

// town registers project town, whose charter, committed with files beside
// it, holds the Builder hall on town-hall at tier 5.
func town(t *testing.T, files map[string]string) config.Paths {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.CharterWith(t, p.Charter("town"), testutil.CharterHead("tw")+testutil.CharterBuilder("hall", "git@github.com:town/town-hall.git", "go"), files)
	return p
}

// filed are the tickets project town's records hold, by their files.
func filed(t *testing.T, p config.Paths) []string {
	t.Helper()
	entries, err := os.ReadDir(p.Tickets("town"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// readFiled is the ticket id as town's records hold it.
func readFiled(t *testing.T, p config.Paths, id string) *ticket.Ticket {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(p.Tickets("town"), id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	tk, err := ticket.ValidateTicketJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// bootstrap files its ticket at the level --level gives, as ticket create
// files a task. With none, or one outside 1 to 5, it is refused in create's
// words, nothing filed. hall's entry is at tier 2 and ops, on its repository,
// at tier 5: at level 2, which the tier rule takes on hall's entry, the task
// is filed ready at it, the rule's way said by its ID; at level 4, above
// hall's tier while ops reaches it, it is refused in the rule's words,
// nothing filed. create's own rows are ticket's
// TestATaskNeedsALevelAndItsRunCarriesItsTags and
// TestTheTierRuleCountsTheTicketsRepository.
func TestABootstrapIsFiledAtItsLevelUnderTheTierRule(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	hall := strings.Replace(testutil.CharterBuilder("hall", "git@github.com:town/town-hall.git", "go"), `model = "claude-fable-5-1"`, `model = "claude-sonnet-5-5"`, 1)
	text, roster := testutil.Completed(testutil.CharterHead("tw") + hall + testutil.CharterBuilder("ops", "git@github.com:town/town-hall.git", "go"))
	low := testutil.RosterEntry("builder;code;claudecode;claude-sonnet-5-5;high")
	roster = strings.Replace(roster, low, strings.Replace(low, "tier = 5", "tier = 2", 1), 1)
	testutil.CharterWith(t, p.Charter("town"), text, map[string]string{"roster.toml": roster})

	for args, want := range map[string]string{
		"":          "a task is filed with its level, --level 1 to 5 from the risk levels' table: the level its pull request is expected at, which picks the Builder",
		"--level 0": "--level 0: a level is 1 to 5, from the risk levels' table",
		"--level 6": "--level 6: a level is 1 to 5, from the risk levels' table",
		"--level 4": "the task is level 4, and its entry builder;code;claudecode;claude-sonnet-5-5;high is at tier 2: a level-4 ticket goes to an entry of tier 4 or above, which the Builders on its repository that take tasks reach (ops). Nothing was filed.",
	} {
		if _, _, err := runCommandSaying(t, append([]string{"bootstrap", "hall", "--project", "town"}, strings.Fields(args)...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("bootstrap %s: %v\nwant an error holding %q", args, err, want)
		}
		if got := filed(t, p); len(got) != 0 {
			t.Errorf("bootstrap %s was refused and filed %v", args, got)
		}
	}

	got, said, err := runCommandSaying(t, "--json", "bootstrap", "hall", "--project", "town", "--level", "2")
	var tk ticket.Ticket
	if err != nil || json.Unmarshal([]byte(got), &tk) != nil {
		t.Fatalf("bootstrap --level 2: %v\n%s", err, got)
	}
	if tk.Level != 2 || tk.Status != ticket.StatusReady || tk.Type != ticket.TypeTask || tk.Priority != ticket.PriorityHigh {
		t.Errorf("a bootstrap at the level its entry's tier takes: %+v", tk)
	}
	if want := "ticket " + tk.ID + " is level 2, on entry builder;code;claudecode;claude-sonnet-5-5;high at tier 2"; !strings.Contains(said, want) {
		t.Errorf("the tier rule's way, said of the filed bootstrap: %q\nwant %q", said, want)
	}
	if stored := readFiled(t, p, tk.ID); stored.Level != 2 || stored.Status != ticket.StatusReady {
		t.Errorf("the records hold %+v", stored)
	}
}

// The bootstrap's task is titled for the Builder's repository, by its name
// from the remote, and filed at priority high, as the records hold it.
func TestTheBootstrapIsTitledForItsRepositoryAtPriorityHigh(t *testing.T) {
	p := town(t, nil)
	got, _, err := runCommandSaying(t, "--json", "bootstrap", "hall", "--project", "town", "--level", "3")
	var tk ticket.Ticket
	if err != nil || json.Unmarshal([]byte(got), &tk) != nil {
		t.Fatalf("bootstrap: %v\n%s", err, got)
	}
	stored := readFiled(t, p, tk.ID)
	for _, filed := range []*ticket.Ticket{&tk, stored} {
		if filed.Title != "Bootstrap: survey town-hall and draft its blueprints" || filed.Priority != ticket.PriorityHigh || ticket.PriorityHigh != 1 {
			t.Errorf("the bootstrap is titled %q at priority %d", filed.Title, filed.Priority)
		}
	}
}

// Under a charter whose ticket template would refuse the bootstrap's body at
// every run's preflight, by a section it adds, or by one of Goal, Inputs,
// Acceptance, and Notes it drops, the bootstrap is refused before anything is
// written, naming each section the template asks for that the body lacks and
// each heading of the body the template has no section for, and saying whose
// each text is. A template of the bootstrap's sections, Spec change among
// them, in another order, takes it, as the built-in does.
func TestABootstrapTheTicketTemplateWouldRefuseIsNotFiled(t *testing.T) {
	const (
		said  = "project town's ticket template, the charter's templates/ticket.md.tmpl, would refuse the bootstrap ticket at every run's preflight: "
		whose = "The bootstrap's text is saasy's own, which no charter overrides, and the template the charter's, so nothing was filed: a template whose sections are the bootstrap's, Goal, Inputs, Acceptance, and Notes, with Spec change or without, takes it"
	)
	for _, c := range []struct {
		name, template string
		want           []string
	}{
		{"a section added", "## Goal\n\n## Context\n\n## Inputs\n\n## Acceptance\n\n## Notes\n",
			[]string{"the template asks for Context, which the bootstrap's body has no level-two heading of. "}},
		{"Notes dropped", "## Goal\n\n## Inputs\n\n## Acceptance\n",
			[]string{`the template has no section for the body's heading "## Notes" (line 24). `}},
		{"Goal dropped", "## Inputs\n\n## Acceptance\n\n## Notes\n",
			[]string{`the template has no section for the body's heading "## Goal" (line 1). `}},
		{"two added and two dropped", "## Context\n\n## Inputs\n\n## Risks\n\n## Acceptance\n",
			[]string{`the template asks for Context and Risks, which the bootstrap's body has no level-two heading of, and has no section for the body's headings "## Goal" (line 1) and "## Notes" (line 24). `}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := town(t, map[string]string{"templates/ticket.md.tmpl": c.template})
			_, _, err := runCommandSaying(t, "bootstrap", "hall", "--project", "town", "--level", "3")
			if err == nil {
				t.Fatalf("a bootstrap the template refuses was filed: %v", filed(t, p))
			}
			for _, want := range append([]string{said, whose}, c.want...) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal: %v\nwant it to hold %q", err, want)
				}
			}
			if got := filed(t, p); len(got) != 0 {
				t.Errorf("a refused bootstrap filed %v", got)
			}
			if _, err := os.Stat(p.Records("town")); !os.IsNotExist(err) {
				t.Errorf("a refused bootstrap wrote the records: %v", err)
			}
		})
	}
	// A template without Inputs or Acceptance, which preflight reads, is the
	// charter's to refuse, naming the section, before the bootstrap is read.
	for name, template := range map[string]string{
		"Inputs":     "## Goal\n\n## Acceptance\n\n## Notes\n",
		"Acceptance": "## Goal\n\n## Inputs\n\n## Notes\n",
	} {
		p := town(t, map[string]string{"templates/ticket.md.tmpl": template})
		if _, _, err := runCommandSaying(t, "bootstrap", "hall", "--project", "town", "--level", "3"); err == nil || !strings.Contains(err.Error(), "the ticket template has no level-two heading named "+name) {
			t.Errorf("a bootstrap under a template with no %s: %v", name, err)
		}
		if _, err := os.Stat(p.Records("town")); !os.IsNotExist(err) {
			t.Errorf("a bootstrap under a template with no %s wrote the records: %v", name, err)
		}
	}
	for name, files := range map[string]map[string]string{
		"the built-in template":              nil,
		"the bootstrap's sections reordered": {"templates/ticket.md.tmpl": "## Notes\n\n## Acceptance\n\n## Spec change\n\n## Inputs\n\n## Goal\n"},
	} {
		p := town(t, files)
		if got, _, err := runCommandSaying(t, "bootstrap", "hall", "--project", "town", "--level", "3"); err != nil || !strings.Contains(got, "filed for builder hall") || len(filed(t, p)) != 1 {
			t.Errorf("a bootstrap under %s: %v\n%s", name, err, got)
		}
	}
}

// What bootstrap prints once it has filed names the level, and says the
// ticket runs when the daemon or `saasy run <id>` picks it up where nothing
// will refuse it: the filed ticket then passes preflight. Filed with no track
// where the studio's last synced commit, here its own, holds tracks, which
// the claim refuses, it says that instead, as warned; with a track it runs.
func TestABootstrapSaysItsLevelAndRunsOnlyWhereThePreflightPasses(t *testing.T) {
	p := town(t, nil)
	studio := p.Studio("town")
	if err := os.MkdirAll(filepath.Join(studio, "blueprints"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(studio, "blueprints", "index.md"), []byte("# Studio\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, studio, "init", "-q", "-b", "main")
	testutil.Git(t, studio, "add", "-A")
	testutil.Git(t, studio, "commit", "-q", "-m", "first")
	ch, err := charter.At(p, "town", config.Project{}).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	preflight := func(id string) []run.Problem {
		t.Helper()
		s, err := run.ClaimStudio(t.Context(), p, "", ch)
		if err != nil {
			t.Fatal(err)
		}
		_, problems := s.CheckTicket(readFiled(t, p, id))
		return problems
	}
	bootstrap := func(more ...string) (id, last, warned string) {
		t.Helper()
		got, warned, err := runCommandSaying(t, append([]string{"bootstrap", "hall", "--project", "town", "--level", "3"}, more...)...)
		lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
		if err != nil || len(lines) != 2 {
			t.Fatalf("bootstrap %v: %v\n%s", more, err, got)
		}
		return strings.Fields(lines[0])[0], lines[1], warned
	}

	id, last, _ := bootstrap()
	if want := "filed for builder hall at level 3; it runs when the daemon or `saasy run " + id + "` picks it up"; last != want {
		t.Errorf("the closing line = %q\nwant %q", last, want)
	}
	if problems := preflight(id); len(problems) != 0 {
		t.Errorf("a filed bootstrap does not pass preflight: %v", problems)
	}

	if err := os.MkdirAll(filepath.Join(studio, "tracks", "daily"), 0o755); err != nil {
		t.Fatal(err)
	}
	track := "---\ntitle: Daily\nstatus: opened\nowner: chief\ncreated: 2026-11-01\nopened: 2026-11-02\nstanding: yes\n---\n# Daily\n"
	if err := os.WriteFile(filepath.Join(studio, "tracks", "daily", "track.md"), []byte(track), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, studio, "add", "-A")
	testutil.Git(t, studio, "commit", "-q", "-m", "tracks")
	id, last, warned := bootstrap()
	if strings.Contains(last, "it runs when") || !strings.Contains(last, "filed for builder hall at level 3; as warned, the claim refuses it until `saasy ticket update "+id+" --track <id>` gives it a track") ||
		!strings.Contains(warned, "ticket "+id+" has no track") {
		t.Errorf("a bootstrap with no track once the studio holds tracks: %q, warned %q", last, warned)
	}
	if problems := preflight(id); len(problems) != 1 || !strings.Contains(problems[0].What, "it has no track") {
		t.Errorf("the trackless bootstrap's preflight: %v", problems)
	}
	id, last, _ = bootstrap("--track", "daily")
	if want := "filed for builder hall at level 3; it runs when the daemon or `saasy run " + id + "` picks it up"; last != want {
		t.Errorf("the closing line with a track = %q\nwant %q", last, want)
	}
	if problems := preflight(id); len(problems) != 0 {
		t.Errorf("a bootstrap with its track does not pass preflight: %v", problems)
	}
}

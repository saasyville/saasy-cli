//go:build integration

package templatescmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// scaffold and bootstrap take a builder name, read from the charter of its
// project at the commit the clone is on, and the name alone is enough only
// while one project's charter registers it.
func TestBuilderDataResolvesTheProject(t *testing.T) {
	root := testutil.TempHome(t)
	p := config.Paths{Root: root}
	cfg := config.Default()
	cfg.Projects["town"], cfg.Projects["shop"] = config.Project{}, config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("town"), testutil.CharterHead("tw")+
		testutil.CharterBuilder("api", "git@github.com:town/api.git", "go")+
		testutil.CharterBuilder("hall", "git@github.com:town/town-hall.git", "go"))
	testutil.Charter(t, p.Charter("shop"), testutil.CharterHead("sh")+
		"\n[builders.api]\nremote = \"git@github.com:shop/storefront.git\"\nharness = \"codex\"\naccount = \"plan\"\nkind = \"contracts\"\nmodel = \"gpt-6-astra\"\neffort = \"high\"\npolicy = \"go\"\n")
	var warned bytes.Buffer
	out := &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &warned}

	data, err := builderData(t.Context(), out, "", "hall")
	if err != nil {
		t.Fatalf("a name one project registers needs no --project: %v", err)
	}
	if data.Project != "town" || data.TicketPrefix != "tw" || data.Repo != "town-hall" || data.Builder.Name != "hall" {
		t.Errorf("data = %+v", data)
	}
	if data.Studio != p.Studio("town") || data.Workspace != p.Workspace("town") {
		t.Errorf("paths should be the town project's: %+v", data)
	}

	data, err = builderData(t.Context(), out, "shop", "api")
	if err != nil {
		t.Fatalf("--project picks between same-named builders: %v", err)
	}
	if data.Project != "shop" || data.TicketPrefix != "sh" || data.Repo != "storefront" || data.Builder.Kind != config.KindContracts || data.Builder.Harness != config.VendorCodex {
		t.Errorf("data = %+v", data)
	}

	if _, err := builderData(t.Context(), out, "", "api"); err == nil || !strings.Contains(err.Error(), "pass --project") {
		t.Errorf("an ambiguous name must ask for --project, got %v", err)
	}
	if _, err := builderData(t.Context(), out, "", "web"); err == nil || !strings.Contains(err.Error(), "charter.toml") {
		t.Errorf("an unknown builder should point at the charter, got %v", err)
	}
	if warned.Len() != 0 {
		t.Errorf("a clean charter was warned about: %s", warned.String())
	}

	// A Builder that is only in the folder, and in no commit, is not one.
	file := filepath.Join(p.Charter("town"), "charter.toml")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(raw, testutil.CharterBuilder("web", "git@github.com:town/web.git", "go")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := builderData(t.Context(), out, "town", "web"); err == nil || !strings.Contains(err.Error(), "registered there: api, hall") {
		t.Errorf("a builder that nobody committed was taken as registered: %v", err)
	}
	if _, err := builderData(t.Context(), out, "town", "hall"); err != nil || !strings.Contains(warned.String(), "uncommitted changes (charter.toml)") {
		t.Errorf("a command that reads an edited charter says so once: %v, %q", err, warned.String())
	}

	// bootstrap opens the charter once: the Builder it files for and the
	// ticket service it files with are one commit's, and the warning is said
	// once.
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(cmd, &cli.Output{Stdout: &stdout, Stderr: &stderr})
	cmd.SetArgs([]string{"bootstrap", "hall", "--project", "town", "--level", "3"})
	cmd.SetContext(t.Context())
	if err := cmd.Execute(); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if !strings.Contains(stdout.String(), "tw-") || !strings.Contains(stdout.String(), "filed for builder hall") {
		t.Errorf("bootstrap printed %q", stdout.String())
	}
	if n := strings.Count(stderr.String(), "uncommitted changes (charter.toml)"); n != 1 {
		t.Errorf("bootstrap warned of the edited charter %d times, want once:\n%s", n, stderr.String())
	}
}

// A command run in a test root is a terminal's, whatever shell the tests were
// started from. bootstrap files its ticket in the records, which from the
// Architect's session are the session's own clone.
func TestACommandInATestRootIsATerminals(t *testing.T) {
	// As the tests inherit it when started from the Architect's session.
	t.Setenv(config.EnvSession, config.SessionArchitect)
	p := config.Paths{Root: testutil.TempHome(t)}
	if v, ok := os.LookupEnv(config.EnvSession); ok {
		t.Errorf("%s=%q in a test root", config.EnvSession, v)
	}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("town"), testutil.CharterHead("tw")+testutil.CharterBuilder("hall", "git@github.com:town/town-hall.git", "go"))
	if got, err := runCommand(t, "bootstrap", "hall", "--project", "town", "--level", "3"); err != nil || !strings.Contains(got, "filed for builder hall") {
		t.Errorf("bootstrap in a test root, with the tests started from the session: %q, %v", got, err)
	}
}

// The bootstrap ticket's acceptance asks for the risk areas drafted for the
// Chief's approval, the file itself under boundary, and their judgement in
// the architecture, beside the gate's commands and the section on testing:
// each a list item under its body's Acceptance heading, the ticket filed with
// no acceptance field.
func TestTheBootstrapTicketsAcceptanceAsksForTheRiskAreas(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("town"), testutil.CharterHead("tw")+testutil.CharterBuilder("hall", "git@github.com:town/town-hall.git", "go"))
	got, err := runCommand(t, "--json", "bootstrap", "hall", "--project", "town", "--level", "3")
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	var filed struct {
		Acceptance json.RawMessage `json:"acceptance"`
		Body       string          `json:"body"`
	}
	if err := json.Unmarshal([]byte(got), &filed); err != nil {
		t.Fatalf("bootstrap --json is not one ticket: %v\n%s", err, got)
	}
	if filed.Acceptance != nil {
		t.Errorf("the bootstrap ticket is filed with an acceptance field: %s", filed.Acceptance)
	}
	var criteria []string
	for _, s := range markdown.Parse([]byte(filed.Body)).Sections() {
		if s.Level == 2 && s.Text == "Acceptance" {
			for _, item := range s.Items() {
				criteria = append(criteria, item.Text)
			}
		}
	}
	for _, want := range []string{
		".saasy/gate.toml names the commands that test, lint, and type-check this repo, and which files are its tests; each command runs.",
		".saasy/risk-areas.toml lists under boundary the paths of the code that contains an agent's run or keeps a secret, and the file itself, and under core the paths of the code whose mistakes corrupt state or a judgement, and of every file whose area the change decides; each pattern names a file the repository holds.",
		".saasy/blueprints/architecture.md describes what exists, in under 400 lines, with nothing a reader could infer from the code in ten minutes, and says under its risk areas when a change to a file under core rises to boundary.",
	} {
		if !slices.Contains(criteria, want) {
			t.Errorf("the bootstrap ticket's Acceptance list should hold %q: %q", want, criteria)
		}
	}
	if !strings.Contains(filed.Body, "for the Chief's approval") {
		t.Errorf("the bootstrap ticket does not ask for the risk areas for the Chief's approval:\n%s", filed.Body)
	}
}

// templates bootstrap files its ticket as ticket create files a task, through
// the one filing check: where the charter's [mirror] publishes the Builder's
// repository it is refused without its public line, the refusal giving the
// two flags, and taken with one; and --track is refused while the studio's
// last synced commit, here its own, holds no tracks' folder. create's own
// rows are ticket's TestTheLineIsRequiredWhereTheMirrorPublishes and
// TestATrackGivenAtFilingIsHeldToAnOpenedTrackOfTheSyncedStudio.
func TestTheBootstrapIsFiledUnderCreatesRules(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("town"), testutil.CharterHead("tw")+testutil.CharterBuilder("hall", "git@github.com:town/town-hall.git", "go")+
		"\n[mirror]\nremote = \"git@github.com:town/public.git\"\nbuilder = \"hall\"\n")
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

	if _, err := runCommand(t, "bootstrap", "hall", "--project", "town"); err == nil || !strings.Contains(err.Error(), "the task is for hall, whose repository the charter's [mirror] publishes") ||
		!strings.Contains(err.Error(), `give --public-line "<sentence>" and --public-kind <kind>`) {
		t.Errorf("a bootstrap with no line: %v", err)
	}
	line := []string{"--public-line", "Drafted the town hall's blueprints.", "--public-kind", "internal"}
	if _, err := runCommand(t, append([]string{"bootstrap", "hall", "--project", "town", "--track", "daily"}, line...)...); err == nil ||
		!strings.Contains(err.Error(), "--track daily: the studio has no tracks yet, the studio's last commit (") {
		t.Errorf("a bootstrap's track before the studio has tracks: %v", err)
	}
	got, err := runCommand(t, append([]string{"--json", "bootstrap", "hall", "--project", "town", "--level", "3"}, line...)...)
	var filed struct {
		PublicLine map[string]string `json:"public_line"`
		Body       string            `json:"body"`
	}
	if err != nil || json.Unmarshal([]byte(got), &filed) != nil || filed.PublicLine["text"] != "Drafted the town hall's blueprints." || filed.PublicLine["kind"] != "internal" {
		t.Errorf("a bootstrap with its line: %v\n%s", err, got)
	}
	if strings.Contains(filed.Body, "## Spec change") {
		t.Errorf("the bootstrap ticket holds a spec change:\n%s", filed.Body)
	}
}

// `templates show --project` prints what the project uses, the charter's
// override at its commit where there is one, the built-in where there is
// none; `list --project` says which is which. An override in the folder and
// in no commit is not used.
func TestShowPrintsWhatTheProjectUses(t *testing.T) {
	root := testutil.TempHome(t)
	p := config.Paths{Root: root}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	dir := p.Charter("town")
	testutil.Charter(t, dir, testutil.CharterHead("tw")+testutil.CharterBuilder("hall", "git@github.com:town/town-hall.git", "go"))
	if err := os.MkdirAll(filepath.Join(dir, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	const own = "# The town's levels\n\nEvery file is level 3.\n"
	if err := os.WriteFile(filepath.Join(dir, "templates", "risk-levels.md"), []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "add", "templates")
	testutil.Git(t, dir, "commit", "-q", "-m", "levels")

	got, err := runCommand(t, "templates", "show", "risk-levels.md", "--project", "town")
	if err != nil || got != own {
		t.Errorf("show --project should print the charter's override: %q, %v", got, err)
	}
	got, err = runCommand(t, "templates", "show", "risk-levels.md")
	if err != nil || got == own {
		t.Errorf("show without --project prints what saasy carries: %q, %v", got, err)
	}
	got, err = runCommand(t, "templates", "show", "instructions/builder.md.tmpl", "--project", "town")
	if err != nil || got != string(carried(t, "instructions/builder.md.tmpl")) {
		t.Errorf("show --project of a template the charter does not override prints the built-in: %v", err)
	}
	got, err = runCommand(t, "templates", "list", "--project", "town")
	if err != nil || !strings.Contains(got, "charter   risk-levels.md") || !strings.Contains(got, "embedded  instructions/builder.md.tmpl") {
		t.Errorf("list --project = %q, %v", got, err)
	}

	// Edited on disk and not committed: the commit's text is still what is
	// shown, and the command says the folder differs.
	if err := os.WriteFile(filepath.Join(dir, "templates", "risk-levels.md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(cmd, &cli.Output{Stdout: &stdout, Stderr: &stderr})
	cmd.SetArgs([]string{"templates", "show", "risk-levels.md", "--project", "town"})
	cmd.SetContext(t.Context())
	if err := cmd.Execute(); err != nil || stdout.String() != own || !strings.Contains(stderr.String(), "uncommitted changes (templates/risk-levels.md)") {
		t.Errorf("an uncommitted edit must not be shown: %q, %q, %v", stdout.String(), stderr.String(), err)
	}
}

// `templates show --project` writes out every character of a committed
// template that draws nothing or moves what is drawn, a control character,
// C1's among them, a zero-width and a direction character, and keeps its line
// feeds and tabs. It also writes out what prints by Go's word and shows as
// nothing, the combining grapheme joiner, the variation selectors, and a
// Hangul filler; and --json holds none of them raw, each escaped, its decoded
// text the template's bytes.
func TestShowWritesOutWhatACharterCommitted(t *testing.T) {
	root := testutil.TempHome(t)
	p := config.Paths{Root: root}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	dir := p.Charter("town")
	testutil.Charter(t, dir, testutil.CharterHead("tw"))
	if err := os.MkdirAll(filepath.Join(dir, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	const text = "# Levels\n\tx\x1b[2J\xe2\x80\xae\xe2\x80\x8b\xc2\x85\xcd\x8f\xef\xb8\x8f\xe3\x85\xa4\xf3\xa0\x84\x80y\x7f\r\n"
	if err := os.WriteFile(filepath.Join(dir, "templates", "risk-levels.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "add", "templates")
	testutil.Git(t, dir, "commit", "-q", "-m", "levels")
	got, err := runCommand(t, "templates", "show", "risk-levels.md", "--project", "town")
	if want := "# Levels\n\tx" + `\u{001b}[2J\u{202e}\u{200b}\u{0085}\u{034f}\u{fe0f}\u{3164}\u{e0100}y\u{007f}\u{000d}` + "\n"; err != nil || got != want {
		t.Errorf("show --project = %q, %v; want %q", got, err, want)
	}
	// --json: escaped, and decoded, the template's bytes.
	got, err = runCommand(t, "--json", "templates", "show", "risk-levels.md", "--project", "town")
	if err != nil || strings.IndexFunc(got, func(r rune) bool { return r != '\n' && cli.Unseen(r) }) >= 0 {
		t.Errorf("show --project --json prints a character raw: %q, %v", got, err)
	}
	var shown struct{ Text string }
	if err := json.Unmarshal([]byte(got), &shown); err != nil || shown.Text != text {
		t.Errorf("show --project --json decodes to %q, %v; want %q", shown.Text, err, text)
	}
}

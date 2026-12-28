//go:build integration

package run

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The commands here read the project's Builders from its charter, at the
// commit its clone is on, so every test needs git.

// home makes a config root with one project, its charter registering one
// builder, and the project's studio holding the good spec; and a home
// folder the start can list for its OneDrive folders (gotchas).
func home(t *testing.T) config.Paths {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects = map[string]config.Project{"proj": {}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	builders(t, p, "proj", "api")
	writeStudio(t, p.Studio("proj"), "blueprints/knowledge/architecture.md", "# Architecture\n\n## 8. Safeguards\n")
	writeStudio(t, p.Studio("proj"), "blueprints/"+decisionFile, "# "+aDecision+"\n")
	writeStudio(t, p.Studio("proj"), "blueprints/"+specFile, goodSpec)
	return p
}

// saasy runs one command line against a root that holds this package's
// commands, and returns what it printed. In a root home made, the command is
// a terminal's: testutil.TempHome unsets SAASY_SESSION, and a test that wants
// the Architect's session's form sets it after.
func saasy(t *testing.T, args ...string) (string, error) {
	t.Helper()
	stdout, _, err := saasyBoth(t, args...)
	return stdout, err
}

// saasyBoth is saasy that also returns what was said on standard error.
func saasyBoth(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	out := &cli.Output{Stdout: &stdout, Stderr: &stderr}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	RegisterCommands(root, out, "test")
	root.SetArgs(args)
	root.SetContext(t.Context())
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

// A command run in a test root is a terminal's, whatever shell the
// tests were started from; a test that wants the session's form sets the
// variable after making its root, as
// TestTheProjectsPauseIsRefusedFromTheArchitectsSession does.
func TestACommandInATestRootIsATerminals(t *testing.T) {
	// As the tests inherit it when started from the Architect's session.
	t.Setenv(config.EnvSession, config.SessionArchitect)
	p := home(t)
	if v, ok := os.LookupEnv(config.EnvSession); ok {
		t.Errorf("%s=%q in a test root", config.EnvSession, v)
	}
	withRecords(t, p)
	recordWakes(t)
	if _, err := saasy(t, "pause", "--reason", "from a terminal"); err != nil {
		t.Errorf("the project's pause in a test root, with the tests started from the session: %v", err)
	}
}

func TestSpecCheckCommand(t *testing.T) {
	p := home(t)
	got, err := saasy(t, "spec", "check", aSpec)
	if err != nil || !strings.Contains(got, "spec "+specFile+" passes preflight") {
		t.Fatalf("a clean spec: %q, %v", got, err)
	}

	writeStudio(t, p.Studio("proj"), "blueprints/"+specFile, strings.ReplaceAll(goodSpec, "## Steps", "## Stages"))
	got, err = saasy(t, "spec", "check", specFile, "--json")
	if err == nil || !strings.Contains(err.Error(), "does not pass preflight: 1 problem(s)") {
		t.Fatalf("a spec with a section missing: err = %v", err)
	}
	var report checkReport
	if jerr := json.Unmarshal([]byte(got), &report); jerr != nil {
		t.Fatalf("not JSON: %v\n%s", jerr, got)
	}
	if len(report.Problems) != 1 || !strings.Contains(report.Problems[0].What, `the required section "Steps" is missing`) {
		t.Errorf("report = %+v", report)
	}

	if _, err := saasy(t, "spec", "check"); err == nil {
		t.Error("spec check with neither a spec nor a ticket ran")
	}
	if _, err := saasy(t, "spec", "check", "S-"+"777"); err == nil || !strings.Contains(err.Error(), "no spec in blueprints/specs starts with") {
		t.Errorf("an unknown spec: %v", err)
	}
}

// `spec check --json` of a living spec gives each statement it read, its ID,
// its line, and its fingerprint, the one studioindex.Fingerprint makes of
// the same statement; its text output is the pass alone, and an old spec's
// report names no statement.
func TestSpecChecksReportGivesEachStatementsFingerprint(t *testing.T) {
	p := home(t)
	spec := strings.Replace(livingSpec, "Test: none, ex-0a1b2c3", "Test: `internal/run` `TestNoSessionOutlivesItsRun`", 1)
	writeStudio(t, p.Studio("proj"), "blueprints/"+livingFile, spec)
	got, err := saasy(t, "spec", "check", "runner", "--json")
	var report struct {
		Statements []map[string]any `json:"statements"`
		Problems   []Problem        `json:"problems"`
	}
	if err != nil || json.Unmarshal([]byte(got), &report) != nil {
		t.Fatalf("the living spec's report: %v\n%s", err, got)
	}
	want := []map[string]any{
		{"id": "EXA-1", "line": 24.0, "fingerprint": studioindex.Fingerprint("EXA-1", "EXA-1 A run starts one session.", []string{"Given a ready ticket, one session starts."})},
		{"id": "EXA-2", "line": 30.0, "fingerprint": studioindex.Fingerprint("EXA-2", "EXA-2 No session outlives its run.", nil)},
	}
	if !slices.EqualFunc(report.Statements, want, maps.Equal) || len(report.Problems) != 0 {
		t.Errorf("statements %+v, problems %v; want %+v\n%s", report.Statements, report.Problems, want, got)
	}
	if text, err := saasy(t, "spec", "check", "runner"); err != nil || text != "ok spec "+livingFile+" passes preflight\n" {
		t.Errorf("the text report: %q, %v", text, err)
	}
	got, err = saasy(t, "spec", "check", aSpec, "--json")
	if err != nil || strings.Contains(got, "statements") {
		t.Errorf("an old spec's report: %v\n%s", err, got)
	}
}

func TestPauseAndUnpauseCommands(t *testing.T) {
	p := home(t)
	if _, err := saasy(t, "pause", "nobody"); err == nil || !strings.Contains(err.Error(), "not a registered builder of project proj (api)") {
		t.Errorf("pausing an unregistered builder: %v", err)
	}
	got, err := saasy(t, "pause", "api", "--reason", "working in the repo by hand")
	if err != nil || !strings.Contains(got, "paused builder api") {
		t.Fatalf("pause: %q, %v", got, err)
	}
	pause, err := ReadPause(p, "proj", "api")
	if err != nil || pause == nil || pause.Reason != "working in the repo by hand" || pause.By == "" {
		t.Errorf("after the command: %+v, %v", pause, err)
	}
	if _, err := saasy(t, "pause", "api"); err == nil || !strings.HasPrefix(err.Error(), "builder api is already paused") {
		t.Errorf("a second pause: %v", err)
	}
	if got, err := saasy(t, "unpause", "api"); err != nil || !strings.Contains(got, "unpaused builder api") {
		t.Errorf("unpause: %q, %v", got, err)
	}
	if got, err := saasy(t, "unpause", "api"); err != nil || !strings.Contains(got, "was not paused") {
		t.Errorf("a second unpause: %q, %v", got, err)
	}
}

// builders registers the named Builders in the project's charter and
// commits it, in place of what the charter held; a project with no charter
// yet gets one.
func builders(t *testing.T, p config.Paths, project string, names ...string) {
	t.Helper()
	text := testutil.CharterHead("sv")
	for _, name := range names {
		text += testutil.CharterBuilder(name, "git@github.com:org/"+name+".git", "go")
	}
	dir := p.Charter(project)
	if _, err := os.Stat(filepath.Join(dir, ".git")); errors.Is(err, os.ErrNotExist) {
		testutil.Charter(t, dir, text)
		return
	}
	// Completed with its roster as the first commit's is (testutil.Completed).
	testutil.CharterCommit(t, dir, map[string]string{"charter.toml": text}, "builders")
}

func TestPausedListsThePausedBuildersByName(t *testing.T) {
	p := home(t)
	builders(t, p, "proj", "web", "api", "ops")
	at := time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC)
	if err := SetPause(p, "proj", Pause{Builder: "web", By: "mayor", At: at, Reason: "working in the repo by hand"}); err != nil {
		t.Fatal(err)
	}
	if err := SetPause(p, "proj", Pause{Builder: "ops", By: "architect", At: at}); err != nil {
		t.Fatal(err)
	}
	// A flag for a builder the project does not register is not a pause of
	// the project.
	if err := SetPause(p, "proj", Pause{Builder: "ghost", By: "nobody", At: at}); err != nil {
		t.Fatal(err)
	}

	got, err := saasy(t, "paused")
	if err != nil {
		t.Fatalf("paused: %q, %v", got, err)
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 2 {
		t.Fatalf("one line per paused builder, sorted:\n%s", got)
	}
	if !strings.HasPrefix(lines[0], "ops") || !strings.Contains(lines[0], "paused by architect on ") || strings.Contains(lines[0], ": ") {
		t.Errorf("ops, with no reason given: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "web") || !strings.Contains(lines[1], "paused by mayor on ") || !strings.HasSuffix(lines[1], ": working in the repo by hand") {
		t.Errorf("web, with its reason: %q", lines[1])
	}
	if strings.Contains(got, "ghost") || strings.Contains(got, "api") {
		t.Errorf("a builder that is not paused, or not registered, is listed:\n%s", got)
	}

	got, err = saasy(t, "paused", "--json")
	if err != nil {
		t.Fatalf("paused --json: %q, %v", got, err)
	}
	var report pausedReport
	if jerr := json.Unmarshal([]byte(got), &report); jerr != nil {
		t.Fatalf("not JSON: %v\n%s", jerr, got)
	}
	pauses := report.Builders
	if report.Project != nil || len(pauses) != 2 || pauses[0].Builder != "ops" || pauses[0].By != "architect" || pauses[1].Builder != "web" || pauses[1].Reason != "working in the repo by hand" || !pauses[1].At.Equal(at) {
		t.Errorf("report = %+v", report)
	}

	// The listing changed nothing: each flag reads back as it was.
	for _, name := range []string{"web", "ops", "ghost"} {
		if pause, err := ReadPause(p, "proj", name); err != nil || pause == nil || !pause.At.Equal(at) {
			t.Errorf("%s after the listing: %+v, %v", name, pause, err)
		}
	}
	if pause, _ := ReadPause(p, "proj", "api"); pause != nil {
		t.Errorf("api was paused by the listing: %+v", pause)
	}
}

func TestPausedWithNoBuilderPausedSaysSo(t *testing.T) {
	home(t)
	got, err := saasy(t, "paused")
	if err != nil || strings.TrimSpace(got) != "no builder is paused" {
		t.Errorf("no pause: %q, %v", got, err)
	}
	got, err = saasy(t, "paused", "--json")
	if err != nil || strings.Join(strings.Fields(got), " ") != `{ "project": null, "builders": [] }` {
		t.Errorf("no pause as JSON: %q, %v", got, err)
	}
}

func TestPausedListsAnUnreadableFlagAsAPause(t *testing.T) {
	p := home(t)
	if err := os.MkdirAll(p.Paused("proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Pause("proj", "api"), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := saasy(t, "paused")
	if err != nil || !strings.HasPrefix(got, "api") || !strings.Contains(got, "could not be read") {
		t.Errorf("an unreadable flag: %q, %v", got, err)
	}
	got, err = saasy(t, "paused", "--json")
	if err != nil {
		t.Fatalf("paused --json: %q, %v", got, err)
	}
	var report pausedReport
	if jerr := json.Unmarshal([]byte(got), &report); jerr != nil {
		t.Fatalf("not JSON: %v\n%s", jerr, got)
	}
	if pauses := report.Builders; len(pauses) != 1 || pauses[0].Builder != "api" || !strings.Contains(pauses[0].Reason, "could not be read") {
		t.Errorf("report = %+v", report)
	}
}

// A machine with no pin runs no Builder, with a session or without. The
// daemon's gate-again gets as far as the pin: the two flags go together.
func TestRunIsRefusedOnAMachineWithNoPin(t *testing.T) {
	home(t)
	for _, args := range [][]string{{"run", "ex-0000000"}, {"run", "ex-0000000", "--gate-again"}, {"run", "ex-0000000", "--gate-again", "--unattended"}} {
		if _, err := saasy(t, args...); err == nil || !strings.Contains(err.Error(), "this machine has no pin") || !strings.Contains(err.Error(), "saasy pin set") {
			t.Errorf("%v on a machine with no pin: %v", args, err)
		}
	}
}

func TestARefusedRunsJSONErrorHoldsNoSecretTheRunHolds(t *testing.T) {
	pinned(t, home(t))
	t.Setenv(EnvGitHubToken, testGitHub)
	var stderr bytes.Buffer
	out := &cli.Output{JSON: true, Stdout: io.Discard, Stderr: &stderr}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, out, "test")
	root.SetArgs([]string{"run", "ex-0000000", "--project", testGitHub})
	root.SetContext(t.Context())
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), testGitHub) {
		t.Fatalf("the run's error holds no secret to take out: %v", err)
	}
	cli.Fail(out, err)
	if said := stderr.String(); strings.Contains(said, testGitHub) || !strings.Contains(said, "removed") || !strings.Contains(said, "is not registered") {
		t.Errorf("the error said: %s", said)
	}
}

func TestPausedPicksTheProjectAsPauseDoes(t *testing.T) {
	p := home(t)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects["other"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	builders(t, p, "other", "web")
	at := time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC)
	if err := SetPause(p, "proj", Pause{Builder: "api", By: "mayor", At: at}); err != nil {
		t.Fatal(err)
	}
	if err := SetPause(p, "other", Pause{Builder: "web", By: "mayor", At: at}); err != nil {
		t.Fatal(err)
	}

	if _, err := saasy(t, "paused"); err == nil || !strings.Contains(err.Error(), "pass --project") {
		t.Errorf("two projects and no --project: %v", err)
	}
	if _, err := saasy(t, "paused", "--project", "nowhere"); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Errorf("an unregistered project: %v", err)
	}
	got, err := saasy(t, "paused", "--project", "other")
	if err != nil || !strings.HasPrefix(got, "web") || strings.Contains(got, "api") {
		t.Errorf("the other project's pauses: %q, %v", got, err)
	}
	got, err = saasy(t, "paused", "--project", "proj")
	if err != nil || !strings.HasPrefix(got, "api") || strings.Contains(got, "web") {
		t.Errorf("the first project's pauses: %q, %v", got, err)
	}
}

// pinned gives the machine a pin of the right shape, so that a run gets as
// far as the project's charter. Nothing here starts a pinned tool.
func pinned(t *testing.T, p config.Paths) {
	t.Helper()
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	tool := config.PinnedTool{Version: "1.0.0", Path: "/nowhere/tool", SHA256: strings.Repeat("0", 64)}
	cfg.Pin = &config.Pin{Claude: tool, Runtime: tool, Node: tool}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
}

// What a charter with changes nobody committed does: a run refuses it,
// naming the paths; every other command reads the commit, says so in one
// warning, and goes on.
func TestUncommittedChangesRefuseARunAndWarnElsewhere(t *testing.T) {
	p := home(t)
	pinned(t, p)
	file := filepath.Join(p.Charter("proj"), "charter.toml")
	committed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	edited := string(committed) + testutil.CharterBuilder("web", "git@github.com:org/web.git", "go")
	if err := os.WriteFile(file, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"run", "ex-0000000"}, {"run", "ex-0000000", "--gate-again"}} {
		_, err := saasy(t, args...)
		if err == nil || !strings.Contains(err.Error(), "uncommitted changes (charter.toml)") || !strings.Contains(err.Error(), "no run is started") {
			t.Errorf("%v with an uncommitted charter: %v", args, err)
		}
	}

	// A reader: the Builder that is only on disk is not registered, and the
	// one warning says why.
	got, warned, err := saasyBoth(t, "paused")
	if err != nil || strings.TrimSpace(got) != "no builder is paused" {
		t.Errorf("paused with an uncommitted charter: %q, %v", got, err)
	}
	if strings.Count(warned, "uncommitted changes (charter.toml)") != 1 || !strings.Contains(warned, "saasy charter sync") {
		t.Errorf("want one warning that names the path and what commits it, got:\n%s", warned)
	}
	if _, err := saasy(t, "pause", "web"); err == nil || !strings.Contains(err.Error(), "not a registered builder of project proj (api)") {
		t.Errorf("a builder that is only on disk was taken as registered: %v", err)
	}
	if got, _, err := saasyBoth(t, "spec", "check", aSpec); err != nil || !strings.Contains(got, "passes preflight") {
		t.Errorf("spec check with an uncommitted charter: %q, %v", got, err)
	}

	// Committed, the change counts, and the run gets past the charter: what
	// stops it next is the host's token it was not given (the login, its
	// Builder's account's, is wanted at the claim).
	testutil.Git(t, p.Charter("proj"), "commit", "-q", "-a", "-m", "register web")
	if _, warned, err := saasyBoth(t, "pause", "web"); err != nil || warned != "" {
		t.Errorf("after the commit: %v, warnings %q", err, warned)
	}
	_, err = saasy(t, "run", "ex-0000000")
	if err == nil || strings.Contains(err.Error(), "charter") || !strings.Contains(err.Error(), EnvGitHubToken) {
		t.Errorf("a run with a clean charter and no token: %v", err)
	}
}

// A charter that does not check refuses every command that needs the
// Builders, and one with no clone says what makes it.
func TestACharterThatDoesNotCheckRefusesEveryCommand(t *testing.T) {
	p := home(t)
	pinned(t, p)
	file := filepath.Join(p.Charter("proj"), "charter.toml")
	if err := os.WriteFile(file, []byte(testutil.CharterHead("sv")+"polcy = \"go\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, p.Charter("proj"), "commit", "-q", "-a", "-m", "a typo")
	for _, args := range [][]string{{"run", "ex-0000000"}, {"paused"}, {"pause", "api"}, {"unpause", "api"}, {"spec", "check", aSpec}} {
		if _, err := saasy(t, args...); err == nil || !strings.Contains(err.Error(), "does not check") || !strings.Contains(err.Error(), "polcy") {
			t.Errorf("%v on a charter with an unknown key: %v", args, err)
		}
	}

	if err := os.RemoveAll(p.Charter("proj")); err != nil {
		t.Fatal(err)
	}
	if _, err := saasy(t, "paused"); err == nil || !strings.Contains(err.Error(), "saasy charter init --project proj") {
		t.Errorf("a project with no charter: %v", err)
	}
}

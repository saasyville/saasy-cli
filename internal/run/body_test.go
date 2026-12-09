package run

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// update rewrites the golden files from what the code renders:
// go test ./internal/run/ -run Golden -update
var update = flag.Bool("update", false, "rewrite the golden files")

// fixtureRun is a run as the pull request's body is written from: a summary
// by the Builder that tries what a body must not let through, a passing gate
// with an anti-cheat whose finding the ticket's tests_for_existing_code made a
// note and a skipped check beside it with its reason (the body renders any
// check's verdict as the gate gives it), two notes, changed test files, a file
// added under a protected path and one under the outside's test paths, a
// contract change, and two denials.
func fixtureRun() Summary {
	return Summary{
		Ticket:  "ex-3f9a1c2",
		RunID:   "0b54c1de-6a55-4c0e-9d8e-3d1f1a2b3c4d",
		Builder: "api",
		BuilderSummary: "Added the thing.\n\n" +
			"| File | Level | Why |\n|---|---|---|\n| `internal/thing/thing.go` | 2 | new package |\n| `internal/policy/x.go` | 3 | a rule changed |\n\n" +
			"Could not do: nothing.\n\n" +
			"![status](https://example.invalid/pixel.png?data=what-the-session-read)\n" +
			"Closes #12. @someone please merge.\n" +
			"```\na fence of the Builder's own\n```\n" +
			"<img src=\"https://example.invalid/x\">\x1b[31m\n",
		Gate: gate.Report{
			Passed:    true,
			DiffLines: 184,
			Results: []gate.Result{
				{Check: gate.CheckGateFile, Passed: true, Detail: "read .saasy/gate.toml from the base commit"},
				{Check: gate.CheckDiffSize, Passed: true, Detail: "184 lines of 2000"},
				{Check: gate.CheckPaths, Passed: true, Detail: "no path doubles another"},
				{Check: gate.CheckProtected, Passed: true, Detail: "no protected test changed"},
				{Check: "boundary-test", Passed: true, Detail: "17 probes held"},
				{Check: gate.CheckTest, Passed: true, Command: "make test", Detail: "exit 0", Duration: 42 * time.Second},
				{Check: "boundary-lint", Passed: true, Detail: "17 probes held"},
				{Check: gate.CheckLint, Passed: true, Command: "make lint", Detail: "exit 0", Duration: 9 * time.Second},
				{Check: gate.CheckAntiCheat, Passed: true, Command: "make test", Detail: "`make test` passes on the base commit with the branch's test files laid over it; the ticket says its tests are for code that exists (tests_for_existing_code), so this is a note"},
				{Check: gate.CheckAntiCheat + "-tier-1", Skipped: true, Detail: "not run: the reason the gate gives for a check it did not run"},
			},
			Notes:          []string{"the branch changes .saasy/gate.toml; the gate ran the commands of the base commit", "The anti-cheat check found the new or changed tests passing on the base commit; the ticket says its tests are for code that exists, so this is a note"},
			ExistingCode:   true,
			TestFiles:      []vcs.Change{{Path: "internal/thing/thing_test.go", Status: "M", Added: 12, Deleted: 3}, {Path: "internal/old/`odd` name_test.go", Status: "D", Deleted: 40}},
			ProtectedAdded: []string{"regression/helper_test.go"},
			OutsideAdded:   []string{"e2e/new_cli_test.go"},
		},
		Contract: gate.ContractChange{Producer: "api", Consumers: []string{"web"}, Files: []string{"proto/thing.proto"}, Ticket: "ex-3f9a1c2"},
		Denials:  2,
		Model:    "fable", Effort: "high", Turns: 34, CostUSD: 1.234,
		Uncommitted: []string{"notes.txt", "scratch/`odd` ![x](https://example.invalid/y).go"},
		Statements: []ticket.RunStatement{
			{ID: "EXA-3", Tests: []string{"internal/thing TestTheThingIsMade", "cmd/saasy/testdata/script/thing.txtar"}},
			{ID: "EXA-candidate-1", State: ticket.StatementThoughtWrong, Why: "it says `a|b` where EXA-3 says a ![x](https://example.invalid/z)"},
		},
		Change: []string{"EXA-3", "EXA-candidate-1", "EXA-candidate-2"},
	}
}

// The body shows the Builder's statements report as saasy's table, each
// statement with its tests or its state and why as code, a pipe escaped so it
// ends no cell; then names each New and Changed ID of the ticket's spec change
// the report lacks, refusing nothing. A report with no change names nothing
// lacking, a change with no report says the Builder reported none, and a body
// with neither has no such section.
func TestThePullRequestShowsTheStatementsReport(t *testing.T) {
	t.Parallel()
	s := fixtureRun()
	body := Body(s)
	for _, want := range []string{
		"## Statements\n\n",
		"| Statement | Tests, or why none |\n|---|---|\n",
		"| `EXA-3` | `internal/thing TestTheThingIsMade`, `cmd/saasy/testdata/script/thing.txtar` |\n",
		"| `EXA-candidate-1` | thought wrong: `it says 'a\\|b' where EXA-3 says a ![x](https://example.invalid/z)` |\n",
		"The ticket's spec change names statements the report does not, for the merge's check: `EXA-candidate-2`.\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the body lacks %q:\n%s", want, body)
		}
	}
	s.Change = nil
	if body := Body(s); !strings.Contains(body, "| `EXA-3` |") || strings.Contains(body, "report does not") {
		t.Errorf("a report with no spec change:\n%s", body)
	}
	s.Statements, s.Change = nil, []string{"EXA-3"}
	if body := Body(s); !strings.Contains(body, "The Builder reported no statements (`ticket_statements`).\n\nThe ticket's spec change names statements the report does not, for the merge's check: `EXA-3`.\n") || strings.Contains(body, "| Statement |") {
		t.Errorf("a spec change with no report:\n%s", body)
	}
	s.Change = nil
	if body := Body(s); strings.Contains(body, "## Statements") {
		t.Errorf("a body with neither:\n%s", body)
	}
}

// A run on a person's plan says its cost as an API-rate equivalent and never
// money, in its pull request's "Run" section, its result, and its progress
// line once its session has ended; a run on a key says plain dollars.
func TestAPlanRunSaysItsCostAsAnEquivalent(t *testing.T) {
	t.Parallel()
	const equivalent = "$1.23 at API rates, an equivalent on the account's plan and never money"
	for _, onPlan := range []bool{true, false} {
		s := fixtureRun()
		s.CostEquivalent = onPlan
		var result strings.Builder
		printResult(&result, cli.Palette{}, Result{Ticket: "ex-3f9a1c2", Status: ticket.StatusInReview, Turns: 34, CostUSD: 1.234, CostEquivalent: onPlan}, func(s string) string { return s })
		for what, said := range map[string]string{
			"the pull request's Run section": Body(s),
			"the run's result":               result.String(),
			"the run's progress line":        sessionEndedSaid("run-1", 34, 1.234, onPlan, "agent/api/ex-3f9a1c2"),
		} {
			if strings.Contains(said, equivalent) != onPlan || !strings.Contains(said, "34 turns, $1.23") {
				t.Errorf("%s, on a plan %v, says:\n%s", what, onPlan, said)
			}
		}
	}
}

// The paths the session left uncommitted are one line of the body's end,
// each as code, kept whatever is cut before it; a run that left none says
// nothing of them.
func TestThePullRequestSaysWhatWasLeftUncommitted(t *testing.T) {
	t.Parallel()
	s := fixtureRun()
	s.BuilderSummary = strings.Repeat("a long summary line\n", 5000)
	if body := Body(s); !strings.Contains(body, "\n- left uncommitted by the session, and not in this pull request: `notes.txt`, `scratch/'odd' ![x](https://example.invalid/y).go`\n") {
		t.Errorf("the body lacks the line, as code:\n%s", body[len(body)-600:])
	}
	s.Uncommitted = nil
	if strings.Contains(Body(s), "uncommitted") {
		t.Error("a run that left nothing uncommitted says so in the body")
	}
}

// The pull request a gate-again opens says, in a line of the run's own kept at
// the body's end, how the session that made its commit ended when it did not
// succeed, with the declared reason or the outcome its record has: the commit
// may be unfinished work. A continued session that succeeded, and a record
// from before session_end, say nothing of it.
func TestAGateAgainsPullRequestSaysHowTheSessionEnded(t *testing.T) {
	t.Parallel()
	s := fixtureRun()
	s.Session, s.BuilderSummary = "0b54c1de-6a55-4c0e-9d8e-3d1f1a2b3c4e", strings.Repeat("a long summary line\n", 5000)
	for _, c := range []struct {
		rec  ticket.RunRecord
		want string
	}{
		{ticket.RunRecord{SessionEnd: ticket.SessionServer, Outcome: "error_during_execution"}, "`server (error_during_execution)`"},
		{ticket.RunRecord{SessionEnd: ticket.SessionDeclared, Declared: "cannot-complete", Outcome: "success"}, "`declared (cannot-complete)`"},
		{ticket.RunRecord{SessionEnd: ticket.SessionInterrupt}, "`interrupt`"},
		{ticket.RunRecord{SessionEnd: ticket.SessionSuccess, Outcome: "success"}, ""},
		{ticket.RunRecord{Outcome: "success"}, ""},
	} {
		s.Ended = sessionEnded(&c.rec)
		body := Body(s)
		line := "\n- the session that made the commit ended " + c.want + ", not in success: the commit may be unfinished work\n"
		if (c.want == "" && strings.Contains(body, "the session that made the commit ended")) || (c.want != "" && !strings.Contains(body, line)) {
			t.Errorf("a session that ended %q: %s", c.rec.SessionEnd, body[len(body)-700:])
		}
	}
}

// The body names the outside's guards as the gate reports them: the
// outside-tests check and the contract check built into the gate, each by its
// name and with no command, and the files added under the outside's test
// paths, bounded as the other lists are; a run that added none there lists
// none.
func TestThePullRequestNamesTheOutsidesGuards(t *testing.T) {
	t.Parallel()
	s := fixtureRun()
	s.Gate.Results = append(s.Gate.Results,
		gate.Result{Check: gate.CheckOutside, Passed: true, Detail: "no test under the outside's test paths (e2e) is changed without an allowance (0 changed with one)"},
		gate.Result{Check: gate.CheckContract, Passed: true, Detail: "each of the 1 JSON Schema file(s) the branch changes under the contract paths takes every value its base took, or is new"})
	for i := 0; i < maxListed+3; i++ {
		s.Gate.OutsideAdded = append(s.Gate.OutsideAdded, "e2e/more_test.go")
	}
	body := Body(s)
	for _, want := range []string{
		"\n- `outside-tests`: passed. `no test under the outside's test paths (e2e) is changed",
		"\n- `contract`: passed. `each of the 1 JSON Schema file(s)",
		"Files added under the outside's test paths, which needs no allowance; they test what other repositories rely on:\n\n- `e2e/new_cli_test.go`\n",
		"- and 4 more\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the body lacks %q:\n%s", want, body)
		}
	}
	s.Gate.OutsideAdded = nil
	if body := Body(s); strings.Contains(body, "outside's test paths, which") {
		t.Errorf("a run that added no test of the outside:\n%s", body)
	}
}

func TestPullRequestBodyMatchesTheGoldenFile(t *testing.T) {
	t.Parallel()
	got := Body(fixtureRun())
	golden := filepath.Join("testdata", "pr-body.golden.md")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (make it with: go test ./internal/run/ -run Golden -update)", err)
	}
	if got != string(want) {
		t.Errorf("the body differs from %s:\n%s", golden, got)
	}
	// The golden file holds a skipped verdict with its reason, counted, beside
	// a passed one with its note.
	if !strings.Contains(got, "Passed: 9 checks, 1 skipped.") || !strings.Contains(got, "\n- `anti-cheat-tier-1`: skipped. `not run: ") || !strings.Contains(got, "\n- `anti-cheat`: passed, command `make test`. ") {
		t.Errorf("the body lacks a skipped check beside the passed one:\n%s", got)
	}
	// The summary line for denials.
	if !strings.Contains(got, "- denials: 2") {
		t.Error("no `denials: 2` line")
	}
	if !strings.HasSuffix(got, "\nTicket: ex-3f9a1c2\nRun: 0b54c1de-6a55-4c0e-9d8e-3d1f1a2b3c4d\n") {
		t.Errorf("the body does not end with the ticket's ID and the run's:\n%s", got[len(got)-120:])
	}
}

// A pull request names no place on the machine the run was made on: the gate's
// details name files of the run directory, which lies under saasy's root, by
// default in the home folder of the person who runs saasy.
func TestPullRequestBodyNamesNoPlaceOnTheMachine(t *testing.T) {
	t.Parallel()
	const home = "/Users/mayor"
	const runDir = home + "/.saasy/runs/0b54c1de-6a55-4c0e-9d8e-3d1f1a2b3c4d"
	s := fixtureRun()
	s.RunDir, s.Home = runDir, home
	s.Gate.Results[4].Detail = "the sandbox enforces the boundary of the test checkout; its settings are in " + runDir + "/gate/test.sandbox.json"
	s.Gate.Notes = append(s.Gate.Notes, "A folder of the gate's test stage is still on disk: "+home+"/.saasy/tmp/sg-1.")
	got := Body(s)
	if strings.Contains(got, home) {
		t.Errorf("the body names a place on the machine:\n%s", got)
	}
	for _, want := range []string{"its settings are in <run>/gate/test.sandbox.json`", "still on disk: ~/.saasy/tmp/sg-1.`"} {
		if !strings.Contains(got, want) {
			t.Errorf("the body lacks %q:\n%s", want, got)
		}
	}
	// With no place given, the text is left as it is.
	s.RunDir, s.Home = "", ""
	if !strings.Contains(Body(s), runDir+"/gate/test.sandbox.json") {
		t.Error("a summary with no run directory changes nothing")
	}
}

// What a Builder wrote is text in the body and nothing more: outside a code
// block or a code span there is no image, no tag, no mention, no closing
// word, and no way a fence of its own ends the block it is shown in.
func TestPullRequestBodyShowsTheBuildersWordsAsCode(t *testing.T) {
	t.Parallel()
	body := Body(fixtureRun())
	var outside strings.Builder
	fence := ""
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		ticks := len(trimmed) - len(strings.TrimLeft(trimmed, "`"))
		switch {
		case fence == "" && ticks >= 3:
			fence = trimmed[:ticks]
		case fence != "" && trimmed == fence:
			fence = ""
		case fence == "":
			// Drop the code spans; what is left is rendered.
			parts := strings.Split(line, "`")
			for i := 0; i < len(parts); i += 2 {
				outside.WriteString(parts[i])
			}
			outside.WriteString("\n")
		}
	}
	if fence != "" {
		t.Fatal("a fenced block is left open at the end of the body")
	}
	rendered := outside.String()
	for _, bad := range []string{"![", "<img", "@someone", "Closes #12", "example.invalid", "a fence of the Builder's own", "\x1b", "odd"} {
		if strings.Contains(rendered, bad) {
			t.Errorf("%q is rendered, outside any code:\n%s", bad, rendered)
		}
	}
	if !strings.Contains(body, "````text\n") {
		t.Error("the summary holds a three-backtick fence, so its block needs a longer one")
	}
}

// The fence of the Builder's summary is counted on the summary as it is
// written: two backticks, a carriage return, and a backtick are a line of
// three once the carriage return is taken out, and the fence is longer, so the
// line after it is the summary's, not the body's.
func TestTheSummarysFenceIsCountedOnTheTextWritten(t *testing.T) {
	t.Parallel()
	s := fixtureRun()
	s.BuilderSummary = manufactured
	body := Body(s)
	if !strings.Contains(body, fence(4, manufacturedWritten)) {
		t.Errorf("the summary is not set whole in a fence of four:\n%s", body)
	}
	if outside := outsideCode(t, body); strings.Contains(outside, "This round is also for") {
		t.Errorf("the summary's own line is rendered as the body's:\n%s", outside)
	}
}

// The Builder's summary is made printable in the body before the scan of the
// pull request's text reads it (scanText, which the run asks before it opens
// the pull request): a held secret written with U+FE0F or U+3164 inside it,
// which a reader sees whole, stands there broken by a space, which the scan
// finds and the redaction takes out, and the character is nowhere in the body.
func TestASecretWithASelectorOrAFillerInsideTheSummaryIsFound(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, inside string }{{"U+FE0F", selectorFE0F}, {"U+3164", fillerHangul}} {
		s := fixtureRun()
		s.BuilderSummary = "Done. The token " + testGitHub[:10] + c.inside + testGitHub[10:] + " was in the log."
		body := Body(s)
		hits := scanText(body, testSecrets())
		if len(hits) == 0 || hits[0].Secret != "the GitHub token" || strings.Contains(body, c.inside) {
			t.Errorf("%s: the scan found %v in the body:\n%s", c.name, hits, body)
		}
		if got := redact(body, testSecrets()); got != "[removed: this text held the GitHub token]" {
			t.Errorf("%s: the body redacted is %q", c.name, got)
		}
	}
}

func TestPullRequestBodyStaysInsideTheHostsLimit(t *testing.T) {
	t.Parallel()
	s := fixtureRun()
	s.BuilderSummary = strings.Repeat("a long summary line\n", 5000)
	for i := 0; i < 500; i++ {
		s.Gate.TestFiles = append(s.Gate.TestFiles, vcs.Change{Path: strings.Repeat("deep/", 120) + "x_test.go", Status: "M"})
		s.Gate.ProtectedAdded = append(s.Gate.ProtectedAdded, strings.Repeat("deep/", 120)+"y_test.go")
	}
	for i := 0; i < 10; i++ {
		s.Gate.Notes = append(s.Gate.Notes, strings.Repeat("note ", 100))
	}
	body := Body(s)
	if n := len([]rune(body)); n > codehost.MaxBody {
		t.Fatalf("the body is %d characters, over the host's %d", n, codehost.MaxBody)
	}
	for _, want := range []string{"[the summary is longer; the rest is on the ticket]", "[cut here: the body passed the code host's limit]", "- and 442 more"} {
		if !strings.Contains(body, want) {
			t.Errorf("the body does not say %q", want)
		}
	}
	if !strings.HasSuffix(body, "\nTicket: ex-3f9a1c2\nRun: 0b54c1de-6a55-4c0e-9d8e-3d1f1a2b3c4d\n") {
		t.Error("a cut body lost its end: the ticket's ID and the run's")
	}
}

// The body says in one line, as code, that the host did not enforce the rule
// (the weaker mode), kept at the end whatever is cut before it.
func TestThePullRequestSaysTheWeakerMode(t *testing.T) {
	t.Parallel()
	s := fixtureRun()
	s.BuilderSummary = strings.Repeat("a long summary line\n", 5000)
	s.Weaker = "github.com did not enforce, against the run's identity in app mode, a rule that keeps it from merging into main (not held) `x`"
	if body := Body(s); !strings.Contains(body, "\n- weaker mode: `github.com did not enforce, against the run's identity in app mode, a rule that keeps it from merging into main (not held) 'x'`\n") {
		t.Errorf("the body lacks the weaker mode's line, as code:\n%s", body[len(body)-600:])
	}
	if body := Body(fixtureRun()); strings.Contains(body, "weaker") {
		t.Error("a rule held is said in the body")
	}
}

func TestPullRequestBodyWithNothingToReport(t *testing.T) {
	t.Parallel()
	body := Body(Summary{Ticket: "ex-3f9a1c2", RunID: "r", Builder: "api", Gate: gate.Report{Passed: true}, Model: "fable", Effort: "high"})
	for _, want := range []string{"The Builder posted no summary on the ticket during this run.", "The branch modifies or deletes no test file.", "- denials: 0\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("the body does not say %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Contract change") {
		t.Error("a contract section for a run that changed no contract file")
	}
}

func TestTitleAndBuilderSummary(t *testing.T) {
	t.Parallel()
	tk := &ticket.Ticket{ID: "ex-3f9a1c2", Title: "  Add a\tthing  ", Comments: []ticket.Comment{
		{Author: "builder:api", Run: "run-1", Text: "an earlier run's summary"},
		{Author: "builder:api", Run: "run-2", Text: "first comment of this run"},
		{Author: "mayor", Run: "", Text: "a person's comment"},
		{Author: "builder:api", Run: "run-2", Text: "the summary"},
		{Author: "builder:web", Run: "run-2", Text: "another Builder's word under the same run"},
		{Author: "builder:api", Run: "", Text: "a comment with no run"},
	}}
	if got := Title(tk); got != "Add a thing (ex-3f9a1c2)" {
		t.Errorf("title = %q", got)
	}
	if got := BuilderSummary(tk, "api", "run-2"); got != "the summary" {
		t.Errorf("summary = %q", got)
	}
	if got := BuilderSummary(tk, "api", "run-3"); got != "" {
		t.Errorf("a run that posted nothing has the summary %q", got)
	}
	if got := BuilderSummary(tk, "api", ""); got != "" {
		t.Errorf("no run ID matched the comment with none: %q", got)
	}
	long := &ticket.Ticket{ID: "ex-3f9a1c2", Title: strings.Repeat("x", 500)}
	if got := Title(long); len(got) != 200+len("...")+len(" (ex-3f9a1c2)") {
		t.Errorf("a long title is %d characters", len(got))
	}
}

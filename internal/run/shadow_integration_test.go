//go:build integration

package run

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// shadowed files a ticket of api's marked to be shadowed by web, with limits
// and tags of its own, on the scratch's repository that api and web share,
// and runs its real run to its pull request.
func (s *scratch) shadowed() (*ticket.Ticket, *ticket.RunRecord) {
	s.t.Helper()
	return s.shadowedOf(goodBody)
}

// shadowedOf is shadowed with the ticket's body, and a person's comments on
// it before its real run.
func (s *scratch) shadowedOf(body string, comments ...string) (*ticket.Ticket, *ticket.RunRecord) {
	s.t.Helper()
	s.onOneRepository()
	tk, err := s.svc.Create(s.t.Context(), ticket.Ticket{To: "api", Title: "Add a thing", Body: body, Level: 2,
		Shadow: "web", Limits: &config.Limits{MaxDiffLines: 900}, Tags: []string{"go"}})
	if err != nil {
		s.t.Fatal(err)
	}
	for _, text := range comments {
		if _, err := s.svc.Comment(s.t.Context(), tk.ID, text); err != nil {
			s.t.Fatal(err)
		}
	}
	// The run command's --shadow form starts the shadow (TestTheRunCommandsShadowForm).
	start, err := s.driver.form(false, "web")
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := start(s.t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "no shadow of ticket "+tk.ID+" was started: no real run of it has claimed it yet") {
		s.t.Errorf("a shadow before its real run's claim: %v", err)
	}
	res, err := s.driver.Run(s.t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview {
		s.t.Fatalf("the real run: %+v, %v", res, err)
	}
	return s.read(tk.ID), s.record(res.RunID)
}

// A shadow is handed the repository's own instruction files as its real run
// was, read at that run's base, though origin's base branch has merged a
// change to them since and the shadow's fetch of it holds that change.
func TestAShadowIsHandedTheInstructionFilesItsRealRunWas(t *testing.T) {
	t.Parallel()
	s := newScratch(t, map[string]string{"AGENTS.md": "The base's rules.\n"})
	tk, real := s.shadowedOf(goodBody)
	handed := s.session.spec.RepoFiles
	s.merged("AGENTS.md", "A later merge's rules.\n")
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || s.session.spec.RunID != res.RunID {
		t.Fatalf("the shadow: %+v, %v", res, err)
	}
	want := []runner.RepoFile{{Name: "AGENTS.md", Text: []byte("The base's rules.\n")}}
	if got := s.session.spec.RepoFiles; !reflect.DeepEqual(handed, want) || !reflect.DeepEqual(got, handed) || s.record(res.RunID).BaseCommit != real.BaseCommit {
		t.Errorf("the shadow was handed %+v, its real run %+v; want both %+v", got, handed, want)
	}
}

// A person's comments on a shadowed ticket, before its real run and after
// its start.
const beforeReal, afterReal = "a comment from before the real run", "a comment from after the real run started"

// A ticket marked to be shadowed by web, its real run by api in review and
// main moved on since, has its shadow run as web: under the lock of the
// ticket's shadow and not that of its real runs, whatever other runs of web's
// and api's go, its clone at the real run's recorded base and not main's, no
// repo Builder lane asked for though a ticket of web's holds the one of the
// repository, the real run's limits, level, and tags on its record with no
// below_tier, its bridge's filing, comment, and acknowledgement answered and
// kept in its record and none on the board, its read of its own ticket through
// the run's broker holding the comment from before its real run's start and
// none from after it, its gate's pass pushed as shadow/web/<ticket>, and
// nothing of the ticket moved or commented, the real pull request untouched; a
// second shadow of the ticket is refused. The daemon's half is daemon's test
// of this name.
func TestAShadowRunsBesideItsRealRun(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowedOf(goodBody, beforeReal)
	if _, err := s.svc.Comment(t.Context(), tk.ID, afterReal); err != nil {
		t.Fatal(err)
	}
	moved := s.onTop("main")
	s.webAt(ticket.StatusClaimed)
	note, err := s.svc.Create(t.Context(), ticket.Ticket{Type: ticket.TypeNote, To: "web", Title: "a note for web"})
	if err != nil {
		t.Fatal(err)
	}
	held, err := acquireTicketLock(s.p, "proj", tk.ID, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e70", true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.driver.Shadow(t.Context(), tk.ID, "web")
	refusedUnder(t, "a shadow while another run of it goes", err, CodeShadowRunning, true, "shadow of ticket "+tk.ID, "on this machine")
	held()
	if held, err = acquireTicketLock(s.p, "proj", tk.ID, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e71", false); err != nil {
		t.Fatal(err)
	}
	defer held()
	for _, name := range []string{"api", "web"} {
		own, err := acquireRunLock(s.p, "proj", name, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e72")
		if err != nil {
			t.Fatal(err)
		}
		defer own()
	}
	before, opened, records := s.read(tk.ID), len(s.host.opened), s.svc.Store.RunsOf(tk.ID)
	all, err := s.svc.Index.List(ticket.Filter{Project: "proj", IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := vcs.RepoName(s.remote)
	if err != nil {
		t.Fatal(err)
	}
	locked := false
	s.driver.Say = func(format string, args ...any) {
		if strings.Contains(format, "making the shadow's clone") {
			locked = LookAtLock(s.p.CheckoutLock("proj", repo)).State == locks.Held
		}
	}
	var at string
	var answers []bridge.Answer
	s.session.work = func(spec runner.RunSpec) {
		starting(t, &at, "shadow.txt")(spec)
		answers = append(answers,
			bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": "the shadow's summary"}),
			bridgeCall(t, spec, bridge.ToolTicketCreate, map[string]any{"type": "task", "to": "api", "title": "a task the shadow would file"}),
			bridgeCall(t, spec, bridge.ToolNoteAck, map[string]string{"id": note.ID}),
			bridgeCall(t, spec, bridge.ToolTicketGet, map[string]string{"id": spec.Ticket}))
	}
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || res.Status != ticket.StatusDone || res.Builder != "web" {
		t.Fatalf("the shadow: %+v, %v", res, err)
	}
	for _, a := range answers {
		if a.Error != "" {
			t.Errorf("a call of the shadow's was refused: %s", a.Error)
		}
	}
	var filed struct{ ID string }
	if len(answers) == 4 && (json.Unmarshal(answers[1].Result, &filed) != nil || !ticket.ValidID(filed.ID)) {
		t.Errorf("the filing's answer names no fresh ID: %s", answers[1].Result)
	}
	var shown ticket.Ticket
	if len(answers) != 4 || json.Unmarshal(answers[3].Result, &shown) != nil {
		t.Fatalf("the shadow's read of its ticket: %+v", answers)
	}
	var texts []string
	for _, c := range shown.Comments {
		texts = append(texts, c.Text)
		if !c.At.Before(real.StartedAt) {
			t.Errorf("the shadow was shown a comment from after its real run's start at %s: %+v", real.StartedAt, c)
		}
	}
	if !slices.Contains(texts, beforeReal) || slices.Contains(texts, afterReal) || len(s.read(tk.ID).Comments) <= len(texts) {
		t.Errorf("the shadow's read of its ticket shows %q", texts)
	}
	rec := s.record(res.RunID)
	if !rec.IsShadow() || rec.ShadowOf != real.RunID || rec.Builder != "web" || rec.Status != ticket.StatusDone || !rec.Pushed || rec.BelowTier ||
		rec.Branch != "shadow/web/"+tk.ID || rec.BaseCommit != real.BaseCommit || *rec.Limits != *real.Limits || rec.Limits.MaxDiffLines != 900 ||
		!slices.Equal(rec.Tags, real.Tags) || rec.Level != real.Level || rec.Model != "claude-opus-5-5" || len(rec.Filings) != 3 || rec.Filings[1].Tool != bridge.ToolTicketCreate {
		t.Errorf("the shadow's record: %+v", rec)
	}
	if at != real.BaseCommit || at == moved || !locked {
		t.Errorf("the shadow's clone starts at %s, not at the real run's base %s (main is at %s), the checkout's lock held %v", at, real.BaseCommit, moved, locked)
	}
	if tip := s.at("refs/heads/shadow/web/" + tk.ID); tip != rec.VerifiedCommit || testutil.GitOut(t, s.remote, "rev-parse", tip+"^") != real.BaseCommit {
		t.Errorf("origin's shadow/web/%s is at %s, verified %s", tk.ID, tip, rec.VerifiedCommit)
	}
	after, now := s.read(tk.ID), s.svc.Store.RunsOf(tk.ID)
	if after.Status != before.Status || after.Version != before.Version || len(after.Comments) != len(before.Comments) || len(now) != len(records) || len(s.host.opened) != opened {
		t.Errorf("the shadow moved the ticket: %+v, %d runs, %d pull requests", after, len(now), len(s.host.opened))
	}
	if got, err := s.svc.Index.List(ticket.Filter{Project: "proj", IncludeClosed: true}); err != nil || len(got) != len(all) || s.read(note.ID).Status != ticket.StatusOpen {
		t.Errorf("the shadow's filings reached the board: %d tickets, was %d (%v)", len(got), len(all), err)
	}
	if _, err := s.driver.Shadow(t.Context(), tk.ID, "web"); err == nil || !strings.Contains(err.Error(), "it has had its shadow: its run "+res.RunID+" ended done") {
		t.Errorf("a second shadow: %v", err)
	}
	if _, err := s.driver.Shadow(t.Context(), tk.ID, "api"); err == nil || !strings.Contains(err.Error(), `marked to be shadowed by "web", not by api`) {
		t.Errorf("a shadow by a Builder its mark does not name: %v", err)
	}
}

// A shadow's end is its
// record's status, as a real run's is, the ticket untouched: failed at its
// session on a vendor's failure, which its own records count and have tried
// again, as a new run with nothing of it at origin, up to the retries a real
// run has, the try past them waiting to be continued; failed at its session
// on the work's own cap or a declaration with nothing committed, which wait;
// blocked on a declaration with its commits pushed; and failed at its gate on
// a gate failure of the work's own, its branch pushed before the gate, which
// is owed again from its branch. A mark on another repository's Builder is
// refused by the shadow's preflight as the real run's.
func TestAShadowsEndIsItsRecordsStatus(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.session.work = nil
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		r := goodResult(spec)
		r.Failed, r.Outcome = true, "error_during_execution"
		return r, nil
	}
	for try := 1; try <= ticket.MaxRetries+1; try++ {
		res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if rec := s.record(res.RunID); err == nil || rec.Status != ticket.StatusFailed || rec.SessionEnd != ticket.SessionServer || Judge(rec).Verdict != VerdictAgain || rec.Pushed {
			t.Fatalf("try %d, the vendor's failure: %+v, %v", try, rec, err)
		}
	}
	if now := ShadowNow(s.svc.Store.ShadowsOf(tk.ID), s.svc.Machine); !now.Waits || now.Retries != ticket.MaxRetries || now.Runs != ticket.MaxRetries+1 {
		t.Errorf("the tries: %+v", now)
	}
	if _, err := s.driver.Shadow(t.Context(), tk.ID, "web"); err == nil || !strings.Contains(err.Error(), "waits to be continued") || !strings.Contains(err.Error(), "retries are spent") {
		t.Errorf("a try past the retries: %v", err)
	}

	for name, row := range map[string]struct {
		work   func(t *testing.T) func(runner.RunSpec)
		result func(spec runner.RunSpec) (runner.RunResult, error)
		status string
		stage  string
		pushed bool
		owed   bool
	}{
		"the work's own cap": {result: func(spec runner.RunSpec) (runner.RunResult, error) {
			r := goodResult(spec)
			r.Failed, r.Outcome = true, "error_max_turns"
			return r, nil
		}, status: ticket.StatusFailed, stage: StageSession},
		"a declaration with nothing committed": {work: func(t *testing.T) func(runner.RunSpec) {
			return func(spec runner.RunSpec) {
				bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"})
			}
		}, status: ticket.StatusFailed, stage: StageSession},
		"a declaration with commits": {work: func(t *testing.T) func(runner.RunSpec) {
			return func(spec runner.RunSpec) {
				builderCommit(t, spec, "half.txt", "half of it\n")
				bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"})
			}
		}, status: ticket.StatusBlocked, pushed: true},
		"a gate failure the Chief mends": {work: func(t *testing.T) func(runner.RunSpec) {
			return func(spec runner.RunSpec) { builderCommit(t, spec, "big.txt", strings.Repeat("line\n", 1000)) }
		}, status: ticket.StatusFailed, stage: StageGate, pushed: true},
		"a gate failure the work mends": {work: func(t *testing.T) func(runner.RunSpec) {
			return func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
		}, status: ticket.StatusFailed, stage: StageGate, pushed: true, owed: true},
	} {
		s := newScratch(t, nil)
		tk, _ := s.shadowed()
		s.driver.Charter.PrivateWords = []string{"zorblax"}
		s.session.work, s.session.result = nil, row.result
		if row.work != nil {
			s.session.work = row.work(t)
		}
		res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		rec := s.record(res.RunID)
		if rec.Status != row.status || (row.stage == "") != (rec.Failure == nil) || rec.Failure != nil && rec.Failure.Stage != row.stage || rec.Pushed != row.pushed || s.read(tk.ID).Status != ticket.StatusInReview {
			t.Errorf("%s: %+v", name, rec)
		}
		if row.pushed && s.at("refs/heads/shadow/web/"+tk.ID) != rec.VerifiedCommit {
			t.Errorf("%s: origin's shadow/web/%s is not at %s", name, tk.ID, rec.VerifiedCommit)
		}
		if now := ShadowNow(s.svc.Store.ShadowsOf(tk.ID), s.svc.Machine); (now.Next == ShadowBranch) != row.owed || now.Waits == row.owed {
			t.Errorf("%s, judged: %+v", name, now)
		}
		if !row.owed {
			if _, err := s.driver.Shadow(t.Context(), tk.ID, "web"); err == nil || !strings.Contains(err.Error(), "it has had its shadow for now") {
				t.Errorf("%s, tried again: %v", name, err)
			}
		}
	}

	// The mark on another repository's Builder: the shadow's preflight
	// refuses it, as the real run's does.
	s = newScratch(t, nil)
	tk, _ = s.shadowed()
	s.set(tk.ID, func(x *ticket.Ticket) { x.Shadow = "nobody" })
	var refused *PreflightError
	for _, err := range []error{second(s.driver.Shadow(t.Context(), tk.ID, "nobody")), second(s.driver.Run(t.Context(), tk.ID))} {
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), "names nobody to shadow it") {
			t.Errorf("a mark naming no Builder of the repository: %v", err)
		}
	}
}

// A protected name no
// rule can carry is left out of the shadow's session, and said, by the real
// run's own loop (closable), and the other protected files stay closed to it,
// as its base's gate.toml names them.
func TestAShadowLeavesOutOnlyTheNameNoRuleCanCarry(t *testing.T) {
	t.Parallel()
	s := newScratch(t, map[string]string{gate.File: "protected = [\"regression/\"]\n", "regression/a_test.go": "x\n", "regression/b" + string(rune(1)) + "_test.go": "x\n"})
	tk, _ := s.shadowed()
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || strings.Join(s.session.spec.Protected, " ") != "regression/a_test.go" || !strings.Contains(strings.Join(res.Warnings, "\n"), "which no rule can carry") {
		t.Errorf("the shadow's protected files %q, its warnings %q: %v", s.session.spec.Protected, res.Warnings, err)
	}
}

// A shadow's gate is handed the charter's private words, as a real run's is:
// a shadow whose session writes one fails its gate's leak scan as the work's,
// its branch pushed before its gate as a real run's is.
func TestAShadowsGateScansForTheChartersPrivateWords(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.driver.Charter.PrivateWords = []string{"zorblax"}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	var scanned []ticket.GateResult
	for _, g := range rec.Gate {
		if g.Check == gate.CheckLeakScan {
			scanned = append(scanned, g)
		}
	}
	if rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageGate || !strings.Contains(rec.Failure.Reason, `shadow.txt:1: a private word, "Zorblax"`) ||
		!rec.Pushed || len(scanned) != 1 || scanned[0].Passed || scanned[0].Mend != ticket.MendWork {
		t.Errorf("the shadow of a private word: %+v, failure %+v, its leak scan %+v", rec, rec.Failure, scanned)
	}
}

// A run's own wiring refuses a secret: a bridge call holding a secret of the
// run's, through the broker a real run sets up and the one its shadow sets up,
// is refused, and nothing of it is written to the records or kept on the
// shadow's record. (A real run's every secret is
// TestASecretNeverReachesTheRecords.)
func TestARunsOwnBrokerRefusesASecret(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	var refusals, tokens []string
	s.session.work = func(spec runner.RunSpec) {
		goodWork(t)(spec)
		tokens = append(tokens, spec.BridgeToken.Reveal())
		for tool, args := range map[string]any{
			bridge.ToolTicketComment: map[string]string{"id": spec.Ticket, "text": "my login is " + testLogin},
			bridge.ToolNoteSend:      map[string]string{"to": "chief", "title": "a note", "body": "the bridge token " + spec.BridgeToken.Reveal()},
		} {
			refusals = append(refusals, bridgeCall(t, spec, tool, args).Error)
		}
	}
	tk, _ := s.shadowed()
	real := len(refusals)
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || res.Status != ticket.StatusDone {
		t.Fatalf("the shadow: %+v, %v", res, err)
	}
	if real != 2 || len(refusals) != 4 {
		t.Fatalf("the real run made %d of the calls, and the shadow %d", real, len(refusals)-real)
	}
	for i, refusal := range refusals {
		if !strings.Contains(refusal, "the call's arguments hold") || !strings.Contains(refusal, "nothing was written") || strings.Contains(refusal, testLogin) {
			t.Errorf("call %d, a call holding a secret: %q", i+1, refusal)
		}
	}
	records := s.p.Records("proj")
	everything := testutil.GitOut(t, records, "log", "-p", "--all") + testutil.GitOut(t, records, "grep", "-h", "-e", "", "HEAD")
	for _, held := range append([]string{testLogin, "my login is", "the bridge token"}, tokens...) {
		if strings.Contains(everything, held) {
			t.Errorf("the records hold a refused call's arguments: %.12s...", held)
		}
	}
	kept := s.record(res.RunID).Filings
	if len(kept) != 1 || kept[0].Tool != bridge.ToolTicketComment || !strings.Contains(kept[0].Args, "Added thing.txt.") {
		t.Errorf("the shadow kept %+v, its summary alone wanted", kept)
	}
}

// second is a call's error.
func second(_ Result, err error) error { return err }

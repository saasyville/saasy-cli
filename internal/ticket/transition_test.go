package ticket

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

const transitionRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"

// A run's transition is the ticket's new status and the run's record,
// written together, as saasy, with the run's ID on what it adds.
func TestTransitionWritesTheTicketAndTheRunRecordTogether(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	created := mustCreate(t, svc, Ticket{Title: "run me"})
	own := svc.As(config.ActorSaasy, transitionRun)
	if svc.Actor != "tester" || svc.Run != "" {
		t.Fatalf("As must leave the service it was called on alone: %q, %q", svc.Actor, svc.Run)
	}
	rec := &RunRecord{RunID: transitionRun, Ticket: created.ID, BuilderPart: BuilderPart{Builder: created.To}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}

	moved, err := own.Transition(t.Context(), created.ID, []string{StatusReady}, StatusClaimed, "", rec)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if moved.Status != StatusClaimed || moved.Version != created.Version+1 || len(moved.Comments) != 0 {
		t.Errorf("the ticket after the claim: %+v", moved)
	}
	onDisk, err := svc.Store.ReadRun(transitionRun)
	if err != nil || onDisk.Status != StatusClaimed || onDisk.Project != "p" || onDisk.Machine != "m1" {
		t.Errorf("the run record after the claim: %+v, %v", onDisk, err)
	}

	// A status nobody expected is not written over.
	if _, err := own.Transition(t.Context(), created.ID, []string{StatusReady}, StatusInProgress, "", rec); err == nil || !strings.Contains(err.Error(), "something else changed it") {
		t.Errorf("a transition from a status the ticket is not at: %v", err)
	}
	// A failed run says where and why, and the record is refused before the
	// ticket is touched.
	if _, err := own.Transition(t.Context(), created.ID, []string{StatusClaimed}, StatusFailed, "", rec); err == nil || !strings.Contains(err.Error(), "where it stopped") {
		t.Errorf("a failure with no stage and reason: %v", err)
	}
	if still, _ := svc.Store.ReadTicket(created.ID); still.Status != StatusClaimed {
		t.Errorf("a refused transition must leave the ticket as it was, got %s", still.Status)
	}
	rec.Status = StatusClaimed

	rec.Failure = &RunFailure{Stage: "gate", Reason: "the diff is too large"}
	failed, err := own.Transition(t.Context(), created.ID, []string{StatusClaimed, StatusInProgress}, StatusFailed, "Run failed at gate.", rec)
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	if failed.Status != StatusFailed || len(failed.Comments) != 1 {
		t.Fatalf("the ticket after the failure: %+v", failed)
	}
	if c := failed.Comments[0]; c.Author != config.ActorSaasy || c.Run != transitionRun || c.Text != "Run failed at gate." {
		t.Errorf("the comment is saasy's and carries the run: %+v", c)
	}
	if onDisk, _ := svc.Store.ReadRun(transitionRun); onDisk.Status != StatusFailed || onDisk.Failure == nil || onDisk.Failure.Stage != "gate" {
		t.Errorf("the run record after the failure: %+v", onDisk)
	}

	// Only a run's own states, only for a task, only with that ticket's record;
	// done only once the pull request merged, never while a run goes.
	going := mustCreate(t, svc, Ticket{Title: "going", Status: StatusInProgress})
	if _, err := own.Transition(t.Context(), going.ID, []string{StatusInProgress}, StatusDone, "", &RunRecord{RunID: transitionRun, Ticket: going.ID}); err == nil || !strings.Contains(err.Error(), "done when its pull request merged") {
		t.Errorf("a ticket whose run goes moved to done: %v", err)
	}
	other := mustCreate(t, svc, Ticket{Title: "another"})
	if _, err := own.Transition(t.Context(), other.ID, []string{StatusReady}, StatusClaimed, "", rec); err == nil || !strings.Contains(err.Error(), "record of a run of that ticket") {
		t.Errorf("a record of another ticket: %v", err)
	}
	note := mustCreate(t, svc, Ticket{Type: TypeNote, Title: "a note"})
	noteRec := &RunRecord{RunID: transitionRun, Ticket: note.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	if _, err := own.Transition(t.Context(), note.ID, []string{StatusOpen}, StatusClaimed, "", noteRec); err == nil || !strings.Contains(err.Error(), "only a task is run") {
		t.Errorf("a note: %v", err)
	}
}

// A claim through Transition holds the ticket to what Claim does: ready, and
// every dependency done.
func TestTransitionClaimsOnlyWhatIsClaimable(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	dep := mustCreate(t, svc, Ticket{Title: "first"})
	waiting := mustCreate(t, svc, Ticket{Title: "second", DependsOn: []string{dep.ID}})
	own := svc.As(config.ActorSaasy, transitionRun)
	rec := &RunRecord{RunID: transitionRun, Ticket: waiting.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	if _, err := own.Transition(t.Context(), waiting.ID, []string{StatusReady}, StatusClaimed, "", rec); err == nil || !strings.Contains(err.Error(), "not done") {
		t.Errorf("a ticket whose dependency is not done: %v", err)
	}
}

// The mark belongs to the pull request. The run's write that opens one clears
// it in the same commit as the move to in_review; a move to in_review on a
// pull request open already, a person's move to ready, and the daemon's retry
// leave it.
func TestTheMarkBelongsToThePullRequest(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	own := svc.As(config.ActorSaasy, transitionRun)
	rec := func(id string) *RunRecord {
		return &RunRecord{RunID: transitionRun, Ticket: id, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	}
	open := mustCreate(t, svc, Ticket{Title: "open already", Status: StatusVerifying, LastReview: "r1"})
	if got, err := own.Transition(t.Context(), open.ID, []string{StatusVerifying}, StatusInReview, "", rec(open.ID)); err != nil || got.LastReview != "r1" {
		t.Errorf("a move to in_review on a pull request open already: %+v, %v", got, err)
	}
	opened := mustCreate(t, svc, Ticket{Title: "a new pull request", Status: StatusVerifying, LastReview: "r1"})
	got, err := own.TransitionOpened(t.Context(), opened.ID, []string{StatusVerifying}, "Run opened its pull request.", rec(opened.ID))
	if err != nil || got.Status != StatusInReview || got.LastReview != "" || got.Version != opened.Version+1 {
		t.Errorf("the move that opens a pull request: %+v, %v", got, err)
	}
	if onDisk, err := svc.Store.ReadTicket(opened.ID); err != nil || onDisk.LastReview != "" || onDisk.Status != StatusInReview {
		t.Errorf("on disk: %+v, %v", onDisk, err)
	}
	if got, err := svc.SetStatus(t.Context(), open.ID, StatusReady); err != nil || got.LastReview != "r1" {
		t.Errorf("a person's move to ready: %+v, %v", got, err)
	}
	failed := mustCreate(t, svc, Ticket{Title: "tried again", LastReview: "r1"})
	retried, _, err := failRun(t, svc, failed.ID, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e31", StatusReady, "launch").Retry(t.Context(), failed.ID, "launch", "x", StatusReady)
	if err != nil || retried.Status != StatusReady || retried.LastReview != "r1" {
		t.Errorf("the daemon's retry: %+v, %v", retried, err)
	}
}

// A task's rounds and the status blocked, a run record's round, uncommitted,
// pushed, and blocked, each in the schema and the model's rules; a person's
// moves into and out of blocked; and a record written before them read as
// before.
func TestTheRecordsTakeRoundsBlockedUncommittedAndPushed(t *testing.T) {
	t.Parallel()
	if !contains(StatusesFor(TypeTask), StatusBlocked) {
		t.Errorf("a task's statuses: %v", StatusesFor(TypeTask))
	}
	tk := validTicket()
	tk.Status, tk.Rounds, tk.Retries, tk.LastReview = StatusBlocked, 2, 1, "r1"
	tk.Normalize()
	raw, err := Encode(&tk)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateTicketJSON(raw); err != nil || got.Rounds != 2 || got.Status != StatusBlocked {
		t.Errorf("a blocked task with rounds: %+v, %v", got, err)
	}
	if _, err := ValidateTicketJSON([]byte(strings.Replace(string(raw), `"rounds": 2`, `"rounds": -1`, 1))); err == nil {
		t.Error("rounds below 0 must be refused")
	}
	note := validTicket()
	note.Type, note.Status, note.Rounds = TypeNote, StatusOpen, 1
	if err := note.Validate(); err == nil || !strings.Contains(err.Error(), "only a task is run") {
		t.Errorf("a note with rounds: %v", err)
	}
	for to, want := range map[string]string{
		StatusFailed:   "is blocked, and not for failed; a blocked task leaves it three ways: `saasy ticket update ex-0123abc --status ready`, which continues its branch, `saasy ticket update ex-0123abc --status backlog`, which parks it, or `saasy ticket close ex-0123abc`",
		StatusInReview: "a blocked task leaves it three ways",
		StatusBlocked:  "blocked is written by saasy, for a run whose session ended on the work's own account",
	} {
		x := tk
		if err := x.SetStatusByHand(to); err == nil || !strings.Contains(err.Error(), want) || x.Status != StatusBlocked {
			t.Errorf("a blocked task moved to %s by hand: %v", to, err)
		}
	}
	failed := validTicket()
	failed.Status = StatusFailed
	if err := failed.SetStatusByHand(StatusBlocked); err == nil || !strings.Contains(err.Error(), "by no person") {
		t.Errorf("a failed task moved to blocked by hand: %v", err)
	}
	if err := tk.SetStatusByHand(StatusReady); err != nil || tk.Status != StatusReady || tk.Retries != 0 || tk.Rounds != 2 || tk.LastReview != "r1" {
		t.Errorf("a blocked task moved to ready: %+v, %v", tk, err)
	}

	old := `{"run_id": "r", "schema_version": 1, "project": "p", "ticket": "ex-1234567", "builder": "b", "vendor": "claudecode", "status": "failed", "failure": {"stage": "gate", "reason": "x"}, "verified_commit": "` + strings.Repeat("a", 40) + `", "started_at": "2026-10-14T09:00:00Z", "gate": [], "cost_usd": 0, "turns": 0, "machine": "host-a"}`
	if got, err := ValidateRunJSON([]byte(old)); err != nil || got.Pushed || got.Round != 0 || got.Uncommitted != nil {
		t.Errorf("a record written before the fields: %+v, %v", got, err)
	}
	blocked := strings.NewReplacer(`"status": "failed", "failure": {"stage": "gate", "reason": "x"}`, `"status": "blocked", "round": 2, "pushed": true, "uncommitted": ["notes.txt"]`).Replace(old)
	if got, err := ValidateRunJSON([]byte(blocked)); err != nil || !got.Pushed || got.Round != 2 || len(got.Uncommitted) != 1 || got.Status != StatusBlocked {
		t.Errorf("a blocked record: %+v, %v", got, err)
	}
	for name, bad := range map[string]string{
		"pushed with no verified commit":  strings.Replace(blocked, `"verified_commit": "`+strings.Repeat("a", 40)+`", `, "", 1),
		"51 uncommitted paths":            strings.Replace(blocked, `["notes.txt"]`, `["a"`+strings.Repeat(`, "a"`, 50)+`]`, 1),
		"a blocked record with a failure": strings.Replace(blocked, `"round": 2`, `"round": 2, "failure": {"stage": "session", "reason": "x"}`, 1),
	} {
		if _, err := ValidateRunJSON([]byte(bad)); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}

// A person's move out of blocked to anything but ready and the backlog is
// refused naming the ways on: ready, the backlog, a close, and, for a ticket
// whose run ended at its session's budget, turns, or own time limit, or at the
// run's bound, the gate-again, which judges that run's commit as it stands.
func TestAHandMoveOutOfBlockedNamesTheGateAgain(t *testing.T) {
	t.Parallel()
	tk := validTicket()
	tk.Status = StatusBlocked
	for _, to := range []string{StatusFailed, StatusInReview} {
		x := tk
		err := x.SetStatusByHand(to)
		if err == nil || x.Status != StatusBlocked {
			t.Fatalf("a blocked task moved to %s by hand: %v", to, err)
		}
		for _, want := range []string{
			"`saasy ticket update ex-0123abc --status ready`, which continues its branch",
			"`saasy ticket update ex-0123abc --status backlog`, which parks it",
			"`saasy ticket close ex-0123abc`",
			"one whose run ended at its session's budget, its turns, or its own time limit, or at the run's bound, a fourth: `saasy run ex-0123abc --gate-again`, which judges that run's commit as it stands, with no new session",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("moved to %s: %v lacks %q", to, err, want)
			}
		}
	}
}

// A run record's continued_commit, in the schema and the model, as pushed
// is; a record written before it read as before, and one that is no commit's
// ID refused.
func TestTheRecordTakesTheCommitARoundContinued(t *testing.T) {
	t.Parallel()
	old := `{"run_id": "r", "schema_version": 1, "project": "p", "ticket": "ex-1234567", "builder": "b", "vendor": "claudecode", "status": "claimed", "round": 2, "started_at": "2026-10-16T09:00:00Z", "gate": [], "cost_usd": 0, "turns": 0, "machine": "host-a"}`
	if got, err := ValidateRunJSON([]byte(old)); err != nil || got.ContinuedCommit != "" {
		t.Errorf("a record written before the field: %+v, %v", got, err)
	}
	commit := strings.Repeat("c", 40)
	round := strings.Replace(old, `"round": 2`, `"round": 2, "continued_commit": "`+commit+`"`, 1)
	got, err := ValidateRunJSON([]byte(round))
	if err != nil || got.ContinuedCommit != commit {
		t.Fatalf("a round's record: %+v, %v", got, err)
	}
	raw, err := Encode(got)
	if err != nil || !strings.Contains(string(raw), `"continued_commit": "`+commit+`"`) {
		t.Errorf("the field written back: %s, %v", raw, err)
	}
	if _, err := ValidateRunJSON([]byte(strings.Replace(round, commit, "HEAD", 1))); err == nil {
		t.Error("a continued_commit that is no commit's ID was taken")
	}
}

// A run record's claimed_from, changes_requested or ready, in the schema and
// the model; a record written before it read as before, any other status
// refused. Only a round's claim writes it: the hold's write in its place and
// a gate-again's claim, from failed, write none.
func TestTheRecordSaysWhereTheRoundsClaimTookTheTicketFrom(t *testing.T) {
	t.Parallel()
	old := `{"run_id": "r", "schema_version": 1, "project": "p", "ticket": "ex-1234567", "builder": "b", "vendor": "claudecode", "status": "claimed", "round": 2, "started_at": "2026-10-17T09:00:00Z", "gate": [], "cost_usd": 0, "turns": 0, "machine": "host-a"}`
	if got, err := ValidateRunJSON([]byte(old)); err != nil || got.ClaimedFrom != "" {
		t.Errorf("a record written before the field: %+v, %v", got, err)
	}
	for _, from := range roundFrom {
		round := strings.Replace(old, `"round": 2`, `"round": 2, "claimed_from": "`+from+`"`, 1)
		got, err := ValidateRunJSON([]byte(round))
		if err != nil || got.ClaimedFrom != from {
			t.Fatalf("a round claimed from %s: %+v, %v", from, got, err)
		}
		if raw, err := Encode(got); err != nil || !strings.Contains(string(raw), `"claimed_from": "`+from+`"`) {
			t.Errorf("the field written back: %s, %v", raw, err)
		}
	}
	if _, err := ValidateRunJSON([]byte(strings.Replace(old, `"round": 2`, `"round": 2, "claimed_from": "in_review"`, 1))); err == nil {
		t.Error("a claimed_from of in_review was taken")
	}
	bad := RunRecord{RunID: "r", SchemaVersion: SchemaVersion, Project: "p", Ticket: "ex-1234567", RunEntry: claude, Attempt: AttemptRound, BuilderPart: BuilderPart{Builder: "b", ClaimedFrom: StatusFailed}}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "claimed_from") {
		t.Errorf("the model took a claimed_from of failed: %v", err)
	}

	svc := newTestService(t, "p")
	own := svc.As(config.ActorSaasy, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e45")
	held := mustCreate(t, svc, Ticket{Title: "waits for the Chief", Status: StatusChangesRequested, Rounds: 3})
	rec := &RunRecord{RunID: own.Run, Ticket: held.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	if _, err := own.HoldForApproval(t.Context(), held.ID, []string{StatusChangesRequested}, 2, "round 3 waits", rec); err != nil {
		t.Fatal(err)
	}
	failed := mustCreate(t, svc, Ticket{Title: "failed at the gate", Status: StatusFailed})
	again := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e46", Ticket: failed.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	if _, err := svc.As(config.ActorSaasy, again.RunID).Transition(t.Context(), failed.ID, []string{StatusFailed}, StatusVerifying, "", again); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{rec.RunID, again.RunID} {
		if got, err := svc.Store.ReadRun(id); err != nil || got.ClaimedFrom != "" {
			t.Errorf("run %s names where a claim took its ticket from: %+v, %v", id, got, err)
		}
	}
}

// The record's new fields survive the schema and come back as written.
func TestRunRecordHoldsWhatARunKnows(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	limits := config.Limits{MaxTurns: 40, MaxDiffLines: 900}.WithDefaults()
	exit := 0
	rec := &RunRecord{
		RunID: transitionRun, Ticket: "ex-3f9a1c2", RunEntry: BuilderEntry("", config.VendorClaudeCode, "fable", "high"), Attempt: AttemptFirst,
		Status: StatusVerifying, ModelRan: "claude-fable-5-1",
		BuilderPart: BuilderPart{
			Builder: "b", Branch: "agent/b/ex-3f9a1c2-x", BaseCommit: strings.Repeat("a", 40), VerifiedCommit: strings.Repeat("b", 40),
			GateNotes: []string{"no testing.md at the base commit"}, DiffLines: 14,
		},
		StartedAt: svc.now(), ExitStatus: &exit, Outcome: "success", CostUSD: 1.25, Turns: 12,
		Denials:  []RunDenial{{Tool: "Bash", Input: "git push"}, {Tool: "Write", Input: "/etc/hosts"}},
		Limits:   &limits,
		Sources:  &RunSources{Preset: "go", PresetFrom: "embedded", ProtocolFrom: "override", HooksFrom: "embedded"},
		Versions: map[string]string{"saasy": "dev", "claude": "2.1.0"},
	}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatalf("WriteRun: %v", err)
	}
	got, err := svc.Store.ReadRun(transitionRun)
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	if len(got.Denials) != 2 || got.Denials[0].Input != "git push" || got.Limits.MaxTurns != 40 || got.Limits.Timeout != limits.Timeout ||
		got.Sources.ProtocolFrom != "override" || got.Versions["claude"] != "2.1.0" || got.VerifiedCommit != rec.VerifiedCommit {
		t.Errorf("the record read back: %+v", got)
	}
	for name, bad := range map[string]func(r *RunRecord){
		"a status no run has":      func(r *RunRecord) { r.Status = StatusChangesRequested },
		"failed with no failure":   func(r *RunRecord) { r.Status = StatusFailed },
		"a failure on a run going": func(r *RunRecord) { r.Failure = &RunFailure{Stage: "gate", Reason: "x"} },
		"a commit that is not one": func(r *RunRecord) { r.BaseCommit = "main" },
		"a source of unknown place": func(r *RunRecord) {
			r.Sources = &RunSources{Preset: "go", PresetFrom: "somewhere", ProtocolFrom: "embedded", HooksFrom: "embedded"}
		},
	} {
		r := *rec
		bad(&r)
		if err := svc.Store.WriteRun(&r); err == nil {
			t.Errorf("%s was written", name)
		}
	}
}

package ticket

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// failRun takes the ticket up for a run of the given ID, as a run claims a
// ready ticket or a gate-again a failed one, and fails it at stage, as a
// run's own transitions do; it returns the service writing as that run.
func failRun(t *testing.T, svc *Service, id, runID, from, stage string) *Service {
	t.Helper()
	own := svc.As(config.ActorSaasy, runID)
	rec := &RunRecord{RunID: runID, Ticket: id, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	first := map[string]string{StatusReady: StatusClaimed, StatusFailed: StatusVerifying}[from]
	if _, err := own.Transition(t.Context(), id, []string{from}, first, "", rec); err != nil {
		t.Fatal(err)
	}
	rec.Failure = &RunFailure{Stage: stage, Reason: "it did not go through"}
	if _, err := own.Transition(t.Context(), id, []string{first}, StatusFailed, "Run failed.", rec); err != nil {
		t.Fatal(err)
	}
	return own
}

// The daemon's retry raises the count on the ticket with the retry's comment,
// as the run, returning the ticket to ready for "again" and leaving it failed
// for "gate again"; at two it says so and leaves the ticket failed; a person's
// return to ready sets it back to 0.
func TestRetriesStopAtTwoAndAPersonsReturnZeroesThem(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "flaky machine"})
	if tk.Retries != 0 {
		t.Fatalf("a new ticket has %d retries", tk.Retries)
	}
	runs := []string{"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e21", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e22", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e23"}

	// Again: retry 1, back to ready, one commit's worth of change.
	own := failRun(t, svc, tk.ID, runs[0], StatusReady, "launch")
	got, retried, err := own.Retry(t.Context(), tk.ID, "launch", "the boundary check did not answer", StatusReady)
	if err != nil || !retried || got.Status != StatusReady || got.Retries != 1 {
		t.Fatalf("the first retry: %+v, %v, %v", got, retried, err)
	}
	last := got.Comments[len(got.Comments)-1]
	if last.Author != config.ActorSaasy || last.Run != runs[0] || last.Text != "retry 1 of 2 after run "+runs[0]+" failed at launch: the boundary check did not answer (returned to ready)" {
		t.Errorf("the retry's comment: %+v", last)
	}
	// Gate again: retry 2, the ticket stays failed, and its comment says a
	// gate-again is owed, which a daemon restarted before it starts one
	// leaves for the Chief.
	own = failRun(t, svc, tk.ID, runs[1], StatusReady, "pull-request")
	if got, retried, err = own.Retry(t.Context(), tk.ID, "pull-request", "GitHub answered 502", ""); err != nil || !retried || got.Status != StatusFailed || got.Retries != 2 {
		t.Fatalf("the second retry: %+v, %v, %v", got, retried, err)
	}
	if text := got.Comments[len(got.Comments)-1].Text; text != "retry 2 of 2 after run "+runs[1]+" failed at pull-request: GitHub answered 502 (a gate-again is owed)" {
		t.Errorf("the second retry's comment: %q", text)
	}
	// The third failure: no retry, said, and the ticket waits.
	own = failRun(t, svc, tk.ID, runs[2], StatusFailed, "push")
	before := got.Version
	if got, retried, err = own.Retry(t.Context(), tk.ID, "push", "origin did not answer", StatusReady); err != nil || retried || got.Status != StatusFailed || got.Retries != 2 {
		t.Fatalf("a retry past two: %+v, %v, %v", got, retried, err)
	}
	if last := got.Comments[len(got.Comments)-1]; last.Text != "no retry: 2 retries used; the ticket waits for the Chief" || last.Run != runs[2] || got.Version <= before {
		t.Errorf("the comment at two: %+v", last)
	}
	if onDisk, err := svc.Store.ReadTicket(tk.ID); err != nil || onDisk.Retries != 2 {
		t.Errorf("the ticket on disk: %+v, %v", onDisk, err)
	}

	// A person returns it: the count starts again.
	if got, err = svc.SetStatus(t.Context(), tk.ID, StatusReady); err != nil || got.Retries != 0 || got.Status != StatusReady {
		t.Fatalf("a person's return: %+v, %v", got, err)
	}
	// A ticket somebody moved since its run failed is not retried.
	var refused *RetryRefusedError
	if _, _, err := own.Retry(t.Context(), tk.ID, "push", "x", StatusReady); !errors.As(err, &refused) || !strings.Contains(err.Error(), "not failed") {
		t.Errorf("a retry of a ticket that is ready: %v", err)
	}
}

// The daemon's retry of a run is refused when the ticket's latest run is not
// that run, since a hand run took the ticket up in between and failed it
// again: nothing is written. The latest run is read from what the runs wrote
// on the ticket, in the order they wrote it. The control: the latest run's
// own retry is written.
func TestARetryIsRefusedWhenALaterRunTookTheTicketUp(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "taken up by hand"})
	const judged, byHand = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e24", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e25"
	child := failRun(t, svc, tk.ID, judged, StatusReady, "launch")
	if _, err := svc.SetStatus(t.Context(), tk.ID, StatusReady); err != nil {
		t.Fatal(err)
	}
	hand := failRun(t, svc, tk.ID, byHand, StatusReady, "launch")
	if _, err := svc.Comment(t.Context(), tk.ID, "the Chief looks at it"); err != nil {
		t.Fatal(err)
	}
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	var refused *RetryRefusedError
	_, retried, err := child.Retry(t.Context(), tk.ID, "launch", "the boundary check did not answer", StatusReady)
	if !errors.As(err, &refused) || retried || !strings.Contains(refused.Why, byHand) || !strings.Contains(refused.Why, judged) {
		t.Fatalf("the retry of a run that is not the ticket's latest: %v, %v", retried, err)
	}
	if after, err := svc.Store.ReadTicket(tk.ID); err != nil || after.Version != before.Version || after.Status != StatusFailed || after.Retries != 0 {
		t.Errorf("the refused retry wrote: %+v, %v", after, err)
	}
	if got, retried, err := hand.Retry(t.Context(), tk.ID, "launch", "x", StatusReady); err != nil || !retried || got.Status != StatusReady {
		t.Errorf("the control, the latest run's retry: %+v, %v, %v", got, retried, err)
	}
}

// The daemon's retry, while another saasy process holds the records throughout
// the lock's wait, is a LockTimeoutError, and it writes nothing. The daemon
// says it as a write not made:
// TestARetryTheRecordsLockKeptOutIsSaidAsAWriteNotMade.
func TestARetryTheRecordsLockKeepsOutIsALockTimeout(t *testing.T) {
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "held"})
	own := failRun(t, svc, tk.ID, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e27", StatusReady, "launch")
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	release, err := svc.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	old := lockWait
	lockWait = 200 * time.Millisecond
	t.Cleanup(func() { lockWait = old })

	var held *LockTimeoutError
	_, retried, err := own.Retry(t.Context(), tk.ID, "launch", "the boundary check did not answer", StatusReady)
	if !errors.As(err, &held) || retried || held.Project != "p" || err.Error() != "the records of project p are held by another saasy process, and were not freed within 200ms; nothing was written" {
		t.Fatalf("a retry while the records are held: %v, %v", retried, err)
	}
	if after, err := svc.Store.ReadTicket(tk.ID); err != nil || after.Version != before.Version || after.Status != StatusFailed || after.Retries != 0 {
		t.Errorf("the retry kept out wrote: %+v, %v", after, err)
	}
}

// Again from the branch: the daemon's write after a gate failure of the
// work's own moves the ticket from failed to ready, or to changes_requested
// where a review round's claim took it from, with its comment and no retry
// counted; a retry returns a round's ticket there too, saying so. Each is
// refused as a retry is where the ticket was moved since, and neither takes
// another status.
func TestAgainFromTheBranchCountsNoRetry(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	runs := []string{"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e2a", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e2b", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e2c"}
	for i, to := range []string{StatusReady, StatusChangesRequested} {
		tk := mustCreate(t, svc, Ticket{Title: "its gate failed it"})
		own := failRun(t, svc, tk.ID, runs[i], StatusReady, "gate")
		got, err := own.AgainFromBranch(t.Context(), tk.ID, "gate", "the gate failed test", to)
		if err != nil || got.Status != to || got.Retries != 0 {
			t.Fatalf("again from the branch to %s: %+v, %v", to, got, err)
		}
		if last := got.Comments[len(got.Comments)-1]; last.Author != config.ActorSaasy || last.Run != runs[i] || last.Text != "again from the branch after run "+runs[i]+" failed at gate: the gate failed test" {
			t.Errorf("to %s, the comment: %+v", to, last)
		}
		var refused *RetryRefusedError
		if _, err := own.AgainFromBranch(t.Context(), tk.ID, "gate", "x", to); !errors.As(err, &refused) || !strings.Contains(err.Error(), "not failed") {
			t.Errorf("to %s, a ticket moved since: %v", to, err)
		}
	}
	tk := mustCreate(t, svc, Ticket{Title: "a review round the vendor cut"})
	own := failRun(t, svc, tk.ID, runs[2], StatusReady, "session")
	if _, err := own.AgainFromBranch(t.Context(), tk.ID, "session", "x", StatusInReview); err == nil {
		t.Error("again from the branch to in_review")
	}
	if _, _, err := own.Retry(t.Context(), tk.ID, "session", "x", StatusInReview); err == nil {
		t.Error("a retry to in_review")
	}
	got, retried, err := own.Retry(t.Context(), tk.ID, "session", "the vendor's CLI failed", StatusChangesRequested)
	if err != nil || !retried || got.Status != StatusChangesRequested || got.Retries != 1 ||
		got.Comments[len(got.Comments)-1].Text != "retry 1 of 2 after run "+runs[2]+" failed at session: the vendor's CLI failed (returned to changes_requested)" {
		t.Errorf("a retry to changes_requested: %+v, %v, %v", got, retried, err)
	}
}

// The guard of the daemon's judged moves refuses where the records' copy of
// the judged run does not say failed. A person's `--status failed` while the
// run went on leaves that copy at verifying, the run's own end refused after
// it, while the run's kept copy says it failed at the gate on a check of the
// work's: again from the branch and a retry are each refused with nothing
// written. The usual path, the records' copy failed by the run's own end,
// moves as before.
func TestTheJudgedMovesAreRefusedWhereTheRecordsCopyIsNotFailed(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	const going, ended = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e2d", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e2e"
	tk := mustCreate(t, svc, Ticket{Title: "set failed while its run went on"})
	own := svc.As(config.ActorSaasy, going)
	rec := &RunRecord{RunID: going, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(), BuilderPart: BuilderPart{Builder: "b", VerifiedCommit: strings.Repeat("c", 40), Pushed: true}}
	for _, move := range [][2]string{{StatusReady, StatusClaimed}, {StatusClaimed, StatusVerifying}} {
		if _, err := own.Transition(t.Context(), tk.ID, []string{move[0]}, move[1], "Run "+going+" moved.", rec); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.SetStatus(t.Context(), tk.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	// The run's own end, refused: the ticket is no longer where it left it.
	rec.Failure = &RunFailure{Stage: "gate", Reason: "the gate failed lint"}
	rec.Gate = []GateResult{{Check: "lint", Mend: MendWork}}
	if _, err := own.Transition(t.Context(), tk.ID, []string{StatusVerifying}, StatusFailed, "Run "+going+" failed at gate.", rec); err == nil {
		t.Fatal("the run's end was written over a person's failed")
	}
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := svc.Store.ReadRun(going); err != nil || held.Status != StatusVerifying || before.LatestRun() != going {
		t.Fatalf("the records' copy: %+v, %v; the latest run %q", held, err, before.LatestRun())
	}
	var refused *RetryRefusedError
	if _, err := own.AgainFromBranch(t.Context(), tk.ID, "gate", "the gate failed lint", StatusReady); !errors.As(err, &refused) || !strings.Contains(refused.Why, "stands at verifying, not failed") {
		t.Errorf("again from the branch over a person's failed: %v", err)
	}
	if _, retried, err := own.Retry(t.Context(), tk.ID, "gate", "the gate failed lint", ""); !errors.As(err, &refused) || retried || !strings.Contains(refused.Why, "stands at verifying, not failed") {
		t.Errorf("a retry over a person's failed: %v, %v", retried, err)
	}
	if after, err := svc.Store.ReadTicket(tk.ID); err != nil || after.Version != before.Version || after.Status != StatusFailed || after.Retries != 0 {
		t.Errorf("a refused move wrote: %+v, %v", after, err)
	}

	// The usual path: the run's own end wrote the records' copy failed.
	usual := mustCreate(t, svc, Ticket{Title: "its gate failed it"})
	if got, err := failRun(t, svc, usual.ID, ended, StatusReady, "gate").AgainFromBranch(t.Context(), usual.ID, "gate", "the gate failed lint", StatusReady); err != nil || got.Status != StatusReady {
		t.Errorf("again from the branch after the run's own end: %+v, %v", got, err)
	}
}

// The run's record takes the cause of a failure the run's stop caused,
// time_limit or interrupt and nothing else, and the Builder's declared
// reason; a record without either is written as before.
func TestTheRunRecordTakesACauseAndADeclaration(t *testing.T) {
	t.Parallel()
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e26", SchemaVersion: SchemaVersion, Project: "p", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst,
		Status: StatusFailed, Failure: &RunFailure{Stage: "session", Reason: "the run was interrupted"}, BuilderPart: BuilderPart{Builder: "b", Gate: []GateResult{}}, Machine: "host-a"}
	raw, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "cause") || strings.Contains(string(raw), "declared") {
		t.Errorf("a record with neither is written as before:\n%s", raw)
	}
	for _, cause := range []string{CauseTimeLimit, CauseInterrupt} {
		rec.Failure.Cause, rec.Declared = cause, "cannot-complete"
		raw, err := Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ValidateRunJSON(raw); err != nil || got.Failure.Cause != cause || got.Declared != "cannot-complete" {
			t.Errorf("a record with cause %s and a declaration: %+v, %v", cause, got, err)
		}
	}
	rec.Failure.Cause = "the vendor"
	if raw, err := Encode(rec); err != nil {
		t.Fatal(err)
	} else if _, err := ValidateRunJSON(raw); err == nil {
		t.Error("a cause other than time_limit or interrupt must be refused")
	}
}

// The run record takes unattended, true on a run the daemon started and absent
// otherwise; a record that says false is no record a run writes.
func TestTheRunRecordTakesUnattended(t *testing.T) {
	t.Parallel()
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e26", SchemaVersion: SchemaVersion, Project: "p", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst,
		Status: StatusClaimed, BuilderPart: BuilderPart{Builder: "b", Gate: []GateResult{}}, Machine: "host-a"}
	raw, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "unattended") {
		t.Errorf("a hand run's record is written as before:\n%s", raw)
	}
	rec.Unattended = true
	if raw, err = Encode(rec); err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateRunJSON(raw); err != nil || !got.Unattended || !strings.Contains(string(raw), `"unattended": true`) {
		t.Errorf("an unattended run's record: %+v, %v", got, err)
	}
	if _, err := ValidateRunJSON([]byte(strings.Replace(string(raw), `"unattended": true`, `"unattended": false`, 1))); err == nil {
		t.Error("a record that says unattended false must be refused")
	}
}

// The run record takes rule, the code host's answer before the claim, its
// state and its lines; a record without it is written as before, and a state
// the schema does not name is refused.
func TestTheRunRecordTakesTheRule(t *testing.T) {
	t.Parallel()
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e26", SchemaVersion: SchemaVersion, Project: "p", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst,
		Status: StatusClaimed, BuilderPart: BuilderPart{Builder: "b", Gate: []GateResult{}}, Machine: "host-a"}
	raw, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "rule") {
		t.Errorf("a record with no rule is written as before:\n%s", raw)
	}
	rec.Rule = &RunRule{State: "not_held", Lines: []string{"a user's own token may do whatever its user may", "main of org/api was not found to refuse a force push"}}
	if raw, err = Encode(rec); err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateRunJSON(raw); err != nil || got.Rule == nil || got.Rule.State != "not_held" || len(got.Rule.Lines) != 2 {
		t.Errorf("a record with a rule: %+v, %v", got, err)
	}
	unnamed := strings.Replace(string(raw), `"state": "not_held"`, `"state": "weaker"`, 1)
	if unnamed == string(raw) {
		t.Fatalf("the record does not hold the state as written:\n%s", raw)
	}
	if _, err := ValidateRunJSON([]byte(unnamed)); err == nil {
		t.Error("a rule whose state the schema does not name must be refused")
	}
}

// retries is in the ticket's schema, 0 when absent, never below 0, and on a
// task only.
func TestTheSchemaTakesRetries(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "counted"})
	raw, err := os.ReadFile(svc.Store.TicketPath(tk.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "retries") {
		t.Errorf("a ticket with no retries is written as before:\n%s", raw)
	}
	with := strings.Replace(string(raw), `"priority": 2,`, `"priority": 2, "retries": 2,`, 1)
	if got, err := ValidateTicketJSON([]byte(with)); err != nil || got.Retries != 2 {
		t.Errorf("a ticket with retries: %+v, %v", got, err)
	}
	if _, err := ValidateTicketJSON([]byte(strings.Replace(string(raw), `"priority": 2,`, `"priority": 2, "retries": -1,`, 1))); err == nil {
		t.Error("retries below 0 must be refused")
	}
	note := mustCreate(t, svc, Ticket{Type: TypeNote, Title: "a note"})
	note.Retries = 1
	if err := svc.Store.WriteTicket(note); err == nil || !strings.Contains(err.Error(), "only a task is run") {
		t.Errorf("a note with retries: %v", err)
	}
}

// The ticket gains last_review, the poll's mark, written only when set, a
// review's ID or refused, on a task only; a person's return to in_review or to
// ready keeps it, since it belongs to the pull request.
func TestTheSchemaTakesLastReview(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "reviewed"})
	raw, err := os.ReadFile(svc.Store.TicketPath(tk.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "last_review") {
		t.Errorf("a ticket with no mark is written as before:\n%s", raw)
	}
	with := func(mark string) []byte {
		return []byte(strings.Replace(string(raw), `"priority": 2,`, `"priority": 2, "last_review": `+mark+`,`, 1))
	}
	if got, err := ValidateTicketJSON(with(`"3412345"`)); err != nil || got.LastReview != "3412345" {
		t.Errorf("a ticket with a mark: %+v, %v", got, err)
	}
	for _, bad := range []string{`""`, `"12 34"`, `"` + strings.Repeat("1", 101) + `"`, `3412345`} {
		if _, err := ValidateTicketJSON(with(bad)); err == nil {
			t.Errorf("a mark of %s must be refused", bad)
		}
	}
	note := mustCreate(t, svc, Ticket{Type: TypeNote, Title: "a note"})
	note.LastReview = "1"
	if err := svc.Store.WriteTicket(note); err == nil || !strings.Contains(err.Error(), "only a task is run") {
		t.Errorf("a note with a mark: %v", err)
	}
	tk.Status, tk.LastReview = StatusFailed, "3412345"
	if err := tk.SetStatusByHand(StatusInReview); err != nil || tk.LastReview != "3412345" {
		t.Errorf("a return to in_review: %v, mark %q", err, tk.LastReview)
	}
	if err := tk.SetStatusByHand(StatusReady); err != nil || tk.LastReview != "3412345" {
		t.Errorf("a return to ready: %v, mark %q", err, tk.LastReview)
	}
}

// The run record takes merged_commit, written by the poll that saw the merge,
// a commit's ID or refused; and done, which a record names once its pull
// request merged. A record without them is written as before.
func TestTheRunRecordTakesMergedCommitAndDone(t *testing.T) {
	t.Parallel()
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e26", SchemaVersion: SchemaVersion, Project: "p", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst,
		Status: StatusInReview, BuilderPart: BuilderPart{Builder: "b", PRURL: "https://github.com/o/api/pull/7", Gate: []GateResult{}}, Machine: "host-a"}
	raw, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "merged_commit") {
		t.Errorf("a record with no merge is written as before:\n%s", raw)
	}
	rec.Status, rec.MergedCommit = StatusDone, strings.Repeat("b", 40)
	if raw, err = Encode(rec); err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateRunJSON(raw); err != nil || got.Status != StatusDone || got.MergedCommit != rec.MergedCommit {
		t.Errorf("a merged run's record: %+v, %v", got, err)
	}
	for name, broken := range map[string]string{
		"a merged commit that is no commit": strings.Replace(string(raw), rec.MergedCommit, "not-a-commit", 1),
		"a status a run never has":          strings.Replace(string(raw), `"status": "done"`, `"status": "merged"`, 1),
	} {
		if broken == string(raw) {
			t.Fatalf("%s: the record does not hold what is replaced:\n%s", name, raw)
		}
		if _, err := ValidateRunJSON([]byte(broken)); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	rec.MergedCommit = "abc123"
	if err := rec.Validate(); err == nil || !strings.Contains(err.Error(), "merged_commit") {
		t.Errorf("a merged commit that is no commit, by Validate: %v", err)
	}
}

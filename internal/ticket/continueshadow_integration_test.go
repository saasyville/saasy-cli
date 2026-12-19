//go:build integration

package ticket

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// waitsWhenBlocked stands in for the retry table's word on a ticket's shadow,
// which package run gives: its newest record by the Builder its mark names
// waits where it stands blocked with no continuation, and a gate-again takes
// it up where its commit is verified.
func waitsWhenBlocked(t *Ticket, runs []*RunRecord, _ string, as ContinueAs) ShadowWait {
	last := NewestRecord(MarkedShadows(t, runs))
	w := ShadowWait{Last: last}
	switch {
	case last == nil:
		w.Why = "no shadow of it has run"
	case last.Status != StatusBlocked || last.Continuation != nil:
		w.Why = "it does not wait"
	case as == ContinueGateAgain && last.VerifiedCommit == "":
		w.Why = "a gate-again takes up no run of it"
	default:
		w.Waits = true
	}
	return w
}

// `saasy ticket continue-shadow <id> --answer <text>` from the Architect's
// session is not refused there: it writes the continuation on the waiting
// shadow's record in the session's records clone alone, the machine's records
// unmoved, and prints the ticket, the run, its way, and that an answer was
// given; a shadow continued already is refused, by its code, nothing written.
func TestContinueShadowFromTheSessionWritesItsClone(t *testing.T) {
	SetShadowWaiting(waitsWhenBlocked)
	t.Cleanup(func() { SetShadowWaiting(nil) })
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	const id = "tw-e100002"
	sessionRecords(t, p, map[string]func(*Ticket){id: func(x *Ticket) { x.Status, x.Shadow = StatusInReview, "web" }})
	records, clone := p.Records("p"), p.ArchitectRecords("p")
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	const realID, shadowID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8500", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8501"
	for _, rec := range []*RunRecord{
		{RunID: realID, SchemaVersion: SchemaVersion, Project: "p", Ticket: id, RunEntry: claude, Attempt: AttemptFirst, Status: StatusInReview, StartedAt: start, Machine: "host-a",
			BuilderPart: BuilderPart{Builder: "api", BaseCommit: strings.Repeat("a", 40)}},
		{RunID: shadowID, SchemaVersion: SchemaVersion, Project: "p", Ticket: id, RunEntry: claude, Attempt: AttemptShadow, Status: StatusBlocked, StartedAt: start.Add(time.Hour), Machine: "host-a",
			SessionEnd: SessionDeclared, BuilderPart: BuilderPart{Builder: "web", ShadowOf: realID, Declared: "spec-question"}},
	} {
		if err := (Store{Dir: records}).WriteRun(rec); err != nil {
			t.Fatal(err)
		}
	}
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "the runs")
	head := testutil.GitOut(t, records, "rev-parse", "HEAD")

	t.Setenv(config.EnvSession, config.SessionArchitect)
	out, _, err := command(t, true, "ticket", "continue-shadow", id, "--answer", "the answer")
	var done shadowContinued
	if err != nil || json.Unmarshal([]byte(out), &done) != nil || done != (shadowContinued{Ticket: id, Run: shadowID, As: string(ContinueReady), Answered: true}) {
		t.Fatalf("continue-shadow from the session: %v\n%s", err, out)
	}
	if testutil.GitOut(t, records, "rev-parse", "HEAD") != head {
		t.Error("the session's continuation moved the machine's records")
	}
	if got, err := (Store{Dir: clone}).ReadRun(shadowID); err != nil || got.Continuation == nil || got.Continuation.Answer != "the answer" {
		t.Errorf("the clone's shadow record: %+v, %v", got, err)
	}
	if got, err := (Store{Dir: records}).ReadRun(shadowID); err != nil || got.Continuation != nil {
		t.Errorf("the records' shadow record: %+v, %v", got, err)
	}
	var refusal *ContinueRefusedError
	if _, _, err := command(t, false, "ticket", "continue-shadow", id, "--gate-again"); !errors.As(err, &refusal) || refusal.Code != RefusedContinued || !strings.Contains(err.Error(), "was continued already") {
		t.Errorf("a continuation of a shadow continued already: %v", err)
	}
}

// A shadow's continuation written from the Architect's session lands in the
// session's own records clone, pushed nowhere, and the daemon's take carries
// it to the records, the ticket untouched; a session's change of any other
// field of a run record, its own continuation's record among them, is
// refused as before, and so is a continuation on a real run's record.
func TestASessionsShadowContinuationIsTakenAndNothingElseOfARunsRecord(t *testing.T) {
	testutil.RequireGit(t)
	SetShadowWaiting(waitsWhenBlocked)
	t.Cleanup(func() { SetShadowWaiting(nil) })
	remote := testutil.BareRemote(t)
	var warnDaemon, warnSession []string
	daemon := heldService(t, remote, "host-a", &warnDaemon)
	refresh(t, daemon)
	daemon.Builders = []string{"b", "c"}
	tk := mustCreate(t, daemon, Ticket{Title: "shadowed", Shadow: "c"})
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	const realID, shadowID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8400", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8401"
	for _, rec := range []*RunRecord{
		{RunID: realID, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, Status: StatusInReview, StartedAt: start, BuilderPart: BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}},
		{RunID: shadowID, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptShadow, Status: StatusBlocked, StartedAt: start.Add(time.Hour), SessionEnd: SessionDeclared,
			BuilderPart: BuilderPart{Builder: "c", ShadowOf: realID, Declared: "spec-question"}},
	} {
		if err := daemon.As(config.ActorSaasy, rec.RunID).WriteRun(t.Context(), rec); err != nil {
			t.Fatal(err)
		}
	}
	session := architectService(t, daemon, &warnSession)
	session.Builders = []string{"b", "c"}
	refresh(t, session)
	was, err := daemon.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.ContinueShadow(t.Context(), tk.ID, ContinueReady, "the answer"); err != nil {
		t.Fatal(err)
	}
	if got, err := daemon.Store.ReadRun(shadowID); err != nil || got.Continuation != nil {
		t.Fatalf("the continuation reached the records with no take: %+v, %v", got, err)
	}
	if res, err := daemon.TakeFrom(context.Background(), session.Store.Dir); err != nil || !res.Merged {
		t.Fatalf("the take of the continuation: %+v, %v", res, err)
	}
	got, err := daemon.Store.ReadRun(shadowID)
	if err != nil || got.Continuation == nil || got.Continuation.Answer != "the answer" || got.Continuation.By != "architect" {
		t.Fatalf("the continuation in the records: %+v, %v", got, err)
	}
	if now, err := daemon.Store.ReadTicket(tk.ID); err != nil || now.Version != was.Version || len(now.Comments) != len(was.Comments) {
		t.Errorf("the continuation moved the ticket: %+v, %v", now, err)
	}

	// Any other change of a run's record from the session is refused.
	for name, change := range map[string]func(r *RunRecord){
		"a shadow's record's other field": func(r *RunRecord) { r.Declared = "cannot-complete" },
		"a real run's record":             func(r *RunRecord) { r.Status = StatusFailed; r.Failure = &RunFailure{Stage: "gate", Reason: "r"} },
	} {
		session := architectService(t, daemon, &warnSession)
		refresh(t, session)
		id := shadowID
		if strings.HasPrefix(name, "a real") {
			id = realID
		}
		rec, err := session.Store.ReadRun(id)
		if err != nil {
			t.Fatal(err)
		}
		change(rec)
		raw, err := Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		commitInClone(t, session.Store.Dir, map[string]string{"runs/" + id + ".json": string(raw)}, "a change")
		_, err = daemon.TakeFrom(context.Background(), session.Store.Dir)
		var refused *TakeRefusedError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), "a run's record is written by the daemon's side alone") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(session.Store.RunPath(shadowID)); err != nil {
		t.Fatal(err)
	}
}

// The take admits a continuation from the Architect's clone only where
// `saasy ticket continue-shadow` would write it, by the command's own check
// against the records as the take holds them: one on a record that does not
// wait, one on an older record of the shadow, one by saasy's name or a
// Builder's, one with an answer beside a gate-again, one on a record that
// asked a question with no answer, and one after the Chief's veto are each
// refused, by the refusal's code, nothing taken.
func TestTheTakeAdmitsOnlyAContinuationTheCommandWouldWrite(t *testing.T) {
	testutil.RequireGit(t)
	SetShadowWaiting(waitsWhenBlocked)
	t.Cleanup(func() { SetShadowWaiting(nil) })
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	const realID, olderID, newerID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8600", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8601", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8602"
	for _, row := range []struct {
		name  string
		on    string
		c     ShadowContinuation
		newer func(r *RunRecord)
		veto  bool
		want  ContinueRefusal
	}{
		{"a record that does not wait", newerID, ShadowContinuation{As: ContinueReady, By: "architect"}, func(r *RunRecord) {
			r.Status, r.Failure = StatusFailed, &RunFailure{Stage: "session", Reason: "the vendor"}
		}, false, RefusedNotWaits},
		{"an older record", olderID, ShadowContinuation{As: ContinueReady, By: "architect"}, nil, false, RefusedNotNewest},
		{"saasy's name", newerID, ShadowContinuation{As: ContinueReady, By: "saasy"}, nil, false, RefusedAuthor},
		{"a Builder's name", newerID, ShadowContinuation{As: ContinueReady, By: BuilderAuthor("c")}, nil, false, RefusedAuthor},
		{"an answer beside a gate-again", newerID, ShadowContinuation{As: ContinueGateAgain, By: "architect", Answer: "an answer"}, nil, false, RefusedAnswerBeside},
		{"a question left with no answer", newerID, ShadowContinuation{As: ContinueReady, By: "architect"}, func(r *RunRecord) {
			r.Question = &RunQuestion{Statement: "EX-1", Text: "which form?"}
		}, false, RefusedAnswerMissing},
		{"the Chief's veto", newerID, ShadowContinuation{As: ContinueReady, By: "architect"}, nil, true, RefusedVetoed},
	} {
		remote := testutil.BareRemote(t)
		var warnDaemon, warnSession []string
		daemon := heldService(t, remote, "host-a", &warnDaemon)
		refresh(t, daemon)
		daemon.Builders = []string{"b", "c"}
		tk := mustCreate(t, daemon, Ticket{Title: "shadowed", Shadow: "c"})
		newer := &RunRecord{RunID: newerID, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptShadow, Status: StatusBlocked, StartedAt: start.Add(2 * time.Hour), SessionEnd: SessionDeclared,
			BuilderPart: BuilderPart{Builder: "c", ShadowOf: realID, Declared: "spec-question"}}
		if row.newer != nil {
			row.newer(newer)
		}
		for _, rec := range []*RunRecord{
			{RunID: realID, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, Status: StatusInReview, StartedAt: start, BuilderPart: BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}},
			{RunID: olderID, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptShadow, Status: StatusBlocked, StartedAt: start.Add(time.Hour), SessionEnd: SessionDeclared,
				BuilderPart: BuilderPart{Builder: "c", ShadowOf: realID, Declared: "cannot-complete"}},
			newer,
		} {
			if err := daemon.As(config.ActorSaasy, rec.RunID).WriteRun(t.Context(), rec); err != nil {
				t.Fatal(err)
			}
		}
		if row.veto {
			if _, err := daemon.Update(t.Context(), tk.ID, "the Chief's veto", func(x *Ticket) error { x.Shadow = ""; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		session := architectService(t, daemon, &warnSession)
		session.Builders = []string{"b", "c"}
		refresh(t, session)
		rec, err := session.Store.ReadRun(row.on)
		if err != nil {
			t.Fatal(err)
		}
		c := row.c
		c.At = start.Add(3 * time.Hour)
		rec.Continuation = &c
		raw, err := Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		commitInClone(t, session.Store.Dir, map[string]string{"runs/" + row.on + ".json": string(raw)}, "a continuation")
		_, err = daemon.TakeFrom(context.Background(), session.Store.Dir)
		var refused *TakeRefusedError
		if !errors.As(err, &refused) || refused.Continuation != row.want {
			t.Errorf("%s: %v", row.name, err)
		}
		if got, err := daemon.Store.ReadRun(row.on); err != nil || got.Continuation != nil {
			t.Errorf("%s: the records took it: %+v, %v", row.name, got, err)
		}
	}
}

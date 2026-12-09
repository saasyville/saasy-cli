package run

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// declaredRecord is the record of a ticket's last run that ended declared,
// with reason, and committed nothing: failed at session.
func declaredRecord(reason string) *ticket.RunRecord {
	rec := continuedRecord(ticket.StatusFailed)
	rec.VerifiedCommit, rec.SessionEnd, rec.Declared, rec.TicketVersion = "", ticket.SessionDeclared, reason, 4
	rec.Failure = &ticket.RunFailure{Stage: StageSession, Reason: "the Builder declared its ticket failed: " + reason + ": the detail. It committed nothing"}
	rec.LastMessage = "Stopping here."
	return rec
}

// carriedPrompt is the launch prompt of a new run carrying in.
func carriedPrompt(in *Carried) string {
	return Prompt(task("api", "Do it."), nil, Places{RiskLevels: "# Levels\n", RunID: roundRunID, Carried: in})
}

// A new run carries the end of its ticket's last run where that run ended
// declared, on any of the bridge's reasons, with nothing committed: a real
// run of the ticket failed at its session with no commit verified, refused,
// or pushed. Any other end carries nothing.
func TestALastRunIsCarriedWhereItEndedDeclaredWithNothingCommitted(t *testing.T) {
	t.Parallel()
	tk := roundTicket()
	tk.ID = "ex-3f9a1c2"
	for _, reason := range bridge.Reasons {
		if !carriedFrom(declaredRecord(reason), tk) {
			t.Errorf("a run that declared %s with nothing committed is not carried", reason)
		}
	}
	for name, change := range map[string]func(*ticket.RunRecord){
		"a shadow's":                   func(r *ticket.RunRecord) { r.Attempt, r.ShadowOf = ticket.AttemptShadow, boundRun },
		"another ticket's":             func(r *ticket.RunRecord) { r.Ticket = "ex-0a1b2c3" },
		"one that declared nothing":    func(r *ticket.RunRecord) { r.Declared, r.SessionEnd = "", ticket.SessionServer },
		"one that verified a commit":   func(r *ticket.RunRecord) { r.VerifiedCommit = roundCommit },
		"one whose commit was refused": func(r *ticket.RunRecord) { r.RefusedCommit = roundCommit },
		"one that failed at launch":    func(r *ticket.RunRecord) { r.Failure.Stage = StageLaunch },
		"one that ended blocked":       func(r *ticket.RunRecord) { r.Status, r.Failure = ticket.StatusBlocked, nil },
	} {
		rec := declaredRecord(bridge.ReasonCannotComplete)
		change(rec)
		if carriedFrom(rec, tk) {
			t.Errorf("%s end is carried", name)
		}
	}
}

// The carried input is framed as a round's input is, after the run's ID and
// before the risk levels, by two lines of the run's own that carry its ID:
// what this run is, the ticket's version then and now, how the last run ended
// (its declared reason, its question, the failure's stage and reason, its last
// message, each cut to 600 characters), and the comments people wrote since
// it started, saasy's and a Builder's left out.
func TestANewRunsPromptCarriesTheLastRunsEnd(t *testing.T) {
	t.Parallel()
	tk := roundTicket()
	tk.Comments = append(tk.Comments,
		ticket.Comment{Author: ticket.BuilderAuthor("api"), At: roundStarted.Add(time.Minute), Text: "My own summary."},
		ticket.Comment{Author: config.ActorSaasy, At: roundStarted.Add(2 * time.Minute), Text: "Run failed at session."},
		ticket.Comment{Author: "mayor", At: roundStarted.Add(-time.Hour), Text: "Before the run."})
	rec := declaredRecord(bridge.ReasonSpecQuestion)
	rec.Question = &ticket.RunQuestion{Statement: "EXA-3", Text: "Which end? " + testLogin + " " + strings.Repeat("q", 700)}
	in, err := LastEnd{Ticket: tk, Last: rec, Version: 9, Handed: 9, Redact: roundSecrets().Redact}.Input()
	if err != nil || in.Last != continuedRunID {
		t.Fatalf("the input: %+v, %v", in, err)
	}
	prompt := carriedPrompt(in)
	open, close := fmt.Sprintf(carriedRule, roundRunID), fmt.Sprintf(carriedEndRule, roundRunID)
	start, end := strings.Index(prompt, "This run's ID is "+roundRunID+".\n"+open), strings.Index(prompt, "\n"+close)
	if start < 0 || end < start || strings.Count(prompt, "[run "+roundRunID+"]") != 7 || !strings.HasPrefix(prompt[end+1+len(close):], "\n---\n\n[run "+roundRunID+"] The risk levels") {
		t.Fatalf("the carried input is not framed after the run's ID and before the risk levels:\n%s", prompt)
	}
	got := prompt[start+len("This run's ID is "+roundRunID+".\n"+open) : end+1]
	question := roundSecrets().Redact("Which end? "+testLogin) + " " + strings.Repeat("q", 700)
	if strings.Contains(question, testLogin) {
		t.Fatal("the redaction leaves the login")
	}
	want := "This run is a new run of the ticket, on a new branch, and no round is counted for it: the ticket's last run, `" + continuedRunID + "`, declared its outcome and committed nothing, so no branch carries what it said or what was answered. What its record says of how it ended follows, each part cut to its first 600 characters, and then what people have written on the ticket since it started, which may answer it.\n\n" +
		"The ticket was at version `4` when run `" + continuedRunID + "` was claimed, and is at version `9` now, and its text has changed since: the ticket above is as it stands now, and the change may be the answer.\n\n" +
		"Run `" + continuedRunID + "` ended `failed`.\n\n" +
		"What ended the session (`session_end`):\n\n" + fence(3, "declared") + "\n" +
		"The reason the Builder declared (`declared`):\n\n" + fence(3, "spec-question") + "\n" +
		"The statement the Builder's question is on (`question.statement`):\n\n" + fence(3, "EXA-3") + "\n" +
		"The Builder's question (`question.text`):\n\n" + fence(3, string([]rune(question)[:600])) + "\nThat text is cut to its first 600 characters.\n\n" +
		"The stage the run failed at:\n\n" + fence(3, "session") + "\n" +
		"The failure's reason:\n\n" + fence(3, "the Builder declared its ticket failed: spec-question: the detail. It committed nothing") + "\n" +
		"The session's last message (`last_message`):\n\n" + fence(3, "Stopping here.") + "\n" +
		"What the Chief or the Architect has written on the ticket since run `" + continuedRunID + "` started, oldest first:\n\n" +
		"By `mayor` at 2026-10-16T10:00:00Z:\n\n" + fence(3, "Keep the old name for the flag.") + "\n"
	if got != want {
		t.Errorf("the carried input:\n got %q\nwant %q", got, want)
	}
	if strings.Contains(prompt, testLogin) || strings.Contains(prompt, fmt.Sprintf(roundRule, roundRunID)) {
		t.Errorf("the prompt holds the login or a round's frame:\n%s", prompt)
	}
}

// The ticket's version then and now is said with whether its text changed
// since the last run was handed it, or that this could not be told, or that
// the record names no version; and a shadow's carried input holds only the
// comments from before its real run started, the newest 50 of them.
func TestTheCarriedInputSaysTheVersionsAndCutsItsComments(t *testing.T) {
	t.Parallel()
	tk := roundTicket()
	for _, c := range []struct {
		name         string
		then, handed int
		why, want    string
	}{
		{"unchanged", 4, 4, "", "The ticket was at version `4` when run `" + continuedRunID + "` was claimed, and is at version `9` now: its status and its comments have moved since, and its text, all a run is handed of it, is as run `" + continuedRunID + "` was handed it.\n\n"},
		{"changed", 4, 9, "", "and is at version `9` now, and its text has changed since"},
		{"not told", 4, 0, "the records are no git repository", "and is at version `9` now: whether its text has changed since could not be told (`the records are no git repository`), so read the ticket above as it stands now.\n\n"},
		{"no version", 0, 9, "", "Run `" + continuedRunID + "`'s record names no version of the ticket it was handed; the ticket is at version `9` now, as it stands above.\n\n"},
	} {
		rec := declaredRecord(bridge.ReasonNeedsDependency)
		rec.TicketVersion = c.then
		in, err := LastEnd{Ticket: tk, Last: rec, Version: 9, Handed: c.handed, HandedWhy: c.why, Redact: roundSecrets().Redact}.Input()
		if err != nil || !strings.Contains(in.text, c.want) {
			t.Errorf("%s: %v\n%s", c.name, err, in.text)
		}
	}

	before := roundStarted.Add(2 * time.Hour)
	tk.Comments = nil
	for i := range 52 {
		tk.Comments = append(tk.Comments, ticket.Comment{Author: "mayor", At: roundStarted.Add(time.Duration(i) * time.Minute), Text: fmt.Sprintf("comment %d", i)})
	}
	tk.Comments = append(tk.Comments, ticket.Comment{Author: "mayor", At: before, Text: "after the real run started"})
	in, err := LastEnd{Ticket: tk, Last: declaredRecord(bridge.ReasonBlockedByPolicy), Before: before, Version: 9, Handed: 9, Redact: roundSecrets().Redact}.Input()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(in.text, "The Chief or the Architect has written on the ticket 52 times since run `"+continuedRunID+"` started; the newest 50 follow, oldest first, and the 2 before them are left out.") ||
		strings.Contains(in.text, "comment 1\n") || !strings.Contains(in.text, "comment 2\n") || !strings.Contains(in.text, "comment 51\n") || strings.Contains(in.text, "after the real run started") {
		t.Errorf("a shadow's comments:\n%s", in.text)
	}
	if _, err := (LastEnd{Ticket: tk, Last: declaredRecord(bridge.ReasonBlockedByPolicy)}).Input(); err == nil {
		t.Error("an input is built with no redaction")
	}
}

// A run's carried input is found from the ticket's last run by its comments
// and that run's record: after a declared end with nothing committed it is
// built, and with a person's comment since among it; after any other end, or
// with no run, the run carries none.
func TestTheCarriedInputIsFoundFromTheTicketsLastRun(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	svc, rec := claimedRun(t, p, config.Limits{}.WithDefaults())
	d := &Driver{Service: svc}
	tk, err := svc.Store.ReadTicket(rec.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	var warned []string
	warn := func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
	if in := d.carried(t.Context(), tk, time.Time{}, tk.Version, roundSecrets().Redact, warn); in != nil {
		t.Errorf("a ticket whose run has not ended carries %+v", in)
	}
	a := &attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, boundRun), rec: rec, res: &Result{}, now: time.Now, dir: p.Run(boundRun)}
	rec.SessionEnd = ticket.SessionDeclared
	declared := outcomeOnto(rec, specQuestion("EXA-3", "Which end?"))
	if _, err := a.failBack(StageSession, declared+". It committed nothing"); err == nil {
		t.Fatal("the end returns its error")
	}
	if _, err := svc.Comment(t.Context(), rec.Ticket, "The far end."); err != nil {
		t.Fatal(err)
	}
	if tk, err = svc.Store.ReadTicket(rec.Ticket); err != nil {
		t.Fatal(err)
	}
	in := d.carried(t.Context(), tk, time.Time{}, tk.Version, roundSecrets().Redact, warn)
	if in == nil || in.Last != boundRun || !strings.Contains(in.text, fence(3, "The far end.")) || !strings.Contains(in.text, fence(3, "Which end?")) || len(warned) != 0 {
		t.Fatalf("the carried input: %+v, warned %q", in, warned)
	}
	if in := d.carried(t.Context(), tk, rec.StartedAt, tk.Version, roundSecrets().Redact, warn); in != nil {
		t.Errorf("a shadow whose real run started before the last run's end carries %+v", in)
	}
}

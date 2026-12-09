package run

import (
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// specQuestion is a spec-question on statement, as the bridge records it.
func specQuestion(statement, question string) *bridge.Outcome {
	return &bridge.Outcome{Status: ticket.StatusFailed, Reason: bridge.ReasonSpecQuestion, Statement: statement, Detail: question}
}

// The question the Builder asked goes onto the record beside the declared
// reason, its statement and its text, the text with the run's secrets taken
// out and cut at 2,000 runes, and the record then passes its schema; any
// other reason writes no question.
func TestASpecQuestionIsOnTheRecordAsData(t *testing.T) {
	t.Parallel()
	rec := &ticket.RunRecord{
		RunID: boundRun, Project: "proj", Ticket: "ex-3f9a1c2", BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}}, RunEntry: claude, Attempt: ticket.AttemptFirst,
		StartedAt: time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC), Machine: "host-a", SchemaVersion: ticket.SchemaVersion, Status: ticket.StatusInProgress, SessionEnd: ticket.SessionDeclared,
	}
	question := "It names " + testLogin + " and " + strings.Repeat("q", ticket.MaxQuestion)
	said := outcomeOnto(rec, specQuestion("EXA-3", question))
	if said != "the Builder declared its ticket failed: spec-question on EXA-3: "+question || rec.Declared != bridge.ReasonSpecQuestion {
		t.Errorf("the end's words: %q, declared %q", said, rec.Declared)
	}
	(&attempt{rec: rec, secrets: []held{{"the login token", runner.Secret(testLogin)}}}).scrub()
	if q := rec.Question; q == nil || q.Statement != "EXA-3" || strings.Contains(q.Text, testLogin) || !strings.HasPrefix(q.Text, "It names [the login token removed] and q") || len([]rune(q.Text)) != ticket.MaxQuestion {
		t.Errorf("the question on the record: %+v", rec.Question)
	}
	raw, err := ticket.Encode(rec)
	if err == nil {
		_, err = ticket.ValidateRunJSON(raw)
	}
	if err != nil {
		t.Errorf("the record with its question: %v", err)
	}
	other := &ticket.RunRecord{}
	if said := outcomeOnto(other, &bridge.Outcome{Status: ticket.StatusFailed, Reason: bridge.ReasonCannotComplete, Statement: "EXA-3", Detail: "split it"}); other.Question != nil || said != "the Builder declared its ticket failed: cannot-complete: split it" {
		t.Errorf("another reason: %q, %+v", said, other.Question)
	}
}

// A spec-question's stop with commits ends blocked, its comment naming the
// statement, the question, the two ways to answer it, and the move to ready;
// with none it fails at session with the same words, and FailDead's comment
// from this machine's copy says them too. Each waits: the judgement holds
// every declared reason, and tries none again.
func TestASpecQuestionsEndNamesTheStatementTheQuestionAndTheWaysToAnswer(t *testing.T) {
	t.Parallel()
	const question = "Which of the two ends does it mean?"
	ways := func(id string) []string {
		return []string{"spec-question on EXA-3: " + question, "a comment on this ticket, or the ticket's spec change changed with the Chief's yes", "`saasy ticket update " + id + " --status ready`"}
	}
	holds := func(what, text string, want []string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s does not say %q:\n%s", what, w, text)
			}
		}
	}

	svc, a, p := blockedAt(t)
	a.rec.SessionEnd = ticket.SessionDeclared
	declared := outcomeOnto(a.rec, specQuestion("EXA-3", question))
	if _, err := a.block(ownWords(ticket.SessionDeclared, ""), declared, ""); err == nil {
		t.Fatal("a blocked end returns its error")
	}
	got, err := svc.Store.ReadTicket(a.rec.Ticket)
	if err != nil || got.Status != ticket.StatusBlocked {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	holds("the blocked comment", got.Comments[len(got.Comments)-1].Text, ways(got.ID))
	if j := Judge(a.rec); j.Verdict != VerdictWait {
		t.Errorf("the blocked end is judged %+v", j)
	}

	svc, _, p = blockedAt(t)
	copy, err := Kept(p, boundRun)
	if err != nil {
		t.Fatal(err)
	}
	copy.Status, copy.SessionEnd = ticket.StatusBlocked, ticket.SessionDeclared
	outcomeOnto(copy, specQuestion("EXA-3", question))
	moved, _, err := FailDead(t.Context(), svc, copy, reasonGoneForTest, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	holds("the dead run's blocked comment", moved.Comments[len(moved.Comments)-1].Text, ways(moved.ID))

	p = config.Paths{Root: t.TempDir()}
	svc, rec := claimedRun(t, p, config.Limits{}.WithDefaults())
	a = &attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, boundRun), rec: rec, res: &Result{}, now: time.Now, dir: p.Run(boundRun)}
	rec.SessionEnd = ticket.SessionDeclared
	declared = outcomeOnto(rec, specQuestion("EXA-3", question))
	if _, err := a.failBack(StageSession, declared+". It committed nothing: the branch has no commits"); err == nil {
		t.Fatal("a failed end returns its error")
	}
	got, _ = svc.Store.ReadTicket(rec.Ticket)
	if got.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageSession {
		t.Fatalf("the end with nothing committed: %s, %+v", got.Status, rec.Failure)
	}
	holds("the failure's comment", got.Comments[len(got.Comments)-1].Text, ways(got.ID))
	if j := Judge(rec); j.Verdict != VerdictWait {
		t.Errorf("the failed end is judged %+v", j)
	}
}

// The one line said on an open pull request of a spec-question's push names
// its statement where it is a statement's ID or a candidate's, and never its
// question, nor an old spec's heading, which the session wrote.
func TestTheLineOnAPullRequestNamesAQuestionsStatementAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ statement, want string }{
		{"EXA-3", "the Builder declared its ticket failed (spec-question on EXA-3)"},
		{"EXA-candidate-2", "the Builder declared its ticket failed (spec-question on EXA-candidate-2)"},
		{"Steps: see https://example.invalid", "the Builder declared its ticket failed (spec-question)"},
	} {
		rec := &ticket.RunRecord{SessionEnd: ticket.SessionDeclared, BuilderPart: ticket.BuilderPart{Declared: bridge.ReasonSpecQuestion, Question: &ticket.RunQuestion{Statement: c.statement, Text: "see https://example.invalid @someone"}}}
		if got := unjudgedWhy(rec); got != c.want {
			t.Errorf("%s: %q, want %q", c.statement, got, c.want)
		}
	}
}

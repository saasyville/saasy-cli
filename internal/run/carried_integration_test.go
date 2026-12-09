//go:build integration

package run

import (
	"fmt"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// declaring is a session that comments on its ticket, then declares reason
// with a detail, and a statement where it is a spec-question; commit, where
// set, commits a file first.
func declaring(t *testing.T, reason string, commit bool) func(runner.RunSpec) {
	return func(spec runner.RunSpec) {
		if commit {
			builderCommit(t, spec, "half.txt", "half of it\n")
		}
		if a := bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": "The Builder's own summary."}); a.Error != "" {
			t.Fatalf("the summary comment was refused: %s", a.Error)
		}
		args := map[string]string{"status": "failed", "reason": reason, "detail": "Which of the two ends does it mean?"}
		if reason == bridge.ReasonSpecQuestion {
			args["statement"] = "EXA-3"
		}
		if a := bridgeCall(t, spec, bridge.ToolTicketUpdate, args); a.Error != "" {
			t.Fatalf("the declared outcome was refused: %s", a.Error)
		}
	}
}

// A new run of a ticket with no branch at origin, whose last run ended
// declared with nothing committed, for each of the bridge's reasons, carries
// that run's end, the comments people wrote since it started (the Builder's
// and saasy's left out), and the ticket's version then and now with whether
// its text changed, after the ticket and framed with the run's ID; it is a
// new run on a new branch, and no round is counted for it. A spec-question's
// record holds its question, and saasy's comment says how to answer it. A new
// run after a last run that ended otherwise has the prompt it had.
func TestANewRunCarriesTheLastDeclaredRunsEnd(t *testing.T) {
	t.Parallel()
	for _, reason := range bridge.Reasons {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			s.session.work = declaring(t, reason, false)
			first, err := s.driver.Run(t.Context(), tk.ID)
			rec := s.record(first.RunID)
			if err == nil || first.Failure == nil || first.Failure.Stage != StageSession || rec.Declared != reason || rec.VerifiedCommit != "" || s.onRemote(first.Branch) {
				t.Fatalf("the declared run should fail at its session with nothing committed: %+v, %v; its record %+v", first, err, rec)
			}
			if j := Judge(rec); j.Verdict != VerdictWait {
				t.Errorf("the declared end is judged %+v", j)
			}
			asked := reason == bridge.ReasonSpecQuestion
			if (rec.Question != nil) != asked || asked && (rec.Question.Statement != "EXA-3" || rec.Question.Text != "Which of the two ends does it mean?") {
				t.Errorf("the record's question: %+v", rec.Question)
			}
			if said := commented(s.read(tk.ID), "a comment on this ticket, or the ticket's spec change changed with the Chief's yes; then `saasy ticket update "+tk.ID+" --status ready`"); said != asked {
				t.Errorf("saasy's comment says how to answer: %v", said)
			}
			if _, err := s.svc.Comment(t.Context(), tk.ID, "The far end, the one the run reaches last."); err != nil {
				t.Fatal(err)
			}
			if asked {
				s.set(tk.ID, func(x *ticket.Ticket) { x.Body += "\nThe far end is meant.\n" })
			}
			s.ready(tk.ID)
			now := s.read(tk.ID).Version
			s.session.work = goodWork(t)
			second, err := s.driver.Run(t.Context(), tk.ID)
			if err != nil || second.Status != ticket.StatusInReview || second.Attempt == ticket.AttemptRound || second.Round != first.Round || second.Branch == "" {
				t.Fatalf("the next run should be a new run in the same round: %+v, %v", second, err)
			}
			prompt := s.session.spec.Prompt
			open, close := fmt.Sprintf(carriedRule, second.RunID), fmt.Sprintf(carriedEndRule, second.RunID)
			start, end := strings.Index(prompt, open), strings.Index(prompt, close)
			if start < 0 || end < start || strings.Index(prompt, fmt.Sprintf(promptRule, second.RunID)) > start {
				t.Fatalf("the prompt does not carry the last run's end after the ticket:\n%s", prompt)
			}
			block := prompt[start:end]
			changed := "is as run `" + first.RunID + "` was handed it."
			if asked {
				changed = "and its text has changed since"
			}
			for _, want := range []string{
				"the ticket's last run, `" + first.RunID + "`, declared its outcome and committed nothing",
				fmt.Sprintf("The ticket was at version `%d` when run `%s` was claimed, and is at version `%d` now", rec.TicketVersion, first.RunID, now),
				changed,
				"The reason the Builder declared (`declared`):\n\n```text\n" + reason + "\n```",
				"The stage the run failed at:\n\n```text\nsession\n```",
				"```text\nThe far end, the one the run reaches last.\n```",
			} {
				if !strings.Contains(block, want) {
					t.Errorf("the carried input lacks %q:\n%s", want, block)
				}
			}
			for _, left := range []string{"The Builder's own summary.", "failed at session on"} {
				if strings.Contains(block, left) {
					t.Errorf("the carried input holds %q:\n%s", left, block)
				}
			}
			if strings.Contains(prompt, fmt.Sprintf(roundRule, second.RunID)) {
				t.Errorf("the new run's prompt holds a round's input:\n%s", prompt)
			}
		})
	}
	t.Run("a last run that ended otherwise", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.session.work = nil
		if first, err := s.driver.Run(t.Context(), tk.ID); err == nil || first.Failure == nil || first.Failure.Stage != StageCollect {
			t.Fatalf("a session that committed nothing should fail at collect: %+v, %v", first, err)
		}
		s.ready(tk.ID)
		s.session.work = goodWork(t)
		second, err := s.driver.Run(t.Context(), tk.ID)
		if err != nil || strings.Contains(s.session.spec.Prompt, "[run "+second.RunID+"] The last run's end follows") {
			t.Errorf("a new run after an end that was not declared: %v\n%s", err, s.session.spec.Prompt)
		}
	})
}

// A spec-question with commits ends blocked, pushed, its record holding the
// question and its comment saying how to answer it; a person's ready then
// continues the branch as before, a round whose input holds the question,
// and no carried input.
func TestASpecQuestionWithCommitsIsContinuedFromItsBranch(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, nil, "")
	tk := s.ticket(goodBody)
	s.session.work = declaring(t, bridge.ReasonSpecQuestion, true)
	first, err := s.driver.Run(t.Context(), tk.ID)
	rec := s.record(first.RunID)
	if err == nil || first.Status != ticket.StatusBlocked || !s.onRemote(first.Branch) || rec.Question == nil || rec.Question.Statement != "EXA-3" {
		t.Fatalf("the question with commits should end blocked, pushed: %+v, %v; its record %+v", first, err, rec)
	}
	if !commented(s.read(tk.ID), "The Builder's question on EXA-3 waits for a person's answer") {
		t.Errorf("saasy's comment: %+v", s.read(tk.ID).Comments)
	}
	s.ready(tk.ID)
	s.session.work = goodWork(t)
	round, err := s.driver.Run(t.Context(), tk.ID)
	prompt := s.session.spec.Prompt
	if err != nil || round.Attempt != ticket.AttemptRound || !strings.Contains(prompt, fmt.Sprintf(roundRule, round.RunID)) || strings.Contains(prompt, "The last run's end follows") ||
		!strings.Contains(prompt, "The Builder's question (`question.text`):\n\n```text\nWhich of the two ends does it mean?\n```") {
		t.Errorf("the round after the question: %+v, %v\n%s", round, err, prompt)
	}
}

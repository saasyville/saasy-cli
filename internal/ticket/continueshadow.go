package ticket

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

const (
	// CodeWayUnknown is of a way asked that is neither a ready nor a gate-again.
	CodeWayUnknown          cli.ErrorCode = "continuation-way-unknown"
	CodeAnswerWithGateAgain cli.ErrorCode = "answer-with-gate-again"
	// CodeAnswerNotText is of an answer that is no UTF-8, or that holds a
	// control character but a line break or a tab.
	CodeAnswerNotText cli.ErrorCode = "answer-not-text"
	CodeAnswerTooLong cli.ErrorCode = "answer-too-long"
	// CodeAnswerMissing is of a run that ended on a question, continued as a
	// ready.
	CodeAnswerMissing cli.ErrorCode = "answer-missing"
	// CodeAuthorRefused is of a continuation written as saasy or a Builder.
	CodeAuthorRefused cli.ErrorCode = "continuation-author-refused"
	CodeNotATask      cli.ErrorCode = "ticket-not-a-task"
	// CodeShadowNotMarked is of a mark that is empty: one never given and one
	// taken off are not told apart, so it says nothing of a veto.
	CodeShadowNotMarked cli.ErrorCode = "shadow-not-marked"
	// CodeShadowPullSettled is of a shadow whose ticket's real pull request
	// has merged or is closed.
	CodeShadowPullSettled cli.ErrorCode = "shadow-pull-request-settled"
	CodeShadowNeverRan    cli.ErrorCode = "shadow-never-ran"
	// CodeRunNotMarkedShadow is of a run that is no shadow of the ticket by the
	// Builder its mark names.
	CodeRunNotMarkedShadow cli.ErrorCode = "run-not-of-marked-shadow"
	CodeShadowContinued    cli.ErrorCode = "shadow-already-continued"
	CodeShadowRunNotNewest cli.ErrorCode = "shadow-run-not-newest"
	// CodeShadowNotWaiting is of a shadow that is owed its next run with no
	// continuation, and is neither going nor done.
	CodeShadowNotWaiting cli.ErrorCode = "shadow-not-waiting"
)

// ShadowWait is the retry table's word on a ticket's shadow, for its
// continuation as one way: whether its newest record waits to be continued
// so, why not where it does not, with the Code of that cause, and that record;
// and Again, where that record was continued already in a way that cannot run
// on this machine (a gate-again of a commit in another machine's clone), so
// that it may be continued again. Way is what to do about Why, where Why ends
// in it after a colon, or "".
type ShadowWait struct {
	Waits    bool
	Code     cli.ErrorCode
	Why, Way string
	Last     *RunRecord
	Again    bool
}

// shadowWaiting is the retry table's word on ticket t's shadow among runs,
// its records real and shadow, for a continuation as as on machine, which
// package run gives and ticket does not import: planted by main
// (SetShadowWaiting), as the views' retry table is (SetNoResult).
var shadowWaiting func(t *Ticket, runs []*RunRecord, machine string, as ContinueAs) ShadowWait

// SetShadowWaiting is called once from main wiring, and by a test that
// continues a shadow.
func SetShadowWaiting(fn func(t *Ticket, runs []*RunRecord, machine string, as ContinueAs) ShadowWait) {
	shadowWaiting = fn
}

// ContinueRefusal is why a shadow's continuation is not written, or not
// taken from a session's clone (ContinueRefusedError.Code).
type ContinueRefusal string

// The refusals of a shadow's continuation, the command's and the take's alike
// (continuable), each said by its own words (ContinueRefusedError.said).
const (
	RefusedNoTask        ContinueRefusal = "no-task"
	RefusedVetoed        ContinueRefusal = "vetoed"
	RefusedSettled       ContinueRefusal = "settled"
	RefusedNoRun         ContinueRefusal = "no-run"
	RefusedNotMarked     ContinueRefusal = "not-marked"
	RefusedNotNewest     ContinueRefusal = "not-newest"
	RefusedNotWaits      ContinueRefusal = "not-waiting"
	RefusedContinued     ContinueRefusal = "continued"
	RefusedWay           ContinueRefusal = "way"
	RefusedAnswerBeside  ContinueRefusal = "answer-beside-gate-again"
	RefusedAnswerText    ContinueRefusal = "answer-not-text"
	RefusedAnswerLong    ContinueRefusal = "answer-too-long"
	RefusedAnswerMissing ContinueRefusal = "answer-missing"
	RefusedAuthor        ContinueRefusal = "author"
)

// ContinueRefusedError is a refused continuation of a ticket's shadow: its
// Code, and the facts its words are built from, each where its code names it:
// the ticket, its type, and the Builder its mark names; the run refused, and
// the newest record where it is not that one; the way asked and the way the
// run was continued already; the author; the answer's length; the statement
// a question was asked on; and why the retry table says it does not wait, with
// the way on that ends it and Cause, the code of that why (ShadowWait).
type ContinueRefusedError struct {
	Code                       ContinueRefusal
	Ticket, Type, Builder, Run string
	Newest, As, By, Statement  string
	Length                     int
	Why, Way                   string
	Cause                      cli.ErrorCode
}

func (e *ContinueRefusedError) Error() string { return e.said().Error() }

func (e *ContinueRefusedError) Values() cli.ErrorValues { return e.said().Values() }

// said is the refusal's words and its error code, built here alone, one case
// for each Code.
func (e *ContinueRefusedError) said() *cli.CodedError {
	says := func(code cli.ErrorCode, format string, args ...any) *cli.CodedError {
		return &cli.CodedError{Code: code, Err: fmt.Errorf(format, args...)}
	}
	switch e.Code {
	case RefusedWay:
		return says(CodeWayUnknown, "a shadow is continued as %s or as %s, not as %q", ContinueReady, ContinueGateAgain, printableName(e.As))
	case RefusedAnswerBeside:
		return cli.WithHint(CodeAnswerWithGateAgain, errors.New("a gate-again judges the shadow's verified commit with no session, so no answer reaches it"), ": ", fmt.Sprintf("continue it as a %s to hand it an answer", ContinueReady))
	case RefusedAnswerText:
		return says(CodeAnswerNotText, "the answer is not UTF-8 text, or holds a control character but a line break or a tab")
	case RefusedAnswerLong:
		return says(CodeAnswerTooLong, "the answer is %d characters, past the %d a shadow's next run is given of it", e.Length, MaxAnswer)
	case RefusedAuthor:
		return says(CodeAuthorRefused, "a continuation is written by the Architect or a person, and %q is saasy's or a Builder's name", printableName(e.By))
	case RefusedNoTask:
		return says(CodeNotATask, "ticket %s is a %s, and only a task's shadow runs", e.Ticket, e.Type)
	case RefusedVetoed:
		return says(CodeShadowNotMarked, "ticket %s is marked for no shadow: the Chief's veto (--no-shadow) ends its shadow's continuations, and a shadow is continued only while its mark stands", e.Ticket)
	case RefusedSettled:
		return says(CodeShadowPullSettled, "ticket %s's real pull request has merged or is closed, which ends its shadow's continuations", e.Ticket)
	case RefusedNoRun:
		return says(CodeShadowNeverRan, "ticket %s's shadow by %s has not run, so there is no end of it to continue", e.Ticket, e.Builder)
	case RefusedNotMarked:
		return says(CodeRunNotMarkedShadow, "run %s is no shadow of ticket %s by %s, the Builder its mark names", e.Run, e.Ticket, e.Builder)
	case RefusedContinued:
		return says(CodeShadowContinued, "ticket %s's shadow run %s was continued already, as a %s", e.Ticket, e.Run, e.As)
	case RefusedNotNewest:
		return says(CodeShadowRunNotNewest, "run %s is not the newest record of ticket %s's shadow by %s, which is %s", e.Run, e.Ticket, e.Builder, e.Newest)
	case RefusedNotWaits:
		return cli.HintAtEnd(cmp.Or(e.Cause, CodeShadowNotWaiting), fmt.Sprintf("ticket %s's shadow by %s is not continued: %s", e.Ticket, e.Builder, e.Why), ": ", e.Way)
	case RefusedAnswerMissing:
		return cli.WithHint(CodeAnswerMissing, fmt.Errorf("ticket %s's shadow run %s ended on a question on %s, and a ready continues it with an answer", e.Ticket, e.Run, printableName(e.Statement)), ": ", "give one with --answer")
	}
	return says("", "ticket %s's shadow is not continued (%s)", e.Ticket, e.Code)
}

// Visible reports whether s holds a character a reader sees: an answer of
// spaces, or of characters that draw nothing (cli.Unseen), which the launch
// is handed as spaces, holds none.
func Visible(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsSpace(r) && !cli.Unseen(r) })
}

// continuable says why continuation c, on rec, a shadow record of ticket t,
// runs being the ticket's records real and shadow as the records hold them
// before it, is not one to write, or nil: the one check of `saasy ticket
// continue-shadow` and of the take of a session's clone that holds one
// (takenContinuation). A continuation is written only on a task whose mark
// stands (the Chief's veto, --no-shadow, ends its shadow's continuations),
// whose real pull request has not settled (RealPullSettled), on the newest
// record of the Builder its mark names (MarkedShadows), which holds none yet,
// or holds one that cannot run here (ShadowWait.Again), and waits to be
// continued so by the retry table (shadowWaiting), a gate-again only where it
// would take that record's run up on this machine; as ContinueReady or
// ContinueGateAgain, by the Architect or a person, never saasy or a Builder
// (DaemonsName); and with an answer that is UTF-8 text with no control
// character but a line break or a tab, at most MaxAnswer characters, none
// beside a gate-again, which has no session to hand it to, and one a reader
// sees (Visible), as the launch is handed it, where a ready continues an end
// that asked a question.
func (s *Service) continuable(t *Ticket, runs []*RunRecord, rec *RunRecord, c ShadowContinuation) error {
	e := &ContinueRefusedError{Ticket: t.ID, Type: t.Type, Builder: t.Shadow, As: string(c.As), By: c.By}
	refuse := func(code ContinueRefusal) error {
		e.Code = code
		return e
	}
	if rec != nil {
		e.Run = rec.RunID
	}
	answer := c.Answer
	switch {
	case shadowWaiting == nil:
		return errors.New("this saasy has no retry table planted (ticket.SetShadowWaiting, which main wires to run.ShadowWaiting), so whether a shadow waits cannot be told")
	case c.As != ContinueReady && c.As != ContinueGateAgain:
		return refuse(RefusedWay)
	case c.As == ContinueGateAgain && answer != "":
		return refuse(RefusedAnswerBeside)
	case !utf8.ValidString(answer) || strings.ContainsFunc(answer, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }):
		return refuse(RefusedAnswerText)
	case utf8.RuneCountInString(answer) > MaxAnswer:
		e.Length = utf8.RuneCountInString(answer)
		return refuse(RefusedAnswerLong)
	case strings.TrimSpace(c.By) == "" || DaemonsName(c.By):
		return refuse(RefusedAuthor)
	case t.Type != TypeTask:
		return refuse(RefusedNoTask)
	case t.Shadow == "":
		return refuse(RefusedVetoed)
	case RealPullSettled(t, runs):
		return refuse(RefusedSettled)
	case rec == nil:
		return refuse(RefusedNoRun)
	case rec.Builder != t.Shadow || !rec.IsShadow() || rec.Ticket != t.ID:
		return refuse(RefusedNotMarked)
	}
	wait := shadowWaiting(t, runs, s.Machine, c.As)
	switch {
	case rec.Continuation != nil && !wait.Again:
		e.As = string(rec.Continuation.As)
		return refuse(RefusedContinued)
	case wait.Last == nil || wait.Last.RunID != rec.RunID:
		e.Newest = "none"
		if wait.Last != nil {
			e.Newest = wait.Last.RunID
		}
		return refuse(RefusedNotNewest)
	case !wait.Waits:
		e.Why, e.Way, e.Cause = wait.Why, wait.Way, wait.Code
		return refuse(RefusedNotWaits)
	case c.As == ContinueReady && rec.Question != nil && !Visible(answer):
		e.Statement = rec.Question.Statement
		return refuse(RefusedAnswerMissing)
	}
	return nil
}

// printableName is a name a refusal says, one printable line of at most 80
// characters.
func printableName(s string) string { return vcs.Printable(s, 80) }

// NewestRecord is the newest of recs, the one started last, the greater run
// ID of two that started at once; nil for none.
func NewestRecord(recs []*RunRecord) *RunRecord {
	if len(recs) == 0 {
		return nil
	}
	return slices.MaxFunc(recs, func(a, b *RunRecord) int {
		if c := a.StartedAt.Compare(b.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(a.RunID, b.RunID)
	})
}

// ContinueShadow writes the continuation of ticket ref's shadow, as as,
// ContinueReady or ContinueGateAgain, with answer, on the newest record of
// its shadow by the Builder its mark names, which must wait to be continued
// (continuable): the shadow's next run is owed from it, as a person's ready or
// gate-again owes a real run's. It is written under the records lock, on the
// shadow's own record and never on the ticket, whose version, status,
// retries, and round's runs stay as they are, and committed as a run's record
// is. It is refused, with nothing written, for a ticket in conflict and for
// what continuable refuses.
func (s *Service) ContinueShadow(ctx context.Context, ref string, as ContinueAs, answer string) (*RunRecord, error) {
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := s.pullLocked(ctx); err != nil {
		return nil, err
	}
	entry, err := s.Get(ref)
	if err != nil {
		return nil, refused(err)
	}
	t := entry.Ticket
	if entry.Conflict {
		return nil, &RefusedError{Err: &ErrConflict{ID: t.ID}}
	}
	runs := append(s.Store.RunsOf(t.ID), s.Store.ShadowsOf(t.ID)...)
	c := ShadowContinuation{As: as, At: s.now(), By: s.Actor, Answer: answer}
	last := NewestRecord(MarkedShadows(t, runs))
	if err := s.continuable(t, runs, last, c); err != nil {
		var refusal *ContinueRefusedError
		if errors.As(err, &refusal) {
			return nil, &RefusedError{Err: err}
		}
		return nil, err
	}
	path := s.Store.RunPath(last.RunID)
	was, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	rec := *last
	rec.Continuation = &c
	rec.SchemaVersion = SchemaVersion
	if err := s.Store.WriteRun(&rec); err != nil {
		return nil, refused(err)
	}
	undo := func() error {
		if err := writeAtomic(path, was); err != nil {
			return err
		}
		return s.Index.UpsertRun(last)
	}
	if err := s.Index.UpsertRun(&rec); err != nil {
		return nil, s.putBack(err, "the shadow's record", "the shadow's record is as it was", undo)
	}
	msg := fmt.Sprintf("shadow run %s: ticket %s continued as a %s", rec.RunID, t.ID, as)
	if err := s.commitOrUndo(ctx, msg, "the shadow's record", "the shadow's record is as it was", undo, path); err != nil {
		return nil, err
	}
	return &rec, nil
}

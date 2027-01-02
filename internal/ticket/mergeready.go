package ticket

// This file is the Architect's word that a task's pull request is ready to
// merge: its form, its command with every word that prints, and the daemon's
// record of what became of it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The codes of a word refused, each of one cause.
const (
	CodeNotInReview      cli.ErrorCode = "ticket-not-in-review"
	CodeNeverRun         cli.ErrorCode = "ticket-never-run"
	CodeLatestRunInDoubt cli.ErrorCode = "latest-run-in-doubt"
	CodeLatestRunUnread  cli.ErrorCode = "latest-run-unreadable"
	CodeRunWithoutPull   cli.ErrorCode = "run-without-pull-request"
	CodeRunWithoutCommit cli.ErrorCode = "run-without-verified-commit"
	CodeGateNotPassed    cli.ErrorCode = "run-gate-not-passed"
	CodeRequestWaiting   cli.ErrorCode = "request-for-changes-waiting"
	CodeRequestPosting   cli.ErrorCode = "request-for-changes-posting"
	CodeRequestLeft      cli.ErrorCode = "request-for-changes-left"
	CodeWordMissing      cli.ErrorCode = "merge-word-missing"
)

const wordIDLead = "mr-"

var wordIDRe = regexp.MustCompile(`^` + wordIDLead + `[0-9a-f]{16}$`)

// MergeReady is said of Commit, the verified commit of the ticket's latest
// run when it was said, in the ticket's round then. Request is the ID of the
// request for changes that the ticket held then, "" for none: whoever said the
// word had seen that one and no later one.
type MergeReady struct {
	ID      string `json:"id"`
	Commit  string `json:"commit"`
	Round   int    `json:"round"`
	Request string `json:"request,omitempty"`
}

// MergeAsk is of the word with its ID and its Commit, which may no longer be
// the ticket's (Ticket.AskOfWord). Login and AskedAt are of who was asked
// last, and stay when the word goes stale and Waits says so. AskedAt is by the
// code host's clock, as the time of an approval is, so that the two can be
// compared. Title is the pull request's as it stood then, which the merge has:
// one line, its secrets out, of at most MaxAskTitle characters, and "" on an
// ask that was written before titles were kept.
type MergeAsk struct {
	ID      string    `json:"id"`
	Commit  string    `json:"commit"`
	Login   string    `json:"login,omitempty"`
	AskedAt time.Time `json:"asked_at,omitzero"`
	Title   string    `json:"title,omitempty"`
	Waits   MergeWait `json:"waits,omitempty"`
}

// MaxAskTitle is the most characters of a pull request's title that an ask
// keeps, GitHub's own limit for one.
const MaxAskTitle = 256

// MergeWait is what keeps a word from being asked or merged by, or that
// nothing does.
type MergeWait string

// MayAsk, AskedAlready, and MayMerge are no reason to wait, so no ticket holds
// them. AskedAlready says nothing of whether the pull request may be merged.
const (
	MayAsk       MergeWait = "may-ask"
	AskedAlready MergeWait = "asked-already"
	MayMerge     MergeWait = "may-merge"

	// A stale word, whether or not somebody was asked by it.
	WaitAnotherRound   MergeWait = "another-round"
	WaitAnotherCommit  MergeWait = "another-verified-commit"
	WaitAnotherHead    MergeWait = "another-head"
	WaitAnotherRequest MergeWait = "another-request"

	// Before the ask and before the merge alike.
	WaitProjectPaused    MergeWait = "project-paused"
	WaitBuilderPaused    MergeWait = "builder-paused"
	WaitGateNotPassed    MergeWait = "gate-not-passed"
	WaitRequestNotPosted MergeWait = "request-not-posted"
	WaitNoApprover       MergeWait = "no-approver"
	WaitTokenMode        MergeWait = "token-mode"

	// Before the ask.
	WaitHostRefused   MergeWait = "host-refused"
	WaitHostRateLimit MergeWait = "host-rate-limit"
	WaitHostNoAnswer  MergeWait = "host-no-answer"

	// Once an approval is there.
	WaitEarlyApproval  MergeWait = "approval-before-ask"
	WaitOtherApproval  MergeWait = "approval-of-another-commit"
	WaitAnotherBase    MergeWait = "another-base"
	WaitDraft          MergeWait = "draft"
	WaitNoRule         MergeWait = "no-approval-rule"
	WaitRuleNotKnown   MergeWait = "approval-rule-not-known"
	WaitMainMoved      MergeWait = "main-moved"
	WaitNotTaken       MergeWait = "architect-records-not-taken"
	WaitMergeRefused   MergeWait = "merge-refused"
	WaitMergeRateLimit MergeWait = "merge-rate-limit"
	WaitMergeNoAnswer  MergeWait = "merge-no-answer"
)

// mergeWaits are the kinds a ticket may hold, as its schema lists them.
var mergeWaits = []MergeWait{
	WaitAnotherRound, WaitAnotherCommit, WaitAnotherHead, WaitProjectPaused, WaitBuilderPaused, WaitGateNotPassed,
	WaitRequestNotPosted, WaitNoApprover, WaitTokenMode, WaitHostRefused, WaitHostRateLimit, WaitHostNoAnswer,
	WaitAnotherRequest, WaitEarlyApproval, WaitOtherApproval, WaitAnotherBase, WaitDraft, WaitNoRule, WaitRuleNotKnown,
	WaitMainMoved, WaitMergeRefused, WaitMergeRateLimit, WaitMergeNoAnswer, WaitNotTaken,
}

func (t *Ticket) checkMergeReady() error {
	if (t.MergeReady != nil || t.MergeAsk != nil) && t.Type != TypeTask {
		return fmt.Errorf("ticket %s: merge_ready and merge_ask are of a run's pull request, and only a task is run; a %s has none", t.ID, t.Type)
	}
	if r := t.MergeReady; r != nil && (!wordIDRe.MatchString(r.ID) || !commitRe.MatchString(r.Commit) || r.Round < 1 || r.Request != "" && !requestIDRe.MatchString(r.Request)) {
		return fmt.Errorf("ticket %s: merge_ready holds its ID, %s and 16 lowercase hex digits, the commit's ID it was said of, its round, 1 or above, and the ID of the request for changes the ticket held then, where it held one", t.ID, wordIDLead)
	}
	a := t.MergeAsk
	if a == nil {
		return nil
	}
	if !wordIDRe.MatchString(a.ID) || !commitRe.MatchString(a.Commit) {
		return fmt.Errorf("ticket %s: merge_ask holds the ID of the word it is of, %s and 16 lowercase hex digits, and the ID of that word's commit", t.ID, wordIDLead)
	}
	asked := a.Login != "" || !a.AskedAt.IsZero()
	if asked && (!config.IsPersonsLogin(a.Login) || a.AskedAt.IsZero()) {
		return fmt.Errorf("ticket %s: merge_ask holds the login of the person asked and when they were asked (asked_at) together, or neither", t.ID)
	}
	if a.Title != "" && (!asked || a.Title != line(a.Title) || utf8.RuneCountInString(a.Title) > MaxAskTitle) {
		return fmt.Errorf("ticket %s: merge_ask holds the pull request's title (title) as it stood when somebody was asked, in one line of at most %d characters, and only where somebody was", t.ID, MaxAskTitle)
	}
	if !asked && a.Waits == "" || a.Waits != "" && !slices.Contains(mergeWaits, a.Waits) {
		return fmt.Errorf("ticket %s: merge_ask holds who was asked, or why the word waits (waits), one of %q, or both", t.ID, mergeWaits)
	}
	return nil
}

// AskOfWord is the merge_ask of the word that the ticket holds: a new one,
// with nothing said and nobody asked yet, where merge_ask is of another word
// or of another commit, and an empty one where the ticket holds no word.
func (t *Ticket) AskOfWord() MergeAsk {
	r, a := t.MergeReady, t.MergeAsk
	if r == nil {
		return MergeAsk{}
	}
	if a != nil && a.ID == r.ID && a.Commit == r.Commit {
		return *a
	}
	return MergeAsk{ID: r.ID, Commit: r.Commit}
}

// SayReadyToMerge writes a new word in place of any earlier one.
func (s *Service) SayReadyToMerge(ctx context.Context, ref string) (*Ticket, error) {
	return s.Update(ctx, ref, "ready to merge", func(t *Ticket) error {
		if err := wordTaken(t); err != nil {
			return err
		}
		rec, err := s.runToMerge(t)
		if err != nil {
			return err
		}
		if err := requestAnswered(t, rec.VerifiedCommit); err != nil {
			return err
		}
		id, err := randomID(wordIDLead)
		if err != nil {
			return err
		}
		t.MergeReady = &MergeReady{ID: id, Commit: rec.VerifiedCommit, Round: t.Round()}
		if t.ReviewRequest != nil {
			t.MergeReady.Request = t.ReviewRequest.ID
		}
		return nil
	})
}

// TakeBackReadyToMerge takes the ticket's word away and returns its ID. Whom
// the daemon asked by it stays on the ticket, and on the code host.
func (s *Service) TakeBackReadyToMerge(ctx context.Context, ref string) (t *Ticket, word string, err error) {
	t, err = s.Update(ctx, ref, "no longer ready to merge", func(t *Ticket) error {
		if err := wordTaken(t); err != nil {
			return err
		}
		if t.MergeReady == nil {
			return refuseWord(CodeWordMissing, "ticket %s holds no word that its pull request is ready to merge, so there is none to take back", t.ID)
		}
		word, t.MergeReady = t.MergeReady.ID, nil
		return nil
	})
	return t, word, err
}

func refuseWord(code cli.ErrorCode, format string, args ...any) error {
	return &cli.CodedError{Code: code, Err: fmt.Errorf(format, args...)}
}

// wordTaken refuses a ticket whose word is neither said nor taken back.
func wordTaken(t *Ticket) error {
	if t.Type != TypeTask {
		return refuseWord(CodeNotATask, "ticket %s is a %s, and only a task has a pull request to say is ready to merge", t.ID, t.Type)
	}
	if t.Status != StatusInReview {
		return refuseWord(CodeNotInReview, "ticket %s is at %s, and a pull request is said to be ready to merge at %s alone", t.ID, t.Status, StatusInReview)
	}
	return nil
}

// runToMerge is the run that a word of t goes by: its latest by its comments
// and by its records alike. The daemon's poll holds that run to more, its
// project, its Builder, and its repository among them, which takes the charter
// and the code host, so a word can be said of a run that the poll leaves alone.
func (s *Service) runToMerge(t *Ticket) (*RunRecord, error) {
	rec, named := s.Store.LatestRun(t.ID), t.LatestRun()
	if rec == nil && named == "" {
		return nil, refuseWord(CodeNeverRun, "ticket %s has had no run, so it has no pull request to say is ready to merge", t.ID)
	}
	if rec == nil || rec.RunID != named {
		// The walk of the run files passes over a record that does not read, so
		// the one named is asked for itself.
		if _, gone := os.Lstat(s.Store.RunPath(named)); named != "" && !errors.Is(gone, os.ErrNotExist) {
			if _, err := s.Store.ReadRun(named); err != nil {
				return nil, refuseWord(CodeLatestRunUnread, "ticket %s's comments name run %s as its latest, and its record is there and cannot be read: %s", t.ID, vcs.Printable(named, 80), vcs.Printable(err.Error(), 400))
			}
		}
		return nil, refuseWord(CodeLatestRunInDoubt, "which run of ticket %s is its latest cannot be told, so nor can its pull request: %s", t.ID, LatestPull{Ticket: t, Record: rec}.Unheld())
	}
	id := vcs.Printable(rec.RunID, 80)
	switch {
	case rec.PRURL == "":
		return nil, refuseWord(CodeRunWithoutPull, "ticket %s's latest run, %s, names no pull request, so there is none to say is ready to merge", t.ID, id)
	case rec.VerifiedCommit == "":
		return nil, refuseWord(CodeRunWithoutCommit, "ticket %s's latest run, %s, names no commit that saasy verified, so there is no work to say is ready to merge", t.ID, id)
	case !rec.GatePassed():
		return nil, refuseWord(CodeGateNotPassed, "the gate of ticket %s's latest run, %s, did not pass its commit, so its pull request is not ready to merge", t.ID, id)
	}
	return rec, nil
}

// UnpostedRequest is the ID of the ticket's request for changes on commit in
// its round where that is not posted, and else "". One of an earlier round or
// of another commit is never posted any more, and stops nothing.
func (t *Ticket) UnpostedRequest(commit string) string {
	r, p := t.ReviewRequest, t.ReviewPost
	if r == nil || r.Commit != commit || r.Round != t.Round() || p != nil && p.Request == r.ID && p.Review != "" {
		return ""
	}
	return r.ID
}

// UnseenRequest is the ID of a request for changes in the round and on the
// commit of the ticket's word that the word does not name, and else "": one
// that somebody filed where the word's author could not see it yet.
func (t *Ticket) UnseenRequest() string {
	word, r := t.MergeReady, t.ReviewRequest
	if word == nil || r == nil || r.Round != word.Round || r.Commit != word.Commit || r.ID == word.Request {
		return ""
	}
	return r.ID
}

func requestAnswered(t *Ticket, commit string) error {
	r, p := t.ReviewRequest, t.ReviewPost
	if t.UnpostedRequest(commit) == "" {
		return nil
	}
	refuse := func(code cli.ErrorCode, state, hint string) error {
		return cli.WithHint(code, fmt.Errorf("ticket %s's request for changes %s is of the same commit and %s, so its pull request is not ready to merge", t.ID, r.ID, state), ": ", hint)
	}
	const posts = "its post is a review on the pull request that requests changes"
	switch {
	case p == nil || p.Request != r.ID:
		return refuse(CodeRequestWaiting, "waits to be posted", posts+", and `saasy ticket get "+t.ID+"` shows what it waits for")
	case p.Posting():
		return refuse(CodeRequestPosting, "is being posted", posts+", and `saasy ticket get "+t.ID+"` shows it once it is there")
	}
	return refuse(CodeRequestLeft, "was left to a person to post", "a person posts it, or `saasy ticket request-changes "+t.ID+" --body <text>` files it again")
}

// WriteMergeAsk is the daemon's write of what became of word, on a ticket at
// in_review whose latest run is the service's (As): merge_ask from was, as
// the poll read it, to ask, and said, where it is not empty, as a comment
// that names the word. A ticket that no longer stands so gives a
// MovedOnError.
func (s *Service) WriteMergeAsk(ctx context.Context, id string, word MergeReady, was *MergeAsk, ask MergeAsk, said string) (*Ticket, error) {
	return s.Update(ctx, id, "ready to merge "+word.ID+" of the pull request of run "+s.Run, func(t *Ticket) error {
		if err := wordStands(t, s.Run, word, was); err != nil {
			return err
		}
		t.MergeAsk = &ask
		if said != "" {
			t.Comments = append(t.Comments, s.newComment(wordSaid(word.ID, said)))
		}
		return nil
	})
}

// wordStands gives a MovedOnError unless t is at in_review with run its latest
// and holds word and ask as the poll read them.
func wordStands(t *Ticket, run string, word MergeReady, ask *MergeAsk) error {
	if err := movedOn(t, StatusInReview, run); err != nil {
		return err
	}
	switch {
	case t.MergeReady == nil || *t.MergeReady != word:
		return &MovedOnError{ID: t.ID, Why: "its word that the pull request is ready to merge is no longer " + word.ID + " as the poll read it"}
	case !sameAsk(t.MergeAsk, ask):
		return &MovedOnError{ID: t.ID, Why: "its merge_ask is no longer what the poll read"}
	}
	return nil
}

// wordSaid is a comment about the word with the ID word.
func wordSaid(word, said string) string { return "ready to merge `" + word + "`: " + said }

func sameAsk(a, b *MergeAsk) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.AskedAt, y.AskedAt = time.Time{}, time.Time{}
	return x == y && a.AskedAt.Equal(b.AskedAt)
}

type readySaid struct {
	Ticket string `json:"ticket"`
	Ready  string `json:"ready"`
	Commit string `json:"commit"`
	Round  int    `json:"round"`
}

type readyTakenBack struct {
	Ticket string `json:"ticket"`
	Ready  string `json:"ready"`
}

func newReadyToMergeCmd(out *cli.Output, project *string) *cobra.Command {
	var takeBack bool
	cmd := &cobra.Command{
		Use:   "ready-to-merge <id>",
		Short: "Say that a task's pull request is ready to merge, so that the person whose approval counts is asked for their review",
		Long: `Say that the pull request of a task at in_review is ready to merge: that
everything to be read before the merge has been read, and nothing is left to
change. The word holds a new ID, the commit that the ticket's latest run
verified, the ticket's round, and the ID of the request for changes that the
ticket holds, if any, in place of any earlier word on the ticket. From the
Architect's session it writes the session's records clone, as every ticket
command there does.

At its poll's ask of the pull request, the daemon then asks the person whose
approval counts for their review on the code host: the approver that the
charter's [merge_queue] names, once for each word, and again where the charter
names another. It says on the ticket whom it asked. It asks on a host where
saasy works as its own App, while neither the project nor the ticket's Builder
is paused.

Nothing merges by the word alone. Once that person has approved the word's
commit, after they were asked, the daemon squashes the pull request into main
at its next ask of it: while the ticket is at in_review with no run of it
going, nothing is paused, the word stands, the pull request is open, is no
draft, and is into main, the code host holds a rule on main that asks for an
approval, main stands at the commit that the gate judged the work against, the
records are at origin, and all that the Architect's session wrote is taken. The
squash has the title that the pull request had when they were asked. The daemon
then checks the merge before it takes the ticket to done. A person may merge
any pull request by hand at any time.

While the word waits, for the ask or for the merge, the ticket says why, and
again only when the kind of the reason changes. That the approval has not come
yet is not said. Said in the daemon's log alone is what keeps it from reading
the pull request or its reviews, and a wait that its next ask of the pull
request ends by itself, as for a review under a minute old.

The word goes stale with a new round or a new verified commit: say it again
once the new work has been read. It goes stale with another head of the pull
request too, one that is not the commit its gate passed, as after a push by
hand. The word said again is of the same commit then, so a person merges that
pull request by hand, or the branch goes back to the word's commit. And it is
stale beside a request for changes on its commit that it does not name, one
filed where the word's author could not see it yet. Nobody is asked and nothing
is merged by a stale word. A request for changes that is filed takes the word
away, and so does --take-back, which needs a task at in_review that holds a
word, and nothing of its run. Neither takes back a review that was asked for.

Refused, with nothing written, on a ticket that is no task at in_review; where
its comments and its run records do not name one latest run, or that run's
record cannot be read; where that run has no pull request, no verified commit,
or a gate that did not pass; while the ticket's request for changes on that
commit in that round is not posted; and, with --take-back, where the ticket
holds no word. saasy ticket get <id> shows the word, the ask, and the merge.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				if takeBack {
					t, word, err := svc.TakeBackReadyToMerge(cmd.Context(), args[0])
					if err != nil {
						return err
					}
					return out.Emit(readyTakenBack{Ticket: t.ID, Ready: word}, func(w io.Writer) {
						fmt.Fprintf(w, "ticket %s's word %s is taken back: its pull request is no longer said to be ready to merge\n", t.ID, out.Color.Bold(word))
					})
				}
				t, err := svc.SayReadyToMerge(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				r := t.MergeReady
				return out.Emit(readySaid{Ticket: t.ID, Ready: r.ID, Commit: r.Commit, Round: r.Round}, func(w io.Writer) {
					fmt.Fprintf(w, "ticket %s's pull request is said to be ready to merge, by the word %s, at commit %s in round %d\n", t.ID, out.Color.Bold(r.ID), short(r.Commit), r.Round)
					fmt.Fprintf(w, "The daemon asks the charter's approver for their review within a few minutes and merges once they have approved, or says why the word waits: on the ticket, and in its log alone where it cannot read the pull request or its reviews, or where its next ask ends the wait. `saasy ticket get %s` shows the word, the ask, and the merge.\n", t.ID)
				})
			})
		},
	}
	cmd.Flags().BoolVar(&takeBack, "take-back", false, "take the ticket's word away, so that nobody is asked and nothing is merged by it; a review asked for already stays asked for")
	return cmd
}

func printMergeReady(w io.Writer, c cli.Palette, field func(label, value string), t *Ticket) {
	r, a, m := t.MergeReady, t.MergeAsk, t.Merge
	if r == nil && a == nil && m == nil {
		return
	}
	fmt.Fprintf(w, "\n  %s\n", c.Bold("ready to merge"))
	if m != nil {
		defer field("merge", fmt.Sprintf("saasy was about to ask for a squash of %s onto main at %s, by the word %s and %s's approval, review %s", m.Head, m.Base, m.Word, m.Login, m.Approval))
	}
	nobody := "nobody for their review"
	if r != nil && t.Status == StatusInReview {
		nobody += " yet"
	}
	asked := func(a MergeAsk) string {
		if a.Login == "" {
			return nobody
		}
		return fmt.Sprintf("%s for their review of %s at %s", a.Login, a.Commit, a.AskedAt.UTC().Format(time.RFC3339))
	}
	if r == nil {
		if a != nil {
			field("asked", fmt.Sprintf("%s, by the word %s, which the ticket holds no more", asked(*a), a.ID))
		}
		return
	}
	field("word", r.ID)
	field("round", fmt.Sprint(r.Round))
	field("commit", r.Commit)
	own := t.AskOfWord()
	said := asked(own)
	if a != nil && a.Login != "" && own.Login == "" {
		said += fmt.Sprintf("; before that, by the word %s, %s", a.ID, asked(*a))
	}
	field("asked", said)
	if own.Title != "" {
		field("title", own.Title+c.Dim("  the pull request's when they were asked, which the merge has"))
	}
	if r.Request != "" {
		field("seen", r.Request+c.Dim("  the request for changes that the ticket held then"))
	}
	if own.Waits != "" && t.Status == StatusInReview {
		field("waits", string(own.Waits))
	}
}

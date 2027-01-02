package ticket

// This file is the daemon's record of the merge that it is about to ask the
// code host for: its form, and its one write.

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/saasyville/saasy-cli/internal/config"
)

// Merge is a squash of Head onto main, which stood at Base, by the word with
// the ID Word and the approval that Login gave in the review Approval. It is
// written before the host is asked, so it says that a merge was about to be
// asked for, and never that it was asked for or made. It stays once the ticket
// is done, and a check of the merge goes by it.
type Merge struct {
	Word     string `json:"word"`
	Head     string `json:"head"`
	Base     string `json:"base"`
	Approval string `json:"approval"`
	Login    string `json:"login"`
}

// A missing record is itself a fact the move to done must preserve.
func (t *Ticket) HoldsMerge(m *Merge) bool {
	return t.Merge == m || t.Merge != nil && m != nil && *t.Merge == *m
}

func (a MergeAsk) SameRequest(b MergeAsk) bool {
	a.Waits, b.Waits = "", ""
	return sameAsk(&a, &b)
}

func (t *Ticket) checkMerge() error {
	m := t.Merge
	switch {
	case m == nil:
		return nil
	case t.Type != TypeTask:
		return fmt.Errorf("ticket %s: merge is of a run's pull request, and only a task is run; a %s has none", t.ID, t.Type)
	case !wordIDRe.MatchString(m.Word) || !commitRe.MatchString(m.Head) || !commitRe.MatchString(m.Base) || !reviewIDRe.MatchString(m.Approval) || !config.IsPersonsLogin(m.Login):
		return fmt.Errorf("ticket %s: merge holds the ID of the word it was made by, the commits' IDs of the head and of main (base), the approval's ID on the code host, and the login of who gave it", t.ID)
	}
	return nil
}

// MergeTry is a merge that the daemon would ask for, with the word and the ask
// that it went by, and Said as the comment that names the word. Clone is the
// Architect's records clone, whose commits the daemon takes at its next tick.
type MergeTry struct {
	Word  MergeReady
	Ask   MergeAsk
	Merge Merge
	Clone string
	Said  string
}

// UntakenError is a merge not written because the Architect's records clone
// holds Commits that the records do not hold yet, a request for changes among
// them for all that is known. The next take ends it.
type UntakenError struct{ Commits int }

func (e *UntakenError) Error() string {
	return fmt.Sprintf("the Architect's records clone holds work that is not taken yet, commits: %d", e.Commits)
}

// WriteMerge is the daemon's write of try's merge, at origin or not at all
// (writeAtOrigin). Its answer predates the push and anything pulled to
// settle it. LookBeforeMerge must still pass before asking the host.
func (s *Service) WriteMerge(ctx context.Context, id string, try MergeTry) (*Ticket, error) {
	return s.writeAtOrigin(ctx, id, originWrite{
		what:    "merge about to be asked for on ticket",
		nothing: "nothing was written of a merge on ticket",
		message: "merge by " + try.Word.ID + " of the pull request of run " + s.Run,
		merge:   &try.Merge,
		change: func(ctx context.Context, t *Ticket) (bool, error) {
			if _, err := s.mergeStands(ctx, t, try); err != nil {
				return false, err
			}
			if t.HoldsMerge(&try.Merge) {
				return false, nil
			}
			t.Merge = &try.Merge
			t.Comments = append(t.Comments, s.newComment(wordSaid(try.Word.ID, try.Said)))
			return true, nil
		},
	})
}

type MergeView struct {
	Ticket *Ticket
	Run    *RunRecord
	Paused bool
}

// LookBeforeMerge reads only this machine, under the records lock. A view
// beside an error lets the caller say what holds the same word back. Only
// a nil error permits a merge.
func (s *Service) LookBeforeMerge(ctx context.Context, id string, try MergeTry) (*MergeView, error) {
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	e, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(s.Store.ConflictPath(id)); e.Conflict || err == nil {
		return nil, fmt.Errorf("ticket %s is in conflict", id)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("checking ticket %s for a conflict: %w", id, err)
	}
	t, err := s.Store.ReadTicket(id)
	if err != nil {
		return nil, err
	}
	if !t.HoldsMerge(&try.Merge) {
		return nil, &MovedOnError{ID: id, Why: "its merge record changed"}
	}
	return s.mergeStands(ctx, t, try)
}

func (s *Service) mergeStands(ctx context.Context, t *Ticket, try MergeTry) (*MergeView, error) {
	// A new reason to wait does not change when the approval had to come.
	try.Ask.Waits = t.AskOfWord().Waits
	if err := wordStands(t, s.Run, try.Word, &try.Ask); err != nil {
		return nil, err
	}
	pause, err := s.Store.ReadPause()
	if err != nil {
		return nil, err
	}
	m, rec, why := try.Merge, s.Store.LatestRun(t.ID), ""
	if rec == nil || rec.RunID != s.Run {
		if _, err := s.Store.ReadRun(s.Run); err != nil {
			return nil, fmt.Errorf("the latest run's record cannot be read: %w", err)
		}
		return nil, &MovedOnError{ID: t.ID, Why: "the newest run is no longer " + s.Run}
	}
	view := &MergeView{Ticket: t, Run: rec, Paused: pause != nil}
	switch {
	case pause != nil:
		why = "the project is paused now"
	case !rec.GatePassed() || rec.VerifiedCommit != m.Head || rec.BaseCommit != m.Base:
		why = fmt.Sprintf("the record of its latest run is no longer one of run %s whose gate passed %s on %s", s.Run, short(m.Head), short(m.Base))
	case try.Word.Round != t.Round() || try.Word.Commit != m.Head:
		why = fmt.Sprintf("its word is of commit %s in round %d, and the ticket is at round %d", short(try.Word.Commit), try.Word.Round, t.Round())
	case t.UnseenRequest() != "":
		why = "its word does not name the request for changes " + t.UnseenRequest()
	case t.UnpostedRequest(m.Head) != "":
		why = "the request for changes " + t.UnpostedRequest(m.Head) + " is not posted"
	}
	if why != "" {
		return view, &MovedOnError{ID: t.ID, Why: why}
	}
	n, err := s.untaken(ctx, try.Clone)
	if err == nil && n > 0 {
		err = &UntakenError{Commits: n}
	}
	return view, err
}

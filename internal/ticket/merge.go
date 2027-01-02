package ticket

// This file is the daemon's record of the merge that it is about to ask the
// code host for: its form, and its one write.

import (
	"context"
	"fmt"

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
// (writeAtOrigin). It is the last look at the records before the merge: what
// it returns is the ticket as it was looked at, and a merge goes by that
// alone. Where the ticket holds the same merge already, as much is looked at
// and nothing written, so that a merge asked for again is said once.
func (s *Service) WriteMerge(ctx context.Context, id string, try MergeTry) (*Ticket, error) {
	return s.writeAtOrigin(ctx, id, originWrite{
		what:    "merge about to be asked for on ticket",
		nothing: "nothing was written of a merge on ticket",
		message: "merge by " + try.Word.ID + " of the pull request of run " + s.Run,
		change: func(ctx context.Context, t *Ticket) (bool, error) {
			if err := s.mergeStands(ctx, t, try); err != nil {
				return false, err
			}
			if t.Merge != nil && *t.Merge == try.Merge {
				return false, nil
			}
			t.Merge = &try.Merge
			t.Comments = append(t.Comments, s.newComment(wordSaid(try.Word.ID, try.Said)))
			return true, nil
		},
	})
}

// mergeStands holds t, its latest run, and the project's pause to try, as the
// records have them now: a MovedOnError where one no longer stands so, and an
// UntakenError while the Architect's clone may say otherwise.
func (s *Service) mergeStands(ctx context.Context, t *Ticket, try MergeTry) error {
	if err := wordStands(t, s.Run, try.Word, &try.Ask); err != nil {
		return err
	}
	pause, err := s.Store.ReadPause()
	if err != nil {
		return err
	}
	m, rec, why := try.Merge, s.Store.LatestRun(t.ID), ""
	switch {
	case pause != nil:
		why = "the project is paused now"
	case rec == nil || rec.RunID != s.Run || !rec.GatePassed() || rec.VerifiedCommit != m.Head || rec.BaseCommit != m.Base:
		why = fmt.Sprintf("the record of its latest run is no longer one of run %s whose gate passed %s on %s", s.Run, short(m.Head), short(m.Base))
	case try.Word.Round != t.Round() || try.Word.Commit != m.Head:
		why = fmt.Sprintf("its word is of commit %s in round %d, and the ticket is at round %d", short(try.Word.Commit), try.Word.Round, t.Round())
	case t.UnseenRequest() != "":
		why = "its word does not name the request for changes " + t.UnseenRequest()
	case t.UnpostedRequest(m.Head) != "":
		why = "the request for changes " + t.UnpostedRequest(m.Head) + " is not posted"
	}
	if why != "" {
		return &MovedOnError{ID: t.ID, Why: why}
	}
	n, err := s.untaken(ctx, try.Clone)
	if err == nil && n > 0 {
		err = &UntakenError{Commits: n}
	}
	return err
}

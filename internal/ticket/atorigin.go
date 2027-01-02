package ticket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A machine's own write of a ticket that stands at origin or not at all
// (writeAtOrigin): the daemon's word on a ticket it passes over (SayAtOrigin),
// and the merge it is about to ask the code host for (WriteMerge). It is
// written at origin, or its commit is undone here: one that did not land, one
// whose landing could not be found out, which a comment's caller counts as
// said, and one that reached its bound before its push. None of its commits
// waits on this machine for a later push but one that cannot be undone, which
// its error says.

// sayWrite bounds such a write's pull, commit, and push under the
// records lock, from the moment the lock is taken, and those of a going run's
// record (WriteRunToOrigin), and saySettle the asks of
// origin and the fetches that settle a push that did not report; the undo
// after them is under vcs's own bound of fifteen seconds. The steps outside
// these bounds, the reads of the records' commit each under headWait, a
// failed git call's cleanup under vcs's, and the put-back of the
// ticket's file and index row, keep the whole inside lockWait (lock.go), so
// that a run's write waiting for the lock is never refused for it.
// Tests shorten them.
var (
	sayWrite  = 60 * time.Second
	saySettle = 75 * time.Second
)

// CommentLostError is a comment SayAtOrigin wrote and pushed that did not
// land at origin: another commit landed first, or origin stood where the pull
// left it. Its commit was undone, the ticket's index row with it, so nothing
// of it is in the records.
type CommentLostError struct {
	ID  string
	Why string
}

func (e *CommentLostError) Error() string {
	return (&unlandedError{what: commentOn, id: e.ID, where: notLanded, why: e.Why}).Error()
}

// CommentUnknownError is a comment whose push did not report and whose
// landing at origin could not be found out. Its commit was undone here, the
// ticket's index row with it, so that it waits for no later push; it may be
// at origin, which the next pull brings, and counts as said.
type CommentUnknownError struct {
	ID  string
	Why string
}

func (e *CommentUnknownError) Error() string {
	return (&unlandedError{what: commentOn, id: e.ID, where: landingUnknown, why: e.Why}).Error()
}

// CommentKeptError is a comment that did not land at origin, or whose landing
// is not known, and that could not be undone: its commit stays in the
// records here, and the next write's push carries it. A comment whose commit
// failed where whether it was made could not be found out is one too: it
// stays in the records here, committed or not. It counts as said.
type CommentKeptError struct {
	ID  string
	Why string
}

func (e *CommentKeptError) Error() string {
	return (&unlandedError{what: commentOn, id: e.ID, kept: true, why: e.Why}).Error()
}

// landing is where a push that reported an error left its commit at origin.
type landing int

const (
	notLanded landing = iota
	landed
	landingUnknown
)

// unlandedError is a write at origin whose commit is not known to be there,
// and is undone here, or kept where it could not be.
type unlandedError struct {
	what, id string
	where    landing
	kept     bool
	why      string
}

func (e *unlandedError) Error() string {
	switch {
	case e.kept:
		return fmt.Sprintf("the %s %s is not known to be at origin and could not be undone: it stays in the records here, and the next write's push carries it where it was committed (%s)", e.what, e.id, e.why)
	case e.where == landingUnknown:
		return fmt.Sprintf("whether the %s %s landed at origin could not be found out, and its commit was undone here: %s", e.what, e.id, e.why)
	}
	return fmt.Sprintf("the %s %s did not land at origin and was undone: %s", e.what, e.id, e.why)
}

// commentOn names a comment in what is said of its write.
const commentOn = "comment on ticket"

// originWrite is one write of a ticket at origin. what names it before the
// ticket's ID, nothing says before it that none was made, and message is its
// commit's. change makes it on the ticket as the pull left it, under the
// records lock, and reports whether there is anything to write; its error
// refuses the write.
type originWrite struct {
	what, nothing string
	message       string
	change        func(ctx context.Context, t *Ticket) (bool, error)
}

// SayAtOrigin comments text on ticket id as the service's actor, at origin
// (writeAtOrigin), and only on the ticket as its caller judged it, at version:
// one that moved since on any machine is refused with a RefusedError and
// nothing written. A comment that did not land is a CommentLostError, one
// whose landing is not known a CommentUnknownError, which the caller counts as
// said, and one that could not be undone a CommentKeptError.
func (s *Service) SayAtOrigin(ctx context.Context, id string, version int, text string) (*Ticket, error) {
	t, err := s.writeAtOrigin(ctx, id, originWrite{what: commentOn, nothing: "nothing was commented on ticket", message: "comment", change: func(_ context.Context, t *Ticket) (bool, error) {
		if t.Version != version {
			return false, fmt.Errorf("ticket %s is at version %d, not at %d as it was judged: it moved since, so nothing was commented", t.ID, t.Version, version)
		}
		t.Comments = append(t.Comments, s.newComment(text))
		return true, nil
	}})
	var un *unlandedError
	switch {
	case !errors.As(err, &un):
		return t, err
	case un.kept:
		return nil, &CommentKeptError{ID: un.id, Why: un.why}
	case un.where == landingUnknown:
		return nil, &CommentUnknownError{ID: un.id, Why: un.why}
	}
	return nil, &CommentLostError{ID: un.id, Why: un.why}
}

// writeAtOrigin makes w on ticket id. Under the records lock the records are
// pulled first, and a pull that does not reach origin writes nothing. A
// reference that names no one ticket, a ticket in conflict, and an error of
// w.change are refused with a RefusedError and nothing written. The change is
// then committed alone and pushed expecting origin's branch where the pull
// left it, the pull, the commit, and the push within sayWrite of the lock's
// taking: one that reaches it before its push is undone, its index row put
// back, and nothing said. A push that does not report is settled by asking
// origin where its branch is (whereLanded), within saySettle: landed, the
// change stands; not landed, or not known, its commit is undone and the
// ticket's index row put back. A commit that cannot be undone stays for the
// next write's push, and one whose own outcome git cannot say stays here,
// committed or not. Each of these is an unlandedError. A failed write before
// its commit is put back. An index row that cannot be put back leaves the
// index to be rebuilt at the next read (Index.Forget). A change that has
// nothing to write commits nothing, and what the records hold here past origin
// is pushed the same way, so that what w.change read is at origin too. A
// records repo with no remote commits it; one with no repository writes it
// alone.
func (s *Service) writeAtOrigin(ctx context.Context, id string, w originWrite) (*Ticket, error) {
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	taken := time.Now()
	settle, cancelSettle := context.WithDeadline(context.WithoutCancel(ctx), taken.Add(saySettle))
	defer cancelSettle()
	ctx, cancel := context.WithDeadline(ctx, taken.Add(sayWrite))
	defer cancel()
	remote, expect := false, ""
	if s.Repo != nil {
		pulled, err := s.pull(ctx)
		if err != nil {
			return nil, err
		}
		if err := pulled.RequireFetch(); err != nil {
			return nil, fmt.Errorf("%s %s: %w", w.nothing, id, err)
		}
		if remote = s.Repo.HasRemote(ctx); remote {
			if expect, err = s.Repo.OriginHead(ctx); err != nil {
				return nil, err
			}
		}
	}
	e, err := s.Get(id)
	if err != nil {
		return nil, refused(err)
	}
	if e.Conflict {
		return nil, &RefusedError{Err: s.ConflictOf(ctx, e.Ticket.ID)}
	}
	t, err := s.Store.ReadTicket(e.Ticket.ID)
	if err != nil {
		return nil, refused(err)
	}
	writes, err := w.change(ctx, t)
	if err != nil {
		return nil, &RefusedError{Err: err}
	}
	// land pushes commit, and is where it is then at origin, with why where
	// that is not there.
	land := func(commit string) (landing, string) {
		push := s.claimPush
		if push == nil {
			push = s.Repo.PushCommitExpecting
		}
		err := push(ctx, commit, expect)
		if err == nil {
			return landed, ""
		}
		where, why := s.whereLanded(settle, commit, expect, err)
		if where == landed {
			s.warn(fmt.Sprintf("the %s %s landed at origin, though the push reported: %v", w.what, t.ID, err))
		}
		return where, why
	}
	if !writes {
		if !remote {
			return t, nil
		}
		head, known := s.head(ctx)
		if !known {
			return nil, errors.New("the records' commit could not be read")
		}
		if head == expect {
			return t, nil
		}
		if where, why := land(head); where != landed {
			return nil, fmt.Errorf("the records here hold the %s %s and are not known to be at origin: %s", w.what, t.ID, why)
		}
		return t, nil
	}
	t.Version++
	t.UpdatedAt = s.now()
	path := s.Store.TicketPath(t.ID)
	old, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := s.Store.WriteTicket(t); err != nil {
		return nil, refused(err)
	}
	written := "the " + w.what + " " + t.ID
	restore := func() error { return writeAtomic(path, old) }
	if err := s.Index.Upsert(t, false); err != nil {
		return nil, s.putBack(err, written, "ticket "+t.ID+"'s file was restored, its index row was never changed", restore)
	}
	rowBack := func() error {
		err := s.Index.Upsert(e.Ticket, e.Conflict)
		if err != nil {
			s.Index.Forget(s.Project)
		}
		return err
	}
	if s.Repo == nil {
		return t, nil
	}
	uncommitted := func(err error) error {
		return s.putBack(err, written, "ticket "+t.ID+" is as it was", func() error { return errors.Join(restore(), rowBack()) })
	}
	before, known := s.head(ctx)
	if !known {
		return nil, uncommitted(errors.New("the records' commit could not be read before the write's"))
	}
	_, cerr := s.Repo.Commit(ctx, s.message(fmt.Sprintf("ticket %s: %s", t.ID, w.message)), s.rel([]string{path})...)
	commit, known := s.head(ctx)
	switch {
	case cerr != nil && !known:
		return nil, &unlandedError{what: w.what, id: t.ID, kept: true, why: fmt.Sprintf("its commit failed (%v), and whether it was made could not be found out: run `git status` in %s", s.lockLeft(cerr), s.Store.Dir)}
	case cerr != nil && commit == before:
		return nil, uncommitted(s.lockLeft(cerr))
	case cerr != nil:
		s.warn(fmt.Sprintf("%s was committed, though the commit reported: %v", written, cerr))
	case commit == before:
		return nil, uncommitted(errors.New("the commit changed nothing in the records"))
	}
	if !remote {
		return t, nil
	}
	// undo takes the write's commit back, why it did not stand said: the
	// records' first commit, and one the undo fails on, stay for a later push.
	undo := func(why string) error {
		kept := &unlandedError{what: w.what, id: t.ID, kept: true}
		if before == "" {
			kept.why = why + "; it is the records' first commit, which is not undone"
			return kept
		}
		if err := s.Repo.UndoCommit(settle, commit, before); err != nil {
			kept.why = fmt.Sprintf("%s; and the undo failed: %v", why, err)
			return kept
		}
		if err := rowBack(); err != nil {
			s.warn(fmt.Sprintf("ticket %s's index row was not put back after %s was undone (%v); the next read rebuilds the index", t.ID, written, err))
		}
		return nil
	}
	if ctx.Err() != nil {
		why := fmt.Sprintf("its write reached its bound of %s under the records lock before its push", sayWrite)
		if err := undo(why); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%s was not pushed and was undone: %s", written, why)
	}
	where, why := land(commit)
	if where == landed {
		return t, nil
	}
	if err := undo(why); err != nil {
		return nil, err
	}
	return nil, &unlandedError{what: w.what, id: t.ID, where: where, why: why}
}

// whereLanded settles a push of commit, expecting origin's branch at expect,
// that reported pushErr, as a claim's is (commitClaim), by asking origin
// where its branch is, over the wire and then through a fetch: at commit, or
// past it with commit in its history, landed, the clone brought in line; at
// expect, or past it on another line, not landed; and where origin cannot be
// asked or the history cannot be read, not known. A push origin refused for
// holding another commit did not land.
func (s *Service) whereLanded(ctx context.Context, commit, expect string, pushErr error) (landing, string) {
	var taken *vcs.RefTakenError
	if errors.As(pushErr, &taken) {
		return notLanded, "another commit landed at origin first"
	}
	at, err := vcs.RemoteHead(ctx, s.Repo.Origin, s.Repo.Branch)
	if err != nil {
		if ferr := s.Repo.Fetch(ctx); ferr == nil {
			at, err = s.Repo.OriginHead(ctx)
		}
	}
	switch {
	case err != nil:
		return landingUnknown, fmt.Sprintf("the push did not report (%v), and origin could not be asked where its branch is (%v)", pushErr, err)
	case at == commit:
		if err := s.Repo.NoteOriginAt(ctx, commit); err != nil {
			s.warn("the clone's note of origin was not moved to the write's commit: " + err.Error())
		}
		return landed, ""
	case at == expect:
		return notLanded, fmt.Sprintf("the push did not land: %v", pushErr)
	}
	if err := s.Repo.Fetch(ctx); err != nil {
		return landingUnknown, fmt.Sprintf("the push did not report (%v), origin's branch is elsewhere, and whether the write is in its history could not be found out (%v)", pushErr, err)
	}
	in, err := s.Repo.IsAncestor(ctx, commit, at)
	switch {
	case err != nil:
		return landingUnknown, fmt.Sprintf("the push did not report (%v), and whether the write is in origin's history could not be found out (%v)", pushErr, err)
	case in:
		if err := s.pullLocked(ctx); err != nil {
			s.warn("the records were not brought up to origin after the write: " + err.Error())
		}
		return landed, ""
	}
	return notLanded, fmt.Sprintf("another commit landed at origin first (the push reported: %v)", pushErr)
}

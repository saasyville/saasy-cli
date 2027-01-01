package ticket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A machine's own comment on a ticket (SayAtOrigin): the daemon's word on a
// ticket it passes over. It is written at origin, or its commit is undone
// here: one that did not land, one whose landing could not be found out,
// which its caller counts as said, and one that reached its bound before its
// push. None of its commits waits on this machine for a later push but one
// that cannot be undone, which its error says.

// sayWrite bounds a machine's comment's pull, commit, and push under the
// records lock, from the moment the lock is taken, and those of a going run's
// record (WriteRunToOrigin), and saySettle the asks of
// origin and the fetches that settle a push that did not report; the undo
// after them is under vcs's own bound of fifteen seconds. The steps outside
// these bounds, the reads of the records' commit each under headWait, a
// failed git call's cleanup under vcs's, and the put-back of the
// ticket's file and index row, keep the whole inside lockWait (lock.go), so
// that a run's write waiting for the lock is never refused for a comment.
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
	return fmt.Sprintf("the comment on ticket %s did not land at origin and was undone: %s", e.ID, e.Why)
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
	return fmt.Sprintf("whether the comment on ticket %s landed at origin could not be found out, and its commit was undone here: %s", e.ID, e.Why)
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
	return fmt.Sprintf("the comment on ticket %s is not known to be at origin and could not be undone: it stays in the records here, and the next write's push carries it where it was committed (%s)", e.ID, e.Why)
}

// landing is where a push that reported an error left its commit at origin.
type landing int

const (
	notLanded landing = iota
	landed
	landingUnknown
)

// SayAtOrigin comments text on ticket id as the service's actor, at origin,
// and only on the ticket as its caller judged it, at version. Under the
// records lock the records are pulled first, and a pull that does not reach
// origin writes nothing. A reference that names no one ticket, a ticket in
// conflict, and one whose version is not version, moved since on any
// machine, are refused with a RefusedError and nothing written. The comment
// is then committed alone and pushed expecting origin's branch where the pull
// left it, the pull, the commit, and the push within sayWrite of the lock's
// taking: one that reaches it before its push is undone, its index row put
// back, and nothing said. A push that does not report is settled by asking
// origin where its branch is (whereLanded), within saySettle: landed, the
// comment stands; not landed, its commit is undone and the ticket's index row
// put back, a CommentLostError; not known, undone the same, a
// CommentUnknownError, which the caller counts as said. A commit that cannot
// be undone stays for the next write's push, and one whose own outcome git
// cannot say stays here, committed or not, each a CommentKeptError. A failed write before its commit is put back. An
// index row that cannot be put back leaves the index to be rebuilt at the
// next read (Index.Forget). A records repo with no remote commits it; one
// with no repository writes it alone.
func (s *Service) SayAtOrigin(ctx context.Context, id string, version int, text string) (*Ticket, error) {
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
			return nil, fmt.Errorf("nothing was commented on ticket %s: %w", id, err)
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
	if t.Version != version {
		return nil, &RefusedError{Err: fmt.Errorf("ticket %s is at version %d, not at %d as it was judged: it moved since, so nothing was commented", t.ID, t.Version, version)}
	}
	t.Comments = append(t.Comments, s.newComment(text))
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
	written := "the comment on ticket " + t.ID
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
	before, known := s.head(ctx)
	if !known {
		return nil, s.putBack(errors.New("the records' commit could not be read before the comment's"), written, "ticket "+t.ID+" is as it was", func() error { return errors.Join(restore(), rowBack()) })
	}
	_, cerr := s.Repo.Commit(ctx, s.message(fmt.Sprintf("ticket %s: comment", t.ID)), s.rel([]string{path})...)
	commit, known := s.head(ctx)
	switch {
	case cerr != nil && !known:
		return nil, &CommentKeptError{ID: t.ID, Why: fmt.Sprintf("its commit failed (%v), and whether it was made could not be found out: run `git status` in %s", s.lockLeft(cerr), s.Store.Dir)}
	case cerr != nil && commit == before:
		return nil, s.putBack(s.lockLeft(cerr), written, "ticket "+t.ID+" is as it was", func() error { return errors.Join(restore(), rowBack()) })
	case cerr != nil:
		s.warn(fmt.Sprintf("the comment on ticket %s was committed, though the commit reported: %v", t.ID, cerr))
	case commit == before:
		return nil, s.putBack(errors.New("the commit changed nothing in the records"), written, "ticket "+t.ID+" is as it was", func() error { return errors.Join(restore(), rowBack()) })
	}
	if !remote {
		return t, nil
	}
	// undo takes the comment's commit back, why it did not stand said: the
	// records' first commit, and one the undo fails on, stay for a later push.
	undo := func(why string) error {
		if before == "" {
			return &CommentKeptError{ID: t.ID, Why: why + "; it is the records' first commit, which is not undone"}
		}
		if err := s.Repo.UndoCommit(settle, commit, before); err != nil {
			return &CommentKeptError{ID: t.ID, Why: fmt.Sprintf("%s; and the undo failed: %v", why, err)}
		}
		if err := rowBack(); err != nil {
			s.warn(fmt.Sprintf("ticket %s's index row was not put back after its comment was undone (%v); the next read rebuilds the index", t.ID, err))
		}
		return nil
	}
	if ctx.Err() != nil {
		why := fmt.Sprintf("the comment's write reached its bound of %s under the records lock before its push", sayWrite)
		if err := undo(why); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("the comment on ticket %s was not pushed and was undone: %s", t.ID, why)
	}
	push := s.claimPush
	if push == nil {
		push = s.Repo.PushCommitExpecting
	}
	pushErr := push(ctx, commit, expect)
	if pushErr == nil {
		return t, nil
	}
	where, why := s.whereLanded(settle, commit, expect, pushErr)
	if where == landed {
		s.warn(fmt.Sprintf("the comment on ticket %s landed at origin, though the push reported: %v", t.ID, pushErr))
		return t, nil
	}
	if err := undo(why); err != nil {
		return nil, err
	}
	if where == landingUnknown {
		return nil, &CommentUnknownError{ID: t.ID, Why: why}
	}
	return nil, &CommentLostError{ID: t.ID, Why: why}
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
			s.warn("the clone's note of origin was not moved to the comment: " + err.Error())
		}
		return landed, ""
	case at == expect:
		return notLanded, fmt.Sprintf("the push did not land: %v", pushErr)
	}
	if err := s.Repo.Fetch(ctx); err != nil {
		return landingUnknown, fmt.Sprintf("the push did not report (%v), origin's branch is elsewhere, and whether the comment is in its history could not be found out (%v)", pushErr, err)
	}
	in, err := s.Repo.IsAncestor(ctx, commit, at)
	switch {
	case err != nil:
		return landingUnknown, fmt.Sprintf("the push did not report (%v), and whether the comment is in origin's history could not be found out (%v)", pushErr, err)
	case in:
		if err := s.pullLocked(ctx); err != nil {
			s.warn("the records were not brought up to origin after the comment: " + err.Error())
		}
		return landed, ""
	}
	return notLanded, fmt.Sprintf("another commit landed at origin first (the push reported: %v)", pushErr)
}

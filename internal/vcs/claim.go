package vcs

import (
	"context"
	"fmt"
)

// A run the daemon starts unattended claims its ticket with a commit of the
// records that is pushed expecting origin's branch where the last pull left
// it. The push is the decision, as the lease's is: when another machine's
// commit landed first, this one is rejected, undone, and the run refused.

// OriginHead is the commit the repository keeps as origin's branch, as of
// its last fetch or push: "" when it has none. For a held repository it is
// what the last fetch wrote under the ref; what origin holds now is asked of
// origin (RemoteHead).
func (r Repo) OriginHead(ctx context.Context) (string, error) {
	return r.localRef(ctx, r.originRef())
}

// PushCommitExpecting sends one commit of a held repository to origin's
// branch when that branch is at expect, "" for a branch origin does not have
// yet, and sets the ref the repository keeps origin's branch under to the
// commit. A branch that holds anything else is a RefTakenError and nothing
// is moved. A push that fails any other way is the error it is, and the
// caller asks origin where the branch is (RemoteHead).
func (r Repo) PushCommitExpecting(ctx context.Context, commit, expect string) error {
	if !commitRe.MatchString(commit) {
		return fmt.Errorf("%q is not a commit ID", commit)
	}
	if expect != "" && !commitRe.MatchString(expect) {
		return fmt.Errorf("%q is not a commit ID", printable(expect, 80))
	}
	if !r.Held || r.Origin == "" {
		return ErrNoRemote
	}
	if r.NoPush {
		return ErrNotPushed
	}
	if err := r.held(ctx); err != nil {
		return err
	}
	if err := r.pushRefExpecting(ctx, r.Origin, "refs/heads/"+r.branch(), commit, expect); err != nil {
		return err
	}
	return r.NoteOriginAt(ctx, commit)
}

// NoteOriginAt sets the ref the repository keeps origin's branch under to
// commit, as a push to a named remote would set it: for a push that landed,
// whether or not its answer arrived. Not through a symbolic ref, should one
// have been put at the name.
func (r Repo) NoteOriginAt(ctx context.Context, commit string) error {
	if !commitRe.MatchString(commit) {
		return fmt.Errorf("%q is not a commit ID", commit)
	}
	_, err := r.git(ctx, "update-ref", "--no-deref", r.originRef(), commit)
	return err
}

// IsAncestor reports whether ancestor is reachable from descendant: the
// commit is in the branch's history. Both must be in the repository.
func (r Repo) IsAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	for _, id := range []string{ancestor, descendant} {
		if !commitRe.MatchString(id) {
			return false, fmt.Errorf("%q is not a commit ID", printable(id, 80))
		}
	}
	_, err := r.git(ctx, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	if exitCode(err) == 1 {
		return false, nil
	}
	return false, err
}

// UndoCommit moves the branch back from commit, the commit it is on, to
// parent, that commit's one parent, with the index and the files the commit
// changed put back to it and every other file left as it is: the undoing of
// a commit whose push did not land. A branch that is not at commit, or a
// commit that is not parent's child, is refused and nothing moves. Where
// the branch arrived is read back.
//
// It is a cleanup after a failure, which may be the caller's context
// ending: it runs under a bound of its own, as Commit's unstaging does.
func (r Repo) UndoCommit(ctx context.Context, commit, parent string) error {
	for _, id := range []string{commit, parent} {
		if !commitRe.MatchString(id) {
			return fmt.Errorf("%q is not a commit ID", printable(id, 80))
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	head, err := r.Head(ctx)
	if err != nil {
		return err
	}
	if head != commit {
		return fmt.Errorf("the branch is at %s, not at %s: nothing is undone", short(head), short(commit))
	}
	_, parents, err := r.commitObject(ctx, commit)
	if err != nil {
		return err
	}
	if len(parents) != 1 || parents[0] != parent {
		return fmt.Errorf("%s is not the one parent of %s: nothing is undone", short(parent), short(commit))
	}
	// --keep: only what differs between the two commits is put back, and
	// an uncommitted change to one of those files refuses the undo; a change
	// to any other file, left by an earlier write for somebody to look at,
	// stays as it is.
	if _, err := r.git(ctx, "reset", "--quiet", "--keep", "--no-recurse-submodules", parent); err != nil {
		return fmt.Errorf("undoing the commit %s: %w", short(commit), err)
	}
	if head, err = r.Head(ctx); err != nil {
		return err
	}
	if head != parent {
		return fmt.Errorf("the commit %s was undone and the branch is at %s, not at %s", short(commit), short(head), short(parent))
	}
	return nil
}

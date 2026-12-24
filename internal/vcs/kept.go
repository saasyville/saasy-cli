package vcs

import (
	"context"
	"fmt"
)

// A commit a repository keeps for itself, under a ref of saasy's own off every
// branch: the commit this machine last synced the studio at. It is told apart
// from HEAD, which a pull moves before anything is checked, and from origin's
// branch, which a fetch moves. No push names the ref, and no fetch does: a
// held fetch prunes under refs/remotes/origin/ alone (fetchArgs). So it stays
// this machine's, and it keeps the commit's objects from git's housekeeping.

// KeptCommit reads the commit the repository keeps under ref, "" where it
// keeps none, with a remote or without one.
func (r Repo) KeptCommit(ctx context.Context, ref string) (string, error) {
	if err := checkOwnRef(ref); err != nil {
		return "", err
	}
	if err := r.held(ctx); err != nil {
		return "", err
	}
	return r.localRef(ctx, ref)
}

// KeepCommit keeps commit, one the repository holds, under ref, in place of
// whatever it kept there. The ref itself is written, never one it names.
func (r Repo) KeepCommit(ctx context.Context, ref, commit string) error {
	if err := checkOwnRef(ref); err != nil {
		return err
	}
	if err := r.held(ctx); err != nil {
		return err
	}
	if _, _, err := r.commitObject(ctx, commit); err != nil {
		return fmt.Errorf("keeping a commit under %s: %w", ref, err)
	}
	_, err := r.git(ctx, "update-ref", "--no-deref", ref, commit)
	return err
}

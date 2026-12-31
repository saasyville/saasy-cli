package vcs

import (
	"context"
	"fmt"
)

// A commit a repository keeps for itself, under a ref of saasy's own off every
// branch: the commit this machine last synced the studio at, which is told
// apart from HEAD, which a pull moves before anything is checked, and from
// origin's branch, which a fetch moves; and the daemon's status note, a commit
// of one file. No push names such a ref, and no fetch does: a held fetch prunes
// under refs/remotes/origin/ alone (fetchArgs). So it stays this machine's, and
// it keeps the commit's objects from git's housekeeping.

// StatusFile is the one file a status note's commit holds.
const StatusFile = "status.json"

var statusOwn = ownFile{name: StatusFile, what: "status note", message: "saasy: the daemon's status note"}

// KeepStatus keeps content under ref as a status note, a commit written as a
// lease's is (WriteLeaseCommit), in place of the one it kept there. A failure
// leaves that one.
func (r Repo) KeepStatus(ctx context.Context, ref string, content []byte) error {
	if err := checkOwnRef(ref); err != nil {
		return err
	}
	if err := r.held(ctx); err != nil {
		return err
	}
	commit, err := r.writeOwnCommit(ctx, statusOwn, content)
	if err != nil {
		return err
	}
	return r.KeepCommit(ctx, ref, commit)
}

// KeptStatus reads the status note kept under ref, nil where none is kept.
func (r Repo) KeptStatus(ctx context.Context, ref string) ([]byte, error) {
	commit, err := r.KeptCommit(ctx, ref)
	if err != nil || commit == "" {
		return nil, err
	}
	e, not, err := r.ownEntry(ctx, statusOwn, commit)
	if err != nil {
		return nil, err
	}
	if not != "" {
		return nil, fmt.Errorf("%s holds %s, which is not a status note's commit: %s", ref, short(commit), not)
	}
	return r.Blob(ctx, e, MaxOwnBlob)
}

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

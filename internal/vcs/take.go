package vcs

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The Architect's session writes a records clone of its own, and the daemon
// takes its commits by fetching from it, as it takes a Builder's branch. git
// runs in the daemon's own folder and upload-pack in the session's, and
// nothing else there. What arrives is held to its IDs before it is merged:
// the change from each merge base to the branch, and then the merge's own
// result, are read as a charter's trees are (atcommit.go), and the caller
// judges them; the commits themselves are counted and bounded, not read.

// ArchitectRef is where the daemon lands the Architect's clone's branch,
// unverified, before its commits are judged and merged.
const ArchitectRef = "refs/architect/main"

// RecordsBranch is the branch a records repository syncs (Repo.Branch when
// empty).
const RecordsBranch = "main"

// takenRefRe is the shape of a ref a branch is taken into: off every
// branch and every remote.
var takenRefRe = regexp.MustCompile(`^refs/architect(/[a-z][a-z0-9-]*)+$`)

// maxTaken bounds the commits one take reads: a session files tickets a
// few commits at a time, and a clone that is thousands ahead is one
// somebody made so.
const maxTaken = 1000

// FetchBranchFrom brings branch of the repository at the folder dir ("" for
// the branch this repository syncs) into ref, with the objects checked as they
// arrive, no tags, and no FETCH_HEAD written, under the local profile: no
// global config, no hooks, no lazy fetch (gitEnv). dir is served by its own
// upload-pack, which is the one thing git does in a folder it distrusts.
func (r Repo) FetchBranchFrom(ctx context.Context, dir, branch, ref string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("%q is not the absolute path of a folder, written plainly", printable(dir, 200))
	}
	if branch == "" {
		branch = r.branch()
	}
	if !baseBranchRe.MatchString(branch) {
		return fmt.Errorf("%q is not a plain branch name", printable(branch, 80))
	}
	if !takenRefRe.MatchString(ref) {
		return fmt.Errorf("%q is not a ref a branch is taken into (refs/architect/<name>)", printable(ref, 120))
	}
	_, err := r.gitAs(ctx, local, nil, []string{"fetch.fsckObjects=true"},
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--", dir, "+refs/heads/"+branch+":"+ref)
	if err != nil {
		return fmt.Errorf("fetching %s from %s: %w", branch, dir, err)
	}
	return nil
}

// FolderHead asks the repository at the folder dir which commit its branch
// is on, through its own upload-pack and under the local profile, and
// returns the commit's ID, or "" when the branch has no commit yet: what a
// take asks before it fetches, so that a clone with nothing filed is
// nothing and not a failed fetch.
func FolderHead(ctx context.Context, dir, branch string) (string, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", fmt.Errorf("%q is not the absolute path of a folder, written plainly", printable(dir, 200))
	}
	if branch == "" {
		branch = "main"
	}
	if !baseBranchRe.MatchString(branch) {
		return "", fmt.Errorf("%q is not a plain branch name", printable(branch, 80))
	}
	return remoteRefAs(ctx, local, dir, "refs/heads/"+branch)
}

// TakenRef is the commit a taken ref points at, "" for none.
func (r Repo) TakenRef(ctx context.Context, ref string) (string, error) {
	if !takenRefRe.MatchString(ref) {
		return "", fmt.Errorf("%q is not a ref a branch is taken into", printable(ref, 120))
	}
	return r.localRef(ctx, ref)
}

// Related reports whether the commit shares an ancestor with the branch: a
// clone's history that does not is nobody's records. A branch with no
// commit is related to everything, since there is nothing to differ from.
func (r Repo) Related(ctx context.Context, commit string) (bool, error) {
	if !commitRe.MatchString(commit) {
		return false, fmt.Errorf("%q is not a commit ID", printable(commit, 80))
	}
	head, err := r.Head(ctx)
	if err != nil {
		return false, err
	}
	if head == "" {
		return true, nil
	}
	_, err = r.git(ctx, "merge-base", head, commit)
	if err == nil {
		return true, nil
	}
	if exitCode(err) == 1 {
		return false, nil
	}
	return false, err
}

// NewCommits lists the commits that lead to tip and are not in the branch's
// history, oldest first: what a take would bring in, for its count and its
// bound. It is git's walk of the commit graph in the repository's own
// folder, which nobody else writes.
func (r Repo) NewCommits(ctx context.Context, tip string) ([]string, error) {
	if !commitRe.MatchString(tip) {
		return nil, fmt.Errorf("%q is not a commit ID", printable(tip, 80))
	}
	head, err := r.Head(ctx)
	if err != nil {
		return nil, err
	}
	args := []string{"rev-list", "--reverse", "--max-count=" + fmt.Sprint(maxTaken+1), tip}
	if head != "" {
		args = append(args, "^"+head)
	}
	out, err := r.git(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("listing the commits that lead to %s: %w", short(tip), err)
	}
	commits := strings.Fields(out)
	for _, c := range commits {
		if !commitRe.MatchString(c) {
			return nil, fmt.Errorf("git's list of the commits that lead to %s holds %q, which is not a commit ID", short(tip), printable(c, 80))
		}
	}
	if len(commits) > maxTaken {
		return nil, fmt.Errorf("more than %d commits lead to %s and are not in the branch; nothing is taken from a clone that far ahead", maxTaken, short(tip))
	}
	return commits, nil
}

// Parents lists a commit's parents, the commit read held to its ID.
func (r Repo) Parents(ctx context.Context, commit string) ([]string, error) {
	_, parents, err := r.commitObject(ctx, commit)
	return parents, err
}

// maxMergeBases bounds the merge bases a take judges against: a history
// with more criss-cross merges than this is nobody's records.
const maxMergeBases = 8

// ManyMergeBasesError is a commit with more merge bases with the branch than
// a take judges (maxMergeBases): the history's own shape, which no reading
// again changes, as against a commit or a git call that failed.
type ManyMergeBasesError struct {
	Commit string
	Bases  int
}

func (e *ManyMergeBasesError) Error() string {
	return fmt.Sprintf("%s has %d merge bases with the branch, more than the %d a take judges", short(e.Commit), e.Bases, maxMergeBases)
}

// MergeBases lists every merge base of the branch and the commit (`git
// merge-base --all`): what a merge of the commit into the branch applies is
// the commit's changes from those, so they are what a take judges. A branch
// with no commit has none, and the caller judges the commit from nothing.
// It is git's walk of the commit graph in the repository's own folder,
// which nobody else writes. The bases are in git's fold order (foldOrder);
// more than maxMergeBases is a ManyMergeBasesError.
func (r Repo) MergeBases(ctx context.Context, commit string) ([]string, error) {
	if !commitRe.MatchString(commit) {
		return nil, fmt.Errorf("%q is not a commit ID", printable(commit, 80))
	}
	head, err := r.Head(ctx)
	if err != nil {
		return nil, err
	}
	if head == "" {
		return nil, nil
	}
	bases, err := r.mergeBasesOf(ctx, head, commit)
	if err != nil {
		return nil, fmt.Errorf("finding the merge bases of %s: %w", short(commit), err)
	}
	if len(bases) > maxMergeBases {
		return nil, &ManyMergeBasesError{Commit: commit, Bases: len(bases)}
	}
	return r.foldOrder(ctx, bases)
}

// mergeBasesOf is `git merge-base --all one others...`, the merge bases of
// one and git's hypothetical merge of the others, as git lists them, each
// held to the form of a commit ID; none where they share no history.
func (r Repo) mergeBasesOf(ctx context.Context, one string, others ...string) ([]string, error) {
	out, err := r.git(ctx, append([]string{"merge-base", "--all", one}, others...)...)
	if err != nil {
		if exitCode(err) == 1 {
			return nil, nil
		}
		return nil, err
	}
	bases := strings.Fields(out)
	for _, b := range bases {
		if !commitRe.MatchString(b) {
			return nil, fmt.Errorf("git's list of merge bases holds %q, which is not a commit ID", printable(b, 80))
		}
	}
	return bases, nil
}

// foldOrder is a list of merge bases as git gives them, the newest first, in
// the order git folds them into its virtual base: the oldest committer date
// first, each date read from the commit as it is read by ID, and two of one
// date in the reverse of git's list, as git reverses it (merge-ort.c,
// merge_ort_internal). At the top level, the merge bases of the branch and the
// commit, that is git's order exactly. At an inner level, the merge bases of
// one base and those folded before it, git lists them for its virtual commit
// of those, which no command line can name, and `git merge-base --all` of the
// commits themselves may list two of one date the other way round: two of one
// date may be folded there in another order than git's. The order matters only
// where a field has no base.
func (r Repo) foldOrder(ctx context.Context, bases []string) ([]string, error) {
	dates := map[string]int64{}
	for _, b := range bases {
		_, _, date, err := r.commitRead(ctx, b)
		if err != nil {
			return nil, err
		}
		dates[b] = date
	}
	order := slices.Clone(bases)
	slices.Reverse(order)
	slices.SortStableFunc(order, func(a, b string) int { return cmp.Compare(dates[a], dates[b]) })
	return order, nil
}

// maxFoldCommits bounds the commits a fold holds, over every level, and so
// the commits read for one path (BasesAt).
const maxFoldCommits = 16

// Fold is the merge bases of a merge as git folds them into the virtual base
// it merges against: Commits in git's fold order (foldOrder), the first alone
// and each after it merged into the fold of those before it against Under[k],
// the fold of the merge bases of the two (`git merge-base --all` of it and
// them, git's hypothetical merge of the rest), built the same way; nil where
// they have none. Under[0] is nil. Over, on the fold of a merge alone, is set
// where the fold would hold more than maxFoldCommits commits: Under is then
// none.
type Fold struct {
	Commits []string
	Under   []*Fold
	Over    bool
}

// MergeFold is the fold of the merge bases of the branch and the commit, the
// bases as MergeBases finds them, and none for a branch with no commit.
func (r Repo) MergeFold(ctx context.Context, commit string) (*Fold, error) {
	bases, err := r.MergeBases(ctx, commit)
	if err != nil {
		return nil, err
	}
	n := len(bases)
	f, over, err := r.fold(ctx, bases, &n)
	if err != nil {
		return nil, fmt.Errorf("folding the merge bases of %s: %w", short(commit), err)
	}
	if over {
		return &Fold{Commits: bases, Over: true}, nil
	}
	return f, nil
}

// fold is the fold of commits, in fold order, n the commits counted so far
// over every level; over is true once n passes maxFoldCommits, counted
// before any of a level's commits is read.
func (r Repo) fold(ctx context.Context, commits []string, n *int) (f *Fold, over bool, err error) {
	f = &Fold{Commits: commits, Under: make([]*Fold, len(commits))}
	for k := 1; k < len(commits); k++ {
		under, err := r.mergeBasesOf(ctx, commits[k], commits[:k]...)
		if err != nil {
			return nil, false, err
		}
		if len(under) == 0 {
			continue
		}
		if *n += len(under); *n > maxFoldCommits {
			return nil, true, nil
		}
		if under, err = r.foldOrder(ctx, under); err != nil {
			return nil, false, err
		}
		if f.Under[k], over, err = r.fold(ctx, under, n); err != nil || over {
			return nil, over, err
		}
	}
	return f, false, nil
}

// BasesAt are the versions of the file at path at each commit of a fold, read
// by ID (fileAt), nil where a commit lacks it and empty where it holds
// something there that is no regular file, in the fold's shape; a fold that
// is Over has its merge bases' versions alone read, and a nil fold none.
func (r Repo) BasesAt(ctx context.Context, f *Fold, path string) (*Bases, error) {
	b := &Bases{}
	if f == nil {
		return b, nil
	}
	b.Over = f.Over
	for _, c := range f.Commits {
		v, err := r.fileAt(ctx, c, path, maxBaseFile)
		if err != nil {
			return nil, fmt.Errorf("reading %s at the merge base %s: %w", printable(path, 120), short(c), err)
		}
		b.Versions = append(b.Versions, v)
	}
	for _, u := range f.Under {
		var at *Bases
		if u != nil {
			var err error
			if at, err = r.BasesAt(ctx, u, path); err != nil {
				return nil, err
			}
		}
		b.Under = append(b.Under, at)
	}
	return b, nil
}

// mergingFold is the fold of the merge bases of the merge under way, of the
// branch and MERGE_HEAD, as MergeFold builds it: what a ConflictFunc is
// given each version of a file at.
func (r Repo) mergingFold(ctx context.Context) (*Fold, error) {
	theirs, err := r.localRef(ctx, "MERGE_HEAD")
	if err != nil || theirs == "" {
		return nil, fmt.Errorf("the merge under way names no commit it merges: %v", err)
	}
	return r.MergeFold(ctx, theirs)
}

// MoveBackTo moves the branch back from the commit it is on, from, to an
// earlier commit of its history, to, with the index and the files that
// differ between the two put back and every other file left as it is: the
// undoing of a merge, or of a fast-forward, whose result was judged and
// refused. The branch must be at from, and to must be in from's history,
// or nothing moves. It is a cleanup, under a bound of its own.
func (r Repo) MoveBackTo(ctx context.Context, from, to string) error {
	for _, id := range []string{from, to} {
		if !commitRe.MatchString(id) {
			return fmt.Errorf("%q is not a commit ID", printable(id, 80))
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	at, err := r.Head(ctx)
	if err != nil {
		return err
	}
	if at != from {
		return fmt.Errorf("the branch is at %s, not at %s: nothing is undone", short(at), short(from))
	}
	if earlier, err := r.IsAncestor(ctx, to, from); err != nil || !earlier {
		return fmt.Errorf("%s is not in the history of %s: nothing is undone (%v)", short(to), short(from), err)
	}
	if _, err := r.git(ctx, "reset", "--quiet", "--keep", "--no-recurse-submodules", to); err != nil {
		return fmt.Errorf("moving the branch back from %s to %s: %w", short(from), short(to), err)
	}
	if at, err = r.Head(ctx); err != nil {
		return err
	}
	if at != to {
		return fmt.Errorf("the branch was moved back and is at %s, not at %s", short(at), short(to))
	}
	return nil
}

// PutBranchAt puts a fresh repository's branch at commit, which it must
// hold, with its work tree and index: for a clone just made from a folder
// whose branch may be ahead of what that folder's origin holds (an
// unsettled claim), so that the clone starts from the commit origin is
// known to hold. The repository is one nobody else has written yet: git
// runs in it.
func PutBranchAt(ctx context.Context, dir, branch, commit string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("%q is not the absolute path of a folder, written plainly", printable(dir, 200))
	}
	if !baseBranchRe.MatchString(branch) {
		return fmt.Errorf("%q is not a plain branch name", printable(branch, 80))
	}
	if !commitRe.MatchString(commit) {
		return fmt.Errorf("%q is not a commit ID", printable(commit, 80))
	}
	if _, err := (call{profile: local, dir: dir}).run(ctx, "checkout", "--quiet", "-B", branch, commit); err != nil {
		return fmt.Errorf("putting %s of %s at %s: %w", branch, dir, short(commit), err)
	}
	return nil
}

package vcs

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// Repo is a git working copy saasy syncs: a records repo or a studio.
// Every call goes through call (no hooks, no system config, no inherited
// GIT_* variables) and commits with an explicit identity so nothing
// depends on the machine's git config.
type Repo struct {
	Dir string
	// Name and Email are the commit identity. Name is the actor's handle,
	// Email is <handle>@<machine>, so records show who and where.
	Name  string
	Email string
	// Branch is the branch to sync; "main" when empty.
	Branch string
	// Timeout bounds one fetch or one push; zero is no bound. The records
	// repo sets it: its syncs move little and are made under a lock other
	// writers wait for, so a remote that does not answer is given up on and
	// the caller works from the local copy or keeps its commit for the next
	// sync. A studio's first push can be large and holds no lock.
	Timeout time.Duration
	// Held marks a repository somebody else can write, its git folder
	// included: a project's records, studio, or charter. Before every git
	// call made through it, its own git config is held to the keys saasy
	// expects there (CheckOwnConfig), with Origin as the URL its origin must
	// have: "" for a repository with none. A command checks it whole once,
	// with Guard, before anything else; the check before each call is for a
	// command that lasts, such as a run, during which the folder can be
	// written.
	Held   bool
	Origin string
	// NoPush marks a repository that is taken from by fetching and never
	// pushed: the Architect's records clone, whose origin is the machine's
	// records folder and whose commits the daemon fetches. Push is then
	// nothing, and a commit stays for the daemon.
	NoPush bool
	// FetchRemoteTracking has a fetch take origin's own remote-tracking ref
	// of the branch (refs/remotes/origin/<branch> in origin's folder) as
	// origin's branch, instead of origin's branch itself. The Architect's
	// clone fetches the records folder this way when the records have a
	// remote: that ref is what the daemon knows the remote to hold, which a
	// claim's commit reaches only once its push has landed, while the
	// folder's branch holds a claim from the moment it is made until its
	// push is settled, and an undone claim must not be seen.
	FetchRemoteTracking bool
}

// cleanupTimeout bounds a call that puts a repository back after a failed
// one.
const cleanupTimeout = 15 * time.Second

// CleanupBound is cleanupTimeout, for a caller that bounds its own time
// under a lock and counts the cleanups it may run against that bound.
const CleanupBound = cleanupTimeout

// cleanup runs a git call that undoes a failed one: unstaging, aborting a
// merge. It does not end with the caller's context: the failure it follows is
// often that context ending, and a repository left half staged would have its
// next commit, by anyone, carry what was staged.
//
// cause is the failure being cleaned up after. It is returned as it is when
// the cleanup worked, and with the cleanup's own failure added when it did
// not: a repository left staged or mid-merge refuses its next pull, and
// whoever meets that refusal has to be able to find out why.
func (r Repo) cleanup(ctx context.Context, cause error, args ...string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if _, err := r.git(ctx, args...); err != nil {
		return fmt.Errorf("%w; and the repository %s could not be put back (%v): run `git status` there", cause, r.Dir, err)
	}
	return cause
}

// ErrNoRemote is returned by Pull and Push when the repo has no origin.
var ErrNoRemote = errors.New("no origin remote")

// ErrNotPushed is returned by a push of one commit of a repository that is
// taken from by fetching (NoPush): nothing of it is ever pushed.
var ErrNotPushed = errors.New("the repository is taken from by fetching and is not pushed")

// PushError wraps a failed push so callers can warn and continue: the
// commit is kept and the next write pushes it.
type PushError struct{ Err error }

func (e *PushError) Error() string {
	return "push failed, commit kept for the next sync: " + e.Err.Error()
}
func (e *PushError) Unwrap() error { return e.Err }

// OnConflict is what a merge calls for every file both sides changed: a
// ConflictFunc, which is given the file at the merge bases, or a SidesFunc,
// which is given the two sides alone, so that for it no merge base is found
// and nothing at one is read, and a history or a base file past their bounds
// fails nothing. The repo keeps ours in the working tree unless the callback
// returns content, which is put at the path in its place; the callback may
// write theirs somewhere and return extra paths to stage.
type OnConflict interface {
	based() bool
	settle(path string, bases *Bases, ours, theirs []byte) (content []byte, extraPaths []string, err error)
}

// ConflictFunc is an OnConflict given, beside the two versions, the file at
// the merge bases of the two sides, folded as git folds them (Bases). Never
// index stage 1: with several merge bases git merges them into a virtual base
// first, and for a file both bases changed the binary driver's result there is
// the bases' own common ancestor's version, older than either; the callback is
// given what it needs to build that base its own way. The merge bases
// themselves are in git's fold order exactly; at an inner level two of one
// committer date may be in another order than git's, since no command line can
// name git's virtual commit (foldOrder), which matters only where a field has
// no base.
type ConflictFunc func(path string, bases *Bases, ours, theirs []byte) (content []byte, extraPaths []string, err error)

// SidesFunc is an OnConflict given the two versions alone.
type SidesFunc func(path string, ours, theirs []byte) (content []byte, extraPaths []string, err error)

func (f ConflictFunc) based() bool { return f != nil }
func (f SidesFunc) based() bool    { return false }

func (f ConflictFunc) settle(path string, bases *Bases, ours, theirs []byte) ([]byte, []string, error) {
	if f == nil {
		return nil, nil, nil
	}
	return f(path, bases, ours, theirs)
}

func (f SidesFunc) settle(path string, _ *Bases, ours, theirs []byte) ([]byte, []string, error) {
	if f == nil {
		return nil, nil, nil
	}
	return f(path, ours, theirs)
}

// Bases are a file at the merge bases of a merge, in the shape git folds the
// bases in (Fold), each version read by ID, nil where its commit lacks the
// file and empty where it holds a link, a folder, or a submodule at its path
// (fileAt): Versions at the merge bases themselves, none where the two sides
// share no history, and Under[k] the file at the fold under the k-th, nil
// where there is none. Over is set where the fold passed its bound, and only
// the versions at the merge bases themselves are then read.
type Bases struct {
	Versions [][]byte
	Under    []*Bases
	Over     bool
}

// maxBaseFile bounds one version of a file at a merge base, or at a commit
// of their fold, handed to a ConflictFunc.
const maxBaseFile = 16 << 20

// PullResult reports what Pull did. FetchErr is why the pull had to work
// from the local copy, nil where the fetch did not fail. Warning says that
// to a person. Conflicts are the files both sides changed whose conflict
// stands: ours kept, or something kept beside
// the file for resolution; a file the callback settled by content alone is
// not one.
type PullResult struct {
	Updated   bool     `json:"updated"`
	Conflicts []string `json:"conflicts,omitempty"`
	Warning   string   `json:"warning,omitempty"`
	FetchErr  error    `json:"-"`
}

// The command arguments and an error wrapping git's may both name the
// remote. Keep the cause available to errors.Is and errors.As.
type fetchError struct{ cause error }

func (e fetchError) Error() string { return withoutURLLogin(e.cause.Error()) }
func (e fetchError) Unwrap() error { return e.cause }

func failedFetch(cause error) PullResult {
	err := fetchError{cause}
	return PullResult{FetchErr: err, Warning: "fetch failed, working from the local copy: " + err.Error()}
}

func (r Repo) branch() string {
	if r.Branch == "" {
		return "main"
	}
	return r.Branch
}

// git runs one hardened call in the repo and returns its stdout. Only a
// fetch or a push of a remote that is a URL reads the global config, for
// the remote's credentials; everything else, commits and merges included,
// runs on the repo's own config and the identity passed here.
func (r Repo) git(ctx context.Context, args ...string) (string, error) {
	return r.gitIn(ctx, nil, args...)
}

// gitIn is git with stdin as the call's standard input.
func (r Repo) gitIn(ctx context.Context, stdin []byte, args ...string) (string, error) {
	return r.gitRun(ctx, stdin, nil, args...)
}

// gitWith is git with extra -c key=value pairs for this one call.
func (r Repo) gitWith(ctx context.Context, extra []string, args ...string) (string, error) {
	return r.gitRun(ctx, nil, extra, args...)
}

// gitRun is one hardened call in the repo: stdin as its standard input when
// not nil, extra as -c pairs beyond the identity and the held repository's
// own.
func (r Repo) gitRun(ctx context.Context, stdin []byte, extra []string, args ...string) (string, error) {
	p := local
	// A fetch or a push reads the global config for the remote's
	// credentials; one to a folder on this machine needs none, and runs on
	// no config but the repository's own, as every other local call does.
	if len(args) > 0 && (args[0] == "fetch" || args[0] == "push") {
		p = r.originProfile(ctx, args[0] == "push")
	}
	return r.gitAs(ctx, p, stdin, extra, args...)
}

// originProfile is the profile of a fetch or a push, each of which goes to
// origin, by origin's form (remoteProfile). A held repository's origin is
// the address the machine's config names, which the call is given; any
// other's is what its own config says, every address of it, the push
// addresses for a push. One that cannot be read is taken for a URL.
func (r Repo) originProfile(ctx context.Context, push bool) profile {
	if r.Held {
		return remoteProfile(r.Origin)
	}
	args := []string{"remote", "get-url", "--all"}
	if push {
		args = append(args, "--push")
	}
	out, err := r.gitAs(ctx, local, nil, nil, append(args, "origin")...)
	urls := lines(out)
	if err != nil || len(urls) == 0 {
		return network
	}
	for _, url := range urls {
		if remoteProfile(url) != local {
			return network
		}
	}
	return local
}

// gitAs is gitRun under the given profile.
func (r Repo) gitAs(ctx context.Context, p profile, stdin []byte, extra []string, args ...string) (string, error) {
	if err := r.held(ctx); err != nil {
		return "", err
	}
	parent, bounded := ctx, false
	if len(args) > 0 && (args[0] == "fetch" || args[0] == "push") {
		if r.Timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, r.Timeout)
			defer cancel()
			bounded = true
		}
	}
	config := []string{"user.name=" + r.Name, "user.email=" + r.Email}
	if r.Held {
		config = append(config, heldConfig...)
	}
	config = append(config, extra...)
	out, err := call{
		profile: p,
		dir:     r.Dir,
		config:  config,
		stdin:   stdin,
	}.run(ctx, args...)
	// Named only when it was this limit that ended the call, and not the
	// caller's own.
	if err != nil && bounded && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return out, fmt.Errorf("git %s did not finish in %s and was stopped, the remote did not answer in time: %w", args[0], r.Timeout, err)
	}
	return out, err
}

// heldConfig is pinned on every git call in a held repository. It holds no
// spare capacity, so that an append onto it makes an array of its own.
//
// No housekeeping is started (housekeepingOff): a commit, a merge, a fetch,
// or the receive-pack a push starts in the repository it lands in each starts
// git's maintenance run otherwise, which goes on in .git after the call that
// started it has returned. What the run does, and what is left unpacked
// without it, is in .saasy/blueprints/knowledge/gotchas.md ("No git a test
// starts may start git's housekeeping").
//
// No commit-graph file is read: it is a second account of which commit has
// which parents, and nothing holds it to the commits.
var heldConfig = slices.Clip(append(slices.Clone(housekeepingOff), "core.commitGraph=false"))

// housekeepingOff are the two keys that keep git from starting its
// maintenance run, which a commit, a merge, a fetch, and the receive-pack a
// push starts in the repository it lands in each start otherwise, and which
// goes on in .git after the call that started it has returned. What the run
// does, by git's version, and what is left unpacked without it, is in
// .saasy/blueprints/knowledge/gotchas.md ("No git a test starts may start
// git's housekeeping"). A receive-pack reads the config where it runs, never
// a pushing git's -c pairs, so no pair here reaches a repository a push
// lands in.
//
// They are pinned on a held repository's every call (heldConfig); on the
// fetch that fills a gate checkout, a folder removed once its gate has run;
// and on every fetch into a BuilderRepo's daemon checkout (EnsureCheckout,
// FetchRound, Collect), so that nothing a call started goes on in the
// checkout after it. A call appends them onto its own pairs and never takes
// this array for its own.
var housekeepingOff = []string{"gc.auto=0", "maintenance.auto=false"}

// mergeConfig is pinned on a merge that may meet a file both sides changed
// (MergeRef): the binary driver for every path that names none, and no
// rename detection. An attributes file in a tree would name a driver over
// the default (gitattributes(5): the tree's attributes come before the
// config's default), so the merge reads its attributes from the empty tree
// and no tree's file has a say (attr.tree, git 2.43; emptyTree).
func mergeConfig(emptyTree string) []string {
	return []string{"merge.default=binary", "merge.renames=false", "attr.tree=" + emptyTree}
}

// emptyTree is the ID of the tree with no entries in the repository's
// object format, which attr.tree takes for "no attributes".
func (r Repo) emptyTree(ctx context.Context) (string, error) {
	out, err := r.gitIn(ctx, []byte{}, "hash-object", "-t", "tree", "--stdin")
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(out)
	if !commitRe.MatchString(id) {
		return "", fmt.Errorf("git answered %q for the empty tree", printable(id, 80))
	}
	return id, nil
}

// held checks a held repository's own config, and nothing for any other.
// Every call through git does it; the calls that first ask whether there is
// an origin do it themselves, since HasRemote can only answer yes or no and
// would answer a refusal with "no origin".
//
// The remote is held to its form here too (CheckRemote): it reaches git as
// an argument, and only as a URL or an absolute path does it mean the same
// place from every folder.
func (r Repo) held(ctx context.Context) error {
	if !r.Held {
		return nil
	}
	if err := CheckRemote(r.Origin); err != nil {
		return fmt.Errorf("%s: %w", r.Dir, err)
	}
	return r.CheckOwnConfig(ctx, r.Origin)
}

// originRef is the ref the repository keeps origin's branch under, by its
// full name: a short one is looked for in other places of the git folder
// first.
func (r Repo) originRef() string { return "refs/remotes/origin/" + r.branch() }

// fetchArgs are the arguments of a fetch of origin. A held repository is
// fetched from the URL the machine's config names, with the refs written out:
// what its own git folder says origin is has no part in it. Neither kind
// writes FETCH_HEAD, which nothing reads and which could be a link to a file
// elsewhere.
func (r Repo) fetchArgs() []string {
	args := []string{"fetch", "--quiet", "--prune", "--no-write-fetch-head", "--no-recurse-submodules"}
	if r.Held && r.FetchRemoteTracking {
		return append(args, "--no-tags", "--", r.Origin, "+"+r.originRef()+":"+r.originRef())
	}
	if r.Held {
		return append(args, "--no-tags", "--", r.Origin, "+refs/heads/*:refs/remotes/origin/*")
	}
	return append(args, "origin")
}

// HasRemote reports whether the repository has an origin: for a held one,
// whether the machine's config names one.
func (r Repo) HasRemote(ctx context.Context) bool {
	if r.Held {
		return r.Origin != ""
	}
	_, err := r.git(ctx, "remote", "get-url", "origin")
	return err == nil
}

// Head returns the current commit, or "" on an unborn branch.
func (r Repo) Head(ctx context.Context) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		if exitCode(err) == 1 {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// OriginCommit is the commit the repository keeps origin's branch at
// (refs/remotes/origin/<branch>): the last one its fetch saw origin hold, or
// its push landed there; "" where it keeps none.
func (r Repo) OriginCommit(ctx context.Context) (string, error) {
	return r.localRef(ctx, r.originRef())
}

// Unpushed returns how many local commits origin does not have; 0 with no
// remote or no remote branch.
func (r Repo) Unpushed(ctx context.Context) (int, error) { return r.unpushed(ctx, "HEAD") }

// UnpushedAt is Unpushed counted at commit, one the caller read or made
// before, and not at the branch, which may have moved on since.
func (r Repo) UnpushedAt(ctx context.Context, commit string) (int, error) {
	if !commitRe.MatchString(commit) {
		return 0, fmt.Errorf("%q is not a commit ID", commit)
	}
	return r.unpushed(ctx, commit)
}

// unpushed is Unpushed counted at tip, HEAD or a commit's ID.
func (r Repo) unpushed(ctx context.Context, tip string) (int, error) {
	if err := r.held(ctx); err != nil {
		return 0, err
	}
	if !r.HasRemote(ctx) {
		return 0, nil
	}
	if _, err := r.git(ctx, "rev-parse", "--verify", "--quiet", r.originRef()); err != nil {
		head, herr := r.Head(ctx)
		if herr != nil || head == "" {
			return 0, nil
		}
		out, err := r.git(ctx, "rev-list", "--count", tip)
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(strings.TrimSpace(out))
	}
	out, err := r.git(ctx, "rev-list", "--count", r.originRef()+".."+tip)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// InProgressError is a repository whose git folder shows an operation left
// half done, by hand or by a git command that stopped on a conflict, or whose
// index holds paths unmerged with no entry of the git folder to show what
// left them.
type InProgressError struct {
	Dir string
	// What is the operation, Marker the entry of the git folder that shows
	// it, "" where only the index does, and Finish and Abort the commands
	// that end it each way.
	What, Marker, Finish, Abort string
	// Unmerged are the paths the index holds unmerged, where no marker
	// shows the operation.
	Unmerged []string
}

func (e *InProgressError) Error() string {
	shown := "its git folder holds " + e.Marker
	if e.Marker == "" {
		names := make([]string, len(e.Unmerged))
		for i, p := range e.Unmerged {
			names[i] = quoted(p)
		}
		shown = "its index holds " + strings.Join(names, ", ") + " unmerged, with no other mark of what left them: a stash pop or apply, a merge --squash, a checkout -m, or an apply --3way that stopped on a conflict"
	}
	return fmt.Sprintf("%s holds %s in progress (%s): finish it with %s, or abort it with %s, in that folder", cli.WrittenOut(e.Dir), e.What, shown, e.Finish, e.Abort)
}

// inProgress are the entries git keeps in a repository's git folder while an
// operation is under way, in the order they are looked for: an am keeps
// rebase-apply as a rebase does, with a file of its own in it; a sequence of
// cherry-picks or reverts keeps sequencer/ after a conflict of one of them
// committed by hand, once its own marker is gone; a bisect keeps its log.
var inProgress = []InProgressError{
	{What: "a rebase", Marker: "rebase-merge", Finish: "`git rebase --continue`", Abort: "`git rebase --abort`"},
	{What: "an am", Marker: "rebase-apply/applying", Finish: "`git am --continue`", Abort: "`git am --abort`"},
	{What: "a rebase", Marker: "rebase-apply", Finish: "`git rebase --continue`", Abort: "`git rebase --abort`"},
	{What: "a merge", Marker: "MERGE_HEAD", Finish: "`git commit` once its conflicts are resolved and added", Abort: "`git merge --abort`"},
	{What: "a cherry-pick", Marker: "CHERRY_PICK_HEAD", Finish: "`git cherry-pick --continue`", Abort: "`git cherry-pick --abort`"},
	{What: "a revert", Marker: "REVERT_HEAD", Finish: "`git revert --continue`", Abort: "`git revert --abort`"},
	{What: "a cherry-pick or revert sequence", Marker: "sequencer", Finish: "`git cherry-pick --continue` or `git revert --continue`, as it began", Abort: "`git cherry-pick --abort` or `git revert --abort`, as it began"},
	{What: "a bisect", Marker: "BISECT_LOG", Finish: "`git bisect good` or `git bisect bad` until it names the commit, then `git bisect reset`", Abort: "`git bisect reset`"},
}

// unmerged is the operation a repository's index shows by its unmerged paths
// alone.
var unmerged = InProgressError{What: "a conflict", Finish: "`git add` of each path once it is resolved (and, after a stash pop, `git stash drop`, since its stash is kept)", Abort: "`git reset --merge`"}

// NothingInProgress refuses a repository whose git folder shows a merge, a
// rebase, an am, a cherry-pick, a revert, a sequence of either, or a bisect in
// progress, or whose index holds a path unmerged, whatever left it
// (InProgressError): a pull would abort it or commit over it, taking another
// operation's conflict for its own, and whoever left it would lose their
// work. It reads the git folder, and the index through git, and writes
// nothing.
func (r Repo) NothingInProgress(ctx context.Context) error {
	if err := r.marked(); err != nil {
		return err
	}
	out, err := r.git(ctx, "ls-files", "--unmerged", "-z")
	if err != nil {
		return fmt.Errorf("looking in the index of %s for a path left unmerged: %w", cli.WrittenOut(r.Dir), err)
	}
	var paths []string
	for _, entry := range strings.Split(out, "\x00") {
		// "<mode> <object> <stage>\t<path>", a path's stages side by side.
		if _, p, ok := strings.Cut(entry, "\t"); ok && (len(paths) == 0 || paths[len(paths)-1] != p) {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	op := unmerged
	op.Dir, op.Unmerged = r.Dir, paths
	return &op
}

// marked is NothingInProgress of the git folder's entries alone, which runs
// no git.
func (r Repo) marked() error {
	gitDir := filepath.Join(r.Dir, ".git")
	for _, op := range inProgress {
		_, err := os.Lstat(filepath.Join(gitDir, filepath.FromSlash(op.Marker)))
		if err == nil {
			op.Dir = r.Dir
			return &op
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return fmt.Errorf("looking in %s for an operation in progress: %w", gitDir, err)
		}
	}
	return nil
}

// Pull brings origin's branch in. Fast-forward when possible; otherwise a
// merge commit. Files both sides changed are never merged by git's content
// merge: ours stays unless onConflict puts other content there, and the
// merge commits with what the callback staged (MergeRef). Network failure is
// a warning, not an error, so the caller works from the local copy.
func (r Repo) Pull(ctx context.Context, onConflict OnConflict) (PullResult, error) {
	var res PullResult
	if err := r.held(ctx); err != nil {
		return res, err
	}
	if !r.HasRemote(ctx) {
		return res, ErrNoRemote
	}
	if r.Held && r.FetchRemoteTracking {
		// The folder has no such ref while its origin has never been pushed
		// to: nothing to pull, and no failed fetch to warn of.
		at, err := remoteRefAs(ctx, local, r.Origin, r.originRef())
		if err != nil {
			return failedFetch(err), nil
		}
		if at == "" {
			return res, nil
		}
	}
	if _, err := r.git(ctx, r.fetchArgs()...); err != nil {
		return failedFetch(err), nil
	}
	remote := r.originRef()
	if _, err := r.git(ctx, "rev-parse", "--verify", "--quiet", remote); err != nil {
		return res, nil // empty remote: nothing to pull
	}
	return r.MergeRef(ctx, remote, "origin", onConflict)
}

// MergeRef brings the commit a ref of the repository points at into the
// branch: the branch is made at it when it has no commit, moved forward
// when it can be, and otherwise merged with a merge commit, with files both
// sides changed never merged by git's content merge: ours stays unless
// onConflict, which sees the two versions, and a ConflictFunc the file at
// the merge bases too (Bases), puts other content there, and the merge
// commits with what the callback staged. A callback's error aborts the
// merge, and the branch is where it was. It is what Pull does with origin's
// branch once fetched, and what the daemon does with the Architect's records
// once fetched into their own ref. what names the other side in the merge
// commit's message.
func (r Repo) MergeRef(ctx context.Context, ref, what string, onConflict OnConflict) (PullResult, error) {
	var res PullResult
	// Neither side may hold a repository inside it: git would run there under
	// that folder's own config, which nothing has checked (noSubmodules).
	if err := r.noSubmodules(ctx, ref); err != nil {
		return res, err
	}
	if err := r.noSubmodules(ctx, ""); err != nil {
		return res, err
	}
	head, err := r.Head(ctx)
	if err != nil {
		return res, err
	}
	if head == "" {
		if _, err := r.git(ctx, "checkout", "-q", "-B", r.branch(), ref); err != nil {
			return res, err
		}
		res.Updated = true
		return res, nil
	}
	if _, err := r.git(ctx, "merge", "--ff-only", "--quiet", ref); err == nil {
		after, _ := r.Head(ctx)
		res.Updated = after != head
		return res, nil
	}
	// Diverged. Merge; on conflicts, keep ours and let the callback keep
	// theirs. A file both sides changed is never merged by content, whatever
	// the hunks: git's binary driver is the default for every path, which
	// keeps ours and marks the conflict, so the merged file is one of the two
	// versions somebody wrote and checked, and never a third nobody did; and
	// no rename is looked for, so a file deleted on one side and a similar
	// one added is not read as one file moved.
	// --allow-unrelated-histories: two machines that each made their first
	// commit against an empty remote share no ancestor, yet are the same
	// logical repo.
	empty, err := r.emptyTree(ctx)
	if err != nil {
		return res, err
	}
	if _, err := r.gitWith(ctx, mergeConfig(empty), "merge", "--no-ff", "--no-edit", "--quiet", "--allow-unrelated-histories", ref); err == nil {
		res.Updated = true
		return res, nil
	}
	// Each path whole, as git holds it: with -z git quotes none, and a name
	// with a space or a byte past ASCII is not read as several.
	out, err := r.git(ctx, "diff", "--name-only", "-z", "--diff-filter=U", "--ignore-submodules=all")
	if err != nil {
		return res, r.cleanup(ctx, fmt.Errorf("merge failed without conflicts to resolve: %w", err), "merge", "--abort")
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return res, r.cleanup(ctx, errors.New("merge failed for a reason other than file conflicts; run git status in the repo"), "merge", "--abort")
	}
	var fold *Fold
	if onConflict != nil && onConflict.based() {
		if fold, err = r.mergingFold(ctx); err != nil {
			return res, r.cleanup(ctx, err, "merge", "--abort")
		}
	}
	var stage []string
	for _, p := range paths {
		// The file at the merge bases and their fold, read by ID and not from
		// stage 1 (the virtual base of several), for a callback that uses it.
		var bases *Bases
		if fold != nil {
			if bases, err = r.BasesAt(ctx, fold, p); err != nil {
				return res, r.cleanup(ctx, err, "merge", "--abort")
			}
		}
		ours, _ := r.git(ctx, "show", ":2:"+p)
		theirs, _ := r.git(ctx, "show", ":3:"+p)
		// A literal pathspec: a name holding a glob's characters matches
		// itself and no other file.
		if _, err := r.git(ctx, "checkout", "--ours", "--", ":(literal)"+p); err != nil {
			// Deleted on our side: keep theirs out of the tree, callback still sees it.
			if err := r.removeTheirs(p); err != nil {
				return res, r.cleanup(ctx, err, "merge", "--abort")
			}
		}
		stage = append(stage, p)
		settled := false
		if onConflict != nil {
			content, extra, cerr := onConflict.settle(p, bases, []byte(ours), []byte(theirs))
			if cerr != nil {
				return res, r.cleanup(ctx, cerr, "merge", "--abort")
			}
			if content != nil {
				if err := r.putMerged(p, content); err != nil {
					return res, r.cleanup(ctx, err, "merge", "--abort")
				}
				settled = len(extra) == 0
			}
			stage = append(stage, extra...)
		}
		if !settled {
			res.Conflicts = append(res.Conflicts, p)
		}
	}
	add := []string{"add", "--"}
	for _, p := range stage {
		add = append(add, ":(literal)"+p)
	}
	if _, err := r.git(ctx, add...); err != nil {
		return res, r.cleanup(ctx, err, "merge", "--abort")
	}
	msg := "sync: merge " + what + ", " + strconv.Itoa(len(paths)) + " file(s) both sides changed"
	if len(res.Conflicts) > 0 {
		msg += ", " + strconv.Itoa(len(res.Conflicts)) + " conflict(s) kept for resolution"
	}
	if _, err := r.git(ctx, "commit", "--quiet", "--no-edit", "-m", msg); err != nil {
		return res, r.cleanup(ctx, err, "merge", "--abort")
	}
	res.Updated = true
	return res, nil
}

// removeTheirs takes out of the work tree the file at p, which this side of
// a merge deleted and git left there with the other side's content. It is
// removed by its name in its folder, opened from the repository's folder held
// open, each folder on the way a plain one and never a link (safefs.OpenDir),
// as the studio's conflict copy is written: a link put on a folder of the path
// while the merge runs is refused, and the removal reaches nothing outside the
// repository. Nothing at p is no error, and a folder there, this side's own,
// is left as it is.
func (r Repo) removeTheirs(p string) error {
	root, err := os.OpenRoot(r.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	folder := root
	if dir := path.Dir(p); dir != "." {
		folder, err = safefs.OpenDir(root, dir, false)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("the merge stopped: a link was found on the way to %s, which this side deleted, or a folder there that cannot be opened as a plain one (%s), so nothing was removed. %s", quoted(p), cli.WrittenOut(err.Error()), mendPath)
		}
		defer folder.Close()
	}
	name := path.Base(p)
	info, err := folder.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir() {
		return nil
	}
	if err == nil {
		err = folder.Remove(name)
	}
	if err != nil {
		return fmt.Errorf("the merge stopped: %s, which this side deleted, could not be taken out of the work tree: %s", quoted(p), cli.WrittenOut(err.Error()))
	}
	return nil
}

// mendPath is how a merge stopped by what stands on a path of the work tree
// is mended, whichever command was merging: the studio's sync or the
// records'.
const mendPath = "Look at what stands on that path, put a plain folder back, and run again the command that was merging"

// putMerged puts content at the path p of the work tree, in place of what is
// there, as removeTheirs removes a file: through the repository's folder held
// open, each folder on the way a plain one and never a link
// (safefs.OpenDir), one that is missing made in the folder above it; the
// file written beside its place and renamed over it, so that a link at the
// name is replaced and not followed. A link put on a folder of the path while
// the merge runs is refused, and nothing outside the repository is written.
func (r Repo) putMerged(p string, content []byte) error {
	root, err := os.OpenRoot(r.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	folder := root
	if dir := path.Dir(p); dir != "." {
		folder, err = safefs.OpenDir(root, dir, true)
		if err != nil {
			return fmt.Errorf("the merge stopped: a link was found on the way to %s, whose merged content it was to write, or a folder there that cannot be opened or made as a plain one (%s), so nothing was written. %s", quoted(p), cli.WrittenOut(err.Error()), mendPath)
		}
		defer folder.Close()
	}
	// A fresh exclusive name, so that nothing already there is written over.
	tmp := ".merged-" + rand.Text()
	err = safefs.Create(folder, tmp, content, 0o644)
	if err == nil {
		if err = folder.Chmod(tmp, 0o644); err == nil {
			err = folder.Rename(tmp, path.Base(p))
		}
		if err != nil {
			_ = folder.Remove(tmp)
		}
	} else if !os.IsExist(err) {
		// Create may have made the file before a write failed.
		_ = folder.Remove(tmp)
	}
	if err != nil {
		return fmt.Errorf("the merge stopped: the merged content of %s could not be put in the work tree: %s", quoted(p), cli.WrittenOut(err.Error()))
	}
	return nil
}

// Commit stages paths (all changes when paths is empty) and commits with
// msg. Returns false when there was nothing to commit.
//
// With paths, the commit holds those paths and nothing else: whatever else
// is staged in the repository, left by a call that was cut short, is not
// carried under this message and identity.
func (r Repo) Commit(ctx context.Context, msg string, paths ...string) (bool, error) {
	return r.commit(ctx, msg, nil, paths)
}

// CommitChecked is Commit of every change with check made between the
// staging and the commit, once the index holds what the commit will: check
// reads it (Staged), and its error undoes the staging, as a failed commit's
// does, commits nothing, and is returned. git commits the index as staged,
// and the index is in the git folder, which no session can write, so what
// check saw is what is committed, whatever is written in the work tree after
// the staging.
func (r Repo) CommitChecked(ctx context.Context, msg string, check func(context.Context) error) (bool, error) {
	return r.commit(ctx, msg, check, nil)
}

// commit is Commit, with check, where it is not nil, made after the staging.
func (r Repo) commit(ctx context.Context, msg string, check func(context.Context) error, paths []string) (bool, error) {
	// What was staged for this commit is unstaged again when it fails, so a
	// later commit by someone else does not carry it. The files stay in the
	// work tree. The failure may be the caller's context ending, so the
	// unstaging does not depend on it.
	unstage := func(cause error) error {
		if len(paths) == 0 {
			return r.cleanup(ctx, cause, "reset", "--quiet")
		}
		return r.cleanup(ctx, cause, append([]string{"reset", "--quiet", "--"}, paths...)...)
	}
	// With a repository inside this one in the index, `git add` runs git in
	// that folder under its own config. So the index is looked at before
	// anything is staged, and again after: a folder with a git folder of its
	// own is staged as one, and is not committed.
	if err := r.noSubmodules(ctx, ""); err != nil {
		return false, err
	}
	checked := func() error {
		if check == nil {
			return nil
		}
		if err := check(ctx); err != nil {
			return unstage(err)
		}
		return nil
	}
	if len(paths) == 0 {
		if _, err := r.git(ctx, "add", "-A"); err != nil {
			return false, unstage(err)
		}
		if err := r.noSubmodules(ctx, ""); err != nil {
			return false, unstage(err)
		}
		if err := checked(); err != nil {
			return false, err
		}
		if _, err := r.git(ctx, "diff", "--cached", "--quiet", "--ignore-submodules=all"); err == nil {
			return false, nil
		}
		if _, err := r.git(ctx, "commit", "--quiet", "-m", msg); err != nil {
			return false, unstage(err)
		}
		return true, nil
	}
	if _, err := r.git(ctx, append([]string{"add", "-A", "--"}, paths...)...); err != nil {
		return false, unstage(err)
	}
	if err := r.noSubmodules(ctx, ""); err != nil {
		return false, unstage(err)
	}
	if err := checked(); err != nil {
		return false, err
	}
	if _, err := r.git(ctx, append([]string{"diff", "--cached", "--quiet", "--ignore-submodules=all", "--"}, paths...)...); err == nil {
		return false, nil
	}
	if _, err := r.git(ctx, append([]string{"commit", "--quiet", "-m", msg, "--"}, paths...)...); err != nil {
		return false, unstage(err)
	}
	return true, nil
}

// Tracked reports which of paths, relative to the repository's top folder,
// the index holds: a path neither the index nor the work tree holds is one
// `git add` refuses as matching no file.
func (r Repo) Tracked(ctx context.Context, paths ...string) (map[string]bool, error) {
	out, err := r.git(ctx, append([]string{"ls-files", "--cached", "-z", "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	held := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			held[p] = true
		}
	}
	return held, nil
}

// Staged lists the entries the index holds under folder, a path from the
// repository's top, "" for the whole index, at any depth: what a commit made
// now would hold there, each by its mode and the ID of the object git
// staged, Type blob, or commit for a submodule. An entry not merged yet is
// an error.
func (r Repo) Staged(ctx context.Context, folder string) ([]Entry, error) {
	args := []string{"ls-files", "--stage", "-z"}
	if folder = strings.TrimSuffix(folder, "/"); folder != "" {
		args = append(args, "--", ":(literal)"+folder+"/")
	}
	out, err := r.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, line := range strings.Split(out, "\x00") {
		if line == "" {
			continue
		}
		// "<mode> <object> <stage>\t<path>"
		meta, p, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || !commitRe.MatchString(fields[1]) {
			return nil, fmt.Errorf("git answered %s for an entry of the index", quoted(line))
		}
		if fields[2] != "0" {
			return nil, fmt.Errorf("the index holds %s unmerged: finish or abort the operation that left it in %s", quoted(p), cli.WrittenOut(r.Dir))
		}
		typ := "blob"
		if fields[0] == "160000" {
			typ = "commit"
		}
		entries = append(entries, Entry{Mode: fields[0], Type: typ, Object: fields[1], Path: p})
	}
	return entries, nil
}

// Push sends the branch to origin. A failure is a PushError so callers can
// warn and keep going. A repository that is taken from by fetching (NoPush)
// is not pushed: its commit stays for the daemon to take, and nothing is
// reported.
func (r Repo) Push(ctx context.Context) error {
	if err := r.held(ctx); err != nil {
		return err
	}
	if r.NoPush {
		return nil
	}
	if !r.HasRemote(ctx) {
		return ErrNoRemote
	}
	if !r.Held {
		if _, err := r.git(ctx, "push", "--quiet", "--no-recurse-submodules", "origin", "HEAD:"+r.branch()); err != nil {
			return &PushError{Err: err}
		}
		return nil
	}
	head, err := r.Head(ctx)
	if err != nil {
		return err
	}
	if head == "" {
		return nil
	}
	return r.PushCommit(ctx, head)
}

// PushCommit sends one commit of a held repository to origin's branch: to
// the URL the machine's config names, and to no remote the repository's own
// git folder defines. The ref the repository keeps origin's branch under is
// then set to the commit, as a push to a named remote would set it.
func (r Repo) PushCommit(ctx context.Context, commit string) error {
	if !commitRe.MatchString(commit) {
		return fmt.Errorf("%q is not a commit ID", commit)
	}
	if !r.Held || r.Origin == "" {
		return ErrNoRemote
	}
	if r.NoPush {
		return ErrNotPushed
	}
	if _, err := r.git(ctx, "push", "--quiet", "--no-recurse-submodules", "--", r.Origin, commit+":refs/heads/"+r.branch()); err != nil {
		return &PushError{Err: err}
	}
	// Not through a symbolic ref, should one have been put at the name.
	_, err := r.git(ctx, "update-ref", "--no-deref", r.originRef(), commit)
	return err
}

// CommitAndPush is Commit followed by Push when something was committed
// and a remote exists. The returned error is a PushError when only the
// push failed.
func (r Repo) CommitAndPush(ctx context.Context, msg string, paths ...string) (committed bool, err error) {
	committed, err = r.Commit(ctx, msg, paths...)
	if err != nil || !committed {
		return committed, err
	}
	if err := r.Push(ctx); err != nil && !errors.Is(err, ErrNoRemote) {
		return true, err
	}
	return true, nil
}

// Fetch brings origin's refs up to date and touches nothing else: HEAD, the
// index, and the work tree stay as they are. A ref for a branch origin does
// not have is removed: what the clone says of origin is then origin's word,
// and not a ref somebody left or put there.
func (r Repo) Fetch(ctx context.Context) error {
	if err := r.held(ctx); err != nil {
		return err
	}
	if !r.HasRemote(ctx) {
		return ErrNoRemote
	}
	_, err := r.git(ctx, r.fetchArgs()...)
	return err
}

// Uncommitted lists the paths that differ from HEAD, untracked files
// included, relative to the repo's top folder. It reads only: git is told not
// to take the lock it would use to refresh the index on the side. A nested
// repository is not entered: git would run there under that repository's own
// config.
func (r Repo) Uncommitted(ctx context.Context) ([]string, error) {
	out, err := r.git(ctx, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=all")
	if err != nil {
		return nil, err
	}
	paths := []string{}
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		paths = append(paths, e[3:])
		// A rename or a copy is followed by the path it came from.
		if e[0] == 'R' || e[0] == 'C' {
			i++
		}
	}
	return paths, nil
}

// UnpushedLog returns the subject lines of the local commits origin's branch
// does not have, newest first; none with no remote. With a remote that has no
// such branch yet, every local commit is unpushed.
func (r Repo) UnpushedLog(ctx context.Context) ([]string, error) {
	if err := r.held(ctx); err != nil {
		return nil, err
	}
	if !r.HasRemote(ctx) {
		return []string{}, nil
	}
	if head, err := r.Head(ctx); err != nil || head == "" {
		return []string{}, err
	}
	span := "HEAD"
	if _, err := r.git(ctx, "rev-parse", "--verify", "--quiet", r.originRef()); err == nil {
		span = r.originRef() + "..HEAD"
	}
	out, err := r.git(ctx, "log", "--format=%s", span)
	if err != nil {
		return nil, err
	}
	return lines(out), nil
}

// Behind returns how many commits origin's branch has that the local branch
// does not, as of the last fetch; 0 with no remote branch.
func (r Repo) Behind(ctx context.Context) (int, error) {
	if _, err := r.git(ctx, "rev-parse", "--verify", "--quiet", r.originRef()); err != nil {
		return 0, nil
	}
	head, err := r.Head(ctx)
	if err != nil {
		return 0, err
	}
	span := r.originRef()
	if head != "" {
		span = "HEAD.." + span
	}
	out, err := r.git(ctx, "rev-list", "--count", span)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

func lines(out string) []string {
	out = strings.TrimSpace(out)
	if out == "" {
		return []string{}
	}
	return strings.Split(out, "\n")
}

// Log returns the subject lines of the last n commits, newest first.
func (r Repo) Log(ctx context.Context, n int) ([]string, error) {
	out, err := r.git(ctx, "log", "--format=%s", "-n", strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return nil, nil
	}
	return strings.Split(out, "\n"), nil
}

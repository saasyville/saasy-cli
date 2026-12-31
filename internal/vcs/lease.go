package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// A ref off every branch, kept at origin and moved by a push that expects the
// ref's last-seen value: the daemon's lease. git's one atomic act across
// clones is the remote ref update, and `--force-with-lease=<ref>:<expect>` is
// how a push asks for it: the push lands when origin's ref holds <expect>, and
// is rejected when it holds anything else, so of two pushes made on the same
// reading one wins and the other is told so. With <expect> empty the ref must
// not exist yet. The same for a repository with no remote is `update-ref` with
// its old value.
//
// What such a ref points at is a commit saasy wrote, with no parent and one
// file, read back held to its IDs (atcommit.go). The ref is never a branch,
// and never a remote-tracking ref: nothing here can move main.

// ownRefRe is the shape of a ref of saasy's own off every branch, at origin or
// in a repository alone (kept.go): under refs/saasy/, each part a plain name.
var ownRefRe = regexp.MustCompile(`^refs/saasy(/[a-z][a-z0-9-]*)+$`)

// zeroID is git's "no object", in either hash's length as the repository
// uses it; update-ref takes the SHA-1 one for "the ref must not exist".
const zeroID = "0000000000000000000000000000000000000000"

// MaxOwnBlob bounds the file written and read under one of these refs.
const MaxOwnBlob = 64 << 10

// checkOwnRef holds ref to the refs this file and kept.go move.
func checkOwnRef(ref string) error {
	if !ownRefRe.MatchString(ref) {
		return fmt.Errorf("%q is not a ref saasy keeps of its own (refs/saasy/<name>); a branch or a remote's ref is never moved this way", printable(ref, 120))
	}
	return nil
}

// RefTakenError is a push, or a local update, that did not land because
// the ref did not hold the value it was expected to: somebody else moved it
// first. The caller reads the ref again and decides again; nothing is
// retried over the winner.
type RefTakenError struct {
	Ref string
	// Expected is the value the ref was expected to hold, "" for "not to
	// exist".
	Expected string
}

func (e *RefTakenError) Error() string {
	if e.Expected == "" {
		return fmt.Sprintf("%s was expected not to exist at origin, and it does: another push landed first", e.Ref)
	}
	return fmt.Sprintf("%s was expected to hold %s at origin, and it holds something else: another push landed first", e.Ref, short(e.Expected))
}

// RefAtOrigin asks origin which object the ref points at, and returns its
// ID, or "" when origin has no such ref. For a repository with no remote the
// repository's own ref is read. The answer is origin's own, over the wire,
// as RemoteHead's is.
func (r Repo) RefAtOrigin(ctx context.Context, ref string) (string, error) {
	if err := checkOwnRef(ref); err != nil {
		return "", err
	}
	if err := r.held(ctx); err != nil {
		return "", err
	}
	if !r.HasRemote(ctx) {
		return r.localRef(ctx, ref)
	}
	origin := r.Origin
	if !r.Held {
		out, err := r.git(ctx, "remote", "get-url", "origin")
		if err != nil {
			return "", err
		}
		origin = strings.TrimSpace(out)
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, remoteHeadTimeout)
	defer cancel()
	id, err := remoteRef(ctx, origin, ref)
	if err != nil && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("asking %s for %s: no answer in %s", origin, ref, remoteHeadTimeout)
	}
	return id, err
}

// FetchedRef reads the ref as the repository last fetched it from origin
// (FetchRef), "" when it never has: what a reader that cannot reach origin
// falls back on, saying so (`saasy serve status`). For a repository with no
// remote it is the ref itself, as RefAtOrigin's is.
func (r Repo) FetchedRef(ctx context.Context, ref string) (string, error) {
	if err := checkOwnRef(ref); err != nil {
		return "", err
	}
	if err := r.held(ctx); err != nil {
		return "", err
	}
	return r.localRef(ctx, ref)
}

// SetFetchedRef sets the repository's own copy of origin's ref, as a fetch
// would, to the commit to, "" deleting it: the daemon does so for every
// lease it lands at origin, so that a reader that cannot reach origin finds
// this machine's lease there (FetchedRef). For a repository with no remote
// the ref is origin's own, moved already, and nothing is done.
func (r Repo) SetFetchedRef(ctx context.Context, ref, to string) error {
	if err := checkOwnRef(ref); err != nil {
		return err
	}
	if to != "" && !commitRe.MatchString(to) {
		return fmt.Errorf("%q is not an object ID", printable(to, 80))
	}
	if err := r.held(ctx); err != nil {
		return err
	}
	if !r.HasRemote(ctx) {
		return nil
	}
	args := []string{"update-ref", "--no-deref", ref, to}
	if to == "" {
		args = []string{"update-ref", "--no-deref", "-d", ref}
	}
	_, err := r.git(ctx, args...)
	return err
}

// localRef reads a ref of the repository itself: "" when there is none.
func (r Repo) localRef(ctx context.Context, ref string) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		if exitCode(err) == 1 {
			return "", nil
		}
		return "", err
	}
	id := strings.TrimSpace(out)
	if !commitRe.MatchString(id) {
		return "", fmt.Errorf("%s holds %q, which is no object ID", ref, printable(id, 80))
	}
	return id, nil
}

// remoteRef asks the remote at url what the ref points at: "" for none.
// git runs in an empty folder of its own, with no repository's config, refs,
// or remotes in the answer, and with the global config only for a URL
// (remoteProfile).
func remoteRef(ctx context.Context, url, ref string) (string, error) {
	return remoteRefAs(ctx, remoteProfile(url), url, ref)
}

// remoteRefAs is remoteRef under the given profile: local for a folder on
// this machine, which needs no credentials and no global config.
func remoteRefAs(ctx context.Context, p profile, url, ref string) (string, error) {
	if err := CheckRemote(url); err != nil {
		return "", err
	}
	dir, err := emptyDir()
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	out, err := call{profile: p, dir: dir, env: []string{ceiling(dir)}}.run(ctx, "ls-remote", "--refs", "--", url, ref)
	if err != nil {
		return "", fmt.Errorf("asking %s for %s: %w", url, ref, err)
	}
	id := ""
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		got, name, ok := strings.Cut(line, "\t")
		if !ok || name != ref || !commitRe.MatchString(got) || id != "" {
			return "", fmt.Errorf("the answer of %s for %s cannot be read: %q", url, ref, printable(WithoutURLLogin(out), 200))
		}
		id = got
	}
	return id, nil
}

// FetchRef brings origin's ref into the repository under the same name, so
// that what it points at can be read here (ReadLeaseCommit). The ref that is
// written locally is for the objects to arrive; what origin holds is asked
// of origin (RefAtOrigin). Nothing to do for a repository with no remote.
func (r Repo) FetchRef(ctx context.Context, ref string) error {
	if err := checkOwnRef(ref); err != nil {
		return err
	}
	if err := r.held(ctx); err != nil {
		return err
	}
	if !r.HasRemote(ctx) {
		return nil
	}
	args := []string{"fetch", "--quiet", "--no-write-fetch-head", "--no-recurse-submodules", "--no-tags"}
	if r.Held {
		args = append(args, "--", r.Origin)
	} else {
		args = append(args, "origin")
	}
	_, err := r.git(ctx, append(args, "+"+ref+":"+ref)...)
	return err
}

// LeaseFile is the one file a lease commit's tree holds.
const LeaseFile = "lease.json"

// WriteLeaseCommit stores content as a commit of the repository, with no
// parent and a tree that holds content as LeaseFile alone, and returns the
// commit's ID. The remote keeps a ref only when it points at a commit (GitHub
// refuses a ref at a blob), and a commit with no parent leaves the ones before
// it unreachable once the ref moves on.
//
// Nothing goes through the index or a file on disk: the bytes go in with
// no path, so no attribute or filter has a say; the tree and the commit are
// built from the stored objects; and the commit is read back, each object
// held to its ID, and held to what was given before it is returned, as
// CommitFiles does.
func (r Repo) WriteLeaseCommit(ctx context.Context, content []byte) (string, error) {
	return r.writeOwnCommit(ctx, leaseOwn, content)
}

// ownFile is the one file of a commit that saasy writes for itself: its name,
// what an error calls it, and the commit's message.
type ownFile struct{ name, what, message string }

var leaseOwn = ownFile{name: LeaseFile, what: "lease", message: "saasy: the daemon lease"}

// writeOwnCommit is WriteLeaseCommit for whichever file f is.
func (r Repo) writeOwnCommit(ctx context.Context, f ownFile, content []byte) (string, error) {
	if len(content) > MaxOwnBlob {
		return "", fmt.Errorf("a %s of %d bytes is over the %d allowed", f.what, len(content), MaxOwnBlob)
	}
	like := ""
	format, err := r.git(ctx, "rev-parse", "--show-object-format")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(format) == "sha256" {
		like = strings.Repeat("0", 64)
	}
	id := objectID("blob", content, like)
	out, err := r.gitIn(ctx, content, "hash-object", "-w", "--no-filters", "-t", "blob", "--stdin")
	if err != nil {
		return "", fmt.Errorf("storing the %s: %w", f.what, err)
	}
	if strings.TrimSpace(out) != id {
		return "", fmt.Errorf("git stored the %s under the ID %s, and its bytes hash to %s", f.what, printable(strings.TrimSpace(out), 80), id)
	}
	if _, err := r.object(ctx, "blob", id, int64(len(content))); err != nil {
		return "", err
	}
	tree, err := r.makeTree(ctx, &treeNode{dirs: map[string]*treeNode{}, files: map[string]string{f.name: id}})
	if err != nil {
		return "", err
	}
	out, err = r.git(ctx, "commit-tree", tree, "-m", f.message)
	if err != nil {
		return "", fmt.Errorf("storing the %s's commit: %w", f.what, err)
	}
	commit := strings.TrimSpace(out)
	if !commitRe.MatchString(commit) {
		return "", fmt.Errorf("git answered %q for the %s's commit", printable(commit, 80), f.what)
	}
	// Read back, each object held to its ID, before anything points at it.
	got, not, err := r.ownEntry(ctx, f, commit)
	switch {
	case err != nil:
		return "", err
	case not != "":
		return "", fmt.Errorf("the %s's commit %s was not written as it was to be: %s", f.what, short(commit), not)
	case got.Object != id:
		return "", fmt.Errorf("the %s's commit %s holds %s as %s, which is not what was given", f.what, short(commit), f.name, short(got.Object))
	}
	return commit, nil
}

// NotLeaseCommitError is a ref that points at something that is not a
// lease commit: an object of another kind, a commit with parents, or one
// whose root tree does not hold LeaseFile alone as a regular file. It is
// told apart from an object that is missing or does not hash to its ID,
// which are the repository's trouble: this is somebody's ref, and the
// daemon takes it over only when told to.
type NotLeaseCommitError struct {
	ID  string
	Why string
}

func (e *NotLeaseCommitError) Error() string {
	return fmt.Sprintf("%s is not a lease commit: %s", short(e.ID), e.Why)
}

// ownEntry is the one entry that the root tree of a commit of f holds: a
// regular file of f's name, and nothing else, under a commit with no parent.
// not says why the commit is none of f, and err is the repository's trouble.
// Only the root tree is read, held to its ID: such a commit has no folders, and
// a walk of a crafted tree could be made to cost more than its read may.
func (r Repo) ownEntry(ctx context.Context, f ownFile, commit string) (e Entry, not string, err error) {
	tree, parents, err := r.commitObject(ctx, commit)
	if err != nil {
		var wrong *WrongTypeError
		if errors.As(err, &wrong) {
			return Entry{}, "it is a " + wrong.Got + ", not a commit", nil
		}
		return Entry{}, "", err
	}
	if len(parents) != 0 {
		return Entry{}, "it has parents, and a " + f.what + " commit has none", nil
	}
	entries, err := r.readTree(ctx, tree, maxTreeObject)
	if err != nil {
		return Entry{}, "", err
	}
	if len(entries) != 1 || entries[0].name != f.name || (entries[0].mode != "100644" && entries[0].mode != "100755") {
		return Entry{}, "its tree does not hold " + f.name + " alone, as a regular file", nil
	}
	return Entry{Mode: entries[0].mode, Type: "blob", Object: entries[0].id, Path: f.name}, "", nil
}

// ReadLeaseCommit reads the lease a commit holds: the commit and its root
// tree held to their IDs, the one file held to its entry's, at most
// MaxOwnBlob bytes. The objects must be in the repository: FetchRef brings
// origin's. A commit that is no lease commit, or a ref that points at
// something that is no commit, is a NotLeaseCommitError.
func (r Repo) ReadLeaseCommit(ctx context.Context, commit string) ([]byte, error) {
	e, not, err := r.ownEntry(ctx, leaseOwn, commit)
	if err != nil {
		return nil, err
	}
	if not != "" {
		return nil, &NotLeaseCommitError{ID: commit, Why: not}
	}
	return r.Blob(ctx, e, MaxOwnBlob)
}

// MoveRefAtOrigin points origin's ref at the object to, when origin's ref
// holds expect: "" for "the ref must not exist", and to "" to delete the
// ref. A ref that holds anything else is a RefTakenError and nothing is
// moved. For a repository with no remote the repository's own ref is moved,
// with the same expectation.
//
// The push sends the one object and names the one ref: no tags follow, no
// submodule is looked at, and nothing is signed. The global config is read,
// for a remote that is a URL, for its credentials and for nothing that
// changes the push.
func (r Repo) MoveRefAtOrigin(ctx context.Context, ref, to, expect string) error {
	if err := checkOwnRef(ref); err != nil {
		return err
	}
	for _, id := range []string{to, expect} {
		if id != "" && !commitRe.MatchString(id) {
			return fmt.Errorf("%q is not an object ID", printable(id, 80))
		}
	}
	if to == "" && expect == "" {
		return fmt.Errorf("deleting %s with no expected value would delete whatever is there", ref)
	}
	if err := r.held(ctx); err != nil {
		return err
	}
	if !r.HasRemote(ctx) {
		return r.moveLocalRef(ctx, ref, to, expect)
	}
	origin := "origin"
	if r.Held {
		origin = r.Origin
	}
	return r.pushRefExpecting(ctx, origin, ref, to, expect)
}

// pushRefExpecting is the push that moves one ref at origin from expect to
// to: the lease's (MoveRefAtOrigin) and the unattended claim's
// (PushCommitExpecting). A ref that holds anything but expect is a
// RefTakenError.
//
// The push sends the one object and names the one ref: no tags follow, no
// submodule is looked at, and nothing is signed. The global config is read,
// for a remote that is a URL, for its credentials and for nothing that
// changes the push.
func (r Repo) pushRefExpecting(ctx context.Context, origin, ref, to, expect string) error {
	refspec := to + ":" + ref
	args := []string{"push", "--porcelain", "--no-recurse-submodules", "--force-with-lease=" + ref + ":" + expect, "--", origin, refspec}
	out, err := r.gitWith(ctx, []string{"push.recurseSubmodules=no", "push.gpgSign=false", "push.followTags=false"}, args...)
	if err == nil {
		return nil
	}
	// With --porcelain the push says, per ref, whether it was rejected and
	// why. A lease that did not hold against the refs origin advertised is
	// "[rejected] (stale info)", the client's own check; one that held there
	// and lost at origin's update, because the ref moved in between, is
	// "[remote rejected] (incorrect old value provided)", or "(reference
	// already exists)" for a ref expected absent, the server's. Each is a
	// loss. Anything else, a hook, a remote that did not answer, is the error
	// it is, and the caller that must know asks origin what the ref holds
	// (daemon.Lease, ticket.Service.Transition). The line names the source as
	// "(delete)" for a delete, so it is matched on the ref alone.
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "!") || !strings.Contains(line, ":"+ref+"\t") {
			continue
		}
		if (strings.Contains(line, "[rejected]") && strings.Contains(line, "stale info")) ||
			(strings.Contains(line, "[remote rejected]") && (strings.Contains(line, "incorrect old value") || strings.Contains(line, "reference already exists"))) {
			return &RefTakenError{Ref: ref, Expected: expect}
		}
	}
	var ge *gitError
	if errors.As(err, &ge) && strings.TrimSpace(ge.Stderr) != "" {
		return fmt.Errorf("moving %s at %s: %s", ref, origin, firstLine(ge.Stderr))
	}
	return fmt.Errorf("moving %s at %s: %w", ref, origin, err)
}

// moveLocalRef is MoveRefAtOrigin for a repository with no remote.
func (r Repo) moveLocalRef(ctx context.Context, ref, to, expect string) error {
	var err error
	switch {
	case to == "":
		_, err = r.git(ctx, "update-ref", "--no-deref", "-d", ref, expect)
	case expect == "":
		_, err = r.git(ctx, "update-ref", "--no-deref", ref, to, zeroID)
	default:
		_, err = r.git(ctx, "update-ref", "--no-deref", ref, to, expect)
	}
	if err == nil {
		return nil
	}
	// update-ref says what the ref holds when its old value is not the
	// expected one ("is at X but expected Y"), "reference already exists"
	// when it was to be made and is there, and "unable to resolve
	// reference" when it was expected and is not there. Each is a loss. A
	// lock file left in the way ("Unable to create ... File exists") is
	// not, and stays the error it is.
	var ge *gitError
	if errors.As(err, &ge) && (strings.Contains(ge.Stderr, " is at ") || strings.Contains(ge.Stderr, "reference already exists") || strings.Contains(ge.Stderr, "unable to resolve reference")) {
		return &RefTakenError{Ref: ref, Expected: expect}
	}
	return fmt.Errorf("moving %s: %w", ref, err)
}

package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A repository that is never merged, and that is held to what its origin
// has: a charter. Pull (sync.go) makes a merge commit when two sides differ
// and keeps the local side of a conflict, which suits tickets and drafts.
// For a charter a merge nobody read would be a rule nobody chose, so these
// are the pieces its pull is made of.
//
// Which commit origin's branch is on is asked of origin itself, over the wire
// (RemoteHead), and carried through these calls as an ID. It is never taken
// from a ref in the repository's own git folder: whoever can write that folder
// can write the ref, and can keep a fetch from correcting it. With the ID from
// origin and every object read held to its ID (atcommit.go), what is read
// under origin's commit is what origin holds.

// RemoteHead asks the remote at url which commit its branch is on, and
// returns the commit's ID, or "" when the remote has no such branch. git is
// run in an empty folder of its own: no repository's config, refs, or
// remotes have any part in the answer.
func RemoteHead(ctx context.Context, url, branch string) (string, error) {
	if url == "" {
		return "", ErrNoRemote
	}
	// The URL goes to git as it is written: what it means is settled by its
	// form, and nothing on the disk is asked (CheckRemote).
	if err := CheckRemote(url); err != nil {
		return "", err
	}
	if branch == "" {
		branch = "main"
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, remoteHeadTimeout)
	defer cancel()
	id, err := remoteRef(ctx, url, "refs/heads/"+branch)
	// Named only when it was this limit that ended the call.
	if err != nil && parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("asking %s for its %s: no answer in %s", url, branch, remoteHeadTimeout)
	}
	return id, err
}

// remoteHeadTimeout bounds one question to a remote.
var remoteHeadTimeout = 2 * time.Minute

// emptyDir makes an empty folder for a git call that belongs to no
// repository, with every link in its path resolved, so that the ceiling set
// on it names the folder git sees.
func emptyDir() (string, error) {
	dir, err := os.MkdirTemp("", "saasy-git-")
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return real, nil
}

// ceiling is the environment entry that keeps a git call started in dir, a
// folder that is no repository, from taking a repository further up for its
// own, and that repository's config with it. git honours a ceiling only when
// it is above the folder it starts in, so the ceiling is dir's parent: git
// looks in dir, finds nothing, and stops.
func ceiling(dir string) string { return "GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir) }

// Has reports whether the repository holds the commit.
func (r Repo) Has(ctx context.Context, commit string) (bool, error) {
	if !commitRe.MatchString(commit) {
		return false, fmt.Errorf("%q is not a commit ID", commit)
	}
	if _, err := r.git(ctx, "cat-file", "-e", commit+"^{commit}"); err != nil {
		if exitCode(err) == 1 || exitCode(err) == 128 {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Standing is where a repository's branch stands against origin's.
type Standing struct {
	// Head is the branch's commit, "" before the first one. Origin is the
	// commit origin's branch is on, as origin said it, "" when origin has no
	// such branch.
	Head   string
	Origin string
	// Ahead counts the commits here that origin does not have, Behind the
	// ones origin has that are not here, as git counts them. They are for a
	// person to read. What must not be bent rests on Level.
	Ahead  int
	Behind int
}

// Level reports whether the branch is on the very commit origin's branch is
// on. It compares the two IDs and asks git nothing.
func (s Standing) Level() bool { return s.Head != "" && s.Head == s.Origin }

// Diverged reports whether each side has commits the other lacks.
func (s Standing) Diverged() bool { return s.Ahead > 0 && s.Behind > 0 }

// Standing reads where the branch stands against origin, the commit
// origin's branch is on (RemoteHead; "" for none). The repository must hold
// that commit: the caller has fetched.
func (r Repo) Standing(ctx context.Context, origin string) (Standing, error) {
	st := Standing{Origin: origin}
	if origin != "" && !commitRe.MatchString(origin) {
		return st, fmt.Errorf("%q is not a commit ID", origin)
	}
	var err error
	if st.Head, err = r.Head(ctx); err != nil {
		return st, err
	}
	count := func(span ...string) (int, error) {
		out, err := r.git(ctx, append([]string{"rev-list", "--count"}, span...)...)
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(strings.TrimSpace(out))
	}
	switch {
	case st.Head == st.Origin:
	case st.Head == "":
		st.Behind, err = count(st.Origin)
	case st.Origin == "":
		st.Ahead, err = count(st.Head)
	default:
		out, lerr := r.git(ctx, "rev-list", "--left-right", "--count", st.Head+"..."+st.Origin)
		if lerr != nil {
			return st, lerr
		}
		fields := strings.Fields(out)
		if len(fields) != 2 {
			return st, fmt.Errorf("git's count of the commits each side has cannot be read: %q", printable(out, 80))
		}
		if st.Ahead, err = strconv.Atoi(fields[0]); err == nil {
			st.Behind, err = strconv.Atoi(fields[1])
		}
	}
	// The counts are git's walk of the commit graph, which a file in the git
	// folder can bend. Two different commits with nothing between them is
	// such a walk: it is refused, never read as "level".
	if err == nil && st.Head != st.Origin && st.Ahead == 0 && st.Behind == 0 {
		return st, fmt.Errorf("%s: the branch is at %s and origin's is at %s, and git counts no commit that one has and the other lacks. The commits are not being read as they were made: look in %s/.git before anything else", r.Dir, shortOrNone(st.Head), shortOrNone(st.Origin), r.Dir)
	}
	return st, err
}

func shortOrNone(commit string) string {
	if commit == "" {
		return "no commit"
	}
	return short(commit)
}

// FastForwardTo moves the branch to the commit, and the work tree with it.
// It makes no commit: when the branch has a commit the target lacks, git
// refuses, and so it does when a file changed on disk is one the move would
// change. The caller reads where the branch arrived, and takes nothing from
// this call's success.
func (r Repo) FastForwardTo(ctx context.Context, commit string) error {
	if !commitRe.MatchString(commit) {
		return fmt.Errorf("%q is not a commit ID", commit)
	}
	// As in Pull: neither side may hold a repository inside it.
	if err := r.noSubmodules(ctx, commit); err != nil {
		return err
	}
	if err := r.noSubmodules(ctx, ""); err != nil {
		return err
	}
	head, err := r.Head(ctx)
	if err != nil {
		return err
	}
	if head == "" {
		_, err = r.git(ctx, "checkout", "-q", "-B", r.branch(), commit)
		return err
	}
	_, err = r.git(ctx, "merge", "--ff-only", "--quiet", commit)
	return err
}

// CurrentBranch names the branch HEAD is on, or "" when HEAD is a commit
// and no branch.
//
// HEAD on a ref that is not a branch (a tag, a remote's branch) is answered
// with the ref's full name, which is no branch's name: git's own short form
// would call refs/tags/main "main".
func (r Repo) CurrentBranch(ctx context.Context) (string, error) {
	out, err := r.git(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		if exitCode(err) == 1 {
			return "", nil
		}
		return "", err
	}
	ref := strings.TrimSpace(out)
	if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return branch, nil
	}
	return ref, nil
}

// StartOnBranch puts a repository that has no commit yet on the branch saasy
// syncs. A clone of an empty remote names its first branch as the remote or
// the user's own config says; with no commit, renaming it moves nothing.
func (r Repo) StartOnBranch(ctx context.Context) error {
	head, err := r.Head(ctx)
	if err != nil {
		return err
	}
	if head != "" {
		return fmt.Errorf("%s has commits: its branch is not renamed", r.Dir)
	}
	_, err = r.git(ctx, "symbolic-ref", "HEAD", "refs/heads/"+r.branch())
	return err
}

// ResetIndex rebuilds the index, whole, from the commit the branch is on:
// whatever was staged, and whatever an entry was told to ignore, is gone. The
// files on disk are not touched.
func (r Repo) ResetIndex(ctx context.Context) error {
	head, err := r.Head(ctx)
	if err != nil {
		return err
	}
	if head == "" {
		_, err = r.git(ctx, "read-tree", "--empty")
		return err
	}
	_, err = r.git(ctx, "read-tree", head)
	return err
}

// Unpushed is one commit the branch has that origin's does not.
type Unpushed struct {
	Commit  string `json:"commit"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
}

func (u Unpushed) String() string {
	return fmt.Sprintf("%s  %s  %s  %s", short(u.Commit), u.Date, u.Author, u.Subject)
}

// UnpushedCommits lists the commits the branch has that origin, the commit
// origin's branch is on ("" for none), does not: newest first, with who made
// each, when, and its subject, as the commit says them. At most max are
// listed. It is git's walk, for a person to read.
func (r Repo) UnpushedCommits(ctx context.Context, origin string, max int) ([]Unpushed, error) {
	head, err := r.Head(ctx)
	if err != nil || head == "" || head == origin {
		return nil, err
	}
	span := head
	if origin != "" {
		if !commitRe.MatchString(origin) {
			return nil, fmt.Errorf("%q is not a commit ID", origin)
		}
		span = origin + ".." + head
	}
	out, err := r.git(ctx, "log", "-z", "-n", strconv.Itoa(max), "--format=%H%x09%an <%ae>%x09%ad%x09%s", "--date=short", span)
	if err != nil {
		return nil, err
	}
	var list []Unpushed
	for _, rec := range strings.Split(out, "\x00") {
		fields := strings.SplitN(rec, "\t", 4)
		if len(fields) != 4 {
			continue
		}
		// Every field is what whoever made the commit wrote.
		list = append(list, Unpushed{Commit: fields[0], Author: printable(fields[1], 80), Date: printable(fields[2], 20), Subject: printable(fields[3], 120)})
	}
	return list, nil
}

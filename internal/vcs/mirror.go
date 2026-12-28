package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Mirror is a project's copy of its public repository (config.Paths.Mirror),
// which a publication writes its commit in and pushes from. It is fetched from
// the public repository alone, and never from a private one: what it holds is
// the public side's history and the files a publication writes into it, so no
// refspec, tag, or delta of a push from it can carry an object of a private
// history. Every call runs on the local profile, and every call that reaches
// the public repository is given Origin's URL and its header, as a Builder's
// repository is (Origin); the copy's own origin is Remote by name alone. The
// copy is held to it and to its own config (guard) by Ensure, and again at
// the start of Fetch, Write, and Push, before each reaches the public side or
// writes; TreeOf and Changed, which read objects the copy holds, and the
// calls Write makes once it has started, are not held again.
type Mirror struct {
	// Dir is the copy's folder.
	Dir string
	// Remote is the public repository's address as the charter names it.
	Remote string
	// Origin is asked for the URL and the credential's header before each call
	// that reaches the public repository.
	Origin Origin
	// Waiting, when set, is handed the line that says a fetch refused with a
	// credential its host has just made waits to be run again (fetchTried).
	Waiting func(line string)
}

// TreeFile is one file of the tree a publication writes: its path from the
// repository's top folder, git's mode for it (100644, 100755, or 120000 for a
// link), and its bytes, a link's being the path it points to.
type TreeFile struct {
	Path  string
	Mode  string
	Bytes []byte
}

// mirrorRef is where the copy keeps the public repository's main.
const mirrorRef = "refs/remotes/origin/main"

// Ensure makes the copy where it is not there, an empty repository on main
// whose origin is Remote, and holds it as it is (guard), as Fetch, Write, and
// Push do again at their start.
// under is the folder the copy's folder is made in, the project's: the copy's
// folder, and every folder between the two, is refused where it is a link,
// since saasy writes there by name.
func (m Mirror) Ensure(ctx context.Context, under string) error {
	rel, err := filepath.Rel(under, m.Dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("the copy of the public repository, %s, is not a folder under %s", m.Dir, under)
	}
	at := under
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		switch {
		case errors.Is(err, os.ErrNotExist) && at == m.Dir:
			if err := Init(ctx, m.Dir); err != nil {
				return fmt.Errorf("making the copy of the public repository: %w", err)
			}
			if _, err := m.local().run(ctx, "config", "remote.origin.url", m.Remote); err != nil {
				return fmt.Errorf("making the copy of the public repository: %w", err)
			}
			return m.guard(ctx)
		case err != nil:
			return fmt.Errorf("the copy of the public repository: %w", err)
		case info.Mode()&os.ModeSymlink != 0 || !info.IsDir():
			return fmt.Errorf("%s, on the way to the copy of the public repository, is a link or no folder: saasy makes the copy in a folder of its own, and writes nothing through a link. Move it away, and the copy is made again", at)
		}
	}
	return m.guard(ctx)
}

// guard holds the copy to what saasy made: its origin Remote, and its git
// folder and own config as a held repository's are held (CheckOwnConfig), so
// that no key of its config sends a fetch to another place or names a command.
func (m Mirror) guard(ctx context.Context) error {
	out, err := call{profile: local, dir: m.Dir, env: []string{ceiling(m.Dir)}}.run(ctx, "config", "--local", "--get", "remote.origin.url")
	if got := strings.TrimSpace(out); err != nil || got != m.Remote {
		return fmt.Errorf("the copy of the public repository at %s has the origin %q, and the charter's [mirror] names %s: a copy whose origin is another repository is not fetched or pushed from. Move it away, and it is made again for the charter's remote", m.Dir, printable(got, 200), m.Remote)
	}
	return Repo{Dir: m.Dir}.CheckOwnConfig(ctx, m.Remote)
}

// local is a call in the copy that reaches nothing, with no housekeeping and
// no commit-graph file read, as a held repository's every call is made.
func (m Mirror) local() call {
	return call{profile: local, dir: m.Dir, config: heldConfig}
}

// reach is a call in the copy that reaches the public repository, and the URL
// it reaches it at.
func (m Mirror) reach(ctx context.Context) (call, string, error) {
	to, err := m.Origin(ctx)
	if err != nil {
		return call{}, "", fmt.Errorf("no credential to reach %s with: %w", m.Remote, err)
	}
	env, err := headerEnv(to.URL, to.Header)
	if err != nil {
		return call{}, "", err
	}
	c := m.local()
	c.env, c.minted = env, to.Minted
	return c, to.URL, nil
}

// Fetch brings the public repository's branches into the copy, and returns
// the commit its main is at, "" for a repository with none. A branch the
// public side no longer has is taken out, so the answer is the public side's
// word. No tag is fetched.
func (m Mirror) Fetch(ctx context.Context) (string, error) {
	if err := m.guard(ctx); err != nil {
		return "", err
	}
	fetch, addr, err := m.reach(ctx)
	if err != nil {
		return "", err
	}
	if err := fetchTried(ctx, m.Waiting, "the fetch of "+m.Remote, fetch, "fetch", "--quiet", "--prune", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", addr, "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return "", fmt.Errorf("fetching %s into its copy: %w", m.Remote, err)
	}
	out, err := m.local().run(ctx, "rev-parse", "--verify", "--quiet", mirrorRef+"^{commit}")
	if exitCode(err) == 1 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// TreeOf is the tree a commit of the copy names, the commit held to its ID.
func (m Mirror) TreeOf(ctx context.Context, commit string) (string, error) {
	return Repo{Dir: m.Dir}.TreeOf(ctx, commit)
}

// Changed lists the paths whose entry differs between two commits of the
// copy, "" standing for no commit (ChangedBetween).
func (m Mirror) Changed(ctx context.Context, from, to string) ([]Change, error) {
	return Repo{Dir: m.Dir}.ChangedBetween(ctx, from, to)
}

// Write makes one commit in the copy from files: each file's bytes stored as
// they are, through no filter, attribute, or ignore rule, since no working
// tree or index is read, and each kept at its mode; its parent parent, ""
// for none; its message message; its author and committer name and email,
// both dated now at +0000 whatever the machine's time zone, so that a public
// commit says nothing of where it was made. Nothing points at it: Push sends
// it. It returns the commit and its tree.
func (m Mirror) Write(ctx context.Context, files []TreeFile, parent, message, name, email string) (commit, tree string, err error) {
	if err := m.guard(ctx); err != nil {
		return "", "", err
	}
	root := &modeNode{dirs: map[string]*modeNode{}, files: map[string]string{}}
	for _, f := range files {
		if f.Path == "" || path.Clean(f.Path) != f.Path || strings.HasPrefix(f.Path, "/") || strings.HasPrefix(f.Path, "../") || strings.Contains(f.Path, "\x00") {
			return "", "", fmt.Errorf("%q is not a plain path inside the repository", printable(f.Path, 120))
		}
		if f.Mode != "100644" && f.Mode != "100755" && f.Mode != "120000" {
			return "", "", fmt.Errorf("%s has the mode %s, and a publication writes a regular file, an executable, or a link", printable(f.Path, 120), f.Mode)
		}
		out, err := m.local().stdinRun(ctx, f.Bytes, "hash-object", "-w", "--no-filters", "-t", "blob", "--stdin")
		if err != nil {
			return "", "", fmt.Errorf("storing %s: %w", printable(f.Path, 120), err)
		}
		id := strings.TrimSpace(out)
		if id != objectID("blob", f.Bytes, id) {
			return "", "", fmt.Errorf("git stored %s under the ID %s, which its bytes do not hash to", printable(f.Path, 120), printable(id, 80))
		}
		parts := strings.Split(f.Path, "/")
		node := root
		for _, part := range parts[:len(parts)-1] {
			if node.dirs[part] == nil {
				node.dirs[part] = &modeNode{dirs: map[string]*modeNode{}, files: map[string]string{}}
			}
			node = node.dirs[part]
		}
		node.files[parts[len(parts)-1]] = f.Mode + " blob " + id
	}
	if tree, err = m.makeTree(ctx, root); err != nil {
		return "", "", err
	}
	args := []string{"commit-tree", tree}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	c := m.local()
	c.config = append(append([]string{}, c.config...), "user.name="+name, "user.email="+email)
	// git dates a commit in the zone TZ names. The call's own variables come
	// after the process's (gitEnv), so this one stands in place of the
	// machine's; UTC0 is UTC in TZ's own form, which needs no zone database.
	c.env = append(append([]string{}, c.env...), "TZ=UTC0")
	out, err := c.run(ctx, append(args, "-m", message)...)
	if err != nil {
		return "", "", err
	}
	commit = strings.TrimSpace(out)
	got, parents, err := Repo{Dir: m.Dir}.commitObject(ctx, commit)
	switch {
	case err != nil:
		return "", "", err
	case got != tree || (parent == "") != (len(parents) == 0) || (parent != "" && (len(parents) != 1 || parents[0] != parent)):
		return "", "", fmt.Errorf("the commit %s git made names the tree %s and the parents %v, and it was to name %s and %q alone", short(commit), short(got), parents, short(tree), parent)
	}
	return commit, tree, nil
}

// modeNode is one folder of the files Write was given, each file by its
// tree line's mode, type, and ID.
type modeNode struct {
	dirs  map[string]*modeNode
	files map[string]string
}

// makeTree stores a folder as a tree object, its folders first.
func (m Mirror) makeTree(ctx context.Context, n *modeNode) (string, error) {
	var lines []string
	for name, entry := range n.files {
		if n.dirs[name] != nil {
			return "", fmt.Errorf("%q is both a file and a folder", printable(name, 120))
		}
		lines = append(lines, entry+"\t"+name)
	}
	for name, dir := range n.dirs {
		id, err := m.makeTree(ctx, dir)
		if err != nil {
			return "", err
		}
		lines = append(lines, "040000 tree "+id+"\t"+name)
	}
	sort.Strings(lines)
	var in strings.Builder
	for _, line := range lines {
		in.WriteString(line)
		in.WriteByte(0)
	}
	out, err := m.local().stdinRun(ctx, []byte(in.String()), "mktree", "-z")
	if err != nil {
		return "", fmt.Errorf("storing a tree: %w", err)
	}
	id := strings.TrimSpace(out)
	if !commitRe.MatchString(id) {
		return "", fmt.Errorf("git answered %q for a tree", printable(id, 80))
	}
	return id, nil
}

// LandedError is Push's failure once the public repository has taken the
// commit: any other error of it leaves that unknown or undone.
type LandedError struct{ Err error }

func (e *LandedError) Error() string { return e.Err.Error() }

func (e *LandedError) Unwrap() error { return e.Err }

// Push sends commit to the public repository's main, by name and never
// forced, so that the public side takes it only on top of what it holds; no
// tag and no other ref goes with it. The copy's own record of the public
// main is then set to it.
func (m Mirror) Push(ctx context.Context, commit string) error {
	if !commitRe.MatchString(commit) {
		return fmt.Errorf("%q is not a commit ID", printable(commit, 80))
	}
	if err := m.guard(ctx); err != nil {
		return err
	}
	push, addr, err := m.reach(ctx)
	if err != nil {
		return err
	}
	if _, err := push.run(ctx, "push", "--quiet", "--no-recurse-submodules", "--", addr, commit+":refs/heads/main"); err != nil {
		return fmt.Errorf("pushing %s to the main of %s: %w", short(commit), m.Remote, err)
	}
	if _, err := m.local().run(ctx, "update-ref", "--no-deref", mirrorRef, commit); err != nil {
		return &LandedError{err}
	}
	return nil
}

// stdinRun is run with stdin as the call's standard input.
func (c call) stdinRun(ctx context.Context, stdin []byte, args ...string) (string, error) {
	c.stdin = stdin
	return c.run(ctx, args...)
}

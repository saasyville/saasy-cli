package vcs

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
)

// CommitFiles commits exactly the given files, with exactly the given
// bytes, on top of before ("" for a repository with no commit), and moves
// the branch to the new commit. It returns the commit.
//
// It is for a repository whose commit must be what somebody checked, byte for
// byte: a charter. `git add` followed by `git commit` commits what the index
// and the repository's attributes make of the files, which is not always what
// the files hold: an attribute in the git folder can have a file stored in
// another encoding, and an entry of the index can be told to ignore the file
// on disk. So nothing here goes through the index or a file on disk. Each
// file's bytes are handed to git as an object, the tree and the commit are
// built from those objects, and the commit is read back, each object held to
// its ID, before the branch is moved: what the commit holds is then the bytes
// that were given, or the branch does not move.
//
// The branch is moved only from before: when it has moved meanwhile, git
// refuses. The index is then rebuilt from the new commit; the files on disk
// are not touched.
func (r Repo) CommitFiles(ctx context.Context, before string, files map[string][]byte, message string) (string, error) {
	if before != "" && !commitRe.MatchString(before) {
		return "", fmt.Errorf("%q is not a commit ID", before)
	}
	if strings.TrimSpace(message) == "" {
		return "", fmt.Errorf("a commit needs a message")
	}
	like := before
	if like == "" {
		// With no commit to tell by, the repository says which hash its IDs
		// are made with.
		format, err := r.git(ctx, "rev-parse", "--show-object-format")
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(format) == "sha256" {
			like = strings.Repeat("0", 64)
		}
	}
	want := map[string]string{}
	root := &treeNode{dirs: map[string]*treeNode{}, files: map[string]string{}}
	for name, content := range files {
		if name == "" || path.Clean(name) != name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") || name == ".." || name == "." || strings.ContainsAny(name, "\x00\n\t") {
			return "", fmt.Errorf("%q is not a plain path inside the repository", printable(name, 120))
		}
		parts := strings.Split(name, "/")
		for _, part := range parts {
			if strings.EqualFold(part, ".git") {
				return "", fmt.Errorf("%q names git's own folder", printable(name, 120))
			}
		}
		id := objectID("blob", content, like)
		// The bytes go in on standard input, with no path: no attribute and
		// no filter has a say in what is stored.
		out, err := r.gitIn(ctx, content, "hash-object", "-w", "--no-filters", "-t", "blob", "--stdin")
		if err != nil {
			return "", fmt.Errorf("storing %s: %w", name, err)
		}
		if strings.TrimSpace(out) != id {
			return "", fmt.Errorf("git stored %s under the ID %s, and its bytes hash to %s", name, printable(strings.TrimSpace(out), 80), id)
		}
		// git does not write an object whose name is already in the store,
		// whatever bytes are under it. So the object is read back and held
		// to its ID before a commit names it: a commit that pointed at
		// other bytes could be made and never read.
		if _, err := r.object(ctx, "blob", id, int64(len(content))); err != nil {
			return "", fmt.Errorf("storing %s: %w", name, err)
		}
		want[name] = id
		node := root
		for _, part := range parts[:len(parts)-1] {
			if _, clash := node.files[part]; clash {
				return "", fmt.Errorf("%q is both a file and a folder", printable(part, 120))
			}
			if node.dirs[part] == nil {
				node.dirs[part] = &treeNode{dirs: map[string]*treeNode{}, files: map[string]string{}}
			}
			node = node.dirs[part]
		}
		leaf := parts[len(parts)-1]
		if node.dirs[leaf] != nil {
			return "", fmt.Errorf("%q is both a file and a folder", printable(leaf, 120))
		}
		node.files[leaf] = id
	}
	tree, err := r.makeTree(ctx, root)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree}
	if before != "" {
		args = append(args, "-p", before)
	}
	out, err := r.git(ctx, append(args, "-m", message)...)
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(out)
	if !commitRe.MatchString(commit) {
		return "", fmt.Errorf("git answered %q for the new commit", printable(commit, 80))
	}

	// Read back, each object held to its ID, before anything points at it.
	_, parents, err := r.commitObject(ctx, commit)
	if err != nil {
		return "", err
	}
	if (before == "" && len(parents) != 0) || (before != "" && (len(parents) != 1 || parents[0] != before)) {
		return "", fmt.Errorf("the new commit %s has the parents %v, and it was to follow %q and nothing else", short(commit), parents, before)
	}
	entries, err := r.TreeAt(ctx, commit)
	if err != nil {
		return "", err
	}
	if len(entries) != len(want) {
		return "", fmt.Errorf("the new commit %s holds %d files, and %d were given", short(commit), len(entries), len(want))
	}
	for _, e := range entries {
		if id, ok := want[e.Path]; !ok || e.Mode != "100644" || e.Object != id {
			return "", fmt.Errorf("the new commit %s holds %s as %s %s, which is not the file that was given", short(commit), printable(e.Path, 120), e.Mode, short(e.Object))
		}
	}

	ref := "refs/heads/" + r.branch()
	if _, err := r.git(ctx, "update-ref", "-m", "saasy: "+firstLine(message), ref, commit, before); err != nil {
		return "", fmt.Errorf("moving %s to the new commit %s: %w (it is moved only from %q: something else moved it meanwhile)", r.branch(), short(commit), err, before)
	}
	// The index, whole, from the commit: whatever was staged, and whatever an
	// entry was told to ignore, is gone.
	if _, err := r.git(ctx, "read-tree", commit); err != nil {
		return commit, fmt.Errorf("the commit %s is made and the branch is on it; the index of %s could not be rebuilt from it (%w): run `git -C %s read-tree HEAD`", short(commit), r.Dir, err, r.Dir)
	}
	return commit, nil
}

// treeNode is one folder of the files CommitFiles was given.
type treeNode struct {
	dirs  map[string]*treeNode
	files map[string]string
}

// makeTree stores a folder as a tree object, its folders first, and returns
// the tree's ID.
func (r Repo) makeTree(ctx context.Context, n *treeNode) (string, error) {
	var lines []string
	for name, id := range n.files {
		lines = append(lines, "100644 blob "+id+"\t"+name)
	}
	for name, dir := range n.dirs {
		id, err := r.makeTree(ctx, dir)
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
	out, err := r.gitIn(ctx, []byte(in.String()), "mktree", "-z")
	if err != nil {
		return "", fmt.Errorf("storing a tree: %w", err)
	}
	id := strings.TrimSpace(out)
	if !commitRe.MatchString(id) {
		return "", fmt.Errorf("git answered %q for a tree", printable(id, 80))
	}
	return id, nil
}

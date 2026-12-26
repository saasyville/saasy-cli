package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Change is one path a ticket branch changes against its base commit.
type Change struct {
	// Path is relative to the repo's top folder, with forward slashes, as git
	// holds it. It is Builder-written text and may hold any byte but NUL.
	Path string `json:"path"`
	// Status is A (added), M (modified), D (deleted), or T (the type changed:
	// a file became a link, or the reverse). A rename is a deletion and an
	// addition.
	Status string `json:"status"`
	// Added and Deleted are line counts; both zero for a binary file.
	Added   int  `json:"added"`
	Deleted int  `json:"deleted"`
	Binary  bool `json:"binary,omitempty"`
}

// gateRef is the one ref a gate checkout holds: the verified commit it was
// made from.
const gateRef = "refs/saasy/gate"

// overlayBatch bounds how many paths one git call is handed.
const overlayBatch = 100

// NotVerified is why the daemon's checkout does not hold a commit as its
// branch's verified one.
type NotVerified string

const (
	// NotVerifiedYet is a branch with no verified commit: never collected, or
	// cleared since by a later run of its ticket.
	NotVerifiedYet NotVerified = "no commit verified"
	// VerifiedAtAnother is a branch whose verified commit is another one.
	VerifiedAtAnother NotVerified = "another commit verified"
	// NotOnItsBase is a commit that is not built on the base it names.
	NotOnItsBase NotVerified = "not on its base"
	// BaseNotOrigins is a base that is no commit of origin's base branch.
	BaseNotOrigins NotVerified = "a base not origin's"
)

// NotVerifiedError is the checkout's answer that it does not hold Tip, on
// Base, as Branch's verified commit. A git command that failed is never one:
// it says nothing of the commit, and may answer when it is asked again.
type NotVerifiedError struct {
	Why               NotVerified
	Branch, Tip, Base string
	// Held is the commit held as verified, under VerifiedAtAnother alone.
	Held string
	// BaseBranch is origin's branch the base is held to.
	BaseBranch string
}

func (e *NotVerifiedError) Error() string {
	switch e.Why {
	case NotVerifiedYet:
		return fmt.Sprintf("Collect has not verified %s since the branch was created; collect the branch first", e.Branch)
	case VerifiedAtAnother:
		return fmt.Sprintf("Collect verified %s at %s, not at %s; collect the branch again", e.Branch, short(e.Held), short(e.Tip))
	case NotOnItsBase:
		return fmt.Sprintf("%s is not built on the base commit %s it names", e.Branch, short(e.Base))
	case BaseNotOrigins:
		return fmt.Sprintf("the base commit %s that %s names is not a commit of origin's %s", short(e.Base), e.Branch, e.BaseBranch)
	}
	return fmt.Sprintf("%s is not held as verified at %s: %s", e.Branch, short(e.Tip), e.Why)
}

// verified refuses a Collected that is not what Collect last verified for its
// branch. The gate reads and checks out only that commit, as Push sends only
// that commit. The refusal is a *NotVerifiedError where git showed that the
// checkout does not hold it, and a plain error for a branch or an ID of the
// wrong form and for a read that failed.
func (r BuilderRepo) verified(ctx context.Context, c Collected) error {
	name := c.Branch.Name
	if !r.ownsFor(name, c.Branch.Ticket) || !commitRe.MatchString(c.Tip) || !commitRe.MatchString(c.Branch.Base) {
		return fmt.Errorf("%+v is not a branch of builder %q and that ticket, among its %s, that Collect returned with commit IDs", c.Branch, r.Builder, r.owned())
	}
	refused := func(why NotVerified, held string) error {
		return &NotVerifiedError{Why: why, Branch: name, Tip: c.Tip, Base: c.Branch.Base, Held: held, BaseBranch: r.baseBranch()}
	}
	git := r.checkout(local)
	verified, err := r.revParse(ctx, verifiedRef+name)
	if exitCode(err) == 1 {
		// rev-parse exits 1 for a ref that is not there, and for one that
		// stands and whose commit cannot be opened. show-ref exits 2 for the
		// first alone.
		if _, stands := git.run(ctx, "show-ref", "--exists", verifiedRef+name); exitCode(stands) == 2 {
			return refused(NotVerifiedYet, "")
		}
	}
	switch {
	case err != nil:
		return fmt.Errorf("reading the commit verified for %s: %w", name, err)
	case verified != c.Tip:
		return refused(VerifiedAtAnother, verified)
	}
	// The base is what the gate takes its commands and its diff from, so it
	// is held to the one thing that can be checked of it here: the verified
	// commit is built on it. A Collected read back from a record is not
	// taken at its word.
	if _, err := git.run(ctx, "merge-base", "--is-ancestor", c.Branch.Base, c.Tip); err != nil {
		if exitCode(err) != 1 {
			// merge-base fails for a base that names no commit as it does for
			// one it cannot open, and no question about the base alone tells
			// the two apart: git answers for an object whose folder is closed
			// as for one that is not there. The commit's history does: read to
			// its end, it lists the base, or the base is no part of it.
			history, unread := git.run(ctx, "rev-list", c.Tip)
			if unread != nil || slices.Contains(strings.Fields(history), c.Branch.Base) {
				return fmt.Errorf("checking %s against its base %s: %w", name, short(c.Branch.Base), err)
			}
		}
		return refused(NotOnItsBase, "")
	}
	// And the base is a commit of the base branch as origin has it: a commit
	// of the Builder's own, named as the base, would have the branch judged
	// by its own gate settings.
	if _, err := git.run(ctx, "merge-base", "--is-ancestor", c.Branch.Base, "refs/remotes/origin/"+r.baseBranch()); err != nil {
		if exitCode(err) != 1 {
			return fmt.Errorf("checking the base %s of %s against origin's %s: %w", short(c.Branch.Base), name, r.baseBranch(), err)
		}
		return refused(BaseNotOrigins, "")
	}
	return nil
}

// Changes lists what a collected branch changes against its base, by path,
// with line counts. It reads the two commits in the daemon checkout; nothing
// of the Builder's clone is touched.
func (r BuilderRepo) Changes(ctx context.Context, c Collected) ([]Change, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if err := r.verified(ctx, c); err != nil {
		return nil, fmt.Errorf("reading the changes of a branch: %w", err)
	}
	// Plumbing, tree against tree: no rename detection, no external diff
	// program, no text conversion, whatever a config says. Attributes, which
	// decide what counts as a binary file, are read from the base commit:
	// not from the branch, which would be marking its own files, and not
	// from the daemon checkout's work tree, which holds whatever commit it
	// was last left at.
	git := call{profile: local, dir: r.Checkout, env: []string{"GIT_ATTR_SOURCE=" + c.Branch.Base}, group: r.OwnGroup}
	diff := []string{"diff-tree", "-r", "--no-renames", "--no-ext-diff", "--no-textconv", "-z"}
	status, err := git.run(ctx, append(diff, "--name-status", c.Branch.Base, c.Tip)...)
	if err != nil {
		return nil, fmt.Errorf("listing the files %s changes: %w", c.Branch.Name, err)
	}
	counts, err := git.run(ctx, append(diff, "--numstat", c.Branch.Base, c.Tip)...)
	if err != nil {
		return nil, fmt.Errorf("counting the lines %s changes: %w", c.Branch.Name, err)
	}
	changes, err := parseNameStatus(status)
	if err != nil {
		return nil, err
	}
	byPath := map[string]int{}
	for i, ch := range changes {
		byPath[ch.Path] = i
	}
	seen := 0
	for _, rec := range strings.Split(counts, "\x00") {
		if rec == "" {
			continue
		}
		fields := strings.SplitN(rec, "\t", 3)
		i, known := -1, false
		if len(fields) == 3 {
			i, known = byPath[fields[2]]
		}
		if !known {
			return nil, fmt.Errorf("git's line counts name a path its file list does not: %q", printable(rec, 120))
		}
		seen++
		if fields[0] == "-" && fields[1] == "-" {
			changes[i].Binary = true
			continue
		}
		added, aerr := strconv.Atoi(fields[0])
		deleted, derr := strconv.Atoi(fields[1])
		if aerr != nil || derr != nil || added < 0 || deleted < 0 {
			return nil, fmt.Errorf("git's line counts for %q are not numbers: %q", printable(fields[2], 120), printable(rec, 120))
		}
		changes[i].Added, changes[i].Deleted = added, deleted
	}
	// A file list and a count list that disagree are not something to guess
	// around: the diff limit is judged from the counts.
	if seen != len(changes) {
		return nil, fmt.Errorf("git listed %d changed files and counted lines for %d", len(changes), seen)
	}
	return changes, nil
}

// Paths lists every file of a collected branch's verified commit, by its
// path in the tree. The gate looks there for paths that differ only in case
// or in how an accent is written: two names in git, one file on a Mac's
// disk.
func (r BuilderRepo) Paths(ctx context.Context, c Collected) ([]string, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if err := r.verified(ctx, c); err != nil {
		return nil, fmt.Errorf("listing the files of a branch: %w", err)
	}
	out, err := r.checkout(local).run(ctx, "ls-tree", "-r", "-z", "--name-only", c.Tip)
	if err != nil {
		return nil, fmt.Errorf("listing the files of %s: %w", c.Branch.Name, err)
	}
	paths := strings.Split(out, "\x00")
	if n := len(paths); n > 0 && paths[n-1] == "" {
		paths = paths[:n-1]
	}
	return paths, nil
}

// FilesAt lists the regular files of a commit, by their paths in the tree,
// from the daemon checkout. Links and submodules are left out: a run closes
// the repo's protected tests in a session by their paths, and a link's path
// leads wherever the repo pointed it.
func (r BuilderRepo) FilesAt(ctx context.Context, commit string) ([]string, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if !commitRe.MatchString(commit) {
		return nil, fmt.Errorf("%q is not a commit ID", commit)
	}
	out, err := r.checkout(local).run(ctx, "ls-tree", "-r", "-z", commit)
	if err != nil {
		return nil, fmt.Errorf("listing the files of %s: %w", short(commit), err)
	}
	var files []string
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		meta, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || name == "" || len(fields) != 3 {
			return nil, fmt.Errorf("git's entry for a file of %s cannot be read: %q", short(commit), printable(entry, 120))
		}
		if fields[1] == "blob" && (fields[0] == "100644" || fields[0] == "100755") {
			files = append(files, name)
		}
	}
	return files, nil
}

// parseNameStatus reads `diff-tree --name-status -z`: a status, a NUL, a
// path, a NUL, and so on.
func parseNameStatus(out string) ([]Change, error) {
	fields := strings.Split(out, "\x00")
	if n := len(fields); n > 0 && fields[n-1] == "" {
		fields = fields[:n-1]
	}
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("git's list of changed files is cut short")
	}
	changes := make([]Change, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		status, path := fields[i], fields[i+1]
		switch status {
		case "A", "M", "D", "T":
		default:
			return nil, fmt.Errorf("git reports the change %q for %q, which is none of added, modified, deleted, or type changed", printable(status, 20), printable(path, 120))
		}
		if path == "" {
			return nil, fmt.Errorf("git's list of changed files holds an empty path")
		}
		changes = append(changes, Change{Path: path, Status: status})
	}
	return changes, nil
}

// NotRegularError is an entry of a commit's tree, looked up as a file, that is
// none: a folder, a link, or a submodule.
type NotRegularError struct {
	Path, Commit string
	// Mode and Type are git's for the entry: 040000 and tree for a folder,
	// 120000 and blob for a link, 160000 and commit for a submodule.
	Mode, Type string
}

func (e *NotRegularError) Error() string {
	return fmt.Sprintf("%s in %s is not a regular file (git mode %s, %s)", e.Path, short(e.Commit), e.Mode, e.Type)
}

// FileAt reads a file as a commit holds it, from the daemon checkout: a
// regular file of at most max bytes. found is false when the commit has no
// such path. A link, a folder, or a submodule at the path is a
// *NotRegularError: the content of a link is a path of the Builder's
// choosing, not a file.
func (r BuilderRepo) FileAt(ctx context.Context, commit, path string, max int64) (content []byte, found bool, err error) {
	blob, n, found, err := r.blobAt(ctx, commit, path)
	if err != nil || !found {
		return nil, false, err
	}
	if n > max {
		return nil, false, fmt.Errorf("%s in %s is %d bytes, over the %d allowed", path, short(commit), n, max)
	}
	body, err := r.checkout(local).run(ctx, "cat-file", "blob", blob)
	if err != nil {
		return nil, false, fmt.Errorf("reading %s in %s: %w", path, short(commit), err)
	}
	return []byte(body), true, nil
}

// SizeAt is the size in bytes of a file as a commit holds it, from the daemon
// checkout, with no bound and without reading the file: the gate holds a
// branch's file to a bound by it, and names the size it found. found is
// FileAt's, and the errors are the lookup's: a *NotRegularError for an entry
// that is not a regular file, apart from a git read that failed.
func (r BuilderRepo) SizeAt(ctx context.Context, commit, path string) (size int64, found bool, err error) {
	_, size, found, err = r.blobAt(ctx, commit, path)
	return size, found, err
}

// blobAt looks a regular file of a commit up, for FileAt and SizeAt: its
// blob and its size in bytes.
func (r BuilderRepo) blobAt(ctx context.Context, commit, path string) (blob string, size int64, found bool, err error) {
	if err := r.validate(); err != nil {
		return "", 0, false, err
	}
	if !commitRe.MatchString(commit) {
		return "", 0, false, fmt.Errorf("%q is not a commit ID", commit)
	}
	if path == "" || path == "." || path == ".." || strings.HasPrefix(path, "../") || strings.HasPrefix(path, "/") || strings.HasPrefix(path, "-") || filepath.ToSlash(filepath.Clean(path)) != path {
		return "", 0, false, fmt.Errorf("%q is not a plain path inside the repo", path)
	}
	git := r.checkout(local)
	out, err := git.run(ctx, "ls-tree", "-z", commit, "--", path)
	if err != nil {
		return "", 0, false, fmt.Errorf("looking up %s in %s: %w", path, short(commit), err)
	}
	entry := strings.TrimSuffix(out, "\x00")
	if entry == "" {
		return "", 0, false, nil
	}
	meta, name, ok := strings.Cut(entry, "\t")
	fields := strings.Fields(meta)
	if !ok || name != path || len(fields) != 3 || strings.Contains(entry, "\x00") {
		return "", 0, false, fmt.Errorf("git's entry for %s in %s cannot be read: %q", path, short(commit), printable(entry, 120))
	}
	mode, typ, blob := fields[0], fields[1], fields[2]
	if typ != "blob" || (mode != "100644" && mode != "100755") {
		return "", 0, false, &NotRegularError{Path: path, Commit: commit, Mode: mode, Type: typ}
	}
	out, err = git.run(ctx, "cat-file", "-s", blob)
	if err != nil {
		return "", 0, false, fmt.Errorf("sizing %s in %s: %w", path, short(commit), err)
	}
	size, err = strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return "", 0, false, fmt.Errorf("sizing %s in %s: %w", path, short(commit), err)
	}
	return blob, size, true, nil
}

// Snapshot makes a checkout of one commit of a collected branch at dir: the
// branch's verified commit, for a gate or a machine test, or its base, for a
// run of the branch's tests there. The checkout is a repository of
// its own, filled from the daemon checkout and holding no remote, no hooks,
// and nothing of the Builder's clone. dir must not exist; its parent must.
//
// overlay names files to take from the verified commit on top of a base
// checkout: the tests a branch adds or changes, for that run. It is done
// here, in the same call, because git may run in the checkout only until a
// gate command has: after that the folder is the Builder's code's to write,
// like a clone a session has touched.
func (r BuilderRepo) Snapshot(ctx context.Context, c Collected, commit, dir string, overlay []string) error {
	if err := r.validate(); err != nil {
		return err
	}
	if err := r.verified(ctx, c); err != nil {
		return fmt.Errorf("making a gate checkout: %w", err)
	}
	if commit != c.Tip && commit != c.Branch.Base {
		return fmt.Errorf("making a gate checkout: %s is neither the verified commit of %s nor its base", short(commit), c.Branch.Name)
	}
	if len(overlay) > 0 && commit != c.Branch.Base {
		return fmt.Errorf("making a gate checkout: files are laid over the base commit only")
	}
	for _, p := range overlay {
		if p == "" || strings.HasPrefix(p, "/") || strings.ContainsRune(p, 0) {
			return fmt.Errorf("making a gate checkout: %q is not a path inside the repo", printable(p, 120))
		}
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("making a gate checkout: %q must be a clean absolute path", dir)
	}
	if within(dir, filepath.Clean(r.Clone)) || dir == filepath.Clean(r.Clone) || within(dir, filepath.Clean(r.Checkout)) || dir == filepath.Clean(r.Checkout) {
		return fmt.Errorf("making a gate checkout: %s lies in the builder's clone or the daemon checkout; a gate checkout is a folder of its own, in the run directory", dir)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("making a gate checkout: %s is already there; a gate checkout is made once, at a path nothing has written", dir)
	}
	parent := filepath.Dir(dir)
	if info, err := os.Stat(parent); err != nil || !info.IsDir() {
		return fmt.Errorf("making a gate checkout: %s is not a folder", parent)
	}

	fail := func(err error) error {
		_ = discard(dir)
		return err
	}
	if _, err := (call{profile: local, dir: parent}).run(ctx, "init", "--quiet", "-b", "gate", "--template=", "--", dir); err != nil {
		return fail(fmt.Errorf("making a gate checkout at %s: %w", dir, err))
	}
	git := call{profile: local, dir: dir}
	// The objects come through the daemon checkout's upload-pack, never as
	// links to its files: what the gate's commands do to this folder must not
	// reach the daemon's own objects. The fetch starts no housekeeping, which
	// would go on in the folder's .git/objects after the fetch has returned
	// (housekeepingOff) and meet its removal: the folder is temporary, and
	// needs no packing.
	fill := git
	fill.config = append(fill.config, housekeepingOff...)
	if _, err := fill.run(ctx, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", r.Checkout, "+"+verifiedRef+c.Branch.Name+":"+gateRef); err != nil {
		return fail(fmt.Errorf("filling the gate checkout from the daemon checkout: %w", err))
	}
	got, err := git.run(ctx, "rev-parse", "--verify", "--quiet", gateRef+"^{commit}")
	if err != nil || strings.TrimSpace(got) != c.Tip {
		return fail(fmt.Errorf("the gate checkout holds %s, not the verified commit %s (%v)", short(strings.TrimSpace(got)), short(c.Tip), err))
	}
	if _, err := git.run(ctx, "checkout", "--quiet", "--detach", commit); err != nil {
		return fail(fmt.Errorf("checking out %s for the gate: %w", short(commit), err))
	}
	// Paths are taken as they are written, never as patterns: a file named
	// with a star is one file.
	lay := call{profile: local, dir: dir, env: []string{"GIT_LITERAL_PATHSPECS=1"}}
	for start := 0; start < len(overlay); start += overlayBatch {
		batch := overlay[start:min(start+overlayBatch, len(overlay))]
		if _, err := lay.run(ctx, append([]string{"checkout", "--quiet", c.Tip, "--"}, batch...)...); err != nil {
			return fail(fmt.Errorf("laying the branch's test files over the base commit: %w", err))
		}
	}
	return nil
}

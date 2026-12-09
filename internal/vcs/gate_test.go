//go:build integration

package vcs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// seed adds files to origin's main, in one commit.
func (f fixture) seedFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for name, content := range files {
		write(t, filepath.Join(f.seed, name), content)
	}
	testutil.Git(t, f.seed, "add", "-A")
	testutil.Git(t, f.seed, "commit", "-q", "-m", "seed files")
	testutil.Git(t, f.seed, "push", "-q", "origin", "main")
}

// collect commits whatever the clone's work tree holds, with the ticket
// trailer, and collects the branch.
func (f fixture) collect(t *testing.T, br Branch) Collected {
	t.Helper()
	testutil.Git(t, f.repo.Clone, "add", "-A")
	testutil.Git(t, f.repo.Clone, "commit", "-q", "-m", "the change", "-m", trailer(fixtureTicket))
	c, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return c
}

// What the gate judges a diff by: every changed path, its status, and its
// line counts, read from the daemon checkout.
func TestChangesListsWhatABranchChanges(t *testing.T) {
	f := newFixture(t)
	f.seedFiles(t, map[string]string{
		"src/a.txt":  "one\ntwo\nthree\n",
		"old.txt":    "going\n",
		"moved.txt":  "same content\n",
		"link.txt":   "a file that becomes a link\n",
		"keep.txt":   "untouched\n",
		"logo.bin":   "\x00\x01\x02",
		"sub/x.txt":  "x\n",
		"sub/y.txt":  "y\n",
		"README.txt": "read me\n",
	})
	br := f.branch(t)
	clone := f.repo.Clone
	write(t, filepath.Join(clone, "src/a.txt"), "one\nTWO\nthree\nfour\n")
	write(t, filepath.Join(clone, "dir/new file.txt"), "a\nb\n")
	write(t, filepath.Join(clone, "star*name.txt"), "a\n")
	write(t, filepath.Join(clone, "logo.bin"), "\x00\x03\x04\x05")
	for _, gone := range []string{"old.txt", "moved.txt", "link.txt"} {
		if err := os.Remove(filepath.Join(clone, gone)); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(clone, "renamed.txt"), "same content\n")
	if err := os.Symlink("keep.txt", filepath.Join(clone, "link.txt")); err != nil {
		t.Fatal(err)
	}
	c := f.collect(t, br)

	changes, err := f.repo.Changes(t.Context(), c)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	got := map[string]Change{}
	for _, ch := range changes {
		if _, twice := got[ch.Path]; twice {
			t.Errorf("%s listed twice", ch.Path)
		}
		got[ch.Path] = ch
	}
	want := map[string]Change{
		"src/a.txt":        {Path: "src/a.txt", Status: "M", Added: 2, Deleted: 1},
		"dir/new file.txt": {Path: "dir/new file.txt", Status: "A", Added: 2},
		"star*name.txt":    {Path: "star*name.txt", Status: "A", Added: 1},
		"logo.bin":         {Path: "logo.bin", Status: "M", Binary: true},
		"old.txt":          {Path: "old.txt", Status: "D", Deleted: 1},
		// A rename is a deletion and an addition: the gate judges paths.
		"moved.txt":   {Path: "moved.txt", Status: "D", Deleted: 1},
		"renamed.txt": {Path: "renamed.txt", Status: "A", Added: 1},
		"link.txt":    {Path: "link.txt", Status: "T", Added: 1, Deleted: 1},
	}
	if len(got) != len(want) {
		t.Errorf("changes = %+v, want %d of them", changes, len(want))
	}
	for path, w := range want {
		if got[path] != w {
			t.Errorf("%s = %+v, want %+v", path, got[path], w)
		}
	}

	t.Run("only what Collect verified is read", func(t *testing.T) {
		wrong := c
		wrong.Tip = c.Branch.Base
		if _, err := f.repo.Changes(t.Context(), wrong); err == nil || !strings.Contains(err.Error(), "collect the branch again") {
			t.Errorf("a commit other than the verified one must be refused, got %v", err)
		}
		wrong = c
		wrong.Branch.Name = "agent/web/" + fixtureTicket
		if _, err := f.repo.Changes(t.Context(), wrong); err == nil {
			t.Error("another builder's branch must be refused")
		}
		// A new attempt at the ticket takes the verdict away.
		f.branch(t)
		if _, err := f.repo.Changes(t.Context(), c); err == nil || !strings.Contains(err.Error(), "has not verified") {
			t.Errorf("a branch not collected since it was created must be refused, got %v", err)
		}
	})
}

// What a branch commits cannot change how its own diff is counted or run a
// program when its checkout is made: attributes are the base commit's, and a
// filter needs a driver from a config the daemon's git never reads.
func TestABranchesAttributesDoNotShapeItsDiffOrItsCheckout(t *testing.T) {
	testutil.RequireGit(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	marker := filepath.Join(t.TempDir(), "mayors-filter-ran")
	driver := filepath.Join(t.TempDir(), "mayors-filter")
	if err := os.WriteFile(driver, []byte("#!/bin/sh\n: > '"+marker+"'\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, ".gitconfig"), "[filter \"mayors\"]\n\tclean = "+driver+"\n\tsmudge = "+driver+"\n")

	f := newFixture(t)
	f.seedFiles(t, map[string]string{"notes.txt": "one\n"})
	br := f.branch(t)
	// The branch marks every file as binary, which would make a diff of any
	// size count as a handful of lines, and asks for the Chief's filter.
	write(t, filepath.Join(f.repo.Clone, ".gitattributes"), "* -diff filter=mayors\n")
	write(t, filepath.Join(f.repo.Clone, "notes.txt"), "one\ntwo\nthree\nfour\n")
	write(t, filepath.Join(f.repo.Clone, "big.txt"), strings.Repeat("line\n", 300))
	// Committed with no filter: the test's own git reads no global config.
	c := f.collect(t, br)

	changes, err := f.repo.Changes(t.Context(), c)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	lines := 0
	for _, ch := range changes {
		if ch.Binary {
			t.Errorf("%s is counted as binary on the branch's own say-so", ch.Path)
		}
		lines += ch.Added + ch.Deleted
	}
	if lines != 3+300+1 {
		t.Errorf("the diff counts %d lines, want 304: %+v", lines, changes)
	}

	dir := filepath.Join(t.TempDir(), "tip")
	if err := f.repo.Snapshot(t.Context(), c, c.Tip, dir, nil); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if exists(marker) {
		t.Fatal("making the gate's checkout ran a filter driver from the global config over the branch's files")
	}
	// Control: with the global config readable, a checkout of the same commit
	// runs the filter. If it does not, the check above proves nothing.
	control := filepath.Join(t.TempDir(), "control")
	withGlobal := call{profile: network, dir: filepath.Dir(control)}
	if _, err := withGlobal.run(t.Context(), "clone", "--quiet", "--no-local", "--branch", c.Branch.Name, "--", f.repo.Clone, control); err != nil {
		t.Fatalf("control: %v", err)
	}
	if !exists(marker) {
		t.Error("control: with the global config readable the filter should run; if it does not, this test proves nothing")
	}

	// Once the attributes are the base commit's, they apply: that is a change
	// someone reviewed and merged. They are read from the base commit itself,
	// not from the daemon checkout's work tree, which a prefetch command runs
	// in and may have changed: here the file is gone from the work tree.
	t.Run("the base commit's attributes apply, whatever the checkout's work tree holds", func(t *testing.T) {
		f := newFixture(t)
		f.seedFiles(t, map[string]string{".gitattributes": "*.dat -diff\n", "table.dat": "a\n"})
		br := f.branch(t)
		if err := os.Remove(filepath.Join(f.repo.Checkout, ".gitattributes")); err != nil {
			t.Fatalf("fixture: the daemon checkout's work tree should hold the base commit's attributes file: %v", err)
		}
		write(t, filepath.Join(f.repo.Clone, "table.dat"), "a\nb\nc\n")
		c := f.collect(t, br)
		changes, err := f.repo.Changes(t.Context(), c)
		if err != nil || len(changes) != 1 || !changes[0].Binary {
			t.Errorf("want the file counted as binary by the base commit's rule: %+v, %v", changes, err)
		}
	})
}

// Paths lists the verified commit's files, for the look for doubles.
func TestPathsListsTheVerifiedCommitsFiles(t *testing.T) {
	f := newFixture(t)
	f.seedFiles(t, map[string]string{"src/a.txt": "a\n"})
	br := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, "src/new file.txt"), "n\n")
	c := f.collect(t, br)
	paths, err := f.repo.Paths(t.Context(), c)
	if err != nil || strings.Join(paths, "|") != "README.md|src/a.txt|src/new file.txt" {
		t.Errorf("paths = %q, %v", paths, err)
	}
	// The base a Collected names is held to what can be checked of it: the
	// verified commit is built on it, and it is a commit of origin's base
	// branch. A commit of the Builder's own, named as the base, would have
	// the branch judged by its own testing.md.
	wrong := c
	wrong.Branch.Base = c.Tip
	if _, err := f.repo.Paths(t.Context(), wrong); err == nil || !strings.Contains(err.Error(), "not a commit of origin's main") {
		t.Errorf("the branch's own commit as its base must be refused, got %v", err)
	}
	other := f.advanceRemote(t, "later.txt")
	if err := f.repo.EnsureCheckout(t.Context()); err != nil {
		t.Fatal(err)
	}
	wrong.Branch.Base = other
	if _, err := f.repo.Changes(t.Context(), wrong); err == nil || !strings.Contains(err.Error(), "not built on the base commit") {
		t.Errorf("a base the branch is not built on must be refused, got %v", err)
	}
	// Origin moving on does not unmake the base: it is still a commit of the
	// base branch.
	if _, err := f.repo.Paths(t.Context(), c); err != nil {
		t.Errorf("a branch stays readable when origin's base branch has moved: %v", err)
	}
}

// The gate reads testing.md from the base commit, as a plain file.
func TestFileAtReadsACommitsFile(t *testing.T) {
	f := newFixture(t)
	const path = ".saasy/blueprints/testing.md"
	f.seedFiles(t, map[string]string{path: "---\ntest: make test\n---\n", "big.txt": strings.Repeat("x", 4000), "dir/file.txt": "f\n"})
	br := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, path), "---\ntest: \"true\"\n---\n")
	if err := os.Symlink("/etc/passwd", filepath.Join(f.repo.Clone, "link.md")); err != nil {
		t.Fatal(err)
	}
	c := f.collect(t, br)

	atBase, found, err := f.repo.FileAt(t.Context(), c.Branch.Base, path, 1<<10)
	if err != nil || !found || string(atBase) != "---\ntest: make test\n---\n" {
		t.Errorf("at the base commit: %q, %v, %v", atBase, found, err)
	}
	atTip, found, err := f.repo.FileAt(t.Context(), c.Tip, path, 1<<10)
	if err != nil || !found || string(atTip) != "---\ntest: \"true\"\n---\n" {
		t.Errorf("at the branch's commit: %q, %v, %v", atTip, found, err)
	}
	if _, found, err := f.repo.FileAt(t.Context(), c.Branch.Base, "no/such/file.md", 1<<10); found || err != nil {
		t.Errorf("a path the commit lacks is not found, and is no error: %v, %v", found, err)
	}
	for name, c := range map[string]struct {
		commit, path string
		want         string
	}{
		"a link":                {c.Tip, "link.md", "not a regular file"},
		"a folder":              {c.Tip, "dir", "not a regular file"},
		"a file over the limit": {c.Tip, "big.txt", "over the 1024 allowed"},
		"a ref for a commit":    {"main", path, "not a commit ID"},
		"an absolute path":      {c.Tip, "/etc/passwd", "not a plain path"},
		"a path that climbs":    {c.Tip, "../x", "not a plain path"},
		"a path that is a flag": {c.Tip, "--output=x", "not a plain path"},
	} {
		if _, found, err := f.repo.FileAt(t.Context(), c.commit, c.path, 1<<10); err == nil || found || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error containing %q, got found=%v, %v", name, c.want, found, err)
		}
	}
}

// The gate sizes a file of the branch's commit with no bound, to hold it to
// one of its own and name the size it found; the paths FileAt refuses are
// refused here too.
func TestSizeAtSizesACommitsFileWithNoBound(t *testing.T) {
	f := newFixture(t)
	const path = ".saasy/blueprints/testing.md"
	f.seedFiles(t, map[string]string{path: "---\ntest: make test\n---\n", "dir/file.txt": "f\n"})
	br := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, path), strings.Repeat("x", 70000))
	if err := os.Symlink("/etc/passwd", filepath.Join(f.repo.Clone, "link.md")); err != nil {
		t.Fatal(err)
	}
	c := f.collect(t, br)

	for name, w := range map[string]struct {
		commit, path string
		size         int64
		found        bool
	}{
		"at the base commit":        {c.Branch.Base, path, 24, true},
		"at the branch's commit":    {c.Tip, path, 70000, true},
		"a path the commit lacks":   {c.Branch.Base, "no/such/file.md", 0, false},
		"a path the base never had": {c.Branch.Base, "link.md", 0, false},
	} {
		if size, found, err := f.repo.SizeAt(t.Context(), w.commit, w.path); err != nil || found != w.found || size != w.size {
			t.Errorf("%s: %d bytes, found %v, %v; want %d, %v", name, size, found, err, w.size, w.found)
		}
	}
	for name, w := range map[string]struct {
		commit, path string
		want         string
	}{
		"a link":             {c.Tip, "link.md", "not a regular file"},
		"a folder":           {c.Tip, "dir", "not a regular file"},
		"a ref for a commit": {"main", path, "not a commit ID"},
		"a path that climbs": {c.Tip, "../x", "not a plain path"},
	} {
		if _, found, err := f.repo.SizeAt(t.Context(), w.commit, w.path); err == nil || found || !strings.Contains(err.Error(), w.want) {
			t.Errorf("%s: want an error containing %q, got found=%v, %v", name, w.want, found, err)
		}
	}
}

// A folder, a link, or a submodule where a file is looked up is an error of
// its own kind, naming git's mode, which the gate tells apart from a git read
// that failed.
func TestAnEntryThatIsNoRegularFileIsAnErrorOfItsOwnKind(t *testing.T) {
	f := newFixture(t)
	f.seedFiles(t, map[string]string{"dir/file.txt": "f\n"})
	br := f.branch(t)
	if err := os.Symlink("dir/file.txt", filepath.Join(f.repo.Clone, "link.md")); err != nil {
		t.Fatal(err)
	}
	// A submodule not checked out is an empty folder, which a commit of
	// everything leaves as it is.
	if err := os.Mkdir(filepath.Join(f.repo.Clone, "module"), 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, f.repo.Clone, "update-index", "--add", "--cacheinfo", "160000,"+br.Base+",module")
	c := f.collect(t, br)

	for path, want := range map[string]string{"dir": "040000 tree", "link.md": "120000 blob", "module": "160000 commit"} {
		_, _, sizeErr := f.repo.SizeAt(t.Context(), c.Tip, path)
		_, _, readErr := f.repo.FileAt(t.Context(), c.Tip, path, 1<<10)
		for _, err := range []error{sizeErr, readErr} {
			var irregular *NotRegularError
			if !errors.As(err, &irregular) || irregular.Mode+" "+irregular.Type != want || irregular.Path != path || !strings.Contains(err.Error(), "git mode "+strings.Replace(want, " ", ", ", 1)) {
				t.Errorf("%s: want a *NotRegularError of %s, got %#v", path, want, err)
			}
		}
	}
	// A commit the checkout does not hold is a git read that failed.
	missing := strings.Repeat("f", len(c.Tip))
	if _, _, err := f.repo.SizeAt(t.Context(), missing, "dir/file.txt"); err == nil || errors.As(err, new(*NotRegularError)) {
		t.Errorf("a failed read: want an error of git's, got %#v", err)
	}
}

// The gate's checkout is made from the daemon checkout into a folder of its
// own, and is never the Builder's clone.
func TestSnapshotMakesACheckoutOfItsOwn(t *testing.T) {
	f := newFixture(t)
	f.seedFiles(t, map[string]string{"greeting.txt": "hello\n", "old_test.sh": "exit 0\n"})
	br := f.branch(t)
	clone := f.repo.Clone
	write(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
	write(t, filepath.Join(clone, "new_test.sh"), "grep -q world greeting.txt\n")
	write(t, filepath.Join(clone, "star*_test.sh"), "exit 0\n")
	write(t, filepath.Join(clone, "old_test.sh"), "exit 1\n")
	c := f.collect(t, br)
	// What the session left in its clone is nothing to the gate's checkout.
	write(t, filepath.Join(clone, ".git", "hooks", "post-checkout"), "#!/bin/sh\ntouch "+filepath.Join(t.TempDir(), "hook-ran")+"\n")
	write(t, filepath.Join(clone, "uncommitted.txt"), "left behind\n")

	work := t.TempDir()
	tip := filepath.Join(work, "tip")
	if err := f.repo.Snapshot(t.Context(), c, c.Tip, tip, nil); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "(" + err.Error() + ")"
		}
		return string(raw)
	}
	if read(filepath.Join(tip, "greeting.txt")) != "hello world\n" || read(filepath.Join(tip, "new_test.sh")) == "" || exists(filepath.Join(tip, "uncommitted.txt")) {
		t.Errorf("the checkout holds the verified commit's files and no others")
	}
	if got := rev(t, tip, "HEAD"); got != c.Tip {
		t.Errorf("HEAD = %s, want the verified commit %s", got, c.Tip)
	}
	if remotes := testutil.GitOut(t, tip, "remote"); remotes != "" {
		t.Errorf("the checkout has a remote: %q", remotes)
	}
	if branches := testutil.GitOut(t, tip, "for-each-ref", "--format=%(refname)"); branches != gateRef {
		t.Errorf("the checkout's refs = %q, want only %s", branches, gateRef)
	}
	if exists(filepath.Join(tip, ".git", "hooks")) {
		t.Error("the checkout must be made with no hooks folder")
	}
	// The base commit is in it too: a contract check compares the two.
	if got := rev(t, tip, c.Branch.Base); got != c.Branch.Base {
		t.Errorf("the base commit is not in the checkout: %s", got)
	}

	// The base commit with the branch's test files laid over it, for the
	// anti-cheat run. Paths are taken as written: the star is one file's name.
	base := filepath.Join(work, "base")
	if err := f.repo.Snapshot(t.Context(), c, c.Branch.Base, base, []string{"new_test.sh", "star*_test.sh", "old_test.sh"}); err != nil {
		t.Fatalf("Snapshot of the base: %v", err)
	}
	if read(filepath.Join(base, "greeting.txt")) != "hello\n" {
		t.Errorf("the base checkout's own files are the base commit's: %q", read(filepath.Join(base, "greeting.txt")))
	}
	if read(filepath.Join(base, "new_test.sh")) != "grep -q world greeting.txt\n" || read(filepath.Join(base, "star*_test.sh")) != "exit 0\n" || read(filepath.Join(base, "old_test.sh")) != "exit 1\n" {
		t.Errorf("the branch's test files must be laid over the base commit")
	}

	for name, try := range map[string]func() error{
		"a folder that is there": func() error { return f.repo.Snapshot(t.Context(), c, c.Tip, tip, nil) },
		"a relative folder":      func() error { return f.repo.Snapshot(t.Context(), c, c.Tip, "gate/tip", nil) },
		"a folder with no parent": func() error {
			return f.repo.Snapshot(t.Context(), c, c.Tip, filepath.Join(work, "missing", "tip"), nil)
		},
		"a folder in the builder's clone": func() error { return f.repo.Snapshot(t.Context(), c, c.Tip, filepath.Join(clone, "gate"), nil) },
		"a folder in the daemon checkout": func() error {
			return f.repo.Snapshot(t.Context(), c, c.Tip, filepath.Join(f.repo.Checkout, "gate"), nil)
		},
		"a commit that is neither": func() error {
			return f.repo.Snapshot(t.Context(), c, strings.Repeat("0", 40), filepath.Join(work, "other"), nil)
		},
		"files laid over the branch's own commit": func() error {
			return f.repo.Snapshot(t.Context(), c, c.Tip, filepath.Join(work, "other"), []string{"new_test.sh"})
		},
		"a file the branch does not have": func() error {
			return f.repo.Snapshot(t.Context(), c, c.Branch.Base, filepath.Join(work, "other"), []string{"no_such_test.sh"})
		},
		"an absolute file": func() error {
			return f.repo.Snapshot(t.Context(), c, c.Branch.Base, filepath.Join(work, "other"), []string{"/etc/passwd"})
		},
		"a commit Collect did not verify": func() error {
			wrong := c
			wrong.Tip = c.Branch.Base
			return f.repo.Snapshot(t.Context(), wrong, c.Branch.Base, filepath.Join(work, "other"), nil)
		},
	} {
		if err := try(); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	// A refused or failed checkout leaves nothing at its path.
	if exists(filepath.Join(work, "other")) {
		t.Error("a checkout that failed part way must be removed")
	}
}

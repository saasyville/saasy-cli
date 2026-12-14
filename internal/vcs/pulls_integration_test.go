//go:build integration

package vcs

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// plumbFile is one entry of a commit plumbCommit makes: a blob's bytes under
// a mode of git's own, or, for 160000, the commit a submodule's entry names.
type plumbFile struct {
	path, mode, content string
}

// plumbCommit commits files in the repository at dir as git stores them,
// through hash-object, mktree, and commit-tree: no attribute applied to a
// blob, and no name refused, git's own folder's among them. It returns the
// commit, on parent where one is given.
func plumbCommit(t *testing.T, dir, parent string, files []plumbFile, message ...string) string {
	t.Helper()
	type node struct {
		lines []string
		dirs  map[string]*node
	}
	root := &node{dirs: map[string]*node{}}
	git := call{profile: local, dir: dir}
	for _, f := range files {
		parts := strings.Split(f.path, "/")
		n := root
		for _, part := range parts[:len(parts)-1] {
			if n.dirs[part] == nil {
				n.dirs[part] = &node{dirs: map[string]*node{}}
			}
			n = n.dirs[part]
		}
		id, typ := f.content, "commit"
		if f.mode != "160000" {
			blob := git
			blob.stdin = []byte(f.content)
			out, err := blob.run(t.Context(), "hash-object", "-w", "--no-filters", "--stdin")
			if err != nil {
				t.Fatal(err)
			}
			id, typ = strings.TrimSpace(out), "blob"
		}
		n.lines = append(n.lines, f.mode+" "+typ+" "+id+"\t"+parts[len(parts)-1])
	}
	var tree func(n *node) string
	tree = func(n *node) string {
		lines := slices.Clone(n.lines)
		for name, d := range n.dirs {
			lines = append(lines, "040000 tree "+tree(d)+"\t"+name)
		}
		mk := git
		mk.stdin = []byte(strings.Join(lines, "\x00") + "\x00")
		out, err := mk.run(t.Context(), "mktree", "-z")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	args := []string{"commit-tree", tree(root)}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	if len(message) == 0 {
		message = []string{"plumbed"}
	}
	for _, m := range message {
		args = append(args, "-m", m)
	}
	return testutil.GitOut(t, dir, args...)
}

// plumbedRepo is a repository of its own holding one commit of files.
func plumbedRepo(t *testing.T, files []plumbFile) (repo, commit string) {
	t.Helper()
	testutil.RequireGit(t)
	repo = t.TempDir()
	testutil.Git(t, repo, "init", "-q", "-b", "main")
	return repo, plumbCommit(t, repo, "", files)
}

// A copy's tree holds each file as the commit stores it, byte for byte, whatever
// the commit's .gitattributes asks of its ends, its encoding, a filter, or
// binary: a link is a regular file holding its target, one pointing out of the
// folder among them; a submodule's entry is an empty folder; no file is a link
// or executable. Paths in git's own folder and in an agent folder, at any depth
// and in any letter case, are left out; CLAUDE.md, AGENTS.md, and .gitmodules
// stay, as text.
func TestACopysTreeHoldsEachFileAsGitStoresIt(t *testing.T) {
	files := []plumbFile{
		{".gitattributes", "100644", "* eol=crlf working-tree-encoding=UTF-16 filter=mayors\n*.dat binary\n"},
		{"crlf.txt", "100644", "one\r\ntwo\r\n"},
		{"lf.txt", "100644", "one\ntwo\n"},
		{"mixed.dat", "100644", "a\r\nb\nc\x00d\xff"},
		{"run.sh", "100755", "#!/bin/sh\necho ran\n"},
		{"inside", "120000", "lf.txt"},
		{"docs/outside", "120000", "../../../../etc/hosts"},
		{"absolute", "120000", "/etc/hosts"},
		{".gitmodules", "100644", "[submodule \"lib\"]\n\tpath = vendor/lib\n\turl = https://example.invalid/lib.git\n"},
		{"CLAUDE.md", "100644", "@AGENTS.md\n"},
		{"AGENTS.md", "100644", "read me first\n"},
		{"a/b/kept.txt", "100644", "kept\n"},
	}
	submodule := plumbFile{"vendor/lib", "160000", strings.Repeat("ab", 20)}
	leftOut := []plumbFile{
		{".git/config", "100644", "[core]\n\thooksPath = /tmp\n"},
		{"a/.GIT/HEAD", "100644", "ref: refs/heads/main\n"},
		{".claude/settings.json", "100644", "{}\n"},
		{".Codex/config.toml", "100644", "x = 1\n"},
		{"a/b/.agents/skills/x.md", "100644", "x\n"},
		{".GEMINI/settings.json", "100644", "{}\n"},
	}
	repo, commit := plumbedRepo(t, slices.Concat(files, []plumbFile{submodule}, leftOut))
	dest := filepath.Join(t.TempDir(), CopyTree)
	if err := writeTree(t.Context(), Repo{Dir: testutil.NoHousekeeping(t, repo)}, call{profile: local, dir: repo}, commit, dest); err != nil {
		t.Fatalf("writeTree: %v", err)
	}
	for _, f := range files {
		path := filepath.Join(dest, filepath.FromSlash(f.path))
		info, err := os.Lstat(path)
		if err != nil {
			t.Errorf("%s: %v", f.path, err)
			continue
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != 0 {
			t.Errorf("%s is %s, want a regular file no one may execute", f.path, info.Mode())
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != f.content {
			t.Errorf("%s holds %q, want its blob's bytes %q (%v)", f.path, got, f.content, err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(dest, "vendor", "lib")); err != nil || len(entries) != 0 {
		t.Errorf("the submodule's entry: %v, %v; want an empty folder", entries, err)
	}
	for _, folder := range []string{".git", "a/.GIT", ".claude", ".Codex", "a/b/.agents", ".GEMINI"} {
		if _, err := os.Lstat(filepath.Join(dest, filepath.FromSlash(folder))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is in the copy: %v", folder, err)
		}
	}
	err := filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 || strings.EqualFold(d.Name(), ".git") {
			t.Errorf("the copy holds %s, %s", path, d.Type())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A commit two of whose paths are one name to a disk that ignores case or how
// an accent is written, a file's or a folder's, is not copied, on any file
// system: nothing is written for it.
func TestACommitWhoseNamesAreOneOnADiskIsNotCopied(t *testing.T) {
	for name, files := range map[string][]plumbFile{
		"letter case": {{"A.txt", "100644", "upper\n"}, {"a.txt", "100644", "lower\n"}},
		"a folder's":  {{"Docs/x.txt", "100644", "x\n"}, {"docs/y.txt", "100644", "y\n"}},
		"an accent":   {{"caf\u00e9.txt", "100644", "composed\n"}, {"cafe\u0301.txt", "100644", "decomposed\n"}},
	} {
		repo, commit := plumbedRepo(t, files)
		dest := filepath.Join(t.TempDir(), CopyTree)
		err := writeTree(t.Context(), Repo{Dir: testutil.NoHousekeeping(t, repo)}, call{profile: local, dir: repo}, commit, dest)
		var clash *NameClashError
		if !errors.As(err, &clash) || clash.Commit != commit {
			t.Errorf("%s: %v; want the clash named", name, err)
		}
		if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the tree was made: %v", name, err)
		}
	}
}

// collectPlumbed has the Builder commit files on the fixture's branch as git
// stores them, its commit's parent the clone's HEAD, and collects the branch.
func (f fixture) collectPlumbed(t *testing.T, br Branch, files []plumbFile) Collected {
	t.Helper()
	commit := plumbCommit(t, f.repo.Clone, rev(t, f.repo.Clone, "HEAD"), files, "the change", trailer(fixtureTicket))
	testutil.Git(t, f.repo.Clone, "update-ref", "refs/heads/"+br.Name, commit)
	c, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return c
}

// pullsDir is a ticket's folder for the reads under a pulls folder of its own,
// which it makes.
func pullsDir(t *testing.T) string {
	pulls := filepath.Join(t.TempDir(), "pulls")
	if err := os.Mkdir(pulls, 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(pulls, fixtureTicket)
}

// staged lists the staging names a ticket's folder holds.
func staged(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagedPrefix) {
			names = append(names, e.Name())
		}
	}
	return names
}

// copyRefused has ForReads copy a verified commit of files beside a README:
// it holds that the copy is refused, with nothing of it left, and the
// ticket's history still made with the commit, and returns the commit and
// the copy's error.
func copyRefused(t *testing.T, files []plumbFile) (string, error) {
	t.Helper()
	f := newFixture(t)
	c := f.collectPlumbed(t, f.branch(t), append([]plumbFile{{"README.md", "100644", "fixture\n"}}, files...))
	dir := pullsDir(t)
	made := f.repo.ForReads(t.Context(), c, dir, []byte("title\n\nbody"))
	if made.Refused != nil || made.History != nil || made.Copy == nil || made.Kept {
		t.Fatalf("ForReads = %+v; want the copy refused and the history made", made)
	}
	if _, err := os.Lstat(filepath.Join(dir, c.Tip)); !errors.Is(err, fs.ErrNotExist) || len(staged(t, dir)) != 0 {
		t.Errorf("a copy refused: %v, staged %q", err, staged(t, dir))
	}
	if got := rev(t, filepath.Join(dir, HistoryDir), verifiedRef+c.Tip); got != c.Tip {
		t.Errorf("the history holds %s for the commit, want %s", got, c.Tip)
	}
	return c.Tip, made.Copy
}

// A verified commit whose names clash is not copied, ForReads naming the
// clash, and the ticket's history is still made with it.
func TestANameClashLeavesTheHistoryMade(t *testing.T) {
	tip, err := copyRefused(t, []plumbFile{{"A.txt", "100644", "upper\n"}, {"a.txt", "100644", "lower\n"}})
	var clash *NameClashError
	if !errors.As(err, &clash) || *clash != (NameClashError{Commit: tip, A: "A.txt", B: "a.txt"}) {
		t.Errorf("the copy's refusal: %v; want the clash of A.txt and a.txt named", err)
	}
}

// A verified commit any folder of which, its top included, holds what git
// takes for a repository, a HEAD beside an objects and a refs or beside a
// commondir, in any letter case, is not copied, ForReads naming the folder,
// and the ticket's history is still made with it.
func TestACommitHoldingAFolderGitTakesForARepositoryIsNotCopied(t *testing.T) {
	for _, row := range []struct {
		name, folder string
		files        []plumbFile
	}{
		{"objects and refs", "docs", []plumbFile{{"docs/HEAD", "100644", "ref: refs/heads/main\n"}, {"docs/objects/aa/bbbb", "100644", "x\n"},
			{"docs/refs/heads/main", "100644", "x\n"}, {"docs/config", "100644", "[diff \"x\"]\n\ttextconv = false\n"}}},
		{"at the top, in other letters", "", []plumbFile{{"HEAD", "100644", "ref: refs/heads/main\n"}, {"OBJECTS/x", "100644", "x\n"}, {"Refs/y", "100644", "y\n"}}},
		{"a commondir", "w", []plumbFile{{"w/HEAD", "100644", "ref: refs/heads/main\n"}, {"w/commondir", "100644", "..\n"}}},
	} {
		tip, err := copyRefused(t, row.files)
		var like *RepositoryLikeError
		if !errors.As(err, &like) || *like != (RepositoryLikeError{Commit: tip, Folder: row.folder}) {
			t.Errorf("%s: the copy's refusal: %v; want the folder %q named", row.name, err, row.folder)
		}
	}
	// What the refusal guards against: git run in such a folder takes it for
	// a bare repository, whatever its name.
	docs := filepath.Join(t.TempDir(), "docs")
	for path, content := range map[string]string{"HEAD": "ref: refs/heads/main\n", "objects/aa/bbbb": "x\n", "refs/heads/main": "x\n"} {
		write(t, filepath.Join(docs, filepath.FromSlash(path)), content)
	}
	if got := testutil.GitOut(t, docs, "rev-parse", "--is-bare-repository"); got != "true" {
		t.Errorf("git in a folder holding a HEAD, objects, and refs: bare %q", got)
	}
}

// A copy is renamed into place whole: one stopped part way, by a rename that
// fails, by its context's end as it reads the commit's files, or by its
// bound, which is said, leaves no
// folder named for its commit and no staging folder; one made is left as it
// was by a second run of the same commit, whatever text that run brings.
func TestACopyIsMadeWholeAndLeftAsItWas(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "thing.txt", "add a thing", trailer(fixtureTicket))
	c, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatal(err)
	}
	dir := pullsDir(t)
	final := filepath.Join(dir, c.Tip)
	gone := func(row string) {
		t.Helper()
		if _, err := os.Lstat(final); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the copy's folder is there: %v", row, err)
		}
		if left := staged(t, dir); len(left) != 0 {
			t.Errorf("%s: staging left: %q", row, left)
		}
		if top, err := os.ReadDir(filepath.Dir(dir)); err != nil || len(top) != 1 || top[0].Name() != fixtureTicket {
			t.Errorf("%s: the pulls folder holds %v, %v; want the ticket's folder alone", row, top, err)
		}
	}

	t.Cleanup(func() { osRename, observe = os.Rename, nil })
	osRename = func(from, to string) error {
		if to == final {
			return errors.New("the disk is full")
		}
		return os.Rename(from, to)
	}
	made := f.repo.ForReads(t.Context(), c, dir, []byte("text"))
	osRename = os.Rename
	if made.Copy == nil || !strings.Contains(made.Copy.Error(), "the disk is full") || made.History != nil {
		t.Errorf("a rename that fails: %+v", made)
	}
	gone("a rename that fails")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	observe = func(cmd *exec.Cmd) {
		if slices.Contains(cmd.Args, "--batch") {
			cancel()
		}
	}
	made = f.repo.ForReads(ctx, c, dir, []byte("text"))
	observe = nil
	if made.Copy == nil {
		t.Errorf("a copy whose context ends as it reads the files: %+v", made)
	}
	gone("a context that ends")

	// A bound passed before anything is written: neither the copy nor the
	// history's growth is made, and each is said as the bound's.
	bound := readsBound
	t.Cleanup(func() { readsBound = bound })
	readsBound = 0
	made = f.repo.ForReads(t.Context(), c, dir, []byte("text"))
	readsBound = bound
	for what, err := range map[string]error{"copy": made.Copy, "history": made.History} {
		if err == nil || !strings.Contains(err.Error(), "not made within its bound of 0s: ") {
			t.Errorf("the %s past its bound: %v", what, err)
		}
	}
	gone("a bound that passed")

	if made = f.repo.ForReads(t.Context(), c, dir, []byte("first")); made != (ForReads{}) {
		t.Fatalf("the first whole copy: %+v", made)
	}
	if got, err := os.ReadFile(filepath.Join(final, CopyTree, "thing.txt")); err != nil || string(got) != "thing.txt\n" {
		t.Errorf("the copy's file: %q, %v", got, err)
	}
	write(t, filepath.Join(final, "left-as-it-was"), "")
	if made = f.repo.ForReads(t.Context(), c, dir, []byte("second")); !made.Kept || made.Copy != nil || made.History != nil {
		t.Errorf("a second run of the same commit: %+v; want the copy kept", made)
	}
	if text, err := os.ReadFile(filepath.Join(final, CopyText)); err != nil || string(text) != "first" || !exists(filepath.Join(final, "left-as-it-was")) {
		t.Errorf("the first copy after a second run: text %q, %v", text, err)
	}
}

// A copy's bound is held by the wall clock as well as by its context's
// deadline: a wall clock that passes it while the history and the copy are
// written, the context still live, stops them at the next check, before the
// history's rename and its fetch, at each of the copy's files as its folders
// are laid out and as its bytes are written, or before the copy's rename,
// each said as the bound's, with nothing left staged.
func TestACopyPastItsBoundByTheWallClockStopsAtTheNextCheck(t *testing.T) {
	f := newFixture(t)
	c := f.collectPlumbed(t, f.branch(t), []plumbFile{{"README.md", "100644", "fixture\n"}, {"docs/a.txt", "100644", "a\n"}})
	t.Cleanup(func() { readsNow = time.Now })
	// The history's two checks, the two files' at each of the copy's loops,
	// and the copy's before its rename; each reads the clock once, after the
	// read that takes the bound.
	const checks = 2 + 2 + 2 + 1
	for within := 1; within <= checks+1; within++ {
		var read atomic.Int64
		start := time.Now()
		readsNow = func() time.Time {
			if read.Add(1) > int64(within) {
				return start.Add(readsBound)
			}
			return start
		}
		dir := pullsDir(t)
		made := f.repo.ForReads(t.Context(), c, dir, []byte("text"))
		if within > checks {
			if made != (ForReads{}) || !exists(filepath.Join(dir, c.Tip, CopyText)) {
				t.Errorf("a copy within its bound at every check: %+v", made)
			}
			continue
		}
		for what, err := range map[string]error{"copy": made.Copy, "history": made.History} {
			stopped := what == "copy" || within <= 2
			if (err != nil) != stopped || err != nil && !strings.Contains(err.Error(), "not made within its bound of ") {
				t.Errorf("the wall clock past the bound at check %d: the %s %v, want it stopped %v", within, what, err, stopped)
			}
		}
		if _, err := os.Lstat(filepath.Join(dir, c.Tip)); made.Refused != nil || !errors.Is(err, fs.ErrNotExist) || len(staged(t, dir)) != 0 {
			t.Errorf("the wall clock past the bound at check %d: %+v, the copy %v, staged %q", within, made, err, staged(t, dir))
		}
	}
}

// With the project's pulls folder a link, ForReads makes nothing, where the
// link leads or anywhere, and says why.
func TestNothingIsMadeThroughALinkAtThePullsFolder(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "thing.txt", "add a thing", trailer(fixtureTicket))
	c, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, pulls := t.TempDir(), filepath.Join(t.TempDir(), "pulls")
	if err := os.Symlink(elsewhere, pulls); err != nil {
		t.Fatal(err)
	}
	made := f.repo.ForReads(t.Context(), c, filepath.Join(pulls, fixtureTicket), []byte("text"))
	if made.Refused == nil || !strings.Contains(made.Refused.Error(), pulls+" is not a folder of its own") {
		t.Errorf("ForReads through a link: %+v", made)
	}
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
		t.Errorf("the folder the link leads to holds %v, %v", entries, err)
	}
}

// A verified commit that does not descend from the base commit its branch
// names is not copied, and no history is made: ForReads says why, and writes
// nothing.
func TestAVerifiedCommitNotBuiltOnItsBaseIsNotCopied(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "thing.txt", "add a thing", trailer(fixtureTicket))
	c, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatal(err)
	}
	f.advanceRemote(t, "later.txt")
	later, err := f.repo.Base(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c.Branch.Base = later
	dir := pullsDir(t)
	made := f.repo.ForReads(t.Context(), c, dir, []byte("text"))
	if made.Refused == nil || !strings.Contains(made.Refused.Error(), "is not built on the base commit") || made.History != nil || made.Copy != nil {
		t.Errorf("ForReads = %+v; want it refused as not built on its base", made)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the ticket's folder was made: %v", err)
	}
}

// The history, read with git as a reader reads it, shows the change whatever
// the branch commits: a file its .gitattributes marks binary and gives a
// diff driver, with a reader's config naming the driver and reading
// attributes from HEAD's tree, shows every changed line as text and starts
// no driver; a .mailmap renames no author in log or show; a moved file is a
// deletion and an addition. It names no remote and no credential, holds no
// hook, was filled with no FETCH_HEAD and no housekeeping, keeps the base
// and each verified commit by its ID with HEAD the newest, and a second
// round's commit is added beside the first.
func TestTheHistoryShowsTheChangeWhateverTheBranchCommits(t *testing.T) {
	f := newFixture(t)
	f.seedFiles(t, map[string]string{"notes.txt": "one\ntwo\n", "moved.txt": "moves\nwith its lines\n"})
	br := f.branch(t)
	base := br.Base
	clone := f.repo.Clone
	write(t, filepath.Join(clone, ".gitattributes"), "notes.txt binary diff=mayors\n")
	write(t, filepath.Join(clone, ".mailmap"), "Someone Else <else@example.invalid> test <test@example.invalid>\n")
	write(t, filepath.Join(clone, "notes.txt"), "one\nTWO\nthree\n")
	if err := os.Rename(filepath.Join(clone, "moved.txt"), filepath.Join(clone, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	c := f.collect(t, br)

	var fetches [][]string
	observe = func(cmd *exec.Cmd) {
		if _, command := pairsBefore(cmd.Args); command == "fetch" {
			fetches = append(fetches, cmd.Args)
		}
	}
	t.Cleanup(func() { observe = nil })
	dir := pullsDir(t)
	if made := f.repo.ForReads(t.Context(), c, dir, []byte("text")); made != (ForReads{}) {
		t.Fatalf("ForReads = %+v", made)
	}
	observe = nil
	history := filepath.Join(dir, HistoryDir)
	if len(fetches) != 1 || !slices.Contains(fetches[0], "--no-write-fetch-head") {
		t.Errorf("the history's fetches: %q", fetches)
	} else if pairs, _ := pairsBefore(fetches[0]); pairs["gc.auto"] != "0" || pairs["maintenance.auto"] != "false" {
		t.Errorf("the history's fetch %q starts housekeeping", fetches[0])
	}

	marker := filepath.Join(t.TempDir(), "driver-ran")
	driver := filepath.Join(t.TempDir(), "driver")
	if err := os.WriteFile(driver, []byte("#!/bin/sh\n: > '"+marker+"'\necho converted\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	reader := []string{"-c", "attr.tree=HEAD", "-c", "diff.mayors.textconv=" + driver, "-c", "diff.mayors.binary=true"}
	diff := testutil.GitOut(t, history, append(slices.Clone(reader), "diff", base+".."+c.Tip)...)
	for _, want := range []string{"-two", "+TWO", "+three", "deleted file mode 100644", "--- a/moved.txt", "new file mode 100644", "+++ b/renamed.txt"} {
		if !strings.Contains(diff, want) {
			t.Errorf("the diff lacks %q:\n%s", want, diff)
		}
	}
	if strings.Contains(diff, "Binary files") || strings.Contains(diff, "rename from") || exists(marker) {
		t.Errorf("the diff read the branch's attributes or found a rename (driver ran: %v):\n%s", exists(marker), diff)
	}
	for _, read := range [][]string{{"log", "-1", c.Tip}, {"show", "--stat", c.Tip}} {
		if out := testutil.GitOut(t, history, read...); !strings.Contains(out, "Author: test <test@example.invalid>") || strings.Contains(out, "Someone Else") {
			t.Errorf("git %s names the author otherwise:\n%s", read[0], out)
		}
	}

	config, err := os.ReadFile(filepath.Join(history, "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, never := range []string{"[remote", "credential", "url", "token"} {
		if strings.Contains(strings.ToLower(string(config)), never) {
			t.Errorf("the history's config holds %q:\n%s", never, config)
		}
	}
	if exists(filepath.Join(history, "hooks")) || exists(filepath.Join(history, "FETCH_HEAD")) {
		t.Errorf("the history holds a hooks folder or FETCH_HEAD")
	}
	refs := func() map[string]string {
		got := map[string]string{"HEAD": rev(t, history, "HEAD")}
		for _, line := range strings.Split(testutil.GitOut(t, history, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
			name, id, _ := strings.Cut(line, " ")
			got[name] = id
		}
		return got
	}
	want := map[string]string{"HEAD": c.Tip, historyBaseRef + base: base, verifiedRef + c.Tip: c.Tip}
	if got := refs(); !maps.Equal(got, want) {
		t.Errorf("the history's refs: %v; want %v", got, want)
	}

	// A second round's commit, on the same branch and base, with a file git
	// judges binary by its NUL byte, as no attribute of the history's says.
	write(t, filepath.Join(clone, "notes.txt"), "one\nTWO\nthree\nfour\n")
	write(t, filepath.Join(clone, "nul.txt"), "a\x00b\n")
	second := f.collect(t, br)
	if made := f.repo.ForReads(t.Context(), second, dir, nil); made != (ForReads{}) {
		t.Fatalf("the second round's ForReads = %+v", made)
	}
	want["HEAD"], want[verifiedRef+second.Tip] = second.Tip, second.Tip
	if got := refs(); !maps.Equal(got, want) {
		t.Errorf("the history's refs after a second round: %v; want %v", got, want)
	}
	if out := testutil.GitOut(t, history, "diff", c.Tip+".."+second.Tip); !strings.Contains(out, "+four") || !strings.Contains(out, "Binary files /dev/null and b/nul.txt differ") {
		t.Errorf("the second round's change:\n%s", out)
	}
	if out := testutil.GitOut(t, history, "diff", "--text", c.Tip+".."+second.Tip); !strings.Contains(out, "+a\x00b") {
		t.Errorf("the second round's change read with --text:\n%q", out)
	}
	for _, commit := range []string{c.Tip, second.Tip} {
		if !exists(filepath.Join(dir, commit, CopyTree, "notes.txt")) {
			t.Errorf("no copy of %s", commit)
		}
	}
	if exists(filepath.Join(dir, second.Tip, CopyText)) {
		t.Error("a copy given no text holds one")
	}
}

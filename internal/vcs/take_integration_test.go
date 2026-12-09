//go:build integration

package vcs

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// records is the daemon's records folder, a held clone of a bare remote
// with one commit, and the Architect's clone made from it with no hard
// links.
type records struct {
	remote string
	daemon Repo
	clone  string
}

func newRecords(t *testing.T) records {
	t.Helper()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "tickets", ".keep"), "")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "records")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	root := t.TempDir()
	dir := filepath.Join(root, "records")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	r := records{remote: remote, daemon: Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}, clone: filepath.Join(root, "architect", "records")}
	if err := os.MkdirAll(filepath.Dir(r.clone), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CloneNoLocal(t.Context(), dir, r.clone); err != nil {
		t.Fatalf("CloneNoLocal: %v", err)
	}
	if err := r.daemon.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r
}

// commitInClone plays the session: one file committed in the clone by
// plain git, and the commit returned.
func (r records) commitInClone(t *testing.T, path, content, message string) string {
	t.Helper()
	write(t, filepath.Join(r.clone, filepath.FromSlash(path)), content)
	testutil.Git(t, r.clone, "add", "-A")
	testutil.Git(t, r.clone, "commit", "-q", "-m", message)
	return rev(t, r.clone, "HEAD")
}

// linkCounts walks the git folder's object store and returns how many
// files have more than one name, and how many files there are.
func linkCounts(t *testing.T, dir string) (linked, files int) {
	t.Helper()
	err := filepath.WalkDir(filepath.Join(dir, ".git", "objects"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files++
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
			linked++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return linked, files
}

// The Architect's clone is made without hard links, so no object file is
// shared with the daemon's records; its one remote is the records folder,
// and it passes the held repository's checks with that folder as its origin.
// The control: a plain local clone of the same folder does share object
// files, so the count means something.
func TestTheArchitectsCloneSharesNoFileWithTheRecords(t *testing.T) {
	r := newRecords(t)
	// Every file of the clone's object store has the one name: none is a
	// file of the records folder under a second name. (The records folder
	// of this fixture is itself a plain clone of a bare folder, and shares
	// files with that one; the real records are cloned from a remote.)
	if linked, files := linkCounts(t, r.clone); linked != 0 || files == 0 {
		t.Errorf("the clone's object store: %d of %d files have more than one name", linked, files)
	}
	if got := testutil.GitOut(t, r.clone, "config", "--get", "remote.origin.url"); got != r.daemon.Dir {
		t.Errorf("the clone's origin is %q, want the records folder %s", got, r.daemon.Dir)
	}
	if exists(filepath.Join(r.clone, ".git", "hooks", "pre-commit.sample")) {
		t.Error("the clone was made with the sample hooks")
	}
	session := Repo{Dir: r.clone, Name: "architect", Email: "architect@machine", Held: true, Origin: r.daemon.Dir, NoPush: true}
	if err := session.Guard(t.Context()); err != nil {
		t.Errorf("the clone as a held repository with the folder as its origin: %v", err)
	}
	// A commit in the clone is not pushed, and its push is nothing.
	r.commitInClone(t, "tickets/ex-0000001.json", "{}\n", "a ticket")
	if err := session.Push(t.Context()); err != nil {
		t.Errorf("Push of a NoPush repository: %v", err)
	}
	if got := rev(t, r.daemon.Dir, "HEAD"); got == rev(t, r.clone, "HEAD") {
		t.Error("the clone's commit reached the records folder")
	}
	if err := session.PushCommit(t.Context(), rev(t, r.clone, "HEAD")); err != ErrNotPushed {
		t.Errorf("PushCommit of a NoPush repository: %v", err)
	}

	// The control: a plain clone of a folder on the same disk links the
	// object files.
	plain := filepath.Join(t.TempDir(), "plain")
	testutil.Git(t, t.TempDir(), "clone", "-q", "--", r.daemon.Dir, plain)
	if linked, _ := linkCounts(t, plain); linked == 0 {
		t.Log("a plain local clone shared no object file here; the count above proves less on this disk")
	}
}

// The planted vectors of the Builder-clone tests, run against the Architect's
// clone. A take fetches the clone's branch into the daemon's own ref, reads
// the new commits by ID, and merges, and nothing planted in the clone's git
// folder runs; the controls fire the same plants with git run inside the
// clone, and with a push into it.
func TestATakeRunsNothingPlantedInTheArchitectsClone(t *testing.T) {
	r := newRecords(t)
	commit := r.commitInClone(t, "tickets/ex-0000001.json", "{\"id\": \"ex-0000001\"}\n", "ticket ex-0000001: create")
	// The control's push into the clone starts receive-pack there, which
	// reads the clone's own config alone. Nothing held reads it in this test.
	testutil.NoHousekeeping(t, r.clone)
	p := plantGitFolder(t, r.clone)
	// An attributes file in the git folder routes every file through the
	// planted filter, for the control; nothing committed holds it.
	write(t, filepath.Join(r.clone, ".git", "info", "attributes"), "* filter=evil\n")
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("fixture: markers before the test ran anything: %v", fired)
	}

	ctx := t.Context()
	if err := r.daemon.FetchBranchFrom(ctx, r.clone, "main", ArchitectRef); err != nil {
		t.Fatalf("FetchBranchFrom: %v", err)
	}
	tip, err := r.daemon.TakenRef(ctx, ArchitectRef)
	if err != nil || tip != commit {
		t.Fatalf("TakenRef = %s, %v; want the clone's commit %s", tip, err, commit)
	}
	if exists(filepath.Join(r.daemon.Dir, ".git", "FETCH_HEAD")) {
		t.Error("the fetch wrote FETCH_HEAD, which nothing reads")
	}
	related, err := r.daemon.Related(ctx, tip)
	if err != nil || !related {
		t.Errorf("Related = %v, %v", related, err)
	}
	commits, err := r.daemon.NewCommits(ctx, tip)
	if err != nil || len(commits) != 1 || commits[0] != commit {
		t.Errorf("NewCommits = %v, %v", commits, err)
	}
	parents, err := r.daemon.Parents(ctx, commit)
	if err != nil || len(parents) != 1 || parents[0] != rev(t, r.daemon.Dir, "HEAD") {
		t.Errorf("Parents = %v, %v", parents, err)
	}
	changes, err := r.daemon.ChangedEntries(ctx, parents[0], commit)
	if err != nil || len(changes) != 1 || changes[0].Status != "A" || changes[0].Path != "tickets/ex-0000001.json" || !changes[0].Regular() {
		t.Errorf("ChangedEntries = %+v, %v", changes, err)
	}
	if raw, err := r.daemon.Blob(ctx, changes[0].Entry, 1<<20); err != nil || string(raw) != "{\"id\": \"ex-0000001\"}\n" {
		t.Errorf("Blob = %q, %v", raw, err)
	}
	res, err := r.daemon.MergeRef(ctx, ArchitectRef, "the Architect's records", nil)
	if err != nil || !res.Updated {
		t.Fatalf("MergeRef: %+v, %v", res, err)
	}
	if got := rev(t, r.daemon.Dir, "HEAD"); got != commit {
		t.Errorf("the records are at %s after the take, want the clone's commit %s", got, commit)
	}
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("the take ran code planted in the Architect's clone: %v", fired)
	}
	// Taken again: nothing new, nothing fired.
	if err := r.daemon.FetchBranchFrom(ctx, r.clone, "main", ArchitectRef); err != nil {
		t.Fatal(err)
	}
	if commits, err := r.daemon.NewCommits(ctx, tip); err != nil || len(commits) != 0 {
		t.Errorf("NewCommits after the take = %v, %v", commits, err)
	}
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("the second take ran code planted in the Architect's clone: %v", fired)
	}

	// The controls: a plain status inside the clone runs its file monitor,
	// its hook, and its filter; a push into it runs its receive hooks.
	age(t, filepath.Join(r.clone, "tickets", "ex-0000001.json"))
	plain := gitInside(t, p, r.clone, nil, "status", "--porcelain")
	t.Logf("fired inside the clone with nothing pinned: %v", plain)
	for _, vector := range []string{"fsmonitor", "hook-post-index-change", "filter-clean"} {
		if !has(plain, vector) {
			t.Errorf("the planted %s did not fire for a plain git status in the clone; the plant is not live, so the take test proves less than it claims (fired: %v)", vector, plain)
		}
	}
	p.clear(t)
	_, err = r.daemon.git(ctx, "push", "--quiet", r.clone, "HEAD:refs/heads/pushed")
	fired := p.fired(t)
	t.Logf("daemon-style push into the planted clone: err=%v, fired=%v", err, fired)
	for _, vector := range []string{"hook-pre-receive", "hook-update", "hook-post-receive", "hook-post-update", "hook-reference-transaction", "altrefs"} {
		if !has(fired, vector) {
			t.Errorf("a hardened push into the planted clone did not run its %s (fired: %v); the take must keep fetching and never push", vector, fired)
		}
	}
}

// The promisor vector against the Architect's clone (CVE-2024-32465): a
// clone that claims a promisor remote whose URL is a command, with an object
// of its branch missing. The take's fetch fails, and the command does not
// run; the control shows the plant is live.
func TestATakeDoesNotFetchFromAPlantedPromisorInTheArchitectsClone(t *testing.T) {
	r := newRecords(t)
	r.commitInClone(t, "tickets/ex-0000001.json", "{}\n", "ticket")
	missing := testutil.GitOut(t, r.clone, "rev-parse", "--verify", "HEAD:tickets/ex-0000001.json")
	p := newPlanted(t)
	gitDir := filepath.Join(r.clone, ".git")
	appendFile(t, filepath.Join(gitDir, "config"), "\n[core]\n\trepositoryformatversion = 1\n"+
		"[extensions]\n\tpartialClone = evil\n"+
		"[remote \"evil\"]\n"+
		"\turl = ext::"+p.script(t, p.bin, "promisor", "promisor-ext", false)+"\n"+
		"\tpromisor = true\n"+
		"\tpartialclonefilter = blob:none\n"+
		"[protocol \"ext\"]\n\tallow = always\n")
	if err := os.Remove(filepath.Join(gitDir, "objects", missing[:2], missing[2:])); err != nil {
		t.Fatalf("fixture: removing the loose object: %v", err)
	}

	err := r.daemon.FetchBranchFrom(t.Context(), r.clone, "main", ArchitectRef)
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("the take let the clone run its promisor command: %v (err: %v)", fired, err)
	}
	if err == nil {
		t.Fatal("the take fetched a branch with an object missing")
	}
	t.Logf("expected to fail (an object of the branch is missing, and nothing fetches it lazily): %v", err)
	if hasRef(r.daemon.Dir, ArchitectRef) {
		t.Error("a branch that could not be fetched whole is under the taken ref")
	}

	// The control: the plant is live when git inside the clone needs the
	// object.
	inside := gitInsideFailing(t, p, r.clone, "git asks the planted promisor for the object, and the plant answers nothing", nil, "cat-file", "-p", missing)
	if !has(inside, "promisor-ext") {
		t.Fatalf("the planted promisor did not run when git inside the clone needed the object; the plant is not live (fired: %v)", inside)
	}
}

// A file both sides changed is never merged by content, whatever the hunks:
// ours stays and the conflict is reported, so no third version nobody wrote
// lands in a records or a studio repository; and a file deleted on one side
// beside a similar one added is not read as one file moved. The control:
// git's own merge of the same two sides joins the hunks.
func TestAMergeNeverJoinsTwoVersionsByContent(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "a.json"), "{\n  \"one\": 1,\n  \"two\": 2,\n  \"three\": 3\n}\n")
	write(t, filepath.Join(seed, "old.json"), "{\n  \"kept\": true,\n  \"name\": \"old\",\n  \"lines\": [1, 2, 3, 4, 5, 6, 7, 8, 9]\n}\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "base")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	dir := filepath.Join(t.TempDir(), "clone")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	// Ours: the first line changed, and old.json renamed with one line
	// changed. Theirs: the last line changed, and old.json's name kept with
	// another line changed.
	write(t, filepath.Join(dir, "a.json"), "{\n  \"one\": 10,\n  \"two\": 2,\n  \"three\": 3\n}\n")
	testutil.Git(t, dir, "mv", "old.json", "new.json")
	write(t, filepath.Join(dir, "new.json"), "{\n  \"kept\": true,\n  \"name\": \"new\",\n  \"lines\": [1, 2, 3, 4, 5, 6, 7, 8, 9]\n}\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "ours")
	testutil.Git(t, dir, "push", "-q", "origin", "HEAD:refs/heads/ours")
	write(t, filepath.Join(seed, "a.json"), "{\n  \"one\": 1,\n  \"two\": 2,\n  \"three\": 30\n}\n")
	write(t, filepath.Join(seed, "old.json"), "{\n  \"kept\": false,\n  \"name\": \"old\",\n  \"lines\": [1, 2, 3, 4, 5, 6, 7, 8, 9]\n}\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "theirs")
	testutil.Git(t, seed, "push", "-q", "origin", "main")

	var seen []string
	res, err := r.Pull(t.Context(), SidesFunc(func(path string, ours, theirs []byte) ([]byte, []string, error) {
		seen = append(seen, path)
		return nil, nil, nil
	}))
	if err != nil || !res.Updated {
		t.Fatalf("Pull: %+v, %v", res, err)
	}
	// Both are conflicts, ours kept: a.json as ours wrote it, and old.json
	// deleted, since no rename was followed and ours deleted it while theirs
	// changed it; new.json is ours as it was.
	if strings.Join(res.Conflicts, ",") != "a.json,old.json" || strings.Join(seen, ",") != "a.json,old.json" {
		t.Errorf("conflicts = %v, seen %v; want a.json and old.json", res.Conflicts, seen)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.json")); string(got) != "{\n  \"one\": 10,\n  \"two\": 2,\n  \"three\": 3\n}\n" {
		t.Errorf("a.json after the merge is not ours:\n%s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "new.json")); !strings.Contains(string(got), "\"name\": \"new\"") || !strings.Contains(string(got), "\"kept\": true") {
		t.Errorf("new.json after the merge had theirs ported onto it:\n%s", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "old.json")); err == nil {
		t.Error("old.json, which ours deleted, is back after the merge")
	}
	if status := testutil.GitOut(t, dir, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the merge:\n%s", status)
	}

	// An attributes file in the tree naming the text driver for every path
	// does not bring the content merge back: the merge reads no tree's
	// attributes.
	attributed := filepath.Join(t.TempDir(), "attributed")
	if err := Clone(t.Context(), remote, attributed); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, attributed, "checkout", "-q", "-B", "main", "origin/ours")
	write(t, filepath.Join(attributed, ".gitattributes"), "* merge=text\n")
	testutil.Git(t, attributed, "add", ".gitattributes")
	testutil.Git(t, attributed, "commit", "-q", "-m", "attributes")
	ra := Repo{Dir: attributed, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	res, err = ra.Pull(t.Context(), nil)
	if err != nil || !res.Updated || !strings.Contains(strings.Join(res.Conflicts, ","), "a.json") {
		t.Fatalf("Pull with a tree attributes file: %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(attributed, "a.json")); string(got) != "{\n  \"one\": 10,\n  \"two\": 2,\n  \"three\": 3\n}\n" {
		t.Errorf("a.json after the merge under a tree attributes file is not ours:\n%s", got)
	}

	// The control: git's own merge of the same two commits joins the hunks
	// of a.json into a version neither side wrote, and follows the rename.
	control := testutil.CloneOf(t, remote)
	testutil.Git(t, control, "checkout", "-q", "-b", "ours", "origin/ours")
	// The plain merge may stop on the renamed file's two edits; what it did
	// to the tree is the point.
	out, err := exec.Command("git", "-C", control, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "merge", "-q", "--no-edit", "origin/main").CombinedOutput()
	t.Logf("the control's plain merge: err=%v\n%s", err, out)
	if got, _ := os.ReadFile(filepath.Join(control, "a.json")); !strings.Contains(string(got), "\"one\": 10") || !strings.Contains(string(got), "\"three\": 30") {
		t.Errorf("the control's plain merge did not join the hunks, so the test above proves less than it claims:\n%s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(control, "new.json")); !strings.Contains(string(got), "\"kept\": false") {
		t.Errorf("the control's plain merge did not carry theirs onto the renamed file, so the test above proves less than it claims:\n%s", got)
	}
}

// A file both sides changed is handed to the callback with the merge base's
// version, none for a file both sides added (the one base's version read by
// ID and nil where it lacks the file); content it returns is what the merge
// commits at the path, which is then no conflict unless something was kept
// beside it; and a file it returns no content for keeps ours, as before.
func TestAConflictFuncSeesTheBaseAndMayPutContentInPlaceOfOurs(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	commitAll := func(dir, message string, files map[string]string) {
		for name, content := range files {
			write(t, filepath.Join(dir, name), content)
		}
		testutil.Git(t, dir, "add", "-A")
		testutil.Git(t, dir, "commit", "-q", "-m", message)
	}
	commitAll(seed, "base", map[string]string{"a.json": "base a\n", "b.json": "base b\n"})
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	dir := filepath.Join(t.TempDir(), "clone")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	commitAll(dir, "ours", map[string]string{"a.json": "ours a\n", "b.json": "ours b\n", "c.json": "ours c\n"})
	commitAll(seed, "theirs", map[string]string{"a.json": "theirs a\n", "b.json": "theirs b\n", "c.json": "theirs c\n"})
	testutil.Git(t, seed, "push", "-q", "origin", "main")

	seen := map[string]string{}
	res, err := r.Pull(t.Context(), ConflictFunc(func(path string, bases *Bases, ours, theirs []byte) ([]byte, []string, error) {
		var base []byte
		if len(bases.Versions) == 1 {
			base = bases.Versions[0]
		} else {
			t.Errorf("%s: %d merge bases, want the one", path, len(bases.Versions))
		}
		seen[path] = strings.Join([]string{string(base), string(ours), string(theirs), fmt.Sprint(base == nil)}, "|")
		switch path {
		case "a.json":
			return []byte("merged a\n"), nil, nil
		case "b.json":
			write(t, filepath.Join(dir, "b.json.kept"), string(theirs))
			return []byte("merged b\n"), []string{"b.json.kept"}, nil
		}
		return nil, nil, nil
	}))
	if err != nil || !res.Updated {
		t.Fatalf("Pull: %+v, %v", res, err)
	}
	if seen["a.json"] != "base a\n|ours a\n|theirs a\n|false" || seen["c.json"] != "|ours c\n|theirs c\n|true" {
		t.Errorf("what the callback saw: %q", seen)
	}
	if strings.Join(res.Conflicts, ",") != "b.json,c.json" {
		t.Errorf("conflicts = %v; want b.json, kept beside, and c.json, ours kept", res.Conflicts)
	}
	for path, want := range map[string]string{"a.json": "merged a", "b.json": "merged b", "b.json.kept": "theirs b", "c.json": "ours c"} {
		if got := testutil.GitOut(t, dir, "show", "HEAD:"+path); got != want {
			t.Errorf("%s in the merge commit: %q, want %q", path, got, want)
		}
	}
	if status := testutil.GitOut(t, dir, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the merge:\n%s", status)
	}
	if msg := testutil.GitOut(t, dir, "log", "-1", "--format=%s"); msg != "sync: merge origin, 3 file(s) both sides changed, 2 conflict(s) kept for resolution" {
		t.Errorf("the merge commit's message: %q", msg)
	}
}

// With several merge bases, the callback is given each real base's version of
// the file, read by ID, in git's fold order, the oldest committer date first,
// with the version at the bases' own merge base under the second: in a
// criss-cross whose two bases both changed the file, y1 and x1, y1 committed
// earlier though made later, and v0 under them; never git's stage 1. The
// control: git's own merge with the binary driver holds the bases' common
// ancestor's version, v0, at stage 1, older than either base.
func TestAConflictFuncSeesEveryMergeBase(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	// Each commit at the hour given, so that the bases' dates say their order.
	at := func(hour int) { t.Setenv("GIT_COMMITTER_DATE", fmt.Sprintf("2001-01-01T%02d:00:00Z", hour)) }
	commit := func(content string) string {
		write(t, filepath.Join(seed, "a.json"), content)
		testutil.Git(t, seed, "commit", "-q", "-am", strings.TrimSpace(content))
		return rev(t, seed, "HEAD")
	}
	at(8)
	write(t, filepath.Join(seed, "a.json"), "v0\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "v0")
	// Two lines from v0, each merging the other's first commit with its own
	// version kept, then moving on: their merge bases are x1 and y1.
	testutil.Git(t, seed, "checkout", "-q", "-b", "x")
	at(10)
	x1 := commit("x1\n")
	testutil.Git(t, seed, "checkout", "-q", "-b", "y", "HEAD~1")
	at(9)
	y1 := commit("y1\n")
	at(11)
	testutil.Git(t, seed, "merge", "-q", "-s", "ours", "--no-edit", x1)
	commit("y2\n")
	testutil.Git(t, seed, "checkout", "-q", "x")
	testutil.Git(t, seed, "merge", "-q", "-s", "ours", "--no-edit", y1)
	commit("x2\n")
	testutil.Git(t, seed, "push", "-q", "origin", "x:main")
	dir := filepath.Join(t.TempDir(), "clone")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "push", "-q", "-f", "origin", "y:main")
	if bases := strings.Fields(testutil.GitOut(t, seed, "merge-base", "--all", "x", "y")); len(bases) != 2 {
		t.Fatalf("the fixture's merge bases: %v; want two", bases)
	}

	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	var seen []string
	res, err := r.Pull(t.Context(), ConflictFunc(func(path string, bases *Bases, ours, theirs []byte) ([]byte, []string, error) {
		for _, b := range bases.Versions {
			seen = append(seen, string(b))
		}
		if len(bases.Under) == 2 && bases.Under[0] == nil && bases.Under[1] != nil {
			for _, b := range bases.Under[1].Versions {
				seen = append(seen, "under "+string(b))
			}
		}
		return []byte("merged\n"), nil, nil
	}))
	if err != nil || !res.Updated || len(res.Conflicts) != 0 {
		t.Fatalf("Pull: %+v, %v", res, err)
	}
	if strings.Join(seen, "") != "y1\nx1\nunder v0\n" {
		t.Errorf("the callback saw the bases %q; want y1, x1, and v0 under them", seen)
	}

	// The control: stage 1 of git's own merge of the same two lines.
	testutil.Git(t, seed, "checkout", "-q", "x")
	if out, err := exec.Command("git", "-C", seed, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "merge.default=binary", "merge", "-q", "--no-edit", "y").CombinedOutput(); err == nil {
		t.Fatalf("the control's merge made no conflict:\n%s", out)
	}
	if stage1 := testutil.GitOut(t, seed, "show", ":1:a.json"); stage1 != "v0" {
		t.Errorf("the control: stage 1 is %q, not the bases' common ancestor's v0, so the test proves less than it says", stage1)
	}
}

// The fold of the merge bases is bounded at sixteen commits: five bases each
// made of a merge of the same two commits fold past it, and the callback is
// told so, with the five bases' versions alone. A callback of the two sides
// alone finds no merge base and reads none: nine bases, past the eight a fold
// takes, merge as before. The control: a ConflictFunc over the same nine
// fails the merge.
func TestTheFoldIsBoundedAndACallbackOfTheSidesReadsNoBase(t *testing.T) {
	testutil.RequireGit(t)
	pull := func(t *testing.T, n, under int, onConflict OnConflict) (PullResult, error) {
		remote := testutil.BareRemote(t)
		seed := testutil.CloneOf(t, remote)
		write(t, filepath.Join(seed, "a.json"), "v0\n")
		testutil.Git(t, seed, "add", "-A")
		testutil.Git(t, seed, "commit", "-q", "-m", "v0")
		testutil.CrissCross(t, seed, n, under, "a.json", "ours\n", "theirs\n")
		testutil.Git(t, seed, "push", "-q", "origin", "ours:main")
		dir := filepath.Join(t.TempDir(), "clone")
		if err := Clone(t.Context(), remote, dir); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, seed, "push", "-q", "-f", "origin", "theirs:main")
		return Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}.Pull(t.Context(), onConflict)
	}
	t.Run("past the bound", func(t *testing.T) {
		var seen *Bases
		res, err := pull(t, 5, 2, ConflictFunc(func(_ string, bases *Bases, _, _ []byte) ([]byte, []string, error) {
			seen = bases
			return []byte("merged\n"), nil, nil
		}))
		if err != nil || !res.Updated || seen == nil || !seen.Over || len(seen.Versions) != 5 || seen.Under != nil {
			t.Fatalf("Pull: %+v, %v; the callback saw %+v", res, err, seen)
		}
		for _, v := range seen.Versions {
			if string(v) != "v0\n" {
				t.Errorf("a base's version %q, want v0", v)
			}
		}
	})
	t.Run("nine bases, the two sides alone", func(t *testing.T) {
		res, err := pull(t, 9, 0, SidesFunc(func(_ string, _, theirs []byte) ([]byte, []string, error) { return theirs, nil, nil }))
		if err != nil || !res.Updated || len(res.Conflicts) != 0 {
			t.Fatalf("Pull: %+v, %v", res, err)
		}
	})
	t.Run("the control: nine bases, a ConflictFunc", func(t *testing.T) {
		_, err := pull(t, 9, 0, ConflictFunc(func(string, *Bases, []byte, []byte) ([]byte, []string, error) { return nil, nil, nil }))
		if err == nil || !strings.Contains(err.Error(), "9 merge bases with the branch, more than the 8") {
			t.Errorf("Pull: %v", err)
		}
	})
}

// Below its top pair, two merge bases of one committer date are in the
// reverse of git's list, as git reverses it. And each base after the second
// is folded against the merge bases of it and every base before it, git's
// hypothetical merge of those, not of it and the one before alone: of three
// bases, b0 and b2 are made off x, which b1 lacks, so that under b2 is x's
// version and not the root's.
func TestTheFoldFollowsGitsOrderBelowItsTopPair(t *testing.T) {
	testutil.RequireGit(t)
	t.Run("two bases of one date", func(t *testing.T) {
		t.Setenv("GIT_COMMITTER_DATE", "2001-01-01T08:00:00Z")
		seed := testutil.GitRepoWithCommit(t)
		testutil.CrissCross(t, seed, 2, 0, "a.json", "ours\n", "theirs\n")
		got, err := Repo{Dir: seed, Name: "mayor", Email: "mayor@machine", Held: true}.MergeBases(t.Context(), rev(t, seed, "ours"))
		listed := strings.Fields(testutil.GitOut(t, seed, "merge-base", "--all", "HEAD", "ours"))
		if err != nil || len(got) != 2 || len(listed) != 2 || got[0] != listed[1] || got[1] != listed[0] {
			t.Errorf("MergeBases = %v, %v; want git's list %v reversed", got, err, listed)
		}
	})
	t.Run("each base against every one before it", func(t *testing.T) {
		remote := testutil.BareRemote(t)
		seed := testutil.CloneOf(t, remote)
		commit := func(hour int, file, content string) string {
			t.Setenv("GIT_COMMITTER_DATE", fmt.Sprintf("2001-01-01T%02d:00:00Z", hour))
			write(t, filepath.Join(seed, file), content)
			testutil.Git(t, seed, "add", "-A")
			testutil.Git(t, seed, "commit", "-q", "-m", file)
			return rev(t, seed, "HEAD")
		}
		root := commit(8, "a.json", "v0\n")
		x := commit(9, "a.json", "x\n")
		for i, from := range []string{x, root, x} {
			testutil.Git(t, seed, "checkout", "-q", "-B", fmt.Sprintf("b%d", i), from)
			commit(10+i, fmt.Sprintf("b%d.txt", i), "b\n")
		}
		for _, side := range []string{"ours", "theirs"} {
			testutil.Git(t, seed, "checkout", "-q", "-B", side, root)
			testutil.Git(t, seed, "merge", "-q", "--no-ff", "-m", side, "b0", "b1", "b2")
			commit(13, "a.json", side+"\n")
		}
		testutil.Git(t, seed, "push", "-q", "origin", "ours:main")
		dir := filepath.Join(t.TempDir(), "clone")
		if err := Clone(t.Context(), remote, dir); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, seed, "push", "-q", "-f", "origin", "theirs:main")
		var seen *Bases
		res, err := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}.Pull(t.Context(), ConflictFunc(func(_ string, bases *Bases, _, _ []byte) ([]byte, []string, error) {
			seen = bases
			return []byte("merged\n"), nil, nil
		}))
		if err != nil || !res.Updated || seen == nil || len(seen.Versions) != 3 || len(seen.Under) != 3 || seen.Under[1] == nil || seen.Under[2] == nil {
			t.Fatalf("Pull: %+v, %v; the callback saw %+v", res, err, seen)
		}
		if got := string(seen.Versions[0]) + string(seen.Versions[1]) + string(seen.Versions[2]); got != "x\nv0\nx\n" {
			t.Errorf("the bases' versions %q; want b0's, b1's, and b2's, by date", got)
		}
		if got := string(seen.Under[1].Versions[0]); got != "v0\n" {
			t.Errorf("under b1, %q; want the root's", got)
		}
		if got := string(seen.Under[2].Versions[0]); got != "x\n" {
			t.Errorf("under b2, %q; want x's, the merge base of b2 and both before it, not the root's of b2 and b1 alone", got)
		}
	})
}

// A control of git's own: under the held config and the binary driver for
// every path, as MergeRef merges, a side that changed only a file's mode and
// one that changed only its content merge with no conflict, to the file at
// the one's mode with the other's content. So the take holds a record to
// mode 100644 before any merge.
func TestGitMergesAModeApartFromTheContent(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "a.json"), "v0\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "v0")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	dir := filepath.Join(t.TempDir(), "clone")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "a.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "commit", "-q", "-am", "the mode")
	write(t, filepath.Join(seed, "a.json"), "v1\n")
	testutil.Git(t, seed, "commit", "-q", "-am", "the content")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	res, err := r.Pull(t.Context(), ConflictFunc(func(path string, _ *Bases, _, _ []byte) ([]byte, []string, error) {
		t.Errorf("%s reached the callback, as a file both sides changed", path)
		return nil, nil, nil
	}))
	if err != nil || !res.Updated || len(res.Conflicts) != 0 {
		t.Fatalf("Pull: %+v, %v", res, err)
	}
	if got := testutil.GitOut(t, dir, "ls-tree", "HEAD", "a.json"); !strings.HasPrefix(got, "100755 blob ") {
		t.Errorf("the merge holds %q; want the mode one side gave it", got)
	}
	if got := testutil.GitOut(t, dir, "show", "HEAD:a.json"); got != "v1" {
		t.Errorf("the merge holds %q; want the content the other side gave it", got)
	}
}

// A clone of records that have no commit yet is a clone with an unborn
// branch, which a take asks about before it fetches.
func TestAnEmptyCloneIsNothingToTake(t *testing.T) {
	testutil.RequireGit(t)
	records := filepath.Join(t.TempDir(), "records")
	if err := Init(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(t.TempDir(), "architect", "records")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CloneNoLocal(t.Context(), records, clone); err != nil {
		t.Fatalf("CloneNoLocal of empty records: %v", err)
	}
	if head, err := FolderHead(t.Context(), clone, "main"); err != nil || head != "" {
		t.Errorf("FolderHead of an empty clone = %q, %v", head, err)
	}
	r := Repo{Dir: records, Name: "mayor", Email: "mayor@machine", Held: true}
	if err := r.FetchBranchFrom(t.Context(), clone, "main", ArchitectRef); err == nil {
		t.Error("a fetch of an unborn branch succeeded")
	}
	if head, err := FolderHead(t.Context(), clone+"/", "main"); err == nil || head != "" {
		t.Errorf("a folder with a trailing slash: %q, %v", head, err)
	}
}

// A take of a clone whose branch shares no history with the records is told
// apart, and a fetch from a folder that is not written plainly is refused
// before any git runs.
func TestATakeTellsAnUnrelatedCloneApart(t *testing.T) {
	r := newRecords(t)
	testutil.Git(t, r.clone, "checkout", "-q", "--orphan", "rewritten")
	testutil.Git(t, r.clone, "commit", "-q", "--allow-empty", "-m", "another beginning")
	testutil.Git(t, r.clone, "branch", "-q", "-D", "main")
	testutil.Git(t, r.clone, "branch", "-q", "-m", "main")
	ctx := t.Context()
	if err := r.daemon.FetchBranchFrom(ctx, r.clone, "main", ArchitectRef); err != nil {
		t.Fatal(err)
	}
	tip, err := r.daemon.TakenRef(ctx, ArchitectRef)
	if err != nil || tip == "" {
		t.Fatal(tip, err)
	}
	if related, err := r.daemon.Related(ctx, tip); err != nil || related {
		t.Errorf("Related = %v, %v for a rewritten branch", related, err)
	}
	if err := r.daemon.FetchBranchFrom(ctx, r.clone+"/", "main", ArchitectRef); err == nil || !strings.Contains(err.Error(), "written plainly") {
		t.Errorf("a folder with a trailing slash: %v", err)
	}
	if err := r.daemon.FetchBranchFrom(ctx, r.clone, "main", "refs/heads/main"); err == nil || !strings.Contains(err.Error(), "refs/architect") {
		t.Errorf("a fetch into a branch: %v", err)
	}
	if out, err := exec.Command("git", "-C", r.daemon.Dir, "rev-parse", "--verify", "--quiet", "refs/heads/main").Output(); err != nil || strings.TrimSpace(string(out)) != rev(t, r.daemon.Dir, "HEAD") {
		t.Errorf("main moved: %q, %v", out, err)
	}
}

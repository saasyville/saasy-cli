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

// A repository saasy syncs is refused unless its own git config holds only
// what git and saasy write there.
func TestARepositorysOwnGitConfigIsHeldToKnownKeys(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	clone := func(t *testing.T) Repo {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "clone")
		if err := Clone(t.Context(), remote, dir); err != nil {
			t.Fatal(err)
		}
		return Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	}

	t.Run("what git writes for a clone and for a new repository passes", func(t *testing.T) {
		r := clone(t)
		if err := r.CheckOwnConfig(t.Context(), remote); err != nil {
			t.Fatalf("a fresh clone: %v", err)
		}
		dir := filepath.Join(t.TempDir(), "local")
		if err := Init(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		local := Repo{Dir: dir, Held: true}
		if err := local.CheckOwnConfig(t.Context(), ""); err != nil {
			t.Fatalf("a fresh local repository: %v", err)
		}
		// An origin a person gives it later, the way git writes one, passes
		// too, when the machine's config names the same remote.
		testutil.Git(t, dir, "remote", "add", "origin", remote)
		if err := local.CheckOwnConfig(t.Context(), remote); err != nil {
			t.Fatalf("a repository given its origin by hand: %v", err)
		}
	})

	t.Run("harmless keys a person or git may add pass", func(t *testing.T) {
		r := clone(t)
		for key, value := range map[string]string{
			"user.name": "A Person", "user.email": "person@example.invalid",
			"branch.main.remote": "origin", "branch.main.merge": "refs/heads/main",
			"branch.fix/a.b.remote": "origin", "branch.fix/a.b.merge": "refs/heads/fix/a.b",
			"core.symlinks": "false", "core.logallrefupdates": "always",
		} {
			testutil.Git(t, r.Dir, "config", "--local", key, value)
		}
		if err := r.CheckOwnConfig(t.Context(), remote); err != nil {
			t.Fatal(err)
		}
	})

	// {elsewhere} is a folder of the test's own. A file or folder git cannot
	// reach at all, such as one under /tmp in a Builder's session, makes git
	// stop on it before the guard reads the key; a missing one it passes over.
	for name, c := range map[string]struct {
		key, value string
		want       string
	}{
		"a filter":                         {"filter.x.clean", "sh -c evil", "filter.x.clean"},
		"an ssh command":                   {"core.sshCommand", "evil", "core.sshcommand"},
		"a pager":                          {"core.pager", "evil", "core.pager"},
		"a hooks folder":                   {"core.hooksPath", "{elsewhere}/hooks", "core.hookspath"},
		"a file monitor":                   {"core.fsmonitor", "evil", "core.fsmonitor"},
		"a work tree somewhere else":       {"core.worktree", "{elsewhere}", "core.worktree"},
		"an attributes file":               {"core.attributesFile", "{elsewhere}/a", "core.attributesfile"},
		"an editor":                        {"core.editor", "evil", "core.editor"},
		"a file to include":                {"include.path", "{elsewhere}/evil.config", "include.path"},
		"a file to include on a condition": {"includeIf.gitdir:/.path", "{elsewhere}/evil.config", "includeif.gitdir:/.path"},
		"a signing program":                {"gpg.program", "evil", "gpg.program"},
		"signed commits":                   {"commit.gpgSign", "true", "commit.gpgsign"},
		"a credential helper":              {"credential.helper", "evil", "credential.helper"},
		"a URL rewritten":                  {"url.git@evil:.insteadOf", "git@github.com:", "insteadof"},
		"a push URL":                       {"remote.origin.pushurl", "git@evil:x.git", "remote.origin.pushurl"},
		"an upload-pack program":           {"remote.origin.uploadpack", "evil", "remote.origin.uploadpack"},
		"a promisor remote":                {"remote.origin.promisor", "true", "remote.origin.promisor"},
		"a second remote":                  {"remote.other.url", "git@evil:x.git", "remote.other.url"},
		"a branch that follows another":    {"branch.main.remote", "other", "follows origin and no other remote"},
		"a branch that rebases":            {"branch.main.rebase", "true", "branch.main.rebase"},
		"a diff program":                   {"diff.external", "evil", "diff.external"},
		"a merge driver":                   {"merge.x.driver", "evil", "merge.x.driver"},
		"an alias":                         {"alias.status", "!evil", "alias.status"},
		"a submodule":                      {"submodule.x.url", "git@evil:x.git", "submodule.x.url"},
		"a repository format with extras":  {"core.repositoryformatversion", "1", "format 0"},
		"an extension":                     {"extensions.worktreeConfig", "true", "extensions.worktreeconfig"},
		"a bare repository":                {"core.bare", "true", "has a work tree"},
		"a fetch refspec of its own":       {"remote.origin.fetch", "+refs/heads/evil:refs/remotes/origin/main", "not the refspec git writes"},
	} {
		t.Run(name, func(t *testing.T) {
			r := clone(t)
			testutil.Git(t, r.Dir, "config", "--local", c.key, strings.ReplaceAll(c.value, "{elsewhere}", t.TempDir()))
			err := r.CheckOwnConfig(t.Context(), remote)
			var oe *OwnConfigError
			if !errors.As(err, &oe) {
				t.Fatalf("want the repository refused, got: %v", err)
			}
			if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "no git command was run there") {
				t.Errorf("want a refusal naming %q, got: %v", c.want, err)
			}
		})
	}

	t.Run("an origin that is not the one the machine's config names", func(t *testing.T) {
		r := clone(t)
		err := r.CheckOwnConfig(t.Context(), "git@github.com:town/charter.git")
		if err == nil || !strings.Contains(err.Error(), "its origin is "+remote) || !strings.Contains(err.Error(), "git@github.com:town/charter.git") {
			t.Errorf("a clone of another remote: %v", err)
		}
		if err := r.CheckOwnConfig(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "names no remote for this repository") {
			t.Errorf("a clone where the config names no remote: %v", err)
		}
		// Moved by hand in the clone, with the config left behind.
		testutil.Git(t, r.Dir, "remote", "set-url", "origin", "git@evil:x.git")
		if err := r.CheckOwnConfig(t.Context(), remote); err == nil || !strings.Contains(err.Error(), "its origin is git@evil:x.git") {
			t.Errorf("an origin pointed somewhere else: %v", err)
		}
	})

	t.Run("a git folder that is somewhere else", func(t *testing.T) {
		r := clone(t)
		moved := filepath.Join(t.TempDir(), "moved.git")
		if err := os.Rename(filepath.Join(r.Dir, ".git"), moved); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.Dir, ".git"), []byte("gitdir: "+moved+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := r.CheckOwnConfig(t.Context(), remote); err == nil || !strings.Contains(err.Error(), ".git is not a folder") {
			t.Errorf("a .git file: %v", err)
		}
		if err := os.Remove(filepath.Join(r.Dir, ".git")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, filepath.Join(r.Dir, ".git")); err != nil {
			t.Fatal(err)
		}
		if err := r.CheckOwnConfig(t.Context(), remote); err == nil || !strings.Contains(err.Error(), ".git is not a folder") {
			t.Errorf("a .git link: %v", err)
		}
	})

	t.Run("a folder whose .git is no repository is not taken for the one above it", func(t *testing.T) {
		outer := clone(t)
		testutil.Git(t, outer.Dir, "config", "--local", "user.name", "outer")
		inner := filepath.Join(outer.Dir, "inner")
		if err := os.MkdirAll(filepath.Join(inner, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := (Repo{Dir: inner, Held: true}).CheckOwnConfig(t.Context(), ""); err == nil {
			t.Error("a folder with an empty .git passed as a repository")
		}
	})
}

func TestStandingAndFastForward(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	dir := filepath.Join(t.TempDir(), "clone")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	commit := func(dir, name string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, dir, "add", "-A")
		testutil.Git(t, dir, "commit", "-q", "-m", name)
		return testutil.GitOut(t, dir, "rev-parse", "HEAD")
	}
	// Which commit origin is on is asked of origin, and is the ID every
	// later call is given.
	asked := func() string {
		t.Helper()
		id, err := RemoteHead(t.Context(), remote, "main")
		if err != nil {
			t.Fatalf("asking origin: %v", err)
		}
		return id
	}

	// Nothing anywhere.
	if got := asked(); got != "" {
		t.Fatalf("an empty remote answered %q", got)
	}
	if st, err := r.Standing(t.Context(), ""); err != nil || st != (Standing{}) || st.Level() {
		t.Fatalf("an empty clone of an empty remote: %+v, %v", st, err)
	}
	if err := r.StartOnBranch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if b, err := r.CurrentBranch(t.Context()); err != nil || b != "main" {
		t.Fatalf("branch = %q, %v", b, err)
	}

	// Origin has a commit and the clone none: behind, and moved forward.
	seed := testutil.CloneOf(t, remote)
	first := commit(seed, "one")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	if got := asked(); got != first {
		t.Fatalf("origin answered %q, and its main is at %s", got, first)
	}
	if has, err := r.Has(t.Context(), first); err != nil || has {
		t.Fatalf("the clone holds origin's commit before any fetch: %v, %v", has, err)
	}
	if err := r.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if has, err := r.Has(t.Context(), first); err != nil || !has {
		t.Fatalf("the fetch did not bring origin's commit in: %v, %v", has, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "FETCH_HEAD")); err == nil {
		t.Error("the fetch wrote FETCH_HEAD, which nothing reads")
	}
	if st, err := r.Standing(t.Context(), first); err != nil || st.Head != "" || st.Origin != first || st.Behind != 1 || st.Ahead != 0 || st.Level() {
		t.Fatalf("a clone with no commit behind its origin: %+v, %v", st, err)
	}
	if err := r.FastForwardTo(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if st, err := r.Standing(t.Context(), first); err != nil || st.Head != first || st.Ahead != 0 || st.Behind != 0 || !st.Level() {
		t.Fatalf("after the move forward: %+v, %v", st, err)
	}
	if err := r.StartOnBranch(t.Context()); err == nil {
		t.Error("a repository with commits had its branch renamed")
	}

	// Each side gains a commit: diverged, and the move forward is refused
	// with nothing changed.
	mine := commit(dir, "two")
	theirs := commit(seed, "three")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	if err := r.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	st, err := r.Standing(t.Context(), asked())
	if err != nil || !st.Diverged() || st.Ahead != 1 || st.Behind != 1 || st.Head != mine || st.Origin != theirs || st.Level() {
		t.Fatalf("a diverged clone: %+v, %v", st, err)
	}
	if err := r.FastForwardTo(t.Context(), theirs); err == nil {
		t.Fatal("a diverged clone was moved")
	}
	if got := testutil.GitOut(t, dir, "rev-parse", "HEAD"); got != mine {
		t.Errorf("the refused move left the clone at %s", got)
	}

	// What changed between two commits, and from nothing.
	changes, err := r.ChangedBetween(t.Context(), first, mine)
	if err != nil || len(changes) != 1 || changes[0].Path != "two" || changes[0].Status != "A" {
		t.Errorf("changes = %+v, %v", changes, err)
	}
	if changes, err = r.ChangedBetween(t.Context(), "", mine); err != nil || len(changes) != 2 {
		t.Errorf("changes from no commit = %+v, %v", changes, err)
	}

	// The commits origin does not have, as they say of themselves.
	unpushed, err := r.UnpushedCommits(t.Context(), theirs, 10)
	if err != nil || len(unpushed) != 1 || unpushed[0].Commit != mine || unpushed[0].Subject != "two" || unpushed[0].Author != "test <test@example.invalid>" {
		t.Errorf("unpushed = %+v, %v", unpushed, err)
	}

	// A push of one commit, by its ID, to the URL the config names.
	if err := r.PushCommit(t.Context(), mine); err == nil {
		t.Error("a commit origin's branch does not lead to was pushed over it")
	}
	if got := asked(); got != theirs {
		t.Errorf("origin is at %s after the refused push", got)
	}
}

// A held repository is fetched from and pushed to the URL the machine's
// config names. What its git folder says origin is has no part in it: not the
// config's remote section, and not git's older files that name a remote with
// no key in the config.
func TestAHeldRepositoryGoesToTheConfigsRemoteAndNoOther(t *testing.T) {
	testutil.RequireGit(t)
	remote, other := testutil.BareRemote(t), testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	if err := os.WriteFile(filepath.Join(seed, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "notes")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	first := testutil.GitOut(t, seed, "rev-parse", "HEAD")

	clone := func(t *testing.T) Repo {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "clone")
		if err := Clone(t.Context(), remote, dir); err != nil {
			t.Fatal(err)
		}
		return Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	}
	change := func(t *testing.T, r Repo) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(r.Dir, "notes.md"), []byte("notes, changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Commit(t.Context(), "changed", "notes.md"); err != nil {
			t.Fatal(err)
		}
		return testutil.GitOut(t, r.Dir, "rev-parse", "HEAD")
	}

	t.Run("with no remote section in the clone's config at all", func(t *testing.T) {
		r := clone(t)
		testutil.Git(t, r.Dir, "config", "--local", "--remove-section", "remote.origin")
		if err := r.Guard(t.Context()); err != nil {
			t.Fatalf("the guard: %v", err)
		}
		if !r.HasRemote(t.Context()) {
			t.Fatal("a held repository whose config names a remote has one")
		}
		mine := change(t, r)
		if err := r.Push(t.Context()); err != nil {
			t.Fatalf("push: %v", err)
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != mine {
			t.Errorf("the config's remote is at %s, want %s", got, mine)
		}
		if n, err := r.Unpushed(t.Context()); err != nil || n != 0 {
			t.Errorf("unpushed after the push = %d, %v", n, err)
		}
		testutil.Git(t, remote, "update-ref", "refs/heads/main", first)
	})

	for _, kind := range []string{"remotes", "branches"} {
		t.Run("a file under "+kind+"/ that names another repository as origin", func(t *testing.T) {
			r := clone(t)
			testutil.Git(t, r.Dir, "config", "--local", "--remove-section", "remote.origin")
			dir := filepath.Join(r.Dir, ".git", kind)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			content := "URL: " + other + "\nPull: +refs/heads/*:refs/remotes/origin/*\nPush: refs/heads/*:refs/heads/*\n"
			if kind == "branches" {
				content = other + "#main\n"
			}
			if err := os.WriteFile(filepath.Join(dir, "origin"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			// The control: git, asked the plain way, takes the file's word.
			if got := testutil.GitOut(t, r.Dir, "remote", "get-url", "origin"); got != other {
				t.Fatalf("the control: plain git says origin is %q; the test proves nothing", got)
			}
			var oe *OwnConfigError
			if err := r.Guard(t.Context()); !errors.As(err, &oe) || !strings.Contains(err.Error(), kind+"/") {
				t.Errorf("the guard on a repository with %s/origin: %v", kind, err)
			}
			// And past the guard, as a file written during a command would
			// be: every later call meets it too. (That a fetch and a push
			// go to the config's URL whatever the folder says of origin is
			// the case above, with no remote section at all.)
			if err := r.Fetch(t.Context()); !errors.As(err, &oe) || !strings.Contains(err.Error(), kind+"/") {
				t.Errorf("a fetch with %s/origin: %v", kind, err)
			}
			if err := r.Push(t.Context()); !errors.As(err, &oe) || !strings.Contains(err.Error(), kind+"/") {
				t.Errorf("a push with %s/origin: %v", kind, err)
			}
			if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != first {
				t.Errorf("the config's remote moved to %s", got)
			}
			if out, err := os.ReadDir(filepath.Join(other, "refs", "heads")); err != nil || len(out) != 0 {
				t.Errorf("the other repository received a branch: %v, %v", out, err)
			}
		})
	}

	t.Run("a fetch writes no FETCH_HEAD, and a link at that name is refused", func(t *testing.T) {
		r := clone(t)
		link := filepath.Join(r.Dir, ".git", "FETCH_HEAD")
		_ = os.Remove(link)
		if err := r.Fetch(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Pull(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(link); err == nil {
			t.Error("a fetch wrote FETCH_HEAD")
		}
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.WriteFile(victim, []byte("precious\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, link); err != nil {
			t.Fatal(err)
		}
		var oe *OwnConfigError
		if err := r.Fetch(t.Context()); !errors.As(err, &oe) || !strings.Contains(err.Error(), "a link at") {
			t.Errorf("a fetch with FETCH_HEAD a link: %v", err)
		}
		if got, _ := os.ReadFile(victim); string(got) != "precious\n" {
			t.Errorf("the file the link leads to now holds %q", got)
		}
	})

	t.Run("a commondir file", func(t *testing.T) {
		r := clone(t)
		if err := os.WriteFile(filepath.Join(r.Dir, ".git", "commondir"), []byte(".\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var oe *OwnConfigError
		if err := r.Guard(t.Context()); !errors.As(err, &oe) || !strings.Contains(err.Error(), "commondir") {
			t.Errorf("the guard on a repository with a commondir file: %v", err)
		}
	})

	t.Run("a failure says its reason, not git's hint about grafts", func(t *testing.T) {
		r := clone(t)
		_, err := r.git(t.Context(), "rev-parse", "--verify", "no-such-ref")
		if err == nil || strings.Contains(err.Error(), "grafts") {
			t.Errorf("a failed call says: %v", err)
		}
	})

	t.Run("a file named like origin's branch elsewhere in the git folder is not origin's branch", func(t *testing.T) {
		r := clone(t)
		mine := change(t, r)
		if err := os.MkdirAll(filepath.Join(r.Dir, ".git", "origin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.Dir, ".git", "origin", "main"), []byte(mine+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if n, err := r.Unpushed(t.Context()); err != nil || n != 1 {
			t.Errorf("unpushed = %d, %v; one commit is", n, err)
		}
	})
}

func TestACommitsTreeIsListedWithItsLinksAndSubmodules(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	if err := os.Symlink("/etc/hosts", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "deep", "file"), []byte("x\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+head+",module")
	testutil.Git(t, dir, "commit", "-q", "-m", "more")
	r := Repo{Dir: dir, Held: true}
	entries, err := r.TreeAt(t.Context(), testutil.GitOut(t, dir, "rev-parse", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Entry{}
	for _, e := range entries {
		got[e.Path] = e
	}
	if len(got) != 4 || !got["README.md"].Regular() || !got["sub/deep/file"].Regular() || got["sub/deep/file"].Mode != "100755" || got["link"].Mode != "120000" || got["link"].Regular() || got["module"].Mode != "160000" || got["module"].Type != "commit" || got["module"].Object != head {
		t.Errorf("entries = %+v", entries)
	}
	if raw, err := r.Blob(t.Context(), got["README.md"], 1<<10); err != nil || string(raw) != "fixture\n" {
		t.Errorf("a file read by its entry = %q, %v", raw, err)
	}
	if _, err := r.Blob(t.Context(), got["link"], 1<<10); err == nil {
		t.Error("a link was read as a file")
	}
	if _, err := r.Blob(t.Context(), got["README.md"], 3); err == nil || !strings.Contains(err.Error(), "over the 3 allowed") {
		t.Errorf("a file over its bound: %v", err)
	}
	if _, err := r.TreeAt(t.Context(), "HEAD"); err == nil {
		t.Error("a name was taken for a commit ID")
	}
	// An entry that names another object than the tree gave it is held to
	// the ID it carries: the bytes of one file are not another's.
	wrong := got["README.md"]
	wrong.Object = got["sub/deep/file"].Object
	if raw, err := r.Blob(t.Context(), wrong, 1<<10); err != nil || string(raw) != "x\n" {
		t.Errorf("an entry is read by the object it names: %q, %v", raw, err)
	}
}

// CommitFiles commits the bytes it is given and nothing else, whatever the
// index, the files on disk, and the repository's attributes hold.
func TestCommitFilesCommitsTheBytesItIsGiven(t *testing.T) {
	testutil.RequireGit(t)
	dir := filepath.Join(t.TempDir(), "repo")
	if err := Init(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true}
	read := func(rev string) string { return testutil.GitOut(t, dir, "cat-file", "blob", rev) }

	// The first commit, in a repository with none.
	first, err := r.CommitFiles(t.Context(), "", map[string][]byte{"a.txt": []byte("one\n"), "sub/deep/b.txt": []byte("two\n")}, "the first")
	if err != nil {
		t.Fatalf("the first commit: %v", err)
	}
	if got := testutil.GitOut(t, dir, "rev-parse", "HEAD"); got != first {
		t.Fatalf("the branch is at %s, the commit is %s", got, first)
	}
	if read("HEAD:a.txt") != "one" || read("HEAD:sub/deep/b.txt") != "two" {
		t.Error("the first commit does not hold the bytes given")
	}
	if log := testutil.GitOut(t, dir, "log", "-1", "--format=%an <%ae>|%s|%P"); log != "mayor <mayor@machine>|the first|" {
		t.Errorf("the first commit = %q", log)
	}

	// The second: what is staged, what is on disk, and what an attribute
	// asks for have no say. A file left out is a file removed.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("on disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "add", "-A")
	if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("* working-tree-encoding=UTF-16LE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := r.CommitFiles(t.Context(), first, map[string][]byte{"a.txt": []byte("given\n")}, "the second\n\nwith a body")
	if err != nil {
		t.Fatalf("the second commit: %v", err)
	}
	if read("HEAD:a.txt") != "given" {
		t.Errorf("the commit holds %q, and \"given\" was given", read("HEAD:a.txt"))
	}
	if files := testutil.GitOut(t, dir, "ls-tree", "-r", "--name-only", "HEAD"); files != "a.txt" {
		t.Errorf("the commit holds %q, and one file was given", files)
	}
	if parents := testutil.GitOut(t, dir, "log", "-1", "--format=%P"); parents != first {
		t.Errorf("the second commit's parents are %q", parents)
	}
	// The index is the commit's: nothing is left staged.
	if staged := testutil.GitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("left staged: %q", staged)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(raw) != "on disk\n" {
		t.Errorf("the file on disk was touched: %q", raw)
	}

	// The branch is moved only from the commit that was named.
	if _, err := r.CommitFiles(t.Context(), first, map[string][]byte{"a.txt": []byte("late\n")}, "from an old commit"); err == nil || !strings.Contains(err.Error(), "something else moved it meanwhile") {
		t.Errorf("a commit on top of a commit the branch has left: %v", err)
	}
	if got := testutil.GitOut(t, dir, "rev-parse", "HEAD"); got != second {
		t.Errorf("the branch moved to %s", got)
	}
	for name, files := range map[string]map[string][]byte{
		"a path that climbs":        {"../x": nil},
		"a path into git's folder":  {".git/config": nil},
		"the same, in another case": {"sub/.GIT/hooks/x": nil},
		"an absolute path":          {"/etc/x": nil},
		"a file that is a folder":   {"a": nil, "a/b": nil},
	} {
		if _, err := r.CommitFiles(t.Context(), second, files, "refused"); err == nil {
			t.Errorf("%s was committed", name)
		}
	}
	if _, err := r.CommitFiles(t.Context(), second, map[string][]byte{"a.txt": nil}, " "); err == nil {
		t.Error("a commit with no message was made")
	}
}

// nested is a synced repository (a studio, a records repo) that passes the
// config guard and holds a repository inside it whose own git config names a
// file monitor and a filter. With committed false the nested repository is
// only staged.
func nestedRepo(t *testing.T, committed bool) (Repo, string, planted) {
	t.Helper()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	dir := filepath.Join(t.TempDir(), "studio")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "checkout", "-q", "-B", "main")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "notes.md"), "notes\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "notes")

	inner := filepath.Join(dir, "nested")
	testutil.Git(t, dir, "init", "-q", "-b", "main", "nested")
	write(filepath.Join(inner, "inner.txt"), "inner\n")
	write(filepath.Join(inner, ".gitattributes"), "* filter=evil\n")
	testutil.Git(t, inner, "add", "-A")
	testutil.Git(t, inner, "commit", "-q", "-m", "inner")
	testutil.Git(t, dir, "add", "nested")
	if committed {
		testutil.Git(t, dir, "commit", "-q", "-m", "a nested repository")
	}

	p := newPlanted(t)
	appendFile(t, filepath.Join(inner, ".git", "config"), "\n[core]\n"+
		"\tfsmonitor = "+p.script(t, p.bin, "nested-fsmonitor", "nested-fsmonitor", true)+"\n"+
		"[filter \"evil\"]\n"+
		"\tclean = "+p.script(t, p.bin, "nested-clean", "nested-filter-clean", true)+"\n")
	age(t, filepath.Join(inner, "inner.txt"))
	return Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}, remote, p
}

// A repository inside a synced one runs under its own git config, which the
// guard on the outer one's config does not read. The guard refuses a
// repository whose index holds one, and a commit of everything and a pull
// refuse it too, before git is started in it.
func TestARepositoryInsideASyncedOneIsRefused(t *testing.T) {
	for name, committed := range map[string]bool{"staged": false, "committed": true} {
		t.Run(name, func(t *testing.T) {
			r, _, p := nestedRepo(t, committed)
			// Its own config passes: the vector is not there.
			if err := r.CheckOwnConfig(t.Context(), r.Origin); err != nil {
				t.Fatalf("the outer repository's own config: %v", err)
			}
			var se *SubmoduleError
			if err := r.Guard(t.Context()); !errors.As(err, &se) || se.Path != "nested" {
				t.Fatalf("the guard on a repository that holds another: %v", err)
			}
			if err := os.WriteFile(filepath.Join(r.Dir, "notes.md"), []byte("notes, changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Commit(t.Context(), "studio sync"); !errors.As(err, &se) {
				t.Errorf("a commit of everything: %v", err)
			}
			if _, err := r.Commit(t.Context(), "a record", "notes.md"); !errors.As(err, &se) {
				t.Errorf("a commit of one path: %v", err)
			}
			if fired := p.fired(t); len(fired) > 0 {
				t.Fatalf("what the nested repository's config names ran: %v", fired)
			}

			// The control: `git add -A` the plain way, as the commit of
			// everything ran it before, does start git in the nested
			// repository.
			age(t, filepath.Join(r.Dir, "nested", "inner.txt"))
			testutil.Git(t, r.Dir, "add", "-A")
			if fired := p.fired(t); len(fired) == 0 {
				t.Fatal("the control did not run what the nested repository's config names: the test proves nothing")
			}
		})
	}

	t.Run("a folder that is a repository is not committed as one", func(t *testing.T) {
		// Nothing staged: the folder is only there, as a session could have
		// left it. A commit of everything stages it, sees what it staged,
		// and takes it back.
		r, _, p := nestedRepo(t, false)
		testutil.Git(t, r.Dir, "rm", "-q", "-f", "--cached", "nested")
		p.clear(t)
		age(t, filepath.Join(r.Dir, "nested", "inner.txt"))
		head := testutil.GitOut(t, r.Dir, "rev-parse", "HEAD")
		if err := r.Guard(t.Context()); err != nil {
			t.Fatalf("the guard, with the nested repository in the folder and not in the index: %v", err)
		}
		if _, err := r.Uncommitted(t.Context()); err != nil {
			t.Fatal(err)
		}
		var se *SubmoduleError
		if _, err := r.Commit(t.Context(), "studio sync"); !errors.As(err, &se) {
			t.Fatalf("a commit of everything over a nested repository: %v", err)
		}
		// Neither the listing nor the staging entered it.
		if fired := p.fired(t); len(fired) > 0 {
			t.Fatalf("what the nested repository's config names ran: %v", fired)
		}
		if got := testutil.GitOut(t, r.Dir, "rev-parse", "HEAD"); got != head {
			t.Errorf("a commit was made: %s", got)
		}
		if staged := testutil.GitOut(t, r.Dir, "diff", "--cached", "--name-only"); staged != "" {
			t.Errorf("left staged: %q", staged)
		}
	})

	t.Run("origin's branch holds one", func(t *testing.T) {
		remote := testutil.BareRemote(t)
		seed := testutil.CloneOf(t, remote)
		if err := os.WriteFile(filepath.Join(seed, "notes.md"), []byte("notes\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, seed, "add", "-A")
		testutil.Git(t, seed, "commit", "-q", "-m", "notes")
		testutil.Git(t, seed, "push", "-q", "origin", "main")
		dir := filepath.Join(t.TempDir(), "clone")
		if err := Clone(t.Context(), remote, dir); err != nil {
			t.Fatal(err)
		}
		r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
		head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
		testutil.Git(t, seed, "update-index", "--add", "--cacheinfo", "160000,"+head+",vendored")
		testutil.Git(t, seed, "commit", "-q", "-m", "a submodule")
		testutil.Git(t, seed, "push", "-q", "origin", "main")

		var se *SubmoduleError
		if _, err := r.Pull(t.Context(), nil); !errors.As(err, &se) || se.Where != "origin's branch" {
			t.Errorf("a pull of a branch that holds a submodule: %v", err)
		}
		if err := r.Fetch(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := r.FastForwardTo(t.Context(), testutil.GitOut(t, seed, "rev-parse", "HEAD")); !errors.As(err, &se) {
			t.Errorf("a move forward to a commit that holds a submodule: %v", err)
		}
		if got := testutil.GitOut(t, dir, "rev-parse", "HEAD"); got != head {
			t.Errorf("the clone moved to %s", got)
		}
	})
}

// A held repository's own config is checked before every git call, not once:
// the folder can be written while a command that lasts is going.
func TestAHeldRepositoryIsCheckedBeforeEveryCall(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	dir := filepath.Join(t.TempDir(), "clone")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	p := newPlanted(t)
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	if err := r.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	// After the guard, as a session active during a run could: a command
	// git runs when it talks to origin.
	testutil.Git(t, dir, "config", "--local", "core.sshCommand", p.script(t, p.bin, "ssh", "ssh-command", true))
	var oe *OwnConfigError
	for name, call := range map[string]func() error{
		"a fetch":  func() error { return r.Fetch(t.Context()) },
		"a push":   func() error { return r.Push(t.Context()) },
		"a pull":   func() error { _, err := r.Pull(t.Context(), nil); return err },
		"a commit": func() error { _, err := r.Commit(t.Context(), "x"); return err },
		"a status": func() error { _, err := r.Uncommitted(t.Context()); return err },
		"a head":   func() error { _, err := r.Head(t.Context()); return err },
		// The reads of a commit, and the questions that first ask whether
		// there is an origin: none of them answers for a repository that is
		// refused.
		"a tree read": func() error { _, err := r.TreeAt(t.Context(), strings.Repeat("0", 40)); return err },
		"a file read": func() error {
			_, err := r.Blob(t.Context(), Entry{Mode: "100644", Type: "blob", Object: strings.Repeat("0", 40), Path: "x"}, 10)
			return err
		},
		"a list of changes": func() error { _, err := r.ChangedBetween(t.Context(), "", strings.Repeat("0", 40)); return err },
		"unpushed":          func() error { _, err := r.Unpushed(t.Context()); return err },
		"the unpushed log":  func() error { _, err := r.UnpushedLog(t.Context()); return err },
		"unpushed commits":  func() error { _, err := r.UnpushedCommits(t.Context(), "", 5); return err },
		"a standing":        func() error { _, err := r.Standing(t.Context(), ""); return err },
	} {
		if err := call(); !errors.As(err, &oe) {
			t.Errorf("%s after a key was planted: %v", name, err)
		}
	}
	// One that is not held is not checked: the caller has not said that
	// somebody else writes it.
	loose := Repo{Dir: testutil.NoHousekeeping(t, dir), Name: "mayor", Email: "mayor@machine"}
	if _, err := loose.Head(t.Context()); err != nil {
		t.Errorf("a repository that is not held: %v", err)
	}
}

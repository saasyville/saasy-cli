//go:build integration

package vcs

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// seededRemote is a bare repository whose main holds one commit, and the
// clone that pushed it.
func seededRemote(t *testing.T) (remote, seed, commit string) {
	t.Helper()
	testutil.RequireGit(t)
	remote = testutil.BareRemote(t)
	seed = testutil.CloneOf(t, remote)
	if err := os.WriteFile(filepath.Join(seed, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "notes")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	return remote, seed, testutil.GitOut(t, seed, "rev-parse", "HEAD")
}

// forgedIn pushes a commit the remote does not hold into another bare
// repository, and returns the commit.
func forgedIn(t *testing.T, seed, other string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(seed, "notes.md"), []byte("forged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "forged")
	testutil.Git(t, seed, "push", "-q", other, "HEAD:main")
	return testutil.GitOut(t, seed, "rev-parse", "HEAD")
}

// noSSH gives the test a home whose git config makes every ssh connection
// fail at once, so a URL in ssh's form is "not reachable" with no network.
func noSSH(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\n\tsshCommand = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "none"))
}

// A git call that belongs to no repository runs in an empty folder, and must
// not take a repository further up for its own. git honours a ceiling only
// above the folder it starts in.
func TestGitOutsideARepositoryTakesNoneFurtherUp(t *testing.T) {
	testutil.RequireGit(t)
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, top, "init", "-q", top)
	dir := filepath.Join(top, "inside")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The control: with the ceiling at the folder itself, git walks past it.
	out, err := call{profile: local, dir: dir, env: []string{"GIT_CEILING_DIRECTORIES=" + dir}}.run(t.Context(), "rev-parse", "--git-dir")
	if err != nil || strings.TrimSpace(out) != filepath.Join(top, ".git") {
		t.Fatalf("the control: with the ceiling at the folder itself git answers %q, %v; the test proves nothing", out, err)
	}
	if out, err := (call{profile: local, dir: dir, env: []string{ceiling(dir)}}).run(t.Context(), "rev-parse", "--git-dir"); err == nil {
		t.Errorf("with the ceiling at the parent, git still took %q for its repository", strings.TrimSpace(out))
	}

	// The same through the two calls that run outside a repository, with the
	// temporary folder inside a repository whose config sends the remote's
	// URL somewhere else.
	remote, seed, origin := seededRemote(t)
	other := testutil.BareRemote(t)
	forged := forgedIn(t, seed, other)
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, tmp, "init", "-q", tmp)
	testutil.Git(t, tmp, "config", "--local", "url."+other+".insteadOf", remote)
	sub := filepath.Join(tmp, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := testutil.GitOut(t, sub, "ls-remote", "--refs", remote, "refs/heads/main"); !strings.HasPrefix(got, forged) {
		t.Fatalf("the control: plain git under that folder answers %q; the test proves nothing", got)
	}
	dst := filepath.Join(t.TempDir(), "clone")
	t.Setenv("TMPDIR", tmp)
	if got, err := RemoteHead(t.Context(), remote, "main"); err != nil || got != origin {
		t.Errorf("RemoteHead = %q, %v; origin is at %s, and the repository above the temporary folder sends to %s", got, err, origin, forged)
	}
	if err := Clone(t.Context(), remote, dst); err != nil {
		t.Fatal(err)
	}
	if got := testutil.GitOut(t, dst, "rev-parse", "HEAD"); got != origin {
		t.Errorf("the clone is at %s; origin is at %s", got, origin)
	}
	if got := testutil.GitOut(t, dst, "config", "--local", "remote.origin.url"); got != remote {
		t.Errorf("the clone's origin is %s, want %s", got, remote)
	}
}

// A folder named like the remote's URL, under the folder saasy was started
// in, is not origin. `git clone` looks for one before it takes its argument
// for a URL.
func TestAFolderNamedLikeTheURLIsNotCloned(t *testing.T) {
	_, seed, _ := seededRemote(t)
	noSSH(t)
	const url = "git@example.invalid:town/charter.git"
	start := t.TempDir()
	plant := filepath.Join(start, "git@example.invalid:town", "charter.git")
	if err := os.MkdirAll(filepath.Dir(plant), 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, start, "init", "-q", "--bare", "-b", "main", plant)
	// The push starts receive-pack in the plant, which reads its own config
	// alone, as BareRemote's does.
	forged := forgedIn(t, seed, testutil.NoHousekeeping(t, plant))

	// The control: plain git, run in that folder, clones the folder.
	byHand := filepath.Join(t.TempDir(), "by-hand")
	testutil.Git(t, start, "clone", "-q", "--", url, byHand)
	if got := testutil.GitOut(t, byHand, "rev-parse", "HEAD"); got != forged {
		t.Fatalf("the control: plain git cloned %s; the test proves nothing", got)
	}

	t.Chdir(start)
	dst := filepath.Join(t.TempDir(), "clone")
	if err := Clone(t.Context(), url, dst); err == nil {
		t.Errorf("a clone of %s went through, from the folder of that name: it is at %s", url, testutil.GitOut(t, dst, "rev-parse", "HEAD"))
	}
	if got, err := RemoteHead(t.Context(), url, "main"); err == nil {
		t.Errorf("RemoteHead answered %q from the folder of that name", got)
	}
}

// heldClone is a clone of remote as saasy holds one, with the guard run.
func heldClone(t *testing.T, remote string) (r Repo, top string) {
	t.Helper()
	top = t.TempDir()
	dir := filepath.Join(top, "clone")
	if err := Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	r = Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	if err := r.Guard(t.Context()); err != nil {
		t.Fatalf("the guard on a fresh clone: %v", err)
	}
	return r, top
}

// byHand is the same clone as a person's git would run in it: nothing of a
// held repository is looked at first. It is what a control runs through, its
// own config given the housekeeping keys a held one's calls pin.
func byHand(t *testing.T, r Repo) Repo {
	t.Helper()
	r.Held, r.Dir = false, testutil.NoHousekeeping(t, r.Dir)
	return r
}

// changeNotes commits a change to notes.md through r.
func changeNotes(t *testing.T, r Repo) error {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.Dir, "notes.md"), []byte("changed "+t.Name()+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := r.Commit(t.Context(), "changed", "notes.md")
	return err
}

// plantLoose writes n loose blobs into the folder objects/17, which is the
// one git counts to decide whether a gc is due.
func plantLoose(t *testing.T, gitDir string, n int) {
	t.Helper()
	dir := filepath.Join(gitDir, "objects", "17")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, made := 0, 0; made < n; i++ {
		content := []byte(fmt.Sprintf("filler %d\n", i))
		h := sha1.New()
		fmt.Fprintf(h, "blob %d\x00", len(content))
		h.Write(content)
		id := hex.EncodeToString(h.Sum(nil))
		if !strings.HasPrefix(id, "17") {
			continue
		}
		var buf bytes.Buffer
		w := zlib.NewWriter(&buf)
		fmt.Fprintf(w, "blob %d\x00", len(content))
		w.Write(content)
		w.Close()
		if err := os.WriteFile(filepath.Join(dir, id[2:]), buf.Bytes(), 0o444); err != nil {
			t.Fatal(err)
		}
		made++
	}
}

// A plain file with one name can still send git out of its folder. Each of
// these would pass every other check and make a commit through saasy write
// somewhere else; each is refused before every git call. None of it makes a
// git folder somebody else writes a safe place to run git in: these are the
// ones known.
func TestAGitFolderThatSendsGitElsewhereIsRefused(t *testing.T) {
	remote, seed, _ := seededRemote(t)
	refused := func(t *testing.T, err error, part string) {
		t.Helper()
		var oe *OwnConfigError
		if !errors.As(err, &oe) || !strings.Contains(err.Error(), part) {
			t.Errorf("want a refusal that names %q, got: %v", part, err)
		}
	}

	t.Run("HEAD names a path out of the git folder", func(t *testing.T) {
		r, top := heldClone(t, remote)
		escaped := filepath.Join(top, "escaped")
		if err := os.WriteFile(filepath.Join(r.Dir, ".git", "HEAD"), []byte("ref: refs/heads/../../../../escaped\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		refused(t, r.Guard(t.Context()), "HEAD")
		refused(t, changeNotes(t, r), "HEAD")
		if _, err := os.Lstat(escaped); err == nil {
			t.Errorf("%s was made, outside the clone", escaped)
		}
		// The control: the same commit with nothing looked at first makes
		// the file, and then fails to read HEAD back.
		_ = changeNotes(t, byHand(t, r))
		if _, err := os.Lstat(escaped); err != nil {
			t.Fatalf("the control: git did not write the path HEAD names (%v); the test proves nothing", err)
		}
	})

	t.Run("what HEAD and a ref may hold", func(t *testing.T) {
		for content, ok := range map[string]bool{
			"ref: refs/heads/main\n":                    true,
			"ref: refs/heads/a/b-c.d_e\n":               true,
			strings.Repeat("a", 40) + "\n":              true,
			"ref: refs/remotes/origin/main\n":           false,
			"ref: refs/heads/../main\n":                 false,
			"ref: refs/heads/.hidden\n":                 false,
			"ref: refs/heads/main\nref: refs/heads/x\n": false,
			"ref: /etc/passwd\n":                        false,
			"ref: refs/heads/a b\n":                     false,
			"":                                          false,
		} {
			r, _ := heldClone(t, remote)
			if err := os.WriteFile(filepath.Join(r.Dir, ".git", "HEAD"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			err := r.CheckOwnConfig(t.Context(), remote)
			var oe *OwnConfigError
			if refusedIt := errors.As(err, &oe) && strings.Contains(err.Error(), "HEAD"); refusedIt == ok {
				t.Errorf("HEAD holding %q: %v", content, err)
			}
		}
		// A ref under refs/ may be a symbolic one that names a ref, as a
		// clone's refs/remotes/origin/HEAD is, and no other.
		r, _ := heldClone(t, remote)
		ref := filepath.Join(r.Dir, ".git", "refs", "remotes", "origin", "HEAD")
		if err := os.WriteFile(ref, []byte("ref: refs/remotes/origin/main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := r.Guard(t.Context()); err != nil {
			t.Errorf("a symbolic ref that names a ref: %v", err)
		}
		if err := os.WriteFile(ref, []byte("ref: refs/remotes/origin/../../../../../escaped\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		refused(t, r.Guard(t.Context()), filepath.Join("origin", "HEAD"))
	})

	t.Run("a commondir file written after the guard has run", func(t *testing.T) {
		r, top := heldClone(t, remote)
		other := filepath.Join(top, "another-repository")
		testutil.Git(t, top, "init", "-q", "-b", "main", other)
		if err := os.WriteFile(filepath.Join(r.Dir, ".git", "commondir"), []byte(filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		refused(t, changeNotes(t, r), "commondir")
		branch := filepath.Join(other, ".git", "refs", "heads", "main")
		if _, err := os.Lstat(branch); err == nil {
			t.Error("the other repository was given a branch")
		}
		// The control: the same commit writes the other repository.
		if err := changeNotes(t, byHand(t, r)); err != nil {
			t.Fatalf("the control: %v", err)
		}
		if _, err := os.Lstat(branch); err != nil {
			t.Fatalf("the control: git did not follow the commondir file (%v); the test proves nothing", err)
		}
	})

	t.Run("an alternates file", func(t *testing.T) {
		r, _ := heldClone(t, remote)
		if err := os.WriteFile(filepath.Join(seed, "elsewhere.md"), []byte("held only by another repository\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, seed, "add", "-A")
		testutil.Git(t, seed, "commit", "-q", "-m", "elsewhere")
		elsewhere := testutil.GitOut(t, seed, "rev-parse", "HEAD")
		if err := os.WriteFile(filepath.Join(r.Dir, ".git", "objects", "info", "alternates"), []byte(filepath.Join(seed, ".git", "objects")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.Dir, ".git", "refs", "heads", "main"), []byte(elsewhere+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		refused(t, r.Guard(t.Context()), "alternates")
		_, err := r.Head(t.Context())
		refused(t, err, "alternates")
		// The control: with nothing looked at first, the other repository's
		// commit is read as this one's.
		if head, err := byHand(t, r).Head(t.Context()); err != nil || head != elsewhere {
			t.Fatalf("the control: head = %s, %v; the test proves nothing", head, err)
		}
	})

	t.Run("a folder the disk takes for objects/info", func(t *testing.T) {
		r, top := heldClone(t, remote)
		objects := filepath.Join(r.Dir, ".git", "objects")
		if _, err := os.Lstat(filepath.Join(objects, "INFO")); err != nil {
			t.Skipf("this disk tells Info from info: %v", err)
		}
		victim := filepath.Join(top, "victim")
		if err := os.WriteFile(victim, []byte("precious\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(objects, "info"), filepath.Join(objects, "Info")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(objects, "Info", "commit-graph")); err != nil {
			t.Fatal(err)
		}
		refused(t, r.Guard(t.Context()), "commit-graph")
	})

	t.Run("a link among the loose objects", func(t *testing.T) {
		r, top := heldClone(t, remote)
		victim := filepath.Join(top, "victim")
		if err := os.WriteFile(victim, []byte("precious\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(r.Dir, ".git", "objects", "17")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(dir, strings.Repeat("0", 38))); err != nil {
			t.Fatal(err)
		}
		refused(t, r.Guard(t.Context()), filepath.Join("objects", "17"))
	})

	// A commit, a merge, or a fetch starts a gc when objects/17 holds enough
	// files, which whoever writes the git folder decides; the gc rewrites
	// refs, logs, and packs, and on its own it goes on after the call has
	// returned. saasy's calls in a held repository start none.
	t.Run("no housekeeping is started", func(t *testing.T) {
		r, _ := heldClone(t, remote)
		gitDir := filepath.Join(r.Dir, ".git")
		plantLoose(t, gitDir, 40)
		if err := changeNotes(t, r); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		packs, _ := filepath.Glob(filepath.Join(gitDir, "objects", "pack", "*.pack"))
		if _, err := os.Lstat(filepath.Join(gitDir, "objects", "info", "commit-graph")); err == nil || len(packs) > 0 {
			t.Errorf("a commit through saasy started a gc: %d pack(s), commit-graph there: %v", len(packs), err == nil)
		}
		// The control: a commit by hand starts one. testutil's git turns
		// housekeeping off, so the control turns it back on, to git's
		// defaults, after testutil's pairs, and keeps it in the foreground, so
		// that it has ended when the test does.
		testutil.Git(t, r.Dir, "-c", "gc.auto=6700", "-c", "maintenance.auto=true", "-c", "gc.autoDetach=false", "commit", "-q", "--allow-empty", "-m", "by hand")
		if packs, _ := filepath.Glob(filepath.Join(gitDir, "objects", "pack", "*.pack")); len(packs) == 0 {
			t.Fatal("the control: a commit by hand started no gc; the test proves nothing")
		}
	})
}

// git writes its index, its refs, and their logs by name, and through a link
// at one of those names, of either kind, it writes a file somewhere else.
func TestALinkInTheGitFolderIsRefused(t *testing.T) {
	remote, _, _ := seededRemote(t)
	clone := func(t *testing.T) Repo {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "clone")
		if err := Clone(t.Context(), remote, dir); err != nil {
			t.Fatal(err)
		}
		r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
		if err := r.Guard(t.Context()); err != nil {
			t.Fatalf("the guard on a fresh clone: %v", err)
		}
		return r
	}
	refused := func(t *testing.T, err error, name string) {
		t.Helper()
		var oe *OwnConfigError
		if !errors.As(err, &oe) || !strings.Contains(err.Error(), "a link at") || !strings.Contains(err.Error(), name) {
			t.Errorf("want the refusal of a link at %s, got: %v", name, err)
		}
	}

	t.Run("the index, before every call", func(t *testing.T) {
		r := clone(t)
		victim := filepath.Join(t.TempDir(), "made-outside")
		index := filepath.Join(r.Dir, ".git", "index")
		if err := os.Remove(index); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, index); err != nil {
			t.Fatal(err)
		}
		refused(t, r.Guard(t.Context()), "index")
		// With no guard run first, as a later call of one command.
		if err := os.WriteFile(filepath.Join(r.Dir, "notes.md"), []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := r.Commit(t.Context(), "changed", "notes.md")
		refused(t, err, "index")
		if _, err := os.Lstat(victim); err == nil {
			t.Errorf("%s was made, outside the clone", victim)
		}
		// The control: plain git writes its index where the link leads.
		testutil.Git(t, r.Dir, "read-tree", "HEAD")
		if _, err := os.Lstat(victim); err != nil {
			t.Fatalf("the control: plain git did not write through the link (%v); the test proves nothing", err)
		}
	})

	t.Run("the log of HEAD", func(t *testing.T) {
		r := clone(t)
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.WriteFile(victim, []byte("precious\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		log := filepath.Join(r.Dir, ".git", "logs", "HEAD")
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, log); err != nil {
			t.Fatal(err)
		}
		refused(t, r.Guard(t.Context()), filepath.Join("logs", "HEAD"))
		if got, _ := os.ReadFile(victim); string(got) != "precious\n" {
			t.Errorf("the file outside now holds %q", got)
		}
		// The control: a commit by hand adds its line to the file outside.
		testutil.Git(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "by hand")
		if got, _ := os.ReadFile(victim); string(got) == "precious\n" {
			t.Fatal("the control: plain git did not write through the link; the test proves nothing")
		}
	})

	// A hard link is a plain file to everything that looks at its kind, and
	// git writes into it all the same.
	t.Run("a hard link at the log of HEAD", func(t *testing.T) {
		r := clone(t)
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.WriteFile(victim, []byte("precious\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		log := filepath.Join(r.Dir, ".git", "logs", "HEAD")
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(victim, log); err != nil {
			t.Skipf("no hard link can be made here: %v", err)
		}
		var oe *OwnConfigError
		if err := r.Guard(t.Context()); !errors.As(err, &oe) || !strings.Contains(err.Error(), "a hard link") || !strings.Contains(err.Error(), log) {
			t.Errorf("the guard with a hard link at the log of HEAD: %v", err)
		}
		if err := os.WriteFile(filepath.Join(r.Dir, "notes.md"), []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Commit(t.Context(), "changed", "notes.md"); !errors.As(err, &oe) {
			t.Errorf("a commit with a hard link at the log of HEAD: %v", err)
		}
		if got, _ := os.ReadFile(victim); string(got) != "precious\n" {
			t.Errorf("the file outside now holds %q", got)
		}
		// The control: a commit by hand adds its line to the file outside.
		testutil.Git(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "by hand")
		if got, _ := os.ReadFile(victim); string(got) == "precious\n" {
			t.Fatal("the control: plain git did not write through the hard link; the test proves nothing")
		}
	})

	t.Run("a hard link where a commit's message is kept", func(t *testing.T) {
		r := clone(t)
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.WriteFile(victim, []byte("precious\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(r.Dir, ".git", "COMMIT_EDITMSG")
		_ = os.Remove(kept)
		if err := os.Link(victim, kept); err != nil {
			t.Skipf("no hard link can be made here: %v", err)
		}
		if err := os.WriteFile(filepath.Join(r.Dir, "notes.md"), []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var oe *OwnConfigError
		if _, err := r.Commit(t.Context(), "changed", "notes.md"); !errors.As(err, &oe) || !strings.Contains(err.Error(), "a hard link") {
			t.Errorf("a commit with a hard link at COMMIT_EDITMSG: %v", err)
		}
		if got, _ := os.ReadFile(victim); string(got) != "precious\n" {
			t.Errorf("the file outside now holds %q", got)
		}
		// The control: a commit by hand writes its message over the file
		// outside.
		testutil.Git(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "by hand")
		if got, _ := os.ReadFile(victim); string(got) == "precious\n" {
			t.Fatal("the control: plain git did not write through the hard link; the test proves nothing")
		}
	})

	// The whole folder is looked at before every call, not once per
	// command: a link made after the guard has run is met by the next call.
	t.Run("a link made after the guard has run", func(t *testing.T) {
		r := clone(t)
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.WriteFile(victim, []byte("precious\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		log := filepath.Join(r.Dir, ".git", "logs", "refs", "heads", "main")
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, log); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.Dir, "notes.md"), []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := r.Commit(t.Context(), "changed", "notes.md")
		refused(t, err, filepath.Join("logs", "refs", "heads", "main"))
		if got, _ := os.ReadFile(victim); string(got) != "precious\n" {
			t.Errorf("the file outside now holds %q", got)
		}
		// The control: a commit by hand adds its line to the file outside.
		testutil.Git(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "by hand")
		if got, _ := os.ReadFile(victim); string(got) == "precious\n" {
			t.Fatal("the control: plain git did not write through the link; the test proves nothing")
		}
	})

	// The object store's folders are held to being folders. Its files may
	// have more names than one: a clone of a folder shares them with it by
	// hard links.
	t.Run("the object store", func(t *testing.T) {
		r := clone(t)
		pack := filepath.Join(r.Dir, ".git", "objects", "pack")
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.Rename(pack, elsewhere); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, pack); err != nil {
			t.Fatal(err)
		}
		refused(t, r.Guard(t.Context()), filepath.Join("objects", "pack"))

		// A pack with a second name passes, as a loose object with one does
		// (a fresh clone of a folder holds those, and its guard has passed).
		shared := clone(t)
		objects := filepath.Join(shared.Dir, ".git", "objects")
		testutil.Git(t, shared.Dir, "repack", "-a", "-d", "-q")
		packs, _ := filepath.Glob(filepath.Join(objects, "pack", "*.pack"))
		if len(packs) == 0 {
			t.Fatal("no pack after a repack")
		}
		if err := os.Link(packs[0], filepath.Join(t.TempDir(), "a-second-name")); err != nil {
			t.Skipf("no hard link can be made here: %v", err)
		}
		if err := shared.Guard(t.Context()); err != nil {
			t.Errorf("the guard on a clone whose pack has a second name: %v", err)
		}
		// The same file under a name that is no part of the store's shared
		// files is refused.
		if err := os.Link(packs[0], filepath.Join(objects, "a-second-name")); err != nil {
			t.Fatal(err)
		}
		var oe *OwnConfigError
		if err := shared.Guard(t.Context()); !errors.As(err, &oe) || !strings.Contains(err.Error(), "a hard link") {
			t.Errorf("the guard with a hard link at the top of objects/: %v", err)
		}
	})

	for _, name := range []string{"packed-refs", "HEAD", "config", "ORIG_HEAD", filepath.Join("refs", "heads", "main"), filepath.Join("info", "exclude")} {
		t.Run("a link at "+name, func(t *testing.T) {
			r := clone(t)
			path := filepath.Join(r.Dir, ".git", name)
			target := filepath.Join(t.TempDir(), "elsewhere")
			if content, err := os.ReadFile(path); err == nil {
				if err := os.WriteFile(target, content, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_ = os.Remove(path)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			refused(t, r.Guard(t.Context()), name)
		})
	}
}

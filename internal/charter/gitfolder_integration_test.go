//go:build integration

package charter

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

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// What a clone's git folder can hold that no key of its config names, and
// that would otherwise decide what a run reads or what a sync pushes. Each
// test plants one such thing.

// writeObject writes an object into the clone's store as a loose one, under
// the given name, whatever is there.
func writeObject(t *testing.T, dir, id, typ string, content []byte) {
	t.Helper()
	obj := filepath.Join(dir, ".git", "objects", id[:2], id[2:])
	if err := os.MkdirAll(filepath.Dir(obj), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	fmt.Fprintf(zw, "%s %d\x00", typ, len(content))
	zw.Write(content)
	zw.Close()
	_ = os.Remove(obj)
	if err := os.WriteFile(obj, buf.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
}

// objectName is the ID git gives an object of these bytes.
func objectName(typ string, content []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "%s %d\x00", typ, len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// "Ahead of origin" is not left to git's walk of the commit graph: a file in
// the git folder can give commits other parents than they have. A run needs
// the clone to be on the very commit origin is on.
func TestARunNeedsTheVeryCommitOriginIsOn(t *testing.T) {
	for name, plant := range map[string]func(m *machine, origin, forged string) string{
		// Origin's commit is given the local one as its parent: each is then
		// reachable from the other, and git counts nothing between them.
		"a grafts file": func(m *machine, origin, forged string) string {
			path := filepath.Join(m.c.Dir, ".git", "info", "grafts")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(origin+" "+forged+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return "info/grafts"
		},
		// The local commit is called the edge of a shallow clone: it has no
		// parents as git then reads it.
		"a shallow file": func(m *machine, origin, forged string) string {
			if err := os.WriteFile(filepath.Join(m.c.Dir, ".git", "shallow"), []byte(forged+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return "shallow"
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, remote := seeded(t, base+api)
			origin := m.git("rev-parse", "HEAD")
			m.write(File, base+api+web)
			forged := m.commit("forged")
			file := plant(m, origin, forged)

			for what, try := range map[string]func() error{
				"a run":    func() error { _, err := m.c.OpenForRun(t.Context()); return err },
				"a reader": func() error { _, err := m.c.Open(t.Context()); return err },
				"a sync":   func() error { _, err := m.c.Sync(t.Context(), SyncOptions{Earlier: forged}); return err },
			} {
				err := try()
				var oe *vcs.OwnConfigError
				if !errors.As(err, &oe) || !strings.Contains(err.Error(), file) {
					t.Errorf("%s with %s in the git folder: %v", what, name, err)
				}
			}
			if st := m.c.Status(t.Context()); st.Clean || len(st.Problems) != 1 || !strings.Contains(st.Problems[0], file) {
				t.Errorf("status = %+v", st)
			}
			if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != origin {
				t.Errorf("origin moved to %s", got)
			}
		})
	}

	// With the file refused, what stands behind it: no grafts file is read at
	// all, and a clone on another commit than origin's is never level,
	// whatever git counts.
	t.Run("a grafts file is not read, and level is by the two commit IDs", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		origin := m.git("rev-parse", "HEAD")
		m.write(File, base+api+web)
		forged := m.commit("forged")
		path := filepath.Join(m.c.Dir, ".git", "info", "grafts")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(origin+" "+forged+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// The control: git, the plain way, does not count the one commit
		// ahead that is there. The two commits are each other's parents as it
		// then reads them, and what it counts on such a loop varies.
		if plain := m.git("rev-list", "--left-right", "--count", forged+"..."+origin); strings.Join(strings.Fields(plain), " ") == "1 0" {
			t.Fatalf("the control: plain git counts %q with the grafts file, the true count; the test proves nothing", plain)
		}
		// saasy's own call, with the refusal of the file taken away, as for
		// a file put there between that look and the call: the file is not
		// read, so the count is the true one.
		unguarded := m.c.repo
		unguarded.Held, unguarded.Dir = false, testutil.NoHousekeeping(t, m.c.Dir)
		st, err := unguarded.Standing(t.Context(), origin)
		if err != nil || st.Ahead != 1 || st.Behind != 0 || st.Level() {
			t.Errorf("standing with a grafts file in the folder = %+v, %v; want one commit ahead, and not level", st, err)
		}
	})
}

// Which commit origin is on is asked of origin, over the wire. Nothing the
// clone's git folder says of origin is believed: each plant here made an
// earlier build open a run on a commit origin does not hold, and two of them
// made a plain sync push it.
func TestOriginsCommitIsAskedOfOriginItself(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, m *machine, forged string) (guarded bool){
		// With no fetch refspec in the config, a fetch by the name origin
		// updates no ref, so a ref put there by hand stays.
		"no fetch refspec, and origin's ref moved by hand": func(t *testing.T, m *machine, forged string) bool {
			m.git("config", "--local", "--unset-all", "remote.origin.fetch")
			m.git("update-ref", "refs/remotes/origin/main", forged)
			return false
		},
		// A fetch never updates a ref that is a symbolic one.
		"origin's ref as a symbolic ref to the local branch": func(t *testing.T, m *machine, forged string) bool {
			if err := os.WriteFile(filepath.Join(m.c.Dir, ".git", "refs", "remotes", "origin", "main"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return false
		},
		// No remote section at all, and origin named by one of git's older
		// files, which no key of the config shows: the guard refuses it.
		"origin named by a file under remotes/": func(t *testing.T, m *machine, forged string) bool {
			other := testutil.BareRemote(t)
			m.git("push", "-q", other, "HEAD:main")
			m.git("config", "--local", "--remove-section", "remote.origin")
			dir := filepath.Join(m.c.Dir, ".git", "remotes")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "origin"), []byte("URL: "+other+"\nPull: +refs/heads/*:refs/remotes/origin/*\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return true
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, remote := seeded(t, base+api)
			origin := m.git("rev-parse", "HEAD")
			m.write(File, base+api+web)
			forged := m.commit("forged")
			guarded := plant(t, m, forged)

			ch, err := m.c.OpenForRun(t.Context())
			if err == nil {
				t.Fatalf("a run opened at %s with %s; origin is at %s", ch.Commit, names(ch), origin)
			}
			if !guarded {
				wantErr(t, err, "1 commit(s) its origin does not have", "no run is started")
			}
			st := m.c.Status(t.Context())
			if st.Clean || (!guarded && (st.Standing != StandingAhead || len(st.Unpushed) != 1)) {
				t.Errorf("status = %+v", st)
			}
			// A plain sync pushes nothing of it.
			if _, err := m.c.Sync(t.Context(), SyncOptions{}); err == nil {
				t.Error("a plain sync went through")
			}
			if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != origin {
				t.Errorf("origin moved to %s", got)
			}
		})
	}
}

// What a sync shows of the commits it did not make is read by saasy, each
// object held to its ID. A `git log` typed in the clone shows what the
// clone's git folder tells git to show in an object's place.
func TestWhatASyncShowsIsWhatOriginWouldBeSent(t *testing.T) {
	m, remote := seeded(t, base+api)
	parent := m.git("rev-parse", "HEAD")
	// The harmless commit a person would be shown.
	m.write(Readme, "notes\n")
	shown := m.commit("add a readme")
	m.git("reset", "-q", "--hard", parent)
	// The commit that is on the branch, under the same subject.
	m.write(File, base+api+web)
	real := m.commit("add a readme")
	m.git("replace", real, shown)
	// The control: by hand, git shows the readme and no Builder.
	if byHand := m.git("log", "-p", parent+".."+real); strings.Contains(byHand, "builders.web") || !strings.Contains(byHand, "notes") {
		t.Fatalf("the control: plain git shows the real change; the test proves nothing:\n%s", byHand)
	}

	_, err := m.c.Sync(t.Context(), SyncOptions{})
	var earlier *EarlierError
	if !errors.As(err, &earlier) {
		t.Fatalf("a sync over a commit it did not make: %v", err)
	}
	if !strings.Contains(earlier.Shown, "M "+File) || !strings.Contains(earlier.Shown, "+ [builders.web]") || strings.Contains(earlier.Shown, Readme) {
		t.Errorf("what the refusal shows is not what origin would be sent:\n%s", earlier.Shown)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != parent {
		t.Errorf("origin moved to %s", got)
	}

	// The flag on a clone that holds nothing earlier is refused, not passed
	// over.
	m.git("replace", "-d", real)
	m.git("reset", "-q", "--hard", parent)
	_, err = m.c.Sync(t.Context(), SyncOptions{Earlier: real})
	wantErr(t, err, "there is nothing earlier to push")
}

// Whether the folder is the commit is worked out by saasy, from the files
// and the commit. What git's index and its ignore rules say hides nothing.
func TestUncommittedIsNotAskedOfGit(t *testing.T) {
	t.Run("an edit behind an index entry told to assume its file unchanged", func(t *testing.T) {
		m, remote := seeded(t, base+api)
		before := m.git("rev-parse", "HEAD")
		m.write(File, base+api+web)
		m.git("update-index", "--assume-unchanged", File)
		if plain := m.git("status", "--porcelain"); plain != "" {
			t.Fatalf("the control: plain git lists %q; the test proves nothing", plain)
		}
		st := m.c.Status(t.Context())
		if st.Clean || len(st.Uncommitted) != 1 || st.Uncommitted[0] != File {
			t.Errorf("status = %+v", st)
		}
		if _, err := m.c.OpenForRun(t.Context()); err == nil || !strings.Contains(err.Error(), "uncommitted changes ("+File+")") {
			t.Errorf("a run over an edit git does not list: %v", err)
		}
		if ch := m.open(); ch.Warning() == "" {
			t.Error("a reader was not told of the edit")
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != before {
			t.Errorf("origin moved to %s", got)
		}
	})
	t.Run("a file the git folder's ignore rules hide", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		if err := os.MkdirAll(filepath.Join(m.c.Dir, ".git", "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m.c.Dir, ".git", "info", "exclude"), []byte("*\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		m.write(Readme, "notes nobody committed\n")
		m.write("notes.txt", "nor these\n")
		if plain := m.git("status", "--porcelain"); plain != "" {
			t.Fatalf("the control: plain git lists %q; the test proves nothing", plain)
		}
		st := m.c.Status(t.Context())
		if st.Clean || sorted(st.Uncommitted) != Readme+",notes.txt" || !strings.Contains(strings.Join(st.Problems, "\n"), "notes.txt is not a file") {
			t.Errorf("status = %+v", st)
		}
		if _, err := m.c.OpenForRun(t.Context()); err == nil {
			t.Error("a run over files git does not list")
		}
		// A sync refuses the file a charter may not hold, whatever git
		// would have left out.
		if _, err := m.c.Sync(t.Context(), SyncOptions{}); err == nil || !strings.Contains(err.Error(), "notes.txt is not a file") {
			t.Errorf("a sync over them: %v", err)
		}
	})
}

// The file the Finder leaves in a folder it has shown is passed over: not a
// difference from the commit, not committed. Anything else of that name, and
// any other stray file, is not.
func TestAFinderFileIsPassedOver(t *testing.T) {
	m, remote := seeded(t, base+api)
	before := m.git("rev-parse", "HEAD")
	m.write(".DS_Store", "\x00\x00\x00\x01Bud1")
	ch, err := m.c.OpenForRun(t.Context())
	if err != nil || len(ch.Uncommitted) != 0 || ch.Warning() != "" {
		t.Fatalf("a run with a .DS_Store in the folder: %+v, %v", ch, err)
	}
	if st := m.c.Status(t.Context()); !st.Clean {
		t.Errorf("status = %+v", st)
	}
	// A sync commits the charter's files and not that one.
	m.write(File, base+api+web)
	res, err := m.c.Sync(t.Context(), SyncOptions{})
	if err != nil || !res.Committed || !res.Pushed || len(res.Changed) != 1 || res.Changed[0].Path != File {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	// The seeded charter's roster beside it.
	if files := testutil.GitOut(t, remote, "ls-tree", "-r", "--name-only", "main"); files != File+"\n"+RosterFile {
		t.Errorf("origin holds %q", files)
	}
	if got := m.git("rev-parse", "HEAD"); got == before {
		t.Error("nothing was committed")
	}

	// A link of that name, and a commit that holds the file, are not passed
	// over.
	if err := os.Remove(filepath.Join(m.c.Dir, ".DS_Store")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(m.c.Dir, ".DS_Store")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.c.OpenForRun(t.Context()); err == nil || !strings.Contains(err.Error(), "uncommitted changes (.DS_Store)") {
		t.Errorf("a run with a link called .DS_Store: %v", err)
	}
	if err := os.Remove(filepath.Join(m.c.Dir, ".DS_Store")); err != nil {
		t.Fatal(err)
	}
	m.write(".DS_Store", "x")
	m.commit("committed by hand")
	_, err = m.c.Open(t.Context())
	wantErr(t, err, ".DS_Store is not a file this saasy reads")
}

// A commit is read the way git reads it. One that names a second tree
// further down is read one way by git, which takes the first, and another by
// a reader that takes the last: it is not read at all.
func TestACommitThatGitAndSaasyWouldReadDifferentlyIsRefused(t *testing.T) {
	t.Run("a second tree line", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		parent := m.git("rev-parse", "HEAD")
		first := m.git("rev-parse", "HEAD^{tree}")
		m.write(File, base+api+web)
		m.git("add", File)
		second := m.git("write-tree")
		m.git("reset", "-q", "--hard")
		body := []byte("tree " + first + "\nparent " + parent + "\nauthor example <example@machine> 1700000000 +0000\ncommitter example <example@machine> 1700000000 +0000\ntree " + second + "\n\ncharter sync\n")
		id := objectName("commit", body)
		writeObject(t, m.c.Dir, id, "commit", body)
		m.git("update-ref", "refs/heads/main", id)
		// The control: git reads the first tree, with no web in it.
		if held := m.git("cat-file", "blob", "HEAD:"+File); strings.Contains(held, "[builders.web]") {
			t.Fatal("the control: git reads the second tree; the test proves nothing")
		}
		_, err := m.c.Open(t.Context())
		wantErr(t, err, "names a tree or a parent a second time")
		if st := m.c.Status(t.Context()); len(st.Builders) != 0 || !strings.Contains(strings.Join(st.Problems, "\n"), "a second time") {
			t.Errorf("status = %+v", st)
		}
	})

	t.Run("a name twice in one tree", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		parent := m.git("rev-parse", "HEAD")
		real := m.git("rev-parse", "HEAD:"+File)
		forgedFile := filepath.Join(t.TempDir(), "forged")
		if err := os.WriteFile(forgedFile, []byte(base+api+web), 0o644); err != nil {
			t.Fatal(err)
		}
		forged := m.git("hash-object", "-w", forgedFile)
		raw := func(id string) []byte { b, _ := hex.DecodeString(id); return b }
		var tree bytes.Buffer
		tree.WriteString("100644 " + File + "\x00")
		tree.Write(raw(real))
		tree.WriteString("100644 " + File + "\x00")
		tree.Write(raw(forged))
		tid := objectName("tree", tree.Bytes())
		writeObject(t, m.c.Dir, tid, "tree", tree.Bytes())
		m.git("update-ref", "refs/heads/main", m.git("commit-tree", tid, "-p", parent, "-m", "twice"))
		_, err := m.c.Open(t.Context())
		wantErr(t, err, "holds the name", "twice")
	})
}

// A sync reads back each file it stores before a commit names it: git does
// not write an object whose name is already in the store, whatever bytes are
// under it.
func TestASyncReadsBackWhatItStores(t *testing.T) {
	m, remote := seeded(t, base+api)
	before := m.git("rev-parse", "HEAD")
	want := []byte(base + api + web)
	// Other bytes, under the name the file about to be committed will have.
	writeObject(t, m.c.Dir, objectName("blob", want), "blob", []byte(base+api))
	m.write(File, string(want))
	_, err := m.c.Sync(t.Context(), SyncOptions{})
	var oe *vcs.ObjectError
	if !errors.As(err, &oe) {
		t.Fatalf("a sync whose file is already in the store with other bytes: %v", err)
	}
	if got := m.git("rev-parse", "HEAD"); got != before {
		t.Errorf("the branch moved to %s", got)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != before {
		t.Errorf("origin moved to %s", got)
	}
	// The charter is as readable as it was.
	m.git("checkout", "-q", "--", File)
	if ch := m.open(); ch.Commit != before {
		t.Errorf("the charter is read at %s", ch.Commit)
	}
}

// A file marked executable is said, with what mends it: it would be a change
// git keeps listing and a sync never commits.
func TestAnExecutableFileIsSaidNotLoopedOn(t *testing.T) {
	m, _ := seeded(t, base+api)
	file := filepath.Join(m.c.Dir, File)
	if err := os.Chmod(file, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.c.OpenForRun(t.Context()); err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("a run with the file marked executable: %v", err)
	}
	_, err := m.c.Sync(t.Context(), SyncOptions{})
	wantErr(t, err, File+" is marked executable", "chmod 644", "Nothing was committed")
	if st := m.c.Status(t.Context()); !strings.Contains(strings.Join(st.Problems, "\n"), "marked executable") {
		t.Errorf("status = %+v", st)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.c.OpenForRun(t.Context()); err != nil {
		t.Errorf("a run after the file was mended: %v", err)
	}

	// A commit that holds the file as executable, made by hand, is read; the
	// next sync commits it as the plain file it is.
	m.git("update-index", "--chmod=+x", File)
	m.git("commit", "-q", "-m", "executable, by hand")
	m.git("push", "-q", "origin", "HEAD:main")
	m.git("fetch", "-q", "origin")
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := m.c.Sync(t.Context(), SyncOptions{})
	if err != nil || !res.Committed || !res.Pushed {
		t.Fatalf("a sync over a commit that holds the file as executable = %+v, %v", res, err)
	}
	if mode := strings.Fields(m.git("ls-tree", "HEAD", File))[0]; mode != "100644" {
		t.Errorf("the commit holds the file as %s", mode)
	}
	if _, err := m.c.OpenForRun(t.Context()); err != nil {
		t.Errorf("a run after it: %v", err)
	}
}

// HEAD on a ref that is not a branch is not taken for the branch of the same
// short name: a held repository's HEAD names a branch, and where that check
// is taken away the ref is called by its full name, which is no branch's.
func TestATagNamedMainIsNotTheBranch(t *testing.T) {
	m, _ := seeded(t, base+api)
	m.git("update-ref", "refs/tags/main", m.git("rev-parse", "HEAD"))
	m.git("symbolic-ref", "HEAD", "refs/tags/main")
	m.git("update-ref", "-d", "refs/heads/main")
	_, err := m.c.Open(t.Context())
	wantErr(t, err, "HEAD", "refs/tags/main", "names no branch")
	unguarded := m.c.repo
	unguarded.Held, unguarded.Dir = false, testutil.NoHousekeeping(t, m.c.Dir)
	if branch, err := unguarded.CurrentBranch(t.Context()); err != nil || branch != "refs/tags/main" {
		t.Errorf("the branch HEAD is on = %q, %v; want the ref's full name", branch, err)
	}
}

// A key the decoder folds to a field, written with a letter that is not the
// field's: it would be read and not seen.
func TestAKeyThatOnlyFoldsToTheRightOneIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"a limits table":   base + api + "[builders.api.\"limitſ\"]\nmax_turns = 0\n",
		"a builders table": base + "[\"builderſ\".api]\nremote = \"git@example.invalid:town/api.git\"\nharness = \"claudecode\"\nmodel = \"claude-fable-5-1\"\neffort = \"high\"\npolicy = \"go\"\n",
		"a key with a dot": base + "\"ticket.prefix\" = \"x\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(text))
			if err == nil || !strings.Contains(err.Error(), "a character a key does not have") {
				t.Fatalf("want the key refused, got %v", err)
			}
		})
	}
}

//go:build integration

package vcs

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// shadowCollected has a shadow of the fixture ticket, at base, the base its
// real run's branch was made at, commit files on its branch as git stores
// them, and collects it: the shadow's repository and its collected branch.
func (f fixture) shadowCollected(t *testing.T, base string, files []plumbFile) (BuilderRepo, Collected) {
	t.Helper()
	shadow := *f.repo
	shadow.Prefix, shadow.Clone = ShadowPrefix, runClone(t.TempDir(), "api", 2)
	br, err := shadow.ShadowAt(t.Context(), fixtureTicket, base)
	if err != nil {
		t.Fatal(err)
	}
	commit := plumbCommit(t, shadow.Clone, rev(t, shadow.Clone, "HEAD"), files, "the shadow's change", trailer(fixtureTicket))
	testutil.Git(t, shadow.Clone, "update-ref", "refs/heads/"+br.Name, commit)
	c, err := shadow.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return shadow, c
}

// shadowPulls makes a pulls folder of its own and returns the fixture
// ticket's folder in its shadows folder and the ticket's own folder.
func shadowPulls(t *testing.T) (shadow, own string) {
	t.Helper()
	own = pullsDir(t)
	return filepath.Join(filepath.Dir(own), ShadowsDir, fixtureTicket), own
}

// A shadow's copy is made in its ticket's folder in the pulls folder's
// shadows folder, the shadows folder made where it is missing: its tree holds
// each file as the commit stores it, by a real run's copy's rules, and its
// pull-request.md the text it is given; the ticket's own folder gains
// nothing. A shadow's repository makes nothing in the ticket's own folder, a
// real run's nothing in the shadows folder.
func TestAShadowsCopyIsMadeInItsOwnFolderAsARealRunsIs(t *testing.T) {
	files := []plumbFile{
		{".gitattributes", "100644", "* eol=crlf working-tree-encoding=UTF-16 filter=mayors\n*.dat binary\n"},
		{"crlf.txt", "100644", "one\r\ntwo\r\n"},
		{"mixed.dat", "100644", "a\r\nb\nc\x00d\xff"},
		{"run.sh", "100755", "#!/bin/sh\necho ran\n"},
		{"inside", "120000", "crlf.txt"},
		{"docs/outside", "120000", "../../../../etc/hosts"},
		{".gitmodules", "100644", "[submodule \"lib\"]\n\tpath = vendor/lib\n\turl = https://example.invalid/lib.git\n"},
		{"CLAUDE.md", "100644", "@AGENTS.md\n"},
		{"AGENTS.md", "100644", "read me first\n"},
	}
	f := newFixture(t)
	real := f.collectPlumbed(t, f.branch(t), []plumbFile{{"README.md", "100644", "fixture\n"}, {"real.txt", "100644", "real\n"}})
	shadow, c := f.shadowCollected(t, real.Branch.Base, slices.Concat([]plumbFile{{"README.md", "100644", "fixture\n"}}, files,
		[]plumbFile{{"vendor/lib", "160000", strings.Repeat("ab", 20)}, {".GEMINI/settings.json", "100644", "{}\n"}}))
	dir, own := shadowPulls(t)

	if made := f.repo.ForReads(t.Context(), real, dir, []byte("text")); made.Refused == nil || !strings.Contains(made.Refused.Error(), "is not the absolute path of ticket "+fixtureTicket+"'s folder for the reads") {
		t.Errorf("a real run's repository making a copy in the shadows folder: %+v", made)
	}
	if made := shadow.ForReads(t.Context(), c, own, []byte("text")); made.Refused == nil || !strings.Contains(made.Refused.Error(), "the folder for the reads of ticket "+fixtureTicket+"'s shadow") {
		t.Errorf("a shadow's repository making a copy in the ticket's own folder: %+v", made)
	}
	if exists(filepath.Dir(dir)) || exists(own) {
		t.Fatalf("a refused copy made a folder: the shadows folder %v, the ticket's %v", exists(filepath.Dir(dir)), exists(own))
	}

	if made := shadow.ForReads(t.Context(), c, dir, []byte("text")); made != (ForReads{}) {
		t.Fatalf("ForReads = %+v", made)
	}
	tree := filepath.Join(dir, c.Tip, CopyTree)
	for _, file := range files {
		path := filepath.Join(tree, filepath.FromSlash(file.path))
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != 0 {
			t.Errorf("%s: %v, %v; want a regular file no one may execute", file.path, info, err)
			continue
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != file.content {
			t.Errorf("%s holds %q, want its blob's bytes %q (%v)", file.path, got, file.content, err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(tree, "vendor", "lib")); err != nil || len(entries) != 0 {
		t.Errorf("the submodule's entry: %v, %v; want an empty folder", entries, err)
	}
	if exists(filepath.Join(tree, ".GEMINI")) {
		t.Error("the copy holds an agent folder")
	}
	if text, err := os.ReadFile(filepath.Join(dir, c.Tip, CopyText)); err != nil || string(text) != "text" {
		t.Errorf("the copy's text: %q, %v", text, err)
	}
	top, err := os.ReadDir(filepath.Dir(own))
	if err != nil || len(top) != 1 || top[0].Name() != ShadowsDir || exists(own) {
		t.Errorf("the pulls folder holds %v, %v; want its shadows folder alone", top, err)
	}
	if shadows, err := os.ReadDir(filepath.Dir(dir)); err != nil || len(shadows) != 1 || shadows[0].Name() != fixtureTicket {
		t.Errorf("the shadows folder holds %v, %v; want the ticket's folder alone", shadows, err)
	}
}

// A shadow's commit a real run's copy refuses, its names one on a Mac's disk
// or a folder of it one git takes for a repository, is not copied, and the
// shadow's history is still made with it.
func TestAShadowsCommitARealCopyRefusesIsNotCopied(t *testing.T) {
	for name, row := range map[string]struct {
		files []plumbFile
		is    func(error) bool
	}{
		"a name clash": {[]plumbFile{{"A.txt", "100644", "upper\n"}, {"a.txt", "100644", "lower\n"}}, func(err error) bool {
			var clash *NameClashError
			return errors.As(err, &clash)
		}},
		"a folder git takes for a repository": {[]plumbFile{{"w/HEAD", "100644", "ref: refs/heads/main\n"}, {"w/commondir", "100644", "..\n"}}, func(err error) bool {
			var like *RepositoryLikeError
			return errors.As(err, &like)
		}},
	} {
		f := newFixture(t)
		shadow, c := f.shadowCollected(t, f.branch(t).Base, append([]plumbFile{{"README.md", "100644", "fixture\n"}}, row.files...))
		dir, _ := shadowPulls(t)
		made := shadow.ForReads(t.Context(), c, dir, []byte("text"))
		if made.Refused != nil || made.History != nil || !row.is(made.Copy) {
			t.Errorf("%s: %+v; want the copy refused as a real run's is, and the history made", name, made)
		}
		if exists(filepath.Join(dir, c.Tip)) || len(staged(t, dir)) != 0 || rev(t, filepath.Join(dir, HistoryDir), verifiedRef+c.Tip) != c.Tip {
			t.Errorf("%s: the copy's folder there %v, staged %q", name, exists(filepath.Join(dir, c.Tip)), staged(t, dir))
		}
	}
}

// A shadow's history, read with git as a reader reads it, shows its change
// with diff --text from its real run's base whatever its .gitattributes and
// .mailmap ask: a file marked binary with a diff driver a reader's config
// names reads as its lines, no driver run, and no author is renamed. It keeps
// the base and the shadow's commit by their IDs, HEAD the commit, names no
// remote and no credential, and holds no hook.
func TestAShadowsHistoryShowsItsChangeWhateverItCommits(t *testing.T) {
	f := newFixture(t)
	shadow, c := f.shadowCollected(t, f.branch(t).Base, []plumbFile{
		{"README.md", "100644", "fixture\nthe shadow's line\n"},
		{".gitattributes", "100644", "README.md binary diff=mayors\n"},
		{".mailmap", "100644", "Someone Else <else@example.invalid> test <test@example.invalid>\n"},
	})
	dir, _ := shadowPulls(t)
	if made := shadow.ForReads(t.Context(), c, dir, nil); made != (ForReads{}) {
		t.Fatalf("ForReads = %+v", made)
	}
	history := filepath.Join(dir, HistoryDir)
	marker := filepath.Join(t.TempDir(), "driver-ran")
	driver := filepath.Join(t.TempDir(), "driver")
	if err := os.WriteFile(driver, []byte("#!/bin/sh\n: > '"+marker+"'\necho converted\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	reader := []string{"-c", "attr.tree=HEAD", "-c", "diff.mayors.textconv=" + driver}
	diff := testutil.GitOut(t, history, append(reader, "diff", "--text", c.Branch.Base+".."+c.Tip)...)
	if !strings.Contains(diff, "+the shadow's line") || strings.Contains(diff, "converted") || exists(marker) {
		t.Errorf("the shadow's change, the driver run %v:\n%s", exists(marker), diff)
	}
	if out := testutil.GitOut(t, history, "log", "-1", c.Tip); !strings.Contains(out, "Author: test <test@example.invalid>") || strings.Contains(out, "Someone Else") {
		t.Errorf("git log names the author otherwise:\n%s", out)
	}
	got := map[string]string{"HEAD": rev(t, history, "HEAD")}
	for _, line := range strings.Split(testutil.GitOut(t, history, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		name, id, _ := strings.Cut(line, " ")
		got[name] = id
	}
	if want := map[string]string{"HEAD": c.Tip, historyBaseRef + c.Branch.Base: c.Branch.Base, verifiedRef + c.Tip: c.Tip}; !maps.Equal(got, want) {
		t.Errorf("the shadow's history's refs: %v; want %v", got, want)
	}
	config, err := os.ReadFile(filepath.Join(history, "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, never := range []string{"[remote", "credential", "url", "token"} {
		if strings.Contains(strings.ToLower(string(config)), never) {
			t.Errorf("the shadow's history's config holds %q:\n%s", never, config)
		}
	}
	hooks, err := os.ReadDir(filepath.Join(history, "hooks"))
	if !errors.Is(err, fs.ErrNotExist) || len(hooks) != 0 {
		t.Errorf("the shadow's history holds hooks: %v, %v", hooks, err)
	}
}

// With the pulls folder's shadows folder a link, or a ticket's folder in it,
// or the pulls folder itself, the last leading to a folder that holds a
// shadows folder, a shadow's ForReads makes nothing, where the link leads or
// anywhere, and says why.
func TestNothingIsMadeThroughALinkAtTheShadowsFolder(t *testing.T) {
	f := newFixture(t)
	shadow, c := f.shadowCollected(t, f.branch(t).Base, []plumbFile{{"README.md", "100644", "fixture\n"}, {"thing.txt", "100644", "thing\n"}})
	for _, at := range []string{"the shadows folder", "the ticket's folder", "the pulls folder"} {
		dir, _ := shadowPulls(t)
		link := filepath.Dir(dir)
		elsewhere := t.TempDir()
		switch at {
		case "the ticket's folder":
			if err := os.Mkdir(link, 0o755); err != nil {
				t.Fatal(err)
			}
			link = dir
		case "the pulls folder":
			if err := os.Mkdir(filepath.Join(elsewhere, ShadowsDir), 0o755); err != nil {
				t.Fatal(err)
			}
			link = filepath.Dir(link)
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(elsewhere, link); err != nil {
			t.Fatal(err)
		}
		made := shadow.ForReads(t.Context(), c, dir, []byte("text"))
		if made.Refused == nil || !strings.Contains(made.Refused.Error(), link+" is not a folder of its own") {
			t.Errorf("ForReads through a link at %s: %+v", at, made)
		}
		var held []string
		if err := filepath.WalkDir(elsewhere, func(path string, _ fs.DirEntry, err error) error {
			held = append(held, path)
			return err
		}); err != nil || len(held) != map[bool]int{false: 1, true: 2}[at == "the pulls folder"] {
			t.Errorf("the folder the link at %s leads to holds %q, %v", at, held, err)
		}
	}
}

// A copy's bound covers the check of its commit too: a wall clock that passes
// it as the commit is checked stops the history and the copy at their first
// check, each said as the bound's, with nothing made.
func TestACopysBoundCoversTheCheckOfItsCommit(t *testing.T) {
	f := newFixture(t)
	c := f.collectPlumbed(t, f.branch(t), []plumbFile{{"README.md", "100644", "fixture\n"}, {"thing.txt", "100644", "thing\n"}})
	start, checked := time.Now(), false
	t.Cleanup(func() { readsNow, observe = time.Now, nil })
	readsNow = func() time.Time {
		if checked {
			return start.Add(readsBound)
		}
		return start
	}
	observe = func(cmd *exec.Cmd) { checked = checked || slices.Contains(cmd.Args, "merge-base") }
	dir := pullsDir(t)
	made := f.repo.ForReads(t.Context(), c, dir, []byte("text"))
	observe = nil
	if !checked || made.Refused != nil || made.History == nil || made.Copy == nil || !strings.Contains(made.History.Error(), "not made within its bound of ") || !strings.Contains(made.Copy.Error(), "not made within its bound of ") {
		t.Errorf("a bound passed as the commit is checked: %+v", made)
	}
	if exists(filepath.Join(dir, c.Tip)) || exists(filepath.Join(dir, HistoryDir)) || len(staged(t, dir)) != 0 {
		t.Errorf("a copy past its bound left the copy %v, the history %v, staged %q", exists(filepath.Join(dir, c.Tip)), exists(filepath.Join(dir, HistoryDir)), staged(t, dir))
	}
}

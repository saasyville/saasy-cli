//go:build integration

package studio

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// snapshot is what `studio status` must leave as it found it: HEAD, the index
// file byte for byte, and every file of the work tree with its content.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("HEAD " + testutil.GitOut(t, dir, "rev-parse", "HEAD") + "\n")
	index, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	b.WriteString("index " + string(index) + "\n")
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b.WriteString(path + " " + info.ModTime().String() + " " + string(raw) + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStudioStatusNamesWhatIsPendingAndChangesNothing(t *testing.T) {
	testutil.RequireGit(t)
	ctx := context.Background()
	remote := testutil.BareRemote(t)

	// The studio, with one pushed commit.
	dir := testutil.CloneOf(t, remote)
	write(t, filepath.Join(dir, "blueprints", "index.md"), "# index\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "first")
	testutil.Git(t, dir, "push", "-q", "origin", "main")
	repo := vcs.Repo{Dir: dir, Name: "example", Email: "example@test", Held: true, Origin: remote}

	st, err := ReadStatus(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Clean || !st.HasRemote || st.FetchWarning != "" {
		t.Fatalf("a clean, pushed studio: %+v", st)
	}
	var out bytes.Buffer
	printStatus(&out, cli.Palette{}, st, time.Now())
	if !strings.Contains(out.String(), "clean and level with origin") {
		t.Errorf("a clean studio is not said to be clean:\n%s", out.String())
	}

	// A commit on origin that is not here yet, made from a second clone.
	other := testutil.CloneOf(t, remote)
	testutil.Git(t, other, "pull", "-q", "origin", "main")
	write(t, filepath.Join(other, "elsewhere.md"), "from another machine\n")
	testutil.Git(t, other, "add", "-A")
	testutil.Git(t, other, "commit", "-q", "-m", "from elsewhere")
	testutil.Git(t, other, "push", "-q", "origin", "HEAD:main")

	// Here: an unpushed commit, an edited file, a new file, and a kept remote
	// copy that an earlier sync committed.
	write(t, filepath.Join(dir, "blueprints", "plan.md.remote"), "theirs\n")
	write(t, filepath.Join(dir, "blueprints", "plan.md"), "ours\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "local work not yet pushed")
	write(t, filepath.Join(dir, "blueprints", "index.md"), "# index, edited\n")
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "blueprints", "index.md"), old, old); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "notes", "new file.md"), "untracked\n")

	before := snapshot(t, dir)
	st, err = ReadStatus(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if after := snapshot(t, dir); after != before {
		t.Errorf("studio status changed the repo: HEAD, the index, or the work tree differ")
	}

	if st.Clean {
		t.Error("reported clean")
	}
	if got := strings.Join(st.Uncommitted, ","); got != "blueprints/index.md,notes/new file.md" {
		t.Errorf("uncommitted = %q", got)
	}
	if st.OldestChange == nil || st.OldestChange.Sub(old).Abs() > 2*time.Second {
		t.Errorf("oldest change = %v, want about %v", st.OldestChange, old)
	}
	if len(st.Unpushed) != 1 || st.Unpushed[0] != "local work not yet pushed" {
		t.Errorf("unpushed = %q", st.Unpushed)
	}
	if st.Behind != 1 {
		t.Errorf("behind = %d, want 1: origin has a commit that is not here", st.Behind)
	}
	if len(st.RemoteFiles) != 1 || st.RemoteFiles[0] != "blueprints/plan.md.remote" {
		t.Errorf("remote files = %q", st.RemoteFiles)
	}

	out.Reset()
	printStatus(&out, cli.Palette{}, st, time.Now())
	for _, want := range []string{
		"uncommitted: 2 file(s), the oldest changed 3 hours ago",
		"blueprints/index.md", "notes/new file.md",
		"unpushed: 1 commit(s)", "local work not yet pushed",
		"behind: origin has 1 commit(s) that are not here",
		"conflicts: 1 file(s)", "blueprints/plan.md.remote",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report does not say %q:\n%s", want, out.String())
		}
	}
}

func TestStudioStatusWithOriginOutOfReach(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	dir := testutil.CloneOf(t, remote)
	write(t, filepath.Join(dir, "a.md"), "a\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "first")
	testutil.Git(t, dir, "push", "-q", "origin", "main")
	// Origin goes away: the fetch fails, and the rest is still reported.
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "a.md"), "a, edited\n")
	st, err := ReadStatus(context.Background(), vcs.Repo{Dir: dir, Name: "example", Email: "example@test", Held: true, Origin: remote})
	if err != nil {
		t.Fatalf("a failed fetch is a warning, not an error: %v", err)
	}
	if st.FetchWarning == "" || len(st.Uncommitted) != 1 {
		t.Errorf("got %+v", st)
	}
}

// The status lists the commits origin lacks, newest first; a repository
// nested in the studio once, as its folder, none of its files; says, where the
// fetch fails, that what origin holds is as of the last fetch; and passes
// over a folder it cannot read, a .remote copy in it, with no error.
func TestStudioStatusListsWhatIsPendingAndPassesOverWhatItCannotRead(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	dir := testutil.CloneOf(t, remote)
	commit := func(file, message string) {
		write(t, filepath.Join(dir, file), message+"\n")
		testutil.Git(t, dir, "add", "-A")
		testutil.Git(t, dir, "commit", "-q", "-m", message)
	}
	commit("a.md", "first")
	testutil.Git(t, dir, "push", "-q", "origin", "main")
	commit("b.md", "second")
	commit("c.md", "third")
	nested := filepath.Join(dir, "nested")
	write(t, filepath.Join(nested, "inner.md"), "inside\n")
	testutil.Git(t, nested, "init", "-q", "-b", "main")
	locked := filepath.Join(dir, "locked")
	write(t, filepath.Join(locked, "x.remote"), "theirs\n")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStatus(context.Background(), vcs.Repo{Dir: dir, Name: "example", Email: "example@test", Held: true, Origin: remote})
	if err != nil {
		t.Fatalf("a status over a folder it cannot read: %v", err)
	}
	if strings.Join(st.Unpushed, ",") != "third,second" {
		t.Errorf("unpushed %q", st.Unpushed)
	}
	var inNested []string
	for _, p := range st.Uncommitted {
		if strings.HasPrefix(p, "nested") {
			inNested = append(inNested, p)
		}
	}
	if strings.Join(inNested, ",") != "nested/" {
		t.Errorf("the nested repository is listed as %q, among %q", inNested, st.Uncommitted)
	}
	if !strings.HasPrefix(st.FetchWarning, "origin could not be fetched, so what it holds is as of the last fetch: ") || len(st.RemoteFiles) != 0 {
		t.Errorf("the fetch's warning %q, the copies %q", st.FetchWarning, st.RemoteFiles)
	}
	var out bytes.Buffer
	printStatus(&out, cli.Palette{}, st, time.Now())
	if !strings.Contains(out.String(), "warning: origin could not be fetched, so what it holds is as of the last fetch") || !strings.Contains(out.String(), "unpushed: 2 commit(s)\n    third\n    second\n") {
		t.Errorf("the status, printed:\n%s", out.String())
	}
}

// With no origin, `saasy studio status` says there is nothing to push to and
// nothing to be behind, and returns no error over a file not committed and a
// .remote copy.
func TestStudioStatusWithNoOriginSaysSoAndReturnsNoError(t *testing.T) {
	testutil.RequireGit(t)
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	dir := p.Studio("town")
	write(t, filepath.Join(dir, "a.md"), "a\n")
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "first")
	write(t, filepath.Join(dir, "a.md"), "a, edited\n")
	write(t, filepath.Join(dir, "blueprints/plan.md.remote"), "theirs\n")
	var out, warned bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &out, Stderr: &warned})
	root.SetArgs([]string{"studio", "status"})
	root.SetContext(t.Context())
	if err := root.Execute(); err != nil {
		t.Fatalf("studio status: %v\n%s", err, warned.String())
	}
	for _, want := range []string{"no origin: nothing to push to, nothing to be behind", "uncommitted: 2 file(s)", "conflicts: 1 file(s)", "blueprints/plan.md.remote"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the status does not say %q:\n%s", want, out.String())
		}
	}
}

func TestStudioStatusWithNoOrigin(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	st, err := ReadStatus(context.Background(), vcs.Repo{Dir: dir, Name: "example", Email: "example@test", Held: true})
	if err != nil {
		t.Fatal(err)
	}
	if st.HasRemote || !st.Clean || len(st.Unpushed) != 0 {
		t.Errorf("a local-only studio with nothing pending: %+v", st)
	}
}

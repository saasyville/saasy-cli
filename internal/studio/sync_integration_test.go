//go:build integration

package studio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// runSync runs `saasy studio sync` in the test's root, which must succeed, and
// returns what it printed and what it warned.
func runSync(t *testing.T, jsonOut bool) (stdout, stderr string) {
	t.Helper()
	stdout, stderr, err := trySync(t, jsonOut)
	if err != nil {
		t.Fatalf("studio sync: %v\n%s", err, stderr)
	}
	return stdout, stderr
}

// trySync runs `saasy studio sync` in the test's root and returns what it
// printed, what it warned, and its error.
func trySync(t *testing.T, jsonOut bool) (stdout, stderr string, err error) {
	t.Helper()
	var out, warned bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{JSON: jsonOut, Stdout: &out, Stderr: &warned})
	root.SetArgs([]string{"studio", "sync"})
	root.SetContext(t.Context())
	err = root.Execute()
	return out.String(), warned.String(), err
}

// A commit an earlier sync kept when its push failed goes with the next
// sync, whether or not that one has anything new to commit, and a push that
// fails again is a warning, as the first was.
func TestStudioSyncPushesWhatAnEarlierSyncKept(t *testing.T) {
	testutil.RequireGit(t)
	p := config.Paths{Root: testutil.TempHome(t)}
	remote := testutil.BareRemote(t)
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	seed := testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "blueprints", "index.md"), "# index\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "first")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	dir := p.Studio("town")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	level := func(when string) {
		t.Helper()
		if head, origin := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main"); head != origin {
			t.Errorf("%s: origin's main is %s, the studio's HEAD %s", when, origin, head)
		}
	}

	// Level with origin and clean: nothing to commit, nothing to push.
	out, warned := runSync(t, false)
	if !strings.Contains(out, "nothing to commit") || strings.Contains(out, "commit(s) to origin") || strings.Contains(out, "not yet pushed") || strings.Contains(warned, "push failed") {
		t.Errorf("a sync of a clean studio level with origin:\n%s%s", out, warned)
	}
	level("after a sync with nothing to do")

	// Origin out of reach: the change is committed and kept.
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "blueprints", "plan.md"), "the plan\n")
	out, warned = runSync(t, false)
	if !strings.Contains(out, "committed local changes") || !strings.Contains(out, "1 commit(s) not yet pushed") || !strings.Contains(warned, "push failed, commit kept for the next sync") {
		t.Fatalf("a sync whose push fails warns and keeps the commit:\n%s%s", out, warned)
	}

	// Still out of reach, nothing new: the kept commit is tried again, and
	// the failure is a warning again.
	out, warned = runSync(t, false)
	if !strings.Contains(out, "nothing to commit") || !strings.Contains(out, "1 commit(s) not yet pushed") || !strings.Contains(warned, "push failed, commit kept for the next sync") {
		t.Errorf("a sync with nothing new whose push fails again:\n%s%s", out, warned)
	}

	// Origin back, nothing new: the kept commit goes, and the sync says so.
	if err := os.Rename(remote+".gone", remote); err != nil {
		t.Fatal(err)
	}
	out, warned = runSync(t, false)
	if !strings.Contains(out, "nothing to commit") || !strings.Contains(out, "pushed 1 commit(s) to origin") || strings.Contains(out, "not yet pushed") || strings.Contains(warned, "push failed") {
		t.Errorf("a sync with nothing new pushes the commit an earlier one kept:\n%s%s", out, warned)
	}
	level("after the kept commit was pushed")

	// One commit ahead of origin, made by hand, with a clean work tree.
	write(t, filepath.Join(dir, "blueprints", "decision.md"), "decided\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
	out, warned = runSync(t, true)
	var report struct {
		Committed bool `json:"committed"`
		Pushed    int  `json:"pushed"`
		Unpushed  int  `json:"unpushed"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	if report.Committed || report.Pushed != 1 || report.Unpushed != 0 {
		t.Errorf("--json of a sync that pushed one commit and committed none: %+v\n%s", report, warned)
	}
	level("after the commit made by hand was pushed")
}

// The studio's sync merges a file both sides changed as before the records'
// replay: its own version stays, origin's is kept beside it as
// <file>.remote, and the sync says so.
func TestAStudioSyncStillKeepsItsOwnVersionAndTheRemoteBeside(t *testing.T) {
	testutil.RequireGit(t)
	p := config.Paths{Root: testutil.TempHome(t)}
	remote := testutil.BareRemote(t)
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	seed := testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "blueprints", "plan.md"), "the plan\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "first")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	dir := p.Studio("town")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(seed, "blueprints", "plan.md"), "origin's plan\n")
	testutil.Git(t, seed, "commit", "-q", "-am", "origin's")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	write(t, filepath.Join(dir, "blueprints", "plan.md"), "this machine's plan\n")
	testutil.Git(t, dir, "commit", "-q", "-am", "this machine's")

	out, _ := runSync(t, false)
	if !strings.Contains(out, "kept local blueprints/plan.md, remote saved as blueprints/plan.md.remote") {
		t.Errorf("the sync of a file both sides changed:\n%s", out)
	}
	for file, want := range map[string]string{"plan.md": "this machine's plan\n", "plan.md.remote": "origin's plan\n"} {
		if got, err := os.ReadFile(filepath.Join(dir, "blueprints", file)); err != nil || string(got) != want {
			t.Errorf("%s after the sync: %q, %v; want %q", file, got, err, want)
		}
	}
}

// The studio's sync of a file both sides changed over nine merge bases, past
// the eight a fold of the bases takes, merges as with one: its callback uses
// no merge base, so none is found and none read.
func TestAStudioSyncReadsNoMergeBase(t *testing.T) {
	testutil.RequireGit(t)
	p := config.Paths{Root: testutil.TempHome(t)}
	remote := testutil.BareRemote(t)
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	seed := testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "blueprints", "plan.md"), "the plan\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "first")
	testutil.CrissCross(t, seed, 9, 0, "blueprints/plan.md", "this machine's plan\n", "origin's plan\n")
	testutil.Git(t, seed, "push", "-q", "origin", "ours:main")
	dir := p.Studio("town")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, seed, "push", "-q", "-f", "origin", "theirs:main")

	out, _ := runSync(t, false)
	if !strings.Contains(out, "kept local blueprints/plan.md, remote saved as blueprints/plan.md.remote") {
		t.Errorf("the sync over nine merge bases:\n%s", out)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "blueprints", "plan.md.remote")); err != nil || string(got) != "origin's plan\n" {
		t.Errorf("plan.md.remote after the sync: %q, %v", got, err)
	}
}

func indexSyncStudio(t *testing.T) (dir, seed, remote string) {
	t.Helper()
	testutil.RequireGit(t)
	p := config.Paths{Root: testutil.TempHome(t)}
	remote = testutil.BareRemote(t)
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	seed = testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "blueprints/index.md"), "# Studio\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "first")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	dir = p.Studio("town")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Workspace("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, seed, remote
}

// indexEntry is a good entry of a folder the sync writes an index of, and
// the files beside it its format needs, by their names in the folder.
type indexEntry struct {
	folder, file, text string
	beside             map[string]string
}

// writes are the files the sync writes for the entry's folder, by their
// paths from the studio's top: its index, and the tracks' board beside it.
func (e indexEntry) writes() []string {
	if e.folder == "tracks" {
		return []string{e.folder + "/index.md", e.folder + "/plan.md"}
	}
	return []string{e.folder + "/index.md"}
}

// stagePlan is a plan of one stage, People can run a ticket, placing the
// first track and the tracks given, and the TOML given after it.
func stagePlan(more string, tracks ...string) string {
	for i, id := range tracks {
		tracks[i] = strconv.Quote(id)
	}
	return "[[stage]]\ntitle = \"People can run a ticket\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [" + strings.Join(append([]string{`"first"`}, tracks...), ", ") + "]\n" + more
}

var syncIndexEntries = []indexEntry{
	{"blueprints/decisions", "2026-01-02-example-first-choice.md", "---\nlayer: framework\nkeeps-guarantee: yes\nstatus: intact\n---\n# First choice\n", nil},
	{"tracks", "first/track.md", "---\ntitle: First track\nstatus: opened\nowner: person\ncreated: 2026-01-02\nopened: 2026-01-03\n---\n",
		map[string]string{"plan.toml": stagePlan("")}},
	{"research", "first.md", "---\ntrack: first\ndate: 2026-01-02\n---\n# First report\n", nil},
}

// writeEntry puts an entry, and the files beside it, in the studio at dir.
func writeEntry(t *testing.T, dir string, entry indexEntry) {
	t.Helper()
	write(t, filepath.Join(dir, entry.folder, entry.file), entry.text)
	for file, text := range entry.beside {
		write(t, filepath.Join(dir, entry.folder, file), text)
	}
}

func TestSyncCommitsIndexesWithTheirEntries(t *testing.T) {
	for _, jsonOut := range []bool{false, true} {
		name := "text"
		if jsonOut {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			dir, seed, remote := indexSyncStudio(t)
			write(t, filepath.Join(seed, "research/pulled.md"), "---\ntrack: remote\ndate: 2026-01-01\n---\n# Pulled report\n")
			testutil.Git(t, seed, "add", "-A")
			testutil.Git(t, seed, "commit", "-q", "-m", "remote report")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
			var indexes []string
			for _, entry := range syncIndexEntries {
				writeEntry(t, dir, entry)
				indexes = append(indexes, entry.writes()...)
			}
			out, warned := runSync(t, jsonOut)
			if warned != "" {
				t.Fatalf("sync warnings: %s", warned)
			}
			if jsonOut {
				var report struct {
					Indexes []string `json:"indexes_written"`
					Pulled  bool     `json:"pulled"`
				}
				if err := json.Unmarshal([]byte(out), &report); err != nil || !slices.Equal(report.Indexes, indexes) || !report.Pulled {
					t.Errorf("JSON report: %s, %v", out, err)
				}
			} else {
				for _, index := range indexes {
					if !strings.Contains(out, "wrote "+index) {
						t.Errorf("report omitted %s: %s", index, out)
					}
				}
			}
			changed := strings.Fields(testutil.GitOut(t, dir, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"))
			for _, entry := range syncIndexEntries {
				for _, index := range entry.writes() {
					if !slices.Contains(changed, index) || !slices.Contains(changed, entry.folder+"/"+entry.file) {
						t.Errorf("%s and local entry were not in the same commit: %v", index, changed)
					}
					committed := testutil.GitOut(t, remote, "show", "main:"+index)
					if !strings.Contains(committed, "First") || entry.folder == "research" && !strings.Contains(committed, "Pulled report") {
						t.Errorf("%s was not built after the pull and committed: %s", index, committed)
					}
				}
			}
			head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
			out, warned = runSync(t, jsonOut)
			if warned != "" || testutil.GitOut(t, dir, "rev-parse", "HEAD") != head || strings.Contains(out, "wrote ") {
				t.Errorf("unchanged sync made another commit or reported a write: %s%s", out, warned)
			}
			if jsonOut && !strings.Contains(out, `"indexes_written": []`) {
				t.Errorf("unchanged JSON report: %s", out)
			}
		})
	}
}

func TestSyncSkipsEachMissingFormat(t *testing.T) {
	for _, missing := range syncIndexEntries {
		t.Run(missing.folder, func(t *testing.T) {
			dir, _, remote := indexSyncStudio(t)
			var writes []string
			for _, entry := range syncIndexEntries {
				if entry.folder != missing.folder {
					writeEntry(t, dir, entry)
					writes = append(writes, entry.writes()...)
				}
			}
			out, warned := runSync(t, true)
			var report struct {
				Indexes   []string `json:"indexes_written"`
				Committed bool     `json:"committed"`
				Pushed    int      `json:"pushed"`
			}
			if err := json.Unmarshal([]byte(out), &report); err != nil || warned != "" || !slices.Equal(report.Indexes, writes) || !report.Committed || report.Pushed != 1 {
				t.Fatalf("sync with missing %s: %s%s, %v", missing.folder, out, warned, err)
			}
			if _, err := os.Lstat(filepath.Join(dir, missing.folder)); !os.IsNotExist(err) {
				t.Errorf("missing folder was made: %v", err)
			}
			for _, index := range report.Indexes {
				if !strings.Contains(testutil.GitOut(t, remote, "show", "main:"+index), "First") {
					t.Errorf("other index was not pushed: %s", index)
				}
			}
		})
	}
}

// The research is no folder the sync checks: a report it cannot read, and
// its index it cannot write, are warnings, and the sync commits and pushes.
func TestSyncContinuesAfterIndexWarnings(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	for _, entry := range syncIndexEntries {
		writeEntry(t, dir, entry)
	}
	write(t, filepath.Join(dir, "research/index.md/keep"), "obstruct the write")
	write(t, filepath.Join(dir, "research/bad.md"), "no front matter")
	out, warned := runSync(t, false)
	for _, want := range []string{`"research/index.md": could not write index`, `"research/bad.md": no front matter`} {
		if !strings.Contains(warned, want) {
			t.Errorf("missing warning %q: %s", want, warned)
		}
	}
	if !strings.Contains(out, "committed local changes") || !strings.Contains(out, "pushed 1 commit(s)") || strings.Contains(out, "wrote research/index.md") {
		t.Errorf("sync after warnings: %s", out)
	}
	for _, index := range []string{"blueprints/decisions/index.md", "tracks/index.md"} {
		if got := testutil.GitOut(t, remote, "show", "main:"+index); !strings.Contains(got, "First") {
			t.Errorf("index after warnings: %s", got)
		}
	}
}

// An index of a folder the sync checks that it cannot write, or the board,
// refuses the sync once every index is written and before anything is
// staged, its mend naming the file's place: a file the sync did not write is
// never committed.
func TestSyncRefusesAnIndexOfACheckedFolderItCannotWrite(t *testing.T) {
	for _, tc := range []struct{ folder, file, what string }{
		{"blueprints/decisions", "index.md", "index"}, {"tracks", "index.md", "index"}, {"tracks", "plan.md", "board"},
	} {
		index := tc.folder + "/" + tc.file
		t.Run(index, func(t *testing.T) {
			dir, _, remote := indexSyncStudio(t)
			for _, entry := range syncIndexEntries {
				writeEntry(t, dir, entry)
			}
			pushed := testutil.GitOut(t, remote, "rev-parse", "main")
			write(t, filepath.Join(dir, index, "keep"), "obstruct the write")
			out, warned, err := trySync(t, false)
			if err == nil || !strings.Contains(err.Error(), "could not be written, so nothing was committed or pushed") || !strings.Contains(err.Error(), "any commit the pull made stays, unpushed") {
				t.Fatalf("a sync whose %s cannot be written: %v\n%s%s", index, err, out, warned)
			}
			if !strings.Contains(out, "refused "+index+": could not write "+tc.what) || !strings.Contains(out, "make "+index+" a plain file or nothing") {
				t.Errorf("the refusal:\n%s", out)
			}
			if now := testutil.GitOut(t, remote, "rev-parse", "main"); now != pushed || testutil.GitOut(t, dir, "rev-parse", "HEAD") != pushed {
				t.Errorf("the refused sync committed or pushed")
			}
			if staged := testutil.GitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
				t.Errorf("the refused sync staged:\n%s", staged)
			}
			if err := os.RemoveAll(filepath.Join(dir, index)); err != nil {
				t.Fatal(err)
			}
			if out, _ := runSync(t, false); !strings.Contains(out, "wrote "+index) {
				t.Errorf("the mended sync:\n%s", out)
			}
		})
	}
}

// brokenDecisions break the decisions' format, each in one way.
var brokenDecisions = map[string]struct {
	text string
	kind studioindex.Kind
}{
	"example-no-date.md":                    {"---\nlayer: handbook\nstatus: intact\n---\n# No date\n", studioindex.NotAnID},
	"2026-01-03-example-unknown-field.md":   {"---\nlayer: handbook\nstatus: intact\nowner: someone\n---\n# Unknown field\n", studioindex.UnknownField},
	"2026-01-04-example-no-guarantee.md":    {"---\nlayer: framework\nstatus: intact\n---\n# No guarantee\n", studioindex.MissingField},
	"2026-01-05-example-revises-nothing.md": {"---\nlayer: handbook\nstatus: intact\nrevises: [2026-01-09-example-gone]\n---\n# Revises nothing\n", studioindex.RevisesNothing},
}

func workspaceSkills(t *testing.T) string {
	t.Helper()
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	return config.Paths{Root: root}.WorkspaceSkills("town")
}

// A sync of decisions that break their format stops once it has pulled: it
// names every problem with its file and its mend, writes no index, commits,
// pushes, and installs nothing, and exits 1. Mended, the next sync goes
// through.
func TestSyncRefusesDecisionsThatBreakTheirFormat(t *testing.T) {
	for _, jsonOut := range []bool{false, true} {
		t.Run(map[bool]string{false: "text", true: "json"}[jsonOut], func(t *testing.T) {
			dir, seed, remote := indexSyncStudio(t)
			write(t, filepath.Join(seed, "research/pulled.md"), "---\ntrack: remote\ndate: 2026-01-01\n---\n# Pulled report\n")
			testutil.Git(t, seed, "add", "-A")
			testutil.Git(t, seed, "commit", "-q", "-m", "remote report")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
			pushed := testutil.GitOut(t, remote, "rev-parse", "main")
			for _, entry := range syncIndexEntries {
				writeEntry(t, dir, entry)
			}
			decisions := filepath.Join(dir, "blueprints/decisions")
			want := map[string]studioindex.Kind{"2026-01-06-example-linked.md": studioindex.Link}
			for name, broken := range brokenDecisions {
				write(t, filepath.Join(decisions, name), broken.text)
				want[name] = broken.kind
			}
			if err := os.Symlink("2026-01-02-example-first-choice.md", filepath.Join(decisions, "2026-01-06-example-linked.md")); err != nil {
				t.Fatal(err)
			}

			out, warned, err := trySync(t, jsonOut)
			if err == nil || !strings.Contains(err.Error(), "nothing was committed or pushed") || !strings.Contains(err.Error(), fmt.Sprintf("breaks saasy's formats in %d place(s)", len(want))) {
				t.Fatalf("a sync of broken decisions: %v\n%s%s", err, out, warned)
			}
			if status := cli.Fail(&cli.Output{Stdout: io.Discard, Stderr: io.Discard}, err); status != 1 {
				t.Errorf("exit status %d", status)
			}
			if jsonOut {
				var report struct {
					Pulled  bool                  `json:"pulled"`
					Refused []studioindex.Problem `json:"refused"`
				}
				if err := json.Unmarshal([]byte(out), &report); err != nil {
					t.Fatalf("--json: %v\n%s", err, out)
				}
				got := map[string]studioindex.Kind{}
				for _, p := range report.Refused {
					got[strings.TrimPrefix(p.File, "blueprints/decisions/")] = p.Kind
					if p.Text == "" || p.Mend == "" {
						t.Errorf("a refusal without its words or its mend: %+v", p)
					}
				}
				if !maps.Equal(got, want) || !report.Pulled {
					t.Errorf("refused %v, pulled %v; want %v", got, report.Pulled, want)
				}
			} else {
				for name := range want {
					if !strings.Contains(out, "refused blueprints/decisions/"+name+": ") {
						t.Errorf("%s was not named:\n%s", name, out)
					}
				}
				if !strings.Contains(out, "pulled changes from origin") || !strings.Contains(out, "\n    rename it to the date it was made") {
					t.Errorf("the pull or a mend was not said:\n%s", out)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "research/pulled.md")); err != nil {
				t.Errorf("origin's change was not pulled: %v", err)
			}
			if head := testutil.GitOut(t, dir, "rev-parse", "HEAD"); head != pushed {
				t.Errorf("the refused sync committed: HEAD %s, origin's %s", head, pushed)
			}
			if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != pushed {
				t.Errorf("the refused sync pushed %s", got)
			}
			for _, entry := range syncIndexEntries {
				if _, err := os.Lstat(filepath.Join(dir, entry.folder, "index.md")); !os.IsNotExist(err) {
					t.Errorf("the refused sync wrote %s's index: %v", entry.folder, err)
				}
			}
			if _, err := os.Lstat(workspaceSkills(t)); !os.IsNotExist(err) {
				t.Errorf("the refused sync installed the skills: %v", err)
			}

			for name := range want {
				if err := os.Remove(filepath.Join(decisions, name)); err != nil {
					t.Fatal(err)
				}
			}
			runSync(t, jsonOut)
			if testutil.GitOut(t, remote, "rev-parse", "main") == pushed {
				t.Error("the mended sync pushed nothing")
			}
			if index := testutil.GitOut(t, remote, "show", "main:blueprints/decisions/index.md"); !strings.Contains(index, "First choice") {
				t.Errorf("the mended sync's index: %s", index)
			}
			if _, err := os.Stat(workspaceSkills(t)); err != nil {
				t.Errorf("the mended sync installed no skill: %v", err)
			}
		})
	}
}

// An ID is final once synced: a sync refuses a decision origin's last commit
// holds and the folder lacks, renamed or gone with its whole folder, and goes
// through once it is back. A folder the last commit lacks is not compared.
func TestSyncRefusesADecisionTheLastCommitHoldsAndTheFolderLacks(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	first := syncIndexEntries[0]
	decisions := filepath.Join(dir, first.folder)
	write(t, filepath.Join(decisions, first.file), first.text)
	runSync(t, false)
	pushed := testutil.GitOut(t, remote, "rev-parse", "main")
	said := "refused " + first.folder + "/" + first.file + ": the last synced commit holds the decision"
	for name, change := range map[string]func() error{
		"renamed": func() error {
			return os.Rename(filepath.Join(decisions, first.file), filepath.Join(decisions, "2026-01-02-example-renamed-choice.md"))
		},
		"the folder removed whole": func() error { return os.RemoveAll(decisions) },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		out, warned, err := trySync(t, false)
		if err == nil || !strings.Contains(out, said) || strings.Count(out, "refused ") != 1 {
			t.Errorf("%s: %v\n%s%s", name, err, out, warned)
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != pushed {
			t.Errorf("%s: the refused sync pushed %s", name, got)
		}
		if err := os.RemoveAll(decisions); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(decisions, first.file), first.text)
	}
	if out, warned := runSync(t, false); warned != "" || !strings.Contains(out, "nothing to commit") {
		t.Errorf("the decision back: %s%s", out, warned)
	}
}

// The decision IDs the sync compares are the last commit's, read from its
// tree: each file's name without .md directly in the decisions' folder, its
// index left out, none in a repository with no commit.
func TestTheSyncReadsTheLastCommitsDecisionIDs(t *testing.T) {
	testutil.RequireGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	repo := vcs.Repo{Dir: testutil.NoHousekeeping(t, dir)}
	if ids, err := idsAt(t, repo); err != nil || ids != nil {
		t.Errorf("a repository with no commit: %v, %v", ids, err)
	}
	for _, file := range []string{
		"blueprints/decisions/2026-01-02-example-first-choice.md", "blueprints/decisions/index.md", "blueprints/decisions/notes.txt",
		"blueprints/decisions/older/2026-01-03-example-nested.md", "blueprints/2026-01-04-example-elsewhere.md",
	} {
		write(t, filepath.Join(dir, file), "x\n")
	}
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "decisions")
	write(t, filepath.Join(dir, "blueprints/decisions/2026-01-05-example-uncommitted.md"), "x\n")
	if ids, err := idsAt(t, repo); err != nil || !slices.Equal(ids, []string{"2026-01-02-example-first-choice"}) {
		t.Errorf("the last commit's IDs: %v, %v", ids, err)
	}
}

// idsAt is the decision IDs of the last synced commit, found as the sync
// finds it.
func idsAt(t *testing.T, repo vcs.Repo) ([]string, error) {
	t.Helper()
	last, err := studioindex.LastSynced(t.Context(), repo)
	if err != nil {
		return nil, err
	}
	return decisionIDs(t.Context(), repo, last)
}

// What the sync compares the tracks with is the last commit's, read from its
// tracks' folder alone: each folder's name, its ended list's entry IDs, and
// its plan; none in a repository with no commit or no tracks' folder, and no
// plan and no ended entry where it holds them in Markdown alone, as before
// they moved to TOML.
func TestTheSyncReadsTheLastCommitsTracks(t *testing.T) {
	testutil.RequireGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	repo := vcs.Repo{Dir: testutil.NoHousekeeping(t, dir)}
	at := func() studioindex.TracksAt {
		t.Helper()
		last, err := studioindex.LastSynced(t.Context(), repo)
		if err != nil {
			t.Fatal(err)
		}
		tracks, err := trackIDs(t.Context(), repo, last)
		if err != nil {
			t.Fatal(err)
		}
		return tracks
	}
	if got := at(); got.IDs != nil || got.Ended != nil || got.Plan != nil {
		t.Errorf("a repository with no commit: %+v", got)
	}
	write(t, filepath.Join(dir, "blueprints/index.md"), "x\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "no tracks")
	if got := at(); got.IDs != nil || got.Ended != nil || got.Plan != nil {
		t.Errorf("a commit with no tracks' folder: %+v", got)
	}
	for file, text := range map[string]string{
		"tracks/one/track.md": "x\n", "tracks/two/track.md": "x\n", "tracks/index.md": "x\n", "tracks/plan.md": "## Doing\n- [One](./one/)\n",
		"tracks/ended.md": "| ID | Title | How it ended | Date | Note |\n| --- | --- | --- | --- | --- |\n| old | Old | dropped | 2026-01-05 | |\n",
	} {
		write(t, filepath.Join(dir, file), text)
	}
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "tracks in Markdown")
	if got := at(); !slices.Equal(got.IDs, []string{"one", "two"}) || got.Ended != nil || got.Plan != nil {
		t.Errorf("a commit with the plan and the ended list in Markdown alone: %+v", got)
	}
	plan := "[[stage]]\ntitle = \"Doing\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\"one\"]\n"
	write(t, filepath.Join(dir, "tracks/plan.toml"), plan)
	write(t, filepath.Join(dir, "tracks/ended.toml"), "[[track]]\nid = \"old\"\ntitle = \"Old\"\nhow = \"dropped\"\ndate = 2026-01-05\nnote = \"too early\"\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "tracks")
	write(t, filepath.Join(dir, "tracks/three/track.md"), "x\n")
	if got := at(); !slices.Equal(got.IDs, []string{"one", "two"}) || !slices.Equal(got.Ended, []string{"old"}) || string(got.Plan) != plan {
		t.Errorf("the last commit's tracks: %+v", got)
	}
}

// Origin's copy of a file both sides changed is renamed over its place, so
// a link planted there is replaced and the file it leads to left as it was.
func TestSyncPutsOriginsCopyInPlaceOfALinkNeverThroughIt(t *testing.T) {
	dir, seed, _ := indexSyncStudio(t)
	write(t, filepath.Join(seed, "blueprints", "plan.md"), "the plan\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "the plan")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	runSync(t, false)
	write(t, filepath.Join(seed, "blueprints", "plan.md"), "origin's plan\n")
	testutil.Git(t, seed, "commit", "-q", "-am", "origin's")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	write(t, filepath.Join(dir, "blueprints", "plan.md"), "this machine's plan\n")
	outside := filepath.Join(t.TempDir(), "outside.md")
	write(t, outside, "keep this file\n")
	if err := os.Symlink(outside, filepath.Join(dir, "blueprints", "plan.md.remote")); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "commit", "-q", "-am", "this machine's")

	if out, _ := runSync(t, false); !strings.Contains(out, "remote saved as blueprints/plan.md.remote") {
		t.Errorf("the sync of a file both sides changed:\n%s", out)
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "keep this file\n" {
		t.Errorf("written through the link: %q, %v", got, err)
	}
	keep := filepath.Join(dir, "blueprints", "plan.md.remote")
	if info, err := os.Lstat(keep); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("plan.md.remote is not a plain file: %v, %v", info, err)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "origin's plan\n" {
		t.Errorf("plan.md.remote: %q, %v", got, err)
	}
}

// The decision IDs the sync compares are those of origin's last commit, as
// the studio keeps it, where the studio has a remote: none where it keeps no
// commit of origin's, and the studio's own last commit's where it has no
// remote. They are read from the decisions' folder alone, so a folder nested
// past the whole-tree reader's bound elsewhere bears on nothing; a read that
// fails says what it read.
func TestTheSyncReadsTheDecisionIDsOfOriginsLastCommit(t *testing.T) {
	testutil.RequireGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	repo := vcs.Repo{Dir: testutil.NoHousekeeping(t, dir)}
	write(t, filepath.Join(dir, "blueprints/decisions/2026-01-02-example-first-choice.md"), "x\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "first")
	first := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	write(t, filepath.Join(dir, "blueprints/decisions/2026-01-03-example-second-choice.md"), "x\n")
	write(t, filepath.Join(dir, "elsewhere", strings.Repeat("deep/", 20), "file.md"), "x\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "second")

	if ids, err := idsAt(t, repo); err != nil || !slices.Equal(ids, []string{"2026-01-02-example-first-choice", "2026-01-03-example-second-choice"}) {
		t.Errorf("no remote, the studio's own last commit: %v, %v", ids, err)
	}
	testutil.Git(t, dir, "remote", "add", "origin", filepath.Join(t.TempDir(), "remote.git"))
	if ids, err := idsAt(t, repo); err != nil || ids != nil {
		t.Errorf("a remote of which the studio keeps no commit: %v, %v", ids, err)
	}
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", first)
	if ids, err := idsAt(t, repo); err != nil || !slices.Equal(ids, []string{"2026-01-02-example-first-choice"}) {
		t.Errorf("origin's last commit, behind the studio's: %v, %v", ids, err)
	}
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", first+"^{tree}")
	if _, err := idsAt(t, repo); err == nil || !strings.Contains(err.Error(), "could not read the decision IDs origin's last commit") || !strings.Contains(err.Error(), "not a commit") {
		t.Errorf("origin's branch kept at a tree: %v", err)
	}
}

// A sync that cannot read the decision IDs synced stops there, saying what
// failed and how to mend it, before it writes an index or commits.
func TestASyncThatCannotReadTheSyncedIDsStopsBeforeAnyIndex(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	first := syncIndexEntries[0]
	write(t, filepath.Join(dir, first.folder, first.file), first.text)
	head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	// Origin out of reach, so the fetch leaves the ref as it is set here.
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", head+"^{tree}")
	out, warned, err := trySync(t, false)
	if err == nil || !strings.Contains(err.Error(), "could not read the decision IDs origin's last commit") || !strings.Contains(err.Error(), "before writing any index or committing") || !strings.Contains(err.Error(), "run `saasy studio sync` again") ||
		!strings.Contains(err.Error(), "`git fsck`") {
		t.Fatalf("a sync over origin's branch kept at a tree: %v\n%s%s", err, out, warned)
	}
	if _, err := os.Lstat(filepath.Join(dir, first.folder, "index.md")); !os.IsNotExist(err) {
		t.Errorf("an index was written: %v", err)
	}
	if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
		t.Errorf("the sync committed %s", now)
	}
}

// A plan origin's last commit holds past what the sync reads of it stops the
// sync before any index, the mend naming the file and the commit that must
// shrink it, made and pushed by hand, and no object to look for.
func TestASyncOverAPlanPastItsBoundNamesTheFileToShrink(t *testing.T) {
	dir, seed, remote := indexSyncStudio(t)
	write(t, filepath.Join(seed, "tracks", "plan.toml"), strings.Repeat("x", studioindex.MaxSynced+1))
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "a long plan")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	out, warned, err := trySync(t, false)
	if err == nil || !strings.Contains(err.Error(), "the file tracks/plan.toml is larger there than the 1048576 bytes the sync reads of it") ||
		!strings.Contains(err.Error(), "must be made by hand and pushed to origin") || strings.Contains(err.Error(), "fsck") {
		t.Fatalf("a sync over a plan past its bound: %v\n%s%s", err, out, warned)
	}
	if _, err := os.Lstat(filepath.Join(dir, "tracks", "index.md")); !os.IsNotExist(err) {
		t.Errorf("an index was written: %v", err)
	}
	if now, origin := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main"); now != origin {
		t.Errorf("the sync committed %s over origin's %s", now, origin)
	}
}

// A folder the next sync would read back from the last synced commit, past
// what that read takes, is refused before anything is staged, as a problem
// of its own kind naming the folder and the bound: nothing is committed or
// pushed.
func TestTheSyncRefusesAFolderNoLaterSyncCouldReadBack(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	for i := range vcs.MaxFolderEntries + 1 {
		if err := os.WriteFile(filepath.Join(dir, "blueprints", strconv.Itoa(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")
	out, warned, err := trySync(t, true)
	var report struct {
		Refused []studioindex.Problem `json:"refused"`
	}
	if err == nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Refused) != 1 {
		t.Fatalf("a sync over a folder past the bound: %v\n%s%s", err, out, warned)
	}
	if p := report.Refused[0]; p.Kind != studioindex.TooManyEntries || p.File != "blueprints" || !strings.Contains(p.Text, "more than 65536 entries") {
		t.Errorf("refused %+v", p)
	}
	if staged := testutil.GitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("the sync staged:\n%s", staged)
	}
	if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
		t.Errorf("the sync committed %s", now)
	}
	if now := testutil.GitOut(t, remote, "rev-parse", "main"); now != pushed {
		t.Errorf("the sync pushed %s", now)
	}
}

// A file both sides changed whose name holds a space and a character that
// draws nothing is settled whole: the sync's line names it written out, and
// its JSON keeps it whole.
func TestTheSyncsConflictLineWritesTheNameOut(t *testing.T) {
	dir, seed, _ := indexSyncStudio(t)
	name := "blueprints/notes " + string(rune(0x200b)) + ".md"
	clash := func(round string) {
		t.Helper()
		testutil.Git(t, seed, "pull", "-q", "--ff-only", "origin", "main")
		write(t, filepath.Join(seed, name), "origin's "+round+"\n")
		testutil.Git(t, seed, "add", "-A")
		testutil.Git(t, seed, "commit", "-q", "-m", "origin's "+round)
		testutil.Git(t, seed, "push", "-q", "origin", "main")
		write(t, filepath.Join(dir, name), "this machine's "+round+"\n")
		testutil.Git(t, dir, "add", "-A")
		testutil.Git(t, dir, "commit", "-q", "-m", "this machine's "+round)
	}
	clash("first")
	shown := "blueprints/notes " + `\` + "u{200b}.md"
	if out, _ := runSync(t, false); !strings.Contains(out, "kept local "+shown+", remote saved as "+shown+".remote\n") {
		t.Errorf("the sync's conflict line:\n%s", out)
	}
	if got, err := os.ReadFile(filepath.Join(dir, name+".remote")); err != nil || string(got) != "origin's first\n" {
		t.Errorf("origin's copy: %q, %v", got, err)
	}
	clash("second")
	out, _ := runSync(t, true)
	var report struct {
		Conflicts []string `json:"conflicts"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil || !slices.Equal(report.Conflicts, []string{name}) {
		t.Errorf("the JSON's conflicts: %q, %v\n%s", report.Conflicts, err, out)
	}
}

// A decision committed here whose push never landed is not synced: the next
// sync takes its rename. Once pushed, its new ID is final.
func TestASyncTakesTheRenameOfADecisionWhosePushNeverLanded(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	first := syncIndexEntries[0]
	decisions := filepath.Join(dir, first.folder)
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(decisions, first.file), first.text)
	if out, warned := runSync(t, false); !strings.Contains(out, "1 commit(s) not yet pushed") || !strings.Contains(warned, "push failed") {
		t.Fatalf("a sync whose push failed:\n%s%s", out, warned)
	}
	renamed := "2026-01-02-example-renamed-choice.md"
	if err := os.Rename(filepath.Join(decisions, first.file), filepath.Join(decisions, renamed)); err != nil {
		t.Fatal(err)
	}
	if out, _ := runSync(t, false); !strings.Contains(out, "committed local changes") {
		t.Errorf("the rename of a decision never pushed:\n%s", out)
	}
	if err := os.Rename(remote+".gone", remote); err != nil {
		t.Fatal(err)
	}
	runSync(t, false)
	if files := testutil.GitOut(t, remote, "ls-tree", "--name-only", "main", first.folder+"/"); !strings.Contains(files, renamed) || strings.Contains(files, first.file) {
		t.Errorf("origin's decisions:\n%s", files)
	}
	if err := os.Rename(filepath.Join(decisions, renamed), filepath.Join(decisions, "2026-01-02-example-third-name.md")); err != nil {
		t.Fatal(err)
	}
	if out, warned, err := trySync(t, false); err == nil || !strings.Contains(out, "refused "+first.folder+"/"+renamed+": the last synced commit holds the decision") {
		t.Errorf("the rename of a decision origin holds: %v\n%s%s", err, out, warned)
	}
}

// Two decisions sharing a short name, one origin's and one whose push lost
// to it, are refused, the mend naming the one origin does not hold, and the
// sync goes through once that one is renamed.
func TestASharedShortNameIsMendedByRenamingTheDecisionOriginLacks(t *testing.T) {
	dir, seed, remote := indexSyncStudio(t)
	const text = "---\nlayer: handbook\nstatus: intact\n---\n# Choice\n"
	folder := "blueprints/decisions"
	mine, theirs := "2026-01-03-example-choice", "2026-01-02-example-choice"
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, folder, mine+".md"), text)
	runSync(t, false)
	if err := os.Rename(remote+".gone", remote); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(seed, folder, theirs+".md"), text)
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "theirs")
	testutil.Git(t, seed, "push", "-q", "origin", "main")

	out, warned, err := trySync(t, true)
	var report struct {
		Refused []studioindex.Problem `json:"refused"`
	}
	if err == nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Refused) != 2 {
		t.Fatalf("two decisions sharing a short name: %v\n%s%s", err, out, warned)
	}
	mends := map[string]string{}
	for _, p := range report.Refused {
		if p.Kind != studioindex.NameTaken {
			t.Errorf("refused %+v", p)
		}
		mends[p.File] = p.Mend
	}
	if !strings.Contains(mends[folder+"/"+theirs+".md"], strconv.Quote(mine)) || !strings.Contains(mends[folder+"/"+mine+".md"], "not synced yet") {
		t.Errorf("the mends: %q", mends)
	}

	if err := os.Rename(filepath.Join(dir, folder, mine+".md"), filepath.Join(dir, folder, "2026-01-03-example-other-choice.md")); err != nil {
		t.Fatal(err)
	}
	if out, warned := runSync(t, false); !strings.Contains(out, "pushed") {
		t.Errorf("the sync after the rename:\n%s%s", out, warned)
	}
	if files := testutil.GitOut(t, remote, "ls-tree", "--name-only", "main", folder+"/"); !strings.Contains(files, theirs+".md") || !strings.Contains(files, "2026-01-03-example-other-choice.md") || strings.Contains(files, mine+".md") {
		t.Errorf("origin's decisions:\n%s", files)
	}
}

// gitStops runs git in dir as a person would, on no config but the
// repository's own, for a command that stops partway and fails.
func gitStops(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_EDITOR=true")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("git %v went through, and was to stop on a conflict:\n%s", args, out)
	}
}

// The sync refuses to start its pull over a merge, a rebase, a cherry-pick,
// or a revert left half done in the studio, a sequence of cherry-picks whose
// conflict was committed by hand, a bisect, or a conflict a stash pop left in
// the index with no other mark, naming it and how to finish or abort it, and
// changes nothing: no fetch, no commit, the operation and the files as they
// were. Aborted as it says, the next sync goes through.
func TestTheSyncRefusesToStartOverAnOperationLeftHalfDone(t *testing.T) {
	plan := filepath.Join("blueprints", "plan.md")
	stops := func(args ...string) func(*testing.T, string) {
		return func(t *testing.T, dir string) { gitStops(t, dir, args...) }
	}
	for _, tc := range []struct {
		name, what string
		start      func(t *testing.T, dir string)
		abort      []string
	}{
		{"merge", "a merge", stops("merge", "-q", "origin/main"), []string{"merge", "--abort"}},
		{"rebase", "a rebase", stops("rebase", "-q", "origin/main"), []string{"rebase", "--abort"}},
		{"cherry-pick", "a cherry-pick", stops("cherry-pick", "origin/main"), []string{"cherry-pick", "--abort"}},
		{"revert", "a revert", stops("revert", "--no-edit", "HEAD~1"), []string{"revert", "--abort"}},
		{"cherry-pick sequence", "a cherry-pick or revert sequence", func(t *testing.T, dir string) {
			// Two picks, the first stopped on a conflict, resolved, and
			// committed by hand, not by --continue.
			testutil.Git(t, dir, "checkout", "-q", "-b", "side", "HEAD~2")
			write(t, filepath.Join(dir, plan), "the side's plan\n")
			write(t, filepath.Join(dir, "blueprints", "side.md"), "side\n")
			testutil.Git(t, dir, "add", "-A")
			testutil.Git(t, dir, "commit", "-q", "-m", "the side's plan")
			write(t, filepath.Join(dir, "blueprints", "side.md"), "side, later\n")
			testutil.Git(t, dir, "commit", "-q", "-am", "the side, later")
			testutil.Git(t, dir, "checkout", "-q", "main")
			gitStops(t, dir, "cherry-pick", "side~1", "side")
			write(t, filepath.Join(dir, plan), "resolved by hand\n")
			testutil.Git(t, dir, "add", "-A")
			testutil.Git(t, dir, "commit", "-q", "-m", "resolved by hand")
		}, []string{"cherry-pick", "--abort"}},
		{"bisect", "a bisect", func(t *testing.T, dir string) { testutil.Git(t, dir, "bisect", "start") }, []string{"bisect", "reset"}},
		{"stash pop", "a conflict", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, plan), "a stashed plan\n")
			testutil.Git(t, dir, "stash", "-q")
			write(t, filepath.Join(dir, plan), "this machine's third plan\n")
			testutil.Git(t, dir, "commit", "-q", "-am", "this machine's third")
			gitStops(t, dir, "stash", "pop")
		}, []string{"reset", "--merge"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, seed, remote := indexSyncStudio(t)
			write(t, filepath.Join(seed, plan), "origin's plan\n")
			testutil.Git(t, seed, "add", "-A")
			testutil.Git(t, seed, "commit", "-q", "-m", "origin's")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
			write(t, filepath.Join(dir, plan), "this machine's plan\n")
			testutil.Git(t, dir, "add", "-A")
			testutil.Git(t, dir, "commit", "-q", "-m", "this machine's")
			write(t, filepath.Join(dir, plan), "this machine's second plan\n")
			testutil.Git(t, dir, "commit", "-q", "-am", "this machine's second")
			testutil.Git(t, dir, "fetch", "-q", "origin")
			tc.start(t, dir)

			// Origin moves on, so that a fetch would show.
			write(t, filepath.Join(seed, "blueprints", "later.md"), "later\n")
			testutil.Git(t, seed, "add", "-A")
			testutil.Git(t, seed, "commit", "-q", "-m", "later")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
			state := func() string {
				return strings.Join([]string{
					testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, dir, "rev-parse", "refs/remotes/origin/main"),
					testutil.GitOut(t, dir, "status", "--porcelain"), testutil.GitOut(t, dir, "ls-files", "--stage"),
				}, "\n")
			}
			before := state()
			planned, err := os.ReadFile(filepath.Join(dir, plan))
			if err != nil {
				t.Fatal(err)
			}
			pushed := testutil.GitOut(t, remote, "rev-parse", "main")

			out, warned, err := trySync(t, false)
			if err == nil || !strings.Contains(err.Error(), tc.what+" in progress") || !strings.Contains(err.Error(), "`git "+strings.Join(tc.abort, " ")+"`") || !strings.Contains(err.Error(), "Nothing was pulled, written, committed, or pushed") {
				t.Fatalf("a sync over %s left half done: %v\n%s%s", tc.what, err, out, warned)
			}
			if after := state(); after != before {
				t.Errorf("the refused sync changed the studio:\n%s\nwas:\n%s", after, before)
			}
			if now, err := os.ReadFile(filepath.Join(dir, plan)); err != nil || string(now) != string(planned) {
				t.Errorf("the plan after the refused sync: %q, %v; was %q", now, err, planned)
			}
			if now := testutil.GitOut(t, remote, "rev-parse", "main"); now != pushed {
				t.Errorf("the refused sync pushed %s", now)
			}

			testutil.Git(t, dir, tc.abort...)
			if out, _ := runSync(t, false); !strings.Contains(out, "pulled changes from origin") {
				t.Errorf("the sync once %s was aborted:\n%s", tc.what, out)
			}
		})
	}
}

// A file a check judges added, removed, or changed between the sync's check
// and its staging, each decision and the decisions' index, each track's
// track.md, the plan, the ended list, the board, the handbook, and one put in
// the criteria's old folder among them, is refused, each named once, written
// out, a decision both its folder's check and the size limits judged among
// them: the staging undone, nothing committed or pushed, the change left in
// the work tree. A file outside the files the sync checks, one beside a
// one-file handbook among them, is committed as before.
func TestTheSyncRefusesADecisionWrittenBetweenItsCheckAndItsCommit(t *testing.T) {
	folder := "blueprints/decisions"
	second := folder + "/2026-01-03-example-second-choice.md"
	const (
		text     = "---\nlayer: handbook\nstatus: intact\n---\n# Second choice\n"
		handbook = "blueprints/domain/layers/handbook.md"
		criteria = "blueprints/criteria/tiers.md"
	)
	for _, tc := range []struct {
		name, file string
		change     func(dir string)
		says       string
	}{
		{"a decision added", folder + "/2026-01-04-example-added-choice.md", func(dir string) {
			write(t, filepath.Join(dir, folder, "2026-01-04-example-added-choice.md"), text)
		}, "added"},
		{"a decision removed", second, func(dir string) {
			if err := os.Remove(filepath.Join(dir, second)); err != nil {
				t.Fatal(err)
			}
		}, "removed"},
		{"a decision changed", second, func(dir string) {
			write(t, filepath.Join(dir, second), text+"\nA line written after the check.\n")
		}, "changed"},
		{"the index changed", folder + "/index.md", func(dir string) {
			write(t, filepath.Join(dir, folder, "index.md"), "edited by hand\n")
		}, "changed"},
		{"a track added", "tracks/added/track.md", func(dir string) {
			write(t, filepath.Join(dir, "tracks/added/track.md"), "---\ntitle: Added\nstatus: exploratory\nowner: person\ncreated: 2026-01-04\n---\n")
			write(t, filepath.Join(dir, "tracks/plan.toml"), stagePlan("[explorations]\ntracks = [\"added\"]\n"))
		}, "added"},
		{"the plan changed", "tracks/plan.toml", func(dir string) {
			write(t, filepath.Join(dir, "tracks/plan.toml"), strings.Replace(stagePlan(""), "People can run a ticket", "Doing", 1))
		}, "changed"},
		{"the ended list added", "tracks/ended.toml", func(dir string) {
			write(t, filepath.Join(dir, "tracks/ended.toml"), "")
		}, "added"},
		{"the board changed", "tracks/plan.md", func(dir string) {
			write(t, filepath.Join(dir, "tracks/plan.md"), "edited by hand\n")
		}, "changed"},
		{"the handbook changed", handbook, func(dir string) {
			write(t, filepath.Join(dir, handbook), "- **One** (`one`).\n- **Two** (`two`).\n")
		}, "changed"},
		{"a file put in the criteria's old folder", criteria, func(dir string) {
			write(t, filepath.Join(dir, criteria), "# Tiers\n")
		}, "added"},
		{"a file beside the handbook", "blueprints/domain/layers/other.md", func(dir string) {
			write(t, filepath.Join(dir, "blueprints/domain/layers/other.md"), "written after the check\n")
		}, ""},
		{"a file outside the folders checked", "blueprints/plan.md", func(dir string) {
			write(t, filepath.Join(dir, "blueprints", "plan.md"), "written after the check\n")
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, remote := indexSyncStudio(t)
			for _, entry := range syncIndexEntries {
				writeEntry(t, dir, entry)
			}
			write(t, filepath.Join(dir, handbook), "- **One** (`one`).\n")
			runSync(t, false)
			head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")
			write(t, filepath.Join(dir, second), text)
			afterCheck = func() { tc.change(dir) }
			t.Cleanup(func() { afterCheck = func() {} })
			out, warned, err := trySync(t, false)
			afterCheck = func() {}

			if tc.says == "" {
				if err != nil {
					t.Fatalf("a change outside the files checked: %v\n%s%s", err, out, warned)
				}
				if got := testutil.GitOut(t, dir, "show", "HEAD:"+tc.file); got != "written after the check" {
					t.Errorf("%s committed: %q", tc.file, got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "the studio changed while the sync ran") || !strings.Contains(err.Error(), "any commit the pull made stays, unpushed") || !strings.Contains(err.Error(), "run `saasy studio sync` again") ||
				!strings.Contains(out, "refused "+tc.file+": it was "+tc.says+" since the check") {
				t.Fatalf("a change between the check and the commit: %v\n%s%s", err, out, warned)
			}
			// A decision new since the last sync is judged by its folder's
			// check and by the size limits, and named once all the same.
			if n := strings.Count(out, "refused "+tc.file+":"); n != 1 {
				t.Errorf("%s is named %d times:\n%s", tc.file, n, out)
			}
			if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
				t.Errorf("the refused sync committed %s", now)
			}
			if now := testutil.GitOut(t, remote, "rev-parse", "main"); now != pushed {
				t.Errorf("the refused sync pushed %s", now)
			}
			if staged := testutil.GitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
				t.Errorf("the refused sync left staged:\n%s", staged)
			}
			// The next sync checks the studio as it stands, and commits it, but
			// where what was written is what its check refuses.
			if tc.file == criteria {
				if refused := refusedBy(t, "the sync after it"); len(refused) != 1 || refused[0].Kind != studioindex.OldPlace {
					t.Errorf("the sync after it refused %v", refused)
				}
				if err := os.RemoveAll(filepath.Join(dir, filepath.Dir(criteria))); err != nil {
					t.Fatal(err)
				}
			}
			runSync(t, false)
			if left := testutil.GitOut(t, dir, "status", "--porcelain"); left != "" {
				t.Errorf("the next sync left the studio uncommitted:\n%s", left)
			}
		})
	}
}

// A file git stages otherwise than it stands, as the check read it, is
// refused once staged, the refusal naming what does so and is to be
// removed: a rule of the studio's .gitattributes that changes its bytes, or
// an ignore rule that leaves it out. Without the rule, the sync goes
// through.
func TestTheSyncNamesTheRuleThatStagesAFileOtherwiseThanItStands(t *testing.T) {
	second := "blueprints/decisions/2026-01-03-example-second-choice.md"
	const text = "---\nlayer: handbook\nstatus: intact\n---\n# Second choice\n"
	for _, tc := range []struct {
		name, rules, rule, text, says string
	}{
		{"a .gitattributes rule", ".gitattributes", "*.md text\n", strings.ReplaceAll(text, "\n", "\r\n"), "a rule of the studio's .gitattributes changes them"},
		{"a .gitignore rule", ".gitignore", "2026-01-03-example-second-choice.md\n", text, "an ignore rule is over it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, remote := indexSyncStudio(t)
			writeEntry(t, dir, syncIndexEntries[0])
			runSync(t, false)
			head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")
			write(t, filepath.Join(dir, tc.rules), tc.rule)
			write(t, filepath.Join(dir, second), tc.text)
			out, warned, err := trySync(t, false)
			if err == nil || !strings.Contains(out, "refused "+second+": git stages it otherwise than it stands") || !strings.Contains(out, tc.says) || !strings.Contains(out, "remove the rule") {
				t.Fatalf("a file git stages otherwise: %v\n%s%s", err, out, warned)
			}
			if testutil.GitOut(t, dir, "rev-parse", "HEAD") != head || testutil.GitOut(t, remote, "rev-parse", "main") != pushed {
				t.Errorf("the refused sync committed or pushed")
			}
			if err := os.Remove(filepath.Join(dir, tc.rules)); err != nil {
				t.Fatal(err)
			}
			runSync(t, false)
			if got := testutil.GitOut(t, remote, "show", "main:"+second); !strings.Contains(got, "Second choice") {
				t.Errorf("the decision pushed: %q", got)
			}
		})
	}
}

// A sync of tracks that break their formats, and of a handbook that keeps the
// rules' old heading, stops as one of broken decisions does: each problem
// named with its file and its mend, every name written out, no index written,
// nothing committed or pushed, exit 1, the closing message counting them and
// naming no folder alone. Mended, the next sync goes through.
func TestSyncRefusesTracksAndAHandbookThatBreakTheirFormats(t *testing.T) {
	for _, jsonOut := range []bool{false, true} {
		t.Run(map[bool]string{false: "text", true: "json"}[jsonOut], func(t *testing.T) {
			dir, _, remote := indexSyncStudio(t)
			for _, entry := range syncIndexEntries {
				writeEntry(t, dir, entry)
			}
			pushed := testutil.GitOut(t, remote, "rev-parse", "main")
			odd := "tracks/odd" + string(rune(0x2800)) + "name/track.md"
			broken := map[string]string{
				"tracks/second/track.md":               "---\ntitle: Second\nstatus: staged\nowner: person\ncreated: 2026-01-02\nrank: 1\n---\n",
				odd:                                    "---\ntitle: Odd\n---\n",
				"tracks/ended.toml":                    "[[track]]\nid = \"gone\"\ntitle = \"Gone\"\nhow = \"paused\"\ndate = 2026-01-05\n",
				"blueprints/domain/layers/handbook.md": "## Rules\n\n- **One** (`one`). A rule.\n",
			}
			for file, text := range broken {
				write(t, filepath.Join(dir, file), text)
			}
			if err := os.Symlink("first", filepath.Join(dir, "tracks/linked")); err != nil {
				t.Fatal(err)
			}
			want := map[string]studioindex.Kind{
				"tracks/second/track.md": studioindex.UnknownField, odd: studioindex.UnprintableName, "tracks/ended.toml": studioindex.UnknownValue,
				"tracks/linked": studioindex.Link, "blueprints/domain/layers/handbook.md": studioindex.OldPlace,
			}

			out, warned, err := trySync(t, jsonOut)
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("the studio breaks saasy's formats in %d place(s), so no index was written, and nothing was committed or pushed", len(want))) || strings.Contains(err.Error(), "decisions") {
				t.Fatalf("a sync of broken tracks and handbook: %v\n%s%s", err, out, warned)
			}
			if status := cli.Fail(&cli.Output{Stdout: io.Discard, Stderr: io.Discard}, err); status != 1 {
				t.Errorf("exit status %d", status)
			}
			if strings.ContainsRune(out, 0x2800) || strings.ContainsRune(warned, 0x2800) {
				t.Errorf("a name was said raw:\n%s%s", out, warned)
			}
			if jsonOut {
				var report struct {
					Refused []studioindex.Problem `json:"refused"`
				}
				if err := json.Unmarshal([]byte(out), &report); err != nil {
					t.Fatalf("--json: %v\n%s", err, out)
				}
				got := map[string]studioindex.Kind{}
				for _, p := range report.Refused {
					got[p.File] = p.Kind
				}
				if !maps.Equal(got, want) {
					t.Errorf("refused %v; want %v", got, want)
				}
			} else {
				for file := range want {
					if !strings.Contains(out, "refused "+cli.WrittenOut(file)+": ") {
						t.Errorf("%s was not named:\n%s", cli.WrittenOut(file), out)
					}
				}
			}
			if testutil.GitOut(t, dir, "rev-parse", "HEAD") != pushed || testutil.GitOut(t, remote, "rev-parse", "main") != pushed {
				t.Error("the refused sync committed or pushed")
			}
			for _, entry := range syncIndexEntries {
				if _, err := os.Lstat(filepath.Join(dir, entry.folder, "index.md")); !os.IsNotExist(err) {
					t.Errorf("the refused sync wrote %s's index: %v", entry.folder, err)
				}
			}

			for _, file := range append(slices.Collect(maps.Keys(broken)), "tracks/linked") {
				// A track goes with its folder.
				if err := os.RemoveAll(filepath.Join(dir, strings.TrimSuffix(file, "/track.md"))); err != nil {
					t.Fatal(err)
				}
			}
			if out, warned := runSync(t, jsonOut); warned != "" || testutil.GitOut(t, remote, "rev-parse", "main") == pushed {
				t.Errorf("the mended sync:\n%s%s", out, warned)
			}
		})
	}
}

// A sync of a studio that keeps a file in the criteria's old folder, or the
// rules' old heading in its handbook, in one file or in parts, is refused, with
// no index written and nothing committed or pushed, whether the last synced
// commit holds the old place or not; one that keeps both is told both at once.
func TestTheSyncRefusesAStudioThatKeepsAnOldPlace(t *testing.T) {
	const (
		criteria = "blueprints/criteria"
		handbook = "blueprints/domain/layers/handbook.md"
		part     = "blueprints/domain/layers/handbook/work.md"
		ruled    = "# Handbook\n\n## Rules\n\n- **One** (`one`). A rule.\n"
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		// want is the file of each refusal.
		want []string
	}{
		{"the criteria", map[string]string{criteria + "/marks/levels.md": "# Levels\n"}, []string{criteria}},
		{"a handbook of one file", map[string]string{handbook: ruled}, []string{handbook}},
		{"a handbook in parts", map[string]string{part: ruled, "blueprints/domain/layers/handbook/index.md": "# Handbook\n"}, []string{part}},
		{"both", map[string]string{criteria + "/tiers.md": "# Tiers\n", handbook: ruled}, []string{criteria, handbook}},
	} {
		for _, held := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: ", new", true: ", as synced"}[held], func(t *testing.T) {
				dir, seed, remote := indexSyncStudio(t)
				in := map[bool]string{false: dir, true: seed}[held]
				for file, text := range tc.files {
					write(t, filepath.Join(in, file), text)
				}
				if held {
					pushFromSeed(t, seed)
				}
				for _, entry := range syncIndexEntries {
					writeEntry(t, dir, entry)
				}
				pushed := testutil.GitOut(t, remote, "rev-parse", "main")
				var got []string
				for _, p := range refusedBy(t, tc.name) {
					got = append(got, p.File)
					if p.Kind != studioindex.OldPlace || p.Mend == "" {
						t.Errorf("refused %v, of kind %s", p, p.Kind)
					}
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("refused %q, want %q", got, tc.want)
				}
				// What the pull brought is all that HEAD moved by.
				unmoved(t, dir, remote, pushed, pushed)
				for _, entry := range syncIndexEntries {
					if _, err := os.Lstat(filepath.Join(dir, entry.folder, "index.md")); !os.IsNotExist(err) {
						t.Errorf("the refused sync wrote %s's index: %v", entry.folder, err)
					}
				}
			})
		}
	}
}

// A studio that has moved its criteria and its rules is refused nothing for the
// old places, and neither is one with no handbook, one whose old folder of the
// criteria holds no file, or one with neither rules nor criteria. The items of
// a handbook's lists are held to no form, and a handbook with no heading for
// rules is warned of nothing.
func TestTheSyncTakesAStudioWithNoOldPlace(t *testing.T) {
	const handbook = "blueprints/domain/layers/handbook.md"
	items := "# Handbook\n\n- **One** (`one`). An ID.\n- **Again** (`one`). Twice.\n- **Two**. None.\n- **Tight**(`tight`). x\n- **Ours** (`saasy-steps`). x\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"moved", map[string]string{"criteria/tiers.md": "# Tiers\n", "criteria/reader-shadows.toml": "", handbook: items,
			config.StudioRulesFile: "# Rules\n\n## Rules\n\n- **One** (`one`). A rule.\n", config.StudioRuleRolesFile: "[[rule]]\nid = \"one\"\nroles = [\"inspector\"]\n"}},
		{"no handbook", map[string]string{"criteria/tiers.md": "# Tiers\n"}},
		{"neither rules nor criteria", map[string]string{handbook: items}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, remote := indexSyncStudio(t)
			withCharter(t, "", nil)
			for file, text := range tc.files {
				write(t, filepath.Join(dir, file), text)
			}
			// What a move that left its folders behind leaves.
			if err := os.MkdirAll(filepath.Join(dir, config.StudioOldCriteriaDir, "marks"), 0o755); err != nil {
				t.Fatal(err)
			}
			if out, warned := runSync(t, false); warned != "" {
				t.Errorf("the sync warns:\n%s%s", out, warned)
			}
			for file, text := range tc.files {
				if got := testutil.GitOut(t, remote, "show", "main:"+file); got != strings.TrimSpace(text) {
					t.Errorf("origin holds %s as %q", file, got)
				}
			}
		})
	}
}

// A rule of the project's that takes an ID a rule of saasy's own has or once
// had, as this binary holds them, refuses the sync at its line, one that opens
// with no prefix of saasy's among them, and the rules in force stay those of
// the commit kept before.
func TestTheSyncRefusesARuleThatTakesAnIDOfSaasysOwn(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	writeRules(t, dir, studioRule{"plain", "In force.", forArchitect})
	runSync(t, false)
	pushed := testutil.GitOut(t, remote, "rev-parse", "main")
	for _, id := range []string{"what-it-reverses", "the-codes-way", "saasy-the-codes-way"} {
		writeRules(t, dir, studioRule{"plain", "Plain.", forArchitect}, studioRule{id, "Taken.", forArchitect})
		refused := refusedBy(t, id)
		if len(refused) != 1 || refused[0].Kind != studioindex.NameTaken || refused[0].File != config.StudioRulesFile {
			t.Fatalf("%s: refused %v", id, refused)
		}
		testutil.SaysEach(t, id, refused[0].Text, "line 4:", strconv.Quote(id))
		unmoved(t, dir, remote, pushed, pushed)
	}
	if kept := keptAt(t, dir); kept != pushed {
		t.Errorf("a refused sync moved the commit kept from %s to %s", pushed, kept)
	}
}

// A track's ID is final once synced: a sync refuses a track's folder
// origin's last commit holds that the folder lost with no ended entry, and
// an ended entry origin holds that the list lost, the tracks' folder removed
// whole among them. A track ended as its format says, its entry written and
// its folder warned of until it is deleted, goes through.
func TestSyncRefusesATrackOrAnEndedRowOriginsLastCommitHolds(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	for _, entry := range syncIndexEntries {
		writeEntry(t, dir, entry)
	}
	tracks := filepath.Join(dir, "tracks")
	second := "---\ntitle: Second\nstatus: roadmapped\nowner: person\ncreated: 2026-01-02\n---\n"
	write(t, filepath.Join(tracks, "second/track.md"), second)
	write(t, filepath.Join(tracks, "plan.toml"), stagePlan("[roadmap]\ntracks = [\"second\"]\n"))
	runSync(t, false)
	refused := func(when string, want map[string]studioindex.Kind) {
		t.Helper()
		out, warned, err := trySync(t, true)
		var report struct {
			Refused []studioindex.Problem `json:"refused"`
		}
		if err == nil || json.Unmarshal([]byte(out), &report) != nil {
			t.Fatalf("%s: %v\n%s%s", when, err, out, warned)
		}
		got := map[string]studioindex.Kind{}
		for _, p := range report.Refused {
			got[p.File] = p.Kind
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s: refused %v; want %v", when, got, want)
		}
	}

	if err := os.RemoveAll(filepath.Join(tracks, "second")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tracks, "plan.toml"), stagePlan(""))
	refused("a folder gone with no ended entry", map[string]studioindex.Kind{"tracks/second/track.md": studioindex.Removed})

	write(t, filepath.Join(tracks, "second/track.md"), strings.Replace(second, "roadmapped", "dropped", 1))
	write(t, filepath.Join(tracks, "ended.toml"), "[[track]]\nid = \"second\"\ntitle = \"Second\"\nhow = \"dropped\"\ndate = 2026-01-05\nnote = \"too early\"\n")
	if _, warned := runSync(t, false); !strings.Contains(warned, `"tracks/second/track.md": it is dropped, and its entry is in the ended list: the folder waits for its deletion`) {
		t.Errorf("a dropped track's folder with its entry: %s", warned)
	}
	if err := os.RemoveAll(filepath.Join(tracks, "second")); err != nil {
		t.Fatal(err)
	}
	if out, warned := runSync(t, false); warned != "" || !strings.Contains(out, "committed local changes") {
		t.Errorf("the dropped track's folder deleted: %s%s", out, warned)
	}

	write(t, filepath.Join(tracks, "ended.toml"), "")
	refused("an ended entry gone", map[string]studioindex.Kind{"tracks/ended.toml": studioindex.Removed})
	if err := os.RemoveAll(tracks); err != nil {
		t.Fatal(err)
	}
	refused("the tracks' folder removed whole", map[string]studioindex.Kind{"tracks/first/track.md": studioindex.Removed, "tracks/ended.toml": studioindex.Removed})
}

// The sync's report names each track whose place in the plan moved since
// origin's last commit, as output and never as a warning: none where that
// commit holds no plan, or holds this one.
func TestSyncNamesEachTrackWhosePlaceInThePlanMoved(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	for _, entry := range syncIndexEntries {
		writeEntry(t, dir, entry)
	}
	tracks := filepath.Join(dir, "tracks")
	write(t, filepath.Join(tracks, "second/track.md"), "---\ntitle: Second\nstatus: roadmapped\nowner: person\ncreated: 2026-01-02\n---\n")
	write(t, filepath.Join(tracks, "plan.toml"), stagePlan("[roadmap]\ntracks = [\"second\"]\n"))
	if out, warned := runSync(t, false); warned != "" || strings.Contains(out, "placed") || strings.Contains(out, "moved") {
		t.Errorf("a plan origin did not hold: %s%s", out, warned)
	}
	write(t, filepath.Join(tracks, "second/track.md"), "---\ntitle: Second\nstatus: staged\nowner: person\ncreated: 2026-01-02\n---\n")
	write(t, filepath.Join(tracks, "plan.toml"), strings.Replace(stagePlan(""), `["first"]`, `["second", "first"]`, 1))
	if out, warned := runSync(t, false); warned != "" || !strings.Contains(out, "moved second from Roadmap to People can run a ticket\n") || strings.Count(out, "moved") != 1 {
		t.Errorf("a track moved: %s%s", out, warned)
	}
	if out, warned := runSync(t, true); warned != "" || !strings.Contains(out, `"moved": []`) {
		t.Errorf("a plan origin holds: %s%s", out, warned)
	}
}

// The skills' install warning writes out each folder and file it names, a
// character that draws nothing never raw.
func TestTheSkillsWarningWritesEachNameOut(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	write(t, filepath.Join(dir, config.StudioSkillsDir, config.RoleArchitect, "bad\x1bskill", "SKILL.md"), "no front matter\n")
	pushFromSeed(t, dir)
	_, warned := runSync(t, false)
	if !strings.Contains(warned, "the Architect's skills were not installed") || strings.ContainsRune(warned, 0x1b) || !strings.Contains(warned, `bad\u{001b}skill`) {
		t.Errorf("the skills' warning: %q", warned)
	}
}

// The sync installs the studio's subagents into the workspace's agents
// folder. A refused one, for a field, for two of one name, or for a name a
// file saasy did not write holds there, is a warning and never the sync's
// failure, each name in it written out, in text and in --json: the sync
// commits and pushes, every definition saasy installed is taken out and no
// other file, and the refusal is recorded.
func TestARefusedSubagentIsAWarningOfTheSync(t *testing.T) {
	reader := "---\nname: reader\ndescription: Reads what a brief names\ntools: [Read]\n---\nRead.\n"
	for _, c := range []struct{ row, file, text, want string }{
		{"a refused field", "hooked.md", "---\nname: hooked\ndescription: Hooks\nhooks: x\n---\n", `front matter key "hooks" is not allowed`},
		{"two of one name", "another.md", reader, `two definitions are named "reader"`},
		{"a name held by a file saasy did not write", "mine.md", "---\nname: mine\ndescription: Mine\n---\n", "mine.md is already there and saasy did not write it"},
		{"a name written out", "bad\x1bname.md", reader, `bad\u{001b}name.md`},
	} {
		t.Run(c.row, func(t *testing.T) {
			dir, _, remote := indexSyncStudio(t)
			root, err := config.Root()
			if err != nil {
				t.Fatal(err)
			}
			agents := config.Paths{Root: root}.WorkspaceAgents("town")
			write(t, filepath.Join(dir, config.StudioSubagentsDir, "reader.md"), reader)
			if out, warned := runSync(t, false); warned != "" || !strings.Contains(out, "subagents 1 subagent(s) in "+agents) {
				t.Fatalf("the sync that installs one:\n%s%s", out, warned)
			}
			write(t, filepath.Join(agents, "mine.md"), "my own\n")
			write(t, filepath.Join(dir, config.StudioSubagentsDir, c.file), c.text)
			out, warned := runSync(t, true)
			var report struct {
				Committed bool     `json:"committed"`
				Pushed    int      `json:"pushed"`
				Installed []string `json:"subagents_installed"`
				Removed   []string `json:"subagents_removed"`
				Warning   string   `json:"subagents_warning"`
			}
			if err := json.Unmarshal([]byte(out), &report); err != nil {
				t.Fatalf("--json: %v\n%s", err, out)
			}
			if !report.Committed || report.Pushed != 1 || testutil.GitOut(t, remote, "rev-parse", "main") != testutil.GitOut(t, dir, "rev-parse", "HEAD") {
				t.Errorf("the sync did not commit and push: %+v", report)
			}
			if len(report.Installed) != 0 || !slices.Equal(report.Removed, []string{"reader"}) || !strings.Contains(report.Warning, c.want) || strings.ContainsRune(report.Warning, 0x1b) {
				t.Errorf("the report: %+v", report)
			}
			if !strings.Contains(warned, "warning: "+report.Warning) || strings.ContainsRune(warned, 0x1b) {
				t.Errorf("the warning: %q", warned)
			}
			if got := entries(t, agents); !slices.Equal(got, []string{".saasy-installed.toml", "mine.md"}) {
				t.Errorf("the agents folder holds %v", got)
			}
			if raw, err := os.ReadFile(filepath.Join(agents, "mine.md")); err != nil || string(raw) != "my own\n" {
				t.Errorf("a file saasy did not write: %q, %v", raw, err)
			}
			if raw, _ := os.ReadFile(filepath.Join(agents, ".saasy-installed.toml")); !strings.Contains(string(raw), "refused = ") || strings.Contains(string(raw), "[[subagent]]") {
				t.Errorf("the manifest after the refusal:\n%s", raw)
			}
		})
	}
}

// entries lists a folder's names.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

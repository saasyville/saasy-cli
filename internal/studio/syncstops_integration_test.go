//go:build integration

package studio

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// paths are the test's config root's paths.
func paths(t *testing.T) config.Paths {
	t.Helper()
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	return config.Paths{Root: root}
}

// onDisk is each file under dir but its git folder, by its path, with its
// bytes.
func onDisk(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == ".git":
			return filepath.SkipDir
		case d.IsDir():
			return nil
		}
		raw, err := os.ReadFile(path)
		found[path] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// The report of a sync that goes through holds each move of the plan as its
// track, from, and to: a move within a stage, one between stages, a
// placement, from empty, and an unplacement, to empty; and warns of none.
func TestTheSyncsReportHoldsEachKindOfMoveAndWarnsOfNone(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	track := func(id, status string) {
		write(t, filepath.Join(dir, "tracks", id, "track.md"), "---\ntitle: Track "+id+"\nstatus: "+status+"\nowner: person\ncreated: 2026-01-02\n---\n")
	}
	plan := func(doing, next, roadmap string) {
		stage := func(title, tracks string) string {
			return "[[stage]]\ntitle = \"" + title + "\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [" + tracks + "]\n\n"
		}
		write(t, filepath.Join(dir, "tracks/plan.toml"), stage("Doing", doing)+stage("Next", next)+"[roadmap]\ntracks = ["+roadmap+"]\n")
	}
	for _, id := range []string{"aa", "bb", "cc"} {
		track(id, "staged")
	}
	track("dd", "roadmapped")
	plan(`"aa", "bb", "cc"`, "", `"dd"`)
	runSync(t, false)
	if err := os.RemoveAll(filepath.Join(dir, "tracks/dd")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "tracks/ended.toml"), "[[track]]\nid = \"dd\"\ntitle = \"Track dd\"\nhow = \"dropped\"\ndate = 2026-01-05\nnote = \"too early\"\n")
	track("ee", "roadmapped")
	plan(`"bb", "aa"`, `"cc"`, `"ee"`)
	out, warned := runSync(t, true)
	var report syncReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || warned != "" || len(report.Warned) != 0 || len(report.Warnings) != 0 {
		t.Fatalf("the sync: %+v, %v\n%s%s", report, err, out, warned)
	}
	if want := []studioindex.Move{{Track: "aa", From: "Doing", To: "Doing"}, {Track: "cc", From: "Doing", To: "Next"}, {Track: "ee", To: "Roadmap"}, {Track: "dd", From: "Roadmap"}}; !slices.Equal(report.Moved, want) {
		t.Errorf("moved %+v; want %+v", report.Moved, want)
	}
	var written struct {
		Moved []map[string]json.RawMessage `json:"moved"`
	}
	if err := json.Unmarshal([]byte(out), &written); err != nil {
		t.Fatal(err)
	}
	for _, m := range written.Moved {
		if got := slices.Sorted(maps.Keys(m)); !slices.Equal(got, []string{"from", "to", "track"}) {
			t.Errorf("a move holds %q:\n%s", got, out)
		}
	}
}

// The sync's commit is the actor's, its author and its committer both, at
// <actor>@<machine>: SAASY_ACTOR where it is set, and the system's user name
// where it is not.
func TestTheSyncsCommitIsTheActorsAsAuthorAndCommitter(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	me, err := user.Current()
	if err != nil || me.Username == "" {
		t.Fatalf("the system's user: %+v, %v", me, err)
	}
	for actor, want := range map[string]string{"example": "example", "": me.Username} {
		t.Setenv("SAASY_ACTOR", actor)
		dir, _, _ := indexSyncStudio(t)
		write(t, filepath.Join(dir, "blueprints/notes.md"), "a note\n")
		runSync(t, false)
		named := want + " <" + want + "@" + host + ">"
		if got := testutil.GitOut(t, dir, "log", "-1", "--format=%an <%ae>|%cn <%ce>"); got != named+"|"+named {
			t.Errorf("SAASY_ACTOR=%q: the sync's commit is by %q, want %q as its author and its committer", actor, got, named)
		}
	}
}

// The sync commits as the actor at the machine; it refuses a studio whose
// origin is not the config's studio remote before its pull, and a studio
// folder with no .git, naming saasy project add, writing nothing.
func TestTheSyncCommitsAsTheActorAndOpensTheConfigsStudioAlone(t *testing.T) {
	t.Setenv("SAASY_ACTOR", "chief")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	dir, seed, remote := indexSyncStudio(t)
	write(t, filepath.Join(dir, "blueprints/notes.md"), "a note\n")
	runSync(t, false)
	if got := testutil.GitOut(t, dir, "log", "-1", "--format=%an <%ae>"); got != "chief <chief@"+host+">" {
		t.Errorf("the sync's commit's author %q", got)
	}

	testutil.Git(t, seed, "pull", "-q", "--ff-only", "origin", "main")
	write(t, filepath.Join(seed, "blueprints/theirs.md"), "origin's\n")
	pushFromSeed(t, seed)
	p := paths(t)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other.git")
	cfg.Projects["town"] = config.Project{StudioRemote: other}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	if _, _, err := trySync(t, false); err == nil || !strings.Contains(err.Error(), "its origin is "+remote+", and this machine's config.toml names "+other) {
		t.Errorf("a studio of another origin: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "blueprints/theirs.md")); !os.IsNotExist(err) || testutil.GitOut(t, dir, "rev-parse", "HEAD") != head {
		t.Errorf("the refused sync pulled: %v", err)
	}

	if err := os.Rename(filepath.Join(dir, ".git"), filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	before := onDisk(t, dir)
	if _, _, err := trySync(t, false); err == nil || !strings.Contains(err.Error(), dir+" is not a git repository; the studio is set up by `saasy project add`") {
		t.Errorf("a studio with no .git: %v", err)
	}
	if after := onDisk(t, dir); !maps.Equal(after, before) {
		t.Errorf("the refused sync wrote in the studio: %d files, were %d", len(after), len(before))
	}
}

// The pull fast-forwards where origin is a commit ahead and nothing is
// committed here, HEAD then origin's of one parent; where both sides
// committed other files, it merges, a commit of two parents holding both, and
// keeps no .remote copy.
func TestThePullFastForwardsOrMergesOtherFilesWithNoCopy(t *testing.T) {
	dir, seed, remote := indexSyncStudio(t)
	write(t, filepath.Join(seed, "blueprints/first.md"), "origin's first\n")
	pushFromSeed(t, seed)
	runSync(t, false)
	head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	if parents := strings.Fields(testutil.GitOut(t, dir, "rev-list", "--parents", "-n", "1", "HEAD")); head != testutil.GitOut(t, remote, "rev-parse", "main") || len(parents) != 2 {
		t.Errorf("after a fast-forward, HEAD %s and its parents %v; origin's %s", head, parents[1:], testutil.GitOut(t, remote, "rev-parse", "main"))
	}

	write(t, filepath.Join(seed, "blueprints/theirs.md"), "origin's\n")
	pushFromSeed(t, seed)
	theirs := testutil.GitOut(t, remote, "rev-parse", "main")
	write(t, filepath.Join(dir, "blueprints/ours.md"), "this machine's\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "this machine's")
	ours := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	runSync(t, false)
	if parents := strings.Fields(testutil.GitOut(t, dir, "rev-list", "--parents", "-n", "1", "HEAD")); !slices.Equal(parents[1:], []string{ours, theirs}) {
		t.Errorf("the merge's parents %v; want %s and %s", parents[1:], ours, theirs)
	}
	if got := testutil.GitOut(t, dir, "ls-tree", "--name-only", "HEAD", "blueprints/"); got != "blueprints/first.md\nblueprints/index.md\nblueprints/ours.md\nblueprints/theirs.md" {
		t.Errorf("the merge holds:\n%s", got)
	}
	if copies, err := remoteFiles(dir); err != nil || len(copies) != 0 {
		t.Errorf("copies kept: %v, %v", copies, err)
	}
}

// A sync that cannot read saasy's own rules' IDs stops before it writes any
// index, saying what it could not read, that it stopped, and why, and commits
// nothing. It names no instructions, which hold no rule.
func TestASyncThatCannotReadSaasysOwnRuleIDsStopsBeforeAnyIndex(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	writeEntry(t, dir, syncIndexEntries[0])
	was := readBuiltinRules
	cause := errors.New("the default rules are not there")
	readBuiltinRules = func() ([]string, error) { return nil, cause }
	t.Cleanup(func() { readBuiltinRules = was })
	head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	out, warned, err := trySync(t, false)
	if !errors.Is(err, cause) {
		t.Fatalf("a sync whose own rules cannot be read: %v\n%s%s", err, out, warned)
	}
	testutil.SaysEach(t, "the error", err.Error(), "saasy's own rules' IDs could not be read", "the texts this saasy carries", "the sync stopped before writing any index", cause.Error())
	if strings.Contains(err.Error(), "instructions") {
		t.Errorf("the error sends a reader to the instructions, which hold no rule: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "blueprints/decisions/index.md")); !os.IsNotExist(err) {
		t.Errorf("an index was written: %v", err)
	}
	if testutil.GitOut(t, dir, "rev-parse", "HEAD") != head || testutil.GitOut(t, remote, "rev-parse", "main") != head {
		t.Error("the sync committed or pushed")
	}
}

// A sync refused for a track's field installs no subagent, a good definition
// among the studio's, and its report holds none installed.
func TestARefusedSyncInstallsNoSubagent(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	for _, entry := range syncIndexEntries {
		writeEntry(t, dir, entry)
	}
	write(t, filepath.Join(dir, config.StudioSubagentsDir, "reader.md"), "---\nname: reader\ndescription: Reads what a brief names\ntools: [Read]\n---\nRead.\n")
	write(t, filepath.Join(dir, "tracks/first/track.md"), strings.Replace(syncIndexEntries[1].text, "---\n", "---\nrank: 1\n", 1))
	out, warned, err := trySync(t, true)
	var report map[string]json.RawMessage
	if err == nil || json.Unmarshal([]byte(out), &report) != nil || report["refused"] == nil {
		t.Fatalf("a sync of a track with a field of its own: %v\n%s%s", err, out, warned)
	}
	if installed, ok := report["subagents_installed"]; ok {
		t.Errorf("the refused sync's report holds subagents installed: %s", installed)
	}
	if _, err := os.Lstat(filepath.Join(paths(t).WorkspaceAgents("town"), "reader.md")); !os.IsNotExist(err) {
		t.Errorf("the refused sync installed a subagent: %v", err)
	}
}

// The size limits judge each file the sync's commit changes of the last
// synced commit: one past its tier committed here and not pushed, one edited
// and not committed, and one not tracked; with an origin holding no commit,
// every file committed. A link at a path a tier takes is not judged.
func TestTheSizeLimitsJudgeEachFileTheCommitChanges(t *testing.T) {
	const budgets = "[[tier]]\nname = \"notes\"\nlines = 3\npaths = [\"blueprints/*.md\"]\n"
	refusedFiles := func(t *testing.T) []string {
		t.Helper()
		var got []string
		for _, p := range refusedBy(t, "files past their tier") {
			if p.Kind != studioindex.PastLimit {
				t.Errorf("refused %+v", p)
			}
			got = append(got, p.File)
		}
		slices.Sort(got)
		return got
	}
	t.Run("the change since origin's commit", func(t *testing.T) {
		dir, seed, _ := indexSyncStudio(t)
		testutil.CharterWith(t, paths(t).Charter("town"), testutil.CharterHead("tw"), map[string]string{"templates/budgets.toml": budgets})
		write(t, filepath.Join(seed, "blueprints/held.md"), "held\n")
		pushFromSeed(t, seed)
		runSync(t, false)
		write(t, filepath.Join(dir, "blueprints/committed.md"), lines(4))
		testutil.Git(t, dir, "add", "-A")
		testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
		write(t, filepath.Join(dir, "blueprints/held.md"), lines(4))
		write(t, filepath.Join(dir, "blueprints/new.md"), lines(4))
		outside := filepath.Join(t.TempDir(), "long.md")
		write(t, outside, lines(10))
		if err := os.Symlink(outside, filepath.Join(dir, "blueprints/big.md")); err != nil {
			t.Fatal(err)
		}
		if got := refusedFiles(t); !slices.Equal(got, []string{"blueprints/committed.md", "blueprints/held.md", "blueprints/new.md"}) {
			t.Errorf("refused %v", got)
		}
	})
	t.Run("an origin holding no commit", func(t *testing.T) {
		p := config.Paths{Root: testutil.TempHome(t)}
		remote := testutil.BareRemote(t)
		cfg := config.Default()
		cfg.Projects["town"] = config.Project{StudioRemote: remote}
		if err := config.Save(p, cfg); err != nil {
			t.Fatal(err)
		}
		testutil.CharterWith(t, p.Charter("town"), testutil.CharterHead("tw"), map[string]string{"templates/budgets.toml": budgets})
		dir := p.Studio("town")
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := vcs.Clone(t.Context(), remote, dir); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, dir, "checkout", "-q", "-B", "main")
		for name, n := range map[string]int{"one.md": 4, "two.md": 5, "within.md": 3} {
			write(t, filepath.Join(dir, "blueprints", name), lines(n))
		}
		testutil.Git(t, dir, "add", "-A")
		testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
		if got := refusedFiles(t); !slices.Equal(got, []string{"blueprints/one.md", "blueprints/two.md"}) {
			t.Errorf("refused %v", got)
		}
	})
}

// A sync refused once it has written its indexes leaves them in the folder
// with the bytes it wrote, unstaged: where an index cannot be written, where
// the board is past its tier, where a folder is crowded, and where a file
// changed since its check at the staging. HEAD stays at the merge its pull
// made of origin's commit into one made here, and origin's main as it was.
func TestARefusedSyncLeavesItsIndexesUnstagedAndItsMerge(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause func(t *testing.T, dir string)
	}{
		{"an index it cannot write", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, "tracks/index.md/keep"), "obstruct the write")
		}},
		{"the board past its tier", func(t *testing.T, dir string) {
			testutil.CharterWith(t, paths(t).Charter("town"), testutil.CharterHead("tw"), map[string]string{
				"templates/budgets.toml": "[[tier]]\nname = \"board\"\nlines = 3\ncharacters = 1000\npaths = [\"tracks/plan.md\"]\n",
			})
		}},
		{"a crowded folder", func(t *testing.T, dir string) {
			for i := range 65537 {
				if err := os.WriteFile(filepath.Join(dir, "blueprints", strconv.Itoa(i)), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"a file changed since its check", func(t *testing.T, dir string) {
			first := syncIndexEntries[0]
			afterCheck = func() {
				write(t, filepath.Join(dir, first.folder, first.file), first.text+"\nA line written after the check.\n")
			}
			t.Cleanup(func() { afterCheck = func() {} })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, seed, remote := indexSyncStudio(t)
			write(t, filepath.Join(seed, "blueprints/theirs.md"), "origin's\n")
			pushFromSeed(t, seed)
			theirs := testutil.GitOut(t, remote, "rev-parse", "main")
			write(t, filepath.Join(dir, "blueprints/ours.md"), "this machine's\n")
			testutil.Git(t, dir, "add", "-A")
			testutil.Git(t, dir, "commit", "-q", "-m", "this machine's")
			ours := testutil.GitOut(t, dir, "rev-parse", "HEAD")
			for _, entry := range syncIndexEntries {
				writeEntry(t, dir, entry)
			}
			tc.cause(t, dir)
			out, warned, err := trySync(t, false)
			afterCheck = func() {}
			if err == nil || !strings.Contains(err.Error(), "the indexes it wrote stay in the folder uncommitted") {
				t.Fatalf("the refused sync: %v\n%s%s", err, out, warned)
			}
			if index, err := os.ReadFile(filepath.Join(dir, "blueprints/decisions/index.md")); err != nil || !strings.Contains(string(index), "| [2026-01-02-example-first-choice](./2026-01-02-example-first-choice.md) | First choice |") {
				t.Errorf("the decisions' index the sync wrote: %q, %v", index, err)
			}
			if staged := testutil.GitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
				t.Errorf("the refused sync left staged:\n%s", staged)
			}
			if status := testutil.GitOut(t, dir, "status", "--porcelain", "--untracked-files=all", "--", "blueprints/decisions/index.md"); status != "?? blueprints/decisions/index.md" {
				t.Errorf("the index's status %q", status)
			}
			if parents := strings.Fields(testutil.GitOut(t, dir, "rev-list", "--parents", "-n", "1", "HEAD")); !slices.Equal(parents[1:], []string{ours, theirs}) {
				t.Errorf("HEAD's parents %v; want the merge of %s and %s", parents[1:], ours, theirs)
			}
			if now := testutil.GitOut(t, remote, "rev-parse", "main"); now != theirs {
				t.Errorf("the refused sync pushed %s", now)
			}
		})
	}
}

// A sync that goes through reports exactly its seventeen keys, each list but
// conflicts given where empty, rules_commit the commit it left the studio at, and subagents_warning beside them, as words,
// where a subagent is refused; a refused sync reports exactly its seven, and
// each problem exactly its kind, file, problem, and mend.
func TestTheSyncsReportHoldsExactlyItsKeys(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	keys := func(t *testing.T, out string) map[string]json.RawMessage {
		t.Helper()
		var report map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatalf("the report: %v\n%s", err, out)
		}
		return report
	}
	lists := []string{"indexes_written", "moved", "rules_changed", "skills_installed", "skills_removed", "subagents_installed", "subagents_removed", "warned", "warnings", "citations"}
	through := []string{"citations", "committed", "conflicts", "indexes_written", "moved", "pulled", "pushed", "rules_changed", "rules_commit", "skills_installed", "skills_removed", "studio",
		"subagents_installed", "subagents_removed", "unpushed", "warned", "warnings"}
	out, _ := runSync(t, true)
	report := keys(t, out)
	if got := slices.Sorted(maps.Keys(report)); !slices.Equal(got, through) {
		t.Errorf("a sync's keys %q; want %q", got, through)
	}
	for _, key := range lists {
		if !strings.HasPrefix(string(report[key]), "[") {
			t.Errorf("%s is %s", key, report[key])
		}
	}
	for _, key := range []string{"indexes_written", "moved", "rules_changed", "warned", "warnings", "citations"} {
		if string(report[key]) != "[]" {
			t.Errorf("%s, empty, is %s", key, report[key])
		}
	}
	if head := testutil.GitOut(t, dir, "rev-parse", "HEAD"); string(report["rules_commit"]) != strconv.Quote(head) {
		t.Errorf("rules_commit is %s; want HEAD, %s", report["rules_commit"], head)
	}

	write(t, filepath.Join(dir, config.StudioSubagentsDir, "hooked.md"), "---\nname: hooked\ndescription: Hooks\nhooks: x\n---\n")
	out, _ = runSync(t, true)
	report = keys(t, out)
	var warning string
	if got := slices.Sorted(maps.Keys(report)); !slices.Equal(got, slices.Sorted(slices.Values(append(slices.Clone(through), "subagents_warning")))) ||
		json.Unmarshal(report["subagents_warning"], &warning) != nil || !strings.Contains(warning, "hooks") {
		t.Errorf("a sync refusing a subagent, its keys %q, its warning %s", got, report["subagents_warning"])
	}

	write(t, filepath.Join(dir, "blueprints/index.md"), "# Studio\n\nSee PR 12.\n")
	write(t, filepath.Join(dir, "tracks/one/track.md"), "---\ntitle: One\nstatus: staged\nowner: person\ncreated: 2026-01-02\nrank: 1\n---\n")
	write(t, filepath.Join(dir, "tracks/plan.toml"), "")
	out, warned, err := trySync(t, true)
	if err == nil {
		t.Fatalf("a sync of a track with a field of its own went through:\n%s%s", out, warned)
	}
	report = keys(t, out)
	if got := slices.Sorted(maps.Keys(report)); !slices.Equal(got, []string{"citations", "conflicts", "pulled", "refused", "studio", "warned", "warnings"}) {
		t.Errorf("a refused sync's keys %q", got)
	}
	for _, key := range []string{"refused", "warned"} {
		var problems []map[string]json.RawMessage
		if err := json.Unmarshal(report[key], &problems); err != nil || len(problems) == 0 {
			t.Errorf("%s: %s, %v", key, report[key], err)
		}
		for _, p := range problems {
			if got := slices.Sorted(maps.Keys(p)); !slices.Equal(got, []string{"file", "kind", "mend", "problem"}) {
				t.Errorf("a problem of %s holds %q", key, got)
			}
		}
	}
}

// A pull that cannot merge stops the sync before any check, HEAD where it
// was and no index written: an edit not committed of a file origin changed
// too, the edit kept; and origin's commit holding a repository inside it.
func TestAPullThatCannotMergeStopsTheSyncBeforeAnyCheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		push func(t *testing.T, seed string)
		says string
	}{
		{"an edit origin changed too", func(t *testing.T, seed string) {
			write(t, filepath.Join(seed, "blueprints/index.md"), "# Origin's studio\n")
			pushFromSeed(t, seed)
		}, "merge failed"},
		{"a repository inside origin's commit", func(t *testing.T, seed string) {
			testutil.Git(t, seed, "update-index", "--add", "--cacheinfo", "160000,"+testutil.GitOut(t, seed, "rev-parse", "HEAD")+",nested")
			testutil.Git(t, seed, "commit", "-q", "-m", "a repository inside")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
		}, "holds a repository inside this one, at nested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, seed, _ := indexSyncStudio(t)
			tc.push(t, seed)
			write(t, filepath.Join(dir, "blueprints/index.md"), "# This machine's studio\n")
			writeEntry(t, dir, syncIndexEntries[0])
			write(t, filepath.Join(dir, "blueprints/decisions/2026-01-03-example-unknown-field.md"), "---\nlayer: handbook\nstatus: intact\nowner: someone\n---\n# Unknown field\n")
			head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
			out, warned, err := trySync(t, false)
			if err == nil || !strings.Contains(err.Error(), tc.says) || strings.Contains(err.Error(), "breaks saasy's formats") || strings.Contains(out, "refused") {
				t.Fatalf("a pull that cannot merge: %v\n%s%s", err, out, warned)
			}
			if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
				t.Errorf("HEAD moved to %s", now)
			}
			if _, err := os.Lstat(filepath.Join(dir, "blueprints/decisions/index.md")); !os.IsNotExist(err) {
				t.Errorf("an index was written: %v", err)
			}
			if raw, err := os.ReadFile(filepath.Join(dir, "blueprints/index.md")); err != nil || string(raw) != "# This machine's studio\n" {
				t.Errorf("the edit: %q, %v", raw, err)
			}
		})
	}
}

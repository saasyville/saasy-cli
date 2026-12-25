//go:build integration

package studio

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// lines is n lines of text, eight characters each.
func lines(n int) string { return strings.Repeat("A line.\n", n) }

// refusedBy runs a sync that must be refused, and returns what its JSON
// report refused.
func refusedBy(t *testing.T, when string) []studioindex.Problem {
	t.Helper()
	out, warned, err := trySync(t, true)
	var report struct {
		Refused []studioindex.Problem `json:"refused"`
	}
	if err == nil || json.Unmarshal([]byte(out), &report) != nil || len(report.Refused) == 0 {
		t.Fatalf("%s: %v\n%s%s", when, err, out, warned)
	}
	return report.Refused
}

// pushFromSeed commits what is written in seed and pushes it to origin.
func pushFromSeed(t *testing.T, seed string) {
	t.Helper()
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "from elsewhere")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
}

// unmoved fails the test where the sync committed or pushed.
func unmoved(t *testing.T, dir, remote, head, pushed string) {
	t.Helper()
	if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
		t.Errorf("the refused sync committed %s", now)
	}
	if now := testutil.GitOut(t, remote, "rev-parse", "main"); now != pushed {
		t.Errorf("the refused sync pushed %s", now)
	}
}

const planSkill = "---\nname: plan\ndescription: Read the plan\n---\n"

func TestTwoBadSkillsKeepThePullButStopIndexesCommitPushAndInstall(t *testing.T) {
	dir, seed, remote := indexSyncStudio(t)
	write(t, filepath.Join(seed, "pulled.md"), "from origin\n")
	pushFromSeed(t, seed)
	pushed := testutil.GitOut(t, remote, "rev-parse", "main")
	writeEntry(t, dir, syncIndexEntries[0])
	write(t, filepath.Join(dir, "skills/architect/plan/SKILL.md"), planSkill)
	write(t, filepath.Join(dir, "subagents/reader.md"), "---\nname: reader\ndescription: Reads a brief\ntools: [Read]\n---\nRead.\n")
	const first, second = "skills/builder/plan/SKILL.md", "skills/builder/read/SKILL.md"
	write(t, filepath.Join(dir, first), planSkill+"!`date`")
	write(t, filepath.Join(dir, second), "no front matter")
	got := refusedBy(t, "two bad Builder skills")
	if len(got) != 2 || got[0].File != first || got[1].File != second || got[0].Kind != studioindex.NotPlain || got[1].Kind != studioindex.NotPlain {
		t.Errorf("refused %+v", got)
	}
	unmoved(t, dir, remote, pushed, pushed)
	p := paths(t)
	for _, file := range []string{filepath.Join(dir, "blueprints/decisions/index.md"),
		filepath.Join(p.WorkspaceSkills("town"), "plan/SKILL.md"), filepath.Join(p.WorkspaceAgents("town"), "reader.md")} {
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			t.Errorf("expected no %s, got %v", file, err)
		}
	}
}

func TestOnlyChangingTheSkillItselfTurnsAnInstallWarningIntoARefusal(t *testing.T) {
	const file = "skills/architect/plan/SKILL.md"
	for _, row := range []string{"from the pull", "already synced", "template changed", "same bytes restored"} {
		t.Run(row, func(t *testing.T) {
			dir, seed, _ := indexSyncStudio(t)
			write(t, filepath.Join(seed, file), "no front matter")
			write(t, filepath.Join(seed, "skills/builder/read/SKILL.md"), "bad too")
			pushFromSeed(t, seed)
			if row != "from the pull" {
				runSync(t, false)
			}
			switch row {
			case "template changed":
				write(t, filepath.Join(dir, "skills/architect/plan/template.md"), "new template")
			case "same bytes restored":
				write(t, filepath.Join(dir, file), planSkill)
				testutil.Git(t, dir, "add", file)
				write(t, filepath.Join(dir, file), "no front matter")
			default:
				write(t, filepath.Join(dir, "notes.md"), "notes")
			}
			out, _ := runSync(t, true)
			var report syncReport
			if err := json.Unmarshal([]byte(out), &report); err != nil || len(report.Warnings) != 1 || len(report.Warned) != 0 {
				t.Fatalf("expected only the install warning: %v\n%s", err, out)
			}
			testutil.SaysEach(t, "install warning", report.Warnings[0], "Architect", "not installed", file, "frontmatter")
			write(t, filepath.Join(dir, file), planSkill+"!`date`")
			if got := refusedBy(t, "changed skill"); len(got) != 1 || got[0].File != file || got[0].Kind != studioindex.NotPlain {
				t.Errorf("refused %+v", got)
			}
		})
	}
}

func TestCharterBudgetsCannotLiftTheSkillByteLimitOrBypassStaging(t *testing.T) {
	for _, pattern := range []string{"skills/**", "notes/**"} {
		t.Run(pattern, func(t *testing.T) {
			dir, _, _ := indexSyncStudio(t)
			testutil.CharterWith(t, paths(t).Charter("town"), testutil.CharterHead("tw"), map[string]string{
				"templates/budgets.toml": "[[tier]]\nname = \"large\"\nlines = 1000\ncharacters = 40000\npaths = [\"" + pattern + "\"]\n",
			})
			const file = "skills/shared/plan/SKILL.md"
			src := filepath.Join(dir, file)
			write(t, src, planSkill+strings.Repeat("x", 21000))
			got := refusedBy(t, "larger or missing tier")
			if len(got) != 1 || got[0].File != file || got[0].Kind != studioindex.PastLimit {
				t.Fatalf("refused %+v", got)
			}
			testutil.SaysEach(t, file, got[0].Text, "16384", "bytes")
			write(t, src, planSkill)
			afterCheck = func() { write(t, src, "edited") }
			t.Cleanup(func() { afterCheck = func() {} })
			if got := refusedBy(t, "changed before staging"); len(got) != 1 || got[0].File != file || got[0].Kind != studioindex.ChangedSince {
				t.Errorf("refused %+v", got)
			}
		})
	}
}

func TestTheSyncDistinguishesARestoredSkillLinkFromAFileWithTheSameBytes(t *testing.T) {
	dir, seed, _ := indexSyncStudio(t)
	const file = "skills/architect/plan/SKILL.md"
	link := func(root, target string) {
		t.Helper()
		name := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	remove := func() {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
	}
	link(seed, "target")
	pushFromSeed(t, seed)
	runSync(t, false)
	remove()
	link(dir, "elsewhere")
	testutil.Git(t, dir, "add", file)
	remove()
	link(dir, "target")
	_, warning := runSync(t, false)
	testutil.SaysEach(t, "restored link", warning, "not installed", file, "link")
	remove()
	write(t, filepath.Join(dir, file), "target")
	if got := refusedBy(t, "a new plain file"); len(got) != 1 || got[0].File != file || got[0].Kind != studioindex.NotPlain {
		t.Errorf("refused %+v", got)
	}
}

func TestALinkReplacingASyncedSkillFolderIsOneProblemAtTheLink(t *testing.T) {
	for _, folder := range []string{"skills/shared", "skills/shared/plan"} {
		t.Run(folder, func(t *testing.T) {
			dir, seed, _ := indexSyncStudio(t)
			write(t, filepath.Join(seed, "skills/shared/plan/SKILL.md"), planSkill)
			pushFromSeed(t, seed)
			runSync(t, false)
			link := filepath.Join(dir, folder)
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), link); err != nil {
				t.Fatal(err)
			}
			if got := refusedBy(t, "a link replacing a folder"); len(got) != 1 || got[0].File != folder || got[0].Kind != studioindex.Link {
				t.Errorf("refused %+v", got)
			}
		})
	}
}

// A skill the change leaves alone is read to see whether it has a changed
// one's name. Mended between the check and the staging it would be committed
// beside it, and the role handed both refused, so the sync is. One that git
// does not stage is in no commit, and refuses nothing.
func TestTheSyncRefusesWhereASkillReadForItsNameIsMendedBeforeTheCommit(t *testing.T) {
	const peer, added = "skills/shared/plan/SKILL.md", "skills/builder/plan/SKILL.md"
	for _, row := range []string{"mended", "ignored", "deleted"} {
		t.Run(row, func(t *testing.T) {
			dir, seed, remote := indexSyncStudio(t)
			if row == "ignored" {
				write(t, filepath.Join(seed, ".gitignore"), "skills/shared/\n")
			} else {
				write(t, filepath.Join(seed, peer), "no front matter")
			}
			pushFromSeed(t, seed)
			runSync(t, false)
			at := filepath.Join(dir, peer)
			write(t, at, "no front matter")
			write(t, filepath.Join(dir, added), planSkill)
			head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")
			afterCheck = func() {
				if row != "deleted" {
					write(t, at, planSkill)
				} else if err := os.Remove(at); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() { afterCheck = func() {} })
			if row == "mended" {
				if got := refusedBy(t, "a peer mended since the check"); len(got) != 1 || got[0].File != peer || got[0].Kind != studioindex.ChangedSince {
					t.Errorf("refused %+v", got)
				}
				unmoved(t, dir, remote, head, pushed)
				return
			}
			runSync(t, false)
			if got := testutil.GitOut(t, remote, "ls-tree", "-r", "--name-only", "main", "skills"); got != added {
				t.Errorf("the skills pushed: %q, want %q", got, added)
			}
		})
	}
}

func TestAFirstSyncRefusesABadSkill(t *testing.T) {
	testutil.RequireGit(t)
	p := config.Paths{Root: testutil.TempHome(t)}
	remote := testutil.BareRemote(t)
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	dir := p.Studio("town")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, dir); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "checkout", "-q", "-B", "main")
	const committed, untracked = "skills/builder/plan/SKILL.md", "skills/shared/read/SKILL.md"
	write(t, filepath.Join(dir, committed), "no front matter")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
	write(t, filepath.Join(dir, untracked), planSkill)
	got := refusedBy(t, "a first sync")
	if len(got) != 2 || got[0].File != committed || got[0].Kind != studioindex.NotPlain || got[1].File != untracked || got[1].Kind != studioindex.Shape {
		t.Errorf("refused %+v", got)
	}
	if refs := testutil.GitOut(t, remote, "for-each-ref"); refs != "" {
		t.Errorf("the refused sync pushed: %s", refs)
	}
}

// What git lists where a folder and a file change places: the files a folder
// held are removed, and judged by nothing, and a SKILL.md made a folder is
// one problem.
func TestTheSyncJudgesWhatStandsWhereAFolderAndAFileChangedPlaces(t *testing.T) {
	dir, seed, remote := indexSyncStudio(t)
	const file = "skills/builder/plan/SKILL.md"
	write(t, filepath.Join(seed, file), planSkill)
	write(t, filepath.Join(seed, "skills/builder/plan/parts/one.md"), "a part\n")
	write(t, filepath.Join(seed, "blueprints/notes/deep/one.md"), "a note\n")
	pushFromSeed(t, seed)
	runSync(t, false)
	replace := func(name string, put func(at string)) {
		t.Helper()
		at := filepath.Join(dir, name)
		if err := os.RemoveAll(at); err != nil {
			t.Fatal(err)
		}
		put(at)
	}

	replace(file, func(at string) { write(t, filepath.Join(at, "notes.md"), "notes\n") })
	if got := refusedBy(t, "a SKILL.md made a folder"); len(got) != 1 || got[0].File != file || got[0].Kind != studioindex.Unreadable {
		t.Errorf("refused %+v", got)
	}

	replace("skills/builder/plan", func(at string) { write(t, at, "a plain file\n") })
	elsewhere := t.TempDir()
	write(t, filepath.Join(elsewhere, "deep/one.md"), lines(500))
	replace("blueprints/notes", func(at string) {
		if err := os.Symlink(elsewhere, at); err != nil {
			t.Fatal(err)
		}
	})
	runSync(t, false)
	if got := testutil.GitOut(t, remote, "ls-tree", "-r", "--name-only", "main", "skills", "blueprints/notes"); got != "blueprints/notes\nskills/builder/plan" {
		t.Errorf("pushed %q", got)
	}
}

// On a disk that folds letter case the loader opens a skill whatever letters
// its path is in. The problem names the letters git keeps, and a valid one is
// committed.
func TestTheSyncJudgesASkillInOtherLettersThanTheLoaders(t *testing.T) {
	testutil.RequireFoldingDisk(t)
	dir, seed, remote := indexSyncStudio(t)
	write(t, filepath.Join(seed, "skills/builder/read/SKILL.md"), strings.ReplaceAll(planSkill, "plan", "read"))
	pushFromSeed(t, seed)
	runSync(t, false)
	const file = "skills/builder/plan/skill.md"
	write(t, filepath.Join(dir, file), "no front matter")
	if got := refusedBy(t, "a skill in other letters"); len(got) != 1 || got[0].File != file || got[0].Kind != studioindex.NotPlain {
		t.Errorf("refused %+v", got)
	}
	write(t, filepath.Join(dir, file), planSkill)
	runSync(t, false)
	if got := testutil.GitOut(t, remote, "show", "main:"+file) + "\n"; got != planSkill {
		t.Errorf("pushed %q", got)
	}

	// The folder of a role in other letters than the ones git keeps it by.
	for _, step := range [][2]string{{"builder", "moving"}, {"moving", "Builder"}} {
		if err := os.Rename(filepath.Join(dir, "skills", step[0]), filepath.Join(dir, "skills", step[1])); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dir, "skills/Builder/check/SKILL.md"), "no front matter")
	if got := refusedBy(t, "a skill in a folder in other letters"); len(got) != 1 || !strings.EqualFold(got[0].File, "skills/builder/check/SKILL.md") || got[0].Kind != studioindex.NotPlain {
		t.Errorf("refused %+v", got)
	}
	valid := strings.ReplaceAll(planSkill, "plan", "check")
	write(t, filepath.Join(dir, "skills/Builder/check/SKILL.md"), valid)
	afterCheck = func() { write(t, filepath.Join(dir, "skills/Builder/check/SKILL.md"), valid+"More.\n") }
	t.Cleanup(func() { afterCheck = func() {} })
	if got := refusedBy(t, "changed since the check"); len(got) != 1 || !strings.EqualFold(got[0].File, "skills/builder/check/SKILL.md") || got[0].Kind != studioindex.ChangedSince {
		t.Errorf("refused %+v", got)
	}
	afterCheck = func() {}
	runSync(t, false)
}

// The sync refuses a file its commit adds or changes past its tier's lines,
// or past its characters, a living spec of some thirty lines holding one
// line of 41,000 characters among them, before it writes any index, naming
// the file, its size, its tier and the tier's limits, and its kind's mend,
// the studio's index kept a page of pointers, track work moved out of the
// project's handoff, and a living spec split into two areas. Nothing is
// committed or pushed. A file past its limit that origin's last commit
// holds as it stands, and a path no tier matches, are not judged: mended,
// the sync goes through with them.
func TestTheSyncRefusesAFileItChangesPastItsSizeLimit(t *testing.T) {
	dir, seed, remote := indexSyncStudio(t)
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, config.Paths{Root: root}.Charter("town"), testutil.CharterHead("tw"))
	write(t, filepath.Join(seed, "blueprints/gotchas.md"), lines(500))
	pushFromSeed(t, seed)
	runSync(t, false)
	head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")

	write(t, filepath.Join(dir, "blueprints/index.md"), lines(101))
	write(t, filepath.Join(dir, "blueprints/knowledge/architecture.md"), lines(500))
	writeEntry(t, dir, syncIndexEntries[0])
	refused := refusedBy(t, "a file past its tier's lines")
	if len(refused) != 1 || refused[0] != (studioindex.Problem{Kind: studioindex.PastLimit, File: "blueprints/index.md",
		Text: "it is 101 lines and 808 characters, past the always-loaded tier's 100 lines and 10000 characters",
		Mend: "move detail into the files it points to, keeping it a page of pointers, then sync again"}) {
		t.Errorf("refused %+v", refused)
	}
	if _, err := os.Lstat(filepath.Join(dir, "blueprints/decisions/index.md")); !os.IsNotExist(err) {
		t.Errorf("an index was written: %v", err)
	}
	unmoved(t, dir, remote, head, pushed)

	write(t, filepath.Join(dir, "blueprints/index.md"), "# Studio\n")
	write(t, filepath.Join(dir, "handoff.md"), lines(201))
	refused = refusedBy(t, "a project handoff past its tier's lines")
	if len(refused) != 1 || refused[0].File != "handoff.md" || refused[0].Kind != studioindex.PastLimit {
		t.Fatalf("refused %+v, want the project handoff past its limit", refused)
	}
	testutil.SaysEach(t, "the handoff's size", refused[0].Text, "201 lines", "1608 characters", "working", "200 lines", "40000 characters")
	testutil.SaysEach(t, "the handoff's mend", refused[0].Mend, "that track's handoff", "cut the rest", "current", "sync again")
	unmoved(t, dir, remote, head, pushed)

	write(t, filepath.Join(dir, "handoff.md"), lines(200))
	spec := syncedSpec("2") + "\n" + strings.Repeat("x", 41000) + "\n"
	write(t, filepath.Join(dir, "blueprints/specs/runner.md"), spec)
	refused = refusedBy(t, "a living spec past its tier's characters")
	n := strings.Count(spec, "\n")
	if want := "it is " + strconv.Itoa(n) + " lines and " + strconv.Itoa(len(spec)) + " characters, past the living-specs tier's 400 lines and 40000 characters"; len(refused) != 1 || refused[0].File != "blueprints/specs/runner.md" ||
		refused[0].Kind != studioindex.PastLimit || refused[0].Text != want || n > 40 ||
		refused[0].Mend != "split its area into two areas, each a living spec of its own name and code: a statement the last synced commit holds keeps its ID as it moves, and one new since then is numbered in the code of the spec it lands in; where the last synced commit holds the spec, list its old code in blueprints/specs/retired.toml, and where it does not, write the spec as two areas, each numbering its own, then sync again" {
		t.Errorf("refused %+v, want %q", refused, want)
	}
	unmoved(t, dir, remote, head, pushed)

	write(t, filepath.Join(dir, "blueprints/specs/runner.md"), syncedSpec("2"))
	runSync(t, false)
	for _, file := range []string{"blueprints/knowledge/architecture.md", "blueprints/specs/runner.md", "handoff.md"} {
		if got := testutil.GitOut(t, remote, "show", "main:"+file); got == "" {
			t.Errorf("%s was not pushed", file)
		}
	}
}

// The charter's own budgets hold the studio: an index the sync writes is not
// judged, however long, and a board past its tier is refused once written,
// naming the plan and its mend, nothing committed or pushed, the indexes the
// sync wrote left in the folder uncommitted.
func TestTheSyncRefusesABoardPastItsTierNamingThePlan(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	testutil.CharterWith(t, config.Paths{Root: root}.Charter("town"), testutil.CharterHead("tw"), map[string]string{
		"templates/budgets.toml": "[[tier]]\nname = \"reference\"\nlines = 7\npaths = [\"blueprints/decisions/*.md\"]\n\n[[tier]]\nname = \"board\"\nlines = 3\ncharacters = 1000\npaths = [\"tracks/plan.md\"]\n",
	})
	head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")
	for _, entry := range syncIndexEntries {
		writeEntry(t, dir, entry)
	}
	for _, name := range []string{"2026-01-03-example-second-choice.md", "2026-01-04-example-third-choice.md"} {
		write(t, filepath.Join(dir, "blueprints/decisions", name), syncIndexEntries[0].text)
	}
	refused := refusedBy(t, "a board past its tier")
	if len(refused) != 1 || refused[0].Kind != studioindex.PastLimit || refused[0].File != "tracks/plan.toml" ||
		!strings.HasPrefix(refused[0].Text, "the board the sync writes from it, tracks/plan.md, is ") || !strings.HasSuffix(refused[0].Text, "past the board tier's 3 lines and 1000 characters") ||
		refused[0].Mend != "shrink it by ending, dropping, or merging tracks, then sync again" {
		t.Errorf("refused %+v", refused)
	}
	unmoved(t, dir, remote, head, pushed)
	for _, index := range []string{"blueprints/decisions/index.md", "tracks/index.md", "tracks/plan.md"} {
		if _, err := os.Lstat(filepath.Join(dir, index)); err != nil {
			t.Errorf("%s was not left in the folder: %v", index, err)
		}
	}
	index, err := os.ReadFile(filepath.Join(dir, "blueprints/decisions/index.md"))
	if err != nil || strings.Count(string(index), "\n") <= 7 {
		t.Fatalf("the decisions' index is within the tier, and proves nothing: %q, %v", index, err)
	}
	if staged := testutil.GitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("the sync staged:\n%s", staged)
	}
	// Again, with the decisions' index the last sync left past its tier in
	// the folder: the board alone is refused.
	if again := refusedBy(t, "a board past its tier, again"); len(again) != 1 || again[0].File != "tracks/plan.toml" {
		t.Errorf("refused again %+v", again)
	}

	// The board past its tier, committed and pushed by hand, is held by
	// origin's last commit: a later change that leaves it alone goes through.
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
	testutil.Git(t, dir, "push", "-q", remote, "HEAD:main")
	write(t, filepath.Join(dir, "blueprints/notes.md"), "a note\n")
	runSync(t, false)
	if got := testutil.GitOut(t, remote, "show", "main:blueprints/notes.md"); got != "a note" {
		t.Errorf("the note pushed: %q", got)
	}
}

// A name the last synced commit does not hold, anywhere in the studio, is
// refused past 64 characters, a new file's counted without its extension, a
// new folder's whole, and a renamed file's by its new name, each naming the
// path and the rename; a long name origin's last commit holds is not judged
// when its file changes.
func TestTheSyncRefusesANewNamePast64Characters(t *testing.T) {
	dir, seed, remote := indexSyncStudio(t)
	held := "blueprints/notes/" + strings.Repeat("h", 70) + ".md"
	write(t, filepath.Join(seed, held), "held\n")
	write(t, filepath.Join(seed, "blueprints/notes/short.md"), "short\n")
	pushFromSeed(t, seed)
	runSync(t, false)
	write(t, filepath.Join(dir, held), "held, and changed\n")
	runSync(t, false)
	head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")

	long := strings.Repeat("a", 65)
	write(t, filepath.Join(dir, "research", long+".md"), "---\ntrack: first\ndate: 2026-01-02\n---\n# Report\n")
	write(t, filepath.Join(dir, "blueprints", long, "index.md"), "# Folder\n")
	write(t, filepath.Join(dir, "blueprints/notes", strings.Repeat("w", 64)+".md"), "within\n")
	refused := refusedBy(t, "new names past 64 characters")
	got := map[string]string{}
	for _, p := range refused {
		if p.Kind != studioindex.LongName || p.Mend != "rename it within 64 characters, then sync again" {
			t.Errorf("%+v", p)
		}
		got[p.File] = p.Text
	}
	if len(got) != 2 || got["research/"+long+".md"] != "its file's name, counted without its extension, is 65 characters, past the 64 a name new to the studio may hold" ||
		got["blueprints/"+long] != "its folder's name, counted whole, is 65 characters, past the 64 a name new to the studio may hold" {
		t.Errorf("refused %v", got)
	}
	unmoved(t, dir, remote, head, pushed)
	for _, gone := range []string{filepath.Join("research", long+".md"), filepath.Join("blueprints", long)} {
		if err := os.RemoveAll(filepath.Join(dir, gone)); err != nil {
			t.Fatal(err)
		}
	}

	renamed := "blueprints/notes/" + strings.Repeat("r", 65) + ".md"
	testutil.Git(t, dir, "mv", "blueprints/notes/short.md", renamed)
	refused = refusedBy(t, "a file renamed past 64 characters")
	if len(refused) != 1 || refused[0].Kind != studioindex.LongName || refused[0].File != renamed {
		t.Errorf("refused %+v", refused)
	}
	testutil.Git(t, dir, "mv", renamed, "blueprints/notes/kept.md")
	runSync(t, false)
	if got := testutil.GitOut(t, remote, "show", "main:blueprints/notes/kept.md"); got != "short" {
		t.Errorf("the rename pushed: %q", got)
	}
}

func TestTheSyncRefusesAProjectHandoffChangedAfterItsSizeCheck(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")
	file := filepath.Join(dir, "handoff.md")
	write(t, file, "No active tracks.\n")
	afterCheck = func() { write(t, file, "One active track.\n") }
	t.Cleanup(func() { afterCheck = func() {} })
	if got := refusedBy(t, "handoff changed before staging"); len(got) != 1 || got[0].File != "handoff.md" || got[0].Kind != studioindex.ChangedSince {
		t.Errorf("refused %+v", got)
	}
	unmoved(t, dir, remote, head, pushed)
}

// A file the size limits judged and changed between the check and the commit
// is refused once staged, as the checked folders' files are: nothing is
// committed or pushed, and the next sync judges it as it stands.
func TestTheSyncRefusesAFileItsLimitsJudgedChangedBeforeTheCommit(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	head, pushed := testutil.GitOut(t, dir, "rev-parse", "HEAD"), testutil.GitOut(t, remote, "rev-parse", "main")
	glossary := "blueprints/domain/glossary.md"
	write(t, filepath.Join(dir, glossary), "# Glossary\n")
	afterCheck = func() { write(t, filepath.Join(dir, glossary), lines(500)) }
	t.Cleanup(func() { afterCheck = func() {} })
	out, warned, err := trySync(t, false)
	afterCheck = func() {}
	if err == nil || !strings.Contains(err.Error(), "the studio changed while the sync ran") || strings.Count(out, "refused ") != 1 ||
		!strings.Contains(out, "refused "+glossary+": it was changed since the check") {
		t.Fatalf("a judged file changed between the check and the commit: %v\n%s%s", err, out, warned)
	}
	unmoved(t, dir, remote, head, pushed)
	refused := refusedBy(t, "the file past its tier, judged as it stands")
	if len(refused) != 1 || refused[0].File != glossary || refused[0].Kind != studioindex.PastLimit {
		t.Errorf("refused %+v", refused)
	}
}

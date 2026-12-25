//go:build integration

package studio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// studioRule is a rule of the project's, and the roles it is written for.
type studioRule struct{ id, words, roles string }

// writeRules writes the studio's two files of rules at dir.
func writeRules(t *testing.T, dir string, rules ...studioRule) {
	t.Helper()
	text, rows := "# Rules\n\n", ""
	for _, r := range rules {
		text += "- **A title** (`" + r.id + "`). " + r.words + "\n"
		rows += "[[rule]]\nid = " + strconv.Quote(r.id) + "\nroles = [" + r.roles + "]\n"
	}
	write(t, filepath.Join(dir, config.StudioRulesFile), text)
	write(t, filepath.Join(dir, config.StudioRuleRolesFile), rows)
}

const (
	forArchitect = `"architect"`
	forBuilder   = `"builder"`
)

// withCharter gives the project a charter of its own files, and its workspace
// written from it.
func withCharter(t *testing.T, more string, files map[string]string) {
	t.Helper()
	p := paths(t)
	testutil.CharterWith(t, p.Charter("town"), testutil.CharterHead("tw")+more, files)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := charter.At(p, "town", cfg.Projects["town"]).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch.WriteWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// instructions is the workspace's AGENTS.md, and the IDs of the rules in it.
func instructions(t *testing.T) (text string, ids []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(paths(t).Workspace("town"), policy.WorkspaceInstructions))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range markdown.Parse(raw).TaggedItems() {
		ids = append(ids, item.Code)
	}
	return string(raw), ids
}

// keptAt is the commit the studio at dir keeps as the one last synced here.
func keptAt(t *testing.T, dir string) string {
	t.Helper()
	return testutil.GitOut(t, dir, "for-each-ref", "--format=%(objectname)", studioindex.SyncedRef)
}

// rulesReport is what the sync's --json says of the rules.
type rulesReport struct {
	Commit    string                   `json:"rules_commit"`
	Changed   []studioindex.RuleChange `json:"rules_changed"`
	Committed bool                     `json:"committed"`
	Pushed    int                      `json:"pushed"`
	Warnings  []string                 `json:"warnings"`
}

func syncedRules(t *testing.T) rulesReport {
	t.Helper()
	out, _ := runSync(t, true)
	var report rulesReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	return report
}

// A sync that goes through keeps the commit it leaves the studio at: one it
// made, one it found with nothing to commit, made by hand or brought in by its
// pull, and one whose push fails, which says that origin is not known to have
// the rules in force here where they are not those origin was last seen with,
// and nothing of them where they are. It names each rule added, removed, or reworded and each
// given to other roles since the commit kept before, in its text in a part of
// its own and in rules_changed, and writes AGENTS.md anew with the Architect's.
// With no change it names none.
func TestASyncPutsTheRulesOfTheCommitItLeavesInForce(t *testing.T) {
	dir, seed, remote := indexSyncStudio(t)
	withCharter(t, "", nil)
	same := func(when string, report rulesReport, want ...studioindex.RuleChange) {
		t.Helper()
		head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
		if report.Commit != head || keptAt(t, dir) != head {
			t.Errorf("%s: rules_commit %s, kept %s; want HEAD, %s", when, report.Commit, keptAt(t, dir), head)
		}
		if report.Changed == nil || !slices.Equal(report.Changed, want) {
			t.Errorf("%s: rules_changed %v, want %v", when, report.Changed, want)
		}
	}
	const added, removed, reworded = studioindex.RuleAdded, studioindex.RuleRemoved, studioindex.RuleReworded
	writes := func(when string, words string, want ...string) {
		t.Helper()
		text, ids := instructions(t)
		ids = slices.DeleteFunc(ids, func(id string) bool { return strings.HasPrefix(id, "saasy-") })
		if !slices.Equal(ids, want) || !strings.Contains(text, words) {
			t.Errorf("%s: AGENTS.md holds the project's rules %q, want %q saying %q", when, ids, want, words)
		}
	}

	writeRules(t, dir, studioRule{"plain", "First words.", forArchitect}, studioRule{"small", "Small.", forBuilder}, studioRule{"gone", "Gone soon.", forArchitect})
	report := syncedRules(t)
	same("the first rules", report, studioindex.RuleChange{ID: "plain", Change: added}, studioindex.RuleChange{ID: "small", Change: added}, studioindex.RuleChange{ID: "gone", Change: added})
	if !report.Committed || report.Pushed != 1 {
		t.Errorf("the first rules were not committed and pushed: %+v", report)
	}
	writes("the first rules", "First words.", "plain", "gone")
	same("nothing changed", syncedRules(t))

	// In text, in a part of its own.
	writeRules(t, dir, studioRule{"new", "New.", forArchitect}, studioRule{"plain", "Other words.", forArchitect}, studioRule{"small", "Small.", forArchitect + ", " + forBuilder})
	out, warned := runSync(t, false)
	// The part's heading is the line that says what changed, and the changes
	// are the lines indented under it.
	lines := strings.Split(out, "\n")
	at := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "what changed") })
	if at < 0 || warned != "" {
		t.Fatalf("the sync names no change of the rules:\n%s%s", out, warned)
	}
	testutil.SaysEach(t, "the changes' heading", lines[at], "the project's rules", "in force on this machine")
	named := lines[at+1:]
	if end := slices.IndexFunc(named, func(line string) bool { return !strings.HasPrefix(line, "    ") }); end >= 0 {
		named = named[:end]
	}
	want := [][]string{{"added", "new"}, {"reworded", "plain"}, {"other roles", "small"}, {"removed", "gone"}}
	if len(named) != len(want) {
		t.Fatalf("the sync names %q, want one line for each of %q", named, want)
	}
	for i, facts := range want {
		testutil.SaysEach(t, "a change", named[i], facts...)
	}
	writes("the rules changed", "Other words.", "new", "plain", "small")
	if out, _ := runSync(t, false); strings.Contains(out, "project's rules") {
		t.Errorf("a sync with no rule changed says so:\n%s", out)
	}

	// Nothing to commit: a commit made by hand, and one its pull brings.
	writeRules(t, dir, studioRule{"plain", "By hand.", forArchitect})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
	report = syncedRules(t)
	same("a commit made by hand", report, studioindex.RuleChange{ID: "plain", Change: reworded}, studioindex.RuleChange{ID: "new", Change: removed}, studioindex.RuleChange{ID: "small", Change: removed})
	if report.Committed || report.Pushed != 1 {
		t.Errorf("a commit made by hand: %+v", report)
	}
	testutil.Git(t, seed, "pull", "-q", "origin", "main")
	writeRules(t, seed, studioRule{"plain", "From elsewhere.", forArchitect})
	pushFromSeed(t, seed)
	report = syncedRules(t)
	same("a pull with nothing to commit", report, studioindex.RuleChange{ID: "plain", Change: reworded})
	if report.Committed || report.Pushed != 0 || report.Commit != testutil.GitOut(t, remote, "rev-parse", "main") {
		t.Errorf("a pull with nothing to commit: %+v", report)
	}
	writes("a pull", "From elsewhere.", "plain")

	// Origin out of reach.
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "blueprints/index.md"), "# Studio\n\nOther words.\n")
	report = syncedRules(t)
	same("a push that fails, of no rule", report)
	if len(report.Warnings) == 0 || report.Pushed != 0 {
		t.Errorf("a push that fails, of no rule: %+v", report)
	}
	for _, w := range report.Warnings {
		if strings.Contains(w, "rules") {
			t.Errorf("a push that fails, with the rules as origin has them, warns of them: %q", w)
		}
	}
	writeRules(t, dir, studioRule{"plain", "Not at origin.", forArchitect})
	report = syncedRules(t)
	same("a push that fails", report, studioindex.RuleChange{ID: "plain", Change: reworded})
	writes("a push that fails", "Not at origin.", "plain")
	said := slices.DeleteFunc(slices.Clone(report.Warnings), func(w string) bool { return !strings.Contains(w, "in force") })
	if len(said) != 1 || report.Pushed != 0 {
		t.Fatalf("a push that fails warns %q", report.Warnings)
	}
	testutil.SaysEach(t, "the warning", said[0], "the project's rules", report.Commit, "in force on this machine", "origin is not known to have them", "`saasy studio sync`")
}

// commitRules commits, by hand, rules in the studio at dir, as a person or a
// second sync could while a sync runs.
func commitRules(t *testing.T, dir string, rules ...studioRule) {
	t.Helper()
	writeRules(t, dir, rules...)
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
}

// seams puts back what a test does between a sync's steps.
func seams(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { afterCommit, beforePush = func() {}, func() {} })
}

// A commit made in the studio while a sync pushes is none of that sync's: the
// sync pushes, keeps, and writes the rules of its own commit alone, whether it
// made one or found nothing to commit, and the next sync, which checks the
// other, puts that one in force.
func TestACommitMadeWhileASyncPushesIsNotPutInForce(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	withCharter(t, "", nil)
	seams(t)
	for _, made := range []bool{true, false} {
		checked, other := fmt.Sprintf("Checked, committed %v.", made), fmt.Sprintf("By hand, committed %v.", made)
		if made {
			writeRules(t, dir, studioRule{"plain", checked, forArchitect})
		} else {
			commitRules(t, dir, studioRule{"plain", checked, forArchitect})
		}
		own := ""
		beforePush = func() {
			own = testutil.GitOut(t, dir, "rev-parse", "HEAD")
			commitRules(t, dir, studioRule{"plain", other, forArchitect})
		}
		report := syncedRules(t)
		beforePush = func() {}
		if report.Committed != made || report.Pushed != 1 {
			t.Errorf("the sync did not go through as set up: %+v", report)
		}
		if report.Commit != own || keptAt(t, dir) != own || testutil.GitOut(t, remote, "rev-parse", "main") != own {
			t.Errorf("rules_commit %s, kept %s, origin at %s; want the sync's own, %s", report.Commit, keptAt(t, dir), testutil.GitOut(t, remote, "rev-parse", "main"), own)
		}
		if text, _ := instructions(t); !strings.Contains(text, checked) || strings.Contains(text, other) {
			t.Errorf("AGENTS.md holds other rules than the ones the sync checked:\n%s", text)
		}
		head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
		if report := syncedRules(t); head == own || report.Commit != head || keptAt(t, dir) != head {
			t.Errorf("the next sync keeps %s, want the commit made by hand, %s", keptAt(t, dir), head)
		}
	}
}

// A sync whose commit cannot be put in force leaves the one kept before, and
// AGENTS.md, as they were, and fails saying what it has done already: the
// commit, whether it made it, and whether origin has it, and why a push
// failed. It cannot where the commit's rules are not the bytes it checked, one
// of the two files or both, changed, gone, or in no form that reads, and
// where the commit's name cannot be written.
func TestASyncThatCannotPutItsCommitInForceSaysWhatItHasDone(t *testing.T) {
	const pushed, unpushed = "origin has it", "origin is not known to have it"
	inForce := studioRule{"plain", "In force.", forArchitect}
	drafted := studioRule{"plain", "Checked.", forArchitect}
	remove := func(files ...string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			testutil.Git(t, dir, append([]string{"rm", "-q"}, files...)...)
			testutil.Git(t, dir, "commit", "-q", "-m", "by hand")
		}
	}
	for _, tc := range []struct {
		name string
		// before is done in the studio before the sync, and then between its
		// commit and the read of the commit's ID.
		before, then func(t *testing.T, dir string)
		// push is whether the sync's push goes through, and made whether it had
		// something to commit.
		push, made bool
		says       []string
	}{
		{"other rules", nil, func(t *testing.T, dir string) { commitRules(t, dir, studioRule{"plain", "By hand.", forArchitect}) }, true, true, []string{pushed, config.StudioRulesFile}},
		{"other rules, and a push that fails", nil, func(t *testing.T, dir string) { commitRules(t, dir, studioRule{"plain", "By hand.", forArchitect}) }, false, true, []string{unpushed, config.StudioRulesFile}},
		{"other roles alone", nil, func(t *testing.T, dir string) { commitRules(t, dir, studioRule{"plain", "Checked.", forBuilder}) }, true, true, []string{pushed, config.StudioRuleRolesFile}},
		{"rules in no form that reads", nil, func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, config.StudioRulesFile), "- no ID\n")
			testutil.Git(t, dir, "commit", "-q", "-a", "-m", "by hand")
		}, true, true, []string{pushed, config.StudioRulesFile}},
		{"the rules' file gone", nil, remove(config.StudioRulesFile), true, true, []string{pushed, config.StudioRulesFile}},
		{"both files gone", nil, remove(config.StudioRulesFile, config.StudioRuleRolesFile), true, true, []string{pushed, config.StudioRulesFile, config.StudioRuleRolesFile}},
		{"a name that cannot be written", nameTaken, nil, true, true, []string{pushed}},
		{"a name that cannot be written, and a push that fails", nameTaken, nil, false, true, []string{unpushed}},
		{"a name that cannot be written, and nothing to commit", func(t *testing.T, dir string) {
			nameTaken(t, dir)
			commitRules(t, dir, drafted)
		}, nil, true, false, []string{pushed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, remote := indexSyncStudio(t)
			withCharter(t, "", nil)
			seams(t)
			writeRules(t, dir, inForce)
			runSync(t, false)
			writeRules(t, dir, drafted)
			if tc.before != nil {
				tc.before(t, dir)
			}
			kept := keptAt(t, dir)
			was, _ := instructions(t)
			afterCommit = func() {
				if tc.then != nil {
					tc.then(t, dir)
				}
				if !tc.push {
					if err := os.Rename(remote, remote+".gone"); err != nil {
						t.Fatal(err)
					}
				}
			}
			out, warned, err := trySync(t, false)
			if err == nil {
				t.Fatalf("the sync went through:\n%s%s", out, warned)
			}
			head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
			said := "had nothing to commit"
			if tc.made {
				said = "are committed"
			}
			testutil.SaysEach(t, "the error", err.Error(), append(tc.says, head, said, "not put in force", "stay as they were", "`saasy studio sync`")...)
			if got := strings.Contains(warned, "push failed"); got == tc.push {
				t.Errorf("why the push failed is said: %v\n%s", got, warned)
			}
			if tc.push && testutil.GitOut(t, remote, "rev-parse", "main") != head {
				t.Errorf("origin does not have %s", head)
			}
			if now := keptAt(t, dir); now != kept {
				t.Errorf("the commit kept moved from %s to %s", kept, now)
			}
			if now, _ := instructions(t); now != was {
				t.Errorf("AGENTS.md was written:\n%s", now)
			}
		})
	}
}

// nameTaken makes the name of the commit kept one that git cannot write: a
// ref stands under it, as under a folder.
func nameTaken(t *testing.T, dir string) {
	t.Helper()
	testutil.Git(t, dir, "update-ref", "-d", studioindex.SyncedRef)
	testutil.Git(t, dir, "update-ref", studioindex.SyncedRef+"/taken", "HEAD")
}

// What puts no rule in force moves no commit kept and leaves AGENTS.md as it
// was: a refusal of the rules, of the place they once stood, of another
// folder's file, of an index that
// cannot be written, and of the rules changed between their check and the
// commit, each after a pull that moved HEAD to origin's reworded rule; and
// `studio status` with its fetch.
func TestNothingButASyncThatGoesThroughMovesTheCommitKept(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause func(t *testing.T, dir string)
		says  []string
	}{
		{"the rules' old heading in the handbook", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, "blueprints/domain/layers/handbook.md"), "# Handbook\n\n## Rules\n\n- **Plain** (`plain`). Here too.\n")
		}, []string{"blueprints/domain/layers/handbook.md", "line 3", `"Rules"`, config.StudioRulesFile}},
		{"a decision's form", func(t *testing.T, dir string) {
			write(t, filepath.Join(dir, "blueprints/decisions/2026-01-03-example-unknown-field.md"), "---\nlayer: handbook\nstatus: intact\nowner: someone\n---\n# Unknown field\n")
		}, []string{"2026-01-03-example-unknown-field.md"}},
		{"an index it cannot write", func(t *testing.T, dir string) {
			for _, entry := range syncIndexEntries {
				writeEntry(t, dir, entry)
			}
			write(t, filepath.Join(dir, "tracks/index.md/keep"), "obstruct the write")
		}, []string{"tracks/index.md"}},
		{"the rules changed since their check", func(t *testing.T, dir string) {
			afterCheck = func() { writeRules(t, dir, studioRule{"plain", "After the check.", forArchitect}) }
		}, []string{config.StudioRulesFile, "changed since the check"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, seed, remote := indexSyncStudio(t)
			withCharter(t, "", nil)
			writeRules(t, dir, studioRule{"plain", "In force.", forArchitect})
			runSync(t, false)
			kept := keptAt(t, dir)
			was, _ := instructions(t)
			testutil.Git(t, seed, "pull", "-q", "origin", "main")
			writeRules(t, seed, studioRule{"plain", "As origin has it.", forArchitect})
			pushFromSeed(t, seed)
			theirs := testutil.GitOut(t, remote, "rev-parse", "main")
			stays := func(when string) {
				t.Helper()
				if now := keptAt(t, dir); now != kept {
					t.Errorf("%s moved the commit kept from %s to %s", when, kept, now)
				}
				if now, _ := instructions(t); now != was {
					t.Errorf("%s wrote AGENTS.md:\n%s", when, now)
				}
			}
			var out, warned bytes.Buffer
			root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
			RegisterCommands(root, &cli.Output{Stdout: &out, Stderr: &warned})
			root.SetArgs([]string{"studio", "status"})
			root.SetContext(t.Context())
			if err := root.Execute(); err != nil || testutil.GitOut(t, dir, "rev-parse", "refs/remotes/origin/main") != theirs {
				t.Fatalf("the status, which fetches: %v\n%s%s", err, out.String(), warned.String())
			}
			stays("`studio status`")

			t.Cleanup(func() { afterCheck = func() {} })
			tc.cause(t, dir)
			refused := refusedBy(t, tc.name)
			afterCheck = func() {}
			if head := testutil.GitOut(t, dir, "rev-parse", "HEAD"); head != theirs {
				t.Fatalf("the refused sync's pull left HEAD at %s, want origin's %s", head, theirs)
			}
			if len(refused) != 1 {
				t.Errorf("refused %v, want one problem", refused)
			}
			testutil.SaysEach(t, tc.name, refused[0].String(), tc.says...)
			stays("a refused sync")
		})
	}
}

// The rules' file is held to a tier of its own, past which the sync is refused
// naming its size, the tier, and a mend that is no folder, and keeps no
// commit; its roles' file is held to none.
func TestTheSyncRefusesTheRulesPastTheirTier(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	writeRules(t, dir, studioRule{"plain", "Long.\n" + strings.Repeat("\n  A line.\n", 60), forArchitect})
	write(t, filepath.Join(dir, config.StudioRuleRolesFile), strings.Repeat("# A line.\n", 500)+"[[rule]]\nid = \"plain\"\nroles = [\"architect\"]\n")
	refused := refusedBy(t, "the rules past their tier")
	if len(refused) != 1 || refused[0].Kind != studioindex.PastLimit || refused[0].File != config.StudioRulesFile {
		t.Fatalf("refused %v", refused)
	}
	testutil.SaysEach(t, "the refusal", refused[0].Text, "124 lines", "rules", "100")
	testutil.SaysEach(t, "its mend", refused[0].Mend, "what to do", "why", "skill", config.StudioRuleRolesFile)
	if strings.Contains(refused[0].Mend, "folder") || keptAt(t, dir) != "" {
		t.Errorf("the mend %q; the commit kept %q", refused[0].Mend, keptAt(t, dir))
	}
}

// The sync writes AGENTS.md alone of the workspace's three files, and leaves
// the other two as they are, whatever they hold. It says of the file what the
// charter's commands say: the default rules turned off and held, the project's
// rules the charter's file holds, an old ID that turns nothing off, and that
// the file is longer than Codex reads, naming the studio's rules to shorten.
func TestASyncWritesAGENTSAloneAndSaysWhatTheChartersCommandsDo(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	own := "# Town\n\n- **Held** (`held`). The charter's words.\n- **Ours** (`saasy-decisions`). Our way.\n\n" + strings.Repeat("A line of the project's own words.\n", 1000)
	withCharter(t, "\n[rules]\noff = [\"saasy-steps\", \"saasy-tracks\"]\n", map[string]string{charter.ArchitectInstructions: own})
	workspace := paths(t).Workspace("town")
	others := []string{policy.WorkspaceImport, policy.WorkspaceSettings}
	for _, name := range others {
		write(t, filepath.Join(workspace, name), "by hand\n")
	}
	writeRules(t, dir, studioRule{"held", "The studio's words.", forArchitect}, studioRule{"written", "Written.", forArchitect})
	out, warned := runSync(t, false)
	text, ids := instructions(t)
	if !strings.HasPrefix(text, own) || !slices.Contains(ids, "written") || strings.Contains(text, "The studio's words.") {
		t.Errorf("AGENTS.md holds the rules %q", ids)
	}
	for _, name := range others {
		if raw, err := os.ReadFile(filepath.Join(workspace, name)); err != nil || string(raw) != "by hand\n" {
			t.Errorf("the sync wrote %s: %q, %v", name, raw, err)
		}
	}
	var notes []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "note:") {
			notes = append(notes, line)
		}
	}
	if len(notes) != 3 || !strings.Contains(out, filepath.Join(workspace, policy.WorkspaceInstructions)) {
		t.Fatalf("the sync says:\n%s", out)
	}
	testutil.SaysEach(t, "what is off", notes[0], "[rules] off", "saasy-steps")
	testutil.SaysEach(t, "what is held", notes[1], charter.ArchitectInstructions, "saasy-decisions")
	testutil.SaysEach(t, "what is held of the project's", notes[2], charter.ArchitectInstructions, "the project's own rules", "held")
	testutil.SaysEach(t, "the warnings", warned, "saasy-tracks", "turns nothing off", "past 32768", "shorten the studio's "+config.StudioRulesFile)
	report := syncedRules(t)
	if len(report.Warnings) != 2 {
		t.Errorf("--json warns %q", report.Warnings)
	}
}

// A write of AGENTS.md that stops once the old file is being taken away is a
// warning that says the file may be missing or cut short, never that it stays
// as it was, and what writes it, which the next sync does.
func TestAWriteOfAGENTSThatStopsHalfWaySaysWhatIsLeft(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	withCharter(t, "", nil)
	writeRules(t, dir, studioRule{"plain", "In force.", forArchitect})
	file := filepath.Join(paths(t).Workspace("town"), policy.WorkspaceInstructions)
	if err := os.RemoveAll(file); err != nil {
		t.Fatal(err)
	}
	closed := filepath.Join(file, "closed")
	write(t, filepath.Join(closed, "held"), "in a folder nothing can be taken out of\n")
	if err := os.Chmod(closed, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	report := syncedRules(t)
	if len(report.Warnings) != 1 || report.Commit != keptAt(t, dir) {
		t.Fatalf("the sync, whose rules are in force all the same: %+v", report)
	}
	testutil.SaysEach(t, "the warning", report.Warnings[0], policy.WorkspaceInstructions, "may be missing or cut short", "next `saasy studio sync`", "permission denied")
	if strings.Contains(report.Warnings[0], "stays as it was") {
		t.Errorf("the warning says that the file was not touched: %s", report.Warnings[0])
	}
	if err := os.Chmod(closed, 0o755); err != nil {
		t.Fatal(err)
	}
	if report := syncedRules(t); len(report.Warnings) > 0 {
		t.Errorf("the next sync warns %q", report.Warnings)
	}
	if _, ids := instructions(t); !slices.Contains(ids, "plain") {
		t.Errorf("the next sync writes the rules %q", ids)
	}
}

// A charter that does not open is a warning of a sync that goes through, its
// rules in force all the same, and AGENTS.md stays as it was; so is a project
// with rules and no charter, while one with neither is told nothing. A commit
// kept that the clone no longer holds is mended by the sync, which warns that
// what changed since is not known and names nothing.
func TestASyncGoesThroughWhereTheWorkspaceCannotBeWritten(t *testing.T) {
	dir, _, _ := indexSyncStudio(t)
	if report := syncedRules(t); len(report.Warnings) > 0 {
		t.Errorf("a studio with no rules and no charter: %q", report.Warnings)
	}
	writeRules(t, dir, studioRule{"plain", "In force.", forArchitect})
	report := syncedRules(t)
	if len(report.Warnings) != 1 {
		t.Fatalf("rules and no charter: %q", report.Warnings)
	}
	testutil.SaysEach(t, "with no charter", report.Warnings[0], policy.WorkspaceInstructions, "stays as it was", "saasy charter init")

	withCharter(t, "", nil)
	was, _ := instructions(t)
	testutil.CharterCommit(t, paths(t).Charter("town"), map[string]string{charter.File: "no = \"charter\"\n"}, "broken")
	testutil.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "by hand")
	report = syncedRules(t)
	if head := testutil.GitOut(t, dir, "rev-parse", "HEAD"); len(report.Warnings) != 1 || report.Commit != head || keptAt(t, dir) != head {
		t.Fatalf("a charter that does not open: %+v", report)
	}
	testutil.SaysEach(t, "with a broken charter", report.Warnings[0], policy.WorkspaceInstructions, "stays as it was", charter.File)
	if now, _ := instructions(t); now != was {
		t.Errorf("AGENTS.md was written:\n%s", now)
	}

	testutil.CharterCommit(t, paths(t).Charter("town"), map[string]string{charter.File: testutil.CharterHead("tw")}, "mended")
	lost := strings.Repeat("a", 40)
	write(t, filepath.Join(dir, ".git", filepath.FromSlash(studioindex.SyncedRef)), lost+"\n")
	report = syncedRules(t)
	// git's own fetch may stop at the lost commit too, which the pull warns of.
	unknown := slices.DeleteFunc(slices.Clone(report.Warnings), func(w string) bool { return !strings.Contains(w, "rules changed") })
	if len(unknown) != 1 || report.Changed == nil || len(report.Changed) > 0 || keptAt(t, dir) != testutil.GitOut(t, dir, "rev-parse", "HEAD") {
		t.Fatalf("a commit kept that is lost: %+v", report)
	}
	testutil.SaysEach(t, "with a commit lost", unknown[0], "not known", lost)
	if report := syncedRules(t); len(report.Warnings) > 0 {
		t.Errorf("the sync after the one that mended it warns %q", report.Warnings)
	}
	if _, ids := instructions(t); !slices.Contains(ids, "plain") {
		t.Errorf("AGENTS.md holds %q", ids)
	}
}

package studio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

func TestTheSyncsHelpNamesTheChangedSkillsItRefuses(t *testing.T) {
	var help bytes.Buffer
	root := &cobra.Command{Use: "saasy"}
	root.SetOut(&help)
	RegisterCommands(root, &cli.Output{})
	root.SetArgs([]string{"studio", "sync", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(strings.Fields(help.String()), " ")
	testutil.SaysEach(t, "sync help", said,
		"refuses a skill", "SKILL.md", "adds or changes", "skills/architect/", "skills/builder/", "skills/shared/",
		"16384 bytes", "shell block", "link", "built-in skill", "budgets")
	_, skills, _ := strings.Cut(said, "refuses a skill")
	skills, tiers, _ := strings.Cut(skills, "It refuses as well")
	testutil.SaysEach(t, "the help on skills", skills, "64 characters", "a folder in a SKILL.md's")
	// What the tiers' text says of every file is not so of a skill.
	_, apart, _ := strings.Cut(tiers, "A SKILL.md past the byte limit")
	testutil.SaysEach(t, "the help on a skill beside the tiers", apart, "that limit alone", "whether or not a tier matches")
	_, held, _ := strings.Cut(tiers, "held at its staging")
	testutil.SaysEach(t, "the help on the staging", held, "each skill checked", "read to see whether it has a changed skill's name")
}

func TestSyncHelpNamesItsGeneratedIndexes(t *testing.T) {
	var help bytes.Buffer
	root := &cobra.Command{Use: "saasy"}
	root.SetOut(&help)
	RegisterCommands(root, &cli.Output{})
	root.SetArgs([]string{"studio", "sync", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"blueprints/decisions/index.md", "tracks/index.md", "research/index.md", "missing folder is skipped", "refuses a studio whose decisions break their format",
		"These are the kinds it refuses", "the board tracks/plan.md from tracks/plan.toml", "a depends-on naming no live track", "Explorations out of ID", "a goal or a gate not one line",
		"the ended list not TOML in its form", "an entry's ID, title, ending, date, note, or into", "a track's folder with no ended entry", "cannot be written,\nor the board",
		"blueprints/domain/layers/handbook.md", "cannot be opened", "the index of a folder it checks cannot be written", ".gitattributes",
		"a status or\n    keeps-guarantee value it does not take", "a short name another decision\n    has", "no first heading", "front matter that is not plain",
		"a character that draws nothing", "a link where a plain file\n    or folder belongs", "cannot be read", "holds more than 65536 entries",
		"blueprints/, blueprints/decisions/, blueprints/specs/, or tracks/", "a sequence of either, or a\nbisect", "a path unmerged",
		"blueprints/specs/index.md from the living specs", "old specs neither listed nor judged", "or living specs break theirs",
		"a living spec held to the project's spec template", "an item\n    under a heading that holds statements that is none", "a Test: line missing or naming no\n    test",
		"blueprints/specs/retired.toml, not TOML in its form", "a spec's\n    name or code changed, its last-number lowered", "a retired code taken\n    again",
		"each statement whose Test: line names the backlog\nticket that adds its test"} {
		if !strings.Contains(help.String(), want) {
			t.Errorf("help omitted %q: %s", want, help.String())
		}
	}
}

// The sync's help names its size and name refusals: what is judged, what is
// not, and each mend.
func TestTheSyncsHelpNamesItsSizeAndNameRefusals(t *testing.T) {
	var help bytes.Buffer
	root := &cobra.Command{Use: "saasy"}
	root.SetOut(&help)
	RegisterCommands(root, &cli.Output{})
	root.SetArgs([]string{"studio", "sync", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(strings.Fields(help.String()), " ")
	for _, want := range []string{
		"each file its commit adds or changes against the last synced commit (every file, where there is none) past the lines or the characters of the tier its path matches in the project's budgets.toml (the charter's, or saasy's own), a character a Unicode code point",
		"naming the file, its size, its tier, the tier's limits, and the mend for its kind of file: blueprints/index.md is kept a page of pointers",
		"the plan, tracks/plan.toml, is shrunk by ending, dropping, or merging tracks",
		"a living spec splits its area into two areas, each a living spec of its own name and code, a statement the last synced commit holds keeping its ID as it moves and one new since then numbered in the code of the spec it lands in, the old code listed in blueprints/specs/retired.toml where the last synced commit holds the spec, and a spec new since then written as two areas, each numbering its own",
		"a decision is written as two, or its status line cut to short pointers naming the decisions that revise it",
		"The project's handoff.md at the studio's top stays one file, never a folder",
		"Move what belongs to a track into that track's handoff", "cut the rest to what is current",
		"A track's file is cut to what is current",
		"A skill's SKILL.md moves detail into files beside it that it names, and its other files split into parts beside them",
		"Split any other file", "including blueprints/gotchas.md and files under criteria/ or blueprints/domain/",
		"into a folder of the same name with its index.md and its parts",
		"A file the change leaves alone is not judged, however large, nor one no tier matches or an index the sync writes; nor, by its size or its name, any file whose name ends in .remote, the <file>.remote copy a pull keeps among them, which the pull's merge commits",
		"The board, tracks/plan.md, is judged once written: past its tier, the refusal names tracks/plan.toml, to shrink by ending, dropping, or merging tracks, and the indexes the sync wrote stay in the folder uncommitted",
		"a name the last synced commit does not hold, a new file's or folder's or the new path of a renamed one, anywhere in the studio, longer than 64 characters, a file's counted without its extension: rename it within 64",
		"A name that commit holds is not judged, however long",
		"held at its staging to the bytes they read",
	} {
		_, rest, found := strings.Cut(said, want)
		if !found {
			t.Errorf("help omitted or misplaced %q: %s", want, help.String())
			continue
		}
		said = rest
	}
}

// The sync's help names the plan refused where the tracks' folder is,
// whatever its tracks; a release's and a stage's title not on one line; a
// file that is not UTF-8 or holds a control character; a synced plan or
// ended list that does not read, warned of; the list of commit hashes and
// pull request numbers, what it reads, what it skips, a file it cannot read
// warned of, what it counts, and that it warns; and the keys of its --json
// report.
func TestTheSyncsHelpNamesTheListAndItsReportsKeys(t *testing.T) {
	var help bytes.Buffer
	root := &cobra.Command{Use: "saasy"}
	root.SetOut(&help)
	RegisterCommands(root, &cli.Output{})
	root.SetArgs([]string{"studio", "sync", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(strings.Fields(help.String()), " ")
	for _, want := range []string{
		"the plan missing where the tracks' folder is, whatever its tracks",
		"a release's title and a stage's title not on one line",
		"a file that is not UTF-8 or holds a control character",
		"A plan or an ended list the last synced commit holds that does not read as its TOML is warned of, and nothing of it is compared in this sync, never as an empty file",
		"It warns, and never refuses, of each commit hash and pull request number",
		"A file or a folder it cannot read is a warning of its own, and a file that is not UTF-8 is skipped",
		"never a link's or a web address",
		"A hash is a word of 7 to 40 hexadecimal characters, or of 64, holding a letter and a digit, but one of 8, taken for a run's ID, one of 12, taken for a statement's fingerprint, and a ticket's ID",
		`a pull request number is a number after "pull request" or "pull requests", after "PR", or after a # with no letter or digit before it`,
		"Each file holding any is one warning, with its count of each",
		"Its --json report, a refusal's and a success's alike, holds warned, each problem it warned of with its kind, file, problem, and mend; warnings, the words of every other warning",
		"citations, each commit hash and pull request number with its kind (hash or pull-request), file, line, and text",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("help omitted %q: %s", want, help.String())
		}
	}
	// What the list reads stands before its "never", and what it skips after.
	_, list, _ := strings.Cut(said, "commit hash and pull request number in")
	list, _, _ = strings.Cut(list, "It reads")
	read, skips, _ := strings.Cut(list, "never")
	testutil.SaysEach(t, "what the list reads", read, "the studio's current text", "blueprints/index.md", "under blueprints/domain/ and criteria/", "each living spec",
		"blueprints/gotchas.md", "blueprints/gotchas/", "each decision's title at every sync", "whole text only in the sync that adds it", "tracks/ but a track's handoff.md",
		"rules/", "skills/", "workflows/", "subagents/")
	testutil.SaysEach(t, "what the list skips", skips, "the project's handoff.md", "research/", "results/", "a file the sync writes", "name ends in .remote")
	_, report, _ := strings.Cut(said, "A success's holds")
	testutil.SaysEach(t, "the report of a success", report, "rules_commit", "the commit kept", "rules_changed", "its id", "its change")
	for _, kind := range studioindex.RuleChangeKinds {
		testutil.SaysEach(t, "the report's changes", report, string(kind))
	}
}

// The sync's help shows a rule of the project's and its table, and says what
// goes with a rule and what goes to nobody, each kind of refusal of the two
// files, which commit a machine goes by and what puts no rule in force, and
// what the sync writes of the workspace and leaves of it where it cannot.
func TestTheSyncsHelpSaysWhatItChecksKeepsAndWritesOfTheRules(t *testing.T) {
	var help bytes.Buffer
	root := &cobra.Command{Use: "saasy"}
	root.SetOut(&help)
	RegisterCommands(root, &cli.Output{})
	root.SetArgs([]string{"studio", "sync", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(strings.Fields(help.String()), " ")
	testutil.SaysEach(t, "the help on the rules", said,
		"rules/project.md", "an item a rule", "- **Merge small** (`merge-small`).", "rules/roles.toml", "[[rule]]", `id = "merge-small"`, `roles = ["architect"]`, "builder, architect, inspector",
		"indented under an item goes with it", "given to nobody", "The architect is given its rules in the workspace", "a builder its own in each run's instructions", "the inspector is given none so far",
		"Editing or fetching a rule changes nothing", "its latest sync past the checks", "origin did not take the push", "`saasy project add` cloned them",
		"that are new", "gone", "in other words", "for other roles",
		"into the workspace's AGENTS.md", "between saasy's default rules and its safety rules", "touches no other file", "`saasy charter sync`", "your charter leaves out", "too long for Codex",
		"If your charter does not open", "cannot be put together", "keep the file you had", "missing or cut short", "the next sync writes it",
		"whose tracks, rules, or living specs break theirs", "rules/project.md is held to UTF-8 alone", "the handbook to neither",
		"rules/project.md keeps of each rule what to do and why", "going to the skill",
		"reads back from a commit", "rules/, blueprints/")
	_, refused, _ := strings.Cut(said, "; - in rules/project.md,")
	refused, _, _ = strings.Cut(refused, "a living spec held")
	words, rows, _ := strings.Cut(refused, "; - in rules/roles.toml,")
	testutil.SaysEach(t, "what is refused of the rules", words, "does not open as the example", "not lower-case words joined by hyphens", "past 64 characters", "another rule has", "a rule of saasy's own has or once had",
		"opens with saasy-", "inside a rule or a quote", "the spaces before it are taken off", "indented less than its text", "rules/roles.toml has no table for")
	testutil.SaysEach(t, "what is refused of their roles", rows, "not TOML", "no item of its own", "a second table", "without its id or its roles", "a role written twice", "saasy does not know",
		"any table or key but the example's", "small letters", "past 100 lines", "without the folder rules/", "refused nothing")
}

// What the list of commit hashes and pull request numbers finds is warned
// of, never refused, and so is a plan or an ended list of the last synced
// commit that does not read.
func TestTheSyncWarnsOfTheListAndOfASyncedFileThatDoesNotRead(t *testing.T) {
	cites := studioindex.Problem{Kind: studioindex.CitesHistory, File: "blueprints/index.md", Text: "it holds 1 commit hash and 0 pull request numbers", Mend: "point to it"}
	plan := studioindex.Problem{Kind: studioindex.SyncedUnread, File: "tracks/plan.toml", Text: "the last synced commit's plan does not read", Mend: "keep it reading"}
	shape := studioindex.Problem{Kind: studioindex.Shape, File: "tracks/ended.toml", Text: "it does not read as the ended list", Mend: "write it"}
	refused, warned := sortProblems([]studioindex.Result{{Problems: []studioindex.Problem{plan, shape}}}, studioindex.Result{Problems: []studioindex.Problem{cites}})
	if !slices.Equal(refused, []studioindex.Problem{shape}) || !slices.Equal(warned, []studioindex.Problem{plan, cites}) {
		t.Errorf("refused %v, warned %v", refused, warned)
	}
}

// A failed read of the last synced commit is mended by its cause: a folder
// or a file there past what the read takes by a commit that shrinks it, made
// by hand and pushed where the commit is origin's, each named written out;
// anything else by looking for a missing or damaged object.
func TestTheMendOfAFailedReadOfTheLastSyncedCommitFitsItsCause(t *testing.T) {
	origin, own := studioindex.Synced{Where: "origin's last commit", Origin: true}, studioindex.Synced{Where: "the studio's last commit"}
	dot := string(rune(0x200b))
	shown := `\` + "u{200b}"
	for _, tc := range []struct {
		name string
		err  error
		s    studioindex.Synced
		says []string
	}{
		{"a folder past the bound", fmt.Errorf("reading: %w", &vcs.TreeBoundError{Folder: "tracks" + dot, Max: 65536}), origin,
			[]string{"the folder tracks" + shown + " holds more there than the 65536 entries", "must be made by hand and pushed to origin"}},
		{"the top past the bound", &vcs.TreeBoundError{Max: 65536}, own, []string{"the studio's top folder holds more there", "must be made by hand"}},
		{"a file past its bound", fmt.Errorf("reading: %w", &vcs.TooLargeError{Type: "blob", Path: "tracks/plan" + dot + ".md", Max: 1 << 20}), origin,
			[]string{"the file tracks/plan" + shown + ".md is larger there than the 1048576 bytes", "must be made by hand and pushed to origin"}},
		{"an object missing", errors.New("the tree abc is not in the repository"), own, []string{"`git fsck` in /studio", "a fresh clone"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mend := mendSynced(tc.err, tc.s, "/studio")
			for _, said := range tc.says {
				if !strings.Contains(mend, said) {
					t.Errorf("%q does not say %q", mend, said)
				}
			}
			if strings.Contains(mend, dot) || (tc.s.Origin != strings.Contains(mend, "pushed")) {
				t.Errorf("%q", mend)
			}
		})
	}
}

// What a check finds refuses the sync, but a track's folder waiting for its
// deletion, which it warns of, and what the research's builder finds warns;
// a problem every builder finds, a studio that cannot be opened, is said
// once.
func TestTheSyncRefusesEachCheckedProblemOnceAndWarnsOfTheRest(t *testing.T) {
	studio := studioindex.Problem{Kind: studioindex.Unreadable, File: ".", Text: "the studio's folder could not be opened", Mend: "make it a plain folder"}
	waiting := studioindex.Problem{Kind: studioindex.WaitingDeletion, File: "tracks/old/track.md", Text: "waits", Mend: "delete it"}
	field := studioindex.Problem{Kind: studioindex.UnknownField, File: "tracks/one/track.md", Text: "a field", Mend: "take it out"}
	place := studioindex.Problem{Kind: studioindex.OldPlace, File: "blueprints/criteria", Text: "it still holds files", Mend: "move it"}
	report := studioindex.Problem{Kind: studioindex.NotPlain, File: "research/one.md", Text: "no front matter", Mend: "add it"}
	refused, warned := sortProblems(
		[]studioindex.Result{{Problems: []studioindex.Problem{studio}}, {Problems: []studioindex.Problem{studio, waiting, field}}, {Problems: []studioindex.Problem{studio, place}}},
		studioindex.Result{Problems: []studioindex.Problem{studio, report}})
	if !slices.Equal(refused, []studioindex.Problem{studio, field, place}) || !slices.Equal(warned, []studioindex.Problem{waiting, report}) {
		t.Errorf("refused %v, warned %v", refused, warned)
	}
}

// A statement whose Test: line names the backlog ticket that adds its test
// is warned of, refusing nothing; every other problem of the living specs
// refuses the sync.
func TestTheSyncWarnsOfATestOwedAndRefusesTheSpecsOtherProblems(t *testing.T) {
	owed := studioindex.Problem{Kind: studioindex.TestOwed, File: "blueprints/specs/runner.md", Text: "line 9: the statement EXA-2 has no test yet", Mend: "write it"}
	form := studioindex.Problem{Kind: studioindex.StatementForm, File: "blueprints/specs/runner.md", Text: "line 7: no statement", Mend: "open it with its ID"}
	refused, warned := sortProblems([]studioindex.Result{{Problems: []studioindex.Problem{owed, form}}})
	if !slices.Equal(refused, []studioindex.Problem{form}) || !slices.Equal(warned, []studioindex.Problem{owed}) {
		t.Errorf("refused %v, warned %v", refused, warned)
	}
}

// The sync's help says the two places it refuses, each with where what stands
// there goes, and that nothing else of the handbook is judged; of the rules
// the handbook once held it says no more. The old folder of the criteria is
// named there alone.
func TestTheSyncsHelpSaysWhichOldPlacesItRefuses(t *testing.T) {
	var help bytes.Buffer
	root := &cobra.Command{Use: "saasy"}
	root.SetOut(&help)
	RegisterCommands(root, &cli.Output{})
	root.SetArgs([]string{"studio", "sync", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(strings.Fields(help.String()), " ")
	_, places, _ := strings.Cut(said, "These are the kinds it refuses")
	places, _, _ = strings.Cut(places, "a decision's file name")
	criteria, handbook, _ := strings.Cut(places, "a level-two heading Rules")
	testutil.SaysEach(t, "the help on the criteria's old folder", criteria, "a file anywhere under blueprints/criteria/", "move the folder to criteria/", "the studio's top", "holds no file is refused nothing")
	testutil.SaysEach(t, "the help on the handbook's old heading", handbook, "in any letter case", "blueprints/domain/layers/handbook.md", "a .md file directly in blueprints/domain/layers/handbook/",
		"move its rules to rules/project.md", "its table in rules/roles.toml", "take the heading out", "Nothing else of the handbook is judged")
	if n := strings.Count(said, "blueprints/criteria"); n != 1 {
		t.Errorf("the help names the criteria's old folder %d times, want once, in its refusal", n)
	}
	for _, gone := range []string{"handbook rule", "## Rules", "handbook none of whose files"} {
		if strings.Contains(said, gone) {
			t.Errorf("the help still says %q of the handbook", gone)
		}
	}
}

// The sync's text names a move within a section, one between sections, a
// placement, and an unplacement, each in its words.
func TestTheSyncNamesEachKindOfMoveInItsWords(t *testing.T) {
	var out bytes.Buffer
	printMoves(&out, cli.Palette{}, []studioindex.Move{{Track: "aa", From: "Doing", To: "Doing"}, {Track: "cc", From: "Doing", To: "Next"}, {Track: "ee", To: "Roadmap"}, {Track: "dd", From: "Roadmap"}})
	if want := "  moved aa within Doing\n  moved cc from Doing to Next\n  placed ee in Roadmap\n  unplaced dd, which was in Roadmap\n"; out.String() != want {
		t.Errorf("the moves:\n%s\nwant:\n%s", out.String(), want)
	}
}

// The folders the sync reads back from a commit are each on the path of the
// decisions', the tracks', the specs', and the rules' folders, each once, the
// studio's top first.
func TestTheSyncedFoldersAreOnThePathOfEachFolderItReads(t *testing.T) {
	if got := syncedFolders(); !slices.Equal(got, []string{"", "blueprints", "blueprints/decisions", "tracks", "blueprints/specs", "rules"}) {
		t.Errorf("synced folders %q", got)
	}
}

// pending stands in for the studio's repository: the commits origin does not
// have, and what counting them and pushing them answer.
type pending struct {
	unpushed int
	count    error
	push     error
	pushes   int
}

func (p *pending) Unpushed(context.Context) (int, error) { return p.unpushed, p.count }

func (p *pending) Push(context.Context) error {
	p.pushes++
	if p.push == nil {
		p.unpushed = 0
	}
	return p.push
}

// A sync pushes whatever origin does not have, whether or not it committed
// anything itself, and pushes nothing when origin has it all. A push that
// fails is a vcs.PushError, the caller's warning, and nothing is said to have
// gone.
func TestASyncPushesWhatOriginDoesNotHave(t *testing.T) {
	failed := &vcs.PushError{Err: errors.New("origin did not answer")}
	broken := errors.New("rev-list failed")
	for _, tc := range []struct {
		name       string
		repo       pending
		wantPushed int
		wantPushes int
		wantErr    error
	}{
		{"level with origin", pending{}, 0, 0, nil},
		{"one commit an earlier sync kept", pending{unpushed: 1}, 1, 1, nil},
		{"two commits, in one push", pending{unpushed: 2}, 2, 1, nil},
		{"the push fails again", pending{unpushed: 1, push: failed}, 0, 1, failed},
		{"no origin", pending{unpushed: 1, push: vcs.ErrNoRemote}, 0, 1, nil},
		{"the count fails", pending{count: broken}, 0, 0, broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := tc.repo
			pushed, err := pushPending(context.Background(), &repo)
			if pushed != tc.wantPushed || repo.pushes != tc.wantPushes || !errors.Is(err, tc.wantErr) {
				t.Errorf("pushed %d in %d push(es), err %v; want %d in %d, err %v", pushed, repo.pushes, err, tc.wantPushed, tc.wantPushes, tc.wantErr)
			}
		})
	}
}

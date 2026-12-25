// Package studio syncs a project's studio repo with the same pull-before,
// push-after code records use. Only the Chief triggers it, by running the
// command: never saasy's own writes, and never a hook, because pushing is
// what makes a draft official.
package studio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/skill"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/subagent"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// RegisterCommands adds `studio sync` and `studio status` to the root.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var project, message string
	sync := &cobra.Command{
		Use:   "sync",
		Short: "Pull the studio, check it, write its indexes, commit every local change, and push",
		Long: fmt.Sprintf(`Pull the project's studio repo, keeping the local version of any file both
sides changed and saving the remote version beside it as <file>.remote, then
check the studio against saasy's formats, write %s, %s, and %s from their
files' front matter, the board %s from %s and the
tracks' front matter, and %s from the living specs, none
while the specs' folder holds none, its old specs neither listed nor judged
(a missing folder is skipped), commit every local change and push. Run it
once you have read what changed, typically at a review stop; -m sets the
commit message. Nothing runs it automatically. Its report names each track
whose place in %s moved since origin's last commit. It then
installs the Architect's skills, the tool's and the studio's, into the
project's workspace, and the studio's subagents, the definitions in
%s/, into its .claude/agents/, each with saasy's safety rules after
it. A definition saasy refuses (a field it does not take, or the name of
saasy's own, of a built-in agent, or of a role) is a warning: none is
installed then, and every one saasy installed before is taken out.

A project can have rules of its own, given to its roles beside saasy's. Write
them as lists in %s, an item a rule:

  - **Merge small** (`+"`merge-small`"+`). What to do, and why.

and say in %s who is given each, any of %s:

  [[rule]]
  id = "merge-small"
  roles = ["architect"]

What is indented under an item goes with it, and what you write between the
lists, a heading or a note, is given to nobody. The architect is given its
rules in the workspace, and a builder its own in each run's instructions; the
inspector is given none so far. Editing or fetching a rule changes nothing
for anyone: this machine goes by the rules as its latest sync past
the checks committed them, even if origin did not take the push, or, before
its first, as `+"`saasy project add`"+` cloned them. The report therefore lists what
the sync changed: the rules that are new, gone, or in other words, and those
now for other roles.

The sync next puts the architect's rules into the workspace's AGENTS.md,
between saasy's default rules and its safety rules. It touches no other file
there but the skills and subagents above, and tells you what
`+"`saasy charter sync`"+` would: which rules your charter leaves out, and that
AGENTS.md is too long for Codex to read whole. If your charter does not open,
or AGENTS.md cannot be put together from it, you are warned and keep the file
you had. If writing it breaks off midway, the warning says that it may be
missing or cut short, and the next sync writes it.

Before its pull it refuses, changing nothing, a studio whose git folder shows
a merge, a rebase, an am, a cherry-pick, a revert, a sequence of either, or a
bisect under way, or whose index holds a path unmerged, whatever left it,
naming how to finish it and how to abort it. Where it cannot read the last
synced commit it stops before writing any index, naming how to mend it.

It refuses a studio whose decisions break their format, or whose tracks,
rules, or living specs break theirs, and one that still keeps its criteria or
its rules at a place the layout has left. These are the kinds it refuses:
  - a file anywhere under %s/, where the criteria once were:
    move the folder to %s/, at the studio's top. Nothing in the old folder
    is read as criteria, and one that holds no file is refused nothing;
  - a level-two heading Rules, in any letter case, in the handbook,
    %s or a .md file directly in
    %s, where the project's rules once stood:
    move its rules to %s, each with its table in
    %s, and take the heading out. Nothing else of the handbook is
    judged but that each of its files can be read;
  - a decision's file name, a field it lacks or does not know, a status or
    keeps-guarantee value it does not take, a short name another decision
    has, no first heading, or a revises whose two ends do not match, that
    names its own decision, or that is in a cycle of revisions;
  - a track's folder name, a field it lacks or does not know, or a value it
    does not take; a depends-on naming no live track, its own track, or a
    cycle, or left on an opened track; a builds-on with no ended entry; a
    closed or dropped track with no ended entry of a matching ending;
  - the plan missing where the tracks' folder is, whatever its tracks, or
    not TOML in its form: a key it does not have or not in lower case,
    releases and stages at its top at once, a release with no title or no
    stage, a stage with no title, goal, or gate, a release's title and a
    stage's title not on one line, a goal or a gate not one line,
    Explorations out of ID order; a placement naming no track's folder or
    given twice, a live track not placed, or a track in a section its status
    does not take or above a track it depends on;
  - the ended list not TOML in its form: a key it does not have or not in
    lower case, an entry's ID, title, ending, date, note, or into missing or
    not as it takes, an ID in two entries, entries out of order, or an
    entry whose ID a live track uses;
  - what the last synced commit holds (origin's last commit, or the studio's
    own where it has no remote) and the studio lacks: a decision ID, an ended
    entry, or a track's folder with no ended entry;
  - in %s, an item that does not open as the example above does;
    a name in its parentheses that is not lower-case words joined by
    hyphens, that runs past %d characters, that another rule has, that a
    rule of saasy's own has or once had, or that opens with saasy-, which is
    refused in an item inside a rule or a quote as well; an item that would
    read otherwise once the spaces before it are taken off, as one with a
    line indented less than its text can; and an item %s has no table for;
  - in %s, text that is not TOML; a table for something that is
    no item of its own there, a second table for one item, or a table
    without its id or its roles; a role written twice, or that saasy does
    not know; any table or key but the example's, which are in small
    letters; and a value that runs past %d lines. A studio
    without the folder %s/ is refused nothing for want of it;
  - a living spec held to the project's spec template, as preflight holds
    it: a field it lacks or does not know, a code or a last-number it does
    not take, a level-two heading missing, twice, out of order, or none of
    the template's, no purpose or table of contents before them, an item
    under a heading that holds statements that is none, a statement's ID in
    bold elsewhere, a candidate's ID, one ID twice, a statement holding a
    block but its paragraph and its sub-items, a block between statements
    but a paragraph or an HTML comment, a Test: line missing or naming no
    test; a code or a statement ID two specs hold; a folder of the specs'
    folder whose name is no S-number, which no old spec's is; and the
    retired codes' list, %s, not TOML in its form,
    or a code listed twice;
  - what the last synced commit makes final of the living specs: a spec's
    name or code changed, its last-number lowered, a new statement numbered
    at or below it, a statement of another code that did not move there at
    a split or whose code is no spec's and not retired, a retired code taken
    again or taken off the retired codes' list the last synced commit
    holds, or a spec removed while a statement of it stands in no other or
    its code is not retired;
  - in any of these, front matter that is not plain key: value lines, a
    name holding a character that draws nothing, a link where a plain file
    or folder belongs, a file that is not UTF-8 or holds a control
    character (%s is held to UTF-8 alone, and the handbook to
    neither), a file that cannot be read, or a folder that
    cannot be opened as a plain folder, the studio's own among them.
It then names each problem, its file, and how to mend it, writes no index,
commits and pushes nothing, and exits 1; the pull has run. It refuses too,
committing nothing, where the index of a folder it checks cannot be written,
or the board; where a folder it reads back from a commit, the studio's top,
%s, %s, %s, %s, or %s,
holds more than %d entries, the most it reads of a folder; and where a file
it checked is staged otherwise than it was read: written after the check,
or changed or left out by a rule of the studio's .gitattributes or an
ignore rule. A research report it cannot read is left out of its index with
a warning, a closed or dropped track's folder waiting for its deletion is
warned of, and so is each statement whose Test: line names the backlog
ticket that adds its test. A plan or an ended list the last synced commit
holds that does not read as its TOML is warned of, and nothing of it is
compared in this sync, never as an empty file: the next sync compares
against the file as it stands.

Before writing any index, it refuses a skill saasy would refuse at install
or launch if the change adds or changes its SKILL.md under one of the folders
whose skills a session is given: %s.
The file must fit in %d bytes whatever the budgets allow. Give it only a
name matching its folder, of at most %d characters, and a one-line
description in front matter, then text with no shell block. Use plain files
and folders. A link in their place, a folder in a SKILL.md's, or a name the
same role gets twice, including a built-in skill's name, stops the sync. A
change beside SKILL.md leaves the skill unchecked. A skill already synced can
still cause an install warning after the push.

It refuses as well, before it writes any index, each file its commit adds or
changes against the last synced commit (every file, where there is none)
past the lines or the characters of the tier its path matches in the
project's %s (the charter's, or saasy's own), a character a Unicode
code point, naming the file, its size, its tier, the tier's limits, and the
mend for its kind of file: %s is kept a page of pointers, its
detail moved into the files it points to; %s keeps of each
rule what to do and why, the steps of one kind of work going to the skill
for it; the plan, %s, is shrunk
by ending, dropping, or merging tracks; a living spec splits its area into
two areas, each a living spec of its own name and code, a statement the last
synced commit holds keeping its ID as it moves and one new since then
numbered in the code of the spec it lands in, the old code listed in
%s where the last synced commit holds the spec, and a
spec new since then written as two areas, each numbering its own; a
decision is written as two, or its status line cut to short pointers naming
the decisions that revise it. The project's %s at the studio's top stays
one file, never a folder. Move what belongs to a track into that track's
handoff and cut the rest to what is current. A track's file is cut to what
is current. A skill's SKILL.md moves detail into files beside it that it
names, and its other files split into parts beside them. Split any other
file, including %s and files under %s/ or %s/,
into a folder of the same name with its %s and its parts. A file the change
leaves alone is not judged, however large, nor one no tier matches or an
index the sync writes; nor, by its size or its name, any file whose name
ends in .remote, the <file>.remote copy a pull keeps among them, which the
pull's merge commits. A SKILL.md past the byte limit above is named by that
limit alone, and by no tier's, and a changed skill is checked as one whether
or not a tier matches it. The board, %s, is judged once written: past its tier, the refusal
names %s, to shrink by ending, dropping, or merging tracks,
and the indexes the sync wrote stay in the folder uncommitted. It refuses a name the
last synced commit does not hold, a new file's or folder's or the new path of
a renamed one, anywhere in the studio, longer than %d characters, a file's
counted without its extension: rename it within %d. A name that commit holds
is not judged, however long. Each file the size limits judged is held at its
staging to the bytes they read, as the checked folders' files are, and so is
each skill checked, and each one read to see whether it has a changed skill's
name, where git stages it.

It warns, and never refuses, of each commit hash and pull request number in
the studio's current text: %s, every file under %s/
and %s/, each living spec, %s and its folder of
parts, %s/, each decision's title at every sync and a decision's whole
text only in the sync that adds it, every file under %s/ but a track's
%s, and every file under %s/, %s/, %s/, and %s/. It never lists
citations in the project's %s at the studio's top, %s/, %s/,
a file the sync writes, or any file whose name ends in .remote. It reads a
Markdown file's text and code spans, never a link's or a web address, and
any other file as plain lines. A file or a folder it cannot read is a
warning of its own, and a file that is not UTF-8 is skipped. A hash is a
word of 7 to 40 hexadecimal characters, or of 64, holding a letter and a
digit, but one of 8, taken for a run's ID, one of 12, taken for a
statement's fingerprint, and a ticket's ID; a pull request number is a
number after "pull request" or "pull requests", after "PR", or after a #
with no letter or digit before it. Each file holding any is one warning,
with its count of each.

Its --json report, a refusal's and a success's alike, holds warned, each
problem it warned of with its kind, file, problem, and mend; warnings, the
words of every other warning (the pull's, the push's, the skills' and the
subagents' installs', and those of the rules and of AGENTS.md); and
citations, each commit hash and pull request number with its kind (hash or
pull-request), file, line, and text. A refusal's report holds refused too,
each problem with the same keys. A success's holds rules_commit, the commit
kept as the one last synced here, and rules_changed, each change of a rule
with its id and its change: added, removed, reworded, or roles.`, path.Join(config.StudioDecisionsDir, config.StudioIndexFile),
			path.Join(config.StudioTracksDir, config.StudioIndexFile), path.Join(config.StudioResearchDir, config.StudioIndexFile),
			path.Join(config.StudioTracksDir, config.StudioBoardFile), path.Join(config.StudioTracksDir, config.StudioPlanFile),
			path.Join(config.StudioBlueprintsDir, config.StudioSpecsIndexFile),
			path.Join(config.StudioTracksDir, config.StudioPlanFile), config.StudioSubagentsDir,
			config.StudioRulesFile, config.StudioRuleRolesFile, strings.Join(templates.Roles, ", "),
			config.StudioOldCriteriaDir, config.StudioCriteriaDir,
			config.StudioHandbookFile, config.StudioHandbookDir+"/", config.StudioRulesFile, config.StudioRuleRolesFile,
			config.StudioRulesFile, studioindex.MaxName, config.StudioRuleRolesFile, config.StudioRuleRolesFile, studioindex.MaxValueLines, config.StudioRulesDir,
			path.Join(config.StudioBlueprintsDir, config.StudioRetiredFile), config.StudioRulesFile,
			config.StudioRulesDir+"/", config.StudioBlueprintsDir+"/", config.StudioDecisionsDir+"/", specsDir+"/", config.StudioTracksDir+"/", vcs.MaxFolderEntries,
			handedSkillFolders(), skill.Max, skill.MaxName,
			templates.BudgetsFile, path.Join(config.StudioBlueprintsDir, config.StudioIndexFile), config.StudioRulesFile, path.Join(config.StudioTracksDir, config.StudioPlanFile),
			path.Join(config.StudioBlueprintsDir, config.StudioRetiredFile), config.StudioHandoffFile,
			config.StudioGotchasFile, config.StudioCriteriaDir, config.StudioDomainDir, config.StudioIndexFile, path.Join(config.StudioTracksDir, config.StudioBoardFile),
			path.Join(config.StudioTracksDir, config.StudioPlanFile), studioindex.MaxName, studioindex.MaxName,
			path.Join(config.StudioBlueprintsDir, config.StudioIndexFile), config.StudioDomainDir, config.StudioCriteriaDir,
			config.StudioGotchasFile, config.StudioGotchasDir, config.StudioTracksDir, config.StudioHandoffFile, config.StudioRulesDir, config.StudioSkillsDir, config.StudioWorkflowsDir, config.StudioSubagentsDir,
			config.StudioHandoffFile, config.StudioResearchDir, config.StudioResultsDir),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := config.Root()
			if err != nil {
				return err
			}
			p := config.Paths{Root: root}
			cfg, err := config.Read(p)
			if err != nil {
				return err
			}
			name, proj, err := config.ProjectFor(cfg, project)
			if err != nil {
				return err
			}
			repo, err := open(cmd.Context(), p, name, proj)
			if err != nil {
				return err
			}
			dir, machine := repo.Dir, ticket.Machine()
			// A merge or a rebase left half done by hand would be aborted or
			// committed over by the pull, and the work in it lost; a conflict
			// another command left in the index would be taken for origin's.
			if err := repo.NothingInProgress(cmd.Context()); err != nil {
				return fmt.Errorf("%w. Nothing was pulled, written, committed, or pushed: run `saasy studio sync` again once it is finished or aborted", err)
			}
			// The two sides alone: no merge base is found or read for it. The
			// studio is a session's to write, so origin's copy is put in place
			// as an index is, never written through a link planted there.
			res, err := repo.Pull(cmd.Context(), vcs.SidesFunc(func(file string, _, theirs []byte) ([]byte, []string, error) {
				keep := file + ".remote"
				if _, err := studioindex.Replace(dir, keep, theirs); err != nil {
					return nil, nil, err
				}
				return nil, []string{keep}, nil
			}))
			if err != nil && !errors.Is(err, vcs.ErrNoRemote) {
				return err
			}
			warn := &warnings{out: out}
			if res.Warning != "" {
				warn.text(res.Warning)
			}
			// What the checks compare with is read once, from the one last
			// synced commit.
			last, err := studioindex.LastSynced(cmd.Context(), repo)
			var syncedIDs []string
			var tracksAt studioindex.TracksAt
			var specsAt studioindex.SpecsAt
			var change studioindex.Change
			if err == nil {
				syncedIDs, err = decisionIDs(cmd.Context(), repo, last)
			}
			if err == nil {
				tracksAt, err = trackIDs(cmd.Context(), repo, last)
			}
			if err == nil {
				specsAt, err = syncedSpecs(cmd.Context(), repo, last)
			}
			if err == nil {
				change, err = studioindex.ChangeSince(cmd.Context(), repo, last)
			}
			if err != nil {
				return fmt.Errorf("%w. The sync holds the studio to what its last synced commit holds, so it stopped before writing any index or committing: %s, then run `saasy studio sync` again", err, mendSynced(err, last, dir))
			}
			// The living specs are held to the project's spec template, the
			// charter's or the built-in, read only where one stands.
			form := func() (studioindex.SpecForm, error) { return specForm(cmd.Context(), p, name, proj) }
			// The size limits, from the same charter, read once, where a file
			// is first judged by them.
			var limits struct {
				read    bool
				budgets templates.Budgets
				err     error
			}
			budgets := func() (templates.Budgets, error) {
				if !limits.read {
					limits.budgets, limits.err = charterBudgets(cmd.Context(), p, name, proj)
					limits.read = true
				}
				return limits.budgets, limits.err
			}
			// saasy's own rules' IDs, which no rule of the project's takes, as
			// this binary holds them: its safety rules', its default rules',
			// and the ones an older saasy had, which may lack the prefix the
			// others open with.
			builtinRules, err := readBuiltinRules()
			if err != nil {
				return fmt.Errorf("saasy's own rules' IDs could not be read from the texts this saasy carries, so the sync stopped before writing any index: %w", err)
			}
			// The checked folders' results first, then the skill, size and
			// name checks. A check's problem refuses the sync, the research's
			// warns, and so does the list of commit hashes and pull request
			// numbers, which refuses nothing.
			checkedRules := studioindex.Rules(dir, builtinRules)
			built := []studioindex.Result{studioindex.Decisions(dir, syncedIDs), studioindex.Tracks(dir, tracksAt), studioindex.OldPlaces(dir), checkedRules,
				studioindex.Specs(dir, form, specsAt), studioindex.Limits(dir, change, budgets), studioindex.Research(dir)}
			checked, tracks := built[:6], built[1]
			cited := studioindex.Citations(dir, change)
			warn.cited = cited.Hits
			refused, warned := sortProblems(checked, built[6], studioindex.Result{Problems: cited.Problems})
			for _, p := range warned {
				warn.problem(p)
			}
			if len(refused) > 0 {
				return refuse(out, warn, dir, res, refused, "the studio breaks saasy's formats in %d place(s), so no index was written, and nothing was committed or pushed")
			}
			indexes := []string{}
			var failed []studioindex.Problem
			for i := range built {
				built[i].Write(dir)
				indexes = append(indexes, built[i].Changed...)
				for _, p := range built[i].Problems {
					switch {
					case p.Kind != studioindex.WriteFailed:
					case i < len(checked):
						failed = append(failed, p)
					default:
						warn.problem(p)
					}
				}
			}
			// An index of a checked folder that the sync did not write would
			// be committed unchecked.
			if len(failed) > 0 {
				return refuse(out, warn, dir, res, failed, "%d index(es) of the folders the sync checks could not be written, so nothing was committed or pushed, and the indexes it wrote stay in the folder uncommitted")
			}
			// The board is written from the plan, so a board past its limit is
			// mended in the plan.
			if past := studioindex.BoardLimit(tracks, change, budgets); len(past) > 0 {
				return refuse(out, warn, dir, res, past, "%d file the sync wrote, the board, is past its size limit, so nothing was committed or pushed, and the indexes it wrote stay in the folder uncommitted")
			}
			// A folder the next sync reads from the last synced commit, past
			// what that read takes, would stop every sync after this one before
			// its checks, and the rules' folder would stop this one after its
			// commit. Counted once the indexes are in.
			if crowded := studioindex.Crowded(dir, syncedFolders(), vcs.MaxFolderEntries); len(crowded) > 0 {
				return refuse(out, warn, dir, res, crowded, "%d folder(s) the sync reads back from a commit of the studio hold more entries than it reads, so nothing was committed or pushed, and the indexes it wrote stay in the folder uncommitted")
			}
			if message == "" {
				message = "studio sync from " + machine
			}
			afterCheck()
			committed, err := repo.CommitChecked(cmd.Context(), message, func(ctx context.Context) error {
				return stagedAsChecked(ctx, repo, dir, checked...)
			})
			if u := (*unchecked)(nil); errors.As(err, &u) {
				refusal := refuse(out, warn, dir, res, u.problems, "the studio changed while the sync ran, or git stages a file otherwise than it stands, in %d place(s) since its check: the staging was undone, nothing else was committed or pushed, and the indexes it wrote stay in the folder uncommitted")
				if err != error(u) {
					// The staging could not be undone: what git said of it follows.
					return fmt.Errorf("%w. %v", refusal, err)
				}
				return refusal
			}
			if err != nil {
				return err
			}
			afterCommit()
			commit := syncCommit{repo: repo, made: committed}
			if commit.id, err = repo.Head(cmd.Context()); err != nil {
				return fmt.Errorf("the sync could not read which commit it left the studio at, so it pushed nothing and put none of the project's rules in force: %w. Any commit it made stays: run `saasy studio sync` again once that is mended", err)
			}
			beforePush()
			pushed, err := pushPending(cmd.Context(), commit)
			var pe *vcs.PushError
			if errors.As(err, &pe) {
				warn.text(pe.Error())
				err = nil
			}
			if err != nil {
				return fmt.Errorf("%s. The push stopped, and none of the project's rules it holds were put in force: %w. Run `saasy studio sync` again once that is mended", commit.done(), err)
			}
			commit.atOrigin = pe == nil
			// What the studio's branch holds that origin lacks, a commit made by
			// hand since the sync's own among it.
			unpushed, _ := repo.Unpushed(cmd.Context())
			// From here the sync has gone through, a failed push included: the
			// rules a person has just synced are in force on this machine.
			rules, err := putInForce(cmd.Context(), commit, checkedRules, warn)
			if err != nil {
				return err
			}
			if pe != nil {
				rules.warnUnpushed(cmd.Context(), repo, warn)
			}
			// The Architect's skills reach its sessions from here: a sync is
			// the Chief's word that the studio's local changes have been read,
			// so this is when the workspace's copies are brought in line with
			// it. What the pull just brought in has not been read yet; for
			// that, the guard is that every installed file is one skill.Load
			// generated. A refused skill leaves the copies as they were.
			skills, err := charter.InstallArchitectSkills(p, name)
			if err != nil {
				// Its words name folders and files as they are on disk.
				warn.text("the Architect's skills were not installed into the workspace: " + cli.WrittenOut(err.Error()))
				skills = &skill.InstallResult{Installed: []string{}, Removed: []string{}}
			}
			// The studio's subagents, by the same word, each with the safety
			// rules: a refused one takes out every definition saasy installed,
			// so that none stays with older safety rules.
			subagents, err := charter.At(p, name, proj).InstallSubagents()
			warning := charter.SubagentsWarning(subagents, err)
			if warning != "" {
				warn.text(warning)
			}
			if subagents == nil {
				subagents = &subagent.InstallResult{Installed: []string{}, Removed: []string{}}
			}
			instructions, notes := writeInstructions(cmd.Context(), p, name, proj, rules.any, warn)
			moved := tracks.Moves
			if moved == nil {
				moved = []studioindex.Move{}
			}
			report := map[string]any{
				"studio":              dir,
				"pulled":              res.Updated,
				"conflicts":           res.Conflicts,
				"committed":           committed,
				"pushed":              pushed,
				"unpushed":            unpushed,
				"indexes_written":     indexes,
				"moved":               moved,
				"rules_commit":        rules.commit,
				"rules_changed":       rules.changes,
				"skills_installed":    skills.Installed,
				"skills_removed":      skills.Removed,
				"subagents_installed": subagents.Installed,
				"subagents_removed":   subagents.Removed,
			}
			if warning != "" {
				report["subagents_warning"] = warning
			}
			warn.into(report)
			return out.Emit(report, func(w io.Writer) {
				c := out.Color
				printPull(w, c, dir, res)
				for _, index := range indexes {
					fmt.Fprintf(w, "  %s %s\n", c.Green("wrote"), index)
				}
				printMoves(w, c, moved)
				if committed {
					fmt.Fprintf(w, "  %s local changes\n", c.Green("committed"))
				} else {
					fmt.Fprintln(w, "  "+c.Dim("nothing to commit"))
				}
				if pushed > 0 {
					fmt.Fprintf(w, "  %s %d commit(s) to origin\n", c.Green("pushed"), pushed)
				}
				if unpushed > 0 {
					fmt.Fprintln(w, "  "+c.Yellow(fmt.Sprintf("%d commit(s) not yet pushed", unpushed)))
				}
				printRuleChanges(w, c, rules.changes)
				if instructions != "" {
					fmt.Fprintf(w, "  %s %s\n", c.Dim("instructions"), instructions)
				}
				for _, note := range notes {
					fmt.Fprintf(w, "  %s %s\n", c.Dim("note:"), note)
				}
				if n := len(skills.Installed); n > 0 {
					fmt.Fprintf(w, "  %s %d Architect skill(s) in %s\n", c.Dim("skills"), n, p.WorkspaceSkills(name))
				}
				for _, gone := range skills.Removed {
					fmt.Fprintf(w, "  %s skill %s, no longer in its source\n", c.Dim("removed"), gone)
				}
				if n := len(subagents.Installed); n > 0 {
					fmt.Fprintf(w, "  %s %d subagent(s) in %s\n", c.Dim("subagents"), n, p.WorkspaceAgents(name))
				}
				for _, gone := range subagents.Removed {
					fmt.Fprintf(w, "  %s subagent %s\n", c.Dim("removed"), gone)
				}
			})
		},
	}
	sync.Flags().StringVar(&project, "project", "", "project name (optional when only one project is registered)")
	sync.Flags().StringVarP(&message, "message", "m", "", "commit message (default: studio sync from <machine>)")

	studio := &cobra.Command{Use: "studio", Short: "Work with the project's studio repo"}
	studio.AddCommand(sync, newStatusCmd(out))
	root.AddCommand(studio)
}

// handedSkillFolders lists, for the help, the studio's folders whose skills
// some role's sessions are handed.
func handedSkillFolders() string {
	folders := config.HandedSkillFolders()
	for i, folder := range folders {
		folders[i] = path.Join(config.StudioSkillsDir, folder) + "/"
	}
	return strings.Join(folders, ", ")
}

// open names the project's studio as a repository saasy runs git in. The
// studio is written by the Architect's sessions, whose bounds close its git
// folder to them, and both commands run git there with the Chief's rights.
// It is a held repository (vcs.Repo.Held), the second line should a session
// reach the git folder all the same: its own git config is held to what
// saasy expects there before every git call, and it may hold no repository
// inside it, which git would enter under that folder's own config.
func open(ctx context.Context, p config.Paths, name string, proj config.Project) (vcs.Repo, error) {
	dir := p.Studio(name)
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return vcs.Repo{}, fmt.Errorf("%s is not a git repository; the studio is set up by `saasy project add`", dir)
	}
	actor, machine := ticket.Actor(), ticket.Machine()
	repo := vcs.Repo{Dir: dir, Name: actor, Email: actor + "@" + machine, Held: true, Origin: proj.StudioRemote}
	if err := repo.Guard(ctx); err != nil {
		return vcs.Repo{}, fmt.Errorf("the studio of project %s: %w", name, err)
	}
	return repo, nil
}

// printPull is the start of the sync's report for a person: the studio,
// whether the pull brought changes, and each file both sides changed.
func printPull(w io.Writer, c cli.Palette, dir string, res vcs.PullResult) {
	fmt.Fprintf(w, "%s %s\n", c.Dim("studio"), c.Bold(dir))
	if res.Updated {
		fmt.Fprintf(w, "  %s changes from origin\n", c.Green("pulled"))
	}
	for _, file := range res.Conflicts {
		file = cli.WrittenOut(file)
		fmt.Fprintf(w, "  %s kept local %s, remote saved as %s.remote\n", c.Red("conflict:"), file, file)
	}
}

// sortProblems is what the builders found, each problem once, split into
// what refuses the sync before it writes or commits anything and what it
// warns of: every problem of a checked folder's but a closed or dropped
// track's folder waiting for its deletion, a statement whose test a backlog
// ticket owes, and a plan or an ended list of the last synced commit that
// does not read, and no problem of the others'. A studio whose own folder
// cannot be opened is every builder's problem, and is said once.
func sortProblems(checked []studioindex.Result, others ...studioindex.Result) (refused, warned []studioindex.Problem) {
	seen := map[studioindex.Problem]bool{}
	warns := []studioindex.Kind{studioindex.WaitingDeletion, studioindex.TestOwed, studioindex.SyncedUnread}
	sort := func(results []studioindex.Result, checks bool) {
		for _, r := range results {
			for _, p := range r.Problems {
				switch {
				case seen[p]:
				case checks && !slices.Contains(warns, p.Kind):
					refused = append(refused, p)
				default:
					warned = append(warned, p)
				}
				seen[p] = true
			}
		}
	}
	sort(checked, true)
	sort(others, false)
	return refused, warned
}

// warnings are what the sync warns of, each said on standard error as it is
// found and kept for its --json report: a problem by its kind, file, words,
// and mend, any other warning by its words, and cited, every commit hash and
// pull request number the list found, whose files the problems name.
type warnings struct {
	out      *cli.Output
	problems []studioindex.Problem
	texts    []string
	cited    []studioindex.Citation
}

// problem warns of p.
func (w *warnings) problem(p studioindex.Problem) {
	w.out.Warnf("%s", p)
	w.problems = append(w.problems, p)
}

// text warns in words.
func (w *warnings) text(s string) {
	w.out.Warnf("%s", s)
	w.texts = append(w.texts, s)
}

// into puts the warnings in a --json report, each key a list, empty where
// there are none: warned, the problems; warnings, the other warnings' words;
// citations, the list's hits.
func (w *warnings) into(report map[string]any) {
	report["warned"] = append([]studioindex.Problem{}, w.problems...)
	report["warnings"] = append([]string{}, w.texts...)
	report["citations"] = append([]studioindex.Citation{}, w.cited...)
}

// refuse is the one way the sync refuses what it found: one report, its
// JSON's refused each problem's kind, file, words, and mend, with what the
// sync warned of before it (warnings.into), its text each of them with every
// part written out (cli.WrittenOut), and the error that closes it, closing's
// words with the count, then what the pull left.
func refuse(out *cli.Output, warn *warnings, dir string, res vcs.PullResult, refused []studioindex.Problem, closing string) error {
	report := map[string]any{"studio": dir, "pulled": res.Updated, "conflicts": res.Conflicts, "refused": refused}
	warn.into(report)
	if err := out.Emit(report, func(w io.Writer) {
		c := out.Color
		printPull(w, c, dir, res)
		for _, p := range refused {
			fmt.Fprintf(w, "  %s %s: %s\n    %s\n", c.Red("refused"), c.Bold(cli.WrittenOut(p.File)), cli.WrittenOut(p.Text), cli.WrittenOut(p.Mend))
		}
	}); err != nil {
		return err
	}
	return fmt.Errorf(closing+"; any commit the pull made stays, unpushed: mend each and run `saasy studio sync` again", len(refused))
}

// printMoves names each move in the plan since origin's last commit's.
func printMoves(w io.Writer, c cli.Palette, moved []studioindex.Move) {
	for _, m := range moved {
		track, from, to := c.Bold(cli.WrittenOut(m.Track)), cli.WrittenOut(m.From), cli.WrittenOut(m.To)
		switch {
		case m.From == "":
			fmt.Fprintf(w, "  %s %s in %s\n", c.Dim("placed"), track, to)
		case m.To == "":
			fmt.Fprintf(w, "  %s %s, which was in %s\n", c.Dim("unplaced"), track, from)
		case m.From == m.To:
			fmt.Fprintf(w, "  %s %s within %s\n", c.Dim("moved"), track, to)
		default:
			fmt.Fprintf(w, "  %s %s from %s to %s\n", c.Dim("moved"), track, from, to)
		}
	}
}

// mendSynced is how a failed read of the last synced commit is mended, by its
// cause. A folder or a file there past what the read takes is shrunk by a
// commit made with git by hand, and pushed where the commit is origin's,
// since every sync reads that commit and none can go on until it changes;
// anything else is an object missing or damaged in the studio's own store,
// which a fresh clone replaces.
func mendSynced(err error, s studioindex.Synced, dir string) string {
	by := "made by hand"
	if s.Origin {
		by = "made by hand and pushed to origin"
	}
	var folder *vcs.TreeBoundError
	var file *vcs.TooLargeError
	switch {
	case errors.As(err, &folder):
		name := "the studio's top folder"
		if folder.Folder != "" {
			name = "the folder " + cli.WrittenOut(folder.Folder)
		}
		return fmt.Sprintf("%s holds more there than the %d entries the sync reads of a folder, so a commit that shrinks it to that many or fewer must be %s", name, folder.Max, by)
	case errors.As(err, &file) && file.Path != "":
		return fmt.Sprintf("the file %s is larger there than the %d bytes the sync reads of it, so a commit that shrinks it to that many or fewer must be %s", cli.WrittenOut(file.Path), file.Max, by)
	}
	return fmt.Sprintf("mend what is named (`git fsck` in %s finds an object that is missing or damaged, and a fresh clone of origin replaces one)", cli.WrittenOut(dir))
}

// syncedFolders are the folders on the path of each folder the sync reads
// from a commit: from the last synced one (decisionIDs, trackIDs,
// syncedSpecs), and the rules' folder, which it reads from the commit it has
// just made too, as every write of the workspace and each Builder's run do
// later. They are the studio's top, "" here, and each folder down to the
// decisions', to the tracks', to the specs', and to the rules'.
func syncedFolders() []string {
	folders := []string{""}
	for _, read := range []string{config.StudioDecisionsDir, config.StudioTracksDir, specsDir, config.StudioRulesDir} {
		parts := strings.Split(read, "/")
		for i := range parts {
			if folder := strings.Join(parts[:i+1], "/"); !slices.Contains(folders, folder) {
				folders = append(folders, folder)
			}
		}
	}
	return folders
}

// trackIDs is what the last synced commit holds of the tracks: the name of
// each folder in the tracks' folder (studioindex.TrackFolders), the IDs of
// its ended list's entries, and its plan. Each of the three reads takes the
// trees on the tracks' folder's path alone, the commit's top tree and the
// tracks' folder's (vcs.Repo.FolderAt, FileAt), each held to its ID and
// refused past vcs.MaxFolderEntries entries, so that nothing elsewhere in the
// studio bears on them. A commit that holds no tracks' folder holds none, and
// nothing is compared; one that holds no plan names no moves, and one that
// holds no ended list holds no ended entry. An ended list that does not read
// as its TOML is no list of no entries: it is marked unread, and the tracks'
// check warns that nothing of it is compared, as it does of such a plan.
func trackIDs(ctx context.Context, repo vcs.Repo, s studioindex.Synced) (studioindex.TracksAt, error) {
	var at studioindex.TracksAt
	if s.At == "" {
		return at, nil
	}
	ids, _, err := studioindex.TrackFolders(ctx, repo, s)
	if err != nil {
		return at, fmt.Errorf("could not read the tracks %s (%s) holds: %w", s.Where, s.At, err)
	}
	at.IDs = ids
	for _, file := range []string{config.StudioEndedFile, config.StudioPlanFile} {
		raw, err := repo.FileAt(ctx, s.At, path.Join(config.StudioTracksDir, file), studioindex.MaxSynced)
		if err != nil {
			return at, fmt.Errorf("could not read the tracks' %s %s (%s) holds: %w", file, s.Where, s.At, err)
		}
		if len(raw) == 0 {
			continue
		}
		switch {
		case file == config.StudioPlanFile:
			at.Plan = raw
		case studioindex.EndedReads(raw):
			at.Ended = studioindex.EndedIDs(raw)
		default:
			at.EndedUnread = true
		}
	}
	return at, nil
}

// decisionIDs are the decision IDs the last synced commit holds: the name,
// without .md, of each file directly in the decisions' folder but its index,
// read from the trees on that folder's path alone, the commit's top tree,
// the blueprints' folder's, and the decisions' folder's (vcs.Repo.FolderAt),
// each held to its ID and refused past vcs.MaxFolderEntries entries, so that
// nothing elsewhere in the studio bears on the read. A studio with no such
// commit holds none.
func decisionIDs(ctx context.Context, repo vcs.Repo, s studioindex.Synced) ([]string, error) {
	where, at := s.Where, s.At
	if at == "" {
		return nil, nil
	}
	entries, err := repo.FolderAt(ctx, at, config.StudioDecisionsDir)
	if err != nil {
		return nil, fmt.Errorf("could not read the decision IDs %s (%s) holds: %w", where, at, err)
	}
	var ids []string
	for _, e := range entries {
		name := path.Base(e.Path)
		if e.Type == "tree" || name == config.StudioIndexFile {
			continue
		}
		if id, ok := strings.CutSuffix(name, ".md"); ok {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// specsDir is the specs' folder, by its path from the studio's top.
var specsDir = path.Join(config.StudioBlueprintsDir, config.StudioSpecsDir)

// syncedSpecs are what the last synced commit holds of the living specs:
// each living spec read as a spec's bytes are with no form
// (studioindex.HeldIn), each regular Markdown file directly in the specs'
// folder but its index and an old spec named by its S-number, and the codes
// its retired codes' list holds (studioindex.RetiredCodes), read from the
// trees on that folder's path alone, as decisionIDs reads the decisions',
// each file held to its ID and refused past studioindex.MaxSynced bytes. A
// commit that holds no specs' folder holds no living spec and no retired
// code, and nothing is compared.
func syncedSpecs(ctx context.Context, repo vcs.Repo, s studioindex.Synced) (studioindex.SpecsAt, error) {
	var at studioindex.SpecsAt
	if s.At == "" {
		return at, nil
	}
	entries, err := repo.FolderAt(ctx, s.At, specsDir)
	if err != nil {
		return at, fmt.Errorf("could not read the living specs %s (%s) holds: %w", s.Where, s.At, err)
	}
	retired := path.Base(config.StudioRetiredFile)
	for _, e := range entries {
		name := path.Base(e.Path)
		stem, md := strings.CutSuffix(name, ".md")
		if !e.Regular() || !md && name != retired || name == config.StudioIndexFile || studioindex.OldSpec(name) {
			continue
		}
		raw, err := repo.Blob(ctx, e, studioindex.MaxSynced)
		if err != nil {
			what := "the living spec"
			if name == retired {
				what = "the retired codes' list"
			}
			return at, fmt.Errorf("could not read %s %s %s (%s) holds: %w", what, cli.WrittenOut(name), s.Where, s.At, err)
		}
		if name == retired {
			at.Retired = studioindex.RetiredCodes(raw)
			continue
		}
		at.Specs = append(at.Specs, studioindex.HeldIn(stem, raw))
	}
	return at, nil
}

// specForm is the form the project's spec template holds a living spec to,
// read from its charter at the commit its clone is on: its override or the
// built-in, with the project's ticket prefix.
func specForm(ctx context.Context, p config.Paths, name string, proj config.Project) (studioindex.SpecForm, error) {
	ch, err := charter.At(p, name, proj).Open(ctx)
	if err != nil {
		return studioindex.SpecForm{}, err
	}
	raw, _, err := templates.Read(ch.Templates, templates.SpecFile)
	if err != nil {
		return studioindex.SpecForm{}, err
	}
	return studioindex.FormOf(raw, ch.TicketPrefix), nil
}

// charterBudgets are the size limits the sync holds the studio's files to,
// read from the project's charter at the commit its clone is on, as the spec
// form is: its override or the built-in. A project with no charter's clone
// has no override, and is held to the built-in.
func charterBudgets(ctx context.Context, p config.Paths, name string, proj config.Project) (templates.Budgets, error) {
	clone, set := charter.At(p, name, proj), templates.Set{}
	if _, err := os.Lstat(filepath.Join(clone.Dir, ".git")); !errors.Is(err, fs.ErrNotExist) {
		ch, err := clone.Open(ctx)
		if err != nil {
			return templates.Budgets{}, err
		}
		set = ch.Templates
	}
	raw, _, err := templates.Read(set, templates.BudgetsFile)
	if err != nil {
		return templates.Budgets{}, err
	}
	return templates.ParseBudgets(raw)
}

// afterCheck is called once the sync has checked the studio and written its
// indexes, before it stages anything: a test's seam, to write in the studio
// as a session could between the two.
var afterCheck = func() {}

// afterCommit is called once the sync has made its commit, or found nothing to
// commit, before it reads the commit's ID, and beforePush once it has read it:
// tests' seams, to commit in the studio as a person or another sync could at
// either moment.
var afterCommit, beforePush = func() {}, func() {}

// readBuiltinRules reads saasy's own rules' IDs, which the sync holds the
// project's rules to: charter.BuiltinRules, and a test's seam, to make the
// read fail.
var readBuiltinRules = charter.BuiltinRules

// stagedAsChecked refuses a commit that would not hold what the sync
// checked: of each checked result, every file its check judges, staged,
// read, or written by the sync (each decision and the decisions' index; each
// track's track.md, the plan, the ended list, the board, and the tracks'
// index; the handbook's one file or each of its parts, and any file that
// came to stand in the criteria's old folder; the project's rules and their
// roles; each living spec, the retired codes' list, and the specs'
// index where the sync writes one; each file Limits judged, whose
// Folder is the studio's top, ".", and each skill it read for its name
// alone, where git stages that), its staged copy compared with the bytes
// the check read or the sync wrote (studioindex.Result.Compare), each file
// named once. A file written after the check, or one git stages otherwise
// than it stands, would otherwise be committed unchecked. git commits what is
// staged, which no session can write, so a commit made after this holds what
// was checked.
func stagedAsChecked(ctx context.Context, repo vcs.Repo, dir string, checked ...studioindex.Result) error {
	var found []studioindex.Problem
	for _, res := range checked {
		if res.Folder == "" {
			continue
		}
		folder := res.Folder
		if folder == "." {
			folder = ""
		}
		entries, err := repo.Staged(ctx, folder)
		if err != nil {
			return fmt.Errorf("reading what is staged in %s: %w", res.Folder, err)
		}
		staged := map[string]string{}
		for _, e := range entries {
			staged[e.Path] = ""
			if e.Regular() {
				staged[e.Path] = e.Object
			}
		}
		// A file two checks judged, a decision both its folder's check and
		// the size limits read, is named once.
		for _, p := range res.Compare(dir, staged) {
			if !slices.Contains(found, p) {
				found = append(found, p)
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	return &unchecked{problems: found}
}

// unchecked is stagedAsChecked's refusal: each file staged otherwise than it
// was checked, which the sync reports as it reports a check's problems.
type unchecked struct{ problems []studioindex.Problem }

func (u *unchecked) Error() string {
	names := make([]string, len(u.problems))
	for i, p := range u.problems {
		names[i] = cli.WrittenOut(p.File)
	}
	return "the studio changed while the sync ran, or git stages a file otherwise than it stands: " + strings.Join(names, ", ")
}

// pusher is what pushPending needs of the studio's repository: the sync's one
// commit in it, a syncCommit.
type pusher interface {
	Unpushed(ctx context.Context) (int, error)
	Push(ctx context.Context) error
}

// pushPending pushes every commit up to the sync's own that origin does not
// have, and returns how many went: the one the sync just made, one an earlier
// sync kept when its push failed, and a merge the pull made. A sync pushes them whether
// or not it had anything new to commit, which vcs.Repo.CommitAndPush does not:
// it pushes only after a commit of its own. A failed push is a vcs.PushError,
// and the commits stay for the next sync.
func pushPending(ctx context.Context, repo pusher) (int, error) {
	n, err := repo.Unpushed(ctx)
	if err != nil || n == 0 {
		return 0, err
	}
	if err := repo.Push(ctx); err != nil {
		if errors.Is(err, vcs.ErrNoRemote) {
			return 0, nil
		}
		return 0, err
	}
	return n, nil
}

// newStatusCmd is `studio status`: what is pending in the studio,
// read-only. It exits 0 whatever it finds: it is a report, and the
// Architect runs it at session start and at every review stop to tell the
// Chief.
func newStatusCmd(out *cli.Output) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Report what in the studio is uncommitted, unpushed, or behind",
		Long: `Report what is pending in the project's studio repo: files that differ from
the last commit and how long the oldest has waited, commits not yet pushed,
whether origin is ahead, and the <file>.remote copies an earlier sync kept.
It fetches origin and changes nothing else: no commit, no pull into the work
tree, no push. A fetch that fails is a warning. The exit status is 0 either
way; --json carries the same fields.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := config.Root()
			if err != nil {
				return err
			}
			p := config.Paths{Root: root}
			cfg, err := config.Read(p)
			if err != nil {
				return err
			}
			name, proj, err := config.ProjectFor(cfg, project)
			if err != nil {
				return err
			}
			repo, err := open(cmd.Context(), p, name, proj)
			if err != nil {
				return err
			}
			st, err := ReadStatus(cmd.Context(), repo)
			if err != nil {
				return err
			}
			return out.Emit(st, func(w io.Writer) { printStatus(w, out.Color, st, time.Now()) })
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "project name (optional when only one project is registered)")
	return cmd
}

// printStatus is the report for a person.
func printStatus(w io.Writer, c cli.Palette, st Status, now time.Time) {
	fmt.Fprintf(w, "%s %s\n", c.Dim("studio"), c.Bold(st.Studio))
	if st.FetchWarning != "" {
		fmt.Fprintf(w, "  %s %s\n", c.Yellow("warning:"), st.FetchWarning)
	}
	if !st.HasRemote {
		fmt.Fprintln(w, "  "+c.Dim("no origin: nothing to push to, nothing to be behind"))
	}
	if st.Clean {
		if st.HasRemote {
			fmt.Fprintln(w, "  "+c.Green("clean and level with origin"))
		} else {
			fmt.Fprintln(w, "  "+c.Green("clean"))
		}
		return
	}
	if n := len(st.Uncommitted); n > 0 {
		waited := ""
		if st.OldestChange != nil {
			waited = ", the oldest changed " + age(now, *st.OldestChange) + " ago"
		}
		fmt.Fprintf(w, "  %s %d file(s)%s\n", c.Yellow("uncommitted:"), n, waited)
		for _, path := range st.Uncommitted {
			fmt.Fprintf(w, "    %s\n", path)
		}
	}
	if n := len(st.Unpushed); n > 0 {
		fmt.Fprintf(w, "  %s %d commit(s)\n", c.Yellow("unpushed:"), n)
		for _, subject := range st.Unpushed {
			fmt.Fprintf(w, "    %s\n", subject)
		}
	}
	if st.Behind > 0 {
		fmt.Fprintf(w, "  %s origin has %d commit(s) that are not here\n", c.Yellow("behind:"), st.Behind)
	}
	if n := len(st.RemoteFiles); n > 0 {
		fmt.Fprintf(w, "  %s %d file(s) an earlier sync kept from origin, to be settled by hand\n", c.Red("conflicts:"), n)
		for _, path := range st.RemoteFiles {
			fmt.Fprintf(w, "    %s\n", path)
		}
	}
	fmt.Fprintln(w, "  "+c.Dim("`saasy studio sync` pulls, writes indexes, commits, and pushes once you have read the changes"))
}

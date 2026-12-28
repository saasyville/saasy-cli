package tally

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// RegisterCommands adds `saasy tally` to the root.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var projectName, studio string
	var assess []string
	cmd := &cobra.Command{
		Use:   "tally",
		Short: "Sum up and assess each Builder's builds and shadows and each reader's reads by level",
		Long: `Sum up every entry of the project's roster by level and kind, with no
window: each Builder entry's builds and shadows, and each reader entry's
reads. The records are pulled first and read through the index's views. The
studio named by --studio gives four tables, read as they stand for this run
alone and never stored in the index: ` + ReadsFile + ` and
` + FindingsFile + `, which must be there, and
` + ChecksFile + ` and ` + ComparisonsFile + `,
each read as empty when it is missing, which a line under the commits' lines
says. It also lists the names in the studio's ` + EvaluationsDir + `/,
never opening a file there, to find the last evaluation (Evaluations, below).

` + FindingsFile + ` holds every finding at every grade (high, medium-high,
medium, medium-low, and low), held or not, a row for each reader of the pull
request, each with its outcome, how the finding was answered: fixed, backlog,
dropped, and held are held, and so is an empty outcome, the older rows';
wrong and intentional are not held, and are left out of every held count; any
other outcome leaves its row out, named, as an unknown grade does. Its
likelihood is read and counted nowhere yet. A comparer of a shadow writes its
own rows there too, with round comparison: those are the comparer's, never a
row for each reader.

Builders. The tally treats each pull request of a Builder as one build and
finds its first run. That run's entry owns the build, and that run's level
places it; with no level there, the pull request's pr_level does. The
entry's tier does not cap it: a build above the tier still counts, at its own
level. Nothing splits an entry by its sinces, so all its builds count
together. An open pull request is passed over without a word. A build goes
on the entry's left-out list when a run of it swapped its model or it has no
level from its first run or its pull request: it then counts in none of its
Builder's rows, its reads still counting for their readers.

Next the tally asks the records which kind each build is. If any run of it
is a fix (its ticket names the ticket it fixes, or the import marked it a
fix), the build is a fix; if none is, it is new work. Each kind gets a row
of its own at each level. A build is put on the entry's named list when its
round 1 reads in ` + ReadsFile + ` give the opposite read_kind
(fix where the records say new work, first where they say a fix); the
records' kind is the one counted.

What a row of builds prints: the number of builds; gate-first-try, the
builds whose first try passed the gate, a gate return failing it (a gate
judged again goes with the run it continues, and neither a run the retry
table sends again for the vendor's or the machine's failure nor a write in
place of a claim, which started no session, is a try); clean-first-builds,
on a row of new work alone; the round 1 held findings at each grade;
unfulfilled findings, the round 1 held ones whose cause is unfulfilled; late
misses; fix rounds; gate returns; cost; minutes; and behaviour lines.

A gate return is a run the daemon started that the retry table judges to go
again from its branch: its gate failed it on checks the Builder's work can
mend and on nothing else, after it had pushed its branch to origin, and
neither an interrupt nor the run's time limit cut the gate short. That
judgement of the run's record is the whole of the count, whatever followed
it. Most often the daemon then hands the ticket back with no retry counted,
and the next run carries on from that branch with the gate's report as its
input. A shadow's end hands back no ticket; a ticket moved since the run
failed, or taken up by another run, is left where it is; and once the
ticket's round has had all the runs its limit allows, the next claim writes
the ticket blocked in place of a next run. When a gate judged again fails
that way, the return is counted for the run it continues.

For each row, gate returns adds up its builds' returns, from every round and
on any check, says over how many builds, and splits the total by the check
that failed. A return that failed test and lint counts once in the total and
once under each of the two, so the split can add up to more than the total.
A build with a failed check that names no one to mend it is left out, and
the line says how many; --assess does not take gate returns, which is a
count.

clean-first-builds asks three questions of a build of new work. Did its
gate first pass after nothing but gate returns on the further test tiers,
the checks the gate runs after test, named test-tier-1, test-tier-2, and on,
its tries taken as gate-first-try takes them? Are its round 1 held findings
free of highs and medium-highs? Does its round 1 row of ` + ChecksFile + `
say passed or none? A yes to all three makes it clean; a check of failed or
skipped, or a return on test, lint, the leak scan, the type check, an
anti-cheat, or boundary-test-tier-1, makes it not clean. When the build has
no round 1 check row, or two that disagree (it is then named), the third
question goes unasked: the build is judged on the first two and counted
under check unknown, a number the row prints, clean or not.

Which Builder a finding counts against comes from missed_by, the charter's
names of Builders with ";" between them. Every Builder named on any of the
finding's rows is charged; if no row fills the column in, as rows older than
it do, the build's own Builder is charged; the word none charges no one.

A row of round comparison counts by its outcome alone. Held or empty, it
counts in its shadow's paired findings and nowhere else: it merges with no
other finding, even one of the same text, and adds nothing to any Builder's
own held findings, unfulfilled findings, clean first builds, or late misses.
Settled, that is fixed, backlog, dropped, wrong, or intentional, it counts
as a finding of its pull request. Where it has the same text as the first
finding of another round on its pull request, the tally merges the two into
one finding. Where it has no such match it stands on its own, kept out of
every clean first build's round 1. Fixed, backlog, or dropped, it is
charged to the Builders it names and printed on a line apart from round
1's; wrong or intentional, it is charged to no one and printed on no line.

To count late misses the tally takes each finding at high or medium-high
whose cause is earlier-code and that has a traced_to. Whatever rows hold it,
and whether run_only is set or not, it makes one late miss, charged to the
Builder of the pull request traced_to names, at that pull request's level,
on the day the finding was written.

Shadows. The tally groups the rows of ` + ComparisonsFile + ` by
ticket and builder, and each group is one Builder shadow, at the group's
level. Its shadow column holds the first eight characters of a run's ID:
the one shadow run of the project whose ID they open gives the shadow's
entry, and an empty shadow column sends the tally to the builder's entry in
the charter. The lead is the pull request that pr and repo point to. A row
with no comparer that prefers the lead's Builder says the real build was the
better, and counts as a loss. The number of shadows takes in a lone row with
no comparer and no preferred, even one with no shadow or pr, though neither
percentage does.

A whole shadow goes on the left-out list when its shadow column opens none
or several shadow runs, when its shadow column is empty and the charter has
no Builder of its builder's name, or when its entry is not in the roster. A
row is left out when its preferred is neither Builder nor both, when it has
no comparer and prefers any but the lead's Builder, or when it has no
comparer beside rows of its shadow that have one. A row still counts but is
named when its batch is not one of its Builder's [[shadow_batch]] batches at
that level, its provider is not the maker of the comparer's model, or
saasy's table of readers does not know its comparer.

What a row of shadows prints: the number of shadows; how many of them a
comparer compared; the paired findings; shadow-part-high-to-medium;
matched-or-beaten; each provider's calls; and the split. For the paired
findings the tally looks at the lead's pull request in
` + FindingsFile + `. It takes the rows a comparer of the shadow found (found yes, with the reader
and effort of one of its comparer rows) in round comparison, never a
comparer's round 1 rows, and charges each held finding, once, at its grade,
to each build whose Builder missed_by names. It prints the lead's counts and
the shadow's, then for each shadow its highs to mediums minus its lead's;
shadow-part-high-to-medium is the shadow's highs to mediums out of the
pair's.

matched-or-beaten gives each shadow one score. All comparer rows naming the
shadow's builder or both score 1; all naming the lead's Builder score 0, and
so does the loss with no comparer; a mix scores the share of rows naming the
shadow's builder or both. A comparer that read the two builds both ways round
(first lead, then first shadow) gives two rows. A score can thus be a
fraction: it prints with two decimal places, and its Wilson range is worked
out just as for a whole count. Each provider's calls count the comparer rows
with a preferred, by what they prefer. The split counts the compared shadows
with at least one call, and of those, the ones whose comparer rows disagree.

A row of shadow tries sits at the level its records give. It holds the tries
that finished and are their tickets' results by the retry table, leaving out
a skewed one, whose ticket version or Inputs' digest differs from its real
run's. It prints shadow-gate-passes, the cost and time of every try, and the
gate returns of every run, each shadow's counted on its result's row. A try
that is no result, that swapped its model, or that is skewed goes on the
left-out list; a shadow with no result counted counts no run's returns.

Every Builder metric skips the rows it cannot judge yet. The held findings,
clean-first-builds, and unfulfilled findings take a build only when every
read of its pull request carries outcomes yes, the read's mark that its
readers wrote their findings at every grade with their outcomes; that mark
covers the readers' rows, and not a comparison's own. Unfulfilled findings
also want a cause on each finding of the build's round 1 reads. Fix rounds
want a build written where rounds count, and behaviour lines a build that
holds a count of them. The paired findings want a comparer row of the shadow
with a preferred, and a lead; matched-or-beaten passes over a shadow whose
comparers have not called it yet. Late misses count from the first traced
finding's day. Every metric prints how many rows it left out, the first day
it counts, and how many of the rows it counted have no day.

A sum of costs is money, and the cost of runs on a person's plan, on an
account of kind subscription or of the plan kinds since removed, claude and
chatgpt, priced at API rates as an equivalent and never money, is said beside
it and never added to it; a run whose record names no account, its kind
unknown, is counted as money.

Readers have no window: each reader entry gets a row for every level it has
read at, holding all its reads there. A read is one row of
` + ReadsFile + `, and its findings are the rows of ` + FindingsFile + `
with the same pr, repo, round, reader, and effort. It counts for the
Inspector's review entry of its reader's model at its effort, at its pull
request's level: the highest risk_level, 1 to 5, on any of that pull
request's rows. A read at no level is kept out of the summary and listed
under it. Beside each level's row sit two more, never assessed, that part
its reads by who made the build's model, each model's maker as saasy's list
of models gives it: own family, the reads of builds whose first run's model
comes from the reader's model's maker, and other families, those of builds
from any other maker. A read of a pull request with no build in the
records, or where either model has no maker in that list, is in the first
row alone, and the level says how many.

What a row holds, and which way is better:

  recall-high, recall-medium-high, recall-medium, recall-medium-low,
  recall-low, and recall-high-to-medium, co-reader recall, higher better:
  of the held findings at that grade which some other reader of the same
  pull request and round found, the share this reader found too. A finding
  is its rows of one pull request, round, and text; a reader with no row of
  it missed it. Every other row of ` + ReadsFile + ` for that pull request
  and round is another reader, even one left out of its own counts.

  unique finds, at each grade: held findings no other reader of the round
  found, counted from ` + FindingsFile + ` and never from unique_hm.

  false-findings, lower better: of the rows that say the reader found them
  (found yes), the share not held whose cause is reader.

  late misses: a finding whose traced_to names an earlier pull request
  (owner/name#number), with cause earlier-code, at high or medium-high, and
  run_only not yes, is one miss for each round 1 reader of that pull
  request, at its level, on the finding's own day.

Recall and unique finds pass over any finding whose cause is known, and no
reader's metric takes in a finding whose round is comparison. A metric leaves out
what is not complete for it rather than guess. Recall and unique finds need
outcomes yes on every read of the pull request. False findings need two
things: outcomes yes on every read of the pull request too, and a cause on
every finding of the read. A known finding is told apart only from the
first day any cause is written, and counts as any finding before it. Late
misses leave no read out: each counts on its own day, from the first traced
finding's day. Each metric prints how many reads it left out and the first
day it counts, and the summary prints those two days; none is fixed in the
code, and no row of round comparison sets either of the two, whatever its
outcome. A row's day is the studio's own, the machine's local day.

Assessments. Each run judges a reader's row of all reads on two core
percentages, recall-high-to-medium and false-findings, and also on any other
of the seven above that --assess <metric> names for this run; --assess may
be given as often as needed. A row is set against a leader, picked apart for
each tier, level, and percentage, and only from entries that take work,
meaning active and at tier 1 to 5, among those whose row there is not early
where any is: the best value wins. On a tie the entry with more counted
wins, and after that the one first in the key's order. When all of them are
early, the tally still makes the best one the leader, marked early, and
every assessment set against it keeps its standing, marked early too; the
leader's own row is not assessed, and is marked early where its leader is.
When no entry of the tier that takes work has the percentage in a row at the
level, there is no one to pick: rows there have no leader for it, and print
that.

To assess a row the tally draws each side's 90% Wilson range (z = 1.645),
whatever the counts, and lays the two side by side. Ranges that overlap, or
that just meet at an end, give close; ranges with a gap between them give
ahead or behind, by the percentage's direction. Every assessment is given:
where the row or its leader has fewer than 10 counted or fewer than 5 pull
requests, its standing is marked early beside it, a caution that the ranges
rest on few counts and are wide, and never withheld. A side that counts
nothing has no range, so its assessment has no standing, and is marked
early. Inactive entries and retired ones keep their rows in the print and are
assessed, but neither ever leads; a retired one is not set against a leader
at all, and its rows say there is none. Which rows are also set against
their own past, and how, is under Own past, below.

Builders' rows are assessed the same way, and each kind, assigned and
shadow, has leaders of its own. A row of new work is set against its leader
on clean-first-builds, and a row of shadows on matched-or-beaten, both higher
better. For matched-or-beaten the counted behind a tie are its shadows: the
entry with more shadows wins it. Early, for these, is under 10 counted or
under 5 builds or paired tickets, matched-or-beaten's counted being its
shadows. shadow-part-high-to-medium is lower better and has no leader: a row
whose range reaches 50% is close, and one that does not is ahead below it and
behind above it, whatever its counts, marked early as above, and with no
standing where it counts nothing. --assess also takes
gate-first-try, clean-first-builds, shadow-part-high-to-medium,
matched-or-beaten, and shadow-gate-passes; each is higher better except the
shadow's part. Rows of fixes are never assessed, and rows of shadow tries
only on shadow-gate-passes, when --assess names it.

Evaluations. An evaluation is recorded by a file in the studio's
` + EvaluationsDir + `/ whose name starts with its day:
2026-12-20-tier-review.md records an evaluation on 2026-12-20. A record is a
regular file named <YYYY-MM-DD>-<words>.md whose date is a day on the
calendar; the tally passes over index.md, and puts any other name, a link, a
folder, or another kind of file on the left-out list, unread. The folder is
reached as the tables are: a link on the way that stays inside the studio is
followed, and one that leads out of it refuses the tally. The latest day a
record names is the last evaluation, however many records name it, and the
latest earlier day is the evaluation before it. The evaluation's line, under
the commits' lines and the missing tables', gives the last evaluation's day,
its records' names, and the day of the one before, or says there is none; a
missing folder is said there and never as a missing table.

Own past. Every assessed row prints an own past on each percentage it is
assessed on, whatever its leader: an inactive or retired entry's row and a
row with no leader have one too. It splits what the percentage counted, its
units, at the last evaluation's day, and sets those after it against those
on or before it as a row is set against its leader, whatever the counts:
marked early where either side has fewer than the counts above, and with no
standing where either counts nothing. Behind means the row has done worse
since the evaluation than before it. Each percentage prints a line with both
sides and, where any unit has no day, how many. Until the studio holds a
record, the own past is one line saying there is none yet. A row of fixes,
a family row, and a row of shadow tries with no --assess have no own past.

A unit's day depends on what it is. A finding, for recall and false
findings, takes the day of its read; a build, the UTC day its first run
started; a Builder shadow, the UTC day the earliest shadow run of its ticket
by its Builder started, or no day where the records hold none; and a shadow
try, the UTC day it started. Near midnight such a UTC day can fall a day to
either side of the evaluation's, which is the studio's own. A unit on the
evaluation's day is on or before it. A unit with no day still counts in the
percentage now, but on neither side of the own past, and not in the flag's
count as of the evaluation.

The flag. Between the evaluation's line and the entries, the tally prints a
line for each case that has come to hold since the last evaluation, or one
line saying no case fires. A case is a row behind or ahead on one core
percentage, and its line names the entry, the level, the kind of row
(reader, assigned Builder, or Builder shadow), the percentage, and what the
row is behind or ahead of, with the entry it is set against where there is
one. A case that held at the last evaluation too prints nothing unless it
held then only early, as below, and one that no longer holds prints nothing
either; with no evaluation recorded, every case that holds now fires.

Only an entry that takes work has cases, never an inactive or retired one.
On recall-high-to-medium, false-findings, clean-first-builds, and
matched-or-beaten, a case holds when the row is behind its own past, behind
its tier's leader, or ahead of the worst entry of the tier above at its
level and of its kind. That worst entry is the lowest where higher is
better and the highest on false-findings, among the entries of the tier
above that take work and are not early where any is, a tie going to the one
with more counted and then to the first in the key's order; where every one
of them is early, it is the worst of them all, marked early. On
shadow-part-high-to-medium a case holds when the row is behind its own past
or behind half. A case is marked early where its comparison is, and a case
marked early is shown and fires as any other, its line and its JSON marking
it.

To tell what held at the last evaluation, the tally works the cases out
again over the units on or before its day, with the roster as it stands now
and each own past split at the evaluation before; where there was none
before, no row was behind its own past then. A case that held then only
early fires again when it holds now not early, so a case first seen on few
counts is seen again once its counts are enough; one that held then not
early does not, early or not now. Nothing of the flag is kept: each tally
works it out afresh.

Under its rows, a reader prints at each level what it found by outcome and
grade: the rows it found (found yes) with an outcome, a reader's name and an
effort that place them, and a date that is a day. Any other row it found
with an outcome is listed, and counts as its outcome says for the pull
request it is matched to, as below. A row of round comparison is a
comparer's, not a reader's: it is never in these counts, and never named for
a reader's own reasons here or below.

A reader's name saasy's table does not know is named, never refused: its
read and its findings are left out of that reader's counts, and the read is
still another reader of its round where its pull request can be told, as a
read of effort session, of an entry the roster lacks, or dated with no day
is. A read whose effort places it in no entry is named too.

A row of either table names its pull request by pr and, where it gives one,
repo: the path of the repository on its host as the pull request's address
holds it, owner/name on GitHub. A row with a repo is matched to that
repository's pull request of its number alone, in any letter case; where the
project has no such pull request, the row marks none and holds its finding
for none, counts for its reader as any other row does, and is named, with
the repositories of the project's pull requests of its number, or that it
has none. A row without one is matched to the project's pull request of its
number where that number is one repository's; where it is more than one
repository's, the row is left out of every count and mark, and named. A
project with more than one repository, each numbering its pull requests from
1, writes repo on every row of both tables. A row of
` + ChecksFile + `, and a row of ` + ComparisonsFile + `
that gives a pr, is matched the same way: a check matched to none is of no
build, and a shadow's row matched to none gives it no lead.

It counts the shadow batches, after the entries and the summaries' own
lines. Each [[shadow_batch]] of the
charter, a Builder batch, counts its tickets by the count the daemon owes
shadows by: a ticket counts once, whatever its tries and their ends, where a
shadow of it by the batch's Builder started and the real run it shadows, by
its record's level and start (the shadow's own where that record is not
found), falls inside the batch; a shadow the daemon has started and not yet
recorded is not counted. Each [[batch]] of the studio's
` + ReaderShadowsFile + `, a reader batch, counts the rows of
` + ReadsFile + ` whose batch column is its from and whose entry is its
entry, each pull request once, the first such row counting, in the file's
order: a first read of round 1, at any risk_level, on a day from its from and
before its ended and its entry's move, until its count is reached. A later
row the batch holds of a pull request already counted is neither counted
again nor named; every other such row is named under the batch. Each batch prints
its count and its state, the first that holds: cancelled, its ended its from;
not begun, its from after today; full, its count reached, with the day after
its latest counted claim or read, the day its ended is to be written as;
stopped, room left at an ended on or before today, or at a move of its roster
entry, its since after its from, whichever came first, the move where its
since is on or before the ended; or open. A Builder batch's days, and a
claim's, are UTC days, as the charter's are; a reader batch's, and a read's
day, are the studio's own, the machine's local days. A shadow run no batch
of its Builder holds is named with why, and so is a row whose batch names no
batch of its entry; a reader batch the file's keys or another batch of its
entry leave wrong is named and given no state, and counts no read. None of
these refuses the tally; a missing ` + ReaderShadowsFile + `
holds no batch, which the tally says. Where the studio still keeps the file
at ` + oldReaderShadowsFile + `, its place before the
criteria moved to the studio's top, the tally says that instead, with where
to move it, and reads no batch from there.

Its first lines name the project's records commit and the studio's commit
the tables and the reader batches came from, saying so when the tables hold
rows that commit lacks (rows not in that commit), when the reader batches'
file differs from it (batches not in that commit), and when a record of the
evaluations does (evaluations not in that commit). It prints each
entry's measures and assessments and moves no tier, leaving whether an entry
moves to the tier criteria in the studio's ` + config.StudioMarksFile + `,
which it never reads, while the rows it reads stay in
` + config.StudioReviewersDir + `/ and ` + config.StudioBuildersDir + `/. It changes no file;
--json prints the same.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := Of(cmd.Context(), out, projectName, studio, assess...)
			if err != nil {
				return err
			}
			return out.Emit(rep, func(w io.Writer) { printReport(w, out.Color, rep) })
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	cmd.Flags().StringVar(&studio, "studio", "", "the studio's folder, a git repository, whose tables are read (required)")
	cmd.Flags().StringArrayVar(&assess, "assess", nil, "a percentage to assess for this run beside the core ones, by the name the summary prints: the readers' "+strings.Join(Percentages, ", ")+
		", or the Builders' "+strings.Join(BuilderPercentages, ", ")+" (may be given more than once)")
	_ = cmd.MarkFlagRequired("studio")
	root.AddCommand(cmd)
}

// Of is the tally of project's entries with the four tables of the studio at
// studio, the readers' reads and findings and the Chief's checks and the
// shadows' comparisons: the readers' summary and the Builders', each assessing
// its core percentages and those of its own that assess names, each a name
// CheckAssess takes, and setting them against their own past; the last
// evaluation the studio's records name, and the flag against it; and the
// batches.
func Of(ctx context.Context, out *cli.Output, project, studio string, assess ...string) (*Report, error) {
	if err := CheckAssess(assess); err != nil {
		return nil, err
	}
	root, err := config.Root()
	if err != nil {
		return nil, err
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		return nil, err
	}
	name, proj, err := config.ProjectFor(cfg, project)
	if err != nil {
		return nil, err
	}
	ch, err := charter.At(p, name, proj).Open(ctx)
	if err != nil {
		return nil, err
	}
	if warning := ch.Warning(); warning != "" {
		out.Warnf("%s", warning)
	}
	rep := &Report{Project: name, Uncommitted: []string{}, Missing: []string{}, LeftOut: []string{}}
	if rep.Studio, rep.StudioCommit, rep.Uncommitted, err = studioAt(ctx, p, cfg, studio); err != nil {
		return nil, err
	}
	tables, err := readTables(rep.Studio)
	if err != nil {
		return nil, err
	}
	evaluation, unread, err := readEvaluations(rep.Studio)
	if err != nil {
		return nil, err
	}
	tables.Evaluation = evaluation
	readerRead, fileNamed, err := readReaderBatches(rep.Studio)
	if err != nil {
		return nil, err
	}
	svc, err := ticket.NewService(ctx, out, p, proj, ch)
	if err != nil {
		return nil, err
	}
	defer svc.Index.Close()
	if err := svc.Refresh(ctx); err != nil {
		return nil, err
	}
	if rep.RecordsCommit, err = svc.Index.Head(name); err != nil {
		return nil, err
	}
	conn, err := svc.Index.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if rep.Entries, err = Tally(ctx, conn, name, ch, tables, assess...); err != nil {
		return nil, err
	}
	rep.Readers, rep.Builders, rep.Missing = tables.Summary, tables.Builders, tables.Missing
	rep.LastEvaluation, rep.Flag = tables.Evaluation, tables.Flag
	// After the tally, which takes out of the tables each row that gives no
	// repo where its number is more than one repository's, and tells the
	// findings whose repo matches none of the project's pull requests, which a
	// name here does not call held still (Finding.byOutcome).
	rep.LeftOut = append(rep.LeftOut, tables.LeftOut...)
	rep.LeftOut = append(rep.LeftOut, unread...)
	for _, r := range tables.Reads {
		if _, ok := ch.Roster.Find(r.Key); !ok {
			rep.LeftOut = append(rep.LeftOut, fmt.Sprintf("%s row %d: entry %s is not in the roster, so no reader's summary counts the read, which is still another reader of its read", ReadsFile, r.Line, r.Key))
		}
	}
	for _, f := range tables.Findings {
		if _, ok := ch.Roster.Find(f.Key); f.Counted && !ok {
			rep.LeftOut = append(rep.LeftOut, fmt.Sprintf("%s row %d: entry %s is not in the roster, %s", FindingsFile, f.Line, f.Key, f.byOutcome()))
		}
	}
	// After the tally's match, which takes its rows out of the reads.
	rep.Batches = batchesOf(ch, svc.Store.AllRuns(), readerRead, fileNamed, tables.Reads, now())
	return rep, nil
}

// now is the tally's clock, which says the day its batches are judged on.
var now = time.Now

// studioAt is the studio at dir as the tally reads it: its folder, its commit,
// and which of its four tables, the reader batches' file, and the
// evaluations' records differ from that commit. The Architect's session
// writes the studio's files and not its git folder, which the floor closes to
// it; the studio is a held repository
// still (vcs.Repo.Held), as one a person writes, its origin the one the
// machine's config names for the project whose studio it is, and none for
// any other folder.
func studioAt(ctx context.Context, p config.Paths, cfg *config.Config, dir string) (string, string, []string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", "", nil, err
	}
	if _, err := os.Lstat(filepath.Join(abs, ".git")); err != nil {
		return "", "", nil, fmt.Errorf("--studio %s is no git repository: name the studio's folder, whose commit the tally names beside its tables", abs)
	}
	var origin string
	for _, name := range cfg.ProjectNames() {
		if same(p.Studio(name), abs) {
			origin = cfg.Projects[name].StudioRemote
		}
	}
	repo := vcs.Repo{Dir: abs, Held: true, Origin: origin}
	if err := repo.Guard(ctx); err != nil {
		return "", "", nil, fmt.Errorf("the studio: %w", err)
	}
	head, err := repo.Head(ctx)
	if err != nil {
		return "", "", nil, fmt.Errorf("the studio: %w", err)
	}
	changed, err := repo.Uncommitted(ctx)
	if err != nil {
		return "", "", nil, fmt.Errorf("the studio: %w", err)
	}
	uncommitted := []string{}
	for _, path := range changed {
		if path == ReadsFile || path == FindingsFile || path == ChecksFile || path == ComparisonsFile || path == ReaderShadowsFile || isRecord(path) {
			uncommitted = append(uncommitted, path)
		}
	}
	return abs, head, uncommitted, nil
}

// same reports whether two paths lead to one folder.
func same(a, b string) bool {
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// dollars are a sum's money, and beside it, where there is any, its runs'
// API-rate equivalent on a person's plan, never added to it.
func dollars(money, equivalent float64) string {
	if equivalent == 0 {
		return fmt.Sprintf("$%.2f", money)
	}
	return fmt.Sprintf("$%.2f, and $%.2f at API rates on a plan, an equivalent and never money", money, equivalent)
}

// printReport is the tally for a person.
func printReport(w io.Writer, c cli.Palette, rep *Report) {
	label := func(s string) string { return c.Dim(fmt.Sprintf("%-14s", s)) }
	fmt.Fprintf(w, "%s %s at %s\n", label("records"), c.Bold(rep.Project), orNone(rep.RecordsCommit))
	studio := fmt.Sprintf("%s at %s", rep.Studio, orNone(rep.StudioCommit))
	var rows, batches, records []string
	for _, path := range rep.Uncommitted {
		switch {
		case path == ReaderShadowsFile:
			batches = append(batches, path)
		case isRecord(path):
			records = append(records, cli.WrittenOut(path))
		default:
			rows = append(rows, path)
		}
	}
	if len(rows) > 0 {
		studio += "; " + c.Yellow("rows not in that commit: "+strings.Join(rows, ", "))
	}
	if len(batches) > 0 {
		studio += "; " + c.Yellow("batches not in that commit: "+strings.Join(batches, ", "))
	}
	if len(records) > 0 {
		studio += "; " + c.Yellow("evaluations not in that commit: "+strings.Join(records, ", "))
	}
	fmt.Fprintf(w, "%s %s\n", label("studio"), studio)
	for _, missing := range rep.Missing {
		fmt.Fprintf(w, "%s %s\n", label("missing"), c.Yellow(missing))
	}
	fmt.Fprintf(w, "%s %s\n", label("evaluation"), evaluationSaid(c, rep.LastEvaluation))
	var flag []string
	for _, k := range rep.Flag {
		flag = append(flag, caseSaid(c, k))
	}
	if len(flag) == 0 {
		flag = []string{c.Dim("no case fires")}
	}
	for i, said := range flag {
		at := label("flag")
		if i > 0 {
			at = strings.Repeat(" ", 14)
		}
		fmt.Fprintf(w, "%s %s\n", at, said)
	}
	readers, builders := false, false
	for _, e := range rep.Entries {
		// A reader's and a Builder's header says it takes no work, as its rows
		// are still assessed and it leads none.
		header := fmt.Sprintf("tier %d, since %s", e.Tier, e.Since)
		switch {
		case e.Reader == nil && e.Builder == nil:
		case retired(e):
			header += ", " + c.Yellow("retired: it takes no work")
		case !e.Active:
			header += ", " + c.Yellow("inactive: it takes no work")
		}
		fmt.Fprintf(w, "\n%s  %s\n", c.Bold(e.Key), header)
		switch {
		case e.Builder != nil:
			builders = true
			printBuilder(w, c, label, e.Builder)
		case e.Reader != nil:
			readers = true
			printReader(w, c, label, e.Reader)
		default:
			fmt.Fprintf(w, "  %s\n", c.Dim("no results of this role are counted yet"))
		}
	}
	if readers {
		printReadersReport(w, c, label, rep.Readers)
	}
	if builders {
		printBuildersReport(w, c, label, rep.Builders)
	}
	printBatches(w, c, label, rep.Batches)
	if len(rep.LeftOut) > 0 {
		fmt.Fprintln(w)
		list(w, label("left out"), rep.LeftOut)
	}
}

// printReader prints a reader entry's summary, each level it has reads at:
// its row of every read, its own family's, and other families', each with its
// metrics; the reads in neither family; each assessment against its leader;
// its own past; and its findings by outcome and grade.
func printReader(w io.Writer, c cli.Palette, label func(string) string, r *ReaderSummary) {
	if len(r.Levels) == 0 {
		fmt.Fprintf(w, "  %s\n", c.Dim("no read at any level"))
	}
	for _, l := range r.Levels {
		fmt.Fprintf(w, "  %s\n", c.Bold(fmt.Sprintf("level %d", l.Level)))
		for _, row := range []struct {
			name string
			row  ReaderRow
		}{{"every read", l.Every}, {ownFamily.words(), l.Own}, {otherFamilies.words(), l.Other}} {
			fmt.Fprintf(w, "  %s %s\n", label(row.name), readsSaid(row.row.Reads))
			if row.row.Reads == 0 {
				continue
			}
			for _, line := range rowSaid(row.row) {
				fmt.Fprintf(w, "  %s %s\n", strings.Repeat(" ", 14), line)
			}
		}
		var neither []string
		for _, in := range []struct {
			why   family
			reads int
		}{{noBuild, l.NoBuild}, {noMaker, l.NoMaker}} {
			if in.reads > 0 {
				neither = append(neither, readsSaid(in.reads)+" "+in.why.words())
			}
		}
		if len(neither) > 0 {
			fmt.Fprintf(w, "  %s %s, in neither family's row\n", label("neither"), strings.Join(neither, "; "))
		}
		var assessed []string
		for _, a := range l.Assessments {
			assessed = append(assessed, assessmentSaid(c, a))
		}
		lines(w, label("assessed"), assessed)
		lines(w, label("own past"), pastsSaid(c, l.OwnPast))
		fmt.Fprintf(w, "  %s what it found at level %d, by outcome:\n", label("outcomes"), l.Level)
		for _, outcome := range Outcomes {
			fmt.Fprintf(w, "  %s %s\n", label("  "+outcome), grades(l.Findings[outcome]))
		}
	}
}

// rowSaid are a reader's row's metrics, a line each: its co-reader recall at
// each grade and on highs to mediums, its unique finds, its false findings,
// and its late misses, each with its span.
func rowSaid(r ReaderRow) []string {
	var said []string
	for _, metric := range Percentages {
		if metric != FalseFindings {
			p := r.Percentages[metric]
			said = append(said, metric+" "+percentSaid(p)+"; "+spanSaid(p.Span))
		}
	}
	var unique []string
	for _, grade := range Severities {
		unique = append(unique, fmt.Sprintf("%d %s", r.UniqueFinds.ByGrade[grade], grade))
	}
	falses := r.Percentages[FalseFindings]
	late := "none left out, as no finding is traced yet"
	if r.LateMisses.From != "" {
		late = "none left out, counted from " + r.LateMisses.From + ", the first traced finding's day"
	}
	return append(said,
		"unique finds "+strings.Join(unique, ", ")+"; "+spanSaid(r.UniqueFinds.Span),
		FalseFindings+" "+percentSaid(falses)+"; "+spanSaid(falses.Span),
		fmt.Sprintf("late misses %d; %s", r.LateMisses.Count, late))
}

// percentSaid says a percentage as its count out of its total and, where the
// total is not 0, its percentage, a count holding a share of one to two
// decimal places.
func percentSaid(p Percentage) string {
	count := fmt.Sprintf("%.2f", p.Count)
	if p.Count == float64(int64(p.Count)) {
		count = fmt.Sprintf("%d", int64(p.Count))
	}
	if p.Percent == nil {
		return fmt.Sprintf("%s of %d", count, p.Of)
	}
	return fmt.Sprintf("%s of %d (%.1f%%)", count, p.Of, *p.Percent)
}

// spanSaid says how many reads a metric left out as incomplete and the first
// day it counts.
func spanSaid(s Span) string { return spanIn(s, readsSaid) }

// spanIn says how many rows a metric left out as incomplete, by said, and the
// first day it counts, with how many of the rows it counted have no day: a
// metric that counted rows of no day alone says so, never that it counted
// none.
func spanIn(s Span, said func(int) string) string {
	return spanWith(s, said, " left out as incomplete")
}

// spanWith is spanIn with its own words for why the rows it left out were.
func spanWith(s Span, said func(int) string, why string) string {
	left := "none left out"
	if s.LeftOut > 0 {
		left = said(s.LeftOut) + why
	}
	switch {
	case s.From == "" && s.Undated == 0:
		return left + ", none counted"
	case s.From == "":
		return left + ", " + said(s.Undated) + " counted with no day"
	case s.Undated > 0:
		return left + ", counted from " + s.From + ", and " + said(s.Undated) + " with no day"
	}
	return left + ", counted from " + s.From
}

// readsSaid says a number of reads.
func readsSaid(n int) string { return counted(n, "read") }

// buildsSaid says a number of builds, shadowsSaid of shadows, rowsCounted of
// rows, and triesSaid of shadow tries.
func buildsSaid(n int) string  { return counted(n, "build") }
func shadowsSaid(n int) string { return counted(n, "shadow") }
func rowsCounted(n int) string { return counted(n, "row") }
func triesSaid(n int) string {
	if n == 1 {
		return "1 shadow try"
	}
	return fmt.Sprintf("%d shadow tries", n)
}

// counted says n of thing, one or more.
func counted(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// assessmentSaid says an assessment against its leader, or against half,
// with its early mark where it has one.
func assessmentSaid(c cli.Palette, a Assessment) string {
	switch {
	case a.AgainstHalf:
		return a.Metric + ": " + halfSaid(c, a.Assessment) + markSaid(c, a.Early)
	case a.NoLeader != HasLeader:
		return a.Metric + ": " + c.Dim(noLeaderSaid(a.NoLeader))
	case a.Leads && a.Early:
		return a.Metric + ": " + c.Green("the leader") + ", " + c.Yellow("early, as every entry of its tier there is")
	case a.Leads:
		return a.Metric + ": " + c.Green("the leader")
	}
	return a.Metric + ": " + standingSaid(c, a.Assessment) + ", " + c.Bold(a.Leader) + markSaid(c, a.Early)
}

// markSaid is the early mark set after an assessment, an own past, or a case
// of the flag that is marked early, the one place a person's words for it are
// built: that it is early, and why, resting on too few counts to be sure; ""
// where it is not marked.
func markSaid(c cli.Palette, early bool) string {
	if !early {
		return ""
	}
	return "; " + c.Yellow("early") + ", resting on too few counts to be sure"
}

// standingSaid is a standing's words against the leader, the one place a
// person's are built.
func standingSaid(c cli.Palette, s Standing) string {
	switch s {
	case Behind:
		return c.Yellow("behind") + " the leader"
	case Ahead:
		return c.Green("ahead") + " of the leader"
	case Close:
		return "close to the leader"
	case Unassessed:
	}
	return "not assessed against the leader, as a side counts nothing and has no range"
}

// halfSaid is a standing's words against half, lower better, the one place a
// person's are built.
func halfSaid(c cli.Palette, s Standing) string {
	switch s {
	case Behind:
		return c.Yellow("behind") + " half, its range wholly above it"
	case Ahead:
		return c.Green("ahead") + " of half, its range wholly below it"
	case Close:
		return "close to half, its range holding it"
	case Unassessed:
	}
	return "not assessed against half, as it counts nothing and has no range"
}

// noLeaderSaid is why an assessment has no leader, the one place a person's
// words for it are built.
func noLeaderSaid(n NoLeader) string {
	switch n {
	case NoLeaderRetired:
		return "no leader: the entry is retired, and a retired entry is assessed against none"
	case NoLeaderAtLevel:
		return "no leader: no entry of its tier that takes work has this percentage in a row of its level and kind"
	case HasLeader:
	}
	return ""
}

// printReadersReport prints what the readers' summary says beside its rows:
// the percentages assessed and each one's direction, the days causes and
// traced findings are written from, the leaders, and its own list of what it
// left out.
func printReadersReport(w io.Writer, c cli.Palette, label func(string) string, s ReadersReport) {
	var extra []string
	for _, metric := range s.Assessed {
		if !slices.Contains(CorePercentages, metric) {
			extra = append(extra, metric)
		}
	}
	assessed := "the core percentages " + strings.Join(CorePercentages, " and ")
	if len(extra) > 0 {
		assessed += ", and " + strings.Join(extra, ", ") + " by --assess"
	}
	fmt.Fprintf(w, "\n%s assessed: %s\n", label("readers"), assessed)
	var better []string
	for _, d := range []Direction{Higher, Lower} {
		var names []string
		for _, metric := range Percentages {
			if directions[metric] == d {
				names = append(names, metric)
			}
		}
		better = append(better, d.String()+": "+strings.Join(names, ", "))
	}
	fmt.Fprintf(w, "  %s %s\n", label("  better"), strings.Join(better, "; "))
	causes := "none written yet: a known finding is not told, and counts in recall as any"
	if s.CausesFrom != "" {
		causes = "written from " + s.CausesFrom + ": before it, a known finding is not told, and counts in recall as any"
	}
	fmt.Fprintf(w, "  %s %s\n", label("  causes"), causes)
	traced := "no finding is traced yet, so no late miss counts"
	if s.TracedFrom != "" {
		traced = "from " + s.TracedFrom + ", the first traced finding's day, late misses count"
	}
	fmt.Fprintf(w, "  %s %s\n", label("  traced"), traced)
	var leaders []string
	for _, l := range s.Leaders {
		said := fmt.Sprintf("tier %d, level %d, %s: %s", l.Tier, l.Level, l.Metric, c.Bold(l.Key))
		if l.Early {
			said += ", " + c.Yellow("early, as every entry it leads is")
		}
		leaders = append(leaders, said)
	}
	lines(w, label("  leaders"), leaders)
	list(w, label("  left out"), s.LeftOut)
}

// printBatches prints the batches under the entries: each Builder batch in
// the charter's order, then each reader batch in its file's, each with its
// keys, its state, what it counted, and what is named under it; then what no
// batch holds.
func printBatches(w io.Writer, c cli.Palette, label func(string) string, b Batches) {
	if len(b.Builder) == 0 {
		fmt.Fprintf(w, "\n%s %s\n", label("builder batch"), c.Dim("none: the charter holds no [[shadow_batch]]"))
	}
	for _, bb := range b.Builder {
		fmt.Fprintf(w, "\n%s  %s\n", c.Bold("builder batch "+bb.Builder), batchKeys(bb.Batch))
		printBatch(w, c, label, bb.Batch)
	}
	if len(b.Reader) == 0 {
		fmt.Fprintf(w, "\n%s %s\n", label("reader batch"), c.Dim("none"))
	}
	for _, rb := range b.Reader {
		entry := rb.Entry
		if entry == "" {
			entry = "of no entry"
		}
		keys := batchKeys(rb.Batch)
		if rb.Okayed != "" {
			keys += fmt.Sprintf(", okayed %q", printable(rb.Okayed))
		}
		fmt.Fprintf(w, "\n%s  %s\n", c.Bold("reader batch "+cli.WrittenOut(entry)), keys)
		printBatch(w, c, label, rb.Batch)
	}
	if len(b.Named) > 0 {
		fmt.Fprintln(w)
		list(w, label("no batch"), b.Named)
	}
}

// batchKeys says a batch's keys: its levels, count, from, and ended.
func batchKeys(b Batch) string {
	said := fmt.Sprintf("levels %s, count %d, from %s", levelsSaid(b.Levels), b.Count, orNoDay(b.From))
	if b.Ended != "" {
		said += ", ended " + b.Ended
	}
	return said
}

// printBatch prints a batch's state, what it counted, and what is named
// under it.
func printBatch(w io.Writer, c cli.Palette, label func(string) string, b Batch) {
	var state string
	switch b.State {
	case StateCancelled:
		state = c.Dim("cancelled: its ended is its from")
	case StateNotBegun:
		state = c.Yellow("not begun: its from is after today")
	case StateFull:
		state = c.Green("full") + ": its ended is to be written " + b.FullDay
	case StateStopped:
		state = c.Yellow("stopped with room left, at its ended")
		if b.StoppedBy == StoppedByMove {
			state = c.Yellow("stopped with room left, at its entry's move")
		}
	case StateOpen:
		state = c.Green("open")
	default:
		state = c.Red("no state: it counts no read")
	}
	fmt.Fprintf(w, "  %s %s\n", label("state"), state)
	counted := fmt.Sprintf("%d of %d", len(b.Counted), b.Count)
	if len(b.Counted) > 0 {
		counted += ": " + strings.Join(b.Counted, ", ")
	}
	fmt.Fprintf(w, "  %s %s\n", label("counted"), counted)
	list(w, label("named"), b.Named)
}

// orNoDay is a day, or says there is none.
func orNoDay(day string) string {
	if day == "" {
		return "none read"
	}
	return day
}

// printBuilder prints a Builder entry's summary: each row of its builds of new
// work, of its builds of fixes, of its shadows, and of its shadow tries, by
// level, each with its metrics, a row of new work or of shadows with its
// assessments and its own past, a row of tries with its assessments and its
// own past where --assess gave it any; then the builds and tries it left
// out, the builds it names, and the tries whose skew cannot be told.
func printBuilder(w io.Writer, c cli.Palette, label func(string) string, b *BuilderSummary) {
	if len(b.NewWork)+len(b.Fixes)+len(b.Shadows)+len(b.Tries) == 0 {
		fmt.Fprintf(w, "  %s\n", c.Dim("no build or shadow at any level"))
	}
	under := strings.Repeat(" ", 14)
	for _, kind := range []struct {
		name string
		rows []BuildRow
	}{{"new work", b.NewWork}, {"fixes", b.Fixes}} {
		for _, r := range kind.rows {
			fmt.Fprintf(w, "  %s\n", c.Bold(fmt.Sprintf("level %d, %s", r.Level, kind.name)))
			fmt.Fprintf(w, "  %s %s (%d merged, %d closed)\n", label("builds"), buildsSaid(r.Builds), r.Merged, r.Closed)
			for _, line := range buildRowSaid(r) {
				fmt.Fprintf(w, "  %s %s\n", under, line)
			}
			printAssessed(w, c, label, r.Assessments, r.OwnPast)
		}
	}
	for _, r := range b.Shadows {
		fmt.Fprintf(w, "  %s\n", c.Bold(fmt.Sprintf("level %d, shadows", r.Level)))
		fmt.Fprintf(w, "  %s %s, %d of them compared; %s\n", label("shadows"), shadowsSaid(r.Shadows), r.Compared, spanWith(r.ComparedSpan, shadowsSaid, " with no comparer row left out"))
		for _, line := range shadowRowSaid(r) {
			fmt.Fprintf(w, "  %s %s\n", under, line)
		}
		printAssessed(w, c, label, r.Assessments, r.OwnPast)
	}
	for _, r := range b.Tries {
		fmt.Fprintf(w, "  %s\n", c.Bold(fmt.Sprintf("level %d, shadow tries", r.Level)))
		fmt.Fprintf(w, "  %s %s\n", label("results"), triesSaid(r.Results))
		passes := r.Percentages[ShadowGatePasses]
		said := append([]string{ShadowGatePasses + " " + percentSaid(passes) + "; " + spanIn(passes.Span, triesSaid), returnsSaid(r.GateReturns, triesSaid)},
			measuresSaid(r.CostUSD, r.EquivalentUSD, r.CostSpan, r.Minutes, r.MinutesSpan, r.BehaviourLines, r.BehaviourSpan, triesSaid)...)
		for _, line := range said {
			fmt.Fprintf(w, "  %s %s\n", under, line)
		}
		printAssessed(w, c, label, r.Assessments, r.OwnPast)
	}
	list(w, label("left out"), b.LeftOut)
	list(w, label("named"), b.Named)
	list(w, label("unknown"), b.Unknown)
}

// printAssessed prints a row's assessments, where it has any, and its own
// past, where it has one.
func printAssessed(w io.Writer, c cli.Palette, label func(string) string, assessments []Assessment, ownPast []Past) {
	var assessed []string
	for _, a := range assessments {
		assessed = append(assessed, assessmentSaid(c, a))
	}
	lines(w, label("assessed"), assessed)
	lines(w, label("own past"), pastsSaid(c, ownPast))
}

// pastsSaid are a row's own past, a line each percentage, or one line where
// there is no evaluation to split it at; none where it has no own past.
func pastsSaid(c cli.Palette, pasts []Past) []string {
	if len(pasts) > 0 && pasts[0].NoEvaluation {
		return []string{c.Dim("none yet: no evaluation's record to split its units at")}
	}
	var said []string
	for _, p := range pasts {
		said = append(said, p.Metric+": "+pastSaid(c, p))
	}
	return said
}

// pastSaid is a percentage set against its own past: its standing, then its
// units after the last evaluation's day against those on or before it, and
// those it counted with no day, in neither; then its early mark where it has
// one.
func pastSaid(c cli.Palette, p Past) string {
	said := pastStandingSaid(c, p.Assessment)
	if p.After == nil || p.Before == nil {
		return said + markSaid(c, p.Early)
	}
	said += fmt.Sprintf(", %s after the last evaluation against %s on or before it", percentSaid(*p.After), percentSaid(*p.Before))
	if p.Undated > 0 {
		said += fmt.Sprintf("; %d with no day in neither", p.Undated)
	}
	return said + markSaid(c, p.Early)
}

// pastStandingSaid is a standing's words against its own past, the one place
// a person's are built.
func pastStandingSaid(c cli.Palette, s Standing) string {
	switch s {
	case Behind:
		return c.Yellow("behind") + " its own past"
	case Ahead:
		return c.Green("ahead") + " of its own past"
	case Close:
		return "close to its own past"
	case Unassessed:
	}
	return "not set against its own past, as a side counts nothing and has no range"
}

// evaluationSaid is the last evaluation: its day, the names of its records,
// and the day of the one before it; or that there is none, the studio holding
// no folder of them or no record in it.
func evaluationSaid(c cli.Palette, ev Evaluation) string {
	const so = ", so no row is set against its own past, and every case that holds now fires"
	switch {
	case ev.NoFolder:
		return c.Yellow("none: the studio has no "+EvaluationsDir+" folder") + so
	case ev.Day == "":
		return c.Yellow("none: "+EvaluationsDir+" holds no evaluation's record") + so
	}
	names := make([]string, len(ev.Names))
	for i, name := range ev.Names {
		names[i] = cli.WrittenOut(printable(name))
	}
	said := "the last on " + c.Bold(ev.Day) + ", " + strings.Join(names, " and ")
	if ev.Before == "" {
		return said + "; none before it"
	}
	return said + "; the one before it on " + ev.Before
}

// caseSaid is a case of the flag that fires: its entry, level, kind, and
// percentage, the comparison it holds with its assessment, and its early mark
// where it has one.
func caseSaid(c cli.Palette, k Case) string {
	return fmt.Sprintf("%s, level %d, %s, %s: %s", c.Bold(k.Key), k.Level, kindSaid(k.Kind), k.Metric, versusSaid(c, k)) + markSaid(c, k.Early)
}

// kindSaid is a kind of row's name for a person.
func kindSaid(kind string) string {
	switch kind {
	case KindAssigned:
		return "assigned Builder"
	case KindShadow:
		return "Builder shadow"
	}
	return "reader"
}

// versusSaid is the comparison a case of the flag holds, with its
// assessment: its standing in the words its comparison's own are built in
// (pastStandingSaid, standingSaid, halfSaid), with the tier and the entry it
// is set against where it has one. A case against the worst of the tier above
// holds only ahead of it, whose words are built here alone.
func versusSaid(c cli.Palette, k Case) string {
	switch k.Versus {
	case VersusOwnPast:
		return pastStandingSaid(c, k.Assessment)
	case VersusLeader:
		return standingSaid(c, k.Assessment) + " of its tier, " + c.Bold(k.Other)
	case VersusWorstAbove:
		return c.Green("ahead") + fmt.Sprintf(" of the worst of tier %d that takes work, ", k.Tier+1) + c.Bold(k.Other)
	case VersusHalf:
		return halfSaid(c, k.Assessment)
	}
	return ""
}

// buildRowSaid are a row of builds' metrics, a line each, each with its span:
// its gate passed first try, its clean first builds beside those counted with
// their check unknown, its held findings, its unfulfilled findings, its late
// misses, its fix rounds, its gate returns, and its cost, minutes, and
// behaviour lines.
func buildRowSaid(r BuildRow) []string {
	gate := r.Percentages[GateFirstTry]
	said := []string{GateFirstTry + " " + percentSaid(gate) + "; " + spanIn(gate.Span, buildsSaid)}
	if clean, ok := r.Percentages[CleanFirstBuilds]; ok {
		said = append(said, fmt.Sprintf("%s %s, the check unknown on %s; %s", CleanFirstBuilds, percentSaid(clean), buildsSaid(r.CheckUnknown), spanIn(clean.Span, buildsSaid)))
	}
	late := "none left out, as no finding is traced yet"
	if r.LateMisses.From != "" {
		late = "none left out, counted from " + r.LateMisses.From + ", the first traced finding's day"
	}
	said = append(said,
		"held "+grades(r.Held.ByGrade)+"; "+spanIn(r.Held.Span, buildsSaid),
		"held, a comparison's alone, "+grades(r.Held.Comparison)+"; "+spanIn(r.Held.Span, buildsSaid),
		fmt.Sprintf("unfulfilled %d; %s", r.Unfulfilled.Count, spanIn(r.Unfulfilled.Span, buildsSaid)),
		fmt.Sprintf("late misses %d; %s", r.LateMisses.Count, late),
		fmt.Sprintf("fix rounds %d over %s; %s", r.FixRounds, buildsSaid(r.FixRoundsOver), spanIn(r.FixRoundsSpan, buildsSaid)),
		returnsSaid(r.GateReturns, buildsSaid))
	said = append(said, measuresSaid(r.CostUSD, r.EquivalentUSD, r.CostSpan, r.Minutes, r.MinutesSpan, r.BehaviourLines, r.BehaviourSpan, buildsSaid)...)
	said[len(said)-1] += earlier(r.EarlierHeads, r.UnknownHeads)
	return said
}

// returnsSaid says a row's gate returns over the builds or shadow tries it
// counted, said by said, and how many failed each check, saying that the
// split's sum may pass the total, a return counted under each check it
// failed; with its span, which leaves out a build or a try where a failed
// check of its runs names no mender.
func returnsSaid(g Returns, said func(int) string) string {
	line := fmt.Sprintf("gate returns %d over %s", g.Count, said(g.Over))
	if len(g.ByCheck) > 0 {
		var by []string
		for _, check := range slices.Sorted(maps.Keys(g.ByCheck)) {
			by = append(by, fmt.Sprintf("%d %s", g.ByCheck[check], printable(check)))
		}
		line += ", by the check each failed: " + strings.Join(by, ", ") + " (a return counts under each check it failed, so these may sum past the total)"
	}
	return line + "; " + spanWith(g.Span, said, " left out where a failed check names no mender")
}

// measuresSaid are a row's cost, its money and its equivalent apart, its
// minutes, and its behaviour lines, a line each, each with its span, its rows
// said by said: behaviour lines leave out the rows that hold no count of them.
func measuresSaid(money, equivalent float64, cost Span, minutes float64, spent Span, lines int, counted Span, said func(int) string) []string {
	return []string{
		"cost " + dollars(money, equivalent) + "; " + spanIn(cost, said),
		fmt.Sprintf("minutes %.1f; %s", minutes, spanIn(spent, said)),
		fmt.Sprintf("behaviour lines %d; %s", lines, spanWith(counted, said, " with no count left out")),
	}
}

// shadowRowSaid are a row of shadows' metrics, a line each, each with its
// span: its paired findings, each build's, and each shadow's difference; its
// shadow's part of them and its matched or beaten; each provider's calls; and
// its split.
func shadowRowSaid(r ShadowRow) []string {
	var diffs []string
	for _, tk := range slices.Sorted(maps.Keys(r.Paired.Differences)) {
		diffs = append(diffs, fmt.Sprintf("%s %+d", printable(tk), r.Paired.Differences[tk]))
	}
	said := []string{fmt.Sprintf("paired held, the lead's %s; the shadow's %s; over %s; %s", grades(r.Paired.Lead), grades(r.Paired.Shadow), counted(r.Paired.Tickets, "ticket"), spanIn(r.Paired.Span, shadowsSaid))}
	if len(diffs) > 0 {
		said = append(said, "the shadow's held highs to mediums less the lead's: "+strings.Join(diffs, ", "))
	}
	for _, metric := range []string{ShadowPart, MatchedOrBeaten} {
		p := r.Percentages[metric]
		said = append(said, metric+" "+percentSaid(p)+"; "+spanIn(p.Span, shadowsSaid))
	}
	for _, provider := range slices.Sorted(maps.Keys(r.Calls)) {
		by, name := r.Calls[provider], printable(provider)
		if provider == "" {
			name = "no provider"
		}
		said = append(said, fmt.Sprintf("calls of %s: %d for the lead's Builder, %d for the shadow's, %d both; %s", name, by.Lead, by.Shadow, by.Both, spanIn(by.Span, rowsCounted)))
	}
	return append(said, "split "+percentSaid(r.Split)+" of the compared shadows with a call, their comparers' rows disagreeing; "+spanIn(r.Split.Span, shadowsSaid))
}

// printBuildersReport prints what the Builders' summary says beside its rows:
// the percentages assessed, each one's direction, the leaders, and its own
// lists of the rows of comparisons.csv it leaves out and of those it names
// that still count.
func printBuildersReport(w io.Writer, c cli.Palette, label func(string) string, s BuildersReport) {
	var extra []string
	for _, metric := range s.Assessed {
		if !slices.Contains(BuilderCorePercentages, metric) {
			extra = append(extra, metric)
		}
	}
	assessed := fmt.Sprintf("the core percentages %s, %s, against half, and %s", CleanFirstBuilds, ShadowPart, MatchedOrBeaten)
	if len(extra) > 0 {
		assessed += ", and " + strings.Join(extra, ", ") + " by --assess"
	}
	fmt.Fprintf(w, "\n%s assessed: %s\n", label("builders"), assessed)
	var better []string
	for _, d := range []Direction{Higher, Lower} {
		var names []string
		for _, metric := range BuilderPercentages {
			if directions[metric] == d {
				names = append(names, metric)
			}
		}
		better = append(better, d.String()+": "+strings.Join(names, ", "))
	}
	fmt.Fprintf(w, "  %s %s\n", label("  better"), strings.Join(better, "; "))
	var leaders []string
	for _, l := range s.Leaders {
		said := fmt.Sprintf("tier %d, level %d, %s, %s: %s", l.Tier, l.Level, l.Kind, l.Metric, c.Bold(l.Key))
		if l.Early {
			said += ", " + c.Yellow("early, as every entry it leads is")
		}
		leaders = append(leaders, said)
	}
	lines(w, label("  leaders"), leaders)
	list(w, label("  left out"), s.LeftOut)
	list(w, label("  named"), s.Named)
}

// list prints items under label, one a line, each written out.
func list(w io.Writer, label string, items []string) {
	written := make([]string, len(items))
	for i, item := range items {
		written[i] = cli.WrittenOut(item)
	}
	lines(w, label, written)
}

// lines prints items under label, one a line, as they are: saasy's own words
// and roster keys, colored where the palette colors, and no table's text.
func lines(w io.Writer, label string, items []string) {
	for i, item := range items {
		if i > 0 {
			label = strings.Repeat(" ", 14)
		}
		fmt.Fprintf(w, "  %s %s\n", label, item)
	}
}

// grades says a count at each grade, highest first.
func grades(by map[string]int) string {
	said := make([]string, len(Severities))
	for i, grade := range Severities {
		said[i] = fmt.Sprintf("%d %s", by[grade], grade)
	}
	return strings.Join(said, ", ")
}

// earlier says how many merged pull requests' counts are an earlier head's,
// and of how many that cannot be told.
func earlier(n, unknown int) string {
	var said []string
	if n > 0 {
		said = append(said, fmt.Sprintf("%d merged's an earlier head's: a push after the gate", n))
	}
	if unknown > 0 {
		said = append(said, fmt.Sprintf("%d merged with no head or verified commit to tell", unknown))
	}
	if len(said) == 0 {
		return ""
	}
	return " (" + strings.Join(said, "; ") + ")"
}

func orNone(commit string) string {
	if commit == "" {
		return "no commit"
	}
	return commit
}

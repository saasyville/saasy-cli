package tally

import (
	"context"
	"fmt"
	"io"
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
		Short: "Count each Builder's results in its window, and sum up and assess each reader's reads by level",
		Long: `Count each Builder entry of the project's roster over its window, from its
since, and sum up each reader entry's reads by level, with no window, the
records pulled first and read through the index's views, and the readers' rows
of the studio named by --studio (` + ReadsFile + ` and ` + FindingsFile + `, as
they stand) loaded for this run alone, never stored in the index.

A Builder's results at its own tier are its pull requests in the window,
merged or closed, at a level its tier takes, a gate judged again counting
with the run it continues and a run the retry table sends again (the
vendor's failure or the machine's) no first try; as a candidate, its
finished shadows that are not skewed (their ticket version or Inputs' digest
not their real run's), each its ticket's result: the try the retry table
leaves as its result, every try's cost and time counted with it. A move's
count is met at 5 results, at 10 into tier 5; a reader's reads meet no move.
A pull request a swapped run is of, a skewed shadow, and a shadow's try sent
again are left out and named (a shadow's result left out takes its every
try's cost and time with it). A sum of behaviour lines
says how many of its rows held no count. A sum of costs is money, and the
cost of runs on a person's plan, on an account of kind subscription or of
the plan kinds since removed, claude and chatgpt, priced at API rates as an
equivalent and never money, is said beside it and never added to it; a run
whose record names no account, its kind unknown, is counted as money.

` + FindingsFile + ` holds every finding at every grade (high, medium-high,
medium, medium-low, and low), held or not, a row for each reader of the pull
request, each with its outcome, how the finding was answered: fixed, backlog,
and dropped are held, and so is an empty outcome, the older rows'; wrong and
intentional are not held, and are left out of every held count; any other
outcome leaves its row out, named, as an unknown grade does. A pull request's
held findings are its distinct findings at each of the five grades, its
medium-lows and lows "not recorded", which is not 0, unless it has a read in
` + ReadsFile + ` and every read of it carries outcomes yes, the read's mark
that its findings at every grade were written with their outcomes; a Builder's
sums say how many of its pull requests had them not recorded.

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
reader's metric takes in a finding whose round is grade. A metric leaves out
what is not complete for it rather than guess. Recall and unique finds need
outcomes yes on every read of the pull request. False findings need two
things: outcomes yes on every read of the pull request too, and a cause on
every finding of the read. A known finding is told apart only from the
first day any cause is written, and counts as any finding before it. Late
misses leave no read out: each counts on its own day, from the first traced
finding's day. Each metric prints how many reads it left out and the first
day it counts, and the summary prints those two days; none is fixed in the
code. A row's day is the studio's own, the machine's local day.

Every row of all reads is assessed on two core percentages,
recall-high-to-medium and false-findings, and for this run on any other of
the seven above that --assess <metric> names, the flag given once or more.
Each tier, level, and percentage has a leader: among the entries that take
work, active at tier 1 to 5, the best one that is not early, where a tie
goes to the one with more counted and then to the key's order. Where every
one is early, the best of them leads all the same, and each assessment
against it is early. An assessment is early where the row or its leader
rests on fewer than 10 counted or fewer than 5 pull requests; otherwise
their 90% Wilson ranges (z = 1.645) decide it, the row close to its leader
where the two overlap, as two ranges that meet at an end do, and ahead or
behind where they do not. An entry that is inactive or retired still prints
its rows but never leads, and a retired one has no leader to be assessed
against. Each row's own past reads "not yet counted".

Under its rows, a reader prints at each level what it found by outcome and
grade: the rows it found (found yes) with an outcome, a reader's name and an
effort that place them, and a date that is a day. Any other row it found
with an outcome is listed, and counts as its outcome says for the pull
request it is matched to, as below.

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
1, writes repo on every row of both tables.

It counts the shadow batches, after the entries and the readers' summary's
own lines. Each [[shadow_batch]] of the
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
holds no batch, which the tally says.

Its first lines name the project's records commit and the studio's commit
the tables and the reader batches came from, saying so when the tables hold
rows that commit lacks (rows not in that commit), and when the reader
batches' file differs from it (batches not in that commit). It
prints each Builder's counts toward its moves and each reader's assessments,
and leaves whether an entry moves to the tier criteria in the studio's
` + config.StudioMarksFile + `, which it never reads, while the rows it
reads stay in ` + config.StudioReviewersDir + `/. It changes no file; --json
prints the same.`,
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
	cmd.Flags().StringVar(&studio, "studio", "", "the studio's folder, a git repository, whose readers' tables are read (required)")
	cmd.Flags().StringArrayVar(&assess, "assess", nil, "a readers' percentage to assess for this run beside the core ones, by the name the summary prints: "+strings.Join(Percentages, ", ")+" (may be given more than once)")
	_ = cmd.MarkFlagRequired("studio")
	root.AddCommand(cmd)
}

// Of is the tally of project's entries with the readers' tables of the studio
// at studio, the readers' summary assessing the core percentages and those
// assess names, each a name CheckAssess takes.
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
	rep := &Report{Project: name, Uncommitted: []string{}, LeftOut: []string{}}
	if rep.Studio, rep.StudioCommit, rep.Uncommitted, err = studioAt(ctx, p, cfg, studio); err != nil {
		return nil, err
	}
	tables, err := readTables(rep.Studio)
	if err != nil {
		return nil, err
	}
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
	if rep.Entries, err = Tally(ctx, conn, name, ch.Roster, tables, assess...); err != nil {
		return nil, err
	}
	rep.Readers = tables.Summary
	// After the tally, which takes out of the tables each row that gives no
	// repo where its number is more than one repository's, and tells the
	// findings whose repo matches none of the project's pull requests, which a
	// name here does not call held still (Finding.byOutcome).
	rep.LeftOut = append(rep.LeftOut, tables.LeftOut...)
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
// and which of the readers' tables, and the reader batches' file, differ from
// that commit. The Architect's session writes the studio's files and not its
// git folder, which the floor closes to it; the studio is a held repository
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
		if path == ReadsFile || path == FindingsFile || path == ReaderShadowsFile {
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
	var rows, batches []string
	for _, path := range rep.Uncommitted {
		if path == ReaderShadowsFile {
			batches = append(batches, path)
		} else {
			rows = append(rows, path)
		}
	}
	if len(rows) > 0 {
		studio += "; " + c.Yellow("rows not in that commit: "+strings.Join(rows, ", "))
	}
	if len(batches) > 0 {
		studio += "; " + c.Yellow("batches not in that commit: "+strings.Join(batches, ", "))
	}
	fmt.Fprintf(w, "%s %s\n", label("studio"), studio)
	readers := false
	for _, e := range rep.Entries {
		// A reader's header says it takes no work, as its rows are still
		// assessed; a Builder's prints as it always has.
		header := fmt.Sprintf("tier %d, since %s", e.Tier, e.Since)
		switch {
		case e.Reader == nil:
		case retired(e):
			header += ", " + c.Yellow("retired: it takes no work")
		case !e.Active:
			header += ", " + c.Yellow("inactive: it takes no work")
		}
		fmt.Fprintf(w, "\n%s  %s\n", c.Bold(e.Key), header)
		switch {
		case e.Pulls != nil:
			p := e.Pulls
			fmt.Fprintf(w, "  %s %d (%d merged, %d closed): %d fix rounds over %d of %d pull requests, %d first-try gate passes, held %d high, %d medium-high, %d medium, %s; %s, %.1f min, %s%s\n",
				label("pull requests"), p.Results, p.Merged, p.Closed, p.FixRounds, p.FixRoundsOver, p.Results, p.FirstTries, p.Held["high"], p.Held["medium-high"], p.Held["medium"], lows(p), dollars(p.CostUSD, p.EquivalentUSD), p.Minutes,
				behaviour(p.BehaviourLines, p.NoBehaviourLines), earlier(p.EarlierHeads, p.UnknownHeads))
			fmt.Fprintf(w, "  %s %s\n", label("  count"), count(c, p.Count))
			list(w, label("  left out"), p.LeftOut)
			s := e.Shadows
			fmt.Fprintf(w, "  %s %d: %d gate passes; %s, %.1f min, %s\n", label("shadows"), s.Results, s.GatePasses, dollars(s.CostUSD, s.EquivalentUSD), s.Minutes, behaviour(s.BehaviourLines, s.NoBehaviourLines))
			fmt.Fprintf(w, "  %s %s\n", label("  count"), count(c, s.Count))
			list(w, label("  unknown"), s.Unknown)
			list(w, label("  left out"), s.LeftOut)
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
		fmt.Fprintf(w, "  %s %s\n", label("own past"), l.OwnPast)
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
// total is not 0, its percentage.
func percentSaid(p Percentage) string {
	if p.Percent == nil {
		return fmt.Sprintf("%d of %d", p.Count, p.Of)
	}
	return fmt.Sprintf("%d of %d (%.1f%%)", p.Count, p.Of, *p.Percent)
}

// spanSaid says how many reads a metric left out as incomplete and the first
// day it counts.
func spanSaid(s Span) string {
	left := "none left out"
	if s.LeftOut > 0 {
		left = readsSaid(s.LeftOut) + " left out as incomplete"
	}
	if s.From == "" {
		return left + ", none counted"
	}
	return left + ", counted from " + s.From
}

// readsSaid says a number of reads.
func readsSaid(n int) string {
	if n == 1 {
		return "1 read"
	}
	return fmt.Sprintf("%d reads", n)
}

// assessmentSaid says an assessment against its leader.
func assessmentSaid(c cli.Palette, a Assessment) string {
	switch {
	case a.NoLeader != HasLeader:
		return a.Metric + ": " + c.Dim(noLeaderSaid(a.NoLeader))
	case a.Leads && a.Assessment == Early:
		return a.Metric + ": " + c.Green("the leader") + ", " + c.Yellow("early, as every entry of its tier there is")
	case a.Leads:
		return a.Metric + ": " + c.Green("the leader")
	}
	return a.Metric + ": " + standingSaid(c, a.Assessment) + ", " + c.Bold(a.Leader)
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
	case Early:
		return c.Dim("early") + " against the leader"
	}
	return "not assessed against the leader"
}

// noLeaderSaid is why an assessment has no leader, the one place a person's
// words for it are built.
func noLeaderSaid(n NoLeader) string {
	switch n {
	case NoLeaderRetired:
		return "no leader: the entry is retired, and a retired entry is assessed against none"
	case NoLeaderAtLevel:
		return "no leader: no entry of its tier that takes work reads at its level"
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

// count says a count and each move's.
func count(c cli.Palette, n Count) string {
	var said []string
	for _, m := range n.Moves {
		if m.Met {
			said = append(said, c.Green(fmt.Sprintf("met for a move into tier %d (%d)", m.Into, m.Need)))
		} else {
			said = append(said, fmt.Sprintf("%d of %d for a move into tier %d", n.Results, m.Need, m.Into))
		}
	}
	return fmt.Sprintf("%d results: %s", n.Results, strings.Join(said, "; "))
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

// lows says a Builder's held medium-lows and lows, and on how many of its pull
// requests they were not recorded: "not recorded" alone where every one was.
func lows(p *Pulls) string {
	switch unrecorded := p.Held[NotRecorded]; {
	case unrecorded > 0 && unrecorded == p.Results:
		return "medium-low and low not recorded"
	case unrecorded > 0:
		return fmt.Sprintf("%d medium-low, %d low (not recorded on %d of the %d)", p.Held["medium-low"], p.Held["low"], unrecorded, p.Results)
	}
	return fmt.Sprintf("%d medium-low, %d low", p.Held["medium-low"], p.Held["low"])
}

// grades says a count at each grade, highest first.
func grades(by map[string]int) string {
	said := make([]string, len(Severities))
	for i, grade := range Severities {
		said[i] = fmt.Sprintf("%d %s", by[grade], grade)
	}
	return strings.Join(said, ", ")
}

// behaviour says a sum of behaviour lines and how many of its rows held none.
func behaviour(sum, none int) string {
	if none == 0 {
		return fmt.Sprintf("%d behaviour lines", sum)
	}
	return fmt.Sprintf("%d behaviour lines (%d with no count)", sum, none)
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

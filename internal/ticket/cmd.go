package ticket

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// RegisterCommands adds `ticket ...` and `doctor-state` to the root.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var project string
	tk := &cobra.Command{
		Use:   "ticket",
		Short: "File, read, and update tickets; works with no daemon",
	}
	tk.PersistentFlags().StringVar(&project, "project", "", "project name (optional when only one project is registered)")
	tk.AddCommand(
		newCreateCmd(out, &project),
		newGetCmd(out, &project),
		newListCmd(out, &project),
		newReadyCmd(out, &project),
		newClaimCmd(out, &project),
		newScheduleCmd(out, &project),
		newUpdateCmd(out, &project),
		newApproveCmd(out, &project),
		newRequestChangesCmd(out, &project),
		newReadyToMergeCmd(out, &project),
		newCloseCmd(out, &project),
		newContinueShadowCmd(out, &project),
		newSearchCmd(out, &project),
		newNoteCmd(out, &project),
		newAckCmd(out, &project),
		newResolveCmd(out, &project),
		newExportCmd(out, &project),
		newImportCmd(out, &project),
	)
	root.AddCommand(tk)

	var doctorProject string
	doctor := &cobra.Command{
		Use:   "doctor-state",
		Short: "Rebuild the index from the records files and report invalid files, conflicts, and unpushed commits",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, ch, err := OpenProject(cmd.Context(), out, doctorProject)
			if err != nil {
				return err
			}
			defer svc.Index.Close()
			rep, err := svc.Doctor(cmd.Context())
			if err != nil {
				return err
			}
			rep.Contracts = contractProblems(ch)
			return out.Emit(rep, func(w io.Writer) {
				c := out.Color
				field := func(label, value string) { fmt.Fprintf(w, "%s %s\n", c.Dim(fmt.Sprintf("%-10s", label)), value) }
				field("project", c.Bold(rep.Project))
				field("records", rep.Records)
				field("tickets", fmt.Sprint(rep.Tickets))
				field("runs", fmt.Sprint(rep.Runs))
				field("published", fmt.Sprint(rep.Publications))
				switch {
				case !rep.Remote:
					field("remote", "none, local-only records")
				case rep.Architect && rep.Unpushed > 0:
					field("remote", c.Yellow(fmt.Sprintf("%d commit(s) of this session's clone not yet taken by the daemon", rep.Unpushed)))
				case rep.Architect:
					field("remote", c.Green("this session's clone, level with the machine's records"))
				case rep.Unpushed > 0:
					field("remote", c.Yellow(fmt.Sprintf("%d commit(s) not yet pushed", rep.Unpushed)))
				default:
					field("remote", c.Green("up to date"))
				}
				if len(rep.Invalid) == 0 {
					field("invalid", c.Green("none"))
				}
				for i, inv := range rep.Invalid {
					label := ""
					if i == 0 {
						label = "invalid"
					}
					field(label, c.Red(inv.Path)+": "+inv.Err)
				}
				if len(rep.Conflicts) == 0 {
					field("conflicts", c.Green("none"))
				}
				for i, id := range rep.Conflicts {
					label := ""
					if i == 0 {
						label = "conflicts"
					}
					field(label, c.Red(id)+"  (saasy ticket resolve "+id+" --keep local|remote)")
				}
				if len(rep.Contracts) == 0 {
					field("contracts", c.Green("none misconfigured"))
				}
				for i, problem := range rep.Contracts {
					label := ""
					if i == 0 {
						label = "contracts"
					}
					field(label, c.Red("misconfigured")+": "+problem)
				}
			})
		},
	}
	doctor.Flags().StringVar(&doctorProject, "project", "", "project name (optional when only one project is registered)")
	root.AddCommand(doctor)
}

// contractProblems lists the Builders whose contract config is half set, as
// the charter registers them.
func contractProblems(ch *charter.Charter) []string {
	if problems := ch.Builders.ContractProblems(); problems != nil {
		return problems
	}
	return []string{}
}

// recordsSyncTimeout bounds one fetch or one push of a records repo. A write
// holds the records lock around it, and other writers wait for that lock
// (lockWait); a remote that does not answer is given up on, and the write
// goes on from the local copy or keeps its commit for the next sync.
const recordsSyncTimeout = 90 * time.Second

// wakeDaemon is how a command wakes the project's daemon on this machine
// after a write (servelock.Wake); a test stands in for it.
var wakeDaemon = servelock.Wake

// OpenService builds the Service for a project from the config and the
// project's charter, which it opens at the commit the clone is on: it
// fetches nothing, and says in one warning when the charter's folder holds
// changes nobody committed. The caller closes svc.Index.
func OpenService(ctx context.Context, out *cli.Output, project string) (*Service, error) {
	svc, _, err := OpenProject(ctx, out, project)
	return svc, err
}

// OpenProject is OpenService that also hands back the charter it opened, for
// a command that takes more from it than the Service holds: `doctor-state`
// its contract problems, `saasy review` the Builder's remote, `saasy lanes` each
// repository with its Builders and its number of lanes.
func OpenProject(ctx context.Context, out *cli.Output, project string) (*Service, *charter.Charter, error) {
	root, err := config.Root()
	if err != nil {
		return nil, nil, err
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		return nil, nil, err
	}
	name, proj, err := config.ProjectFor(cfg, project)
	if err != nil {
		return nil, nil, err
	}
	ch, err := charter.At(p, name, proj).Open(ctx)
	if err != nil {
		return nil, nil, err
	}
	if warning := ch.Warning(); warning != "" {
		out.Warnf("%s", warning)
	}
	svc, err := NewService(ctx, out, p, proj, ch)
	return svc, ch, err
}

// NewService builds the Service of the project whose charter the caller has
// opened: the ticket prefix and the Builders are the charter's, at that one
// commit. The store is under the project's records dir, the shared index at
// the root, and git is used when the records dir is a repository. That
// repository is a held one (vcs.Repo.Held): every command syncs the records,
// and the folder is one the Chief can write by hand, so its own git config
// is held to what saasy expects there before every git call, and it may hold
// no repository inside it. The caller closes svc.Index.
//
// A command started from the Architect's session (config.ArchitectSession,
// the marker's value architect exactly) works in the session's own records
// clone instead, with an index of its own: pulled from the machine's records
// folder before a read, committed after a write, never pushed; the daemon
// takes its commits by fetching. Any other value of the marker chooses no
// clone, the command working in the machine's records as from a terminal.
// Nothing wakes the daemon from there: the session cannot signal a process
// outside its boundary, and a ticket filed there reaches a run within one
// tick.
func NewService(ctx context.Context, out *cli.Output, p config.Paths, proj config.Project, ch *charter.Charter) (*Service, error) {
	name := ch.Project
	actor, machine := Actor(), Machine()
	dir, index, origin := p.Records(name), p.Index(), proj.RecordsRemote
	architect := config.ArchitectSession()
	if architect {
		dir, index, origin = p.ArchitectRecords(name), p.ArchitectIndex(name), p.Records(name)
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
			return nil, fmt.Errorf("this session's records clone is not at %s: a `saasy ticket` command started in the Architect's session writes a records clone of its own, which `saasy charter sync` run from a terminal makes", dir)
		}
	}
	kinds, harnesses, thresholds := map[string]string{}, map[string]string{}, map[string]int{}
	for n, b := range ch.Builders {
		kinds[n], harnesses[n], thresholds[n] = b.Kind, b.Harness, b.Threshold()
	}
	svc := &Service{
		Project:          name,
		Prefix:           ch.TicketPrefix,
		Store:            Store{Dir: dir, Kinds: kinds},
		Actor:            actor,
		Machine:          machine,
		Builders:         ch.Builders.Names(),
		KeptForShadowing: ch.Builders.KeptForShadowing(),
		Harnesses:        harnesses,
		Thresholds:       thresholds,
		Repository:       func(_ context.Context, builder string) (string, error) { return ch.Builders.Repository(builder), nil },
		Place:            ch.Place,
		TagWords:         ch.Tags.Canonical,
		Publishes:        ch.Publishes,
		Studio:           vcs.Repo{Dir: p.Studio(name), Held: true, Origin: proj.StudioRemote},
		Warn:             func(msg string) { out.Warnf("%s", msg) },
		Say:              func(msg string) { fmt.Fprintln(out.Stderr, out.Color.Dim(msg)) },
		Architect:        architect,
	}
	if !architect {
		svc.Wake = func() { wakeDaemon(p, name) }
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		// The session's clone takes what the daemon knows the remote to
		// hold, not the folder's branch, which holds a claim before its
		// push is settled; a records repo with no remote has only its
		// branch (vcs.Repo.FetchRemoteTracking).
		repo := &vcs.Repo{
			Dir: dir, Name: actor, Email: actor + "@" + machine, Timeout: recordsSyncTimeout,
			Held: true, Origin: origin, NoPush: architect, FetchRemoteTracking: architect && proj.RecordsRemote != "",
		}
		if err := repo.Guard(ctx); err != nil {
			return nil, fmt.Errorf("the records of project %s: %w", name, err)
		}
		svc.Repo = repo
	}
	ix, err := OpenIndex(index)
	if err != nil {
		return nil, err
	}
	svc.Index = ix
	return svc, nil
}

// withService runs fn against a refreshed service and closes the index. A
// write, seen as the records' commit moving, wakes the daemon on this
// machine, so the ticket reaches a run at once and not at the next tick.
func withService(out *cli.Output, project *string, cmd *cobra.Command, fn func(*Service) error) error {
	return withProject(out, project, cmd, func(svc *Service, _ *charter.Charter) error { return fn(svc) })
}

// withProject is withService that also hands fn the charter the service was
// built from.
func withProject(out *cli.Output, project *string, cmd *cobra.Command, fn func(*Service, *charter.Charter) error) error {
	svc, ch, err := OpenProject(cmd.Context(), out, *project)
	if err != nil {
		return err
	}
	defer svc.Index.Close()
	if err := svc.Refresh(cmd.Context()); err != nil {
		return err
	}
	before, _ := svc.head(cmd.Context())
	if err := fn(svc, ch); err != nil {
		return err
	}
	if after, known := svc.head(cmd.Context()); known && after != before && svc.Wake != nil {
		svc.Wake()
	}
	return nil
}

var priorityNames = map[int]string{PriorityHigh: "high", PriorityNormal: "normal", PriorityLow: "low"}

// StatusStyle colors a status by what it asks of a person: green needs
// nobody, yellow waits on the Chief, red needs the Chief now, machine
// states stay plain.
func StatusStyle(c cli.Palette, s string) string {
	switch s {
	case StatusReady, StatusDone, StatusAcked, StatusRuled:
		return c.Green(s)
	case StatusBacklog, StatusInReview, StatusChangesRequested, StatusBlocked, StatusOpen:
		return c.Yellow(s)
	case StatusFailed:
		return c.Red(s)
	default:
		return s
	}
}

// printTicket prints a ticket for a person; conflict, when the ticket is in
// conflict, says who made it; costs, where given, are what its runs spent,
// money and plans' equivalents apart.
func printTicket(w io.Writer, c cli.Palette, t *Ticket, conflict *ErrConflict, costs *RunCosts) {
	field := func(label, value string) { fmt.Fprintf(w, "  %s %s\n", c.Dim(fmt.Sprintf("%-9s", label)), value) }
	fmt.Fprintf(w, "%s  %s\n", c.Bold(t.ID), t.Title)
	field("type", t.Type)
	status := StatusStyle(c, t.Status)
	if conflict != nil {
		status += "  " + c.Red("CONFLICT") + ": " + conflict.Cause() + ", run `saasy ticket resolve " + t.ID + " --keep local|remote`"
	}
	field("status", status)
	priority := fmt.Sprintf("%d %s", t.Priority, priorityNames[t.Priority])
	if t.Urgent {
		priority += "  " + c.Red("URGENT")
	}
	field("priority", priority)
	field("to", t.To)
	field("project", t.Project)
	field("version", fmt.Sprintf("%d  %s", t.Version, c.Dim(fmt.Sprintf("by %s@%s  updated %s", t.Author, t.Machine, t.UpdatedAt.Format("2006-01-02 15:04")))))
	if t.Model != "" || t.Effort != "" {
		field("overrides", fmt.Sprintf("model %q  effort %q", t.Model, t.Effort))
	}
	switch {
	case t.Level != 0:
		field("level", fmt.Sprint(t.Level))
	case t.Type == TypeTask:
		field("level", c.Yellow(fmt.Sprintf("none: `saasy ticket update %s --level <n>` sets it", t.ID)))
	}
	if len(t.Tags) > 0 {
		field("tags", strings.Join(t.Tags, ", "))
	}
	if t.AllowBelowTier {
		field("tier", "may run below its level's tier (allow_below_tier)")
	}
	if t.Shadow != "" {
		field("shadow", c.Bold(t.Shadow)+c.Dim(" builds it beside the real run, in a shadow run"))
	}
	if t.Fixes != "" {
		field("fixes", c.Bold(t.Fixes)+c.Dim(" whose pull request's findings it answers"))
	}
	if t.PublicLine != (PublicLine{}) {
		field("line", cli.WrittenOut(t.PublicLine.Text)+"  "+c.Dim("("+t.PublicLine.Kind+", its public commit's message)"))
	}
	if t.Track != "" {
		field("track", c.Bold(t.Track))
	}
	if t.Run != "" {
		field("run", c.Dim(t.Run))
	}
	if t.Request != nil {
		fmt.Fprintf(w, "\n  %s\n", c.Bold("access request"))
		field("command", t.Request.Command)
		field("denial", t.Request.Denial)
		field("purpose", t.Request.Purpose)
		field("rule", t.Request.Rule)
	}
	if len(t.DependsOn) > 0 {
		field("depends", c.Cyan(strings.Join(t.DependsOn, ", ")))
	}
	if len(t.TestAllowance) > 0 {
		field("allowance", strings.Join(t.TestAllowance, ", "))
	}
	if len(t.ContractAllowance) > 0 {
		field("contract", strings.Join(t.ContractAllowance, ", ")+"  "+c.Dim("(contract_allowance: the contract files its run may change)"))
	}
	if t.Limits != nil {
		field("limits", t.Limits.Describe())
	}
	if t.Approved > 0 {
		field("approved", fmt.Sprintf("round %d, the highest the Chief approved (saasy ticket approve)", t.Approved))
	}
	if t.TestsForExistingCode {
		field("tests", "for code that exists (tests_for_existing_code); nothing before the merge goes by it")
	}
	if costs != nil && costs.Runs > 0 {
		said := fmt.Sprintf("$%.2f over %d run(s)", costs.USD, costs.Runs)
		if costs.EquivalentRuns > 0 {
			said = fmt.Sprintf("$%.2f of money over %d run(s), and $%.2f at API rates over %d on a person's plan, an equivalent and never money", costs.USD, costs.Runs-costs.EquivalentRuns, costs.Equivalent, costs.EquivalentRuns)
		}
		field("cost", said)
	}
	if t.Body != "" {
		fmt.Fprintf(w, "\n%s\n", indent(t.Body))
	}
	// An old ticket's own field, which no run reads: the body's Acceptance
	// list is the task's criteria.
	if len(t.Acceptance) > 0 {
		fmt.Fprintf(w, "\n  %s %s\n", c.Bold("acceptance"), c.Dim("(a field kept from before, not counted: the criteria are the body's Acceptance list)"))
		for _, a := range t.Acceptance {
			fmt.Fprintf(w, "  - %s\n", a)
		}
	}
	printRequest(w, c, field, t.ReviewRequest, t.ReviewPost)
	printMergeReady(w, c, field, t)
	if len(t.Comments) > 0 {
		fmt.Fprintf(w, "\n  %s\n", c.Bold("comments"))
		for _, cm := range t.Comments {
			fmt.Fprintf(w, "  %s\n%s\n", c.Dim(cm.Author+", "+cm.At.Format("2006-01-02 15:04")+":"), indent("  "+strings.ReplaceAll(strings.TrimRight(cm.Text, "\n"), "\n", "\n  ")))
		}
	}
}

// printRequest prints a task's request for changes and its post, for the
// person a request is left to: the request's ID, its round, its commit, and
// its text whole, each line written out (cli.WrittenOut), since a request
// the take passed from the Architect's clone may hold any text; and the
// post's state, posting since its time, posted as its review at its time,
// or left with why. A post of an earlier request is named by that request.
func printRequest(w io.Writer, c cli.Palette, field func(label, value string), r *ReviewRequest, p *ReviewPost) {
	if r == nil && p == nil {
		return
	}
	fmt.Fprintf(w, "\n  %s\n", c.Bold("request for changes"))
	if r != nil {
		field("request", r.ID)
		field("round", fmt.Sprint(r.Round))
		field("commit", r.Commit)
	}
	post := "not begun"
	if p != nil {
		state := "posting since " + p.PostingAt.UTC().Format(time.RFC3339)
		switch {
		case p.Review != "":
			state = fmt.Sprintf("posted as review %s at %s", cli.WrittenOut(p.Review), p.PostedAt.UTC().Format(time.RFC3339))
		case p.Left != "":
			state = "left to a person to post: " + cli.WrittenOut(p.Left)
		}
		switch {
		case r != nil && p.Request == r.ID:
			post = state
		case r != nil:
			post = fmt.Sprintf("not begun; the last, of request %s, %s", cli.WrittenOut(p.Request), state)
		default:
			post = fmt.Sprintf("of request %s, %s", cli.WrittenOut(p.Request), state)
		}
	}
	field("post", post)
	if r != nil {
		fmt.Fprintf(w, "  %s\n", c.Dim("text"))
		for _, l := range strings.Split(r.Text, "\n") {
			fmt.Fprintf(w, "    %s\n", cli.WrittenOut(l))
		}
	}
}

func printList(w io.Writer, c cli.Palette, entries []*Entry) {
	if len(entries) == 0 {
		fmt.Fprintln(w, c.Dim("no tickets"))
		return
	}
	// Widths are computed on plain text and color is applied after padding,
	// because escape codes would otherwise count as width.
	wType, wStatus, wTo := len("TYPE"), len("STATUS"), len("TO")
	for _, e := range entries {
		wType = max(wType, len(e.Ticket.Type))
		wStatus = max(wStatus, len(e.Ticket.Status))
		wTo = max(wTo, len(e.Ticket.To))
	}
	pad := func(s string, n int) string { return fmt.Sprintf("%-*s", n, s) }
	flagsOf := func(e *Entry) string {
		var f []string
		if e.Ticket.Urgent {
			f = append(f, "URGENT")
		}
		if e.Conflict {
			f = append(f, "CONFLICT")
		}
		return strings.Join(f, " ")
	}
	wFlags := len("FLAGS")
	for _, e := range entries {
		wFlags = max(wFlags, len(flagsOf(e)))
	}
	fmt.Fprintln(w, c.Dim(fmt.Sprintf("%-10s  %s  %s  PRI  %s  %s  TITLE", "ID", pad("TYPE", wType), pad("STATUS", wStatus), pad("TO", wTo), pad("FLAGS", wFlags))))
	for _, e := range entries {
		t := e.Ticket
		flags := pad(flagsOf(e), wFlags)
		if strings.TrimSpace(flags) != "" {
			flags = c.Red(flags)
		}
		fmt.Fprintf(w, "%s  %s  %s  %-3d  %s  %s  %s\n",
			c.Bold(t.ID), pad(t.Type, wType), StatusStyle(c, pad(t.Status, wStatus)), t.Priority, pad(t.To, wTo), flags, t.Title)
	}
}

func indent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "  " + l
	}
	return strings.Join(lines, "\n")
}

func emitTicket(out *cli.Output, t *Ticket, conflict *ErrConflict) error {
	return out.Emit(Entry{Ticket: t, Conflict: conflict != nil}, func(w io.Writer) { printTicket(w, out.Color, t, conflict, nil) })
}

// emitGot is `saasy ticket get`'s ticket, with what its runs spent (costs).
func emitGot(out *cli.Output, t *Ticket, conflict *ErrConflict, costs RunCosts) error {
	return out.Emit(Entry{Ticket: t, Conflict: conflict != nil, Costs: &costs}, func(w io.Writer) { printTicket(w, out.Color, t, conflict, &costs) })
}

// limitHelp is the help text of the --limit flag.
const limitHelp = "a limit for this ticket's runs alone, as key=value (repeatable): max_turns, max_budget_usd, timeout, max_diff_lines, tasks_per_run, notes_per_run, calls_per_run, check_timeout, run_timeout, ci_wait_timeout, runs_per_round; a duration is written with its unit (2h). It wins over the builder's own, and a run refuses one past the cap the charter's [builders.<name>.caps] sets for its key; say why in the body. How many rounds start on their own is no ticket's: it is rounds_before_approval in the Builder's table of the charter, and a later round waits for `saasy ticket approve`"

// existingHelp is the help text of --tests-for-existing-code.
const existingHelp = "say the task's tests are for code that exists, so they may pass without its change. Nothing before the merge goes by it: the gate judges the task as any other. A person's field, never the bridge's nor the Architect's session's; say why in the body"

// The help texts of --level, --tag, and --allow-below-tier.
const (
	levelHelp = "the task's risk level, 1 to 5, from the risk levels' table: the level its pull request is expected at, which picks the Builder: a Builder whose entry's tier is below it does not take it. Required for a task"
	tagHelp   = "a tag of the task (repeatable), a word of saasy's list (`saasy tags`) or of the project's own, an alias written as its word; the task's tags replace its Builder's on its runs' records"
	belowHelp = "let a Builder whose entry's tier is below the task's level take it, its run marked below_tier and its pull request read at its level. A person's field, never the bridge's nor the Architect's session's; say why in the body"
	// shadowHelp is --shadow's.
	shadowHelp = "the Builder to shadow the task: another registered Builder on its Builder's repository, whose entry takes work, which the daemon starts a shadow run as once the real run has claimed, opening no pull request and moving nothing of the ticket. The daemon owes the shadow only inside an open [[shadow_batch]] of that Builder in the charter with room, at the real run's level; with none, no shadow runs. The Architect's mark, with a line of reason in the body"
	// fixesHelp is --fixes'.
	fixesHelp = "the task whose pull request's findings this task answers, by its ID or a unique prefix: a task of the same project, never this one, so a chain of fixes can be followed"
	// The help texts of --public-line and --track.
	lineHelp  = "the task's public line, its public commit's message: one past-tense sentence for a reader with no context, one line of at most 72 characters that each show, its one space the ASCII space and none at either end, given with --public-kind. Required of a task whose Builder's repository the charter's [mirror] publishes"
	trackHelp = "the studio track the task belongs to, by its ID: a track the studio's last synced commit holds opened, a standing track among them for bugs and upkeep. Refused while that commit holds no tracks"
	// updateLineHelp is update's --public-line.
	updateLineHelp = lineHelp + ", whose schedule, move to ready, and claim are refused without one; the two replace the task's line, and --public-line \"\" --public-kind \"\" clears it, refused for such a task and taken for any other"
)

// kindHelp is --public-kind's.
var kindHelp = "the public line's kind, given with --public-line: one of " + strings.Join(PublicKinds, ", ")

// CheckLevel refuses a level outside 1 to 5, given by --level: `ticket
// create`'s, `ticket update`'s, and `templates bootstrap`'s.
func CheckLevel(level int) error {
	if level < MinLevel || level > MaxLevel {
		return fmt.Errorf("--level %d: a level is %d to %d, from the risk levels' table (`saasy templates show risk-levels.md` prints it)", level, MinLevel, MaxLevel)
	}
	return nil
}

// setLimits lays key=value pairs over a ticket's limits. Limits are a
// person's to set, here and nowhere else: the bridge takes none.
func setLimits(t *Ticket, pairs []string) error {
	if len(pairs) == 0 {
		return nil
	}
	limits := config.Limits{}
	if t.Limits != nil {
		limits = *t.Limits
	}
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			return fmt.Errorf("--limit %q is not key=value, such as max_diff_lines=6000", pair)
		}
		if err := limits.Set(strings.TrimSpace(key), strings.TrimSpace(value)); err != nil {
			return err
		}
	}
	t.Limits = &limits
	return nil
}

// refuseBuilderFlag refuses the flag version 1 named a ticket's addressee
// by, --builder, naming --to, and the Chief's old name in --to, naming chief,
// before the command's own PreRunE and before cobra's check of its required
// flags.
func refuseBuilderFlag(cmd *cobra.Command) {
	cmd.Flags().String("builder", "", "renamed --to")
	_ = cmd.Flags().MarkHidden("builder")
	pre := cmd.PreRunE
	cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("builder") {
			return errors.New("--builder is renamed --to, which names who the ticket is for: a Builder, or for a note also the architect or the chief; pass --to <name>")
		}
		if to, err := cmd.Flags().GetString("to"); err == nil {
			if err := refuseOldChief(to); err != nil {
				return err
			}
		}
		if pre != nil {
			return pre(cmd, args)
		}
		return nil
	}
}

func newCreateCmd(out *cli.Output, project *string) *cobra.Command {
	var t Ticket
	var limits []string
	var backlog bool
	var line, kind string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "File a task (or, with --type, a note or dispute)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := setLimits(&t, limits); err != nil {
				return err
			}
			if t.TestsForExistingCode && t.Type != TypeTask {
				return fmt.Errorf("--tests-for-existing-code is said of a task's tests; a %s is not run", t.Type)
			}
			// A task's level is the Architect's word at filing, required,
			// once what the filing names is checked (CheckNew); a note takes
			// none, nor tags.
			switch leveled := cmd.Flags().Changed("level"); {
			case t.Type == TypeTask && leveled:
				if err := CheckLevel(t.Level); err != nil {
					return err
				}
			case t.Type != TypeTask && (t.Level != 0 || len(t.Tags) > 0 || t.AllowBelowTier):
				return fmt.Errorf("--level, --tag, and --allow-below-tier are a task's; a %s is not run", t.Type)
			}
			// A person's task starts ready unless it is filed in the backlog.
			if backlog {
				if t.Type != TypeTask {
					return fmt.Errorf("--backlog files a task; a %s has no backlog", t.Type)
				}
				t.Status = StatusBacklog
			}
			t.PublicLine = PublicLine{Text: line, Kind: kind}
			return withService(out, project, cmd, func(svc *Service) error {
				if t.Fixes != "" {
					id, err := svc.ResolveFixes(t, t.Fixes)
					if err != nil {
						return err
					}
					t.Fixes = id
				}
				// A task that starts ready is held to preflight's tier rule as a
				// schedule holds one: refused above its tier, nothing filed, and
				// once filed, which way it went said of it by its ID.
				if err := svc.CheckNew(cmd.Context(), t); err != nil {
					return err
				}
				created, err := svc.Create(cmd.Context(), t)
				if err != nil {
					return err
				}
				svc.Filed(cmd.Context(), created)
				svc.warnPersons(cmd.Context(), created, fieldExisting, fieldBelowTier)
				return emitTicket(out, created, nil)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&t.To, "to", "", "who the ticket is for: a builder, never for a task one kept for shadowing (shadow = true in its table), or for a note also architect or chief (required)")
	f.StringVar(&t.Title, "title", "", "one-line title (required)")
	f.StringVar(&t.Body, "body", "", "description; '-' reads stdin")
	f.StringVar(&t.Type, "type", TypeTask, "task, note, or dispute")
	f.IntVar(&t.Priority, "priority", PriorityNormal, "1 high, 2 normal, 3 low")
	f.BoolVar(&t.Urgent, "urgent", false, "wake the builder instead of waiting for its next run")
	f.StringArrayVar(&t.DependsOn, "depends-on", nil, "ticket this one waits for (repeatable)")
	f.StringVar(&t.Model, "model", "", "override the builder's model for this ticket")
	f.StringVar(&t.Effort, "effort", "", "override the builder's effort for this ticket")
	f.StringArrayVar(&limits, "limit", nil, limitHelp)
	f.BoolVar(&t.TestsForExistingCode, "tests-for-existing-code", false, existingHelp)
	f.IntVar(&t.Level, "level", 0, levelHelp)
	f.StringArrayVar(&t.Tags, "tag", nil, tagHelp)
	f.BoolVar(&t.AllowBelowTier, "allow-below-tier", false, belowHelp)
	f.StringVar(&t.Shadow, "shadow", "", shadowHelp)
	f.StringVar(&t.Fixes, "fixes", "", fixesHelp)
	f.StringVar(&line, "public-line", "", lineHelp)
	f.StringVar(&kind, "public-kind", "", kindHelp)
	f.StringVar(&t.Track, "track", "", trackHelp)
	f.BoolVar(&backlog, "backlog", false, "file the task in the backlog, where the daemon never picks it, until `saasy ticket schedule` moves it to ready")
	_ = cmd.MarkFlagRequired("to")
	_ = cmd.MarkFlagRequired("title")
	cmd.PreRunE = func(cmd *cobra.Command, args []string) error { return readBodyFromStdin(&t.Body) }
	refuseBuilderFlag(cmd)
	return cmd
}

func readBodyFromStdin(body *string) error {
	if *body != "-" {
		return nil
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	*body = strings.TrimRight(string(raw), "\n")
	return nil
}

func newGetCmd(out *cli.Output, project *string) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show one ticket (a unique ID prefix is enough)",
		Long: `Show one ticket, a unique ID prefix being enough, and what its runs spent
by the index: their cost in money, and apart from it the cost of its runs on
a person's plan, on an account of kind subscription or of the plan kinds
since removed, claude and chatgpt, priced at API rates as an equivalent and
never money, each with how many runs it sums. A run whose record names no
account, its kind unknown, is counted as money.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				e, err := svc.Get(args[0])
				if err != nil {
					return err
				}
				var conflict *ErrConflict
				if e.Conflict {
					conflict = svc.ConflictOf(cmd.Context(), e.Ticket.ID)
				}
				costs, err := svc.Index.Costs(svc.Project, e.Ticket.ID)
				if err != nil {
					return err
				}
				return emitGot(out, e.Ticket, conflict, costs)
			})
		},
	}
}

func newListCmd(out *cli.Output, project *string) *cobra.Command {
	var f Filter
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List open tickets, urgent and high priority first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				f.Project = svc.Project
				entries, err := svc.Index.List(f)
				if err != nil {
					return err
				}
				return out.Emit(entries, func(w io.Writer) { printList(w, out.Color, entries) })
			})
		},
	}
	cmd.Flags().StringVar(&f.To, "to", "", "only the tickets for this builder, architect, or chief")
	cmd.Flags().StringVar(&f.Type, "type", "", "task, note, or dispute")
	cmd.Flags().StringVar(&f.Status, "status", "", "only this status")
	cmd.Flags().BoolVar(&f.IncludeClosed, "all", false, "include done, acked, and ruled tickets")
	refuseBuilderFlag(cmd)
	return cmd
}

func newReadyCmd(out *cli.Output, project *string) *cobra.Command {
	var builder string
	cmd := &cobra.Command{
		Use:   "ready",
		Short: "List a builder's dispatchable tasks: ready, unblocked, unclaimed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				entries, err := svc.Index.Ready(svc.Project, builder)
				if err != nil {
					return err
				}
				return out.Emit(entries, func(w io.Writer) { printList(w, out.Color, entries) })
			})
		},
	}
	cmd.Flags().StringVar(&builder, "to", "", "the builder the tasks are for (required)")
	_ = cmd.MarkFlagRequired("to")
	refuseBuilderFlag(cmd)
	return cmd
}

func newClaimCmd(out *cli.Output, project *string) *cobra.Command {
	return &cobra.Command{
		Use:   "claim <id>",
		Short: "Move a ready task to claimed: it marks the ticket alone, starts no run, and takes no repo Builder lane",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				t, err := svc.Claim(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return emitTicket(out, t, nil)
			})
		},
	}
}

// newScheduleCmd moves each task named from the backlog to ready, one commit
// each. A ticket refused (RefusedError) leaves the others to be moved; any
// other error is the records' own, a commit that failed or the index's
// database, and stops the schedule there, since the next write would meet it
// too. The refusals and the error are the command's error, after the
// write has woken the daemon.
func newScheduleCmd(out *cli.Output, project *string) *cobra.Command {
	return &cobra.Command{
		Use:   "schedule <id>...",
		Short: "Move backlog tasks to ready, for the daemon to pick",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var errs []error
			err := withService(out, project, cmd, func(svc *Service) error {
				scheduled := []*Entry{} // non-nil so --json prints [] when none moved
				for i, ref := range args {
					t, err := svc.Schedule(cmd.Context(), ref)
					var refused *RefusedError
					if errors.As(err, &refused) {
						errs = append(errs, err)
						continue
					}
					if err != nil {
						if rest := args[i+1:]; len(rest) > 0 {
							err = fmt.Errorf("%w; the schedule stopped there, and did not try %s", err, strings.Join(rest, ", "))
						}
						errs = append(errs, err)
						break
					}
					scheduled = append(scheduled, &Entry{Ticket: t})
				}
				return out.Emit(scheduled, func(w io.Writer) { printList(w, out.Color, scheduled) })
			})
			if err != nil {
				return err
			}
			return errors.Join(errs...)
		},
	}
}

func newUpdateCmd(out *cli.Output, project *string) *cobra.Command {
	var (
		title, body, status, to, model, effort, comment, shadow, fixes string
		line, kind, track                                              string
		priority, level                                                int
		urgent, notUrgent, clearLimits, existing, notExisting          bool
		clearAllowance, below, notBelow, clearTags, notShadow, notFix  bool
		clearContract                                                  bool
		dependsOn, allowance, limits, tags, contract                   []string
	)
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Change fields on a ticket; every change bumps its version",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := readBodyFromStdin(&body); err != nil {
				return err
			}
			return withProject(out, project, cmd, func(svc *Service, ch *charter.Charter) error {
				flags := cmd.Flags()
				var what []string
				var said func()
				var cleared, elsewhere bool
				t, err := svc.Update(cmd.Context(), args[0], "update", func(t *Ticket) error {
					was := *t
					if flags.Changed("title") {
						t.Title = title
						what = append(what, "title")
					}
					if flags.Changed("body") {
						t.Body = body
						what = append(what, "body")
					}
					if flags.Changed("status") {
						if err := svc.moveByHand(t, status); err != nil {
							return err
						}
						what = append(what, "status "+status)
					}
					if flags.Changed("to") {
						elsewhere = was.To != to
						if err := svc.readdress(t, to); err != nil {
							return err
						}
						if err := svc.leavesRepository(cmd.Context(), t, &was); err != nil {
							return err
						}
						what = append(what, "to "+to)
					}
					if flags.Changed("priority") {
						t.Priority = priority
						what = append(what, "priority")
					}
					if urgent {
						t.Urgent = true
						what = append(what, "urgent")
					}
					if notUrgent {
						t.Urgent = false
						what = append(what, "not urgent")
					}
					if flags.Changed("model") {
						t.Model = model
						what = append(what, "model")
					}
					if flags.Changed("effort") {
						t.Effort = effort
						what = append(what, "effort")
					}
					if flags.Changed("level") {
						if t.Type != TypeTask {
							return fmt.Errorf("ticket %s is a %s; a level is a task's, which a run takes", t.ID, t.Type)
						}
						if err := CheckLevel(level); err != nil {
							return err
						}
						t.Level = level
						what = append(what, fmt.Sprintf("level %d", level))
					}
					// The tags given replace the ticket's, each written as its
					// word.
					if clearTags || len(tags) > 0 {
						if t.Type != TypeTask {
							return fmt.Errorf("ticket %s is a %s; tags are a task's, which a run takes", t.ID, t.Type)
						}
						words, err := svc.CanonicalTags(tags)
						if err != nil {
							return err
						}
						t.Tags = words
						what = append(what, "tags")
					}
					switch {
					case below && notBelow:
						return fmt.Errorf("--allow-below-tier and --no-allow-below-tier say opposite things; pass one")
					case (below || notBelow) && t.Type != TypeTask:
						return fmt.Errorf("ticket %s is a %s; allow_below_tier is said of a task's run, and only a task is run", t.ID, t.Type)
					case below:
						t.AllowBelowTier = true
						what = append(what, "allow_below_tier")
					case notBelow:
						t.AllowBelowTier = false
						what = append(what, "allow_below_tier cleared")
					}
					// The Architect's mark and the Chief's veto, the mark held to
					// its rule whenever what it rests on moves.
					switch {
					case flags.Changed("shadow") && notShadow:
						return fmt.Errorf("--shadow and --no-shadow say opposite things; pass one")
					case notShadow:
						t.Shadow = ""
						what = append(what, "shadow cleared")
					case flags.Changed("shadow"):
						t.Shadow = shadow
						what = append(what, "shadow "+shadow)
					}
					if flags.Changed("shadow") || flags.Changed("to") || flags.Changed("model") || flags.Changed("effort") {
						if err := svc.checkShadow(*t); err != nil {
							return err
						}
					}
					// The task whose pull request this one answers.
					switch {
					case flags.Changed("fixes") && notFix:
						return fmt.Errorf("--fixes and --no-fixes say opposite things; pass one")
					case notFix:
						t.Fixes = ""
						what = append(what, "fixes cleared")
					case flags.Changed("fixes"):
						id, err := svc.ResolveFixes(*t, fixes)
						if err != nil {
							return err
						}
						t.Fixes = id
						what = append(what, "fixes "+id)
					}
					// The public line replaced whole, its two parts together, or
					// cleared where none is required, and the track replaced;
					// each held as at filing.
					lined := flags.Changed("public-line") || flags.Changed("public-kind")
					if lined {
						if flags.Changed("public-line") != flags.Changed("public-kind") {
							return fmt.Errorf("--public-line and --public-kind are given together, the line's text and its kind: pass both")
						}
						had := t.PublicLine != (PublicLine{})
						t.PublicLine = PublicLine{Text: line, Kind: kind}
						switch {
						case t.PublicLine != (PublicLine{}):
							what = append(what, "public line")
						case t.Type == TypeTask && svc.Publishes != nil && svc.Publishes(t.To):
							return fmt.Errorf("ticket %s is for %s, whose repository the charter's [mirror] publishes, so its public line, its public commit's message, is required: it is replaced, never cleared: `saasy ticket update %s --public-line \"<sentence>\" --public-kind <kind>`", t.ID, vcs.Printable(t.To, 80), t.ID)
						default:
							cleared = had
							what = append(what, "public line cleared")
						}
					}
					if flags.Changed("track") {
						if track == "" {
							return fmt.Errorf("--track \"\": a task's track is replaced, never cleared: --track <id> names another, a track the studio's last synced commit holds opened")
						}
						t.Track = track
						what = append(what, "track "+track)
					}
					if lined || flags.Changed("track") {
						if err := svc.CheckFiling(cmd.Context(), *t, Filing{Track: flags.Changed("track")}); err != nil {
							return err
						}
					}
					// And on every move to ready, as schedule checks it: a
					// backlog task filed before the rule may hold an alias. An
					// effort changed alone too, held to the roster.
					if flags.Changed("model") || flags.Changed("effort") || flags.Changed("to") || flags.Changed("status") && status == StatusReady {
						if err := svc.checkModel(*t); err != nil {
							return err
						}
					}
					// A move to ready under preflight's tier rule, as at a
					// schedule, its level required; and under the claim's line
					// rule, which a ready task readdressed is asked too, with its
					// level.
					readied := flags.Changed("status") && status == StatusReady && t.Type == TypeTask
					if readied {
						var err error
						if said, err = svc.checkTier(*t); err != nil {
							return err
						}
					}
					readdressed := flags.Changed("to") && t.Type == TypeTask && t.Status == StatusReady
					if readdressed && !readied {
						if err := LevelMissing(t); err != nil {
							return err
						}
					}
					if readied || readdressed {
						if err := svc.lineMissing(*t); err != nil {
							return err
						}
					}
					if len(dependsOn) > 0 {
						if err := svc.checkDependencies(dependsOn); err != nil {
							return err
						}
						if err := svc.waitsForNone(t, &was, dependsOn); err != nil {
							return err
						}
						t.DependsOn = append(t.DependsOn, dependsOn...)
						what = append(what, "depends_on")
					}
					// Cleared first, so that one command puts back a list
					// (the take's way out).
					if clearAllowance {
						t.TestAllowance = []string{}
						what = append(what, "test_allowance cleared")
					}
					if len(allowance) > 0 {
						t.TestAllowance = append(t.TestAllowance, allowance...)
						what = append(what, "test_allowance")
					}
					// The contract allowance the same way, a task's alone.
					if (clearContract || len(contract) > 0) && t.Type != TypeTask {
						return fmt.Errorf("ticket %s is a %s; contract_allowance names the contract files a run may change, and only a task is run", t.ID, t.Type)
					}
					if clearContract {
						t.ContractAllowance = nil
						what = append(what, "contract_allowance cleared")
					}
					if len(contract) > 0 {
						t.ContractAllowance = append(t.ContractAllowance, contract...)
						what = append(what, "contract_allowance")
					}
					if clearLimits {
						t.Limits = nil
						what = append(what, "limits cleared")
					}
					if len(limits) > 0 {
						if t.Type != TypeTask {
							return fmt.Errorf("ticket %s is a %s; limits bound a run, and only a task is run", t.ID, t.Type)
						}
						if err := setLimits(t, limits); err != nil {
							return err
						}
						what = append(what, "limits")
					}
					switch {
					case existing && notExisting:
						return fmt.Errorf("--tests-for-existing-code and --no-tests-for-existing-code say opposite things; pass one")
					case (existing || notExisting) && t.Type != TypeTask:
						return fmt.Errorf("ticket %s is a %s; tests_for_existing_code is said of a task's tests, and only a task is run", t.ID, t.Type)
					case existing:
						t.TestsForExistingCode = true
						what = append(what, "tests_for_existing_code")
					case notExisting:
						t.TestsForExistingCode = false
						what = append(what, "tests_for_existing_code cleared")
					}
					if comment != "" {
						t.Comments = append(t.Comments, svc.newComment(comment))
						what = append(what, "comment")
					}
					if len(what) == 0 {
						return fmt.Errorf("nothing to change; pass at least one flag (see --help)")
					}
					return nil
				})
				if err != nil {
					return err
				}
				if said != nil {
					said()
				}
				if cleared && svc.Say != nil {
					svc.Say(fmt.Sprintf("ticket %s's public line is cleared: its Builder %s's repository is not one the charter's [mirror] publishes, so none is required", t.ID, vcs.Printable(t.To, 80)))
				}
				if elsewhere && svc.Say != nil {
					if with := svc.goesOn(t, ch.Builders); with != "" {
						svc.Say(with)
					}
				}
				// A ready task, readdressed or moved there, warned of no track
				// (WarnNoTrack asks the rest).
				if flags.Changed("status") && status == StatusReady || flags.Changed("to") {
					svc.WarnNoTrack(cmd.Context(), t)
				}
				// Each person's field the command's flags set, change, or take
				// away, held to the ticket as the clone last fetched it.
				var fields []string
				if existing || notExisting {
					fields = append(fields, fieldExisting)
				}
				if clearAllowance || len(allowance) > 0 {
					fields = append(fields, fieldAllowance)
				}
				if below || notBelow {
					fields = append(fields, fieldBelowTier)
				}
				if clearContract || len(contract) > 0 {
					fields = append(fields, fieldContract)
				}
				svc.warnPersons(cmd.Context(), t, fields...)
				return emitTicket(out, t, nil)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&title, "title", "", "new title")
	f.StringVar(&body, "body", "", "new body; '-' reads stdin")
	f.StringVar(&status, "status", "", "new status (must be legal for the ticket's type); ready also clears the daemon's retries, the run that sent the ticket back, and the round's runs, and leaves the ticket's round (rounds), which only a request for changes the daemon acts on raises; backlog parks a ready, failed, or blocked task, which leaves the backlog for ready only and lets go of its repo Builder lane; a task blocked at a round past its Builder's rounds_before_approval waits for the Chief, and is refused any move: `saasy ticket approve` or `saasy ticket close` is its way on")
	f.StringVar(&to, "to", "", "readdress it: to this builder, never for a task one kept for shadowing (shadow = true in its table), or for a note also architect or chief; a task addressed to another builder of its repository goes on with the branch it has, where origin still holds it, and its open pull request, from its next run on, with that builder's model, account, limits, and rounds_before_approval but for what the task sets itself, and a run already going ends as it would have; a task waiting for the Chief's approval keeps its builder until `saasy ticket approve`, and one that holds a repo Builder lane, or whose pull request is open, goes to no builder of another repository until it is parked or closed and its pull request is closed")
	f.IntVar(&priority, "priority", PriorityNormal, "1 high, 2 normal, 3 low")
	f.BoolVar(&urgent, "urgent", false, "set the urgent flag")
	f.BoolVar(&notUrgent, "not-urgent", false, "clear the urgent flag")
	f.StringVar(&model, "model", "", "override the builder's model")
	f.StringVar(&effort, "effort", "", "override the builder's effort")
	f.StringArrayVar(&dependsOn, "depends-on", nil, "add a dependency (repeatable); a task that holds a repo Builder lane is given none that is not done, until --status backlog parks it")
	f.StringArrayVar(&allowance, "test-allowance", nil, "allow the builder to change this protected test path (repeatable). A person's field, never the bridge's nor the Architect's session's")
	f.BoolVar(&clearAllowance, "clear-test-allowance", false, "remove every path of the ticket's test_allowance, before any --test-allowance given with it. A person's field, never the bridge's nor the Architect's session's")
	f.StringArrayVar(&contract, "contract-allowance", nil, "allow the builder to add, change, or remove this file under its contract paths, an exact path from the repository's top (repeatable); the gate's breaking-change check still runs on it. A person's field, never the bridge's nor the Architect's session's")
	f.BoolVar(&clearContract, "clear-contract-allowance", false, "remove every path of the ticket's contract_allowance, before any --contract-allowance given with it. A person's field, never the bridge's nor the Architect's session's")
	f.StringArrayVar(&limits, "limit", nil, limitHelp)
	f.BoolVar(&clearLimits, "clear-limits", false, "remove the ticket's own limits; the builder's apply again")
	f.BoolVar(&existing, "tests-for-existing-code", false, existingHelp)
	f.BoolVar(&notExisting, "no-tests-for-existing-code", false, "take back --tests-for-existing-code, which says the task's tests are for code that exists. Nothing before the merge goes by it. A person's field, never the bridge's nor the Architect's session's")
	f.IntVar(&level, "level", 0, levelHelp)
	f.StringArrayVar(&tags, "tag", nil, tagHelp+"; the tags given replace the ticket's own")
	f.BoolVar(&clearTags, "clear-tags", false, "remove the ticket's tags, so its runs take its Builder's; with --tag, the tags given replace them")
	f.BoolVar(&below, "allow-below-tier", false, belowHelp)
	f.BoolVar(&notBelow, "no-allow-below-tier", false, "take back --allow-below-tier: a Builder below the task's level takes it no more, unless no Builder of its repository that takes tasks is at that tier, the Builders kept for shadowing not counted, since no task goes to one. A person's field, never the bridge's nor the Architect's session's")
	f.StringVar(&shadow, "shadow", "", shadowHelp)
	f.BoolVar(&notShadow, "no-shadow", false, "clear the task's shadow, the Chief's veto: no shadow run starts for it, one going finishes")
	f.StringVar(&fixes, "fixes", "", fixesHelp)
	f.BoolVar(&notFix, "no-fixes", false, "clear the task's fixes: it answers no other task's pull request")
	f.StringVar(&line, "public-line", "", updateLineHelp)
	f.StringVar(&kind, "public-kind", "", kindHelp)
	f.StringVar(&track, "track", "", trackHelp+"; it replaces the task's track, which is never cleared")
	f.StringVar(&comment, "comment", "", "append a comment")
	refuseBuilderFlag(cmd)
	return cmd
}

func newApproveCmd(out *cli.Output, project *string) *cobra.Command {
	return &cobra.Command{
		Use:   "approve <id>",
		Short: "Approve the round a task waits at for the Chief, returning it to changes_requested",
		Long: `Approve the one round a task waits at, blocked, for the Chief's approval:
a round past the rounds of its Builder that start on their own after a
request for changes (rounds_before_approval in the Builder's table of the
charter, 2 when left out). The ticket's approved is set to its round and it
moves to changes_requested, so the round answers the review its mark names
whole; nothing is raised. Each later round needs its own approval.

Refused, with nothing written, for a ticket that is not a task, is not
blocked, stands at a round that starts on its own, or has its round approved
already, and from the Architect's session: an approval is a person's, from a
terminal on the machine's records. It is refused wherever SAASY_SESSION is
set to any value but the empty one, before the records are opened. A waiting
ticket is left by an approval or by ` + "`saasy ticket close`" + ` alone; a
--status ready on it is refused.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Before the records are opened, whose pull writes: an approval
			// is the person's own act, and a session's marker of any value
			// but the empty one is no terminal.
			if config.InSession() {
				return &RefusedError{Err: fmt.Errorf("saasy ticket approve is not run from the Architect's session or any other (%s is set): an approval is the Chief's, given from a terminal on the machine's records; run it there, where %s is not set. Nothing was written", config.EnvSession, config.EnvSession)}
			}
			return withService(out, project, cmd, func(svc *Service) error {
				t, err := svc.Approve(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return emitTicket(out, t, nil)
			})
		},
	}
}

// requestFiled is what `request-changes` prints of the request it filed.
type requestFiled struct {
	Ticket  string `json:"ticket"`
	Request string `json:"request"`
	Commit  string `json:"commit"`
	Round   int    `json:"round"`
}

func newRequestChangesCmd(out *cli.Output, project *string) *cobra.Command {
	var body string
	cmd := &cobra.Command{
		Use:   "request-changes <id>",
		Short: "File a request for changes on a task's pull request, which the daemon posts as saasy's reviewer App",
		Long: `File a request for changes on the pull request of a task at in_review: a
new request, its text, the commit the ticket's latest run verified, and the
ticket's round, in place of any earlier request on the ticket. It takes away
the word that the pull request is ready to merge, where the ticket holds one
(saasy ticket ready-to-merge). From the Architect's session it writes the
session's records clone, as every ticket command there does.

The daemon posts it as saasy's reviewer App, once, within a few minutes, where
the project's charter allows it ([reviewer] with unseen_requests = true), on a
private repository, in rounds 1 and 2, while that commit is the pull
request's head; else it says on the ticket why the request waits, at its
poll's ask of the pull request. What keeps the poll from reaching the post
is said in the daemon's log alone: the take refusing the session's clone, a
ticket or a pull request the poll leaves alone or cannot ask, and reviews it
cannot read or that are for a person; and so is a send the host refuses.
saasy ticket get <id> shows the request and its post.

Refused, with nothing written, on a ticket that is no task at in_review or
whose latest run names no pull request and verified commit; for a text that
is blank, not UTF-8, or holds a control character but a line break or a tab,
or whose body as posted is past 20,000 characters, the most a Builder's round
is given of a review; and while the ticket's request is posting.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := readBodyFromStdin(&body); err != nil {
				return err
			}
			return withService(out, project, cmd, func(svc *Service) error {
				t, err := svc.FileRequest(cmd.Context(), args[0], body)
				if err != nil {
					return err
				}
				r := t.ReviewRequest
				filed := requestFiled{Ticket: t.ID, Request: r.ID, Commit: r.Commit, Round: r.Round}
				return out.Emit(filed, func(w io.Writer) {
					fmt.Fprintf(w, "request %s filed on ticket %s, on commit %s in round %d\n", out.Color.Bold(r.ID), t.ID, short(r.Commit), r.Round)
					fmt.Fprintf(w, "The daemon posts it as saasy's reviewer App within a few minutes where the project's charter allows, or says why it waits: on the ticket at its poll's ask of the pull request, and in its log alone where something keeps the poll from the post. `saasy ticket get %s` shows the request and its post.\n", t.ID)
				})
			})
		},
	}
	cmd.Flags().StringVar(&body, "body", "", "the request's text; '-' reads standard input")
	_ = cmd.MarkFlagRequired("body")
	return cmd
}

func newCloseCmd(out *cli.Output, project *string) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "close <id>",
		Short: "Mark a task done, a note acked, or a dispute ruled, with a reason",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				t, err := svc.Update(cmd.Context(), args[0], "close", func(t *Ticket) error {
					switch t.Type {
					case TypeTask:
						t.Status = StatusDone
					case TypeNote:
						t.Status = StatusAcked
					case TypeDispute:
						t.Status = StatusRuled
					}
					if reason != "" {
						t.Comments = append(t.Comments, svc.newComment("closed: "+reason))
					}
					return nil
				})
				if err != nil {
					return err
				}
				return emitTicket(out, t, nil)
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why it is closed, recorded as a comment")
	return cmd
}

// shadowContinued is what `continue-shadow` prints of the continuation it
// wrote.
type shadowContinued struct {
	Ticket   string `json:"ticket"`
	Run      string `json:"run"`
	As       string `json:"as"`
	Answered bool   `json:"answered"`
}

func newContinueShadowCmd(out *cli.Output, project *string) *cobra.Command {
	var answer string
	var gateAgain bool
	cmd := &cobra.Command{
		Use:   "continue-shadow <id>",
		Short: "Continue a task's shadow whose run waits, as a person continues a real run, with an answer kept apart from the ticket",
		Long: `Continue a task's shadow whose last run waits, as a person continues a real
run whose end waits. By default as a person's ready: the shadow's retries and
its round's runs start again, and its next run continues its own branch where
its last run left it at origin, or starts again from its real run's base
where it left none. That run is handed what a continued real run is: where it
continues its branch, its last run's end, or the gate's report, in its
prompt; where it starts again after a declaration that no branch at origin
carries, with commits or without, that end, carried in its prompt; and in
every case the answer given with --answer, beside its ticket's comments from
before its real run, in its prompt where its last run's end is there and in
every read of its ticket. An end that asked a question takes an answer a
reader sees. With --gate-again, as a person's gate-again: the verified commit
a gate-again takes up from its last run, that run's own or that of a run
ended at a cap on whose commit later runs committed nothing, is judged again
with no session, as ` + "`saasy run <id> --gate-again`" + ` judges a real run's,
where a gate-again would take it up on this machine.

The continuation and its answer are written on the shadow's own waiting run
record, never on the ticket: the ticket's real run, its readers, and the board
never see them, and the ticket's version and status do not move. A gap in the
ticket itself is mended for both builds by a comment on the ticket. The daemon
starts the shadow's next run at a later tick, as it starts an owed shadow.
From the Architect's session it writes the session's own records clone, which
the daemon takes, held there to what this command would write.

A shadow continued as a gate-again whose commit is in another machine's clone
is said by this machine's daemon and may be continued again, here as a ready.

Refused, with nothing written, where the ticket's shadow does not wait to be
continued (none ran, one is going, one ended done, one was continued already
and has not run since, or a real run's table owes it its next run), where a
gate-again takes its last run up not, where its real pull request has merged
or is closed, or where its shadow mark was cleared (the Chief's veto,
--no-shadow); and for an answer beside --gate-again, none a reader sees where
its end asked a question, past 8,000 characters, not UTF-8, or holding a
control character but a line break or a tab.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := readBodyFromStdin(&answer); err != nil {
				return err
			}
			as := ContinueReady
			if gateAgain {
				as = ContinueGateAgain
			}
			return withService(out, project, cmd, func(svc *Service) error {
				rec, err := svc.ContinueShadow(cmd.Context(), args[0], as, answer)
				if err != nil {
					return err
				}
				done := shadowContinued{Ticket: rec.Ticket, Run: rec.RunID, As: string(as), Answered: answer != ""}
				return out.Emit(done, func(w io.Writer) {
					fmt.Fprintf(w, "ticket %s's shadow run %s continued as a %s\n", out.Color.Bold(rec.Ticket), rec.RunID, as)
					fmt.Fprintf(w, "The daemon starts the shadow's next run at a later tick, as it starts an owed shadow; the answer is kept on the shadow's own record, and the ticket is unchanged.\n")
				})
			})
		},
	}
	cmd.Flags().StringVar(&answer, "answer", "", "the answer the shadow's next run is handed in place of the ticket's comments; '-' reads standard input")
	cmd.Flags().BoolVar(&gateAgain, "gate-again", false, "continue it as a gate-again, the verified commit a gate-again takes up from its last run judged again with no session")
	return cmd
}

func newSearchCmd(out *cli.Output, project *string) *cobra.Command {
	return &cobra.Command{
		Use:   "search <text>",
		Short: "Find tickets whose title or body contains the text",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				entries, err := svc.Index.Search(svc.Project, args[0])
				if err != nil {
					return err
				}
				return out.Emit(entries, func(w io.Writer) { printList(w, out.Color, entries) })
			})
		},
	}
}

func newNoteCmd(out *cli.Output, project *string) *cobra.Command {
	var t Ticket
	cmd := &cobra.Command{
		Use:   "note",
		Short: "Send a note to a builder; read at its next session start and acked",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := readBodyFromStdin(&t.Body); err != nil {
				return err
			}
			t.Type = TypeNote
			return withService(out, project, cmd, func(svc *Service) error {
				created, err := svc.Create(cmd.Context(), t)
				if err != nil {
					return err
				}
				return emitTicket(out, created, nil)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&t.To, "to", "", "the builder, architect, or chief (required)")
	f.StringVar(&t.Title, "title", "", "one-line title (required)")
	f.StringVar(&t.Body, "body", "", "the note; '-' reads stdin")
	f.BoolVar(&t.Urgent, "urgent", false, "wake the builder for this")
	_ = cmd.MarkFlagRequired("to")
	_ = cmd.MarkFlagRequired("title")
	refuseBuilderFlag(cmd)
	return cmd
}

func newAckCmd(out *cli.Output, project *string) *cobra.Command {
	return &cobra.Command{
		Use:   "ack <id>",
		Short: "Mark a note acked",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				t, err := svc.Ack(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return emitTicket(out, t, nil)
			})
		},
	}
}

// newResolveCmd settles a conflict. In the Architect's session it first
// prints, on standard error, each field the two versions hold apart with both
// values, so that whatever it then does, or refuses, is seen against them.
func newResolveCmd(out *cli.Output, project *string) *cobra.Command {
	var keep string
	cmd := &cobra.Command{
		Use:   "resolve <id>",
		Short: "Settle a two-machine conflict by keeping the local or the remote version",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				if svc.Architect {
					// A version that cannot be read has no fields to show:
					// Resolve says so, and what it does with it.
					diffs, _ := svc.ConflictFields(args[0])
					c := cli.Palette{On: cli.DetectColor(out.Stderr)}
					for _, d := range diffs {
						fmt.Fprintf(out.Stderr, "%s %s\n  %s %s\n  %s %s\n", c.Dim("differs:"), c.Bold(d.Field), c.Dim("local: "), orAbsent(d.Local), c.Dim("remote:"), orAbsent(d.Remote))
					}
				}
				t, err := svc.Resolve(cmd.Context(), args[0], keep)
				if err != nil || t == nil {
					return err
				}
				return emitTicket(out, t, nil)
			})
		},
	}
	cmd.Flags().StringVar(&keep, "keep", "", "local or remote (required)")
	_ = cmd.MarkFlagRequired("keep")
	return cmd
}

// orAbsent is a field's value as resolve prints it, one line of printable
// text, or "(absent)" for a field the record leaves out.
func orAbsent(raw string) string {
	if raw == "" {
		return "(absent)"
	}
	return vcs.Printable(raw, 400)
}

func newExportCmd(out *cli.Output, project *string) *cobra.Command {
	return &cobra.Command{
		Use:   "export",
		Short: "Write every ticket, run record, and publication as JSONL to stdout, refused where a publication cannot be read",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withService(out, project, cmd, func(svc *Service) error {
				return svc.Export(out.Stdout)
			})
		},
	}
}

func newImportCmd(out *cli.Output, project *string) *cobra.Command {
	return &cobra.Command{
		Use:   "import <file|->",
		Short: "Read JSONL from export into the records repo",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var r io.Reader = os.Stdin
			if args[0] != "-" {
				f, err := os.Open(args[0])
				if err != nil {
					return err
				}
				defer f.Close()
				r = f
			}
			return withService(out, project, cmd, func(svc *Service) error {
				n, err := svc.Import(cmd.Context(), r)
				if err != nil {
					return err
				}
				return out.Emit(map[string]int{"imported": n}, func(w io.Writer) {
					fmt.Fprintf(w, "imported %d record(s)\n", n)
				})
			})
		},
	}
}

// Statuses is exported for help text elsewhere.
func Statuses() []string {
	var all []string
	for _, typ := range Types() {
		all = append(all, StatusesFor(typ)...)
	}
	sort.Strings(all)
	return all
}

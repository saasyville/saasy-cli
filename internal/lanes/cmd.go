package lanes

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The command `saasy lanes`: its help and its words, and its report as a person
// reads it.

// The headings, one for each kind of lane. No line says "lanes" for one of the
// three alone.
const (
	repoHeading    = "Builder lanes per repo"
	machineHeading = "Builder lanes per machine"
	ciHeading      = "CI lanes per machine"
)

// What the report says where something is not known or not looked at.
const (
	sayReposUnread   = "the project's repositories could not be read"
	sayTicketsUnread = "the project's tickets could not be read"
	sayLookAgain     = "run `saasy lanes` again"

	sayLocksNotLookedAt   = "whether a run of a closed or parked ticket still goes, which holds a repo Builder lane until it ends, is not looked at from the Architect's session, to which the tickets' locks are closed; `saasy lanes` in your own terminal says"
	sayMachineNotLookedAt = "who holds a machine Builder lane is not looked at from the Architect's session, to which the files that tell it are closed; `saasy lanes` in your own terminal says"
	sayCINotLookedAt      = "who has a CI lane or waits for one is not looked at from the Architect's session, to which the files that tell it are closed; `saasy lanes` in your own terminal says"
)

// What the report says of the CI lanes, by its own look and by the status note.
const (
	sayEveryHeld     = "every one held"
	sayEveryCILane   = "every one, by the night's check of merged tests"
	sayCheckUnnamed  = " of a project that is not known, since its line names none"
	sayCheckUnread   = " of a project that is not known, since its line could not be read: "
	sayCIUse         = "who has a CI lane and what waits for one is "
	sayCIOwn         = "which of them are of this project is "
	sayCICheck       = "whether the night's check of merged tests has every one is "
	sayGateOf        = "the gate of "
	sayJobNoTicket   = "a ticket that is not known"
	sayShadowsGate   = ", as a shadow's"
	sayUnknownsGate  = ", as one of a kind that is not known"
	sayGateOfKind    = ", as one of kind "
	sayOtherProjects = " of other projects"
	sayUnknownRuns   = " of unknown runs"

	// What labels a gate that waits, and one that did where the note does not count
	// as now.
	waitsNow  = "waits"
	waitsThen = "waited"
)

// labelWidth is of the widest label, "left out".
const labelWidth = 8

const lanesHelp = `Show who holds each Builder lane and what waits for one, for each repository of
the project and for this machine, and who has each CI lane of this machine and
what waits for one. It changes no ticket and starts nothing. ` + "`saasy lanes set`" + `
changes how many machine Builder lanes or CI lanes this machine has.

Under "` + repoHeading + `" is each repository of the project's charter: how
many repo Builder lanes it has (max_builder_lanes_per_repo in the charter), each
ticket that holds one, with its builder and its status, and the tickets that
wait, in the order in which the daemon picks them. A ticket that waits for its
next run may hold a repo Builder lane already. A ticket that is closed or parked
while a run of it still goes on this machine counts as holding one until that
run ends, and so does one for which that cannot be told; the line says so. Then
come the tickets at ready or at changes_requested that are in no queue, with
why: a dependency that is not done or could not be read, or a conflict; and
those whose builder the charter does not register, which are on no repository,
with whichever of these keeps them out of a queue too.

Under "` + machineHeading + `" is how many machine Builder lanes this
machine has (max_builder_lanes_per_machine in its config), for the runs of all
its projects together, and for each one held its project, its ticket, its
process, and since when. One that names nobody is held by an unknown run. A run
that a person starts is never refused for their number, so more may be held than
there are.

Under "` + ciHeading + `" is how many CI lanes this machine has
(max_ci_lanes_per_machine in its config), each of which one gate has while it
runs its commands, for the gates of all its projects together. For each one held
it shows the project, the ticket, the process, and since when. Then come the
gates that wait for one, of every project, in the order in which they take it: a
real run's before a shadow's, and of each kind the first to come first. Each
has the same beside it, since when it waits and for how long, and whether it is
a shadow's. One whose line names nobody is an unknown run's, and keeps its
place. While the night's check of merged tests has every one, it says so, with
the check's project, its process, and since when.

What it cannot show: that a run which the daemon has started and that has not
claimed its ticket yet is about to take its repository's repo Builder lane,
which no record says: its machine Builder lane is shown, and its ticket among
those that wait; a run of an older saasy, which holds no machine Builder lane;
since when a ticket holds its repo Builder lane, which no record says; the gate
of a run of an older saasy, which takes no CI lane and runs its commands beside
any other's; and a gate that waits for a CI lane and whose place in the queue
could not be written, which that run's own output says.

The tickets are read as saasy ticket list reads them. The machine Builder lanes
and the CI lanes are looked at through files that are only read, and none is
made or removed. In the Architect's session the tickets' locks and those files
are closed, and it looks at none of them, and does not fail for it: it gives the
holders of the repo Builder lanes by the records, and the rest by the status
note that this machine's daemon keeps in the project's records here and never
pushes. By the note it shows each closed or parked ticket whose run still goes,
beside the holders that the records count, each run of the project that holds a
machine Builder lane, and how many runs of other projects hold one. Of the CI
lanes it shows by the note each gate of the project that has one or waits for
one, by its ticket, since when, and at which place of all that wait, how many
gates of other projects have one and how many wait, and whether the night's
check has every one, this project's or another's. A note of an older saasy has
nothing of the CI lanes, and it says that they are not known. It says once that
the rest comes from the note, and when the note was written. A note counts as
now while the daemon that wrote it is at work, holds the project's lease, and
wrote it at most 13 minutes ago, and while its time is no more than a minute
ahead of this machine's clock; any other is shown as the last that was written,
and what goes on since is said to be not known. Where there is no note, or it
cannot be read, it says so, and names no holder that the records do not. Nothing
starts or waits by the note. In your own terminal it looks for itself, and reads
no note.

Where the project's tickets, a repository's repo Builder lanes, this machine's
machine Builder lanes, or its CI lanes cannot be looked at, it says why in their
place, shows the rest, and exits 1.`

func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var project string
	cmd := &cobra.Command{
		Use:   "lanes",
		Short: "Show who holds each Builder lane per repo and per machine and each CI lane, and what waits",
		Long:  lanesHelp,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := config.Root()
			if err != nil {
				return err
			}
			p := config.Paths{Root: dir}
			cfg, err := config.Read(p)
			if err != nil {
				return err
			}
			name, proj, err := config.ProjectFor(cfg, project)
			if err != nil {
				return err
			}
			r := report{Project: name}
			svc, ch, err := ticket.OpenProject(cmd.Context(), out, name)
			if err == nil {
				defer svc.Index.Close()
				err = svc.Refresh(cmd.Context())
			}
			r.seeRepos(cmd.Context(), p, svc, ch, err)
			r.seeMachine(p, cfg.Daemon.Cap(), PlacesWait)
			r.seeCILanes(p, cfg.Daemon.CILanes(), PlacesWait)
			if config.ArchitectSession() {
				now := time.Now()
				r.seeNote(entries.ReadHere(cmd.Context(), entries.Records(p, name, proj), now), svc, now)
			}
			if err := out.Emit(r, func(w io.Writer) { r.print(w, out.Color) }); err != nil {
				return err
			}
			return errors.Join(r.errs...)
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "project name (optional when only one project is registered)")
	cmd.AddCommand(newSetCmd(out))
	root.AddCommand(cmd)
}

// What the report takes from a file, such as a lane's line, may hold any
// character, so all of it is written out.
func (r report) print(w io.Writer, c cli.Palette) {
	// The one line on the note stands in place of the three on what is not looked
	// at, where the note has that.
	noted := r.StatusNote != nil && r.StatusNote.UnreadKind == ""
	if r.StatusNote != nil {
		fmt.Fprintf(w, "%s\n\n", r.StatusNote.Said(r.fromNote(), lanesCommand))
	}
	now := noted && r.StatusNote.Now
	fmt.Fprintln(w, c.Bold(repoHeading))
	if r.NotLookedAt != "" && !noted {
		fmt.Fprintf(w, "\n  %s\n", r.NotLookedAt)
	}
	for _, unread := range []*cli.ErrorValues{r.ReposUnread, r.TicketsUnread} {
		if unread != nil {
			fmt.Fprintf(w, "\n  %s\n", unreadLines(c, *unread))
		}
	}
	for _, repo := range r.Repos {
		repo.print(w, c, now)
	}
	if len(r.OnNoRepo) > 0 {
		fmt.Fprintf(w, "\n  %s\n", c.Yellow("on no repository, since the charter does not register the builder"))
		for _, t := range r.OnNoRepo {
			row(w, c, "left out", t.ticketReport, t.why(c))
		}
	}
	fmt.Fprintf(w, "\n%s\n\n", c.Bold(machineHeading))
	r.Machine.print(w, c, now)
	fmt.Fprintf(w, "\n%s\n\n", c.Bold(ciHeading))
	r.CI.print(w, c, now)
}

func (r machineReport) print(w io.Writer, c cli.Palette, now bool) {
	of := counted(r.Number, "machine Builder lane")
	switch {
	case r.ByNote != nil:
		r.ByNote.print(w, c, of, now)
		return
	case r.NotLookedAt != "":
		inItsPlace(w, c, of, r.NotLookedAt)
		return
	case r.Unread != nil:
		inItsPlace(w, c, of, unreadLines(c, *r.Unread))
		return
	}
	fmt.Fprintf(w, "  %s, %d held\n", of, len(r.Held))
	for _, h := range r.Held {
		line(w, c, heldNow, h.line(c))
	}
}

func inItsPlace(w io.Writer, c cli.Palette, of, why string) {
	fmt.Fprintf(w, "  %s\n", of)
	line(w, c, heldNow, why)
}

// print shows one repository; now is whether the status note counts as now.
func (repo repoReport) print(w io.Writer, c cli.Palette, now bool) {
	of := counted(repo.Number, "repo Builder lane")
	if repo.Held != nil {
		of += fmt.Sprintf(", %d held", len(repo.Held))
		if repo.ByNote != nil {
			of += sayByRecords
		}
	}
	fmt.Fprintf(w, "\n  %s  %s  %s\n", c.Bold(cli.WrittenOut(repo.Repository)), of, c.Dim("builders "+strings.Join(repo.Builders, ", ")))
	switch {
	case repo.Unread != nil:
		fmt.Fprintf(w, "    %s  %s\n", label(c, "held"), unreadLines(c, *repo.Unread))
	case repo.Held == nil:
		fmt.Fprintf(w, "    %s  %s\n", label(c, "held"), notKnown(c))
	}
	for _, h := range repo.Held {
		row(w, c, "held", h.ticketReport, cli.WrittenOut(h.said))
	}
	repo.ByNote.print(w, c, now)
	switch {
	case repo.Waiting == nil:
		fmt.Fprintf(w, "    %s  %s\n", label(c, "waits"), notKnown(c))
	case len(repo.Waiting) == 0:
		fmt.Fprintf(w, "    %s  %s\n", label(c, "waits"), c.Dim("nothing"))
	}
	for i, t := range repo.Waiting {
		note := ""
		if t.HoldsLane {
			note = "it holds a repo Builder lane already"
		}
		row(w, c, "waits "+strconv.Itoa(i+1), t.ticketReport, note)
	}
	for _, t := range repo.LeftOut {
		row(w, c, "left out", t.ticketReport, t.why(c))
	}
}

func label(c cli.Palette, s string) string { return c.Dim(fmt.Sprintf("%-*s", labelWidth, s)) }

func row(w io.Writer, c cli.Palette, what string, t ticketReport, note string) {
	line := fmt.Sprintf("    %s  %s  builder %s", label(c, what), c.Bold(cli.WrittenOut(t.Ticket)), cli.WrittenOut(t.Builder))
	if t.Status != "" {
		line += "  " + ticket.StatusStyle(c, t.Status)
	}
	if note != "" {
		line += "  " + note
	}
	fmt.Fprintln(w, line)
}

func (t leftOutReport) why(c cli.Palette) string {
	switch t.Why {
	case LeftOutInConflict:
		return c.Red("in conflict") + ", which `saasy ticket resolve " + t.Ticket + " --keep local|remote` settles"
	case LeftOutForADependency:
		var waits []string
		for _, d := range t.Dependencies {
			id := c.Cyan(cli.WrittenOut(d.Ticket))
			if d.Unread != nil {
				waits = append(waits, "ticket "+id+", which could not be read ("+cli.WrittenOut(d.Unread.Message)+")")
				continue
			}
			waits = append(waits, "ticket "+id+", which is "+d.Status)
		}
		return "waits for " + strings.Join(waits, "; and for ")
	}
	return ""
}

func (h machineLaneReport) unknown() string {
	if h.Unread != nil {
		return "an unknown run, since its line could not be read: " + cli.WrittenOut(h.Unread.Message)
	}
	return "an unknown run, since its line names nobody"
}

func (h machineLaneReport) line(c cli.Palette) string {
	if h.UnknownRun || h.Unread != nil {
		return "by " + h.unknown()
	}
	return fmt.Sprintf("project %s, ticket %s, process %d, since %s", cli.WrittenOut(h.Project), c.Bold(cli.WrittenOut(h.Ticket)), h.Process, h.Since.UTC().Format(time.RFC3339))
}

func notKnown(c cli.Palette) string { return c.Red("not known") }

// unreadLines may be several, as a charter's refusal is, each after the first
// indented, so that none stands where the report's own lines do.
func unreadLines(c cli.Palette, v cli.ErrorValues) string {
	said := v.Message
	if v.Hint != "" {
		said += "; " + v.Hint
	}
	return notKnown(c) + ": " + strings.ReplaceAll(cli.WrittenOutLines(said), "\n", "\n        ")
}

func counted(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

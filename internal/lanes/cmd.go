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

// The headings, one for each kind of lane. Another kind may join them, so no
// line says "lanes" for one of the two alone.
const (
	repoHeading    = "Builder lanes per repo"
	machineHeading = "Builder lanes per machine"
)

// What the report says where something is not known or not looked at.
const (
	sayReposUnread   = "the project's repositories could not be read"
	sayTicketsUnread = "the project's tickets could not be read"
	sayLookAgain     = "run `saasy lanes` again"

	sayLocksNotLookedAt   = "whether a run of a closed or parked ticket still goes, which holds a repo Builder lane until it ends, is not looked at from the Architect's session, to which the tickets' locks are closed; `saasy lanes` in your own terminal says"
	sayMachineNotLookedAt = "who holds a machine Builder lane is not looked at from the Architect's session, to which the files that tell it are closed; `saasy lanes` in your own terminal says"
)

// labelWidth is of the widest label, "left out".
const labelWidth = 8

const lanesHelp = `Show who holds each Builder lane and what waits for one, for each repository of
the project and for this machine. It changes no ticket and starts nothing.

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

What it cannot show: that a run which the daemon has started and that has not
claimed its ticket yet is about to take its repository's repo Builder lane,
which no record says: its machine Builder lane is shown, and its ticket among
those that wait; a run of an older saasy, which holds no machine Builder lane;
and since when a ticket holds its repo Builder lane, which no record says.

The tickets are read as saasy ticket list reads them. The machine Builder lanes
are looked at through files that are only read, and none is made. In the
Architect's session the tickets' locks and those files are closed, and it looks
at neither, and does not fail for it: it gives the holders of the repo Builder
lanes by the records, and the rest by the status note that this machine's daemon
keeps in the project's records here and never pushes. By the note it shows each
closed or parked ticket whose run still goes, beside the holders that the
records count, each run of the project that holds a machine Builder lane, and
how many runs of other projects hold one. It says once that the rest comes from
the note, and when the note was written. A note counts as now while the daemon
that wrote it is at work, holds the project's lease, and wrote it at most 13
minutes ago, and while its time is no more than a minute ahead of this
machine's clock; any other is shown as the last that was written, and what goes
on since is said to be not known. Where there is no note, or it cannot be read, it
says so, and names no holder that the records do not. Nothing starts or waits by
the note. In your own terminal it looks for itself, and reads no note.

Where a repository's repo Builder lanes or this machine's machine Builder lanes
cannot be looked at, it says why in their place, shows the rest, and exits 1.`

func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var project string
	cmd := &cobra.Command{
		Use:   "lanes",
		Short: "Show who holds each Builder lane per repo and per machine, and what waits",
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
			if config.ArchitectSession() {
				r.seeNote(entries.ReadHere(cmd.Context(), entries.Records(p, name, proj), time.Now()), svc)
			}
			if err := out.Emit(r, func(w io.Writer) { r.print(w, out.Color) }); err != nil {
				return err
			}
			return errors.Join(r.errs...)
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "project name (optional when only one project is registered)")
	root.AddCommand(cmd)
}

// What the report takes from a file, such as a lane's line, may hold any
// character, so all of it is written out.
func (r report) print(w io.Writer, c cli.Palette) {
	// The one line on the note stands in place of the two on what is not looked
	// at, where the note has that.
	noted := r.StatusNote != nil && r.StatusNote.UnreadKind == ""
	if r.StatusNote != nil {
		fmt.Fprintf(w, "%s\n\n", r.StatusNote.Said(sayFromNote, lanesCommand))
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
	of := counted(r.Machine.Number, "machine Builder lane")
	fmt.Fprintf(w, "\n%s\n\n", c.Bold(machineHeading))
	switch {
	case r.Machine.ByNote != nil:
		r.Machine.ByNote.print(w, c, of, now)
		return
	case r.Machine.NotLookedAt != "":
		fmt.Fprintf(w, "  %s\n    %s  %s\n", of, label(c, "held"), r.Machine.NotLookedAt)
		return
	case r.Machine.Unread != nil:
		fmt.Fprintf(w, "  %s\n    %s  %s\n", of, label(c, "held"), unreadLines(c, *r.Machine.Unread))
		return
	}
	fmt.Fprintf(w, "  %s, %d held\n", of, len(r.Machine.Held))
	for _, h := range r.Machine.Held {
		fmt.Fprintf(w, "    %s  %s\n", label(c, "held"), h.line(c))
	}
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

func (h machineLaneReport) line(c cli.Palette) string {
	switch {
	case h.Unread != nil:
		return "by an unknown run, since its line could not be read: " + cli.WrittenOut(h.Unread.Message)
	case h.UnknownRun:
		return "by an unknown run, since its line names nobody"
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

package daemon

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// AfterHoursStatus is what `saasy after-hours status` says of the machine and of
// each registered project. It is put together from files and from git, with
// nothing written, started, or fetched, so that any session may run it. What
// could not be looked at is in the Unread of the machine or of its project.
type AfterHoursStatus struct {
	At    time.Time       `json:"at"`
	Hours AfterHoursHours `json:"hours"`
	// Pause is the machine's pause for after hours, nil where none stands.
	Pause *run.Pause     `json:"pause,omitempty"`
	Lock  AfterHoursLock `json:"lock"`
	// Pieces are those that go on: the one that the lock names, and each that a
	// daemon here has started and that does not hold the lock. PiecesKnown is
	// whether there is no other: the lock is free or names its holder, and each
	// daemon here was heard.
	Pieces      []AfterHoursGoing   `json:"pieces"`
	PiecesKnown bool                `json:"pieces_known"`
	Projects    []AfterHoursProject `json:"projects"`
	Unread      []AfterHoursUnread  `json:"unread"`
}

// AfterHoursHours are the machine's hours, by its own clock, in the zone it has
// now. Night is the one that is on, or else the next. A clock set back over its
// start takes the time out of the hours again, so that On is false in it.
type AfterHoursHours struct {
	Start  string          `json:"start"`
	End    string          `json:"end"`
	Zone   string          `json:"zone"`
	Offset string          `json:"offset"`
	On     bool            `json:"on"`
	Night  AfterHoursNight `json:"night"`
}

// AfterHoursNight is a night's hours, named by the date they start on.
type AfterHoursNight struct {
	Date  string    `json:"date"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// AfterHoursLock is the machine's lock of the check as the look found it.
type AfterHoursLock struct {
	Path  string                  `json:"path"`
	State run.FailToPassLockState `json:"state"`
}

// AfterHoursGoing is a piece of work that goes on. Only one at work has a work, a
// ticket, and a latest end, which the lock gives. Night is "" where no daemon
// here says which it is of.
type AfterHoursGoing struct {
	Project string             `json:"project"`
	Night   string             `json:"night,omitempty"`
	Stage   AfterHoursStage    `json:"stage"`
	Work    run.FailToPassWork `json:"work,omitempty"`
	Ticket  string             `json:"ticket,omitempty"`
	Process int                `json:"process"`
	Since   time.Time          `json:"since"`
	Until   time.Time          `json:"until,omitzero"`
}

// AfterHoursProject is what is said of one registered project.
type AfterHoursProject struct {
	Project string `json:"project"`
	// Jobs are those its charter lists as this machine holds it, where JobsKnown.
	Jobs      []charter.Job `json:"jobs"`
	JobsKnown bool          `json:"jobs_known"`
	// Serving is whether a daemon of it serves here, nil where that is not known.
	Serving *bool                  `json:"serving,omitempty"`
	Request *run.AfterHoursRequest `json:"request,omitempty"`
	Paused  *ticket.ProjectPause   `json:"paused,omitempty"`
	// DaemonSays is whether that daemon wrote what HeldBack and CouldDoNothing
	// say, both nil where it is not, and NotHeard why what was written is not
	// taken for its word. Both are nil too where the charter lists no job.
	DaemonSays     bool                `json:"daemon_says"`
	NotHeard       *AfterHoursNotHeard `json:"daemon_not_heard,omitempty"`
	HeldBack       *AfterHoursHeld     `json:"held_back,omitempty"`
	CouldDoNothing *AfterHoursNothing  `json:"could_do_nothing,omitempty"`
	// The clock may allow a start later in the night but not at the
	// minute the wait ends. Only the printed wording needs this distinction.
	mayStartAtWaitEnd bool
	// LastNight is what the night that began last did, and PassedNight what is
	// kept of the one whose hours passed last, nil where its work is kept and not
	// that it began before them, or where that could not be looked at.
	LastNight   *run.FailToPassLastNight `json:"last_night,omitempty"`
	PassedNight *AfterHoursPassed        `json:"passed_night,omitempty"`
	// Merged counts the merged tickets with no verdict, and MergedMissing is why
	// they were not counted, "" where they were or where the check is not listed.
	Merged        *run.FailToPassWaiting  `json:"merged_tickets,omitempty"`
	MergedMissing run.FailToPassHindrance `json:"merged_tickets_missing,omitempty"`
	Unread        []AfterHoursUnread      `json:"unread"`
}

// AfterHoursPassed is a night whose hours passed, by the date they started on,
// with what is kept of its work, and when that began where it was before them.
type AfterHoursPassed struct {
	Date    string          `json:"date"`
	Kept    afterHoursNight `json:"kept"`
	BeganAt time.Time       `json:"began_at,omitzero"`
}

// afterHoursNight is what is kept of a night's work.
type afterHoursNight string

const (
	// nightNothing is a night of which nothing is kept, though others are, and
	// nightNoFile one of which nothing is because no night's work is kept here.
	nightNothing afterHoursNight = "no work of it"
	nightNoFile  afterHoursNight = "no night's work"
	// nightTried is one in whose hours pieces were started, none of which could
	// do its work, as the daemon last wrote.
	nightTried afterHoursNight = "pieces that could do nothing"
	// nightEarly is one whose work began before its hours, at a person's
	// request. Whether more of it began in them is not kept.
	nightEarly afterHoursNight = "work begun before its hours"
)

// AfterHoursNotHeard is why what a daemon wrote is not taken for the word of the
// one that serves, with when the lease ran out, the machine or the process that
// holds it, or what is wrong with it.
type AfterHoursNotHeard struct {
	Why     leaseNotHeld `json:"why"`
	RanOut  time.Time    `json:"ran_out_at,omitzero"`
	Machine string       `json:"machine,omitempty"`
	Process int          `json:"process,omitempty"`
	Problem string       `json:"problem,omitempty"`
}

// wroteNothing is no file of a daemon's at all, whoever holds the lease.
const wroteNothing leaseNotHeld = "the daemon has written nothing here yet"

func (n AfterHoursNotHeard) said(at saysTime) string {
	switch n.Why {
	case leaseRunOut:
		return string(n.Why) + " at " + at(n.RanOut)
	case leaseOtherMachine:
		return string(n.Why) + ": " + n.Machine
	case leaseOtherProcess:
		return string(n.Why) + ": " + strconv.Itoa(n.Process)
	case leaseUnreadable:
		return string(n.Why) + ": " + n.Problem
	case wroteNothing, leaseNone:
	}
	return string(n.Why)
}

// AfterHoursUnread is one thing that could not be looked at, and why.
type AfterHoursUnread struct {
	What AfterHoursPart `json:"what"`
	Why  string         `json:"why"`
}

// AfterHoursPart is a thing that the status looks at.
type AfterHoursPart string

const (
	PartZone         AfterHoursPart = "the machine's time zone"
	PartPause        AfterHoursPart = "the pause for after hours"
	PartLock         AfterHoursPart = "the machine's lock of the fail-to-pass check"
	PartCharter      AfterHoursPart = "the charter"
	PartServing      AfterHoursPart = "whether a daemon of it serves here"
	PartLease        AfterHoursPart = "the project's lease"
	PartDaemon       AfterHoursPart = "what its daemon wrote"
	PartRequest      AfterHoursPart = "a request to begin the work now"
	PartProjectPause AfterHoursPart = "the project's pause"
	PartNights       AfterHoursPart = "the check's file of the nights"
	PartVerdicts     AfterHoursPart = "a verdict of the check"
	PartRecords      AfterHoursPart = "a part of the project's records"
)

// afterHoursLooks are the looks of the status that start git.
type afterHoursLooks struct {
	charter func(ctx context.Context, project string) (*charter.Charter, error)
	lease   func(ctx context.Context, project string, now time.Time) (LeaseStatus, error)
	merged  func(ctx context.Context, ch *charter.Charter, nights *run.FailToPassNights, nightsRead bool) (run.FailToPassWaiting, []run.FailToPassUnread, error)
}

func looksHere(p config.Paths, cfg *config.Config) afterHoursLooks {
	return afterHoursLooks{
		charter: func(ctx context.Context, project string) (*charter.Charter, error) {
			return charter.At(p, project, cfg.Projects[project]).Quiet().Open(ctx)
		},
		lease: func(ctx context.Context, project string, now time.Time) (LeaseStatus, error) {
			return ReadLeaseStatusHere(ctx, recordsRepo(p, project, cfg.Projects[project]), now)
		},
		merged: func(ctx context.Context, ch *charter.Charter, nights *run.FailToPassNights, nightsRead bool) (run.FailToPassWaiting, []run.FailToPassUnread, error) {
			return run.CountFailToPass(ctx, p, cfg, ch, nights, nightsRead)
		},
	}
}

// recordsRepo is the project's records clone here, as a held repository.
func recordsRepo(p config.Paths, project string, proj config.Project) *vcs.Repo {
	actor, machine := config.Actor(), config.Machine()
	return &vcs.Repo{
		Dir: p.Records(project), Name: actor, Email: actor + "@" + machine, Timeout: leaseSyncTimeout,
		Held: true, Origin: proj.RecordsRemote,
	}
}

// mergedLookLimit is how long the status looks at the merged tickets of all the
// projects together. The whole status is said after that look, so a stalled disk
// or a long history must not keep it for longer. Tests shorten it.
var mergedLookLimit = time.Minute

// safeLine is a text that is not saasy's on one line, with every token taken
// out that is known by its form. The command asks for no secret that a daemon
// holds.
func safeLine(text string) string { return run.Secrets{}.RedactPrintable(text) }

// afterHoursStatus puts the status together for a machine at now, by the clock
// of now's own location.
func afterHoursStatus(ctx context.Context, p config.Paths, cfg *config.Config, looks afterHoursLooks, machine string, now time.Time) AfterHoursStatus {
	hours, zone := cfg.Hours(), now.Location()
	night := hours.OnOrNext(now)
	name, _ := now.Zone()
	st := AfterHoursStatus{
		At: now,
		Hours: AfterHoursHours{
			Start: hours.Start(), End: hours.End(), Zone: name, Offset: now.Format("-07:00"),
			On:    hours.At(now).In,
			Night: AfterHoursNight{Date: night.Date(), Start: night.Start, End: night.End},
		},
		Pieces: []AfterHoursGoing{}, Projects: []AfterHoursProject{}, Unread: []AfterHoursUnread{},
	}
	pause, err := run.ReadAfterHoursPause(p, now)
	if unread(&st.Unread, PartPause, err); pause != nil {
		pause.Reason = safeLine(pause.Reason)
		st.Pause = pause
	}
	look := run.ReadFailToPassLock(p)
	st.Lock = AfterHoursLock{Path: p.FailToPassLock(), State: look.State}
	unread(&st.Unread, PartLock, look.Err)
	var holder *run.FailToPassHolder
	if look.State == run.LockHeld {
		h := look.Holder
		holder = h
		st.Pieces = append(st.Pieces, AfterHoursGoing{Project: h.Project, Stage: StageAtWork, Work: h.Work, Ticket: h.Ticket, Process: h.Process, Since: h.Since.In(zone), Until: h.Until.In(zone)})
	}
	told := holder != nil || look.State == run.LockFree
	st.PiecesKnown = told
	count := make([]func(context.Context), 0, len(cfg.Projects))
	for _, name := range cfg.ProjectNames() {
		proj, goes, merged := afterHoursOf(ctx, p, name, hours, looks, machine, now)
		st.Projects = append(st.Projects, proj)
		st.PiecesKnown = st.PiecesKnown && (proj.DaemonSays || proj.Serving != nil && !*proj.Serving)
		if goes != nil {
			if stage := stageOf(told, holder, goes.Process); stage == StageAtWork {
				st.Pieces[0].Night = goes.Night
			} else {
				st.Pieces = append(st.Pieces, AfterHoursGoing{Project: name, Night: goes.Night, Stage: stage, Process: goes.Process, Since: goes.Since.In(zone)})
			}
		}
		if merged != nil {
			i := len(st.Projects) - 1
			count = append(count, func(ctx context.Context) { merged(ctx, &st.Projects[i]) })
		}
	}
	// Last, and all under one limit: nothing above waits for it.
	ctx, cancel := context.WithTimeout(ctx, mergedLookLimit)
	defer cancel()
	for _, look := range count {
		look(ctx)
	}
	return st
}

// unread adds a look that failed to the list, and nothing where err is nil.
func unread(list *[]AfterHoursUnread, what AfterHoursPart, err error) {
	if err != nil {
		*list = append(*list, AfterHoursUnread{What: what, Why: safeLine(err.Error())})
	}
}

// listsNone is whether the project's charter is known to list no job for after
// hours, so that no piece of its work is to come.
func (st *AfterHoursProject) listsNone() bool { return st.JobsKnown && len(st.Jobs) == 0 }

// afterHoursOf is one project but for its merged tickets, which merged counts,
// nil where the project does not list the check, with the piece that its daemon
// says goes on, nil for none.
func afterHoursOf(ctx context.Context, p config.Paths, project string, hours config.Hours, looks afterHoursLooks, machine string, now time.Time) (st AfterHoursProject, goes *AfterHoursPiece, merged func(context.Context, *AfterHoursProject)) {
	st = AfterHoursProject{Project: project, Jobs: []charter.Job{}, Unread: []AfterHoursUnread{}}
	ch, err := looks.charter(ctx, project)
	if unread(&st.Unread, PartCharter, err); err == nil {
		st.JobsKnown, st.Jobs = true, append(st.Jobs, ch.AfterHours...)
	}
	serving, err := servelock.Look(p, project)
	if unread(&st.Unread, PartServing, err); err == nil {
		st.Serving = &serving
	}
	request, err := run.ReadAfterHoursRequest(p, project)
	if unread(&st.Unread, PartRequest, err); request != nil && now.Before(request.Until) {
		st.Request = request
	}
	st.Paused, err = (ticket.Store{Dir: p.Records(project)}).ReadPause()
	if unread(&st.Unread, PartProjectPause, err); st.Paused != nil {
		st.Paused.Reason = safeLine(st.Paused.Reason)
	}
	if st.Serving == nil || serving {
		goes = st.daemonSays(ctx, p, looks, machine, now)
	}
	if st.listsNone() {
		st.HeldBack, st.CouldDoNothing = nil, nil
		return st, goes, nil
	}
	st.waitLeft(hours, now)
	nights, err := run.ReadFailToPassNights(p, project)
	unread(&st.Unread, PartNights, err)
	if nights != nil {
		last, errs := nights.LastNight(p, project)
		st.LastNight = &last
		for _, err := range errs {
			unread(&st.Unread, PartVerdicts, err)
		}
	}
	if !st.JobsKnown {
		// A charter that cannot be read may list nothing, so what its files hold
		// is said, and nothing is missed.
		return st, goes, nil
	}
	read := err == nil
	if read {
		st.PassedNight = passedNight(hours.LastPassed(now), nights, st.CouldDoNothing)
	}
	return st, goes, func(ctx context.Context, st *AfterHoursProject) {
		if ctx.Err() != nil {
			st.MergedMissing = run.HinderedLate
			return
		}
		count, files, err := looks.merged(ctx, ch, nights, read)
		switch {
		case err != nil && ctx.Err() != nil:
			st.MergedMissing = run.HinderedLate
			return
		case err != nil:
			st.MergedMissing = run.HinderedRecords
			unread(&st.Unread, PartRecords, err)
			return
		}
		st.Merged = &count
		for _, f := range files {
			unread(&st.Unread, PartRecords, fmt.Errorf("%s: %w", f.File, f.Err))
		}
	}
}

// waitLeft judges the last tick's wait by the clock, request and hours now.
func (st *AfterHoursProject) waitLeft(hours config.Hours, now time.Time) {
	h := st.HeldBack
	if h == nil {
		return
	}
	h.NoMoreTonight = false
	st.mayStartAtWaitEnd = false
	n, r := st.CouldDoNothing, st.Request
	if !now.Before(h.NotBefore) || r != nil && n != nil && r.At.After(n.At) {
		h.NotBefore = time.Time{}
		return
	}
	// The request keeps its original end even if the hours change.
	// Either can still allow a start.
	if r != nil && h.NotBefore.Before(r.Until) {
		st.mayStartAtWaitEnd = true
		return
	}
	night := hours.OnOrNext(now)
	if n != nil && n.Night != night.Date() {
		if r == nil {
			h.NotBefore = time.Time{}
		} else {
			h.NoMoreTonight = true
		}
		return
	}
	// The last half hour is by the machine's clock. If it turns back,
	// another minute that allows a start can follow one that does not.
	for t := h.NotBefore.In(now.Location()); t.Before(night.End); t = t.Add(time.Minute) {
		if hours.At(t).MayStart {
			st.mayStartAtWaitEnd = t.Equal(h.NotBefore)
			return
		}
	}
	h.NoMoreTonight = true
}

// passedNight is what is kept of the night whose hours passed, by the check's
// file of the nights and by the last piece that its daemon says could do
// nothing. It is nil where the file has work of that night and does not say that
// it began early, as of the night before the file's own it never does. A piece
// writes that file only once it has the lock and has looked at the merged
// tickets, so that one which fails before then is known by its daemon's word
// alone.
func passedNight(night config.WholeNight, nights *run.FailToPassNights, nothing *AfterHoursNothing) *AfterHoursPassed {
	passed := AfterHoursPassed{Date: night.Date()}
	switch {
	case nights != nil && nights.Night == passed.Date && nights.BeganAt.Before(night.Start):
		passed.Kept, passed.BeganAt = nightEarly, nights.BeganAt.In(night.Start.Location())
	case nights.Began(passed.Date):
		return nil
	case nothing != nil && nothing.Night == passed.Date && !nothing.At.Before(night.Start):
		passed.Kept = nightTried
	case nights == nil:
		passed.Kept = nightNoFile
	default:
		passed.Kept = nightNothing
	}
	return &passed
}

// daemonSays puts in what the project's daemon wrote, where the one that wrote
// it still holds the project's lease here, and gives the piece it says goes on.
func (st *AfterHoursProject) daemonSays(ctx context.Context, p config.Paths, looks afterHoursLooks, machine string, now time.Time) *AfterHoursPiece {
	written, err := ReadHolds(p, st.Project)
	if err != nil {
		unread(&st.Unread, PartDaemon, err)
		return nil
	}
	if written.PID == 0 {
		st.NotHeard = &AfterHoursNotHeard{Why: wroteNothing}
		return nil
	}
	lease, err := looks.lease(ctx, st.Project, now)
	if unread(&st.Unread, PartLease, err); err != nil {
		return nil
	}
	if why := lease.notHeldBy(machine, written.PID); why != "" {
		st.NotHeard = &AfterHoursNotHeard{Why: why}
		switch n := st.NotHeard; why {
		case leaseRunOut:
			n.RanOut = lease.Holder.ExpiresAt.In(now.Location())
		case leaseOtherMachine:
			n.Machine = lease.Holder.Machine
		case leaseOtherProcess:
			n.Process = lease.Holder.PID
		case leaseUnreadable:
			n.Problem = safeLine(lease.Problem)
		case wroteNothing, leaseNone:
		}
		return nil
	}
	st.DaemonSays = true
	if written.AfterHours == nil {
		return nil
	}
	st.HeldBack, st.CouldDoNothing = written.AfterHours.heldBack(), written.AfterHours.CouldDoNothing
	return written.AfterHours.goes()
}

// addAfterHoursStatus adds `status` to the group of the after-hours commands,
// which shows the same alone. The group is internal/run's, which cannot read
// what the daemon wrote.
func addAfterHoursStatus(root *cobra.Command, out *cli.Output) {
	for _, group := range root.Commands() {
		if group.Name() == run.AfterHoursGroup {
			status := newAfterHoursStatusCmd(out)
			group.AddCommand(status)
			group.Args, group.RunE = status.Args, status.RunE
		}
	}
}

func newAfterHoursStatusCmd(out *cli.Output) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Say what the last night did, what waits, and what holds the next work back",
		Long: `See in the morning what the night did, or in the evening why no work begins.
saasy after-hours alone is this same command. It only reads what is on this
machine, so run it as often as you like, from a session too.

It begins with the machine: when the hours are, by the machine's own clock and
zone, who paused the work, and each piece under way. A piece is set up first and
then takes the machine's lock, and only the lock tells what the piece does, for
which ticket, and how long it may take.

Then comes each registered project, with the jobs in this machine's copy of its
charter, a pause of its own, and a start that somebody asked for. What holds
the next piece back comes from what the project's daemon wrote at its last
tick. If no daemon that holds the project's lease stands behind that report,
the status leaves it out and says why.

The status checks whether the piece's process has ended since that tick.
It drops a wait after a piece that could do nothing if the wait or its night
has ended or a new request reset it. It uses the current hours, clock and
request to tell whether another piece may start when the wait ends, later
that night, or no more that night.

A project with the fail-to-pass check also gets the results of its latest night,
from the files the check keeps: the machine tests, each verdict with what
decided it, and the tickets that the machine kept from one. When those files
hold no work for the hours that passed last, you are told what may be the cause,
or that pieces were started and failed. A night that somebody had begin early is
on file from that moment, so whether its hours saw more work is not known.

The merged tickets without a verdict are counted last, from the records and the
repositories on this machine. All projects share one minute for that, and a
count that was not reached in it is called missing. Anything else that cannot be
read costs its own line alone, which gives the reason.`,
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
			// Beside an error is the process's own zone.
			zone, zoneErr := machineZone()
			st := afterHoursStatus(cmd.Context(), p, cfg, looksHere(p, cfg), config.Machine(), localNow().In(zone))
			unread(&st.Unread, PartZone, zoneErr)
			return out.Emit(st, func(w io.Writer) { printAfterHoursStatus(w, out.Color, st) })
		},
	}
}

// printAfterHoursStatus is the status for a person, its times by the machine's
// clock. What a person, another process, or a file of the records said is
// printed as outside text.
func printAfterHoursStatus(w io.Writer, c cli.Palette, st AfterHoursStatus) {
	at := func(t time.Time) string { return t.In(st.At.Location()).Format(config.ClockLayout) }
	h := st.Hours
	when := "off, and next on from " + at(h.Night.Start) + " until " + at(h.Night.End)
	switch {
	case h.On:
		when = c.Green("on now") + ", until " + at(h.Night.End)
	case !st.At.Before(h.Night.Start):
		when = "off, since the clock was set back to before their start; the night that began " + at(h.Night.Start) + " goes on until " + at(h.Night.End)
	}
	fmt.Fprintf(w, "after hours are %s to %s, %s (UTC%s): %s\n", h.Start, h.End, cli.WrittenOut(h.Zone), h.Offset, when)
	if st.Pause != nil {
		printPause(w, c, &AfterHoursPause{Pause: st.Pause}, at)
	}
	for _, g := range st.Pieces {
		printGoing(w, c, g, st.At, at)
	}
	if st.Lock.State == run.LockHeldUnnamed {
		fmt.Fprintf(w, "%s the machine's lock of the fail-to-pass check is held, and does not say by whom; `%s` finds the process that holds it\n", c.Yellow("warning:"), cli.WrittenOut(findHolder(st.Lock.Path)))
	}
	switch {
	case len(st.Pieces) > 0:
	case st.PiecesKnown:
		fmt.Fprintln(w, "no piece of after-hours work goes on")
	default:
		fmt.Fprintln(w, "whether a piece of after-hours work goes on is not known")
	}
	printUnread(w, c, st.Unread)
	if len(st.Projects) == 0 {
		fmt.Fprintln(w, "no project is registered on this machine")
	}
	for _, proj := range st.Projects {
		fmt.Fprintf(w, "\nproject %s\n", c.Bold(cli.WrittenOut(proj.Project)))
		var lines strings.Builder
		printAfterHoursProject(&lines, c, proj, at)
		for line := range strings.Lines(lines.String()) {
			fmt.Fprint(w, "  ", line)
		}
	}
}

func printGoing(w io.Writer, c cli.Palette, g AfterHoursGoing, now time.Time, at saysTime) {
	night := ""
	if g.Night != "" {
		night = " of the night of " + cli.WrittenOut(g.Night)
	}
	if g.Stage != StageAtWork {
		stage := "being set up"
		if g.Stage == StageNotKnown {
			stage = "and whether it is still being set up is not known"
		}
		fmt.Fprintf(w, "%s a piece of after-hours work of project %s%s, %s, process %d, since %s\n", c.Green("going:"), c.Bold(cli.WrittenOut(g.Project)), night, stage, g.Process, at(g.Since))
		return
	}
	on, past := "", ""
	if g.Ticket != "" {
		on = ", ticket " + c.Cyan(g.Ticket)
	}
	if now.After(g.Until) {
		past = c.Yellow(", which is past")
	}
	fmt.Fprintf(w, "%s the fail-to-pass check of project %s%s: %s%s, process %d, since %s, until %s at the latest%s\n", c.Green("going:"), c.Bold(cli.WrittenOut(g.Project)), night, workSaid(g.Work), on, g.Process, at(g.Since), at(g.Until), past)
}

func printUnread(w io.Writer, c cli.Palette, list []AfterHoursUnread) {
	for _, u := range list {
		so := ""
		if u.What == PartZone {
			so = ", " + run.ShellsZoneStandsIn
		}
		fmt.Fprintf(w, "%s %s could not be looked at%s: %s\n", c.Yellow("warning:"), string(u.What), so, cli.WrittenOut(u.Why))
	}
}

func printAfterHoursProject(w io.Writer, c cli.Palette, st AfterHoursProject, at saysTime) {
	switch {
	case !st.JobsKnown:
		fmt.Fprintln(w, "which jobs its charter lists for after hours is not known")
	case len(st.Jobs) == 0:
		fmt.Fprintln(w, "its charter lists no job for after hours, so nothing is done for it")
	default:
		jobs := make([]string, 0, len(st.Jobs))
		for _, job := range st.Jobs {
			jobs = append(jobs, string(job))
		}
		fmt.Fprintf(w, "its charter lists for after hours: %s\n", strings.Join(jobs, ", "))
	}
	if st.Request != nil {
		printRequest(w, c, &AfterHoursRequest{AfterHoursRequest: st.Request}, at)
	}
	if p := st.Paused; p != nil {
		fmt.Fprintf(w, "the project is %s. `%s` lifts it\n", c.Yellow(cli.WrittenOut(p.Said(at(p.At)))), cli.WrittenOut(ticket.UnpauseCommand(st.Project)))
	}
	printHeldBack(w, c, st, at)
	if st.LastNight != nil {
		printLastNight(w, c, st, at)
	}
	if st.PassedNight != nil {
		printPassedNight(w, c, st, at)
	}
	switch m := st.Merged; {
	case m != nil:
		more := ", how many of them lost a night so far is not known"
		if m.LostANight != nil {
			more = fmt.Sprintf(", %d of them after a lost night", *m.LostANight)
		}
		if m.NotKnown > 0 {
			more += fmt.Sprintf("; whether %d more wait is not known now (%s)", m.NotKnown, cli.WrittenOut(m.NotKnownWhy))
		}
		fmt.Fprintf(w, "merged tickets that wait to be checked: %d%s\n", m.Waiting, more)
		if m.Elsewhere > 0 {
			fmt.Fprintf(w, "merged tickets whose merged commit another machine's run made, which are not checked here: %d\n", m.Elsewhere)
		}
	case st.MergedMissing != "":
		fmt.Fprintf(w, "%s the merged tickets that wait are not counted: %s\n", c.Yellow("warning:"), string(st.MergedMissing))
	}
	printUnread(w, c, st.Unread)
}

// printHeldBack is whether a daemon serves the project here, and what it says
// holds the next piece of its work back. No piece is to come for a project that
// lists no job.
func printHeldBack(w io.Writer, c cli.Palette, st AfterHoursProject, at saysTime) {
	none := st.listsNone()
	switch {
	case st.Serving == nil:
	case *st.Serving:
		fmt.Fprintln(w, "a daemon of it serves on this machine")
	case none:
		fmt.Fprintln(w, "no daemon of it serves on this machine")
	default:
		fmt.Fprintf(w, "%s no daemon of it serves on this machine, so no piece of its work starts\n", c.Yellow("held back:"))
		return
	}
	switch held := st.HeldBack; {
	case none:
	case !st.DaemonSays:
		why := ""
		if st.NotHeard != nil {
			why = ": " + cli.WrittenOut(st.NotHeard.said(at))
		}
		fmt.Fprintf(w, "what holds the next piece of its work back is not known%s\n", why)
	case held == nil:
		fmt.Fprintln(w, "that daemon has named nothing that holds the next piece of its work back")
	default:
		since, fault, from := "", "", ""
		if !held.Since.IsZero() {
			since = ", since " + at(held.Since)
		}
		if held.Fault != "" {
			fault = " (" + cli.WrittenOut(held.Fault) + ")"
		}
		if !held.NotBefore.IsZero() {
			from = ". The wait after a piece that could do nothing"
			if st.mayStartAtWaitEnd && (held.Why == holdTick || held.Why == holdNothingDone) {
				from += " means the next may start from " + at(held.NotBefore)
			} else {
				from += " ends at " + at(held.NotBefore)
				if held.NoMoreTonight {
					from += ", so no more pieces start this night"
				}
			}
		}
		fmt.Fprintf(w, "%s the next piece of its work%s: %s%s%s\n", c.Yellow("held back:"), since, cli.WrittenOut(string(held.Why)), fault, from)
	}
	if n := st.CouldDoNothing; n != nil && (st.PassedNight == nil || st.PassedNight.Kept != nightTried) {
		fmt.Fprintf(w, "%s a piece of its work of the night of %s, %s\n", c.Yellow("could do nothing:"), cli.WrittenOut(n.Night), n.last(at))
	}
}

// last is when and why a piece could do nothing.
func (n AfterHoursNothing) last(at saysTime) string {
	why := ""
	if n.Why != "" {
		why = cli.WrittenOut(string(n.Why)) + ": "
	}
	return "last at " + at(n.At) + ": " + why + cli.WrittenOut(n.Reason)
}

// printPassedNight is what is kept of the night whose hours passed last. That
// nothing is kept of it has causes that no file tells apart, so each is named.
func printPassedNight(w io.Writer, c cli.Palette, st AfterHoursProject, at saysTime) {
	const causes = "the machine may have slept or had no daemon, a pause may have stood, runs may have gone all night, the charter may not have listed the job then, another project's work may have held the machine's lock, or each piece may have failed before its night was kept, which the daemon's log says"
	switch p := st.PassedNight; p.Kept {
	case nightEarly:
		fmt.Fprintf(w, "the work of the night that passed last, that of %s, began before its hours, %s; whether more of it began in them is not kept\n", p.Date, at(p.BeganAt))
	case nightTried:
		fmt.Fprintf(w, "%s: pieces were started in the hours that passed last, those of %s, and none could do its work, %s\n", c.Yellow("nothing done"), p.Date, st.CouldDoNothing.last(at))
	case nightNoFile:
		fmt.Fprintf(w, "%s on this machine, so none is known to have begun in the hours that passed last, those of %s: %s\n", c.Yellow("no night's work of it is kept"), p.Date, causes)
	case nightNothing:
		fallthrough
	default:
		fmt.Fprintf(w, "%s in the hours that passed last, those of %s: %s\n", c.Yellow("no work of it is known to have begun"), p.Date, causes)
	}
}

func printLastNight(w io.Writer, c cli.Palette, st AfterHoursProject, at saysTime) {
	last := st.LastNight
	fmt.Fprintf(w, "the night that began last is that of %s, its work begun %s\n", last.Night, at(last.BeganAt))
	if len(last.MachineTests)+len(last.Verdicts)+len(last.Lost) == 0 {
		if last.Unfinished {
			fmt.Fprintln(w, "  nothing is known to have ended yet")
			return
		}
		verdict := "it has given no verdict, "
		if slices.ContainsFunc(st.Unread, func(u AfterHoursUnread) bool { return u.What == PartVerdicts }) {
			verdict = "whether it has given a verdict is not known; it has "
		}
		fmt.Fprintf(w, "  %stested no machine, and lost no ticket a night\n", verdict)
	}
	for _, t := range last.MachineTests {
		fmt.Fprintf(w, "  machine test: %s\n", cli.WrittenOut(t.Said()))
	}
	for _, v := range last.Verdicts {
		paint := func(s string) string { return s }
		switch v.Verdict {
		case run.FailToPassMet:
			paint = c.Green
		case run.FailToPassFinding, run.FailToPassNotJudged:
			paint = c.Yellow
		case run.FailToPassSkipped, run.FailToPassMachine, run.FailToPassBound, run.FailToPassCaller, run.FailToPassNone:
		}
		fmt.Fprintf(w, "  %s, %s: %s\n", c.Cyan(v.Ticket), at(v.EndedAt), paint(cli.WrittenOut(v.Said())))
	}
	for _, id := range last.Lost {
		fmt.Fprintf(w, "  %s: %s\n", c.Cyan(id), c.Yellow("lost the night, since the machine kept its check from a verdict"))
	}
}

package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// afterHoursNow is the machine's own clock for the commands that go by its
// after hours, and machineZone the zone it is in, by which the daemons go too;
// tests replace both.
var (
	afterHoursNow = time.Now
	machineZone   = config.MachineZone
)

// ShellsZoneStandsIn is what a command on after hours says that it goes by
// while the machine's zone cannot be read: a daemon keeps the zone it read last,
// and may end the night at another time.
const ShellsZoneStandsIn = "so the after hours are taken by the zone of this shell, and the daemon may go by another"

// machineNow is now by the machine's clock. While its zone cannot be read the
// process's own stands in, which is warned of.
func machineNow(out *cli.Output) time.Time {
	zone, err := machineZone()
	if err != nil {
		out.Warnf("the machine's time zone could not be read, %s: %s", ShellsZoneStandsIn, cli.WrittenOut(err.Error()))
	}
	return afterHoursNow().In(zone)
}

// StartOutcome is what `saasy after-hours start` came to for one project.
type StartOutcome string

const (
	// StartAsked is a request left for the project's daemon, which was woken.
	StartAsked StartOutcome = "asked"
	// StartNoDaemon is no daemon of the project on this machine.
	StartNoDaemon StartOutcome = "no daemon serving"
	// StartPaused is a project that `saasy pause` holds.
	StartPaused StartOutcome = "paused"
	// StartNoJob is a charter that lists no job for after hours.
	StartNoJob StartOutcome = "no job listed"
	// StartFailed is a project that could not be looked at or asked.
	StartFailed StartOutcome = "failed"
)

// AfterHoursStarted is what the command did: the night it asked for, until when
// each request stands, and each registered project's outcome.
type AfterHoursStarted struct {
	Night    time.Time        `json:"night"`
	Until    time.Time        `json:"until"`
	Projects []ProjectStarted `json:"projects"`
}

// ProjectStarted is one project's outcome. Reason is its pause, or the failure,
// in words.
type ProjectStarted struct {
	Project string       `json:"project"`
	Outcome StartOutcome `json:"outcome"`
	Reason  string       `json:"reason,omitempty"`
}

// said is the outcome as a person reads it.
func (s ProjectStarted) said(until time.Time) string {
	switch s.Outcome {
	case StartAsked:
		return "asked: its daemon was woken, and the request stands until nothing is left, or until " + until.Format(config.ClockLayout)
	case StartNoDaemon:
		return "not asked: no daemon of it serves on this machine"
	case StartPaused:
		return "not asked: it is " + s.Reason
	case StartNoJob:
		return "not asked: its charter, as this machine holds it, lists no job for after hours"
	case StartFailed:
	}
	return "not asked: " + s.Reason
}

func newAfterHoursStartCmd(out *cli.Output) *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Have this machine's daemons begin the night's after-hours work now",
		Long: `Ask the daemon of each registered project on this machine to begin the night's
after-hours work now, and to go on until nothing is left. The night is the one
whose hours are on, or else the next one, and the request stands until those
hours end. Until then the daemon takes the time as inside the hours, their last
30 minutes too. Everything else that holds the work back still does, so a run
of the project goes first. What was tried by then is not tried again in the
same night's hours.

It says for each project whether it was asked. A project is not asked while no
daemon of it serves on this machine, while it is paused, or where its charter,
as this machine holds it, lists no job for after hours. With none asked, the
command fails. Asked again, a daemon looks again, though the night's work had
ended. saasy serve status shows a request that stands.

It is refused while a pause of after hours stands, which saasy after-hours
unpause lifts. That pause holds back no ordinary run: saasy pause does that,
and a project paused with it starts no after-hours work either, asked or not.
It is refused wherever SAASY_SESSION is set to any value but the empty one.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := afterHoursPaths("start", "it asks every project's daemon on the machine for after-hours work, and no session does that")
			if err != nil {
				return err
			}
			now := machineNow(out)
			switch pause, err := ReadAfterHoursPause(p, now); {
			case err != nil:
				return err
			case pause != nil:
				return fmt.Errorf("after hours is %s; nothing was asked to start. `saasy after-hours unpause` lifts the pause", pause.byTheMachine())
			}
			cfg, err := config.Read(p)
			if err != nil {
				return err
			}
			names := cfg.ProjectNames()
			if len(names) == 0 {
				return errors.New("no project is registered on this machine, so no daemon was asked to start after-hours work")
			}
			night := cfg.Hours().OnOrNext(now)
			did := AfterHoursStarted{Night: night.Start, Until: night.End}
			request := AfterHoursRequest{By: ticket.Actor(), At: now.UTC(), Night: night.Start, Until: night.End}
			for _, name := range names {
				did.Projects = append(did.Projects, startProject(cmd.Context(), p, name, cfg.Projects[name], request))
			}
			if err := out.Emit(did, func(w io.Writer) { printStarted(w, out.Color, did) }); err != nil {
				return err
			}
			if !slices.ContainsFunc(did.Projects, func(s ProjectStarted) bool { return s.Outcome == StartAsked }) {
				return errors.New("no project's daemon was asked to start after-hours work")
			}
			return nil
		},
	}
}

func printStarted(w io.Writer, color cli.Palette, did AfterHoursStarted) {
	width := 0
	for _, s := range did.Projects {
		width = max(width, len(s.Project))
	}
	for _, s := range did.Projects {
		paint := color.Yellow
		switch s.Outcome {
		case StartAsked:
			paint = color.Green
		case StartFailed:
			paint = color.Red
		case StartNoDaemon, StartPaused, StartNoJob:
		}
		fmt.Fprintf(w, "%s  %s\n", color.Bold(fmt.Sprintf("%-*s", width, s.Project)), paint(s.said(did.Until)))
	}
}

// startProject leaves the request for one project and wakes its daemon, where
// nothing keeps it from being asked. The request is there before the wake, so
// that the tick it brings finds it, and is taken back where the daemon had ended
// by then.
func startProject(ctx context.Context, p config.Paths, name string, proj config.Project, request AfterHoursRequest) ProjectStarted {
	came := func(outcome StartOutcome, reason string) ProjectStarted {
		// One line, since a charter's problems are said on several.
		return ProjectStarted{Project: name, Outcome: outcome, Reason: oneLine(reason)}
	}
	if !servelock.Serving(p, name) {
		return came(StartNoDaemon, "")
	}
	pause, err := (ticket.Store{Dir: p.Records(name)}).ReadPause()
	switch {
	case err != nil:
		return came(StartFailed, err.Error())
	case pause != nil:
		return came(StartPaused, pause.Said(pause.At.In(request.Night.Location()).Format(config.ClockLayout)))
	}
	ch, err := charter.At(p, name, proj).Quiet().Open(ctx)
	switch {
	case err != nil:
		return came(StartFailed, err.Error())
	case !slices.Contains(ch.AfterHours, charter.JobFailToPass):
		return came(StartNoJob, "")
	}
	if err := SetAfterHoursRequest(p, name, request); err != nil {
		return came(StartFailed, err.Error())
	}
	if !wakeDaemon(p, name) {
		if err := ClearAfterHoursRequest(p, name); err != nil {
			return came(StartFailed, "its daemon could not be woken, and "+err.Error())
		}
		return came(StartNoDaemon, "")
	}
	return came(StartAsked, "")
}

package run

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// AfterHoursGroup is the name of the group of the commands on the work saasy
// does after hours.
const AfterHoursGroup = "after-hours"

// newAfterHoursCmd is that group. Its status, which it shows alone too, is added
// where what the daemon wrote can be read.
func newAfterHoursCmd(out *cli.Output) *cobra.Command {
	cmd := &cobra.Command{
		Use:   AfterHoursGroup,
		Short: "Show, start, or hold the work saasy does after hours on this machine",
		Long: `The daemon does the work a project's charter lists for after hours, in the
hours that this machine's config gives. start has it begin the night's work
now, pause holds that work back on this machine, and unpause lifts the pause.
status says what the last night did, what waits, and what holds the next work
back. Alone, saasy after-hours shows what status shows.`,
	}
	cmd.AddCommand(newAfterHoursStartCmd(out), newAfterHoursPauseCmd(out), newAfterHoursUnpauseCmd(out),
		NewFailToPassCmd(out, func(pinned config.Pin) BaseRunner { return pinnedGate(pinned) }))
	return cmd
}

// whatAfterHoursPauseHolds is said in the help of the pause and of its lift.
const whatAfterHoursPauseHolds = `This pause holds back no ordinary run: saasy pause does that, and a project
paused with it starts no after-hours work either, whatever this pause says.
It is refused wherever SAASY_SESSION is set to any value but the empty one.`

func newAfterHoursPauseCmd(out *cli.Output) *cobra.Command {
	var reason string
	var tonight bool
	cmd := &cobra.Command{
		Use:   "pause",
		Short: "Start no after-hours work on this machine until it is unpaused, or for one night",
		Long: `Write this machine's one pause flag for after hours. While the pause stands no
daemon on this machine starts after-hours work, for any project. A piece of
work that is going already finishes, and what the work found is still told.
saasy after-hours unpause lifts the pause, and saasy serve status says who
paused, when, why, and until when.

With --tonight the pause ends by itself: at the end of the night whose hours
are on, or else of the next one, by the hours the config gives now. The
command says when that is, and nothing has to be lifted then.

A machine that is paused with no end stays as it was, with --tonight or
without. A pause that has an end gives way to the new one. A request to begin
the work now (saasy after-hours start) is over once a pause is set.

` + whatAfterHoursPauseHolds,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := afterHoursPaths("pause", noSessionPauses)
			if err != nil {
				return err
			}
			now, command, until := machineNow(out), "after-hours pause", ""
			pause := Pause{Reason: reason, By: ticket.Actor(), At: now.UTC()}
			if tonight {
				cfg, err := config.Read(p)
				if err != nil {
					return fmt.Errorf("when the night ends is in this machine's config, which could not be read. `saasy after-hours pause` without --tonight does not need it: %w", err)
				}
				pause.Until = cfg.Hours().OnOrNext(now).End
				command, until = command+" --tonight", " until "+pause.Until.Format(config.ClockLayout)
			}
			if err := SetAfterHoursPause(p, pause); err != nil {
				return flagsClosed(err, "the pause flag for after hours could not be written", command, filepath.Dir(p.AfterHoursPause()))
			}
			return out.Emit(pause, func(w io.Writer) {
				fmt.Fprintf(w, "%s after hours: no after-hours work starts on this machine%s; `saasy after-hours unpause` lifts it\n", out.Color.Yellow("paused"), until)
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, in a line; saasy serve status shows it")
	cmd.Flags().BoolVar(&tonight, "tonight", false, "end the pause by itself, when the night that is on or comes next ends")
	return cmd
}

func newAfterHoursUnpauseCmd(out *cli.Output) *cobra.Command {
	return &cobra.Command{
		Use:   "unpause",
		Short: "Lift this machine's pause for after hours",
		Long: `Remove this machine's pause flag for after hours. Where there is none, it says
so. The daemon starts after-hours work again within a minute, where the hours
are on and a project lists it.

` + whatAfterHoursPauseHolds,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := afterHoursPaths("unpause", noSessionPauses)
			if err != nil {
				return err
			}
			pause, unread := ReadAfterHoursPause(p, afterHoursNow())
			was, err := ClearAfterHoursPause(p)
			if err != nil {
				return flagsClosed(err, "the pause flag for after hours could not be removed", "after-hours unpause", filepath.Dir(p.AfterHoursPause()))
			}
			// The flag of a pause that was over held nothing back.
			was = was && (pause != nil || unread != nil)
			return out.Emit(map[string]any{"was_paused": was}, func(w io.Writer) {
				if was {
					fmt.Fprintf(w, "%s after hours\n", out.Color.Green("unpaused"))
				} else {
					fmt.Fprintln(w, "after hours was not paused")
				}
			})
		},
	}
}

// noSessionPauses is why a session neither sets nor lifts the pause.
const noSessionPauses = "this pause holds the after-hours work of every project on the machine, and no session sets or lifts it"

// afterHoursPaths is the machine's paths for an after-hours command, refused
// from any session, for why. It reads no config, so that a config that cannot
// be read keeps nobody from the pause.
func afterHoursPaths(command, why string) (config.Paths, error) {
	if config.InSession() {
		return config.Paths{}, fmt.Errorf("`saasy after-hours %s` is refused from the Architect's session or any other (%s is set): %s. Run it from a terminal, where %s is not set", command, config.EnvSession, why, config.EnvSession)
	}
	root, err := config.Root()
	if err != nil {
		return config.Paths{}, err
	}
	return config.Paths{Root: root}, nil
}

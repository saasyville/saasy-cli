package run

import (
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// newAfterHoursCmd is the group of the commands on the work saasy does after
// hours.
func newAfterHoursCmd(out *cli.Output) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "after-hours",
		Short: "Hold or go on with the work saasy does after hours on this machine",
		Long: `The daemon does the work a project's charter lists for after hours, in the
hours that this machine's config gives. pause holds that work back on this
machine, and unpause lifts the pause.`,
	}
	cmd.AddCommand(newAfterHoursPauseCmd(out), newAfterHoursUnpauseCmd(out),
		NewFailToPassCmd(out, func(pinned config.Pin) BaseRunner { return pinnedGate(pinned) }))
	return cmd
}

// whatAfterHoursPauseHolds is said in the help of the pause and of its lift.
const whatAfterHoursPauseHolds = `This pause holds back no ordinary run: saasy pause does that, and a project
paused with it starts no after-hours work either, whatever this pause says.
It is refused wherever SAASY_SESSION is set to any value but the empty one.`

func newAfterHoursPauseCmd(out *cli.Output) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "pause",
		Short: "Start no after-hours work on this machine until it is unpaused",
		Long: `Write this machine's one pause flag for after hours. While it is there no
daemon on this machine starts after-hours work, for any project. A piece of
work that is going already finishes, and what the work found is still told. A
machine that is paused already stays as it was. saasy after-hours unpause
lifts the pause, and saasy serve status says who paused, when, and why.

` + whatAfterHoursPauseHolds,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := afterHoursFlag("pause")
			if err != nil {
				return err
			}
			pause := Pause{Reason: reason, By: ticket.Actor(), At: time.Now().UTC()}
			if err := SetAfterHoursPause(p, pause); err != nil {
				return flagsClosed(err, "the pause flag for after hours could not be written", "after-hours pause", filepath.Dir(p.AfterHoursPause()))
			}
			return out.Emit(pause, func(w io.Writer) {
				fmt.Fprintf(w, "%s after hours: no after-hours work starts on this machine; `saasy after-hours unpause` lifts it\n", out.Color.Yellow("paused"))
			})
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, in a line; saasy serve status shows it")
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
			p, err := afterHoursFlag("unpause")
			if err != nil {
				return err
			}
			was, err := ClearAfterHoursPause(p)
			if err != nil {
				return flagsClosed(err, "the pause flag for after hours could not be removed", "after-hours unpause", filepath.Dir(p.AfterHoursPause()))
			}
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

// afterHoursFlag is the machine's paths for a command that sets or lifts its
// pause for after hours, refused from any session. It reads no config, so that
// a config that cannot be read keeps nobody from the pause.
func afterHoursFlag(command string) (config.Paths, error) {
	if config.InSession() {
		return config.Paths{}, fmt.Errorf("`saasy after-hours %s` is refused from the Architect's session or any other (%s is set): this pause holds the after-hours work of every project on the machine, and no session sets or lifts it. Run it from a terminal, where %s is not set", command, config.EnvSession, config.EnvSession)
	}
	root, err := config.Root()
	if err != nil {
		return config.Paths{}, err
	}
	return config.Paths{Root: root}, nil
}

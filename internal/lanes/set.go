package lanes

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// The command `saasy lanes set`, which changes one of the machine's two numbers of
// lanes in its config: its help, its words, and its one write.

const (
	CodeLanesSetInSession    cli.ErrorCode = "lanes-set-in-session"
	CodeLaneSettingUnknown   cli.ErrorCode = "lane-setting-unknown"
	CodeRepoLanesNotSettable cli.ErrorCode = "repo-builder-lanes-not-settable"
	CodeLaneNumberRefused    cli.ErrorCode = "lane-number-refused"
	CodeLaneNumberTooLarge   cli.ErrorCode = "lane-number-too-large"
)

// repoLanesKey is the charter's, which this command does not write.
const repoLanesKey = "max_builder_lanes_per_repo"

// laneSetting is one of the two settings as this command changes it.
type laneSetting struct {
	key  string
	lane string
	// inForce gives the default where the config leaves the setting out.
	inForce func(config.Daemon) int
	field   func(*config.Daemon) *int
	holds   string
}

var laneSettings = []laneSetting{{
	key:     "max_builder_lanes_per_machine",
	lane:    "machine Builder lane",
	inForce: config.Daemon.Cap,
	field:   func(d *config.Daemon) *int { return &d.MaxBuilderLanesPerMachine },
	holds:   "Each daemon on this machine goes by it from its next tick, within a minute, with no restart, and no run that goes is stopped.",
}, {
	key:     "max_ci_lanes_per_machine",
	lane:    "CI lane",
	inForce: config.Daemon.CILanes,
	field:   func(d *config.Daemon) *int { return &d.MaxCILanesPerMachine },
	holds:   "Each gate that waits for a CI lane goes by it from its next look, every few seconds, with no restart, and no gate that goes is stopped.",
}}

const lanesSetHelp = `Change how many machine Builder lanes or how many CI lanes this machine has, for
all of its projects together. It writes that one number into the machine's
config, where every other value stays as it was, and says the number before and
after. Where the number stands already, it says so and writes nothing.

max_builder_lanes_per_machine is how many runs may go at once before a daemon
starts no other, 2 where the config leaves it out. Each run holds a machine
Builder lane while it goes, a gate-again and a shadow among them. A run that a
person starts takes one too, and is never refused for their number. A daemon
goes by a new number from its next tick, within a minute.

max_ci_lanes_per_machine is how many gates may run their commands at once, 1
where the config leaves it out, the gate of a run that a person starts among
them. With more than one CI lane the commands of several gates run side by side,
and share this machine's processors and memory. A gate that waits goes by a new
number from its next look, every few seconds.

Neither needs a restart, and nothing that goes is stopped. Under a lower number
no daemon starts a run, and no gate that waits gets a CI lane, until fewer are
held than the number.

max_builder_lanes_per_repo, how many repo Builder lanes a repository has, is not
changed here: it is in the project's charter, and is 1 until saasy's merge queue
can order several pull requests, which it cannot yet.

The config is written again whole, so comments that a person wrote in it are not
kept, as saasy pin set keeps none. The command is refused from a session,
wherever SAASY_SESSION is set to any value but the empty one: run it in your own
terminal.`

// setResult is what the command gives under --json.
type setResult struct {
	Setting string `json:"setting"`
	Was     int    `json:"was"`
	Now     int    `json:"now"`
	Written bool   `json:"written"`
}

func newSetCmd(out *cli.Output) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set <setting> <number>",
		Short: "Change how many machine Builder lanes or CI lanes this machine has",
		Long:  lanesSetHelp,
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			s, n, err := askedFor(args[0], args[1])
			if err != nil {
				return err
			}
			root, err := config.Root()
			if err != nil {
				return err
			}
			r, err := s.set(config.Paths{Root: root}, n)
			if err != nil {
				return err
			}
			return out.Emit(r, func(w io.Writer) { fmt.Fprintln(w, s.said(out.Color, r)) })
		},
	}
	// A number below zero begins as a flag does, so the flags' parser refuses it
	// before the command is asked.
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		var flag interface{ GetSpecifiedShortnames() string }
		before := cmd.Flags().Args()
		if !errors.As(err, &flag) || len(before) != 1 || strings.IndexAny(flag.GetSpecifiedShortnames(), ".0123456789") != 0 {
			return err
		}
		if _, _, refused := askedFor(before[0], "-"+flag.GetSpecifiedShortnames()); refused != nil {
			return refused
		}
		return err
	})
	return cmd
}

// askedFor is the setting and the number that the command line names, or the
// command's refusal. It reads no config.
func askedFor(key, number string) (laneSetting, int, error) {
	if config.InSession() {
		return laneSetting{}, 0, cli.WithHint(CodeLanesSetInSession,
			fmt.Errorf("`saasy lanes set` is refused from the Architect's session or any other (%s is set): how many machine Builder lanes and CI lanes this machine has is a person's alone to change", config.EnvSession),
			". ", fmt.Sprintf("Run it from a terminal, where %s is not set", config.EnvSession))
	}
	if key == repoLanesKey {
		return laneSetting{}, 0, &cli.CodedError{Code: CodeRepoLanesNotSettable,
			Err: fmt.Errorf("`saasy lanes set` does not change %s: a repository has one repo Builder lane until saasy's merge queue can order several pull requests, which it cannot yet, and its number is in the project's charter", repoLanesKey)}
	}
	i := slices.IndexFunc(laneSettings, func(s laneSetting) bool { return s.key == key })
	if i < 0 {
		var keys []string
		for _, s := range laneSettings {
			keys = append(keys, s.key)
		}
		return laneSetting{}, 0, cli.WithHint(CodeLaneSettingUnknown,
			fmt.Errorf("%q is no setting that `saasy lanes set` changes", key), ". ", "Give "+strings.Join(keys, " or "))
	}
	s := laneSettings[i]
	n, err := strconv.Atoi(number)
	switch {
	// Beside this error n is the nearest number that can be read.
	case errors.Is(err, strconv.ErrRange) && n > 0:
		return laneSetting{}, 0, cli.WithHint(CodeLaneNumberTooLarge,
			fmt.Errorf("%s is a larger number than saasy can read, for %s", number, s.key), ". ", "Give a smaller one")
	case err != nil || n < 1:
		return laneSetting{}, 0, cli.WithHint(CodeLaneNumberRefused,
			fmt.Errorf("%s takes a whole number above zero, and %q is none", s.key, number), ". ", fmt.Sprintf("Give one, as in `saasy lanes set %s 2`", s.key))
	}
	return s, n, nil
}

// set has nothing slow between its read and its write, since a change that
// another command makes between the two is lost.
func (s laneSetting) set(p config.Paths, n int) (setResult, error) {
	if err := config.Writable(p); err != nil {
		return setResult{}, err
	}
	cfg, err := config.Read(p)
	if err != nil {
		return setResult{}, err
	}
	r := setResult{Setting: s.key, Was: s.inForce(cfg.Daemon), Now: n}
	if r.Was == n {
		return r, nil
	}
	*s.field(&cfg.Daemon) = n
	if err := config.Save(p, cfg); err != nil {
		return setResult{}, err
	}
	r.Written = true
	return r, nil
}

func (s laneSetting) said(c cli.Palette, r setResult) string {
	if !r.Written {
		return fmt.Sprintf("%s: this machine has %s already, and nothing was written", c.Bold(s.key), counted(r.Now, s.lane))
	}
	return fmt.Sprintf("%s: this machine has %s now, and had %d before. %s", c.Bold(s.key), counted(r.Now, s.lane), r.Was, s.holds)
}

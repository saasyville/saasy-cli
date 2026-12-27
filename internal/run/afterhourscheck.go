package run

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The command that does one piece of a night's fail-to-pass check in a process
// of its own. A piece fills the machine for minutes and runs a repository's
// tests, so the daemon starts it as a child, which also goes on where the
// daemon is killed.

const (
	projectFlag = "project"
	nightFlag   = "night"
)

// FailToPassArgs are the arguments that have saasy do one piece of the check
// for a project, of the night that started at night. The night is given, and
// never worked out by the command, so that a piece that starts in one minute
// and is set up in the next is of the night its daemon meant.
func FailToPassArgs(project string, night time.Time) []string {
	return []string{"after-hours", string(charter.JobFailToPass), "--" + projectFlag, project, "--" + nightFlag, night.Format(time.RFC3339)}
}

// failToPassSetup is how long the command may take before its one call of
// Work, and failToPassSettle how much longer what it started then has to end.
// A variable each, so that a test need not wait.
var (
	failToPassSetup  = 5 * time.Minute
	failToPassSettle = 10 * time.Second
)

// verifyPin checks the pinned files; a test stands in for it.
var verifyPin = pin.Verify

// pinnedGate is the gate made from the pinned files.
func pinnedGate(pinned config.Pin) *gate.Gate {
	return &gate.Gate{Sandbox: pinned.Runtime.Path, Node: pinned.Node.Path}
}

// NewFailToPassCmd is the hidden command. runner makes from the pin what runs
// the tests: the gate, or a stand-in where the sandbox is not to be had.
func NewFailToPassCmd(out *cli.Output, runner func(pinned config.Pin) BaseRunner) *cobra.Command {
	var project, night string
	cmd := &cobra.Command{
		Use:    string(charter.JobFailToPass),
		Short:  "Do one piece of a night's fail-to-pass check, as the daemon starts it",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Before anything is written: the pipes are the daemon's, and a
			// piece of work outlives a daemon that is gone.
			cli.KeepOnBrokenPipe()
			if _, err := afterHoursPaths(string(charter.JobFailToPass), "it does the daemon's after-hours work, and no session does that"); err != nil {
				return err
			}
			start, err := time.Parse(time.RFC3339, night)
			if err != nil {
				return fmt.Errorf("--%s is when the night started, such as 2026-12-01T02:00:00Z: %w", nightFlag, err)
			}
			worked, err := failToPassPiece(cmd.Context(), out, project, start, runner)
			if err != nil {
				return err
			}
			// JSON whatever --json says: the daemon reads it.
			return (&cli.Output{Stdout: out.Stdout, JSON: true}).Emit(worked, nil)
		},
	}
	cmd.Flags().StringVar(&project, projectFlag, "", "project name")
	cmd.Flags().StringVar(&night, nightFlag, "", "when the night started")
	_ = cmd.MarkFlagRequired(projectFlag)
	_ = cmd.MarkFlagRequired(nightFlag)
	return cmd
}

// failToPassPiece sets the check up and makes the one call of Work. A stop that
// comes during the setup is answered as Work answers one, since nothing was
// begun. Nothing is begun either while after hours or the project is paused.
func failToPassPiece(ctx context.Context, out *cli.Output, project string, night time.Time, runner func(config.Pin) BaseRunner) (FailToPassWorked, error) {
	type made struct {
		f   *FailToPass
		err error
	}
	setup, cancel := context.WithTimeout(ctx, failToPassSetup)
	defer cancel()
	ended := make(chan made, 1)
	go func() {
		f, err := setUpFailToPass(setup, out, project, runner)
		ended <- made{f, err}
	}()
	var got made
	select {
	case got = <-ended:
	case <-setup.Done():
		// A git that was started ends with the context. The hashing of the
		// pinned files does not hear of it, and is not waited for.
		select {
		case got = <-ended:
		case <-time.After(failToPassSettle):
			got.err = errors.New("the look at the charter and the pinned files had not ended")
		}
	}
	switch {
	case got.err != nil && ctx.Err() != nil:
		return FailToPassWorked{Did: DidStop}, nil
	case got.err != nil && setup.Err() != nil:
		return FailToPassWorked{}, fmt.Errorf("the fail-to-pass check was not set up in %s: %v: %w", failToPassSetup, got.err, setup.Err())
	case got.err != nil:
		return FailToPassWorked{}, got.err
	}
	cancel()
	// Asked here, since a pause may have been set while the check was set up.
	pause, err := ReadAfterHoursPause(got.f.Paths, afterHoursNow())
	if err != nil {
		return FailToPassWorked{}, err
	}
	paused, err := got.f.Records.ReadPause()
	switch {
	case err != nil:
		return FailToPassWorked{}, err
	case pause != nil || paused != nil:
		return FailToPassWorked{Did: DidPaused}, nil
	}
	return got.f.Work(ctx, night), nil
}

// setUpFailToPass reads what a call of Work needs, as a run reads it: the
// config, the charter brought up to date with its origin, and the pinned files,
// checked. It reads no secret.
func setUpFailToPass(ctx context.Context, out *cli.Output, project string, runner func(config.Pin) BaseRunner) (*FailToPass, error) {
	root, err := config.Root()
	if err != nil {
		return nil, err
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		return nil, err
	}
	if cfg.Pin == nil {
		return nil, errors.New("this machine has no pin, so no test is run on it: the sandbox runtime and its interpreter are started from pinned files alone. `saasy pin set` pins them")
	}
	name, proj, err := config.ProjectFor(cfg, project)
	if err != nil {
		return nil, err
	}
	ch, err := charter.At(p, name, proj).OpenForRun(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(ch.AfterHours, charter.JobFailToPass) {
		return nil, fmt.Errorf("the charter of project %s does not list the job %q for after hours", name, charter.JobFailToPass)
	}
	if err := verifyPin(p, *cfg.Pin); err != nil {
		return nil, err
	}
	redact := Secrets{}.Redact
	return &FailToPass{
		Paths: p, Config: cfg, Charter: ch, Records: ticket.Store{Dir: p.Records(name)}, Machine: config.Machine(),
		Gate: runner(*cfg.Pin), Redact: redact,
		// A line each, since the daemon reads them by the line.
		Warn: func(format string, args ...any) { out.Warnf("%s", printable(redact(fmt.Sprintf(format, args...)))) },
	}, nil
}

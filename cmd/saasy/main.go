// Command saasy is the Saasyville CLI: tickets, builder runs, the daemon, and the bridge.
//
// This package only wires. Each feature under internal/ owns its types, logic,
// and subcommands, and registers them here through plain constructors.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/architect"
	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentialscmd"
	"github.com/saasyville/saasy-cli/internal/daemon"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/hook"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/publish"
	"github.com/saasyville/saasy-cli/internal/review"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/scancmd"
	"github.com/saasyville/saasy-cli/internal/studio"
	"github.com/saasyville/saasy-cli/internal/tally"
	"github.com/saasyville/saasy-cli/internal/templatescmd"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// version is set by the linker from the Makefile (-X main.version=...).
var version = "dev"

func main() {
	// A hang-up is taken like an interrupt: a terminal that is closed, or a
	// connection that drops, would otherwise kill saasy outright, and a
	// Builder session, which runs in a process group of its own, would go on
	// spending with nothing to stop it or record it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	out := &cli.Output{Stdout: os.Stdout, Stderr: os.Stderr, Color: cli.Palette{On: cli.DetectColor(os.Stdout)}}
	root := commands(out)
	// The arguments decide until a command starts, and its flag from then on.
	out.JSON = cli.JSONAmong(os.Args[1:])
	if ran, err := root.ExecuteContextC(ctx); err != nil {
		out.JSON = out.JSON && !cli.SaysOwnErrors(ran)
		os.Exit(cli.Fail(out, err))
	}
}

// commands builds the tree main runs: newRoot, which a test of main's own
// start and end puts a tree with stand-in commands in place of.
var commands = newRoot

// newRoot builds the command tree. Tests call it with a capturing Output.
func newRoot(out *cli.Output) *cobra.Command {
	root := &cobra.Command{
		Use:           "saasy",
		Short:         "Saasyville: repo-owning agents, tickets, and a daemon that keeps them honest",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// Never into out.JSON, which says a refused flag's error: the parse stops
	// at that flag, with the ones after it unread.
	asJSON := false
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "print structured JSON instead of human-readable output")
	root.PersistentFlags().StringVar(&config.RootOverride, "root", "", "config root (default $SAASY_HOME, then ~/.saasy)")

	// Diagnostics from any package go to stderr in the same shape and colors
	// as warnings and errors. The level comes from the config when there is
	// one to read; a command that runs before init, or against a config it
	// is about to refuse, logs at info.
	level := new(slog.LevelVar)
	slog.SetDefault(slog.New(cli.NewLogHandler(out.Stderr, level)))
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		out.JSON = asJSON
		// The publishing App's key out of saasy's own environment first,
		// unread, at the start of every command that runs but one that
		// publishes, which reads it itself (cli.PublishingKey): before the
		// config is read, so that a config that does not read leaves it in no
		// command. A help, a flag, or an argument count cobra refuses ends
		// saasy before this hook, with no command run and nothing started.
		// The setup token's variable goes too, from every command; and the
		// reviewer App's key's pair from every command but serve, which reads
		// it itself (cli.ReviewerKey).
		if err := run.ScrubSetupToken(); err != nil {
			return err
		}
		if cmd.Annotations[cli.PublishingKey] == "" {
			if err := run.ScrubPublisher(); err != nil {
				return err
			}
		}
		if cmd.Annotations[cli.ReviewerKey] == "" {
			if err := run.ScrubReviewer(); err != nil {
				return err
			}
		}
		dir, err := config.Root()
		if err != nil {
			return nil
		}
		cfg, err := config.Read(config.Paths{Root: dir})
		if err != nil {
			return nil
		}
		if lvl, err := config.ParseLogLevel(cfg.LogLevel); err == nil {
			level.Set(lvl)
		}
		// Every account's secret, with its _FILE variable, out of saasy's own
		// environment before the command starts anything, the git it starts
		// among it; a command that reads one takes them out itself once it
		// has (cli.OwnSecrets). By the running command's own annotation,
		// never a parent's: `serve status`, under serve, reads none and
		// starts git.
		if cmd.Annotations[cli.OwnSecrets] != "" {
			return nil
		}
		return run.ScrubAccounts(cfg.AccountSecrets())
	}

	// config stays free of the charter package; the hooks below are how
	// project add gives the project's charter its first commit and writes the
	// workspace from it.
	config.SetCharterSetup(charter.Setup)
	config.SetWorkspaceRenderer(charter.RenderWorkspace)
	// ticket stays free of the run package; the index's views and the export
	// read a run's result and its gate returns by the daemon's retry table
	// through these hooks, and a shadow's continuation asks it whether the
	// shadow waits.
	ticket.SetNoResult(run.NoResult)
	ticket.SetGateReturn(run.GateReturn)
	ticket.SetShadowWaiting(run.ShadowWaiting)

	root.AddCommand(newVersionCmd(out))
	architect.RegisterCommands(root, out)
	config.RegisterCommands(root, out)
	ticket.RegisterCommands(root, out)
	lanes.RegisterCommands(root, out)
	studio.RegisterCommands(root, out)
	charter.RegisterCommands(root, out)
	charter.RegisterRosterCommands(root, out)
	templatescmd.RegisterCommands(root, out)
	hook.RegisterCommands(root, out)
	policy.RegisterCommands(root, out)
	bridge.RegisterCommands(root, out)
	gate.RegisterCommands(root, out)
	scancmd.RegisterCommands(root, out)
	pin.RegisterCommands(root, out)
	credentialscmd.RegisterCommands(root, out)
	run.RegisterCommands(root, out, version)
	daemon.RegisterCommands(root, out, version)
	review.RegisterCommands(root, out, version)
	publish.RegisterCommands(root, out, version)
	tally.RegisterCommands(root, out)
	return root
}

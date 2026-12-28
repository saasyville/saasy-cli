package gate

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// osExit ends the process; a test replaces it.
var osExit = os.Exit

// RegisterCommands adds `gate-exec`, which the gate starts inside its
// boundary to run one command, stop what the command left running, and
// report how it ended (Exec). It is not for use by hand: with no nonce on its
// stdin it runs nothing.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var dir string
	var sweep policy.Confined
	cmd := &cobra.Command{
		Use:         ExecCommand + " --dir <checkout> --outside-pid <id> --closed <folder> -- <command> [args...]",
		Annotations: map[string]string{cli.KeepsOwnErrors: "its end is the gate command's"},
		Short:       "Run one gate command and report its exit status; started by the gate inside the sandbox",
		Hidden:      true,
		Args:        cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// The exit status is the command's own, with nothing printed
			// after the status line.
			osExit(Exec(cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), dir, args, sweep))
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "the checkout the command runs in")
	cmd.Flags().IntVar(&sweep.Outside, "outside-pid", 0, "a process of the user's own outside the boundary; with --closed, what shows the boundary before anything the command left running is stopped")
	cmd.Flags().StringVar(&sweep.Closed, "closed", "", "a folder the boundary closes to reading")
	root.AddCommand(cmd)
}

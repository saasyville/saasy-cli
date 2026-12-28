package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// osExit ends the process; a test replaces it.
var osExit = os.Exit

// RegisterCommands adds `confine-check`, the check a launcher runs inside a
// run's boundary before the session (SelfTest). It is started by the launcher
// through the sandbox tool, not by hand: run outside a boundary it reports
// every probe open, which is the truth.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var s SelfTest
	cmd := &cobra.Command{
		Use:    CheckCommand,
		Short:  "Try what a builder run's boundary must refuse and report each attempt; started by the launcher inside the sandbox",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := map[string]string{
				"--read-outside": s.ReadOutside, "--run-dir": s.RunDir, "--git-dir": s.GitDir,
				"--clone-settings": s.CloneSettings, "--temp": s.Temp,
			}
			for i, dir := range s.DeniedRead {
				paths[fmt.Sprintf("--denied-read (%d)", i+1)] = dir
			}
			if s.BridgeCalls != "" || s.BridgeAnswers != "" {
				paths["--bridge-calls"], paths["--bridge-answers"] = s.BridgeCalls, s.BridgeAnswers
			}
			for i, dir := range s.ClosedWrite {
				paths[fmt.Sprintf("--closed-write (%d)", i+1)] = dir
			}
			for i, file := range s.Protected {
				paths[fmt.Sprintf("--protected (%d)", i+1)] = file
			}
			for i, file := range s.ClosedFiles {
				paths[fmt.Sprintf("--closed-file (%d)", i+1)] = file
			}
			if s.UnixSocket != "" {
				paths["--unix-socket"] = s.UnixSocket
			}
			if s.BrokerSocket != "" {
				paths["--broker-socket"] = s.BrokerSocket
			}
			for flag, path := range paths {
				if !filepath.IsAbs(path) {
					return fmt.Errorf("%s: %s %q must be an absolute path", CheckCommand, flag, path)
				}
			}
			if s.Connect == "" || s.ProxyHost == "" {
				return fmt.Errorf("%s: --connect needs an address and --proxy-host a host name", CheckCommand)
			}
			// Signal 0 to process 0 or a negative number asks about a whole
			// group, and process 1 refuses any user: none is a probe.
			if cmd.Flags().Changed("outside-pid") && s.Outside <= 1 {
				return fmt.Errorf("%s: --outside-pid %d is not the ID of a process of the user's own", CheckCommand, s.Outside)
			}
			// The report is the result: the exit status is 0 whenever every
			// probe was made, held or not, and the launcher reads the lines.
			_, err := fmt.Fprint(out.Stdout, FormatReport(s.Run()))
			return err
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&s.ReadOutside, "read-outside", "", "a file outside the boundary that must not be readable")
	flags.StringArrayVar(&s.DeniedRead, "denied-read", nil, "a folder that must not be listable; repeat for each")
	flags.StringVar(&s.RunDir, "run-dir", "", "the run directory, which must not be writable")
	flags.StringVar(&s.GitDir, "git-dir", "", "the clone's .git directory, whose config and hooks must not be writable")
	flags.StringVar(&s.CloneSettings, "clone-settings", "", "the vendor's settings folder in the clone, which must not be writable")
	flags.StringVar(&s.Temp, "temp", "", "the run's temp directory, which must be writable")
	flags.StringVar(&s.Connect, "connect", "", "an address that must not be reachable directly")
	flags.StringVar(&s.Loopback, "loopback", "", "an address on this machine that must not be reachable; leave out when the run may use local ports")
	flags.StringVar(&s.UnixSocket, "unix-socket", "", "a Unix socket of this machine's, which must not be connectable")
	flags.IntVar(&s.Outside, "outside-pid", 0, "a process of the user's own outside the boundary, which must not be signalled")
	flags.StringVar(&s.ProxyHost, "proxy-host", "", "a host off the run's list, which the sandbox's proxy must refuse")
	flags.StringVar(&s.SOCKSOffList, "socks-off-list", "", "a host off the run's list, which each SOCKS route in the environment must refuse; leave out to ask no SOCKS route for a host off the list")
	flags.StringVar(&s.BridgeCalls, "bridge-calls", "", "the bridge's calls folder, which must be writable; leave out when the run has no bridge")
	flags.StringVar(&s.BridgeAnswers, "bridge-answers", "", "the bridge's answers folder, which must not be writable")
	flags.StringArrayVar(&s.ClosedWrite, "closed-write", nil, "a further folder that exists and must not be writable; repeat for each")
	flags.StringArrayVar(&s.Protected, "protected", nil, "a file that exists and must not be written, moved, or linked; repeat for each")
	flags.StringArrayVar(&s.ClosedFiles, "closed-file", nil, "a file that must not be written or made though its folder is open; repeat for each")
	flags.StringVar(&s.BrokerSocket, "broker-socket", "", "a Codex run's broker's socket, which must not be connectable")
	flags.StringVar(&s.SOCKSHost, "socks-host", "", "the host the runtime routes to a Codex run's broker, which the SOCKS proxy must reach there or nowhere")
	flags.BoolVar(&s.SOCKSOpen, "socks-open", false, "the test seam on a runtime without the SOCKS route's fix: the route is expected open")
	root.AddCommand(cmd)

	var dir string
	var sweep Confined
	var grace time.Duration
	start := &cobra.Command{
		Use:         StartCommand + " --dir <folder> [--outside-pid <id> --closed <folder> --stop-grace <time>] -- <program> [args...]",
		Annotations: map[string]string{cli.KeepsOwnErrors: "its end is the program's"},
		Short:       "Run a program in a folder, and stop what it left running inside the boundary when it has ended; started by the launcher inside the sandbox",
		Hidden:      true,
		Args:        cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// With nothing to show a boundary by, there is nothing to sweep
			// after: the process becomes the program, as a wrapper does.
			if !cmd.Flags().Changed("outside-pid") && !cmd.Flags().Changed("closed") {
				return Start(dir, args)
			}
			// The exit status is the program's own, with nothing printed
			// after the sweep's line.
			osExit(Supervise(dir, args, sweep, grace, cmd.ErrOrStderr()))
			return nil
		},
	}
	start.Flags().StringVar(&dir, "dir", "", "the folder the program runs in")
	start.Flags().IntVar(&sweep.Outside, "outside-pid", 0, "a process of the user's own outside the boundary; with --closed, what shows the boundary before anything is stopped")
	start.Flags().StringVar(&sweep.Closed, "closed", "", "a folder the boundary closes to reading")
	start.Flags().DurationVar(&grace, "stop-grace", 0, "how long the program is given to end by itself once this process is told to stop")
	root.AddCommand(start)
}

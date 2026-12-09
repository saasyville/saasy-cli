package bridge

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// Command is the subcommand the MCP config starts the proxy as.
const Command = "mcp-bridge"

// RegisterCommands adds `mcp-bridge`: the proxy, started by the vendor CLI
// inside a session's boundary from the run's MCP config, never by hand. It
// is handed the bridge folder and the run token in its environment and
// reads nothing else. And `bridge`, the same calls as a command, which a
// Codex Builder's session runs (newCallCmd).
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	root.AddCommand(newCallCmd(out))
	cmd := &cobra.Command{
		Use:    Command,
		Short:  "The bridge's MCP server for a builder session; started by the vendor CLI from the run's MCP config",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, token := os.Getenv(policy.BridgeDirEnv), os.Getenv(policy.BridgeTokenEnv)
			if !filepath.IsAbs(dir) || token == "" {
				return fmt.Errorf("%s is started by the vendor CLI from a run's MCP config, which sets %s to the run's bridge folder and %s to the run token; it is not run by hand", Command, policy.BridgeDirEnv, policy.BridgeTokenEnv)
			}
			p := &Proxy{Folders: FoldersIn(filepath.Dir(dir)), Token: token}
			if p.Folders.Dir != filepath.Clean(dir) {
				return fmt.Errorf("%s: %s must be the run's %s folder", Command, policy.BridgeDirEnv, Dir)
			}
			return p.Serve(cmd.Context(), os.Stdin, out.Stdout)
		},
	}
	root.AddCommand(cmd)
}

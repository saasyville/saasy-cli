package config

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// RegisterCommands adds this feature's subcommands to the root.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	root.AddCommand(newInitCmd(out))
	root.AddCommand(newProjectCmd(out, vcs.CLI{}))
}

func newInitCmd(out *cli.Output) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create the config root layout and a starter config",
		Long: `Create the directory layout under the config root ($SAASY_HOME or ~/.saasy)
and write a starter config.toml with no projects. Refuses to run when a config
already exists. Register projects afterwards with "saasy project add".`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := Root()
			if err != nil {
				return err
			}
			res, err := Init(root)
			if err != nil {
				return err
			}
			return out.Emit(res, func(w io.Writer) {
				fmt.Fprintf(w, "initialized %s\n", out.Color.Bold(res.Root))
				for _, c := range res.Created {
					fmt.Fprintf(w, "  %s %s\n", out.Color.Dim("created"), c)
				}
				fmt.Fprintf(w, "%s saasy project add <name> [--records-remote <url>] [--studio-remote <url>] [--charter-remote <url>]\n", out.Color.Dim("next:"))
			})
		},
	}
}

func newProjectCmd(out *cli.Output, git Git) *cobra.Command {
	project := &cobra.Command{
		Use:   "project",
		Short: "Register and list projects",
	}
	project.AddCommand(newProjectAddCmd(out, git), newProjectListCmd(out))
	return project
}

func newProjectAddCmd(out *cli.Output, git Git) *cobra.Command {
	var opts AddProjectOptions
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Register a project and set up its records, studio, charter, and workspace",
		Long: `Create projects/<name>/ under the config root with the project's records,
studio, and charter repos and its workspace. A remote given with
--records-remote, --studio-remote, or --charter-remote is cloned; without one,
an empty local repo is initialised. Locations are fixed: records at
projects/<name>/records, studio at projects/<name>/studio, charter at
projects/<name>/charter, workspace at projects/<name>/workspace with a
"studio" link inside it. Link the workspace from anywhere you like.

The charter says who the project's Builders are and what they may do. A
charter that comes with a commit is taken as it is, and --ticket-prefix must
agree with it when given. Into an empty one saasy writes charter.toml with
the ticket prefix and no Builders, commits it, and pushes it.

The commit the studio is cloned at is kept as the one last synced here, and
the project's own rules, which the studio holds under ` + StudioRulesDir + `/, are written
into the workspace's AGENTS.md from it. Rules in a broken form register
nothing. It says which rules, saasy's and the project's, the charter leaves
out of that file, and warns where the file is longer than Codex reads.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Name = args[0]
			root, err := Root()
			if err != nil {
				return err
			}
			res, err := AddProject(cmd.Context(), root, opts, git)
			if err != nil {
				return err
			}
			if res.Warning != "" {
				out.Warnf("%s", res.Warning)
			}
			return out.Emit(res, func(w io.Writer) {
				c := out.Color
				fmt.Fprintf(w, "registered project %s at %s\n", c.Bold(res.Name), res.Dir)
				fmt.Fprintf(w, "  %s %s %s\n", c.Dim("records  "), res.Records, c.Dim("("+clonedOrLocal(res.RecordsCloned)+")"))
				fmt.Fprintf(w, "  %s %s %s\n", c.Dim("studio   "), res.Studio, c.Dim("("+clonedOrLocal(res.StudioCloned)+")"))
				fmt.Fprintf(w, "  %s %s %s\n", c.Dim("charter  "), res.Charter, c.Dim("("+clonedOrLocal(res.CharterCloned)+", ticket prefix "+res.TicketPrefix+")"))
				fmt.Fprintf(w, "  %s %s\n", c.Dim("workspace"), res.Workspace)
				for _, note := range res.Notes {
					fmt.Fprintf(w, "  %s %s\n", c.Dim("note:"), note)
				}
				fmt.Fprintf(w, "%s add builders as [builders.<builder>] in %s/charter.toml, then run `saasy charter sync`\n", c.Dim("next:"), res.Charter)
			})
		},
	}
	cmd.Flags().StringVar(&opts.TicketPrefix, "ticket-prefix", "", `ticket ID prefix (default: the one a cloned charter holds, or "sv")`)
	cmd.Flags().StringVar(&opts.RecordsRemote, "records-remote", "", "git URL of the records repo to clone; omit for a local-only repo")
	cmd.Flags().StringVar(&opts.StudioRemote, "studio-remote", "", "git URL of the studio repo to clone; omit for an empty local repo")
	cmd.Flags().StringVar(&opts.CharterRemote, "charter-remote", "", "git URL of the charter repo to clone; omit for a local-only charter")
	return cmd
}

func newProjectListCmd(out *cli.Output) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List registered projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := Root()
			if err != nil {
				return err
			}
			projects, err := ListProjects(root)
			if err != nil {
				return err
			}
			return out.Emit(projects, func(w io.Writer) {
				if len(projects) == 0 {
					fmt.Fprintln(w, out.Color.Dim("no projects registered;"), "run: saasy project add <name>")
					return
				}
				// Pad on plain text, color after, so escape codes never count as width.
				wName, wRecords, wStudio := len("NAME"), len("RECORDS REMOTE"), len("STUDIO REMOTE")
				for _, p := range projects {
					wName = max(wName, len(p.Name))
					wRecords = max(wRecords, len(orLocal(p.RecordsRemote)))
					wStudio = max(wStudio, len(orLocal(p.StudioRemote)))
				}
				c := out.Color
				fmt.Fprintln(w, c.Dim(fmt.Sprintf("%-*s  %-*s  %-*s  CHARTER REMOTE", wName, "NAME", wRecords, "RECORDS REMOTE", wStudio, "STUDIO REMOTE")))
				for _, p := range projects {
					fmt.Fprintf(w, "%s  %-*s  %-*s  %s\n", c.Bold(fmt.Sprintf("%-*s", wName, p.Name)), wRecords, orLocal(p.RecordsRemote), wStudio, orLocal(p.StudioRemote), orLocal(p.CharterRemote))
				}
			})
		},
	}
}

func clonedOrLocal(cloned bool) string {
	if cloned {
		return "cloned"
	}
	return "local only"
}

func orLocal(remote string) string {
	if remote == "" {
		return "(local only)"
	}
	return remote
}

package architect

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// pickSession is --resume's value when it is given none: the harness asks
// which session. No session opens with a dash (Start).
const pickSession = "-"

// RegisterCommands adds `saasy architect` to the root.
func RegisterCommands(root *cobra.Command, out *cli.Output) {
	var opts Options
	var resume string
	cmd := &cobra.Command{
		// It names each secret it leaves out of the hand-over (Start).
		Annotations: map[string]string{cli.OwnSecrets: "named at the hand-over", cli.KeepsOwnErrors: "it becomes the harness"},
		Use:         "architect [--project <p>] [--remote-control] [--resume [<session>] | --continue]",
		Short:       "Start the project's Architect session: saasy's pinned harness in the workspace, with the folders it works in and the charter's model, effort, and mode",
		Long: `Start the project's Architect session from a terminal. saasy hands over to its
pinned copy of the harness (` + "`saasy pin`" + `), the copy Builders run, started in
the project's workspace with the folders the session works in, each by
--add-dir: the studio, the project's architect folder, the charter, the
machine's records, the project's pulls folder (the copies of the pull
requests' commits, which the session reads and its floor closes to writes),
the config's own folder, this machine's architect_grants, and then its
architect_reads, folders the session reads and its floor closes to writes. A
grant or a read that is not there, or whose real location holds a character
a permission rule cannot carry, is left out, each named in a
warning. The charter's [architect] gives the model and the effort,
where it names them, and the mode the session starts in, auto where it names
none. No settings file is passed, so the harness loads the workspace's own,
with its floor. The environment is passed through, with DISABLE_UPDATES=1 and
SAASY_HOME the config root, and without saasy's own secrets (ANTHROPIC_API_KEY,
GH_TOKEN, the GitHub App's key, GITLAB_TOKEN, and each account's secret by the
name the machine's config gives it, each with its _FILE variable) and the
variables the code-host tools gh, hub, glab, and lab read a token or a
password from under names of their own (GITHUB_TOKEN, GH_ENTERPRISE_TOKEN,
GITHUB_ENTERPRISE_TOKEN, GITHUB_PASSWORD, GITLAB_ACCESS_TOKEN, OAUTH_TOKEN,
LAB_CORE_TOKEN, and CI_JOB_TOKEN), each left out by its exact name and named
in a warning: the session logs in with your own login, and holds none of
these names, while a token under any other name is passed through. The setup
token's variable, CLAUDE_CODE_OAUTH_TOKEN, the publishing App's key, and saasy's
reviewer App's key, SAASY_GITHUB_REVIEWER_KEY and its _FILE variable, are
taken out at this command's start, as at that of every command that does not
read them, and are not named. CLAUDE_CODE_TMPDIR and CLAUDE_TMPDIR are left out
too, each named in a warning, so the session's temp folder is the harness's
own under /tmp, where the floor closes every agent folder. Where the
charter's [reviewer] sets unseen_requests = true, it warns at every start
that the daemon posts the Architect's requests for changes with no person's
look at them.

Nothing is started while the config is at its old place, while the charter
does not check, while the studio's last commit holds the project's rules and
this machine keeps no commit it last synced the studio at, or the rules there
do not read (` + "`saasy studio sync`" + ` mends both), while saasy refuses the studio's
git folder, for a project with no rules too (it is mended by hand, as the
refusal says), while the workspace's files are
not what the charter's commit gives, with the project's rules of the commit
last synced (` + "`saasy charter sync`" + ` writes them), while the harness's own local
settings file there, .claude/settings.local.json, sets a key the floor holds
to a value the floor does not allow, or lists a command in
sandbox.excludedCommands (a single value there outranks the shared file's,
and an excluded command runs outside the sandbox; removing the key mends it;
its permissions.defaultMode is not judged, since this command passes the
mode), while one of saasy's own folders of the session leads
elsewhere under the config root or to a folder that holds it, without a pin
or with a pinned copy that changed, while the harness is pointed at another
server than Anthropic's by the environment or a settings file, or while the
pinned copy does not load the workspace's settings whole, which is proven at
every start with no model call. Each refusal says what mends it. It is
refused wherever SAASY_SESSION is set to any value but the empty one, as it
is inside the Architect's session, before it writes anything.

--remote-control turns the harness's remote control on, the session named
after the project. --resume, with a session or with none for the harness to
ask, and --continue go through here too, since the harness restores neither
the folders nor a settings flag on a resume; the charter's mode is passed
again over the one the session had.

With architect_tmux = true in the machine's config, a start outside tmux
attaches the tmux session <project>-architect when there is one, as it is:
the flags then unused, and the session keeping the environment it was
started with, whatever this start leaves out of what it hands tmux. Otherwise
it makes the session, running this command with the same flags, its pane
kept open when that start refuses, so the refusal is read.
A tmux session whose pane is so kept holds a start that ended, and is not
attached again: ` + "`tmux kill-session -t =<project>-architect`" + `, then
` + "`saasy architect`" + `, starts again. saasy writes no tmux configuration.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("resume") {
				opts.Resume = true
				if resume != pickSession {
					opts.Session = resume
				}
			}
			if len(args) == 1 {
				if !opts.Resume || opts.Session != "" {
					return fmt.Errorf("saasy architect takes no argument but a session after --resume, and %q is not one", args[0])
				}
				opts.Session = args[0]
			}
			return Start(cmd.Context(), out, opts)
		},
	}
	cmd.Flags().StringVar(&opts.Project, "project", "", "project name (optional when only one project is registered)")
	cmd.Flags().BoolVar(&opts.RemoteControl, "remote-control", false, "turn the harness's remote control on, the session named after the project")
	cmd.Flags().StringVar(&resume, "resume", "", "resume a session of the workspace's, by its ID or name; with none, the harness asks which")
	cmd.Flags().Lookup("resume").NoOptDefVal = pickSession
	cmd.Flags().BoolVar(&opts.Continue, "continue", false, "continue the workspace's last session")
	cmd.MarkFlagsMutuallyExclusive("resume", "continue")
	root.AddCommand(cmd)
}

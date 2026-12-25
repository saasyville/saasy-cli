// Package review is `saasy review <ticket>`: a ticket's pull request as its
// code host has it, read with the run's own identity as the daemon's poll
// reads it, and a person's request for changes on it, posted through the
// host's own CLI under the person's own login and never as the run.
package review

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/passphrase"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// world is what the command takes from outside itself: the machine's records
// and config, the project's charter, and the adapter of a host. The tests
// give their own.
type world struct {
	// records opens the project's records as `saasy ticket get` opens them,
	// and hands back the charter it opened them by, at the commit this
	// machine's clone is on and with no fetch, which names each Builder's
	// remote (ticket.OpenProject); the command refreshes the records and
	// closes the index.
	records func(ctx context.Context, out *cli.Output, project string) (*ticket.Service, *charter.Charter, error)
	// config is the machine's config.
	config func() (*config.Config, error)
	// hostFor makes the adapter for a host of the table with the run's
	// secrets, as the daemon's poll makes its own (run.HostFor).
	hostFor func(version string, secrets run.Secrets) func(name string, h config.Host) (codehost.Host, error)
	// version names saasy in the requests the adapter sends.
	version string
	// folder fills the secrets the environment did not give from the
	// credentials folder, behind the start's refusals; nil reads the
	// environment alone.
	folder func(ctx context.Context, secrets *run.Secrets, sources []run.Source) error
}

// RegisterCommands adds `review` to the root; version names saasy in the
// requests it sends the code host.
func RegisterCommands(root *cobra.Command, out *cli.Output, version string) {
	root.AddCommand(newCmd(out, world{records: ticket.OpenProject, config: machineConfig, hostFor: run.HostFor, version: version, folder: machineFolder}))
}

// machineFolder is world.folder on this machine.
func machineFolder(ctx context.Context, secrets *run.Secrets, sources []run.Source) error {
	root, err := config.Root()
	if err != nil {
		return err
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		return err
	}
	// A sealed secret the review takes is asked for at the terminal.
	_, err = secrets.FromMachine(ctx, p, cfg, sources, run.Opener{Open: passphrase.Opener()})
	return err
}

// scrubAccounts removes the variables of the secrets every account of the
// config names, whatever its server, and their _FILE variables, from saasy's
// own environment: the review takes none of them, and no process it starts
// holds one.
func (w world) scrubAccounts() error {
	cfg, err := w.config()
	if err != nil {
		return err
	}
	return run.ScrubAccounts(cfg.AccountSecrets())
}

// machineConfig is the machine's config, read from the root.
func machineConfig() (*config.Config, error) {
	root, err := config.Root()
	if err != nil {
		return nil, err
	}
	return config.Read(config.Paths{Root: root})
}

func newCmd(out *cli.Output, w world) *cobra.Command {
	var project, changes string
	var diffOnly bool
	cmd := &cobra.Command{
		Use:         "review <ticket>",
		Annotations: map[string]string{cli.OwnSecrets: "read at its start"},
		Short:       "Show a ticket's pull request, its reviews, and its diff as the code host has them; or request changes on it as yourself",
		Long: `Show the pull request of a ticket's latest run as the code host has it: its
URL, its state (for a merged one the commit, who merged it, and when), the
identity it was read as, each review on it (its ID, its author, the standing on
the repository the host confirmed, its verdict, its time, and the first line of
its text), and then its diff. saasy's reviewer App's post of the ticket's
request for changes, by the bot the charter's [reviewer] names, whose last
line names the request the ticket's review_post records, is shown with its
standing as the charter and the request vouch for it, as the daemon's poll
judges it, where the host confirms none. A review is listed once it is a
minute old by the host's clock. Whatever of the host's text a terminal would
obey is taken out of every line, and out of every error. Nothing is paged:
pipe it, saasy review <ticket> | less. --json prints the same facts as one
object, without the diff, and --diff-only prints the diff alone. A diff the
host does not give, whatever the failure (a 406, which GitHub answers past
the size it renders, a 5xx, a throttle, a timeout), is one line in its place,
after the facts, and the command exits non-zero.

The ticket's pull request is the one the daemon's poll watches: the run of
saasy's last comment on the ticket that carries a run, which must also be the
ticket's newest record, of the project and of the ticket's builder, or of
another the charter registers on its repository, whose branch and pull request
the ticket went on with, naming a pull request of the builder's remote in the
charter. The charter is the one this machine's clone holds, read without a
fetch, where the poll reads origin's: saasy charter sync brings the clone
level. A record naming another repository is refused before the host is
asked, the refusal naming the charter's commit. A ticket whose comments and
newest record disagree, whose record is of another project or of a builder of
no such repository, or that is in conflict (saasy ticket resolve settles it),
is shown with the poll's reason on standard error, and --request-changes is
refused on it, since the poll leaves it alone.
The full view and --json hold the pull request's head, its branch and the
repository the branch lives in, as the poll does once the host has answered:
a head on another branch than the ticket's own, the latest record's, or on a
branch of another repository than the pull request's own, a fork's, is said
with the poll's reason on standard error, since the poll leaves the ticket
alone for it. --diff-only reads no head.

It reads with the run's own identity, as the daemon's poll does, so this
terminal needs the host's secret as the daemon does: GH_TOKEN in token mode,
the App's key in app mode. It reads the records and the host: run it from a
terminal, not from a session. It is refused wherever SAASY_SESSION is set
to any value but the empty one, before it reads a secret.

--request-changes <file> posts a review that requests changes, with the file's
text as its body, as you and never as the run: through gh, GitHub's own CLI,
under the login you stored with ` + "`gh auth login`" + `, as
  gh pr review <number> --repo <host>/<owner>/<name> --request-changes --body-file <file>
with GH_TOKEN, GITHUB_TOKEN, GH_ENTERPRISE_TOKEN, GITHUB_ENTERPRISE_TOKEN,
GH_HOST, and GH_REPO taken out of its environment, since each would stand
before or beside that login or pick another host or repository; GH_CONFIG_DIR
and XDG_CONFIG_HOME stay, since they say where the login is stored. The file
is a plain file of at most 64 KiB. Nothing is read from the host for it, but
the run's secrets are still read from the environment first, as for a show, so
a SAASY_GITHUB_APP_KEY_FILE that does not read refuses it too. It reads no
pull request state, so the post is not checked against the head branch or its
repository as a show is: the full view and --json warn when the pull
request's head fails that hold, and --json carries the head's branch and
repository. A post names the pull request by its URL alone: read its URL,
which is said on standard error before gh runs. In token mode
the run's identity is a user's own login, and a review posted under that login
is the run's own to the daemon's poll, which never acts on it. The daemon reads
the pull request within five minutes while it serves, and the review moves the
ticket to changes_requested if the ticket is then at in_review and your login
is one the host confirms may write to the repository, is among the builder's
reviewers in the charter when it names any, and is not the run's own, once the
review is a minute old by the host's clock.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if config.InSession() {
				return fmt.Errorf("saasy review is not run from the Architect's session or any other (%s is set): it reads the code host, which a session's boundary does not reach; run it from a terminal, where %s is not set", config.EnvSession, config.EnvSession)
			}
			// First, so that gh, started below, inherits none of them, the
			// accounts' secrets the config names among them, as serve and run
			// take them out.
			sources := run.SecretSources()
			secrets, err := run.SecretsFromEnv()
			if err == nil {
				err = w.scrubAccounts()
			}
			if err == nil && w.folder != nil {
				err = w.folder(cmd.Context(), &secrets, sources)
			}
			if err == nil {
				err = w.review(cmd.Context(), out, secrets, project, args[0], cmd.Flags().Changed("request-changes"), changes, diffOnly)
			}
			if err != nil {
				// Printed by main as it is: scrubbed here, as the daemon
				// scrubs its own, and then through the one-line filter, since
				// it may say a record's text or a path.
				return errors.New(run.Printable(secrets.Redact(err.Error())))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&project, "project", "", "project name (optional when only one project is registered)")
	f.BoolVar(&diffOnly, "diff-only", false, "print the pull request's diff alone")
	f.StringVar(&changes, "request-changes", "", "post a review that requests changes, with this file's text as its body, as you through gh and never as the run")
	return cmd
}

// review is the command: the pull request of ref's latest run shown, or a
// request for changes on it posted when post is set. A pull request the
// daemon's poll would leave alone for what the records say of its ticket, the
// ticket in conflict or its latest run one the poll does not act on, by its
// comments and its record (ticket.LatestPull.Unheld) or by its Builder, neither
// the ticket's nor another on its repository (OtherBuilder), is shown with the
// poll's reason, and no request for changes is posted on it, since none would
// move the ticket. Those are the reasons a post is refused on; the head is not
// among them: a post reads no pull request state, and a head the poll would
// leave alone (OtherHead) is warned of by a show alone.
func (w world) review(ctx context.Context, out *cli.Output, secrets run.Secrets, project, ref string, post bool, file string, diffOnly bool) error {
	switch {
	case diffOnly && out.JSON:
		return errors.New("--diff-only prints the diff alone, and --json every fact but the diff: give one of them")
	case post && diffOnly:
		return errors.New("--request-changes posts a review and shows nothing of the pull request: give it without --diff-only")
	}
	var body string
	if post {
		var err error
		if body, err = changesFile(file); err != nil {
			return err
		}
	}
	pr, err := w.pullOf(ctx, out, project, ref)
	if err != nil {
		return err
	}
	switch {
	case post && pr.unheld != "":
		return fmt.Errorf("--request-changes is refused on ticket %s: %s, and a request for changes on its pull request would move nothing, since the daemon's poll leaves the ticket alone: %s", pr.ticket, notActedOn, pr.unheld)
	case post:
		return requestChanges(ctx, out, pr, body)
	}
	return w.show(ctx, out, secrets, pr, diffOnly)
}

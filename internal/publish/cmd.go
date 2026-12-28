// Package publish is `saasy publish`: a project's private code repository
// published to its public one, one commit for each merge into its base branch,
// or one for the merges a person's --through covers, each recorded,
// by the publishing App, through a copy of the public repository that never
// holds a private object (vcs.Mirror). A person runs it from a terminal
// after a merge.
package publish

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/passphrase"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// exitNotMade is the status of a publication that could not be made, as
// `saasy scan`'s is of a scan that could not be: a hit or a problem of the
// scan exits 1, as any other error does.
const exitNotMade = 2

const (
	// CodeNotMade is of a publication not known to have reached the public
	// repository, for a cause with no code of its own.
	CodeNotMade cli.ErrorCode = "publication-not-made"
	// CodeNotRecorded is of a merge whose tree the public repository holds, and
	// whose record was not written, whatever failed.
	CodeNotRecorded cli.ErrorCode = "publication-not-recorded"
)

func notMade(err error) error {
	return cli.ExitWith(exitNotMade, CodeNotMade, err)
}

// shownBy is a dry run and never the publication again, which would take the
// merge after rep's.
func shownBy(rep *Report) string {
	if !rep.DryRun && (rep.Outcome == Published || rep.Outcome == Recorded) {
		return fmt.Sprintf("run saasy publish --dry-run: it says that %s is published, or goes on to a merge after it", short(rep.Merge))
	}
	return "run the same command with --dry-run: it shows the same, and publishes nothing"
}

func mended(why error, join, way, rest string) error {
	return &cli.CodedError{Err: fmt.Errorf("%w%s%s%s", why, join, way, rest), Message: why.Error() + rest, Hint: way}
}

// gitHost is what a publication asks of the private repository's host: a
// credential for its fetch, and where git reaches the repository with it.
type gitHost interface {
	Credential(ctx context.Context, repo codehost.Repo) (codehost.Credential, error)
	GitRemote(repo codehost.Repo, cred codehost.Credential) (string, runner.Secret, error)
}

// publisher is what a publication asks of the publishing App: a token for the
// public repository alone, where git reaches it with that token, and the bot
// its commit is written as.
type publisher interface {
	PublicationCredential(ctx context.Context, repo codehost.Repo, workflows bool) (codehost.Credential, error)
	GitRemote(repo codehost.Repo, cred codehost.Credential) (string, runner.Secret, error)
	AppBot(ctx context.Context) (codehost.Bot, error)
}

// world is what the command takes from outside itself. The tests give their
// own.
type world struct {
	// machine is the config root's paths and the machine's config.
	machine func() (config.Paths, *config.Config, error)
	// folder fills the secrets the environment did not give from the
	// credentials folder, behind the start's refusals; nil reads the
	// environment alone.
	folder func(ctx context.Context, p config.Paths, cfg *config.Config, secrets *run.Secrets, sources []run.Source) error
	// private is the adapter of the private repository's host, made with the
	// secret its mode needs and no other; public the publishing App's, made
	// with its key and no other.
	private func(name string, h config.Host, secrets run.Secrets) (gitHost, error)
	public  func(h config.Host, secrets run.Secrets) (publisher, error)
	// now dates the publication's record.
	now func() time.Time
}

// RegisterCommands adds `publish`; version names saasy in the requests it
// sends GitHub.
func RegisterCommands(root *cobra.Command, out *cli.Output, version string) {
	root.AddCommand(newCmd(out, world{
		machine: machine,
		folder:  folder,
		private: func(name string, h config.Host, secrets run.Secrets) (gitHost, error) {
			host, err := run.HostFor(version, secrets)(name, h)
			if err != nil {
				return nil, err
			}
			return host, nil
		},
		public: func(h config.Host, secrets run.Secrets) (publisher, error) {
			return codehost.NewGitHubPublisher(h.PublisherAppClientID, secrets.GitHubPublisherKey, version)
		},
		now: time.Now,
	}))
}

// folder is world.folder on this machine: the credentials folder's start
// refusals, then its secrets (run.Secrets.FromMachine), a sealed one asked
// for at the terminal (opener), as review asks.
func folder(ctx context.Context, p config.Paths, cfg *config.Config, secrets *run.Secrets, sources []run.Source) error {
	_, err := secrets.FromMachine(ctx, p, cfg, sources, run.Opener{Open: opener()})
	return err
}

// opener is how folder opens a sealed credentials folder's key: by its
// passphrase, asked at the terminal, none where there is no terminal. A test
// stands in for it.
var opener = passphrase.Opener

// machine is world.machine on this machine: the config root's paths and the
// config read there.
func machine() (config.Paths, *config.Config, error) {
	dir, err := config.Root()
	if err != nil {
		return config.Paths{}, nil, err
	}
	p := config.Paths{Root: dir}
	cfg, err := config.Read(p)
	return p, cfg, err
}

func newCmd(out *cli.Output, w world) *cobra.Command {
	var project string
	var given flags
	var dry bool
	cmd := &cobra.Command{
		Use:         "publish [--dry-run] [--line <public line> --kind <kind>, for a merge that names no ticket] [--through <merge>]",
		Annotations: map[string]string{cli.PublishingKey: "read at its start"},
		Short:       "Publish to the project's public repository, as one commit, the oldest merge after the newest one its records name, or the branch as it stands",
		Long: `Publish the project's private code repository to its public one, one commit
for each merge into the base branch, as the charter's [mirror] names them:
remote, the public repository on github.com, and builder, the Builder whose
repository is published. A charter without [mirror] publishes nothing. It is
run by a person from a terminal, after a merge; it is refused wherever
SAASY_SESSION is set to any value but the empty one, as in the Architect's
session, before it reads a secret or starts anything.

It reads two secrets and no third: the publishing App's key
(SAASY_GITHUB_PUBLISHER_KEY, or the file SAASY_GITHUB_PUBLISHER_KEY_FILE
names), and the secret the Builder's repository's host needs in its mode
(the Builders' App's key in app mode, GH_TOKEN in token mode). It learns that
host from the charter's charter.toml read as a file, then reads both from
the environment before it starts any program, taking every secret's variable
out of its own environment there. One the environment does not hold it
reads from the credentials folder after that, once the folder's checks have
opened through git the charter of every project the machine's config names,
asking for a sealed folder's passphrase at the terminal. Everything else it
takes from the charter's commit: it stops, starting nothing more, where the
file's private_words, ticket_prefix, old_id_forms, or [mirror] remote or
builder differ from the commit's, or the commit's Builder is on another host
than the file's, until the charter is committed (saasy charter sync). The
machine's [hosts."github.com"] names the publishing App by
publisher_app_client_id.

It brings the daemon's checkout of the Builder's repository up to its base
branch, with the Builder's host's secret alone. It goes by the publication
records of the public repository [mirror] names alone, any of another
repository it published to before passed over: it takes the oldest commit of
that branch's first-parent history after the newest one those records name,
the branch as it stands where none does yet, that repository's first
publication, or says there is nothing to publish. It keeps a copy of the
public repository in the project's mirror folder, fetched from the public
repository alone with a token of the publishing App, and never from the
private one; a copy whose origin is another repository is refused, and once
it is moved away the copy is made again for [mirror]'s. The public side's
latest commit must be the one the last of those records names, or none for
the first: otherwise it stops for the Chief. A public side whose latest
commit already holds the merge's tree gets its record, with the line and its
kind, and no push.

The public line, the commit's message, and its kind come from the merge's
ticket: the one ticket its Saasy-Ticket trailer names, the trailer read
under the checkout's lock and the ticket from the project's records, which
must be a task whose Builder's repository is the one [mirror] publishes, and
must hold a public line; ticket update --public-line with --public-kind sets
it. While the project's Architect records clone holds commits the machine's
records have not taken, which may change that line, a merge that names a
ticket is refused before its ticket is read, naming their count: the
daemon's next tick takes them. Two trailers, a value that is no ticket ID of
the project's prefix, a ticket the records lack or cannot read, another
project's ticket, another repository's, and a ticket with no line are
refused, naming the merge and what was found, before anything is started on
the public side; so are --line and --kind given for a merge that names a
ticket, whether the ticket holds a line or not, the line being the
ticket's. Else, for a merge that names no ticket, from --line and --kind,
both: one line of at most 72 characters held to the rules of a ticket's
line, and one of added, changed, fixed, removed, deprecated, security, or
internal.

It scans what it would publish: every file's bytes, binary files included,
every path, the public line, and the private words again with
percent-encoding and backslash escapes written out, by the charter's prefix
and private words, the studio's list whole, and the allow-list the merge
itself holds (.saasy/scan-allowed.toml). A character that draws nothing but
a space, inside a word or an ID, written or escaped, is skipped, so the word
or the ID with one inside is found. A hit or a problem stops it, with nothing
committed or pushed. It then writes one commit in the copy from the merge's
files, each kept as a regular file, an executable, or a link as the merge
holds it (a submodule, or another mode, is refused), its parent the public
side's latest commit, its message the public line, its author and committer
the publishing App's bot, both dated in UTC; checks that its tree is the
merge's; and
pushes it to the public main by name, never forced, with a token minted for
the public repository alone, asking for Workflows write only when the commit
adds, changes, or removes a file under .github/workflows/. It then writes
the publication's record in the project's records, with the line's kind and
the public repository, and pushes them. Every token and both secrets are
taken out of whatever git or the host says, and out of every field it
prints and records; a public line that taking them out would change is
refused, and so is a file whose bytes or path hold either secret or a token
minted for it, one broken by a character that draws nothing among them,
before anything is committed.

Once the records hold a publication to the public repository, a merge it
refuses is taken again at every later run. --through <merge>, a later merge
of the base branch's first-parent history by its ID or its first 7 hex
digits or more, publishes that merge's tree as one commit over every merge
not yet published before it, its message the named merge's line, with
every check above held for that tree whole. Each merge it covers gets a
record of its own naming that commit, with its own ticket's line and kind,
or the named merge's where its own trailer or ticket is refused, the report
saying why; a line of its own ticket that holds a hit of the scan or a
secret the command holds refuses the publication, naming the ticket to
change. The records are written in one commit, the named merge's first. The
wait for the Architect's writes runs once, before any ticket is read.
--through naming the oldest merge not yet published, an earlier one, or a
commit off that history is refused, and so is the flag with nothing to
publish, or at the repository's first publication, which a run without it
makes of the branch as it stands. After that first publication, a refusal
of the oldest merge for what it holds or names says --through; a failure to
read it does not.

--dry-run does every step but the push and the record, and says what it
would publish, the line with its kind and where they came from (the ticket,
or the flags), and what the scan found. It exits 0 when it published,
recorded a public side that held the merge's tree already, or found nothing
to publish, and on a dry run that found nothing in the way; 1 on a hit or a
problem of the scan, its report on standard output; and 2 when the
publication could not be made or recorded, or its report could not be
printed, its error on standard error, with --json as one line of JSON, and
no report on standard output.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return notMade(cli.WithHint("", fmt.Errorf("saasy publish takes no argument, and was given %q", args), ": ", "the public line is the merge's ticket's, or --line's for a merge that names none"))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			given.lineSet, given.kindSet, given.throughSet = cmd.Flags().Changed("line"), cmd.Flags().Changed("kind"), cmd.Flags().Changed("through")
			rep, err := w.publish(cmd.Context(), out, project, given, dry)
			if err != nil {
				return err
			}
			if err := out.Emit(rep, func(wr io.Writer) { say(wr, out.Color, rep) }); err != nil {
				return notMade(&cli.CodedError{Code: cli.CodeReportNotPrinted, Err: err, Hint: shownBy(rep)})
			}
			if rep.Outcome == Found {
				found := fmt.Sprintf("the scan found %d hit(s) and %d problem(s) in what would be published: nothing was committed or pushed", len(rep.Hits), len(rep.Problems))
				if !given.throughSet && rep.chained {
					found += ". " + throughHint(rep.Merge)
				}
				return errors.New(found)
			}
			return nil
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return notMade(err) })
	f := cmd.Flags()
	f.StringVar(&project, "project", "", "project name (optional when only one project is registered)")
	f.StringVar(&given.line, "line", "", "the public line, the commit's message on the public repository, for a merge that names no ticket, given with --kind: one line of at most 72 characters. A merge that names its ticket takes the ticket's line, and is refused with this")
	f.StringVar(&given.kind, "kind", "", "the public line's kind, given with --line for a merge that names no ticket: one of "+strings.Join(ticket.PublicKinds, ", "))
	f.StringVar(&given.through, "through", "", "a later merge of the base branch, by its ID or its first 7 hex digits or more, whose tree is published as one commit over the merges before it not yet published, each recorded with its own ticket's line, or the named merge's where its own trailer or ticket is refused")
	f.BoolVar(&dry, "dry-run", false, "do every step but the push and the record, and say what would be published")
	return cmd
}

// flags are the public line and its kind a person gave, for a merge that
// names no ticket, each set where its flag was given, an empty one among
// them; and through, --through's merge, by its ID or the start of it, ""
// where it was not given.
type flags struct {
	line, kind       string
	lineSet, kindSet bool
	through          string
	throughSet       bool
}

// throughForm is what --through takes: a commit's ID, or its first 7 hex
// digits or more.
var throughForm = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// check holds what was given before anything is started: the line to a
// ticket's line's rules (ticket.CheckPublicLine), the line's one home, the
// kind to ticket.PublicKinds, and --through to a commit's ID. Whether the
// merge takes them is said once its trailers are read (lineOf), and whether
// --through names a later merge once the branch is read (covering).
func (f flags) check() error {
	if f.lineSet {
		if err := ticket.CheckPublicLine(f.line); err != nil {
			return fmt.Errorf("--line: %w", err)
		}
	}
	oneOf := "one of " + strings.Join(ticket.PublicKinds, ", ")
	switch {
	case f.kindSet && f.kind == "":
		return cli.WithHint("", errors.New("--kind is empty"), ", and ", "it is "+oneOf)
	case f.kindSet && !slices.Contains(ticket.PublicKinds, f.kind):
		given := "--kind " + cli.CodeSpan(f.kind)
		return &cli.CodedError{Err: fmt.Errorf("%s is not %s", given, oneOf), Message: given + " is no kind of a public line", Hint: "give --kind " + oneOf}
	case f.throughSet && !throughForm.MatchString(f.through):
		return cli.WithHint("", fmt.Errorf("--through %s is no merge's ID", cli.CodeSpan(f.through)), ": ", "it names a merge of the base branch by its ID in lower-case hex, or by its first 7 digits or more")
	}
	return nil
}

// The outcomes of a publication.
const (
	// Published is a commit pushed to the public main and recorded.
	Published = "published"
	// WouldPublish is a dry run's that found nothing in the way.
	WouldPublish = "would_publish"
	// Recorded is a public side that held the merge's tree already, given its
	// record and no push.
	Recorded = "recorded"
	// Nothing is a base branch whose latest commit is published already.
	Nothing = "nothing"
	// Found is a scan that found a hit or a problem.
	Found = "found"
)

// Report is what a publication did, or with --dry-run would do.
type Report struct {
	Project string `json:"project"`
	Outcome string `json:"outcome"`
	DryRun  bool   `json:"dry_run"`
	// Line is the public line and Kind its kind, the merge's ticket's where
	// Ticket names it, or the flags' where it is "", the merge naming none.
	Line   string `json:"line"`
	Kind   string `json:"kind"`
	Ticket string `json:"ticket"`
	Remote string `json:"remote"`
	// Merge is the private merge published, Parent the public side's latest
	// commit before it ("" for an empty repository), Public the public commit
	// that holds its tree, Tree, and Files the files it holds.
	Merge  string `json:"merge"`
	Parent string `json:"parent,omitempty"`
	Public string `json:"public,omitempty"`
	Tree   string `json:"tree,omitempty"`
	Files  int    `json:"files"`
	Bot    string `json:"bot,omitempty"`
	// Workflows is whether the commit adds, changes, or removes a file under
	// .github/workflows/, for which its push's token asks Workflows write.
	Workflows bool `json:"workflows"`
	// Covered are the merges --through publishes under Merge's tree, oldest
	// first, Merge not among them; none without it.
	Covered []Covered `json:"covered"`
	// Hits are what the scan found that the allow-list does not pass, Passed
	// what it passes, and Problems the allow-list's own; a hit with no file is
	// the public line's, and one at line 0 a path's.
	Hits     []scan.Hit `json:"hits"`
	Passed   []scan.Hit `json:"passed"`
	Problems []string   `json:"problems"`
	// chained is whether the records hold a publication to Remote, so that
	// Merge, refused, is taken again at every later run and --through is the
	// way past it; at the repository's first publication it is not.
	chained bool
}

// Covered is a merge --through publishes under a later merge's tree: its
// line and kind, its ticket's where Ticket names it, or the later merge's
// where Why says what refused its trailer or its ticket. Its record keeps
// them.
type Covered struct {
	Merge  string `json:"merge"`
	Ticket string `json:"ticket"`
	Line   string `json:"line"`
	Kind   string `json:"kind"`
	Why    string `json:"why,omitempty"`
}

// say prints a report for a person.
func say(w io.Writer, c cli.Palette, rep *Report) {
	for _, p := range rep.Problems {
		fmt.Fprintf(w, "%s %s\n", c.Red("problem"), cli.WrittenOut(p))
	}
	for _, h := range rep.Hits {
		place := "the public line"
		switch {
		case h.File != "" && h.Line == 0:
			place = cli.WrittenOut(h.File) + " (its path)"
		case h.File != "":
			place = fmt.Sprintf("%s:%d", cli.WrittenOut(h.File), h.Line)
		}
		fmt.Fprintf(w, "%s     %s  %s  %s\n", c.Red("hit"), c.Bold(place), c.Dim(h.Kind), cli.WrittenOut(h.Text))
	}
	merge, files := c.Bold(short(rep.Merge)), fmt.Sprintf("%d files, %d passed by the allow-list", rep.Files, len(rep.Passed))
	from := "--line and --kind, the merge naming no ticket"
	if rep.Ticket != "" {
		from = "ticket " + c.Cyan(rep.Ticket)
	}
	line := fmt.Sprintf("%s  %s", cli.WrittenOut(rep.Line), c.Dim("("+rep.Kind+", from ")+from+c.Dim(")"))
	switch rep.Outcome {
	case Nothing:
		fmt.Fprintf(w, "%s nothing to publish: %s is published as %s\n", c.Green("ok"), merge, short(rep.Public))
	case Recorded:
		fmt.Fprintf(w, "%s %s's tree is the public side's latest commit already, %s: its record %s, and nothing pushed: %s\n", c.Green("recorded"), merge, short(rep.Public), map[bool]string{true: "would be written", false: "written"}[rep.DryRun], line)
	case Found:
		fmt.Fprintf(w, "%d hit(s) and %d problem(s) in %s (%s): nothing committed or pushed\n", len(rep.Hits), len(rep.Problems), merge, files)
	case WouldPublish:
		fmt.Fprintf(w, "%s %s as %s on %s (%s; workflows %v): %s\n", c.Yellow("would publish"), merge, short(rep.Public), rep.Remote, files, rep.Workflows, line)
	default:
		fmt.Fprintf(w, "%s %s as %s on %s (%s): %s\n", c.Green("published"), merge, c.Bold(short(rep.Public)), rep.Remote, files, line)
	}
	for _, m := range rep.Covered {
		from := c.Dim("("+m.Kind+", from ticket ") + c.Cyan(m.Ticket) + c.Dim(")")
		if m.Why != "" {
			from = c.Dim("("+m.Kind+", the line of "+short(rep.Merge)+": ") + cli.WrittenOut(m.Why) + c.Dim(")")
		}
		fmt.Fprintf(w, "%s  %s  %s  %s\n", c.Dim("covers"), c.Bold(short(m.Merge)), cli.WrittenOut(m.Line), from)
	}
}

func short(id string) string { return id[:min(len(id), 10)] }

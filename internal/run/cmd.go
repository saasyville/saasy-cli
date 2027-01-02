package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/passphrase"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/runner/claudecode"
	"github.com/saasyville/saasy-cli/internal/runner/codex"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// RegisterCommands adds `run`, `spec check`, `pause`, `unpause`, `paused`, and
// `after-hours` to the root. version is saasy's own, for a run's record.
func RegisterCommands(root *cobra.Command, out *cli.Output, version string) {
	spec := &cobra.Command{Use: "spec", Short: "Work with the project's specs"}
	spec.AddCommand(newSpecCheckCmd(out))
	root.AddCommand(newRunCmd(out, version), spec, newPauseCmd(out), newUnpauseCmd(out), newPausedCmd(out), newAfterHoursCmd(out), newRecordsCmd(out))
}

func newRunCmd(out *cli.Output, version string) *cobra.Command {
	var projectName, shadow, pickedFor string
	var quiet, again, unattended bool
	var secretsFD, placeFD int
	cmd := &cobra.Command{
		Use:         "run <ticket>",
		Annotations: map[string]string{cli.OwnSecrets: "read at its start"},
		Short:       "Run one ticket: a Builder session, the gate, and a pull request",
		Long: `Take one ready ticket to an open pull request: check it (preflight), make the
Builder's clone, on a new branch or on the one the ticket has already, run one
headless session in it inside the sandbox, verify what the session committed,
push the branch, run the gate on it, and open the pull request where the
branch has none open. The ticket moves through claimed, in_progress, and
verifying to in_review, and the run's record is written at each step.

A ticket whose branch origin holds at the commit its latest run's record says
is there is continued on that branch, from ready or changes_requested, and the
run says so, naming the commit and the round: the session is given the
round's input after the ticket (the review the ticket's mark names, the gate's
report, or how the last run ended, with what the Chief or the Architect wrote
since). A branch of the ticket anywhere else is refused. The branch keeps the
name of the builder that opened it: a ticket addressed since to another
builder of the same repository goes on there, with the pull request open for
it, under that builder's own model, account, limits, and rounds_before_approval.
A branch opened by a builder of another repository is refused, and so is one
opened by a builder no longer registered, until it is registered on the
repository again.

A ticket's round is 1 for its opening pull request and one more at each
request for changes the daemon's poll acts on. The rounds of a Builder that
start on their own are rounds_before_approval in its table of the charter (2
when left out); a later round waits for the Chief, one round at a time. Every
run that would start a session at such a round, a new run or a round,
however the ticket came to ready or changes_requested, writes the ticket
blocked in place of its claim and starts no session, one of the three writes
a run records before any claim, until ` + "`saasy ticket approve <id>`" + ` approves that
round; a --status ready on a waiting ticket is refused.

Every run that would start a session, a new run, a round, or a retry, is
counted on the ticket as a run of its round under the runs_per_round limit
(three unless the charter or the ticket sets it); a gate-again starts none and
is not counted, and the count starts again when the daemon's poll moves the
ticket to changes_requested on a request for changes and at a person's ready.
At the limit the ticket is written blocked in place of the claim and no
session starts, another of the writes a run records before any claim, its
comment naming the limit, the runs counted, and the branch's commit where
there is one; ` + "`saasy ticket update <id> --status ready`" + ` goes on, continuing the
branch where there is one, --status backlog parks the ticket, or a close ends it.

At ready, a round whose ticket the machine returned there (the daemon's retry,
again from the branch, or a round sent back with nothing committed, each of
which names its run on the ticket as the one that sent it back, where every
person's move names none, whatever the counts; again from the branch after a
first run counts nothing, and is read as the machine's all the same) asks the
code host by its number for the pull request the last run's record names:
open into the base, it is kept; merged, closed, or into another base, a person
settled it during the session the machine ended, so the ticket is written
in_review for the poll to settle, before the approval and the limit and with
no session, the third of the writes a run records before any claim; and where
the host does not answer, it is kept unconfirmed and asked for again after the
gate. After a person's ready the round keeps the pull request the host answers
open for the branch, if any.

Every run asks the code host, after its push and before its gate, for the
pull request open for the ticket's branch. One that is open is told when the
gate fails the commit, and is asked for again after a gate that passed: kept
while it is open into the base at the commit the gate judged; a head at
another commit fails the run, and is told; one the host answers merged,
closed, or into another base is named on the run's record, and the ticket
goes to in_review for the poll to settle. Where none was open, one is opened
after a gate that passed. A push that no gate verdict follows (a blocked end,
a session's failure after its push, the run's time limit or a stop before the
gate or while it waits for a CI lane, no CI lane in time, the gate's own error)
is said on the pull request open for the branch, where there is one.

Until the ticket is claimed, whatever stops the run is a refusal: nothing is
recorded and the ticket stays where it was, ready or changes_requested, but
at a round that waits for the Chief's approval, at the limit on the runs of
its round, and on a settled pull request, whose writes are the three a run
records before any claim. That
covers the ticket's own problems, a paused builder, asked again last before
the claim, another run of the ticket going on this machine, whichever builder
it is of, no repo Builder lane free for a ticket that holds none (a ticket
holds one from its claim until it is merged, closed, or parked, and a
repository has max_builder_lanes_per_repo of them, 1 when left out of the
charter), the repository's checkout moved
by another run on this machine past the wait for it, a base branch that
cannot be fetched, dependencies that cannot be prefetched, and instructions
of the session's past the size they may be. It covers the project's own rules
too, where those in force on this machine are not known: the studio's last
commit holds some and this machine keeps no commit it synced the studio at,
those of the commit it keeps cannot be read, or saasy refuses the studio's git
folder; the refusal says which, and what mends it. After the claim a run
ends in_review; blocked, when its session ended on the work's own account
with its commits pushed; back at the status its claim took the ticket from,
for a round whose session the vendor or an interrupt cut short with nothing
committed; or failed, with the stage and the reason in the run's record and
in a comment on the ticket, the builder's clone kept until its next run. A
run started by hand is never retried; return the ticket with
` + "`saasy ticket update <id> --status ready`" + `, which also sets its count of the
daemon's retries back to 0.

A run is bounded by the run_timeout limit, two hours unless the charter or
the ticket sets it, counted from the command's start: past it the stage under
way is stopped, as an interrupt stops it, and the run ends failed. It must be
above the timeout and check_timeout limits together, or the run is refused.

The gate's commands take a CI lane, of which the machine has as many as
max_ci_lanes_per_machine in the [daemon] table of its config names, 1 when left
out: so the gates of two runs never run their commands at once on a machine
unless you say so, with ` + "`saasy lanes set`" + `. A gate that finds no lane free waits its turn, a shadow's
after every other run's, and says how many wait before it and whose hold the
lanes. Its wait is none of the run's own time, and the run's record says from
when to when it was. Once the ci_wait_timeout limit has passed, twelve hours
unless the charter or the ticket sets it, and the next look finds no lane either,
the run ends failed at its gate, its commands not run, and a gate-again judges
the same commit: the daemon's by itself for as long as the ticket has retries
left, or yours after a run by hand.

The fail-to-pass check of merged tests, which saasy serve makes after hours, takes
every CI lane for each piece of its work, however many there are, and starts one
only where no gate goes or waits, of any project. A gate that comes while a piece
goes waits for that piece and says so, the gate of a run you start too, though the
check holds back nothing else of that run.

Once a gate has a lane, its commands have a time limit of their own, by how
many they are and check_timeout, which the run says as they start. A gate that
the change alone fails before any command takes no lane; one whose commands
still run after that, as after a hit of the leak scan or a contract schema that
breaks its consumers, takes one as any other.

The run takes its secrets from the environment it is started in, each by
name, then from the credentials folder, and takes each out of its own
environment at once. A run the daemon starts takes them from a pipe the
daemon hands it instead (--secrets-fd), never from its environment, with the
credentials folder's key where serve opened it. It wants a Claude builder's
account's secret where the account's kind names one, and is refused naming
the account and the secret when it is missing; and for each host of the
machine's hosts table what that host's mode needs, and is refused, naming
the host, the mode, and the variable, when one is missing:

` + SecretsHelp + `

` + HostsHelp + `

Each of the run's secrets that is set is taken out of every line said and
every record written, and the branch and the pull request's text are searched
for it, in every form the scan knows, before the push. On github.com in token mode
saasy sends that token to GitHub's API itself, in the header of its own
requests; no host CLI is run and no login stored on the machine is used. In
app mode the token minted for the run is held as its secrets are. The
machine's proxy variables (HTTPS_PROXY, NO_PROXY, and the rest) are
honoured. The Builder's repository is fetched and pushed over HTTPS, at
https://<host>/<owner>/<repo>.git as the remote names them, with the
credential of the moment in a header that is on no command line and in no
file; no SSH key, credential helper, or git login of yours is used for it.

Before the claim the run asks the host whether it holds a rule that keeps the
run's identity from merging into the base branch without a person's approval.
Held, the run says so once.
Not held or not confirmed is the weaker mode: the run warns, naming the host,
the mode, and what was read, and says so in the ticket's comment and the pull
request; started by the daemon, it is refused unless the Builder's entry in
the charter says unattended_in_weaker_mode = true.

While the session and the gate run, each tool call of the session and each
check of the gate is said in a line on standard error, with the run's secrets
taken out; --quiet says the stages only.

A run starts the vendor CLI, the sandbox runtime, and the interpreter the
runtime runs under from the files ` + "`saasy pin set`" + ` pinned, and is refused when
there is no pin or a pinned file has changed (saasy pin shows both).

With --gate-again, no session is started: the commit that the failed ticket's
last run verified is judged by the gate again, pushed, and its pull request
opened. It is for a run that failed at the gate, the push, or the pull request
for a reason outside the commit: a limit you have since raised with
` + "`saasy ticket update <id> --limit`" + `, a test allowance since given, a check that
timed out, a push or a pull request that did not go through. It also takes up
a run cut off after its commit was verified: killed while verifying, or failed
at collect just after. And it takes up a blocked ticket whose last run ended
` + CapEnds() + `,
with its commit verified and pushed: your word that the commit goes to the gate
as it stands, which the daemon never gives; a person's ready continues the
branch with a new session instead. So too where a round on such a run's commit
committed nothing and failed at collect, with or without rounds sent back,
rounds that committed nothing, or an approved wait for the Chief between them:
that run's commit is taken up, verified again from origin, where each such
round's clone, if it is still there, holds nothing past it. It is a run of its
own, with its own record, and it needs the same secrets and the same account:
the branch is searched for the account's key its session held, where it held
one, before it is pushed. A ticket addressed since to another builder than the
one whose run that was is refused, naming both ways on: the ticket addressed
back to that builder, whose commit is then judged as it stands; or a person's
ready, which has a new session of the new builder's go on with the branch where
origin holds it, and start anew where it does not.

With --unattended, the form the daemon starts, the claim is pushed expecting
the records at origin where the last pull left them, and a push that loses,
because another machine claimed first, undoes the claim and refuses the run;
the output is --quiet's, and one line "run <id>" on standard output once the
ticket is claimed. With --gate-again too, the claim is the move of the failed
or blocked ticket, or of one whose run was killed while verifying, to
verifying. The daemon names the builder it picked the
ticket for (--picked-for), whose account and holds it weighed, and a run that
reads its ticket addressed to another by then is refused before its claim, with
nothing written, for the daemon to judge the ticket afresh at its next tick.
An unattended run goes on when what reads its output has gone, a daemon that
was killed: what it says from then on is dropped.

With --shadow <builder>, the form the daemon starts once a ticket marked to be
shadowed has its real run's claim in the records, that Builder builds the
ticket beside the real run: under locks of its own and in its own clone, its
first run made at the first real run's recorded base under that run's
limits, and a later run on its own branch shadow/<builder>/<ticket> where its
last run left that at origin, else from that base again, under the ticket's
limits as they stand; through the same gate, its bridge's filings kept in its
record and none on the board; its branch is pushed before its gate, as a
real run's is, every push expecting the branch's last pushed commit. Its
session is given the rules its first real run was, saasy's default ones as the
charter had them then and the project's at the studio's commit that run's
record names, whatever has been synced since; where the record names none, it
is given those a run starting now is. It claims nothing, opens no pull
request, and moves nothing of the ticket; its record, attempt shadow, ends
done, failed, or blocked, and is judged and continued as a real run's is,
counted on the shadow's own records
(` + "`saasy ticket continue-shadow`" + ` continues one that waits); one owed and refused
before it started, past the shadow's own refusals (its ticket's preflight,
its Builder paused or without its place or model, an older pinned Codex), for
a cause that does not free by itself, writes its record blocked in its place,
saying why, and the shadow waits to be continued;
once the ticket's real pull request has merged or is closed, no run of it
starts, its first among them. With --gate-again too, a verified commit of the
shadow's is judged again with no session, as a real run's gate-again judges
one, pushed where origin does not hold it already and no pull request opened,
its record a shadow's that continues the shadow's last run, the ticket
untouched; one that cannot start or take its run up, for a cause that does not
free by itself, writes its record blocked in its place, saying why, and the
shadow waits to be continued again.

A run refused for what frees with no change of its ticket exits 75, and the
daemon picks its ticket again once it has: another run of the ticket going on
this machine, or one of its builder's that an older saasy started; another run
on its repository; a sign-in or a removal of its account; a pause of its
builder, whether it was there at the start or came before the claim; for a run
with --unattended, a pause of its project; a lock of the run's that it cannot
make, open, write, or look at; and, for a shadow, a record that cannot be
looked for before its first write.

Every run holds a machine Builder lane until its process ends, and ` + "`saasy serve`" + `
starts none while max_builder_lanes_per_machine of them are held (the [daemon]
table of the machine's config, where ` + "`saasy lanes set`" + ` changes it). A run that a
person starts takes one too, and is never refused for how many are held; it is
refused, exit 75, where the machine Builder lanes cannot be looked at, or its own
cannot be made or written.
` + "`saasy lanes`" + ` shows who holds each repo and each machine Builder lane, and which
gates have a CI lane or wait for one.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// The run's bound is counted from here.
			started := time.Now()
			if unattended {
				// Its standard output and standard error are the daemon's
				// pipes. A run outlives the daemon that started it, so that a
				// daemon started after one that was killed finds it going and
				// adopts it: once the daemon is gone, what the run says there
				// is dropped, and the run goes on to its end.
				cli.KeepOnBrokenPipe()
			}
			root, err := config.Root()
			if err != nil {
				return err
			}
			p := config.Paths{Root: root}
			// Before anything is started, which would hold the place on after
			// the run.
			var place *lanes.Place
			if cmd.Flags().Changed(lanes.PlaceFlag) {
				if place, err = lanes.HandedPlace(p, placeFD); err != nil {
					return refusal(placeRefused(err))
				}
				placeToTheEnd.Store(place)
			}
			// First, so that nothing started below inherits them: from the
			// pipe the daemon hands a run it starts (secretpipe.go), or from
			// the environment of a run started by hand; then the accounts'
			// secrets the config names, which starts nothing.
			piped := cmd.Flags().Changed(SecretsFlag)
			secrets, key, sources, err := secretsAtStart(piped, secretsFD)
			if err != nil {
				return err
			}
			// Read at the run's end, when secrets holds what is added to it
			// below too.
			out.Redact = func(text string) string { return secrets.Redact(text) }
			cfg, err := config.Read(p)
			if err != nil {
				return err
			}
			if err := accountsAtStart(piped, &secrets, &sources, cfg.AccountSecrets()); err != nil {
				return err
			}
			// The credentials folder's refusals, before anything is started,
			// then the secrets it holds, the third place.
			folder, err := fromMachine(cmd.Context(), p, cfg, &secrets, sources, unattended, key)
			if err != nil {
				return err
			}
			SaySources(sources)
			// A Builder runs the tools that were pinned, and no others.
			if cfg.Pin == nil {
				return fmt.Errorf("this machine has no pin, so no Builder run starts on it: a run starts the vendor CLI, the sandbox runtime, and its interpreter from files that were pinned after the real-CLI tests passed on them. `saasy pin` shows what is installed; `saasy pin set` pins it")
			}
			name, proj, err := config.ProjectFor(cfg, projectName)
			if err != nil {
				return err
			}
			// The charter, brought up to date with its origin and read once:
			// the run's Builder, which of saasy's default rules are turned
			// off, and the names its session may address are all this one
			// commit's, but that a shadow's default rules are by its real
			// run's. The project's own rules are the studio's, which the run
			// reads apart. A charter that could not be fetched, has diverged,
			// holds uncommitted changes, or holds a commit origin lacks
			// refuses the run here, before anything is looked up or claimed.
			ch, err := charter.At(p, name, proj).OpenForRun(cmd.Context())
			if err != nil {
				return err
			}
			svc, err := ticket.NewService(cmd.Context(), out, p, proj, ch)
			if err != nil {
				return err
			}
			defer svc.Index.Close()
			pinned := *cfg.Pin
			driver := &Driver{
				Paths: p, Config: cfg, Project: name, Charter: ch, Service: svc, Secrets: secrets, Credentials: folder,
				Launcher: &claudecode.Launcher{Binary: pinned.Claude.Path, Version: pinned.Claude.Version, Sandbox: pinned.Runtime.Path, Node: pinned.Node.Path},
				Gate:     pinnedGate(pinned),
				Host:     CodeHost(version), Versions: ToolVersions(version),
				Pin: &pinned, VerifyPin: func(pinned config.Pin) error { return pin.Verify(p, pinned) },
				Say:     func(format string, args ...any) { fmt.Fprintf(out.Stderr, out.Color.Dim(format)+"\n", args...) },
				Warn:    out.Warnf,
				Quiet:   quietRun(quiet, unattended),
				Started: started, PickedFor: pickedFor, Place: place,
			}
			defer func() { placeToTheEnd.Store(driver.Place) }()
			// A Codex Builder's run: the pinned Codex, its account's key
			// handed to the run's broker alone.
			l := &codex.Launcher{Sandbox: pinned.Runtime.Path, Node: pinned.Node.Path, RuntimeVersion: pinned.Runtime.Version, Prices: cfg.Prices}
			if pinned.Codex != nil {
				l.Codex, l.Version = pinned.Codex.Path, pinned.Codex.Version
			}
			driver.Codex = l
			if unattended {
				driver.Unattended = true
				driver.Announce = func(runID string) { fmt.Fprintf(out.Stdout, "run %s\n", runID) }
			}
			res, runErr := startRun(driver, cmd.Context(), args[0], again, shadow)
			if res.Status == "" {
				// Refused: there is no run to report.
				return runErr
			}
			if err := emitResult(out, res, secrets.Redact); err != nil {
				return err
			}
			return runErr
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	cmd.Flags().BoolVar(&quiet, "quiet", false, "say the run's stages only, not each action of the session and each check of the gate")
	cmd.Flags().BoolVar(&again, "gate-again", false, "start no session: judge the commit the failed ticket's last run verified, or that of a run that ended blocked "+CapEnds()+", its ticket's last or the one a round that committed nothing continued, push it, and open its pull request; with --shadow, a commit of the ticket's shadow's, no pull request opened")
	cmd.Flags().BoolVar(&unattended, "unattended", false, "the daemon's form: the claim is a claim once pushed, the output is --quiet's plus the run ID line")
	cmd.Flags().StringVar(&shadow, "shadow", "", "run the ticket's shadow as this Builder, the one its shadow mark names: its first run from its real run's base under that run's limits, a later one continuing its own branch where its last run left it at origin, else anew from that base, under the ticket's limits, through the same gate, its branch pushed as shadow/<builder>/<ticket>, no pull request opened and nothing of the ticket moved")
	cmd.Flags().IntVar(&secretsFD, SecretsFlag, -1, "the daemon's form: the descriptor of the pipe the run's secrets come on, read once at start")
	cmd.Flags().IntVar(&placeFD, lanes.PlaceFlag, -1, "the daemon's form: the descriptor of the machine Builder lane it took for the run, held until the run's process ends")
	cmd.Flags().StringVar(&pickedFor, PickedForFlag, "", "the daemon's form: the builder it picked the ticket for; the run is refused before its claim, nothing written, where the ticket is addressed to another by then")
	return cmd
}

// quietRun is whether a run says its stages alone (Driver.Quiet): with
// --quiet, and with --unattended, the daemon's form.
func quietRun(quiet, unattended bool) bool { return quiet || unattended }

// startRun is the command's start of its run (Driver.Start), which a test of
// what the command prints around a run's result puts a stand-in in place of.
var startRun = (*Driver).Start

// Start starts on ticket ref the run the command's flags name (form), and a
// run refused before there was a run to report, a Result with no status,
// ends with the command's error for it (refusal). The command calls it, and
// so does the daemon's proof of a real run and its shadow, which stands in
// for the command over the same Driver (asDriver).
func (d *Driver) Start(ctx context.Context, ref string, again bool, shadow string) (Result, error) {
	start, err := d.form(again, shadow)
	if err != nil {
		return Result{}, err
	}
	res, err := start(ctx, ref)
	if res.Status == "" {
		return res, refusal(err)
	}
	return res, err
}

// runForm is a run the command's flags start (formOf).
type runForm string

// The runs the command starts: a session run, a real run's gate judged again,
// a session run of a ticket's shadow, and a shadow's gate judged again.
const (
	formSession         runForm = "session"
	formGateAgain       runForm = "gate-again"
	formShadow          runForm = "shadow"
	formShadowGateAgain runForm = "shadow-gate-again"
)

// formOf is the run the command's flags name: the session run, the gate
// judged again (--gate-again), the ticket's shadow as Builder shadow
// (--shadow), or the shadow's gate judged again (both).
func formOf(again bool, shadow string) runForm {
	switch {
	case again && shadow != "":
		return formShadowGateAgain
	case again:
		return formGateAgain
	case shadow != "":
		return formShadow
	}
	return formSession
}

// form is the run the command's flags start (formOf).
func (d *Driver) form(again bool, shadow string) (func(context.Context, string) (Result, error), error) {
	switch formOf(again, shadow) {
	case formShadowGateAgain:
		return func(ctx context.Context, ref string) (Result, error) { return d.ShadowGateAgain(ctx, ref, shadow) }, nil
	case formGateAgain:
		return d.GateAgain, nil
	case formShadow:
		return func(ctx context.Context, ref string) (Result, error) { return d.Shadow(ctx, ref, shadow) }, nil
	case formSession:
	}
	return d.Run, nil
}

// refusal is the command's error for a run refused before there was a run
// to report: err, or for one refused for what frees by itself (freesItself),
// an exit of BusyExit, after which the daemon picks the ticket again and
// holds nothing for it.
func refusal(err error) error {
	if freesItself(err) {
		// Every other such refusal has its own code, so the general one is only
		// ever a locked account's.
		return cli.ExitWith(BusyExit, CodeAccountLoginChanging, err)
	}
	return err
}

// secretsAtStart reads the run's secrets before anything else: from the
// pipe of descriptor fd where the daemon named one (SecretsFromPipe), every
// variable of them taken out of the environment all the same, whatever it
// held; else from the environment, as a run started by hand reads them.
func secretsAtStart(piped bool, fd int) (Secrets, *credentials.Key, []Source, error) {
	if piped {
		s, key, sources, err := SecretsFromPipe(fd)
		if err == nil {
			err = scrubEnv()
		}
		return s, key, sources, err
	}
	sources := SecretSources()
	s, err := SecretsFromEnv()
	return s, nil, sources, err
}

// accountsAtStart reads the secrets of the accounts names, the machine's
// config's, once it is read and before anything is started: a run started by
// hand from its environment (AccountsFromEnv), and one the daemon started,
// which has its login from the pipe, takes their variables out all the same.
func accountsAtStart(piped bool, s *Secrets, sources *[]Source, names []string) error {
	if piped {
		return ScrubAccounts(names)
	}
	return s.AccountsFromEnv(names, sources)
}

// opener is how a run asks for the credentials folder's passphrase
// (passphrase.Opener); a test stands in for it.
var opener = passphrase.Opener

// fromMachine is a run's read of the credentials folder (FromMachine): a
// sealed secret it takes is asked for at the terminal, but by a run the
// daemon started (unattended), which asks nothing: its secrets came on its
// pipe, with the folder's key where serve opened it, which a sealed secret
// is read with. It returns the folder, with that key.
func fromMachine(ctx context.Context, p config.Paths, cfg *config.Config, secrets *Secrets, sources []Source, unattended bool, key *credentials.Key) (credentials.Folder, error) {
	o := Opener{Key: key}
	if !unattended {
		o.Open = opener()
	}
	return secrets.FromMachine(ctx, p, cfg, sources, o)
}

// emitResult prints a run's ending through out, as JSON or for a person
// (printResult). The fields read from a record, the run it continues, the
// commit, and the branch, are made printable and then redacted before either
// renderer has them, in oneLine's order (body.go): a well-formed record holds
// no secret of the run's, and one a person edited reaches neither raw.
func emitResult(out *cli.Output, res Result, redact func(string) string) error {
	res.Continues, res.ContinuedCommit, res.Branch = redact(printable(res.Continues)), redact(printable(res.ContinuedCommit)), redact(printable(res.Branch))
	// A clone the run keeps is the session's: the notice says so.
	if res.Clone != "" {
		res.CloneNote = vcs.KeptNotice
	}
	return out.Emit(res, func(w io.Writer) { printResult(w, out.Color, res, redact) })
}

// printResult is a run's ending for a person. A failed run's reason is in the
// error that follows it. What a record said, the run a round continued and
// its commit, is made printable, then has the run's secrets taken out
// (redact), and only then cut.
func printResult(w io.Writer, c cli.Palette, res Result, redact func(string) string) {
	field := func(label, value string) {
		if value != "" {
			fmt.Fprintf(w, "  %s %s\n", c.Dim(fmt.Sprintf("%-8s", label)), value)
		}
	}
	status := c.Red(res.Status)
	if res.Status == ticket.StatusInReview || res.Status == ticket.StatusBlocked {
		status = c.Yellow(res.Status)
	}
	fmt.Fprintf(w, "%s  %s\n", c.Bold(res.Ticket), status)
	field("pr", res.PRURL)
	if res.Failure != nil {
		field("stage", res.Failure.Stage)
	}
	field("run", res.RunID)
	field("branch", res.Branch)
	run, at := redact(printable(res.Continues)), shortCommit(redact(printable(res.ContinuedCommit)))
	// A round is told by its attempt, never by its round, which every claim
	// names, nor by the run it continues, which a gate-again names too. A
	// shadow's write in place of a run that started nothing has no round of
	// the ticket's, and judged nothing.
	switch {
	case res.Held != nil, res.GateAgain:
	case res.Waits && res.Attempt == ticket.AttemptRound:
		field("round", fmt.Sprintf("%d, waiting for the Chief's approval, after run %s at %s", res.Round, run, at))
	case res.Waits:
		field("round", fmt.Sprintf("%d, waiting for the Chief's approval", res.Round))
	case res.Settled:
		field("round", fmt.Sprintf("%d: the pull request was settled on the code host after run %s at %s", res.Round, run, at))
	case res.AtLimit && res.Attempt == ticket.AttemptRound:
		field("round", fmt.Sprintf("%d: its runs reached their limit after run %s at %s", res.Round, run, at))
	case res.AtLimit:
		field("round", fmt.Sprintf("%d: its runs reached their limit", res.Round))
	case res.Attempt == ticket.AttemptRound:
		field("round", fmt.Sprintf("%d, continuing run %s at %s", res.Round, run, at))
	case res.Round > 0:
		field("round", fmt.Sprint(res.Round))
	}
	switch {
	case res.Held != nil:
		field("session", "none of its own: the shadow's run started nothing, and the shadow waits to be continued")
	case res.Waits:
		field("session", "none of its own: the ticket's round waits for the Chief's approval")
	case res.AtLimit:
		field("session", "none of its own: the ticket's round is at its runs' limit")
	case res.Settled:
		field("session", "none of its own: a person settled the pull request during the session the machine ended")
	case res.GateAgain:
		field("session", "none of its own: it judged again the commit of run "+run)
	default:
		field("session", fmt.Sprintf("%d turns, %s, %d refused call(s)", res.Turns, costSaid(res.CostUSD, res.CostEquivalent), res.Denials))
	}
	field("files", res.RunDir)
	field("clone", res.Clone)
	field("", res.CloneNote)
}

// project loads the config, picks the project a command acts on, and opens
// its charter at the commit the clone is on: nothing is fetched, and changes
// nobody committed are said in one warning.
func project(ctx context.Context, out *cli.Output, name string) (config.Paths, config.Project, *charter.Charter, error) {
	root, err := config.Root()
	if err != nil {
		return config.Paths{}, config.Project{}, nil, err
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		return p, config.Project{}, nil, err
	}
	name, proj, err := config.ProjectFor(cfg, name)
	if err != nil {
		return p, proj, nil, err
	}
	ch, err := charter.At(p, name, proj).Open(ctx)
	if err != nil {
		return p, proj, nil, err
	}
	if warning := ch.Warning(); warning != "" {
		out.Warnf("%s", warning)
	}
	return p, proj, ch, nil
}

// checkReport is what `spec check` prints: of a living spec, each statement
// it read too.
type checkReport struct {
	Spec       string          `json:"spec,omitempty"`
	Ticket     string          `json:"ticket,omitempty"`
	Inputs     []Row           `json:"inputs,omitempty"`
	Statements []SpecStatement `json:"statements,omitempty"`
	Problems   []Problem       `json:"problems"`
}

// SpecStatement is a statement of a living spec as `spec check --json`
// reports it: its ID, its line, and its fingerprint
// (studioindex.Fingerprint), which a ticket's spec change gives after a
// Changed or Removed item's ID.
type SpecStatement struct {
	ID          string `json:"id"`
	Line        int    `json:"line"`
	Fingerprint string `json:"fingerprint"`
}

func newSpecCheckCmd(out *cli.Output) *cobra.Command {
	var projectName, ticketRef string
	cmd := &cobra.Command{
		Use:   "check [spec]",
		Short: "Check a spec, or a ticket and its spec, the way a run does before it claims",
		Long: `Check a spec against what a run requires of it before it claims a ticket
(preflight). A living spec, a file ` + specsDir + `/<name>.md directly in the specs folder
and named by no S-number, is held to the spec template: its front matter
(code, last-number, layer, and keeps-guarantee on a framework spec), the
template's level-two headings each once and in its order, its purpose and its
table of contents before them, and every item under a heading that holds
statements a statement, its ID in bold alone, one paragraph and its examples,
with its Test: lines. With --json, a living spec's report gives each
statement it read under statements, its ID, its line, and its fingerprint,
which a ticket's spec change gives after a Changed or Removed item's ID. An
old spec, an S-file or an S-folder, a file or a folder of the specs folder
named by its S-number, is held to the old template's sections, every row of
its Inputs table resolving to a file and a heading in the studio's
blueprints, and every repo it names a registered builder; a folder there that
no S-number names is no spec, and is refused. Each file whose path a tier
of the size budgets matches is within that tier's lines, the problem naming
the mend for its kind of file: by saasy's own budgets, a living spec and an
S-file are in the living-specs tier, and an S-folder's files match no tier and
are held to no size. Every link to a studio file leads somewhere;
` + config.StudioSpecsIndexFile + `, the index studio sync writes, is no spec. A living spec
is named by its path under ` + blueprintsDir + `/ (` + specsDir + `/<name>.md), its name, or its
code, in any letter case. An old spec is named by its path under
` + blueprintsDir + `/ (` + specsDir + `/<ID>-<name>.md, or the folder of a spec kept as one) or by
its ID alone, the start of that name.

With --ticket, check a ticket instead: that it is a task of a registered
builder; that its body holds the ticket template's sections, each a
level-two heading in any order, Spec change only where a studio living spec
changes, and no level-two heading the template lacks; that it lists at least
one acceptance criterion, a list item under its body's ## Acceptance heading,
which is where the criteria are read; that it has its public line where the
charter's [mirror] publishes its builder's repository, and its track once
the studio's last synced commit holds tracks, or where whether that commit
holds them cannot be read; that its Inputs table's rows
resolve, no cell holding a line break or another character that draws
nothing; that its spec change, where its body holds one, names the living
spec it changes in its spec row and, where that row names a living spec,
holds the change's form against it: one list, HTML comments aside, each item
New and a candidate's ID of the spec's code, or Changed or Removed, an ID the
spec gave, ", was ", and 12 lowercase hex characters, a fingerprint's form,
never compared with the statement's, then its sub-items
Under:, a heading of the spec that holds statements or one beneath it, Text:,
the statement, held as a living spec's is but with no Test: line, and Note:,
each as its word takes them, a spec change under an old spec's row keeping
its free form; and the spec it names, when it names one.

It reads the studio and opens no code repo. It exits 1 when it finds a
problem, and names each.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (len(args) == 1) == (ticketRef != "") {
				return fmt.Errorf("give a spec, or --ticket <id>, and not both")
			}
			p, proj, ch, err := project(cmd.Context(), out, projectName)
			if err != nil {
				return err
			}
			studio, err := ClaimStudio(cmd.Context(), p, proj.StudioRemote, ch)
			if err != nil {
				return err
			}
			report := checkReport{Problems: []Problem{}}
			if ticketRef != "" {
				svc, err := ticket.NewService(cmd.Context(), out, p, proj, ch)
				if err != nil {
					return err
				}
				defer svc.Index.Close()
				if err := svc.Refresh(cmd.Context()); err != nil {
					return err
				}
				entry, err := svc.Get(ticketRef)
				if err != nil {
					return err
				}
				report.Ticket = entry.Ticket.ID
				rows, problems := studio.CheckTicket(entry.Ticket)
				report.Inputs = rows
				report.Problems = append(report.Problems, problems...)
			} else {
				ref, err := studio.FindSpec(args[0])
				if err != nil {
					return err
				}
				report.Spec = ref
				spec, problems := studio.ReadSpec(ref)
				report.Problems = append(report.Problems, problems...)
				if spec != nil {
					for _, st := range spec.Statements {
						report.Statements = append(report.Statements, SpecStatement{ID: st.ID, Line: st.Line, Fingerprint: st.Fingerprint})
					}
				}
			}
			what := "spec " + report.Spec
			if report.Ticket != "" {
				what = "ticket " + report.Ticket
			}
			if err := out.Emit(report, func(w io.Writer) {
				c := out.Color
				if len(report.Problems) == 0 {
					fmt.Fprintf(w, "%s %s passes preflight\n", c.Green("ok"), what)
					return
				}
				for _, problem := range report.Problems {
					fmt.Fprintf(w, "%s %s\n  %s\n", c.Red("problem"), c.Bold(printable(problem.Where)), printable(problem.What))
				}
			}); err != nil {
				return err
			}
			if n := len(report.Problems); n > 0 {
				return fmt.Errorf("%s does not pass preflight: %d problem(s)", what, n)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	cmd.Flags().StringVar(&ticketRef, "ticket", "", "check this ticket, its spec change against the living spec it names, and that spec, instead of a spec")
	return cmd
}

// wakeDaemon wakes the project's daemon on this machine after a pause or an
// unpause; tests replace it.
var wakeDaemon = servelock.Wake

// refuseFromSession refuses the project's pause and its lift when the
// command was started from a session, the session's marker set to any
// value but the empty one, the Architect's among them. It is a
// courtesy, which names a terminal before anything is written: what keeps a
// session from the pause is the floor, which closes the machine's records to
// it, and the daemon's take from the session's own clone, which refuses
// pause.json. The pause holds every daemon of the project. A person sets it
// from a terminal, and the daemon after a failed merge check. Only a person lifts it.
func refuseFromSession(command, project string) error {
	if config.InSession() {
		name := "<name>"
		if project != "" {
			name = charter.ShellWord(project)
		}
		return fmt.Errorf("`saasy %s --project %s` with no builder is refused from the Architect's session or any other (%s is set): the project's pause holds every daemon of the project, and no session sets or lifts it. Run it from a terminal, where %s is not set", command, name, config.EnvSession, config.EnvSession)
	}
	return nil
}

// projectRecords opens the project's records for the project's pause and
// pulls them, as every records command does before it reads or writes. The
// caller closes svc.Index.
func projectRecords(ctx context.Context, out *cli.Output, projectName string) (config.Paths, *ticket.Service, error) {
	p, proj, ch, err := project(ctx, out, projectName)
	if err != nil {
		return p, nil, err
	}
	svc, err := ticket.NewService(ctx, out, p, proj, ch)
	if err != nil {
		return p, nil, err
	}
	if err := svc.Refresh(ctx); err != nil {
		svc.Index.Close()
		return p, nil, err
	}
	return p, svc, nil
}

func newPauseCmd(out *cli.Output) *cobra.Command {
	var projectName, reason string
	cmd := &cobra.Command{
		Use:   "pause [builder]",
		Short: "Hold a builder's runs, or with no builder the runs that daemons start, until it is unpaused",
		Long: `With a builder, write the builder's pause flag on this machine. While it is
there, saasy run refuses to start a run of that builder and claims nothing.
Pause a builder while you work in its repo by hand. A run that has claimed its
ticket is not stopped, and one that is still being set up claims nothing.
saasy unpause <builder> lifts it.

With no builder, pause the whole project on every machine: pause.json is
written at the root of the project's records, committed, and pushed. While it
is there no daemon of the project starts a run, and one that a daemon started
and that has not claimed its ticket yet claims nothing; the runs that have
finish, and no after-hours work of the project starts. A run that you start by
hand goes on under it. --reason is required. A
project that is paused already stays as it was. saasy unpause --project <name>
lifts it.

A person sets the project's pause, from a terminal, and saasy's daemon sets it
too, after a failed merge check. The reason names who merged and how the
merge differs from what saasy was about to ask for, or says the record is
missing. Only a person lifts it. The floor closes the
machine's records to the Architect's session, and the daemon's take from the
session's own clone refuses pause.json, so no session can write the pause or
lift it. Started with SAASY_SESSION set, the command says so and names a
terminal before it writes anything: with no builder, it is refused wherever
SAASY_SESSION is set to any value but the empty one. That is the project's
form alone. A builder's form looks at no SAASY_SESSION, and the floor alone
holds a session from it, closing the pause flags: where the file system
refuses the flag's write, the command says so, naming a terminal for the
Architect's session and the folders' owner and mode for a terminal, the file
system's error after it.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				if err := refuseFromSession("pause", projectName); err != nil {
					return err
				}
				p, svc, err := projectRecords(cmd.Context(), out, projectName)
				if err != nil {
					return err
				}
				defer svc.Index.Close()
				pause, err := svc.Pause(cmd.Context(), reason)
				if err != nil {
					return err
				}
				wakeDaemon(p, svc.Project)
				return out.Emit(pause, func(w io.Writer) {
					fmt.Fprintf(w, "%s project %s. `%s` lifts it\n", out.Color.Yellow("paused"), out.Color.Bold(svc.Project), ticket.UnpauseCommand(svc.Project))
				})
			}
			p, _, ch, err := project(cmd.Context(), out, projectName)
			if err != nil {
				return err
			}
			name, builder := ch.Project, args[0]
			if _, ok := ch.Builders[builder]; !ok {
				return fmt.Errorf("%q is not a registered builder of project %s (%s)", builder, name, names(ch.Builders.Names()))
			}
			pause := Pause{Builder: builder, Reason: reason, By: ticket.Actor(), At: time.Now().UTC()}
			if err := SetPause(p, name, pause); err != nil {
				return flagsClosed(err, "builder "+builder+"'s pause flag could not be written", "pause "+builder, p.Paused(name))
			}
			wakeDaemon(p, name)
			return out.Emit(pause, func(w io.Writer) {
				fmt.Fprintf(w, "%s builder %s; `saasy unpause %s` lifts it\n", out.Color.Yellow("paused"), out.Color.Bold(builder), builder)
			})
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	cmd.Flags().StringVar(&reason, "reason", "", "why, in a line; a refused run shows it, and the project's pause requires it")
	return cmd
}

func newUnpauseCmd(out *cli.Output) *cobra.Command {
	var projectName string
	cmd := &cobra.Command{
		Use:   "unpause [builder]",
		Short: "Lift a builder's pause, or with no builder the project's",
		Long: `With a builder, remove the builder's pause flag on this machine.

With no builder, lift the project's pause on every machine: pause.json is
removed from the project's records, the removal committed and pushed, and the
daemons dispatch again.

Only a person lifts the project's pause, from a terminal, also one that
saasy's daemon set after a failed merge check. Look at main first. The reason
names who merged and how the merge differs from what saasy was about to ask
for, or says the record is missing. The floor closes the
machine's records to the Architect's session, and the daemon's take from the
session's own clone refuses pause.json, so no session can lift the pause or
write it. Started with SAASY_SESSION set, the command says so and names a
terminal before it writes anything: with no builder, it is refused wherever
SAASY_SESSION is set to any value but the empty one. That is the project's
form alone. A builder's form looks at no SAASY_SESSION, and the floor alone
holds a session from it, closing the pause flags: where the file system
refuses the flag's removal, the command says so, naming a terminal for the
Architect's session and the folders' owner and mode for a terminal, the file
system's error after it.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				if err := refuseFromSession("unpause", projectName); err != nil {
					return err
				}
				p, svc, err := projectRecords(cmd.Context(), out, projectName)
				if err != nil {
					return err
				}
				defer svc.Index.Close()
				was, err := svc.Unpause(cmd.Context())
				if err != nil {
					return err
				}
				if was != nil {
					wakeDaemon(p, svc.Project)
				}
				return out.Emit(map[string]any{"project": svc.Project, "was_paused": was != nil}, func(w io.Writer) {
					if was != nil {
						fmt.Fprintf(w, "%s project %s\n", out.Color.Green("unpaused"), out.Color.Bold(svc.Project))
					} else {
						fmt.Fprintf(w, "project %s was not paused\n", out.Color.Bold(svc.Project))
					}
				})
			}
			p, _, ch, err := project(cmd.Context(), out, projectName)
			if err != nil {
				return err
			}
			name, builder := ch.Project, args[0]
			if _, ok := ch.Builders[builder]; !ok {
				return fmt.Errorf("%q is not a registered builder of project %s (%s)", builder, name, names(ch.Builders.Names()))
			}
			was, err := ClearPause(p, name, builder)
			if err != nil {
				return flagsClosed(err, "builder "+builder+"'s pause flag could not be removed", "unpause "+builder, p.Paused(name))
			}
			if was {
				wakeDaemon(p, name)
			}
			return out.Emit(map[string]any{"builder": builder, "was_paused": was}, func(w io.Writer) {
				if was {
					fmt.Fprintf(w, "%s builder %s\n", out.Color.Green("unpaused"), out.Color.Bold(builder))
				} else {
					fmt.Fprintf(w, "builder %s was not paused\n", out.Color.Bold(builder))
				}
			})
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	return cmd
}

// pausedReport is what `saasy paused` prints: the project's pause, when the
// records hold one, and the Builders paused on this machine; or, where the
// file system refused the read of their flags, why they were not read, with
// Builders empty.
type pausedReport struct {
	Project        *ticket.ProjectPause `json:"project"`
	Builders       []Pause              `json:"builders"`
	BuildersUnread string               `json:"builders_unread,omitempty"`
}

func newPausedCmd(out *cli.Output) *cobra.Command {
	var projectName string
	cmd := &cobra.Command{
		Use:   "paused",
		Short: "Show the project's pause and list its builders that are paused on this machine",
		Long: `Show the project's pause first, when its records hold one: who paused it,
from which machine, when, and why. Then list each registered builder of the
project whose pause flag is on this machine: its name, who paused it, when,
and the reason when one was given. A pause file or flag that is there but
cannot be read still pauses, and is listed saying so. It pulls the records,
reads, and changes nothing. To lift the project's pause, run
saasy unpause --project <name>. To lift a builder's pause on this machine,
run saasy unpause <builder>.

Where the file system refuses its read of the pause flags, as the floor
does in the Architect's session, it still shows the project's pause, then
says in one line, in the builders' place, that their flags on this machine
were not read, naming a terminal for the Architect's session and the folders'
owner and mode for a terminal, the file system's error after it; with --json,
in builders_unread. Any other error of that read ends the command with it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, svc, err := projectRecords(cmd.Context(), out, projectName)
			if err != nil {
				return err
			}
			defer svc.Index.Close()
			report := pausedReport{Builders: []Pause{}}
			if report.Project, err = svc.Store.ReadPause(); err != nil {
				return err
			}
			// A refused read is said in place of the flags, as serve status
			// says what it could not read, so the project's pause is still
			// shown.
			builders, err := ListPauses(p, svc.Project, svc.Builders)
			switch {
			case errors.Is(err, fs.ErrPermission):
				report.BuildersUnread = flagsClosed(err, "the builders' pause flags on this machine were not read", "paused", p.Paused(svc.Project)).Error()
			case err != nil:
				return err
			default:
				report.Builders = builders
			}
			return out.Emit(report, func(w io.Writer) {
				if report.Project != nil {
					fmt.Fprintf(w, "%s %s  %s\n", out.Color.Dim("project"), out.Color.Bold(svc.Project), out.Color.Yellow(report.Project.String()))
				}
				if report.BuildersUnread != "" {
					fmt.Fprintf(w, "%s %s\n", out.Color.Yellow("warning:"), cli.WrittenOut(report.BuildersUnread))
					return
				}
				if len(report.Builders) == 0 {
					fmt.Fprintln(w, "no builder is paused")
					return
				}
				width := 0
				for _, pause := range report.Builders {
					width = max(width, len(pause.Builder))
				}
				for _, pause := range report.Builders {
					fmt.Fprintf(w, "%s  %s\n", out.Color.Bold(fmt.Sprintf("%-*s", width, pause.Builder)), out.Color.Yellow(pause.String()))
				}
			})
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	return cmd
}

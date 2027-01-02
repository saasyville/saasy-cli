package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/passphrase"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/servelock"
)

// RegisterCommands adds `serve` and `serve status` to the root, and
// `after-hours status` to the root's group of the after-hours commands, which
// shows the same alone (addAfterHoursStatus). version is saasy's own, written
// into the lease.
func RegisterCommands(root *cobra.Command, out *cli.Output, version string) {
	serve := newServeCmd(out, version)
	serve.AddCommand(newStatusCmd(out))
	root.AddCommand(serve)
	addAfterHoursStatus(root, out)
}

func newServeCmd(out *cli.Output, version string) *cobra.Command {
	var projectName string
	var take bool
	cmd := &cobra.Command{
		Use: "serve",
		// The one command that reads the reviewer App's key's variables, which
		// every other command's start takes out unread; `credentials list`
		// reads the credentials folder's copy alone, to name where it is.
		Annotations: map[string]string{cli.OwnSecrets: "read at its start", cli.ReviewerKey: "read at its start"},
		Short:       "Run the project's daemon: hold its lease and start its runs",
		Long: `Run in the foreground until stopped. The daemon takes the project's lease at
the records remote, one per project across every machine, renews it every ten
minutes for thirty, and releases it when it is stopped with Ctrl-C or SIGTERM.
A second machine's daemon refuses while the lease is held, naming the holder,
and takes the lease once the first has stopped. A lease that has run out with
its holder unreachable is taken only with --take: a holder that has only lost
its network is still running its children. It is started from a terminal:
it is refused wherever SAASY_SESSION is set to any value but the empty one,
before it reads a secret or moves anything.

Every minute, and at once when a saasy ticket command or saasy pause or
unpause on this machine has written, it pulls the records, reads the charter
at its origin's commit, and starts a run for each task at ready or at
changes_requested whose dependencies are done, that holds a repo Builder lane
or for which one is free, and whose builder is registered and not paused here, while a machine Builder
lane is free. A repository's tasks wait in one queue, whichever builder each
is for: those that hold a repo Builder lane first, then the urgent, then by
priority, then the oldest. A task that cannot start holds up none behind it.

max_builder_lanes_per_repo, in each builder's table of the charter, is how many
repo Builder lanes a repository has, 1 where it is left out, and the most this
saasy takes. A task takes one at its claim and holds it, whatever its status
and however many runs it has, until its pull request is merged or the task is
closed or parked, and until a run of it that still goes then has ended. So with
one lane the next task starts once the last has landed.

max_builder_lanes_per_machine, in the [daemon] table of the config, is how many
runs may go at once on this machine, 2 by default: the runs of all its projects
together, gate-agains and shadows among them. Each run holds a machine Builder
lane, a lock in run-places in the config root, from its start until its process
ends, and a daemon takes one right before it starts a run, and starts none while
that many are held. A run that a person starts takes one too, and is never
refused for their number. ` + "`saasy lanes set`" + ` changes the number, which is read
again each minute, with no restart: a higher one lets waiting tasks start, and a
lower one stops no run that goes.
Machine Builder lanes that cannot be looked at or taken stop every start of the
daemon until they can be, and the log says why. ` + "`saasy lanes`" + ` shows who holds
each repo and each machine Builder lane, each repository's queue, and which gates
have a CI lane or wait for one.

max_ci_lanes_per_machine, in the same table, is how many gates may run their
commands at once on this machine, 1 by default, of all its projects and of the
runs a person starts too. A run whose gate finds no CI lane free waits in one
queue for the machine, a shadow's after every other run's, and keeps its machine
Builder lane while it waits. The wait is none of the run's own time, here or on
another machine. Once the ci_wait_timeout limit has passed, twelve hours by
default, and the next look finds no lane either, the run ends failed at its gate,
and the gate is judged again by itself, within the ticket's retries.
` + "`saasy lanes set`" + ` changes this number too. A waiting run reads it again at each
look, every few seconds but while it tries to bring the wait's start to the
records at origin, with no restart; a lower one stops no gate that goes. The
fail-to-pass check of merged tests, below, takes every CI lane for each piece of
its work, however many there are: it starts one only where no gate goes or waits,
of any project, and a gate that comes while a piece goes waits for that piece.

A run is a child
` + "`saasy run <ticket> --unattended`" + ` in a process group of its own, started
from the program file this daemon started from: after a make install, no run
starts until the daemon is restarted. A run that is refused before it claims, or
that could not be started, is tried again by itself: its next start waits a
minute, and twice as long at each refusal in a row, up to 15 minutes. So does a
shadow's. The ticket says why, once while the reason stands, and other tickets
start meanwhile. A change of the ticket, but for the daemon's own comment, the
charter at another commit, or a saasy studio sync that changes the commit this
machine reads the project's rules at ends the wait, and the next minute's look
tries at once. A run that is refused for another run, a full repo Builder lane, a
pause, or a sign-in or a removal of its account waits for no more than that: its
ticket is picked again once that has ended, and is told nothing. Nor is it told
of a run, a gate-again's and a shadow's too, that could not make, write, or look
at one of its own locks or a machine Builder lane, or could not look for a
shadow's record, whose next start waits as after any other refusal. A charter
with uncommitted changes,
or one that has diverged from or is ahead of its origin, holds every run. A run
whose code host does not hold the rule that keeps the run's identity from
merging into the base branch without a person's approval, the weaker mode, is
refused so unless the Builder's entry in the charter says
unattended_in_weaker_mode = true.

Every Builder names its account, which this machine's config maps in
[accounts.<server>.<name>] to a login among the accounts of the server its
harness reaches; a Builder whose account this config lacks on that server,
or whose secret is not here, is not picked, said once with what to write. A
Codex Builder on an openai account of kind subscription, Sign in with
ChatGPT (saasy login chatgpt), runs on the ChatGPT plan only while its
sign-in is recorded and readable, its tokens kept, plan usage granted, and
its consent to background use given, else it is not picked, said once with
which and how to mend it; its run is handed no key, its broker reading the
account's latest access token from the credentials folder.

It renews each such sign-in at OpenAI's token endpoint, one renewal at a
time per account under the account's lock in the credentials folder's
chatgpt/, passing over an account a sign-in or a removal holds: 15 minutes
before its access token's expiry while a run uses the account or the pick
is about to start one, and 7 days after its last sign-in or renewal
otherwise, so that a sign-in serving no run does not lapse. The pick starts
no run on an account whose access token expires within 15 minutes and could
not be renewed. A run whose broker found the account's access token stale,
whether a 401 with no newer token within the broker's wait of two and a
half minutes, another 401 on the newer token, or a sign-in the broker
cannot read, holds nothing: its ticket goes again, and the sign-in is
renewed at once, whether due or not and past a failure's wait. A renewal
OpenAI answers invalid_grant holds the account's Builders
until a sign-in after it is recorded, and nothing else holds them so but a
403 at a run's broker; any other failure is said and tried again after the
trouble hold's growing wait. With the folder sealed and closed nothing is
renewed, and the account's Builders are not picked, said. A run started by
hand is no run of the daemon's, and no renewal is made for it.

A run's end holds its
server or its account, by what its record says, an account by its server and
its name, so that two accounts of one name on two servers never share a
hold: the server's passing trouble (an overload, a stream cut short, an
error answer, a rate limit) holds the server from two minutes, doubling to
thirty; a usage window the account spent holds the account until its reset
and a minute; a refused api_key account, its key refused or, for Codex, its
quota spent, until saasy serve is started again, since its secret is read
only here, said as an error naming the account and the secret; a Sign in
with ChatGPT account whose sign-in OpenAI refused, invalid_grant on a
renewal or a 403 at a run's broker, until a sign-in after it is recorded;
and a ChatGPT plan at its usage limit until the model answers a tiny test
request on it, completed or cut short, sent on the account's access token,
renewed first where it is about to expire, every hour for a day from the
hold's start, then every six hours to a week, then not again until a
sign-in after the hold's start or saasy serve is started again, never by
an API key in its place. A Builder whose server or account is held is not
picked and its gate-again not started, while every other is; each hold's
start and lift is said once, and saasy serve status prints those in force.
A Codex run's end is read from its broker's record: the server is held only
for a session it ended, and a session that reached a result is an answer,
whatever Codex retried past on the way.

A Builder may have several runs going at once here, each on a ticket of its
own. A task's turn asks, in this order: whether it holds a repo Builder lane or
one is free; whether a run of the ticket goes here already; whether it waits
after a refused start; whether the charter registers the Builder; the
Builder's pause flag; whether a run that an older saasy started goes for it;
the account's holds; the Builder's readiness; the holds again; and the
server's passing trouble with the holds, right before the launch. So
a held account is said by its hold, and its token is not renewed by the
pick; the first pick after the hold lifts renews it, waiting up to a minute.
A pause that cannot be looked at counts as there, and a start waits for a run
that cannot be looked for as it does for one that goes; the log says why.
A gate-again owed is written on its ticket, and is the daemon's of the machine
that holds the run it judges, a daemon started again among them, while that run
is the ticket's latest and the ticket is failed. It starts before any task of
the queue. It asks first whether its ticket is still addressed to the Builder
whose run it judges, whatever holds the starts back, and whether the charter
registers the Builder; then the rest in the same order. A shadow
neither waits for a repo Builder lane nor holds one. It asks first whether the
charter registers its Builder, the pause flag, a run of it that goes here
already, the wait after a refused start, and a run of an older saasy; then its
batch, its ticket's own entry
and its Builder's, and the shadow rule; then whether another shadow began on
its account in the same minute's look, since both would go by one reading of
its usage; then the holds, the readiness, and the holds again; and its share of
the usage and the holds once more, right before its start. Each takes a machine
Builder lane last, after every other wait, and asks nothing while none is
free. Once one finds none, nothing more is started that minute.

A Builder's first ticket in the queue, an owed gate-again, or an owed shadow
passed over because
the Builder cannot start on this machine, its account is held, or the
charter does not register it or refuses a shadow's mark or entry, has its
ticket told why, in one comment by saasy carrying no run: the machine, the
Builder and its account, what stops it in plain words, and the command that
mends it or how the hold lifts, never a path, a secret's name, or a
vendor's message, which this command's log and saasy serve status say. It is
said once while the reason stands, and again only once the ticket was
started, left the queue, the gate-agains owed, and the shadows owed, or was
judged without it, and once more by a daemon started again; a shadow's
waits while its real run goes on another machine. One such comment is
written a tick, after every start, on the ticket as the pick judged it, at
origin under the records lock: its pull, commit, and push within a minute,
its settling and undo within ninety seconds, and the whole inside the lock's
two-minute wait. One that did not land, or whose write reached its bound
before its push, is undone, and its ticket judged again at a later tick,
said then only where its reason still stands; one whose landing cannot be
found out is undone and counted as said; and one that cannot undo itself
stays in the records here, counted as said, and the log says so.
A ticket whose run or shadow was refused before it began, or could not be
started, is told so in such a comment too, in the run's own words, its error and
then how to mend it, with secrets, the login of an address, and this machine's
folders taken out. All refusals with one code are one reason,
and so are all that have none. It is said again once a start got past the
refusal, once another took its place, or after a change that ended the wait.
A gate-again dropped for an unregistered Builder, or since its ticket is
addressed to another Builder than the one whose run it judges, and one refused
before it took its ticket up or that could not be started, is owed no more,
and the same write says on the ticket why, and what to run. A run is told the
Builder
it was picked for, and one whose ticket is another's by the time it reads it
is refused before its claim, for the next pick to take it for that one.
A wait for a pause, a fail-to-pass check going on this machine, a full repo
Builder lane, a run of the ticket going here already, a run of an older saasy,
a lock that cannot be looked at, no machine Builder lane free, a dependency
not done, a batch full or not begun, another shadow that began on the account,
a shadow's share of the usage, a sign-in or a removal going or its lock held,
a renewal not answered or still going, or a server's passing trouble, and a
problem of the whole project, are said on no ticket; serve
status says the Builders passed over, each ticket whose start was refused, and
the project's problems.

While a piece of the fail-to-pass check's work goes on this machine, which
tests merged tickets again and fills the machine for minutes, no daemon here
starts a run, a gate-again, or a shadow, whatever project the check is of.
It goes by the check's lock, fail-to-pass.lock in the config root, looked at
each tick after the project's pause and again right before each start; all
else the tick does goes on, a run a person starts is not held back, though its
gate waits for the piece as any other does, and serve status says what is waited
for. A piece of that work still going five minutes past its time, whatever
project it is of, is sent the stop signal, and is killed five minutes later; one
whose process cannot be confirmed is left alone, and the log says how to find it.

The daemon starts such work itself where the project's charter lists it in an
[[after_hours]] table: in the machine's after hours, which the config's
[after_hours] table gives as start and end by this machine's own clock, the
hours and its time zone read again each tick, and not in their last half hour.
A person who does not want to wait for them asks for the night's work now
(saasy after-hours start): the time then counts as inside the hours until
nothing is left, until that night's hours end, until after hours are paused,
or until the charter lists no such work, and the log says which. It starts
one piece at a time, as a tick's last step, in a process of its own that is
no run and gets no secret, only while no run of the project goes on this
machine and no gate of any project runs its commands here or waits for a CI
lane, and leaves a whole tick after each. While one goes, no run of the project
starts. Nothing starts while the project or the machine's after hours are paused
(saasy after-hours pause, for one night with --tonight). Where a piece could do
nothing, the log says why and the next waits ten minutes, twice as long each
time that comes again in the night. Stopping the daemon stops the piece with it,
and what it did not finish is done again.

What the check found in this project the daemon tells: in a comment on each
merged ticket that had something to judge, one that could not be judged among
them, in a note to the architect where they may have something to mend, and
in one where the test of the machine itself did not pass. It writes one of
these a tick at most, after every start, at any hour
and while the project is paused, where the records were pulled and no piece of
the check's work goes on. A write that fails is tried again at a later tick,
after those not tried yet.

Every tick, before the pick, and while the project is paused or a hold
stands too, it reads the hosts table from the config again and asks the host
about each pull request a run opened whose ticket is in
review or has changes requested, or holds a repo Builder lane at failed,
ready, or blocked, each at most once in five minutes: a merge
moves the ticket to done, a close without merging to failed, but not one that a
person made ready, both once no run of the ticket goes here, and a review
that requests changes moves a ticket in review to changes_requested when the
host confirms its author holds write or more on the repository, the author is
not the run's own login, and the Builder's entry in the charter names the
author among its reviewers when it names any; or when it is saasy's reviewer
App's post of the ticket's request, by the bot the charter's [reviewer] names
by login and user ID, whose last line names the request the ticket's
review_post records, whatever the host and the reviewers say, the run's own
login still never acted on. That move starts the ticket's
next round, its rounds raised by one, round 1 being its opening pull
request; a round past the Builder's rounds_before_approval (2 by default, in
its table of the charter) waits for the Chief, the ticket written blocked in
that move and watched for a merge or a close, until saasy ticket approve or a
close, and every other run of the ticket goes on inside its round. Every
claim of a round that waits is held the same way. Every other review is passed
over; the ticket's last_review moves to each review read up to and including
the one acted on, and not at all while the ticket waits at
changes_requested, so the round answers the review it marks; nothing of a
review's text is written anywhere. A host the config gained whose secret
was not set when the daemon started is skipped until it is restarted with the
variable set.

On the same answer of an open pull request, after its reviews are judged,
it posts the request for changes the Architect filed on the ticket (saasy
ticket request-changes) as saasy's reviewer App, once, with no person's look:
only while the ticket is in review, neither the project nor its Builder
paused, in round 1 or 2 and the request's own, on the commit the request was
written on as the pull request's head, where the charter's [reviewer] names
the App's bot and sets unseen_requests = true, the host names a reviewer App
whose key it holds and whose bot is the charter's, the repository is private,
the App's installation holds no contents write, and the body holds none of
its secrets, no credential by a form its scan knows, and at most 20,000
characters. Else it posts nothing and says on the ticket, once until the
reason changes, what the request waits for. It records the post before it
sends and the review after; a post cut short between the two is looked for
among the pull request's reviews read whole, and, where they cannot be read
whole, left to a person, never posted twice.

On an answer that moved no ticket, and on which it posted no such request, it
asks the person whose approval counts for their review, where the Architect
has said that the pull request is ready to merge (saasy ticket
ready-to-merge): the approver of the charter's [merge_queue], once for each
time it is said, and again where the charter names another. It asks only while
the ticket is in review, neither the project nor its Builder paused, in the
round it was said in, on the commit it was said of as both the latest run's
verified commit, which its gate passed, and the pull request's head, with no
request for changes on that commit still to be posted or that it was said
without, on a host whose identity is app in the config. It then says on the
ticket whom it asked, and keeps the pull request's title as it stood, with no
secret in it; else the ticket says, once until the kind of the reason
changes, why nobody is asked. A host that refuses the ask, gives no answer, or
answers with no time that it can read is asked again at the next ask of the
pull request. Said in the log alone are a
pull request or reviews it cannot read or judge, a review under a minute old,
and a request for changes it has just posted, since the next ask looks again.

Once that person has approved the pull request, it merges it: a squash of its
head under the title it had when they were asked, or the ticket ID if the
ask kept no title. The message names the ticket and its Builder. Their last review that
approves or asks for changes must approve the commit that the Architect said
it of, after they were asked by the host's clock, and not be dismissed, and no
review may have come that it has not judged. All
that the ask goes by must still hold, with no run of the ticket going here,
and the pull request be no draft and into main, on which the host holds a rule
that asks for an approval. And main must stand at the commit that the gate
judged the work against, since it cannot bring several pull requests up to
date in order yet. What the Architect's session wrote must have been taken
into the records too. Else the ticket says, once until the kind of the reason
changes, why nothing is merged, but not that the approval has not come, nor
what the next ask looks at again.

It writes what it is about to merge on the ticket first, and pushes that.
Where the records' origin does not take it, or cannot be reached, or holds
something that stops the merge, such as a pause, nothing is merged. After
the push it checks the records and this machine again. It reads
main once more right before it asks the host for the merge. Where the host
refuses, or gives no answer, the pull request is looked at again at its next
ask.

It checks a merge that is its own before the ticket is done: the merged commit
has one parent, main as it was written down, and the files of the head. Where
it does not, it pauses the project with the reason, or leaves a pause that is
there, and the ticket says what did not match, whose pause it is, and how it is
lifted. Where it wrote on the ticket what it was about to merge, a merge by any
bot, or by nobody that the host names, gets the same check. A person may
merge a pull request by hand at any time, and that is never checked.

It pulls the records before that check. A missing record for its own
merge pauses the project only once origin has answered. While a failed
check still needs a pause, or a missing record cannot be confirmed,
this daemon requests no approvals, merges nothing and starts no work.
It retries a failed pause each tick. See saasy serve status for the reason.

It takes the secrets a run takes, by name, from its environment, and one the
environment lacks from the credentials folder's secrets/<NAME>, and is
refused at start, naming the host, the mode, and the variable, when a host of
the machine's hosts table lacks what its mode needs:

` + run.SecretsHelp + `

` + run.HostsHelp + `

Where the machine's credentials folder is sealed (saasy credentials encrypt),
it asks for the folder's passphrase at its start on the terminal, three tries
and then it ends, nothing started, and holds the key it opens. With no
terminal it starts with the folder closed and says so: a secret only the
sealed folder holds is then not found, until it is started again on a
terminal. A host's refuses the start, as a missing one does, and an account's
keeps the account's Builders' tickets from being picked, each refusal saying
that the folder holds it sealed and is closed. It holds the folder's lock,
shared, for as long as it runs, so that saasy credentials encrypt and
decrypt are refused meanwhile.

For each host in app mode it asks GitHub at start who the App is, with a
token the App's key signs, and does not start, naming the host, when GitHub
does not take the key, or when the host's table names an App saasy cannot
ask about (no client ID, a host other than github.com), which no wait mends,
and on nothing else: when GitHub is not reached,
answers with a server error, or does not answer in time, the daemon starts,
says so as a warning in the host's line, and every run asks GitHub again
before its claim. It says at start, per host, "host <name>: <kind>,
<mode>", and nothing of any secret; in app mode the mode is followed by the
App's client ID, which is not one, that its key was read and taken by
GitHub, and the App's bot, or "its key read; GitHub not reached at start:"
and why.

For each github host whose table names reviewer_app_client_id, saasy's
reviewer App, it asks GitHub at start, with a token the reviewer's key signs,
who the App is and what it is registered with, and does not start, naming
the host and the App, when GitHub does not take the key, when the host's
table names an App saasy cannot ask about, or when the App holds Contents at
any level but read, or at one saasy cannot read: with Contents write its
approval could count toward a merge, so take Contents off on the App's
settings page. A permission beyond Pull requests and Metadata,
GitHub's answer naming none, and GitHub not reached are each a warning in
the reviewer's line, "host <name>: reviewer App <client ID>", which names
the App's bot and its user ID, as the charter's [reviewer] names them. With
no key of the reviewer held, the App is unused, said as a warning. Its key is
the daemon's alone: it reaches no child, on the pipe or in the environment.

It hands each child the secrets it holds but the reviewer's, the App's key
by its value whichever way it came, and the credentials folder's key where it
opened it, on a pipe the child inherits and reads once at its start, never
in the child's environment, which holds none of the secrets' variables; a
pipe it cannot write starts no child, and it says so. Each child reads the
hosts table again at its start; each run sends GitHub's API the
credential of its host's mode itself, GH_TOKEN in token mode and a token
minted for its repository alone in app mode, and no host CLI is run by the
daemon or its runs. It logs JSON lines
to the daemon log under the config root, reopened on SIGHUP, and the same in
text here when this is a terminal; what each run says is in the log under its
ticket, with every secret the daemon holds taken out. On Ctrl-C or SIGTERM it stops its runs by
their process groups, waits for each to record its failure and return its
ticket, kills what is left after twenty-two minutes, releases the lease, and
exits. A second Ctrl-C kills the runs and their sessions at once, leaving
each run's clone, with the commits it holds that origin does not, spared for
a person, and exits without releasing the lease, which then runs out by
itself.

Started after a daemon of the project was killed on this machine, it takes up
the runs that one left going, each found by its own lock: a run a
daemon started is adopted once its process is confirmed, and is held to its
bound, stopped with the others, and judged at its end; a run started by hand,
or one whose process is not confirmed, is left alone, and its ticket waits
until its lock frees. The lock
file that a killed run left is removed. A ticket a run of this machine left
claimed, in progress, or verifying with no process going is failed, once what
is left of the run's session is stopped (its process group, after the group's
command lines are found to name the run), and is tried again as a failed run
of the daemon's is. On every tick, a ticket whose run started more than its
run_timeout and thirty minutes ago, its waits for a CI lane left out, on any
machine, is failed.

At its start it moves the machine's config from its old place, config.toml
under the config root, into its own folder, config/, once every project's
workspace closes that folder, and says so; with a workspace not yet written
so, it starts on the old place and says to run ` + "`saasy charter sync`" + `, the one
other command that moves it. Once the file is in its folder, a file whose
accounts table is in the shape before this one, [accounts.<name>] with its
server, is written again as [accounts.<server>.<name>], every account
keeping its name, kind, and secret, and it says so; every
command reads either shape until then.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// The daemon is the Chief's: a session's shell may not start one,
			// its marker the Architect's value or another that is not empty,
			// and the serve lock on the floor refuses it anyway.
			if config.InSession() {
				return fmt.Errorf("saasy serve is not started from the Architect's session or any other (%s is set); start it from a terminal, where %s is not set", config.EnvSession, config.EnvSession)
			}
			// First, so that nothing started below inherits them: the
			// reviewer App's key before the rest, whose read takes its
			// variables out with every other of run.EnvNames.
			reviewerKey, reviewerFrom, err := run.ReviewerFromEnv()
			if err != nil {
				return err
			}
			sources := run.SecretSources()
			secrets, err := run.SecretsFromEnv()
			if err != nil {
				return err
			}
			secrets.GitHubReviewerKey, sources = reviewerKey, append(sources, reviewerFrom)
			root, err := config.Root()
			if err != nil {
				return err
			}
			p := config.Paths{Root: root}
			// The config into its own folder, and its accounts table into its
			// new shape: a daemon still running an older binary keeps its file
			// until it is restarted, which is here, and a workspace whose floor
			// does not close the folder yet keeps it where it is.
			if said, err := config.Move(p, policy.ClosesConfigDir); err != nil {
				return err
			} else if said != "" {
				fmt.Fprintln(out.Stderr, said)
			}
			cfg, err := config.Read(p)
			if err != nil {
				return err
			}
			// The secrets of the accounts the config names, each by its name,
			// before anything is started.
			if err := secrets.AccountsFromEnv(cfg.AccountSecrets(), &sources); err != nil {
				return err
			}
			// The credentials folder's refusals, before anything is started,
			// its key opened where it is sealed, then the secrets it holds,
			// the third place.
			folder, closed, release, err := credentialsAtStart(cmd.Context(), p, cfg, &secrets, sources)
			if err != nil {
				return err
			}
			defer release()
			// What each host of the machine's table needs, before anything
			// is taken.
			hosts := cfg.CodeHosts()
			if err := secrets.Check(hosts); err != nil {
				return err
			}
			if cfg.Pin == nil {
				return fmt.Errorf("this machine has no pin, so no daemon starts on it: a run starts the vendor CLI, the sandbox runtime, and its interpreter from files that were pinned after the real-CLI tests passed on them. `saasy pin` shows what is installed; `saasy pin set` pins it")
			}
			name, proj, err := config.ProjectFor(cfg, projectName)
			if err != nil {
				return err
			}
			level, err := config.ParseLogLevel(cfg.LogLevel)
			if err != nil {
				return err
			}
			logFile, err := openLogFile(p.DaemonLog())
			if err != nil {
				return err
			}
			defer logFile.Close()
			handlers := []slog.Handler{slog.NewJSONHandler(logFile, &slog.HandlerOptions{Level: level})}
			if isTerminal(out.Stderr) {
				handlers = append(handlers, cli.NewLogHandler(out.Stderr, level))
			}
			log := slog.New(newScrubHandler(secrets.Redact, handlers...))
			// Every package's diagnostics go to the daemon's log while it
			// serves, the secrets' sources first.
			slog.SetDefault(log)
			run.SaySources(sources)
			if closed != "" {
				log.Warn(closed)
			}

			// A hang-up reopens the log instead of stopping the daemon, which
			// may run headless, under a terminal multiplexer: the shared
			// handling of main, which takes a hang-up for an interrupt, is
			// undone for it here. The first
			// interrupt or SIGTERM ends ctx and the daemon stops cleanly; a
			// second exits at once.
			signal.Reset(syscall.SIGHUP)
			hup := make(chan os.Signal, 1)
			signal.Notify(hup, syscall.SIGHUP)
			stop := make(chan os.Signal, 2)
			signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
			// The wake: a command on this machine that wrote the records
			// (servelock.Wake). A signal taken while a tick runs is one
			// more tick after it; several are one.
			woken := make(chan os.Signal, 1)
			signal.Notify(woken, servelock.WakeSignal)
			wake := make(chan struct{}, 1)
			go coalesce(woken, wake)
			defer signal.Stop(hup)
			defer signal.Stop(stop)
			defer signal.Stop(woken)
			children := NewChildren()
			go handleSignals(hup, stop, logFile.Reopen, children.KillAll, os.Exit, log)

			pinned := *cfg.Pin
			err = startServe(cmd.Context(), Options{
				Paths: p, Project: name, Proj: proj, Take: take, Version: version,
				VerifyPin: func() error { return pin.Verify(p, pinned) },
				Secrets:   secrets, Credentials: folder, Hosts: hosts, AskApp: run.AskApp(version, secrets), HostFor: run.HostFor(version, secrets),
				AskReviewer: run.AskReviewer(version, secrets), ReviewerFor: run.ReviewerFor(version, secrets),
				Cap: cfg.Daemon.Cap(), CILanes: cfg.Daemon.CILanes(), AfterHours: cfg.Hours(), Children: children, Wake: wake,
				Log: log,
			})
			if err != nil {
				// Printed by main outside the scrubber: scrubbed here.
				return errors.New(secrets.Redact(err.Error()))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	cmd.Flags().BoolVar(&take, "take", false, "take over a lease that has run out though another machine holds it")
	return cmd
}

// startServe is the daemon serve starts once its checks have passed (Serve);
// a test stands in for it.
var startServe = Serve

// coalesce hands each wake signal on to wake, which holds one: a signal taken
// while a tick runs is one more tick after it, and several are one. It ends
// when woken is closed.
func coalesce(woken <-chan os.Signal, wake chan<- struct{}) {
	for range woken {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// openKey is how serve opens the credentials folder's key on its terminal
// (passphrase.Opener), nil with none; a test stands in for it.
var openKey = passphrase.Opener

// credentialsAtStart is serve's read of the credentials folder: the folder's
// lock taken shared, held until release is called as serve ends, so that
// encryption is not turned on or off while it runs; the start's refusals,
// the folder's key opened at the start where it is sealed and there is a
// terminal (openKey, which gives passphrase.Tries tries and then ends the
// start with its error, nothing started), and the secrets it holds. With no
// terminal the folder is left closed, and closed is the line the log says
// once it is set: a sealed secret it alone holds is then not found. Where a
// host needs it, Check refuses the start for it as for a missing one, naming
// the folder; where an account names it, the start goes on and the pick
// passes over that account's Builders, naming the folder too. A folder not
// there at the start holds no lock: one made later is held by none.
func credentialsAtStart(ctx context.Context, p config.Paths, cfg *config.Config, secrets *run.Secrets, sources []run.Source) (folder credentials.Folder, closed string, release func(), err error) {
	held, release, err := credentials.For(p, cfg).Share(ctx)
	if err != nil {
		return folder, "", nil, err
	}
	folder, err = secrets.FromMachine(ctx, p, cfg, sources, run.Opener{Open: openKey(), AtStart: true})
	if err == nil && folder.Key == nil {
		var sealing credentials.Sealing
		if sealing, err = held.Sealing(); err == nil && sealing == credentials.Sealed {
			closed = fmt.Sprintf("the credentials folder %s is sealed, and closed, since saasy serve was started with no terminal to ask its passphrase at: a secret it alone holds is not found until saasy serve is started again on a terminal, and a Builder whose account names one is not picked", cli.WrittenOut(folder.Dir))
		}
	}
	if err != nil {
		release()
		return folder, "", nil, err
	}
	return folder, closed, release, nil
}

// handleSignals is the daemon's signal loop: a hang-up reopens the log; the
// first stop is logged and left to the context the command runs under,
// which main ends on the same signal; a second stop kills the children at
// once through kill and exits through exit, without releasing the lease.
func handleSignals(hup, stop <-chan os.Signal, reopen func() error, kill func(), exit func(int), log *slog.Logger) {
	stopping := false
	for {
		select {
		case <-hup:
			if err := reopen(); err != nil {
				log.Error("the daemon log could not be reopened", "error", err.Error())
			} else {
				log.Info("log reopened")
			}
		case sig := <-stop:
			if !stopping {
				stopping = true
				log.Info("stop asked; stopping the runs, then releasing the lease", "signal", sig.String())
				continue
			}
			log.Error("a second stop; the runs are killed and the daemon exits at once without releasing the lease, which runs out by itself", "signal", sig.String())
			kill()
			exit(130)
			return
		}
	}
}

// isTerminal reports whether w is a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func newStatusCmd(out *cli.Output) *cobra.Command {
	var projectName string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Say who holds the project's lease, since when, and until when",
		Long: `Read the project's lease at the records remote, from any machine: whether it
is held, by which machine and process, since when, and until when, and
whether it has run out on this machine's clock. It fetches the lease's ref
into this machine's clone of the records, and changes nothing else. A records
repo with no remote has its lease here. Where the remote cannot be reached or
the lease fetched, as from the Architect's session, it warns and says the
lease as this machine's records last fetched it. Where a daemon of this
machine holds the lease and runs wait here for a fail-to-pass check, it says
of which project, what the check is doing, on which ticket, since when, and
until when at the latest, and that this is past where it is, or that the
check's lock names nobody and how to find what holds it, with the lock's
path; and one warning where that lock cannot be looked at, as from a
session. The runs of the project wait for a piece of its own after-hours work
from its start, before it holds that lock: it says that piece's night, its
process, and since when, and that it is still being set up, or, where the lock
does not tell, that this is not known. While after-hours work is paused on
this machine (saasy after-hours pause), it says who paused it, when, and why,
and until when where the pause has an end. While a person's request to begin
the project's after-hours work now stands on this machine (saasy after-hours
start), it says who asked, when, and until when it stands. saasy after-hours
status says the rest of that work: what the last night did, which tickets
still wait, and what holds the next piece back. Then it says the holds that
this machine's daemon of the project wrote: each in force, with its server,
account, kind, and until when, a refused login naming the sign-in that
lifts it, and a ChatGPT plan's limit with OpenAI's message, its next test
request, and when the tries end, while that daemon holds the lease; otherwise
the last it wrote, with the time, since a clean stop writes none; or one
line saying why they could not be read. Right after the
holds, each Builder that daemon passes over because it cannot start on this
machine, its account is held, or the charter does not register it or
refuses a shadow's mark or entry, with its account, the kind, since when,
the tickets it waits on, and the reason with its mend, which each of those
tickets is told in a comment, a mend that names a ticket said for each
ticket; so too each ticket whose run or shadow was refused before it began, on
a line of its own, with the refusal's code, or refused_start where it has none,
the words of its comment, and that it is tried again by itself;
and each problem of the whole project while it stands (the program
file changed, the records not brought up to date or read, a charter that
holds dispatch, the Architect's records not taken, an unresolved merge
check), since when, when it was
last found, and why. In the Architect's session, to which the file that the
daemon writes these to is closed, they come from the status note that the
daemon keeps in this machine's records and never pushes: each by its kind, in
words that saasy makes from the kind, with the runs going here and whether
runs wait for after-hours work. The note holds no text of an error or of a
server, so the same command in a terminal says more, and a refused start's
ticket is told the run's own words. It says once when the
note was written; and where the daemon that wrote it does not hold the lease
any more, was only starting or was stopping, or has written none for 13
minutes, or the note's time is more than a minute ahead of this machine's
clock, that these are the last it wrote and what goes on since is not known.
Where there is no note, it cannot be read, or it gives the daemon's state alone,
it says so, and that none of these is known; it does not open the file.
Nothing starts, waits, or is held by the note. Then it warns of
each of this machine's anthropic accounts of kind subscription that needs a
sign-in: one whose folder holds no login file, one with no sign-in recorded
or one whose recorded sign-in cannot be read, or one whose last was 25 days
ago or more, naming ` + "`saasy login claude <account>`" + `; then of each Claude
login of the layout before logins/claude/ left directly in logins/ under
saasy's root, a folder holding Claude Code's own files or a file of an
account's times or lock, with how to clear it. Last, one line of each openai
account of kind subscription, its Sign in with ChatGPT as the credentials
folder's chatgpt/<account>.json says it, with no passphrase and never a
value: the ChatGPT account it is signed in as and when, whether plan usage
was granted, the consent to background use and its time, its last renewal
and the next one due, and whether the sign-in lets its Builders run on the
plan in the background, why not and how to mend it where it does not, a
hold or a Builder passed over, above, saying where the daemon does not start
them; or that it is not signed in, naming
` + "`saasy login chatgpt <account>`" + `. Between the holds and the sign-ins' lines
it warns of each registered project whose charter, at the commit its clone here
is on, sets [reviewer] unseen_requests = true, by which the daemon posts the
Architect's requests for changes with no person's look at them.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := config.Root()
			if err != nil {
				return err
			}
			p := config.Paths{Root: root}
			cfg, err := config.Read(p)
			if err != nil {
				return err
			}
			name, proj, err := config.ProjectFor(cfg, projectName)
			if err != nil {
				return err
			}
			st, err := readStatus(cmd.Context(), p, name, proj)
			if err != nil {
				return err
			}
			now := time.Now()
			var full ServeStatus
			if config.ArchitectSession() {
				full = serveStatusByNote(cmd.Context(), st, entries.Records(p, name, proj), p, name, config.Machine(), now)
			} else {
				full = serveStatus(st, p, name, config.Machine(), now)
			}
			full.SignIns = signInsSaid(p, cfg, now)
			full.ChatGPT = chatgptSaid(cmd.Context(), p, cfg)
			full.UnseenRequests = unseenRequests(cmd.Context(), p, cfg)
			return out.Emit(full, func(w io.Writer) {
				printStatus(w, out.Color, st, now)
				printCheckWait(w, out.Color, full.Check, now)
				printOwnPiece(w, out.Color, full)
				printAfterHoursPause(w, out.Color, full.AfterHoursPause)
				printAfterHoursRequest(w, out.Color, full.AfterHoursRequest)
				printDaemonSays(w, out.Color, full)
				for _, said := range full.UnseenRequests {
					fmt.Fprintf(w, "%s %s\n", out.Color.Yellow("warning:"), said)
				}
				for _, said := range full.SignIns {
					fmt.Fprintf(w, "%s %s\n", out.Color.Yellow("warning:"), cli.WrittenOut(said))
				}
				for _, said := range full.ChatGPT {
					fmt.Fprintf(w, "%s %s\n", out.Color.Dim("chatgpt"), cli.WrittenOut(said))
				}
			})
		},
	}
	cmd.Flags().StringVar(&projectName, "project", "", "project name (optional when only one project is registered)")
	return cmd
}

// readStatus opens the project's records as a held repository and reads the
// lease, as last fetched where origin cannot be fetched from.
func readStatus(ctx context.Context, p config.Paths, name string, proj config.Project) (LeaseStatus, error) {
	repo := entries.Records(p, name, proj)
	if err := repo.Guard(ctx); err != nil {
		return LeaseStatus{}, fmt.Errorf("the records of project %s: %w", name, err)
	}
	return ReadLeaseStatusAsFetched(ctx, repo, time.Now())
}

// ServeStatus is what `saasy serve status` says: the lease, and what this
// machine's daemon of the project last wrote of its holds (ReadHolds), the
// time it wrote them, and whether they are in force; or why they could not
// be read, which costs the command nothing.
type ServeStatus struct {
	LeaseStatus
	// Holds are those in force where HoldsInForce; else the last a daemon
	// here wrote, which no daemon holding the lease keeps now. PassedOver
	// are the Builders it passed over because they could not start on its
	// machine, their accounts were held, the charter did not register them
	// or refused a shadow's mark or entry, or a start of theirs was refused
	// (waits.go), and Problems those of
	// the whole project that stood, written with them; each an empty list
	// where none was written, and null in the Architect's session, where
	// StatusNote has them or they are not known.
	Holds          []Hold       `json:"holds"`
	PassedOver     []PassedOver `json:"passed_over"`
	Problems       []Problem    `json:"problems"`
	HoldsInForce   bool         `json:"holds_in_force"`
	HoldsWrittenAt time.Time    `json:"holds_written_at,omitzero"`
	HoldsUnread    string       `json:"holds_unread,omitempty"`
	// StatusNote is what the daemon's status note tells the Architect's session,
	// to which the file of the holds is closed; nil from a terminal.
	StatusNote *StatusNote `json:"status_note,omitempty"`
	// byNote is set where the holds and what is beside them are made from the
	// note, to print: it has no server's words and no time of a last look.
	byNote bool
	// Check is the machine's lock of the fail-to-pass check that runs here wait
	// for, or that could not be looked at; nil where neither is so, or where the
	// lease is no daemon's of this machine (checkWaitOf).
	Check *CheckWait `json:"fail_to_pass_wait,omitempty"`
	// AfterHoursPiece is the piece of after-hours work of the daemon whose holds
	// are in force, from its start to its end: runs wait for it from before it
	// holds that lock. Nil at any other time.
	AfterHoursPiece *AfterHoursOwnPiece `json:"after_hours_piece,omitempty"`
	// AfterHoursPause is the machine's pause for after hours, nil where none
	// stands.
	AfterHoursPause *AfterHoursPause `json:"after_hours_pause,omitempty"`
	// AfterHoursRequest is a person's request to begin the project's
	// after-hours work now, nil where none stands.
	AfterHoursRequest *AfterHoursRequest `json:"after_hours_request,omitempty"`
	// SignIns are the warnings of this machine's subscription accounts that
	// need a sign-in, and of the Claude logins of the layout before
	// logins/claude/ (signInsSaid).
	SignIns []string `json:"sign_ins"`
	// ChatGPT is one line of each openai subscription account's Sign in with
	// ChatGPT (chatgptSaid).
	ChatGPT []string `json:"chatgpt_sign_ins"`
	// UnseenRequests are the warnings of each project whose charter sets
	// [reviewer] unseen_requests (unseenRequests).
	UnseenRequests []string `json:"unseen_requests"`
}

// unseenRequests is the warning of each registered project whose charter,
// at the commit its clone on this machine is on, read with no fetch, sets
// [reviewer] unseen_requests (charter.Reviewer.Warning): the opt-in by which
// the daemon posts the Architect's requests unseen is named wherever its
// state is shown. A charter that cannot be read here names nothing: its own
// commands say why. Each is read quiet, so that serve status says nothing
// else of it, its roster's warnings among them.
func unseenRequests(ctx context.Context, p config.Paths, cfg *config.Config) []string {
	said := []string{}
	for _, name := range cfg.ProjectNames() {
		if ch, err := charter.At(p, name, cfg.Projects[name]).Quiet().Open(ctx); err == nil {
			if warning := ch.Reviewer.Warning(name); warning != "" {
				said = append(said, warning)
			}
		}
	}
	return said
}

// chatgptSaid is one line of each openai subscription account of the
// config, its Sign in with ChatGPT as its one reader judges it in the
// credentials folder (credentials.Folder.MayRunInBackground), with no
// passphrase and never a value, its last renewal and the next one due among
// it (credentials.ChatGPTState.Said); or, from the Architect's session, to
// which the credentials folder is closed, one line saying none is looked at
// there.
func chatgptSaid(ctx context.Context, p config.Paths, cfg *config.Config) []string {
	said := []string{}
	openai := cfg.Accounts[config.ServerOpenAI]
	for _, name := range slices.Sorted(maps.Keys(openai)) {
		switch {
		case openai[name].Kind != config.AccountSubscription:
		case config.ArchitectSession():
			return []string{"whether an openai subscription account is signed in with ChatGPT is not looked at from the Architect's session, to which the credentials folder is closed; `saasy credentials list` in your own terminal says"}
		default:
			key := config.AccountKey{Server: config.ServerOpenAI, Name: name}
			said = append(said, "account "+key.String()+": "+credentials.For(p, cfg).MayRunInBackground(ctx, name).Said(name))
		}
	}
	return said
}

// signInsSaid are serve status's warnings of each subscription account of
// the config, among its anthropic accounts, that needs a sign-in at now
// (credentials.LookAtSignIn), then of each Claude login of the layout before
// logins/claude/ left in the logins folder (credentials.OldLoginWarnings); or,
// from the Architect's session, to which the logins folder is closed, none,
// or one line saying that no subscription account is looked at there.
func signInsSaid(p config.Paths, cfg *config.Config, now time.Time) []string {
	said := []string{}
	anthropic := cfg.Accounts[config.ServerAnthropic]
	for _, name := range slices.Sorted(maps.Keys(anthropic)) {
		switch {
		case anthropic[name].Kind != config.AccountSubscription:
		case config.ArchitectSession():
			return []string{"whether a subscription account needs a sign-in is not looked at from the Architect's session, to which the logins folder is closed; `saasy credentials list` in your own terminal says"}
		default:
			if warning := credentials.LookAtSignIn(p, name, now).Warning; warning != "" {
				said = append(said, warning)
			}
		}
	}
	if config.ArchitectSession() {
		return said
	}
	return append(said, credentials.OldLoginWarnings(p)...)
}

// serveStatus is the lease st with the holds the project's daemon here last
// wrote: in force only while the daemon that wrote them, of this machine and
// process, holds the lease unexpired; a file that cannot be read said with its
// reason; and beside them the fail-to-pass check that runs here wait for, by its lock,
// the machine's pause for after hours, and a person's request for that work.
func serveStatus(st LeaseStatus, p config.Paths, project, machine string, now time.Time) ServeStatus {
	full := statusBesideHolds(st, p, project, machine, now)
	full.Holds, full.PassedOver, full.Problems = []Hold{}, []PassedOver{}, []Problem{}
	written, err := ReadHolds(p, project)
	if err != nil {
		full.HoldsUnread = err.Error()
		return full
	}
	full.HoldsWrittenAt, full.PassedOver, full.Problems = written.At, written.PassedOver, written.Problems
	if st.heldBy(machine, written.PID) {
		full.Holds, full.HoldsInForce = written.InForce(now), true
		if p := written.AfterHours.goes(); p != nil {
			// With no wait for the check, its lock is free.
			var holder *run.FailToPassHolder
			if full.Check != nil {
				holder = full.Check.Holder
			}
			full.AfterHoursPiece = &AfterHoursOwnPiece{*p, stageOf(full.Check == nil || holder != nil, holder, p.Process)}
		}
		return full
	}
	full.Holds = written.Holds
	return full
}

// statusBesideHolds is serveStatus with nothing of what the daemon wrote of its
// holds.
func statusBesideHolds(st LeaseStatus, p config.Paths, project, machine string, now time.Time) ServeStatus {
	return ServeStatus{
		LeaseStatus: st, Check: checkWaitOf(st, p, machine),
		AfterHoursPause: afterHoursPauseOf(p, now), AfterHoursRequest: afterHoursRequestOf(p, project, now),
	}
}

// AfterHoursOwnPiece is a daemon's own piece of after-hours work, with how far
// it has come.
type AfterHoursOwnPiece struct {
	AfterHoursPiece
	Stage AfterHoursStage `json:"stage"`
}

// printOwnPiece is the daemon's own piece of after-hours work for a person,
// where the check's lock does not name it already.
func printOwnPiece(w io.Writer, c cli.Palette, st ServeStatus) {
	p := st.AfterHoursPiece
	if p == nil || p.Stage == StageAtWork {
		return
	}
	stage := "which is being set up"
	if p.Stage == StageNotKnown {
		stage = "and whether it is still being set up is not known"
	}
	fmt.Fprintf(w, "%s the project's runs wait for its own piece of after-hours work of the night of %s, %s: process %d, since %s\n", c.Yellow("waiting"), cli.WrittenOut(p.Night), stage, p.Process, p.Since.UTC().Format(time.RFC3339))
}

// printHolds is the holds for a person: each in force with its server, its
// account and kind, and until when, a subscription account's refused login
// until a sign-in after its refusal, naming its server's own command, a
// plan's limit since its start with its next try, when the tries end, and
// OpenAI's message, and a hold with no end, a refused account's among them,
// until serve is started again, since the holds are the daemon's memory
// alone; or the last a stopped daemon here wrote, with that time; or one line
// saying why they could not be read.
func printHolds(w io.Writer, c cli.Palette, st ServeStatus) {
	if st.HoldsUnread != "" {
		fmt.Fprintf(w, "%s the holds this machine's daemon wrote could not be read: %s\n", c.Yellow("warning:"), cli.WrittenOut(st.HoldsUnread))
		return
	}
	mark := c.Yellow("held")
	if !st.HoldsInForce && len(st.Holds) > 0 {
		if !st.byNote {
			fmt.Fprintf(w, "%s the holds a daemon here last wrote, at %s; no daemon of this machine's holds them now:\n", c.Dim("stopped"), st.HoldsWrittenAt.UTC().Format(time.RFC3339))
		}
		mark = c.Dim("was held")
	}
	for _, h := range st.Holds {
		on := "server " + c.Bold(h.Server)
		if h.Account != "" && h.Account[0] != '@' {
			on += ", account " + c.Bold(h.Account)
		}
		until := "until saasy serve is started again"
		login := "claude"
		if h.Server == config.ServerOpenAI {
			login = "chatgpt"
		}
		switch {
		case st.byNote && !slices.Contains(holdKinds, h.Kind):
			until = timesOf(h)
		case h.Kind == HoldRefusedLogin:
			until = "until a sign-in after " + h.RefusedAt.UTC().Format(time.RFC3339) + " (`saasy login " + login + " " + h.Account + "`)"
		case h.Kind == HoldPlanLimit:
			next := "the tries ended " + h.TriesEnd.UTC().Format(time.RFC3339) + ", none more until a person acts"
			if !h.Until.IsZero() {
				next = "its next test request " + h.Until.UTC().Format(time.RFC3339) + ", the tries ending " + h.TriesEnd.UTC().Format(time.RFC3339)
			}
			if !st.byNote {
				next += fmt.Sprintf("; OpenAI said %q", h.Message)
			}
			until = fmt.Sprintf("since %s, %s; a test request the model answers, a sign-in after its start (`saasy login chatgpt %s`), or saasy serve started again lifts it", h.Since.UTC().Format(time.RFC3339), next, h.Account)
		case !h.Until.IsZero():
			until = "until " + h.Until.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(w, "%s %s: %s, %s (%s)\n", mark, on, h.Kind, until, cli.WrittenOut(h.Reason))
	}
	printPassedOver(w, c, st)
}

// printPassedOver is, right after the holds, each Builder the daemon passes
// over because it cannot start on its machine, its account is held, the
// charter does not register it or refuses a shadow's mark or entry, or a start of
// its was refused and waits, with its
// account, the kind, since when, the tickets it waits on, and the reason's
// words with its mend; then each problem of the whole project that stands,
// since when, when it was last found, and why. A stopped daemon's are marked
// as the holds are; a clean stop writes none.
func printPassedOver(w io.Writer, c cli.Palette, st ServeStatus) {
	passed, problem := c.Yellow("passed over"), c.Red("problem")
	if !st.HoldsInForce {
		passed, problem = c.Dim("was passed over"), c.Dim("was a problem")
	}
	for _, p := range st.PassedOver {
		on := "builder " + c.Bold(cli.WrittenOut(p.Builder))
		if st.byNote && p.Builder == "" {
			on = entries.SayNoBuilder
		}
		if p.Account != "" {
			on += ", account " + c.Bold(p.Account)
		}
		tickets := make([]string, 0, len(p.Tickets))
		for _, id := range p.Tickets {
			tickets = append(tickets, c.Cyan(id))
		}
		fmt.Fprintf(w, "%s %s: %s, since %s, waiting %s (%s)\n", passed, on, p.Kind, p.Since.UTC().Format(time.RFC3339), strings.Join(tickets, ", "), cli.WrittenOut(p.Reason))
	}
	for _, p := range st.Problems {
		found := ", last found " + p.Found.UTC().Format(time.RFC3339)
		if st.byNote {
			found = ""
		}
		why := ""
		if p.Why != "" {
			why = ": " + cli.WrittenOut(p.Why)
		}
		fmt.Fprintf(w, "%s %s, since %s%s: %s%s\n", problem, p.Kind, p.Since.UTC().Format(time.RFC3339), found, p.Said, why)
	}
}

// printStatus is the lease for a person, the warning's text, git's among it,
// written out.
func printStatus(w io.Writer, c cli.Palette, st LeaseStatus, now time.Time) {
	if st.FetchWarning != "" {
		fmt.Fprintf(w, "%s %s\n", c.Yellow("warning:"), cli.WrittenOut(st.FetchWarning))
	}
	switch {
	case st.Unknown:
		fmt.Fprintf(w, "%s this clone holds no lease, and origin could not be read\n", c.Yellow("unknown"))
	case !st.Held:
		fmt.Fprintf(w, "%s nobody holds the lease\n", c.Green("free"))
	case st.Holder == nil:
		fmt.Fprintf(w, "%s the lease ref points at something that is not a lease: %s\n", c.Red("unreadable"), st.Problem)
	case st.Expired:
		fmt.Fprintf(w, "%s %s, process %d, since %s, ran out %s ago (epoch %d, saasy %s)\n", c.Red("expired"), c.Bold(st.Holder.Machine), st.Holder.PID, st.Holder.TakenAt.UTC().Format(time.RFC3339), now.Sub(st.Holder.ExpiresAt).Round(time.Minute), st.Holder.Epoch, st.Holder.Saasy)
	default:
		fmt.Fprintf(w, "%s %s, process %d, since %s, until %s (epoch %d, saasy %s)\n", c.Yellow("held"), c.Bold(st.Holder.Machine), st.Holder.PID, st.Holder.TakenAt.UTC().Format(time.RFC3339), st.Holder.ExpiresAt.UTC().Format(time.RFC3339), st.Holder.Epoch, st.Holder.Saasy)
	}
}

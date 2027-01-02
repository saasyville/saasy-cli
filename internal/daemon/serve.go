package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// stopBound is how long a stopping daemon gives the release of its lease:
// one push with its bound, and the reads around it.
const stopBound = 3 * time.Minute

// readGitVersion is the start's read of git's version (vcs.Version), and
// readProgram its read of its own program file (RememberProgram); a test
// stands in for each.
var (
	readGitVersion = vcs.Version
	readProgram    = RememberProgram
)

// Options is what Serve is started with. The command builds it from the
// config; a test from fixtures.
type Options struct {
	Paths   config.Paths
	Project string
	Proj    config.Project
	// Take takes over a lease that has run out though another machine
	// holds it (lease.go).
	Take bool
	// Version is saasy's own, written into the lease.
	Version string
	// Machine names this machine in the lease; config.Machine when empty.
	Machine string
	// VerifyPin checks the pinned tools against their hashes, as a run
	// does, before anything is taken. It is required: a daemon starts
	// children that start the pinned tools.
	VerifyPin func() error
	// Program is the daemon's own program file; RememberProgram when
	// zero.
	Program Program
	// Secrets are the run's secrets, handed to each child on its pipe: the
	// daemon's own environment no longer holds them (run.SecretsFromEnv), and
	// the child's never does. They hold the reviewer App's key too, which the
	// pipe has no place for (run.ReviewerFromEnv).
	Secrets run.Secrets
	// Credentials is the machine's credentials folder, its key in it when
	// serve opened it at its start, which is handed to each child on its pipe
	// with Secrets. A secret only the sealed folder holds, where serve started
	// it closed, is not in Secrets (run.Secrets.Sealed), and the pick's
	// refusal of a Builder whose account names it says so.
	Credentials credentials.Folder
	// Hosts are the machine's hosts table as the command read it
	// (config.Config.CodeHosts), which the daemon says at start; the poll
	// reads the table again at each tick, and goes by this one until a read
	// succeeds.
	Hosts map[string]config.Host
	// HostFor makes the poll's adapter for a host of the table from its entry
	// and the secrets (run.HostFor), or answers a codehost.ConfigError or
	// codehost.KeyRefusedError; a test makes one over a host of its own. The
	// poll asks nothing of any host without it.
	HostFor func(name string, h config.Host) (codehost.Host, error)
	// AskApp asks GitHub who the App of a host in app mode is, with a JSON
	// Web Token its key signs (run.AskApp), and answers its bot's login, or a
	// codehost.KeyRefusedError when the key is refused, which the daemon stops
	// at start on, as on a codehost.ConfigError. It is required when a host is
	// in app mode.
	AskApp func(ctx context.Context, name string, h config.Host) (string, error)
	// AskReviewer asks GitHub, with a JSON Web Token the reviewer's key signs,
	// who the reviewer App a github host's entry names is, what it is
	// registered with, and its bot's user ID (run.AskReviewer). It is
	// required when an entry names one and Secrets holds the reviewer's key.
	AskReviewer func(ctx context.Context, name string, h config.Host) (codehost.ReviewerSeen, error)
	// ReviewerFor makes the reviewer App's adapter for a host of the table
	// whose entry names one (run.ReviewerFor), which the poll keeps beside the
	// host's own and nothing calls yet.
	ReviewerFor func(name string, h config.Host) (codehost.Reviewer, error)
	// Cap is how many runs may go at once on the machine, as the command read
	// it, and CILanes how many CI lanes the machine has; the config's defaults
	// when zero. Each tick reads both again (readCap).
	Cap, CILanes int
	// AfterHours are the machine's after hours as the command read them, for
	// a daemon that cannot read the config again; none when zero.
	AfterHours config.Hours
	// localNow is the machine's own clock, which after hours go by; the
	// package's when nil. Tests set it.
	localNow func() time.Time
	// Children are the runs going; a new set when nil. The command shares
	// it with the signal loop, which kills them on a second stop.
	Children *Children
	// Wake ticks the daemon at once, between ticks (servelock.Wake).
	Wake <-chan struct{}
	// Log receives every line; slog's default when nil.
	Log *slog.Logger
	// Now is the clock, Ticks the ticks; time.Now and a ticker of Tick when
	// nil. Tests set both.
	Now   func() time.Time
	Ticks <-chan time.Time
	// Ready, when set, is called once the lease is taken and the first
	// tick done.
	Ready func()
	// leaseSet hands a test the daemon's lease once it is taken; afterTick
	// is called after each tick, so a test can wait for one to be done;
	// serverSet hands a test the server.
	leaseSet  func(*Lease)
	afterTick func()
	serverSet func(*server)
}

// Serve runs the daemon until ctx ends or the lease is lost. In order at
// start: git's version, the pin, the Apps of the hosts table (askApps) and
// their reviewer Apps (askReviewers), the program file, the serve lock, the lease, the reconcile (reconcile.go), the
// first tick. Each tick renews the lease when due, watches the program file,
// looks again at the run locks of runs not adopted, holds the children to
// their bounds, stops a fail-to-pass check stuck on this machine
// (checklock.go), dispatches (dispatch.go), and starts at most one piece of
// after-hours work (afterhours.go). On a stop the children are
// stopped by their groups, bounded, and the lease is released; on a lost
// lease the children end on their own, held to their bounds, and nothing new
// starts (wind). After-hours work is stopped on both.
func Serve(ctx context.Context, o Options) error {
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	if o.VerifyPin == nil {
		return errors.New("the daemon starts with no check of the pinned tools; that is a mistake in how it was started")
	}
	gitVersion, err := readGitVersion(ctx)
	if err != nil {
		return err
	}
	if err := o.VerifyPin(); err != nil {
		return err
	}
	apps, err := askApps(ctx, o.Hosts, o.AskApp)
	if err != nil {
		return err
	}
	reviewers, err := askReviewers(ctx, o.Hosts, o.Secrets, o.AskReviewer)
	if err != nil {
		return err
	}
	program := o.Program
	if program.Path == "" {
		if program, err = readProgram(); err != nil {
			return err
		}
	}
	release, err := servelock.Acquire(o.Paths, o.Project)
	if err != nil {
		return err
	}
	defer release()

	actor, machine := config.Actor(), o.Machine
	if machine == "" {
		machine = config.Machine()
	}
	repo := entries.Records(o.Paths, o.Project, o.Proj)
	repo.Email = actor + "@" + machine
	if err := repo.Guard(ctx); err != nil {
		return fmt.Errorf("the records of project %s: %w", o.Project, err)
	}
	index, err := ticket.OpenIndex(o.Paths.Index())
	if err != nil {
		return err
	}
	defer index.Close()
	svc := &ticket.Service{
		Project: o.Project, Store: ticket.Store{Dir: repo.Dir}, Index: index, Repo: repo,
		Actor: actor, Machine: machine,
		Warn: func(msg string) { log.Warn(msg) },
	}
	lease := &Lease{Store: repo, Machine: machine, PID: os.Getpid(), Version: o.Version, Now: o.Now, Log: log}
	if err := lease.Take(ctx, o.Take); err != nil {
		return err
	}
	if o.leaseSet != nil {
		o.leaseSet(lease)
	}
	cap, ciLanes := o.Cap, o.CILanes
	if cap <= 0 {
		cap = config.DefaultMaxBuilderLanesPerMachine
	}
	if ciLanes <= 0 {
		ciLanes = config.DefaultMaxCILanesPerMachine
	}
	children := o.Children
	if children == nil {
		children = NewChildren()
	}
	children.runDir, children.redact = o.Paths.Run, o.Secrets.Redact
	log.Info("serving", "project", o.Project, "machine", machine, "pid", os.Getpid(), "program", program.Path, "git", gitVersion, "saasy", o.Version, "max_builder_lanes_per_machine", cap)
	sayHosts(log, o.Hosts, apps)
	sayReviewers(log, o.Hosts, reviewers)

	s := &server{o: o, log: log, lease: lease, program: program, svc: svc, children: children, cap: cap, ciLanes: ciLanes, locks: map[string]heldLock{}, polls: poller{hosts: o.Hosts}, note: statusNote{store: repo}}
	svc.Repository = func(ctx context.Context, builder string) (string, error) {
		ch, err := s.openCharter(ctx)
		if err != nil {
			return "", err
		}
		return ch.Builders.Repository(builder), nil
	}
	if o.serverSet != nil {
		o.serverSet(s)
	}
	// No hold stands at a start: what a daemon before this one wrote of its
	// holds and of its after-hours work is written over.
	s.holds.changed = true
	s.sayHolds()
	s.writeNote(ctx, entries.Starting, nil)
	// The runs a daemon before this one left going here, found before the
	// first tick so that its pick counts them, and the dead runs it left. Its
	// writes are done before the loop, so a stop asked meanwhile waits for
	// them.
	s.reconcile(ctx)
	ticks := o.Ticks
	if ticks == nil {
		ticker := time.NewTicker(Tick)
		defer ticker.Stop()
		ticks = ticker.C
	}
	tick := func() error {
		err := s.tick(ctx)
		if o.afterTick != nil {
			o.afterTick()
		}
		return err
	}
	loop := func() error {
		if err := tick(); err != nil {
			return err
		}
		if o.Ready != nil {
			o.Ready()
		}
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticks:
				if err := tick(); err != nil {
					return err
				}
			case <-o.Wake:
				log.Debug("woken")
				if err := tick(); err != nil {
					return err
				}
			}
		}
	}
	err = loop()
	s.wind(ctx, err, ticks, tick)
	return err
}

// appAtStart is what the daemon learned at start of a host's App: its bot's
// login, or why GitHub was not reached.
type appAtStart struct {
	login string
	// unreached is why the question was not answered, when it was neither
	// answered nor refused: GitHub not reached, a 5xx, the client's timeout,
	// an answer saasy cannot read. "" when GitHub answered.
	unreached string
}

// askApps asks, for each host of the table in app mode, who its App is, with
// a JSON Web Token its key signs: a key GitHub does not take, or that does
// not parse, stops the daemon before it takes anything, naming the host, and
// so does a host the config cannot make an adapter of, which never asked
// GitHub and never clears by itself (codehost.ConfigError); nothing else
// does. Any other failure may pass with time: it is kept for the host's
// line, and the daemon goes on, each run asking GitHub again before its
// claim. The answer is each such host's, by the host's name.
func askApps(ctx context.Context, hosts map[string]config.Host, ask func(context.Context, string, config.Host) (string, error)) (map[string]appAtStart, error) {
	apps := map[string]appAtStart{}
	for _, name := range config.HostNames(hosts) {
		h := hosts[name]
		if h.Kind != config.HostGitHub || h.Identity != config.IdentityApp {
			continue
		}
		if ask == nil {
			return nil, errors.New("the daemon starts with no way to ask GitHub about an App; that is a mistake in how it was started")
		}
		login, err := ask(ctx, name, h)
		var refused *codehost.KeyRefusedError
		var unmade *codehost.ConfigError
		switch {
		case errors.As(err, &refused), errors.As(err, &unmade):
			return nil, fmt.Errorf("host %s, a github host in app mode with the App %s, so the daemon does not start: %w", name, h.AppClientID, err)
		case err != nil:
			apps[name] = appAtStart{unreached: err.Error()}
		default:
			apps[name] = appAtStart{login: login}
		}
	}
	return apps, nil
}

// sayHosts says, per host of the machine's table, who the daemon's runs are
// there: its kind and its mode, and after app mode the App's client ID, that
// its key was read and GitHub took it, and the App's bot as apps has it, or,
// as a warning, that its key was read and GitHub was not reached, and why;
// nothing of any secret. The client ID is not one, and the config
// holds it to a client ID's form when it is read.
func sayHosts(log *slog.Logger, hosts map[string]config.Host, apps map[string]appAtStart) {
	for _, name := range config.HostNames(hosts) {
		h := hosts[name]
		line := fmt.Sprintf("host %s: %s, %s", name, h.Kind, h.Identity)
		if h.Kind == config.HostGitHub && h.Identity == config.IdentityApp {
			app := apps[name]
			if app.unreached != "" {
				log.Warn(fmt.Sprintf("%s %s, its key read; GitHub not reached at start: %s", line, h.AppClientID, app.unreached))
				continue
			}
			line += fmt.Sprintf(" %s, its key read and taken by GitHub, as %s", h.AppClientID, app.login)
		}
		log.Info(line)
	}
}

// reviewerAtStart is what the daemon learned at start of the reviewer App a
// host's entry names: what GitHub said of it; or that the daemon holds no
// reviewer's key, so the App is unused, unheld saying where it is read
// (reviewerKeyAt); or why GitHub was not reached, as appAtStart's.
type reviewerAtStart struct {
	seen      codehost.ReviewerSeen
	unheld    string
	unreached string
}

// askReviewers asks, for each github host of the table whose entry names a
// reviewer App, who that App is, what it is registered with, and its bot's
// user ID, as askApps asks of a host's App: a key GitHub does not take or
// that does not parse, an entry the App cannot be made from
// (codehost.ConfigError), and an App GitHub says holds Contents beyond read
// (codehost.ContentsWriteError) each stop the daemon before it takes
// anything, naming the host and the App; any other failure is kept for the
// reviewer's line. secrets are the daemon's: holding no reviewer's key, no
// host is asked, and every reviewer App is unused.
func askReviewers(ctx context.Context, hosts map[string]config.Host, secrets run.Secrets, ask func(context.Context, string, config.Host) (codehost.ReviewerSeen, error)) (map[string]reviewerAtStart, error) {
	reviewers := map[string]reviewerAtStart{}
	for _, name := range config.HostNames(hosts) {
		h := hosts[name]
		switch {
		case h.Kind != config.HostGitHub || h.ReviewerAppClientID == "":
			continue
		case secrets.GitHubReviewerKey == "":
			reviewers[name] = reviewerAtStart{unheld: reviewerKeyAt(secrets.Sealed(run.EnvGitHubReviewerKey))}
			continue
		case ask == nil:
			return nil, errors.New("the daemon starts with no way to ask GitHub about a reviewer App; that is a mistake in how it was started")
		}
		seen, err := ask(ctx, name, h)
		var refused *codehost.KeyRefusedError
		var unmade *codehost.ConfigError
		var writes *codehost.ContentsWriteError
		switch {
		case errors.As(err, &refused), errors.As(err, &unmade), errors.As(err, &writes):
			return nil, fmt.Errorf("host %s, whose entry names the reviewer App %s, so the daemon does not start: %w", name, h.ReviewerAppClientID, err)
		case err != nil:
			reviewers[name] = reviewerAtStart{unreached: err.Error()}
		default:
			reviewers[name] = reviewerAtStart{seen: seen}
		}
	}
	return reviewers, nil
}

// sayReviewers says, per host whose entry names a reviewer App, a line after
// the hosts' own: the App's client ID, that its key was read and GitHub took
// it, and its bot's login and user ID, which the charter's [reviewer] names
// it by; or, as a warning, that the daemon holds no key of it and it is
// unused, and where the key is read, or that GitHub was not reached and why.
// GitHub saying the App holds a permission beyond Pull requests and Metadata,
// each named, or naming none of its permissions, makes the line a warning
// too.
func sayReviewers(log *slog.Logger, hosts map[string]config.Host, reviewers map[string]reviewerAtStart) {
	for _, name := range config.HostNames(hosts) {
		r, ok := reviewers[name]
		if !ok {
			continue
		}
		line := fmt.Sprintf("host %s: reviewer App %s", name, hosts[name].ReviewerAppClientID)
		switch {
		case r.unheld != "":
			log.Warn(fmt.Sprintf("%s, and the daemon holds no key of it, so the App is unused: %s", line, r.unheld))
			continue
		case r.unreached != "":
			log.Warn(fmt.Sprintf("%s, its key read; GitHub not reached at start: %s", line, r.unreached))
			continue
		}
		bot := r.seen.Bot
		line += fmt.Sprintf(", its key read and taken by GitHub, as %s, user ID %d, which the charter's [reviewer] names it by: login = %q and user_id = %d", bot.Login, bot.ID, bot.Login, bot.ID)
		var also []string
		if beyond := r.seen.Beyond(); len(beyond) > 0 {
			also = append(also, "GitHub says it holds "+strings.Join(beyond, ", ")+" beyond the Pull requests write and Metadata read it needs: take them off on the App's settings page")
		}
		if r.seen.Permissions == nil {
			also = append(also, "GitHub's answer named none of its permissions, so each use of the App reads its installation first")
		}
		if len(also) > 0 {
			log.Warn(line + "; " + strings.Join(also, "; "))
			continue
		}
		log.Info(line)
	}
}

// reviewerKeyAt says, for a line that says the reviewer App is unused for want
// of its key, every place the daemon reads the key at its start; and, where
// sealed, the credentials folder holding it sealed and closed at the start,
// that, and how to start the daemon so that the folder opens.
func reviewerKeyAt(sealed bool) string {
	at := fmt.Sprintf("give its key as %s, the file %s names, or the credentials folder's secrets/%s, and start the daemon again", run.EnvGitHubReviewerKey, run.EnvGitHubReviewerKeyFile, run.EnvGitHubReviewerKey)
	if sealed {
		at += "; the sealed credentials folder holds it, and the daemon started with the folder closed: start it on a terminal, which asks for the folder's passphrase and opens it"
	}
	return at
}

// wind is the daemon's end, after its loop ended with err. A lost lease: the
// children's tickets are claimed, and the new holder will not pick them, so
// they end on their own, and the daemon goes on ticking until they have, so
// that the backstop still holds each to its bound; the tick renews and
// dispatches nothing. A stop, then or before: the children are stopped
// (stopChildren). Either way every child's end is waited for, the records
// writes it makes with it (a killed child's failure, the retry), before the
// lease is released: the daemon never exits with git mid-commit in the
// records. Then the holds are written empty. A stop writes the status note once
// the runs have their signal and, saying that alone, once they have ended.
//
// A piece of after-hours work is stopped at once either way: it is of no
// ticket's claim, so nothing is lost with it, and another daemon that holds the
// lease may start one of its own. Its end is waited for before the release too.
func (s *server) wind(ctx context.Context, err error, ticks <-chan time.Time, tick func() error) {
	pieceEnded := s.stopAfterHours()
	if errors.Is(err, ErrLeaseLost) && s.children.Count() > 0 {
		s.log.Info("the lease is held by another daemon; the runs going on here end on their own, held to their bounds, and nothing new starts", "runs", s.children.Count())
		idle := make(chan struct{})
		go func() {
			s.children.wait(ctx)
			close(idle)
		}()
	going:
		for {
			select {
			case <-idle:
				break going
			case <-ticks:
				_ = tick()
			}
		}
	}
	if ctx.Err() != nil {
		s.log.Info("stopping", "reason", context.Cause(ctx).Error())
		s.stopping.Store(true)
		// What the last tick found, since the runs are waited for from here on.
		s.stopChildren(func() { s.writeNote(ctx, entries.Stopping, s.note.work) })
	}
	pieceEnded()
	// The holds were this daemon's memory alone, and end with it: serve
	// status prints none of a stopped daemon's.
	s.sayNoHolds()
	s.writeNote(ctx, entries.Stopped, nil)
	// The lease is released whatever became of ctx: the stop is what ends
	// it, and the release is bounded instead. A lost lease is not released.
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopBound)
	defer cancel()
	if err := s.lease.Release(stop); err != nil {
		s.log.Error("the lease was not released; it runs out by itself", "error", err.Error())
	}
}

// server is one running daemon.
type server struct {
	o       Options
	log     *slog.Logger
	lease   *Lease
	program Program
	// svc is the project's records as the daemon reads them.
	svc *ticket.Service
	// children are this project's runs going. cap is how many runs of every
	// project may go on the machine, and ciLanes how many CI lanes it has, as the
	// config last read says (readCap), and capSaid what was said of a config that
	// does not read; placesSaid, holdersSaid, and takeSaid are what was said of
	// places that could not be looked at, whose lines could not be read, or of
	// which none could be taken (places.go). The tick's goroutine alone reads and
	// writes the six.
	children    *Children
	cap         int
	ciLanes     int
	capSaid     string
	placesSaid  string
	holdersSaid string
	takeSaid    string
	// backoffs are the waits after a refused start (backoff.go), by key
	// (child.key), and ownMoves the daemon's own comments on their tickets, by
	// ticket. A child's end writes them from its own goroutine, and a start that
	// could not be made, a comment, and what ends a wait from the tick's.
	backoffMu sync.Mutex
	backoffs  map[string]refusedStart
	ownMoves  map[string]ownMoves
	// owedUnread is what was said of each ticket whose owed gate-again's run
	// the tick could not read (owedHere); full is set once a start of the tick
	// found no place (roomLeft); lanes are the repositories' lanes as this
	// tick's walk read them, and lanesSaid what was said of each on which a
	// ticket waits for one (waitsForLane). The tick's goroutine's alone.
	owedUnread map[string]string
	full       bool
	lanes      map[string]walkedLanes
	lanesSaid  map[string]lanesWait
	// wereGoing are the starts whose runs went as the tick listed those asked for
	// (candidates, shadowsOwed), by key, which its lists may leave out, and
	// shadowsUnread why it could not list the shadows, "" where it could.
	wereGoing     map[string]bool
	shadowsUnread string
	// holds are the holds per server and per account (vendorhold.go), which a
	// run's end writes (weigh): a child's from its own goroutine, and a dead
	// run's the daemon failed from the goroutine that failed it; and the pick
	// asks; memory only. trying are the accounts whose plan's limit is being
	// tried (planTries), under the holds' lock.
	holds  holds
	trying map[string]bool
	// renewals are the renewals of the Sign in with ChatGPT sign-ins
	// (signin.go); background counts the goroutines they and the plan's
	// tries go on; signIns and apiClient, where a test sets them, are what
	// they reach OpenAI through.
	renewals   renewals
	background sync.WaitGroup
	signIns    *chatgpt.Client
	apiClient  *http.Client
	// locks are the run locks held by runs the daemon has not adopted, by
	// their files' paths (reconcile), leftLocksSaid what was said of the files
	// of ended runs that could not be removed, and unreadLocks what was said of
	// each lock not known, by its path, whichever reader found it so
	// (sayUnread); the tick's goroutine alone reads and writes them. procs
	// is the kernel's process table the reconcile confirms a run's process by;
	// kernelProcs when nil. locksUnlisted is set where the tick's look could not
	// list them, so that a run may go that locks does not have.
	locksUnlisted bool
	locks         map[string]heldLock
	leftLocksSaid string
	unreadLocks   map[string]string
	procs         processTable
	// check is the daemon's memory of the machine's lock of the fail-to-pass
	// check (checklock.go), and checkTold of what the check found (checktold.go).
	check     checkLock
	checkTold checkTold
	// after is the daemon's memory of the project's after-hours work
	// (afterhours.go), and winding is set as the daemon ends, which stops a
	// piece of it. The tick's goroutine's alone.
	// charterAsHeld, where a test sets it, reads the charter for charterHere.
	after         afterHours
	winding       bool
	charterAsHeld func(context.Context) (*charter.Charter, error)
	// deadSaid is what was said of each ticket a dead run left (dead.go),
	// once until it changes, by key (child.key), so that a dead shadow's and
	// its real run's never replace each other; rule 3 and a child's end both
	// say it.
	deadMu   sync.Mutex
	deadSaid map[string]string
	// deadOwed is set while rule 2 has not run over pulled records, since
	// the start's pull failed (failDeadRuns); the tick's goroutine alone
	// reads and writes it, as the reconcile does before the loop.
	deadOwed bool
	// stopping is set once the daemon stops its children: a child that ends
	// without recording its end is left to the next start (endGone).
	stopping atomic.Bool
	// charterCommit is the charter the last pick was made against; a change
	// ends every wait after a refusal. lastCharter is that charter, whose batches
	// judge a marked ticket not owed at the next tick's shadowsOwed.
	charterCommit string
	lastCharter   *charter.Charter
	// rulesCommit is the commit this machine kept for the project's rules at
	// the last look that could read them, a change of which ends every such wait
	// too, and rulesSaid why the look since could not, "" where it could
	// (lookAtRules).
	rulesCommit, rulesSaid string
	// polls is the poll's memory of the open pull requests (poll.go), the
	// tick's goroutine's alone; charterOf reads the charter for it,
	// OpenForRun at origin's commit when nil, and latestOf the newest record
	// of each of its tickets, Store.LatestRuns when nil.
	polls     poller
	charterOf func(context.Context) (*charter.Charter, error)
	latestOf  func(ids ...string) map[string]*ticket.RunRecord
	// architectNotTaken is set while the last tick's take of the Architect's
	// clone was refused or failed (takeArchitectRecords), and mergeWrite is the
	// write of what is about to be merged, Service.WriteMerge when nil. The
	// tick's goroutine's alone.
	architectNotTaken bool
	mergeWrite        func(*ticket.Service, context.Context, string, ticket.MergeTry) (*ticket.Ticket, error)
	// tickAt is when the tick going began, zero between ticks; the tick's
	// goroutine alone reads and writes it, as it does pullsSwept, when the
	// project's pulls folder was last swept (sweepPulls).
	tickAt     time.Time
	pullsSwept time.Time
	// shadowRuns are the run files' records the tick's shadows owed were
	// judged from (shadowsOwed), which their limits are read from too; the
	// tick's goroutine's alone.
	shadowRuns map[string][]*ticket.RunRecord
	// shadowStarts are the shadows this daemon started or found going, by
	// ticket, which a batch counts (ticket.CountedUnder) until their records
	// are in the records or their children end with no run (pruneStarts,
	// countHeld); notOwed are the marked tickets judged not owed, by the
	// version, the charter commit, and the continuations they were judged at
	// (notOwedNow), which the keep of a ticket's folders asks by the ticket
	// alone (judgedOwedNone); shadowContinued are the continuations the index
	// holds on each ticket's shadow records at the tick, their count and the
	// newest one's time (shadowsOwed); usage reads the accounts' usage readings
	// on the machine, keeping an ended run's between ticks (readingsOf), and
	// usageRead, where a test sets it, is told of each read. The tick's
	// goroutine's alone.
	shadowStarts    map[string]shadowStart
	notOwed         map[string]notOwedAt
	shadowContinued map[string]string
	usage           *run.Usage
	usageRead       func(account config.AccountKey)
	// What was said once, until it changes: the stale program, the records
	// that could not be read, the charter that holds dispatch, the
	// Architect's records that are refused, the project's pause, and each
	// ticket's shadow not started, while it is owed or judged not owed.
	staleSaid     bool
	codexSaid     map[string]string
	recordsSaid   string
	charterSaid   string
	architectSaid string
	pauseSaid     string
	shadowSaid    map[string]string
	// The reasons tickets are told they are passed over for (waits.go): the
	// reason each ticket's start was last passed over for, by key, and the one its
	// last refusal is told by, by refusedKey; the keys the tick judged, in
	// its order; how many of the comments' writes
	// have failed; since when each problem of the whole project has stood,
	// and when a check last found it (found); and whether the records'
	// problem is the pull's, which the next pull that succeeds ends. The
	// tick's goroutine's alone.
	standing     map[string]*standing
	judgedOrder  []string
	sayFails     int
	problemSince map[string]time.Time
	problemFound map[string]time.Time
	pullFailed   bool
	// note is the daemon's memory of its status note (statusnote.go), the tick's
	// goroutine's alone.
	note statusNote
}

func (s *server) now() time.Time {
	if s.o.Now != nil {
		return s.o.Now().UTC()
	}
	return time.Now().UTC()
}

// tick is one pass: the program file, the run locks of runs not adopted
// looked at again (one adopted is held to its bound in the same tick), the
// children held to their bounds and a fail-to-pass check to its time
// (checklock.go), the daemon's own piece of after-hours work looked at
// (afterhours.go), the Sign in with ChatGPT sign-ins renewed
// where due and the plans' limits tried where their time has come, each on a
// goroutine of its own (signin.go), the lease, then how many runs may go,
// read once for the whole tick (readCap), and the dispatcher's steps
// while the lease lets the daemon dispatch, the tickets passed over told why
// among them, and the Builders passed over, the project's problems, and what is
// known of the after-hours work written beside the holds (sayView), and last the
// status note (sayWork). A lease
// found lost at the tick's start writes nothing. An error ends the daemon's loop:
// the lease lost. A tick after that looks at the locks, holds the children to
// their bounds and the check to its time, renews and tries, and does nothing
// else (wind).
func (s *server) tick(ctx context.Context) error {
	s.tickAt = s.now()
	defer func() { s.tickAt = time.Time{} }()
	s.after.looked = false
	defer s.missedStart()
	if stale, err := s.program.Stale(); stale || err != nil {
		s.found(problemStale)
		if !s.staleSaid {
			why := "its content changed"
			if err != nil {
				why = err.Error()
			}
			s.log.Warn("saasy's own program file is not the one this daemon started from; no child is started until the program file is back or the daemon is started again", "program", s.program.Path, "why", why)
			s.staleSaid = true
		}
	} else if s.staleSaid {
		s.log.Info("saasy's own program file is again the one this daemon started from", "program", s.program.Path)
		s.staleSaid = false
	}
	// A folder that cannot be listed was said by the start (reconcile), and is
	// said again where the after-hours work waits for it (heldHere).
	s.locksUnlisted = s.recheckLocks() != nil
	s.backstop()
	s.stopStuckCheck()
	// The request first: what a piece that has ended found is of the one it
	// began under.
	s.followRequest()
	s.followPiece()
	s.renewSignIns()
	s.planTries()
	if s.lease.State() == LeaseLost {
		return ErrLeaseLost
	}
	renewed := false
	if s.lease.Due(s.now()) {
		err := s.lease.Renew(ctx)
		if errors.Is(err, ErrLeaseLost) {
			return err
		}
		renewed = err == nil
	}
	if !s.lease.Dispatching() {
		return nil
	}
	s.readCap()
	s.dispatch(ctx)
	// The Builders passed over, the project's problems, and what is known of the
	// after-hours work, a piece that this tick started among it, beside the holds
	// for serve status and after-hours status.
	s.sayView()
	s.sayWork(ctx, renewed)
	return nil
}

// Stale reports whether the daemon has found its program file changed.
func (s *server) Stale() bool { return s.staleSaid }

// killedWait is how long a stopping daemon waits for the ends of the children
// it killed after childStopBound before it goes on to its holds and its lease;
// a test shortens it.
var killedWait = 10 * time.Second

// stopChildren stops every run going: the stop signal to each child's
// process group, a bounded wait for each child's own interrupt path to
// record its failure and return its ticket, and a kill of what is left. A
// child is waited for until its end here has been handled too, and the
// bound counts the writes that makes: the failure of one the backstop killed
// (failKilled), and the retry of a run judged worth another try (retry),
// each bounded on its own. signalled is called once the stop signal has gone
// out, before the wait, and at once where no run goes: what a stop writes may
// stall, and holds no signal back.
func (s *server) stopChildren(signalled func()) {
	n := s.children.Count()
	if n == 0 {
		signalled()
		return
	}
	s.log.Info("stopping the runs going; each records its failure and returns its ticket", "runs", n, "bound", childStopBound.String())
	s.children.signal(syscall.SIGTERM)
	ctx, cancel := context.WithTimeout(context.Background(), childStopBound)
	defer cancel()
	signalled()
	if s.children.wait(ctx) {
		s.log.Info("every run has ended")
		return
	}
	left := s.children.Count()
	s.log.Error("runs still going after the bound are killed; their tickets are left mid-state for the Chief to return", "runs", left)
	s.children.KillAll()
	killed, cancelKilled := context.WithTimeout(context.Background(), killedWait)
	defer cancelKilled()
	s.children.wait(killed)
}

package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// leaseSyncTimeout bounds one fetch or push of the lease: as a records sync
// has (ticket/cmd.go), since the lease lives in the same repository and a
// remote that does not answer is given up on, to be asked again next tick.
const leaseSyncTimeout = 90 * time.Second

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
	// the child's never does.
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
	// codehost.KeyRefusedError when the key is refused, the one error the
	// daemon stops at start on. It is required when a host is in app mode.
	AskApp func(ctx context.Context, name string, h config.Host) (string, error)
	// Cap is how many runs go at once; the config's default when zero.
	Cap int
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
// start: git's version, the pin, the Apps of the hosts table (askApps), the
// program file, the serve lock, the lease, the reconcile (reconcile.go), the
// first tick. Each tick renews the lease when due, watches the program file,
// looks again at the run locks of runs not adopted, holds the children to
// their bounds, and dispatches (dispatch.go). On a stop the children are
// stopped by their groups, bounded, and the lease is released; on a lost
// lease the children end on their own, held to their bounds, and nothing new
// starts (wind).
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
	repo := &vcs.Repo{
		Dir: o.Paths.Records(o.Project), Name: actor, Email: actor + "@" + machine, Timeout: leaseSyncTimeout,
		Held: true, Origin: o.Proj.RecordsRemote,
	}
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
	cap := o.Cap
	if cap <= 0 {
		cap = config.DefaultMaxRuns
	}
	children := o.Children
	if children == nil {
		children = NewChildren()
	}
	children.runDir = o.Paths.Run
	log.Info("serving", "project", o.Project, "machine", machine, "pid", os.Getpid(), "program", program.Path, "git", gitVersion, "saasy", o.Version, "max_runs", cap)
	sayHosts(log, o.Hosts, apps)

	s := &server{o: o, log: log, lease: lease, program: program, svc: svc, children: children, cap: cap, held: map[string]int{}, locks: map[string]heldLock{}, polls: poller{hosts: o.Hosts}}
	if o.serverSet != nil {
		o.serverSet(s)
	}
	// No hold stands at a start: what a daemon before this one wrote of its
	// holds for serve status is written over.
	s.holds.changed = true
	s.sayHolds()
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

// wind is the daemon's end, after its loop ended with err. A lost lease: the
// children's tickets are claimed, and the new holder will not pick them, so
// they end on their own, and the daemon goes on ticking until they have, so
// that the backstop still holds each to its bound; the tick renews and
// dispatches nothing. A stop, then or before: the children are stopped
// (stopChildren). Either way every child's end is waited for, the records
// writes it makes with it (a killed child's failure, the retry), before the
// lease is released: the daemon never exits with git mid-commit in the
// records. Then the holds are written empty.
func (s *server) wind(ctx context.Context, err error, ticks <-chan time.Time, tick func() error) {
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
		s.stopChildren()
	}
	// The holds were this daemon's memory alone, and end with it: serve
	// status prints none of a stopped daemon's.
	s.sayNoHolds()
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
	// children are the runs going, cap how many may.
	children *Children
	cap      int
	// held are the tickets a child refused before claiming, or that a child
	// could not be started for, by version; a child's end writes it from its
	// own goroutine, a failed start from the tick's.
	heldMu sync.Mutex
	held   map[string]int
	// owed are the failed tickets owed a gate-again run, which the judgement
	// of a run's end writes (retry): a child's from its own goroutine, and a
	// dead run's the daemon failed from the goroutine that failed it; memory
	// only.
	owedMu sync.Mutex
	owed   map[string]bool
	// holds are the holds per server and per account (vendorhold.go), which a
	// run's end writes (weigh) from the same goroutines as owed, and the pick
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
	// locks are the Builders' run locks held by runs the daemon has not
	// adopted, by Builder (reconcile); the tick's goroutine alone reads and
	// writes them. procs is the kernel's process table the reconcile
	// confirms a run's process by; kernelProcs when nil.
	locks map[string]heldLock
	procs processTable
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
	// charterCommit is the charter the last pick was made against; a
	// change lets every hold go. lastCharter is that charter, whose roster
	// judges a marked ticket not owed at the next tick's shadowsOwed.
	charterCommit string
	lastCharter   *charter.Charter
	// polls is the poll's memory of the open pull requests (poll.go), the
	// tick's goroutine's alone; charterOf reads the charter for it,
	// OpenForRun at origin's commit when nil, and latestOf the newest record
	// of each of its tickets, Store.LatestRuns when nil.
	polls     poller
	charterOf func(context.Context) (*charter.Charter, error)
	latestOf  func(ids ...string) map[string]*ticket.RunRecord
	// tickAt is when the tick going began, zero between ticks; the tick's
	// goroutine alone reads and writes it, as it does pullsSwept, when the
	// project's pulls folder was last swept (sweepPulls).
	tickAt     time.Time
	pullsSwept time.Time
	// shadowRuns are the run files' records the tick's shadows owed were
	// judged from (shadowsOwed), which their limits are read from too; the
	// tick's goroutine's alone.
	shadowRuns map[string][]*ticket.RunRecord
	// shadowStarts are the shadows this daemon started, by ticket, which the
	// window counts (shadowWindowRefusal) until their records are in the
	// records or the window moves past them (pruneStarts); notOwed are the
	// marked tickets judged not owed, by the version and the charter commit
	// they were judged at (notOwedNow); waiting are the Builders the tick's
	// pick held a real ticket of for a busy repository or Builder, which start
	// no shadow (startShadows); usage reads the accounts' usage readings on
	// the machine, keeping an ended run's between ticks (readingsOf), and
	// usageRead, where a test sets it, is told of each read. The tick's
	// goroutine's alone.
	shadowStarts map[string]shadowStart
	notOwed      map[string]notOwedAt
	waiting      map[string]bool
	usage        *run.Usage
	usageRead    func(account config.AccountKey)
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
}

func (s *server) now() time.Time {
	if s.o.Now != nil {
		return s.o.Now().UTC()
	}
	return time.Now().UTC()
}

// tick is one pass: the program file, the run locks of runs not adopted
// looked at again (one adopted is held to its bound in the same tick), the
// children held to their bounds, the Sign in with ChatGPT sign-ins renewed
// where due and the plans' limits tried where their time has come, each on a
// goroutine of its own (signin.go), the lease, then the dispatcher's steps
// while the lease lets the daemon dispatch. An error ends the daemon's loop:
// the lease lost. A tick after that looks at the locks, holds the children to
// their bounds, renews and tries, and does nothing else (wind).
func (s *server) tick(ctx context.Context) error {
	s.tickAt = s.now()
	defer func() { s.tickAt = time.Time{} }()
	if stale, err := s.program.Stale(); stale || err != nil {
		if !s.staleSaid {
			why := "its content changed"
			if err != nil {
				why = err.Error()
			}
			s.log.Warn("saasy's own program file is not the one this daemon started from; no child is started until the daemon is restarted", "program", s.program.Path, "why", why)
			s.staleSaid = true
		}
	} else if s.staleSaid {
		s.log.Info("saasy's own program file is again the one this daemon started from", "program", s.program.Path)
		s.staleSaid = false
	}
	s.recheckLocks()
	s.backstop()
	s.renewSignIns()
	s.planTries()
	if s.lease.State() == LeaseLost {
		return ErrLeaseLost
	}
	if s.lease.Due(s.now()) {
		if err := s.lease.Renew(ctx); errors.Is(err, ErrLeaseLost) {
			return err
		}
	}
	if !s.lease.Dispatching() {
		return nil
	}
	s.dispatch(ctx)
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
// each bounded on its own.
func (s *server) stopChildren() {
	n := s.children.Count()
	if n == 0 {
		return
	}
	s.log.Info("stopping the runs going; each records its failure and returns its ticket", "runs", n, "bound", childStopBound.String())
	s.children.signal(syscall.SIGTERM)
	ctx, cancel := context.WithTimeout(context.Background(), childStopBound)
	defer cancel()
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

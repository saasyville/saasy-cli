// Package daemon is `saasy serve`: the process that holds a project's lease
// and dispatches its runs as child processes, and mends what fails under them;
// later the local API over a Unix socket. No LLM in the plumbing: each
// judgement it makes is a rule's. The lease is a ref at the records remote
// moved by pushes that expect its last-seen value (lease.go, over vcs's ref
// operations). The serve lock keeps one daemon of a project per machine, and
// is how a command wakes it (servelock). The program file is remembered at
// start and watched (program.go). The log is JSON lines, scrubbed of the run's
// secrets, reopened on SIGHUP (log.go). Each tick (serve.go) looks again at
// the run locks of runs not adopted, holds the children to their bounds, and
// renews the lease when due; while the lease lets it dispatch, it pulls the
// records, takes the Architect's records clone into them by fetching
// (ticket.Service.TakeJudging), fails the dead runs the start could not look at
// when its pull is the first to reach origin (rule 2, owed while deadOwed),
// fails the runs past their bounds on any machine, and then, unless the
// project's pause (pause.json in the records) stands or a fail-to-pass check,
// of whatever project, holds the machine's lock (checklock.go), asked again
// right before each start, and only when
// there is something to start and room for it, reads the charter at origin's
// commit,
// starts the gate-again runs owed, and walks the queue of the tickets at ready
// or changes_requested, their dependencies done, whichever Builder each is for,
// those that hold a repo Builder lane first (startQueue): each that holds one,
// or whose repository has one free, is started for a Builder that is
// registered, not paused, held by no hold on its server or its account, and
// ready to start here, under the
// cap, each a child `saasy run --unattended` in its own process group; then the
// shadows owed (dispatch.go, shadows.go, children.go). A ticket, a gate-again,
// or a shadow passed over because its Builder cannot start here, its account
// is held, or the charter does not register it or refuses a shadow's mark or
// entry, has its ticket told why in one comment as the machine, written at
// origin after every start of the tick, once while its reason stands
// (waits.go). Last, and also at a tick that started nothing, but not at one
// that could not bring the records up to date or read them, one thing that the
// fail-to-pass check found is told, by a comment or a note (checktold.go).
//
// The backstop (backstop.go) sends the stop signal to a child still going
// backstopGrace past its bound, kills it with its session childStopBound
// after that, and records the failure the killed run could not; a fail-to-pass
// check that holds the machine's lock past its time is stopped in the same way
// (checklock.go). A child's
// end is read from this machine's copy of its run's record, and a failure is
// judged by its stage, the cause of a stop, the Builder's declaration, and
// the vendor's fields (retry.go): one that is not the work's is tried again,
// twice at most, as a new run or a gate-again; one through the vendor holds
// the starts on its server or its account: a server's passing trouble for a
// growing interval, a rejected usage window until its reset and a minute, a
// later rejection making it longer, a refused login until a sign-in after it
// is recorded, a ChatGPT plan's limit until a test request is answered, a
// sign-in after it, or a restart, and a refused account until the restart
// (vendorhold.go). At
// start, after the lease and before the first tick, the reconcile adopts the
// runs a killed daemon left going here, each found by its own lock and
// confirmed in the kernel's process table (reconcile.go), and fails the dead
// runs it left (rule 2), once what is left of their sessions is stopped,
// judging those a daemon started (dead.go); when the start's pull does not
// reach origin, rule 2 is owed to the first tick whose pull does (deadOwed).
// On a stop the children are stopped by their groups and waited for, the
// writes of their ends included, before the lease is released; after a lost
// lease they end on their own, the backstop still ticking, and nothing new
// starts (wind).
package daemon

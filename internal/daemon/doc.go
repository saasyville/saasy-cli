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
// project's pause (pause.json in the records) or the vendor hold stands, and
// only when there is something to start and room for it, reads the charter at
// origin's commit, starts the gate-again runs owed, and picks: the first ready
// task, its dependencies done, of each registered, free, and unpaused Builder,
// under the cap, each started as a child `saasy run --unattended` in a process
// group of its own (dispatch.go, children.go).
//
// The backstop (backstop.go) sends the stop signal to a child still going
// backstopGrace past its bound, kills it with its session childStopBound
// after that, and records the failure the killed run could not. A child's
// end is read from this machine's copy of its run's record, and a failure is
// judged by its stage, the cause of a stop, the Builder's declaration, and
// the vendor's fields (retry.go): one that is not the work's is tried again,
// twice at most, as a new run or a gate-again; one through the vendor holds
// every start for a growing interval, until a rejected usage window's reset,
// or until the restart for a refused login or account (vendorhold.go). At
// start, after the lease and before the first tick, the reconcile adopts the
// runs a killed daemon left going here, found by their run locks and
// confirmed in the kernel's process table (reconcile.go), and fails the dead
// runs it left (rule 2), once what is left of their sessions is stopped,
// judging those a daemon started (dead.go); when the start's pull does not
// reach origin, rule 2 is owed to the first tick whose pull does (deadOwed).
// On a stop the children are stopped by their groups and waited for, the
// writes of their ends included, before the lease is released; after a lost
// lease they end on their own, the backstop still ticking, and nothing new
// starts (wind).
package daemon

// Package run drives one ticket from ready to an open pull request:
// preflight, the Builder's clone on a new branch or the ticket's, one
// headless session with the bridge's broker beside it, Collect, the gate, the
// secret scan, the push, and the pull request, with the ticket moved through
// its states and the run's record written at each (Driver). Whatever stops a
// run before its claim is a refusal, which records nothing and leaves the
// ticket where it was; from the claim on a run ends in_review or failed, its
// record naming the stage it failed at (launch, session, collect, gate,
// secret-scan, push, pull-request, or run when the daemon records the failure
// for it) and, for a run stopped by then, the stop's cause (failure.cause:
// time_limit or interrupt, and ci_wait for a gate that got no CI lane in time,
// cilane.go). With --gate-again (GateAgain) no session is
// started: the verified commit of the ticket's last run on this machine is
// taken through the gate, the secret scan, the push, and the pull request
// once more, when that run failed at the gate, the push, or the pull
// request, or at collect after verifying its commit, and
// also when it was killed while verifying, whether its ticket is still at
// verifying or has been failed since; in an unattended run the ticket's move
// to verifying is pushed as a claim.
//
// A run is bounded by run_timeout from the command's start, its waits for a CI
// lane left out (bound.go): a timer that ends its context, and the wall clock at
// four stage boundaries; limits whose run_timeout is not above timeout and check_timeout
// together are refused before the claim. --unattended is the form the daemon
// starts (Driver.Unattended): the claim, or a gate-again's move of its ticket
// to verifying, is a claim once its push has landed; the record says
// unattended; the run's ID is said in one line on standard output; and the
// run goes on when the daemon reading its output has gone. A run holds two
// locks to its end (runlocks.go): its ticket's, which keeps one run of the
// ticket and one of its shadow going on a machine, and its own, by which the
// daemon, a sign-in, and its Builder's other runs know that it goes. Beside
// them it holds one of the machine's places until its process ends
// (runlanes.go), which the daemons of every project count (package lanes). The
// daemon lists the runs' own locks (RunLocks), looks at each and reads its line
// (LookAtLock, ParseLockLine), reads this machine's copy of a run's record (Kept), and
// records the failure of a run whose own process could not (FailDead). The
// package also owns the pull request's body, `saasy spec check`, and pause,
// unpause, and paused: a Builder's pause flag on this machine, and with no
// Builder the project's pause in the records.
package run

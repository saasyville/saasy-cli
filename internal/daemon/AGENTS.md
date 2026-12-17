# Testing internal/daemon

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail. The traps named here are in `.saasy/blueprints/knowledge/gotchas.md`.

## Platforms

- `procfacts_darwin_test.go` runs only on macOS; the Linux process facts are not built yet. The reconcile's integration tests (`reconcile_` and `dead_integration_test.go`) start real process groups and read the kernel's table, so they pass on macOS only until then. So do the rows elsewhere that wait on what that table confirms: `TestTheStartSaysItsStepsInOrder` (`serve_integration_test.go`), whose hand run's line is said only once the table confirms the hand run in its group, and `TestAShadowAndItsRealRunAreAdoptedApart` (`shadow_integration_test.go`), whose adoptions it confirms, each starting its runs with `startLiveRun`; and `TestARunOutlivesTheDaemonThatStartedIt` (`outlive_integration_test.go`), whose adoption it confirms. `TestAfterALostLeaseATickStillLooksAtTheRunLocks` starts a live run too and does not wait on the table: the free line it waits for names the lock's run whatever the table says.
- `dead_integration_test.go` looks for a root daemon leading its own group below pid 5000 for its other-user case, and logs and skips that case when none is found.

## Stand-ins and processes

- `TestARunOutlivesTheDaemonThatStartedIt` starts the daemon test binary as a daemon, through a `TestMain`, and kills it with `-9`.
- `TestARealRunAndItsShadowThroughTheDaemon` starts the daemon's test binary as the real run command, in about four seconds.
- The integration fake reads its pipe (`cat <&3`) before it writes `env-<ticket>`, which it renames into place, so a test waits for the file and not for its content. It reads its mode at each start: the tick whose backstop kills a run may start the ticket its retry returned again, so a test whose fake hangs sets the ticket's mode to `refuse` before that tick, or the second run hangs too. The integration dispatcher's clock against the fixture's batches is the gotcha "A daemon test's shadow is owed only inside a batch of its Builder's, by its real run's recorded level and start".
- `sessionGrace` (twenty seconds) and `killedWait` (ten seconds, the stop's wait for the ends of what it killed after its bound, `serve.go`) are variables: the tests that need a session killed after the grace, or a stop past its kill, set them to two seconds or less and put them back, as `childStopBound` is set.
- Five seams are package variables too, for the tests that make them fail: the start's two reads, of git's version and of its own program file, `readGitVersion` and `readProgram` (`serve.go`); `startServe`, the start `saasy serve` calls once its checks pass (`cmd.go`); `listAtPick`, the pick's read of the index at every tick (`dispatch.go`); and `writeDeadFailure`, the write of a dead run's failure (`dead.go`), which a records lock held makes fail only after two minutes, the records lock's wait. A test that sets one puts it back in its cleanup and does not run in parallel. The wake a `saasy ticket` write sends the daemon is `internal/ticket`'s own seam, `wakeDaemon`, in that package's `AGENTS.md`.
- A test that runs `saasy serve`'s command more than once sets the secrets' variables again before each run: the start takes them out of the process's environment, so a later start is refused before `startServe`, and a check that it printed no secret passes with none to print. `TestServeExitsZeroAfterACleanStopAndOneOnAnError` counts its starts.
- `procfacts_other_test.go` is built off macOS alone; `make vet-linux` builds it. To run it on a Mac, mark `procfacts_darwin.go` and `procfacts_darwin_test.go` `//go:build ignore` and the two `_other` files `//go:build darwin || !darwin`, run it by name, and put the four lines back.
- The wake's coalescing is `coalesce` (`cmd.go`): a test hands the daemon's loop a wake through it, as serve does, its signals sent as `signal.Notify` sends them, dropped where the channel is full.
- `TestThePollsWritesAreUnderItsBound` takes about three seconds, its bound shortened for the test.
- The race run's `-tags integration` adds the daemon's integration tests, which run in a session.

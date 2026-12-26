// Package gate runs the checks between a Builder's commits and a pull
// request: test, lint, typecheck, contract, diff size, leak scan, protected
// tests, and the tests of the repository's outside. It runs nothing on the
// base commit. The run of a branch's tests there, which shows whether a test
// command fails without the change, is a call of its own (Gate.RunOnBase), as
// is a run of the test commands alone on the branch's commit, which shows
// whether the machine can still run them (Gate.MachineTest). No gate makes
// either.
//
// What the gate runs is the Builder's code, named by a file the Builder can
// edit. So the commands are read from gate.toml at the base commit, which
// was reviewed and merged, never from the branch being judged; and each runs
// inside a boundary like a session's, with no network and no local ports, in
// a checkout the daemon made from its own, with caches of the stage's own
// (stage.go, policy.ConfineGate). Every command has a stage to itself, so
// each judges the commit as it was committed and none can prepare another's
// verdict.
//
// The boundary is what protects the machine. The verdicts protect honest
// work: a command that runs none of the repo's code (a linter, a schema
// comparison) cannot be steered by the branch, but a command that does
// (`make test`) runs whatever the branch made of it, and a Builder that
// rewrites its build to print "ok" passes. That shows in the diff, and the
// Chief's review is the backstop.
//
// Files: gate.go is the run and what it judges from the diff alone; testing.go
// reads gate.toml, or testing.md's front matter where a commit has none, and
// pattern.go their path patterns; stage.go makes a checkout and proves its
// boundary; command.go runs a command in it, and holds the run on the base;
// look.go plans that run, tells what it would do, and bounds its time;
// machine.go is the machine test, and says who can mend how a command ended;
// exec.go is `saasy gate-exec`, the gate's own process inside the boundary;
// contract.go writes the consumer notes and the pull request's contract
// section; schema.go is the breaking-change check of JSON Schema files, made
// in the gate's own process on files read from git, which runs no command.
package gate

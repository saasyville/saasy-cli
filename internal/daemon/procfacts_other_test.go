//go:build !darwin

package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Off macOS the kernel's process table is not read: every read of a
// process's facts errs, so a held run lock is an unknown, its Builder's repository busy,
// though the line names a group leader of this user's and this machine's
// record says a daemon started the run; and the session check signals no
// group, though a group left in the run's directory is there and its leader
// carries --session-id and the run's ID, as a session's does: the reason said
// is the table's. The table's darwin form is procfacts_darwin_test.go's.
// On a Mac, make vet-linux builds this test. To run it there, temporarily
// set the build constraints in procfacts_darwin.go and procfacts_darwin_test.go
// to //go:build ignore and those in procfacts_other.go and procfacts_other_test.go
// to //go:build darwin || !darwin. Run this test by name, then restore all four.
func TestOffMacOSEveryReadOfAProcessErrs(t *testing.T) {
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e70"
	procs := kernelProcs{}
	if _, err := procs.facts(os.Getpid()); err == nil {
		t.Error("the facts of the test's own process were read")
	}
	if _, err := procs.group(syscall.Getpgrp()); err == nil {
		t.Error("the test's own process group was read")
	}
	if _, err := procs.args(os.Getpid()); err == nil {
		t.Error("the command line of the test's own process was read")
	}

	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	term := filepath.Join(t.TempDir(), "term")
	group := exec.Command("/bin/sh", "-c", `trap 'echo term >> "$0"' TERM; : > "$0.ready"; while :; do sleep 0.1; done`, term, "--session-id", runID)
	group.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := group.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-group.Process.Pid, syscall.SIGKILL); _ = group.Wait() })
	await(t, logged, "the group to take the stop signal", func() bool {
		_, err := os.Lstat(term + ".ready")
		return err == nil
	})
	keepRecord(t, p, &ticket.RunRecord{
		RunID: runID, SchemaVersion: ticket.SchemaVersion, Project: "p", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: ticket.AttemptFirst,
		BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}}, Status: ticket.StatusInProgress, Unattended: true, StartedAt: time.Now(), Machine: "host-a",
	})
	takeRunLock(t, p, "b", run.LockLine(runID, group.Process.Pid, time.Now()))
	s.recheckLocks()
	if h := s.locks[p.RunLock("p", "b", runID)]; h.kind != lockUnknown || !s.lockHeldReal("b") || s.children.Count() != 0 {
		t.Errorf("the held lock: %+v, busy %v, %d adopted\n%s", h, s.lockHeldReal("b"), s.children.Count(), logged.String())
	}

	plantGroup(t, p, runID, group.Process.Pid)
	s.stopSession(runID)
	time.Sleep(300 * time.Millisecond)
	if raw, _ := os.ReadFile(term); len(raw) > 0 || syscall.Kill(-group.Process.Pid, 0) != nil || countLines(logged.String(), "is not signalled, since it is not found to be the run's session", "is not supported on") != 1 {
		t.Errorf("the session's group: signalled %v\n%s", len(raw) > 0, logged.String())
	}
}

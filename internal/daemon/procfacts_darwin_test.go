//go:build darwin

package daemon

import (
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The process facts a daemon's reconcile reads after its restart, read
// from the kernel's process table (kern.proc.pid) and checked against what
// this process knows of itself and of the children it starts: a child it
// started in a group of its own leads it, one it did not is in this
// process's group, one that has ended and is not reaped is a zombie, and a
// process ID with no process is told apart from every other answer.
func TestTheProcessFactsAreTheKernels(t *testing.T) {
	procs := kernelProcs{}
	before := time.Now()
	own, err := procs.facts(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if own.PID != os.Getpid() || own.PPID != os.Getppid() || own.PGID != syscall.Getpgrp() || own.RUID != os.Getuid() || own.EUID != os.Geteuid() || own.Zombie {
		t.Errorf("this process's facts: %+v", own)
	}
	if own.Started.IsZero() || own.Started.After(before) {
		t.Errorf("this process started at %s, which is not before %s", own.Started, before)
	}

	start := func(group bool) *exec.Cmd {
		t.Helper()
		cmd := exec.Command("sleep", "30")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: group}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd
	}
	leader := start(true)
	f, err := procs.facts(leader.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if f.PGID != f.PID || f.PPID != os.Getpid() || f.RUID != os.Getuid() || f.EUID != os.Geteuid() || f.Zombie {
		t.Errorf("a child in a group of its own: %+v", f)
	}
	// Started after this test began, to the microsecond the kernel keeps.
	if f.Started.Before(before.Truncate(time.Second)) || f.Started.After(time.Now()) || f.Started.Nanosecond()%int(time.Microsecond) != 0 {
		t.Errorf("a child started at %s; the test began at %s", f.Started, before)
	}
	member := start(false)
	if f, err := procs.facts(member.Process.Pid); err != nil || f.PGID == f.PID || f.PGID != syscall.Getpgrp() {
		t.Errorf("a child in this process's group: %+v, %v", f, err)
	}

	// Ended and not yet reaped: a zombie, still in the table under its
	// number; reaped: no such process, which the kernel answers with nothing.
	ended := exec.Command("true")
	if err := ended.Start(); err != nil {
		t.Fatal(err)
	}
	pid := ended.Process.Pid
	deadline := time.Now().Add(10 * time.Second)
	for {
		f, err := procs.facts(pid)
		if err != nil {
			t.Fatalf("a child that has ended and is not reaped: %v", err)
		}
		if f.Zombie {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child never showed as ended: %+v", f)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := ended.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := procs.facts(pid); !errors.Is(err, errNoProcess) {
		t.Errorf("a process that is gone: %v, want errNoProcess", err)
	}
}

// A command line is read past the padding after the executable's path, to a
// pointer's size from its start, and no further, so an empty argument is kept:
// in planted answers with no padding and with some, and from the kernel for
// processes started with an empty first argument, at two lengths of path.
func TestACommandLineKeepsAnEmptyFirstArgument(t *testing.T) {
	answer := func(path string, strs ...string) []byte {
		raw := binary.NativeEndian.AppendUint32(nil, 2)
		raw = append(raw, path...)
		raw = append(raw, 0)
		for (len(raw)-4)%ptrSize != 0 {
			raw = append(raw, 0)
		}
		for _, s := range strs {
			raw = append(append(raw, s...), 0)
		}
		return raw
	}
	for _, c := range []struct {
		name string
		raw  []byte
		want []string
	}{
		{"no padding", answer("/bin/ab", "", "a", "HOME=/x"), []string{"", "a"}},
		{"padding", answer("/bin/sleep", "", "30", "HOME=/x"), []string{"", "30"}},
		{"padding, no empty argument", answer("/bin/sleep", "sleep", "30", "HOME=/x"), []string{"sleep", "30"}},
		{"two empty arguments", answer("/bin/sleep", "", "", "HOME=/x"), []string{"", ""}},
	} {
		if got, err := procArgs(c.raw); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := procArgs(answer("/bin/sleep", "only one")); err == nil || !strings.Contains(err.Error(), "inside argument 2 of 2") {
		t.Errorf("an answer that ends inside an argument: %v", err)
	}

	for _, args := range [][]string{{"/bin/sleep", "", "30"}, {"/bin/bash", "", "-c", "sleep 30; :", "", "x"}} {
		cmd := exec.Command(args[0])
		cmd.Args = args[1:]
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		if got, err := (kernelProcs{}).args(cmd.Process.Pid); err != nil || !slices.Equal(got, args[1:]) {
			t.Errorf("the command line of %s started with an empty first argument: %q, %v", args[0], got, err)
		}
	}
}

// Rule 2: a process group's members and a member's command line, read from the
// kernel's process table (kern.proc.pgrp, kern.procargs2), and the session
// check over them: a group the test starts, its leader carrying --session-id
// and a run's ID as two arguments, is that run's session and no other run's; a
// command line reads as the process was started; a group that is gone has no
// live member; another user's group fails the check, and its leader's command
// line cannot be read (EINVAL).
func TestTheKernelListsAGroupAndItsCommandLines(t *testing.T) {
	const runID = "33333333-4444-4555-8666-777777777777"
	procs, s := kernelProcs{}, &server{}
	if args, err := procs.args(os.Getpid()); err != nil || len(args) == 0 || !slices.Equal(args[1:], os.Args[1:]) {
		t.Errorf("this process's command line: %q, %v; started as %q", args, err, os.Args)
	}
	const script = "sleep 30 & wait"
	cmd := exec.Command("/bin/sh", "-c", script, "stand-in", "--session-id", runID)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	leader := cmd.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-leader, syscall.SIGKILL); _ = cmd.Wait() })
	// The sleep joins the group once the shell has started it.
	sleeper := 0
	for deadline := time.Now().Add(10 * time.Second); sleeper == 0; time.Sleep(10 * time.Millisecond) {
		members, err := procs.group(leader)
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("the group's members: %+v, %v", members, err)
		}
		for _, m := range members {
			if args, err := procs.args(m.PID); err == nil && slices.Equal(args, []string{"sleep", "30"}) && m.PPID == leader {
				sleeper = m.PID
			}
		}
	}
	if args, err := procs.args(leader); err != nil || !slices.Equal(args, []string{"/bin/sh", "-c", script, "stand-in", "--session-id", runID}) {
		t.Errorf("the leader's command line: %q, %v", args, err)
	}
	if why := s.sessionWhy(leader, runID); why != "" {
		t.Errorf("the run's session: %s", why)
	}
	if why := s.sessionWhy(leader, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"); !strings.Contains(why, "does not carry") {
		t.Errorf("another run's session: %q", why)
	}

	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	if members, err := procs.group(gone.Process.Pid); err != nil || len(members) != 0 || s.sessionWhy(gone.Process.Pid, runID) != groupEmpty {
		t.Errorf("a group that is gone: %+v, %v", members, err)
	}

	// Another user's group: a system daemon, which leads a group of its own.
	for pid := 2; pid < 5000; pid++ {
		f, err := procs.facts(pid)
		if err != nil || f.RUID != 0 || f.PGID != pid || f.Zombie {
			continue
		}
		if why := s.sessionWhy(pid, runID); !strings.Contains(why, "is not this user's") {
			t.Errorf("the group of root's process %d: %q", pid, why)
		}
		if _, err := procs.args(pid); !errors.Is(err, unix.EINVAL) {
			t.Errorf("the command line of root's process %d: %v, want EINVAL", pid, err)
		}
		t.Logf("root's group %d was looked at", pid)
		return
	}
	t.Log("no group of root's was found below process 5000; the case is the fake table's")
}

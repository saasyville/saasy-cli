//go:build integration

package testutil

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What testutil's git starts, read from git's own trace of every git process,
// the receive-pack a push starts in the repository it lands in included. A
// commit, a merge, a fetch, and a push through testutil start no
// housekeeping, nor does a push into a repository NoHousekeeping gave the
// keys. The controls: the same trace shows it started where a commit's own
// -c pairs or the remote's own config turn it back on, and where a push lands
// in a repository that is not bare and holds git's defaults, each kept in the
// foreground so that it has ended when the test does.
func TestTheFixturesGitStartsNoHousekeeping(t *testing.T) {
	RequireGit(t)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	// started is what the trace holds of housekeeping since the last call.
	started := func() []string {
		t.Helper()
		raw, err := os.ReadFile(trace)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.WriteFile(trace, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "maintenance run") || strings.Contains(line, "gc --auto") {
				lines = append(lines, line)
			}
		}
		return lines
	}
	commit := func(dir, file string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		Git(t, dir, "add", "-A")
		Git(t, dir, "commit", "-q", "-m", file)
	}

	remote := BareRemote(t)
	seed := CloneOf(t, remote)
	commit(seed, "a.txt")
	Git(t, seed, "push", "-q", "origin", "main")
	other := CloneOf(t, remote)
	commit(seed, "b.txt")
	Git(t, seed, "push", "-q", "origin", "main")
	commit(other, "c.txt")
	Git(t, other, "fetch", "-q", "origin")
	Git(t, other, "merge", "-q", "--no-edit", "origin/main")
	Git(t, other, "push", "-q", "origin", "main")
	GitRepoWithCommit(t)
	if got := started(); len(got) > 0 {
		t.Errorf("testutil's git started housekeeping:\n%s", strings.Join(got, "\n"))
	}

	Git(t, other, "-c", "gc.auto=6700", "-c", "maintenance.auto=true", "-c", "gc.autoDetach=false", "commit", "-q", "--allow-empty", "-m", "control")
	if got := started(); len(got) == 0 {
		t.Error("the control: a commit with housekeeping turned back on started none that git's trace shows; the test proves nothing")
	}
	Git(t, remote, "config", "maintenance.auto", "true")
	Git(t, remote, "config", "gc.autoDetach", "false")
	Git(t, other, "push", "-q", "origin", "main")
	if got := started(); len(got) == 0 {
		t.Error("the control: a push into a remote whose own config turns housekeeping back on started none that git's trace shows; the test proves nothing")
	}

	// A push into a repository that is not bare starts receive-pack there
	// too, and its own config is the one that counts: the control has git's
	// defaults there, kept in the foreground, and NoHousekeeping stops it.
	target := GitRepoWithCommit(t)
	Git(t, target, "config", "gc.autoDetach", "false")
	Git(t, other, "push", "-q", target, "HEAD:refs/heads/pushed")
	if got := started(); len(got) == 0 {
		t.Error("the control: a push into a repository that is not bare, with git's defaults in its own config, started no housekeeping that git's trace shows; the test proves nothing")
	}
	NoHousekeeping(t, target)
	commit(other, "d.txt")
	Git(t, other, "push", "-q", target, "HEAD:refs/heads/again")
	if got := started(); len(got) > 0 {
		t.Errorf("a push into a repository whose own config NoHousekeeping wrote started housekeeping there:\n%s", strings.Join(got, "\n"))
	}
}

// traceEvent is one line of git's event trace (GIT_TRACE2_EVENT): a process
// is named by its session ID, which a process git starts extends with a slash
// and its own.
type traceEvent struct {
	Event   string   `json:"event"`
	SID     string   `json:"sid"`
	Argv    []string `json:"argv"`
	ChildID int      `json:"child_id"`
	// TRel is how long a child ran, on its child_exit, in seconds.
	TRel float64 `json:"t_rel"`
}

// readTrace is what git's event trace in file holds, one event a line, in
// the order git's processes wrote them, and the trace as read.
func readTrace(t *testing.T, file string) ([]traceEvent, []byte) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var events []traceEvent
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e traceEvent
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("a line of git's trace that cannot be read: %v\n%s", err, line)
		}
		events = append(events, e)
	}
	return events, raw
}

// housekeepingArgv reports whether a process's or a child's arguments start
// git's housekeeping.
func housekeepingArgv(argv []string) bool {
	return slices.Contains(argv, "maintenance") || slices.Contains(argv, "gc")
}

// Why the daemon checkout's fetches take the two keys (housekeepingOff in
// vcs): what a fetch into a repository starts under each option, read from
// git's event trace in the order its processes wrote it. With gc.auto=0 and
// maintenance.auto=false, nothing. With git's defaults written out and
// maintenance.autoDetach and gc.autoDetach false, one maintenance run with
// no --detach, which the fetch waits for: its every event, and those of
// whatever it starts, come before the fetch's own exit, so that nothing of it
// is left once the fetch has returned. Each row's fetch brings a new commit.
//
// The second row runs on every git saasy accepts (2.45.1, minGit in vcs), in
// every gate's integration tier, and checks only what that claim needs: git
// 2.54.0 starts `maintenance run --auto --quiet --no-detach` there; a git
// before 2.47.0 starts `maintenance run --auto --quiet` with neither --detach
// nor --no-detach, which rests on git's source (run-command.c at v2.46.0 and
// v2.47.0), and no git older than 2.54.0 has been traced here.
func TestWhatAFetchStartsUnderEachOptionForTheDaemonCheckout(t *testing.T) {
	RequireGit(t)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	source := GitRepoWithCommit(t)
	for _, c := range []struct {
		name       string
		pairs      []string
		foreground bool
	}{
		{"the two keys", []string{"-c", "gc.auto=0", "-c", "maintenance.auto=false"}, false},
		{"housekeeping in the foreground", []string{"-c", "gc.auto=6700", "-c", "maintenance.auto=true", "-c", "maintenance.autoDetach=false", "-c", "gc.autoDetach=false"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			target := GitRepoWithCommit(t)
			if err := os.WriteFile(filepath.Join(source, "next.txt"), []byte(c.name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			Git(t, source, "add", "-A")
			Git(t, source, "commit", "-q", "-m", c.name)
			if err := os.WriteFile(trace, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			Git(t, target, append(c.pairs, "fetch", "-q", source, "+refs/heads/main:refs/remotes/source/main")...)

			events, raw := readTrace(t, trace)
			fetch := slices.IndexFunc(events, func(e traceEvent) bool { return e.Event == "start" && slices.Contains(e.Argv, "fetch") })
			if fetch < 0 {
				t.Fatalf("git's trace holds no start of the fetch, and proves nothing:\n%s", raw)
			}
			sid := events[fetch].SID
			exit := slices.IndexFunc(events, func(e traceEvent) bool { return e.SID == sid && e.Event == "exit" })
			if exit < 0 {
				t.Fatalf("git's trace holds no exit of the fetch:\n%s", raw)
			}
			var children []traceEvent
			var started []string
			for _, e := range events {
				switch {
				case e.Event == "child_start" && housekeepingArgv(e.Argv):
					children = append(children, e)
				case e.Event == "start" && strings.HasPrefix(e.SID, sid+"/") && housekeepingArgv(e.Argv):
					started = append(started, e.SID)
				}
			}
			if !c.foreground {
				if len(children) > 0 || len(started) > 0 {
					t.Errorf("the fetch started housekeeping: %+v, and processes %q", children, started)
				}
				return
			}

			// The fetch's own: what the maintenance run starts in its turn is
			// held below to end before the fetch does.
			var own []traceEvent
			for _, e := range children {
				if e.SID == sid {
					own = append(own, e)
				}
			}
			if len(own) != 1 || !slices.Contains(own[0].Argv, "maintenance") || len(started) == 0 {
				t.Fatalf("the fetch's housekeeping: %+v, and processes %q; want one maintenance run the fetch started", children, started)
			}
			argv := own[0].Argv
			if !slices.Contains(argv, "--auto") || slices.Contains(argv, "--detach") {
				t.Errorf("the fetch started %q, not a maintenance run kept in the foreground", argv)
			}
			waited := slices.IndexFunc(events, func(e traceEvent) bool {
				return e.SID == sid && e.Event == "child_exit" && e.ChildID == own[0].ChildID
			})
			if waited < 0 || waited > exit {
				t.Fatalf("the fetch did not wait for its maintenance run before its exit (event %d, its exit %d)", waited, exit)
			}
			t.Logf("the fetch started %q and waited %.3fs for it", argv, events[waited].TRel)
			for i, e := range events {
				for _, run := range started {
					if (e.SID == run || strings.HasPrefix(e.SID, run+"/")) && i > exit {
						t.Errorf("the maintenance run %s, or a process it started, wrote %q after the fetch's exit", run, e.Event)
					}
				}
			}
			if !slices.ContainsFunc(events[:exit], func(e traceEvent) bool { return e.SID == started[0] && e.Event == "exit" }) {
				t.Errorf("the maintenance run %s has no exit before the fetch's", started[0])
			}
		})
	}
}

// Why the housekeeping scan refuses git remote without the keys: `git remote
// add -f` starts `git fetch` as a child, and the fetch starts git's
// maintenance run, read from git's event trace by the session IDs that name
// who started whom. With git's defaults written out, kept in the foreground
// so that the run has ended when the test does, the run is the fetch's; with
// the two keys as -c pairs on remote's own command line, which git hands the
// processes it starts, nothing of housekeeping starts. submodule is refused
// on git's source alone (builtin/submodule--helper.c at 2.54.0), not traced
// here.
func TestARemoteAddThatFetchesStartsHousekeepingInItsChild(t *testing.T) {
	RequireGit(t)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	source := BareRemote(t)
	Git(t, GitRepoWithCommit(t), "push", "-q", source, "main")
	for _, c := range []struct {
		name    string
		pairs   []string
		started bool
	}{
		{"git's defaults in the foreground", []string{"-c", "gc.auto=6700", "-c", "maintenance.auto=true", "-c", "maintenance.autoDetach=false", "-c", "gc.autoDetach=false"}, true},
		{"the two keys", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			target := GitRepoWithCommit(t)
			if err := os.WriteFile(trace, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			// Git passes the two keys before the row's own pairs.
			Git(t, target, append(c.pairs, "remote", "add", "-f", "source", source)...)

			events, raw := readTrace(t, trace)
			at := slices.IndexFunc(events, func(e traceEvent) bool { return e.Event == "start" && slices.Contains(e.Argv, "remote") })
			if at < 0 {
				t.Fatalf("git's trace holds no start of the remote add, and proves nothing:\n%s", raw)
			}
			remote := events[at].SID
			at = slices.IndexFunc(events, func(e traceEvent) bool {
				return e.Event == "start" && strings.HasPrefix(e.SID, remote+"/") && slices.Contains(e.Argv, "fetch")
			})
			if at < 0 {
				t.Fatalf("git's trace holds no fetch the remote add started, and proves nothing:\n%s", raw)
			}
			fetch := events[at].SID
			var housekeeping, byFetch []string
			for _, e := range events {
				if e.Event == "start" && housekeepingArgv(e.Argv) {
					housekeeping = append(housekeeping, e.SID+" "+strings.Join(e.Argv, " "))
					if strings.HasPrefix(e.SID, fetch+"/") {
						byFetch = append(byFetch, e.SID)
					}
				}
			}
			t.Logf("housekeeping started: %q", housekeeping)
			switch {
			case c.started && len(byFetch) == 0:
				t.Errorf("with git's defaults, the fetch the remote add started started no housekeeping that git's trace shows, and the scan's refusal of remote stands on nothing; housekeeping started: %q", housekeeping)
			case !c.started && len(housekeeping) > 0:
				t.Errorf("with the two keys on the remote add, housekeeping started: %q", housekeeping)
			}
		})
	}
}

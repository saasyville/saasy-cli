//go:build integration

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

func TestAFailedRecordsFetchKeepsTheLoginOutOfTheWarningHoldsAndStatus(t *testing.T) {
	testutil.RequireGit(t)
	w := newNightWorld(t)
	w.serving("p")
	// A file URL gives git a real address with a login and needs no network.
	missing := filepath.Join(t.TempDir(), "absent.git")
	const user, password = "made-up-user", "made-up-password"
	origin := "file://" + user + ":" + password + "@localhost" + missing
	must(t, vcs.Init(t.Context(), w.svc.Store.Dir))
	w.svc.Repo = &vcs.Repo{Dir: w.svc.Store.Dir, Held: true, Origin: origin}
	var warning string
	w.svc.Warn = func(msg string) { warning = msg }
	w.tick()
	holds, err := os.ReadFile(w.p.Holds("p"))
	must(t, err)
	h := w.wroteOfTheWork().HeldBack
	if h == nil || h.Why != holdUnpulled || !strings.Contains(h.Fault, "git fetch") {
		t.Fatalf("the fetch failed without a hold naming it: %+v", h)
	}
	_, text, raw := w.saysJSON(w.looks(), "p")
	status := onlyObject(t, raw, "projects")["held_back"].(map[string]any)
	if status["fault"] != h.Fault || !strings.Contains(warning, h.Fault) {
		t.Errorf("the fetch fault differs between %v, %q and %+v", status, warning, h)
	}
	for name, said := range map[string]string{"warning": warning, "file": string(holds), "text": text, "JSON": fmt.Sprint(raw)} {
		if strings.Contains(said, user) || strings.Contains(said, password) || !strings.Contains(said, "file://localhost"+missing) {
			t.Errorf("%s should give the address without its login: %s", name, said)
		}
	}
}

// asPiece is saasy as the daemon starts it for a piece of after-hours work: the
// real command, its files and its repository real, with a stand-in for the gate,
// whose sandbox no test has. Where the record folder holds a file mute it ends
// with no answer, once. While there is a file hold-setup its setup goes on,
// noted by a file in-setup.
func asPiece() int {
	record := os.Getenv(recordVar)
	if os.Remove(filepath.Join(record, "mute")) == nil {
		return 3
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	root, group := &cobra.Command{Use: "saasy", SilenceUsage: true}, &cobra.Command{Use: "after-hours"}
	root.PersistentFlags().StringVar(&config.RootOverride, "root", "", "")
	group.AddCommand(run.NewFailToPassCmd(&cli.Output{Stdout: os.Stdout, Stderr: os.Stderr}, func(config.Pin) run.BaseRunner {
		nightGate(record).runs(ctx, "setup", "")
		return nightGate(record)
	}))
	root.AddCommand(group)
	if root.ExecuteContext(ctx) != nil {
		return 1
	}
	return 0
}

// nightGate notes in its folder that a command runs, in-machine or in-check,
// and goes on while there is a file hold-machine or hold-check, or until it is
// stopped. A check fails on the base unless there is a file finding-<ticket>,
// and a machine test passes unless there is a file fail-machine.
type nightGate string

func (g nightGate) there(name string) bool {
	_, err := os.Lstat(filepath.Join(string(g), name))
	return err == nil
}

func (g nightGate) runs(ctx context.Context, what string, end gate.BaseEnd) []gate.BaseCommand {
	_ = os.WriteFile(filepath.Join(string(g), "in-"+what), nil, 0o644)
	for g.there("hold-"+what) && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
	}
	return []gate.BaseCommand{{Line: "sh a_test.sh", End: end}}
}

func (g nightGate) MachineTest(ctx context.Context, _ gate.Spec) (gate.MachineReport, error) {
	verdict, end := gate.MachinePassed, gate.BasePassed
	if g.there("fail-machine") {
		verdict, end = gate.MachineFailed, gate.BaseFailed
	}
	return gate.MachineReport{Verdict: verdict, Commands: g.runs(ctx, "machine", end)}, ctx.Err()
}

func (g nightGate) RunOnBase(ctx context.Context, spec gate.Spec) (gate.BaseReport, error) {
	verdict, end := gate.BaseMet, gate.BaseFailed
	if g.there("finding-" + spec.Collected.Branch.Ticket) {
		verdict, end = gate.BaseNotMet, gate.BasePassed
	}
	return gate.BaseReport{Verdict: verdict, LaidOver: []string{"a_test.sh"}, Commands: g.runs(ctx, "check", end)}, ctx.Err()
}

// night is a daemon at 03:00 of a night, whose project lists the fail-to-pass
// check, on a machine with a pin that verifies. seed is a clone of b's
// repository, and base its one commit there, which names a test command.
type night struct {
	*dispatcher
	nightGate
	seed, base, checkout string
	runs                 int
}

func newNight(t *testing.T) *night {
	t.Helper()
	remote := testutil.BareRemote(t)
	n := &night{seed: testutil.CloneOf(t, remote)}
	n.commit(t, gate.File, "test = \"sh a_test.sh\"\ntest_files = [\"*_test.sh\"]\n")
	testutil.Git(t, n.seed, "push", "-q", "origin", "main")
	n.base = testutil.GitOut(t, n.seed, "rev-parse", "HEAD")
	d := newDispatcherOn(t, []string{"b"}, map[string]string{"b": remote}, 2)
	n.dispatcher, n.nightGate = d, nightGate(d.record)
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{
		"charter.toml":                 testutil.CharterHead("sv") + testutil.CharterBuilder("b", remote, "plain") + "\n[[after_hours]]\njob = \"fail-to-pass\"\n",
		"templates/presets/plain.toml": "name = \"plain\"\nallow = []\n",
	}, "the check after hours")
	name, err := vcs.RepoName(remote)
	must(t, err)
	n.checkout = d.p.Checkout("p", name)
	must(t, os.MkdirAll(filepath.Dir(n.checkout), 0o755))
	must(t, vcs.Clone(t.Context(), remote, n.checkout))
	real, err := filepath.EvalSymlinks(d.p.Root)
	must(t, err)
	pinned := func(hash func(string) (string, error), hashed, file string) config.PinnedTool {
		write(t, filepath.Join(real, file), "a pinned file\n")
		sum, err := hash(filepath.Join(real, hashed))
		must(t, err)
		return config.PinnedTool{Version: "1.0.0", Path: filepath.Join(real, file), SHA256: sum}
	}
	write(t, filepath.Join(real, "srt", "package.json"), `{"name": "@anthropic-ai/sandbox-runtime", "version": "1.0.0"}`)
	cfg, err := config.Read(d.p)
	must(t, err)
	cfg.Projects = map[string]config.Project{"p": d.opts.Proj}
	cfg.Pin = &config.Pin{Claude: pinned(pin.HashFile, "tools/claude/1.0.0/claude", "tools/claude/1.0.0/claude"),
		Runtime: pinned(pin.HashTree, "srt", "srt/cli.js"), Node: pinned(pin.HashInterpreter, "node", "node")}
	must(t, config.Save(d.p, cfg))
	self, err := os.Executable()
	must(t, err)
	program := filepath.Join(filepath.Dir(d.program), "saasy-night")
	write(t, program, fmt.Sprintf("#!/bin/sh\n[ \"$1\" = after-hours ] || exec '%s' \"$@\"\n%s=piece %s='%s' exec '%s' \"$@\"\n", d.program, roleVar, recordVar, d.record, self))
	d.opts.Program, err = rememberProgram(program)
	must(t, err)
	d.clock.Advance(15 * time.Hour)
	d.opts.AfterHours, d.opts.localNow = cfg.Hours(), d.clock.Now
	return n
}

func write(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(text), 0o755))
}

func (n *night) commit(t *testing.T, file, text string) {
	t.Helper()
	write(t, filepath.Join(n.seed, file), text)
	testutil.Git(t, n.seed, "add", "-A")
	testutil.Git(t, n.seed, "commit", "-q", "-m", file)
}

// put makes a file of the record folder, and forget removes one.
func (n *night) put(name string) { write(n.t, filepath.Join(n.record, name), "") }

func (n *night) forget(name string) { _ = os.Remove(filepath.Join(n.record, name)) }

// merged files a done ticket whose run changed thing.txt and file on a branch
// that was merged: the run's record in the shared records and here, and its
// verified commit in the checkout.
func (n *night) merged(title, file string) *ticket.Ticket {
	n.t.Helper()
	tk, err := n.mayor.Create(n.t.Context(), ticket.Ticket{To: "b", Title: title, Status: ticket.StatusDone})
	must(n.t, err)
	branch := "agent/b/" + tk.ID + "-" + title
	testutil.Git(n.t, n.seed, "checkout", "-q", "-b", branch, n.base)
	write(n.t, filepath.Join(n.seed, "thing.txt"), title+"\n")
	n.commit(n.t, file, title+"\n")
	tip := testutil.GitOut(n.t, n.seed, "rev-parse", "HEAD")
	testutil.Git(n.t, n.checkout, "fetch", "-q", n.seed, "+"+branch+":refs/saasy/verified/"+branch)
	n.runs++
	rec := plantRecord(n.t, n.p, tk, fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-00000000000%d", n.runs), n.clock.Now().Add(time.Duration(n.runs-60)*time.Minute), func(r *ticket.RunRecord) {
		r.Status, r.Branch, r.BaseCommit, r.VerifiedCommit, r.MergedHead = ticket.StatusDone, branch, n.base, tip, tip
		r.Gate = []ticket.GateResult{{Check: gate.CheckTest, Passed: true}}
	})
	must(n.t, n.mayor.As(config.ActorSaasy, rec.RunID).WriteRun(n.t.Context(), rec))
	return tk
}

// through makes a tick a minute until cond holds, each piece ending before the
// next tick unless cond holds first.
func (n *night) through(what string, cond func() bool) {
	n.t.Helper()
	for range 40 {
		if p := n.server.children.piece(); p != nil {
			n.await("a piece to end, or "+what, func() bool { return p.hasEnded() || cond() })
		}
		if cond() {
			return
		}
		n.clock.Advance(Tick)
		n.tick()
	}
	n.t.Fatalf("the night did not come to %s\n%s", what, n.logged.String())
}

// notes are the bodies of the Architect's notes at origin.
func (n *night) notes() (bodies []string) {
	n.t.Helper()
	must(n.t, n.mayor.Refresh(n.t.Context()))
	for _, note := range (&toldWorld{t: n.t, svc: n.mayor}).notes() {
		bodies = append(bodies, note.Body)
	}
	return bodies
}

// A night over a real repository, piece by piece with the real process: the
// first call gives a ticket that needs no command its verdict and tests the
// machine, the next two check a ticket each, and the last finds nothing left.
// What was found is told once.
func TestANightChecksEveryMergedTicketAndTellsEachFindingOnce(t *testing.T) {
	n := newNight(t)
	plain, met, finding := n.merged("plain", "thing.txt"), n.merged("met", "a_test.sh"), n.merged("finding", "b_test.sh")
	n.put("finding-" + finding.ID)
	n.start()
	n.through("nothing left", func() bool { return n.server.after.nothingLeft })
	for range 3 {
		n.clock.Advance(Tick)
		n.tick()
	}
	if err := n.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	if got, notes := n.counts(plain, met, finding), n.notes(); !slices.Equal(got, []int{0, 1, 1}) || len(notes) != 1 || !strings.Contains(notes[0], finding.ID) {
		t.Errorf("the tickets were told %v times, and the Architect %q", got, notes)
	}
	for id, want := range map[string]run.FailToPassEnd{plain.ID: run.FailToPassSkipped, met.ID: run.FailToPassMet, finding.ID: run.FailToPassFinding} {
		if v, err := run.ReadFailToPassVerdict(n.p, "p", id); err != nil || v == nil || v.Verdict != want {
			t.Errorf("the verdict of %s is %+v, %v, want %q", id, v, err, want)
		}
	}
	if got := said(n.logged.String(), "job=fail-to-pass", "night=2026-10-08"); got != 4 {
		t.Errorf("%d pieces were started, want 4\n%s", got, n.logged.String())
	}
}

// The status over real repositories, beside a daemon that serves: it reads the
// charter, the lease, and the merged tickets as this machine holds them, asks
// the records' origin nothing, and leaves every file of the machine as it was.
func TestTheStatusReadsARealMachineAndWritesNothingOnIt(t *testing.T) {
	n := newNight(t)
	n.merged("waits", "a_test.sh")
	n.put("hold-machine")
	n.start()
	n.through("the machine test", func() bool { return n.there("in-machine") })
	files := func() map[string]string {
		found := map[string]string{}
		must(t, filepath.WalkDir(n.p.Root, func(path string, d os.DirEntry, err error) error {
			if err == nil {
				info, ierr := d.Info()
				if err = ierr; err == nil {
					found[path] = fmt.Sprint(info.Mode(), info.Size(), info.ModTime())
				}
			}
			return err
		}))
		return found
	}
	before := files()
	cfg, err := config.Read(n.p)
	must(t, err)
	// With no origin to ask, as in a session that has no network.
	origin := cfg.Projects["p"].RecordsRemote
	must(t, os.Rename(origin, origin+"-away"))
	st := afterHoursStatus(t.Context(), n.p, cfg, looksHere(n.p, cfg), n.opts.Machine, n.clock.Now())
	must(t, os.Rename(origin+"-away", origin))
	if after := files(); !maps.Equal(before, after) {
		t.Errorf("the status changed the machine's files, from %d to %d", len(before), len(after))
	}
	p := st.Projects[0]
	if len(st.Pieces) != 1 || st.Pieces[0].Work != run.WorkMachineTest || st.Pieces[0].Night != "2026-10-08" || !p.DaemonSays || p.HeldBack == nil || p.HeldBack.Why != holdGoing ||
		p.LastNight == nil || p.Merged == nil || p.Merged.Waiting != 1 || p.Merged.NotKnown != 0 || len(st.Unread)+len(p.Unread) != 0 {
		t.Errorf("the status is %+v, with %+v waiting", st, p.Merged)
	}
	n.forget("hold-machine")
	if err := n.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// What goes wrong in a night loses nothing: a process that ends with no answer,
// one killed in its machine test, whose failure is told before the group is
// tested again though the night has changed, and a stop of the daemon in the
// middle of a check, which counts for nothing. Meanwhile another project's
// daemon on the machine starts no run, though its tick was under way as the
// work took the lock.
func TestANightGoesOnAfterAKilledProcessAndAStopWhileAnotherProjectsRunWaits(t *testing.T) {
	n := newNight(t)
	one := n.merged("one", "a_test.sh")
	n.put("mute")
	n.put("hold-machine")
	n.start()
	began := n.clock.Now()
	n.through("the machine test", func() bool { return n.there("in-machine") })
	if said(n.logged.String(), "level=WARN", "exit status 3") != 1 || n.clock.Now().Before(began.Add(afterNothing)) {
		t.Errorf("after a process with no answer the next started at %s\n%s", n.clock.Now(), n.logged.String())
	}
	n.server.children.signalPiece(n.server.children.piece(), syscall.SIGKILL)
	n.await("the kill", n.server.children.piece().hasEnded)
	n.forget("in-machine")
	n.clock.Advance(24 * time.Hour)
	n.through("the next night's machine test", func() bool { return n.there("in-machine") })
	if notes := n.notes(); len(notes) != 1 || !strings.Contains(notes[0], one.ID) || !strings.Contains(notes[0], "2026-10-08") {
		t.Errorf("as the group is tested again the Architect was told %q", notes)
	}
	n.put("hold-check")
	n.forget("hold-machine")

	// The machine's projects share one lock: the other's root holds it by a link.
	other := newDispatcher(t, []string{"b"}, 2)
	must(t, os.Link(n.p.FailToPassLock(), other.p.FailToPassLock()))
	waits := other.file("b", "waits", false, ticket.PriorityNormal)
	other.mode(waits.ID, "claim")
	// The other daemon's tick says the charter's commit between its first look
	// at the lock and its first start.
	other.opts.serverSet = func(s *server) { other.server, s.charterSaid = s, "not read yet" }
	reads, took := "commit="+testutil.GitOut(t, other.p.Charter("p"), "rev-parse", "HEAD"), false
	other.opts.Log = slog.New(slog.NewTextHandler(writes(func(line string) {
		_, _ = other.logged.Write([]byte(line))
		if !took && strings.Contains(line, reads) {
			took = true
			n.through("the check", func() bool { return n.there("in-check") })
		}
	}), nil))
	other.start()
	// A second tick begins beside the check.
	for range 2 {
		other.tick()
	}
	if !took || other.started(waits.ID) || said(other.logged.String(), "project=p", "work=check", "ticket="+one.ID) != 1 {
		t.Errorf("beside the check, which began in its tick %v, the other project's run started %v\n%s", took, other.started(waits.ID), other.logged.String())
	}

	if err := n.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	kept, err := run.ReadFailToPassNights(n.p, "p")
	if v, verr := run.ReadFailToPassVerdict(n.p, "p", one.ID); err != nil || kept.Working != nil || len(kept.Tickets) != 0 || v != nil || verr != nil {
		t.Errorf("the check that the stop ended is kept as %+v, %v, and its verdict as %+v, %v", kept, err, v, verr)
	}
	other.tick()
	other.await("the other project's run", func() bool { return other.started(waits.ID) })
	if err := other.stop(); err != nil {
		t.Errorf("the other serve ended with: %v", err)
	}
	n.forget("hold-check")
	n.start()
	n.through("the check told", func() bool { return n.counts(one)[0] == 1 })
	if err := n.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A process let in before another one kept its failed machine test finds that
// failure once it holds the machine's lock, and begins nothing: its own test of
// the group, in the next night, would pass and clear what nobody was told.
func TestAProcessLetInBeforeAFailureWasKeptLeavesItToBeTold(t *testing.T) {
	n := newNight(t)
	one := n.merged("one", "a_test.sh")
	testutil.Git(t, n.p.Records("p"), "pull", "-q", "--ff-only", "origin", "main")
	// starts has a process of its own do a piece of the night that starts at
	// night, and gives its answer once it has ended.
	starts := func(night time.Time) (answer func() run.FailToPassWorked) {
		t.Helper()
		var printed, said bytes.Buffer
		cmd := exec.Command(n.opts.Program.Path, append(run.FailToPassArgs("p", night), "--root", n.p.Root)...)
		cmd.Stdout, cmd.Stderr = &printed, &said
		must(t, cmd.Start())
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return func() (worked run.FailToPassWorked) {
			t.Helper()
			if err := cmd.Wait(); err != nil {
				t.Fatalf("the process ended with %v\n%s", err, said.String())
			}
			must(t, json.Unmarshal(printed.Bytes(), &worked))
			return worked
		}
	}
	comesTo := func(name string) { t.Helper(); n.await(name, func() bool { return n.there(name) }) }

	n.put("fail-machine")
	n.put("hold-machine")
	first := starts(n.clock.Now())
	comesTo("in-machine")
	n.forget("in-setup")
	n.put("hold-setup")
	second := starts(n.clock.Now().Add(24 * time.Hour))
	comesTo("in-setup")
	n.forget("hold-machine")
	if got := first(); got.Did != run.DidMachineTest || got.Machine == nil || got.Machine.End != run.MachineTestNone {
		t.Fatalf("the first process did %+v", got)
	}
	n.forget("fail-machine")
	n.forget("in-machine")
	n.forget("hold-setup")
	if got := second(); got.Did != run.DidSettle || n.there("in-machine") {
		t.Errorf("the second process did %+v, and began a machine test %v", got, n.there("in-machine"))
	}
	kept, err := run.ReadFailToPassNights(n.p, "p")
	if err != nil || kept == nil || len(kept.UntoldGroups()) != 1 || kept.UntoldGroups()[0].Pending[0].Ticket != one.ID || kept.Night != "2026-10-08" {
		t.Errorf("after the second process the nights hold %+v, %v", kept, err)
	}
}

// A gate that comes while a piece goes waits for the check, though the machine has
// more lanes than one, and has its lane once that piece has ended. No other starts
// until the gate is done, and the night's work then goes on.
func TestAGateThatComesWhileAPieceGoesHasItsLaneBeforeTheNextPieceStarts(t *testing.T) {
	n := newNight(t)
	n.merged("one", "a_test.sh")
	n.put("hold-machine")
	n.start()
	n.through("the machine test", func() bool { return n.there("in-machine") })
	turn := lanes.NewCITurn(n.p, lanes.CIRealRun, lanes.PlaceHolder{Project: "other", Ticket: "ex-0000001", PID: os.Getpid(), Since: time.Now()})
	lane, standing, err := turn.Take(2)
	if err != nil || lane != nil || standing.Every == nil || standing.Every.Project != "p" || standing.Every.PID != n.server.children.piece().pid {
		t.Fatalf("while the piece goes a gate has a lane %v, and finds %+v, %v", lane != nil, standing, err)
	}
	n.forget("hold-machine")
	n.await("the piece's end", n.server.children.piece().hasEnded)
	if lane, standing, err = turn.Take(2); err != nil || lane == nil {
		t.Fatalf("once the piece has ended the gate has no lane: %+v, %v", standing, err)
	}
	for range 3 {
		n.clock.Advance(Tick)
		n.tick()
	}
	if n.server.children.piece() != nil || n.server.after.held != holdGate {
		t.Errorf("while the gate goes the next piece is held back by %q\n%s", n.server.after.held, n.logged.String())
	}
	must(t, lane.Close())
	n.through("the check", func() bool { return n.there("in-check") })
	n.through("nothing left", func() bool { return n.server.after.nothingLeft })
	if err := n.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A piece whose daemon is gone, and with it the reader of its pipes, goes on:
// what it warns of ends nothing, and what it did is kept.
func TestAPieceOfAfterHoursWorkGoesOnWithNoReaderOfItsPipes(t *testing.T) {
	n := newNight(t)
	n.merged("one", "a_test.sh")
	testutil.Git(t, n.p.Records("p"), "pull", "-q", "--ff-only", "origin", "main")
	write(t, filepath.Join(n.p.Records("p"), "runs", "0b5c1c9e-6a53-4c5e-9a55-00000000dead.json"), "{")
	reader, writer, err := os.Pipe()
	must(t, err)
	defer writer.Close()
	reader.Close()
	cmd := exec.Command(n.opts.Program.Path, append(run.FailToPassArgs("p", n.clock.Now()), "--root", n.p.Root)...)
	cmd.Stdout, cmd.Stderr = writer, writer
	err = cmd.Run()
	if kept, kerr := run.ReadFailToPassNights(n.p, "p"); kerr != nil || kept == nil || kept.Working != nil || len(kept.Groups) != 1 || kept.Groups[0].Test != run.MachineTestPassed {
		t.Errorf("the piece ended with %v and kept %+v, %v", err, kept, kerr)
	}
}

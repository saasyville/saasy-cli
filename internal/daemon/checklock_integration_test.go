//go:build integration

package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A run that is due starts on a machine where no night ever began: no lock's
// file, no folder of the check's, and none made by the daemon's looks.
func TestARunThatIsDueStartsWhereNothingOfTheCheckIsOnTheMachine(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 1)
	ready := d.file("b", "ready", false, ticket.PriorityNormal)
	d.mode(ready.ID, "claim")
	d.start()
	d.await("the run", func() bool { return d.started(ready.ID) })
	d.tick()
	for _, path := range []string{d.p.FailToPassLock(), d.p.FailToPass("p")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is on the machine: %v", path, err)
		}
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// leasedHere is a machine whose project p has its lease held by this process,
// and what `saasy serve status` prints there. Not for a parallel test: it sets
// the config root.
func leasedHere(t *testing.T) (p config.Paths, status func(asJSON bool) string) {
	t.Helper()
	remote := recordsRemote(t)
	p = machineRoot(t, remote)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects = map[string]config.Project{"p": {RecordsRemote: remote}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvHome, p.Root)
	store := &vcs.Repo{Dir: p.Records("p"), Name: "mayor", Email: "mayor@host-a", Timeout: 30 * time.Second, Held: true, Origin: remote}
	if err := (&Lease{Store: store, Machine: config.Machine(), PID: os.Getpid(), Version: "t", Now: time.Now}).Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	return p, func(asJSON bool) string {
		t.Helper()
		var stdout bytes.Buffer
		cmd := newStatusCmd(&cli.Output{Stdout: &stdout, Stderr: io.Discard, JSON: asJSON})
		cmd.SetArgs([]string{"--project", "p"})
		cmd.SetContext(t.Context())
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return stdout.String()
	}
}

// The command itself prints the machine's pause for after hours, a request that
// stands, and the daemon's own piece, and holds each in its JSON, the request
// with the start of its night.
func TestServeStatusItselfSaysThePauseTheRequestAndTheDaemonsPiece(t *testing.T) {
	p, status := leasedHere(t)
	now := time.Now().UTC().Truncate(time.Second)
	r := run.AfterHoursRequest{By: "a-person", At: now, Night: now.Add(time.Hour), Until: now.Add(5 * time.Hour)}
	piece := AfterHoursPiece{Night: "2026-10-08", Process: os.Getpid(), Since: now}
	for _, err := range []error{
		run.SetAfterHoursPause(p, run.Pause{By: "mayor", Reason: "building here", At: now}), run.SetAfterHoursRequest(p, "p", r),
		writeHolds(p.Holds("p"), HoldsWritten{At: now, PID: os.Getpid(), AfterHours: &AfterHoursWritten{Piece: &piece}}),
	} {
		must(t, err)
	}
	text := status(false)
	for _, facts := range [][]string{{"paused", "by mayor", "building here"}, {"asked for", "by a-person", r.Until.Format(time.RFC3339)}, {"being set up", piece.Night, fmt.Sprintf("process %d", piece.Process)}} {
		if countLines(text, facts...) != 1 {
			t.Errorf("serve status does not say %q on one line:\n%s", facts, text)
		}
	}
	var said struct {
		Pause   *run.Pause             `json:"after_hours_pause"`
		Request *run.AfterHoursRequest `json:"after_hours_request"`
		Piece   *AfterHoursOwnPiece    `json:"after_hours_piece"`
	}
	raw := status(true)
	if err := json.Unmarshal([]byte(raw), &said); err != nil || said.Pause == nil || said.Pause.Reason != "building here" || said.Request == nil || !said.Request.Night.Equal(r.Night) || said.Piece == nil || *said.Piece != (AfterHoursOwnPiece{piece, StageSettingUp}) {
		t.Errorf("serve status --json: %v\n%s", err, raw)
	}
}

// The command itself says what runs wait for, in its text and in its JSON,
// where a daemon of this machine holds the lease.
func TestServeStatusItselfSaysTheCheckRunsWaitFor(t *testing.T) {
	p, status := leasedHere(t)
	h := checkHolder(os.Getpid(), time.Now())
	release := holdCheckLock(t, p, holderLine(t, h))
	if countLines(status(false), h.Project, h.Ticket, p.FailToPassLock()) != 1 {
		t.Errorf("serve status beside a check:\n%s", status(false))
	}
	var said struct {
		Wait *CheckWait `json:"fail_to_pass_wait"`
	}
	if err := json.Unmarshal([]byte(status(true)), &said); err != nil || said.Wait == nil || said.Wait.Holder == nil || said.Wait.Holder.Ticket != h.Ticket {
		t.Errorf("serve status --json beside a check: %+v, %v", said.Wait, err)
	}
	release()
	if strings.Contains(status(false), p.FailToPassLock()) {
		t.Errorf("serve status with the lock free:\n%s", status(false))
	}
}

// While another project's check holds the machine's lock, the daemon starts no
// ready ticket's run, no gate-again it owes, and no shadow it owes, with room
// for each and its Builder free, and the gate-again stays owed: where the lock
// is held at the tick's first look, and where it is taken after that. Once the
// lock is free the next tick starts all three.
func TestNoRunGateAgainOrShadowStartsBesideACheck(t *testing.T) {
	for name, afterFirstLook := range map[string]bool{"held at the first look": false, "taken after it": true} {
		t.Run(name, func(t *testing.T) { nothingStartsBesideACheck(t, afterFirstLook) })
	}
}

func nothingStartsBesideACheck(t *testing.T, afterFirstLook bool) {
	d := newDispatcherOn(t, []string{"b", "c", "e", "f"}, map[string]string{"b": onApi["b"], "c": onApi["b"], "e": onApi["e"], "f": "git@example.invalid:o/f.git"}, 4)
	d.clock.Advance(inBatch.Add(time.Hour).Sub(d.clock.Now()))
	marked := d.markedClaimed("b", "c", realRun, inBatch)
	shadow := marked.ID + "-shadow"
	owed := d.file("e", "owed a gate-again", false, ticket.PriorityNormal)
	d.failedRun(owed, "33333333-4444-4555-8666-000000000026", "Run failed at pull-request.")
	ready := d.file("f", "ready", false, ticket.PriorityNormal)
	starts := []string{shadow, owed.ID, ready.ID}
	for _, id := range starts {
		d.mode(id, "claim")
	}
	set := d.opts.serverSet
	d.opts.serverSet = func(s *server) { set(s); s.owe(owed.ID) }
	var release func()
	hold := func() { release = holdCheckLock(t, d.p, holderLine(t, checkHolder(os.Getpid(), d.clock.Now()))) }
	if afterFirstLook {
		// The pick's read of the tickets is the step after the first look.
		was := listAtPick
		t.Cleanup(func() { listAtPick = was })
		listAtPick = func(ix *ticket.Index, f ticket.Filter) ([]*ticket.Entry, error) {
			if release == nil {
				hold()
			}
			return was(ix, f)
		}
	} else {
		hold()
	}
	d.start()
	d.tick()
	d.tick()
	for _, id := range starts {
		if d.started(id) {
			t.Errorf("%s was started beside the check", id)
		}
	}
	if got := d.server.owedTickets(); len(got) != 1 || got[0] != owed.ID || d.server.children.Count() != 0 {
		t.Errorf("beside the check: owed %v, %d children\n%s", got, d.server.children.Count(), d.logged.String())
	}
	release()
	d.tick()
	d.await("the run, the gate-again, and the shadow once the check was over", func() bool {
		return d.started(shadow) && d.started(owed.ID) && d.started(ready.ID)
	})
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

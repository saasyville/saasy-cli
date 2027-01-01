//go:build integration

package daemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// watchedNotes hands the daemon's notes on to its records and remembers each
// that landed there. fail, where set, fails a write before it reaches them.
type watchedNotes struct {
	noteStore
	fail   func() error
	landed []*entries.Note
}

func (n *watchedNotes) KeepStatus(ctx context.Context, ref string, content []byte) error {
	if n.fail != nil {
		if err := n.fail(); err != nil {
			return err
		}
	}
	if err := n.noteStore.KeepStatus(ctx, ref, content); err != nil {
		return err
	}
	note, err := entries.DecodeNote(content)
	if err == nil {
		n.landed = append(n.landed, note)
	}
	return err
}

// Over a daemon's whole life its note stands in this machine's records beside
// its lease, and never at origin: it says that the daemon starts, then what it
// does once the first tick has looked, then that it stops, with the runs as the
// last tick found them, and last that it has stopped and no more. A write that
// fails lands at the next tick.
func TestTheDaemonsNoteStandsInItsRecordsFromItsStartToItsStop(t *testing.T) {
	t.Setenv(config.EnvSession, "")
	d := newDispatcher(t, []string{"b"}, 1)
	notes, kept := &watchedNotes{}, d.opts.serverSet
	d.opts.serverSet = func(s *server) {
		kept(s)
		notes.noteStore, s.note.store = s.note.store, notes
	}
	records := entries.Records(d.p, "p", d.opts.Proj)
	now := func() entries.Reading { return entries.ReadHere(t.Context(), records, d.clock.Now()) }
	d.start()
	if len(notes.landed) != 2 || notes.landed[0].State != entries.Starting || notes.landed[0].Work != nil || notes.landed[1].State != entries.AtWork {
		t.Fatalf("the notes of a start: %+v", notes.landed)
	}
	if r := now(); r.Err != nil || r.Note == nil || r.NotNow != "" || r.Note.PID != os.Getpid() || r.Note.Machine != "host-a" || len(r.Note.Work.Runs) != 0 {
		t.Errorf("the note after the first tick: %+v", r)
	}

	tk := d.file("b", "a run that goes on", false, ticket.PriorityNormal)
	d.mode(tk.ID, "claim")
	fails := 0
	notes.fail = func() error { fails++; return errors.New("no space left") }
	d.tick()
	if r := now(); fails != 1 || len(r.Note.Work.Runs) != 0 {
		t.Fatalf("a note that could not be written: %d tries, %+v\n%s", fails, r, d.logged.String())
	}
	notes.fail = nil
	d.tick()
	if r := now(); len(r.Note.Work.Runs) != 1 || *r.Note.Work.Runs[0].Ticket != tk.ID || *r.Note.Work.Runs[0].Builder != "b" || r.Note.Work.Runs[0].HoldsMachineLane != entries.Yes || *r.Note.Work.Machine.Held != 1 {
		t.Errorf("the note at the tick after the failure: %+v\n%s", r.Note.Work, d.logged.String())
	}

	if refs := testutil.GitOut(t, d.remote, "for-each-ref", "--format=%(refname)"); strings.Contains(refs, "status") || !strings.Contains(refs, entries.LeaseRef) {
		t.Errorf("origin holds %q", refs)
	}
	if err := d.stop(); err != nil {
		t.Fatal(err)
	}
	last := notes.landed[len(notes.landed)-2:]
	if last[0].State != entries.Stopping || last[0].Work == nil || len(last[0].Work.Runs) != 1 || last[1].State != entries.Stopped || last[1].Work != nil {
		t.Errorf("the notes of a stop: %+v, %+v", last[0], last[1])
	}
	if r := now(); r.Note.State != entries.Stopped || r.NotNow != entries.NotNowStopped {
		t.Errorf("the note after the stop: %+v", r)
	}
	if n := testutil.GitOut(t, records.Dir, "rev-list", "--count", entries.NoteRef); n != "1" {
		t.Errorf("the note's ref holds %s notes, want the newest alone", n)
	}
	if refs := testutil.GitOut(t, d.remote, "for-each-ref", "--format=%(refname)"); strings.Contains(refs, "saasy/status") {
		t.Errorf("origin holds %q after the stop", refs)
	}
}

// Where the config does not read at the first tick, its note has the number of CI
// lanes that the daemon was handed at its start.
func TestTheFirstTicksNoteHasTheNumberOfCILanesTheDaemonWasHanded(t *testing.T) {
	t.Setenv(config.EnvSession, "")
	d := newDispatcher(t, []string{"b"}, 1)
	d.opts.CILanes = 3
	must(t, os.WriteFile(d.p.Config(), []byte("not a config"), 0o600))
	d.start()
	r := entries.ReadHere(t.Context(), entries.Records(d.p, "p", d.opts.Proj), d.clock.Now())
	must(t, d.stop())
	if r.Note == nil || r.Note.Work == nil || r.Note.Work.CI == nil || r.Note.Work.CI.Number != 3 {
		t.Errorf("the note after the first tick: %+v\n%s", r, d.logged.String())
	}
}

// Through the command: from the Architect's session `saasy serve status` gives
// the note, and exits 0 with the holds' file closed; from a terminal it prints
// with a note what it prints with none.
func TestServeStatusReadsTheNoteFromTheArchitectsSessionAlone(t *testing.T) {
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	cfg, err := config.Read(p)
	must(t, err)
	cfg.Projects = map[string]config.Project{"p": {RecordsRemote: remote}}
	must(t, config.Save(p, cfg))
	t.Setenv(config.EnvHome, p.Root)
	repo := entries.Records(p, "p", cfg.Projects["p"])
	now := time.Now()
	lease := &Lease{Store: repo, Machine: config.Machine(), PID: os.Getpid(), Version: "t", Now: func() time.Time { return now }}
	must(t, lease.Take(t.Context(), false))
	s, _, _ := daemonOver(t, p, nil)
	s.o.Now, s.lease = lease.Now, lease
	s.holds.put(&Hold{Server: config.ServerAnthropic, Account: "plan", Kind: HoldRefused, Reason: "a server's words"}, nil, s.log)
	s.sayHolds()
	both := func(session string) (said [2]string) {
		t.Helper()
		t.Setenv(config.EnvSession, session)
		for i, asJSON := range []bool{false, true} {
			var stdout bytes.Buffer
			cmd := newStatusCmd(&cli.Output{Stdout: &stdout, Stderr: &bytes.Buffer{}, JSON: asJSON})
			cmd.SetArgs([]string{"--project", "p"})
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetContext(t.Context())
			must(t, cmd.Execute())
			said[i] = stdout.String()
		}
		return said
	}
	without := both("")
	s.note.store = repo
	s.sayWork(t.Context(), false)
	if with := both(""); with != without || strings.Contains(with[1], "status_note") {
		t.Errorf("from a terminal with a note:\n%s\nwithout one:\n%s", with, without)
	}
	must(t, os.Chmod(p.Holds("p"), 0))
	session := both(config.SessionArchitect)
	stamp := entries.At(now).Format(time.RFC3339)
	testutil.SaysEach(t, "from the session", session[0], "wrote at "+stamp, "held server anthropic, account plan: refused", "the server refused its account's key or login")
	testutil.SaysEach(t, "from the session, --json", session[1], `"status_note": {`, `"written_at": "`+stamp, `"now": true`, `"holds": null`)
	if strings.Contains(session[0]+session[1], "a server's words") || strings.Contains(session[0], "could not be read") {
		t.Errorf("from the session:\n%s\n%s", session[0], session[1])
	}
}

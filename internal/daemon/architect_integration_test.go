//go:build integration

package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// architect is the Architect's session's service on the daemon's machine:
// over the clone of the daemon's records folder at its fixed place, never
// pushed.
func (d *dispatcher) architect() *ticket.Service {
	d.t.Helper()
	clone := d.p.ArchitectRecords("p")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(context.Background(), d.p.Records("p"), clone); err != nil {
		d.t.Fatal(err)
	}
	ix, err := ticket.OpenIndex(d.p.ArchitectIndex("p"))
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { ix.Close() })
	svc := &ticket.Service{
		Project: "p", Prefix: "sv", Store: ticket.Store{Dir: clone}, Index: ix,
		Actor: "architect", Machine: "host-a", Builders: d.builder, Architect: true,
		Repo: &vcs.Repo{Dir: clone, Name: "architect", Email: "architect@host-a", Timeout: 30 * time.Second, Held: true, Origin: d.p.Records("p"), NoPush: true},
		Warn: func(msg string) { d.t.Log("architect:", msg) },
	}
	if err := svc.Repo.Guard(context.Background()); err != nil {
		d.t.Fatal(err)
	}
	return svc
}

// A ticket filed in the Architect's clone reaches main and origin within one
// tick and starts a run in that tick; a clone whose branch holds what the
// records may not is refused, said once until its branch moves, and holds
// nothing else up; mended, it is taken again.
func TestTheDaemonTakesTheArchitectsRecords(t *testing.T) {
	// The session variable in the daemon's own environment reaches no
	// child: a run works in the machine's records whatever the daemon was
	// started with.
	t.Setenv(config.EnvSession, config.SessionArchitect)
	d := newDispatcher(t, []string{"b"}, 2)
	d.start()
	session := d.architect()
	ctx := context.Background()
	if err := session.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	mine, err := session.Create(ctx, ticket.Ticket{To: "b", Title: "from the session"})
	if err != nil {
		t.Fatal(err)
	}
	d.mode(mine.ID, "claim")
	// Nothing woke the daemon: the session cannot signal it. The next tick
	// takes the clone, pushes, and picks the ticket.
	d.tick()
	d.await("the session's ticket to start", func() bool { return d.started(mine.ID) })
	if !strings.Contains(d.logged.String(), "the Architect's records taken") {
		t.Errorf("the take was not logged:\n%s", d.logged.String())
	}
	// The fake writes its environment after its arguments, through a
	// pipeline: waited for. Its secrets are on its pipe.
	if env, pipe := d.childSecrets(mine.ID); env != "" || !strings.Contains(pipe, `"ANTHROPIC_API_KEY":"login-token-of-twenty-chars"`) || !strings.Contains(pipe, `"GH_TOKEN":"github-token-of-twenty-chars"`) {
		t.Errorf("the child's environment: %q; want no secret and no session variable, the two secrets on its pipe", env)
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := d.mayor.Store.ReadTicket(mine.ID); err != nil || got.Title != "from the session" {
		t.Errorf("the session's ticket at origin, from the other machine: %+v, %v", got, err)
	}
	d.finish(mine.ID)

	// A commit the records may not hold refuses the take, once in the log,
	// however many ticks; a ticket filed after it in the clone waits with
	// it; the Chief's tickets go on being run.
	if err := os.WriteFile(filepath.Join(session.Store.Dir, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, session.Store.Dir, "add", "-A")
	testutil.Git(t, session.Store.Dir, "commit", "-q", "-m", "notes")
	bad := testutil.GitOut(t, session.Store.Dir, "rev-parse", "HEAD")
	waiting, err := session.Create(ctx, ticket.Ticket{To: "b", Title: "waits behind the bad commit"})
	if err != nil {
		t.Fatal(err)
	}
	d.mode(waiting.ID, "claim")
	tb := d.file("b", "the Chief's", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	for i := 0; i < 3; i++ {
		d.tick()
	}
	d.await("the Chief's ticket to start", func() bool { return d.started(tb.ID) })
	if d.started(waiting.ID) {
		t.Fatal("a ticket behind a refused commit was started")
	}
	log := d.logged.String()
	if n := strings.Count(log, "the Architect's records are refused"); n != 1 {
		t.Errorf("the refusal was said %d times:\n%s", n, log)
	}
	if !strings.Contains(log, "adds notes.md, which is not a record") || !strings.Contains(log, "its branch at") {
		t.Errorf("the refusal names the branch and the path:\n%s", log)
	}
	d.finish(tb.ID)

	// Mended: the clone's branch moved off the bad commit (by hand, as the
	// refusal says: here a reset, since the test may run git in the clone),
	// the waiting ticket refiled; the next tick takes it and says so.
	testutil.Git(t, session.Store.Dir, "reset", "-q", "--hard", bad+"~1")
	if err := session.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	again, err := session.Create(ctx, ticket.Ticket{To: "b", Title: "refiled"})
	if err != nil {
		t.Fatal(err)
	}
	d.mode(again.ID, "claim")
	d.tick()
	d.await("the refiled ticket to start", func() bool { return d.started(again.ID) })
	if !strings.Contains(d.logged.String(), "the Architect's records are taken again") {
		t.Errorf("the mend was not logged:\n%s", d.logged.String())
	}
	d.finish(again.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The daemon's take judges a change of a blocked task's Builder from the
// Architect's clone by the threshold the charter gives the Builder the
// records name: a task blocked at round 3 of a Builder whose
// rounds_before_approval is 3 does not wait, and its change is taken; one
// blocked at round 2 of a Builder whose rounds_before_approval is 1 waits,
// and its change is refused, naming the ticket and that threshold.
func TestTheDaemonsTakeJudgesTheWaitByTheCharter(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	text, err := os.ReadFile(filepath.Join(d.p.Charter("p"), "charter.toml"))
	if err != nil {
		t.Fatal(err)
	}
	toml := strings.Replace(string(text), "[builders.b]\n", "[builders.b]\nrounds_before_approval = 3\n", 1)
	toml = strings.Replace(toml, "[builders.c]\n", "[builders.c]\nrounds_before_approval = 1\n", 1)
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": toml}, "the thresholds")
	ctx := context.Background()
	// blocked files a task of builder from the Chief's machine and leaves it
	// blocked at round rounds, as the poll's write leaves one.
	blocked := func(builder string, rounds int) *ticket.Ticket {
		tk := d.file(builder, "asked again", false, ticket.PriorityNormal)
		if _, err := d.mayor.Update(ctx, tk.ID, "by hand", func(x *ticket.Ticket) error { x.Status, x.Rounds = ticket.StatusBlocked, rounds; return nil }); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	free, held := blocked("b", 3), blocked("c", 2)
	d.start()
	session := d.architect()
	if err := session.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// readdressed changes a ticket's to in the clone and has the daemon take
	// it, returning the ticket as origin then holds it.
	readdressed := func(id, to string) *ticket.Ticket {
		if _, err := session.Update(ctx, id, "to "+to, func(x *ticket.Ticket) error { x.To = to; return nil }); err != nil {
			t.Fatal(err)
		}
		d.tick()
		if err := d.mayor.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := d.mayor.Store.ReadTicket(id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := readdressed(free.ID, "c"); got.To != "c" || got.Status != ticket.StatusBlocked {
		t.Errorf("a blocked task within its Builder's threshold, readdressed in the clone: %+v\n%s", got, d.logged.String())
	}
	if got := readdressed(held.ID, "b"); got.To != "c" {
		t.Errorf("a waiting task readdressed in the clone was taken: %+v", got)
	}
	if log := d.logged.String(); !strings.Contains(log, "the Architect's records are refused") || !strings.Contains(log, "which changes ticket "+held.ID+"'s to from c to b, and the records hold it blocked at round 2, past its Builder c's rounds_before_approval of 1") {
		t.Errorf("the refusal's log line:\n%s", log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The daemon's log line of a refused take carries the refusal's own way
// out: a conflicts/ file in the clone, of a ticket the clone holds (of one
// it lacks, resolve cannot run), names resolve in the clone, and not the
// fresh clone a wrong path is told to make.
func TestTheDaemonsLogSaysTheRefusalsWayOut(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	d.start()
	session := d.architect()
	if err := session.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	mine, err := session.Create(context.Background(), ticket.Ticket{To: "b", Title: "the session's"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(session.Store.Dir, "conflicts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(session.Store.Dir, "conflicts", mine.ID+".json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, session.Store.Dir, "add", "-A")
	testutil.Git(t, session.Store.Dir, "commit", "-q", "-m", "a conflict")
	d.tick()
	log := d.logged.String()
	if !strings.Contains(log, "the Architect's records are refused") || !strings.Contains(log, "`saasy ticket resolve "+mine.ID+" --keep local|remote` in the Architect's session") || strings.Contains(log, "charter sync") {
		t.Errorf("the refusal's log line:\n%s", log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

//go:build integration

package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// saidAtOrigin are the machine's comments on ticket id that carry no run, as
// origin holds them, read from the Chief's clone.
func (d *dispatcher) saidAtOrigin(id string) []ticket.Comment {
	d.t.Helper()
	if err := d.mayor.Refresh(context.Background()); err != nil {
		d.t.Fatal(err)
	}
	tk, err := d.mayor.Store.ReadTicket(id)
	if err != nil {
		d.t.Fatal(err)
	}
	var said []ticket.Comment
	for _, c := range tk.Comments {
		if c.Author == config.ActorSaasy && c.Run == "" {
			said = append(said, c)
		}
	}
	return said
}

// counts are how many machine's comments each ticket holds at origin.
func (d *dispatcher) counts(tks ...*ticket.Ticket) []int {
	var n []int
	for _, tk := range tks {
		n = append(n, len(d.saidAtOrigin(tk.ID)))
	}
	return n
}

// A Builder's turn passed over, its account's secret not found at the
// daemon's start, is said at origin, as the machine with no run, once; a
// project's pause, a Builder's pause, and a problem of the whole project (the
// program file changed, said in serve status while it stands) keep the reason
// unsaid again after. Another machine's write landing between the pick and
// the write writes nothing, and the next tick judges afresh. A stop during a
// write waits for it, within a retry's bound. A daemon started again says
// each standing reason once more, and so does one on another machine that
// takes the lease; a lease found lost at the tick's start writes nothing.
func TestAHeldTurnIsSaidAtOriginOnceAndOnceMoreByEachDaemon(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c", "e", "f"}, 4)
	d.opts.Secrets.Accounts = nil
	ctx := context.Background()
	tb := d.file("b", "b's", false, ticket.PriorityNormal)
	d.start()
	said := d.saidAtOrigin(tb.ID)
	if len(said) != 1 || said[0].Run != "" || !strings.HasPrefix(said[0].Text, "host-a passes this ticket over at its turn: Builder b, on account anthropic."+testutil.ClaudeAccountName+": its account's secret was not found when the daemon started") || strings.Contains(said[0].Text, testutil.ClaudeSecret) {
		t.Fatalf("the comment at origin: %+v\n%s", said, d.logged.String())
	}
	d.tick()

	// Pauses and a project problem keep the reason, unsaid again.
	if _, err := d.mayor.Pause(ctx, "a pause while a reason stands"); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if _, err := d.mayor.Unpause(ctx); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if err := run.SetPause(d.p, "p", run.Pause{Builder: "b", By: "mayor", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if _, err := run.ClearPause(d.p, "p", "b"); err != nil {
		t.Fatal(err)
	}
	d.tick()
	program, err := os.ReadFile(d.program)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.program, append(program, '\n'), 0o755); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if w, err := ReadHolds(d.p, "p"); err != nil || len(w.Problems) != 1 || w.Problems[0].Kind != problemStale || len(w.PassedOver) != 1 {
		t.Errorf("serve status's view while the program file changed: %+v, %v", w, err)
	}
	if err := os.WriteFile(d.program, program, 0o755); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if n := d.counts(tb); n[0] != 1 {
		t.Fatalf("a reason over pauses and a problem was said %d times\n%s", n[0], d.logged.String())
	}

	// Another machine's write between the pick and the write.
	tc := d.file("c", "c's", false, ticket.PriorityNormal)
	was := sayOnTicket
	t.Cleanup(func() { sayOnTicket = was })
	sayOnTicket = func(svc *ticket.Service, ctx context.Context, id string, version int, text string) (*ticket.Ticket, error) {
		sayOnTicket = was
		if _, err := d.mayor.Comment(ctx, id, "the Chief's word, meanwhile"); err != nil {
			t.Error(err)
		}
		return was(svc, ctx, id, version, text)
	}
	d.tick()
	if n := d.counts(tc); n[0] != 0 || !strings.Contains(d.logged.String(), "it moved since, so nothing was commented") {
		t.Fatalf("a write after another machine's: %d comments\n%s", n[0], d.logged.String())
	}
	d.tick()
	if n := d.counts(tc); n[0] != 1 {
		t.Fatalf("the next tick's judgement: %d comments", n[0])
	}

	// A stop during a write.
	te := d.file("e", "e's", false, ticket.PriorityNormal)
	writing, stopped := make(chan struct{}), make(chan struct{})
	sayOnTicket = func(svc *ticket.Service, ctx context.Context, id string, version int, text string) (*ticket.Ticket, error) {
		sayOnTicket = was
		close(writing)
		<-stopped
		return was(svc, ctx, id, version, text)
	}
	go func() { d.ticker.ticks <- d.clock.Now() }()
	<-writing
	d.cancel(errors.New("the test stops it during a write"))
	time.Sleep(100 * time.Millisecond)
	close(stopped)
	select {
	case err := <-d.done:
		if err != nil {
			t.Errorf("serve ended with: %v", err)
		}
	case <-time.After(retryTimeout):
		t.Fatal("the stop did not end within a retry's bound")
	}
	if n := d.counts(te); n[0] != 1 {
		t.Fatalf("the write in hand at the stop: %d comments", n[0])
	}

	// A daemon started again says each standing reason once more, one a tick.
	d.ticker = newTicker()
	d.opts.Ticks = d.ticker.ticks
	d.opts.afterTick = func() { d.ticker.done <- struct{}{} }
	d.start()
	for range 4 {
		d.tick()
	}
	if n := d.counts(tb, tc, te); n[0] != 2 || n[1] != 2 || n[2] != 2 {
		t.Fatalf("after a restart: %v comments", n)
	}
	if err := d.stop(); err != nil {
		t.Fatal(err)
	}

	// The lease moving to another machine: its daemon says each once more.
	other := machineRoot(t, d.remote)
	toml := testutil.CharterHead("sv")
	for _, b := range d.builder {
		toml += testutil.CharterBuilder(b, "git@example.invalid:o/"+b+".git", "go")
	}
	for _, b := range d.builder {
		toml += testutil.ShadowBatch(b)
	}
	testutil.Charter(t, other.Charter("p"), toml)
	moved := newTicker()
	d.opts.Paths, d.opts.Machine, d.opts.Ticks = other, "host-c", moved.ticks
	d.opts.afterTick = func() { moved.done <- struct{}{} }
	d.ticker = moved
	d.start()
	for range 4 {
		d.tick()
	}
	if n := d.counts(tb, tc, te); n[0] != 3 || n[1] != 3 || n[2] != 3 {
		t.Fatalf("after the lease moved: %v comments", n)
	}
	if last := d.saidAtOrigin(tb.ID); !strings.HasPrefix(last[2].Text, "host-c passes this ticket over") {
		t.Errorf("the other machine's comment: %q", last[2].Text)
	}

	// A lease found lost at the tick's start writes nothing.
	tf := d.file("f", "f's", false, ticket.PriorityNormal)
	cOther := newClock()
	cOther.Advance(d.clock.Now().Sub(newClock().Now()) + LeaseFor)
	taker := &Lease{Store: d.mayor.Repo, Machine: "host-b", PID: 9, Version: "t", Now: cOther.Now}
	if err := taker.Take(ctx, true); err != nil {
		t.Fatal(err)
	}
	d.clock.Advance(RenewEvery)
	d.tick()
	select {
	case err := <-d.done:
		if !errors.Is(err, ErrLeaseLost) {
			t.Errorf("serve ended with: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("serve did not end on its lost lease")
	}
	if n := d.counts(tf); n[0] != 0 {
		t.Errorf("a tick that found the lease lost wrote %d comments", n[0])
	}
}

// A daemon's start writes its view empty, the Builders passed over and the
// problems among it, over what a daemon before it wrote, before its first
// tick's pick; that tick then writes the Builder it passes over.
func TestTheStartWritesTheViewEmptyOverAnEarlierDaemons(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 1)
	d.opts.Secrets.Accounts = nil
	before := HoldsWritten{At: d.clock.Now(), PID: 1, Holds: []Hold{},
		PassedOver: []PassedOver{{Builder: "b", Kind: waitKeyRefused, Reason: "an earlier daemon's", Since: d.clock.Now(), Tickets: []string{"ex-1234567"}}},
		Problems:   []Problem{{Kind: problemStale, Said: "an earlier daemon's", Since: d.clock.Now(), Found: d.clock.Now()}}}
	if err := writeHolds(d.p.Holds("p"), before); err != nil {
		t.Fatal(err)
	}
	watch := &holdsWatch{p: d.p, next: d.logged}
	d.opts.Log = slog.New(slog.NewTextHandler(watch, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tb := d.file("b", "b's", false, ticket.PriorityNormal)
	d.start()
	if i, at := watch.first(`msg="a Builder's tickets are not picked"`); i < 0 || at.pid != os.Getpid() || at.view != 0 {
		t.Errorf("at the first tick's pick the holds file held process %d's with %d passed over and problems; want this process's (%d) with none\n%s", at.pid, at.view, os.Getpid(), d.logged.String())
	}
	if w, err := ReadHolds(d.p, "p"); err != nil || len(w.PassedOver) != 1 || len(w.PassedOver[0].Tickets) != 1 || w.PassedOver[0].Tickets[0] != tb.ID || len(w.Problems) != 0 {
		t.Errorf("after the first tick: %+v, %v", w, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// saasy serve status itself says, of a Sign in with ChatGPT that lets its
// Builders run in the background, that the sign-in lets them, and no longer
// that they run, which a hold or a pass of the daemon's may keep them from.
func TestServeStatusSaysWhetherTheSignInLetsItsBuildersRunInTheBackground(t *testing.T) {
	remote := recordsRemote(t)
	p := machineRoot(t, remote)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects = map[string]config.Project{"p": {RecordsRemote: remote}}
	cfg.Accounts[config.ServerOpenAI] = map[string]config.Account{"plan": {Kind: config.AccountSubscription}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	folder := credentials.For(p, cfg)
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	if err := folder.KeepChatGPT(t.Context(), "plan", planSignIn(at, at.Add(time.Hour)), planTokens); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvHome, p.Root)
	var stdout bytes.Buffer
	cmd := newStatusCmd(&cli.Output{Stdout: &stdout, Stderr: &bytes.Buffer{}})
	cmd.SetArgs([]string{"--project", "p"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetContext(t.Context())
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	said := stdout.String()
	if !strings.Contains(said, "chatgpt account openai.plan: signed in ") || !strings.Contains(said, "; the sign-in lets its Builders run on the plan in the background\n") || strings.Contains(said, "; its Builders run on the plan in the background") {
		t.Errorf("serve status's line of a sign-in that lets its Builders run:\n%s", said)
	}
}

// A shadow passed over, its Builder's account not in this machine's config,
// on a ticket whose real run goes on this machine: the run's claim at origin,
// and its next move kept in the records here, unpushed, since origin was away
// when the run made it. The tick's comment lands at origin carrying the kept
// move, and the run's next move is not refused by it. The write alone is
// internal/ticket/atorigin_integration_test.go's row of a comment beside a
// run's kept move.
func TestAShadowsCommentBesideAKeptMoveOfItsRealRunHereCarriesTheMove(t *testing.T) {
	d, _ := shadowWorld(t, "", batchOf("c", 1), "b", "c")
	text := testutil.CharterHead("sv") + testutil.CharterBuilder("b", onApi["b"], "go") + strings.Replace(testutil.CharterBuilder("c", onApi["b"], "go"), `account = "`+testutil.ClaudeAccountName+`"`, `account = "elsewhere"`, 1) + batchOf("c", 1)
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": text}, "c on an account this machine lacks")
	ctx := context.Background()
	tk := d.file("b", "b's, shadowed by c", false, ticket.PriorityNormal)
	if _, err := d.mayor.Update(ctx, tk.ID, "the Architect's mark", func(x *ticket.Ticket) error { x.Shadow = "c"; return nil }); err != nil {
		t.Fatal(err)
	}
	d.mode(tk.ID, "claim")
	d.start()
	d.await("the real run's start", func() bool { return d.started(tk.ID) })
	if n := d.counts(tk); n[0] != 0 {
		t.Fatalf("a comment before the real run's claim: %d", n[0])
	}

	// The real run's moves, as it makes them in this machine's records.
	runner := d.server.svc.As(config.ActorSaasy, fakeRunID)
	rec := &ticket.RunRecord{RunID: fakeRunID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Level: batchLevel, StartedAt: inBatch, Machine: "host-a",
		BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40), Gate: []ticket.GateResult{}}}
	if _, err := runner.Transition(ctx, tk.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", rec); err != nil {
		t.Fatal(err)
	}
	back := d.awayAndBack()
	moved, err := runner.Transition(ctx, tk.ID, []string{ticket.StatusClaimed}, ticket.StatusInProgress, "", rec)
	back()
	if err != nil {
		t.Fatal(err)
	}
	atOrigin := func() *ticket.Ticket {
		t.Helper()
		if err := d.mayor.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := d.mayor.Store.ReadTicket(tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := atOrigin(); got.Status != ticket.StatusClaimed {
		t.Fatalf("the run's move reached origin, which was away: %s", got.Status)
	}

	d.clock.Advance(RenewEvery)
	d.tick()
	said := d.saidAtOrigin(tk.ID)
	if len(said) != 1 || !strings.HasPrefix(said[0].Text, "host-a does not start this ticket's shadow: Builder c, on account anthropic.elsewhere: its account is not in this machine's config") {
		t.Fatalf("the shadow's comment at origin: %+v\n%s", said, d.logged.String())
	}
	if got := atOrigin(); got.Status != ticket.StatusInProgress || got.Version != moved.Version+1 || got.Comments[len(got.Comments)-1].Text != said[0].Text {
		t.Errorf("origin after the shadow's comment: %s at version %d (want %d), %+v", got.Status, got.Version, moved.Version+1, got.Comments)
	}
	if _, err := runner.Transition(ctx, tk.ID, []string{ticket.StatusInProgress}, ticket.StatusVerifying, "", rec); err != nil {
		t.Errorf("the run's next move after the shadow's comment: %v", err)
	}
	if got := atOrigin(); got.Status != ticket.StatusVerifying {
		t.Errorf("origin after the run's next move: %s", got.Status)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// On a shadowed ticket, the comments of a gate-again passed over and of its
// shadow's own refusal move its version, and end no wait of the shadow's; a
// person's comment has it tried once more, and refused the same way it waits
// again, which is said once more.
func TestAShadowHeldAtItsVersionIsTriedOnceMoreAfterAComment(t *testing.T) {
	d, _ := shadowWorld(t, "", batchOf("c", 1), "b", "c")
	text := testutil.CharterHead("sv") + strings.Replace(testutil.CharterBuilder("b", onApi["b"], "go"), `account = "`+testutil.ClaudeAccountName+`"`, `account = "elsewhere"`, 1) + testutil.CharterBuilder("c", onApi["b"], "go") + batchOf("c", 1)
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": text}, "b on an account this machine lacks")
	ctx := context.Background()
	tk := d.file("b", "b's, shadowed by c", false, ticket.PriorityNormal)
	if _, err := d.mayor.Update(ctx, tk.ID, "the Architect's mark", func(x *ticket.Ticket) error { x.Shadow = "c"; return nil }); err != nil {
		t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: realRun, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Level: batchLevel, StartedAt: inBatch, Machine: "host-a",
		BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40), Gate: []ticket.GateResult{}}}
	own := d.mayor.As(config.ActorSaasy, realRun)
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(ctx, tk.ID, []string{step[0]}, step[1], "", rec); err != nil {
			t.Fatal(err)
		}
	}
	rec.Failure = &ticket.RunFailure{Stage: run.StageGate, Reason: "a check failed"}
	if _, err := own.Transition(ctx, tk.ID, []string{ticket.StatusInProgress}, ticket.StatusFailed, "failed at its gate", rec); err != nil {
		t.Fatal(err)
	}
	// Its gate-again owed, whose comment is written after the shadow's first
	// start.
	if _, err := own.Update(ctx, tk.ID, "a gate-again owed", func(x *ticket.Ticket) error { x.GateAgainOwed = realRun; return nil }); err != nil {
		t.Fatal(err)
	}
	key := tk.ID + "-shadow"
	starts := func() int {
		return strings.Count(d.logged.String(), `msg="shadow started" ticket=`+tk.ID)
	}
	const ofGate, ofShadow = "host-a does not start the gate-again this ticket is owed: Builder b, on account anthropic.elsewhere: its account is not in this machine's config", "host-a did not start this ticket's shadow: Builder c: its shadow was refused before it started: "
	d.start()
	for i, want := range [][]string{{ofGate, ofShadow}, {ofGate, ofShadow, ofShadow}} {
		d.await("the shadow's refusal", func() bool { return d.server.backedOff(keyOf(tk.ID, true)) })
		for range 5 {
			d.tick()
		}
		if _, err := os.Lstat(filepath.Join(d.record, "args-"+key)); err != nil || starts() != i+1 || strings.Count(d.logged.String(), "shadow refused before it started") != i+1 {
			t.Errorf("the shadow started %d times, want %d\n%s", starts(), i+1, d.logged.String())
		}
		said := d.saidAtOrigin(tk.ID)
		if !slices.EqualFunc(said, want, func(c ticket.Comment, begins string) bool { return strings.HasPrefix(c.Text, begins) }) {
			t.Errorf("the comments on the shadowed ticket: %+v\nwant %q", said, want)
		}
		if i == 0 {
			if _, err := d.mayor.Comment(ctx, tk.ID, "mended"); err != nil {
				t.Fatal(err)
			}
			d.tick()
		}
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

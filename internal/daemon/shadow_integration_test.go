//go:build integration

package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// onApi are four Builders' remotes: b, c, and f on one repository, c's
// spelled another way, and e on another.
var onApi = map[string]string{"b": "git@example.invalid:o/api.git", "c": "https://example.invalid/O/api", "f": "git@example.invalid:o/api.git", "e": "git@example.invalid:o/e.git"}

// The runs of the shadow test: the real run, and the shadow's tries.
const realRun = "55555555-6666-4777-8888-999999999900"

// claimedIn is a real run's record as its claim leaves it for a shadow: its
// base commit known, its level, copied from its ticket, batchLevel, and
// started inside the batch of its shadow's Builder (inBatch).
func claimedIn(r *ticket.RunRecord) {
	r.BaseCommit, r.StartedAt, r.Level = strings.Repeat("a", 40), inBatch, batchLevel
}

// inBatch is inside the batches of the fixture's charter, which open on the
// day its roster opens every entry on (testutil.ShadowBatch), after the
// dispatcher's clock; batchLevel is among their levels.
var inBatch = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

const batchLevel = 3

// batchOf is the text of a [[shadow_batch]] of builder's at every level,
// open from the day the fixture's roster opens every entry on, with room for
// count tickets.
func batchOf(builder string, count int) string {
	return strings.Replace(testutil.ShadowBatch(builder), "count = 10", fmt.Sprint("count = ", count), 1)
}

var shadowTries = []string{"55555555-6666-4777-8888-999999999901", "55555555-6666-4777-8888-999999999902", "55555555-6666-4777-8888-999999999903"}

// shadowEnds writes what the shadow runID of tk, by c, leaves as it ends, as
// the run writes it: its record alone in the records, at status, failed at
// its session on the server's trouble where vendor is set, and this machine's
// copy; then gives the stand-in its result and ends it.
func (d *dispatcher) shadowEnds(tk *ticket.Ticket, runID, status string, vendor bool) {
	d.t.Helper()
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: status, Level: batchLevel, StartedAt: d.clock.Now(),
		BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: realRun, Gate: []ticket.GateResult{}}}
	if status == ticket.StatusFailed {
		rec.Failure = &ticket.RunFailure{Stage: run.StageSession, Reason: "the session ended"}
		if vendor {
			rec.SessionEnd = ticket.SessionServer
		}
	}
	if err := d.server.svc.As(config.ActorSaasy, runID).WriteRun(context.Background(), rec); err != nil {
		d.t.Fatal(err)
	}
	keepRecord(d.t, d.p, rec)
	key := tk.ID + "-shadow"
	if err := os.WriteFile(filepath.Join(d.record, "result-"+key), []byte(fmt.Sprintf("{\n  \"run_id\": %q,\n  \"ticket\": %q,\n  \"status\": %q\n}\n", runID, tk.ID, status)), 0o644); err != nil {
		d.t.Fatal(err)
	}
	d.end(key)
}

// shadowWorld is a dispatcher of builders on one repository and one entry
// (testutil.CharterBuilder's), a cap of three, and its clock an hour past
// inBatch, so that a batch counts the shadows it starts; where head or
// batches are set, its charter is committed again with head's lines at its
// top and batches' tables after the Builders', no batch but those. reads
// counts its reads of an account's usage on the machine, each through the
// server's own (server.usageRead).
func shadowWorld(t *testing.T, head, batches string, builders ...string) (d *dispatcher, reads *atomic.Int32) {
	t.Helper()
	remotes, toml := map[string]string{}, testutil.CharterHead("sv")+head
	for _, b := range builders {
		remotes[b] = onApi["b"]
		toml += testutil.CharterBuilder(b, remotes[b], "go")
	}
	toml += batches
	d = newDispatcherOn(t, builders, remotes, 3)
	d.clock.Advance(inBatch.Add(time.Hour).Sub(d.clock.Now()))
	if head != "" || batches != "" {
		testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": toml}, "the shadows' world")
	}
	reads = &atomic.Int32{}
	set := d.opts.serverSet
	d.opts.serverSet = func(s *server) {
		set(s)
		s.usageRead = func(config.AccountKey) { reads.Add(1) }
	}
	return d, reads
}

// markedClaimed files a ticket of builder's marked to be shadowed by shadow,
// and writes its real run runID to the records from the Chief's clone, as
// another machine's run leaves it: its claim, its base commit known, its
// level batchLevel, started at started, and its ticket in review.
func (d *dispatcher) markedClaimed(builder, shadow, runID string, started time.Time) *ticket.Ticket {
	d.t.Helper()
	ctx := context.Background()
	tk := d.file(builder, builder+"'s, shadowed by "+shadow, false, ticket.PriorityNormal)
	if _, err := d.mayor.Update(ctx, tk.ID, "the Architect's mark", func(x *ticket.Ticket) error { x.Shadow = shadow; return nil }); err != nil {
		d.t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Level: batchLevel, StartedAt: started, Machine: "host-b",
		BuilderPart: ticket.BuilderPart{Builder: builder, BaseCommit: strings.Repeat("a", 40), Gate: []ticket.GateResult{}}}
	own := d.mayor.As(config.ActorSaasy, runID)
	steps := []string{ticket.StatusReady, ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying, ticket.StatusInReview}
	for i := 1; i < len(steps); i++ {
		if steps[i] == ticket.StatusInReview {
			rec.PRURL = "https://example.invalid/pr/9"
		}
		if _, err := own.Transition(ctx, tk.ID, []string{steps[i-1]}, steps[i], "", rec); err != nil {
			d.t.Fatal(err)
		}
	}
	return tk
}

// The batches' limits through startShadows's wiring, no book handed in, under
// a charter that still writes shadows_per_window = 1. Two tickets of b's,
// both marked for c, whose batch has room for one: one shadow starts, which
// the daemon's own book counts before its record lands, and the other is said
// not owed once, the batch full, however many ticks pass; the account's usage
// on the machine is read for the one that started alone. Once the first
// shadow has ended, its record landed, a charter of another commit gives the
// batch room for two, and the second starts, shadows_per_window refusing it
// nothing.
func TestTheShadowsLimitsHoldThroughTheirWiring(t *testing.T) {
	const head = "shadows_per_window = 1\n"
	d, reads := shadowWorld(t, head, batchOf("c", 1), "b", "c")
	var tks []*ticket.Ticket
	var keys []string
	for i, runID := range []string{"55555555-6666-4777-8888-999999999910", "55555555-6666-4777-8888-999999999911"} {
		tk := d.markedClaimed("b", "c", runID, inBatch)
		tks, keys = append(tks, tk), append(keys, tk.ID+"-shadow")
		d.script(keys[i], shadowTries[i])
	}
	d.start()
	d.await("a shadow's start", func() bool { return d.started(keys[0]) || d.started(keys[1]) })
	first, second := 0, 1
	if d.started(keys[1]) {
		first, second = 1, 0
	}
	full := func() int {
		return said(d.logged.String(), "a ticket's shadow is not owed", "the batch full", tks[second].ID)
	}
	for range 3 {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	if d.started(keys[second]) || full() != 1 || reads.Load() != 1 {
		t.Fatalf("a batch with room for one: the second started %v, said not owed %d times, %d reads of the account's usage\n%s", d.started(keys[second]), full(), reads.Load(), d.logged.String())
	}

	d.shadowEnds(tks[first], shadowTries[first], ticket.StatusDone, false)
	d.await("the first shadow's end", func() bool { return !d.server.children.RunningShadow(tks[first].ID) })
	text := testutil.CharterHead("sv") + head + testutil.CharterBuilder("b", onApi["b"], "go") + testutil.CharterBuilder("c", onApi["b"], "go") + batchOf("c", 2)
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": text}, "room for two")
	d.file("b", "b's to pick, so that the charter is read", false, ticket.PriorityNormal)
	for i := 0; i < 5 && !d.started(keys[second]); i++ {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	d.await("the second shadow, the batch given room", func() bool { return d.started(keys[second]) })
	if full() != 1 {
		t.Errorf("the not-owed line said %d times\n%s", full(), d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A marked ticket whose real run has claimed, with no batch of its shadow's
// Builder in the charter, gets no shadow however many ticks pass, said once,
// and the account's usage is never read for it.
func TestAMarkedTicketWithNoBatchGetsNoShadow(t *testing.T) {
	d, reads := shadowWorld(t, "# no batch of any Builder's\n", "", "b", "c")
	tk := d.markedClaimed("b", "c", realRun, inBatch)
	d.start()
	for range 3 {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	if n := said(d.logged.String(), "a ticket's shadow is not owed", "no batch: the charter holds no [[shadow_batch]] of builder c", tk.ID); d.started(tk.ID+"-shadow") || n != 1 || reads.Load() != 0 {
		t.Errorf("a mark with no batch: its shadow started %v, said %d times, %d reads of the account's usage\n%s", d.started(tk.ID+"-shadow"), n, reads.Load(), d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// Another project's run on the account, its record kept on this machine,
// past the share by its newest reading, refuses a shadow through
// startShadows and the server's own read of the machine's usage, naming that
// run. That run's copy, ended, is read once whatever the ticks: kept again
// under the share after the first (no run writes its copy after its end), it
// is not read again, and the shadow is still refused.
func TestAnotherProjectsReadingRefusesAShadow(t *testing.T) {
	d, reads := shadowWorld(t, "", "", "b", "c")
	tk := d.markedClaimed("b", "c", realRun, inBatch)
	const other = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f09"
	end := d.clock.Now()
	keep := func(used float64) {
		keepRecord(t, d.p, &ticket.RunRecord{RunID: other, SchemaVersion: ticket.SchemaVersion, Project: "other", Ticket: "ex-0000009", RunEntry: claude, Attempt: ticket.AttemptFirst,
			Status: ticket.StatusInReview, StartedAt: end.Add(-time.Hour), EndedAt: &end, Machine: "host-a", Account: &ticket.RunAccount{Name: testutil.ClaudeAccountName, Kind: "claude"},
			UsageAfter:  &ticket.RunUsage{Windows: []ticket.UsageWindow{{Name: "seven_day", Used: used, ResetsAt: end.Add(48 * time.Hour).Unix()}}},
			BuilderPart: ticket.BuilderPart{Builder: "x", Gate: []ticket.GateResult{}}})
	}
	keep(0.9)
	d.start()
	if d.started(tk.ID+"-shadow") || said(d.logged.String(), "a ticket's shadow is not started now", "seven_day window is 90% used by its newest reading on this machine, run "+other+"'s") != 1 {
		t.Errorf("a shadow past its account's share by another project's run\n%s", d.logged.String())
	}
	keep(0.1)
	for range 2 {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	if d.started(tk.ID+"-shadow") || reads.Load() < 3 {
		t.Errorf("an ended run's copy read again at a later tick: the shadow started %v, %d reads of the account's usage\n%s", d.started(tk.ID+"-shadow"), reads.Load(), d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A marked ticket whose real run started before the from of its shadow's
// Builder's batch is not owed, by the batches of the last charter the daemon
// read, and said once. Nothing else owed, the ticks after it take their early
// return, reading neither the charter, which a change left uncommitted would
// have held, nor the records' run files, where its real run's start is moved
// into the batch. Once a charter of another commit is read, for a ticket to
// pick, the mark is judged again, and its shadow, owed now, starts.
func TestAMarkOutsideItsBatchIsNotOwed(t *testing.T) {
	d, _ := shadowWorld(t, "", "", "b", "c")
	tk := d.markedClaimed("b", "c", realRun, inBatch.AddDate(0, 0, -30))
	key := tk.ID + "-shadow"
	d.start()
	d.tick()
	charterFile := filepath.Join(d.p.Charter("p"), "charter.toml")
	text, err := os.ReadFile(charterFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(charterFile, append(text, "# an uncommitted change\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := d.mayor.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec := d.mayor.Store.LatestRun(tk.ID)
	rec.StartedAt = inBatch
	if err := d.mayor.As(config.ActorSaasy, realRun).WriteRun(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	notOwed := func() int {
		return said(d.logged.String(), "a ticket's shadow is not owed", "outside every batch", tk.ID)
	}
	if notOwed() != 1 || said(d.logged.String(), "the charter holds every dispatch") != 0 || d.started(key) {
		t.Fatalf("a mark outside its batch: said %d times, the charter read %v, its shadow started %v\n%s", notOwed(), said(d.logged.String(), "the charter holds every dispatch") > 0, d.started(key), d.logged.String())
	}
	testutil.CharterCommit(t, d.p.Charter("p"), map[string]string{"charter.toml": string(text) + "# a change committed\n"}, "another commit")
	d.file("b", "b's to pick", false, ticket.PriorityNormal)
	for i := 0; i < 5 && !d.started(key); i++ {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	d.await("the shadow, its mark judged again", func() bool { return d.started(key) })
	if notOwed() != 1 {
		t.Errorf("the not-owed line said %d times\n%s", notOwed(), d.logged.String())
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// With the fake harness: a ticket of b's marked to be shadowed by c is owed no
// shadow until its real run's claim, its base, is in the records, and then one
// at a later tick; the shadow's refusal before it started holds its own key
// and not the ticket's; a daemon started again owes it still, from the
// records, and starts it as `run <ticket> --shadow c`, beside which f's real
// ticket on the same repository starts once b's holds no lane, a shadow none,
// while the cap, which counts both, holds e's back; a vendor's failure is
// tried again, and once a try ends otherwise none starts again. The run's half
// is run's test of this name.
func TestAShadowRunsBesideItsRealRun(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c", "e", "f"}, onApi, 2)
	ctx := context.Background()
	tk := d.file("b", "b's", false, ticket.PriorityHigh)
	if _, err := d.mayor.Update(ctx, tk.ID, "the Architect's mark", func(x *ticket.Ticket) error { x.Shadow = "c"; return nil }); err != nil {
		t.Fatal(err)
	}
	key := tk.ID + "-shadow"
	d.script(tk.ID, realRun)
	d.mode(key, "refuse")
	d.start()
	d.await("b's real run", func() bool { return d.started(tk.ID) })
	d.tick()
	if d.started(key) {
		t.Fatal("a shadow started before its real run's claim was in the records")
	}
	d.ends(tk, realRun, "", claimedIn)
	d.await("b's real run to end", func() bool { return d.server.children.Count() == 0 })
	d.tick()
	d.await("the shadow's refusal", func() bool { return said(d.logged.String(), "shadow refused before it started") == 1 })
	now, err := d.server.svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The refusal is said before its hold is set (shadows.go), so the hold is
	// waited for.
	d.await("the shadow's refusal to hold its shadow", func() bool { return d.server.isHeld(keyOf(tk.ID, true), now.Version) })
	if d.server.isHeld(tk.ID, now.Version) {
		t.Errorf("the shadow's refusal held the ticket")
	}
	// A try of the shadow rewrites the stand-in's script only once the try
	// going has said its run ID, so that the try going reads its own.
	saidRun := func(runID string) func() bool {
		return func() bool {
			for _, c := range d.server.children.all() {
				if c.Shadow && c.Ticket == tk.ID && c.RunID() == runID {
					return true
				}
			}
			return false
		}
	}

	// Started again, the daemon owes it still.
	if err := d.stop(); err != nil {
		t.Fatal(err)
	}
	d.script(key, shadowTries[0])
	d.start()
	d.await("the shadow, after a restart", func() bool { return d.started(key) })
	if args, _ := os.ReadFile(filepath.Join(d.record, "args-"+key)); !strings.HasPrefix(string(args), "run\n"+tk.ID+"\n--shadow\nc\n--unattended\n") {
		t.Errorf("the shadow's arguments: %q", args)
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// Its lane alone, since a ticket that is done ends its shadow's tries.
	if _, err := d.mayor.Update(ctx, tk.ID, "lane", func(x *ticket.Ticket) error { x.HoldsLane = false; return nil }); err != nil {
		t.Fatal(err)
	}
	tf := d.file("f", "f's", false, ticket.PriorityNormal)
	te := d.file("e", "e's", false, ticket.PriorityLow)
	d.mode(tf.ID, "claim")
	d.mode(te.ID, "claim")
	d.tick()
	d.await("f's real run beside the shadow on its repository", func() bool { return d.started(tf.ID) })
	d.tick()
	if d.started(te.ID) || d.server.children.Count() != 2 || !d.server.children.RunningShadow(tk.ID) || d.server.children.Running(tk.ID) {
		t.Fatalf("the cap's count: %d children, e's started %v", d.server.children.Count(), d.started(te.ID))
	}

	// A vendor's failure, tried again once the holds it weighs on lift, after
	// the real runs: with one place under the cap, e's real ticket takes it.
	d.await("the shadow's first try's run ID", saidRun(shadowTries[0]))
	d.script(key, shadowTries[1])
	d.shadowEnds(tk, shadowTries[0], ticket.StatusFailed, true)
	d.finish(tf.ID)
	d.await("the shadow's first try to end", func() bool { return d.server.children.Count() == 0 })
	setCap(t, d.p, 1)
	for i := 0; i < 40 && !d.started(key) && !d.started(te.ID); i++ {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	d.await("e's real run", func() bool { return d.started(te.ID) })
	if d.started(key) {
		t.Fatal("the shadow took the one place under the cap before a real run")
	}
	d.finish(te.ID)
	d.tick()
	d.await("the shadow's second try", func() bool { return d.started(key) })
	d.await("the shadow's second try's run ID", saidRun(shadowTries[1]))
	d.script(key, shadowTries[2])
	d.shadowEnds(tk, shadowTries[1], ticket.StatusDone, false)
	d.await("the shadow's second try to end", func() bool { return !d.server.children.RunningShadow(tk.ID) })
	for range 3 {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	time.Sleep(200 * time.Millisecond)
	if d.started(key) {
		t.Error("a shadow started again after a try that is its result")
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A shadow child that exits run.BusyExit with no run, refused before its claim
// for another run on its repository or a sign-in or a removal of its account,
// holds nothing and is said once, as a real run refused so is; once that has
// ended, here the stand-in claiming in place of refusing, a later tick starts
// it again. The real run's twin is TestARunRefusedForItsRepositoryIsNotHeld.
func TestAShadowRefusedForItsRepositoryOrAccountIsNotHeld(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c"}, onApi, 3)
	tk := d.file("b", "b's", false, ticket.PriorityHigh)
	if _, err := d.mayor.Update(context.Background(), tk.ID, "the Architect's mark", func(x *ticket.Ticket) error { x.Shadow = "c"; return nil }); err != nil {
		t.Fatal(err)
	}
	key := tk.ID + "-shadow"
	d.script(tk.ID, realRun)
	d.mode(key, "busy")
	d.start()
	d.await("b's real run", func() bool { return d.started(tk.ID) })
	d.ends(tk, realRun, "", claimedIn)
	d.await("b's real run to end", func() bool { return d.server.children.Count() == 0 })
	d.tick()
	refused := func() int {
		return said(d.logged.String(), "shadow refused before it started, for what ends without a change of the ticket", "reason=")
	}
	d.await("the shadow's refusal", func() bool { return refused() == 1 && d.server.children.Count() == 0 })
	now, err := d.server.svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.server.isHeld(keyOf(tk.ID, true), now.Version) || said(d.logged.String(), "its shadow is held until") != 0 {
		t.Errorf("a shadow refused for its repository or account is held\n%s", d.logged.String())
	}
	d.script(key, shadowTries[0])
	d.clock.Advance(RenewEvery)
	d.tick()
	d.await("the shadow, started again", func() bool { return d.started(key) })
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A shadow is held back by no other run of its Builder's. A ticket of b's
// marked to be shadowed by c has its real run's claim in the records, so holds
// the lane of their repository; while c's own ready ticket waits for that lane,
// c's shadow starts; and once b's ticket is done, c's real ticket starts beside
// it.
func TestAShadowStartsBesideItsBuildersOwnWork(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c"}, onApi, 3)
	ctx := context.Background()
	tk := d.file("b", "b's", false, ticket.PriorityHigh)
	if _, err := d.mayor.Update(ctx, tk.ID, "the Architect's mark", func(x *ticket.Ticket) error { x.Shadow = "c"; return nil }); err != nil {
		t.Fatal(err)
	}
	key := tk.ID + "-shadow"
	d.script(tk.ID, realRun)
	d.mode(key, "claim")
	d.start()
	d.await("b's real run", func() bool { return d.started(tk.ID) })
	d.ends(tk, realRun, "", claimedIn)
	d.await("b's real run to end", func() bool { return d.server.children.Count() == 0 })
	tc := d.file("c", "c's", false, ticket.PriorityNormal)
	d.mode(tc.ID, "claim")
	d.tick()
	d.await("c's shadow, while c's own ticket waits for the lane", func() bool { return d.started(key) })
	d.tick()
	if d.started(tc.ID) {
		t.Fatal("c's real ticket started while b's holds the lane of their repository")
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.SetStatus(ctx, tk.ID, ticket.StatusDone); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("c's real ticket, beside c's shadow", func() bool { return d.started(tc.ID) })
	if !d.server.children.RunningShadow(tk.ID) || !d.server.children.Running(tc.ID) {
		t.Errorf("c's two runs do not go at once: its shadow %v, its real run %v", d.server.children.RunningShadow(tk.ID), d.server.children.Running(tc.ID))
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A dead shadow is failed once its session is stopped: a shadow's child that
// ended without recording its end has what is left of its session stopped
// before its record is failed, as endGone does a real run's, and so does a
// shadow of this machine's found in_progress with its run not going here
// (settleShadow); the ticket is untouched.
func TestADeadShadowsSessionIsStopped(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c"}, onApi, 2)
	tk := d.file("b", "b's", false, ticket.PriorityNormal)
	d.start()
	for i, end := range []string{"shadow ended", "a dead shadow's record is failed"} {
		from := len(d.logged.String())
		rec := plantRecord(t, d.p, tk, shadowTries[i], d.clock.Now(), func(r *ticket.RunRecord) {
			r.Builder, r.Attempt, r.ShadowOf = "c", ticket.AttemptShadow, realRun
		})
		if err := d.server.svc.As(config.ActorSaasy, rec.RunID).WriteRun(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
		sess := startSession(t, d.p, rec.RunID, false, "--session-id", rec.RunID)
		if i == 0 {
			d.server.shadowEnded(&child{Ticket: tk.ID, Builder: "c", Shadow: true}, rec.RunID, "", false)
		} else if settled := d.server.settleShadow(rec); settled.Status != ticket.StatusFailed {
			t.Errorf("settleShadow left the dead shadow %s", settled.Status)
		}
		d.await("the shadow's session to end", sess.ended)
		log := d.logged.String()[from:]
		stopped, failed := strings.Index(log, "a session left by a run that is not going is stopped"), strings.Index(log, end)
		got, err := d.server.svc.Store.ReadTicket(tk.ID)
		written, rerr := d.server.svc.Store.ReadRun(rec.RunID)
		if stopped < 0 || failed < stopped || err != nil || got.Status != tk.Status || rerr != nil || written.Status != ticket.StatusFailed {
			t.Errorf("%s: the session's stop at %d, the record's failure at %d; the ticket %+v (%v), the record %+v (%v)\n%s", end, stopped, failed, got, err, written, rerr, log)
		}
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A daemon started over a ticket's real run and its shadow, both left
// going, adopts the two apart, each under its own key, and its cap of two
// counts both.
func TestAShadowAndItsRealRunAreAdoptedApart(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c", "e"}, onApi, 2)
	tb := d.file("b", "left going", false, ticket.PriorityNormal)
	te := d.file("e", "e's", false, ticket.PriorityHigh)
	d.mode(te.ID, "claim")
	plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	plantRecord(t, d.p, tb, shadowTries[0], d.clock.Now(), func(r *ticket.RunRecord) {
		r.Builder, r.Attempt, r.ShadowOf = "c", ticket.AttemptShadow, leftRun
	})
	startLiveRun(t, d.p, "b", leftRun, false)
	startLiveRun(t, d.p, "c", shadowTries[0], false)
	d.start()
	if d.server.children.Count() != 2 || !d.server.children.Running(tb.ID) || !d.server.children.RunningShadow(tb.ID) {
		t.Fatalf("the adoptions: %d children\n%s", d.server.children.Count(), d.logged.String())
	}
	d.tick()
	if d.started(te.ID) {
		t.Error("a run started past the cap of two, which counts the shadow")
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// A run lock taken after the daemon's start, a run by hand's that has not
// claimed, is seen by the next tick and kept, as a shadow's once this machine's
// record says so, and holds no lane either way: another Builder's ticket on its
// repository starts beside it. And a run refused for a full lane (run.BusyExit)
// holds nothing: its ticket is picked again at the next tick. The run's half, its
// refusal for the full lane, is run's TestOneRealRunPerRepository.
func TestARunLockTakenAfterTheStartIsSeen(t *testing.T) {
	const byHand = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e90"
	d := newDispatcherOn(t, []string{"b", "c", "e", "f"}, onApi, 3)
	d.start()
	lock := holdLock(t, d.p, "b", byHand)
	writeLockLine(t, lock, run.LockLine(byHand, os.Getpid(), time.Now()))
	tc := d.file("c", "c's", false, ticket.PriorityHigh)
	te := d.file("e", "e's", false, ticket.PriorityNormal)
	d.mode(tc.ID, "claim")
	d.mode(te.ID, "claim")
	d.tick()
	d.await("e's start, and c's beside the lock on its repository", func() bool { return d.started(te.ID) && d.started(tc.ID) })
	if h, kept := d.server.locks[d.p.RunLock("p", "b", byHand)]; !kept || h.shadow {
		t.Fatalf("a run lock taken after the start: %+v, kept %v", h, kept)
	}
	// The same lock, a shadow's by this machine's record of its run.
	plantRecord(t, d.p, tc, byHand, time.Now(), func(r *ticket.RunRecord) {
		r.Builder, r.Attempt, r.ShadowOf, r.Unattended = "b", ticket.AttemptShadow, realRun, false
	})
	d.tick()
	if !d.server.locks[d.p.RunLock("p", "b", byHand)].shadow {
		t.Error("the shadow's lock is not held as a shadow's")
	}

	// Refused for its repository's full lane: not held.
	tf := d.file("f", "f's", false, ticket.PriorityNormal)
	d.mode(tf.ID, "busy")
	d.finish(tc.ID)
	d.finish(te.ID)
	_ = lock.Close()
	d.tick()
	d.await("f's refusal", func() bool {
		return said(d.logged.String(), "run refused before it claimed, for what ends without a change of the ticket", tf.ID) == 1
	})
	if d.server.isHeld(tf.ID, tf.Version) {
		t.Error("a run refused for its repository's full lane holds its ticket")
	}
	d.mode(tf.ID, "claim")
	if err := os.Remove(filepath.Join(d.record, "args-"+tf.ID)); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("f's ticket picked again", func() bool { return d.started(tf.ID) })
	d.finish(tf.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

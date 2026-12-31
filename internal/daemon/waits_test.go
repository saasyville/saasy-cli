package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// waitWorld is a daemon over records with no git, at host-a, with room for
// five runs; its machine's config holds the api_key account plan on
// anthropic, whose secret serve's start read; and its charter, the one each
// tick picks by, holds b on fable's entry and c on opus's, both on api's
// repository, c with a batch of shadows open since the day before, and e and
// f, each on a repository of its own, all four on plan.
type waitWorld struct {
	t      *testing.T
	s      *server
	svc    *ticket.Service
	clk    *clock
	logged *lockedLog
	ch     *charter.Charter
}

func newWaitWorld(t *testing.T) *waitWorld {
	t.Helper()
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c", "e", "f", "g"}
	s, clk, logged := daemonOver(t, p, svc)
	s.cap = 5
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountAPIKey, Secret: "PLAN_KEY"}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	s.o.Secrets = run.Secrets{Accounts: map[string]runner.Secret{"PLAN_KEY": claudeLogin}}
	from := clk.Now().AddDate(0, 0, -1)
	ch := shadowCharter("one", from, []charter.ShadowBatch{{Builder: "c", Levels: []int{3}, Count: 10, From: charter.DayOf(from)}}, "c")
	for _, name := range []string{"e", "f"} {
		b := builderOn(fable)
		b.Remote = "git@example.invalid:o/" + name + ".git"
		ch.Builders[name] = b
	}
	s.lastCharter, s.charterCommit = ch, ch.Commit
	return &waitWorld{t: t, s: s, svc: svc, clk: clk, logged: logged, ch: ch}
}

// tick is one tick's pick over the world's charter, its comments, and its
// view for serve status, as dispatch makes them once the records are pulled:
// the shadows owed judged by the last charter read, then the world's read.
func (w *waitWorld) tick() {
	w.t.Helper()
	w.tickWith(context.Background())
}

// tickWith is tick under the daemon's context ctx.
func (w *waitWorld) tickWith(ctx context.Context) {
	w.t.Helper()
	candidates, owed, err := w.s.candidates()
	if err != nil {
		w.t.Fatal(err)
	}
	owed = w.s.stillItsRuns(ctx, owed)
	shadows := w.s.shadowsOwed()
	w.s.lastCharter, w.s.charterCommit = w.ch, w.ch.Commit
	w.s.pick(ctx, w.ch, candidates, owed, shadows)
	w.s.sayView()
}

// mark marks ticket id to be shadowed by shadow.
func (w *waitWorld) mark(id, shadow string) {
	w.t.Helper()
	if _, err := w.svc.Update(context.Background(), id, "mark", func(x *ticket.Ticket) error { x.Shadow = shadow; return nil }); err != nil {
		w.t.Fatal(err)
	}
}

// passesCheck holds the Builders and the batches of charter ch to the
// charter's own check, as a read of the charter does: no batch names a
// Builder it does not register.
func passesCheck(t *testing.T, ch *charter.Charter) {
	t.Helper()
	text := testutil.CharterHead("qa") + "threat_level = 5\narchitect = { model = \"" + testutil.ArchitectModel + "\", effort = \"" + testutil.ArchitectEffort + "\" }\n"
	for _, b := range ch.ShadowBatches {
		levels := make([]string, 0, len(b.Levels))
		for _, l := range b.Levels {
			levels = append(levels, strconv.Itoa(l))
		}
		text += fmt.Sprintf("[[shadow_batch]]\nbuilder = %q\nlevels = [%s]\ncount = %d\nfrom = %s\n", b.Builder, strings.Join(levels, ", "), b.Count, b.From)
	}
	for _, name := range slices.Sorted(maps.Keys(ch.Builders)) {
		b := ch.Builders[name]
		text += fmt.Sprintf("[builders.%s]\nremote = %q\nharness = %q\nmodel = %q\neffort = %q\naccount = %q\n", name, b.Remote, b.Harness, b.Model, b.Effort, b.Account)
	}
	if _, err := charter.Parse([]byte(text)); err != nil {
		t.Fatalf("the test's charter does not pass the charter's check: %v", err)
	}
}

// file files a ready task of builder's, urgent where urgent is set.
func (w *waitWorld) file(builder, title string, urgent bool) *ticket.Ticket {
	w.t.Helper()
	tk, err := w.svc.Create(context.Background(), ticket.Ticket{To: builder, Title: title, Urgent: urgent})
	if err != nil {
		w.t.Fatal(err)
	}
	return tk
}

// said are the machine's comments on ticket id.
func (w *waitWorld) said(id string) []string {
	w.t.Helper()
	tk, err := w.svc.Store.ReadTicket(id)
	if err != nil {
		w.t.Fatal(err)
	}
	var said []string
	for _, c := range tk.Comments {
		if c.Author == config.ActorSaasy {
			said = append(said, c.Text)
		}
	}
	return said
}

// told are those of the machine's comments on ticket id that carry no run, as
// one that says why it is passed over does.
func (w *waitWorld) told(id string) []string {
	w.t.Helper()
	var told []string
	for _, c := range w.read(id).Comments {
		if c.Author == config.ActorSaasy && c.Run == "" {
			told = append(told, c.Text)
		}
	}
	return told
}

// hold holds the account plan on anthropic by a hold of kind until then.
func (w *waitWorld) hold(kind string, until time.Time) {
	w.s.holds.put(&Hold{Server: config.ServerAnthropic, Account: "plan", Kind: kind, Reason: "held", Until: until}, nil, w.s.log)
}

// A Builder's turn passed over for its account's hold is said once on its
// ticket, as the machine with no run, naming the machine, the Builder, its
// account, the hold in plain words with how it lifts, and where to look for
// the rest. A pass over a full lane or a paused Builder judges nothing and
// keeps the reason, unsaid again; so does a hold that lifts and comes back
// as the same kind while the ticket is not judged, which the build decides
// is the same reason still. A pass judged without it, the account free and
// the server's passing trouble in its place, lets it go, and its return is
// said again.
func TestAHeldBuildersTurnIsSaidOnceWhileItsReasonStands(t *testing.T) {
	w := newWaitWorld(t)
	tk := w.file("b", "b's turn", false)
	until := w.clk.Now().Add(time.Hour)
	w.hold(HoldWindow, until)
	w.tick()
	said := w.said(tk.ID)
	if len(said) != 1 || !strings.HasPrefix(said[0], "host-a passes this ticket over at its turn: Builder b, on account anthropic.plan: the server rejected a usage window of its account: the hold lifts at the window's reset and a minute, "+until.UTC().Format(time.RFC3339)+" at the earliest") || !strings.HasSuffix(said[0], "`saasy serve status` on host-a and the daemon's log there say more.") {
		t.Fatalf("the comment on a held Builder's turn: %q", said)
	}
	if got, _ := w.svc.Store.ReadTicket(tk.ID); got.Comments[len(got.Comments)-1].Run != "" {
		t.Error("the machine's comment carries a run")
	}
	w.tick()
	w.tick()

	// Its lane taken by a run that starts, and the hold lifts and comes back as
	// the same kind meanwhile.
	busy := &child{Ticket: "ex-1111111", Builder: "b"}
	w.s.children.add(busy)
	w.clk.Advance(2 * time.Hour)
	w.tick()
	w.hold(HoldWindow, w.clk.Now().Add(time.Hour))
	w.tick()
	w.s.children.remove(busy)
	w.tick()
	// Paused.
	if err := run.SetPause(w.s.o.Paths, "p", run.Pause{Builder: "b", By: "mayor", At: w.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if _, err := run.ClearPause(w.s.o.Paths, "p", "b"); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if said := w.said(tk.ID); len(said) != 1 {
		t.Fatalf("a reason kept over a full lane, a hold back as the same kind, and a pause was said %d times: %q", len(said), said)
	}

	// Judged without it: the account's hold lifts, the server's trouble in
	// its place, a passing trouble no ticket says.
	w.clk.Advance(2 * time.Hour)
	w.s.holds.put(&Hold{Server: config.ServerAnthropic, Kind: HoldTrouble, Reason: "trouble", Until: w.clk.Now().Add(10 * time.Minute)}, nil, w.s.log)
	w.tick()
	w.hold(HoldWindow, w.clk.Now().Add(time.Hour))
	w.clk.Advance(11 * time.Minute)
	w.tick()
	if said := w.said(tk.ID); len(said) != 2 {
		t.Errorf("a reason judged without and back again was said %d times, want twice: %q", len(said), said)
	}
}

// Several reasons standing at once are said one a tick, in the pick's order,
// none lost and none doubled: three Builders held, each on a turn of its
// own, and a turn of a Builder the charter does not register.
func TestSeveralReasonsAreSaidOneATickNoneLostOrDoubled(t *testing.T) {
	w := newWaitWorld(t)
	var tks []*ticket.Ticket
	for _, b := range []string{"b", "e", "f", "g"} {
		tks = append(tks, w.file(b, b+"'s turn", false))
	}
	w.hold(HoldRefused, time.Time{})
	total := func() int {
		n := 0
		for _, tk := range tks {
			n += len(w.said(tk.ID))
		}
		return n
	}
	for i := 1; i <= 4; i++ {
		w.tick()
		if total() != i {
			t.Fatalf("after %d ticks, %d comments", i, total())
		}
	}
	w.tick()
	w.tick()
	for _, tk := range tks {
		if said := w.said(tk.ID); len(said) != 1 {
			t.Errorf("ticket of %s: %q", tk.To, said)
		}
	}
	if said := w.said(tks[3].ID); len(said) == 0 || !strings.Contains(said[0], "Builder g: the charter does not register it: register it, or address the ticket to a registered Builder, `saasy ticket update "+tks[3].ID+" --to <builder>`") {
		t.Errorf("an unregistered Builder's turn: %q", said)
	}
}

// A Builder held while its turn moves to another of its tickets has one
// comment on each, and the first is said again when the turn comes back to
// it, having left the turns between.
func TestATurnMovingToAnotherTicketOfAHeldBuilderSaysEachAndAgainOnItsReturn(t *testing.T) {
	w := newWaitWorld(t)
	first := w.file("b", "first", false)
	w.hold(HoldRefused, time.Time{})
	w.tick()
	urgent := w.file("b", "urgent", true)
	w.tick()
	w.tick()
	w.s.refusedBefore(urgent.ID, w.read(urgent.ID).Version)
	w.tick()
	w.tick()
	if a, b := w.said(first.ID), w.said(urgent.ID); len(a) != 2 || len(b) != 1 {
		t.Errorf("the first ticket said %d times, the urgent one %d", len(a), len(b))
	}
}

// markedFor files a task of b's marked to be shadowed by c, and writes its
// real run's claim, on machine, at the clock, at the batch's level.
func (w *waitWorld) markedFor(title, machine, runID string) (*ticket.Ticket, *ticket.RunRecord) {
	w.t.Helper()
	tk, err := w.svc.Create(context.Background(), ticket.Ticket{To: "b", Title: title, Shadow: "c", Level: 3})
	if err != nil {
		w.t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Level: 3, StartedAt: w.clk.Now(), Machine: machine,
		BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40), Gate: []ticket.GateResult{}}}
	w.step(tk.ID, rec, ticket.StatusReady, ticket.StatusClaimed)
	return tk, rec
}

// step moves the real run rec's ticket from one status to the next, as the
// run writes it.
func (w *waitWorld) step(id string, rec *ticket.RunRecord, from, to string) {
	w.t.Helper()
	if _, err := w.svc.As(config.ActorSaasy, rec.RunID).Transition(context.Background(), id, []string{from}, to, "", rec); err != nil {
		w.t.Fatal(err)
	}
}

// A ticket owed a gate-again and a shadow, both Builders held, gets two
// comments, one for each Builder's reason, one a tick, and never a third:
// the two never take turns. The gate-again's says that it stays owed, and how
// to run it by hand.
func TestAGateAgainAndAShadowOfOneTicketBothHeldAreSaidTwiceNeverAlternating(t *testing.T) {
	w := newWaitWorld(t)
	const runID = "77777777-8888-4999-8aaa-bbbbbbbbbbb1"
	tk, rec := w.markedFor("owed both", "host-a", runID)
	rec.Failure = &ticket.RunFailure{Stage: run.StagePR, Reason: "it did not go through"}
	if _, err := w.svc.As(config.ActorSaasy, runID).Transition(t.Context(), tk.ID, []string{ticket.StatusClaimed}, ticket.StatusFailed, "failed", rec); err != nil {
		t.Fatal(err)
	}
	w.s.owe(tk.ID)
	w.hold(HoldRefused, time.Time{})
	for range 5 {
		w.tick()
	}
	said := w.told(tk.ID)
	if len(said) != 2 || !strings.HasPrefix(said[0], "host-a does not start the gate-again this ticket is owed: Builder b") || !strings.Contains(said[0], "stays owed and starts once that is mended, or `saasy run "+tk.ID+" --gate-again` on host-a runs it by hand") || !strings.HasPrefix(said[1], "host-a does not start this ticket's shadow: Builder c") {
		t.Errorf("a ticket owed a gate-again and a shadow, both held: %q", said)
	}
}

// A shadow's comment is said from its real run's claim on: where the run is
// this machine's, at the tick after the claim, and not again at each of that
// run's steps to in_review; where it is another machine's, it waits while the
// run stands claimed, in progress, or verifying, whose moves on that
// machine's copy would meet it, and is said once that run ends.
func TestAShadowsCommentIsSaidOnceThroughItsRealRunsStepsAndWaitsForAnotherMachinesRun(t *testing.T) {
	steps := []string{ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying, ticket.StatusInReview}
	for _, machine := range []string{"host-a", "host-b"} {
		w := newWaitWorld(t)
		tk, rec := w.markedFor("shadowed on "+machine, machine, "77777777-8888-4999-8aaa-bbbbbbbbbbb2")
		w.hold(HoldRefused, time.Time{})
		for i := 0; i+1 < len(steps); i++ {
			w.tick()
			n := len(w.said(tk.ID))
			if machine == "host-b" && n != 0 {
				t.Fatalf("a shadow's comment while another machine's real run stands %s: %q", steps[i], w.said(tk.ID))
			}
			if machine == "host-a" && n != 1 {
				t.Fatalf("a shadow's comment while this machine's real run stands %s: %q", steps[i], w.said(tk.ID))
			}
			w.step(tk.ID, rec, steps[i], steps[i+1])
		}
		w.tick()
		w.tick()
		if said := w.said(tk.ID); len(said) != 1 || !strings.HasPrefix(said[0], "host-a does not start this ticket's shadow: Builder c, on account anthropic.plan") {
			t.Errorf("a shadow held through its real run's steps on %s: %q", machine, said)
		}
	}
}

// A shadow on an account a usage window holds, the account's readings past
// the usage share too, is said by its hold: the share is asked after the
// holds.
func TestAShadowOnAHeldAccountIsSaidByItsHoldBeforeItsUsageShare(t *testing.T) {
	w := newWaitWorld(t)
	tk, rec := w.markedFor("shadowed", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbb3")
	w.step(tk.ID, rec, ticket.StatusClaimed, ticket.StatusInProgress)
	keepUsage(t, w.s.o.Paths, "77777777-8888-4999-8aaa-bbbbbbbbbbb4", "plan", w.clk.Now().Add(-time.Hour), w.clk.Now().Add(-time.Minute), ticket.UsageWindow{Name: "five_hour", Used: 0.9, ResetsAt: w.clk.Now().Add(time.Hour).Unix()})
	w.hold(HoldWindow, w.clk.Now().Add(time.Hour))
	w.tick()
	if said := w.said(tk.ID); len(said) != 1 || !strings.Contains(said[0], "Builder c, on account anthropic.plan: the server rejected a usage window of its account") {
		t.Errorf("a shadow on an account held by a usage window: %q", said)
	}
}

// A shadow does not wait with its Builder's own ready ticket for the lane that
// its real ticket holds: held by its account, it is said at once, and once;
// that ticket's turn is an ordinary wait, unsaid until the lane is free.
func TestAShadowIsSaidWhileItsBuildersOwnTicketWaitsUnsaidForTheLane(t *testing.T) {
	w := newWaitWorld(t)
	tk, rec := w.markedFor("shadowed", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbb5")
	own := w.file("c", "c's own", false)
	w.hold(HoldRefused, time.Time{})
	w.tick()
	w.tick()
	if len(w.said(tk.ID)) != 1 || len(w.said(own.ID)) != 0 {
		t.Fatalf("said while the real ticket holds the lane, want the shadow's alone, once: %q, %q", w.said(tk.ID), w.said(own.ID))
	}
	w.step(tk.ID, rec, ticket.StatusClaimed, ticket.StatusInReview)
	w.step(tk.ID, rec, ticket.StatusInReview, ticket.StatusDone)
	w.tick()
	w.tick()
	w.tick()
	if len(w.said(tk.ID)) != 1 || len(w.said(own.ID)) != 1 {
		t.Errorf("once the real ticket is done: %q, %q", w.said(tk.ID), w.said(own.ID))
	}
}

// A plan's limit is said once on its schedule of tries, and once more when
// its tries end, a kind of its own read from its next try gone, with its
// mend.
func TestAPlansLimitIsSaidOnItsTriesAndOnceMoreWhenTheyEnd(t *testing.T) {
	w := newWaitWorld(t)
	tk := w.file("b", "b's turn", false)
	since := w.clk.Now()
	w.s.holds.put(planLimitHold(config.ServerAnthropic, "plan", "the plan's limit, as OpenAI words it", since), nil, w.s.log)
	w.tick()
	w.tick()
	w.s.holds.mu.Lock()
	w.s.holds.accounts[accountKey(config.ServerAnthropic, "plan")].Until = time.Time{}
	w.s.holds.mu.Unlock()
	w.tick()
	w.tick()
	said := w.said(tk.ID)
	if len(said) != 2 || !strings.Contains(said[0], "a test request is tried hourly for a day from "+since.UTC().Format(time.RFC3339)) || !strings.Contains(said[1], "its test requests ended at "+since.Add(planTriesEnd).UTC().Format(time.RFC3339)+" with none answered: a sign-in, `saasy login claude plan`, or a restart of `saasy serve` lifts the hold") {
		t.Errorf("a plan's limit through its tries' end: %q", said)
	}
	for _, s := range said {
		if strings.Contains(s, "as OpenAI words it") {
			t.Errorf("a comment holds OpenAI's message: %q", s)
		}
	}
}

// A sign-in recorded after a plan's limit began lifts its hold after its tries
// have ended as before: the hold's own kind is still the plan's limit.
func TestASignInAfterAPlansTriesEndedLiftsItsHold(t *testing.T) {
	var h holds
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	since := newClock().Now()
	hold := planLimitHold(config.ServerOpenAI, "plan", "limit", since)
	hold.Until = time.Time{}
	h.put(hold, nil, log)
	signedIn := since
	m := mends{chatgpt: func(string) (time.Time, error) { return signedIn, nil }}
	at := since.Add(planTriesEnd + time.Hour)
	if r := h.accountHold(config.ServerOpenAI, "plan", at, log, m); r == nil || holdWait(r) != waitPlanTriesEnded {
		t.Fatalf("a plan's limit whose tries ended, before a sign-in: %+v", r)
	}
	signedIn = at
	if h.held(config.ServerOpenAI, "plan", at.Add(time.Second), log, m) {
		t.Error("a sign-in after a plan's limit whose tries ended did not lift its hold")
	}
}

// A gate-again whose Builder the charter does not register is dropped at
// once and said in its tick, beside the tick's one comment, in the one write
// that ends the debt; one that cannot be written is said in the log and stays
// owed.
func TestADroppedGateAgainIsSaidInItsTickBesideTheTicksOne(t *testing.T) {
	w := newWaitWorld(t)
	dropped := w.owing("g", "owed, its Builder unregistered")
	turn := w.file("b", "b's turn", false)
	w.hold(HoldRefused, time.Time{})
	w.tick()
	if said := w.told(dropped.ID); len(said) != 1 || !strings.HasPrefix(said[0], "host-a drops the gate-again this ticket was owed: its Builder g is not registered in the charter") || !strings.Contains(said[0], "Run it by hand, `saasy run "+dropped.ID+" --gate-again` on host-a") || strings.Contains(said[0], "memory") {
		t.Errorf("the dropped gate-again: %q", said)
	}
	if got := w.read(dropped.ID); len(w.said(turn.ID)) != 1 || len(w.s.owedTickets()) != 0 || got.GateAgainOwed != "" || got.Version != dropped.Version+1 {
		t.Errorf("the tick's one comment beside the dropped gate-again: %q; the ticket %+v", w.said(turn.ID), got)
	}

	again := w.owing("g", "owed again")
	// A folder in the records lock's place, which no write gets past.
	lock := w.s.o.Paths.RecordsLock("p")
	must(t, os.Remove(lock))
	must(t, os.Mkdir(lock, 0o755))
	w.tick()
	if countLines(w.logged.String(), "the ticket does not say why its gate-again is not made", again.ID) != 1 || !slices.Equal(w.s.owedTickets(), []string{again.ID}) || len(w.told(again.ID)) != 0 {
		t.Errorf("a dropped gate-again not written: owed %v\n%s", w.s.owedTickets(), w.logged.String())
	}
	must(t, os.Remove(lock))
	w.tick()
	if len(w.s.owedTickets()) != 0 || len(w.told(again.ID)) != 1 {
		t.Errorf("once it can be written: owed %v, said %q", w.s.owedTickets(), w.told(again.ID))
	}
}

// A shadow whose Builder the charter does not register, and one whose mark
// the shadow rule refuses, are said on its ticket by their kinds, each with
// its mend, on a charter that passes the charter's check: no batch names the
// Builder it does not register.
func TestAShadowsOwnCausesAreSaidOnItsTicket(t *testing.T) {
	for _, row := range []struct{ mark, says string }{
		{"g", "does not start this ticket's shadow: Builder g: the charter does not register it"},
		{"e", "does not start this ticket's shadow: Builder e, on account anthropic.plan: the shadow rule refuses the ticket's mark"},
	} {
		w := newWaitWorld(t)
		tk, _ := w.markedFor("marked "+row.mark, "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbb6")
		w.mark(tk.ID, row.mark)
		if registered(w.ch, row.mark) {
			w.ch.ShadowBatches = append(w.ch.ShadowBatches, charter.ShadowBatch{Builder: row.mark, Levels: []int{3}, Count: 10, From: w.ch.ShadowBatches[0].From})
		}
		passesCheck(t, w.ch)
		w.tick()
		w.tick()
		if said := w.said(tk.ID); len(said) != 1 || !strings.Contains(said[0], row.says) {
			t.Errorf("a shadow marked %s: %q", row.mark, said)
		}
	}
}

// A shadow's batch is asked before its mark, whether or not a charter was
// read before the tick's: a ticket outside every batch whose mark the shadow
// rule refuses is said nothing, its account held, at a daemon's first tick
// (a restart) and at every tick after. A shadow Builder the charter does not
// register is said whatever the batches, none of which can name it, at the
// first tick that reads a charter and not again at the next.
func TestAShadowsBatchIsAskedBeforeItsMarkAndAnUnregisteredBuilderIsSaidOnce(t *testing.T) {
	for _, restart := range []bool{true, false} {
		w := newWaitWorld(t)
		w.ch.ShadowBatches = append(w.ch.ShadowBatches, charter.ShadowBatch{Builder: "e", Levels: []int{4}, Count: 10, From: w.ch.ShadowBatches[0].From})
		passesCheck(t, w.ch)
		outside, _ := w.markedFor("outside every batch", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbc1")
		w.mark(outside.ID, "e")
		unregistered, _ := w.markedFor("its shadow unregistered", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbc2")
		w.mark(unregistered.ID, "g")
		w.hold(HoldRefused, time.Time{})
		if restart {
			w.s.lastCharter, w.s.charterCommit = nil, ""
		}
		for range 3 {
			w.tick()
		}
		if said := w.said(outside.ID); len(said) != 0 {
			t.Errorf("restart %v: a shadow outside every batch, its mark refused: %q", restart, said)
		}
		if said := w.said(unregistered.ID); len(said) != 1 || !strings.Contains(said[0], "does not start this ticket's shadow: Builder g: the charter does not register it") {
			t.Errorf("restart %v: a shadow of a Builder the charter does not register: %q", restart, said)
		}
	}
}

// A ticket addressed to a name the charter does not register is said so,
// and no pause flag is looked at by that name, though a file stands where
// one read by it would be.
func TestANameTheCharterDoesNotRegisterLooksAtNoPauseFlag(t *testing.T) {
	w := newWaitWorld(t)
	name := "../elsewhere"
	w.svc.Builders = append(w.svc.Builders, name)
	tk := w.file(name, "addressed to a path", false)
	flag := w.s.o.Paths.Pause("p", name)
	if err := os.MkdirAll(filepath.Dir(flag), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flag, []byte(`{"by": "mayor", "at": "2026-12-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if said := w.said(tk.ID); len(said) != 1 || !strings.Contains(said[0], "Builder ../elsewhere: the charter does not register it") {
		t.Errorf("a ticket addressed to a name holding a path: %q", said)
	}
}

// The account's holds are the last ask before a shadow's child starts: a hold
// a child's end puts while the shadow's usage is read keeps it from starting,
// and it is said by its hold.
func TestAHoldPutWhileAShadowsUsageIsReadKeepsItFromStarting(t *testing.T) {
	w := newWaitWorld(t)
	tk, rec := w.markedFor("shadowed", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbc3")
	w.step(tk.ID, rec, ticket.StatusClaimed, ticket.StatusInReview)
	w.s.usageRead = func(config.AccountKey) { w.hold(HoldWindow, w.clk.Now().Add(time.Hour)) }
	w.tick()
	if strings.Contains(w.logged.String(), "shadow=true") && strings.Contains(w.logged.String(), "the run could not be started") {
		t.Errorf("a shadow's start was tried after a hold was put during its usage read:\n%s", w.logged.String())
	}
	if said := w.said(tk.ID); len(said) != 1 || !strings.Contains(said[0], "Builder c, on account anthropic.plan: the server rejected a usage window of its account") {
		t.Errorf("a shadow held during its usage read: %q", said)
	}
}

// A first Sign in with ChatGPT holding its account's lock, no sign-in
// recorded yet, is a passing trouble: a ticket of its Builder that waits is
// said nothing, and is said by its kind once the lock is let go.
func TestAFirstChatGPTSignInHoldingTheLockIsNotSaidAsMissing(t *testing.T) {
	start := newClock().Now()
	s, _, _, _, _ := planMachine(t, planSignIn(start.Add(-50*time.Minute), start.Add(10*time.Minute)))
	s.svc.Builders, s.cap = []string{"api"}, 5
	record, tokens := s.o.Credentials.ChatGPTFiles("plan")
	for _, f := range []string{record, tokens} {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	release, err := s.o.Credentials.LockChatGPT("plan")
	if err != nil {
		t.Fatal(err)
	}
	tk, err := s.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "waits on a first sign-in"})
	if err != nil {
		t.Fatal(err)
	}
	pick := func() []ticket.Comment {
		t.Helper()
		candidates, _, err := s.candidates()
		if err != nil {
			t.Fatal(err)
		}
		s.pick(t.Context(), s.lastCharter, candidates, nil, nil)
		got, _ := s.svc.Store.ReadTicket(tk.ID)
		return got.Comments
	}
	if said := pick(); len(said) != 0 {
		t.Errorf("a first sign-in holding the account's lock: %+v", said)
	}
	release()
	if said := pick(); len(said) != 1 || !strings.Contains(said[0].Text, "Sign in with ChatGPT does not let it run in the background") {
		t.Errorf("once the first sign-in let the lock go, none recorded: %+v", said)
	}
}

// shadowOf writes a shadow's record by c of ticket id, beside its real run
// real, on machine, standing at status, as the shadow's own run writes it.
func (w *waitWorld) shadowOf(id string, real *ticket.RunRecord, runID, machine, status string) {
	w.t.Helper()
	rec := &ticket.RunRecord{RunID: runID, Ticket: id, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: status, Level: real.Level, StartedAt: w.clk.Now(), Machine: machine,
		BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: real.RunID, BaseCommit: real.BaseCommit, Gate: []ticket.GateResult{}}}
	if status != ticket.StatusInProgress {
		ended := w.clk.Now()
		rec.EndedAt = &ended
	}
	if err := w.svc.WriteRun(context.Background(), rec); err != nil {
		w.t.Fatal(err)
	}
}

// Each wait left out of the comments writes none, though the Builder's
// account is held where the row says so, each row's condition met as the
// pick meets it: no place free on the machine, a dependency not done, a ticket
// whose start waits after a refusal, a shadow owed none for want of a batch, a batch
// not begun, a batch full, a shadow whose copy was not made, which is its own
// end; and, the account free, a shadow's share of the usage alone, a
// server's hold alone, and a real run and a shadow refused for what ends by
// itself.
func TestEachWaitLeftOutWritesNoComment(t *testing.T) {
	logs := func(parts ...string) func(w *waitWorld, tk *ticket.Ticket) bool {
		return func(w *waitWorld, tk *ticket.Ticket) bool {
			for _, line := range strings.Split(w.logged.String(), "\n") {
				if strings.Contains(line, "ticket="+tk.ID) && !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) }) {
					return true
				}
			}
			return false
		}
	}
	for _, row := range []struct {
		what  string
		held  bool
		ready func(w *waitWorld) *ticket.Ticket
		met   func(w *waitWorld, tk *ticket.Ticket) bool
	}{
		{"no place free", true, func(w *waitWorld) *ticket.Ticket {
			w.s.cap = 1
			takePlaceOf(w.t, w.s.o.Paths, 100)
			return w.file("b", "with no place free", false)
		}, func(w *waitWorld, _ *ticket.Ticket) bool { return w.s.counted(w.t) == w.s.cap }},
		{"a dependency not done", true, func(w *waitWorld) *ticket.Ticket {
			dep, err := w.svc.Create(context.Background(), ticket.Ticket{To: "e", Title: "not done", Status: ticket.StatusBacklog})
			if err != nil {
				w.t.Fatal(err)
			}
			tk, err := w.svc.Create(context.Background(), ticket.Ticket{To: "b", Title: "waits on it", DependsOn: []string{dep.ID}})
			if err != nil {
				w.t.Fatal(err)
			}
			return tk
		}, func(w *waitWorld, tk *ticket.Ticket) bool {
			queue, _, err := w.s.candidates()
			return err == nil && !slices.ContainsFunc(queue, func(x *ticket.Ticket) bool { return x.ID == tk.ID })
		}},
		{"the wait after a refusal", true, func(w *waitWorld) *ticket.Ticket {
			tk := w.file("b", "waits after a refusal", false)
			w.s.refusedBefore(tk.ID, tk.Version)
			return tk
		}, func(w *waitWorld, tk *ticket.Ticket) bool { return w.s.backedOff(tk.ID) }},
		{"no batch", true, func(w *waitWorld) *ticket.Ticket {
			w.ch.ShadowBatches = nil
			tk, _ := w.markedFor("owed none", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbb7")
			return tk
		}, logs("a ticket's shadow is not owed", "no batch")},
		{"a batch not begun", true, func(w *waitWorld) *ticket.Ticket {
			w.ch.ShadowBatches[0].From = charter.DayOf(w.clk.Now().AddDate(0, 0, 1))
			tk, _ := w.markedFor("before its batch", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbe1")
			return tk
		}, logs("a ticket's shadow is not owed", "outside every batch")},
		{"a batch full", true, func(w *waitWorld) *ticket.Ticket {
			w.ch.ShadowBatches[0].Count = 1
			counted, real := w.markedFor("counted under the batch", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbe2")
			w.step(counted.ID, real, ticket.StatusClaimed, ticket.StatusInReview)
			w.shadowOf(counted.ID, real, "77777777-8888-4999-8aaa-bbbbbbbbbbe3", "host-b", ticket.StatusInProgress)
			tk, _ := w.markedFor("past the batch's count", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbe4")
			return tk
		}, logs("a ticket's shadow is not owed", "the batch full")},
		{"a shadow's copy not made, its own end", true, func(w *waitWorld) *ticket.Ticket {
			tk, real := w.markedFor("its shadow done", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbe5")
			w.step(tk.ID, real, ticket.StatusClaimed, ticket.StatusInReview)
			w.shadowOf(tk.ID, real, "77777777-8888-4999-8aaa-bbbbbbbbbbe6", "host-a", ticket.StatusDone)
			return tk
		}, func(w *waitWorld, tk *ticket.Ticket) bool { _, judged := w.s.notOwed[tk.ID]; return judged }},
		{"a shadow's share of the usage", false, func(w *waitWorld) *ticket.Ticket {
			tk, _ := w.markedFor("past the share", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbb8")
			keepUsage(w.t, w.s.o.Paths, "77777777-8888-4999-8aaa-bbbbbbbbbbb9", "plan", w.clk.Now().Add(-time.Hour), w.clk.Now().Add(-time.Minute), ticket.UsageWindow{Name: "five_hour", Used: 0.9, ResetsAt: w.clk.Now().Add(time.Hour).Unix()})
			return tk
		}, logs("a ticket's shadow is not started now", "past shadow_usage_max")},
		{"a server's hold", false, func(w *waitWorld) *ticket.Ticket {
			w.s.holds.put(&Hold{Server: config.ServerAnthropic, Kind: HoldTrouble, Reason: "trouble", Until: w.clk.Now().Add(time.Hour)}, nil, w.s.log)
			return w.file("b", "under a server's hold", false)
		}, func(w *waitWorld, _ *ticket.Ticket) bool { return w.s.heldFor(config.ServerAnthropic, "plan") }},
		{"a run refused for what ends by itself", false, func(w *waitWorld) *ticket.Ticket {
			w.refusing("busy")
			return w.file("b", "its run refused", false)
		}, func(w *waitWorld, tk *ticket.Ticket) bool {
			w.awaitEnds()
			return logs("for what ends without a change of the ticket", "gate_again=false")(w, tk)
		}},
		{"a shadow refused for what ends by itself", false, func(w *waitWorld) *ticket.Ticket {
			w.refusing("busy")
			tk, real := w.markedFor("its shadow refused", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbe7")
			w.step(tk.ID, real, ticket.StatusClaimed, ticket.StatusInReview)
			return tk
		}, func(w *waitWorld, tk *ticket.Ticket) bool {
			w.awaitEnds()
			return logs("shadow", "for what ends without a change of the ticket")(w, tk)
		}},
	} {
		w := newWaitWorld(t)
		tk := row.ready(w)
		if row.held {
			w.hold(HoldRefused, time.Time{})
		}
		w.tick()
		w.tick()
		if !row.met(w, tk) {
			t.Errorf("%s: the condition was not met\n%s", row.what, w.logged.String())
		}
		if said := w.said(tk.ID); len(said) != 0 {
			t.Errorf("%s: %q", row.what, said)
		}
	}
}

// A Builder held while a neighbour's ticket holds its repository's lane has one
// comment: the passes for the full lane judge nothing.
func TestABuilderHeldWhileANeighboursTicketHoldsTheLaneIsSaidOnce(t *testing.T) {
	w := newWaitWorld(t)
	tk := w.file("c", "c's turn", false)
	w.hold(HoldRefused, time.Time{})
	w.tick()
	neighbour, rec := w.markedFor("b's, going", "host-b", "77777777-8888-4999-8aaa-bbbbbbbbbbba")
	w.tick()
	w.step(neighbour.ID, rec, ticket.StatusClaimed, ticket.StatusInReview)
	w.tick()
	w.step(neighbour.ID, rec, ticket.StatusInReview, ticket.StatusDone)
	w.tick()
	if said := w.said(tk.ID); len(said) != 1 {
		t.Errorf("a Builder held while a neighbour's ticket held the lane: %q", said)
	}
}

// No start waits on a comment: the tick's comment is written after every
// start of the tick.
func TestNoStartWaitsOnAComment(t *testing.T) {
	w := newWaitWorld(t)
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountAPIKey, Secret: "PLAN_KEY"}, "other": {Kind: config.AccountAPIKey, Secret: "OTHER_KEY"}}}
	if err := config.Save(w.s.o.Paths, cfg); err != nil {
		t.Fatal(err)
	}
	w.s.o.Secrets.Accounts["OTHER_KEY"] = "another-accounts-secret-0123"
	free := w.ch.Builders["f"]
	free.Account = "other"
	w.ch.Builders["f"] = free
	held := w.file("b", "held", false)
	started := w.file("f", "started", false)
	w.hold(HoldRefused, time.Time{})
	was := sayOnTicket
	t.Cleanup(func() { sayOnTicket = was })
	before := false
	sayOnTicket = func(svc *ticket.Service, ctx context.Context, id string, version int, text string) (*ticket.Ticket, error) {
		before = strings.Contains(w.logged.String(), "ticket="+started.ID)
		return was(svc, ctx, id, version, text)
	}
	w.tick()
	if !before || len(w.said(held.ID)) != 1 {
		t.Errorf("the start of %s before the comment on %s: %v\n%s", started.ID, held.ID, before, w.logged.String())
	}
}

// Each cause of a Builder's readiness on this machine is said by its kind,
// typed and never read from its words, and a passing trouble by none: a
// Builder the charter names no account for, an account the config lacks, a
// secret serve's start did not find, the config not read, a subscription
// account's folder holding no login, and a fault reading its sign-in's lock;
// a sign-in or a removal going is passing.
func TestEachCauseOfReadinessIsSaidByItsKindAndAPassingTroubleByNone(t *testing.T) {
	w := newWaitWorld(t)
	p := w.s.o.Paths
	save := func(acct config.Account) {
		t.Helper()
		cfg := config.Default()
		cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": acct}}
		if err := config.Save(p, cfg); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(b config.Builder) string {
		t.Helper()
		_, r, ok := w.s.readyToStart("b", b)
		switch {
		case ok:
			return "ready"
		case r == nil:
			return "passing"
		}
		return r.kind
	}
	b := w.ch.Builders["b"]
	named := func(account string) config.Builder { x := b; x.Account = account; return x }
	if got := ask(b); got != "ready" {
		t.Fatalf("a Builder ready to start: %s", got)
	}
	for _, row := range []struct {
		what, want string
		b          config.Builder
	}{
		{"no account named", waitNoAccount, named("")},
		{"an account the config lacks", waitAccountMissing, named("elsewhere")},
	} {
		if got := ask(row.b); got != row.want {
			t.Errorf("%s: %s, want %s", row.what, got, row.want)
		}
	}
	save(config.Account{Kind: config.AccountAPIKey, Secret: "NOT_FOUND"})
	if got := ask(b); got != waitSecretMissing {
		t.Errorf("a secret not found at the start: %s", got)
	}
	save(config.Account{Kind: config.AccountSubscription})
	if got := ask(b); got != waitLoginFolder {
		t.Errorf("a subscription account's folder holding no login: %s", got)
	}
	release, err := credentials.LockAccount(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if got := ask(b); got != "passing" {
		t.Errorf("a sign-in going: %s", got)
	}
	release()
	if err := os.Remove(p.LoginLock("plan")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.LoginLock("plan"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ask(b); got != waitLockFault {
		t.Errorf("the account's lock not a plain file: %s", got)
	}
	if err := os.WriteFile(p.Config(), []byte("schema_version = [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ask(b); got != waitConfigUnread {
		t.Errorf("the config not read: %s", got)
	}
}

// The causes of readiness the rows before leave out, each met as the pick
// meets it: an api_key account's secret sealed in the credentials folder,
// which was closed at the daemon's start, said with how the folder is
// opened; the Builder's own account of a kind its harness does not run on,
// which the machine's config refuses at its read, said on the Builder's
// ticket as the config not read; and a
// renewal still going when the pick stops waiting for it, a passing trouble
// no ticket says.
func TestASealedSecretAnAccountsKindAndARenewalGoingAreSaidAsThePickMeetsThem(t *testing.T) {
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	w := newWaitWorld(t)
	sealed := credentials.Folder{Dir: filepath.Join(t.TempDir(), "sealed")}
	if err := sealed.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sealed.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sealed.Dir, "secrets", "PLAN_KEY"), []byte(claudeLogin), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sealed.Encrypt([]byte("a passphrase long enough"), nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PLAN_KEY", "")
	t.Setenv("PLAN_KEY_FILE", "")
	var closed run.Secrets
	var sources []run.Source
	if err := closed.AccountsFromEnv([]string{"PLAN_KEY"}, &sources); err != nil {
		t.Fatal(err)
	}
	if err := closed.FromFolder(&sealed, sources, nil); err != nil || !closed.Sealed("PLAN_KEY") {
		t.Fatalf("the secret sealed in a closed folder: %v", err)
	}
	w.s.o.Secrets = closed
	tk := w.file("b", "its secret sealed", false)
	w.tick()
	if said := w.said(tk.ID); len(said) != 1 || !strings.Contains(said[0], "Builder b, on account anthropic.plan: the credentials folder is sealed, and the daemon started with it closed: start `saasy serve` at a terminal, which asks for the folder's passphrase and opens it.") {
		t.Errorf("an api_key account's secret sealed in a closed folder: %q", said)
	}

	// Builder b runs on Claude Code with the account anthropic.plan, here of
	// a kind Claude Code does not run on.
	w = newWaitWorld(t)
	if err := os.WriteFile(w.s.o.Paths.Config(), []byte("schema_version = 1\n[accounts.anthropic.plan]\nkind = \"chatgpt\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Read(w.s.o.Paths); err == nil || !strings.Contains(err.Error(), "accounts.anthropic.plan") {
		t.Fatalf("the config's read of Builder b's account of a kind its harness does not run on: %v", err)
	}
	tk = w.file("b", "its config refused", false)
	w.tick()
	if said := w.said(tk.ID); len(said) != 1 || !strings.Contains(said[0], "Builder b, on account anthropic.plan: this machine's saasy config could not be read, so no Builder starts here") {
		t.Errorf("an account of a kind its harness does not run on: %q", said)
	}

	start := newClock().Now()
	s, _, logged, f, _ := planMachine(t, planSignIn(start.Add(-50*time.Minute), start.Add(10*time.Minute)))
	s.svc.Builders, s.cap = []string{"api"}, 5
	bound := renewBound
	renewBound = 100 * time.Millisecond
	release := make(chan struct{})
	t.Cleanup(func() { renewBound = bound })
	s.signIns.Pause = func(context.Context, time.Duration) error { <-release; return nil }
	f.Edit(func(f *testutil.FakeOpenAI) { f.TokenFails = []int{503} })
	going, err := s.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "waits on a renewal going"})
	if err != nil {
		t.Fatal(err)
	}
	candidates, _, err := s.candidates()
	if err != nil {
		t.Fatal(err)
	}
	s.pick(t.Context(), s.lastCharter, candidates, nil, nil)
	s.renewals.mu.Lock()
	still := s.renewals.going["plan"] != nil
	s.renewals.mu.Unlock()
	close(release)
	s.background.Wait()
	if got, _ := s.svc.Store.ReadTicket(going.ID); !still || len(got.Comments) != 0 {
		t.Errorf("a renewal still going when the pick stopped waiting (going %v): %+v\n%s", still, got.Comments, logged.String())
	}
}

// planBuilder is planMachine's Codex Builder api on the account plan.
var planBuilder = config.Builder{Harness: config.VendorCodex, Account: "plan", Model: "gpt-6-astra", Effort: "high"}

// readyOf is how the pick finds api on plan: ready, a passing trouble, or
// its reason's kind.
func readyOf(s *server) (string, *reason) {
	_, r, ok := s.readyToStart("api", planBuilder)
	switch {
	case ok:
		return "ready", nil
	case r == nil:
		return "passing", nil
	}
	return r.kind, r
}

// A Sign in with ChatGPT is said by its kind: one signed out, not admitted
// to the background; a renewal that failed on this machine; while a renewal
// OpenAI did not answer, a sign-in holding the account's lock, are passing
// troubles no ticket says. A renewal OpenAI refused at the pick, as at the
// first pick after a restart with a turn waiting, is said as the refused
// login's hold it starts, never as a token that could not be renewed.
func TestASignInWithChatGPTIsSaidByItsKindAndARefusedRenewalByItsHold(t *testing.T) {
	start := newClock().Now()
	expiring := planSignIn(start.Add(-50*time.Minute), start.Add(10*time.Minute))
	s, _, _, _, _ := planMachine(t, expiring)
	release, err := s.o.Credentials.LockChatGPT("plan")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := readyOf(s); got != "passing" {
		t.Errorf("a sign-in holding the account's lock: %s", got)
	}
	release()
	if err := s.o.Credentials.ForgetChatGPT(t.Context(), "plan", expiring); err != nil {
		t.Fatal(err)
	}
	if got, _ := readyOf(s); got != waitSignIn {
		t.Errorf("a sign-in signed out: %s", got)
	}
	record, _ := s.o.Credentials.ChatGPTFiles("plan")
	if err := os.WriteFile(record, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := readyOf(s); got != waitSignInUnread {
		t.Errorf("a sign-in that cannot be read: %s", got)
	}

	s, _, _, f, _ := planMachine(t, expiring)
	// A renewal that found the tokens sealed and the folder closed, not tried
	// again yet.
	s.renewals.mu.Lock()
	s.renewals.going, s.renewals.fails, s.renewals.next, s.renewals.said = map[string]chan struct{}{}, map[string]int{}, map[string]time.Time{"plan": start.Add(time.Hour)}, map[string]string{}
	s.renewals.mu.Unlock()
	s.renewed("plan", credentials.ChatGPTSignIn{}, false, credentials.ErrClosed, start)
	if got, _ := readyOf(s); got != waitClosed {
		t.Errorf("a renewal that found the folder closed: %s", got)
	}

	s, _, _, f, _ = planMachine(t, expiring)
	f.Edit(func(f *testutil.FakeOpenAI) { f.TokenFails = []int{503, 503, 503, 503} })
	if got, _ := readyOf(s); got != "passing" {
		t.Errorf("a renewal OpenAI did not answer: %s", got)
	}
	s, _, _, f, _ = planMachine(t, expiring)
	f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenStatus, f.TokenBody = http.StatusBadRequest, `{"error":"invalid_request","error_description":"The request is missing a field."}`
	})
	if got, _ := readyOf(s); got != waitRenewalFailed {
		t.Errorf("a renewal that failed on this machine: %s", got)
	}

	s, _, logged, f, _ := planMachine(t, expiring)
	s.svc.Builders, s.cap = []string{"api"}, 5
	f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenStatus, f.TokenBody = http.StatusBadRequest, `{"error":"invalid_grant","error_description":"The refresh token has been invalidated."}`
	})
	tk, err := s.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "waits at a restart"})
	if err != nil {
		t.Fatal(err)
	}
	candidates, _, err := s.candidates()
	if err != nil {
		t.Fatal(err)
	}
	s.pick(t.Context(), s.lastCharter, candidates, nil, nil)
	got, _ := s.svc.Store.ReadTicket(tk.ID)
	if n := len(got.Comments); n == 0 || got.Comments[n-1].Author != config.ActorSaasy || !strings.Contains(got.Comments[n-1].Text, "Builder api, on account openai.plan: the server refused its account's sign-in: `saasy login chatgpt plan` signs it in again") || strings.Contains(got.Comments[n-1].Text, "renewed") {
		t.Errorf("a refused login met by the pick's renewal: %+v\n%s", got.Comments, logged.String())
	}
}

// A held account's token near its end is not renewed by the pick, which
// asks the holds first; the first pick after the hold lifts renews it,
// waiting up to a minute, and the Builder starts.
func TestAHeldAccountsTokenIsRenewedByThePickOnlyOnceItsHoldLifts(t *testing.T) {
	start := newClock().Now()
	s, clk, _, f, _ := planMachine(t, planSignIn(start.Add(-50*time.Minute), start.Add(10*time.Minute)))
	asked := func() int { return len(f.Forms("/api/accounts/oauth/token")) }
	s.holds.put(&Hold{Server: config.ServerOpenAI, Account: "plan", Kind: HoldWindow, Reason: "held", Until: start.Add(5 * time.Minute)}, nil, s.log)
	if got, r := readyOf(s); got != waitUsageWindow || r.hold == nil || asked() != 0 {
		t.Fatalf("a held account near its token's end: %s, %d renewals", got, asked())
	}
	clk.Advance(6 * time.Minute)
	before := time.Now()
	if got, _ := readyOf(s); got != "ready" || asked() != 1 || time.Since(before) > renewBound {
		t.Errorf("the first pick after the lift: %s, %d renewals", got, asked())
	}
}

// serve status prints, right after the holds, each Builder the pick passes
// over with its account, the kind, since when, the tickets it waits on, and
// the reason's words, and each problem of the whole project that stands,
// since when and why, as the daemon wrote them beside its holds; an older
// holds file, written before them, reads as none; and a clean stop writes
// none.
func TestServeStatusSaysTheBuildersPassedOverAndTheProjectsProblems(t *testing.T) {
	w := newWaitWorld(t)
	p := w.s.o.Paths
	tk := w.file("b", "b's turn", false)
	w.hold(HoldRefused, time.Time{})
	since := w.clk.Now()
	w.tick()
	w.clk.Advance(time.Minute)
	w.s.staleSaid, w.s.charterSaid = true, "the charter's clone holds uncommitted changes (README.md)"
	w.tick()
	ours := LeaseStatus{Held: true, Holder: &LeaseBlob{Machine: "host-a", PID: os.Getpid()}}
	st := serveStatus(ours, p, "p", "host-a", w.clk.Now())
	if len(st.PassedOver) != 1 || st.PassedOver[0].Builder != "b" || st.PassedOver[0].Account != "anthropic.plan" || st.PassedOver[0].Kind != waitKeyRefused || !st.PassedOver[0].Since.Equal(since) || len(st.Problems) != 2 {
		t.Fatalf("the view written beside the holds: %+v", st)
	}
	var out bytes.Buffer
	printHolds(&out, cli.Palette{}, st)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	want := []string{
		"held server anthropic, account plan: refused, until saasy serve is started again",
		"passed over builder b, account anthropic.plan: key_refused, since " + since.UTC().Format(time.RFC3339) + ", waiting " + tk.ID + " (the server refused its account's key or login: mend it, then start `saasy serve` again",
		"problem stale_program, since " + w.clk.Now().UTC().Format(time.RFC3339) + ", last found " + w.clk.Now().UTC().Format(time.RFC3339) + ": saasy's own program file is not the one this daemon started from",
		"problem charter_holds_dispatch, since " + w.clk.Now().UTC().Format(time.RFC3339) + ", last found " + w.clk.Now().UTC().Format(time.RFC3339) + ": the charter holds every dispatch until it is mended: the charter's clone holds uncommitted changes (README.md)",
	}
	if len(lines) != len(want) {
		t.Fatalf("serve status's lines:\n%s", out.String())
	}
	for i := range want {
		if !strings.HasPrefix(lines[i], want[i]) {
			t.Errorf("line %d:\n%s\nwant it to begin:\n%s", i, lines[i], want[i])
		}
	}
	// Written as it changes: the problems gone, the line gone.
	w.s.staleSaid, w.s.charterSaid = false, ""
	w.tick()
	if st := serveStatus(ours, p, "p", "host-a", w.clk.Now()); len(st.Problems) != 0 || len(st.PassedOver) != 1 {
		t.Errorf("once the problems ended: %+v", st)
	}
	// An older holds file reads as none passed over and no problem.
	if err := os.WriteFile(p.Holds("p"), []byte(`{"written_at": "2026-12-01T00:00:00Z", "pid": 1, "holds": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := serveStatus(ours, p, "p", "host-a", w.clk.Now()); st.HoldsUnread != "" || st.PassedOver == nil || st.Problems == nil || len(st.PassedOver)+len(st.Problems) != 0 {
		t.Errorf("an older holds file: %+v", st)
	}
	// A clean stop writes none.
	w.s.sayNoHolds()
	if st := serveStatus(ours, p, "p", "host-a", w.clk.Now()); len(st.PassedOver)+len(st.Problems)+len(st.Holds) != 0 {
		t.Errorf("after a clean stop: %+v", st)
	}
}

// problemOf is the problem of kind the daemon last wrote beside its holds,
// nil where none stands.
func (w *waitWorld) problemOf(kind string) *Problem {
	w.t.Helper()
	written, err := ReadHolds(w.s.o.Paths, "p")
	if err != nil {
		w.t.Fatal(err)
	}
	for _, p := range written.Problems {
		if p.Kind == kind {
			return &p
		}
	}
	return nil
}

// A problem of the whole project is shown with when a check last found it:
// a charter found holding dispatch, while nothing waits to be picked and its
// read is not asked, keeps when it was found, never shown as found at a later
// tick; the next read of the charter that succeeds, the poll's or the take's,
// ends it. The records' problem a pull found ends with the next pull that
// succeeds, though a pause keeps the tick from reading them after it.
func TestAProblemIsShownWithItsLastFindingAndGoesAtTheNextCheckThatFindsItGone(t *testing.T) {
	w := newWaitWorld(t)
	ctx := context.Background()
	dispatch := func() {
		w.s.dispatch(ctx)
		w.s.sayView()
	}
	tk := w.file("b", "waits for the charter", false)
	dispatch()
	found := w.clk.Now()
	if p := w.problemOf(problemCharter); p == nil || !p.Since.Equal(found) || !p.Found.Equal(found) {
		t.Fatalf("a charter that holds dispatch, found: %+v", p)
	}
	if _, err := w.svc.Update(ctx, tk.ID, "backlog", func(x *ticket.Ticket) error { x.Status = ticket.StatusBacklog; return nil }); err != nil {
		t.Fatal(err)
	}
	w.clk.Advance(time.Minute)
	dispatch()
	if p := w.problemOf(problemCharter); p == nil || !p.Since.Equal(found) || !p.Found.Equal(found) {
		t.Errorf("a charter problem while nothing waits to be picked: %+v, want found at %s", p, found)
	}
	w.s.charterOf = func(context.Context) (*charter.Charter, error) { return w.ch, nil }
	if _, err := w.s.openCharter(ctx); err != nil {
		t.Fatal(err)
	}
	w.s.sayView()
	if p := w.problemOf(problemCharter); p != nil {
		t.Errorf("a charter problem after a read that succeeds: %+v", p)
	}

	was := pullAtTick
	t.Cleanup(func() { pullAtTick = was })
	pullAtTick = func(*ticket.Service, context.Context) (ticket.RecordsPull, error) {
		return ticket.RecordsPull{}, errors.New("the records' merge stopped on a conflict git could not settle")
	}
	dispatch()
	if p := w.problemOf(problemRecords); p == nil || !strings.Contains(p.Why, "could not settle") {
		t.Fatalf("the records not brought up to date: %+v", p)
	}
	pullAtTick = was
	if _, err := w.svc.Pause(ctx, "a pause while the records' problem stands"); err != nil {
		t.Fatal(err)
	}
	dispatch()
	if p := w.problemOf(problemRecords); p != nil {
		t.Errorf("the records pulled again under a pause: %+v", p)
	}
}

// With no holds file, serve status's lists of the Builders passed over and
// of the problems are empty lists in its JSON, never null.
func TestServeStatusWithNoHoldsFileGivesEmptyLists(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	raw, err := json.Marshal(serveStatus(LeaseStatus{}, p, "p", "host-a", newClock().Now()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"passed_over":[]`) || !strings.Contains(string(raw), `"problems":[]`) {
		t.Errorf("serve status with no holds file: %s", raw)
	}
}

// Two tickets of one Builder the charter does not register, its turn and a
// shadow it is marked for, stand apart in serve status, each with its own
// mend naming its own ticket; the tickets of one held Builder and account,
// its turn and the gate-again it is owed, stand together.
func TestServeStatusSaysEachTicketsOwnMend(t *testing.T) {
	w := newWaitWorld(t)
	turn := w.file("g", "g's turn", false)
	marked, _ := w.markedFor("shadowed by g", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbc4")
	w.mark(marked.ID, "g")
	own := w.file("e", "e's turn", false)
	holdsLane(t, w.svc, own.ID) // as the ticket owed does, or it would wait for its lane
	owed := w.owing("e", "e's, owed a gate-again")
	w.hold(HoldRefused, time.Time{})
	w.tick()
	st := serveStatus(LeaseStatus{}, w.s.o.Paths, "p", "host-a", w.clk.Now())
	mends, held := map[string]string{}, []string{}
	for _, p := range st.PassedOver {
		switch p.Builder {
		case "g":
			if len(p.Tickets) != 1 {
				t.Errorf("an unregistered Builder's entry holds %d tickets: %+v", len(p.Tickets), p)
				continue
			}
			mends[p.Tickets[0]] = p.Reason
		case "e":
			held = append(held, p.Tickets...)
		}
	}
	if !strings.Contains(mends[turn.ID], "`saasy ticket update "+turn.ID+" ") || !strings.Contains(mends[marked.ID], "`saasy ticket update "+marked.ID+" ") {
		t.Errorf("each ticket's own mend: %q", mends)
	}
	if slices.Sort(held); !slices.Equal(held, slices.Sorted(slices.Values([]string{own.ID, owed.ID}))) {
		t.Errorf("a held Builder's tickets together: %v, all %+v", held, st.PassedOver)
	}
}

// A comment's write is counted by what became of it: one whose landing could
// not be found out, and one that could not undo itself, count as said, the
// second said as an error in the log; any other failure leaves the reason
// unsaid, and the next tick writes it.
func TestACommentsWriteIsCountedByWhatBecameOfIt(t *testing.T) {
	was := sayOnTicket
	t.Cleanup(func() { sayOnTicket = was })
	for _, row := range []struct {
		err    error
		writes int
		log    string
	}{
		{&ticket.CommentUnknownError{ID: "x", Why: "no answer"}, 1, "the ticket may say why it waits"},
		{&ticket.CommentKeptError{ID: "x", Why: "the undo failed"}, 1, "level=ERROR msg=\"the ticket's comment could not undo itself"},
		{&ticket.CommentLostError{ID: "x", Why: "another commit landed at origin first"}, 3, "the ticket does not say why it waits; the next tick judges it afresh"},
		{&ticket.RefusedError{Err: errors.New("it moved since")}, 3, "the ticket does not say why it waits"},
	} {
		w := newWaitWorld(t)
		w.file("b", "b's turn", false)
		w.hold(HoldRefused, time.Time{})
		writes := 0
		sayOnTicket = func(*ticket.Service, context.Context, string, int, string) (*ticket.Ticket, error) {
			writes++
			return nil, row.err
		}
		for range 3 {
			w.tick()
		}
		if writes != row.writes || !strings.Contains(w.logged.String(), row.log) {
			t.Errorf("%T: %d writes in three ticks, want %d\n%s", row.err, writes, row.writes, w.logged.String())
		}
	}
}

// A stop during a tick's first write, a dropped gate-again's, lets that one
// finish and begins no other: the tick's next dropped gate-again is owed still,
// and its reason is left unsaid, both for the next daemon.
func TestAStopDuringAWriteBeginsNoOther(t *testing.T) {
	w := newWaitWorld(t)
	first, second := w.owing("g", "owed, its Builder unregistered"), w.owing("g", "owed too")
	turn := w.file("b", "b's turn", false)
	w.hold(HoldRefused, time.Time{})
	ctx, stop := context.WithCancel(context.Background())
	w.svc.Now = func() time.Time { stop(); return time.Now() } // a write alone asks the time
	w.tickWith(ctx)
	if owed := w.s.owedTickets(); len(owed) != 1 || len(w.told(first.ID))+len(w.told(second.ID)) != 1 || len(w.told(owed[0])) != 0 || len(w.said(turn.ID)) != 0 {
		t.Errorf("a stop during the first write: the gate-agains owed %v, said %q and %q, the turn %q", owed, w.told(first.ID), w.told(second.ID), w.said(turn.ID))
	}
}

// A reason whose write fails at every tick holds back no other: it is tried
// after the tick's other unsaid reasons, one write a tick, so the second is
// said at the next tick.
func TestAReasonWhoseWriteKeepsFailingHoldsBackNoOther(t *testing.T) {
	w := newWaitWorld(t)
	refused := w.file("b", "its write refused", false)
	other := w.file("e", "e's turn", false)
	w.hold(HoldRefused, time.Time{})
	was := sayOnTicket
	t.Cleanup(func() { sayOnTicket = was })
	var written []string
	sayOnTicket = func(svc *ticket.Service, ctx context.Context, id string, version int, text string) (*ticket.Ticket, error) {
		written = append(written, id)
		if id == refused.ID {
			return nil, errors.New("origin refused the push")
		}
		return was(svc, ctx, id, version, text)
	}
	for range 4 {
		w.tick()
	}
	if len(w.said(other.ID)) != 1 || len(written) != 4 || written[0] != refused.ID || written[1] != other.ID || written[2] != refused.ID || written[3] != refused.ID {
		t.Errorf("a reason whose write keeps failing beside another: written %v; the other said %q", written, w.said(other.ID))
	}
}

// Each kind's mend is its cause's, for what is not started, said whole: a
// shadow Builder the charter does not register is told to be registered or
// another marked, or the mark cleared, never the ticket readdressed; a shadow
// Builder whose entry takes no work is said by its entry, asked before the
// shadow rule; a real ticket whose own entry does not place it is said in the
// log alone; a refused organization by a sign-in as a member of one that
// may; a folder found holding what Claude Code does not write, or keeping a
// run's history, by both; and a Sign in with ChatGPT that cannot be read by
// what to do before the sign-in, which refuses one it cannot read.
func TestEachMendIsItsCausesForWhatIsNotStarted(t *testing.T) {
	more := " `saasy serve status` on host-a and the daemon's log there say more."
	unmark := func(id string) string {
		return "mark another Builder to shadow it, `saasy ticket update " + id + " --shadow <builder>`, or clear its mark, `saasy ticket update " + id + " --no-shadow`."
	}

	w := newWaitWorld(t)
	tk, _ := w.markedFor("marked g", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbd1")
	w.mark(tk.ID, "g")
	w.tick()
	if said := w.said(tk.ID); len(said) != 1 || said[0] != "host-a does not start this ticket's shadow: Builder g: the charter does not register it: register it, or "+unmark(tk.ID)+more {
		t.Errorf("a shadow Builder the charter does not register: %q", said)
	}

	w = newWaitWorld(t)
	w.ch.Roster.Entries[1].Active = false
	tk, _ = w.markedFor("marked c, its entry off", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbd2")
	w.tick()
	if said := w.said(tk.ID); len(said) != 1 || said[0] != "host-a does not start this ticket's shadow: Builder c, on account anthropic.plan: its entry in the charter's roster takes no work: turn the entry on, `saasy roster add` with its entry, or "+unmark(tk.ID)+more {
		t.Errorf("a shadow Builder whose entry takes no work: %q", said)
	}

	w = newWaitWorld(t)
	tk, _ = w.markedFor("its own entry unplaced", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbbd3")
	if _, err := w.svc.Update(context.Background(), tk.ID, "model", func(x *ticket.Ticket) error { x.Model = "claude-unlisted-1"; return nil }); err != nil {
		t.Fatal(err)
	}
	w.hold(HoldRefused, time.Time{})
	w.tick()
	if said := w.said(tk.ID); len(said) != 0 || !strings.Contains(w.logged.String(), "the ticket's own Builder or entry does not place it") {
		t.Errorf("a real ticket whose own entry does not place it: %q\n%s", said, w.logged.String())
	}

	for _, row := range []struct{ apiError, says string }{
		{"oauth_org_not_allowed", "the server refused its account's sign-in, since its organization may not use Claude Code: `saasy login claude plan` signs it in again as a member of an organization that may, and the hold lifts with no restart once that sign-in is recorded."},
		{runner.LoginFolderError, "saasy found its account's folder holding what Claude Code does not write there, or could not move a run's history out of it: the daemon's log there says which; take out what is not Claude Code's, or what keeps the history from leaving, then start `saasy serve` again; a sign-in does not mend it."},
	} {
		w := newWaitWorld(t)
		cfg := config.Default()
		cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}}
		if err := config.Save(w.s.o.Paths, cfg); err != nil {
			t.Fatal(err)
		}
		w.s.weigh(vendorRecord(run.StageSession, onAccount("plan"), func(r *ticket.RunRecord) {
			r.Outcome, r.SessionEnd, r.APIError = "success", ticket.SessionServer, row.apiError
		}))
		tk := w.file("b", "b's turn", false)
		w.tick()
		if said := w.said(tk.ID); len(said) != 1 || said[0] != "host-a passes this ticket over at its turn: Builder b, on account anthropic.plan: "+row.says+more {
			t.Errorf("%s: %q", row.apiError, said)
		}
	}

	start := newClock().Now()
	s, _, _, _, _ := planMachine(t, planSignIn(start.Add(-50*time.Minute), start.Add(time.Hour)))
	s.svc.Builders, s.cap = []string{"api"}, 5
	record, _ := s.o.Credentials.ChatGPTFiles("plan")
	if err := os.WriteFile(record, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	unread, err := s.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "its sign-in unread"})
	if err != nil {
		t.Fatal(err)
	}
	candidates, _, err := s.candidates()
	if err != nil {
		t.Fatal(err)
	}
	s.pick(t.Context(), s.lastCharter, candidates, nil, nil)
	got, _ := s.svc.Store.ReadTicket(unread.ID)
	if len(got.Comments) != 1 || got.Comments[0].Text != "host-a passes this ticket over at its turn: Builder api, on account openai.plan: its account's Sign in with ChatGPT could not be read on this machine: the daemon's log there names the file and why; mend it, or move the account's sign-in files out of the credentials folder, since `saasy login chatgpt plan` refuses to sign in over a sign-in it cannot read, then `saasy login chatgpt plan` signs it in again."+more {
		t.Errorf("a Sign in with ChatGPT that cannot be read: %+v", got.Comments)
	}
}

// No kind's words hold a path, a secret's name, or a vendor's message, though
// the holds' reasons hold all three; a Builder's name from a ticket is made
// printable and cut; and the comment is redacted of the run's secrets.
func TestEachKindsWordsHoldNoPathSecretNameOrVendorMessage(t *testing.T) {
	w := newWaitWorld(t)
	folder := w.s.o.Paths.Login("plan")
	vendor := "Your organization's billing is past due as of today"
	holds := []*Hold{
		{Kind: HoldRefused, Cause: waitKeyRefused, Reason: "the server refused the account's login or the account (authentication_failed); the daemon reads its secret PLAN_KEY only at its start"},
		{Kind: HoldRefused, Cause: waitFolderError, Reason: "saasy found the account's folder " + folder + " holding what Claude Code does not write there"},
		{Kind: HoldRefused, Cause: waitAccountRefused, Reason: "the server refused the account (billing_error), whose login is in the account's folder " + folder, Message: vendor},
		{Kind: HoldRefused, Cause: waitQuotaSpent, Reason: "quota_spent"},
		{Kind: HoldRefusedLogin, Reason: "the server refused the account's login (authentication_failed), Claude Code's own in the account's folder " + folder, RefusedAt: w.clk.Now()},
		{Kind: HoldRefusedLogin, Cause: waitOrgNotAllowed, Reason: "the server refused the account's login (oauth_org_not_allowed), Claude Code's own in the account's folder " + folder, RefusedAt: w.clk.Now()},
		{Kind: HoldWindow, Reason: "the server rejected a usage window of the account until its reset (five_hour)", Until: w.clk.Now().Add(time.Hour)},
		{Kind: HoldPlanLimit, Message: vendor, Since: w.clk.Now(), Until: w.clk.Now().Add(time.Hour), TriesEnd: w.clk.Now().Add(planTriesEnd)},
		{Kind: HoldPlanLimit, Message: vendor, Since: w.clk.Now(), TriesEnd: w.clk.Now().Add(planTriesEnd)},
	}
	kinds := []string{waitConfigUnread, waitNoAccount, waitAccountMissing, waitAccountKind, waitSecretMissing, waitClosed, waitLoginFolder, waitSignIn, waitSignInUnread, waitRenewalFailed, waitLockFault, waitUnregistered, waitShadowMark, waitShadowEntry}
	var reasons []reason
	for _, h := range holds {
		h.Server, h.Account = config.ServerAnthropic, "plan"
		reasons = append(reasons, reason{builder: "b", account: accountKey(config.ServerAnthropic, "plan"), kind: holdWait(h), hold: h})
	}
	for _, k := range kinds {
		reasons = append(reasons, reason{builder: "b", account: accountKey(config.ServerAnthropic, "plan"), kind: k})
	}
	seen := map[string]bool{}
	for _, r := range reasons {
		for _, start := range []string{startTurn, startGateAgain, startShadow} {
			text := w.s.comment(&standing{reason: r, ticket: "ex-1234567", start: start})
			for _, never := range []string{folder, w.s.o.Paths.Root, "PLAN_KEY", vendor, "authentication_failed", "billing_error", "five_hour", "a reason of kind"} {
				if strings.Contains(text, never) {
					t.Errorf("the words of %s hold %q: %s", r.kind, never, text)
				}
			}
		}
		seen[r.kind] = true
	}
	if len(seen) != len(holds)+len(kinds) {
		t.Errorf("%d kinds, %d told apart", len(holds)+len(kinds), len(seen))
	}
	if got := printableBuilder("a\x1b[31mred" + string(rune(0x2028)) + strings.Repeat("x", 100)); strings.ContainsRune(got, 0x1b) || strings.ContainsRune(got, 0x2028) || len([]rune(got)) > builderMax+3 {
		t.Errorf("a Builder's name from a ticket as said: %q", got)
	}
	tk := w.file("b", "b's turn", false)
	if !w.s.say(context.Background(), tk.ID, tk.Version, "it names "+claudeLogin) || strings.Contains(w.said(tk.ID)[0], claudeLogin) {
		t.Errorf("a comment holding a secret's value: %q", w.said(tk.ID))
	}
}

package daemon

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The vendor's fields of a session's end, as a run's record keeps them.
var (
	// overloaded is the vendor's passing trouble: a 529.
	overloaded = func(r *ticket.RunRecord) {
		r.Outcome, r.TerminalReason, r.APIErrorStatus, r.APIError = "success", "api_error", 529, "overloaded"
	}
	// limited is a 429.
	limited = func(r *ticket.RunRecord) {
		r.Outcome, r.TerminalReason, r.APIErrorStatus, r.APIError = "success", "api_error", 429, "rate_limit"
	}
	// completed is a session that reached a result of its own.
	completed = func(r *ticket.RunRecord) { r.Outcome, r.TerminalReason = "success", "completed" }
	// declared is the Builder's declared outcome.
	declared = func(r *ticket.RunRecord) { r.Declared = "cannot-complete" }
)

// stoppedBy is a session the run's stop ended, for cause.
func stoppedBy(cause string) func(r *ticket.RunRecord) {
	return func(r *ticket.RunRecord) { r.Stopped, r.Failure.Cause = true, cause }
}

// claude is the entry of a Builder's run on Claude Code that the tests'
// records carry.
var claude = ticket.BuilderEntry("", config.VendorClaudeCode, "", "")

// rejected is a usage window the vendor rejected until resets.
func rejected(resets time.Time) func(r *ticket.RunRecord) {
	return func(r *ticket.RunRecord) {
		r.UsageAfter = usage("rejected", "five_hour", 1, resets)
	}
}

// usage is the account's usage as a session's last report gave it: the
// vendor's status of the window named, at used, resetting at resets.
func usage(status, name string, used float64, resets time.Time) *ticket.RunUsage {
	return &ticket.RunUsage{Status: status, Window: name, Windows: []ticket.UsageWindow{{Name: name, Used: used, ResetsAt: resets.Unix()}}}
}

// vendorRecord is the record of a run of ex-3f9a1c2 that failed at stage,
// or is in review when stage is ""; each of change sets the vendor's fields.
func vendorRecord(stage string, change ...func(r *ticket.RunRecord)) *ticket.RunRecord {
	r := &ticket.RunRecord{RunID: backstopRun, Ticket: "ex-3f9a1c2", BuilderPart: ticket.BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview}
	if stage != "" {
		r.Status, r.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: stage, Reason: "x"}
	}
	for _, change := range change {
		change(r)
	}
	return r
}

// holdLog is a log for a hold under test, and what it said.
func holdLog() (*slog.Logger, *lockedLog) {
	logged := &lockedLog{}
	return slog.New(slog.NewTextHandler(logged, nil)), logged
}

// What a run's record says of the vendor, by the rows of the table and the
// usage window, through the reading alone.
func TestWhatARunsRecordSaysOfTheVendor(t *testing.T) {
	resets := time.Date(2026, 10, 10, 22, 0, 0, 0, time.UTC)
	vendor := func(outcome, reason string, status int, apiError string) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) {
			r.Outcome, r.TerminalReason, r.APIErrorStatus, r.APIError = outcome, reason, status, apiError
		}
	}
	for _, c := range []struct {
		what string
		rec  *ticket.RunRecord
		want string
	}{
		{"a session with no result message", vendorRecord(run.StageSession), "trouble"},
		{"a session the CLI crashed out of", vendorRecord(run.StageSession, vendor("error_during_execution", "", 0, "")), "trouble"},
		{"a session ended on 429", vendorRecord(run.StageSession, limited), "trouble"},
		{"a session ended on 529", vendorRecord(run.StageSession, overloaded), "trouble"},
		{"a session ended on a 5xx", vendorRecord(run.StageSession, vendor("success", "api_error", 503, "server_error")), "trouble"},
		{"a session ended on an API error with no status", vendorRecord(run.StageSession, vendor("success", "api_error", 0, "")), "trouble"},

		{"a session with no login", vendorRecord(run.StageSession, vendor("success", "api_error", 0, "authentication_failed")), "refused"},
		{"a session refused for billing", vendorRecord(run.StageSession, vendor("success", "api_error", 0, "billing_error")), "refused"},
		{"a session of an account on hold", vendorRecord(run.StageSession, vendor("success", "api_error", 0, "account_on_hold")), "refused"},
		{"a session of an organisation not allowed", vendorRecord(run.StageSession, vendor("success", "api_error", 403, "oauth_org_not_allowed")), "refused"},

		{"a session ended on 429 on a window the vendor rejected", vendorRecord(run.StageSession, limited, rejected(resets)), "rejected"},
		{"a gate failure on a window the vendor rejected", vendorRecord(run.StageGate, completed, rejected(resets)), "rejected"},

		{"a run in review", vendorRecord("", completed), "answered"},
		{"a run in review whose window was rejected after its result", vendorRecord("", completed, rejected(resets)), "answered"},
		{"a session at its turn cap", vendorRecord(run.StageSession, vendor("error_max_turns", "max_turns", 0, "")), "answered"},
		{"the Builder's declared outcome", vendorRecord(run.StageSession, completed, declared), "answered"},
		{"the Builder's declared outcome, then a session with no result", vendorRecord(run.StageSession, declared), ""},
		{"a session ended on a request the vendor refused as such", vendorRecord(run.StageSession, vendor("success", "api_error", 400, "invalid_request")), "answered"},
		{"a gate failure after the session's result", vendorRecord(run.StageGate, completed), "answered"},

		{"a launch that started no session", vendorRecord(run.StageLaunch), ""},
		{"a gate-again, which has no session", vendorRecord(run.StagePush, func(r *ticket.RunRecord) { r.Continues = fakeRun }), ""},
		{"a session stopped at its own time limit before its result", vendorRecord(run.StageSession, func(r *ticket.RunRecord) { r.Stopped = true }), ""},
		{"a session stopped by the run's time limit", vendorRecord(run.StageSession, stoppedBy(ticket.CauseTimeLimit)), ""},
		{"a session interrupted by a stop", vendorRecord(run.StageSession, stoppedBy(ticket.CauseInterrupt)), ""},
		{"a session interrupted after the vendor's 529", vendorRecord(run.StageSession, overloaded, stoppedBy(ticket.CauseInterrupt)), ""},
		{"a rejected window with no reset", vendorRecord(run.StageGate, func(r *ticket.RunRecord) {
			r.UsageAfter = &ticket.RunUsage{Status: "rejected", Windows: []ticket.UsageWindow{}}
		}), ""},
	} {
		w := vendorWordOf(c.rec)
		got := ""
		switch {
		case w.refused != "":
			got = "refused"
		case !w.resets.IsZero():
			got = "rejected"
			if !w.resets.Equal(resets) {
				t.Errorf("%s: resets at %s, want %s", c.what, w.resets, resets)
			}
		case w.trouble != "":
			got = "trouble"
		case w.answered:
			got = "answered"
		}
		if got != c.want {
			t.Errorf("%s: read as %q (%+v), want %q", c.what, got, w, c.want)
		}
	}
}

// Beside a refused commit's wait, a vendor's end at session whose salvage
// Collect refused waits, and is the vendor's trouble for the hold all the
// same, never an answer, as it is with none refused; an interrupt's end with
// a refusal says nothing of the vendor, as with none.
func TestARefusedCommitLeavesTheVendorsTroubleToTheHold(t *testing.T) {
	refused := func(r *ticket.RunRecord) { r.RefusedCommit = strings.Repeat("d", 40) }
	vendorEnd := func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionServer, "error_during_execution" }
	interrupted := func(r *ticket.RunRecord) {
		r.SessionEnd, r.Failure.Cause = ticket.SessionInterrupt, ticket.CauseInterrupt
	}
	for _, c := range []struct {
		what    string
		rec     *ticket.RunRecord
		trouble bool
	}{
		{"a vendor's end, refused", vendorRecord(run.StageSession, vendorEnd, refused), true},
		{"a vendor's end", vendorRecord(run.StageSession, vendorEnd), true},
		{"an interrupt's end, refused", vendorRecord(run.StageSession, interrupted, refused), false},
		{"an interrupt's end", vendorRecord(run.StageSession, interrupted), false},
	} {
		w := vendorWordOf(c.rec)
		if (w.trouble != "") != c.trouble || w.answered || w.refused != "" {
			t.Errorf("%s: read as %+v", c.what, w)
		}
		if j := judge(c.rec); (c.rec.RefusedCommit != "") != (j.verdict == verdictWait) {
			t.Errorf("%s: judged %q (%s)", c.what, j.verdict, j.why)
		}
	}
	// The hold per server: the record's server is its harness's.
	var h holds
	log, _ := holdLog()
	h.weighed(vendorRecord(run.StageSession, vendorEnd, refused), newClock().Now(), log)
	if h.until().IsZero() || h.failures[config.ServerAnthropic] != 1 {
		t.Errorf("a vendor's end, refused, held until %s with %d in a row", h.until(), h.failures[config.ServerAnthropic])
	}
}

// weighed is a Claude run's end weighed against h as the daemon weighs it,
// by what its record says (vendorWordOf).
func (h *holds) weighed(rec *ticket.RunRecord, now time.Time, log *slog.Logger) {
	h.weigh(rec, vendorWordOf(rec), now, log, mends{})
}

// until is the end of the hold on anthropic, the tests' records' server,
// or of its accounts' where none holds the server: zero where none stands.
func (h *holds) until() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.servers[config.ServerAnthropic]; s != nil {
		return s.Until
	}
	if a := h.accounts[accountKey(config.ServerAnthropic, noAccount(config.ServerAnthropic))]; a != nil {
		return a.Until
	}
	return time.Time{}
}

// heldNow is the hold of the tests' records' server and account at now.
func (h *holds) heldNow(now time.Time, log *slog.Logger) bool {
	return h.held(config.ServerAnthropic, "", now, log, mends{})
}

// The hold and the table apart: a run whose session_end is vendor is read for
// the vendor's trouble from its own end, whatever cause its failure names
// after it (the run's time limit, a stop) and whatever stage, and never as an
// answer: a transient hold already standing is neither lifted nor its count
// set back. The ticket's own judgement reads the record as it is, the time
// limit waiting. A session_end interrupt says nothing either way, at session
// or after it.
func TestAVendorsEndIsTroubleWhateverCauseCameAfterIt(t *testing.T) {
	vendorEnd := func(cause string) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.Failure.Cause = ticket.SessionServer, "error_during_execution", cause
		}
	}
	interrupted := func(r *ticket.RunRecord) {
		r.SessionEnd, r.Outcome, r.Failure.Cause = ticket.SessionInterrupt, "error_during_execution", ticket.CauseInterrupt
	}
	for _, c := range []struct {
		what    string
		rec     *ticket.RunRecord
		trouble bool
		verdict string
	}{
		{"a vendor's end at session, the time limit after it", vendorRecord(run.StageSession, vendorEnd(ticket.CauseTimeLimit)), true, verdictWait},
		{"a vendor's end at its push, the time limit after it", vendorRecord(run.StagePush, vendorEnd(ticket.CauseTimeLimit)), true, verdictGateAgain},
		{"a vendor's end at session, a stop after it", vendorRecord(run.StageSession, vendorEnd(ticket.CauseInterrupt)), true, verdictAgain},
		{"a vendor's end at the scan, a stop after it", vendorRecord(run.StageScan, vendorEnd(ticket.CauseInterrupt)), true, verdictWait},
		{"an interrupt's end at session", vendorRecord(run.StageSession, interrupted), false, verdictAgain},
		{"an interrupt's end at its push", vendorRecord(run.StagePush, interrupted), false, verdictGateAgain},
	} {
		if w := vendorWordOf(c.rec); (w.trouble != "") != c.trouble || w.answered || w.refused != "" {
			t.Errorf("%s: read as %+v", c.what, w)
		}
		if j := judge(c.rec); j.verdict != c.verdict {
			t.Errorf("%s: judged %q (%s), want %q", c.what, j.verdict, j.why, c.verdict)
		}
		clk := newClock()
		log, _ := holdLog()
		var h holds
		h.weighed(vendorRecord(run.StageSession, overloaded), clk.Now(), log)
		standing := h.until()
		h.weighed(c.rec, clk.Now(), log)
		if want := 1 + map[bool]int{true: 1}[c.trouble]; h.until().Before(standing) || h.failures[config.ServerAnthropic] != want {
			t.Errorf("%s: the standing hold, until %s, is until %s with %d in a row, want %d", c.what, standing, h.until(), h.failures[config.ServerAnthropic], want)
		}
	}
}

// fakeRun is a run ID no test's child says.
const fakeRun = "44444444-5555-4666-8777-888888888888"

// With a fake clock: each failure of the server's passing trouble in a row
// holds for twice as long as the one before, from two minutes up to thirty,
// and no longer; each hold stands until its end and not a second past it, and
// is said once when it starts, with its server, its kind, its reason, and its
// end, and once when it runs out.
func TestTheVendorHoldDoublesToThirtyMinutes(t *testing.T) {
	clk := newClock()
	log, logged := holdLog()
	var h holds
	if h.heldNow(clk.Now(), log) {
		t.Fatal("a daemon just started holds")
	}
	for i, want := range []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		h.weighed(vendorRecord(run.StageSession, overloaded), clk.Now(), log)
		if end := clk.Now().Add(want); !h.until().Equal(end) || h.failures[config.ServerAnthropic] != i+1 {
			t.Fatalf("failure %d: held until %s with %d in a row, want %s (%s)", i+1, h.until(), h.failures[config.ServerAnthropic], end, want)
		}
		clk.Advance(want - time.Second)
		if !h.heldNow(clk.Now(), log) {
			t.Fatalf("failure %d: the hold of %s lifted a second before its end", i+1, want)
		}
		clk.Advance(time.Second)
		if h.heldNow(clk.Now(), log) {
			t.Fatalf("failure %d: the hold of %s stands at its end", i+1, want)
		}
	}
	if got := backoff(64); got != holdMost {
		t.Errorf("the hold after 64 failures in a row: %s", got)
	}
	said := logged.String()
	if starts, lifts := strings.Count(said, "the hold on a server starts"), strings.Count(said, "the hold on a server has run out"); starts != 6 || lifts != 6 {
		t.Errorf("%d holds said to start and %d to run out, want 6 each:\n%s", starts, lifts, said)
	}
	for _, want := range []string{`level=WARN msg="the hold on a server starts`, "server=anthropic", "kind=passing_trouble", `reason="the vendor did not answer the session's last request (1 in a row)"`, "until=2026-10-07T12:02:00Z", "failures=6"} {
		if !strings.Contains(said, want) {
			t.Errorf("want %q in the log:\n%s", want, said)
		}
	}
}

// A result ends the backoff: a run whose session reached a result of its own
// ends the hold, said once, and the count with it, so that the next failure of
// the vendor's holds for two minutes again; a run with no session says nothing
// of the vendor and leaves the hold as it was; and a hold that runs out by
// itself keeps the count.
func TestASessionThatReachedAResultEndsTheVendorHoldAndItsCount(t *testing.T) {
	clk := newClock()
	log, logged := holdLog()
	var h holds
	trouble := vendorRecord(run.StageSession, overloaded)
	h.weighed(trouble, clk.Now(), log)
	h.weighed(trouble, clk.Now(), log)
	end := clk.Now().Add(4 * time.Minute)
	if !h.until().Equal(end) || strings.Count(logged.String(), "the hold on a server is made longer") != 1 {
		t.Fatalf("after two failures at once: held until %s\n%s", h.until(), logged.String())
	}
	for _, rec := range []*ticket.RunRecord{vendorRecord(run.StageLaunch), vendorRecord(run.StagePush, func(r *ticket.RunRecord) { r.Continues = fakeRun })} {
		h.weighed(rec, clk.Now(), log)
	}
	if !h.heldNow(clk.Now(), log) || !h.until().Equal(end) || h.failures[config.ServerAnthropic] != 2 {
		t.Fatalf("a run with no session changed the hold: until %s, %d in a row", h.until(), h.failures[config.ServerAnthropic])
	}

	clk.Advance(time.Minute)
	h.weighed(vendorRecord("", completed), clk.Now(), log)
	if h.heldNow(clk.Now(), log) || h.failures[config.ServerAnthropic] != 0 {
		t.Fatalf("a run in review left the hold: until %s, %d in a row", h.until(), h.failures[config.ServerAnthropic])
	}
	h.weighed(vendorRecord(run.StageGate, completed), clk.Now(), log)
	if n := strings.Count(logged.String(), "the hold on a server is lifted: a session reached a result"); n != 1 {
		t.Errorf("the lift was said %d times:\n%s", n, logged.String())
	}
	h.weighed(trouble, clk.Now(), log)
	if !h.until().Equal(clk.Now().Add(holdFirst)) || h.failures[config.ServerAnthropic] != 1 {
		t.Errorf("the failure after a result: until %s, %d in a row", h.until(), h.failures[config.ServerAnthropic])
	}

	clk.Advance(holdFirst)
	if h.heldNow(clk.Now(), log) {
		t.Fatal("the hold stands at its end")
	}
	h.weighed(trouble, clk.Now(), log)
	if !h.until().Equal(clk.Now().Add(2*holdFirst)) || h.failures[config.ServerAnthropic] != 2 {
		t.Errorf("the failure after a hold ran out: until %s, %d in a row", h.until(), h.failures[config.ServerAnthropic])
	}
}

// windowUntil is the end of the hold on the tests' records' account, those
// that name none holding every account of anthropic: zero where none stands.
func (h *holds) windowUntil() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a := h.accounts[accountKey(config.ServerAnthropic, noAccount(config.ServerAnthropic))]; a != nil {
		return a.Until
	}
	return time.Time{}
}

// A failed run on a usage window the server rejected holds the account until
// the window's reset and a minute, whatever the server's count, which it does
// not raise, and a failure meanwhile does not shorten it; a window whose reset
// has passed holds the server as its passing trouble does; and a rejected
// window holds on a run that failed for the work's own reason too.
func TestARejectedUsageWindowHoldsUntilItsResetAndAMinute(t *testing.T) {
	clk := newClock()
	log, logged := holdLog()
	var h holds
	trouble := vendorRecord(run.StageSession, overloaded)
	for range 3 {
		h.weighed(trouble, clk.Now(), log)
	}
	resets := clk.Now().Add(3 * time.Hour)
	end := resets.Add(time.Minute)
	h.weighed(vendorRecord(run.StageSession, limited, rejected(resets)), clk.Now(), log)
	if !h.windowUntil().Equal(end) || h.failures[config.ServerAnthropic] != 3 {
		t.Fatalf("held until %s with %d in a row, want the reset and a minute, %s", h.windowUntil(), h.failures[config.ServerAnthropic], end)
	}
	for _, want := range []string{`reason="the server rejected a usage window of the account until its reset (five_hour)"`, "kind=usage_window", "until=" + end.Format(time.RFC3339)} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("want %q in the log:\n%s", want, logged.String())
		}
	}
	h.weighed(trouble, clk.Now(), log)
	if !h.windowUntil().Equal(end) {
		t.Errorf("a failure while held until the reset moved the hold to %s", h.windowUntil())
	}
	clk.Advance(end.Sub(clk.Now()) - time.Second)
	if !h.heldNow(clk.Now(), log) {
		t.Fatal("the hold lifted a second before the reset and a minute")
	}
	clk.Advance(time.Second)
	if h.heldNow(clk.Now(), log) {
		t.Fatal("the hold stands at the reset and a minute")
	}

	h.weighed(vendorRecord(run.StageSession, limited, rejected(clk.Now().Add(-2*time.Minute))), clk.Now(), log)
	if want := clk.Now().Add(holdMost); !h.until().Equal(want) || h.failures[config.ServerAnthropic] != 5 {
		t.Errorf("a window whose reset has passed: until %s with %d in a row, want %s", h.until(), h.failures[config.ServerAnthropic], want)
	}
	var gate holds
	later := clk.Now().Add(time.Hour)
	gate.weighed(vendorRecord(run.StageGate, completed, rejected(later)), clk.Now(), log)
	if !gate.windowUntil().Equal(later.Add(time.Minute)) || gate.failures[config.ServerAnthropic] != 0 {
		t.Errorf("a gate failure on a rejected window: until %s with %d in a row", gate.windowUntil(), gate.failures[config.ServerAnthropic])
	}
}

// With a fake clock: no result lifts the hold a rejected usage window set on
// the account before the window's reset and a minute, since a run already
// going when the window was rejected can end with one; the result sets the
// server's count back and lifts the server's backoff all the same, which held
// beside the window, and the window's hold stands to its end and not a second
// past it. Once it has run out, a result lifts a backoff hold as ever.
func TestNoResultLiftsARejectedWindowsHoldBeforeItsEnd(t *testing.T) {
	clk := newClock()
	log, logged := holdLog()
	var h holds
	end := clk.Now().Add(10 * time.Minute).Add(holdPastReset)
	h.weighed(vendorRecord(run.StageSession, limited, rejected(clk.Now().Add(10*time.Minute))), clk.Now(), log)
	clk.Advance(time.Minute)
	h.weighed(vendorRecord("", completed), clk.Now(), log)
	if !h.heldNow(clk.Now(), log) || !h.windowUntil().Equal(end) || h.failures[config.ServerAnthropic] != 0 {
		t.Fatalf("a result during a rejected window's hold: held until %s, want %s\n%s", h.windowUntil(), end, logged.String())
	}
	if strings.Contains(logged.String(), "is lifted") {
		t.Errorf("a result was said to lift a rejected window's hold:\n%s", logged.String())
	}

	trouble := vendorRecord(run.StageSession, overloaded)
	for range 4 {
		h.weighed(trouble, clk.Now(), log)
	}
	if want := clk.Now().Add(backoff(4)); !h.until().Equal(want) || !want.After(end) {
		t.Fatalf("four failures in a row during the window's hold: until %s, want %s", h.until(), want)
	}
	h.weighed(vendorRecord("", completed), clk.Now(), log)
	if !h.windowUntil().Equal(end) || h.failures[config.ServerAnthropic] != 0 || !strings.Contains(logged.String(), "the hold on a server is lifted: a session reached a result") {
		t.Fatalf("a result after the backoff: the window until %s with %d in a row\n%s", h.windowUntil(), h.failures[config.ServerAnthropic], logged.String())
	}
	clk.Advance(end.Sub(clk.Now()) - time.Second)
	if !h.heldNow(clk.Now(), log) {
		t.Fatal("the window's hold lifted a second before its end")
	}
	clk.Advance(time.Second)
	if h.heldNow(clk.Now(), log) {
		t.Fatal("the window's hold stands at its end")
	}

	h.weighed(trouble, clk.Now(), log)
	h.weighed(vendorRecord("", completed), clk.Now(), log)
	if h.heldNow(clk.Now(), log) || h.failures[config.ServerAnthropic] != 0 {
		t.Errorf("a result after the window's hold left a backoff hold: until %s with %d in a row", h.until(), h.failures[config.ServerAnthropic])
	}
}

// endChild starts the stand-in (failingChild) as the run runID of tk, whose
// end the records already hold, and waits until its end has been handled.
func endChild(t *testing.T, s *server, logged *lockedLog, record string, tk *ticket.Ticket, runID string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(record, "id-"+tk.ID), []byte(runID), 0o644); err != nil {
		t.Fatal(err)
	}
	now, err := s.svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.launch(now, s.o.Secrets, time.Hour, false)
	await(t, logged, "the end of run "+runID+" to be handled", func() bool { return s.children.Count() == 0 })
}

// The hold at a child's end and at the tick: a child whose run failed at its
// session on the server's passing trouble starts the hold, and its end is
// recorded and judged all the same, its ticket returned to ready. While the
// hold stands a gate-again owed of a Builder on that server is not started,
// while the project's pause is still looked at and said, and its lift, and the
// tick goes on to the charter, which this root does not have, for the Builders
// of other servers; once the hold has run out, said once at the tick, the
// gate-again owed is looked at and started, and the row waits for its end.
// The daemon over a bare remote is in vendorhold_integration_test.go.
func TestTheVendorHoldStopsThePickAndNotTheEndOfARun(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	s.cap = 2
	record := failingChild(t, s)
	ctx := t.Context()
	tk, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: "the vendor is overloaded"})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e51"
	failAt(t, p, svc, tk, runID, run.StageSession, false, overloaded)
	endChild(t, s, logged, record, tk, runID)
	if !s.heldFor(config.ServerAnthropic, "claude") || !s.holds.until().Equal(clk.Now().Add(holdFirst)) {
		t.Fatalf("after the vendor's failure: held until %s\n%s", s.holds.until(), logged.String())
	}
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("the failed run's end was not recorded and judged under the hold: %+v, %v\n%s", got, err, logged.String())
	}
	if n := strings.Count(logged.String(), "the hold on a server starts"); n != 1 || !strings.Contains(logged.String(), "run="+runID) {
		t.Errorf("the hold was said %d times:\n%s", n, logged.String())
	}

	// A gate-again owed of a Builder on the held server, its ticket failed:
	// the hold is asked once the ticket is read.
	owed, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: "owed a gate-again"})
	if err != nil {
		t.Fatal(err)
	}
	failAt(t, p, svc, owed, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52", run.StagePR, true)
	ch := &charter.Charter{Project: "p", Builders: config.Builders{"b": claudeMachine(t, s)}}
	s.owe(owed.ID)
	s.startOwed(ch, s.owedTickets(), map[string]bool{})
	if owed := s.owedTickets(); len(owed) != 1 || s.children.Count() != 0 || strings.Contains(logged.String(), "gate-again run owed") {
		t.Fatalf("a gate-again owed was looked at while held: owed %v\n%s", owed, logged.String())
	}
	if _, err := svc.Pause(ctx, "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	s.dispatch(ctx)
	s.dispatch(ctx)
	if s.charterSaid != "" || s.children.Count() != 0 {
		t.Fatalf("a paused tick went on to the pick: charter %q", s.charterSaid)
	}
	if n := strings.Count(logged.String(), "the project is paused"); n != 1 {
		t.Errorf("the pause was said %d times while held:\n%s", n, logged.String())
	}
	if _, err := svc.Unpause(ctx); err != nil {
		t.Fatal(err)
	}
	s.dispatch(ctx)
	if !strings.Contains(logged.String(), "the project's pause is lifted") {
		t.Fatalf("the unpause, while held:\n%s", logged.String())
	}
	if s.charterSaid == "" {
		t.Errorf("a tick under one server's hold did not go on to the charter, which other servers' Builders are picked by:\n%s", logged.String())
	}

	clk.Advance(holdFirst)
	s.dispatch(ctx)
	s.dispatch(ctx)
	if n := strings.Count(logged.String(), "the hold on a server has run out"); n != 1 {
		t.Errorf("the hold's end was said %d times:\n%s", n, logged.String())
	}
	s.startOwed(ch, s.owedTickets(), map[string]bool{})
	if owed := s.owedTickets(); len(owed) != 0 {
		t.Errorf("the gate-again owed was not looked at once the hold ran out: %v", owed)
	}
	// The gate-again's stand-in writes its arguments into record, which is
	// removed once the row returns: its end is waited for, as endChild waits.
	await(t, logged, "the end of the gate-again to be handled", func() bool { return s.children.Count() == 0 })
	if args, err := os.ReadFile(filepath.Join(record, "args-"+owed.ID)); err != nil || !strings.Contains(string(args), "--gate-again") {
		t.Errorf("the gate-again owed was not started once the hold ran out: %q, %v\n%s", args, err, logged.String())
	}
}

// The end of a run whose record holds a usage window at 90% or more is said
// once, as a warning naming the window and its reset; one under 90% is not
// said; and a window the vendor gave no name or reset is said as such.
func TestAUsageWindowAt90PercentIsSaidOncePerRun(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	record := failingChild(t, s)
	resets := time.Date(2026, 10, 10, 22, 0, 0, 0, time.UTC)
	window := func(utilization float64) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) {
			r.UsageAfter = usage("allowed_warning", "seven_day", utilization, resets)
		}
	}
	runs := map[float64]string{0.9: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e61", 0.89: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e62"}
	for _, utilization := range []float64{0.9, 0.89} {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "uses the window"})
		if err != nil {
			t.Fatal(err)
		}
		failAt(t, p, svc, tk, runs[utilization], run.StageGate, true, completed, window(utilization))
		endChild(t, s, logged, record, tk, runs[utilization])
	}
	var warned []string
	for _, line := range strings.Split(logged.String(), "\n") {
		if strings.Contains(line, "a usage window of the account is 90% used or more") {
			warned = append(warned, line)
		}
	}
	if len(warned) != 1 {
		t.Fatalf("the window was said %d times, want once:\n%s", len(warned), logged.String())
	}
	for _, want := range []string{"level=WARN", "window=seven_day", "resets=2026-10-10T22:00:00Z", "utilization=0.9", "run=" + runs[0.9]} {
		if !strings.Contains(warned[0], want) {
			t.Errorf("want %q in %s", want, warned[0])
		}
	}

	s.sayUsage(&ticket.RunRecord{RunID: fakeRun, UsageAfter: &ticket.RunUsage{Windows: []ticket.UsageWindow{{Used: 0.97}}}})
	if !strings.Contains(logged.String(), `window="(not named)"`) || !strings.Contains(logged.String(), `resets="not reported"`) {
		t.Errorf("a window with no name or reset:\n%s", logged.String())
	}
}

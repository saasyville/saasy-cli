package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// codexRecord is a Codex run's record on account plan, failed at its session
// as the server ended it, or in review when stage is "".
func codexRecord(runID, stage string, change ...func(r *ticket.RunRecord)) *ticket.RunRecord {
	r := vendorRecord(stage, change...)
	r.RunID, r.RunEntry = runID, ticket.BuilderEntry("", config.VendorCodex, "gpt-6-astra", "high")
	r.Account, r.Server = &ticket.RunAccount{Name: "plan", Kind: config.AccountChatGPT}, config.ServerOpenAI
	if stage != "" && r.SessionEnd == "" {
		r.SessionEnd, r.Outcome = ticket.SessionServer, "interrupted"
	}
	return r
}

// onAccount puts a Claude run's record on its account, on anthropic.
func onAccount(name string) func(r *ticket.RunRecord) {
	return func(r *ticket.RunRecord) {
		r.Account, r.Server = &ticket.RunAccount{Name: name, Kind: config.AccountAPIKey}, config.ServerAnthropic
	}
}

// brokerRecord writes the broker's record of run runID into its run
// directory, a line each.
func brokerRecord(t *testing.T, p config.Paths, runID string, lines ...broker.Line) {
	t.Helper()
	var b bytes.Buffer
	for _, l := range lines {
		raw, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(raw, '\n'))
	}
	if err := os.MkdirAll(p.Run(runID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Run(runID), broker.RecordFile), b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Each kind held per account or per server, from a Claude run's record and
// from a Codex run's broker's record; a rejected window lifted at its reset; a
// refused account, a Codex one's key refused or quota spent and a Claude
// one's, until the restart; a rate limit the server's passing trouble; a
// Claude Builder picked while OpenAI is held, and a Codex Builder while
// Anthropic is; a cap holding nothing; a completed Codex run an answer
// whatever it retried past; a run whose broker was gone held by no server and
// said as saasy's own; each hold's start and lift said once, naming its server
// or account and kind; and serve status's holds, in force only while their
// daemon holds the lease, emptied at a clean stop, and a file that cannot be
// read one line.
func TestTheHoldIsPerServerAndAccount(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	// fresh is a daemon of its own over the records.
	fresh := func(t *testing.T) (*server, *clock, *lockedLog) {
		return daemonOver(t, p, svc)
	}
	const codexRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01"
	now := newClock().Now()
	resets := now.Add(3 * time.Hour)
	for _, c := range []struct {
		what    string
		rec     *ticket.RunRecord
		lines   []broker.Line
		server  string // the server held, "" for none
		account string // the account held, "" for none
		kind    string
	}{
		{"a Claude run the server overloaded", vendorRecord(run.StageSession, overloaded, onAccount("claude")), nil, config.ServerAnthropic, "", HoldTrouble},
		{"a Claude run on a window the server rejected", vendorRecord(run.StageSession, limited, rejected(resets), onAccount("claude")), nil, "", "claude", HoldWindow},
		{"a Claude run whose login the server refused", vendorRecord(run.StageSession, onAccount("claude"), func(r *ticket.RunRecord) {
			r.Outcome, r.TerminalReason, r.APIError = "success", "api_error", "authentication_failed"
		}), nil, "", "claude", HoldRefused},
		{"a Claude run at its turn cap", vendorRecord(run.StageSession, onAccount("claude"), func(r *ticket.RunRecord) { r.Outcome, r.SessionEnd = "error_max_turns", ticket.SessionCap }), nil, "", "", ""},
		{"a Codex run OpenAI overloaded", codexRecord(codexRun, run.StageSession), []broker.Line{{Kind: broker.KindOverloaded, Status: 503}}, config.ServerOpenAI, "", HoldTrouble},
		{"a Codex run whose stream was cut short", codexRecord(codexRun, run.StageSession), []broker.Line{{Kind: broker.KindCutShort, Status: 200}}, config.ServerOpenAI, "", HoldTrouble},
		{"a Codex run on an error answer", codexRecord(codexRun, run.StageSession), []broker.Line{{Kind: "status_502", Status: 502}}, config.ServerOpenAI, "", HoldTrouble},
		{"a Codex run OpenAI could not be reached for", codexRecord(codexRun, run.StageSession), []broker.Line{{Kind: broker.KindUnreachable, End: ""}}, config.ServerOpenAI, "", HoldTrouble},
		{"a Codex run whose key OpenAI refused", codexRecord(codexRun, run.StageSession), []broker.Line{{Kind: "invalid_api_key", End: broker.KindKeyRefused, Status: 400, Upstream: 401}}, "", "plan", HoldRefused},
		{"a Codex run whose quota is spent", codexRecord(codexRun, run.StageSession), []broker.Line{{Kind: "insufficient_quota", End: broker.KindQuotaSpent, Status: 400, Upstream: 429}}, "", "plan", HoldRefused},
		{"a Codex run the server rate-limited", codexRecord(codexRun, run.StageSession), []broker.Line{{Kind: "rate_limit_exceeded", Status: 429, Upstream: 429}}, config.ServerOpenAI, "", HoldTrouble},
		{"a Codex run Codex carried past a rate limit", codexRecord(codexRun, "", completed), []broker.Line{{Kind: "rate_limit_exceeded", Status: 429, Upstream: 429}, {Status: 200}}, "", "", ""},
		{"a Codex run at its turn cap", codexRecord(codexRun, run.StageSession, func(r *ticket.RunRecord) { r.Outcome, r.SessionEnd = "error_max_turns", ticket.SessionSuccess }), []broker.Line{{Kind: broker.KindTurnCap, End: broker.KindTurnCap}}, "", "", ""},
		{"a Codex run at its dollar cap", codexRecord(codexRun, run.StageSession, func(r *ticket.RunRecord) { r.Outcome, r.SessionEnd = "error_max_budget_usd", ticket.SessionSuccess }), []broker.Line{{Kind: broker.KindDollarCap, End: broker.KindDollarCap}}, "", "", ""},
		{"a Codex run Codex's own lines call failed, its broker's record clean", codexRecord(codexRun, run.StageSession, func(r *ticket.RunRecord) { r.APIError = "server_is_overloaded" }), []broker.Line{{Status: 200}}, "", "", ""},
	} {
		t.Run(c.what, func(t *testing.T) {
			s, clk, logged := fresh(t)
			if c.lines != nil {
				brokerRecord(t, p, codexRun, c.lines...)
			}
			s.weigh(c.rec)
			held, _ := s.holds.inForce()
			if len(held) > 1 {
				t.Fatalf("more than one hold: %+v", held)
			}
			var got Hold
			if len(held) == 1 {
				got = held[0]
			}
			switch {
			case c.kind == "" && len(held) != 0:
				t.Errorf("held %+v, want nothing\n%s", got, logged.String())
			case c.server != "" && (got.Server != c.server || got.Account != "" || got.Kind != c.kind):
				t.Errorf("held %+v, want server %s for %s", got, c.server, c.kind)
			case c.account != "" && (got.Account != c.account || got.Kind != c.kind):
				t.Errorf("held %+v, want account %s for %s", got, c.account, c.kind)
			}
			// The pick: the other server's Builders, and the same server's on
			// another account where an account is held.
			other := map[string]string{config.ServerAnthropic: config.ServerOpenAI, config.ServerOpenAI: config.ServerAnthropic}
			switch {
			case c.server != "":
				if !s.heldFor(c.server, "any") || s.heldFor(other[c.server], "any") {
					t.Errorf("server %s held: picked on it %v, on the other %v", c.server, !s.heldFor(c.server, "any"), !s.heldFor(other[c.server], "any"))
				}
			case c.account != "":
				server, _ := serverOf(c.rec)
				if !s.heldFor(server, c.account) || s.heldFor(server, "another") || s.heldFor(other[server], "another") {
					t.Errorf("account %s held: not held alone", c.account)
				}
			}
			if c.kind == HoldWindow {
				clk.Advance(resets.Add(holdPastReset).Sub(clk.Now()) - time.Second)
				if !s.heldFor(got.Server, c.account) {
					t.Error("the window's hold lifted a second before its reset and a minute")
				}
				clk.Advance(time.Second)
				if s.heldFor(got.Server, c.account) {
					t.Error("the window's hold stands at its reset and a minute")
				}
			}
			if c.kind != "" {
				said := logged.String()
				for _, want := range []string{"kind=" + c.kind, "server=" + got.Server} {
					if !strings.Contains(said, want) {
						t.Errorf("want %q in the log:\n%s", want, said)
					}
				}
				if c.account != "" && !strings.Contains(said, "account="+c.account) {
					t.Errorf("the account is not named:\n%s", said)
				}
			}
		})
	}

	// A refused Codex account, its key refused or its quota spent: held past
	// six hours and after a result on it and on another account, until the
	// daemon is started again, said once as an error naming the account, its
	// secret, and saasy serve, as a refused Claude account is (below).
	const refusedRun, otherRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f06", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f07"
	for _, end := range []string{broker.KindKeyRefused, broker.KindQuotaSpent} {
		s, clk, logged := fresh(t)
		codexMachine(t, s)
		brokerRecord(t, p, refusedRun, broker.Line{Kind: "an_openai_kind", End: end, Status: 400})
		refused := codexRecord(refusedRun, run.StageSession)
		s.weigh(refused)
		clk.Advance(7 * time.Hour)
		s.weigh(refused)
		brokerRecord(t, p, otherRun, broker.Line{Status: 200})
		onTeam := codexRecord(otherRun, "", completed)
		onTeam.Account.Name = "team"
		s.weigh(onTeam)
		s.weigh(codexRecord(otherRun, "", completed))
		clk.Advance(7 * 24 * time.Hour)
		if h := s.holds.accounts[accountKey(config.ServerOpenAI, "plan")]; !s.heldFor(config.ServerOpenAI, "plan") || s.heldFor(config.ServerOpenAI, "team") || h == nil || h.Kind != HoldRefused || !h.Until.IsZero() {
			t.Errorf("%s: a refused Codex account's hold lifted with time or a result, or held another: %+v\n%s", end, h, logged.String())
		}
		said := logged.String()
		if strings.Count(said, "level=ERROR") != 1 || !strings.Contains(said, "until saasy serve is started again") || !strings.Contains(said, "account=plan") || !strings.Contains(said, "secret=TEAM_OPENAI_KEY") || !strings.Contains(said, "start saasy serve again") || !strings.Contains(said, end) {
			t.Errorf("%s: a refused Codex account is not said once as an error naming the account, its secret, and saasy serve:\n%s", end, said)
		}
	}

	// A refused Claude account: held past six hours and after a result, until
	// the daemon is started again, said once as an error naming the account,
	// its secret, and saasy serve.
	s, clk, logged := fresh(t)
	claudeMachine(t, s)
	claudeRefused := vendorRecord(run.StageSession, onAccount("claude"), func(r *ticket.RunRecord) {
		r.Outcome, r.TerminalReason, r.APIError = "success", "api_error", "billing_error"
	})
	s.weigh(claudeRefused)
	clk.Advance(7 * time.Hour)
	s.weigh(claudeRefused)
	s.weigh(vendorRecord("", completed, onAccount("claude")))
	clk.Advance(7 * 24 * time.Hour)
	if !s.heldFor(config.ServerAnthropic, "claude") || s.heldFor(config.ServerAnthropic, "another") {
		t.Errorf("a refused Claude account's hold lifted with time or a result, or held another:\n%s", logged.String())
	}
	said := logged.String()
	if strings.Count(said, "level=ERROR") != 1 || !strings.Contains(said, "until saasy serve is started again") || !strings.Contains(said, "account=claude") || !strings.Contains(said, "secret="+testutil.ClaudeSecret) || !strings.Contains(said, "start saasy serve again") {
		t.Errorf("a refused Claude account is not said once as an error naming the account, its secret, and saasy serve:\n%s", said)
	}

	// A completed Codex run that Codex carried past a 503 or a cut stream: no
	// hold, the server's count set back and its hold lifted.
	for _, past := range []broker.Line{{Kind: broker.KindOverloaded, Status: 503}, {Kind: broker.KindCutShort, Status: 200}} {
		s, _, logged = fresh(t)
		brokerRecord(t, p, codexRun, broker.Line{Kind: broker.KindOverloaded, Status: 503})
		s.weigh(codexRecord(codexRun, run.StageSession))
		brokerRecord(t, p, otherRun, past, broker.Line{Status: 200})
		s.weigh(codexRecord(otherRun, "", completed))
		if held, _ := s.holds.inForce(); len(held) != 0 || s.holds.failures[config.ServerOpenAI] != 0 {
			t.Errorf("a completed run past %s: %+v, %d failures\n%s", past.Kind, held, s.holds.failures[config.ServerOpenAI], logged.String())
		}
	}

	// A run whose broker was gone: saasy's own, said, and no server held.
	s, _, logged = fresh(t)
	const goneRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f02"
	s.weigh(codexRecord(goneRun, run.StageSession))
	if held, _ := s.holds.inForce(); len(held) != 0 || !strings.Contains(logged.String(), "a run failed by saasy's own fault: no server is held for it") || !strings.Contains(logged.String(), "its broker never started") {
		t.Errorf("a run with no broker's record: %+v\n%s", held, logged.String())
	}
	const cleanRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f05"
	brokerRecord(t, p, cleanRun, broker.Line{Status: 200})
	s.weigh(codexRecord(cleanRun, run.StageSession))
	if held, _ := s.holds.inForce(); len(held) != 0 || !strings.Contains(logged.String(), "its broker was gone") {
		t.Errorf("a broker's record with nothing upstream: %+v\n%s", held, logged.String())
	}

	// The pick: a Claude Builder's gate-again owed is started while OpenAI
	// is held.
	s, _, logged = fresh(t)
	record := failingChild(t, s)
	_ = record
	builder := claudeMachine(t, s)
	brokerRecord(t, p, codexRun, broker.Line{Kind: broker.KindOverloaded, Status: 503})
	s.weigh(codexRecord(codexRun, run.StageSession))
	s.cap = 2
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "owed while OpenAI is held"})
	if err != nil {
		t.Fatal(err)
	}
	failAt(t, p, svc, tk, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f03", run.StagePR, true)
	s.owe(tk.ID)
	s.startOwed(&charter.Charter{Project: "p", Builders: config.Builders{"b": builder}}, s.owedTickets(), map[string]bool{})
	if len(s.owedTickets()) != 0 {
		t.Errorf("a Claude Builder's gate-again was held by OpenAI's hold:\n%s", logged.String())
	}
	await(t, logged, "the child's end", func() bool { return s.children.Count() == 0 })

	// serve status: the holds in force as the daemon wrote them.
	s, clk, _ = fresh(t)
	s.weigh(vendorRecord(run.StageSession, overloaded, onAccount("claude")))
	brokerRecord(t, p, codexRun, broker.Line{Kind: "invalid_api_key", End: broker.KindKeyRefused})
	s.weigh(codexRecord(codexRun, run.StageSession))
	// In force while this machine's daemon, the process that wrote them,
	// holds the lease.
	ours := LeaseStatus{Held: true, Holder: &LeaseBlob{Machine: "host-a", PID: os.Getpid()}}
	st := serveStatus(ours, p, "p", "host-a", clk.Now())
	got := st.Holds
	if !st.HoldsInForce || !st.HoldsWrittenAt.Equal(clk.Now()) || len(got) != 2 || got[0].Server != config.ServerAnthropic || got[0].Kind != HoldTrouble || got[1].Account != "plan" || got[1].Kind != HoldRefused || !got[1].Until.IsZero() {
		t.Fatalf("the holds written: %+v", st)
	}
	var out bytes.Buffer
	printHolds(&out, cli.Palette{}, st)
	for _, want := range []string{"held server anthropic: passing_trouble, until ", "held server openai, account plan: refused, until saasy serve is started again"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("serve status does not say %q:\n%s", want, out.String())
		}
	}
	if later := serveStatus(ours, p, "p", "host-a", clk.Now().Add(holdFirst)); len(later.Holds) != 1 {
		t.Errorf("a hold whose end has passed is printed: %+v", later.Holds)
	}
	// Another machine's lease, or another process's: the last holds a daemon
	// here wrote, with that time, none in force.
	for _, lease := range []LeaseStatus{{Held: true, Holder: &LeaseBlob{Machine: "host-b", PID: os.Getpid()}}, {Held: true, Holder: &LeaseBlob{Machine: "host-a", PID: 1}}, {}} {
		st := serveStatus(lease, p, "p", "host-a", clk.Now())
		out.Reset()
		printHolds(&out, cli.Palette{}, st)
		if st.HoldsInForce || len(st.Holds) != 2 || !strings.Contains(out.String(), "the holds a daemon here last wrote, at "+clk.Now().UTC().Format(time.RFC3339)+";") || strings.Contains(out.String(), "\nheld ") {
			t.Errorf("a stopped daemon's holds, lease %+v: %+v\n%s", lease.Holder, st, out.String())
		}
	}
	// A refused Claude account's, until serve is started again.
	out.Reset()
	printHolds(&out, cli.Palette{}, ServeStatus{HoldsInForce: true, Holds: []Hold{{Server: config.ServerAnthropic, Account: "claude", Kind: HoldRefused}}})
	if !strings.Contains(out.String(), "held server anthropic, account claude: refused, until saasy serve is started again") {
		t.Errorf("a refused Claude account's hold: %s", out.String())
	}
	// Written empty at a clean stop.
	s.sayNoHolds()
	if st := serveStatus(ours, p, "p", "host-a", clk.Now()); len(st.Holds) != 0 || st.HoldsUnread != "" {
		t.Errorf("the holds after a clean stop: %+v", st)
	}
	// A file that cannot be read, as from a session: one line
	// saying so and why, the lease printed whatever it gives.
	if err := os.WriteFile(p.Holds("p"), []byte("[{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	st = serveStatus(ours, p, "p", "host-a", clk.Now())
	out.Reset()
	printStatus(&out, cli.Palette{}, st.LeaseStatus, clk.Now())
	printHolds(&out, cli.Palette{}, st)
	if st.HoldsUnread == "" || len(st.Holds) != 0 || !strings.HasPrefix(out.String(), "held host-a, process ") || strings.Count(out.String(), "\n") != 2 || !strings.Contains(out.String(), "warning: the holds this machine's daemon wrote could not be read: "+p.Holds("p")) {
		t.Errorf("an unreadable holds' file: %+v\n%s", st, out.String())
	}
}

// A Codex turn the server ended, failed on OpenAI's side with a failure
// upstream or interrupted, is judged as the retries' table judges a Claude
// session the vendor ended, again after the hold; a turn_failed with no
// failure upstream is the work's, though its record says the server ended
// the session, as the run writes every failed turn.
func TestACodexTurnTheServerEndedGoesAgain(t *testing.T) {
	for _, c := range []struct {
		what                string
		outcome, apiError   string
		sessionEnd, verdict string
		vendor              bool
	}{
		{"a turn failed on OpenAI's side", "turn_failed", broker.KindOverloaded, ticket.SessionServer, verdictAgain, true},
		{"an interrupted turn", "interrupted", "", ticket.SessionServer, verdictAgain, true},
		{"a turn failed with no failure upstream", "turn_failed", "", ticket.SessionServer, verdictWait, false},
	} {
		rec := codexRecord("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f08", run.StageSession, func(r *ticket.RunRecord) {
			r.Outcome, r.APIError, r.SessionEnd = c.outcome, c.apiError, c.sessionEnd
		})
		if j := judge(rec); j.verdict != c.verdict || j.vendor != c.vendor {
			t.Errorf("%s: judged %s (vendor %v): %s", c.what, j.verdict, j.vendor, j.why)
		}
	}
}

// The hold's and the judgement's part of the test of this name, over the
// record run's part shows the run writing from the launcher's result
// (runner/codex's part) and the broker's record as broker's part shows the
// broker writing it. A turn_failed the server ended whose broker's record
// holds unreachable lines, alone or beside an overload, holds OpenAI for its
// passing trouble and is judged again after the hold, the judgement's vendor
// agreeing with the hold; one whose broker refused only a request of the
// run's own holds no server and is the work's.
func TestOpenAINotReachedGoesAgain(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f09"
	unreachable := broker.Line{Status: 502, Kind: broker.KindUnreachable, Why: "OpenAI could not be reached: no route to OpenAI"}
	for _, c := range []struct {
		what     string
		apiError string
		lines    []broker.Line
		trouble  string // the server's hold's reason, "" for none
		verdict  string
	}{
		{"OpenAI not reached alone", broker.KindUnreachable, []broker.Line{unreachable, unreachable}, "OpenAI could not be reached", verdictAgain},
		{"OpenAI not reached beside an overload", broker.KindOverloaded, []broker.Line{{Status: 503, Upstream: 503, Kind: broker.KindOverloaded}, unreachable}, "OpenAI could not be reached", verdictAgain},
		{"a refusal of the run's own alone", "", []broker.Line{{Status: 403, Kind: broker.KindPath}}, "", verdictWait},
	} {
		t.Run(c.what, func(t *testing.T) {
			s, _, logged := daemonOver(t, p, svc)
			brokerRecord(t, p, runID, c.lines...)
			rec := codexRecord(runID, run.StageSession, func(r *ticket.RunRecord) {
				r.Outcome, r.APIError, r.SessionEnd = "turn_failed", c.apiError, ticket.SessionServer
			})
			s.weigh(rec)
			held, _ := s.holds.inForce()
			switch {
			case c.trouble != "" && (len(held) != 1 || held[0].Server != config.ServerOpenAI || held[0].Account != "" || held[0].Kind != HoldTrouble || !strings.HasPrefix(held[0].Reason, c.trouble)):
				t.Errorf("held %+v, want OpenAI's passing trouble\n%s", held, logged.String())
			case c.trouble == "" && len(held) != 0:
				t.Errorf("held %+v, want nothing\n%s", held, logged.String())
			}
			if j := judge(rec); j.verdict != c.verdict || j.vendor != (c.trouble != "") {
				t.Errorf("judged %s (vendor %v): %s", j.verdict, j.vendor, j.why)
			}
		})
	}
}

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// planTokens are the tokens planMachine keeps for the account plan.
var planTokens = credentials.ChatGPTTokens{Access: "access-kept-" + testutil.Mark, Refresh: "refresh-kept-" + testutil.Mark, ID: "id.kept.x"}

// planSignIn is the account plan's sign-in, consented, signed in at at, its
// access token expiring at expires.
func planSignIn(at, expires time.Time) credentials.ChatGPTSignIn {
	yes := true
	return credentials.ChatGPTSignIn{ClientID: "oaiapp_0123456789abcdefghijklmn", Subject: "sub-1", Email: "person@example.com", PlanUsage: true, BackgroundUse: &yes, ConsentAt: at, SignedIn: at, AccessExpires: expires}
}

// planMachine is a daemon whose machine has the openai account plan of kind
// subscription, signed in as rec in a plain credentials folder, the fake
// OpenAI its renewals and test requests reach, and a Codex Builder api on
// plan in the charter its last pick read.
func planMachine(t *testing.T, rec credentials.ChatGPTSignIn) (*server, *clock, *lockedLog, *testutil.FakeOpenAI, *config.Config) {
	t.Helper()
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerOpenAI: {"plan": {Kind: config.AccountSubscription}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	s.o.Credentials = credentials.For(p, cfg)
	if err := s.o.Credentials.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := s.o.Credentials.KeepChatGPT(t.Context(), "plan", rec, planTokens); err != nil {
		t.Fatal(err)
	}
	f := testutil.NewFakeOpenAI(t)
	s.signIns = &chatgpt.Client{HTTP: f.HTTP(), Pause: func(context.Context, time.Duration) error { return nil }}
	s.apiClient = f.HTTP()
	s.lastCharter = &charter.Charter{Builders: config.Builders{"api": {Harness: config.VendorCodex, Account: "plan", Model: "gpt-6-astra", Effort: "high"}}}
	return s, clk, logged, f, cfg
}

// renewNow is a tick's renewals, waited for.
func renewNow(s *server) {
	s.renewSignIns()
	s.background.Wait()
}

// The daemon renews a sign-in whose access token expires within 15 minutes
// while a run uses the account, and none while none does; passes over the
// account while a sign-in holds its lock; sends the kept refresh token and
// keeps the new tokens and times and every other field of the record; renews
// again 7 days after its last renewal with no run; says a failure and tries
// it again only after the trouble hold's growing wait; and holds the account's
// Builders as a refused login on invalid_grant, renewing it no more, until a
// sign-in after the refusal is recorded, serve status naming `saasy login
// chatgpt`. serve status says the last renewal and the next one due.
func TestTheDaemonRenewsASignInWhileARunUsesItAndWeekly(t *testing.T) {
	start := newClock().Now()
	s, clk, logged, f, cfg := planMachine(t, planSignIn(start.Add(-50*time.Minute), start.Add(10*time.Minute)))
	ctx, folder := t.Context(), s.o.Credentials
	asked := func() int { return len(f.Forms("/api/accounts/oauth/token")) }
	renewNow(s)
	if asked() != 0 {
		t.Fatal("a sign-in near its expiry was renewed with no run on the account")
	}
	s.children.add(&child{Ticket: "ex-1111111", Builder: "api"})
	held, err := folder.LockChatGPT("plan")
	if err != nil {
		t.Fatal(err)
	}
	renewNow(s)
	held()
	if asked() != 0 {
		t.Fatal("a renewal went while a sign-in held the account's lock")
	}
	renewNow(s)
	rec, _, _ := folder.ChatGPTRecord(ctx, "plan")
	got, _, _ := folder.ChatGPTTokens(ctx, "plan")
	access, refresh := testutil.Tokens(1)
	if asked() != 1 || f.Forms("/api/accounts/oauth/token")[0].Get("refresh_token") != planTokens.Refresh || got.Access != access || got.Refresh != refresh {
		t.Fatalf("the renewal while a run uses the account: asked %d", asked())
	}
	if !rec.Renewed.Equal(start) || !rec.AccessExpires.Equal(start.Add(time.Hour)) || !rec.SignedIn.Equal(start.Add(-50*time.Minute)) || !*rec.BackgroundUse || rec.Subject != "sub-1" || !rec.PlanUsage {
		t.Errorf("the record after a renewal: %+v", rec)
	}
	renewNow(s)
	if asked() != 1 {
		t.Error("a sign-in renewed a moment ago was renewed again")
	}

	s.children.remove(s.children.all()[0])
	clk.Advance(7 * 24 * time.Hour)
	renewNow(s)
	if asked() != 2 {
		t.Fatalf("a sign-in 7 days from its last renewal with no run: asked %d", asked())
	}
	if said := chatgptSaid(ctx, s.o.Paths, cfg); len(said) != 1 || !strings.Contains(said[0], "last renewed "+clk.Now().Format(time.RFC3339)+", its next renewal due "+clk.Now().Add(7*24*time.Hour).Format(time.RFC3339)) {
		t.Errorf("serve status's renewals: %q", said)
	}

	clk.Advance(7 * 24 * time.Hour)
	f.Edit(func(f *testutil.FakeOpenAI) { f.TokenFails = []int{500, 502, 503, 500} })
	renewNow(s)
	clk.Advance(time.Minute)
	renewNow(s)
	if asked() != 6 || !strings.Contains(logged.String(), "could not be renewed; it is tried again after a wait") {
		t.Fatalf("a renewal OpenAI failed, tried again within its wait: asked %d\n%s", asked(), logged.String())
	}
	clk.Advance(2 * time.Minute)
	renewNow(s)
	if asked() != 7 {
		t.Fatalf("a renewal after its wait: asked %d", asked())
	}

	clk.Advance(7 * 24 * time.Hour)
	f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenStatus, f.TokenBody = http.StatusBadRequest, `{"error":"invalid_grant","error_description":"The refresh token has been invalidated."}`
	})
	renewNow(s)
	refusedAt := clk.Now()
	if !s.heldFor(config.ServerOpenAI, "plan") || s.heldFor(config.ServerAnthropic, "plan") {
		t.Fatal("invalid_grant did not hold the account's Builders")
	}
	var out strings.Builder
	list, _ := s.holds.inForce()
	printHolds(&out, cli.Palette{}, ServeStatus{Holds: list, HoldsInForce: true})
	if !strings.Contains(out.String(), "refused_login, until a sign-in after "+refusedAt.Format(time.RFC3339)+" (`saasy login chatgpt plan`)") || strings.Contains(out.String(), "login claude") {
		t.Errorf("serve status's hold: %s", out.String())
	}
	clk.Advance(8 * 24 * time.Hour)
	renewNow(s)
	if asked() != 8 {
		t.Errorf("a sign-in OpenAI said is dead was renewed again: asked %d", asked())
	}
	if err := folder.KeepChatGPT(ctx, "plan", planSignIn(refusedAt.Add(time.Minute), clk.Now().Add(time.Hour)), planTokens); err != nil {
		t.Fatal(err)
	}
	if s.heldFor(config.ServerOpenAI, "plan") {
		t.Error("a sign-in after the refusal did not lift its hold")
	}
}

// The pick takes a Codex Builder on an openai subscription account only
// where the sign-in's one reader admits it, handing its run no key, and says
// each refusal with its way out: no sign-in, consent refused, plan usage not
// granted, the tokens sealed in a folder serve holds closed, a sign-in or a
// removal holding the account's lock, and an access token about to expire
// that could not be renewed; one about to expire is renewed first, and then
// picked.
func TestThePickTakesAPlanAccountOnlyWithItsConsent(t *testing.T) {
	start := newClock().Now()
	no := false
	for _, c := range []struct {
		what  string
		ready func(t *testing.T, s *server, f *testutil.FakeOpenAI)
		says  string
	}{
		{"admitted", nil, ""},
		{"no sign-in", func(t *testing.T, s *server, f *testutil.FakeOpenAI) {
			if err := s.o.Credentials.ForgetChatGPT(t.Context(), "plan", credentials.ChatGPTSignIn{SignedOut: start}); err != nil {
				t.Fatal(err)
			}
		}, "it is signed out, no tokens kept: `saasy login chatgpt plan` signs it in"},
		{"consent refused", func(t *testing.T, s *server, f *testutil.FakeOpenAI) {
			rec := planSignIn(start, start.Add(time.Hour))
			rec.BackgroundUse = &no
			if err := s.o.Credentials.KeepChatGPT(t.Context(), "plan", rec, planTokens); err != nil {
				t.Fatal(err)
			}
		}, "background use was refused at its sign-in: `saasy login chatgpt plan` signs it in again and asks for it; answer yes"},
		{"plan usage not granted", func(t *testing.T, s *server, f *testutil.FakeOpenAI) {
			rec := planSignIn(start, start.Add(time.Hour))
			rec.PlanUsage = false
			if err := s.o.Credentials.KeepChatGPT(t.Context(), "plan", rec, planTokens); err != nil {
				t.Fatal(err)
			}
		}, "its sign-in did not grant plan usage"},
		{"sealed and closed", func(t *testing.T, s *server, f *testutil.FakeOpenAI) {
			if err := s.o.Credentials.Encrypt([]byte("a passphrase long enough"), nil); err != nil {
				t.Fatal(err)
			}
		}, "its tokens are sealed and the credentials folder is closed: start saasy serve at a terminal"},
		{"a sign-in holding the lock", func(t *testing.T, s *server, f *testutil.FakeOpenAI) {
			release, err := s.o.Credentials.LockChatGPT("plan")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, "a sign-in, a removal, or a renewal of its account openai.plan holds the account's lock"},
		{"expiring and not renewed", func(t *testing.T, s *server, f *testutil.FakeOpenAI) {
			if err := s.o.Credentials.KeepChatGPT(t.Context(), "plan", planSignIn(start.Add(-50*time.Minute), start.Add(5*time.Minute)), planTokens); err != nil {
				t.Fatal(err)
			}
			f.Edit(func(f *testutil.FakeOpenAI) {
				f.TokenStatus, f.TokenBody = http.StatusBadRequest, `{"error":"invalid_request"}`
			})
		}, "expires at " + start.Add(5*time.Minute).Format(time.RFC3339) + ", within 15m0s, and could not be renewed (the sign-in's renewal was refused, HTTP 400: invalid_request)"},
		{"expiring and renewed", func(t *testing.T, s *server, f *testutil.FakeOpenAI) {
			if err := s.o.Credentials.KeepChatGPT(t.Context(), "plan", planSignIn(start.Add(-50*time.Minute), start.Add(5*time.Minute)), planTokens); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(c.what, func(t *testing.T) {
			s, _, logged, f, _ := planMachine(t, planSignIn(start, start.Add(time.Hour)))
			if c.ready != nil {
				c.ready(t, s, f)
			}
			handed, ok := s.startable("api", config.Builder{Harness: config.VendorCodex, Account: "plan"})
			if ok != (c.says == "") || handed.BrokerKey != "" || handed.Login != "" {
				t.Errorf("picked %v, handed a key %v:\n%s", ok, handed.BrokerKey != "", logged.String())
			}
			if c.says != "" && !strings.Contains(logged.String(), c.says) {
				t.Errorf("the pick does not say %q:\n%s", c.says, logged.String())
			}
			if c.what == "expiring and renewed" && len(f.Forms("/api/accounts/oauth/token")) != 1 {
				t.Errorf("the pick did not renew a sign-in about to expire first")
			}
		})
	}
}

// A run's end whose broker held back the plan's limit holds the account's
// Builders, OpenAI's message kept, from the run's end; a test request goes at
// each try of its schedule, every hour for a day from the hold's start, then
// every six hours to a week, and none before its time or after the tries'
// end, on the model of a Builder on the account at its lowest effort, with
// the account's access token, a one-word input, store false, stream true,
// and no other field, max_output_tokens among them; the limit's code again
// keeps the hold, and a completed answer lifts it.
// serve status says the hold, the message, the next try, the tries' end,
// ChatGPT's Settings, Usage, and that OpenAI has reported the limit while
// plan usage remained; a sign-in after its start lifts it too.
func TestAPlansLimitIsHeldAndTriedOnItsSchedule(t *testing.T) {
	start := newClock().Now()
	for _, c := range []struct{ after, next time.Duration }{
		{0, time.Hour}, {30 * time.Minute, time.Hour}, {time.Hour, 2 * time.Hour}, {23*time.Hour + 59*time.Minute, 24 * time.Hour},
		{24 * time.Hour, 30 * time.Hour}, {29 * time.Hour, 30 * time.Hour}, {6*24*time.Hour + 19*time.Hour, 7 * 24 * time.Hour}, {7 * 24 * time.Hour, 0},
	} {
		want := time.Time{}
		if c.next != 0 {
			want = start.Add(c.next)
		}
		if got := planTryAfter(start, start.Add(c.after)); !got.Equal(want) {
			t.Errorf("the try after %s: %s, want %s", c.after, got, want)
		}
	}

	// An access token that outlasts the tries below, so that none is renewed
	// first.
	s, clk, _, f, _ := planMachine(t, planSignIn(start.Add(-time.Hour), start.Add(24*time.Hour)))
	const runID, message = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f02", "You've hit your usage limit."
	brokerRecord(t, s.o.Paths, runID, broker.Line{Kind: broker.PlanLimitCode, End: broker.KindPlanLimit, Message: message, Status: 400, Upstream: 429})
	ended := start.Add(-time.Minute)
	rec := codexRecord(runID, run.StageSession, func(r *ticket.RunRecord) { r.EndedAt = &ended })
	rec.Account.Kind = config.AccountSubscription
	s.weigh(rec)
	list, _ := s.holds.inForce()
	if len(list) != 1 || list[0].Kind != HoldPlanLimit || list[0].Account != "plan" || !list[0].Since.Equal(ended) || !list[0].Until.Equal(ended.Add(time.Hour)) || !list[0].TriesEnd.Equal(ended.Add(7*24*time.Hour)) || list[0].Message != message || !s.heldFor(config.ServerOpenAI, "plan") {
		t.Fatalf("the plan's limit's hold: %+v", list)
	}

	var bodies []map[string]any
	var auth []string
	answer := func(status int, text string) {
		f.Edit(func(f *testutil.FakeOpenAI) {
			f.Responses = func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				bodies, auth = append(bodies, body), append(auth, r.Header.Get("Authorization"))
				w.WriteHeader(status)
				io.WriteString(w, text)
			}
		})
	}
	try := func() { s.planTries(); s.background.Wait() }
	answer(http.StatusTooManyRequests, `{"error":{"code":"`+broker.PlanLimitCode+`","message":"still"}}`)
	try()
	if len(bodies) != 0 {
		t.Fatal("a test request went before its time")
	}
	clk.Advance(time.Hour)
	try()
	list, _ = s.holds.inForce()
	if len(bodies) != 1 || len(list) != 1 || !list[0].Until.Equal(ended.Add(2*time.Hour)) || !strings.Contains(list[0].Reason, "the last test request: OpenAI answered 429 ("+broker.PlanLimitCode+": still)") {
		t.Fatalf("a test request answered the limit's code: %d sent, %+v", len(bodies), list)
	}
	if b := bodies[0]; len(b) != 5 || b["model"] != "gpt-6-astra" || b["store"] != false || b["stream"] != true || b["input"] != "ok" || b["reasoning"].(map[string]any)["effort"] != "low" || auth[0] != "Bearer "+planTokens.Access {
		t.Errorf("the test request: %v", b)
	}
	if _, ok := bodies[0]["max_output_tokens"]; ok {
		t.Errorf("the test request names max_output_tokens, which the plan's route refuses: %v", bodies[0])
	}
	var out strings.Builder
	printHolds(&out, cli.Palette{}, ServeStatus{Holds: list, HoldsInForce: true})
	for _, want := range []string{"plan_limit, since " + ended.Format(time.RFC3339), "its next test request " + ended.Add(2*time.Hour).Format(time.RFC3339), "the tries ending " + ended.Add(7*24*time.Hour).Format(time.RFC3339), `OpenAI said "` + message + `"`, "ChatGPT's Settings, Usage", "has reported this limit while plan usage remained", "No API key is used in its place"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("serve status's hold lacks %q: %s", want, out.String())
		}
	}

	answer(http.StatusOK, "event: response.created\ndata: {\"type\":\"response.created\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	clk.Advance(time.Hour)
	try()
	if len(bodies) != 2 || s.heldFor(config.ServerOpenAI, "plan") {
		t.Fatalf("a completed test request did not lift the hold: %d sent", len(bodies))
	}

	// A hold whose tries have ended waits for a person: no request goes, and
	// a sign-in after its start lifts it.
	s.holds.put(planLimitHold(config.ServerOpenAI, "plan", message, clk.Now().Add(-7*24*time.Hour+time.Minute)), nil, s.log)
	clk.Advance(time.Minute)
	answer(http.StatusTooManyRequests, `{"error":{"code":"`+broker.PlanLimitCode+`"}}`)
	try()
	try()
	list, _ = s.holds.inForce()
	if len(bodies) != 3 || len(list) != 1 || !list[0].Until.IsZero() {
		t.Fatalf("a hold at the end of its tries: %d sent, %+v", len(bodies), list)
	}
	out.Reset()
	printHolds(&out, cli.Palette{}, ServeStatus{Holds: list, HoldsInForce: true})
	if !strings.Contains(out.String(), "the tries ended "+list[0].TriesEnd.Format(time.RFC3339)+", none more until a person acts") {
		t.Errorf("serve status's hold at the end of its tries: %s", out.String())
	}
	if err := s.o.Credentials.KeepChatGPT(t.Context(), "plan", planSignIn(clk.Now().Add(time.Second), clk.Now().Add(time.Hour)), planTokens); err != nil {
		t.Fatal(err)
	}
	if s.heldFor(config.ServerOpenAI, "plan") {
		t.Error("a sign-in after the hold's start did not lift it")
	}
}

// A daemon started with the credentials folder sealed and closed renews no
// sign-in, its tokens unreadable to it, and says so once, sending nothing to
// OpenAI.
func TestAClosedFolderRenewsNothingAndSaysSo(t *testing.T) {
	start := newClock().Now()
	s, _, logged, f, _ := planMachine(t, planSignIn(start.Add(-8*24*time.Hour), start.Add(-7*24*time.Hour)))
	if err := s.o.Credentials.Encrypt([]byte("a passphrase long enough"), nil); err != nil {
		t.Fatal(err)
	}
	renewNow(s)
	renewNow(s)
	if n := strings.Count(logged.String(), "its tokens are sealed and the credentials folder is closed"); n != 1 || len(f.Forms("/api/accounts/oauth/token")) != 0 {
		t.Errorf("a closed folder's renewal: said %d times, %d sent\n%s", n, len(f.Forms("/api/accounts/oauth/token")), logged.String())
	}
}

// A plan run's end whose broker found the account's sign-in refused, a 403 on
// its access token, holds the account's Builders as a refused login naming
// `saasy login chatgpt`, not until the daemon's restart as an API key's
// refusal is.
func TestASignInRefusedAtTheBrokerHoldsTheAccountUntilASignIn(t *testing.T) {
	start := newClock().Now()
	s, _, _, _, _ := planMachine(t, planSignIn(start.Add(-time.Hour), start.Add(time.Hour)))
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f03"
	brokerRecord(t, s.o.Paths, runID, broker.Line{Kind: "forbidden", End: broker.KindKeyRefused, Status: 400, Upstream: 403})
	rec := codexRecord(runID, run.StageSession)
	rec.Account.Kind = config.AccountSubscription
	s.weigh(rec)
	list, _ := s.holds.inForce()
	if len(list) != 1 || list[0].Kind != HoldRefusedLogin || list[0].RefusedAt.IsZero() || !strings.Contains(list[0].Reason, "`saasy login chatgpt plan`") || strings.Contains(list[0].Reason, "started again") {
		t.Fatalf("a plan run whose sign-in was refused: %+v", list)
	}
}

// staleRun is a plan run's end its broker made on a stale access token, its
// record as the launcher writes it: the server's end, no result, the broker's
// kind its api_error.
func staleRun(t *testing.T, s *server, runID string) *ticket.RunRecord {
	t.Helper()
	brokerRecord(t, s.o.Paths, runID, broker.Line{Kind: "token_expired", End: broker.KindTokenStale, Status: 400, Upstream: 401})
	rec := codexRecord(runID, run.StageSession, func(r *ticket.RunRecord) { r.Outcome, r.APIError = "", broker.KindTokenStale })
	rec.Account.Kind = config.AccountSubscription
	return rec
}

// A plan run its broker ended on a stale access token holds nothing: the
// ticket goes again, and the daemon renews the account's sign-in at once,
// though it is not due and a failure's wait stands; that renewal answered
// invalid_grant holds the account as a refused login, and a stale run then
// sends no renewal more.
func TestAStaleTokensRunHoldsNothingAndRenewsAtOnce(t *testing.T) {
	start := newClock().Now()
	s, clk, logged, f, _ := planMachine(t, planSignIn(start.Add(-time.Hour), start.Add(time.Hour)))
	asked := func() int { return len(f.Forms("/api/accounts/oauth/token")) }
	s.renewals.mu.Lock()
	s.renewals.going, s.renewals.fails, s.renewals.next, s.renewals.said = map[string]chan struct{}{}, map[string]int{"plan": 3}, map[string]time.Time{"plan": start.Add(time.Hour)}, map[string]string{}
	s.renewals.mu.Unlock()

	rec := staleRun(t, s, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f04")
	if j := judge(rec); j.verdict != verdictAgain {
		t.Errorf("a stale token's run is judged %q (%s), not again", j.verdict, j.why)
	}
	s.weigh(rec)
	s.background.Wait()
	list, _ := s.holds.inForce()
	got, _, _ := s.o.Credentials.ChatGPTTokens(t.Context(), "plan")
	access, _ := testutil.Tokens(1)
	if len(list) != 0 || s.heldFor(config.ServerOpenAI, "plan") || asked() != 1 || got.Access != access || !strings.Contains(logged.String(), "its sign-in is renewed at once") {
		t.Fatalf("a stale token's run: holds %+v, renewals sent %d\n%s", list, asked(), logged.String())
	}

	clk.Advance(time.Minute)
	f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenStatus, f.TokenBody = http.StatusBadRequest, `{"error":"invalid_grant","error_description":"The refresh token has been invalidated."}`
	})
	s.weigh(staleRun(t, s, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f05"))
	s.background.Wait()
	list, _ = s.holds.inForce()
	if len(list) != 1 || list[0].Kind != HoldRefusedLogin || !strings.Contains(list[0].Reason, "invalid_grant") || asked() != 2 {
		t.Fatalf("a renewal at once answered invalid_grant: %+v, renewals sent %d", list, asked())
	}
	s.weigh(staleRun(t, s, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f06"))
	s.background.Wait()
	if asked() != 2 {
		t.Errorf("a stale run on a sign-in OpenAI said is dead sent a renewal: %d sent", asked())
	}
}

// A plan's limit's test request goes on a renewed access token where the
// kept one has expired, though the pick passes the account's Builder over,
// another Builder's run going on the repository, and the tick renews nothing
// of an account no run uses; an answer the model cut short
// (response.incomplete) lifts the hold. A try whose renewal fails sends no
// request and says why, and OpenAI's message in a try's reason is cut to the
// broker's record's length.
func TestAPlansTestRequestRenewsAnExpiredTokenFirst(t *testing.T) {
	start := newClock().Now()
	s, clk, _, f, _ := planMachine(t, planSignIn(start.Add(-2*time.Hour), start.Add(-time.Hour)))
	s.lastCharter.Builders["web"] = config.Builder{Harness: config.VendorClaudeCode, Account: "team", Model: "claude-opus-5-5", Effort: "high"}
	s.children.add(&child{Ticket: "ex-2222222", Builder: "web"})
	access, _ := testutil.Tokens(1)
	var auth []string
	answer := func(status int, text string) {
		f.Edit(func(f *testutil.FakeOpenAI) {
			f.Responses = func(w http.ResponseWriter, r *http.Request) {
				auth = append(auth, r.Header.Get("Authorization"))
				if r.Header.Get("Authorization") == "Bearer "+planTokens.Access {
					w.WriteHeader(http.StatusUnauthorized)
					io.WriteString(w, `{"error":{"code":"token_expired","message":"expired"}}`)
					return
				}
				w.WriteHeader(status)
				io.WriteString(w, text)
			}
		})
	}
	try := func() { s.planTries(); s.background.Wait() }
	held := func() []Hold { list, _ := s.holds.inForce(); return list }

	f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenStatus, f.TokenBody = http.StatusBadRequest, `{"error":"invalid_request"}`
	})
	s.holds.put(planLimitHold(config.ServerOpenAI, "plan", "limit", start), nil, s.log)
	clk.Advance(time.Hour)
	try()
	if list := held(); len(auth) != 0 || len(list) != 1 || !strings.Contains(list[0].Reason, "the last test request: its access token expires at "+start.Add(-time.Hour).Format(time.RFC3339)+", within 15m0s, and could not be renewed (the sign-in's renewal was refused, HTTP 400: invalid_request), so no test request was sent") {
		t.Fatalf("a try whose renewal failed: %d sent, %+v", len(auth), list)
	}

	f.Edit(func(f *testutil.FakeOpenAI) { f.TokenStatus, f.TokenBody = 0, "" })
	s.renewals.mu.Lock()
	s.renewals.next["plan"] = time.Time{}
	s.renewals.mu.Unlock()
	renewNow(s)
	if n := len(f.Forms("/api/accounts/oauth/token")); n != 1 {
		t.Fatalf("the tick renewed an account no run uses: %d sent", n)
	}
	long := strings.Repeat("a", 500) + strings.Repeat("b", 100)
	answer(http.StatusTooManyRequests, `{"error":{"code":"`+broker.PlanLimitCode+`","message":"`+long+`"}}`)
	clk.Advance(time.Hour)
	try()
	reason := held()[0].Reason
	if len(f.Forms("/api/accounts/oauth/token")) != 2 || len(auth) != 1 || auth[0] != "Bearer "+access || !strings.Contains(reason, long[:broker.MaxMessage]+"...)") || strings.Contains(reason, long[:broker.MaxMessage+1]) {
		t.Fatalf("a try on an expired token: renewals %d, sent %q, reason %s", len(f.Forms("/api/accounts/oauth/token")), auth, reason)
	}

	answer(http.StatusOK, "event: response.created\ndata: {\"type\":\"response.created\"}\n\nevent: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n")
	clk.Advance(time.Hour)
	try()
	if len(auth) != 2 || len(held()) != 0 || s.heldFor(config.ServerOpenAI, "plan") {
		t.Errorf("an answer the model cut short did not lift the hold: %d sent, %+v", len(auth), held())
	}
}

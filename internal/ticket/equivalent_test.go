package ticket

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// A run on a subscription account has its cost said as an API-rate
// equivalent and summed apart from money, on either server: the export's
// cost_equivalent says which, the pull requests' view sums its money and its
// equivalents apart, the shadows' view its tries' too, and `saasy ticket
// get` says the ticket's runs' money and their equivalent apart, each with
// how many runs it sums.
func TestAPlansCostIsSaidAsAnEquivalentApartFromMoney(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t)
	tk := mustCreate(t, svc, Ticket{Title: "on two accounts", Level: 2})
	on := func(kind, server string) func(*RunRecord) {
		return func(r *RunRecord) {
			r.Account, r.Server = &RunAccount{Name: "plan", Kind: kind}, server
		}
	}
	pr := "https://github.com/o/api/pull/9"
	records := []*RunRecord{
		tallyRun("000000000e01", tk.ID, 0, 10, "failed", 2, on(config.AccountAPIKey, config.ServerOpenAI)),
		tallyRun("000000000e02", tk.ID, 20, 30, "passed", 3, func(r *RunRecord) {
			on(config.AccountSubscription, config.ServerOpenAI)(r)
			r.Attempt, r.PRURL = AttemptAgain, pr
		}),
		tallyRun("000000000e03", tk.ID, 40, 50, "passed", 0.5, func(r *RunRecord) {
			on(config.AccountSubscription, config.ServerAnthropic)(r)
			r.Attempt, r.Round, r.PRURL = AttemptRound, 1, pr
		}),
		tallyRun("000000000e04", tk.ID, 5, 15, "passed", 1, func(r *RunRecord) {
			on(config.AccountSubscription, config.ServerOpenAI)(r)
			r.Attempt, r.ShadowOf, r.Builder, r.Status = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000e01", "web", StatusDone
		}),
	}
	for _, r := range records {
		if err := svc.Store.WriteRun(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Index.Rebuild("p", "c0ffee0000000000000000000000000000000000", svc.Store); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := svc.ExportRows(&out, false); err != nil {
		t.Fatal(err)
	}
	table, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(table) != 5 {
		t.Fatalf("the export: %v\n%s", err, out.String())
	}
	col := map[string]int{}
	for i, name := range table[0] {
		col[name] = i
	}
	for _, row := range table[1:] {
		want := map[string]string{"0b5c1c9e-6a53-4c5e-9a55-000000000e01": "no"}[row[col["run_id"]]]
		if want == "" {
			want = "yes"
		}
		if got := row[col["cost_equivalent"]]; got != want {
			t.Errorf("run %s's cost_equivalent: %q, want %q", row[col["run_id"]], got, want)
		}
	}

	var money, equivalent float64
	if err := svc.Index.db.QueryRow(`SELECT coalesce(cost_usd, 0), coalesce(cost_equivalent_usd, 0) FROM pull_requests WHERE pr = 9`).Scan(&money, &equivalent); err != nil || money != 2 || equivalent != 3.5 {
		t.Errorf("the pull request's costs: $%v of money, $%v equivalent, %v", money, equivalent, err)
	}
	var triesMoney, triesEquivalent float64
	var own bool
	if err := svc.Index.db.QueryRow(`SELECT tries_cost_usd, tries_equivalent_usd, cost_equivalent FROM shadows`).Scan(&triesMoney, &triesEquivalent, &own); err != nil || triesMoney != 0 || triesEquivalent != 1 || !own {
		t.Errorf("the shadow's costs: $%v of money, $%v equivalent, its own an equivalent %v, %v", triesMoney, triesEquivalent, own, err)
	}

	costs, err := svc.Index.Costs("p", tk.ID)
	if err != nil || costs != (RunCosts{Runs: 4, USD: 2, EquivalentRuns: 3, Equivalent: 4.5}) {
		t.Fatalf("the ticket's costs: %+v, %v", costs, err)
	}
	var shown bytes.Buffer
	if err := emitGot(&cli.Output{Stdout: &shown}, tk, nil, costs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shown.String(), "$2.00 of money over 1 run(s), and $4.50 at API rates over 3 on a person's plan, an equivalent and never money") {
		t.Errorf("ticket get's cost:\n%s", shown.String())
	}
	shown.Reset()
	if err := emitGot(&cli.Output{Stdout: &shown, JSON: true}, tk, nil, costs); err != nil || !strings.Contains(shown.String(), `"cost_equivalent_usd": 4.5`) || !strings.Contains(shown.String(), `"cost_usd": 2`) {
		t.Errorf("ticket get's cost as JSON: %v\n%s", err, shown.String())
	}
}

// The runs on the two plan kinds since removed, Claude's setup token
// (claude) and Codex's plan login (chatgpt), spent the person's plan as a
// subscription account's do: the export marks their cost an equivalent, and
// the views and `saasy ticket get` sum it apart from money; a record that
// names no account is money, its kind unknown.
func TestTheRemovedPlanKindsCostsAreEquivalentsAndNoAccountIsMoney(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t)
	tk := mustCreate(t, svc, Ticket{Title: "on the plan kinds before", Level: 2})
	pr := "https://github.com/o/api/pull/7"
	on := func(kind, server string) func(*RunRecord) {
		return func(r *RunRecord) {
			r.Account, r.Server, r.PRURL = &RunAccount{Name: "plan", Kind: kind}, server, pr
		}
	}
	records := []*RunRecord{
		tallyRun("000000000f01", tk.ID, 0, 10, "failed", 2, on("claude", config.ServerAnthropic)),
		tallyRun("000000000f02", tk.ID, 20, 30, "failed", 3, func(r *RunRecord) {
			on(config.AccountChatGPT, config.ServerOpenAI)(r)
			r.Attempt = AttemptAgain
		}),
		tallyRun("000000000f03", tk.ID, 40, 50, "passed", 0.5, func(r *RunRecord) {
			r.Attempt, r.Round, r.PRURL = AttemptRound, 1, pr
		}),
		tallyRun("000000000f04", tk.ID, 5, 15, "passed", 1, func(r *RunRecord) {
			on("claude", config.ServerAnthropic)(r)
			r.Attempt, r.ShadowOf, r.Builder, r.Status, r.PRURL = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000f01", "web", StatusDone, ""
		}),
	}
	for _, r := range records {
		if err := svc.Store.WriteRun(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Index.Rebuild("p", "c0ffee0000000000000000000000000000000000", svc.Store); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := svc.ExportRows(&out, false); err != nil {
		t.Fatal(err)
	}
	table, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(table) != 5 {
		t.Fatalf("the export: %v\n%s", err, out.String())
	}
	col := map[string]int{}
	for i, name := range table[0] {
		col[name] = i
	}
	for _, row := range table[1:] {
		want := map[string]string{"0b5c1c9e-6a53-4c5e-9a55-000000000f03": "no"}[row[col["run_id"]]]
		if want == "" {
			want = "yes"
		}
		if got := row[col["cost_equivalent"]]; got != want {
			t.Errorf("run %s's cost_equivalent: %q, want %q", row[col["run_id"]], got, want)
		}
	}

	var money, equivalent float64
	if err := svc.Index.db.QueryRow(`SELECT coalesce(cost_usd, 0), coalesce(cost_equivalent_usd, 0) FROM pull_requests WHERE pr = 7`).Scan(&money, &equivalent); err != nil || money != 0.5 || equivalent != 5 {
		t.Errorf("the pull request's costs: $%v of money, $%v equivalent, %v", money, equivalent, err)
	}
	var triesMoney, triesEquivalent float64
	var own bool
	if err := svc.Index.db.QueryRow(`SELECT tries_cost_usd, tries_equivalent_usd, cost_equivalent FROM shadows`).Scan(&triesMoney, &triesEquivalent, &own); err != nil || triesMoney != 0 || triesEquivalent != 1 || !own {
		t.Errorf("the shadow's costs: $%v of money, $%v equivalent, its own an equivalent %v, %v", triesMoney, triesEquivalent, own, err)
	}
	costs, err := svc.Index.Costs("p", tk.ID)
	if err != nil || costs != (RunCosts{Runs: 4, USD: 0.5, EquivalentRuns: 3, Equivalent: 6}) {
		t.Errorf("the ticket's costs: %+v, %v", costs, err)
	}
}

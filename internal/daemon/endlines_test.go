package daemon

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Again from the branch keeps a reason of 600 characters whole, and cuts one
// of 601 to 600 and "...".
func TestAgainFromTheBranchKeepsSixHundredCharacters(t *testing.T) {
	pushed := func(r *ticket.RunRecord) { r.Pushed = true }
	for i, c := range []struct {
		reason, said string
	}{{strings.Repeat("r", 600), strings.Repeat("r", 600)}, {strings.Repeat("r", 601), strings.Repeat("r", 600) + "..."}} {
		p, svc := recordsWithoutGit(t)
		s, _, _ := daemonOver(t, p, svc)
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "a long reason"})
		if err != nil {
			t.Fatal(err)
		}
		runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7eb%d", i)
		failAt(t, p, svc, tk, runID, run.StageGate, true, checkFailed, pushed, func(r *ticket.RunRecord) { r.Failure.Reason = c.reason })
		rec, err := run.Kept(p, runID)
		if err != nil {
			t.Fatal(err)
		}
		s.retry(tk.ID, tk.To, runID, rec)
		got, err := svc.Store.ReadTicket(tk.ID)
		if err != nil || got.Comments[len(got.Comments)-1].Text != "again from the branch after run "+runID+" failed at gate: "+c.said {
			t.Errorf("a reason of %d characters: %q, %v", len(c.reason), got.Comments[len(got.Comments)-1].Text, err)
		}
	}
}

// One run's end says its usage warning, then its hold, then its judgement.
func TestARunsEndSaysItsUsageThenItsHoldThenItsJudgement(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "nearly used up"})
	if err != nil {
		t.Fatal(err)
	}
	runID := "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ec0"
	rec := sentBackAt(t, p, svc, tk, runID, ticket.StatusChangesRequested, ticket.SessionServer, "", func(r *ticket.RunRecord) {
		r.RefusedCommit = strings.Repeat("d", 40)
		r.UsageAfter = &ticket.RunUsage{Status: "allowed", Windows: []ticket.UsageWindow{{Name: "five_hour", Used: 0.95, Minutes: 300}}}
	})
	s.judgeEnd(tk.ID, tk.To, runID, rec)
	log := logged.String()
	usage, hold, judged := strings.Index(log, "90% used or more"), strings.Index(log, "the hold on a server starts"), strings.Index(log, "judged=")
	if usage < 0 || hold <= usage || judged <= hold {
		t.Errorf("the usage at %d, the hold at %d, the judgement at %d:\n%s", usage, hold, judged, log)
	}
}

// A server's hold and an account's are each said once when they start, when
// they are made longer, and when they run out or are lifted; a hold made no
// longer is said not at all.
func TestEachHoldIsSaidWhenItStartsGrowsAndEnds(t *testing.T) {
	var said bytes.Buffer
	log := slog.New(slog.NewTextHandler(&said, nil))
	now := time.Now()
	lines := func() []string {
		out := strings.Split(strings.TrimSpace(said.String()), "\n")
		said.Reset()
		return out
	}
	for on, held := range map[string]*Hold{
		"a server":   {Server: config.ServerAnthropic, Kind: HoldTrouble},
		"an account": {Server: config.ServerAnthropic, Account: "@mayor", Kind: HoldWindow},
	} {
		h := &holds{}
		for _, until := range []time.Duration{time.Minute, 2 * time.Minute, 30 * time.Second} {
			hold := *held
			hold.Until = now.Add(until)
			h.put(&hold, nil, log)
		}
		h.held(held.Server, held.Account, now.Add(3*time.Minute), log, mends{})
		got := lines()
		want := []string{"the hold on " + on + " starts", "the hold on " + on + " is made longer", "the hold on " + on + " has run out"}
		if len(got) != len(want) {
			t.Fatalf("%s: said %q", on, got)
		}
		for i := range want {
			if !strings.Contains(got[i], want[i]) {
				t.Errorf("%s: said %q, want %q", on, got[i], want[i])
			}
		}
	}
	h := &holds{}
	h.put(&Hold{Server: config.ServerAnthropic, Kind: HoldTrouble, Until: now.Add(time.Minute)}, nil, log)
	h.weigh(&ticket.RunRecord{RunEntry: claude, RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ec1"}, vendorWord{answered: true}, now, log, mends{})
	if got := lines(); len(got) != 2 || !strings.Contains(got[1], "the hold on a server is lifted") {
		t.Errorf("a server's hold lifted: %q", got)
	}
}

package daemon

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A request for changes that starts round 3 with the default threshold
// moves the ticket to blocked in place of changes_requested, in one write,
// the mark at the review, its round raised, no run's record written, its
// comment and the log naming the round, the review, `saasy ticket approve`,
// and a close. The poll goes on watching it: a later request for changes
// reads no review and moves nothing, the mark staying, and a merge moves it
// to done; another waiting ticket's close to failed. A blocked ticket that
// does not wait, its round within its Builder's threshold in the charter, is
// not watched; with the threshold at 3 in the charter the same request
// starts round 3 at changes_requested.
func TestARoundPastTheThresholdWaitsAndIsWatchedForAMergeOrAClose(t *testing.T) {
	w := newPollWorld(t)
	ctx := t.Context()
	waits := w.inReview("waits", pollRunA, pollPR)
	closes := w.inReview("waits, then closed", pollRunB, pollPR8)
	for _, id := range []string{waits.ID, closes.ID} {
		if _, err := w.svc.Update(ctx, id, "round 2", func(x *ticket.Ticket) error { x.Rounds = 2; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	records := len(w.svc.Store.RunsOf(waits.ID))
	for _, pulls := range []string{pulls7, pulls8} {
		w.gh.set(pulls, pullJSON(map[string]int{pulls7: 7, pulls8: 8}[pulls], "open", false, ""))
		w.gh.set(pulls+"/reviews?per_page=100", "["+reviewJSON(102, "mayor", "CHANGES_REQUESTED", "09:10")+"]")
		w.gh.set(pulls+"/comments?per_page=100", `[]`)
	}
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	w.s.poll(ctx)

	got := w.ticket(waits.ID)
	said := "review `102` by `mayor` requests changes on `" + headSHA + "` at `2026-10-12T09:10:00Z`; round `3` waits for the Chief's approval to answer review `102`: `saasy ticket approve " + waits.ID + "`, or `saasy ticket close " + waits.ID + "`"
	if last := got.Comments[len(got.Comments)-1]; got.Status != ticket.StatusBlocked || got.Rounds != 3 || got.LastReview != "102" || got.RoundRuns != 0 || last.Text != said || last.Run != pollRunA {
		t.Fatalf("the request for changes that starts round 3: %+v, %+v\n%s", got, last, w.logged.String())
	}
	if other := w.ticket(closes.ID); other.Status != ticket.StatusBlocked || other.Rounds != 3 {
		t.Fatalf("the other request for changes that starts round 3: %+v\n%s", other, w.logged.String())
	}
	if n := len(w.svc.Store.RunsOf(waits.ID)); n != records {
		t.Errorf("the wait wrote %d run records", n-records)
	}
	if line := logLine(w.logged.String(), "starts round 3, which waits for the Chief's approval to answer it", "saasy ticket approve "+waits.ID, "saasy ticket close "+waits.ID, "review=102", "round=3"); line == "" {
		t.Errorf("the log does not say the wait:\n%s", w.logged.String())
	}

	// Watched while it waits: a later request for changes reads no review.
	asked := len(w.gh.Asked())
	w.gh.set(pulls7+"/reviews?per_page=100", "["+reviewJSON(102, "mayor", "CHANGES_REQUESTED", "09:10")+","+reviewJSON(103, "mayor", "CHANGES_REQUESTED", "09:20")+"]")
	w.later(pollEvery)
	if again := w.ticket(waits.ID); again.Status != ticket.StatusBlocked || again.LastReview != "102" || again.Version != got.Version {
		t.Errorf("a review while it waits moved it: %+v", again)
	}
	paths := strings.Join(w.gh.paths(asked), " ")
	if !strings.Contains(paths, pulls7) || strings.Contains(paths, "/reviews") {
		t.Errorf("while it waits the poll asked %q; want the pull request and no review", paths)
	}

	w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-17T10:00:00Z","merged_by":{"login":"mayor"}`))
	w.gh.set(pulls8, pullJSON(8, "closed", false, ""))
	w.later(pollEvery)
	if got := w.ticket(waits.ID); got.Status != ticket.StatusDone {
		t.Errorf("the merge while it waits: %s\n%s", got.Status, w.logged.String())
	}
	if got := w.ticket(closes.ID); got.Status != ticket.StatusFailed {
		t.Errorf("the close while it waits: %s\n%s", got.Status, w.logged.String())
	}

	// A blocked ticket within its Builder's threshold waits for no approval: it is
	// watched for its merge, no review of it read, and the threshold at 3 starts
	// round 3 on its own.
	w = newPollWorld(t)
	w.charter.Builders["b"] = config.Builder{Remote: pollRemote, RoundsBeforeApproval: 3}
	own := w.inReview("round 3 on its own", pollRunA, pollPR)
	blocked := w.inReview("blocked within the threshold", pollRunB, pollPR8)
	if _, err := w.svc.Update(ctx, own.ID, "round 2", func(x *ticket.Ticket) error { x.Rounds = 2; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Update(ctx, blocked.ID, "blocked", func(x *ticket.Ticket) error { x.Rounds, x.Status = 3, ticket.StatusBlocked; return nil }); err != nil {
		t.Fatal(err)
	}
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(pulls7+"/reviews?per_page=100", "["+reviewJSON(102, "mayor", "CHANGES_REQUESTED", "09:10")+"]")
	w.gh.set(pulls8, pullJSON(8, "closed", true, `,"merged_at":"2026-10-17T10:00:00Z","merged_by":{"login":"mayor"}`))
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	w.s.poll(ctx)
	if got := w.ticket(own.ID); got.Status != ticket.StatusChangesRequested || got.Rounds != 3 {
		t.Errorf("round 3 at threshold 3: %+v", got)
	}
	if got := w.ticket(blocked.ID); got.Status != ticket.StatusDone || strings.Contains(strings.Join(w.gh.paths(0), " "), pulls8+"/reviews") {
		t.Errorf("a blocked ticket within its threshold, merged: %s, asked %q", got.Status, w.gh.paths(0))
	}
}

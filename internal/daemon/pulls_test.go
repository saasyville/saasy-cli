package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// plantCopy writes what a run leaves for the reads in a ticket's folder dir:
// a copy of a commit and a history.
func plantCopy(t *testing.T, dir string) {
	t.Helper()
	for _, folder := range []string{filepath.Join(dir, strings.Repeat("a", 40), vcs.CopyTree), filepath.Join(dir, vcs.HistoryDir)} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func there(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// The poll's merge removes the ticket's copies for the reads once it has
// written the ticket done, and no other ticket's.
func TestAMergeRemovesTheTicketsCopiesForTheReads(t *testing.T) {
	w := newPollWorld(t)
	merged := w.inReview("merged", pollRunA, pollPR)
	open := w.inReview("still open", pollRunB, pollPR8)
	for _, tk := range []*ticket.Ticket{merged, open} {
		plantCopy(t, w.p.PullsOf("p", tk.ID))
	}
	w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`))
	w.gh.set(pulls8, pullJSON(8, "open", false, ""))
	w.s.poll(t.Context())
	if got := w.ticket(merged.ID); got.Status != ticket.StatusDone || there(w.p.PullsOf("p", merged.ID)) {
		t.Errorf("the merged ticket at %s, its copies there: %v\n%s", got.Status, there(w.p.PullsOf("p", merged.ID)), w.logged.String())
	}
	if !there(w.p.PullsOf("p", open.ID)) {
		t.Error("an open ticket's copies were removed")
	}
}

// With the project's pulls folder a link, the merge's removal removes nothing
// where the link leads, and says so.
func TestAMergeRemovesNothingThroughALinkAtThePullsFolder(t *testing.T) {
	w := newPollWorld(t)
	merged := w.inReview("merged", pollRunA, pollPR)
	elsewhere := t.TempDir()
	plantCopy(t, filepath.Join(elsewhere, merged.ID))
	if err := os.MkdirAll(filepath.Dir(w.p.Pulls("p")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, w.p.Pulls("p")); err != nil {
		t.Fatal(err)
	}
	w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`))
	w.s.poll(t.Context())
	if got := w.ticket(merged.ID); got.Status != ticket.StatusDone || !there(filepath.Join(elsewhere, merged.ID, vcs.HistoryDir)) {
		t.Errorf("the merged ticket at %s; the folder the link leads to lost its copies\n%s", got.Status, w.logged.String())
	}
	if said := w.logged.String(); !strings.Contains(said, "were not removed whole") || !strings.Contains(said, "nothing is removed: "+w.p.Pulls("p")+" is not a folder of its own") {
		t.Errorf("the removal through a link is not said:\n%s", said)
	}
}

// With the project's pulls folder a link, the sweep removes nothing where the
// link leads, a done ticket's folder there among it, and says so.
func TestTheSweepRemovesNothingThroughALinkAtThePullsFolder(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "merged"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), tk.ID, "a test's move", func(x *ticket.Ticket) error { x.Status = ticket.StatusDone; return nil }); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	plantCopy(t, filepath.Join(elsewhere, tk.ID))
	if err := os.MkdirAll(filepath.Dir(p.Pulls("p")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, p.Pulls("p")); err != nil {
		t.Fatal(err)
	}
	s.sweepPulls()
	if !there(filepath.Join(elsewhere, tk.ID, vcs.HistoryDir)) {
		t.Errorf("the done ticket's folder the link leads to lost its copies\n%s", logged.String())
	}
	if said := logged.String(); !strings.Contains(said, "the project's pulls folder is no folder of its own, and is not swept") || !strings.Contains(said, p.Pulls("p")) {
		t.Errorf("the refusal is not said:\n%s", said)
	}
}

// The sweep, at the daemon's start, makes the project's pulls folder where it
// is missing; then it removes the folder of a ticket the records hold done
// or do not hold, and a half-made copy over an hour old, and leaves an
// in_review ticket's copies, a newer half-made one, and a name that is no
// ticket's folder, which it says; it runs again only an hour after the last.
func TestTheSweepRemovesTheCopiesNoReaderNeeds(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	s.reconcile(t.Context())
	pulls := p.Pulls("p")
	if entries, err := os.ReadDir(pulls); err != nil || len(entries) != 0 {
		t.Fatalf("the start's pulls folder: %v, %v; want one there and empty", entries, err)
	}
	tickets := map[string]*ticket.Ticket{}
	for status, title := range map[string]string{ticket.StatusDone: "merged", ticket.StatusInReview: "in review"} {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: title})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Update(t.Context(), tk.ID, "a test's move", func(x *ticket.Ticket) error { x.Status = status; return nil }); err != nil {
			t.Fatal(err)
		}
		tickets[status] = tk
	}
	done, review, unknown := p.PullsOf("p", tickets[ticket.StatusDone].ID), p.PullsOf("p", tickets[ticket.StatusInReview].ID), p.PullsOf("p", "ex-0000001")
	for _, dir := range []string{done, review, unknown} {
		plantCopy(t, dir)
	}
	stale, fresh, stranger := filepath.Join(review, ".new-1"), filepath.Join(review, ".new-2"), filepath.Join(pulls, "notes")
	for _, dir := range []string{stale, fresh, stranger} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	at := clk.Now().Add(pullsSweepEvery)
	for dir, when := range map[string]time.Time{stale: at.Add(-pullsSweepEvery - time.Minute), fresh: at.Add(-time.Minute)} {
		if err := os.Chtimes(dir, when, when); err != nil {
			t.Fatal(err)
		}
	}

	clk.Advance(pullsSweepEvery - time.Second)
	s.sweepPulls()
	if !there(done) || !there(unknown) || !there(stale) {
		t.Fatal("the sweep ran again within the hour")
	}
	clk.Advance(time.Second)
	s.sweepPulls()
	for path, kept := range map[string]bool{done: false, unknown: false, stale: false, review: true, fresh: true, stranger: true, filepath.Join(review, vcs.HistoryDir): true} {
		if there(path) != kept {
			t.Errorf("%s kept %v, want %v", path, there(path), kept)
		}
	}
	if !strings.Contains(logged.String(), "the project's pulls folder holds what is no ticket's folder, and it is left alone") || !strings.Contains(logged.String(), stranger) {
		t.Errorf("the name that is no ticket's folder is not said:\n%s", logged.String())
	}
}

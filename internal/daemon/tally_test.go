package daemon

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A merge's behaviour lines are the merged run's, the record the poll writes
// done keeping the count the gate wrote on it, and the poll writes the pull
// request's head at the merge as its merged_head; one at the commit the run's
// gate verified is that commit, one pushed after the gate another, which the
// tally and the export say is an earlier head's count (ticket's
// TestTheIndexViewsRowEachPullRequestAndShadow and
// TestTheExportPrintsTheBuildersRows). The gate's count is gate's
// TestTheBehaviourLinesAtTheGate.
func TestTheMergedHeadIsWritten(t *testing.T) {
	w := newPollWorld(t)
	ctx := t.Context()
	for _, c := range []struct {
		runID, url, path, verified string
		n                          int
	}{
		{pollRunA, pollPR, pulls7, headSHA, 7},
		{pollRunB, pollPR8, pulls8, strings.Repeat("c", 40), 8},
	} {
		w.inReview("merged "+c.runID[len(c.runID)-2:], c.runID, c.url)
		rec, err := w.svc.Store.ReadRun(c.runID)
		if err != nil {
			t.Fatal(err)
		}
		lines := 40 + c.n
		rec.VerifiedCommit, rec.BehaviourLines = c.verified, &lines
		if err := w.svc.WriteRun(ctx, rec); err != nil {
			t.Fatal(err)
		}
		keepRecord(t, w.p, rec)
		w.gh.set(c.path, pullJSON(c.n, "closed", true, ""))
	}
	w.s.poll(ctx)
	for _, c := range []struct {
		runID string
		lines int
	}{{pollRunA, 47}, {pollRunB, 48}} {
		rec, err := w.svc.Store.ReadRun(c.runID)
		if err != nil || rec.Status != ticket.StatusDone || rec.MergedCommit != mergeSHA || rec.MergedHead != headSHA || rec.BehaviourLines == nil || *rec.BehaviourLines != c.lines {
			t.Errorf("run %s after its merge: %+v, %v\n%s", c.runID, rec, err, w.logged.String())
		}
	}
}

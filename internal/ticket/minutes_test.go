package ticket

import (
	"bytes"
	"encoding/csv"
	"slices"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The minutes of a run leave out its waits for a CI lane, in the export and in
// both views: a run's, a gate-again's beside it, and a shadow's. A wait with no
// end goes up to its run's end, and no longer than its limits allow.
func TestTheMinutesOfARunLeaveItsWaitsOut(t *testing.T) {
	noResultOf(t)
	svc := newTestService(t, "p")
	waits := func(limit time.Duration, spans ...int) func(*RunRecord) {
		return func(r *RunRecord) {
			r.Limits = &config.Limits{CIWaitTimeout: config.Duration(limit)}
			at := func(n int) time.Time { return time.Date(2026, 10, 30, 9, n, 0, 0, time.UTC) }
			for i := 0; i < len(spans); i += 2 {
				w := CIWait{From: at(spans[i])}
				if to := at(spans[i+1]); spans[i+1] > 0 {
					w.To = &to
				}
				r.CIWaits = append(r.CIWaits, w)
			}
		}
	}
	const first, shadow = "0b5c1c9e-6a53-4c5e-9a55-000000000a01", "0b5c1c9e-6a53-4c5e-9a55-000000000a03"
	for _, r := range []*RunRecord{
		tallyRun("000000000a01", "ex-1111111", 0, 60, "failed", 1, func(r *RunRecord) {
			waits(12*time.Hour, 10, 30)(r)
			r.PRURL, r.VerifiedCommit, r.Status, r.Failure = prURL(7), headA, StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}
		}),
		tallyRun("000000000a02", "ex-1111111", 70, 100, "passed", 0, func(r *RunRecord) {
			waits(12*time.Hour, 80, 0)(r)
			r.PRURL, r.VerifiedCommit, r.Continues, r.SessionEnd = prURL(7), headA, first, ""
		}),
		tallyRun("000000000a03", "ex-1111111", 0, 90, "passed", 1, func(r *RunRecord) {
			waits(5*time.Minute, 30, 60, 70, 0)(r)
			r.Attempt, r.ShadowOf, r.Builder, r.Status = AttemptShadow, first, "web", StatusDone
		}),
	} {
		must(t, svc.Store.WriteRun(r))
	}
	_, err := svc.Index.Rebuild("p", headB, svc.Store)
	must(t, err)
	var out bytes.Buffer
	must(t, svc.ExportRows(&out, false))
	rows, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("the export: %q, %v", rows, err)
	}
	run, minutes := slices.Index(rows[0], "run_id"), slices.Index(rows[0], "minutes")
	want := map[string]string{first: "50.0", shadow: "55.0"}
	for _, row := range rows[1:] {
		if row[minutes] != want[row[run]] {
			t.Errorf("the export gives run %s %s minutes, want %s", row[run], row[minutes], want[row[run]])
		}
	}
	var pull, one, tries float64
	if err := svc.Index.db.QueryRow(`SELECT p.minutes, s.minutes, s.tries_minutes FROM pull_requests p, shadows s`).Scan(&pull, &one, &tries); err != nil || pull != 50 || one != 55 || tries != 55 {
		t.Errorf("the views give the pull request %g minutes and the shadow %g, %g over its tries, %v; want 50, 55, and 55", pull, one, tries, err)
	}
}

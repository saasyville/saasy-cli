package ticket

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
)

// A batch counts each ticket once, at the latest claim among its counted
// shadows: a ticket of two tries at its real run's claim; one whose real
// run's record is not found by each try's own level and start, the later
// one; and a start not yet recorded at its own claim, a start beside its
// ticket's records counting as one more claim of it. Not counted: a shadow of
// another Builder, its start among them, and one whose real run is at
// another level, claimed before the batch's from, or claimed on its ended
// day. The daemon's tests of its owing are TestTheShadowsLimitsHold and its
// neighbours in internal/daemon.
func TestABatchCountsEachTicketOnceAtItsLatestClaim(t *testing.T) {
	from := time.Date(2026, 3, 18, 0, 0, 0, 0, time.UTC)
	b := charter.ShadowBatch{Builder: "c", Levels: []int{3}, Count: 9, From: charter.DayOf(from), Ended: charter.DayOf(from.AddDate(0, 0, 5))}
	at := func(hours int) time.Time { return from.Add(time.Duration(hours) * time.Hour) }
	n := 0
	runID := func() string { n++; return fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d%04d", n) }
	// real is ticket tk's real run at level, claimed at claimed; shadow a
	// shadow of it by builder, started started, or, where of is nil, one
	// whose real run's record is not found, its own level level.
	real := func(tk string, level int, claimed time.Time) *RunRecord {
		return &RunRecord{RunID: runID(), Ticket: tk, Attempt: AttemptFirst, Level: level, StartedAt: claimed, BuilderPart: BuilderPart{Builder: "b"}}
	}
	shadow := func(of *RunRecord, tk, builder string, level int, started time.Time) *RunRecord {
		r := &RunRecord{RunID: runID(), Ticket: tk, Attempt: AttemptShadow, Level: level, StartedAt: started, BuilderPart: BuilderPart{Builder: builder, ShadowOf: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1dffff"}}
		if of != nil {
			r.ShadowOf = of.RunID
		}
		return r
	}
	all := map[string][]*RunRecord{}
	add := func(runs ...*RunRecord) {
		for _, r := range runs {
			all[r.Ticket] = append(all[r.Ticket], r)
		}
	}
	tried := real("ex-0000001", 3, at(1))
	add(tried, shadow(tried, "ex-0000001", "c", 3, at(2)), shadow(tried, "ex-0000001", "c", 3, at(30)))
	add(shadow(nil, "ex-0000002", "c", 3, at(40)), shadow(nil, "ex-0000002", "c", 3, at(20)))
	other := real("ex-0000003", 3, at(3))
	add(other, shadow(other, "ex-0000003", "g", 3, at(4)))
	level4 := real("ex-0000004", 4, at(5))
	add(level4, shadow(level4, "ex-0000004", "c", 3, at(6)))
	before := real("ex-0000005", 3, from.Add(-time.Second))
	add(before, shadow(before, "ex-0000005", "c", 3, at(7)))
	onEnded := real("ex-0000006", 3, b.Ended.Start())
	add(onEnded, shadow(onEnded, "ex-0000006", "c", 3, at(8)))
	beside := real("ex-0000007", 3, at(9))
	add(beside, shadow(beside, "ex-0000007", "c", 3, at(10)))
	started := map[string]ShadowStart{
		"ex-0000007": {Builder: "c", Level: 3, Claimed: at(11)},
		"ex-0000008": {Builder: "c", Level: 3, Claimed: at(12)},
		"ex-0000009": {Builder: "g", Level: 3, Claimed: at(13)},
	}
	want := map[string]time.Time{"ex-0000001": at(1), "ex-0000002": at(40), "ex-0000007": at(11), "ex-0000008": at(12)}
	if got := CountedUnder(b, all, started); !maps.Equal(got, want) {
		t.Errorf("counted %v; want %v", got, want)
	}
	// From the records alone, as the tally counts.
	delete(want, "ex-0000008")
	want["ex-0000007"] = at(9)
	if got := CountedUnder(b, all, nil); !maps.Equal(got, want) {
		t.Errorf("counted from the records alone %v; want %v", got, want)
	}
	if level, claimed, found := ShadowClaim(all["ex-0000002"][0], all["ex-0000002"]); level != 3 || !claimed.Equal(at(40)) || found {
		t.Errorf("a shadow whose real run's record is not found: level %d, claimed %s, found %v", level, claimed, found)
	}
	if level, claimed, found := ShadowClaim(all["ex-0000004"][1], all["ex-0000004"]); level != 4 || !claimed.Equal(at(5)) || !found {
		t.Errorf("a shadow whose real run's record is found: level %d, claimed %s, found %v", level, claimed, found)
	}
}

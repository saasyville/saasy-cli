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

// A batch counts a ticket once however many runs its shadow takes, its tries
// and its continuations alike, each naming the run ShadowedRun gives of the
// ticket's records as they stand at its start, by that run's level and
// claim: the first real run, whatever later real run the ticket has, at a
// level outside the batch and claimed past its ended, which would count
// nothing of it were a run of the shadow to name it.
func TestABatchCountsAContinuedShadowOnceByItsFirstRealRun(t *testing.T) {
	from := time.Date(2026, 3, 18, 0, 0, 0, 0, time.UTC)
	b := charter.ShadowBatch{Builder: "c", Levels: []int{3}, Count: 9, From: charter.DayOf(from), Ended: charter.DayOf(from.AddDate(0, 0, 5))}
	at := func(hours int) time.Time { return from.Add(time.Duration(hours) * time.Hour) }
	first := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d9001", Ticket: "ex-0000001", Attempt: AttemptFirst, Level: 3, StartedAt: at(1), BuilderPart: BuilderPart{Builder: "b", BaseCommit: "base"}}
	later := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d9002", Ticket: "ex-0000001", Attempt: AttemptAgain, Level: 4, StartedAt: from.AddDate(0, 0, 9), BuilderPart: BuilderPart{Builder: "b", BaseCommit: "base"}}
	runs := []*RunRecord{first, later}
	prev := ""
	for i, started := range []int{2, 30, 200, 300} {
		shadowed := ShadowedRun(runs)
		if shadowed == nil {
			t.Fatal("no run for the shadow to shadow")
		}
		r := &RunRecord{RunID: fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d91%02d", i), Ticket: "ex-0000001", Attempt: AttemptShadow, Level: shadowed.Level, StartedAt: at(started),
			BuilderPart: BuilderPart{Builder: "c", ShadowOf: shadowed.RunID, ShadowContinues: prev}}
		if i == 1 {
			r.Continuation = &ShadowContinuation{As: ContinueReady, At: at(40), By: "architect", Answer: "an answer"}
		}
		prev, runs = r.RunID, append(runs, r)
	}
	if got := CountedUnder(b, map[string][]*RunRecord{"ex-0000001": runs}, nil); len(got) != 1 || !got["ex-0000001"].Equal(at(1)) {
		t.Errorf("a continued shadow counted %v; want ex-0000001 once at its first real run's claim", got)
	}
	if ShadowedRun(runs) != first {
		t.Errorf("the run its shadow shadows: %+v", ShadowedRun(runs))
	}
}

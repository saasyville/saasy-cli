package ticket

import (
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
)

// ShadowStart is a shadow a daemon has started whose record has not landed
// yet: its Builder, and the level and the start of the real run it shadows,
// which place it in a batch.
type ShadowStart struct {
	Builder string
	Level   int
	Claimed time.Time
}

// ShadowClaim is where shadow r, one of its ticket's records runs, falls for
// a batch: the level and the start of the real run it shadows, as that run's
// record holds them, or, where that record is not among runs, r's own level,
// copied from it, and its own start; found says which.
func ShadowClaim(r *RunRecord, runs []*RunRecord) (level int, claimed time.Time, found bool) {
	if i := slices.IndexFunc(runs, func(x *RunRecord) bool { return !x.IsShadow() && x.RunID == r.ShadowOf }); i >= 0 {
		return runs[i].Level, runs[i].StartedAt, true
	}
	return r.Level, r.StartedAt, false
}

// CountedUnder are the tickets counted under batch b, each with the latest
// claim among its counted shadows: each ticket a shadow of it by b's Builder
// has started, by its name and never its roster entry, as the records hold it
// (all, by ticket) whatever its end, or as a daemon started it before its
// record landed (started, by ticket), where its claim (ShadowClaim, a start's
// own) is held by b's levels and dates alone. A ticket counts once whatever
// its tries. The daemon owes shadows by this count with its starts, and the
// tally counts a batch by it from the records alone, so the two never count
// a batch two ways.
func CountedUnder(b charter.ShadowBatch, all map[string][]*RunRecord, started map[string]ShadowStart) map[string]time.Time {
	tickets := map[string]time.Time{}
	count := func(id string, at time.Time) {
		if latest, ok := tickets[id]; !ok || at.After(latest) {
			tickets[id] = at
		}
	}
	for id, runs := range all {
		for _, r := range runs {
			if !r.IsShadow() || r.Builder != b.Builder {
				continue
			}
			if level, at, _ := ShadowClaim(r, runs); b.Holds(level, at) {
				count(id, at)
			}
		}
	}
	for id, st := range started {
		if st.Builder == b.Builder && b.Holds(st.Level, st.Claimed) {
			count(id, st.Claimed)
		}
	}
	return tickets
}

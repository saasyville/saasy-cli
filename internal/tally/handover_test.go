package tally

import (
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A pull request that one Builder opened and another of its repository built
// the next round of is one build of the first's: its cost, both runs', and
// its fix round count under the entry and the Builder of its first run, and
// the Builder of its next round has none of it, whichever of the two the
// ticket is addressed to since.
func TestAPullRequestTwoBuildersBuiltCountsForTheBuilderOfItsFirstRun(t *testing.T) {
	kit, err := config.ParseKey(kitEntry)
	if err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"api", "kit"} {
		tk := taskOf("ex-0000001", "")
		tk.To = to
		first := run(1, 10, 1, "", func(r *ticket.RunRecord) { r.Round = 1 })
		entries, _ := builderTally(t, buildersCharter(t), map[string]string{}, []*ticket.Ticket{tk}, nil, first,
			run(2, 11, 1, "merged", func(r *ticket.RunRecord) {
				roundOf(first)(r)
				r.Builder, r.RunEntry, r.CostUSD = "kit", ticket.BuilderEntry(kit.Kind, kit.Harness, kit.Model, kit.Effort), 2
			}))
		if row := newWork(t, entries, opus, 3); row.Builds != 1 || row.CostUSD != 3 || row.FixRounds != 1 || row.FixRoundsOver != 1 {
			t.Errorf("addressed to %s: the first Builder's builds: %+v", to, row)
		}
		if b := entry(t, entries, kitEntry).Builder; b != nil {
			for _, row := range append(b.NewWork, b.Fixes...) {
				if row.Builds != 0 || row.CostUSD != 0 || row.FixRounds != 0 {
					t.Errorf("addressed to %s: the next Builder's builds: %+v", to, row)
				}
			}
		}
	}
}

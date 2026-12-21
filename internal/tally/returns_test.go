package tally

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	saasyrun "github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// step makes a run of a build before the run whose gate passes, prev the run
// before it, nil for the first.
type step func(r, prev *ticket.RunRecord)

// returnedOn makes a run the retry table judges again from its branch: the
// daemon's, failed at its gate on checks the work can mend, each of checks,
// its branch at origin.
func returnedOn(checks ...string) step {
	return func(r, _ *ticket.RunRecord) {
		r.Status, r.Failure, r.VerifiedCommit, r.Pushed, r.Unattended = ticket.StatusFailed, &ticket.RunFailure{Stage: saasyrun.StageGate, Reason: "its own checks"}, headA, true, true
		r.Gate = []ticket.GateResult{{Check: "diff-size", Passed: true}}
		for _, check := range checks {
			r.Gate = append(r.Gate, ticket.GateResult{Check: check, Mend: ticket.MendWork})
		}
	}
}

// failedOn makes a run the daemon's, failed at its gate on checks, its branch
// at origin.
func failedOn(checks ...ticket.GateResult) step {
	return func(r, prev *ticket.RunRecord) {
		returnedOn()(r, prev)
		r.Gate = append(r.Gate, checks...)
	}
}

// inPlace makes a run a write in place of its claim, which started no
// session, as the write at the runs of a round and the hold for the Chief's
// approval are: blocked, its branch at origin, no commit verified, no gate.
func inPlace(r, _ *ticket.RunRecord) {
	r.Status, r.VerifiedCommit, r.Gate, r.Branch, r.ContinuedCommit = ticket.StatusBlocked, "", []ticket.GateResult{}, "saasy/ex-0000001", headA
}

// gateAgain makes a run a gate judged again of the run before it, as s makes
// it end.
func gateAgain(s step) step {
	return func(r, prev *ticket.RunRecord) {
		s(r, prev)
		r.Continues = prev.RunID
	}
}

// buildOf is pull request 1's runs, each of before in its order an hour
// apart, and then a round that passes its gate and is merged.
func buildOf(before ...step) []*ticket.RunRecord {
	var runs []*ticket.RunRecord
	var prev *ticket.RunRecord
	for i, s := range append(before, nil) {
		r := run(1+100*i, 20, 0, "", nil)
		r.Ticket, r.StartedAt = "ex-0000001", time.Date(2026, 10, 20, 9+i, 0, 0, 0, time.UTC)
		end := r.StartedAt.Add(30 * time.Minute)
		r.EndedAt = &end
		if i > 0 {
			r.Attempt, r.Round = ticket.AttemptRound, 2
		}
		if s == nil {
			r.Status, r.PRURL, r.MergedCommit, r.MergedHead, r.VerifiedCommit = ticket.StatusDone, "https://github.com/o/api/pull/1", headB, headA, headA
		} else {
			s(r, prev)
		}
		runs, prev = append(runs, r), r
	}
	return runs
}

// A clean first build's gate first passed with nothing before it but gate
// returns whose every failed check is a further test tier, by its whole name,
// its runs taken as its first try is: a build whose first try passed is
// clean, and so is one returned on test-tier-1, on two tiers in one return, or
// twice on a tier; one returned on test, boundary-test-tier-1, the leak scan,
// lint, or a tier and lint together is not. A run the retry table sends again
// for its session's interrupt is passed over before a return on a tier; a gate
// judged again gives its return, with its verdict, to the run it continues,
// clean on a tier and not on test. A write in place of a claim started no
// session and is no try: three returns on a tier, the write at the runs of the
// round, and a pass are clean, and the same with a return on lint among them
// are not; a run sent again and the hold for the Chief's approval before a
// pass leave its first try passed. A run started by hand so failed is no
// return, and neither is a declared failure after a return. Gate passed first
// try fails on every return.
func TestACleanFirstBuildExcusesGateReturnsOnTheFurtherTestTiersAlone(t *testing.T) {
	interrupted := func(r, _ *ticket.RunRecord) {
		failedAt(r, saasyrun.StageSession, ticket.SessionInterrupt, ticket.CauseInterrupt)
	}
	machine := failedOn(ticket.GateResult{Check: "boundary-test", Mend: ticket.MendMachine})
	byHand := func(r, prev *ticket.RunRecord) { returnedOn("test-tier-1")(r, prev); r.Unattended = false }
	declared := func(r, _ *ticket.RunRecord) {
		r.Status, r.SessionEnd, r.Declared, r.Failure = ticket.StatusFailed, ticket.SessionDeclared, "cannot-complete", &ticket.RunFailure{Stage: saasyrun.StageSession, Reason: "declared"}
		r.Gate = []ticket.GateResult{}
	}
	for _, c := range []struct {
		row         string
		before      []step
		clean, gate bool
	}{
		{"its first try passed", nil, true, true},
		{"a return on test-tier-1", []step{returnedOn("test-tier-1")}, true, false},
		{"a return on two further tiers", []step{returnedOn("test-tier-1", "test-tier-2")}, true, false},
		{"two returns on a further tier", []step{returnedOn("test-tier-1"), returnedOn("test-tier-1")}, true, false},
		{"a return on test", []step{returnedOn("test")}, false, false},
		{"a return on boundary-test-tier-1", []step{returnedOn("boundary-test-tier-1")}, false, false},
		{"a return on the leak scan", []step{returnedOn("leak-scan")}, false, false},
		{"a return on lint", []step{returnedOn("lint")}, false, false},
		{"a return on a tier and lint", []step{returnedOn("test-tier-1", "lint")}, false, false},
		{"a run sent again, then a return on a tier", []step{interrupted, returnedOn("test-tier-2")}, true, false},
		{"a gate judged again returned on a tier", []step{machine, gateAgain(returnedOn("test-tier-1"))}, true, false},
		{"a gate judged again returned on test", []step{machine, gateAgain(returnedOn("test"))}, false, false},
		{"three returns on a tier, then the write at the runs of the round", []step{returnedOn("test-tier-1"), returnedOn("test-tier-1"), returnedOn("test-tier-1"), inPlace}, true, false},
		{"returns on a tier and on lint, then the write at the runs of the round", []step{returnedOn("test-tier-1"), returnedOn("lint"), returnedOn("test-tier-1"), inPlace}, false, false},
		{"a run sent again, then the hold for the Chief's approval", []step{interrupted, inPlace}, true, true},
		{"a run started by hand failed on a tier", []step{byHand}, false, false},
		{"a return on a tier, then a declared failure", []step{returnedOn("test-tier-1"), declared}, false, false},
	} {
		files := map[string]string{
			ReadsFile:  "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n1,1,astra,max,2026-10-20,0,0,0,yes,3\n",
			ChecksFile: "pr,round,result,date\n1,1,passed,2026-10-20\n",
		}
		entries, _ := builderTally(t, buildersCharter(t), files, nil, nil, buildOf(c.before...)...)
		r := newWork(t, entries, opus, 3)
		clean, gate := r.Percentages[CleanFirstBuilds], r.Percentages[GateFirstTry]
		if clean.Of != 1 || (clean.Count == 1) != c.clean || gate.Of != 1 || (gate.Count == 1) != c.gate {
			t.Errorf("%s: clean first builds %v of %d, want clean %v; gate passed first try %v of %d, want %v", c.row, clean.Count, clean.Of, c.clean, gate.Count, gate.Of, c.gate)
		}
	}
}

// A further test tier is a check the gate names test-tier- and a number from
// 1, as it writes the number, and no other check.
func TestAFurtherTestTierIsATierAfterTestByItsWholeName(t *testing.T) {
	for check, further := range map[string]bool{
		"test-tier-1": true, "test-tier-2": true, "test-tier-12": true,
		"test": false, "test-tier": false, "test-tier-": false, "test-tier-0": false, "test-tier-01": false, "test-tier-+1": false, "test-tier-x": false,
		"boundary-test-tier-1": false, "anti-cheat-tier-1": false, "test-tier-1-boundary": false, "lint": false, "leak-scan": false,
	} {
		if got := furtherTier(check); got != further {
			t.Errorf("%q a further tier: %v, want %v", check, got, further)
		}
	}
}

// Gate returns per build are counted for an assigned Builder's builds and a
// Builder shadow's tries, each level and kind apart, with no assessment. Of
// the builds of new work at level 3: one returned on test-tier-1 and the leak
// scan in one return and on test-tier-1 again, two returns, three under the
// checks, the print saying the split's sum may pass the total; one that passed
// at once; and one, before both, a failed check of which names no mender,
// left out, the first day the first one's; a build at level 4 returned on
// lint, and a fix at level 3 on test, each in a row of its own; and a swapped
// build returned on a tier, left out and named, its return counted nowhere.
// Gate passed first try fails on the returned builds. Of the shadow tries: a
// shadow returned on test whose next try is its result, at level 3, beside a
// shadow of a moved mark's Builder that returned nothing; at level 4, one a
// failed check of which names no mender, left out; and a shadow with no
// result, a swapped one, a skewed one, and the earlier Builder's of the moved
// mark, each returned and left out and named, their returns counted nowhere.
// With every Builder percentage assessed, the count is no percentage, no
// assessment's metric, and not among the names the help says --assess takes.
func TestGateReturnsPerBuildPrintByCheck(t *testing.T) {
	at := func(r *ticket.RunRecord, of *ticket.RunRecord, hours int) {
		r.Ticket = of.Ticket
		later(r, hours)
	}
	returned := func(r *ticket.RunRecord, checks ...string) { returnedOn(checks...)(r, nil) }
	twice := run(1, 10, 0, "", func(r *ticket.RunRecord) { returned(r, "test-tier-1", "leak-scan") })
	noMender := run(5, 9, 0, "", func(r *ticket.RunRecord) {
		failedOn(ticket.GateResult{Check: "test"})(r, nil)
	})
	fix := run(4, 13, 0, "", func(r *ticket.RunRecord) { returned(r, "test"); r.Imported = []string{ticket.ImportedFix} })
	swapped := run(6, 14, 0, "", func(r *ticket.RunRecord) { returned(r, "test-tier-2") })
	level4 := run(3, 12, 0, "", func(r *ticket.RunRecord) { returned(r, "lint"); r.Level = 4 })
	passed := run(2, 11, 2, "merged", nil)
	moved := run(7, 15, 0, "", nil)
	runs := []*ticket.RunRecord{
		twice, run(101, 10, 0, "", func(r *ticket.RunRecord) { roundOf(twice)(r); at(r, twice, 1); returned(r, "test-tier-1") }),
		run(201, 10, 1, "merged", func(r *ticket.RunRecord) { roundOf(twice)(r); at(r, twice, 2) }),
		passed,
		noMender, run(105, 9, 5, "merged", func(r *ticket.RunRecord) { roundOf(noMender)(r); at(r, noMender, 1) }),
		level4, run(103, 12, 3, "merged", func(r *ticket.RunRecord) { roundOf(level4)(r); at(r, level4, 1); r.Level = 4 }),
		fix, run(104, 13, 4, "merged", func(r *ticket.RunRecord) { roundOf(fix)(r); at(r, fix, 1) }),
		swapped, run(106, 14, 6, "merged", func(r *ticket.RunRecord) { roundOf(swapped)(r); at(r, swapped, 1); r.Swapped = true }),
		moved,
		shadowOf(302, passed, func(r *ticket.RunRecord) { returned(r, "test") }),
		shadowOf(312, passed, func(r *ticket.RunRecord) { later(r, 1) }),
		shadowOf(307, moved, func(r *ticket.RunRecord) { returned(r, "leak-scan") }),
		shadowOf(317, moved, func(r *ticket.RunRecord) { r.Builder = "kit"; later(r, 1) }),
		shadowOf(303, level4, func(r *ticket.RunRecord) { failedOn(ticket.GateResult{Check: "test"})(r, nil) }),
		shadowOf(313, level4, func(r *ticket.RunRecord) { later(r, 1) }),
		shadowOf(301, twice, func(r *ticket.RunRecord) { returned(r, "lint") }),
		shadowOf(311, twice, func(r *ticket.RunRecord) {
			failedAt(r, saasyrun.StageSession, ticket.SessionInterrupt, ticket.CauseInterrupt)
			later(r, 1)
		}),
		shadowOf(305, noMender, func(r *ticket.RunRecord) { returned(r, "test-tier-1") }),
		shadowOf(315, noMender, func(r *ticket.RunRecord) { r.Swapped = true; later(r, 1) }),
		shadowOf(306, swapped, func(r *ticket.RunRecord) { returned(r, "test-tier-2") }),
		shadowOf(316, swapped, func(r *ticket.RunRecord) { r.TicketVersion = 3; later(r, 1) }),
	}
	mark := &ticket.Ticket{ID: moved.Ticket, Project: "p", Type: ticket.TypeTask, To: "api", Status: ticket.StatusDone, Title: "a moved mark", Version: 3, Shadow: "kit",
		UpdatedAt: time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)}
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{}, []*ticket.Ticket{mark}, BuilderPercentages, runs...)
	b := entry(t, entries, opus).Builder
	for _, c := range []struct {
		name string
		got  Returns
		want Returns
	}{
		{"new work at 3", newWork(t, entries, opus, 3).GateReturns, Returns{Count: 2, Over: 2, ByCheck: map[string]int{"test-tier-1": 2, "leak-scan": 1}, Span: Span{LeftOut: 1, From: "2026-10-10"}}},
		{"new work at 4", newWork(t, entries, opus, 4).GateReturns, Returns{Count: 1, Over: 1, ByCheck: map[string]int{"lint": 1}, Span: Span{From: "2026-10-12"}}},
		{"fixes at 3", buildRowAt(t, entry(t, entries, opus), true, 3).GateReturns, Returns{Count: 1, Over: 1, ByCheck: map[string]int{"test": 1}, Span: Span{From: "2026-10-13"}}},
	} {
		if raw, want := mustJSON(t, c.got), mustJSON(t, c.want); raw != want {
			t.Errorf("%s's gate returns: %s; want %s", c.name, raw, want)
		}
	}
	tries := map[int]Returns{}
	for _, r := range b.Tries {
		tries[r.Level] = r.GateReturns
	}
	if raw, want := mustJSON(t, tries), mustJSON(t, map[int]Returns{
		3: {Count: 1, Over: 2, ByCheck: map[string]int{"test": 1}, Span: Span{From: "2026-10-11"}},
		4: {ByCheck: map[string]int{}, Span: Span{LeftOut: 1}},
	}); raw != want {
		t.Errorf("the shadow tries' gate returns: %s; want %s", raw, want)
	}
	if gate := newWork(t, entries, opus, 3).Percentages[GateFirstTry]; gate.Count != 1 || gate.Of != 3 {
		t.Errorf("gate passed first try at 3: %+v", gate)
	}
	type noteOf struct {
		of   string
		why  noted
		left shadowLeft
	}
	runID := func(n int) string { return fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-%012d", n) }
	var notes []noteOf
	for _, n := range b.notes {
		switch {
		case n.build != nil:
			notes = append(notes, noteOf{n.build.ticket, n.why, 0})
		case n.try != nil:
			notes = append(notes, noteOf{n.try.id, n.why, n.try.left})
		}
	}
	for _, want := range []noteOf{{swapped.Ticket, noteSwappedBuild, 0}, {runID(311), noteNoResult, leftAgain}, {runID(315), noteSwappedTry, 0}, {runID(316), noteSkewedTry, 0},
		{runID(307), noteNoResult, leftUnmarked}} {
		if !slices.Contains(notes, want) {
			t.Errorf("Opus's notes lack %+v: %+v", want, notes)
		}
	}
	left := strings.Join(b.LeftOut, "\n")
	for _, want := range []string{"pull request 6 (ex-0000006)", "000000000311 (ex-0000001)", "000000000315 (ex-0000005)", "000000000316 (ex-0000006)", "000000000307 (ex-0000007)"} {
		if !strings.Contains(left, want) {
			t.Errorf("Opus's left out lacks %q:\n%s", want, left)
		}
	}
	text := printed(entries)
	for _, c := range []struct {
		block string
		facts []string
	}{
		{"level 3, new work", []string{"gate returns 2 over 2 builds", "1 leak-scan", "2 test-tier-1", "under each check it failed", "past the total",
			"1 build left out", "no mender", "counted from 2026-10-10"}},
		{"level 4, new work", []string{"gate returns 1 over 1 build", "1 lint", "none left out", "counted from 2026-10-12"}},
		{"level 3, fixes", []string{"gate returns 1 over 1 build", "1 test"}},
		{"level 3, shadow tries", []string{"gate returns 1 over 2 shadow tries", "1 test", "counted from 2026-10-11"}},
		{"level 4, shadow tries", []string{"gate returns 0 over 0 shadow tries", "1 shadow try left out where a failed check names no mender"}},
	} {
		if line := lineOf(blockOf(text, c.block), "gate returns"); !holds(line, c.facts...) {
			t.Errorf("%s's gate returns, printed %q; want %q", c.block, line, c.facts)
		}
	}
	if line := lineOf(blockOf(text, "level 4, shadow tries"), "gate returns"); strings.Contains(line, "by the check") {
		t.Errorf("a row with no return prints a split: %q", line)
	}
	if raw := mustJSON(t, newWork(t, entries, opus, 3)); !strings.Contains(raw, `"gate_returns":{"count":2,"over":2,"by_check":{"leak-scan":1,"test-tier-1":2},"left_out":1,"from":"2026-10-10"}`) {
		t.Errorf("the builds' gate returns in JSON: %s", raw)
	}
	// No assessment reaches the count, every Builder percentage assessed: it
	// is no percentage of a row, no metric of an assessment, none of the
	// Builders' percentages --assess takes, and not in the help's list of them.
	for _, r := range []BuildRow{newWork(t, entries, opus, 3), newWork(t, entries, opus, 4)} {
		for name := range r.Percentages {
			if strings.Contains(name, "return") {
				t.Errorf("level %d's percentages hold %q", r.Level, name)
			}
		}
		if len(r.Assessments) == 0 || slices.ContainsFunc(r.Assessments, func(a Assessment) bool { return strings.Contains(a.Metric, "return") }) {
			t.Errorf("level %d's assessments: %+v", r.Level, r.Assessments)
		}
	}
	for _, metric := range BuilderPercentages {
		if strings.Contains(metric, "return") {
			t.Errorf("the Builders' percentages hold %q", metric)
		}
	}
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	if list := sentenceHolding(words(cmd.Long), "--assess also takes"); list == "" || strings.Contains(list, "return") {
		t.Errorf("the help's list of what --assess takes: %q", list)
	}
}

// A shadow left out because its shadow column begins the IDs of none of the
// project's shadow runs is noted by the row whose shadow column gave the eight
// characters, though its first row's shadow is empty: the note holds that
// row, and the text a person reads names that row and the eight characters.
func TestAShadowLeftOutForItsRunPrefixIsNamedByThePrefixItMatched(t *testing.T) {
	comparisons := comparisonsHead +
		"ex-0000001,1,3,web,web,,2026-10-01,astra,max,openai,lead,2026-10-20,\n" +
		"ex-0000001,1,3,web,api,ffffffff,2026-10-01,astra,max,openai,shadow,2026-10-20,\n"
	entries, tables := builderTally(t, buildersCharter(t), map[string]string{ComparisonsFile: comparisons}, nil, nil, run(1, 10, 1, "merged", nil))
	if n := tables.Builders.notes; len(n) != 1 || n[0].why != noteNoShadowRun || n[0].row.Line != 3 || n[0].row.Shadow != "ffffffff" || n[0].runs != 0 {
		t.Errorf("the shadow's notes: %+v", n)
	}
	var text strings.Builder
	printReport(&text, cli.Palette{}, &Report{Entries: entries, Builders: tables.Builders})
	if line := lineOf(text.String(), "left out"); !holds(line, ComparisonsFile+" row 3:", `"ffffffff"`, "0 of the project's shadow runs", "left out") || strings.Contains(line, " row 2:") {
		t.Errorf("the shadow left out, printed %q:\n%s", line, text.String())
	}
}

// mustJSON is v as JSON.
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

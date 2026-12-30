package ticket

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
)

// shadowService is a test service whose Builders are api, ops, idle, and web,
// and whose one lookup places api's tickets on a repository where api and ops
// take work, idle's entry taking none and web on another repository.
func shadowService(t *testing.T) *Service {
	svc := newTestService(t, "p")
	svc.Builders = []string{"api", "ops", "idle", "web"}
	svc.Place = func(to, model, effort string) (charter.Placement, error) {
		return charter.Placement{Entry: charter.Entry{Tier: 5}, Top: 5, Tiers: map[string]int{"api": 5, "ops": 3}}, nil
	}
	return svc
}

// A task's shadow is another registered Builder on its Builder's repository
// whose entry takes work, refused otherwise at filing and at scheduling,
// naming the shadow and the way out, nothing written; a note takes none. The
// commands' rows (update, --no-shadow, ready, get) are
// TestTheShadowsMarkAndVeto, preflight's run's
// TestAShadowsEndIsItsRecordsStatus, and the bridge's refusal of a filing that
// names one TestTheBridgeInShadowMode.
func TestAShadowIsAnotherBuilderOnItsRepository(t *testing.T) {
	t.Parallel()
	svc := shadowService(t)
	for name, shadow := range map[string]string{"another repository's": "web", "an unregistered one": "nobody", "its own": "api", "one whose entry takes no work": "idle"} {
		want := "names " + shadow + " to shadow it, which is not another registered Builder on the repository of its Builder api whose entry takes work:"
		if _, err := svc.Create(t.Context(), Ticket{To: "api", Title: "filed", Level: 2, Shadow: shadow}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s at filing: %v", name, err)
		}
		// One whose mark a hand edit left, scheduled.
		parked := mustCreate(t, svc, Ticket{To: "api", Title: "parked", Level: 2, Status: StatusBacklog})
		parked.Shadow = shadow
		if shadow == "api" {
			parked.Shadow = "" // its own is refused by Validate before any write
		}
		if err := svc.Store.WriteTicket(parked); err != nil || svc.Index.Upsert(parked, false) != nil {
			t.Fatal(err)
		}
		if _, err := svc.Schedule(t.Context(), parked.ID); shadow != "api" && (err == nil || !strings.Contains(err.Error(), "ticket "+parked.ID+" "+want)) {
			t.Errorf("%s at scheduling: %v", name, err)
		}
	}
	if tk, err := svc.Create(t.Context(), Ticket{To: "api", Title: "shadowed", Level: 2, Shadow: "ops"}); err != nil || tk.Shadow != "ops" {
		t.Errorf("ops, on api's repository: %+v, %v", tk, err)
	}
	if _, err := svc.Create(t.Context(), Ticket{Type: TypeNote, To: "api", Title: "a note", Shadow: "ops"}); err == nil || !strings.Contains(err.Error(), "to shadow it") {
		t.Errorf("a note's shadow: %v", err)
	}
}

// The shadow fields: a version 3 ticket and run record are read as the
// current version, the shadow fields empty, with no rewrite, and a version 3
// file holding one is refused by its schema; a shadow's record carries
// attempt shadow, shadow_of, and its filings, and its invariants hold both
// ways: shadow_of and filings a shadow's alone, and no below_tier on one.
func TestTheShadowFieldsReadEmptyFromAVersion3RecordAndHoldTheirInvariants(t *testing.T) {
	t.Parallel()
	svc := shadowService(t)
	// Its file is read again as version 3's, which held acceptance.
	tk := mustCreate(t, svc, Ticket{To: "api", Title: "v3", Level: 2, Acceptance: []string{}})
	raw, err := os.ReadFile(svc.Store.TicketPath(tk.ID))
	if err != nil {
		t.Fatal(err)
	}
	at := fmt.Sprintf(`"schema_version": %d`, SchemaVersion)
	v3 := strings.Replace(string(raw), at, `"schema_version": 3`, 1)
	if got, err := ValidateTicketJSON([]byte(v3)); err != nil || got.SchemaVersion != SchemaVersion || got.Shadow != "" || !strings.Contains(v3, `"schema_version": 3`) {
		t.Errorf("a version 3 ticket: %+v, %v", got, err)
	}
	if _, err := ValidateTicketJSON([]byte(strings.Replace(v3, `"title"`, `"shadow": "ops", "title"`, 1))); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("a version 3 ticket holding a shadow: %v", err)
	}
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e40", Ticket: tk.ID, RunEntry: claude, Attempt: AttemptShadow, StartedAt: svc.now(),
		BuilderPart: BuilderPart{Builder: "ops", ShadowOf: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e41", Filings: []RunFiling{{Tool: "ticket_comment", Args: `{"text":"done"}`}}}}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Store.ReadRun(rec.RunID); err != nil || !got.IsShadow() || got.ShadowOf != rec.ShadowOf || len(got.Filings) != 1 {
		t.Errorf("a shadow's record: %+v, %v", got, err)
	}
	real := *rec
	real.RunID, real.Attempt, real.ShadowOf, real.Filings = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e41", AttemptFirst, "", nil
	if err := svc.WriteRun(t.Context(), &real); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(svc.Store.RunPath(real.RunID))
	if got, err := ValidateRunJSON([]byte(strings.Replace(string(raw), at, `"schema_version": 3`, 1))); err != nil || got.SchemaVersion != SchemaVersion || got.ShadowOf != "" || got.IsShadow() || !strings.Contains(string(raw), at) {
		t.Errorf("a version 3 run record: %+v, %v", got, err)
	}
	for name, change := range map[string]func(r *RunRecord){
		"shadow_of on a real run":  func(r *RunRecord) { r.Attempt = AttemptFirst },
		"a shadow with no run":     func(r *RunRecord) { r.ShadowOf = "" },
		"filings on a real run":    func(r *RunRecord) { r.Attempt, r.ShadowOf = AttemptFirst, "" },
		"below_tier on a shadow":   func(r *RunRecord) { r.BelowTier = true },
		"more filings than it may": func(r *RunRecord) { r.Filings = make([]RunFiling, MaxFilings+1) },
	} {
		bad := *rec
		change(&bad)
		if err := bad.Validate(); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}

// The run a shadow shadows tells a round by its attempt, so a round's limit
// record, which names its base and no run it continues, is no first real run,
// and neither is a first run's gate-again, which names round 1 and the run it
// continues.
func TestTheShadowedRunTellsARoundByItsAttempt(t *testing.T) {
	t.Parallel()
	at, base := time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC), strings.Repeat("a", 40)
	first := &RunRecord{RunID: "first", Attempt: AttemptFirst, StartedAt: at, BuilderPart: BuilderPart{BaseCommit: base, Round: 1}}
	runs := []*RunRecord{
		{RunID: "a round's limit", Attempt: AttemptRound, StartedAt: at.Add(-2), Status: StatusBlocked, BuilderPart: BuilderPart{BaseCommit: base, Round: 2, ContinuedCommit: base}},
		{RunID: "a first run's gate-again", Attempt: AttemptFirst, StartedAt: at.Add(-1), BuilderPart: BuilderPart{BaseCommit: base, Round: 1, Continues: "first", VerifiedCommit: base}},
		first,
	}
	if got := ShadowedRun(runs); got != first {
		t.Errorf("the run shadowed: %+v", got)
	}
}

// A shadow's record is read by no lookup of a ticket's runs (RunsOf,
// LatestRuns, which the poll and `saasy review` read, and the retry's guard,
// judgedLatest), and by ShadowsOf, the lookup of its own; the run a shadow
// shadows is the ticket's first real run with a base, no gate-again nor round.
func TestShadowsAreLeftOutOfATicketsRuns(t *testing.T) {
	t.Parallel()
	svc := shadowService(t)
	tk := mustCreate(t, svc, Ticket{To: "api", Title: "shadowed", Level: 2, Shadow: "ops"})
	at := svc.now()
	runs := []*RunRecord{
		{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e50", Attempt: AttemptFirst, StartedAt: at, BuilderPart: BuilderPart{Builder: "api", BaseCommit: strings.Repeat("a", 40)}},
		{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e51", Attempt: AttemptRound, StartedAt: at.Add(-1), BuilderPart: BuilderPart{Builder: "api", BaseCommit: strings.Repeat("a", 40), Continues: "x", Round: 1}},
		{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52", Attempt: AttemptShadow, StartedAt: at.Add(1), Status: StatusFailed, Failure: &RunFailure{Stage: "gate", Reason: "r"},
			BuilderPart: BuilderPart{Builder: "ops", BaseCommit: strings.Repeat("a", 40), ShadowOf: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e50"}},
	}
	for _, r := range runs {
		r.Ticket, r.RunEntry = tk.ID, claude
		if err := svc.WriteRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	if got := svc.Store.RunsOf(tk.ID); len(got) != 2 || got[0].IsShadow() || got[1].IsShadow() {
		t.Errorf("RunsOf: %d records", len(got))
	}
	if got := svc.Store.LatestRun(tk.ID); got == nil || got.RunID != runs[0].RunID {
		t.Errorf("the latest run is a shadow's: %+v", got)
	}
	if got := svc.Store.ShadowsOf(tk.ID); len(got) != 1 || got[0].RunID != runs[2].RunID {
		t.Errorf("ShadowsOf: %+v", got)
	}
	if got := ShadowedRun(svc.Store.AllRuns()[tk.ID]); got == nil || got.RunID != runs[0].RunID {
		t.Errorf("the run shadowed: %+v", got)
	}
	// The retry's guard, asked of the shadow as the run judged.
	if _, err := svc.SetStatus(t.Context(), tk.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	own := svc.As("saasy", runs[2].RunID)
	if _, err := own.Comment(t.Context(), tk.ID, "a comment carrying the shadow's run"); err != nil {
		t.Fatal(err)
	}
	var refused *RetryRefusedError
	if _, _, err := own.Retry(t.Context(), tk.ID, "gate", "r", StatusReady); !errors.As(err, &refused) || !strings.Contains(err.Error(), "is a shadow's") {
		t.Errorf("a retry judged of a shadow: %v", err)
	}
}

// Whether the repository has a lane free is judged again inside the claim,
// under the records lock, for a first claim, a round's, and a gate judged
// again, its refusal writing nothing; and asked of no write in a round's place
// nor of a move that claims nothing. The run's wiring of it is run's
// TestOneRealRunPerRepository.
func TestTheOneRealRunRuleIsJudgedInsideTheClaim(t *testing.T) {
	t.Parallel()
	svc := shadowService(t)
	busy := errors.New("no repo Builder lane is free")
	var asked []string
	own := svc.As("saasy", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e60")
	own.Lane = func(tk *Ticket) error { asked = append(asked, tk.ID+" "+tk.Status); return busy }
	rec := func(tk *Ticket) *RunRecord {
		return &RunRecord{RunID: own.Run, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(), BuilderPart: BuilderPart{Builder: "api"}}
	}
	first := mustCreate(t, svc, Ticket{To: "api", Title: "first", Level: 2})
	if _, err := own.Transition(t.Context(), first.ID, []string{StatusReady}, StatusClaimed, "", rec(first)); !errors.Is(err, busy) {
		t.Errorf("a first claim: %v", err)
	}
	round := mustCreate(t, svc, Ticket{To: "api", Title: "round", Level: 2})
	if _, err := own.ClaimRound(t.Context(), round.ID, []string{StatusReady}, config.DefaultLimits, 2, 0, "", "", rec(round)); !errors.Is(err, busy) {
		t.Errorf("a round's claim: %v", err)
	}
	again := mustCreate(t, svc, Ticket{To: "api", Title: "again", Level: 2})
	if _, err := svc.SetStatus(t.Context(), again.ID, StatusFailed); err != nil {
		t.Fatal(err)
	}
	if _, err := own.Transition(t.Context(), again.ID, []string{StatusFailed, StatusVerifying}, StatusVerifying, "", rec(again)); !errors.Is(err, busy) {
		t.Errorf("a gate judged again: %v", err)
	}
	for _, id := range []string{first.ID, round.ID, again.ID} {
		if got := svc.Store.RunsOf(id); len(got) != 0 {
			t.Errorf("a refused claim wrote %d records of %s", len(got), id)
		}
	}
	if len(asked) != 3 {
		t.Errorf("asked %d times: %q", len(asked), asked)
	}
	// The hold's write in a claim's place, and a move after the claim, ask it
	// not.
	if _, err := own.HoldForApproval(t.Context(), round.ID, []string{StatusReady}, 2, "", rec(round)); err == nil || errors.Is(err, busy) {
		t.Errorf("the hold's write: %v", err)
	}
	own.Lane = nil
	if _, err := own.Transition(t.Context(), first.ID, []string{StatusReady}, StatusClaimed, "", rec(first)); err != nil {
		t.Fatal(err)
	}
	own.Lane = func(*Ticket) error { return busy }
	if _, err := own.Transition(t.Context(), first.ID, []string{StatusClaimed}, StatusInProgress, "", rec(first)); err != nil {
		t.Errorf("a move that claims nothing: %v", err)
	}
}

// The shadow's own tier is never judged against the task's level: a level-5
// task of api's, shadowed by ops, whose entry is at tier 3, is taken at
// create and at schedule. Preflight's row is run's
// TestAShadowBelowTheTasksLevelPassesPreflight, and the refusals of update
// --to on a shadowed task TestAReaddressIsHeldToTheShadowAndTheModel.
func TestAShadowBelowTheTasksLevelIsTakenAtCreateAndSchedule(t *testing.T) {
	t.Parallel()
	svc := shadowService(t)
	if p, err := svc.Place("ops", "", ""); err != nil || p.Tiers["ops"] != 3 {
		t.Fatalf("the fixture: ops is at tier %d, %v", p.Tiers["ops"], err)
	}
	filed, err := svc.Create(t.Context(), Ticket{To: "api", Title: "shadowed", Level: 5, Shadow: "ops"})
	if err != nil || filed.Shadow != "ops" {
		t.Errorf("a level-5 task shadowed by ops at create: %+v, %v", filed, err)
	}
	parked := mustCreate(t, svc, Ticket{To: "api", Title: "parked", Level: 5, Shadow: "ops", Status: StatusBacklog})
	if got, err := svc.Schedule(t.Context(), parked.ID); err != nil || got.Status != StatusReady || got.Shadow != "ops" {
		t.Errorf("a level-5 task shadowed by ops at schedule: %+v, %v", got, err)
	}
}

package ticket

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
)

// keptBuilder is a Builder kept for shadowing on api's repository.
const keptBuilder = "api-claudecode-shadow-1"

// keptService is a test service whose Builders are api, ops, and keptBuilder,
// the last kept for shadowing.
func keptService(t *testing.T) *Service {
	svc := newTestService(t, "p")
	svc.Builders = []string{"api", keptBuilder, "ops"}
	svc.KeptForShadowing = map[string]bool{keptBuilder: true}
	return svc
}

// saysKept reports whether err is the refusal of a task addressed to
// keptBuilder: it names the Builder, says it is kept for shadowing, and says
// to address the task to another Builder of its repository that takes tasks.
func saysKept(err error) bool {
	return err != nil && strings.Contains(err.Error(), "builder "+keptBuilder) && strings.Contains(err.Error(), "kept for shadowing") && strings.Contains(err.Error(), "to another Builder of its repository that takes tasks")
}

// A task is never addressed to a Builder kept for shadowing: it is refused at
// create, ready or in the backlog, and at the check a Builder's filing through
// the bridge passes; at an update of its Builder, on a task in the backlog and
// on one ready; and at a schedule of one a hand edit left addressed so, each
// refusal saying so and nothing written. A note to it is taken, filed and
// readdressed. The commands' rows are
// TestTheCommandsNeverAddressATaskToABuilderKeptForShadowing, the bridge's
// TestABuildersFilingNeverAddressesATaskToABuilderKeptForShadowing, and
// preflight's run's TestPreflightRefusesATaskWhoseBuilderIsKeptForShadowing.
func TestATaskIsNeverAddressedToABuilderKeptForShadowing(t *testing.T) {
	t.Parallel()
	svc := keptService(t)
	for name, status := range map[string]string{"ready": "", "in the backlog": StatusBacklog} {
		if _, err := svc.Create(t.Context(), Ticket{To: keptBuilder, Title: "filed " + name, Level: 2, Status: status}); !saysKept(err) {
			t.Errorf("a task filed %s: %v", name, err)
		}
	}
	if err := svc.Check(Ticket{To: keptBuilder, Title: "a Builder's filing"}); !saysKept(err) {
		t.Errorf("the check of a filing with no type, a task: %v", err)
	}
	if all, err := svc.Index.List(Filter{Project: "p", IncludeClosed: true}); err != nil || len(all) != 0 {
		t.Errorf("a refused filing filed %d tickets, %v", len(all), err)
	}
	mustCreate(t, svc, Ticket{Type: TypeNote, To: keptBuilder, Title: "a note to it"})

	for _, status := range []string{StatusBacklog, StatusReady} {
		tk := mustCreate(t, svc, Ticket{To: "api", Title: "readdressed", Level: 2, Status: status})
		if _, err := svc.Update(t.Context(), tk.ID, "to", func(x *Ticket) error { return svc.readdress(x, keptBuilder) }); !saysKept(err) {
			t.Errorf("an update of the Builder of a task at %s: %v", status, err)
		}
		if back, _ := svc.Store.ReadTicket(tk.ID); back.To != "api" || back.Version != tk.Version {
			t.Errorf("a refused readdress at %s wrote %+v", status, back)
		}
	}
	other := mustCreate(t, svc, Ticket{Type: TypeNote, To: "api", Title: "a note readdressed"})
	if got, err := svc.Update(t.Context(), other.ID, "to", func(x *Ticket) error { return svc.readdress(x, keptBuilder) }); err != nil || got.To != keptBuilder {
		t.Errorf("a note readdressed to it: %+v, %v", got, err)
	}

	parked := mustCreate(t, svc, Ticket{To: "api", Title: "parked", Level: 2, Status: StatusBacklog})
	parked.To = keptBuilder
	if err := svc.Store.WriteTicket(parked); err != nil || svc.Index.Upsert(parked, false) != nil {
		t.Fatal(err)
	}
	_, err := svc.Schedule(t.Context(), parked.ID)
	if !saysKept(err) || !strings.Contains(err.Error(), "ticket "+parked.ID+" is addressed to builder "+keptBuilder) || !strings.Contains(err.Error(), "`saasy ticket update "+parked.ID+" --to <builder>`") {
		t.Errorf("a schedule of a task addressed to it: %v", err)
	}
	if back, _ := svc.Store.ReadTicket(parked.ID); back.Status != StatusBacklog || back.Version != parked.Version {
		t.Errorf("a refused schedule wrote %+v", back)
	}
}

// The tier rule's refusal names the Builders of the repository that take
// tasks and reach the task's level, none kept for shadowing: a level-4 task of
// api's at tier 3 is refused naming ops, at tier 4, and not the Builder kept
// for shadowing at tier 5. The lookup's half is charter's
// TestPlaceLeavesABuilderKeptForShadowingOutOfTheTierRule.
func TestTheTierRulesRefusalNamesNoBuilderKeptForShadowing(t *testing.T) {
	t.Parallel()
	k, _ := config.ParseKey("builder;code;claudecode;claude-fable-5-1;high")
	p := charter.Placement{Entry: charter.Entry{Key: k, Tier: 3, Active: true}, Top: 4,
		Tiers: map[string]int{"api": 3, "ops": 4, keptBuilder: 5}, KeptForShadowing: map[string]bool{keptBuilder: true}}
	_, _, err := TierRule(&Ticket{ID: "ex-3f9a1c2", Type: TypeTask, To: "api", Level: 4}, p)
	if err == nil || !strings.Contains(err.Error(), "which the Builders on its repository that take tasks reach (ops).") || strings.Contains(err.Error(), keptBuilder) {
		t.Errorf("a level-4 task at tier 3: %v", err)
	}
}

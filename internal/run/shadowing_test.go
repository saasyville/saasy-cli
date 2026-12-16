package run

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
)

// Preflight refuses a task whose Builder the charter keeps for shadowing,
// naming it, saying it is kept for shadowing, and naming the command that
// addresses the task to another Builder of its repository that takes tasks,
// the problem naming its ticket once; a note to it is refused only as no
// task; and a task of another Builder whose shadow mark names it passes. The
// runs refused before their claim are
// TestARunOfATaskWhoseBuilderIsKeptForShadowingIsRefusedBeforeItsClaim.
func TestPreflightRefusesATaskWhoseBuilderIsKeptForShadowing(t *testing.T) {
	t.Parallel()
	s := fixtureStudio(t)
	s.KeptForShadowing = map[string]bool{"web": true}
	s.Place = func(to, model, effort string) (charter.Placement, error) {
		return charter.Placement{Entry: charter.Entry{Tier: 5}, Top: 5, Tiers: map[string]int{"api": 5, "web": 5}, KeptForShadowing: map[string]bool{"web": true}}, nil
	}
	_, problems := s.CheckTicket(task("web", goodBody))
	for _, says := range []string{
		"ticket ex-3f9a1c2: its builder web is kept for shadowing",
		"Address it to another Builder of its repository that takes tasks: `saasy ticket update ex-3f9a1c2 --to <builder>`",
	} {
		if !holds(problems, says) {
			t.Errorf("a task of the Builder kept for shadowing: %v; want %q", problems, says)
		}
	}
	for _, p := range problems {
		if strings.Contains(p.What, "kept for shadowing") && strings.Count(p.String(), "ticket ex-3f9a1c2") != 1 {
			t.Errorf("the problem names its ticket more than once: %s", p)
		}
	}
	note := task("web", goodBody)
	note.Type = "note"
	if _, problems := s.CheckTicket(note); holds(problems, "kept for shadowing") || !holds(problems, "it is a note; only a task is run") {
		t.Errorf("a note to the Builder kept for shadowing: %v", problems)
	}
	shadowed := task("api", goodBody)
	shadowed.Shadow = "web"
	if _, problems := s.CheckTicket(shadowed); len(problems) != 0 {
		t.Errorf("a task of api's whose shadow is the Builder kept for shadowing: %v", problems)
	}
}

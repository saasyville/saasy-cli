//go:build integration

package ticket

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// keptCharter commits tierCharter's charter, api on org/api at tier 2 and web
// on org/web at tier 5, with keptBuilder on api's repository at tier 5, kept
// for shadowing, and each of more's tables after it.
func keptCharter(t *testing.T, p config.Paths, more string) {
	t.Helper()
	tierCharter(t, p, onAPIsRepository(keptBuilder, "shadow = true\n")+more)
}

// onAPIsRepository is the table of a Builder named name on api's repository,
// its remote spelled another way, at tier 5, with extra's lines.
func onAPIsRepository(name, extra string) string {
	return strings.NewReplacer(`model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, "account =", extra+"account =").Replace(testutil.CharterBuilder(name, "https://example.invalid/Org/api", "go"))
}

// Through the commands no task is addressed to a Builder kept for shadowing:
// `ticket create` of one, ready and in the backlog, is refused, nothing
// filed; `ticket update --to` of a task in the backlog and of one ready is
// refused, the task as it was; and a note is filed to it. Once the charter
// keeps ops, which two backlog tasks name, for shadowing, `ticket schedule`
// and `ticket update --status ready` refuse them, nothing moved. Each refusal
// names the Builder, says it is kept for shadowing, and says to address the
// task to another Builder of its repository that takes tasks. The service's
// rows are TestATaskIsNeverAddressedToABuilderKeptForShadowing.
func TestTheCommandsNeverAddressATaskToABuilderKeptForShadowing(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	keptCharter(t, p, "")
	before, _, err := command(t, true, "ticket", "list", "--all")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"--backlog"}} {
		if _, _, err := command(t, true, append([]string{"ticket", "create", "--to", keptBuilder, "--title", "t", "--level", "2"}, args...)...); !saysKept(err) {
			t.Errorf("create %v: %v", args, err)
		}
	}
	if after, _, _ := command(t, true, "ticket", "list", "--all"); after != before {
		t.Errorf("a refused create filed something:\n%s", after)
	}
	if note := ticketOut(t, "ticket", "create", "--type", "note", "--to", keptBuilder, "--title", "a note"); note.To != keptBuilder {
		t.Errorf("a note to it: %+v", note)
	}
	for _, args := range [][]string{{"--backlog"}, nil} {
		tk := ticketOut(t, append([]string{"ticket", "create", "--to", "api", "--title", "readdressed", "--level", "2"}, args...)...)
		if _, _, err := command(t, true, "ticket", "update", tk.ID, "--to", keptBuilder); !saysKept(err) {
			t.Errorf("update --to of a task at %s: %v", tk.Status, err)
		}
		if got := ticketOut(t, "ticket", "get", tk.ID); got.To != "api" || got.Version != tk.Version {
			t.Errorf("a refused update --to wrote %+v", got)
		}
	}

	keptCharter(t, p, onAPIsRepository("ops", ""))
	held := ticketOut(t, "ticket", "create", "--to", "ops", "--title", "held", "--level", "2", "--backlog")
	readied := ticketOut(t, "ticket", "create", "--to", "ops", "--title", "readied", "--level", "2", "--backlog")
	keptCharter(t, p, onAPIsRepository("ops", "shadow = true\n"))
	for id, args := range map[string][]string{held.ID: {"ticket", "schedule", held.ID}, readied.ID: {"ticket", "update", readied.ID, "--status", "ready"}} {
		_, _, err := command(t, true, args...)
		if err == nil || !strings.Contains(err.Error(), "ticket "+id+" is addressed to builder ops, which is kept for shadowing") || !strings.Contains(err.Error(), "Address it to another Builder of its repository that takes tasks: `saasy ticket update "+id+" --to <builder>`") {
			t.Errorf("%v: %v", args, err)
		}
		if got := ticketOut(t, "ticket", "get", id); got.Status != StatusBacklog {
			t.Errorf("a refused move wrote %+v", got)
		}
	}
}

// Through the commands the tier rule counts no Builder kept for shadowing:
// with api at tier 2 and only keptBuilder at tier 5 on api's repository, a
// level-5 task of api's is filed ready and scheduled below its tier, warned
// that no Builder of its repository that takes tasks reaches its level,
// naming no Builder; once ops, at tier 5 and not kept, is on the repository,
// a level-5 task of api's is refused, naming ops and not keptBuilder. A task's shadow mark naming keptBuilder is
// taken at create, at `update --shadow`, and at schedule. The lookup's half is
// charter's TestPlaceLeavesABuilderKeptForShadowingOutOfTheTierRule, and the
// claim's run's
// TestATaskIsTakenBelowItsTierWhereOnlyABuilderKeptForShadowingReachesIt.
func TestTheTierRuleCountsNoBuilderKeptForShadowingAndAMarkMayNameOne(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	keptCharter(t, p, "")
	below := "is level 5, and is taken below its tier, on entry builder;code;claudecode;claude-sonnet-5-5;high at tier 2, since no Builder on its repository that takes tasks is at tier 5 or above (the highest there is at 2)"
	out, warned, err := command(t, true, "ticket", "create", "--to", "api", "--title", "five", "--level", "5")
	if err != nil || !strings.Contains(warned, below) || strings.Contains(warned, keptBuilder) || !strings.Contains(out, `"status": "ready"`) {
		t.Errorf("create at ready, only a Builder kept for shadowing at its tier: %v, warned %q\n%s", err, warned, out)
	}
	parked := ticketOut(t, "ticket", "create", "--to", "api", "--title", "parked five", "--level", "5", "--backlog")
	if _, warned, err := command(t, true, "ticket", "schedule", parked.ID); err != nil || !strings.Contains(warned, "ticket "+parked.ID+" "+below) {
		t.Errorf("schedule, only a Builder kept for shadowing at its tier: %v, warned %q", err, warned)
	}

	marked := ticketOut(t, "ticket", "create", "--to", "api", "--title", "marked", "--level", "2", "--shadow", keptBuilder)
	if marked.Shadow != keptBuilder {
		t.Errorf("create --shadow %s: %+v", keptBuilder, marked)
	}
	ticketOut(t, "ticket", "update", marked.ID, "--no-shadow")
	if got := ticketOut(t, "ticket", "update", marked.ID, "--shadow", keptBuilder); got.Shadow != keptBuilder {
		t.Errorf("update --shadow %s: %+v", keptBuilder, got)
	}
	waiting := ticketOut(t, "ticket", "create", "--to", "api", "--title", "marked, waiting", "--level", "2", "--shadow", keptBuilder, "--backlog")
	if _, _, err := command(t, true, "ticket", "schedule", waiting.ID); err != nil {
		t.Errorf("schedule of a task marked to be shadowed by %s: %v", keptBuilder, err)
	}
	if got := ticketOut(t, "ticket", "get", waiting.ID); got.Status != StatusReady || got.Shadow != keptBuilder {
		t.Errorf("the scheduled task marked to be shadowed by %s: %+v", keptBuilder, got)
	}

	keptCharter(t, p, onAPIsRepository("ops", ""))
	_, _, err = command(t, true, "ticket", "create", "--to", "api", "--title", "refused five", "--level", "5")
	if err == nil || !strings.Contains(err.Error(), "which the Builders on its repository that take tasks reach (ops).") || strings.Contains(err.Error(), keptBuilder) {
		t.Errorf("create at ready, ops at its tier: %v", err)
	}
}

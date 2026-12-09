//go:build integration

package ticket

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `ticket create --shadow` takes ops, on api's repository spelled another way,
// and refuses web, on another, nothing filed; `ticket get` shows the mark;
// `update --shadow` sets it, refused for the ticket's own Builder or web,
// `--no-shadow` clears it, the two at once refused; and once the charter moves
// ops to another repository, a task marked so is refused at `schedule` and at
// `update --status ready`, nothing moved. The service's rows are
// TestAShadowIsAnotherBuilderOnItsRepository.
func TestTheShadowsMarkAndVeto(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	ops := func(remote string) string {
		return strings.Replace(testutil.CharterBuilder("ops", remote, "go"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
	}
	tierCharter(t, p, ops("https://example.invalid/Org/api"))
	refusal := "which is not another registered Builder on the repository of its Builder api whose entry takes work:"
	if _, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "t", "--level", "2", "--shadow", "web"); err == nil || !strings.Contains(err.Error(), "the task names web to shadow it, "+refusal) {
		t.Errorf("create --shadow web: %v", err)
	}
	tk := ticketOut(t, "ticket", "create", "--to", "api", "--title", "shadowed", "--level", "2", "--shadow", "ops")
	if tk.Shadow != "ops" {
		t.Errorf("create --shadow ops: %+v", tk)
	}
	if out, _, err := command(t, false, "ticket", "get", tk.ID); err != nil || !strings.Contains(out, "shadow") || !strings.Contains(out, "ops") {
		t.Errorf("get shows no shadow: %q, %v", out, err)
	}
	for _, args := range [][]string{{"--shadow", "api"}, {"--shadow", "web"}, {"--shadow", "ops", "--no-shadow"}} {
		if _, _, err := command(t, true, append([]string{"ticket", "update", tk.ID}, args...)...); err == nil {
			t.Errorf("update %v was taken", args)
		}
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--no-shadow"); got.Shadow != "" {
		t.Errorf("update --no-shadow: %+v", got)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--shadow", "ops"); got.Shadow != "ops" {
		t.Errorf("update --shadow ops: %+v", got)
	}
	parked := ticketOut(t, "ticket", "create", "--to", "api", "--title", "parked", "--level", "2", "--shadow", "ops", "--backlog")
	readied := ticketOut(t, "ticket", "create", "--to", "api", "--title", "readied", "--level", "2", "--shadow", "ops", "--backlog")

	// ops moves to a repository of its own.
	tierCharter(t, p, ops("git@example.invalid:org/ops.git"))
	if _, _, err := command(t, true, "ticket", "schedule", parked.ID); err == nil || !strings.Contains(err.Error(), "ticket "+parked.ID+" names ops to shadow it, "+refusal) {
		t.Errorf("schedule: %v", err)
	}
	if _, _, err := command(t, true, "ticket", "update", readied.ID, "--status", "ready"); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Errorf("update --status ready: %v", err)
	}
	for _, id := range []string{parked.ID, readied.ID} {
		if got := ticketOut(t, "ticket", "get", id); got.Status != StatusBacklog {
			t.Errorf("a refused move wrote %+v", got)
		}
	}
}

//go:build integration

package ticket

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Through the commands, a ticket's --model or --effort makes an entry of its
// Builder's role, kind, and harness, held to the charter's roster at filing,
// at scheduling, and at an update that changes its effort alone, which was
// checked nowhere before the run; a refused change writes nothing.
// Preflight's row is run's test of this name, and the charter's check of
// tables the charter's.
func TestTablesAndOverridesNameEntries(t *testing.T) {
	p, _ := backlogHome(t)
	roster := filepath.Join(p.Charter("p"), "roster.toml")
	held, err := os.ReadFile(roster)
	if err != nil {
		t.Fatal(err)
	}
	turn := func(entries string) {
		t.Helper()
		testutil.CharterCommit(t, p.Charter("p"), map[string]string{"roster.toml": string(held) + entries}, "the roster")
	}
	maxKey := "builder;code;claudecode;claude-sonnet-5-5;max"

	// At filing: an entry the roster does not hold, and an effort the model
	// lacks, each refused, naming it; one it holds taken.
	for args, want := range map[string]string{
		"--effort max":                           "its --model or --effort: its entry " + maxKey + " is not in roster.toml; the nearest listed in the roster is",
		"--model claude-opus-4-6 --effort xhigh": `effort "xhigh" is not one claude-opus-4-6 takes`,
		"--model sonnet":                         `model "sonnet" is an alias claudecode documents`,
		"--model claude-opus-6 --effort high":    "its entry builder;code;claudecode;claude-opus-6;high is not in roster.toml",
	} {
		if _, _, err := command(t, true, append([]string{"ticket", "create", "--to", "api", "--title", "an override"}, strings.Fields(args)...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("filed with %s: %v; want %q", args, err, want)
		}
	}
	turn(testutil.RosterEntry(maxKey))
	parked := ticketOut(t, "ticket", "create", "--to", "api", "--title", "parked", "--backlog", "--effort", "max", "--level", "2")
	if parked.Effort != "max" {
		t.Fatalf("filed with an entry the roster holds: %+v", parked)
	}

	// At scheduling: the entry turned off since the filing.
	turn(strings.Replace(testutil.RosterEntry(maxKey), "active = true", "active = false", 1))
	if _, _, err := command(t, true, "ticket", "schedule", parked.ID); err == nil || !strings.Contains(err.Error(), "its entry "+maxKey+" is inactive in roster.toml") {
		t.Errorf("scheduled with an inactive entry: %v", err)
	}
	store := Store{Dir: p.Records("p")}
	if got, err := store.ReadTicket(parked.ID); err != nil || got.Status != StatusBacklog {
		t.Errorf("the refused schedule wrote the ticket: %+v, %v", got, err)
	}

	// At an update of its effort alone, and of its model to one whose entry
	// is retired.
	turn(testutil.RosterEntry(maxKey) + strings.Replace(testutil.RosterEntry("builder;code;claudecode;claude-opus-5-5;max"), "tier = 5", "tier = 0", 1))
	if _, _, err := command(t, true, "ticket", "update", parked.ID, "--effort", "low"); err == nil || !strings.Contains(err.Error(), "its entry builder;code;claudecode;claude-sonnet-5-5;low is not in roster.toml") {
		t.Errorf("an update of its effort alone: %v", err)
	}
	if _, _, err := command(t, true, "ticket", "update", parked.ID, "--model", "claude-opus-5-5"); err == nil || !strings.Contains(err.Error(), "its entry builder;code;claudecode;claude-opus-5-5;max is retired in roster.toml (tier 0)") {
		t.Errorf("an update to a retired entry: %v", err)
	}
	if got, err := store.ReadTicket(parked.ID); err != nil || got.Effort != "max" || got.Model != "" {
		t.Errorf("a refused update wrote the ticket: %+v, %v", got, err)
	}
	if got := ticketOut(t, "ticket", "update", parked.ID, "--effort", "high"); got.Effort != "high" {
		t.Errorf("an update to the Builder's own entry: %+v", got)
	}
	if _, _, err := command(t, true, "ticket", "schedule", parked.ID); err != nil {
		t.Errorf("scheduled with its entry: %v", err)
	}
	if got, err := store.ReadTicket(parked.ID); err != nil || got.Status != StatusReady {
		t.Errorf("the scheduled ticket: %+v, %v", got, err)
	}
}

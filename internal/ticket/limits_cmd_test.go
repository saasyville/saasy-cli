//go:build integration

package ticket

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// Limits are set by a person, on the command line, and shown with the ticket.
func TestTicketLimitsOnTheCommandLine(t *testing.T) {
	charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	run := func(args ...string) (string, error) {
		out, _, err := command(t, true, args...)
		return out, err
	}
	out, err := run("ticket", "create", "--to", "api", "--title", "the first build", "--limit", "max_diff_lines=6000", "--limit", "timeout=2h", "--level", "2")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	var created Entry
	if err := json.Unmarshal([]byte(out), &created); err != nil || created.Ticket.Limits == nil {
		t.Fatalf("created ticket: %s, %v", out, err)
	}
	if got := *created.Ticket.Limits; got != (config.Limits{MaxDiffLines: 6000, Timeout: config.Duration(2 * time.Hour)}) {
		t.Errorf("limits = %+v", got)
	}
	id := created.Ticket.ID

	// Another key is laid over the ones that are there.
	out, err = run("ticket", "update", id, "--limit", "max_turns=400")
	var updated Entry
	if err != nil || json.Unmarshal([]byte(out), &updated) != nil || updated.Ticket.Limits.MaxTurns != 400 || updated.Ticket.Limits.MaxDiffLines != 6000 {
		t.Errorf("update: %s, %v", out, err)
	}
	for name, limit := range map[string]string{
		"a key that is no limit": "max_lines=10", "no value": "max_turns", "a zero": "max_turns=0",
		"a time with no unit": "timeout=90", "a budget under a cent": "max_budget_usd=0.001", "a budget of infinity": "max_budget_usd=inf",
	} {
		if _, err := run("ticket", "update", id, "--limit", limit); err == nil {
			t.Errorf("%s (%s) must be refused", name, limit)
		}
	}
	out, err = run("ticket", "update", id, "--clear-limits")
	var cleared Entry
	if err != nil || json.Unmarshal([]byte(out), &cleared) != nil || cleared.Ticket.Limits != nil {
		t.Errorf("clearing the limits: %s, %v", out, err)
	}
	if _, err := run("ticket", "note", "--to", "api", "--title", "a note", "--limit", "max_turns=5"); err == nil {
		t.Error("a note takes no limits")
	}
}

// The longest wait for a CI lane is a limit a person sets on a ticket, at its
// create and at an update.
func TestTheWaitForACILaneIsSetOnTheCommandLine(t *testing.T) {
	charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	var made, updated Entry
	out, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "one that waits", "--limit", "ci_wait_timeout=3h", "--level", "2")
	if err != nil || json.Unmarshal([]byte(out), &made) != nil || *made.Ticket.Limits != (config.Limits{CIWaitTimeout: config.Duration(3 * time.Hour)}) {
		t.Fatalf("create: %s, %v", out, err)
	}
	out, _, err = command(t, true, "ticket", "update", made.Ticket.ID, "--limit", "ci_wait_timeout=90m")
	if err != nil || json.Unmarshal([]byte(out), &updated) != nil || updated.Ticket.Limits.CIWaitTimeout != config.Duration(90*time.Minute) {
		t.Errorf("update: %s, %v", out, err)
	}
}

// A person says on the command line that a task's tests are for code that
// exists, at create or by update, and takes it back; a note takes no such
// word, and the two flags together are refused.
func TestAPersonSetsTestsForExistingCodeOnTheCommandLine(t *testing.T) {
	charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	run := func(args ...string) (*Ticket, error) {
		out, _, err := command(t, true, args...)
		if err != nil {
			return nil, err
		}
		var e Entry
		if err := json.Unmarshal([]byte(out), &e); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		return e.Ticket, nil
	}
	created, err := run("ticket", "create", "--to", "api", "--title", "tests for the old parser", "--tests-for-existing-code", "--level", "2")
	if err != nil || !created.TestsForExistingCode {
		t.Fatalf("create: %+v, %v", created, err)
	}
	if got, err := run("ticket", "update", created.ID, "--no-tests-for-existing-code"); err != nil || got.TestsForExistingCode {
		t.Errorf("taken back: %+v, %v", got, err)
	}
	if got, err := run("ticket", "update", created.ID, "--tests-for-existing-code"); err != nil || !got.TestsForExistingCode {
		t.Errorf("said by update: %+v, %v", got, err)
	}
	if _, err := run("ticket", "update", created.ID, "--tests-for-existing-code", "--no-tests-for-existing-code"); err == nil || !strings.Contains(err.Error(), "opposite") {
		t.Errorf("both flags: %v", err)
	}
	if plain, err := run("ticket", "create", "--to", "api", "--title", "a plain task", "--level", "2"); err != nil || plain.TestsForExistingCode {
		t.Errorf("a task filed without the flag: %+v, %v", plain, err)
	}
	if _, err := run("ticket", "create", "--type", "note", "--to", "api", "--title", "a note", "--tests-for-existing-code"); err == nil {
		t.Error("a note takes no tests_for_existing_code")
	}
}

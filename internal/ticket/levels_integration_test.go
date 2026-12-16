//go:build integration

package ticket

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// tierCharter commits a charter of api, on org/api, at tier 2, and web, on
// org/web, at tier 5, with each of more's tables after them; every other
// entry at tier 5.
func tierCharter(t *testing.T, p config.Paths, more string) {
	t.Helper()
	api := strings.Replace(testutil.CharterBuilder("api", "git@example.invalid:org/api.git", "go"), `model = "claude-fable-5-1"`, `model = "claude-sonnet-5-5"`, 1)
	web := strings.Replace(testutil.CharterBuilder("web", "git@example.invalid:org/web.git", "go"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
	text, roster := testutil.Completed(testutil.CharterHead("tw") + api + web + more)
	low := testutil.RosterEntry("builder;code;claudecode;claude-sonnet-5-5;high")
	roster = strings.Replace(roster, low, strings.Replace(low, "tier = 5", "tier = 2", 1), 1)
	testutil.CharterCommit(t, p.Charter("p"), map[string]string{"charter.toml": text, "roster.toml": roster}, "the tiers")
}

// The tier rule counts the ticket's repository alone. A level-5 task of api's,
// a tier-5 Builder only on another repository, is taken below its tier at
// `ticket create` and at `update --status ready`, warned so, the warning
// naming no Builder of the other; at its tier the line is said. Once a tier-5
// Builder is on api's repository, its remote spelled another way, a level-5
// task of api's filed ready is refused, nothing filed, naming that Builder and
// none of the other repository's; filed in the backlog, `update --status
// ready` is refused the same, and taken once it is addressed to that Builder,
// the line said. The rule's words are TestPreflightsLevelAndTierRule, this
// package's unit test and run's for preflight.
func TestTheTierRuleCountsTheTicketsRepository(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	tierCharter(t, p, "")
	below := "is level 5, and is taken below its tier, on entry builder;code;claudecode;claude-sonnet-5-5;high at tier 2, since no Builder on its repository that takes tasks is at tier 5 or above (the highest there is at 2)"
	out, warned, err := command(t, true, "ticket", "create", "--to", "api", "--title", "five", "--level", "5")
	if err != nil || !strings.Contains(warned, "ticket ") || !strings.Contains(warned, below) || strings.Contains(warned, "web") || !strings.Contains(out, `"status": "ready"`) {
		t.Errorf("create at ready below its tier: %v, warned %q\n%s", err, warned, out)
	}
	if _, said, err := command(t, true, "ticket", "create", "--to", "api", "--title", "two", "--level", "2"); err != nil || !strings.Contains(said, "is level 2, on entry builder;code;claudecode;claude-sonnet-5-5;high at tier 2") {
		t.Errorf("create at ready at its tier: %v, said %q", err, said)
	}
	parked := ticketOut(t, "ticket", "create", "--to", "api", "--title", "parked five", "--level", "5", "--backlog")
	if _, warned, err := command(t, true, "ticket", "update", parked.ID, "--status", "ready"); err != nil || !strings.Contains(warned, "ticket "+parked.ID+" "+below) || strings.Contains(warned, "web") {
		t.Errorf("update --status ready below its tier: %v, warned %q", err, warned)
	}

	// ops, at tier 5, on api's repository spelled another way.
	tierCharter(t, p, strings.Replace(testutil.CharterBuilder("ops", "https://example.invalid/Org/api", "go"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1))
	before, _, err := command(t, true, "ticket", "list")
	if err != nil {
		t.Fatal(err)
	}
	reach := "a level-5 ticket goes to an entry of tier 5 or above, which the Builders on its repository that take tasks reach (ops)"
	if _, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "refused five", "--level", "5"); err == nil || !strings.Contains(err.Error(), "the task is level 5") || !strings.Contains(err.Error(), reach) || !strings.Contains(err.Error(), "Nothing was filed") || strings.Contains(err.Error(), "web") {
		t.Errorf("create at ready above its tier: %v", err)
	}
	if after, _, _ := command(t, true, "ticket", "list"); after != before {
		t.Errorf("a refused create filed something:\n%s", after)
	}
	held := ticketOut(t, "ticket", "create", "--to", "api", "--title", "held five", "--level", "5", "--backlog")
	if _, _, err := command(t, true, "ticket", "update", held.ID, "--status", "ready"); err == nil || !strings.Contains(err.Error(), "ticket "+held.ID+" is level 5") || !strings.Contains(err.Error(), reach) || strings.Contains(err.Error(), "web") {
		t.Errorf("update --status ready above its tier: %v", err)
	}
	if got := ticketOut(t, "ticket", "get", held.ID); got.Status != StatusBacklog {
		t.Errorf("a refused move wrote %+v", got)
	}
	if _, said, err := command(t, true, "ticket", "update", held.ID, "--status", "ready", "--to", "ops"); err != nil || !strings.Contains(said, "ticket "+held.ID+" is level 5, on entry builder;code;claudecode;claude-opus-5-5;high at tier 5") {
		t.Errorf("update --status ready to a Builder at its tier: %v, said %q", err, said)
	}
}

// The level a task is filed with and the tags its run carries, the
// ticket's half: `ticket create` of a task without --level, or with one
// outside 1 to 5, is refused, and a note takes none; --tag is written as its
// word, and update's replaces the ticket's; a task with no level, as the
// bridge files one, is refused at `schedule` and at `update --status ready`,
// each naming `saasy ticket update <id> --level <n>`, and taken once it has
// one; allow_below_tier is taken from a person's command, and is a person's
// own field, which the take refuses from the Architect's clone and puts back
// with the command a session can run; and a version 2 ticket and run record
// are read as the current version, version 3's fields absent, a version 2
// file holding one refused by its schema. Preflight's refusal and the tags on
// a run's record are run's test of this name.
func TestATaskNeedsALevelAndItsRunCarriesItsTags(t *testing.T) {
	charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	for args, want := range map[string]string{
		"":                        "a task is filed with its level, --level 1 to 5",
		"--level 0":               "--level 0: a level is 1 to 5",
		"--level 6":               "--level 6: a level is 1 to 5",
		"--type note --level 2":   "--level, --tag, and --allow-below-tier are a task's; a note is not run",
		"--type note --tag go":    "are a task's; a note is not run",
		"--level 2 --tag kotlinx": `tag "kotlinx" is neither saasy's`,
	} {
		if _, _, err := command(t, true, append([]string{"ticket", "create", "--to", "api", "--title", "t"}, strings.Fields(args)...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("create %s: %v; want %q", args, err, want)
		}
	}
	tk := ticketOut(t, "ticket", "create", "--to", "api", "--title", "tagged", "--level", "3", "--tag", "golang", "--tag", "cli")
	if tk.Level != 3 || !slices.Equal(tk.Tags, []string{"go", "cli"}) {
		t.Errorf("a task filed with its level and tags: %+v", tk)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--tag", "testing"); !slices.Equal(got.Tags, []string{"test"}) {
		t.Errorf("update --tag replaces the tags, each as its word: %q", got.Tags)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--clear-tags", "--level", "4"); len(got.Tags) != 0 || got.Level != 4 {
		t.Errorf("update --clear-tags --level 4: %+v", got)
	}
	if out, _, err := command(t, false, "ticket", "get", tk.ID); err != nil || !strings.Contains(out, "level") || !strings.Contains(out, "4") {
		t.Errorf("get shows the level: %q, %v", out, err)
	}

	// A task with no level, as the bridge's ticket_create files one.
	svc, err := OpenService(t.Context(), &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, "p")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	bare, err := svc.Create(t.Context(), Ticket{To: "api", Title: "filed with no level", Status: StatusBacklog})
	svc.Index.Close()
	if err != nil {
		t.Fatal(err)
	}
	named := "`saasy ticket update " + bare.ID + " --level <n>` sets it"
	for _, args := range [][]string{{"ticket", "schedule", bare.ID}, {"ticket", "update", bare.ID, "--status", "ready"}} {
		if _, _, err := command(t, true, args...); err == nil || !strings.Contains(err.Error(), "ticket "+bare.ID+" has no level") || !strings.Contains(err.Error(), named) {
			t.Errorf("%v of a task with no level: %v", args, err)
		}
	}
	ticketOut(t, "ticket", "update", bare.ID, "--level", "2")
	if _, said, err := command(t, true, "ticket", "schedule", bare.ID); err != nil || said != "ticket "+bare.ID+" is level 2, on entry builder;code;claudecode;claude-sonnet-5-5;high at tier 5\n" {
		t.Errorf("scheduled once it has a level, saying how the tier rule went: %v, said %q", err, said)
	}

	// allow_below_tier: a person's command sets and clears it; the take holds
	// the Architect's clone to main's, naming the command that puts it back.
	if got := ticketOut(t, "ticket", "update", tk.ID, "--allow-below-tier"); !got.AllowBelowTier {
		t.Errorf("a person's --allow-below-tier: %+v", got)
	}
	was := *tk
	now := *tk
	now.AllowBelowTier = true
	if field, why := personsWords(&was, &now); field != "allow_below_tier" || !strings.Contains(why, "whether a Builder whose entry's tier is below the task's level may take it") || !strings.Contains(why, "never from the Architect's clone") {
		t.Errorf("the take of allow_below_tier from the clone: %q, %q", field, why)
	}
	if got := putBack(tk.ID, "allow_below_tier", &was); got != "saasy ticket update "+tk.ID+" --no-allow-below-tier" {
		t.Errorf("the way back: %q", got)
	}
	if !slices.Contains(personsOwn, "allow_below_tier") || slices.Contains(replayed, "allow_below_tier") {
		t.Errorf("allow_below_tier is a person's own field, never replayed: %v", personsOwn)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--no-allow-below-tier"); got.AllowBelowTier {
		t.Errorf("--no-allow-below-tier: %+v", got)
	}

	// A version 2 ticket and run record, read as version 3; version 2's
	// ticket held acceptance.
	old := *bare
	old.Acceptance = []string{}
	raw, err := Encode(&old)
	if err != nil {
		t.Fatal(err)
	}
	// Written at the version this binary writes, SchemaVersion.
	written := []byte(fmt.Sprintf(`"schema_version": %d`, SchemaVersion))
	v2 := bytes.Replace(raw, written, []byte(`"schema_version": 2`), 1)
	if got, err := ValidateTicketJSON(v2); err != nil || got.SchemaVersion != SchemaVersion || got.Level != 0 || got.ID != bare.ID {
		t.Errorf("a version 2 ticket: %+v, %v", got, err)
	}
	if _, err := ValidateTicketJSON(bytes.Replace(v2, []byte(`"title"`), []byte(`"level": 2, "title"`), 1)); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("a version 2 ticket holding a level: %v", err)
	}
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12", SchemaVersion: SchemaVersion, Ticket: bare.ID, Project: "p", RunEntry: claude, Attempt: AttemptFirst, Machine: "host-a", BuilderPart: BuilderPart{Builder: "api"}}
	rec.Normalize()
	if raw, err = Encode(rec); err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateRunJSON(bytes.Replace(raw, written, []byte(`"schema_version": 2`), 1)); err != nil || got.SchemaVersion != SchemaVersion || got.Level != 0 || got.Tier != 0 || len(got.Tags) != 0 || got.PRLevel != 0 {
		t.Errorf("a version 2 run record: %+v, %v", got, err)
	}
}

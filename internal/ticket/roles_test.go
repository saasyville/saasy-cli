package ticket

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// No note is addressed to saasy, the name the run command writes under, which
// no session reads: it is refused, naming whom a note may go to, and nothing
// is written.
func TestANoteToSaasyIsRefused(t *testing.T) {
	svc := newTestService(t, "p")
	_, err := svc.Create(t.Context(), Ticket{Type: TypeNote, To: config.ActorSaasy, Title: "a note to saasy"})
	if err == nil || !strings.Contains(err.Error(), `a note cannot be addressed to "saasy": it is the name the run command writes under, and nothing reads notes sent to it; address it to architect or chief or to a registered builder (b, c)`) {
		t.Errorf("a note to saasy: %v", err)
	}
	if tickets, _, _, err := svc.Store.Scan(); err != nil || len(tickets) != 0 {
		t.Errorf("the refusal wrote %d tickets: %v", len(tickets), err)
	}
}

// The Chief's fields are five, and each one's flag says it is a person's
// field, never the bridge's nor the Architect's session's, on create and on
// update, its flag that takes it back among them; approved, which no flag
// sets, is approve's, whose help says an approval is a person's and is refused
// wherever the session's marker is set. The help is read with its whitespace
// joined, since its lines wrap.
func TestTheChiefsFieldsAreFiveAndEachOnesFlagSaysItIsAPersons(t *testing.T) {
	want := []string{"tests_for_existing_code", "test_allowance", "allow_below_tier", "approved", "contract_allowance"}
	if len(personsOwn) != 5 || !slices.Equal(personsOwn, want) {
		t.Errorf("the Chief's fields are %q, want the five %q", personsOwn, want)
	}
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{Stdout: io.Discard, Stderr: io.Discard})
	const persons = "A person's field, never the bridge's nor the Architect's session's"
	flags := map[string]map[string][]string{
		"tests_for_existing_code": {"create": {"tests-for-existing-code"}, "update": {"tests-for-existing-code", "no-tests-for-existing-code"}},
		"test_allowance":          {"update": {"test-allowance", "clear-test-allowance"}},
		"allow_below_tier":        {"create": {"allow-below-tier"}, "update": {"allow-below-tier", "no-allow-below-tier"}},
		"contract_allowance":      {"update": {"contract-allowance", "clear-contract-allowance"}},
	}
	for _, field := range personsOwn {
		if field == "approved" {
			continue
		}
		byCommand, ok := flags[field]
		if !ok {
			t.Errorf("the Chief's field %s has no flag here", field)
		}
		for name, names := range byCommand {
			cmd, _, err := root.Find([]string{"ticket", name})
			if err != nil {
				t.Fatal(err)
			}
			for _, flag := range names {
				if f := cmd.Flags().Lookup(flag); f == nil || !strings.Contains(f.Usage, persons) {
					t.Errorf("ticket %s --%s, of %s, does not say %q: %+v", name, flag, field, persons, f)
				}
			}
		}
	}
	approve, _, err := root.Find([]string{"ticket", "approve"})
	if err != nil {
		t.Fatal(err)
	}
	help := strings.Join(strings.Fields(approve.Long), " ")
	for _, words := range []string{
		"The ticket's approved is set to its round",
		"and from the Architect's session: an approval is a person's, from a terminal on the machine's records.",
		"It is refused wherever " + config.EnvSession + " is set to any value but the empty one, before the records are opened.",
	} {
		if !strings.Contains(help, words) {
			t.Errorf("approve's help does not say %q:\n%s", words, approve.Long)
		}
	}
}

// A failed gate check is the work's, the Chief's, or the machine's to mend,
// and no other's: each of the three is taken on a failed check of a record,
// another word is refused, and so is any on a passed check. The Chief's is
// chief, the Chief's own name; which checks the gate marks it on, a limit, an
// allowance, the charter, or the base branch, are gate's
// TestEachFailedCheckSaysWhoCanMendIt and its rows of the protected tests and
// the contract.
func TestAGateChecksMendIsTheWorksTheChiefsOrTheMachines(t *testing.T) {
	if !slices.Equal(mends, []string{"work", "chief", "machine"}) || MendWork != "work" || MendChief != "chief" || config.RoleChief != "chief" || MendMachine != "machine" {
		t.Errorf("the mends are %q", mends)
	}
	rec := tallyRun("000000000d03", "ex-1234567", 0, 5, "", 1, func(r *RunRecord) {
		r.Status, r.Failure = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}
		r.Gate = []GateResult{{Check: "lint", Mend: "{mend}"}}
	})
	raw, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	with := func(mend string, passed bool) []byte {
		out := bytes.Replace(raw, []byte(`"mend": "{mend}"`), []byte(`"mend": "`+mend+`"`), 1)
		if passed {
			out = bytes.Replace(out, []byte(`"passed": false`), []byte(`"passed": true`), 1)
		}
		return out
	}
	for _, mend := range []string{MendWork, MendChief, MendMachine} {
		if r, err := ValidateRunJSON(with(mend, false)); err != nil || r.Gate[0].Mend != mend {
			t.Errorf("a failed check the %s's to mend: %+v, %v", mend, r, err)
		}
		if _, err := ValidateRunJSON(with(mend, true)); err == nil || !strings.Contains(err.Error(), "only a failed check names who can mend it, one of work, chief, machine") {
			t.Errorf("a passed check naming the %s: %v", mend, err)
		}
	}
	// Another word is refused by the record's schema as it is read, and by its
	// own check as it is written.
	for _, other := range []string{"builder", "architect", "inspector", "saasy", "Work"} {
		if _, err := ValidateRunJSON(with(other, false)); err == nil {
			t.Errorf("a failed check naming %s to mend it was read", other)
		}
		written := *rec
		written.Gate = []GateResult{{Check: "lint", Mend: other}}
		if err := written.Validate(); err == nil || !strings.Contains(err.Error(), "only a failed check names who can mend it, one of work, chief, machine") {
			t.Errorf("a failed check naming %s to mend it: %v", other, err)
		}
	}
}

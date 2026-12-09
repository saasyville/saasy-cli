//go:build integration

package ticket

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// `saasy ticket update` sets a task's contract_allowance path by path with
// --contract-allowance, repeatable and added to what it names, and clears it
// with --clear-contract-allowance, before any path given with it; `ticket get`
// shows it, and its JSON holds no key where it names none. A note takes none.
func TestAPersonsCommandSetsAndClearsAContractAllowance(t *testing.T) {
	charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	tk := ticketOut(t, "ticket", "create", "--to", "api", "--title", "a schema's new field", "--level", "3")
	got := ticketOut(t, "ticket", "update", tk.ID, "--contract-allowance", "schema/a.json", "--contract-allowance", "./schema/b.json")
	if !slices.Equal(got.ContractAllowance, []string{"schema/a.json", "./schema/b.json"}) {
		t.Errorf("--contract-allowance twice: %q", got.ContractAllowance)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--contract-allowance", "schema/c.json"); !slices.Equal(got.ContractAllowance, []string{"schema/a.json", "./schema/b.json", "schema/c.json"}) {
		t.Errorf("a path added: %q", got.ContractAllowance)
	}
	if out, _, err := command(t, false, "ticket", "get", tk.ID); err != nil || !strings.Contains(out, "contract") || !strings.Contains(out, "schema/a.json, ./schema/b.json, schema/c.json") {
		t.Errorf("get shows the allowance: %v\n%s", err, out)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--clear-contract-allowance", "--contract-allowance", "schema/d.json"); !slices.Equal(got.ContractAllowance, []string{"schema/d.json"}) {
		t.Errorf("cleared, then a path given: %q", got.ContractAllowance)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--clear-contract-allowance"); got.ContractAllowance != nil {
		t.Errorf("cleared: %q", got.ContractAllowance)
	}
	if out, _, err := command(t, true, "ticket", "get", tk.ID); err != nil || strings.Contains(out, "contract_allowance") {
		t.Errorf("a ticket with none holds no key: %v\n%s", err, out)
	}
	note := ticketOut(t, "ticket", "create", "--type", "note", "--to", "chief", "--title", "a note")
	if _, _, err := command(t, true, "ticket", "update", note.ID, "--contract-allowance", "schema/a.json"); err == nil || !strings.Contains(err.Error(), "is a note; contract_allowance names the contract files a run may change, and only a task is run") {
		t.Errorf("a note's contract allowance: %v", err)
	}
}

// From the Architect's clone the take refuses a contract_allowance set,
// changed, or taken away, on a ticket main holds and on one it lacks, as it
// refuses a person's other fields: the field and what it decides named, and
// the session's command that puts it back, after which the branch is taken
// whole and the records hold the field as main had it.
func TestTheTakeRefusesAContractAllowanceFromTheClone(t *testing.T) {
	t.Parallel()
	const added = "ex-1111111"
	allowed := func(paths ...string) func(*Ticket) { return func(x *Ticket) { x.ContractAllowance = paths } }
	for _, c := range []struct {
		name, want, wayOut string
		person, lacks      bool
		change, putBack    func(*Ticket)
		kept               []string
	}{
		{"set on a ticket main holds", `which sets the ticket's contract_allowance to ["schema/a.json"], and contract_allowance says which contract files a run may add, change, or remove`, "--clear-contract-allowance`", false, false, allowed("schema/a.json"), allowed(), nil},
		{"changed where a person set it", `which changes the ticket's contract_allowance from ["schema/old.json"] to ["schema/old.json","schema/a.json"]`, "--clear-contract-allowance --contract-allowance schema/old.json`", true, false, allowed("schema/old.json", "schema/a.json"), allowed("schema/old.json"), []string{"schema/old.json"}},
		{"taken away where a person set it", `which takes the ticket's contract_allowance ["schema/old.json"] away`, "--clear-contract-allowance --contract-allowance schema/old.json`", true, false, allowed(), allowed("schema/old.json"), []string{"schema/old.json"}},
		{"on a ticket main lacks", `which sets the ticket's contract_allowance to ["schema/a.json"]`, "--clear-contract-allowance`", false, true, allowed("schema/a.json"), allowed(), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newHoldWorld(t)
			ctx := t.Context()
			if c.person {
				// The Chief's own command on the machine's records, which no
				// take judges.
				if _, err := w.daemon.Update(ctx, w.ran.ID, "update", allowance(c.putBack)); err != nil {
					t.Fatal(err)
				}
				refresh(t, w.session)
			}
			id, file := w.ran.ID, edited(t, w.session.Store.Dir, w.ran.ID, c.change)
			if c.lacks {
				id, file = added, newTicketJSON(t, added, c.change)
			}
			commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + id + ".json": file}, "by hand")
			w.refusesWith(t, c.want, "`saasy ticket update "+id+" "+c.wayOut+" in the Architect's session puts", head(t, w.daemon.Store.Dir))
			var refused *TakeRefusedError
			if _, err := w.daemon.TakeFrom(ctx, w.session.Store.Dir); !errors.As(err, &refused) || refused.Person != "contract_allowance" {
				t.Errorf("the refusal names the field: %v", err)
			}
			refresh(t, w.session)
			if _, err := w.session.Update(ctx, id, "update", allowance(c.putBack)); err != nil {
				t.Fatal(err)
			}
			w.takes(t)
			if got, err := w.daemon.Store.ReadTicket(id); err != nil || !slices.Equal(got.ContractAllowance, c.kept) {
				t.Errorf("the records after the way out's take: %+v, %v", got, err)
			}
		})
	}
}

// allowance is fn as a ticket update's change.
func allowance(fn func(*Ticket)) func(*Ticket) error {
	return func(x *Ticket) error { fn(x); return nil }
}

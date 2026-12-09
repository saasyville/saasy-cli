package ticket

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// contract_allowance is a task's alone, each path not empty, and absent when
// it names none: a version 6 ticket written without it reads as before, one
// that holds it reads it, and the schema refuses it as anything but a list of
// paths.
func TestAContractAllowanceIsATasksOwnAndAbsentWhenNone(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "a task"})
	note := mustCreate(t, svc, Ticket{Title: "a note", Type: TypeNote, To: "chief"})

	note.ContractAllowance = []string{"schema/a.json"}
	if err := note.Validate(); err == nil || !strings.Contains(err.Error(), "contract_allowance names the contract files a run may change, and only a task is run; a note has none") {
		t.Errorf("a note's contract allowance: %v", err)
	}
	task := *tk
	task.ContractAllowance = []string{"schema/a.json", " "}
	if err := task.Validate(); err == nil || !strings.Contains(err.Error(), "contract_allowance holds an empty path") {
		t.Errorf("an empty path: %v", err)
	}
	task.ContractAllowance = []string{}
	task.Normalize()
	raw, err := Encode(&task)
	if err != nil || task.ContractAllowance != nil || bytes.Contains(raw, []byte("contract_allowance")) {
		t.Errorf("an empty allowance is none, and absent: %v\n%s", err, raw)
	}
	if got, err := ValidateTicketJSON(raw); err != nil || got.ContractAllowance != nil || got.ID != tk.ID {
		t.Errorf("a version 6 ticket without it: %+v, %v", got, err)
	}

	task.ContractAllowance = []string{"schema/a.json", "api/openapi.json"}
	raw, err = Encode(&task)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateTicketJSON(raw); err != nil || !slices.Equal(got.ContractAllowance, task.ContractAllowance) {
		t.Errorf("a version 6 ticket with it: %+v, %v", got, err)
	}
	for _, bad := range []any{"schema/a.json", []any{""}, []any{1}} {
		var fields map[string]any
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		fields["contract_allowance"] = bad
		written, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateTicketJSON(written); err == nil || !strings.Contains(err.Error(), "schema") || !strings.Contains(err.Error(), "contract_allowance") {
			t.Errorf("contract_allowance %v: %v", bad, err)
		}
	}
}

// contract_allowance is a person's field: never replayed, held by the take to
// main's version, which says what the field decides and puts it back with the
// session's own command, each path printed as main holds it; and warned of in
// the Architect's session where a command leaves it otherwise than origin
// holds it, never from a terminal.
func TestAContractAllowanceIsAPersonsField(t *testing.T) {
	t.Parallel()
	if !slices.Contains(personsOwn, "contract_allowance") || slices.Contains(replayed, "contract_allowance") {
		t.Errorf("contract_allowance is a person's own field, never replayed: %v, %v", personsOwn, replayed)
	}
	was := &Ticket{ID: "ex-0000001", ContractAllowance: []string{"schema/a.json", "schema/b c.json"}}
	for _, c := range []struct {
		now  []string
		want string
	}{
		{[]string{"schema/a.json"}, `which changes the ticket's contract_allowance from ["schema/a.json","schema/b c.json"] to ["schema/a.json"]`},
		{nil, `which takes the ticket's contract_allowance ["schema/a.json","schema/b c.json"] away`},
	} {
		field, why := personsWords(was, &Ticket{ID: was.ID, ContractAllowance: c.now})
		if field != "contract_allowance" || !strings.HasPrefix(why, c.want) || !strings.Contains(why, "contract_allowance says which contract files a run may add, change, or remove: a person's word") || !strings.Contains(why, "never from the Architect's clone") {
			t.Errorf("%v: %q, %q", c.now, field, why)
		}
	}
	if field, why := personsWords(nil, &Ticket{ID: was.ID, ContractAllowance: []string{"x.json"}}); field != "contract_allowance" || !strings.HasPrefix(why, `which sets the ticket's contract_allowance to ["x.json"]`) {
		t.Errorf("on a ticket main lacks: %q, %q", field, why)
	}
	if field, _ := personsWords(was, was); field != "" {
		t.Errorf("an allowance as main holds it is no change: %q", field)
	}
	if got := putBack(was.ID, "contract_allowance", was); got != "saasy ticket update ex-0000001 --clear-contract-allowance --contract-allowance schema/a.json --contract-allowance 'schema/b c.json'" {
		t.Errorf("the way back: %q", got)
	}
	if got := putBack(was.ID, "contract_allowance", nil); got != "saasy ticket update ex-0000001 --clear-contract-allowance" {
		t.Errorf("the way back where main lacks the ticket: %q", got)
	}

	svc := newTestService(t, "p")
	var warned []string
	svc.Warn = func(msg string) { warned = append(warned, msg) }
	tk := mustCreate(t, svc, Ticket{Title: "the records' ticket", ContractAllowance: []string{"schema/a.json"}})
	svc.fetched = func(_ context.Context, id string) (*Ticket, error) { return tk, nil }
	for _, c := range []struct {
		now  []string
		warn bool
	}{{[]string{"schema/a.json"}, false}, {[]string{"schema/a.json", "schema/b.json"}, true}, {nil, true}} {
		now := *tk
		now.ContractAllowance = c.now
		warned, svc.Architect = nil, true
		svc.warnPersons(t.Context(), &now, fieldContract)
		if want := fmt.Sprintf("contract_allowance is a person's field, and ticket %s now holds it otherwise", tk.ID); c.warn != (len(warned) == 1 && strings.HasPrefix(warned[0], want)) || len(warned) > 1 {
			t.Errorf("%v in the Architect's session: warned %q", c.now, warned)
		}
		warned, svc.Architect = nil, false
		if svc.warnPersons(t.Context(), &now, fieldContract); len(warned) != 0 {
			t.Errorf("%v from a terminal: warned %q", c.now, warned)
		}
	}
}

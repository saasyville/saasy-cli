package ticket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// fieldsWarned are the person's fields the warnings name, in their order.
func fieldsWarned(warned []string) []string {
	var fields []string
	for _, w := range warned {
		for _, f := range []string{"tests_for_existing_code", "test_allowance"} {
			if strings.HasPrefix(w, f+" is a person's field, and ticket ") {
				fields = append(fields, f)
			}
		}
	}
	return fields
}

// In the Architect's session each form that sets, changes, or takes away a
// person's field warns of each field where the ticket it leaves differs from
// the ticket as the clone last fetched it from origin, a ticket origin lacks
// read as holding neither, and is silent where it is the same, the take's
// put-back among them: create with --tests-for-existing-code, update with
// --tests-for-existing-code, --no-tests-for-existing-code, --test-allowance,
// or --clear-test-allowance, each as the ticket the command leaves, and an
// import of a record carrying either. The warning says once what the take
// does. A terminal's command warns of nothing.
func TestASessionsCommandWarnsWhereAPersonsFieldDiffersFromOrigin(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	var warned []string
	svc.Warn = func(msg string) { warned = append(warned, msg) }
	tk := mustCreate(t, svc, Ticket{Title: "the records' ticket", TestsForExistingCode: true, TestAllowance: []string{"old_test.go"}})
	origin := map[string]*Ticket{tk.ID: tk}
	svc.fetched = func(_ context.Context, id string) (*Ticket, error) { return origin[id], nil }
	set := func(change func(*Ticket)) *Ticket {
		x := *tk
		x.TestAllowance = slices.Clone(tk.TestAllowance)
		change(&x)
		return &x
	}
	existing, allowance := []string{fieldExisting}, []string{fieldAllowance}
	both := []string{fieldExisting, fieldAllowance}
	for _, c := range []struct {
		form          string
		now           *Ticket
		touched, want []string
	}{
		{"create --tests-for-existing-code", &Ticket{ID: "ex-0000001", TestsForExistingCode: true, TestAllowance: []string{}}, existing, existing},
		{"create without it", &Ticket{ID: "ex-0000001", TestAllowance: []string{}}, existing, nil},
		{"update --tests-for-existing-code, as the records hold it", set(func(*Ticket) {}), existing, nil},
		{"update --no-tests-for-existing-code", set(func(x *Ticket) { x.TestsForExistingCode = false }), existing, existing},
		{"update --test-allowance", set(func(x *Ticket) { x.TestAllowance = append(x.TestAllowance, "new_test.go") }), allowance, allowance},
		{"update --test-allowance, the other field another already", set(func(x *Ticket) { x.TestsForExistingCode, x.TestAllowance = false, []string{"new_test.go"} }), allowance, allowance},
		{"update --clear-test-allowance", set(func(x *Ticket) { x.TestAllowance = []string{} }), allowance, allowance},
		{"the put-back, --clear-test-allowance --test-allowance old_test.go --tests-for-existing-code", set(func(*Ticket) {}), both, nil},
		{"update --clear-test-allowance --no-tests-for-existing-code", set(func(x *Ticket) { x.TestsForExistingCode, x.TestAllowance = false, nil }), both, both},
	} {
		warned = nil
		svc.Architect = true
		svc.warnPersons(t.Context(), c.now, c.touched...)
		if got := fieldsWarned(warned); !slices.Equal(got, c.want) || len(warned) != len(c.want) {
			t.Errorf("%s: warned %q", c.form, warned)
		}
		warned = nil
		svc.Architect = false
		if svc.warnPersons(t.Context(), c.now, c.touched...); len(warned) != 0 {
			t.Errorf("%s, from a terminal: warned %q", c.form, warned)
		}
	}
	want := "test_allowance is a person's field, and ticket " + tk.ID + " now holds it otherwise than the records' branch did at this clone's last fetch: the daemon's take refuses this clone while that branch holds the ticket as fetched, and where the branch has moved the ticket since, the take's merge keeps the branch's value and drops this change. The Chief sets the field from a terminal, with no SAASY_SESSION. Written in this clone all the same"
	if got := personsField(tk.ID, "test_allowance"); got != want || strings.Count(got, "refuses") != 1 || strings.Count(got, "keeps") != 1 {
		t.Errorf("the warning: %q", got)
	}

	// An import, a record carrying the fields as origin holds them and one
	// carrying another value.
	svc.Architect = true
	line := func(x *Ticket) string {
		raw, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		return `{"kind":"ticket","record":` + string(raw) + "}\n"
	}
	for _, c := range []struct {
		name string
		rec  *Ticket
		want []string
	}{
		{"as origin holds it", set(func(*Ticket) {}), nil},
		{"its allowance another", set(func(x *Ticket) { x.TestAllowance = []string{"other_test.go"} }), []string{"test_allowance"}},
	} {
		warned = nil
		if _, err := svc.Import(t.Context(), strings.NewReader(line(c.rec))); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := fieldsWarned(warned); !slices.Equal(got, c.want) {
			t.Errorf("an import %s: warned %q", c.name, warned)
		}
	}

	// A version that cannot be read is said, and nothing else.
	warned = nil
	svc.fetched = func(context.Context, string) (*Ticket, error) { return nil, errors.New("the object is gone") }
	if svc.warnPersons(t.Context(), tk, both...); len(warned) != 1 || !strings.Contains(warned[0], "could not be read") || !strings.Contains(warned[0], "the object is gone") {
		t.Errorf("an unread version: warned %q", warned)
	}
}

// A wait for the records lock that its context ends says the context's cause,
// so that a write the salvage's bound cut reads "the salvage's bound passed"
// and not "context canceled", and the error wraps that cause.
func TestTheRecordsLocksWaitSaysTheCauseItEndedOn(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	held, err := os.OpenFile(svc.Store.Dir+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("the salvage's bound passed")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)
	if _, err := svc.lock(ctx); !errors.Is(err, cause) || err.Error() != "waiting for the records of project p: the salvage's bound passed" {
		t.Errorf("the wait: %v", err)
	}
}

// A first run's failure that the daemon's retry returns to ready raises its
// retries alone, its rounds left at 0, and that return reads as the
// machine's.
func TestAMachineReturnThatRaisesRetriesAloneIsTheMachines(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "a first run's ticket"})
	run := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f%02d", 90)
	own := svc.As(config.ActorSaasy, run)
	rec := &RunRecord{RunID: run, Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	if _, err := own.Transition(t.Context(), tk.ID, []string{StatusReady}, StatusClaimed, "", rec); err != nil {
		t.Fatal(err)
	}
	rec.Failure = &RunFailure{Stage: "session", Reason: "the vendor ended it"}
	if _, err := own.Transition(t.Context(), tk.ID, []string{StatusClaimed}, StatusFailed, "Run failed.", rec); err != nil {
		t.Fatal(err)
	}
	got, retried, err := own.Retry(t.Context(), tk.ID, "session", "the vendor ended it", StatusReady)
	if err != nil || !retried || got.Status != StatusReady || got.Retries != 1 || got.Rounds != 0 || got.ReadiedByHand() {
		t.Errorf("the retry of a first run: %+v, %v, %v", got, retried, err)
	}
}

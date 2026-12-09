//go:build integration

package ticket

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// In the Architect's records, a ticket command started from the Architect's
// session (SAASY_SESSION=architect) works in the session's own records clone,
// with its own index, and writes nothing into the machine's records; without
// the variable the same command works in the machine's records as before. A
// session whose clone is not there is told how it is made.
func TestASessionsTicketCommandWorksInItsOwnClone(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	// The machine's records: a repository with a commit, as project add
	// leaves one once a ticket has been filed.
	records := p.Records("p")
	if err := os.MkdirAll(filepath.Dir(records), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Init(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(records, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(records, "tickets", ".keep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "records")
	head := testutil.GitOut(t, records, "rev-parse", "HEAD")

	// From the session, with no clone yet: refused, naming what makes it.
	t.Setenv(config.EnvSession, config.SessionArchitect)
	_, _, err := command(t, false, "ticket", "list")
	if err == nil || !strings.Contains(err.Error(), "saasy charter sync") || !strings.Contains(err.Error(), p.ArchitectRecords("p")) {
		t.Fatalf("a session command with no clone: %v", err)
	}
	// With the clone, as charter sync makes it.
	if err := os.MkdirAll(p.Architect("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), records, p.ArchitectRecords("p")); err != nil {
		t.Fatal(err)
	}
	out, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "from the session", "--level", "2")
	if err != nil {
		t.Fatalf("ticket create from the session: %v", err)
	}
	var created Entry
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatal(err)
	}
	id := created.Ticket.ID
	if _, err := os.Stat(filepath.Join(p.ArchitectRecords("p"), "tickets", id+".json")); err != nil {
		t.Errorf("the ticket is not in the session's clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(records, "tickets", id+".json")); err == nil {
		t.Error("the ticket was written into the machine's records")
	}
	if got := testutil.GitOut(t, records, "rev-parse", "HEAD"); got != head {
		t.Error("the machine's records moved")
	}
	if _, err := os.Stat(p.ArchitectIndex("p")); err != nil {
		t.Errorf("the session's own index is not there: %v", err)
	}
	if _, err := os.Stat(p.Index()); err == nil {
		t.Error("the session wrote the machine's index")
	}
	if n := testutil.GitOut(t, p.ArchitectRecords("p"), "rev-list", "--count", "origin/main..HEAD"); n != "1" {
		t.Errorf("the clone has %s commits the folder does not; want the one, not pushed", n)
	}
	// doctor-state says whose records these are, and what is not taken.
	out, _, err = command(t, false, "doctor-state")
	if err != nil || !strings.Contains(out, p.ArchitectRecords("p")) || !strings.Contains(out, "1 commit(s) of this session's clone not yet taken by the daemon") {
		t.Errorf("doctor-state from the session: %v\n%s", err, out)
	}

	// Without the variable: the machine's records, which hold no ticket.
	t.Setenv(config.EnvSession, "")
	out, _, err = command(t, true, "ticket", "list")
	if err != nil || strings.TrimSpace(out) != "[]" {
		t.Errorf("ticket list from a terminal: %v\n%s", err, out)
	}
	if _, err := os.Stat(p.Index()); err != nil {
		t.Errorf("the machine's index is not there after a terminal command: %v", err)
	}
}

// sessionRecords gives project p of the root p its machine's records, a
// repository whose one commit holds the tickets handWritten writes from
// tickets, and the Architect's records clone of them, as charter sync makes
// it; it returns that commit.
func sessionRecords(t *testing.T, p config.Paths, tickets map[string]func(*Ticket)) string {
	t.Helper()
	records := p.Records("p")
	if err := os.MkdirAll(filepath.Dir(records), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Init(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(records, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(records, "tickets", ".keep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	handWritten(t, records, tickets)
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "records")
	if err := os.MkdirAll(p.Architect("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), records, p.ArchitectRecords("p")); err != nil {
		t.Fatal(err)
	}
	return testutil.GitOut(t, records, "rev-parse", "HEAD")
}

// `saasy ticket approve` is refused wherever the session's marker is set to
// the Architect's value or another that is not empty, naming a terminal,
// before the records are opened: the ticket, the machine's records and the
// session's clone, and both indexes are as they were. With the marker empty
// the approval is given.
// The command's help is held by TestTheApprovesHelpSaysAnySessionsMarkerRefusesIt.
func TestApproveIsRefusedUnderAnySessionsMarker(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	const id = "tw-d200001"
	head := sessionRecords(t, p, map[string]func(*Ticket){id: func(x *Ticket) { x.Title, x.Status, x.Rounds = "to approve", StatusBlocked, 3 }})
	records, clone := p.Records("p"), p.ArchitectRecords("p")
	path := Store{Dir: records}.TicketPath(id)
	was := mustRead(t, path)
	for _, value := range []string{config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, value)
		_, _, err := command(t, false, "ticket", "approve", id)
		for _, want := range []string{config.EnvSession + " is set", "from a terminal", "Nothing was written"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s=%s: %v; want it refused saying %q", config.EnvSession, value, err, want)
			}
		}
		if now := mustRead(t, path); string(now) != string(was) {
			t.Errorf("%s=%s: the refused approval wrote the ticket", config.EnvSession, value)
		}
		for _, dir := range []string{records, clone} {
			if got := testutil.GitOut(t, dir, "rev-parse", "HEAD"); got != head {
				t.Errorf("%s=%s: %s moved", config.EnvSession, value, dir)
			}
		}
		for _, index := range []string{p.Index(), p.ArchitectIndex("p")} {
			if _, err := os.Stat(index); err == nil {
				t.Errorf("%s=%s: the refused approval opened %s", config.EnvSession, value, index)
			}
		}
	}
	t.Setenv(config.EnvSession, "")
	if got := ticketOut(t, "ticket", "approve", id); got.Status != StatusChangesRequested || got.Approved != 3 {
		t.Errorf("an approval with the marker empty: %+v", got)
	}
}

// A ticket command works in the Architect's records clone under the
// session's marker exactly architect, and under any other value in the
// machine's records, as from a terminal: the marker's other values refuse
// the person's own commands, and choose no clone.
func TestATicketCommandUnderAnotherMarkerWorksOnTheMachinesRecords(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	head := sessionRecords(t, p, nil)
	records, clone := p.Records("p"), p.ArchitectRecords("p")
	at := func(dir, id string) bool {
		_, err := os.Stat(filepath.Join(dir, "tickets", id+".json"))
		return err == nil
	}

	t.Setenv(config.EnvSession, "builder")
	other := ticketOut(t, "ticket", "create", "--to", "api", "--title", "under another value", "--level", "2")
	if !at(records, other.ID) || at(clone, other.ID) {
		t.Errorf("under another value the ticket is in the machine's records %v, in the clone %v; want the records alone", at(records, other.ID), at(clone, other.ID))
	}
	if got := testutil.GitOut(t, records, "rev-parse", "HEAD"); got == head {
		t.Error("under another value the machine's records made no commit")
	}
	if _, err := os.Stat(p.ArchitectIndex("p")); err == nil {
		t.Error("under another value the session's index was opened")
	}

	t.Setenv(config.EnvSession, config.SessionArchitect)
	mine := ticketOut(t, "ticket", "create", "--to", "api", "--title", "from the session", "--level", "2")
	if !at(clone, mine.ID) || at(records, mine.ID) {
		t.Errorf("under architect the ticket is in the clone %v, in the machine's records %v; want the clone alone", at(clone, mine.ID), at(records, mine.ID))
	}
}

// On saasy's built-in settings, what the Architect's session writes is the
// Architect's, told apart from the person's: with the environment those
// settings give the session, as the charter's commit renders them on this
// machine, a ticket filed and a comment written in the session's clone carry
// the author architect, in the record and as git's author, where the same
// person's command from a terminal carries the person's actor.
func TestTheBuiltInSettingsHaveTheSessionWriteAsTheArchitect(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	// The person at the terminal, and a home folder of the test's own for
	// the floor the settings render.
	t.Setenv("SAASY_ACTOR", "the-chief")
	t.Setenv("HOME", t.TempDir())
	records := p.Records("p")
	if err := os.MkdirAll(filepath.Dir(records), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Init(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	host := config.Machine()
	terminal := ticketOut(t, "ticket", "create", "--to", "api", "--title", "from a terminal", "--level", "2")
	if got := testutil.GitOut(t, records, "log", "-1", "--format=%an <%ae>"); terminal.Author != "the-chief" || got != "the-chief <the-chief@"+host+">" {
		t.Fatalf("from a terminal: the ticket's author %q, the commit's %q", terminal.Author, got)
	}
	if err := os.MkdirAll(p.Architect("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	clone := p.ArchitectRecords("p")
	if err := vcs.CloneNoLocal(t.Context(), records, clone); err != nil {
		t.Fatal(err)
	}

	ch, err := charter.At(p, "p", config.Project{}).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	settings, err := ch.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var rendered struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(settings, &rendered); err != nil {
		t.Fatalf("the settings are not JSON: %v", err)
	}
	// The harness hands the session its settings' env.
	for name, value := range rendered.Env {
		t.Setenv(name, value)
	}
	filed := ticketOut(t, "ticket", "create", "--to", "api", "--title", "from the session", "--level", "2")
	commented := ticketOut(t, "ticket", "update", filed.ID, "--comment", "a word from the session")
	if filed.Author != "architect" {
		t.Errorf("the session's ticket is filed by %q, want architect", filed.Author)
	}
	if len(commented.Comments) != 1 || commented.Comments[0].Author != "architect" {
		t.Errorf("the session's comment: %+v, want one by architect", commented.Comments)
	}
	if _, err := os.Stat(filepath.Join(clone, "tickets", filed.ID+".json")); err != nil {
		t.Errorf("the session's ticket is not in its clone: %v", err)
	}
	as := "architect <architect@" + host + ">"
	if got := testutil.GitOut(t, clone, "log", "-2", "--format=%an <%ae>"); got != as+"\n"+as {
		t.Errorf("the session's commits are by:\n%s\nwant %s", got, as)
	}
}

// A person's field from the Architect's session: a session's command that
// gives a person's field a value, `create --tests-for-existing-code` or
// `update --tests-for-existing-code` or `--test-allowance`, says at once that
// the field is a person's and what the take does with it, and writes it in
// the clone all the same; the take's way out, `--clear-test-allowance` and
// `--no-tests-for-existing-code`, says nothing and takes the values back.
// Each form is held to the ticket as the clone last fetched it from origin:
// on a ticket a person set both fields on, taking either away warns, and the
// put-back of origin's values says nothing. From a terminal the same
// commands say nothing.
func TestASessionsCommandSaysAPersonsFieldIsAPersonsAndWrites(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	records := p.Records("p")
	if err := os.MkdirAll(filepath.Dir(records), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Init(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (*Ticket, string) {
		t.Helper()
		out, warned, err := command(t, true, args...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, warned)
		}
		var e Entry
		if err := json.Unmarshal([]byte(out), &e); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		return e.Ticket, warned
	}
	const persons = "a person's field"
	terminal, warned := run("ticket", "create", "--to", "api", "--title", "from a terminal", "--tests-for-existing-code", "--level", "2")
	if _, again := run("ticket", "update", terminal.ID, "--test-allowance", "old_test.go", "--tests-for-existing-code"); strings.Contains(warned+again, persons) {
		t.Errorf("a terminal's commands warned:\n%s%s", warned, again)
	}
	if err := os.MkdirAll(p.Architect("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), records, p.ArchitectRecords("p")); err != nil {
		t.Fatal(err)
	}

	t.Setenv(config.EnvSession, config.SessionArchitect)
	drafted, warned := run("ticket", "create", "--to", "api", "--title", "drafted", "--tests-for-existing-code", "--level", "2")
	if !drafted.TestsForExistingCode || !strings.Contains(warned, "tests_for_existing_code is "+persons+", and ticket "+drafted.ID+" now holds it otherwise than the records' branch did at this clone's last fetch: the daemon's take refuses this clone while that branch holds the ticket as fetched, and where the branch has moved the ticket since, the take's merge keeps the branch's value and drops this change. The Chief sets the field from a terminal, with no SAASY_SESSION. Written in this clone all the same") {
		t.Errorf("create --tests-for-existing-code in the session: %+v\n%s", drafted, warned)
	}
	if _, err := os.Stat(filepath.Join(p.ArchitectRecords("p"), "tickets", drafted.ID+".json")); err != nil {
		t.Errorf("the session's draft is not in its clone: %v", err)
	}
	got, warned := run("ticket", "update", drafted.ID, "--test-allowance", "new_test.go")
	if strings.Join(got.TestAllowance, ",") != "new_test.go" || !strings.Contains(warned, "test_allowance is "+persons) || strings.Contains(warned, "tests_for_existing_code") {
		t.Errorf("update --test-allowance in the session: %+v\n%s", got, warned)
	}
	if got, warned = run("ticket", "update", drafted.ID, "--tests-for-existing-code", "--title", "drafted again"); !strings.Contains(warned, "tests_for_existing_code is "+persons) {
		t.Errorf("update --tests-for-existing-code in the session: %+v\n%s", got, warned)
	}
	// The way out the take names for a ticket the records lack.
	got, warned = run("ticket", "update", drafted.ID, "--clear-test-allowance", "--no-tests-for-existing-code")
	if got.TestsForExistingCode || len(got.TestAllowance) != 0 || strings.Contains(warned, persons) {
		t.Errorf("the way out in the session: %+v\n%s", got, warned)
	}
	// The terminal's ticket, as origin holds it: both fields set.
	if _, warned = run("ticket", "update", terminal.ID, "--no-tests-for-existing-code"); !strings.Contains(warned, "tests_for_existing_code is "+persons) || strings.Contains(warned, "test_allowance") {
		t.Errorf("--no-tests-for-existing-code away from origin's: %s", warned)
	}
	if _, warned = run("ticket", "update", terminal.ID, "--clear-test-allowance"); !strings.Contains(warned, "test_allowance is "+persons) || strings.Contains(warned, "tests_for_existing_code") {
		t.Errorf("--clear-test-allowance away from origin's: %s", warned)
	}
	got, warned = run("ticket", "update", terminal.ID, "--clear-test-allowance", "--test-allowance", "old_test.go", "--tests-for-existing-code")
	if !got.TestsForExistingCode || strings.Join(got.TestAllowance, ",") != "old_test.go" || strings.Contains(warned, persons) {
		t.Errorf("the put-back of origin's values: %+v\n%s", got, warned)
	}
	// --clear-test-allowance clears before the paths given with it.
	if got, _ = run("ticket", "update", terminal.ID, "--clear-test-allowance", "--test-allowance", "kept_test.go"); strings.Join(got.TestAllowance, ",") != "kept_test.go" {
		t.Errorf("a list put back in one command: %+v", got.TestAllowance)
	}
}

// A command run in a test root is a terminal's, whatever shell the tests were
// started from; a test that wants the session's form sets the variable after
// making its root, as the one above does.
func TestACommandInATestRootIsATerminals(t *testing.T) {
	// As the tests inherit it when started from the Architect's session.
	t.Setenv(config.EnvSession, config.SessionArchitect)
	charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	if v, ok := os.LookupEnv(config.EnvSession); ok {
		t.Errorf("%s=%q in a test root", config.EnvSession, v)
	}
	if out, _, err := command(t, false, "doctor-state"); err != nil {
		t.Errorf("doctor-state in a test root, with the tests started from the session: %v\n%s", err, out)
	}
}

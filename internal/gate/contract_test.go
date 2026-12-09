package gate

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// newService is a project with three Builders over a records folder with no
// git: api, the producer, and web and mobile, its consumers.
func newService(t *testing.T) *ticket.Service {
	t.Helper()
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	base := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	tick := 0
	svc := &ticket.Service{
		Project: "town", Prefix: "sv",
		Store: ticket.Store{Dir: filepath.Join(t.TempDir(), "records")},
		Index: ix,
		Actor: "mayor", Machine: "m1",
		Builders: []string{"api", "mobile", "web"},
		Now:      func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Second) },
	}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return svc
}

// contractBase is the fixture repo with a contract folder and a check for it.
func contractBase() map[string]string {
	base := repoBase()
	base["proto/user.proto"] = "message User { string name = 1; }\n"
	base["contract.sh"] = "echo checked $SAASY_BASE_COMMIT against $SAASY_COMMIT\n"
	return base
}

var apiBuilder = config.Builder{ContractPaths: []string{"proto", "api/openapi.yaml"}, ContractCheck: "sh contract.sh", Consumers: []string{"web", "mobile"}}

// A consumer's note says the change is in review only for a pull request the
// run opened or kept open; for one it found settled it says what the host
// answered, merged or closed.
func TestTheContractNoteSaysASettledPullRequestAsTheHostAnswered(t *testing.T) {
	for settled, want := range map[string]string{
		"":                       "The contract check passed in the gate; the change is in review.",
		"merged":                 "The contract check passed in the gate; its pull request is merged.",
		"closed without merging": "The contract check passed in the gate; its pull request is closed without merging.",
	} {
		change := ContractChange{Producer: "api", Consumers: []string{"web"}, Files: []string{"proto/user.proto"}, Ticket: "ex-3f9a1c2", RunID: testRun, PR: "https://github.com/acme/api/pull/7", Settled: settled}
		notes, err := change.Notify(t.Context(), newService(t))
		if err != nil || len(notes) != 1 || !strings.Contains(notes[0].Body, want) || (settled != "" && strings.Contains(notes[0].Body, "in review")) {
			t.Errorf("settled %q: %v; the note %+v", settled, err, notes)
		}
	}
}

// A consumer's note names the producer, the state of a pull request the host
// answered open into another base, its own first 40 files and "- and N more"
// for the rest, and asks the consumer to regenerate its types once it merges
// and to tell the Architect in a note where that is more than a small change.
func TestAConsumersNoteNamesTheProducerTheStateItsFilesAndTheAsk(t *testing.T) {
	files := make([]string, 45)
	for i := range files {
		files[i] = fmt.Sprintf("proto/f%02d.proto", i)
	}
	change := ContractChange{Producer: "api", Consumers: []string{"web"}, Files: files, Ticket: "ex-3f9a1c2", RunID: testRun, PR: "https://github.com/acme/api/pull/7", Settled: "open into release, not into main"}
	notes, err := change.Notify(t.Context(), newService(t))
	if err != nil || len(notes) != 1 {
		t.Fatalf("the notes: %v, %v", notes, err)
	}
	body := notes[0].Body
	for _, want := range []string{
		"A run of `api` changed its contract, which your repo depends on. The contract check passed in the gate; its pull request is open into release, not into main.\n",
		"- `proto/f00.proto`\n", "- `proto/f39.proto`\n- and 5 more\n",
		"Regenerate your types from the new contract once it is merged, and adjust what uses them. If that is more than a small change, say so to the Architect in a note: it becomes a task.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the note does not say %q:\n%s", want, body)
		}
	}
	if listed := strings.Count(body, "\n- `proto/"); listed != 40 || strings.Contains(body, "proto/f40.proto") || strings.Contains(body, "in review") {
		t.Errorf("the note lists %d files, want 40:\n%s", listed, body)
	}
	if notes[0].Title != "Contract change in api (45 files)" {
		t.Errorf("the note is titled %q", notes[0].Title)
	}
}

// A contract path changed with no contract check is the Chief's to mend, who
// sets contract_check in the charter; a contract check that exited with a
// failure is the work's.
func TestAContractPathWithNoContractCheckIsTheChiefsToMend(t *testing.T) {
	f := newFixture(t, contractBase(), func(tip map[string]string) { tip["proto/user.proto"] = "message User {}\n" })
	f.spec.Contract = Contract{Paths: []string{"proto"}}
	rep := f.run(t)
	if res := result(t, rep, CheckContract); res.Passed || res.Mend != MendChief {
		t.Errorf("a contract path with no check: passed %v, mend %q:%s", res.Passed, res.Mend, describe(rep))
	}
	marks(t, rep)

	base := contractBase()
	base["contract.sh"] = "echo field 1 changed type; exit 100\n"
	f = newFixture(t, base, func(tip map[string]string) { tip["proto/user.proto"] = "message User { int32 name = 1; }\n" })
	f.spec.Contract = ContractFrom(apiBuilder)
	f.spec.ContractAllowance = []string{"proto/user.proto"}
	rep = f.run(t)
	if res := result(t, rep, CheckContract); res.Passed || res.Mend != MendWork {
		t.Errorf("a contract check that exited 100: passed %v, mend %q:%s", res.Passed, res.Mend, describe(rep))
	}
	marks(t, rep)
}

// A diff touching a contract path produces one note per consumer and the PR
// section; a diff that does not touch one produces neither. The gate runs the
// contract check as a normal check.
func TestAContractChangeNotifiesEveryConsumer(t *testing.T) {
	f := newFixture(t, contractBase(), func(tip map[string]string) {
		tip["proto/user.proto"] = "message User { string name = 1; string email = 2; }\n"
		tip["proto/v2/team.proto"] = "message Team {}\n"
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	})
	f.spec.Contract = ContractFrom(apiBuilder)
	f.spec.ContractAllowance = []string{"proto/user.proto", "proto/v2/team.proto"}
	rep := f.run(t)
	if !rep.Passed {
		t.Fatalf("gate:%s", describe(rep))
	}
	check := result(t, rep, CheckContract)
	if check.Command != "sh contract.sh" || !strings.Contains(output(t, check), "checked "+baseID+" against "+tipID) {
		t.Errorf("the contract check runs like any other, with both commits named: %+v\n%s", check, output(t, check))
	}
	if strings.Join(rep.ContractFiles, ",") != "proto/user.proto,proto/v2/team.proto" {
		t.Errorf("contract files = %v", rep.ContractFiles)
	}

	change := ContractChange{
		Producer: "api", Consumers: apiBuilder.Consumers, Files: rep.ContractFiles,
		Ticket: f.spec.Collected.Branch.Ticket, RunID: f.spec.RunID, PR: "https://github.com/acme/api/pull/7",
	}
	section := change.Section()
	for _, want := range []string{"## Contract change", "`api`", "- `proto/user.proto`", "- `proto/v2/team.proto`", "web, mobile"} {
		if !strings.Contains(section, want) {
			t.Errorf("the PR section lacks %q:\n%s", want, section)
		}
	}
	svc := newService(t)
	notes, err := change.Notify(t.Context(), svc)
	if err != nil || len(notes) != 2 {
		t.Fatalf("want one note per consumer, got %d: %v", len(notes), err)
	}
	for i, consumer := range []string{"web", "mobile"} {
		n := notes[i]
		if n.To != consumer || n.Type != ticket.TypeNote || n.Status != ticket.StatusOpen || n.Title != "Contract change in api (2 files)" {
			t.Errorf("note %d = %+v", i, n)
		}
		for _, want := range []string{"proto/user.proto", "proto/v2/team.proto", "https://github.com/acme/api/pull/7", "ex-3f9a1c2", testRun} {
			if !strings.Contains(n.Body, want) {
				t.Errorf("the note to %s lacks %q:\n%s", consumer, want, n.Body)
			}
		}
		if stored, err := svc.Get(n.ID); err != nil || stored.Ticket.To != consumer {
			t.Errorf("the note to %s is not in the store: %v", consumer, err)
		}
	}

	t.Run("a diff that touches no contract path produces neither", func(t *testing.T) {
		f := newFixture(t, contractBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["strong_test.sh"] = "grep -q world greeting.txt\n"
			tip["protocol.md"] = "not under proto/\n"
		})
		f.spec.Contract = ContractFrom(apiBuilder)
		rep := f.run(t)
		if !rep.Passed || len(rep.ContractFiles) != 0 || !result(t, rep, CheckContract).Passed {
			t.Fatalf("the check still runs, and no file is a contract file:%s", describe(rep))
		}
		change := ContractChange{Producer: "api", Consumers: apiBuilder.Consumers, Files: rep.ContractFiles, Ticket: "ex-3f9a1c2", RunID: testRun}
		svc := newService(t)
		notes, err := change.Notify(t.Context(), svc)
		if change.Section() != "" || len(notes) != 0 || err != nil {
			t.Errorf("want no section and no note, got %q, %d notes, %v", change.Section(), len(notes), err)
		}
	})
	t.Run("a failing contract check fails the gate", func(t *testing.T) {
		base := contractBase()
		base["contract.sh"] = "echo field 1 changed type; exit 100\n"
		f := newFixture(t, base, func(tip map[string]string) { tip["proto/user.proto"] = "message User { int32 name = 1; }\n" })
		f.spec.Contract = ContractFrom(apiBuilder)
		f.spec.ContractAllowance = []string{"proto/user.proto"}
		rep := f.run(t)
		if res := result(t, rep, CheckContract); rep.Passed || res.Passed || !strings.Contains(res.Detail, "`sh contract.sh` exited 100") {
			t.Errorf("want the contract check failed by name and command:%s", describe(rep))
		}
	})
	t.Run("a repo with paths and no check cannot change a contract", func(t *testing.T) {
		f := newFixture(t, contractBase(), func(tip map[string]string) { tip["proto/user.proto"] = "message User {}\n" })
		f.spec.Contract = Contract{Paths: []string{"proto"}}
		rep := f.run(t)
		res := result(t, rep, CheckContract)
		if rep.Passed || res.Passed || !strings.Contains(res.Detail, "no contract_check") || !strings.Contains(res.Detail, "proto/user.proto") || f.calls("srt-calls") != 0 {
			t.Errorf("want the run failed before any command:%s", describe(rep))
		}
		// The same repo, a diff that leaves the contract alone: nothing to
		// refuse.
		f = newFixture(t, contractBase(), func(tip map[string]string) { tip["greeting.txt"] = "hello there\n" })
		f.spec.Contract = Contract{Paths: []string{"proto"}}
		if rep := f.run(t); !rep.Passed || has(rep, CheckContract) {
			t.Errorf("a diff that touches no contract passes:%s", describe(rep))
		}
	})
	t.Run("a note that cannot be filed does not stop the others", func(t *testing.T) {
		svc := newService(t)
		change := ContractChange{Producer: "api", Consumers: []string{"ghost", "web"}, Files: []string{"proto/user.proto"}, Ticket: "ex-3f9a1c2", RunID: testRun}
		notes, err := change.Notify(t.Context(), svc)
		if len(notes) != 1 || notes[0].To != "web" || err == nil || !strings.Contains(err.Error(), "ghost") || notes[0].Title != "Contract change in api (1 file)" {
			t.Errorf("want web's note filed and ghost's refusal reported: %d notes, %v", len(notes), err)
		}
	})
	t.Run("file names a Builder wrote are made printable", func(t *testing.T) {
		change := ContractChange{Producer: "api", Files: []string{"proto/a\x1b[31m`b.proto"}}
		section := change.Section()
		if strings.ContainsRune(section, 0x1b) || !strings.Contains(section, "proto/a?[31m'b.proto") || !strings.Contains(section, "No consumer is registered") {
			t.Errorf("section:\n%q", section)
		}
		many := ContractChange{Producer: "api", Files: make([]string, 55)}
		for i := range many.Files {
			many.Files[i] = "proto/f.proto"
		}
		if !strings.Contains(many.Section(), "- and 15 more") {
			t.Errorf("a long list is bounded:\n%s", many.Section())
		}
	})
}

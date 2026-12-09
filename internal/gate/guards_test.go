package gate

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// A file under a contract path, changed, added, or removed, a rename being
// both, passes the diff's checks only where the ticket's contract_allowance
// names it, the path written as a test allowance's is; otherwise the run
// fails contract, the Chief's to mend, naming each file, and runs no command.
// One the allowance names goes on to the contract check, which the allowance
// never takes away.
func TestAContractFileChangesOnlyWhereTheContractAllowanceNamesIt(t *testing.T) {
	for name, c := range map[string]struct {
		change  func(tip map[string]string)
		refused []string
	}{
		"changed": {func(tip map[string]string) {
			tip["proto/user.proto"] = "message User { string name = 1; string email = 2; }\n"
		}, []string{"proto/user.proto (modified)"}},
		"added":   {func(tip map[string]string) { tip["proto/team.proto"] = "message Team {}\n" }, []string{"proto/team.proto (added)"}},
		"removed": {func(tip map[string]string) { delete(tip, "proto/user.proto") }, []string{"proto/user.proto (deleted)"}},
		"renamed": {func(tip map[string]string) {
			tip["proto/person.proto"] = tip["proto/user.proto"]
			delete(tip, "proto/user.proto")
		}, []string{"proto/person.proto (added)", "proto/user.proto (deleted)"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, contractBase(), c.change)
			f.spec.Contract = ContractFrom(apiBuilder)
			// A test allowance names no contract file, and another file's
			// contract allowance names none of these.
			f.spec.Allowance = []string{"proto/user.proto", "proto/team.proto"}
			f.spec.ContractAllowance = []string{"proto/other.proto"}
			rep := f.run(t)
			res := result(t, rep, CheckContract)
			if res.Passed || res.Mend != MendChief || !strings.Contains(res.Detail, "contract_allowance does not name: "+strings.Join(c.refused, ", ")) || !strings.Contains(res.Detail, "No command was run") || f.calls("srt-calls") != 0 || rep.Passed {
				t.Errorf("want the run failed before any command, naming %q:%s", c.refused, describe(rep))
			}
			// Named, each as an allowance is written, it passes to the check,
			// which runs.
			f = newFixture(t, contractBase(), c.change)
			f.spec.Contract = ContractFrom(apiBuilder)
			f.spec.ContractAllowance = []string{"./proto/user.proto", "proto/team.proto", "proto/person.proto"}
			rep = f.run(t)
			if res := result(t, rep, CheckContract); !res.Passed || res.Command != "sh contract.sh" || !strings.Contains(strings.Join(rep.Notes, "\n"), "each named by the ticket's contract_allowance") {
				t.Errorf("a contract change the allowance names:%s", describe(rep))
			}
		})
	}
	// The allowance never takes the built-in check away: a narrowing it names
	// still fails the check.
	base := repoBase()
	for p, content := range schemaFiles(t) {
		base[p] = content
	}
	f := newFixture(t, base, func(tip map[string]string) {
		edited(t, tip, record, func(d map[string]any) { object(d, "properties", "status")["enum"] = []any{"open"} })
	})
	f.spec.Contract = Contract{Paths: []string{"schema"}, Check: config.ContractJSONSchema}
	f.spec.ContractAllowance = []string{record}
	rep := f.run(t)
	if res := result(t, rep, CheckContract); res.Passed || res.Mend != MendWork || !strings.Contains(res.Detail, `"done" no longer taken`) {
		t.Errorf("a narrowing the allowance names:%s", describe(rep))
	}
}

// outsideBase is repoBase with tests of the repository's outside under e2e/.
func outsideBase() map[string]string {
	base := repoBase()
	base["e2e/cli_test.sh"] = "true\n"
	base["e2e/deep/files_test.sh"] = "true\n"
	return base
}

// A test of the repository's outside, under the Builder's outside_test_paths,
// is added freely, listed for the reader; changed or deleted, it fails
// outside-tests, the Chief's to mend, naming it, and runs no command, unless
// the ticket's test_allowance names it. A Builder that names no such path has
// no such check.
func TestATestOfTheOutsideChangesOnlyWithATestAllowance(t *testing.T) {
	added := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
		tip["e2e/new_test.sh"] = "true\n"
	}
	f := newFixture(t, outsideBase(), added)
	f.spec.OutsideTests = []string{"e2e/"}
	rep := f.run(t)
	if res := result(t, rep, CheckOutside); !res.Passed || !rep.Passed || !reflect.DeepEqual(rep.OutsideAdded, []string{"e2e/new_test.sh"}) || !strings.Contains(strings.Join(rep.Notes, "\n"), "adds 1 file(s) under the outside's test paths: e2e/new_test.sh") {
		t.Errorf("a new test of the outside: %v:%s", rep.OutsideAdded, describe(rep))
	}

	for name, change := range map[string]func(tip map[string]string){
		"changed": func(tip map[string]string) { tip["e2e/deep/files_test.sh"] = "false\n" },
		"deleted": func(tip map[string]string) { delete(tip, "e2e/deep/files_test.sh") },
	} {
		f := newFixture(t, outsideBase(), change)
		f.spec.OutsideTests = []string{"e2e"}
		rep := f.run(t)
		res := result(t, rep, CheckOutside)
		if res.Passed || res.Mend != MendChief || !strings.Contains(res.Detail, "e2e/deep/files_test.sh ("+map[string]string{"changed": "modified", "deleted": "deleted"}[name]+")") || f.calls("srt-calls") != 0 {
			t.Errorf("%s with no allowance:%s", name, describe(rep))
		}
		f = newFixture(t, outsideBase(), change)
		f.spec.OutsideTests = []string{"e2e"}
		f.spec.Allowance = []string{"./e2e/deep/files_test.sh"}
		if res := result(t, f.run(t), CheckOutside); !res.Passed || res.Mend != "" {
			t.Errorf("%s with its allowance: %+v", name, res)
		}
	}

	f = newFixture(t, outsideBase(), func(tip map[string]string) { tip["e2e/cli_test.sh"] = "false\n" })
	if rep := f.run(t); has(rep, CheckOutside) {
		t.Errorf("a Builder with no outside_test_paths:%s", describe(rep))
	}
}

// The files a session is closed to are the gate's own reading of the
// protected patterns, the outside's test paths, and the ticket's allowance:
// a branch that changes every file of its base is refused by the two checks
// for exactly the files a session would have been handed. No contract file is
// among them.
func TestTheSessionsClosedFilesAreTheOnesTheGateRefuses(t *testing.T) {
	base := outsideBase()
	base["proto/user.proto"] = "message User {}\n"
	base["e2e/allowed_test.sh"] = "true\n"
	allowance := []string{"e2e/allowed_test.sh"}
	f := newFixture(t, base, func(tip map[string]string) {
		for name, content := range tip {
			if name != FrontMatterFile {
				tip[name] = content + "changed\n"
			}
		}
	})
	f.spec.Allowance, f.spec.OutsideTests = allowance, []string{"e2e"}
	f.spec.Contract = Contract{Paths: []string{"proto"}, Check: "sh contract.sh"}
	f.spec.ContractAllowance = []string{"proto/user.proto"}
	rep := f.run(t)
	var refused []string
	for _, check := range []string{CheckProtected, CheckOutside} {
		for _, line := range strings.Split(output(t, result(t, rep, check)), "\n") {
			if file, ok := strings.CutPrefix(line, "not allowed: "); ok {
				refused = append(refused, strings.TrimSuffix(file, " (modified)"))
			}
		}
	}
	sort.Strings(refused)
	settings, err := ParseTesting([]byte(base[FrontMatterFile]))
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for name := range base {
		files = append(files, name)
	}
	sort.Strings(files)
	handed := settings.ClosedFiles(files, []string{"e2e"}, allowance)
	if want := []string{"e2e/cli_test.sh", "e2e/deep/files_test.sh", "regression/bug_test.sh"}; !reflect.DeepEqual(handed, want) || !reflect.DeepEqual(handed, refused) {
		t.Errorf("a session would be handed %q, and the gate refuses %q", handed, refused)
	}
	if got := (Testing{}).ClosedFiles(files, nil, nil); got != nil {
		t.Errorf("a repo that protects nothing: %q", got)
	}
}

//go:build integration

package ticket

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The commands read the project's Builders and its ticket prefix from its
// charter, at the commit its clone is on, so these tests need git.

const doctorCharter = "schema_version = 1\nticket_prefix = \"tw\"\n" +
	"[builders.api]\nremote = \"git@example.invalid:org/api.git\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\npolicy = \"go\"\naccount = \"claude\"\n" +
	"contract_paths = [\"proto\"]\n{check}consumers = [\"web\"]\n" +
	"[builders.web]\nremote = \"git@example.invalid:org/web.git\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\npolicy = \"go\"\naccount = \"claude\"\n"

// charterHome makes a config root with the project "p" and its charter, and
// returns its paths.
func charterHome(t *testing.T, charter string) config.Paths {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("p"), charter)
	return p
}

// command runs one command line of this package's and returns what it
// printed and what it warned of. In a root charterHome made, the command is
// a terminal's: testutil.TempHome unsets SAASY_SESSION, and a test that wants
// the Architect's session's form sets it after.
func command(t *testing.T, jsonOut bool, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(cmd, &cli.Output{Stdout: &stdout, Stderr: &stderr, JSON: jsonOut})
	cmd.SetArgs(args)
	cmd.SetContext(t.Context())
	err := cmd.Execute()
	return stdout.String(), stderr.String(), err
}

// A repo with contract paths but no check command is reported as misconfigured
// by `doctor-state`, not silently treated as documented.
func TestDoctorStateReportsAMisconfiguredContract(t *testing.T) {
	doctor := func(t *testing.T, check string, jsonOut bool) string {
		t.Helper()
		charterHome(t, strings.Replace(doctorCharter, "{check}", check, 1))
		out, _, err := command(t, jsonOut, "doctor-state")
		if err != nil {
			t.Fatalf("doctor-state: %v", err)
		}
		return out
	}

	var rep DoctorReport
	if err := json.Unmarshal([]byte(doctor(t, "", true)), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Contracts) != 1 || !strings.Contains(rep.Contracts[0], `builder "api"`) || !strings.Contains(rep.Contracts[0], "no contract_check") {
		t.Errorf("contract problems = %v, want the builder named with what is missing", rep.Contracts)
	}
	if human := doctor(t, "", false); !strings.Contains(human, "misconfigured") || !strings.Contains(human, `builder "api" has contract_paths (proto) and no contract_check`) {
		t.Errorf("the report a person reads must name it:\n%s", human)
	}

	// With the check set there is nothing to report, and the list is an empty
	// one, not a missing key.
	whole := doctor(t, "contract_check = \"make contract\"\n", true)
	if err := json.Unmarshal([]byte(whole), &rep); err != nil || len(rep.Contracts) != 0 || !strings.Contains(whole, `"contract_problems": []`) {
		t.Errorf("want no contract problems, got %v, %v:\n%s", rep.Contracts, err, whole)
	}
	if human := doctor(t, "contract_check = \"make contract\"\n", false); !strings.Contains(human, "none misconfigured") {
		t.Errorf("a project set up whole says so:\n%s", human)
	}
}

// doctor-state names each Builder whose contract is misconfigured, a line
// each, in name order whatever the charter's, with the half that is missing
// and its mend: paths with no check fail every run that touches one, so a
// check, json-schema, or no paths; a check with no paths tells no consumer,
// so paths. An enforced Builder and a documented one are not said.
func TestDoctorStateNamesEachMisconfiguredBuilderInNameOrderWithItsMend(t *testing.T) {
	table := func(name, keys string) string {
		return "[builders." + name + "]\nremote = \"git@example.invalid:org/" + name + ".git\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\npolicy = \"go\"\naccount = \"claude\"\n" + keys
	}
	charterHome(t, "schema_version = 1\nticket_prefix = \"tw\"\n"+
		table("zeta", "contract_paths = [\"proto\"]\n")+
		table("beta", "contract_paths = [\"api\"]\ncontract_check = \"make contract\"\n")+
		table("alpha", "contract_check = \"make contract\"\n")+
		table("mid", ""))
	want := []string{
		`builder "alpha" has a contract_check and no contract_paths: the gate runs the check, and no consumer is ever told of a change. Set contract_paths to the files or folders the check covers`,
		`builder "zeta" has contract_paths (proto) and no contract_check: a change to a contract would go unchecked, so the gate fails any run that touches one. Set contract_check to the breaking-change command, or to json-schema for the gate's own check of JSON Schema files, or remove contract_paths if the repo's contracts are prose only`,
	}
	out, _, err := command(t, true, "doctor-state")
	var rep DoctorReport
	if err != nil || json.Unmarshal([]byte(out), &rep) != nil || !slices.Equal(rep.Contracts, want) {
		t.Errorf("doctor-state --json: %v; contract problems %q, want %q", err, rep.Contracts, want)
	}
	human, _, err := command(t, false, "doctor-state")
	alpha, zeta := strings.Index(human, "misconfigured: "+want[0]+"\n"), strings.Index(human, "misconfigured: "+want[1]+"\n")
	if err != nil || alpha < 0 || zeta < alpha || strings.Count(human, "misconfigured: ") != 2 {
		t.Errorf("doctor-state: %v\n%s", err, human)
	}
}

// The ticket commands take the prefix and the Builders from the charter's
// commit. They fetch nothing: with the charter's origin out of reach they work
// as before. Changes nobody committed are not read, and are said in one
// warning.
func TestTicketCommandsReadTheChartersCommitAndFetchNothing(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	// An origin that cannot be reached: a command that fetched would fail or
	// warn.
	gone := filepath.Join(t.TempDir(), "no-such-remote.git")
	testutil.Git(t, p.Charter("p"), "remote", "add", "origin", gone)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects["p"] = config.Project{CharterRemote: gone}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	// A task filed ready says how the tier rule went, and nothing else is said.
	out, warned, err := command(t, true, "ticket", "create", "--to", "web", "--title", "a task for web", "--level", "2")
	var created Entry
	if err := json.Unmarshal([]byte(out), &created); err != nil || !strings.HasPrefix(created.Ticket.ID, "tw-") {
		t.Fatalf("the ticket's ID takes the charter's prefix: %s, %v", out, err)
	}
	if err != nil || warned != "ticket "+created.Ticket.ID+" is level 2, on entry builder;code;claudecode;claude-sonnet-5-5;high at tier 5\n" {
		t.Fatalf("create with the charter's origin out of reach: %v, warnings %q", err, warned)
	}
	if out, warned, err := command(t, false, "ticket", "list"); err != nil || warned != "" || !strings.Contains(out, created.Ticket.ID) {
		t.Errorf("list: %q, %v, warnings %q", out, err, warned)
	}
	if _, _, err := command(t, true, "ticket", "create", "--to", "ops", "--title", "x"); err == nil || !strings.Contains(err.Error(), "not a registered builder of project p (api, web)") {
		t.Errorf("a task for a builder the charter does not register: %v", err)
	}

	// An edit on disk: not read, and said once.
	file := filepath.Join(p.Charter("p"), "charter.toml")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(raw, testutil.CharterBuilder("ops", "git@example.invalid:org/ops.git", "go")...), 0o644); err != nil {
		t.Fatal(err)
	}
	_, warned, err = command(t, true, "ticket", "create", "--to", "ops", "--title", "x")
	if err == nil || !strings.Contains(err.Error(), "not a registered builder") {
		t.Errorf("a builder nobody committed was taken as registered: %v", err)
	}
	if strings.Count(warned, "uncommitted changes (charter.toml)") != 1 {
		t.Errorf("want one warning of the uncommitted change, got %q", warned)
	}
	// Its entry turned on in the roster in the same commit, as every table's is.
	roster := filepath.Join(p.Charter("p"), "roster.toml")
	held, err := os.ReadFile(roster)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(roster, append(held, testutil.RosterEntry("builder;code;claudecode;claude-fable-5-1;high")...), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, p.Charter("p"), "commit", "-q", "-a", "-m", "register ops")
	if _, warned, err := command(t, true, "ticket", "create", "--to", "ops", "--title", "x", "--level", "2"); err != nil || !strings.HasSuffix(warned, " is level 2, on entry builder;code;claudecode;claude-fable-5-1;high at tier 5\n") || strings.Count(warned, "\n") != 1 {
		t.Errorf("after the commit: %v, warnings %q", err, warned)
	}
}

// Every command syncs the records, a folder the Architect's session can write,
// its git folder included. A key in its own git config that saasy does not
// expect refuses the command before git is run there.
func TestARecordsRepoWithAPlantedGitConfigKeyIsRefused(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	if err := vcs.Init(t.Context(), p.Records("p")); err != nil {
		t.Fatal(err)
	}
	out, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "first", "--level", "2")
	if err != nil {
		t.Fatalf("a records repo as saasy made it: %v", err)
	}
	var created Entry
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatal(err)
	}
	// A filter over every file, with the ticket's file made to look changed.
	marker := testutil.PlantFilter(t, p.Records("p"), "tickets/"+created.Ticket.ID+".json")
	for _, args := range [][]string{{"ticket", "list"}, {"ticket", "create", "--to", "api", "--title", "second"}, {"ticket", "close", created.Ticket.ID}, {"doctor-state"}} {
		_, _, err := command(t, true, args...)
		if err == nil || !strings.Contains(err.Error(), "the records of project p") || !strings.Contains(err.Error(), "filter.planted.clean") {
			t.Errorf("%v on a records repo with a planted key: %v", args, err)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the planted filter ran")
	}
	// The control: git run the plain way in the records does run it.
	if !testutil.PlainStatus(t, p.Records("p"), marker) {
		t.Fatal("the control did not run the planted filter: the test proves nothing")
	}
	testutil.Git(t, p.Records("p"), "config", "--local", "--remove-section", "filter.planted")
	if out, _, err := command(t, false, "ticket", "list"); err != nil || !strings.Contains(out, "first") || strings.Contains(out, "second") {
		t.Errorf("with the key removed: %q, %v", out, err)
	}
}

// The same for a repository inside the records, which git would enter under
// that folder's own config.
func TestARecordsRepoThatHoldsARepositoryIsRefused(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	if err := vcs.Init(t.Context(), p.Records("p")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "first", "--level", "2"); err != nil {
		t.Fatal(err)
	}
	head := testutil.GitOut(t, p.Records("p"), "rev-parse", "HEAD")
	testutil.Git(t, p.Records("p"), "update-index", "--add", "--cacheinfo", "160000,"+head+",tickets/nested")
	for _, args := range [][]string{{"ticket", "list"}, {"ticket", "create", "--to", "api", "--title", "second"}} {
		_, _, err := command(t, true, args...)
		var se *vcs.SubmoduleError
		if !errors.As(err, &se) || se.Path != "tickets/nested" {
			t.Errorf("%v on a records repo that holds a repository: %v", args, err)
		}
	}
}

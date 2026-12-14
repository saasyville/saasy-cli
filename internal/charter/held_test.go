package charter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A settings template is given the project, the ticket prefix, this machine's
// folders, the records the session writes and the machine's, the actor as the
// Chief, the home folder, the grants that open writes alone, the floor's four
// lists, the pulls folder first of its reads, the defaults' three, and the render's own date, today's in UTC, each
// by its name; the layout, the repository, the Builder, and the ticket empty;
// its harness claudecode; and json and paths.
func TestASettingsTemplateIsGivenTheMachinesNamesTheFloorAndTheDefaults(t *testing.T) {
	t.Setenv("SAASY_ACTOR", "example")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: filepath.Join(base, "root")}
	grant, read := filepath.Join(base, "code"), filepath.Join(base, "library")
	for _, dir := range []string{p.Workspace("town"), p.Studio("town"), p.Architect("town"), p.Charter("town"), p.Records("town"), p.Pulls("town"), p.ConfigDir(), grant, read} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	grants := config.Project{ArchitectGrants: []string{grant}, ArchitectReads: []string{read}}.Grants()
	where := place{project: "town", home: base, root: p.Root, grants: grants}
	const text = `{"Project": {{json .Project}}, "TicketPrefix": {{json .TicketPrefix}}, "Root": {{json .Root}}, "Studio": {{json .Studio}},
"Workspace": {{json .Workspace}}, "Charter": {{json .Charter}}, "Records": {{json .Records}}, "DaemonRecords": {{json .DaemonRecords}},
"Chief": {{json .Chief}}, "Home": {{json .Home}}, "Grants": {{json .Grants}}, "Date": {{json .Date}},
"DenyWrite": {{json .Floor.DenyWrite}}, "DenyRead": {{json .Floor.DenyRead}}, "Deny": {{json .Floor.Deny}}, "Reads": {{json .Floor.Reads}},
"DefaultDeny": {{json .Defaults.Deny}}, "DefaultDenyRead": {{json .Defaults.DenyRead}}, "DefaultAsk": {{json .Defaults.Ask}},
"Layout": {{json .Layout}}, "Repo": {{json .Repo}}, "Builder": {{json .Builder}}, "Ticket": {{json .Ticket}},
"Harness": "{{if harness "claudecode" "h"}}claudecode{{end}}{{if harness "codex" "h"}}codex{{end}}", "Paths": {{json (paths .Charter .Grants)}}}`
	before := time.Now().UTC().Format(time.DateOnly)
	data, err := architectData(where, "tw", Architect{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := renderSettings([]byte(text), data)
	after := time.Now().UTC().Format(time.DateOnly)
	if err != nil {
		t.Fatalf("a settings template naming every name: %v", err)
	}
	var got struct {
		Project, TicketPrefix, Root, Studio, Workspace, Charter, Records string
		DaemonRecords, Chief, Home, Date, Repo, Harness                  string
		Grants, DenyWrite, DenyRead, Deny, Reads, Paths                  []string
		DefaultDeny, DefaultDenyRead, DefaultAsk                         []string
		Layout                                                           templates.Layout
		Builder                                                          templates.Builder
		Ticket                                                           templates.Ticket
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the render is not JSON: %v\n%s", err, out)
	}
	for name, pair := range map[string][2]string{
		"Project": {got.Project, "town"}, "TicketPrefix": {got.TicketPrefix, "tw"}, "Root": {got.Root, p.Root},
		"Studio": {got.Studio, p.Studio("town")}, "Workspace": {got.Workspace, p.Workspace("town")}, "Charter": {got.Charter, p.Charter("town")},
		"Records": {got.Records, p.ArchitectRecords("town")}, "DaemonRecords": {got.DaemonRecords, p.Records("town")},
		"Chief": {got.Chief, "example"}, "Home": {got.Home, base}, "Repo": {got.Repo, ""}, "Harness": {got.Harness, "claudecode"},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s is %q, want %q", name, pair[0], pair[1])
		}
	}
	if got.Date != before && got.Date != after {
		t.Errorf("Date is %q, want today's in UTC, %s", got.Date, after)
	}
	if !slices.Equal(got.Grants, []string{grant}) || !slices.Equal(got.Paths, []string{p.Charter("town"), grant}) {
		t.Errorf("Grants are %q and paths %q, want the grant alone, %s, and the charter before it", got.Grants, got.Paths, grant)
	}
	if !slices.Equal(got.Reads, []string{p.Pulls("town"), read}) || !slices.Contains(got.DenyWrite, read) || !slices.Contains(got.DenyWrite, p.Charter("town")) ||
		len(got.DenyRead) == 0 || !slices.Contains(got.Deny, "Edit(/"+p.Charter("town")+"/**)") {
		t.Errorf("the floor: reads %q, deny write %q, deny read %q, deny %q", got.Reads, got.DenyWrite, got.DenyRead, got.Deny)
	}
	defaults, err := policy.ArchitectDefaults(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(defaults.Ask) == 0 || !slices.Equal(got.DefaultDeny, defaults.Deny) || !slices.Equal(got.DefaultDenyRead, defaults.DenyRead) || !slices.Equal(got.DefaultAsk, defaults.Ask) {
		t.Errorf("the defaults: deny %q, deny read %q, ask %q", got.DefaultDeny, got.DefaultDenyRead, got.DefaultAsk)
	}
	if got.Layout != (templates.Layout{}) || got.Builder != (templates.Builder{}) || got.Ticket != (templates.Ticket{}) {
		t.Errorf("the layout, the Builder, or the ticket is set: %+v, %+v, %+v", got.Layout, got.Builder, got.Ticket)
	}
}

// No roster entry is the Chief's: a key whose role is chief is refused as a
// role saasy does not take.
func TestARosterEntryForTheChiefIsRefused(t *testing.T) {
	one := testutil.RosterEntry(builderKey)
	for _, kind := range []string{"code", "design"} {
		text := strings.Replace(strings.Replace(one, `role = "builder"`, `role = "chief"`, 1), `kind = "code"`, `kind = "`+kind+`"`, 1)
		if _, _, err := ParseRoster([]byte(text), time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)); err == nil || !strings.Contains(err.Error(), `role "chief" is not one saasy takes; it takes builder, architect, inspector`) {
			t.Errorf("an entry of role chief and kind %s: %v", kind, err)
		}
	}
}

// A consumer is a Builder on another repository: one on the producer's own
// repository is refused, named in the producer's consumers alone, since every
// table on one repository names the same consumers, or in both tables, as a
// Builder of its own consumers. A consumer on a repository it shares with
// another Builder is taken.
func TestABuilderOnTheProducersOwnRepositoryIsNoConsumer(t *testing.T) {
	table := func(name, repo, consumers string) string {
		return "[builders." + name + "]\nremote = \"git@example.invalid:org/" + repo + ".git\"\nharness = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"high\"\naccount = \"claude\"\n" + consumers
	}
	for name, c := range map[string]struct{ api, ops, want string }{
		"named by the producer alone": {`consumers = ["ops"]` + "\n", "", `builders "api" and "ops" are on one repository`},
		"named in both tables":        {`consumers = ["ops"]` + "\n", `consumers = ["ops"]` + "\n", `consumers lists "ops", the builder itself`},
	} {
		if _, err := Parse([]byte(head + table("api", "api", c.api) + table("ops", "api", c.ops))); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("a consumer on the producer's own repository, %s: %v; want %q", name, err, c.want)
		}
	}
	if c, err := Parse([]byte(head + table("api", "api", `consumers = ["web"]`+"\n") + table("web", "web", "") + table("web-ops", "web", ""))); err != nil || !slices.Equal(c.Builders["api"].Consumers, []string{"web"}) {
		t.Errorf("a consumer on a repository of two Builders: %v", err)
	}
}

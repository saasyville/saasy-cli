package config

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// loadFile and loadForInit read a config file written as writeConfig writes
// one, its folder the config root.
func loadFile(path string) (*Config, error)    { return load(path, filepath.Dir(path), false) }
func loadForInit(path string) (*Config, error) { return load(path, filepath.Dir(path), true) }

func TestDefaultValidates(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("Default() is invalid: %v", err)
	}
}

func TestLoadMissingFileSaysInit(t *testing.T) {
	_, err := loadFile(filepath.Join(t.TempDir(), "config.toml"))
	if err == nil || !strings.Contains(err.Error(), "saasy init") {
		t.Fatalf("want an error pointing at init, got %v", err)
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	path := writeConfig(t, "schema_version = 1\nlog_levl = \"info\"\n")
	_, err := loadFile(path)
	if err == nil || !strings.Contains(err.Error(), "log_levl") {
		t.Fatalf("want the unknown key named, got %v", err)
	}
}

// A project's table holds where its three repos come from, and nothing of the
// project's own.
func TestLoadRoundTrip(t *testing.T) {
	cfg := Default()
	cfg.Projects["p"] = Project{
		RecordsRemote: "git@example.invalid:org/p-records.git", StudioRemote: "",
		CharterRemote: "git@example.invalid:org/p-charter.git",
	}
	cfg.Projects["bare"] = Project{}

	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := loadFile(path)
	if err != nil {
		t.Fatalf("Load after Write: %v", err)
	}
	if !reflect.DeepEqual(got.Projects, cfg.Projects) {
		t.Errorf("projects = %+v, want %+v", got.Projects, cfg.Projects)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"ticket_prefix =", "builders"} {
		for _, line := range strings.Split(string(body), "\n") {
			if !strings.HasPrefix(line, "#") && strings.Contains(line, unwanted) {
				t.Errorf("a config in the new shape must not write %q: %q", unwanted, line)
			}
		}
	}
	if !strings.Contains(string(body), `charter_remote = "git@example.invalid:org/p-charter.git"`) {
		t.Errorf("the charter's remote should be written under its project, got:\n%s", body)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("config mode = %o, want 600", perm)
	}
	// Written whole or not at all: the file is moved into place, and nothing
	// is left beside it.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("the config's folder holds %d entries after a write, want the config alone (%v)", len(entries), err)
	}
	if err := Write(filepath.Join(t.TempDir(), "no-such-folder", "config.toml"), cfg); err == nil {
		t.Error("a write into a folder that is not there succeeded")
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"schema version", func(c *Config) { c.SchemaVersion = 2 }, "schema_version"},
		{"log level", func(c *Config) { c.LogLevel = "loud" }, "log_level"},
		{"a relative denied folder", func(c *Config) { c.DenyRead = []string{"data"} }, "deny_read"},
		{"a denied folder with a trailing slash", func(c *Config) { c.DenyRead = []string{"/data/"} }, "deny_read"},
		{"a denied folder with dot-dot", func(c *Config) { c.DenyRead = []string{"/data/../etc"} }, "deny_read"},
		{"the whole disk as a denied folder", func(c *Config) { c.DenyRead = []string{"/"} }, "deny_read"},
		{"a cap below zero", func(c *Config) { c.Daemon.MaxBuilderLanesPerMachine = -1 }, "max_builder_lanes_per_machine"},
		{"CI lanes below zero", func(c *Config) { c.Daemon.MaxCILanesPerMachine = -1 }, "max_ci_lanes_per_machine"},
		{"project name uppercase", func(c *Config) { c.Projects["Bad"] = Project{} }, "project name"},
		{"project name leading dash", func(c *Config) { c.Projects["-bad"] = Project{} }, "project name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Default()
			cfg.Projects["p"] = Project{}
			c.mutate(cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
}

func TestTicketPrefixIsHeldToItsForm(t *testing.T) {
	for _, prefix := range []string{"SV", "s", "abcdefghi", "", "1a", "s-v"} {
		if err := CheckTicketPrefix(prefix); err == nil || !strings.Contains(err.Error(), "ticket_prefix") {
			t.Errorf("prefix %q: want the prefix error, got %v", prefix, err)
		}
	}
	for _, prefix := range []string{"sv", "tw", "a1", "abcdefgh"} {
		if err := CheckTicketPrefix(prefix); err != nil {
			t.Errorf("prefix %q should be accepted: %v", prefix, err)
		}
	}
}

func TestBuildersValidateRejects(t *testing.T) {
	// ok is a builder with everything required; each case breaks one thing.
	ok := Builder{Remote: "r", Harness: VendorClaudeCode, Model: "claude-sonnet-5-5", Effort: "high"}
	builder := func(name string, change func(*Builder)) Builders {
		b := ok
		if change != nil {
			change(&b)
		}
		return Builders{name: b}
	}
	one, two := ok, ok
	one.Remote, two.Remote = "git@github.com:acme/api.git", "https://github.com/other/api"
	cases := []struct {
		name     string
		builders Builders
		want     string
	}{
		{"builder name with a path", builder("../o", nil), "builder name"},
		{"builder name uppercase", builder("Api", nil), "builder name"},
		// The role names are reserved as addressees.
		{"builder named architect", builder("architect", nil), "role name"},
		{"builder named mayor", builder("mayor", nil), "role name"},
		{"builder named inspector", builder("inspector", nil), "role name"},
		// The run command's own author name.
		{"builder named saasy", builder("saasy", nil), "writes its own records under"},
		{"builder missing remote", builder("o", func(b *Builder) { b.Remote = "" }), "remote"},
		{"builder bad harness", builder("o", func(b *Builder) { b.Harness = "gemini" }), `harness "gemini" must be`},
		{"builder remote with no repo name", builder("o", func(b *Builder) { b.Remote = "git@host:org/.git" }), "repo name"},
		// No default stands behind a builder's model and effort.
		{"builder with no model", builder("o", func(b *Builder) { b.Model = "" }), "model must be set"},
		{"builder with no effort", builder("o", func(b *Builder) { b.Effort = "" }), "effort must be set, one of low, medium, high, xhigh, max"},
		{"builder model that would be read as a flag", builder("o", func(b *Builder) { b.Model = "--bare" }), `model "--bare"`},
		{"builder effort the vendor does not list", builder("o", func(b *Builder) { b.Effort = "hihg" }), `effort "hihg" is not one claudecode accepts`},
		{"builder effort that is the workflow toggle", builder("o", func(b *Builder) { b.Effort = "ultracode" }), `effort "ultracode"`},
		{"codex builder with no effort", builder("o", func(b *Builder) { b.Harness = VendorCodex; b.Effort = "" }), "effort must be set, one of low, medium, high, xhigh, max. saasy has no default"},
		{"builder of a kind there is not", builder("o", func(b *Builder) { b.Kind = "mayor" }), "kind"},
		// Two repositories whose remotes end in one name, naming both and the
		// folder.
		{"two builders on two repos of one name", Builders{"one": one, "two": two}, `builders "one" and "two" are on different repositories, git@github.com:acme/api.git and https://github.com/other/api, whose remotes end in one name, api: the daemon keeps one checkout per repository, in a folder of that name (checkouts/api)`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.builders.Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
	if err := builder("o", nil).Validate(); err != nil {
		t.Fatalf("the baseline builder should validate: %v", err)
	}
	for _, kind := range []string{KindCode, KindIntegration, KindContracts} {
		if err := builder("o", func(b *Builder) { b.Kind = kind }).Validate(); err != nil {
			t.Errorf("kind %q should validate: %v", kind, err)
		}
	}
	// Codex's effort levels are low to max, ultra refused (runner's
	// TestACodexBuilderRunsAtLowToMax); a codex Builder names its account
	// (TestABuilderNamesItsAccount).
	if err := builder("o", func(b *Builder) { b.Harness = VendorCodex; b.Effort = "max"; b.Account = "plan" }).Validate(); err != nil {
		t.Fatalf("a codex builder with a model and an effort should validate: %v", err)
	}
}

// The Chief's role is chief, a note's addressee and a name no Builder takes;
// its old name, mayor, stays reserved, since old records hold it, and is no
// addressee.
func TestTheChiefsNameAndItsOldOneAreReserved(t *testing.T) {
	if RoleChief != "chief" || OldRoleChief != "mayor" {
		t.Fatalf("the Chief's role is %q and its old name %q, want chief and mayor", RoleChief, OldRoleChief)
	}
	for _, name := range []string{"chief", "mayor"} {
		if !Reserved(name) {
			t.Errorf("%q is not reserved", name)
		}
		b := Builders{name: {Remote: "r", Harness: VendorClaudeCode, Model: "claude-sonnet-5-5", Effort: "high"}}
		if err := b.Validate(); err == nil || !strings.Contains(err.Error(), "role name") {
			t.Errorf("a Builder named %q: want a role name refused, got %v", name, err)
		}
	}
	if !slices.Equal(NoteAddressees, []string{RoleArchitect, "chief"}) {
		t.Errorf("a note's roles are %v, want architect and chief", NoteAddressees)
	}
}

// Two Builders whose remotes name one repository, one by ssh and one by
// https, their owner's letter case differing, are taken and are one
// repository (OnRepository), a third on another repository apart; one
// repository whose name two remotes spell in two cases is refused, since its
// checkout's folder is that name; and two repositories whose remotes end in
// one name, in any letter case, are refused, naming both Builders, both
// remotes, and the folder. The key is vcs's test of this name, the shared
// checkout's and the tags' charter's and vcs's integration rows.
func TestSeveralBuildersOnOneRepository(t *testing.T) {
	b := func(remote string) Builder {
		return Builder{Remote: remote, Harness: VendorClaudeCode, Model: "claude-fable-5-1", Effort: "high"}
	}
	bs := Builders{"one": b("git@github.com:acme/api.git"), "two": b("https://github.com/Acme/api"), "web": b("git@github.com:acme/web.git")}
	if err := bs.Validate(); err != nil {
		t.Fatalf("one repository named two ways: %v", err)
	}
	if on := bs.OnRepository("two"); !slices.Equal(on, []string{"one", "two"}) {
		t.Errorf("the Builders on two's repository: %v", on)
	}
	if on := bs.OnRepository("web"); !slices.Equal(on, []string{"web"}) || bs.OnRepository("ghost") != nil {
		t.Errorf("the Builders on web's repository: %v; a name not registered: %v", on, bs.OnRepository("ghost"))
	}
	for name, c := range map[string]struct {
		two  string
		want string
	}{
		"one repository, its name spelled twice":  {"https://github.com/acme/API", `builders "one" and "two" are on one repository, and their remotes, git@github.com:acme/api.git and https://github.com/acme/API, spell its name api and API: the daemon's checkout of it is a folder of that name`},
		"two repositories, one name":              {"git@github.com:other/api.git", `builders "one" and "two" are on different repositories, git@github.com:acme/api.git and git@github.com:other/api.git, whose remotes end in one name, api`},
		"two repositories, one name in two cases": {"git@github.com:other/API.git", `builders "one" and "two" are on different repositories, git@github.com:acme/api.git and git@github.com:other/API.git, whose remotes end in one name, API: the daemon keeps one checkout per repository, in a folder of that name (checkouts/API)`},
	} {
		if err := (Builders{"one": b("git@github.com:acme/api.git"), "two": b(c.two)}).Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
}

// A machine's own list of folders no builder session may read.
func TestLoadReadsDenyRead(t *testing.T) {
	path := writeConfig(t, "schema_version = 1\ndeny_read = [\"/data\", \"/opt/customers\"]\n")
	cfg, err := loadFile(path)
	if err != nil || len(cfg.DenyRead) != 2 || cfg.DenyRead[0] != "/data" || cfg.DenyRead[1] != "/opt/customers" {
		t.Fatalf("deny_read = %v, %v", cfg, err)
	}
	if got := (Paths{Root: "/home/mayor/.saasy"}).Cache("town"); got != "/home/mayor/.saasy/projects/town/cache" {
		t.Errorf("a project's cache is under the project, got %s", got)
	}
}

// The daemon's cap is the machine's, under [daemon]; two when the file does
// not say; zero is refused as a cap, since a daemon that starts no run is not
// what anyone wrote it for.
func TestTheDaemonsCapIsTheMachines(t *testing.T) {
	cfg, err := loadFile(writeConfig(t, "schema_version = 1\n"))
	if err != nil || cfg.Daemon.Cap() != DefaultMaxBuilderLanesPerMachine {
		t.Fatalf("with no [daemon] table: cap %d, %v", cfg.Daemon.Cap(), err)
	}
	cfg, err = loadFile(writeConfig(t, "schema_version = 1\n[daemon]\nmax_builder_lanes_per_machine = 3\n"))
	if err != nil || cfg.Daemon.Cap() != 3 {
		t.Fatalf("with max_builder_lanes_per_machine = 3: %+v, %v", cfg, err)
	}
	for _, text := range []string{"max_builder_lanes_per_machine = 0", "max_builder_lanes_per_machine = -1"} {
		if _, err := loadFile(writeConfig(t, "schema_version = 1\n[daemon]\n"+text+"\n")); err == nil || !strings.Contains(err.Error(), "max_builder_lanes_per_machine") {
			t.Errorf("%s: %v", text, err)
		}
	}
	if _, err := loadFile(writeConfig(t, "schema_version = 1\n[daemon]\nmax_run = 2\n")); err == nil || !strings.Contains(err.Error(), "does not know") {
		t.Errorf("a misspelled key: %v", err)
	}
	// Written back as it was read: a cap survives a rewrite of the file.
	path := writeConfig(t, "schema_version = 1\n[daemon]\nmax_builder_lanes_per_machine = 3\n")
	cfg, _ = loadFile(path)
	if err := Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	if cfg, err = loadFile(path); err != nil || cfg.Daemon.Cap() != 3 {
		t.Fatalf("after a rewrite: %+v, %v", cfg, err)
	}
}

// The number of CI lanes is the machine's, under [daemon]: one when the file
// does not say, refused at zero and below, kept by a rewrite, and shown in the
// starter config.
func TestTheNumberOfCILanesIsTheMachines(t *testing.T) {
	cfg, err := loadFile(writeConfig(t, "schema_version = 1\n"))
	if err != nil || cfg.Daemon.CILanes() != 1 {
		t.Fatalf("with no [daemon] table: %+v, %v", cfg, err)
	}
	for _, text := range []string{"max_ci_lanes_per_machine = 0", "max_ci_lanes_per_machine = -1"} {
		if _, err := loadFile(writeConfig(t, "schema_version = 1\n[daemon]\n"+text+"\n")); err == nil || !strings.Contains(err.Error(), "daemon.max_ci_lanes_per_machine is") || !strings.Contains(err.Error(), "above zero") {
			t.Errorf("%s: %v", text, err)
		}
	}
	path := writeConfig(t, "schema_version = 1\n[daemon]\nmax_ci_lanes_per_machine = 2\n")
	if cfg, err = loadFile(path); err != nil || cfg.Daemon.CILanes() != 2 || cfg.Daemon.Cap() != DefaultMaxBuilderLanesPerMachine {
		t.Fatalf("with max_ci_lanes_per_machine = 2: %+v, %v", cfg, err)
	}
	if err := Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	if cfg, err = loadFile(path); err != nil || cfg.Daemon.CILanes() != 2 {
		t.Fatalf("after a rewrite: %+v, %v", cfg, err)
	}
	if !strings.Contains(configHeader, "#   max_ci_lanes_per_machine = 1\n") {
		t.Error("the starter config does not show the setting with its default")
	}
}

// The config's header names, beside each of the machine's two numbers of lanes,
// the command that changes it.
func TestTheHeaderNamesTheCommandThatChangesTheNumbersOfLanes(t *testing.T) {
	_, builders, _ := strings.Cut(configHeader, "#   max_builder_lanes_per_machine = 2\n")
	builders, ci, found := strings.Cut(builders, "#   max_ci_lanes_per_machine = 1\n")
	ci, _, ends := strings.Cut(ci, "# [after_hours]")
	if !found || !ends {
		t.Fatalf("the header does not show the two numbers in their order:\n%s", configHeader)
	}
	for what, about := range map[string]string{"the machine Builder lanes": builders, "the CI lanes": ci} {
		testutil.SaysEach(t, "the header on "+what, about, "`saasy lanes set` changes it")
	}
}

// A config that holds the cap's old key is refused under a code of its own,
// with a hint that names the key that takes its place and says what that one
// counts; and the config's header names the new key alone.
func TestTheDaemonsOldCapIsRefusedNamingTheNewOne(t *testing.T) {
	path := writeConfig(t, "schema_version = 1\n[daemon]\nmax_runs = 3\n")
	_, err := loadFile(path)
	if err == nil {
		t.Fatal("max_runs = 3 is read")
	}
	refusal := cli.ValuesOf(err)
	if refusal.Code != CodeDaemonMaxRunsRetired || !strings.Contains(refusal.Message, path) || !strings.Contains(refusal.Message, "daemon.max_runs") ||
		!strings.Contains(refusal.Hint, "max_builder_lanes_per_machine") || !strings.Contains(refusal.Hint, "projects together") {
		t.Errorf("the refusal is %+v", refusal)
	}
	if strings.Contains(err.Error(), "does not know") {
		t.Errorf("the old key is refused as one never heard of: %v", err)
	}
	if strings.Contains(configHeader, "max_runs") || !strings.Contains(configHeader, "max_builder_lanes_per_machine = 2") {
		t.Error("the config's header does not name the new key alone")
	}
}

// The [hosts] table names each host by the name a remote gives it, with its
// kind, its identity, and for a github host in app mode the App's client ID,
// and nothing else. It is read with the rest of the file, kept by a rewrite,
// and checked at load. A file with none is read as github.com in token mode
// and rewritten with none.
func TestTheHostsTableIsReadKeptAndChecked(t *testing.T) {
	path := writeConfig(t, "schema_version = 1\n")
	cfg, err := loadFile(path)
	if err != nil || cfg.Hosts != nil {
		t.Fatalf("with no hosts table: %+v, %v", cfg, err)
	}
	if got := cfg.CodeHosts(); !reflect.DeepEqual(got, map[string]Host{"github.com": {Kind: "github", Identity: "token"}}) {
		t.Errorf("with no hosts table, the hosts are %+v", got)
	}
	if err := Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, "#") && strings.Contains(line, "hosts") {
			t.Errorf("a rewrite of a file with no hosts table writes one: %q", line)
		}
	}
	if !strings.Contains(string(body), "# With no hosts table, github.com in token mode is the one host") {
		t.Errorf("the config's comment does not say what no hosts table means:\n%s", body)
	}

	const table = "schema_version = 1\n" +
		"[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \"Iv23liAbC.12_x-y\"\n" +
		"[hosts.\"gitlab.example.org\"]\nkind = \"gitlab\"\nidentity = \"token\"\n" +
		"[hosts.ghe]\nkind = \"github\"\nidentity = \"token\"\n"
	want := map[string]Host{
		"github.com":         {Kind: HostGitHub, Identity: IdentityApp, AppClientID: "Iv23liAbC.12_x-y"},
		"gitlab.example.org": {Kind: HostGitLab, Identity: IdentityToken},
		"ghe":                {Kind: HostGitHub, Identity: IdentityToken},
	}
	path = writeConfig(t, table)
	cfg, err = loadFile(path)
	if err != nil || !reflect.DeepEqual(cfg.Hosts, want) || !reflect.DeepEqual(cfg.CodeHosts(), want) {
		t.Fatalf("the table as read: %+v, %v", cfg, err)
	}
	// Kept by a rewrite, as every command that rewrites the file makes one:
	// it loads the file, changes its own part, and writes the whole back.
	cfg.Daemon.MaxBuilderLanesPerMachine = 3
	if err := Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	if cfg, err = loadFile(path); err != nil || !reflect.DeepEqual(cfg.Hosts, want) || cfg.Daemon.MaxBuilderLanesPerMachine != 3 {
		t.Fatalf("after a rewrite: %+v, %v", cfg, err)
	}
	if body, _ := os.ReadFile(path); !strings.Contains(string(body), `[hosts."github.com"]`) {
		t.Errorf("a host's name is written in quotes:\n%s", body)
	}
	if got := HostNames(want); strings.Join(got, " ") != "ghe github.com gitlab.example.org" {
		t.Errorf("the names in order: %v", got)
	}

	for name, c := range map[string]struct{ body, want string }{
		"a name in capitals":            {`[hosts."GitHub.com"]` + "\nkind = \"github\"\nidentity = \"token\"\n", `hosts."GitHub.com": "GitHub.com" is not a host's name as a remote gives it`},
		"a name with a port":            {`[hosts."github.com:22"]` + "\nkind = \"github\"\nidentity = \"token\"\n", "is not a host's name as a remote gives it"},
		"a name with an underscore":     {`[hosts."git_hub.com"]` + "\nkind = \"github\"\nidentity = \"token\"\n", "is not a host's name as a remote gives it"},
		"a name ending in a dot":        {`[hosts."github.com."]` + "\nkind = \"github\"\nidentity = \"token\"\n", "is not a host's name as a remote gives it"},
		"a name not quoted":             {"[hosts.github.com]\nkind = \"github\"\nidentity = \"token\"\n", `written in quotes, as in [hosts."github.com"]`},
		"a kind there is not":           {`[hosts."bitbucket.org"]` + "\nkind = \"bitbucket\"\nidentity = \"token\"\n", `kind "bitbucket" is not one saasy knows; it is github or gitlab`},
		"no kind":                       {`[hosts."github.com"]` + "\nidentity = \"token\"\n", `kind "" is not one saasy knows`},
		"an identity there is not":      {`[hosts."github.com"]` + "\nkind = \"github\"\nidentity = \"user\"\n", `identity "user" is not one saasy knows; it is app`},
		"no identity":                   {`[hosts."github.com"]` + "\nkind = \"github\"\n", `identity "" is not one saasy knows`},
		"app mode with no client ID":    {`[hosts."github.com"]` + "\nkind = \"github\"\nidentity = \"app\"\n", "app mode needs app_client_id"},
		"a client ID in token mode":     {`[hosts."github.com"]` + "\nkind = \"github\"\nidentity = \"token\"\napp_client_id = \"Iv23li\"\n", "app_client_id is read for a github host in app mode alone"},
		"a client ID on a gitlab host":  {`[hosts."gitlab.com"]` + "\nkind = \"gitlab\"\nidentity = \"token\"\napp_client_id = \"Iv23li\"\n", "app_client_id is read for a github host in app mode alone"},
		"app mode on a gitlab host":     {`[hosts."gitlab.com"]` + "\nkind = \"gitlab\"\nidentity = \"app\"\napp_client_id = \"Iv23li\"\n", "a gitlab host has no App identity"},
		"a client ID that is not one":   {`[hosts."github.com"]` + "\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \"Iv23li \\n\"\n", `app_client_id "Iv23li \n" is not a client ID`},
		"an OAuth App's client ID":      {`[hosts."github.com"]` + "\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \"Ov23liAbCdEf01234567\"\n", `app_client_id "Ov23liAbCdEf01234567" is not a client ID: a GitHub App's begins with Iv`},
		"a client secret":               {`[hosts."github.com"]` + "\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \"0123456789abcdef0123456789ABCDEF01234567\"\n", "app_client_id holds forty hexadecimal digits, the form of an App's client secret, not of its client ID, and is not repeated here"},
		"a key the table does not have": {`[hosts."github.com"]` + "\nkind = \"github\"\nidentity = \"token\"\ntoken = \"ghp_x\"\n", `keys saasy does not know: hosts."github.com".token. A host's table holds kind, identity, app_client_id, publisher_app_client_id, and reviewer_app_client_id and nothing else`},
		"a key in capitals":             {`[hosts."github.com"]` + "\nKind = \"github\"\nidentity = \"token\"\n", "written with a capital letter"},
		"the table in capitals":         {`[Hosts."github.com"]` + "\nkind = \"github\"\nidentity = \"token\"\n", "written with a capital letter"},
		"a table with no host":          {"[hosts]\n", "[hosts] names no host"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadFile(writeConfig(t, "schema_version = 1\n"+c.body))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error holding %q, got %v", c.want, err)
			}
			if strings.Contains(err.Error(), "0123456789abcdef0123456789ABCDEF01234567") {
				t.Errorf("the refusal repeats what may be a client secret: %v", err)
			}
		})
	}
	// A Config made in code is held to the same.
	cfg = Default()
	cfg.Hosts = map[string]Host{"github.com": {Kind: HostGitHub, Identity: IdentityApp}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "app mode needs app_client_id") {
		t.Errorf("a table made in code: %v", err)
	}
}

// The publishing App's client ID sits beside the Builders' App's on a github
// host, in either identity, is held to a client ID's form as app_client_id
// is, and is refused on a gitlab host and where it names the Builders' App
// itself. A host without it has no publishing App, and a rewrite keeps it.
func TestThePublishingAppsClientIDIsCheckedAsTheBuildersAppsIs(t *testing.T) {
	const (
		builders  = "Iv23liBuildersApp0001"
		publisher = "Iv23liPublishingApp001"
	)
	github := func(identity, more string) string {
		body := "schema_version = 1\n[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"" + identity + "\"\n"
		if identity == IdentityApp {
			body += "app_client_id = \"" + builders + "\"\n"
		}
		return body + more
	}
	for name, c := range map[string]struct {
		body string
		want Host
	}{
		"beside the Builders' App": {github(IdentityApp, "publisher_app_client_id = \""+publisher+"\"\n"), Host{Kind: HostGitHub, Identity: IdentityApp, AppClientID: builders, PublisherAppClientID: publisher}},
		"in token mode":            {github(IdentityToken, "publisher_app_client_id = \""+publisher+"\"\n"), Host{Kind: HostGitHub, Identity: IdentityToken, PublisherAppClientID: publisher}},
		"an older App's form":      {github(IdentityToken, "publisher_app_client_id = \"Iv1.0123456789abcdef\"\n"), Host{Kind: HostGitHub, Identity: IdentityToken, PublisherAppClientID: "Iv1.0123456789abcdef"}},
		"none":                     {github(IdentityApp, ""), Host{Kind: HostGitHub, Identity: IdentityApp, AppClientID: builders}},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, c.body)
			cfg, err := loadFile(path)
			if err != nil || !reflect.DeepEqual(cfg.Hosts["github.com"], c.want) {
				t.Fatalf("read: %+v, %v; want %+v", cfg, err, c.want)
			}
			if err := Write(path, cfg); err != nil {
				t.Fatal(err)
			}
			if cfg, err = loadFile(path); err != nil || !reflect.DeepEqual(cfg.Hosts["github.com"], c.want) {
				t.Errorf("after a rewrite: %+v, %v", cfg, err)
			}
			body, _ := os.ReadFile(path)
			written := false
			for _, line := range strings.Split(string(body), "\n") {
				line = strings.TrimSpace(line)
				written = written || !strings.HasPrefix(line, "#") && strings.HasPrefix(line, "publisher_app_client_id = ")
			}
			if written != (c.want.PublisherAppClientID != "") {
				t.Errorf("the key written %v, want %v:\n%s", written, c.want.PublisherAppClientID != "", body)
			}
		})
	}
	secret := strings.Repeat("0123456789abcdef", 2) + "01234567"
	for name, c := range map[string]struct{ body, want string }{
		"not a client ID":           {github(IdentityToken, "publisher_app_client_id = \"Iv23li \\n\"\n"), `publisher_app_client_id "Iv23li \n" is not a client ID: a GitHub App's begins with Iv`},
		"an OAuth App's client ID":  {github(IdentityApp, "publisher_app_client_id = \"Ov23liAbCdEf01234567\"\n"), `publisher_app_client_id "Ov23liAbCdEf01234567" is not a client ID`},
		"a client secret":           {github(IdentityToken, "publisher_app_client_id = \""+secret+"\"\n"), "publisher_app_client_id holds forty hexadecimal digits, the form of an App's client secret, not of its client ID, and is not repeated here"},
		"the Builders' App's own":   {github(IdentityApp, "publisher_app_client_id = \""+builders+"\"\n"), "publisher_app_client_id is app_client_id, the Builders' App's: the publishing App is an App of its own, installed on the public repository and never on a Builder's, so that no run's token reaches a public repository. Register a second App, with Contents write and Metadata read, and Workflows write where the code holds workflow files, and put its client ID here"},
		"on a gitlab host":          {"schema_version = 1\n[hosts.\"gitlab.com\"]\nkind = \"gitlab\"\nidentity = \"token\"\npublisher_app_client_id = \"" + publisher + "\"\n", "publisher_app_client_id is read for a github host alone"},
		"a key in capitals":         {github(IdentityToken, "Publisher_App_Client_ID = \""+publisher+"\"\n"), "written with a capital letter"},
		"a key the table lacks yet": {github(IdentityToken, "publisher_key = \"x\"\n"), "A host's table holds kind, identity, app_client_id, publisher_app_client_id, and reviewer_app_client_id and nothing else"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadFile(writeConfig(t, c.body))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error holding %q, got %v", c.want, err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the refusal repeats what may be a client secret: %v", err)
			}
		})
	}
	// A Config made in code is held to the same.
	cfg := Default()
	cfg.Hosts = map[string]Host{"github.com": {Kind: HostGitHub, Identity: IdentityApp, AppClientID: builders, PublisherAppClientID: builders}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "is app_client_id, the Builders' App's") {
		t.Errorf("a table made in code: %v", err)
	}
}

const legacyConfig = "schema_version = 1\n[projects.p]\nticket_prefix = \"sv\"\nrecords_remote = \"git@example.invalid:org/p-records.git\"\n" +
	"[projects.p.builders.b]\nremote = \"r\"\nvendor = \"claudecode\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"medium\"\n"

// A builder run loads no vendor settings file but its generated one, and a
// config that still asks for one is told so, not silently obeyed or silently
// ignored.
func TestLoadRefusesSettingSources(t *testing.T) {
	path := writeConfig(t, legacyConfig+"setting_sources = [\"project\"]\n")
	_, err := loadFile(path)
	if err == nil || !strings.Contains(err.Error(), "projects.p.builders.b.setting_sources") || !strings.Contains(err.Error(), "no longer reads") {
		t.Fatalf("want the removed key named with the reason, got %v", err)
	}
}

// The legacy read refuses a Builder's cap written as zero, as the charter's
// own read does, so that `charter init` never commits a charter that read
// refuses; a cap above zero is read.
func TestALegacyCapWrittenAsZeroIsRefused(t *testing.T) {
	caps := func(line string) string {
		return strings.Replace(legacyConfig, "effort = \"medium\"\n", "effort = \"medium\"\n[projects.p.builders.b.caps]\n"+line+"\n", 1)
	}
	if _, err := loadForInit(writeConfig(t, caps("max_turns = 0"))); err == nil || !strings.Contains(err.Error(), `project "p", builder "b": caps.max_turns is zero`) {
		t.Errorf("a cap written as zero: %v", err)
	}
	cfg, err := loadForInit(writeConfig(t, caps("max_turns = 400")))
	if err != nil || cfg.Projects["p"].LegacyBuilders["b"].Caps.MaxTurns != 400 {
		t.Errorf("a cap above zero: %v", err)
	}
}

func TestLoadExplainsTheOldBuildersTable(t *testing.T) {
	path := writeConfig(t, "schema_version = 1\n[projects.p]\n[builders.b]\nproject = \"p\"\nremote = \"r\"\nvendor = \"codex\"\n")
	_, err := loadFile(path)
	if err == nil || !strings.Contains(err.Error(), "charter.toml") {
		t.Fatalf("want the charter named as where builders are registered, got %v", err)
	}
}

// What is the project's own is in its charter, and a config that holds it is
// refused by every command but the one that moves it.
func TestLoadRefusesWhatMovedToTheCharter(t *testing.T) {
	for name, body := range map[string]string{
		"a ticket prefix and a builder": legacyConfig,
		"a ticket prefix alone":         "schema_version = 1\n[projects.p]\nticket_prefix = \"sv\"\n",
		"an empty ticket prefix":        "schema_version = 1\n[projects.p]\nticket_prefix = \"\"\n",
		"an empty builders table":       "schema_version = 1\n[projects.p]\n[projects.p.builders]\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadFile(writeConfig(t, body))
			if err == nil || !strings.Contains(err.Error(), "saasy charter init --project p") || !strings.Contains(err.Error(), "under project p") {
				t.Fatalf("want a refusal that names the project and `saasy charter init`, got %v", err)
			}
		})
	}

	// The decoder reads a key whatever its case, so a moved key in another
	// case is refused too, by either loader: it would be read and not seen,
	// and the next rewrite of the file would write it back in lower case.
	for name, body := range map[string]string{
		"the prefix with a capital":   strings.Replace(legacyConfig, "ticket_prefix", "Ticket_Prefix", 1),
		"the builders with a capital": strings.Replace(legacyConfig, "[projects.p.builders.b]", "[projects.p.Builders.b]", 1),
		"a machine's key":             "schema_version = 1\nLog_Level = \"debug\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			for _, load := range []func(string) (*Config, error){loadFile, loadForInit} {
				if _, err := load(writeConfig(t, body)); err == nil || !strings.Contains(err.Error(), "written with a capital letter") {
					t.Fatalf("want the key refused for its case, got %v", err)
				}
			}
		})
	}

	cfg, err := loadForInit(writeConfig(t, legacyConfig))
	if err != nil {
		t.Fatalf("the command that moves the keys reads them: %v", err)
	}
	p := cfg.Projects["p"]
	if !p.Legacy() || p.LegacyTicketPrefix != "sv" || p.RecordsRemote != "git@example.invalid:org/p-records.git" {
		t.Errorf("the project as read for init = %+v", p)
	}
	if b := p.LegacyBuilders["b"]; b.Remote != "r" || b.Kind != KindCode {
		t.Errorf("the builder as read for init = %+v, want its kind defaulted to %q", b, KindCode)
	}
	// What is about to be moved is held to the rules it had.
	for name, c := range map[string]struct{ from, to, want string }{
		"a bad prefix":            {`ticket_prefix = "sv"`, `ticket_prefix = "SV"`, "ticket_prefix"},
		"a builder with no model": {"model = \"claude-sonnet-5-5\"\n", "", "model must be set"},
		"a limit written as zero": {"effort = \"medium\"\n", "effort = \"medium\"\n[projects.p.builders.b.limits]\nmax_turns = 0\n", "limits.max_turns is zero"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadForInit(writeConfig(t, strings.Replace(legacyConfig, c.from, c.to, 1)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
	// A config in the new shape loads the same either way.
	fresh := writeConfig(t, "schema_version = 1\n[projects.p]\ncharter_remote = \"/srv/git/c.git\"\n")
	for _, load := range []func(string) (*Config, error){loadFile, loadForInit} {
		cfg, err := load(fresh)
		if err != nil || cfg.Projects["p"].Legacy() || cfg.Projects["p"].CharterRemote != "/srv/git/c.git" {
			t.Errorf("a config in the new shape: %+v, %v", cfg, err)
		}
	}
	// A remote is a URL or an absolute path: one that would mean another
	// folder from wherever saasy is started is refused by either loader.
	for _, key := range []string{"records_remote", "studio_remote", "charter_remote"} {
		relative := writeConfig(t, "schema_version = 1\n[projects.p]\n"+key+" = \"town/c.git\"\n")
		for _, load := range []func(string) (*Config, error){loadFile, loadForInit} {
			if _, err := load(relative); err == nil || !strings.Contains(err.Error(), `project "p", `+key) || !strings.Contains(err.Error(), "neither a URL") {
				t.Errorf("a relative %s: %v", key, err)
			}
		}
	}
}

// A grant opens a folder of this machine to the Architect's session, and none
// may reach the config root, which the workspace's settings close above their
// floor. Judged by the path as written and by the folder it leads to, so a
// link to the root or a spelling the disk takes for it is refused too.
func TestAGrantMayNotReachTheConfigRoot(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".saasy")
	if err := os.MkdirAll(filepath.Join(root, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	code := filepath.Join(home, "code")
	if err := os.Mkdir(code, 0o755); err != nil {
		t.Fatal(err)
	}
	// A link beside the root that leads into it, and one that leads to it.
	inside := filepath.Join(home, "inside")
	if err := os.Symlink(filepath.Join(root, "projects"), inside); err != nil {
		t.Fatal(err)
	}
	atRoot := filepath.Join(home, "atroot")
	if err := os.Symlink(root, atRoot); err != nil {
		t.Fatal(err)
	}
	load := func(grant string) error {
		path := filepath.Join(root, "config.toml")
		body := "schema_version = 1\nlog_level = \"info\"\n[projects.p]\nrecords_remote = \"\"\nstudio_remote = \"\"\ncharter_remote = \"\"\narchitect_grants = [" + strconvQuote(grant) + "]\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadFile(path)
		return err
	}
	if err := load(code); err != nil {
		t.Fatalf("a folder beside the root is a grant: %v", err)
	}
	for _, bad := range []struct{ grant, want string }{
		{root, "is the config root"},
		{filepath.Join(root, "projects"), "lies inside the config root"},
		{home, "holds the config root"},
		{"/", "not the whole disk"},
		{"relative/path", "absolute path"},
		{root + "/", "written plainly"},
		{home + "/code/../.saasy", "written plainly"},
		{inside, "lies inside the config root"},
		{atRoot, "is the config root"},
	} {
		err := load(bad.grant)
		if err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("grant %q: want %q, got %v", bad.grant, bad.want, err)
		}
	}
	// A Config built in code knows no root, so a grant cannot be judged.
	cfg := Default()
	cfg.Projects["p"] = Project{ArchitectGrants: []string{code}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "not known") {
		t.Fatalf("want a grant refused with no root to judge it against, got %v", err)
	}
}

func strconvQuote(s string) string { return "\"" + strings.ReplaceAll(s, "\\", "\\\\") + "\"" }

// The accounts table's keys are checked, a codex Builder names its account
// and a claudecode Builder none, and the credentials folder is a clean
// absolute path or the root's own. What charter status says of an account
// this machine lacks is the charter package's test of this name.
func TestABuilderNamesItsAccount(t *testing.T) {
	head := "schema_version = 1\n"
	cfg, err := loadFile(writeConfig(t, head+"credentials_dir = \"/srv/creds\"\n[accounts.openai.plan]\nkind = \"api_key\"\nsecret = \"PLAN_OPENAI_KEY\"\n[accounts.openai.key]\nkind = \"api_key\"\nsecret = \"OPENAI_API_KEY\"\n"))
	if err != nil || cfg.Accounts["openai"]["plan"].Secret != "PLAN_OPENAI_KEY" || cfg.Accounts["openai"]["key"].Secret != "OPENAI_API_KEY" || cfg.Credentials(Paths{Root: "/r"}) != "/srv/creds" {
		t.Fatalf("the accounts table: %+v, %v", cfg, err)
	}
	if got := Default().Credentials(Paths{Root: "/r"}); got != "/r/credentials" {
		t.Errorf("the default folder is %s", got)
	}
	for body, want := range map[string]string{
		"credentials_dir = \"creds\"\n":                                                    "credentials_dir \"creds\" must be the absolute path",
		"credentials_dir = \"/srv/creds/\"\n":                                              "written plainly",
		"[accounts.openai.Plan]\nkind = \"api_key\"\nsecret = \"K\"\n":                     "written with a capital letter",
		"[accounts.openai.9plan]\nkind = \"api_key\"\nsecret = \"K\"\n":                    "account name \"9plan\"",
		"[accounts.anthropic.plan]\nkind = \"chatgpt\"\n":                                  "server \"anthropic\" with kind \"chatgpt\" is not a pair saasy knows",
		"[accounts.openai.plan]\nkind = \"plan\"\n":                                        "with kind \"plan\" is not a pair saasy knows",
		"[accounts.openai.plan]\nkind = \"api_key\"\n":                                     "names its secret",
		"[accounts.openai.plan]\nkind = \"api_key\"\nsecret = \"K\"\naccount_id = \"a\"\n": "keys saasy does not know: accounts.openai.plan.account_id",
		"[accounts.openai.plan]\nkind = \"api_key\"\nsecret = \"K\"\nemail = \"a@b\"\n":    "keys saasy does not know: accounts.openai.plan.email",
	} {
		if _, err := loadFile(writeConfig(t, head+body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", body, want, err)
		}
	}

	ok := Builder{Remote: "r", Harness: VendorCodex, Model: "gpt-6-astra", Effort: "max", Account: "plan"}
	if err := (Builders{"api": ok}).Validate(); err != nil {
		t.Errorf("a codex Builder that names its account: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*Builder)
		want   string
	}{
		"a codex Builder with no account":      {func(b *Builder) { b.Account = "" }, `a Builder names its account, account = "<name>"`},
		"a codex Builder's account misspelled": {func(b *Builder) { b.Account = "Plan" }, `account "Plan" must be`},
		// A claudecode Builder names its account too, its name held as a
		// codex Builder's is (TestAClaudeBuilderNamesItsAccount).
		"a claudecode Builder's account misspelled": {func(b *Builder) { b.Harness, b.Effort, b.Account = VendorClaudeCode, "high", "Plan" }, `account "Plan" must be`},
	} {
		b := ok
		c.change(&b)
		if err := (Builders{"api": b}).Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
}

// An anthropic account of kind api_key is taken, each naming its secret;
// every pair of server and kind outside the list is refused, naming the
// pairs; a Claude Builder that names an account passes Validate, and the
// charter's check (CheckAccounts) refuses a Builder of either harness that
// names none, saying each machine's config maps it; and the secrets a start
// reads are every api_key account's, each once. The run's, the daemon's, the
// session's, and the charter's halves are the tests of this name in run,
// daemon, claudecode, and charter.
func TestAClaudeBuilderNamesItsAccount(t *testing.T) {
	head := "schema_version = 1\n"
	cfg, err := loadFile(writeConfig(t, head+"[accounts.anthropic.claude]\nkind = \"api_key\"\nsecret = \"ANTHROPIC_API_KEY\"\n[accounts.anthropic.keyed]\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n[accounts.anthropic.also]\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n[accounts.openai.okey]\nkind = \"api_key\"\nsecret = \"OPENAI_API_KEY\"\n"))
	if err != nil || cfg.Accounts["anthropic"]["claude"].Kind != AccountAPIKey || cfg.Accounts["anthropic"]["keyed"].Secret != "TEAM_KEY" {
		t.Fatalf("the anthropic accounts: %+v, %v", cfg, err)
	}
	if got := strings.Join(cfg.AccountSecrets(), " "); got != "ANTHROPIC_API_KEY OPENAI_API_KEY TEAM_KEY" {
		t.Errorf("the api_key accounts' secrets: %s", got)
	}
	for _, pair := range [][2]string{{"anthropic", "chatgpt"}, {"anthropic", "plan"}, {"openai", "plan"}} {
		body := fmt.Sprintf("[accounts.%s.x]\nkind = %q\nsecret = \"K\"\n", pair[0], pair[1])
		_, err := loadFile(writeConfig(t, head+body))
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("server %q with kind %q is not a pair saasy knows", pair[0], pair[1])) || !strings.Contains(err.Error(), `server "anthropic" with kind api_key (an Anthropic API key) or subscription`) || !strings.Contains(err.Error(), `server "openai" with kind api_key (an OpenAI API key) or subscription (Sign in with ChatGPT, kept in the credentials folder by `+"`saasy login chatgpt x`)") || strings.Contains(err.Error(), "kind claude") {
			t.Errorf("server %s, kind %s: %v", pair[0], pair[1], err)
		}
	}
	for body, want := range map[string]string{
		"[accounts.anthropic.x]\nkind = \"api_key\"\n":                                     "an account on anthropic of kind api_key names its secret",
		"[accounts.anthropic.x]\nkind = \"api_key\"\nsecret = \"k\"\n":                     "names its secret",
		"[accounts.anthropic.x]\nkind = \"api_key\"\nsecret = \"K\"\naccount_id = \"a\"\n": "keys saasy does not know: accounts.anthropic.x.account_id",
	} {
		if _, err := loadFile(writeConfig(t, head+body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", body, want, err)
		}
	}

	claude := Builder{Remote: "git@example.invalid:org/api.git", Harness: VendorClaudeCode, Model: "claude-sonnet-5-5", Effort: "high", Account: "claude"}
	codex := Builder{Remote: "git@example.invalid:org/web.git", Harness: VendorCodex, Model: "gpt-6-astra", Effort: "max", Account: "plan"}
	both := Builders{"api": claude, "web": codex}
	if err := both.Validate(); err != nil || both.CheckAccounts() != nil {
		t.Errorf("a Builder of each harness naming its account: %v, %v", err, both.CheckAccounts())
	}
	for name, b := range map[string]Builder{"api": claude, "web": codex} {
		b.Account = ""
		err := Builders{name: b}.CheckAccounts()
		if err == nil || !strings.Contains(err.Error(), `builder "`+name+`": a Builder names its account`) || !strings.Contains(err.Error(), "each machine's config maps") || !strings.Contains(err.Error(), fmt.Sprintf("server %q", ServerOf(b.Harness))) {
			t.Errorf("a %s Builder with no account: %v", b.Harness, err)
		}
	}
	// A legacy config's Claude Builders, written before accounts, still read.
	legacy := claude
	legacy.Account = ""
	if err := (Builders{"api": legacy}).Validate(); err != nil {
		t.Errorf("a legacy Claude Builder: %v", err)
	}
}

// A config naming the kind claude, a Claude plan's setup token, is refused on
// any server, with a secret or none, in words of its own: the kind is
// removed, and the account becomes subscription, signed in by `saasy login
// claude`, or api_key with its secret by name. An account whose secret is the
// setup token's variable, which every start takes out unread, is refused too.
func TestTheSetupTokensKindIsRefusedNamingWhatReplacesIt(t *testing.T) {
	head := "schema_version = 1\n"
	for _, body := range []string{
		"[accounts.anthropic.team]\nkind = \"claude\"\nsecret = \"TEAM_TOKEN\"\n",
		"[accounts.anthropic.team]\nkind = \"claude\"\n",
		"[accounts.openai.team]\nkind = \"claude\"\nsecret = \"TEAM_TOKEN\"\n",
		"[accounts.team]\nserver = \"anthropic\"\nkind = \"claude\"\n",
	} {
		_, err := loadFile(writeConfig(t, head+body))
		if err == nil {
			t.Errorf("%q is taken", body)
			continue
		}
		for _, want := range []string{`team: kind "claude", a Claude plan's setup token, is removed`, `[accounts.anthropic.team] with kind = "subscription" and no secret`, "logins/claude/team under saasy's root", "`saasy login claude team`", `kind = "api_key" and secret naming an Anthropic API key`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: the refusal lacks %q: %v", body, want, err)
			}
		}
	}
	for _, server := range []string{"anthropic", "openai"} {
		_, err := loadFile(writeConfig(t, head+"[accounts."+server+".team]\nkind = \"api_key\"\nsecret = \"CLAUDE_CODE_OAUTH_TOKEN\"\n"))
		if err == nil || !strings.Contains(err.Error(), "secret CLAUDE_CODE_OAUTH_TOKEN is the variable of a Claude plan's setup token, which saasy takes out of its environment unread") {
			t.Errorf("an %s account whose secret is the setup token's variable: %v", server, err)
		}
	}
}

// A config naming the kind chatgpt on openai, a Codex plan login, is refused
// at its load in words of its own, with or without the account_id its table
// held, in either shape of the accounts table, the refusal winning over the
// key it no longer knows: the kind is removed, and the account becomes
// api_key with its secret by name. The kind on anthropic is no pair saasy
// knows, as before.
func TestAPlanLoginsKindIsRefusedNamingWhatReplacesIt(t *testing.T) {
	head := "schema_version = 1\n"
	for name, body := range map[string]string{
		"the new shape":                     "[accounts.openai.team]\nkind = \"chatgpt\"\n",
		"the new shape with its account_id": "[accounts.openai.team]\nkind = \"chatgpt\"\naccount_id = \"acct-1\"\n",
		"the old shape":                     "[accounts.team]\nserver = \"openai\"\nkind = \"chatgpt\"\n",
		"the old shape with its account_id": "[accounts.team]\nserver = \"openai\"\nkind = \"chatgpt\"\naccount_id = \"acct-1\"\n",
		"beside another account":            "[accounts.anthropic.claude]\nkind = \"subscription\"\n[accounts.openai.team]\nkind = \"chatgpt\"\naccount_id = \"acct-1\"\n",
	} {
		_, err := loadFile(writeConfig(t, head+body))
		if err == nil {
			t.Errorf("%s: taken", name)
			continue
		}
		for _, want := range []string{`accounts.openai.team: kind "chatgpt", a Codex plan login, is removed`, "one left in the credentials folder is never read", `[accounts.openai.team] with kind = "api_key" and secret naming an OpenAI API key, such as OPENAI_API_KEY`, "and no account_id"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal lacks %q: %v", name, want, err)
			}
		}
		if strings.Contains(err.Error(), "keys saasy does not know") {
			t.Errorf("%s: refused for its key and not its kind: %v", name, err)
		}
	}
	cfg := Default()
	cfg.Accounts = Accounts{ServerOpenAI: {"team": {Kind: AccountChatGPT}}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), `kind "chatgpt", a Codex plan login, is removed`) {
		t.Errorf("a config made in code with the kind: %v", err)
	}
	_, err := loadFile(writeConfig(t, head+"[accounts.anthropic.team]\nkind = \"chatgpt\"\n"))
	if err == nil || !strings.Contains(err.Error(), `server "anthropic" with kind "chatgpt" is not a pair saasy knows`) || strings.Contains(err.Error(), "chatgpt (") {
		t.Errorf("the kind on anthropic: %v", err)
	}
}

// An account whose secret is named for one of saasy's own secrets' variables,
// the code hosts' and the publishing App's, is refused on any server, naming
// the variable and what it holds: its session would be handed that secret as
// its key. run's TestAnAccountsSecretIsNeverOneOfTheRunsOwn holds the list to
// run.EnvNames.
func TestAnAccountsSecretNamedForOneOfSaasysOwnIsRefused(t *testing.T) {
	for name, holds := range map[string]string{
		"GH_TOKEN": "the GitHub token a run pushes with", "GITLAB_TOKEN": "the GitLab token",
		"SAASY_GITHUB_APP_KEY": "the GitHub App's private key", "SAASY_GITHUB_APP_KEY_FILE": "the file of the GitHub App's private key",
		"SAASY_GITHUB_PUBLISHER_KEY":      "the publishing App's private key, which no run holds",
		"SAASY_GITHUB_PUBLISHER_KEY_FILE": "the file of the publishing App's private key, which no run holds",
	} {
		for _, server := range []string{"anthropic", "openai"} {
			_, err := loadFile(writeConfig(t, "schema_version = 1\n[accounts."+server+".team]\nkind = \"api_key\"\nsecret = \""+name+"\"\n"))
			if err == nil || !strings.Contains(err.Error(), "accounts."+server+".team: secret "+name+" is the variable of "+holds+", and an account's secret is never one of saasy's own") {
				t.Errorf("an %s account whose secret is %s: %v", server, name, err)
			}
		}
	}
	if _, err := loadFile(writeConfig(t, "schema_version = 1\n[accounts.anthropic.team]\nkind = \"api_key\"\nsecret = \"ANTHROPIC_API_KEY\"\n")); err != nil {
		t.Errorf("an account whose secret is the API key's own variable: %v", err)
	}
}

// An anthropic account of kind subscription names no secret, its login being
// Claude Code's own in its folder under the root's logins folder; one that
// names one is refused, saying so, one that names an account_id is refused as
// any key saasy does not know, and no start reads a secret for it.
func TestASubscriptionAccountKeepsItsLoginInItsFolder(t *testing.T) {
	head := "schema_version = 1\n"
	cfg, err := loadFile(writeConfig(t, head+"[accounts.anthropic.plan]\nkind = \"subscription\"\n[accounts.anthropic.keyed]\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n"))
	if err != nil || cfg.Accounts["anthropic"]["plan"].Kind != AccountSubscription {
		t.Fatalf("a subscription account: %+v, %v", cfg, err)
	}
	if got := strings.Join(cfg.AccountSecrets(), " "); got != "TEAM_KEY" {
		t.Errorf("the secrets a start reads: %s", got)
	}
	for extra, want := range map[string]string{
		"secret = \"K\"\n":     "an account of kind subscription keeps its login in its folder, logins/claude/plan under saasy's root",
		"account_id = \"a\"\n": "keys saasy does not know: accounts.anthropic.plan.account_id",
	} {
		_, err := loadFile(writeConfig(t, head+"[accounts.anthropic.plan]\nkind = \"subscription\"\n"+extra))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a subscription account with %s: %v", strings.TrimSpace(extra), err)
		}
	}
	if got := (Paths{Root: "/home/mayor/.saasy"}).Login("plan"); got != "/home/mayor/.saasy/logins/claude/plan" {
		t.Errorf("the account's folder: %s", got)
	}
}

// An openai account of kind subscription, Sign in with ChatGPT, loads with no
// secret, beside an api_key account of its server, and no start reads a
// secret for it; one that names a secret is refused, saying the sign-in is
// kept by `saasy login chatgpt` and names none.
func TestAnOpenAISubscriptionAccountNamesNoSecret(t *testing.T) {
	head := "schema_version = 1\n"
	cfg, err := loadFile(writeConfig(t, head+"[accounts.openai.plan]\nkind = \"subscription\"\n[accounts.openai.keyed]\nkind = \"api_key\"\nsecret = \"OPENAI_API_KEY\"\n"))
	if err != nil || cfg.Accounts[ServerOpenAI]["plan"] != (Account{Kind: AccountSubscription}) {
		t.Fatalf("an openai subscription account: %+v, %v", cfg, err)
	}
	if got := strings.Join(cfg.AccountSecrets(), " "); got != "OPENAI_API_KEY" {
		t.Errorf("the secrets a start reads: %s", got)
	}
	_, err = loadFile(writeConfig(t, head+"[accounts.openai.plan]\nkind = \"subscription\"\nsecret = \"OPENAI_API_KEY\"\n"))
	if err == nil || !strings.Contains(err.Error(), "accounts.openai.plan: an account of kind subscription on openai is Sign in with ChatGPT, which `saasy login chatgpt plan` keeps in the credentials folder's chatgpt/, and names no secret: leave it out") {
		t.Errorf("an openai subscription account naming a secret: %v", err)
	}
}

// The accounts table is keyed by server and then by name, so one name may be
// on both servers, each Builder's looked up on its harness's server; a name
// twice on one server is refused by the format itself, a server saasy does
// not know is refused naming the ones it does, and an entry naming a server
// beside its key is refused.
func TestAccountsOnTwoServersMayShareAName(t *testing.T) {
	head := "schema_version = 1\n"
	both := "[accounts.anthropic.personal]\nkind = \"subscription\"\n[accounts.openai.personal]\nkind = \"api_key\"\nsecret = \"OPENAI_API_KEY\"\n"
	cfg, err := loadFile(writeConfig(t, head+both))
	if err != nil {
		t.Fatal(err)
	}
	claude := Builder{Harness: VendorClaudeCode, Account: "personal"}
	codex := Builder{Harness: VendorCodex, Account: "personal"}
	if a, ok := cfg.Account(claude.AccountKey()); !ok || a.Kind != AccountSubscription || claude.AccountKey().String() != "anthropic.personal" {
		t.Errorf("a Claude Builder's personal: %+v, %v", a, ok)
	}
	if a, ok := cfg.Account(codex.AccountKey()); !ok || a.Kind != AccountAPIKey || a.Secret != "OPENAI_API_KEY" || codex.AccountKey().String() != "openai.personal" {
		t.Errorf("a Codex Builder's personal: %+v, %v", a, ok)
	}
	if got := fmt.Sprint(cfg.AccountKeys()); got != "[anthropic.personal openai.personal]" {
		t.Errorf("the keys: %s", got)
	}
	for body, want := range map[string]string{
		both + "[accounts.anthropic.personal]\nkind = \"api_key\"\nsecret = \"K\"\n": "accounts.anthropic.personal",
		"[accounts.google.personal]\nkind = \"api_key\"\nsecret = \"K\"\n":           `accounts.google: server "google" is not one saasy knows; the servers are anthropic and openai`,
		"[accounts.google]\n": `server "google" is not one saasy knows`,
		"[accounts.openai.personal]\nserver = \"openai\"\nkind = \"api_key\"\nsecret = \"K\"\n": "keys saasy does not know: accounts.openai.personal.server. An account's server is the table's first key",
	} {
		if _, err := loadFile(writeConfig(t, head+body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", body, want, err)
		}
	}
}

// A file whose accounts table has the shape before the server was its first
// key, [accounts.<name>] with its server, is read as the new shape, every
// account keeping its name, kind, and secret; an old entry on a server saasy
// does not know is refused naming the known ones, and a file holding both
// shapes is refused, naming an entry of each.
func TestAConfigInTheShapeBeforeIsReadAsTheNew(t *testing.T) {
	head := "schema_version = 1\n"
	old := "[accounts.claude]\nserver = \"anthropic\"\nkind = \"subscription\"\n[accounts.keyed]\nserver = \"anthropic\"\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n[accounts.personal]\nserver = \"openai\"\nkind = \"api_key\"\nsecret = \"OPENAI_API_KEY\"\n"
	cfg, err := loadFile(writeConfig(t, head+old))
	if err != nil {
		t.Fatal(err)
	}
	want := Accounts{
		ServerAnthropic: {"claude": {Kind: AccountSubscription}, "keyed": {Kind: AccountAPIKey, Secret: "TEAM_KEY"}},
		ServerOpenAI:    {"personal": {Kind: AccountAPIKey, Secret: "OPENAI_API_KEY"}},
	}
	if fmt.Sprint(cfg.Accounts) != fmt.Sprint(want) || !cfg.oldAccounts {
		t.Errorf("the old shape read as %v (old %v), want %v", cfg.Accounts, cfg.oldAccounts, want)
	}
	if cfg, err := loadFile(writeConfig(t, head+"[accounts.openai.personal]\nkind = \"api_key\"\nsecret = \"OPENAI_API_KEY\"\n")); err != nil || cfg.oldAccounts {
		t.Errorf("the new shape read as the old: %v", err)
	}
	for body, wants := range map[string][]string{
		"[accounts.team]\nserver = \"google\"\nkind = \"api_key\"\nsecret = \"K\"\n":                                                               {`[accounts.team], written in the shape before this saasy's, names server "google"`, "the servers are anthropic and openai"},
		"[accounts.team]\nkind = \"subscription\"\n":                                                                                               {`[accounts.team], written in the shape before this saasy's, names server ""`},
		old + "[accounts.anthropic.personal]\nkind = \"subscription\"\n":                                                                           {"written in two shapes: [accounts.claude] in the one before", "and [accounts.anthropic.personal] in this one"},
		"[accounts.openai]\nserver = \"openai\"\nkind = \"api_key\"\nsecret = \"K\"\n[accounts.openai.plan]\nkind = \"api_key\"\nsecret = \"K\"\n": {"[accounts.openai] in the one before", "[accounts.openai.plan] in this one"},
	} {
		_, err := loadFile(writeConfig(t, head+body))
		for _, want := range wants {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%q: want %q, got %v", body, want, err)
			}
		}
	}
}

// A Builder's table names the exact model ID; an alias its harness documents,
// in any letter case or with a variant, is refused at the charter's check,
// naming it; Codex documents none known. The other places are the ticket,
// charter, and runner packages' tests of this name.
func TestModelsAreExactIDs(t *testing.T) {
	for model, refused := range map[string]bool{"sonnet": true, "Opus": true, "fable[1m]": true, "haiku": true, "claude-opus-5-5": false, "claude-sonnet-5-5[1m]": false} {
		b := Builder{Remote: "git@example.invalid:org/api.git", Harness: VendorClaudeCode, Model: model, Effort: "high"}
		err := (Builders{"api": b}).Validate()
		if refused != (err != nil) || refused && (!strings.Contains(err.Error(), `model "`+model+`" is an alias claudecode documents`) || !strings.Contains(err.Error(), "exact model ID")) {
			t.Errorf("a claudecode table naming %s: %v", model, err)
		}
	}
	if err := CheckModel(VendorCodex, "opus"); err != nil {
		t.Errorf("codex documents no alias: %v", err)
	}
}

// A key holding a letter outside ASCII is refused, one the decoder would fold
// to a key it knows among them, and so is a project's name with a capital.
func TestAKeyWithALetterOutsideASCIIOrAProjectWithACapitalIsRefused(t *testing.T) {
	longS := string(rune(0x017F)) // folds to s
	for name, body := range map[string]string{
		"a key that folds to credentials_dir": "\"credential" + longS + "_dir\" = \"/srv/creds\"\n",
		"a project's name with a capital":     "[projects.Town]\nrecords_remote = \"\"\n",
	} {
		_, err := loadFile(writeConfig(t, "schema_version = 1\n"+body))
		if err == nil || !strings.Contains(err.Error(), "is written with a capital letter, or with a character a key does not have") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// On a disk that does not mind the letter case of a name, a grant naming the
// config root, or a folder in it, in other letters is refused as the root,
// or as inside it.
func TestAGrantNamingTheRootInAnotherLetterCaseIsRefused(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".saasy")
	if err := os.MkdirAll(filepath.Join(root, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	upper := filepath.Join(home, ".SAASY")
	a, aerr := os.Stat(root)
	if b, err := os.Stat(upper); aerr != nil || err != nil || !os.SameFile(a, b) {
		t.Skipf("the disk of %s minds the letter case of a name, so %s is not %s there", home, upper, root)
	}
	for grant, want := range map[string]string{
		upper:                            "is the config root",
		filepath.Join(upper, "PROJECTS"): "lies inside the config root",
	} {
		body := "schema_version = 1\n[projects.p]\narchitect_grants = [" + strconvQuote(grant) + "]\n"
		path := filepath.Join(root, "config.toml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadFile(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("grant %s: want %q, got %v", grant, want, err)
		}
	}
}

// What the top-level keys are where left out, and the forms they take:
// architect_tmux false, log_level info, written in capitals or with an
// offset too, and credentials_dir the root's credentials folder; a deny_read
// folder of the whole disk is refused.
func TestTheTopLevelKeysDefaultsAndForms(t *testing.T) {
	path := writeConfig(t, "schema_version = 1\n")
	cfg, err := loadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ArchitectTmux {
		t.Error("architect_tmux left out is true")
	}
	if lvl, err := ParseLogLevel(cfg.LogLevel); err != nil || lvl != slog.LevelInfo {
		t.Errorf("log_level left out: %v, %v; want info", lvl, err)
	}
	if got, want := cfg.Credentials(Paths{Root: filepath.Dir(path)}), filepath.Join(filepath.Dir(path), "credentials"); got != want {
		t.Errorf("credentials_dir left out: %s, want %s", got, want)
	}
	if cfg, err := loadFile(writeConfig(t, "schema_version = 1\narchitect_tmux = true\n")); err != nil || !cfg.ArchitectTmux {
		t.Errorf("architect_tmux = true: %+v, %v", cfg, err)
	}
	for text, want := range map[string]slog.Level{"INFO": slog.LevelInfo, "warn+2": slog.LevelWarn + 2} {
		cfg, err := loadFile(writeConfig(t, "schema_version = 1\nlog_level = \""+text+"\"\n"))
		if err != nil {
			t.Errorf("log_level %q: %v", text, err)
			continue
		}
		if lvl, err := ParseLogLevel(cfg.LogLevel); err != nil || lvl != want {
			t.Errorf("log_level %q: %v, %v; want %v", text, lvl, err, want)
		}
	}
	_, err = loadFile(writeConfig(t, "schema_version = 1\ndeny_read = [\"/\"]\n"))
	if err == nil || !strings.Contains(err.Error(), `deny_read entry "/" must be the absolute path of a folder, written plainly (no trailing slash, no dot-dot) and not the whole disk`) {
		t.Errorf("a deny_read folder of /: %v", err)
	}
}

// The daemon's cap written as zero is refused, the refusal naming the
// default, two, which a file with no cap gets.
func TestADaemonCapOfZeroIsRefusedNamingTheDefault(t *testing.T) {
	_, err := loadFile(writeConfig(t, "schema_version = 1\n[daemon]\nmax_builder_lanes_per_machine = 0\n"))
	if err == nil || !strings.Contains(err.Error(), "daemon.max_builder_lanes_per_machine is 0") || !strings.Contains(err.Error(), "above zero") ||
		!strings.Contains(err.Error(), "Remove the line") || !strings.Contains(err.Error(), "the default, 2") {
		t.Errorf("max_builder_lanes_per_machine = 0: %v", err)
	}
	if cfg, err := loadFile(writeConfig(t, "schema_version = 1\n")); err != nil || cfg.Daemon.Cap() != 2 {
		t.Errorf("no cap: %v, %v; want 2", cfg, err)
	}
}

// nameOfLength is a name of n characters, a letter and then digits and
// letters.
func nameOfLength(n int) string { return "a" + strings.Repeat("b1", n)[:n-1] }

// A project's name runs to 32 characters, an account's to 32, and a secret's
// to 64.
func TestTheLongestNamesAProjectAnAccountAndASecretTake(t *testing.T) {
	for n, ok := range map[int]bool{32: true, 33: false} {
		cfg := Default()
		cfg.Projects[nameOfLength(n)] = Project{}
		if err := cfg.Validate(); ok != (err == nil) || !ok && !strings.Contains(err.Error(), "project name") {
			t.Errorf("a project's name of %d characters: %v", n, err)
		}
	}
	for n, ok := range map[int]bool{32: true, 33: false} {
		_, err := loadFile(writeConfig(t, "schema_version = 1\n[accounts.anthropic."+nameOfLength(n)+"]\nkind = \"subscription\"\n"))
		if ok != (err == nil) || !ok && !strings.Contains(err.Error(), "account name") {
			t.Errorf("an account's name of %d characters: %v", n, err)
		}
	}
	for n, ok := range map[int]bool{64: true, 65: false} {
		secret := strings.ToUpper(nameOfLength(n))
		_, err := loadFile(writeConfig(t, "schema_version = 1\n[accounts.anthropic.team]\nkind = \"api_key\"\nsecret = \""+secret+"\"\n"))
		if ok != (err == nil) || !ok && !strings.Contains(err.Error(), "names its secret") {
			t.Errorf("a secret's name of %d characters: %v", n, err)
		}
	}
}

// A GitHub App's client ID is Iv and 14 to 30 more characters.
func TestAClientIDIsIvAnd14To30MoreCharacters(t *testing.T) {
	for n, ok := range map[int]bool{13: false, 14: true, 30: true, 31: false} {
		id := "Iv" + strings.Repeat("x", n)
		_, err := loadFile(writeConfig(t, "schema_version = 1\n[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \""+id+"\"\n"))
		if ok != (err == nil) || !ok && !strings.Contains(err.Error(), "is not a client ID") {
			t.Errorf("Iv and %d more characters: %v", n, err)
		}
	}
}

// A pin is refused at the load where a version is not a version number, a
// path is not absolute or not written plainly, or a hash is not 64 lower-case
// hexadecimal digits, each refusal saying `saasy pin set` writes the pin;
// a tool the pin does not have is refused as a key the config does not take.
func TestAPinNotAsPinSetWritesItIsRefused(t *testing.T) {
	tool := func(version, path, hash string) string {
		return "version = \"" + version + "\"\npath = \"" + path + "\"\nsha256 = \"" + hash + "\"\n"
	}
	hash := strings.Repeat("0a", 32)
	ok := tool("1.0.0", "/opt/tools/x", hash)
	pin := func(claude string) string {
		return "schema_version = 1\n[pin.claude]\n" + claude + "[pin.sandbox_runtime]\n" + ok + "[pin.node]\n" + ok
	}
	if _, err := loadFile(writeConfig(t, pin(ok))); err != nil {
		t.Fatalf("a pin as pin set writes it: %v", err)
	}
	const by = "; the pin is written by `saasy pin set`"
	for name, c := range map[string]struct{ claude, want string }{
		"a version that is no number": {tool("latest", "/opt/tools/x", hash), `pin.claude.version "latest" is not a version number` + by},
		"a relative path":             {tool("1.0.0", "tools/x", hash), `pin.claude.path "tools/x" is not a clean absolute path` + by},
		"a path not written plainly":  {tool("1.0.0", "/opt/tools/../x", hash), `pin.claude.path "/opt/tools/../x" is not a clean absolute path` + by},
		"a hash in capitals":          {tool("1.0.0", "/opt/tools/x", strings.ToUpper(hash)), "pin.claude.sha256 is not a SHA-256 in lower-case hex" + by},
		"a hash of 63 digits":         {tool("1.0.0", "/opt/tools/x", hash[:63]), "pin.claude.sha256 is not a SHA-256 in lower-case hex" + by},
		"a hash of 65 digits":         {tool("1.0.0", "/opt/tools/x", hash+"0"), "pin.claude.sha256 is not a SHA-256 in lower-case hex" + by},
	} {
		if _, err := loadFile(writeConfig(t, pin(c.claude))); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
	if _, err := loadFile(writeConfig(t, pin(ok)+"[pin.foo]\n"+ok)); err == nil || !strings.Contains(err.Error(), "has keys saasy does not know: pin.foo, pin.foo.path, pin.foo.sha256, pin.foo.version") {
		t.Errorf("a [pin.foo] table: %v", err)
	}
}

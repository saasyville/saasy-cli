//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// saasy runs one command line through the whole command tree, as main does.
func saasy(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var o, e bytes.Buffer
	root := newRoot(&cli.Output{Stdout: &o, Stderr: &e})
	root.SetArgs(args)
	root.SetContext(t.Context())
	err = root.Execute()
	return o.String(), e.String(), err
}

// One test through the whole command tree: a machine as it was before the
// charter, moved by `saasy charter init`, and then the charter, project,
// ticket, and studio commands on it.
func TestAMachineFromBeforeTheCharterIsMovedAndUsed(t *testing.T) {
	testutil.RequireGit(t)
	root := testutil.TempHome(t)
	// A home folder the start can list for its OneDrive folders (gotchas).
	t.Setenv("HOME", t.TempDir())
	p := config.Paths{Root: root}
	remote := testutil.BareRemote(t)
	tool := "version = \"1.0.0\"\npath = \"/nowhere/tool\"\nsha256 = \"" + strings.Repeat("0", 64) + "\"\n"
	legacy := "schema_version = 1\nlog_level = \"info\"\n\n[pin.claude]\n" + tool + "[pin.sandbox_runtime]\n" + tool + "[pin.node]\n" + tool +
		"\n[projects.town]\nticket_prefix = \"tw\"\nrecords_remote = \"\"\nstudio_remote = \"\"\n" +
		"[projects.town.builders.hall]\nremote = \"git@example.invalid:town/town-hall.git\"\nvendor = \"claudecode\"\nkind = \"code\"\nmodel = \"claude-fable-5-1\"\neffort = \"high\"\npolicy = \"go\"\n" +
		// Every Builder names its account at the charter's check, a legacy
		// Builder moved by init too.
		"account = \"claude\"\n"
	if err := os.MkdirAll(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Config(), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{p.Records("town"), p.Studio("town")} {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := vcs.Init(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
	}

	// Before the move every command says what moves it, and none acts.
	for _, args := range [][]string{{"ticket", "list"}, {"studio", "status"}, {"pin"}, {"charter", "status"}, {"paused"}, {"project", "list"}} {
		if _, _, err := saasy(t, args...); err == nil || !strings.Contains(err.Error(), "saasy charter init --project town") {
			t.Errorf("%v on a config from before the charter: %v", args, err)
		}
	}

	out, _, err := saasy(t, "charter", "init", "--remote", remote)
	if err != nil {
		t.Fatalf("charter init: %v", err)
	}
	for _, want := range []string{"cloned", "wrote charter.toml", "pushed", "rewrote config.toml", "tw", "hall"} {
		if !strings.Contains(out, want) {
			t.Errorf("charter init's report lacks %q:\n%s", want, out)
		}
	}
	// The pin, a fact of the machine, stayed in the config.
	cfg, err := config.Read(p)
	if err != nil || cfg.Pin == nil || cfg.Projects["town"].CharterRemote != remote {
		t.Fatalf("the config after init: %+v, %v", cfg, err)
	}
	if out, _, err := saasy(t, "charter", "init"); err != nil || !strings.Contains(out, "nothing to do") {
		t.Errorf("a second charter init: %q, %v", out, err)
	}

	// charter status: a report, exit 0.
	out, _, err = saasy(t, "charter", "status")
	if err != nil || !strings.Contains(out, "level with origin") || !strings.Contains(out, "hall") || !strings.Contains(out, "clean") {
		t.Errorf("charter status: %q, %v", out, err)
	}
	// The other commands work again, with the charter's prefix.
	out, _, err = saasy(t, "--json", "ticket", "create", "--to", "hall", "--title", "the first task", "--level", "2")
	if err != nil || !strings.Contains(out, `"id": "tw-`) {
		t.Fatalf("ticket create: %q, %v", out, err)
	}
	if out, _, err := saasy(t, "ticket", "list"); err != nil || !strings.Contains(out, "the first task") {
		t.Errorf("ticket list: %q, %v", out, err)
	}
	if out, _, err := saasy(t, "project", "list"); err != nil || !strings.Contains(out, "CHARTER REMOTE") || !strings.Contains(out, remote) {
		t.Errorf("project list: %q, %v", out, err)
	}

	// An edit left uncommitted: status lists it and still exits 0, a run is
	// refused, a reader warns.
	file := filepath.Join(p.Charter("town"), charter.File)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	edited := string(raw) + testutil.CharterBuilder("web", "git@example.invalid:town/web.git", "go")
	if err := os.WriteFile(file, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err = saasy(t, "--json", "charter", "status")
	var st charter.Status
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.Clean || len(st.Uncommitted) != 1 || st.Uncommitted[0] != charter.File || len(st.Problems) != 0 || strings.Join(st.Builders, ",") != "hall" {
		t.Errorf("charter status with an uncommitted edit: %q, %v", out, err)
	}
	if _, _, err := saasy(t, "run", "tw-0000000"); err == nil || !strings.Contains(err.Error(), "uncommitted changes (charter.toml)") {
		t.Errorf("a run with an uncommitted charter: %v", err)
	}
	if _, warned, err := saasy(t, "ticket", "list"); err != nil || !strings.Contains(warned, "uncommitted changes (charter.toml)") {
		t.Errorf("ticket list with an uncommitted charter: %v, warnings %q", err, warned)
	}

	// charter sync: committed, pushed, and what origin was sent is listed.
	out, _, err = saasy(t, "charter", "sync", "-m", "register web")
	if err != nil || !strings.Contains(out, "committed") || !strings.Contains(out, "M charter.toml") || !strings.Contains(out, "pushed") {
		t.Errorf("charter sync: %q, %v", out, err)
	}
	if got, want := testutil.GitOut(t, remote, "rev-parse", "main"), testutil.GitOut(t, p.Charter("town"), "rev-parse", "HEAD"); got != want {
		t.Errorf("origin is at %s, the clone at %s", got, want)
	}
	if out, _, err := saasy(t, "ticket", "create", "--to", "web", "--title", "for the new builder", "--level", "2"); err != nil {
		t.Errorf("a task for the Builder just registered: %q, %v", out, err)
	}
	// A charter that does not check is not committed, and the report says
	// what is wrong, on disk, with exit 0.
	if err := os.WriteFile(file, []byte(edited+"polcy = \"go\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := saasy(t, "charter", "sync"); err == nil || !strings.Contains(err.Error(), "builders.web.polcy") || !strings.Contains(err.Error(), "Nothing was committed") {
		t.Errorf("a sync of a charter with an unknown key: %v", err)
	}
	if out, _, err := saasy(t, "charter", "status"); err != nil || !strings.Contains(out, "problem: on disk: charter.toml has keys saasy does not know: builders.web.polcy") {
		t.Errorf("charter status of files that do not check: %q, %v", out, err)
	}

	// The studio is held to the same guard: a filter in its own git config
	// refuses both of its commands, and does not run.
	if err := os.WriteFile(filepath.Join(p.Studio("town"), "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := saasy(t, "studio", "sync"); err != nil {
		t.Fatalf("studio sync on a studio as saasy made it: %v", err)
	}
	marker := testutil.PlantFilter(t, p.Studio("town"), "notes.md")
	for _, args := range [][]string{{"studio", "status"}, {"studio", "sync"}} {
		if _, _, err := saasy(t, args...); err == nil || !strings.Contains(err.Error(), "the studio of project town") || !strings.Contains(err.Error(), "filter.planted.clean") {
			t.Errorf("%v on a studio with a planted git config key: %v", args, err)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the filter planted in the studio ran")
	}
	if !testutil.PlainStatus(t, p.Studio("town"), marker) {
		t.Fatal("the control did not run the planted filter: the test proves nothing")
	}

	// A second project, through the same wiring: its charter gets its first
	// commit from `project add`.
	out, _, err = saasy(t, "project", "add", "shop", "--ticket-prefix", "sh")
	if err != nil || !strings.Contains(out, "ticket prefix sh") {
		t.Fatalf("project add: %q, %v", out, err)
	}
	if out, _, err := saasy(t, "charter", "status", "--project", "shop"); err != nil || !strings.Contains(out, "a local charter") || !strings.Contains(out, "none registered") {
		t.Errorf("the new project's charter: %q, %v", out, err)
	}
}

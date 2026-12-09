//go:build integration

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Through the whole command tree, each of the five commands that start
// something, serve, run, architect, login, and credentials, refuses a machine
// whose credentials folder a grant holds, naming the folder and the grant,
// with nothing started: no folder made, no lock taken, no run's folder. The
// refusals are the credentials package's test of this name, the places
// gathered the charter's.
func TestACredentialsFolderSessionsCouldReachIsRefused(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	grant := filepath.Join(t.TempDir(), "mayor")
	cfg := config.Default()
	cfg.CredentialsDir = filepath.Join(grant, "credentials")
	cfg.Projects["town"] = config.Project{ArchitectGrants: []string{grant}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"serve", "--project", "town"}, {"run", "tw-1", "--project", "town"}, {"architect", "--project", "town"}, {"login", "claude", "plan"}, {"credentials", "list"}} {
		_, _, err := saasy(t, args...)
		if err == nil || !strings.Contains(err.Error(), "the credentials folder "+cfg.CredentialsDir) || !strings.Contains(err.Error(), "architect_grants entry "+grant+" holds it") {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, path := range []string{cfg.CredentialsDir, p.ServeLock("town"), p.Locks("town"), p.Runs()} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("a refused start made %s: %v", path, err)
		}
	}
}

// Each of the seven commands whose start makes the credentials folder's
// refusals, serve, run, review, publish, architect, login, and credentials,
// refuses a machine whose credentials folder a grant holds, naming the folder
// and the grant, with nothing started. publish reads its charter's file before
// the refusals, so the charter names its [mirror].
func TestEachOfTheSevenStartsRefusesACredentialsFolderAGrantHolds(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	t.Setenv("HOME", t.TempDir())
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	grant := filepath.Join(t.TempDir(), "chief")
	cfg := config.Default()
	cfg.CredentialsDir = filepath.Join(grant, "credentials")
	cfg.Projects["town"] = config.Project{ArchitectGrants: []string{grant}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Charter("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	text, _ := testutil.Completed(testutil.CharterHead("tw") + "\n[mirror]\nremote = \"https://github.com/town/api-public\"\nbuilder = \"api\"\n" + testutil.CharterBuilder("api", "git@github.com:town/api.git", "go"))
	if err := os.WriteFile(filepath.Join(p.Charter("town"), "charter.toml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"serve", "--project", "town"}, {"run", "tw-1", "--project", "town"}, {"review", "tw-1", "--project", "town"}, {"publish", "--project", "town"},
		{"architect", "--project", "town"}, {"login", "claude", "plan"}, {"credentials", "list"},
	} {
		_, _, err := saasy(t, args...)
		if err == nil || !strings.Contains(err.Error(), "the credentials folder "+cfg.CredentialsDir) || !strings.Contains(err.Error(), "architect_grants entry "+grant+" holds it") {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, path := range []string{cfg.CredentialsDir, p.ServeLock("town"), p.Locks("town"), p.Runs(), p.Mirror("town"), p.Checkouts("town")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("a refused start made %s: %v", path, err)
		}
	}
}

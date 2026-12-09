//go:build integration

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Every command's start takes every configured account's secret, with its
// _FILE variable, and the setup token's variable and its _FILE variable, out
// of saasy's own environment before the command starts anything, so the git
// that `project add`, `roster add`, `charter sync`,
// `studio sync`, and a `ticket` command start holds none of them, as a
// stand-in git that writes down its environment shows. A command that reads
// one takes them out itself after its read: the tests of this name in run,
// review, daemon (serve's), architect, and credentialscmd; config's names the
// secrets. The root reads the running command's own annotation, so `serve
// status`, under serve, which reads no secret and starts git, is scrubbed
// too.
func TestNoProgramSaasyStartsHoldsAnAccountsSecret(t *testing.T) {
	testutil.RequireGit(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, logged := t.TempDir(), filepath.Join(t.TempDir(), "git-env")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nenv >> '"+logged+"'\nexec '"+real+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	root := testutil.TempHome(t)
	t.Setenv("HOME", t.TempDir())
	if _, _, err := saasy(t, "init"); err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Accounts = config.Accounts{
		config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}},
		config.ServerOpenAI:    {"okey": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}},
	}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	// /dev/null, a character device, stands for the terminal roster add asks
	// on: its answer is no line at all, so it changes nothing, after its git.
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	stdin, stdout := os.Stdin, os.Stdout
	t.Cleanup(func() { os.Stdin, os.Stdout = stdin, stdout })
	names := []string{"TEAM_CLAUDE_KEY", "TEAM_CLAUDE_KEY_FILE", "TEAM_OPENAI_KEY", "TEAM_OPENAI_KEY_FILE", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN_FILE"}
	for _, args := range [][]string{
		{"project", "add", "town", "--ticket-prefix", "tw"},
		{"roster", "add", "builder;code;claudecode;claude-sonnet-5-5;high"},
		{"charter", "sync"},
		{"studio", "sync"},
		{"ticket", "list"},
		{"serve", "status"},
	} {
		for _, name := range names {
			t.Setenv(name, "value-of-"+name)
		}
		if err := os.WriteFile(logged, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		os.Stdin, os.Stdout = null, null
		_, said, err := saasy(t, args...)
		os.Stdin, os.Stdout = stdin, stdout
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, said)
		}
		env, err := os.ReadFile(logged)
		if err != nil || !strings.Contains(string(env), "PATH=") {
			t.Fatalf("%v started no git the stand-in saw: %v", args, err)
		}
		for _, name := range names {
			if strings.Contains(string(env), name+"=") {
				t.Errorf("%v: the git it started holds %s", args, name)
			}
			if _, set := os.LookupEnv(name); set {
				t.Errorf("%v: saasy's own environment still holds %s", args, name)
			}
		}
	}
}

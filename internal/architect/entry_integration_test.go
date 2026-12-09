//go:build integration

package architect

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

const architectKey = "architect;design;claudecode;claude-opus-5-5;xhigh"

// `saasy architect` refuses an Architect's entry that is missing, inactive,
// or retired, handing nothing over; and warns once at its start when its
// entry's tier is below the project's threat level, naming both, and goes on,
// through tmux once, in the start that starts the harness; at or above it, it
// is silent. The charter's check is the charter's test of this name.
func TestTablesAndOverridesNameEntries(t *testing.T) {
	w := newWorld(t, town)
	entry := testutil.RosterEntry(architectKey)
	commit := func(threat, roster string) {
		t.Helper()
		text, _ := testutil.Completed(strings.Replace(town, "\n", "\nthreat_level = "+threat+"\n", 1))
		testutil.CharterCommit(t, w.p.Charter("town"), map[string]string{"charter.toml": text, "roster.toml": roster}, "the Architect's entry")
	}
	for name, roster := range map[string]string{
		"missing":  testutil.RosterEntry("architect;design;claudecode;claude-opus-5-5;high"),
		"inactive": strings.Replace(entry, "active = true", "active = false", 1),
		"retired":  strings.Replace(entry, "tier = 5", "tier = 0", 1),
	} {
		commit("5", roster)
		w.refusedWith("an entry "+name, false, "[architect]: its entry "+architectKey+" is "+map[string]string{"missing": "not in roster.toml", "inactive": "inactive in roster.toml", "retired": "retired in roster.toml (tier 0)"}[name])
	}

	below := "the Architect's entry " + architectKey + " is at tier 3, below the project's threat level 5 (threat_level in charter.toml)"
	for _, c := range []struct {
		threat, tier string
		warned       bool
	}{{"5", "3", true}, {"3", "3", false}, {"2", "3", false}, {"5", "5", false}} {
		commit(c.threat, strings.Replace(entry, "tier = 5", "tier = "+c.tier, 1))
		said, err := w.start()
		if err != nil || w.handedTo == nil {
			t.Fatalf("threat level %s, tier %s: %v\n%s", c.threat, c.tier, err, said)
		}
		warned := strings.Count(said, "below the project's threat level")
		if c.warned && (warned != 1 || !strings.Contains(said, below) || !strings.Contains(said, "the choice is yours")) || !c.warned && warned != 0 {
			t.Errorf("threat level %s, tier %s: said %q", c.threat, c.tier, said)
		}
	}

	// Through tmux, a fresh start says it once, in the process that starts
	// the harness: not the one that makes the tmux session, and once the
	// start inside it.
	commit("5", strings.Replace(entry, "tier = 5", "tier = 3", 1))
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	w.cfg.ArchitectTmux = true
	w.save()
	outside, err := w.start()
	if err != nil || w.handedTo == nil || w.handedTo.path != filepath.Join(bin, "tmux") {
		t.Fatalf("the start that makes the tmux session: %v, %+v", err, w.handedTo)
	}
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	inside, err := w.start()
	if err != nil || w.handedTo == nil || w.handedTo.path == filepath.Join(bin, "tmux") {
		t.Fatalf("the start inside the tmux session: %v, %+v", err, w.handedTo)
	}
	if n, m := strings.Count(outside, "below the project's threat level"), strings.Count(inside, "below the project's threat level"); n != 0 || m != 1 {
		t.Errorf("the threat level's warning said %d times outside tmux and %d inside: %q, %q", n, m, outside, inside)
	}
}

// With a config naming an anthropic account's secret and an openai api_key
// account's, each by a name outside run.EnvNames, neither variable nor its
// _FILE variable is in the environment the Architect's session is handed, nor
// in saasy's own once it starts anything, and each is named, never by value,
// in the one warning. run's, daemon's, and review's halves are their tests of
// this name; the config's names them.
func TestNoProgramSaasyStartsHoldsAnAccountsSecret(t *testing.T) {
	w := newWorld(t, town)
	w.cfg.Accounts = config.Accounts{
		config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}},
		config.ServerOpenAI:    {"okey": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}},
	}
	w.save()
	names := []string{"TEAM_CLAUDE_KEY", "TEAM_CLAUDE_KEY_FILE", "TEAM_OPENAI_KEY", "TEAM_OPENAI_KEY_FILE"}
	for _, name := range names {
		t.Setenv(name, "value-of-"+name)
	}
	said, err := w.start()
	if err != nil || w.handedTo == nil {
		t.Fatalf("%v\n%s", err, said)
	}
	for _, name := range names {
		if slices.ContainsFunc(w.handedTo.env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") }) {
			t.Errorf("the session is handed %s", name)
		}
		if _, set := os.LookupEnv(name); set {
			t.Errorf("saasy's own environment still holds %s", name)
		}
		if !strings.Contains(said, name) {
			t.Errorf("the warning does not name %s: %q", name, said)
		}
	}
	if strings.Contains(said, "value-of-") || strings.Count(said, "left out of the environment handed over") != 1 {
		t.Errorf("the warning: %q", said)
	}
}

//go:build integration

package run

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Each run's record names its harness's CLI under the CLI's own name, beside
// the pin's sandbox runtime and interpreter and saasy, on a pin that names
// both CLIs: a Claude Code run's claude at the version its session reported
// over the pin's, and no codex; a Codex run's codex at the pin's alone,
// whatever its session said, and no claude; a gate judged again, which starts
// no session, its run's harness's at the pin's; and a shadow its own
// Builder's harness's, whatever its real run's. The record's pieces are
// TestTheRecordNamesEachHarnessCLIUnderItsOwnName's.
func TestEachRunRecordsItsHarnessCLIUnderItsOwnName(t *testing.T) {
	t.Parallel()
	named := func(cli, version string) map[string]string {
		return map[string]string{cli: version, "srt": "0.0.78", "node": "v25.9.0", "saasy": "test"}
	}
	for harness, want := range map[string]struct{ run, again map[string]string }{
		config.VendorClaudeCode: {named("claude", "9.9.9"), named("claude", "2.1.289")},
		config.VendorCodex:      {named("codex", pin.TestedCodex), named("codex", pin.TestedCodex)},
	} {
		t.Run(harness+"'s run and its gate judged again", func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			s.pinBoth()
			if harness == config.VendorCodex {
				codexBuilder(t, s)
			}
			tk := s.ticket(goodBody)
			s.setLimit(tk.ID, 2)
			s.session.work = threeLines(t)
			first, err := s.driver.Run(t.Context(), tk.ID)
			if err == nil || first.Failure == nil || first.Failure.Stage != StageGate {
				t.Fatalf("the run should fail at the gate: %+v, %v", first, err)
			}
			if rec := s.record(first.RunID); rec.Harness != harness || !maps.Equal(rec.Versions, want.run) {
				t.Errorf("the %s run's versions %v, want %v", rec.Harness, rec.Versions, want.run)
			}
			s.setLimit(tk.ID, 10)
			again, err := s.driver.GateAgain(t.Context(), tk.ID)
			if err != nil {
				t.Fatalf("GateAgain: %v", err)
			}
			if rec := s.record(again.RunID); rec.Harness != harness || !maps.Equal(rec.Versions, want.again) {
				t.Errorf("the %s gate-again's versions %v, want %v", rec.Harness, rec.Versions, want.again)
			}
		})
	}
	t.Run("a Codex shadow of a Claude Code run", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		s.pinBoth()
		tk, real := s.shadowed()
		if want := named("claude", "9.9.9"); !maps.Equal(real.Versions, want) {
			t.Errorf("the real run's versions %v, want %v", real.Versions, want)
		}
		// The shadow is a command of its own, with a Driver that has read no
		// Claude login, its Builder web now on Codex.
		web := strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `account = "claude"`, `account = "plan"`, `model = "claude-fable-5-1"`, `model = "gpt-6-astra"`).Replace(testutil.CharterBuilder("web", s.remote, "plain"))
		s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + web}, "web on Codex")
		s.svc.Builders, s.svc.Place = s.driver.Charter.Builders.Names(), s.driver.Charter.Place
		s.driver.Config.SetAccount(config.AccountKey{Server: config.ServerOpenAI, Name: "plan"}, config.Account{Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"})
		s.driver.Secrets.Accounts["TEAM_OPENAI_KEY"] = testCodexKey
		s.driver.Secrets.Login, s.driver.Secrets.LoginVar = "", ""
		s.driver.Codex = s.session
		res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if err != nil {
			t.Fatalf("the shadow: %+v, %v", res, err)
		}
		if rec, want := s.record(res.RunID), named("codex", pin.TestedCodex); rec.Harness != config.VendorCodex || rec.ShadowOf != real.RunID || !maps.Equal(rec.Versions, want) {
			t.Errorf("the %s shadow's versions %v, want %v", rec.Harness, rec.Versions, want)
		}
	})
}

// pinBoth gives the scratch's Driver a pin that holds and names both CLIs,
// Claude Code at 2.1.289 and Codex at the tested version, its Codex a package
// in the scratch's tools folder where `saasy pin set` keeps one, since a Codex
// run checks that one itself.
func (s *scratch) pinBoth() {
	s.t.Helper()
	codex := s.p.PinnedCodex(pin.TestedCodex)
	pkg := filepath.Dir(filepath.Dir(codex))
	for name, text := range map[string]string{"codex-package.json": "{}\n", "bin/codex": "#!/bin/sh\n", "bin/codex-code-mode-host": "#!/bin/sh\n"} {
		path := filepath.Join(pkg, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			s.t.Fatal(err)
		}
	}
	sum, err := pin.HashTree(pkg)
	if err != nil {
		s.t.Fatal(err)
	}
	s.driver.Pin = &config.Pin{
		Claude:  config.PinnedTool{Version: "2.1.289", Path: "/tools/claude/2.1.289/claude", SHA256: strings.Repeat("a", 64)},
		Runtime: config.PinnedTool{Version: "0.0.78", Path: "/lib/srt/dist/cli.js", SHA256: strings.Repeat("b", 64)},
		Node:    config.PinnedTool{Version: "v25.9.0", Path: "/opt/node/bin/node", SHA256: strings.Repeat("c", 64)},
		Codex:   &config.PinnedTool{Version: pin.TestedCodex, Path: codex, SHA256: sum},
	}
	s.driver.VerifyPin = func(config.Pin) error { return nil }
}

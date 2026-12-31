//go:build integration

package run

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// On a pin whose Codex is older than the tested one, every pinned file what
// it was: a Codex Builder's run is refused before its claim, nothing claimed
// and no session started, naming the pinned and tested versions, the Codex
// to install, and `saasy pin set`, with no restart of the daemon; a Codex Builder's
// shadow is refused before its start, no record of it written and no session
// started; and a Claude Builder's run goes on. That pin.Verify passes such a
// pin is pin's TestSaasyPinShowsAnOlderPinnedCodexAsRefused; the refusal's
// words, version by version, TestAnOlderPinnedCodexRefusesACodexBuildersRun.
func TestAnOlderPinnedCodexStopsCodexRunsAlone(t *testing.T) {
	t.Parallel()
	const older = "0.164.0"
	says := []string{"the pinned Codex is version " + older, pin.TestedCodex + ", the version this saasy was tested with", "install Codex " + pin.TestedCodex + " and run `saasy pin set`"}
	t.Run("a Codex Builder's run", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		codexBuilder(t, s)
		s.pinBoth()
		s.driver.Pin.Codex = pinnedCodexAt(t, s.p, older)
		tk := s.ticket(goodBody)
		res, err := s.driver.Run(s.ctx, tk.ID)
		for _, want := range says {
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "restart") {
				t.Errorf("want a refusal before the claim saying %q, and no restart, got %v", want, err)
			}
		}
		if res.Status != "" || len(s.runs()) != 0 || s.session.launched != 0 || s.read(tk.ID).Status != ticket.StatusReady {
			t.Errorf("a refused run claimed or started something: %+v", res)
		}
	})
	t.Run("a Codex Builder's shadow and a Claude Builder's run", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		s.pinBoth()
		s.driver.Pin.Codex = pinnedCodexAt(t, s.p, older)
		// The real run is api's, a Claude Builder's, on the older pin.
		tk, real := s.shadowed()
		if real.Harness != config.VendorClaudeCode || real.Status != ticket.StatusInReview {
			t.Fatalf("the Claude Builder's run on the older pin: %s, %s", real.Harness, real.Status)
		}
		launched := s.session.launched
		web := strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `account = "claude"`, `account = "plan"`, `model = "claude-fable-5-1"`, `model = "gpt-6-astra"`).Replace(testutil.CharterBuilder("web", s.remote, "plain"))
		s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + web}, "web on Codex")
		s.svc.Builders, s.svc.Place = s.driver.Charter.Builders.Names(), s.driver.Charter.Place
		s.driver.Config.SetAccount(config.AccountKey{Server: config.ServerOpenAI, Name: "plan"}, config.Account{Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"})
		s.driver.Secrets.Accounts["TEAM_OPENAI_KEY"] = testCodexKey
		s.driver.Secrets.Login, s.driver.Secrets.LoginVar = "", ""
		s.driver.Codex = s.session
		res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		for _, want := range says {
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "restart") {
				t.Errorf("want the shadow refused before its start saying %q, and no restart, got %v", want, err)
			}
		}
		if res.RunID != "" || len(s.svc.Store.ShadowsOf(tk.ID)) != 0 || s.session.launched != launched {
			t.Errorf("a refused shadow started something: %+v", res)
		}
	})
}

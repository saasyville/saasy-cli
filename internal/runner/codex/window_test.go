package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// saasy's list holds each Codex model's largest context window, the bundled
// max_context_window of Codex 0.177.4 (gpt-6.3-astra's) and 0.164.0 (the
// rest's); a Codex run's config.toml sets model_context_window at it, as the
// golden holds it and as a launch writes it from the list, compaction left to
// Codex's own; and no Claude model has one, so a Claude run's settings, which
// read none, are unchanged.
func TestACodexRunAtItsModelsLargestWindow(t *testing.T) {
	for _, id := range []string{"gpt-6.3-astra", "gpt-6-astra", "gpt-6.1-sol", "gpt-6-luna"} {
		if m, ok := config.ListedModel(config.VendorCodex, id); !ok || m.ContextWindow != 872000 || config.ContextWindow(config.VendorCodex, id) != 872000 {
			t.Errorf("%s: %+v, %v", id, m, ok)
		}
	}
	for _, m := range config.Models[config.VendorClaudeCode] {
		if m.ContextWindow != 0 || config.ContextWindow(config.VendorClaudeCode, m.ID) != 0 {
			t.Errorf("a Claude model carries a window: %+v", m)
		}
	}
	golden, err := os.ReadFile(filepath.Join("testdata", "config.golden.toml"))
	if err != nil || !strings.Contains(string(golden), "\nmodel_reasoning_effort = \"max\"\nmodel_context_window = 872000\n") || strings.Contains(string(golden), "auto_compact") {
		t.Errorf("the golden config.toml: %v\n%s", err, golden)
	}
	if conf := configTOML(homeConfig{Model: "m", Effort: "max"}); strings.Contains(conf, "model_context_window") {
		t.Errorf("a model with no window in the list is given one:\n%s", conf)
	}

	l, spec, _, _ := fixture(t)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if conf := read(filepath.Join(spec.RunDir, homeName, configFile)); spec.Model != "gpt-6-astra" || !strings.Contains(conf, "\nmodel_context_window = 872000\n") {
		t.Errorf("the launch's config.toml for %s:\n%s", spec.Model, conf)
	}
}

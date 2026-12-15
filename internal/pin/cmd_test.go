package pin

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The versions saasy is tested on are Claude Code's 2.1.292 and Codex's
// 0.177.4: the two pin with no flag, and 2.1.293 beside the one, and 0.177.5
// beside the other, are each refused without --untested, nothing pinned, and
// Codex 0.177.5 is pinned with it, untested by saasy. A Codex older than
// 0.177.4 is left out instead, the rest pinned
// (TestACodexOlderThanTheTestedOneIsLeftOut).
func TestOnlyTheTestedVersionsPinWithNoFlag(t *testing.T) {
	m := newMachine(t)
	m.claudeAt(t, "2.1.292")
	m.withCodex(t, "0.177.4")
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set of the tested versions: %v\n%s", err, said)
	}
	if cfg, err := config.Read(m.paths); err != nil || cfg.Pin == nil || cfg.Pin.Claude.Version != "2.1.292" || cfg.Pin.Codex == nil || cfg.Pin.Codex.Version != "0.177.4" {
		t.Errorf("the pin of the tested versions: %+v, %v", cfg.Pin, err)
	}
	for name, c := range map[string]struct{ claude, codex, says string }{
		"Claude Code 2.1.293": {"2.1.293", "0.177.4", "the vendor CLI installed is version 2.1.293, and this saasy was tested with 2.1.292"},
		"Codex 0.177.5":       {"2.1.292", "0.177.5", "Codex installed is version 0.177.5, and this saasy was tested with 0.177.4"},
	} {
		m := newMachine(t)
		m.claudeAt(t, c.claude)
		m.withCodex(t, c.codex)
		said, err := pinCommand(t, m, "set")
		if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "`saasy pin set --untested`") {
			t.Errorf("%s: %v\n%s", name, err, said)
		}
		if cfg, err := config.Read(m.paths); err != nil || cfg.Pin != nil {
			t.Errorf("%s: pinned %+v, %v", name, cfg.Pin, err)
		}
	}
	// --untested makes no proof for Codex alone, so this needs no charter.
	m = newMachine(t)
	m.claudeAt(t, "2.1.292")
	m.withCodex(t, "0.177.5")
	if said, err := pinCommand(t, m, "set", "--untested"); err != nil || !strings.Contains(said, "untested by saasy: Codex is pinned at version 0.177.5, and this saasy was tested with 0.177.4") {
		t.Errorf("pin set --untested of Codex 0.177.5: %v\n%s", err, said)
	}
	if cfg, err := config.Read(m.paths); err != nil || cfg.Pin == nil || cfg.Pin.Claude.Version != "2.1.292" || cfg.Pin.Codex == nil || cfg.Pin.Codex.Version != "0.177.5" {
		t.Errorf("the pin of Codex 0.177.5 under --untested: %+v, %v", cfg.Pin, err)
	}
}

// Each notice of an untested pin ends saying that `saasy pin set` with the
// tested version installed pins it, which is true on a machine that never
// pinned that version too.
func TestTheUntestedNoticesSayPinSetPinsTheTestedVersion(t *testing.T) {
	p := config.Pin{Claude: config.PinnedTool{Version: "2.1.293"}, Codex: &config.PinnedTool{Version: "0.177.5"}}
	for notice, want := range map[string]string{
		UntestedNotice(p):      "; `saasy pin set` with " + TestedClaude + " installed pins it",
		UntestedCodexNotice(p): "; `saasy pin set` with " + TestedCodex + " installed pins it",
	} {
		if !strings.HasSuffix(notice, want) {
			t.Errorf("the notice %q does not end %q", notice, want)
		}
	}
}

// A pin that fails its check before it is written is refused, and the
// config is as it was, though what is installed now would pin another.
func TestAPinThatFailsItsVerifyLeavesTheConfigAsItWas(t *testing.T) {
	m := testedMachine(t)
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set: %v\n%s", err, said)
	}
	before, err := os.ReadFile(m.paths.Config())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Read(m.paths)
	if err != nil || cfg.Pin == nil {
		t.Fatalf("the pin: %+v, %v", cfg, err)
	}
	was := *cfg.Pin
	write(t, m.node, "an updated interpreter\n", 0o755)
	old := verify
	t.Cleanup(func() { verify = old })
	var checked []config.Pin
	verify = func(_ config.Paths, p config.Pin) error {
		checked = append(checked, p)
		return errors.New("the pinned interpreter changed while it was checked")
	}
	if said, err := pinCommand(t, m, "set"); err == nil || !strings.Contains(err.Error(), "changed while it was checked") {
		t.Errorf("pin set of a pin that fails its check: %v\n%s", err, said)
	}
	if after, err := os.ReadFile(m.paths.Config()); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the config changed:\n%s\nwas:\n%s", after, before)
	}
	if len(checked) != 1 || checked[0].Node.SHA256 == was.Node.SHA256 {
		t.Errorf("the check was not made once, of the pin what is installed now gives: %+v", checked)
	}
}

// `saasy pin` with no pin says there is none; with saasy's copy of the vendor
// CLI changed, it names the problem and why.
func TestSaasyPinSaysThereIsNoPinOrWhatFailsItsVerify(t *testing.T) {
	m := testedMachine(t)
	if said, err := pinCommand(t, m); err != nil || !strings.Contains(said, "no pin: no Builder run starts on this machine until `saasy pin set` has pinned its tools") {
		t.Errorf("saasy pin with no pin: %v\n%s", err, said)
	}
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set: %v\n%s", err, said)
	}
	cfg, err := config.Read(m.paths)
	if err != nil || cfg.Pin == nil {
		t.Fatalf("the pin: %+v, %v", cfg, err)
	}
	write(t, cfg.Pin.Claude.Path, "the vendor CLI, changed\n", 0o755)
	said, err := pinCommand(t, m)
	if err != nil || !strings.Contains(said, "problem the pinned vendor CLI, "+cfg.Pin.Claude.Path+", is not what was pinned as version "+TestedClaude+": the file's content changed") || strings.Contains(said, "every pinned file is what it was") {
		t.Errorf("saasy pin with the copy changed: %v\n%s", err, said)
	}
}

// `saasy pin` once the installed vendor CLI changed in place, saasy's copy
// untouched, says the pin is what it was and what is installed differs.
func TestSaasyPinSaysWhatIsInstalledDiffersFromThePin(t *testing.T) {
	m := testedMachine(t)
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set: %v\n%s", err, said)
	}
	write(t, m.claude, "the vendor CLI, updated in place\n", 0o755)
	said, err := pinCommand(t, m)
	if err != nil || !strings.Contains(said, "what is installed differs from the pin") || strings.Contains(said, "the pin is what is installed") || !strings.Contains(said, "ok every pinned file is what it was") {
		t.Errorf("saasy pin with the installed CLI changed: %v\n%s", err, said)
	}
}

// `saasy pin` changes nothing, as text or as JSON, though what is installed
// would pin another version: the config's bytes and the tools folder's
// listing are as they were.
func TestSaasyPinChangesNothing(t *testing.T) {
	m := testedMachine(t)
	m.withCodex(t, TestedCodex)
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set: %v\n%s", err, said)
	}
	m.claudeAt(t, "2.1.293")
	listing := func() string {
		var b strings.Builder
		err := filepath.WalkDir(m.paths.Tools(), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "%s\t%s\t%d\n", path, info.Mode(), info.Size())
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	tools := listing()
	before, err := os.ReadFile(m.paths.Config())
	if err != nil {
		t.Fatal(err)
	}
	for _, asJSON := range []bool{false, true} {
		if said, err := pinRun(t, m, asJSON); err != nil || !strings.Contains(said, "2.1.293") {
			t.Fatalf("saasy pin, JSON %v: %v\n%s", asJSON, err, said)
		}
		if after, err := os.ReadFile(m.paths.Config()); err != nil || !bytes.Equal(before, after) {
			t.Errorf("saasy pin, JSON %v, changed the config:\n%s\nwas:\n%s", asJSON, after, before)
		}
		if now := listing(); now != tools {
			t.Errorf("saasy pin, JSON %v, changed the tools folder:\n%s\nwas:\n%s", asJSON, now, tools)
		}
	}
}

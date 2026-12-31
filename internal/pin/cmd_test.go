package pin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The versions saasy is tested on are Claude Code's 2.1.354 and Codex's
// 0.177.4: the two pin with no flag, and 2.1.292, the version tested before
// it, and 2.1.355 beside the one, and 0.177.5 beside the other, are each
// refused without --untested, nothing pinned, and Codex 0.177.5 is pinned
// with it, untested by saasy. A Codex older than 0.177.4 is left out instead,
// the rest pinned (TestACodexOlderThanTheTestedOneIsLeftOut).
func TestOnlyTheTestedVersionsPinWithNoFlag(t *testing.T) {
	m := newMachine(t)
	m.claudeAt(t, "2.1.354")
	m.withCodex(t, "0.177.4")
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set of the tested versions: %v\n%s", err, said)
	}
	if cfg, err := config.Read(m.paths); err != nil || cfg.Pin == nil || cfg.Pin.Claude.Version != "2.1.354" || cfg.Pin.Codex == nil || cfg.Pin.Codex.Version != "0.177.4" {
		t.Errorf("the pin of the tested versions: %+v, %v", cfg.Pin, err)
	}
	for name, c := range map[string]struct{ claude, codex, says string }{
		"Claude Code 2.1.292": {"2.1.292", "0.177.4", "the vendor CLI installed is version 2.1.292, and this saasy was tested with 2.1.354"},
		"Claude Code 2.1.355": {"2.1.355", "0.177.4", "the vendor CLI installed is version 2.1.355, and this saasy was tested with 2.1.354"},
		"Codex 0.177.5":       {"2.1.354", "0.177.5", "Codex installed is version 0.177.5, and this saasy was tested with 0.177.4"},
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
	m.claudeAt(t, "2.1.354")
	m.withCodex(t, "0.177.5")
	if said, err := pinCommand(t, m, "set", "--untested"); err != nil || !strings.Contains(said, "untested by saasy: Codex is pinned at version 0.177.5, and this saasy was tested with 0.177.4") {
		t.Errorf("pin set --untested of Codex 0.177.5: %v\n%s", err, said)
	}
	if cfg, err := config.Read(m.paths); err != nil || cfg.Pin == nil || cfg.Pin.Claude.Version != "2.1.354" || cfg.Pin.Codex == nil || cfg.Pin.Codex.Version != "0.177.5" {
		t.Errorf("the pin of Codex 0.177.5 under --untested: %+v, %v", cfg.Pin, err)
	}
}

// Each notice of an untested pin ends saying that `saasy pin set` with the
// tested version installed pins it, 2.1.354 for the vendor CLI, which is true
// on a machine that never pinned that version too.
func TestTheUntestedNoticesSayPinSetPinsTheTestedVersion(t *testing.T) {
	p := config.Pin{Claude: config.PinnedTool{Version: "2.1.293"}, Codex: &config.PinnedTool{Version: "0.177.5"}}
	for notice, want := range map[string]string{
		UntestedNotice(p):      "; `saasy pin set` with 2.1.354 installed pins it",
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

// pin set cut short writes nothing, each of its checks of its context found
// out by rows of its own. Cancelled after the look, as Codex answers, it
// copies nothing and leaves the config as it was, where the tested Codex
// answered, which the copy would follow without the check, and where a newer
// one did with no --untested, whose refusal would. Cancelled before the
// write, as the pin is verified, it leaves the config as it was, and so where
// the codex died first, its version unread, and the context was cancelled
// only after the look.
func TestAPinSetCutShortWritesNothing(t *testing.T) {
	cancelInVerify := func(t *testing.T, cancel context.CancelFunc) {
		old := verify
		t.Cleanup(func() { verify = old })
		verify = func(config.Paths, config.Pin) error {
			cancel()
			return nil
		}
	}
	for name, cut := range map[string]func(t *testing.T, m *machine, cancel context.CancelFunc){
		"after the look": func(_ *testing.T, m *machine, cancel context.CancelFunc) {
			m.finder.CodexAnswer = func(context.Context, string) (string, error) {
				cancel()
				return "codex-cli " + TestedCodex, nil
			}
		},
		"after the look, a newer Codex": func(_ *testing.T, m *machine, cancel context.CancelFunc) {
			m.finder.CodexAnswer = func(context.Context, string) (string, error) {
				cancel()
				return "codex-cli 0.177.5", nil
			}
		},
		"before the write": func(t *testing.T, _ *machine, cancel context.CancelFunc) { cancelInVerify(t, cancel) },
		"before the write, the codex dying first": func(t *testing.T, m *machine, cancel context.CancelFunc) {
			m.finder.CodexAnswer = func(context.Context, string) (string, error) {
				return "", errors.New("failed (signal: interrupt)")
			}
			cancelInVerify(t, cancel)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := testedMachine(t)
			mustPin(t, m)
			m.withCodex(t, TestedCodex)
			before, err := os.ReadFile(m.paths.Config())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cut(t, m, cancel)
			said, err := pinRunIn(ctx, t, m, false, "set")
			if after, _ := os.ReadFile(m.paths.Config()); !errors.Is(err, context.Canceled) || !bytes.Equal(before, after) {
				t.Errorf("pin set cut short %s: %v\n%s\nthe config:\n%s", name, err, said, after)
			}
			if copied := tree(t, filepath.Join(m.paths.Tools(), "codex")); strings.HasPrefix(name, "after the look") && copied != "" {
				t.Errorf("pin set cut short after the look copied Codex:\n%s", copied)
			}
		})
	}
}

// pin set says that the runs refused for want of it are tried again where the
// Codex it pins was not held at that version: versions are compared as numbers, so one written two ways is
// the same; another form is compared by its text.
func TestCodexMovedComparesVersionsAsNumbers(t *testing.T) {
	at := func(version string) *config.Pin { return &config.Pin{Codex: &config.PinnedTool{Version: version}} }
	for _, c := range []struct {
		before *config.Pin
		now    string
		moved  bool
	}{
		{at("0.177.4"), "0.177.04", false}, {at("00.177.4"), "0.177.4", false}, {at("0.177.4"), "0.177.5", true},
		{at("0.177.4-alpha.2"), "0.177.4-alpha.2", false}, {at("0.177"), "0.177.4", true}, {&config.Pin{}, "0.177.4", true}, {nil, "0.177.4", true},
	} {
		if got := codexMoved(c.before, *at(c.now)); got != c.moved {
			t.Errorf("Codex %s, then %s: moved %v, want %v", codexSaid(c.before), c.now, got, c.moved)
		}
	}
	if codexMoved(at(TestedCodex), config.Pin{}) {
		t.Error("a pin with no Codex moved Codex")
	}
}

// codexSaid is a pin's Codex version for a message, "none" for none.
func codexSaid(p *config.Pin) string {
	if p == nil || p.Codex == nil {
		return "none"
	}
	return p.Codex.Version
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

// `saasy pin` tells Codex's part of the pin by what `saasy pin set` would pin:
// with no Codex pinned and an older one installed, which it would leave out,
// the pin is what is installed, beside the "not pinned:" line; with no Codex
// pinned and the tested one installed, what is installed differs, with the
// real-CLI tests' mend; and with a Codex pinned and an older one installed
// under another digest, or one whose version cannot be read, what is
// installed differs, pointing at the "not pinned:" or the "unread:" line, with
// no real-CLI tests' mend.
func TestSaasyPinComparesCodexsPartAsPinSetWouldPinIt(t *testing.T) {
	realCLI := "run the real-CLI tests on it before `saasy pin set` moves the pin to it"
	leftOut := "not pinned: Codex is left out of what `saasy pin set` would pin"
	for _, c := range []struct {
		name      string
		pinned    bool   // the tested Codex pinned before the installed one
		installed string // the version of the Codex installed after, "" for one unread
		says, not []string
	}{
		{"no Codex pinned and an older one installed", false, "0.164.0",
			[]string{leftOut, "the pin is what is installed"}, []string{"differs from the pin", "real-CLI tests"}},
		{"no Codex pinned and the tested one installed", false, TestedCodex,
			[]string{"what is installed differs from the pin; " + realCLI}, []string{"the pin is what is installed", "not pinned:"}},
		{"a Codex pinned and an older one installed", true, "0.164.0",
			[]string{leftOut, "what is installed differs from the pin: the codex on the PATH is left out of what `saasy pin set` would pin, as the \"not pinned:\" line above says, with its mend"},
			[]string{"the pin is what is installed", "real-CLI tests"}},
		{"a Codex pinned and an unread one installed", true, "",
			[]string{"unread: Codex ", "what is installed differs from the pin: the codex on the PATH is no package the pin holds, and its version could not be read, as the \"unread:\" line above says, with its mend"},
			[]string{"the pin is what is installed", "real-CLI tests"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := testedMachine(t)
			if c.pinned {
				m.withCodex(t, TestedCodex)
			}
			mustPin(t, m)
			if c.installed == "" {
				m.unreadCodex(t, unreadCodexes[0].program)
			} else {
				m.withCodex(t, c.installed)
			}
			said, err := pinCommand(t, m)
			if err != nil {
				t.Fatalf("saasy pin: %v\n%s", err, said)
			}
			for _, s := range c.says {
				if !strings.Contains(said, s) {
					t.Errorf("saasy pin does not say %q:\n%s", s, said)
				}
			}
			for _, s := range c.not {
				if strings.Contains(said, s) {
					t.Errorf("saasy pin says %q:\n%s", s, said)
				}
			}
		})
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

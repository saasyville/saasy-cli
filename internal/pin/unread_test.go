package pin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// asked reports whether Codex was started since forget: linkCodex's record.
func (m *machine) asked() bool {
	_, err := os.Lstat(filepath.Join(m.base, "codex-home"))
	return err == nil
}

// forget clears the record that Codex was started, and has it hang if it is
// started again, its answer bounded at unreadBound.
func (m *machine) forget(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(m.base, "codex-home")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	write(t, filepath.Join(m.base, "codex-hangs"), "", 0o644)
	old := codexTimeout
	t.Cleanup(func() { codexTimeout = old })
	codexTimeout = unreadBound
}

// mustPin runs `saasy pin set` on m and fails the test where it fails.
func mustPin(t *testing.T, m *machine) {
	t.Helper()
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set: %v\n%s", err, said)
	}
}

// tree lists a folder's paths, modes, and sizes, "" where it is absent.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err == nil {
			fmt.Fprintf(&b, "%s\t%s\t%d\n", path, info.Mode(), info.Size())
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return b.String()
}

// A package whose digest is the pinned Codex's, its copy verifying, is known
// by its files: `saasy pin set` and `saasy pin` never start its bin/codex,
// which would hang, its version is the pin's, and `saasy pin` says the pin is
// what is installed. Known so, an older held Codex is left out and dropped,
// `saasy pin` still saying the pin is what is installed, by the digest, and a
// newer one refused without --untested, the config as it was, and pinned with
// it, untested by saasy. A held pin whose copy fails its verify matches
// nothing, so the package is asked, and where it does not answer `saasy pin`
// says the pin is what is installed, by the digest; and a package that cannot
// be hashed is left out with no ask.
func TestAPackageThePinHoldsIsKnownByItsFilesAndNotStarted(t *testing.T) {
	m := testedMachine(t)
	m.withCodex(t, TestedCodex)
	mustPin(t, m)
	m.forget(t)
	said, err := pinCommand(t, m, "set")
	cfg, _ := config.Read(m.paths)
	if err != nil || m.asked() || cfg.Pin.Codex == nil || cfg.Pin.Codex.Version != TestedCodex || strings.Contains(said, "unread") || strings.Contains(said, "was not pinned before") {
		t.Errorf("pin set of the pinned package, Codex started %v: %+v, %v\n%s", m.asked(), cfg.Pin.Codex, err, said)
	}
	var st struct {
		Installed config.Pin `json:"installed"`
	}
	raw, jerr := pinJSON(t, m)
	if said, err := pinCommand(t, m); err != nil || jerr != nil || json.Unmarshal([]byte(raw), &st) != nil || m.asked() || !strings.Contains(said, "the pin is what is installed") || st.Installed.Codex == nil || st.Installed.Codex.Version != TestedCodex {
		t.Errorf("saasy pin beside the pinned package, Codex started %v: %v, %v\n%s\n%s", m.asked(), err, jerr, said, raw)
	}

	older := testedMachine(t)
	pinnedBefore(t, older, "0.164.0")
	older.forget(t)
	if said, err := pinCommand(t, older); err != nil || older.asked() || !strings.Contains(said, "the package the pin holds, is version 0.164.0, which is older than "+TestedCodex) || !strings.Contains(said, "refused: Codex is pinned at version 0.164.0") || !strings.Contains(said, "the pin is what is installed") {
		t.Errorf("saasy pin beside an older pinned package, Codex started %v: %v\n%s", older.asked(), err, said)
	}
	said, err = pinCommand(t, older, "set")
	if cfg, _ := config.Read(older.paths); err != nil || older.asked() || cfg.Pin.Codex != nil || !strings.Contains(said, "Codex is left out of the pin") {
		t.Errorf("pin set beside an older pinned package, Codex started %v: %+v, %v\n%s", older.asked(), cfg.Pin, err, said)
	}

	newer := testedMachine(t)
	pinnedBefore(t, newer, "0.177.5")
	newer.forget(t)
	before, _ := os.ReadFile(newer.paths.Config())
	_, err = pinCommand(t, newer, "set")
	if after, _ := os.ReadFile(newer.paths.Config()); err == nil || !strings.Contains(err.Error(), "Codex installed is version 0.177.5") || !strings.Contains(err.Error(), "`saasy pin set --untested`") || !bytes.Equal(before, after) || newer.asked() {
		t.Errorf("pin set beside a newer pinned package, Codex started %v: %v", newer.asked(), err)
	}
	said, err = pinCommand(t, newer, "set", "--untested")
	if cfg, _ := config.Read(newer.paths); err != nil || newer.asked() || cfg.Pin.Codex == nil || cfg.Pin.Codex.Version != "0.177.5" || !strings.Contains(said, "untested by saasy: Codex is pinned at version 0.177.5") {
		t.Errorf("pin set --untested beside a newer pinned package, Codex started %v: %+v, %v\n%s", newer.asked(), cfg.Pin, err, said)
	}

	changed := testedMachine(t)
	changed.withCodex(t, TestedCodex)
	mustPin(t, changed)
	write(t, filepath.Join(changed.paths.Tools(), "codex", TestedCodex, "package", "codex-resources", "voice"), "changed", 0o644)
	if err := os.Remove(filepath.Join(changed.base, "codex-home")); err != nil {
		t.Fatal(err)
	}
	if said, err := pinCommand(t, changed); err != nil || !changed.asked() || !strings.Contains(said, "problem the pinned Codex") {
		t.Errorf("saasy pin beside a pinned package whose copy fails its verify, Codex started %v: %v\n%s", changed.asked(), err, said)
	}
	changed.forget(t)
	if said, err := pinCommand(t, changed); err != nil || !changed.asked() || !strings.Contains(said, "unread: Codex ") || strings.Contains(said, "no package the pin holds") || !strings.Contains(said, "the pin is what is installed") {
		t.Errorf("saasy pin beside a pinned package that does not answer, whose copy fails its verify, Codex started %v: %v\n%s", changed.asked(), err, said)
	}

	pipe := testedMachine(t)
	cask := pipe.withCodex(t, TestedCodex)
	if err := syscall.Mkfifo(filepath.Join(filepath.Dir(filepath.Dir(cask)), "codex-resources", "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if said, err := pinCommand(t, pipe, "set"); err != nil || pipe.asked() || !strings.Contains(said, "Codex is left out of the pin") || !strings.Contains(said, "is neither a file, a folder, nor a link") {
		t.Errorf("pin set beside a package that cannot be hashed, Codex started %v: %v\n%s", pipe.asked(), err, said)
	}
}

// Codex is asked its version within its own bound, never the interpreter's:
// one that answers once the interpreter's bound has passed is read. A bound
// of whole seconds is said in seconds.
func TestCodexIsAskedWithinItsOwnBound(t *testing.T) {
	oldNode, oldCodex := nodeTimeout, codexTimeout
	t.Cleanup(func() { nodeTimeout, codexTimeout = oldNode, oldCodex })
	nodeTimeout, codexTimeout = 100*time.Millisecond, 10*time.Second
	m := testedMachine(t)
	write(t, m.withCodex(t, TestedCodex), "#!/bin/sh\nsleep 0.5\necho codex-cli "+TestedCodex+"\n", 0o755)
	if found, err := m.finder.Look(t.Context(), m.paths, nil); err != nil || found.Unread != "" || found.Pin.Codex == nil || found.Pin.Codex.Version != TestedCodex {
		t.Errorf("a Codex that answers past the interpreter's bound: %+v, %v", found, err)
	}
	for d, said := range map[time.Duration]string{60 * time.Second: "60 seconds", 10 * time.Second: "10 seconds", unreadBound: "300ms"} {
		if got := boundSaid(d); got != said {
			t.Errorf("the bound %v is said %q, want %q", d, got, said)
		}
	}
}

// heldCodexes are the Codexes a pin may hold where a new package's version is
// unread: each set up on a machine, whether pin set keeps it, and what is
// said of it.
var heldCodexes = []struct {
	name string
	hold func(t *testing.T, m *machine)
	kept bool
	says []string
}{
	{"the tested Codex", func(t *testing.T, m *machine) { m.withCodex(t, TestedCodex); mustPin(t, m) }, true,
		[]string{"The pin keeps Codex " + TestedCodex + ", as it held it: " + unreadMend + "."}},
	{"an older Codex", func(t *testing.T, m *machine) { pinnedBefore(t, m, "0.164.0") }, false,
		[]string{"The Codex the pin held, version 0.164.0, is dropped: it is older than " + TestedCodex + ", the version this saasy was tested with"}},
	{"a copy changed", func(t *testing.T, m *machine) {
		m.withCodex(t, TestedCodex)
		mustPin(t, m)
		write(t, filepath.Join(m.paths.Tools(), "codex", TestedCodex, "package", "codex-resources", "voice"), "changed", 0o644)
	}, false, []string{"The Codex the pin held, version " + TestedCodex + ", is dropped, since it fails its verify", "a file of its package was changed, added, or removed"}},
	{"the lone codex", func(t *testing.T, m *machine) {
		m.withCodex(t, TestedCodex)
		mustPin(t, m)
		cfg, err := config.Read(m.paths)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Pin.Codex.Path = filepath.Join(m.paths.Tools(), "codex", TestedCodex, "codex")
		write(t, cfg.Pin.Codex.Path, "the lone codex\n", 0o755)
		if err := config.Save(m.paths, cfg); err != nil {
			t.Fatal(err)
		}
	}, false, []string{"The Codex the pin held, version " + TestedCodex + ", is dropped, since it fails its verify", "saasy's copy of codex alone"}},
	{"none", mustPin, false, nil},
}

// A new package whose Codex fails, is ended by a signal, does not answer
// within its bound, or cannot be started is unread, never counted as older:
// pin set pins Claude Code, the sandbox runtime, and the interpreter from what
// is installed, keeps the tested Codex the pin held as it was, copying
// nothing, and drops an older one, one whose copy fails its verify, and one
// of the lone shape, saying why, or pins none where none was held; it says
// how the ask failed and to run it again once `codex --version` answers, in
// text and in both commands' JSON as codex_unread, never codex_left_out.
// `saasy pin` shows the installed Codex unread and what is installed
// differing from the pin, and, with no pin, compares nothing. The next pin
// set, Codex answering, says that the runs refused for want of it are tried again
// where the Codex it pins was not held, and asks for no restart.
func TestAnUnreadCodexKeepsASoundPinAndDropsAnyOther(t *testing.T) {
	triedAgain := "Codex " + TestedCodex + " was not pinned before: a running `saasy serve` tries the runs that were refused for want of it again by itself"
	for _, u := range unreadCodexes {
		for _, h := range heldCodexes {
			t.Run(u.name+"/"+h.name, func(t *testing.T) {
				m := testedMachine(t)
				h.hold(t, m)
				before, err := config.Read(m.paths)
				if err != nil {
					t.Fatal(err)
				}
				copies := tree(t, filepath.Join(m.paths.Tools(), "codex"))
				m.unreadCodex(t, u.program)
				write(t, m.node, "an updated interpreter\n", 0o755)
				said, err := pinCommand(t, m, "set")
				cfg, _ := config.Read(m.paths)
				node, _ := HashInterpreter(m.node)
				if err != nil || cfg.Pin == nil || cfg.Pin.Node.SHA256 != node || cfg.Pin.Claude.Version != TestedClaude || (cfg.Pin.Codex != nil) != h.kept {
					t.Fatalf("pin set: %v, the pin %+v\n%s", err, cfg.Pin, said)
				}
				if h.kept && (*cfg.Pin.Codex != *before.Pin.Codex || tree(t, filepath.Join(m.paths.Tools(), "codex")) != copies) {
					t.Errorf("the Codex kept is %+v, held as %+v, or a copy was made", cfg.Pin.Codex, before.Pin.Codex)
				}
				want := append([]string{"unread: Codex ", u.says, ", so its version could not be read."}, h.says...)
				if !h.kept {
					want = append(want, "No Codex is pinned, and no Codex Builder's run starts on this machine until one is: "+unreadMend+".")
				}
				for _, s := range want {
					if !strings.Contains(said, s) {
						t.Errorf("pin set does not say %q:\n%s", s, said)
					}
				}
				for _, s := range []string{"counts as older", "left out", "install Codex", CodexInstall} {
					if strings.Contains(said, s) || h.kept && strings.Contains(said, "older") {
						t.Errorf("pin set says %q, or older of a Codex it keeps:\n%s", s, said)
					}
				}
				for _, args := range [][]string{{}, {"set"}} {
					var got map[string]any
					raw, err := pinJSON(t, m, args...)
					if err != nil || json.Unmarshal([]byte(raw), &got) != nil || !strings.Contains(fmt.Sprint(got["codex_unread"]), u.says) || got["codex_left_out"] != nil {
						t.Errorf("pin %v --json: %v\n%s", args, err, raw)
					}
				}
				said, err = pinCommand(t, m)
				for _, s := range []string{"unread  " + filepath.Join(m.base, "Caskroom", "codex", TestedCodex, "bin", "codex"), "unread: Codex ", u.says, unreadMend,
					"what is installed differs from the pin: the codex on the PATH is no package the pin holds, and its version could not be read"} {
					if err != nil || !strings.Contains(said, s) {
						t.Errorf("saasy pin: %v, does not say %q\n%s", err, s, said)
					}
				}
				if h.name == "a copy changed" {
					if err := os.RemoveAll(filepath.Join(m.paths.Tools(), "codex", TestedCodex, "package")); err != nil {
						t.Fatal(err)
					}
				}
				m.withCodex(t, TestedCodex)
				if said, err := pinCommand(t, m, "set"); err != nil || strings.Contains(said, triedAgain) == h.kept || asksRestart(said) {
					t.Errorf("pin set with Codex answering, saying that the runs are tried again %v: %v\n%s", !h.kept, err, said)
				}
			})
		}
	}
	m := testedMachine(t)
	m.unreadCodex(t, unreadCodexes[0].program)
	if said, err := pinCommand(t, m); err != nil || !strings.Contains(said, "no pin:") || !strings.Contains(said, "unread: Codex ") || strings.Contains(said, "differs from the pin") || strings.Contains(said, "the pin is what is installed") {
		t.Errorf("saasy pin with no pin beside an unread Codex: %v\n%s", err, said)
	}
}

// A package that changes while it is copied, here as its Codex answers its
// version after the package was hashed, refuses the whole pin, the config as
// it was and nothing copied; so does a copy in saasy's tools folder with
// another digest.
func TestACodexPackageThatChangesOrDiffersFromItsCopyRefusesThePin(t *testing.T) {
	m := testedMachine(t)
	mustPin(t, m)
	before, _ := os.ReadFile(m.paths.Config())
	cask := m.withCodex(t, TestedCodex)
	voice := filepath.Join(filepath.Dir(filepath.Dir(cask)), "codex-resources", "voice")
	write(t, cask, "#!/bin/sh\necho more >> "+voice+"\necho codex-cli "+TestedCodex+"\n", 0o755)
	copied := filepath.Join(m.paths.Tools(), "codex", TestedCodex, "package")
	_, err := pinCommand(t, m, "set")
	if after, _ := os.ReadFile(m.paths.Config()); err == nil || !strings.Contains(err.Error(), "changed while it was copied") || !bytes.Equal(before, after) || tree(t, copied) != "" {
		t.Errorf("pin set of a package that changes: %v", err)
	}
	m.withCodex(t, TestedCodex)
	write(t, filepath.Join(copied, "bin", "codex"), "another codex\n", 0o755)
	_, err = pinCommand(t, m, "set")
	if after, _ := os.ReadFile(m.paths.Config()); err == nil || !strings.Contains(err.Error(), "is already there and is not the package installed") || !bytes.Equal(before, after) {
		t.Errorf("pin set beside a copy with another digest: %v", err)
	}
}

// A newer Codex the pin holds, kept where the installed one's version is
// unread, is refused without --untested, nothing pinned, the refusal naming
// it, the flag, and the run again; with the flag it is kept, untested by
// saasy, and no proof is made for Codex alone. Known by its files, the same:
// TestAPackageThePinHoldsIsKnownByItsFilesAndNotStarted.
func TestAKeptNewerCodexNeedsUntested(t *testing.T) {
	m := testedMachine(t)
	held := pinnedBefore(t, m, "0.177.5")
	m.unreadCodex(t, unreadCodexes[0].program)
	before, _ := os.ReadFile(m.paths.Config())
	_, err := pinCommand(t, m, "set")
	if after, _ := os.ReadFile(m.paths.Config()); err == nil || !strings.Contains(err.Error(), "the pin would keep Codex 0.177.5") || !strings.Contains(err.Error(), "`saasy pin set --untested`") || !strings.Contains(err.Error(), unreadMend) || !bytes.Equal(before, after) {
		t.Errorf("pin set keeping a newer Codex: %v", err)
	}
	said, err := pinCommand(t, m, "set", "--untested")
	if cfg, _ := config.Read(m.paths); err != nil || cfg.Pin.Codex == nil || *cfg.Pin.Codex != *held.Codex || !strings.Contains(said, "untested by saasy: Codex is pinned at version 0.177.5") || !strings.Contains(said, "The pin keeps Codex 0.177.5") {
		t.Errorf("pin set --untested keeping a newer Codex: %v, %+v\n%s", err, cfg.Pin, said)
	}
}

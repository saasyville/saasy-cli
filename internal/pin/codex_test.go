package pin

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// testedMachine is newMachine with the vendor CLI at the tested version.
func testedMachine(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t)
	m.claude = filepath.Join(filepath.Dir(m.claude), TestedClaude)
	write(t, m.claude, "the vendor CLI, version "+TestedClaude+"\n", 0o755)
	link := filepath.Join(m.base, "bin", "claude")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(m.claude, link); err != nil {
		t.Fatal(err)
	}
	return m
}

// withCodex installs Codex on the machine as the cask does: a package folder
// holding codex-package.json, bin/codex, code mode's host, and the bundled
// rg, whose bin/codex `codex` on the PATH links to, which prints version when
// asked, and only with a CODEX_HOME that is a folder, whose path it keeps in
// codex-home. It returns the bin/codex.
func (m *machine) withCodex(t *testing.T, version string) string {
	t.Helper()
	pkg := filepath.Join(m.base, "Caskroom", "codex", version)
	for name, text := range map[string]string{"codex-package.json": `{"version":"` + version + `"}`, "bin/codex-code-mode-host": "#!/bin/sh\n", "codex-path/rg": "#!/bin/sh\n", "codex-resources/voice": "voice"} {
		mode := os.FileMode(0o644)
		if strings.HasPrefix(text, "#!") {
			mode = 0o755
		}
		write(t, filepath.Join(pkg, name), text, mode)
	}
	return m.linkCodex(t, filepath.Join(pkg, "bin", "codex"), version)
}

// linkCodex writes a Codex of version at codex, and `codex` on the PATH
// linking to it.
func (m *machine) linkCodex(t *testing.T, codex, version string) string {
	t.Helper()
	write(t, codex, "#!/bin/sh\n[ -d \"$CODEX_HOME\" ] || exit 1\necho \"$CODEX_HOME\" > "+filepath.Join(m.base, "codex-home")+"\necho codex-cli "+version+"\n", 0o755)
	link := filepath.Join(m.base, "bin", "codex")
	_ = os.Remove(link)
	if err := os.Symlink(codex, link); err != nil {
		t.Fatal(err)
	}
	look := m.finder.LookPath
	m.finder.LookPath = func(name string) (string, error) {
		if name == "codex" {
			return link, nil
		}
		return look(name)
	}
	return codex
}

// The cask's package, found from the true path of the `codex` on the PATH,
// copied whole into tools/codex/<version>/package/, a link inside it kept as
// a link, one digest over every file; [pin.codex]'s path the copy's
// bin/codex, which a run starts; a
// package without its manifest, bin/codex, or code mode's host refused, and
// one with a link out of it; a copy whose digest matches kept, any other
// refused; a file added, removed, or changed in the copy failing VerifyCodex;
// a pin of the old shape refused, naming `saasy pin set`, and the lone codex
// an older saasy kept left alone.
func TestCodexIsPinnedAsItsPackage(t *testing.T) {
	m := testedMachine(t)
	cask := m.withCodex(t, TestedCodex)
	pkg := filepath.Dir(filepath.Dir(cask))
	if err := os.Symlink("rg", filepath.Join(pkg, "codex-path", "ripgrep")); err != nil {
		t.Fatal(err)
	}
	// The lone codex an older saasy kept, which the package goes beside.
	lone := filepath.Join(m.paths.Tools(), "codex", TestedCodex, "codex")
	write(t, lone, "the lone codex\n", 0o755)
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set: %v\n%s", err, said)
	}
	cfg, _ := config.Read(m.paths)
	copied := filepath.Join(m.paths.Tools(), "codex", TestedCodex, "package")
	want, _ := HashTree(pkg)
	got, err := HashTree(copied)
	if err != nil || got != want || cfg.Pin.Codex.SHA256 != want || cfg.Pin.Codex.Path != filepath.Join(copied, "bin", "codex") || cfg.Pin.Codex.Path != m.paths.PinnedCodex(TestedCodex) {
		t.Fatalf("the package copied as %s (%s, %v), pinned as %+v; want the digest %s", copied, got, err, cfg.Pin.Codex, want)
	}
	for name, mode := range map[string]os.FileMode{"codex-package.json": 0o644, "bin/codex": 0o755, "bin/codex-code-mode-host": 0o755, "codex-path/rg": 0o755, "codex-resources/voice": 0o644} {
		if info, err := os.Lstat(filepath.Join(copied, name)); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != mode&0o111 {
			t.Errorf("the copy's %s: %v, %v", name, info, err)
		}
	}
	if target, err := os.Readlink(filepath.Join(copied, "codex-path", "ripgrep")); err != nil || target != "rg" {
		t.Errorf("the link in the package copied as %q, %v", target, err)
	}
	if raw, err := os.ReadFile(lone); err != nil || string(raw) != "the lone codex\n" {
		t.Errorf("the lone codex: %q, %v", raw, err)
	}
	// Kept when it matches, the same files as before.
	before, _ := os.Stat(cfg.Pin.Codex.Path)
	if said, err := pinCommand(t, m, "set"); err != nil {
		t.Fatalf("pin set again: %v\n%s", err, said)
	}
	if after, err := os.Stat(cfg.Pin.Codex.Path); err != nil || !os.SameFile(before, after) {
		t.Errorf("a matching copy was replaced: %v", err)
	}
	// A file added, removed, or changed in the copy fails the check, and a
	// copy that differs is refused by pin set.
	pinned := *cfg.Pin
	for name, change := range map[string]func(){
		"added":   func() { write(t, filepath.Join(copied, "codex-path", "git"), "#!/bin/sh\n", 0o755) },
		"removed": func() { os.Remove(filepath.Join(copied, "codex-resources", "voice")) },
		"changed": func() { write(t, filepath.Join(copied, "bin", "codex-code-mode-host"), "#!/bin/sh\nexit 0\n", 0o755) },
	} {
		change()
		if err := VerifyCodex(m.paths, pinned); err == nil || !strings.Contains(err.Error(), "a file of its package was changed, added, or removed") || !strings.Contains(err.Error(), "saasy pin set") {
			t.Errorf("a file %s in the copy: %v", name, err)
		}
		if said, err := pinCommand(t, m, "set"); err == nil || !strings.Contains(err.Error(), "is already there and is not the package installed") {
			t.Errorf("pin set over a copy with a file %s: %v\n%s", name, err, said)
		}
		if err := os.RemoveAll(copied); err != nil {
			t.Fatal(err)
		}
		if said, err := pinCommand(t, m, "set"); err != nil {
			t.Fatalf("pin set: %v\n%s", err, said)
		}
	}
	// A pin of the old shape, saasy's copy of codex alone.
	old := pinned
	old.Codex = &config.PinnedTool{Version: TestedCodex, Path: lone, SHA256: pinned.Codex.SHA256}
	if err := VerifyCodex(m.paths, old); err == nil || !strings.Contains(err.Error(), "codex alone") || !strings.Contains(err.Error(), "run `saasy pin set` again") {
		t.Errorf("a pin of the old shape: %v", err)
	}

	// The package refused: a whole one with a link out of it. One that is not
	// whole is left out of the pin (TestACodexThatIsNotAPackageIsLeftOut).
	for name, c := range map[string]struct {
		plant func(m *machine, pkg string)
		says  string
	}{
		"a link out of it": {func(_ *machine, pkg string) {
			os.Symlink("../../../../../etc", filepath.Join(pkg, "codex-path", "etc"))
		}, "leads out of the package"},
	} {
		m := testedMachine(t)
		cask := m.withCodex(t, TestedCodex)
		c.plant(m, filepath.Dir(filepath.Dir(cask)))
		if said, err := pinCommand(t, m, "set"); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v\n%s", name, err, said)
		}
		if cfg, _ := config.Read(m.paths); cfg.Pin != nil {
			t.Errorf("%s: pinned %+v", name, cfg.Pin)
		}
	}
}

// A `codex` on the PATH that is not the bin/codex of a whole package, a lone
// codex, one beside no manifest, and one beside no code mode's host, is left
// out of the pin: the rest pinned, an earlier [pin.codex] gone with the
// rewrite, the reason said on standard output naming the cask, and then a
// Codex Builder's run refused for want of a pinned Codex while a Claude
// Builder's pin checks.
func TestACodexThatIsNotAPackageIsLeftOut(t *testing.T) {
	for name, c := range map[string]struct {
		plant func(m *machine, pkg string)
		says  string
	}{
		"a lone codex": {func(m *machine, pkg string) {
			m.linkCodex(t, filepath.Join(pkg, "codex-aarch64-apple-darwin"), TestedCodex)
		}, "not the bin/codex of a package"},
		"one beside no manifest": {func(_ *machine, pkg string) { os.Remove(filepath.Join(pkg, "codex-package.json")) }, "holds no codex-package.json"},
		"one beside no host":     {func(_ *machine, pkg string) { os.Remove(filepath.Join(pkg, "bin", "codex-code-mode-host")) }, "holds no bin/codex-code-mode-host"},
	} {
		t.Run(name, func(t *testing.T) {
			m := testedMachine(t)
			cask := m.withCodex(t, TestedCodex)
			if said, err := pinCommand(t, m, "set"); err != nil {
				t.Fatalf("pin set of a whole package first: %v\n%s", err, said)
			}
			c.plant(m, filepath.Dir(filepath.Dir(cask)))
			said, err := pinCommand(t, m, "set")
			// The reason names the install, not only "from the cask".
			if err != nil || !strings.Contains(said, "Codex is left out of the pin") || !strings.Contains(said, c.says) || !strings.Contains(said, "from Homebrew's cask, `brew install --cask codex`") {
				t.Fatalf("pin set: %v\n%s", err, said)
			}
			// saasy pin's status, and pin set --json, give the reason too.
			if said, err := pinCommand(t, m); err != nil || !strings.Contains(said, "Codex is left out of what `saasy pin set` would pin") || !strings.Contains(said, c.says) || !strings.Contains(said, CodexInstall) {
				t.Errorf("saasy pin: %v\n%s", err, said)
			}
			for _, args := range [][]string{{}, {"set"}} {
				var got struct {
					CodexLeftOut string `json:"codex_left_out"`
				}
				said, err := pinJSON(t, m, args...)
				if err != nil || json.Unmarshal([]byte(said), &got) != nil || !strings.Contains(got.CodexLeftOut, c.says) || !strings.Contains(got.CodexLeftOut, CodexInstall) {
					t.Errorf("pin %v --json: %v\n%s", args, err, said)
				}
			}
			cfg, err := config.Read(m.paths)
			if err != nil || cfg.Pin == nil || cfg.Pin.Codex != nil || cfg.Pin.Claude.Version != TestedClaude {
				t.Fatalf("the pin: %+v, %v", cfg.Pin, err)
			}
			if err := VerifyCodex(m.paths, *cfg.Pin); err == nil || !strings.Contains(err.Error(), "names no Codex") {
				t.Errorf("a Codex Builder's run on this pin: %v", err)
			}
			if err := Verify(m.paths, *cfg.Pin); err != nil {
				t.Errorf("a Claude Builder's run on this pin: %v", err)
			}
		})
	}
}

// pinCommand runs `saasy pin` with args on the machine and returns what it
// printed.
func pinCommand(t *testing.T, m *machine, args ...string) (string, error) {
	t.Helper()
	return pinRun(t, m, false, args...)
}

// pinJSON is pinCommand with --json.
func pinJSON(t *testing.T, m *machine, args ...string) (string, error) {
	t.Helper()
	return pinRun(t, m, true, args...)
}

func pinRun(t *testing.T, m *machine, asJSON bool, args ...string) (string, error) {
	t.Helper()
	t.Setenv(config.EnvHome, m.paths.Root)
	t.Setenv(config.EnvSession, "")
	if _, err := os.Stat(m.paths.Config()); errors.Is(err, os.ErrNotExist) {
		if err := config.Save(m.paths, config.Default()); err != nil {
			t.Fatal(err)
		}
	}
	finder = m.finder
	t.Cleanup(func() { finder = Finder{} })
	var buf bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &buf, Stderr: &buf, JSON: asJSON})
	root.SetArgs(append([]string{"pin"}, args...))
	root.SetContext(t.Context())
	err := root.Execute()
	return buf.String(), err
}

// Codex 0.164.0, found through `codex` on the PATH and asked its version, is
// copied into tools/codex/0.164.0/ with its package's digest and verified; a
// copy that changed is refused; another version is refused unless --untested,
// and `saasy pin` then says untested; a machine without Codex pins the rest.
func TestCodexIsPinned(t *testing.T) {
	m := testedMachine(t)
	cask := m.withCodex(t, TestedCodex)
	installed, err := m.finder.Installed(t.Context())
	if err != nil || installed.Codex == nil || installed.Codex.Version != TestedCodex || installed.Codex.Path != cask {
		t.Fatalf("Codex installed: %+v, %v", installed.Codex, err)
	}
	// Asked with a CODEX_HOME of saasy's own, removed after.
	home, _ := os.ReadFile(filepath.Join(m.base, "codex-home"))
	if _, err := os.Stat(strings.TrimSpace(string(home))); len(home) == 0 || !os.IsNotExist(err) {
		t.Errorf("Codex's home when asked its version: %q, %v", home, err)
	}
	said, err := pinCommand(t, m, "set")
	if err != nil {
		t.Fatalf("pin set: %v\n%s", err, said)
	}
	cfg, err := config.Read(m.paths)
	if err != nil || cfg.Pin == nil || cfg.Pin.Codex == nil {
		t.Fatalf("the pin written: %+v, %v", cfg, err)
	}
	copy := m.paths.PinnedCodex(TestedCodex)
	sum, _ := HashTree(filepath.Dir(filepath.Dir(cask)))
	if cfg.Pin.Codex.Path != copy || cfg.Pin.Codex.SHA256 != sum || strings.Contains(said, "untested") {
		t.Errorf("the Codex pinned: %+v\n%s", cfg.Pin.Codex, said)
	}
	if raw, err := os.ReadFile(copy); err != nil || !strings.Contains(string(raw), "codex-cli "+TestedCodex) {
		t.Errorf("the copy: %q, %v", raw, err)
	}
	if err := Verify(m.paths, *cfg.Pin); err != nil {
		t.Errorf("a pin just set: %v", err)
	}
	if said, err := pinCommand(t, m); err != nil || !strings.Contains(said, "codex") || !strings.Contains(said, "the pin is what is installed") {
		t.Errorf("saasy pin: %v\n%s", err, said)
	}
	// The cask's own file going does nothing to the copy; the copy changing
	// is refused.
	if err := os.Remove(cask); err != nil {
		t.Fatal(err)
	}
	if err := Verify(m.paths, *cfg.Pin); err != nil {
		t.Errorf("the pin rests on the cask's folder: %v", err)
	}
	write(t, copy, "#!/bin/sh\necho another\n", 0o755)
	if err := Verify(m.paths, *cfg.Pin); err == nil || !strings.Contains(err.Error(), "the pinned Codex") || !strings.Contains(err.Error(), "saasy pin set") {
		t.Errorf("a changed copy: %v", err)
	}
	if err := VerifyCodex(m.paths, config.Pin{}); err == nil || !strings.Contains(err.Error(), "names no Codex") {
		t.Errorf("a pin with no Codex: %v", err)
	}

	// Another version: refused, naming both; pinned with --untested.
	m = testedMachine(t)
	m.withCodex(t, "0.165.0")
	said, err = pinCommand(t, m, "set")
	if err == nil || !strings.Contains(err.Error(), "Codex installed is version 0.165.0, and this saasy was tested with "+TestedCodex) || !strings.Contains(err.Error(), "--untested") {
		t.Fatalf("pin set of another Codex: %v\n%s", err, said)
	}
	if cfg, _ := config.Read(m.paths); cfg.Pin != nil {
		t.Fatal("the refusal pinned something")
	}
	if said, err = pinCommand(t, m, "set", "--untested"); err != nil || !strings.Contains(said, "untested by saasy: Codex is pinned at version 0.165.0") {
		t.Fatalf("pin set --untested: %v\n%s", err, said)
	}
	if said, err = pinCommand(t, m); err != nil || !strings.Contains(said, "untested by saasy: Codex is pinned at version 0.165.0") {
		t.Errorf("saasy pin on an untested Codex: %v\n%s", err, said)
	}

	// No Codex: the rest pinned, and said.
	m = testedMachine(t)
	if said, err = pinCommand(t, m, "set"); err != nil || !strings.Contains(said, "Codex is not on the PATH, so it is not pinned") {
		t.Fatalf("pin set with no Codex: %v\n%s", err, said)
	}
	if cfg, _ := config.Read(m.paths); cfg.Pin == nil || cfg.Pin.Codex != nil || cfg.Pin.Claude.Version != TestedClaude {
		t.Errorf("the pin with no Codex: %+v", cfg.Pin)
	}
}

// The runtime routes a SOCKS connection to a mitmProxy host through its MITM
// socket from 0.0.82 on, the pinned 0.0.83 among them, and not before: a
// version is read by its numbers, never as text.
func TestTheRuntimeRoutesSOCKSFromItsFixedRelease(t *testing.T) {
	if RuntimeSOCKSFixed != "0.0.82" {
		t.Errorf("the fixed release is %q", RuntimeSOCKSFixed)
	}
	for version, routes := range map[string]bool{
		"0.0.82": true, "0.0.83": true, "0.0.100": true, "0.1.0": true, "1.0.0": true,
		"0.0.81": false, "0.0.9": false, "0.0.8": false, "": false, "0.0": false, "x.y.z": false,
	} {
		if got := RuntimeRoutesSOCKS(version); got != routes {
			t.Errorf("runtime %q routes SOCKS: %v, want %v", version, got, routes)
		}
	}
}

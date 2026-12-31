package pin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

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
// linking to it. Asked, it keeps its CODEX_HOME in codex-home, a record that
// it ran, and hangs where codex-hangs is beside it, both outside its package.
func (m *machine) linkCodex(t *testing.T, codex, version string) string {
	t.Helper()
	write(t, codex, "#!/bin/sh\n[ -d \"$CODEX_HOME\" ] || exit 1\necho \"$CODEX_HOME\" > "+filepath.Join(m.base, "codex-home")+"\n[ ! -e "+filepath.Join(m.base, "codex-hangs")+" ] || exec sleep 30\necho codex-cli "+version+"\n", 0o755)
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
// one with a link out of it left out, the rest pinned, nothing copied for it
// and Codex not asked; a copy whose digest matches kept, any other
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

	// A whole package with a link out of it is left out, found before it is
	// hashed or asked, the rest pinned. One that is not whole is left out too
	// (TestACodexThatIsNotAPackageIsLeftOut).
	for name, c := range map[string]struct {
		plant func(m *machine, pkg string)
		says  string
	}{
		"a link out of it": {func(_ *machine, pkg string) {
			os.Symlink("../../../../../etc", filepath.Join(pkg, "codex-path", "etc"))
		}, "a link that leads out of the package, to \"../../../../../etc\""},
	} {
		m := testedMachine(t)
		cask := m.withCodex(t, TestedCodex)
		c.plant(m, filepath.Dir(filepath.Dir(cask)))
		said, err := pinCommand(t, m, "set")
		if err != nil || !strings.Contains(said, "Codex is left out of the pin") || !strings.Contains(said, filepath.Join(filepath.Dir(filepath.Dir(cask)), "codex-path", "etc")+", "+c.says) || !strings.Contains(said, CodexInstall) {
			t.Errorf("%s: %v\n%s", name, err, said)
		}
		if cfg, _ := config.Read(m.paths); cfg.Pin == nil || cfg.Pin.Codex != nil || cfg.Pin.Claude.Version != TestedClaude {
			t.Errorf("%s: pinned %+v", name, cfg.Pin)
		}
		if _, err := os.Lstat(filepath.Join(m.paths.Tools(), "codex")); !os.IsNotExist(err) {
			t.Errorf("%s: a copy was made for it: %v", name, err)
		}
		if _, err := os.Lstat(filepath.Join(m.base, "codex-home")); !os.IsNotExist(err) {
			t.Errorf("%s: Codex was asked its version: %v", name, err)
		}
	}
}

// backDown, in a link's target in a row of
// TestACodexPackageLinkLeadsOutWhereAnyStepOfItsWayLeavesThePackage, climbs
// past / and comes back down by the package's own absolute path.
const backDown = "<past / and back down to the package>"

// A link in the Codex package leads out of it where any step of its way,
// followed one part at a time from its own folder inside the package, every
// link on the way followed, would leave the package, or where the way cannot
// finish inside it: a chain through a link to the package's parent, `d/b ->
// ..` beside `e -> d/b/..`; one through a link to its own folder, `a -> .`
// beside `x -> a/a/a/../../..`; one link that climbs past / and comes back
// down by the package's own absolute path; `a -> .` beside a link that climbs
// out through a and comes back in by the package's folder name, and beside
// one that climbs out through a to a path that does not exist; and two links
// that point at each other. For each, the look leaves Codex out, the rest
// pinned, the reason naming the link, Codex not asked and nothing copied, and
// the copy refuses the package. A chain that stays inside, a link to a file
// that is not there, and a package reached through a link to its folder, as
// the cask's is, are pinned and copied.
func TestACodexPackageLinkLeadsOutWhereAnyStepOfItsWayLeavesThePackage(t *testing.T) {
	for _, c := range []struct {
		name  string
		links [][2]string // each link's path in the package, and its target
		out   string      // the link that leads out, "" where none does
		via   bool        // the package reached through a link to its folder
	}{
		{"a chain through a link to its parent", [][2]string{{"d/b", ".."}, {"e", "d/b/.."}}, "e", false},
		{"a chain through a link to its own folder", [][2]string{{"a", "."}, {"x", "a/a/a/../../.."}}, "x", false},
		{"a climb past / back down by the package's path", [][2]string{{"codex-path/back", backDown + "/codex-path/rg"}}, "codex-path/back", false},
		{"a climb out through a link to its own folder back in by its name", [][2]string{{"a", "."}, {"x", "a/../" + TestedCodex + "/codex-path/rg"}}, "x", false},
		{"a climb out through a link to its own folder to nothing", [][2]string{{"a", "."}, {"x", "a/../no-such-folder/codex"}}, "x", false},
		{"two links that point at each other", [][2]string{{"p", "q"}, {"q", "p"}}, "p", false},
		{"a chain inside", [][2]string{{"c/up", ".."}, {"codex-path/ripgrep", "rg"}, {"y", "c/up/codex-path/ripgrep"}}, "", false},
		{"a link to a file that is not there", [][2]string{{"codex-path/gone", "no-such-file"}}, "", false},
		{"a package reached through a link to its folder", [][2]string{{"codex-path/ripgrep", "rg"}}, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := testedMachine(t)
			pkg := filepath.Dir(filepath.Dir(m.withCodex(t, TestedCodex)))
			down := strings.Repeat("../", strings.Count(pkg, "/")+3) + strings.TrimPrefix(pkg, "/")
			for _, l := range c.links {
				link := filepath.Join(pkg, l[0])
				if err := errors.Join(os.MkdirAll(filepath.Dir(link), 0o755), os.Symlink(strings.ReplaceAll(l[1], backDown, down), link)); err != nil {
					t.Fatal(err)
				}
			}
			src := pkg
			if c.via {
				src = filepath.Join(m.base, "codex-latest")
				codex := filepath.Join(m.base, "bin", "codex")
				if err := errors.Join(os.Symlink(pkg, src), os.Remove(codex), os.Symlink(filepath.Join(src, "bin", "codex"), codex)); err != nil {
					t.Fatal(err)
				}
			}
			sum, err := HashTree(pkg)
			if err != nil {
				t.Fatal(err)
			}
			wantOut := ""
			if c.out != "" {
				wantOut = filepath.Join(src, c.out)
			}
			if got, _, err := linkOut(src); err != nil || got != wantOut {
				t.Errorf("the look's walk of %s finds the link %q, %v; want %q", src, got, err, wantOut)
			}
			copyErr := copyTree(src, filepath.Join(t.TempDir(), "package"), sum)
			said, err := pinCommand(t, m, "set")
			cfg, _ := config.Read(m.paths)
			copied := tree(t, filepath.Join(m.paths.Tools(), "codex"))
			if c.out == "" {
				if copyErr != nil || err != nil || cfg.Pin == nil || cfg.Pin.Codex == nil || cfg.Pin.Codex.SHA256 != sum || copied == "" {
					t.Errorf("a package whose links stay inside it: the copy %v, pin set %v, the pin %+v\n%s", copyErr, err, cfg.Pin, said)
				}
				return
			}
			link := filepath.Join(pkg, c.out)
			if copyErr == nil || !strings.Contains(copyErr.Error(), link+" is a link that leads out of the package") {
				t.Errorf("the copy: %v", copyErr)
			}
			if err != nil || !strings.Contains(said, "Codex is left out of the pin") || !strings.Contains(said, link+", a link that leads out of the package") || cfg.Pin == nil || cfg.Pin.Codex != nil || cfg.Pin.Claude.Version != TestedClaude || m.asked() || copied != "" {
				t.Errorf("pin set, Codex started %v: %v, the pin %+v, copied:\n%s\n%s", m.asked(), err, cfg.Pin, copied, said)
			}
		})
	}
}

// The look's walk of a Codex package for a link that leads out of it is held
// to the hash's bound on files: one file past it is refused, as hashing it
// would be.
func TestTheWalkForALinkOutOfACodexPackageIsHeldToTheHashsBoundOnFiles(t *testing.T) {
	pkg := t.TempDir()
	for i := range maxTreeFiles + 1 {
		if err := os.WriteFile(filepath.Join(pkg, fmt.Sprint(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := fmt.Sprintf("holds more than %d files", maxTreeFiles)
	if _, err := HashTree(pkg); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("the hash of a package past the bound: %v", err)
	}
	if link, _, err := linkOut(pkg); err == nil || !strings.Contains(err.Error(), want) || link != "" {
		t.Errorf("the walk of a package past the bound: %q, %v", link, err)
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

// olderMend is the way past an older Codex, as each word of one says it.
const olderMend = "install Codex " + TestedCodex + " and run `saasy pin set`, or a newer Codex with `saasy pin set --untested`"

// A Codex older than the tested one, or whose version is not three dotted
// numbers (a pre-release's, though its numbers are newer), is left out of the
// pin with no flag, an earlier [pin.codex] gone with the rewrite, and Claude
// Code, the sandbox runtime, and the interpreter pinned beside it; the reason
// names the version, the tested one, and the mend, in pin set's output and
// JSON and in `saasy pin`'s. With --untested it is left out the same way:
// TestAnOlderCodexIsLeftOutWithUntestedToo, since --untested makes the
// Architect's proof, which takes a project's charter.
func TestACodexOlderThanTheTestedOneIsLeftOut(t *testing.T) {
	for _, version := range []string{"0.164.0", "0.177.3", "0.177.4-alpha.2", "0.178.0-beta.1"} {
		t.Run(version, func(t *testing.T) {
			m := testedMachine(t)
			m.withCodex(t, TestedCodex)
			if said, err := pinCommand(t, m, "set"); err != nil {
				t.Fatalf("pin set of the tested Codex first: %v\n%s", err, said)
			}
			m.withCodex(t, version)
			said, err := pinCommand(t, m, "set")
			for _, says := range []string{"Codex is left out of the pin", "is version " + version + ", which", TestedCodex + ", the version this saasy was tested with", olderMend} {
				if err != nil || !strings.Contains(said, says) {
					t.Errorf("pin set: %v, want %q said\n%s", err, says, said)
				}
			}
			cfg, err := config.Read(m.paths)
			if err != nil || cfg.Pin == nil || cfg.Pin.Codex != nil || cfg.Pin.Claude.Version != TestedClaude || cfg.Pin.Runtime.SHA256 == "" || cfg.Pin.Node.SHA256 == "" {
				t.Fatalf("the pin: %+v, %v", cfg.Pin, err)
			}
			if said, err := pinCommand(t, m); err != nil || !strings.Contains(said, "Codex is left out of what `saasy pin set` would pin") || !strings.Contains(said, "is version "+version) || !strings.Contains(said, olderMend) {
				t.Errorf("saasy pin: %v\n%s", err, said)
			}
			for _, args := range [][]string{{}, {"set"}} {
				var got struct {
					CodexLeftOut string `json:"codex_left_out"`
				}
				said, err := pinJSON(t, m, args...)
				if err != nil || json.Unmarshal([]byte(said), &got) != nil || !strings.Contains(got.CodexLeftOut, "is version "+version) || !strings.Contains(got.CodexLeftOut, olderMend) {
					t.Errorf("pin %v --json: %v\n%s", args, err, said)
				}
			}
		})
	}
}

// otherFormCodexes are Codex programs that print a version of another form
// than `codex-cli` and three dotted numbers: the script each runs when asked,
// and what the leave-out says of it.
var otherFormCodexes = []struct{ name, script, says string }{
	{"a build suffix", "echo 'codex-cli 0.180.0+abc'\n", `was asked its version and printed "codex-cli 0.180.0+abc", which is not of the form ` + "`codex-cli`" + ` and three dotted numbers`},
	{"four parts", "echo 'codex-cli 0.177.4.1'\n", `was asked its version and printed "codex-cli 0.177.4.1", which is not of the form ` + "`codex-cli`" + ` and three dotted numbers`},
	{"another wording", "echo 'OpenAI Codex v0.177.4'\n", `was asked its version and printed "OpenAI Codex v0.177.4", which is not of the form ` + "`codex-cli`" + ` and three dotted numbers`},
	{"a long line with a control character", "echo 'codex-cli " + string(rune(0x1b)) + "[31m" + strings.Repeat("0", 300) + "'\n",
		`was asked its version and printed "codex-cli \x1b[31m` + strings.Repeat("0", 185) + `"..., which is not of the form ` + "`codex-cli`" + ` and three dotted numbers`},
}

// unreadCodexes are Codex programs whose version is unread: the whole
// program each is, and how the ask says it failed. The one that hangs is
// asked within unreadBound (unreadCodex).
var unreadCodexes = []struct{ name, program, says string }{
	{"a failure", "#!/bin/sh\necho 'unknown option --version' >&2\nexit 3\n", `was asked its version and failed (exit status 3), writing "unknown option --version" on its standard error`},
	{"ended by a signal", "#!/bin/sh\nkill -KILL $$\n", "was asked its version and failed (signal: killed)"},
	{"no answer", "#!/bin/sh\nexec sleep 30\n", "was asked its version and did not answer within 300ms"},
	{"no interpreter to start it", "#!/no/such/interpreter\n", "was asked its version and failed (fork/exec "},
}

// unreadBound is Codex's bound in a test whose Codex may hang.
const unreadBound = 300 * time.Millisecond

// unreadableCodex installs the cask's Codex package whose bin/codex runs
// script, a package no pin holds, and bounds Codex's answer at unreadBound.
func (m *machine) unreadableCodex(t *testing.T, script string) {
	t.Helper()
	m.unreadCodex(t, "#!/bin/sh\n"+script)
}

// unreadCodex is unreadableCodex with the whole program.
func (m *machine) unreadCodex(t *testing.T, program string) {
	t.Helper()
	write(t, m.withCodex(t, TestedCodex), program, 0o755)
	old := codexTimeout
	t.Cleanup(func() { codexTimeout = old })
	codexTimeout = unreadBound
}

// A Codex that prints its version in another form, with a build suffix, of
// four parts, in other words, or a long line holding a control character, is
// left out of the pin as an older one is, never the whole pin, the tested
// Codex the pin held dropped: Claude Code, the sandbox runtime, and the
// interpreter pinned beside it, the output naming what it printed, cut at 200
// bytes and written out, and the mend, with no restart of the daemon; `saasy pin`
// shows the rest installed and says why Codex is left out. With --untested it
// is left out the same way: TestACodexThatPrintsAnotherFormIsLeftOutWithUntestedToo,
// since --untested makes the Architect's proof, which takes a project's
// charter.
func TestACodexThatPrintsAnotherFormIsLeftOut(t *testing.T) {
	for _, c := range otherFormCodexes {
		t.Run(c.name, func(t *testing.T) {
			m := testedMachine(t)
			m.withCodex(t, TestedCodex)
			if said, err := pinCommand(t, m, "set"); err != nil {
				t.Fatalf("pin set of the tested Codex first: %v\n%s", err, said)
			}
			m.unreadableCodex(t, c.script)
			said, err := pinCommand(t, m, "set")
			for _, says := range []string{"Codex is left out of the pin", c.says, "so it counts as older than " + TestedCodex + ", the version this saasy was tested with", olderMend} {
				if err != nil || !strings.Contains(said, says) || asksRestart(said) {
					t.Errorf("pin set: %v, want %q said\n%s", err, says, said)
				}
			}
			cfg, err := config.Read(m.paths)
			if err != nil || cfg.Pin == nil || cfg.Pin.Codex != nil || cfg.Pin.Claude.Version != TestedClaude || cfg.Pin.Runtime.SHA256 == "" || cfg.Pin.Node.SHA256 == "" {
				t.Fatalf("the pin: %+v, %v", cfg.Pin, err)
			}
			if said, err := pinCommand(t, m); err != nil || !strings.Contains(said, "installed now") || !strings.Contains(said, TestedClaude) || !strings.Contains(said, "Codex is left out of what `saasy pin set` would pin") || !strings.Contains(said, c.says) {
				t.Errorf("saasy pin: %v\n%s", err, said)
			}
			var got struct {
				CodexLeftOut string `json:"codex_left_out"`
			}
			if said, err := pinJSON(t, m); err != nil || json.Unmarshal([]byte(said), &got) != nil || !strings.Contains(got.CodexLeftOut, c.says) {
				t.Errorf("saasy pin --json: %v\n%s", err, said)
			}
			if strings.ContainsRune(said, 0x1b) {
				t.Errorf("pin set printed a control character raw: %q", said)
			}
		})
	}
	// A command cut short while Codex answers finds nothing, so pin set pins
	// nothing, rather than a pin without the Codex it held.
	m := testedMachine(t)
	m.withCodex(t, TestedCodex)
	ctx, cancel := context.WithCancel(t.Context())
	m.finder.CodexAnswer = func(ctx context.Context, _ string) (string, error) {
		cancel()
		return "", ctx.Err()
	}
	if found, err := m.finder.Look(ctx, m.paths, nil); !errors.Is(err, context.Canceled) || found.LeftOut != "" || found.Unread != "" {
		t.Errorf("Look cut short: %+v, %v", found, err)
	}
}

// A `codex` on the PATH that cannot be followed to a file, a link to a pipe
// that the real finder (exec.LookPath) passes, and a package holding
// something that is neither a file, a folder, nor a link, which cannot be
// hashed, are left out of the pin, the rest pinned, each said with the cask's
// install.
func TestACodexThePinCannotFollowOrHashIsLeftOut(t *testing.T) {
	for name, c := range map[string]struct {
		plant func(t *testing.T, m *machine, cask string)
		says  string
	}{
		"a link to a pipe the real finder passes": {func(t *testing.T, m *machine, _ string) {
			link, pipe := filepath.Join(m.base, "bin", "codex"), filepath.Join(m.base, "pipe", "codex")
			if err := errors.Join(os.Remove(link), os.MkdirAll(filepath.Dir(pipe), 0o755), syscall.Mkfifo(pipe, 0o755), os.Chmod(pipe, 0o755), os.Symlink(pipe, link)); err != nil {
				t.Fatal(err)
			}
			if _, err := exec.LookPath(link); err != nil {
				t.Fatalf("the real finder refuses the plant: %v", err)
			}
		}, "the codex on the PATH cannot be followed to the file it runs"},
		"a pipe in the package": {func(t *testing.T, _ *machine, cask string) {
			if err := syscall.Mkfifo(filepath.Join(filepath.Dir(filepath.Dir(cask)), "codex-resources", "pipe"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "is neither a file, a folder, nor a link"},
	} {
		t.Run(name, func(t *testing.T) {
			m := testedMachine(t)
			c.plant(t, m, m.withCodex(t, TestedCodex))
			said, err := pinCommand(t, m, "set")
			if err != nil || !strings.Contains(said, "Codex is left out of the pin") || !strings.Contains(said, c.says) || !strings.Contains(said, CodexInstall) {
				t.Errorf("pin set: %v\n%s", err, said)
			}
			if cfg, err := config.Read(m.paths); err != nil || cfg.Pin == nil || cfg.Pin.Codex != nil || cfg.Pin.Claude.Version != TestedClaude {
				t.Errorf("the pin: %+v, %v", cfg.Pin, err)
			}
		})
	}
}

// pinnedBefore writes the pin an earlier saasy may have written: the tested
// Claude Code, the runtime, and the interpreter, and Codex at version, its
// package copied where `saasy pin set` keeps one, which this saasy's pin set
// would leave out where it is older.
func pinnedBefore(t *testing.T, m *machine, version string) config.Pin {
	t.Helper()
	cask := m.withCodex(t, version)
	installed, err := m.finder.Installed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sum, err := HashTree(filepath.Dir(filepath.Dir(cask)))
	if err != nil {
		t.Fatal(err)
	}
	installed.Codex = &config.PinnedTool{Version: version, Path: cask, SHA256: sum}
	pinned, err := Set(m.paths, installed)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Pin = &pinned
	if err := config.Save(m.paths, cfg); err != nil {
		t.Fatal(err)
	}
	return pinned
}

// A pin whose Codex is older than the tested one, as an earlier saasy pinned
// it, fails no verify, so a Claude Builder's run and the daemon's start go on,
// and refuses a Codex Builder's run (CodexFloor), naming the pinned and
// tested versions and the mend, with no restart; `saasy pin` shows it as
// refused with its mend, never as untested, in text and in JSON. A newer
// pinned Codex is untested by saasy, never refused, and a Codex Builder's run
// goes on on it.
func TestSaasyPinShowsAnOlderPinnedCodexAsRefused(t *testing.T) {
	for version, older := range map[string]bool{"0.164.0": true, "0.177.3": true, "0.177.5": false} {
		t.Run(version, func(t *testing.T) {
			m := testedMachine(t)
			pinned := pinnedBefore(t, m, version)
			if err := Verify(m.paths, pinned); err != nil {
				t.Errorf("the pin's verify: %v", err)
			}
			floor := CodexFloor(pinned)
			said, err := pinCommand(t, m)
			var got struct {
				CodexUntested bool   `json:"codex_untested"`
				CodexRefused  string `json:"codex_refused"`
			}
			raw, jerr := pinJSON(t, m)
			if err != nil || jerr != nil || json.Unmarshal([]byte(raw), &got) != nil || !strings.Contains(said, "ok every pinned file is what it was") {
				t.Fatalf("saasy pin: %v, %v\n%s\n%s", err, jerr, said, raw)
			}
			if !older {
				if floor != nil || !strings.Contains(said, "untested by saasy: Codex is pinned at version "+version) || strings.Contains(said, "refused") || !got.CodexUntested || got.CodexRefused != "" {
					t.Errorf("a newer pinned Codex: %v\n%s\n%s", floor, said, raw)
				}
				return
			}
			for _, says := range []string{"the pinned Codex is version " + version, TestedCodex + ", the version this saasy was tested with", olderMend} {
				if floor == nil || !strings.Contains(floor.Error(), says) || asksRestart(floor.Error()) {
					t.Errorf("a Codex Builder's run on this pin: %v, want %q said", floor, says)
				}
			}
			if !strings.Contains(said, "refused: Codex is pinned at version "+version+", which is older than "+TestedCodex) || !strings.Contains(said, olderMend) || strings.Contains(said, "untested by saasy") {
				t.Errorf("saasy pin on an older Codex:\n%s", said)
			}
			if got.CodexUntested || !strings.Contains(got.CodexRefused, "pinned at version "+version) || !strings.Contains(got.CodexRefused, olderMend) {
				t.Errorf("saasy pin --json on an older Codex:\n%s", raw)
			}
		})
	}
}

// restarts is a word on a restart of the daemon, which no run needs to find the
// pin that was mended. A test's name in the path of its folder is none.
var restarts = regexp.MustCompile(`(?i)\brestart`)

func asksRestart(said string) bool { return restarts.MatchString(said) }

// Every text that gives an older Codex's mend asks for no restart of the daemon:
// saasy pin's refused line in text and JSON, the leave-out line of pin set and
// of saasy pin, and a Codex Builder's refusal (CodexFloor). pin set, where it
// pins a Codex the pin did not hold at that version before, a first Codex or
// one in place of an older, says that a running daemon tries the runs refused
// for want of it again by itself; where the pin held that version, or Codex is
// left out, it does not.
func TestEveryMendOfAnOlderCodexAsksForNoRestart(t *testing.T) {
	m := testedMachine(t)
	pinned := pinnedBefore(t, m, "0.164.0")
	said, err := pinCommand(t, m)
	raw, jerr := pinJSON(t, m)
	var got struct {
		CodexRefused string `json:"codex_refused"`
	}
	if err != nil || jerr != nil || json.Unmarshal([]byte(raw), &got) != nil || !strings.Contains(said, "refused: Codex is pinned at version 0.164.0") {
		t.Fatalf("saasy pin: %v, %v\n%s\n%s", err, jerr, said, raw)
	}
	for text, mend := range map[string]string{"saasy pin": said, "saasy pin --json": got.CodexRefused, "the notice": OlderCodexNotice(pinned), "a Codex Builder's refusal": fmt.Sprint(CodexFloor(pinned))} {
		if !strings.Contains(mend, olderMend) || asksRestart(mend) {
			t.Errorf("%s does not give the mend, or asks for a restart: %s", text, mend)
		}
	}
	// The same machine with Codex 0.164.0 installed: left out, and no Codex
	// pinned to say that the runs refused for want of it are tried again.
	said, err = pinCommand(t, m, "set")
	if err != nil || !strings.Contains(said, "Codex is left out of the pin") || !strings.Contains(said, olderMend) || asksRestart(said) || strings.Contains(said, "was not pinned before") {
		t.Errorf("pin set beside an older Codex: %v\n%s", err, said)
	}
	if said, err := pinCommand(t, m); err != nil || !strings.Contains(said, "Codex is left out of what `saasy pin set` would pin") || !strings.Contains(said, olderMend) || asksRestart(said) {
		t.Errorf("saasy pin beside an older Codex: %v\n%s", err, said)
	}
	// The tested Codex in its place, then again, then a newer one.
	newly := func(version string) string {
		return "Codex " + version + " was not pinned before: a running `saasy serve` tries the runs that were refused for want of it again by itself, within 15 minutes."
	}
	for _, c := range []struct {
		version string
		args    []string
		says    bool
	}{{TestedCodex, []string{"set"}, true}, {TestedCodex, []string{"set"}, false}, {"0.177.5", []string{"set", "--untested"}, true}} {
		m.withCodex(t, c.version)
		said, err := pinCommand(t, m, c.args...)
		if err != nil || strings.Contains(said, newly(c.version)) != c.says || asksRestart(said) {
			t.Errorf("pin %v of Codex %s, saying that the runs are tried again %v: %v\n%s", c.args, c.version, c.says, err, said)
		}
	}
}

// The floor is said as what is known: each text that refuses an older Codex
// says the version this saasy is tested on and that a run's config names keys
// an older Codex may not know, which its app server refuses under
// --strict-config, and none says that an older Codex refuses the config.
func TestTheFloorIsSaidAsWhatIsKnown(t *testing.T) {
	m := testedMachine(t)
	m.withCodex(t, "0.177.3")
	found, err := m.finder.Look(t.Context(), m.paths, nil)
	leftOut := found.LeftOut
	if err != nil || leftOut == "" {
		t.Fatalf("Look beside Codex 0.177.3: %q, %v", leftOut, err)
	}
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	set, _, err := root.Find([]string{"pin", "set"})
	if err != nil {
		t.Fatal(err)
	}
	help := strings.Join(strings.Fields(set.Long), " ")
	p := config.Pin{Codex: &config.PinnedTool{Version: "0.177.3"}}
	for text, c := range map[string]struct{ said, tested string }{
		"the leave-out":             {leftOut, "older than " + TestedCodex + ", the version this saasy was tested with"},
		"saasy pin's refused line":  {OlderCodexNotice(p), "older than " + TestedCodex + ", the version this saasy was tested with"},
		"a Codex Builder's refusal": {fmt.Sprint(CodexFloor(p)), "older than " + TestedCodex + ", the version this saasy was tested with"},
		"pin set's help":            {help, "this saasy is tested on Codex " + TestedCodex},
	} {
		if !strings.Contains(c.said, c.tested) || !strings.Contains(c.said, "keys an older") || !strings.Contains(c.said, "may not know, which its app server refuses under --strict-config") || strings.Contains(c.said, "older Codex refuses") || strings.Contains(c.said, "older one refuses") {
			t.Errorf("%s does not say the floor as what is known: %s", text, c.said)
		}
	}
}

// A Codex version is older than the tested one part by part, never by its
// text: 0.177.10 is newer than 0.177.4, and 0.99.0 older than 0.177.0; one of
// another form counts as older. Each part is a number of any length, its
// leading zeros dropped: 0.177.04 is the tested version, neither older nor
// untested, and pins with no flag; a part past any integer's range is newer,
// never older; older, newer, and the tested one are one comparison.
func TestACodexVersionIsComparedPartByPart(t *testing.T) {
	for version, older := range map[string]bool{
		TestedCodex: false, "0.177.5": false, "0.177.10": false, "0.178.0": false, "1.0.0": false,
		"0.177.3": true, "0.99.0": true, "0.164.0": true, "0.177.4-alpha.2": true, "0.177": true, "0.177.4.1": true, "v0.177.4": true, "": true,
	} {
		if got := CodexOlder(version); got != older {
			t.Errorf("CodexOlder(%q) = %v, want %v", version, got, older)
		}
	}
	for version, want := range map[string]struct{ older, untested bool }{
		"0.177.04": {false, false}, "00.0177.004": {false, false}, TestedCodex: {false, false},
		"0.177.99999999999999999999": {false, true}, "99999999999999999999.0.0": {false, true}, "0.177.0000000000000000000005": {false, true},
		"0.177.0000000000000000000003": {true, false}, "0.99999999999999999999.0": {false, true},
	} {
		p := config.Pin{Codex: &config.PinnedTool{Version: version}}
		if older, untested := CodexOlder(version), UntestedCodex(p); older != want.older || untested != want.untested || OlderCodex(p) != want.older {
			t.Errorf("Codex %s: older %v, untested %v; want %+v", version, older, untested, want)
		}
	}
	m := testedMachine(t)
	m.withCodex(t, "0.177.04")
	if said, err := pinCommand(t, m, "set"); err != nil || strings.Contains(said, "untested") || strings.Contains(said, "left out") {
		t.Fatalf("pin set of Codex 0.177.04: %v\n%s", err, said)
	}
	if cfg, err := config.Read(m.paths); err != nil || cfg.Pin == nil || cfg.Pin.Codex == nil || cfg.Pin.Codex.Version != "0.177.04" || CodexFloor(*cfg.Pin) != nil {
		t.Errorf("the pin of Codex 0.177.04: %+v, %v", cfg.Pin, err)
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
	return pinRunIn(t.Context(), t, m, asJSON, args...)
}

// pinRunIn is pinRun with the command's context ctx.
func pinRunIn(ctx context.Context, t *testing.T, m *machine, asJSON bool, args ...string) (string, error) {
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
	root.SetContext(ctx)
	err := root.Execute()
	return buf.String(), err
}

// Codex 0.177.4, found through `codex` on the PATH and asked its version, is
// copied into tools/codex/0.177.4/ with its package's digest and verified; a
// copy that changed is refused; a newer version is refused unless --untested,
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

	// A newer version: refused, naming both; pinned with --untested.
	m = testedMachine(t)
	m.withCodex(t, "0.178.0")
	said, err = pinCommand(t, m, "set")
	if err == nil || !strings.Contains(err.Error(), "Codex installed is version 0.178.0, and this saasy was tested with "+TestedCodex) || !strings.Contains(err.Error(), "--untested") {
		t.Fatalf("pin set of another Codex: %v\n%s", err, said)
	}
	if cfg, _ := config.Read(m.paths); cfg.Pin != nil {
		t.Fatal("the refusal pinned something")
	}
	if said, err = pinCommand(t, m, "set", "--untested"); err != nil || !strings.Contains(said, "untested by saasy: Codex is pinned at version 0.178.0") {
		t.Fatalf("pin set --untested: %v\n%s", err, said)
	}
	if said, err = pinCommand(t, m); err != nil || !strings.Contains(said, "untested by saasy: Codex is pinned at version 0.178.0") {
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

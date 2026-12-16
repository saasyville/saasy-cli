package pin

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// machine is a scratch machine with the three tools installed the way they
// are on a real one: the vendor CLI as a link into a folder of versions, the
// sandbox runtime as a link into its package, and node as a link into a
// package manager's folder.
type machine struct {
	base    string
	paths   config.Paths
	finder  Finder
	claude  string
	runtime string
	node    string
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), mode)); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{
		base: base, paths: config.Paths{Root: filepath.Join(base, "saasy")},
		claude:  filepath.Join(base, "share", "claude", "versions", "2.1.289"),
		runtime: filepath.Join(base, "lib", "node_modules", "@anthropic-ai", "sandbox-runtime", "dist", "cli.js"),
		node:    filepath.Join(base, "Cellar", "node", "25.9.0_1", "bin", "node"),
	}
	write(t, m.claude, "the vendor CLI, version 2.1.289\n", 0o755)
	pkg := filepath.Dir(filepath.Dir(m.runtime))
	write(t, filepath.Join(pkg, "package.json"), `{"name":"@anthropic-ai/sandbox-runtime","version":"0.0.78"}`, 0o644)
	write(t, m.runtime, "#!/usr/bin/env node\n// the runtime\n", 0o755)
	write(t, filepath.Join(pkg, "dist", "sandbox", "profile.js"), "// the profile\n", 0o644)
	write(t, filepath.Join(pkg, "node_modules", "commander", "index.js"), "// a dependency\n", 0o644)
	// As a package manager installs it: a small program, and the interpreter
	// as a library beside it.
	write(t, m.node, "the interpreter's program\n", 0o755)
	write(t, filepath.Join(filepath.Dir(filepath.Dir(m.node)), "lib", "libnode.141.dylib"), "the interpreter itself\n", 0o644)
	bin := filepath.Join(base, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{"claude": m.claude, "srt": m.runtime, "node": m.node}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	m.finder = Finder{
		LookPath: func(name string) (string, error) {
			if _, ok := links[name]; !ok {
				return "", errors.New("not found")
			}
			return filepath.Join(bin, name), nil
		},
		NodeVersion: func(context.Context, string) (string, error) { return "v25.9.0", nil },
	}
	return m
}

func (m *machine) pinned(t *testing.T) config.Pin {
	t.Helper()
	installed, err := m.finder.Installed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := Set(m.paths, installed)
	if err != nil {
		t.Fatal(err)
	}
	return pinned
}

// The pin names each tool by the one file that is run, with its version, and
// keeps a copy of the vendor CLI that the vendor's updater cannot delete.
func TestPinNamesEachToolByItsRealFile(t *testing.T) {
	m := newMachine(t)
	installed, err := m.finder.Installed(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][2]string{
		"claude":  {installed.Claude.Path, installed.Claude.Version},
		"runtime": {installed.Runtime.Path, installed.Runtime.Version},
		"node":    {installed.Node.Path, installed.Node.Version},
	} {
		want := map[string][2]string{"claude": {m.claude, "2.1.289"}, "runtime": {m.runtime, "0.0.78"}, "node": {m.node, "v25.9.0"}}[name]
		if got != want {
			t.Errorf("%s: found %v, want %v", name, got, want)
		}
	}
	pinned, err := Set(m.paths, installed)
	if err != nil {
		t.Fatal(err)
	}
	copy := m.paths.PinnedClaude("2.1.289")
	if pinned.Claude.Path != copy || pinned.Runtime != installed.Runtime || pinned.Node != installed.Node {
		t.Errorf("the pin = %+v; the vendor CLI is pinned at saasy's copy %s, the other two where they are", pinned, copy)
	}
	raw, err := os.ReadFile(copy)
	if err != nil || string(raw) != "the vendor CLI, version 2.1.289\n" {
		t.Errorf("the copy holds %q (%v)", raw, err)
	}
	if info, err := os.Stat(copy); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("the copy cannot be run: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(copy)); len(entries) != 1 {
		t.Errorf("the copy's folder holds more than the copy: %v", entries)
	}
	if err := Verify(m.paths, pinned); err != nil {
		t.Errorf("a pin just set does not verify: %v", err)
	}
	if err := (&config.Config{SchemaVersion: config.SchemaVersion, LogLevel: "info", Pin: &pinned}).Validate(); err != nil {
		t.Errorf("a pin just set is refused by the config: %v", err)
	}
	// Set again, nothing changed: the copy is kept and the pin is the same.
	if again, err := Set(m.paths, installed); err != nil || again != pinned {
		t.Errorf("setting the pin again = %+v, %v", again, err)
	}
	// The vendor's updater moving its link and deleting the version changes
	// nothing for a run: the pin is the copy.
	if err := os.Remove(m.claude); err != nil {
		t.Fatal(err)
	}
	if err := Verify(m.paths, pinned); err != nil {
		t.Errorf("the pin must not depend on the vendor's own folder: %v", err)
	}
}

func TestPinIsRefusedWhenAPinnedFileIsNotWhatItWas(t *testing.T) {
	pkgOf := func(m *machine) string { return filepath.Dir(filepath.Dir(m.runtime)) }
	for name, c := range map[string]struct {
		change func(t *testing.T, m *machine, pinned config.Pin)
		want   string
	}{
		"the vendor CLI's copy changed": {func(t *testing.T, m *machine, p config.Pin) {
			write(t, p.Claude.Path, "the vendor CLI, version 2.1.289?\n", 0o755)
		}, "vendor CLI"},
		"the vendor CLI's copy is gone": {func(t *testing.T, m *machine, p config.Pin) {
			if err := os.Remove(p.Claude.Path); err != nil {
				t.Fatal(err)
			}
		}, "vendor CLI"},
		"a link stands where the copy was": {func(t *testing.T, m *machine, p config.Pin) {
			if err := os.Remove(p.Claude.Path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(m.claude, p.Claude.Path); err != nil {
				t.Fatal(err)
			}
		}, "no longer a file at its own place"},
		"a file of the runtime's package changed": {func(t *testing.T, m *machine, p config.Pin) {
			write(t, filepath.Join(pkgOf(m), "dist", "sandbox", "profile.js"), "// another profile\n", 0o644)
		}, "sandbox runtime"},
		"a dependency of the runtime changed": {func(t *testing.T, m *machine, p config.Pin) {
			write(t, filepath.Join(pkgOf(m), "node_modules", "commander", "index.js"), "// another dependency\n", 0o644)
		}, "a file of its package was changed, added, or removed"},
		"a file was added to the runtime's package": {func(t *testing.T, m *machine, p config.Pin) {
			write(t, filepath.Join(pkgOf(m), "dist", "extra.js"), "// more\n", 0o644)
		}, "a file of its package was changed, added, or removed"},
		// A package manager's node is a small program and a library: the
		// library is the interpreter, and an update of it alone is an update.
		"the interpreter's library changed": {func(t *testing.T, m *machine, p config.Pin) {
			write(t, filepath.Join(filepath.Dir(filepath.Dir(m.node)), "lib", "libnode.141.dylib"), "another interpreter\n", 0o644)
		}, "the interpreter's library beside it"},
		"a second library of the interpreter appeared": {func(t *testing.T, m *machine, p config.Pin) {
			write(t, filepath.Join(filepath.Dir(filepath.Dir(m.node)), "lib", "libnode.142.dylib"), "a newer interpreter\n", 0o644)
		}, "interpreter"},
		"the runtime was updated in place": {func(t *testing.T, m *machine, p config.Pin) {
			write(t, filepath.Join(pkgOf(m), "package.json"), `{"name":"@anthropic-ai/sandbox-runtime","version":"0.0.79"}`, 0o644)
		}, "now version 0.0.79"},
		"the interpreter changed": {func(t *testing.T, m *machine, p config.Pin) {
			write(t, m.node, "another interpreter\n", 0o755)
		}, "interpreter"},
		"the interpreter is gone": {func(t *testing.T, m *machine, p config.Pin) {
			if err := os.RemoveAll(filepath.Dir(filepath.Dir(m.node))); err != nil {
				t.Fatal(err)
			}
		}, "interpreter"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			pinned := m.pinned(t)
			c.change(t, m, pinned)
			err := Verify(m.paths, pinned)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want the pin refused for %q, got %v", c.want, err)
			}
			if !strings.Contains(err.Error(), "saasy pin set") {
				t.Errorf("the refusal does not say how the pin is moved: %v", err)
			}
		})
	}
	// A launch opens the folder of the vendor CLI's file to the session, so
	// the pin may name that file in one place only: its own folder under
	// saasy's tools folder. A pin edited to name the same bytes elsewhere, or
	// a version's folder that is a link to elsewhere, is refused.
	t.Run("a pin edited to name the vendor CLI elsewhere", func(t *testing.T) {
		m := newMachine(t)
		pinned := m.pinned(t)
		pinned.Claude.Path = m.claude
		if err := Verify(m.paths, pinned); err == nil || !strings.Contains(err.Error(), "not where saasy keeps its copy") {
			t.Fatalf("want the pin refused, got %v", err)
		}
	})
	t.Run("a version's folder that is a link", func(t *testing.T) {
		m := newMachine(t)
		installed, err := m.finder.Installed(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		elsewhere := filepath.Join(m.base, "elsewhere")
		write(t, filepath.Join(elsewhere, "claude"), "the vendor CLI, version 2.1.289\n", 0o755)
		versions := filepath.Dir(filepath.Dir(m.paths.PinnedClaude("2.1.289")))
		if err := os.MkdirAll(versions, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, filepath.Join(versions, "2.1.289")); err != nil {
			t.Fatal(err)
		}
		if _, err := Set(m.paths, installed); err == nil || !strings.Contains(err.Error(), "a link is in the way") {
			t.Fatalf("want the pin refused, got %v", err)
		}
	})
}

func TestPinTakesOnlyWhatItCanName(t *testing.T) {
	t.Run("a vendor CLI that is not a file named for its version", func(t *testing.T) {
		m := newMachine(t)
		other := filepath.Join(m.base, "npm", "cli.js")
		write(t, other, "an npm install\n", 0o755)
		look := m.finder.LookPath
		m.finder.LookPath = func(name string) (string, error) {
			if name == "claude" {
				return other, nil
			}
			return look(name)
		}
		if _, err := m.finder.Installed(t.Context()); err == nil || !strings.Contains(err.Error(), "named for its version") {
			t.Errorf("want it refused, got %v", err)
		}
	})
	t.Run("a runtime outside its package", func(t *testing.T) {
		m := newMachine(t)
		if err := os.Remove(filepath.Join(filepath.Dir(filepath.Dir(m.runtime)), "package.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := m.finder.Installed(t.Context()); err == nil || !strings.Contains(err.Error(), "package.json") {
			t.Errorf("want it refused, got %v", err)
		}
	})
	t.Run("a tool that is not installed", func(t *testing.T) {
		m := newMachine(t)
		look := m.finder.LookPath
		m.finder.LookPath = func(name string) (string, error) {
			if name == "node" {
				return "", errors.New("not found")
			}
			return look(name)
		}
		if _, err := m.finder.Installed(t.Context()); err == nil || !strings.Contains(err.Error(), `"node" is not on the PATH`) {
			t.Errorf("want it refused, got %v", err)
		}
	})
	t.Run("a copy that is there and is another file", func(t *testing.T) {
		m := newMachine(t)
		installed, err := m.finder.Installed(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		write(t, m.paths.PinnedClaude("2.1.289"), "something else under that version\n", 0o755)
		if _, err := Set(m.paths, installed); err == nil || !strings.Contains(err.Error(), "already there") {
			t.Errorf("want the pin refused, got %v", err)
		}
	})
}

// claudeAt installs the vendor CLI on the machine as the file of version in
// the vendor's folder of versions, which `claude` on the PATH links to.
func (m *machine) claudeAt(t *testing.T, version string) {
	t.Helper()
	m.claude = filepath.Join(filepath.Dir(m.claude), version)
	write(t, m.claude, "the vendor CLI, version "+version+"\n", 0o755)
	link := filepath.Join(m.base, "bin", "claude")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(m.claude, link); err != nil {
		t.Fatal(err)
	}
}

// Claude Code's version is its file's name, three numbers with a suffix
// after a dash or none: 2.1.292 and 2.1.292-rc.1 are taken, and 2.1,
// v2.1.292, and 2.1.292+x refused.
func TestClaudeCodesVersionIsItsFilesName(t *testing.T) {
	for version, taken := range map[string]bool{"2.1.292": true, "2.1.292-rc.1": true, "2.1": false, "v2.1.292": false, "2.1.292+x": false} {
		m := newMachine(t)
		m.claudeAt(t, version)
		installed, err := m.finder.Installed(t.Context())
		if taken && (err != nil || installed.Claude.Version != version || installed.Claude.Path != m.claude) {
			t.Errorf("a file named %s: %+v, %v", version, installed.Claude, err)
		}
		if !taken && (err == nil || !strings.Contains(err.Error(), "which is not a file named for its version")) {
			t.Errorf("a file named %s: %v", version, err)
		}
	}
}

// The sandbox runtime's version is the nearest package.json's that names the
// runtime: one nearer that names another package is passed over, and one
// farther that names the runtime too is never reached; one that names the
// runtime and no version is refused.
func TestTheRuntimesVersionIsTheNearestPackageNamingIt(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(base, "lib", "node_modules", "@anthropic-ai", "sandbox-runtime")
	file := filepath.Join(pkg, "dist", "cli.js")
	write(t, filepath.Join(base, "lib", "package.json"), `{"name":"@anthropic-ai/sandbox-runtime","version":"0.0.1"}`, 0o644)
	write(t, filepath.Join(pkg, "package.json"), `{"name":"@anthropic-ai/sandbox-runtime","version":"0.0.83"}`, 0o644)
	write(t, filepath.Join(pkg, "dist", "package.json"), `{"name":"sandbox-runtime-dist","version":"9.9.9"}`, 0o644)
	write(t, file, "// the runtime\n", 0o755)
	if root, version, err := RuntimeRoot(file); err != nil || root != pkg || version != "0.0.83" {
		t.Errorf("the runtime's package: %s at %s, %v", version, root, err)
	}
	write(t, filepath.Join(pkg, "package.json"), `{"name":"@anthropic-ai/sandbox-runtime"}`, 0o644)
	if root, version, err := RuntimeRoot(file); err == nil || !strings.Contains(err.Error(), filepath.Join(pkg, "package.json")+" names no version") {
		t.Errorf("a package naming the runtime and no version: %s at %s, %v", version, root, err)
	}
}

// Node is asked its version with saasy's PATH, HOME, and TMPDIR alone and
// CODEX_HOME at an empty folder of its own, in that folder; a node that
// answers past its bound, 10 seconds unless a test shortens it, is refused.
// Codex's bound is its own, 60 seconds (TestCodexIsAskedWithinItsOwnBound).
func TestNodeIsAskedItsVersionBareInAnEmptyFolderWithinItsBound(t *testing.T) {
	if nodeTimeout != 10*time.Second || codexTimeout != 60*time.Second {
		t.Errorf("the bounds on the answer are %s for node and %s for Codex", nodeTimeout, codexTimeout)
	}
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("GH_TOKEN", "ghp_not_a_real_token")
	t.Setenv("CODEX_HOME", filepath.Join(tmp, "codex"))
	node, record := testutil.FakeCLIWith(t, "node", "ls -A > '{record}/listing'\n", "v25.9.0\n", 0)
	if version, err := askNode(t.Context(), node); err != nil || version != "v25.9.0" {
		t.Fatalf("askNode = %q, %v", version, err)
	}
	recorded := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(record, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	env := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(recorded("env")), "\n") {
		// What the shell the fake runs in adds of its own.
		if k, v, _ := strings.Cut(line, "="); !slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_", "__CF_USER_TEXT_ENCODING"}, k) {
			env[k] = v
		}
	}
	cwd := strings.TrimSpace(recorded("cwd"))
	if want := map[string]string{"PATH": os.Getenv("PATH"), "HOME": filepath.Join(tmp, "home"), "TMPDIR": tmp, "CODEX_HOME": cwd}; !maps.Equal(env, want) || filepath.Dir(cwd) != tmp {
		t.Errorf("node was asked in %s with %v, want %v", cwd, env, want)
	}
	if listing := recorded("listing"); listing != "" {
		t.Errorf("the folder node was asked in holds %q", listing)
	}
	old := nodeTimeout
	t.Cleanup(func() { nodeTimeout = old })
	nodeTimeout = 200 * time.Millisecond
	hung, _ := testutil.FakeCLIWith(t, "node", "exec sleep 30\n", "v25.9.0\n", 0)
	began := time.Now()
	if version, err := askNode(t.Context(), hung); err == nil || !strings.Contains(err.Error(), "asking "+hung+" for its version") || time.Since(began) > 5*time.Second {
		t.Errorf("a node that hangs: %q, %v, after %s", version, err, time.Since(began))
	}
}

func TestATreeHashChangesWithAnythingInTheTree(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(base, "a", "one.js"), "one\n", 0o644)
	write(t, filepath.Join(base, "b.js"), "two\n", 0o644)
	if err := os.Symlink("a/one.js", filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	first, err := HashTree(base)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := HashTree(base); again != first {
		t.Error("the same tree hashed twice gives two hashes")
	}
	seen := map[string]string{first: "the tree as made"}
	for name, change := range map[string]func(){
		"a file renamed": func() { _ = os.Rename(filepath.Join(base, "b.js"), filepath.Join(base, "c.js")) },
		"a link turned": func() {
			_ = os.Remove(filepath.Join(base, "link"))
			_ = os.Symlink("c.js", filepath.Join(base, "link"))
		},
		"a file changed": func() { write(t, filepath.Join(base, "a", "one.js"), "one!\n", 0o644) },
		"a file added":   func() { write(t, filepath.Join(base, "a", "deep", "new.js"), "", 0o644) },
	} {
		change()
		sum, err := HashTree(base)
		if err != nil {
			t.Fatal(err)
		}
		if was, dup := seen[sum]; dup {
			t.Errorf("%s: the hash is the one of %s", name, was)
		}
		seen[sum] = name
	}
}

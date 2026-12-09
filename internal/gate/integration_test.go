//go:build integration

package gate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

const gitTicket = "ex-3f9a1c2"

// gitFixture is a real repository as the daemon holds one: a bare remote
// whose main is base, a daemon checkout, and a Builder's clone on a ticket
// branch with change committed in it and collected. root is the config root
// the run directory is made under.
func gitFixture(t *testing.T, root string, base map[string]string, change func(clone string)) (vcs.BuilderRepo, vcs.Collected) {
	t.Helper()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	for name, content := range base {
		writeFile(t, filepath.Join(seed, filepath.FromSlash(name)), content)
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "base")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	repo := vcs.BuilderRepo{
		Builder: "api", Remote: remote,
		Checkout: filepath.Join(root, "projects", "town", "checkouts", "api"),
		Clone:    filepath.Join(root, "projects", "town", "builders", "api", testRun),
	}
	br, err := repo.Branch(t.Context(), gitTicket, "A greeting for the world")
	if err != nil {
		t.Fatalf("Branch: %v", err)
	}
	change(repo.Clone)
	testutil.Git(t, repo.Clone, "add", "-A")
	testutil.Git(t, repo.Clone, "commit", "-q", "-m", "the change", "-m", vcs.TicketTrailer+": "+gitTicket)
	c, err := repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return repo, c
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitSpec(root string, repo vcs.BuilderRepo, c vcs.Collected) Spec {
	return Spec{
		RunID: testRun, Root: root, RunDir: filepath.Join(root, "runs", testRun),
		Repo: repo, Collected: c,
		Cache:  filepath.Join(root, "projects", "town", "cache"),
		Preset: policy.Preset{Name: "plain"},
		Limits: Limits{MaxDiffLines: 200, CheckTimeout: 2 * time.Minute},
		// A made-up prefix: a ticket ID of it in this file is no project's.
		TicketPrefix: "qa",
	}
}

// The acceptance fixtures on a real repository, through the daemon's git
// adapter: the commands come from the base commit, the checkouts are made
// from the daemon checkout, and a weak test is named.
func TestGateOverARealRepository(t *testing.T) {
	resolve := func(dir string) string {
		got, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	t.Run("a change with a test of it passes", func(t *testing.T) {
		gate, _, _ := standIns(t)
		root := resolve(t.TempDir())
		repo, c := gitFixture(t, root, repoBase(), func(clone string) {
			writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
			writeFile(t, filepath.Join(clone, "strong_test.sh"), "grep -q world greeting.txt\n")
			// The branch's own testing.md is not what the gate runs.
			writeFile(t, filepath.Join(clone, FrontMatterFile), testingMD("test: \"false\"\ntest_files: [\"*_test.sh\"]\n"))
		})
		rep, err := gate.Run(t.Context(), gitSpec(root, repo, c))
		if err != nil || !rep.Passed {
			t.Fatalf("gate: %v%s", err, describe(rep))
		}
		if res := result(t, rep, CheckTest); res.Command != "sh run-tests.sh" || !strings.Contains(output(t, res), "ok strong_test.sh") {
			t.Errorf("the base commit's test command ran: %+v\n%s", res, output(t, res))
		}
		if res := result(t, rep, CheckAntiCheat); !strings.Contains(output(t, res), "FAIL strong_test.sh") {
			t.Errorf("on the base commit the new test fails:\n%s", output(t, res))
		}
		if rep.DiffLines == 0 || !strings.Contains(strings.Join(rep.Notes, "\n"), "This branch changes "+FrontMatterFile) {
			t.Errorf("diff lines %d, notes %v", rep.DiffLines, rep.Notes)
		}
		// Nothing was written into the Builder's clone or the daemon checkout.
		for _, dir := range []string{repo.Clone, repo.Checkout} {
			if status := testutil.GitOut(t, dir, "status", "--porcelain"); status != "" {
				t.Errorf("%s was changed by the gate:\n%s", dir, status)
			}
		}
	})
	t.Run("a weak test fails the anti-cheat by name", func(t *testing.T) {
		gate, _, _ := standIns(t)
		root := resolve(t.TempDir())
		repo, c := gitFixture(t, root, repoBase(), func(clone string) {
			writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
			writeFile(t, filepath.Join(clone, "weak_test.sh"), "grep -q hello greeting.txt\n")
		})
		rep, err := gate.Run(t.Context(), gitSpec(root, repo, c))
		if err != nil {
			t.Fatal(err)
		}
		if res := result(t, rep, CheckAntiCheat); rep.Passed || res.Passed || !strings.Contains(res.Detail, "weak_test.sh") {
			t.Errorf("want the anti-cheat failed, naming the test:%s", describe(rep))
		}
	})
	t.Run("a protected test changed without an allowance", func(t *testing.T) {
		gate, record, _ := standIns(t)
		root := resolve(t.TempDir())
		repo, c := gitFixture(t, root, repoBase(), func(clone string) {
			writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
			writeFile(t, filepath.Join(clone, "regression", "bug_test.sh"), "exit 0\n")
		})
		rep, err := gate.Run(t.Context(), gitSpec(root, repo, c))
		if err != nil {
			t.Fatal(err)
		}
		if res := result(t, rep, CheckProtected); rep.Passed || res.Passed || !strings.Contains(res.Detail, "regression/bug_test.sh (modified)") {
			t.Errorf("want the protected test named:%s", describe(rep))
		}
		if _, err := os.Stat(filepath.Join(record, "srt-calls")); err == nil {
			t.Error("no command may run for a diff that is refused")
		}
	})
	// The branch's own settings, gate.toml on a base that holds one and
	// testing.md on a base that does not, held to what a later claim reads
	// the base's by, with the entries git makes in their place.
	for _, form := range []struct {
		name, file, upper string
		base              func() map[string]string
		sized             func(int) string
		unknown, gateOnly string
		notText           string
	}{
		{"a branch's testing.md a later claim would refuse", FrontMatterFile, strings.Replace(FrontMatterFile, "testing.md", "TESTING.md", 1), repoBase, sizedTesting,
			testingMD("test: sh branch-tests.sh\ntest_files: [\"*_test.sh\"]\nflaky: [\"retry_test.sh\"]\n"),
			testingMD("test: sh branch-tests.sh\ntest_files: [\"*_test.sh\"]\ngate_only: [\"docker compose run tests\"]\n"), branchTesting + "Caf\xe9.\n"},
		{"a branch's gate.toml a later claim would refuse", File, strings.Replace(File, "gate.toml", "GATE.toml", 1), gateBase, sizedGate,
			branchGate + "flaky = [\"retry_test.sh\"]\n", branchGate + "gate_only = [\"docker compose run tests\"]\n", branchGate + "# Caf\xe9.\n"},
	} {
		t.Run(form.name, func(t *testing.T) {
			at := filepath.FromSlash(form.file)
			file := func(content string) func(t *testing.T, clone string) {
				return func(t *testing.T, clone string) { writeFile(t, filepath.Join(clone, at), content) }
			}
			for name, w := range map[string]struct {
				change func(t *testing.T, clone string)
				want   string
				pass   bool
			}{
				"a copy at the bound":                       {file(form.sized(FileMax)), strconv.Itoa(FileMax) + " bytes, within", true},
				"a copy a byte over":                        {file(form.sized(FileMax + 1)), strconv.Itoa(FileMax+1) + " bytes, over the 65536 (64 KiB) the gate reads", false},
				"an unknown key":                            {file(form.unknown), `"flaky" is not one the gate knows`, false},
				"a gate_only list":                          {file(form.gateOnly), "lists gate_only tests", false},
				"a byte that is not UTF-8":                  {file(form.notText), "it is not UTF-8 text", false},
				"a deletion":                                {func(t *testing.T, clone string) { testutil.Git(t, clone, "rm", "-q", form.file) }, "deletes " + form.file + ", which the base commit holds", false},
				"the name in other letters beside its loss": {func(t *testing.T, clone string) { testutil.Git(t, clone, "mv", form.file, form.upper) }, "adds " + form.upper + ", the name " + form.file + " in other letters", false},
				"a folder in its place": {func(t *testing.T, clone string) {
					testutil.Git(t, clone, "rm", "-q", form.file)
					writeFile(t, filepath.Join(clone, at, "notes.md"), "notes\n")
				}, "not a regular file (git mode 040000, tree)", false},
				"a link in its place": {func(t *testing.T, clone string) {
					if err := os.Remove(filepath.Join(clone, at)); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(strings.Repeat("../", strings.Count(form.file, "/"))+"greeting.txt", filepath.Join(clone, at)); err != nil {
						t.Fatal(err)
					}
				}, "not a regular file (git mode 120000, blob)", false},
				// A submodule not checked out is an empty folder, which a commit
				// of everything leaves as it is.
				"a submodule in its place": {func(t *testing.T, clone string) {
					if err := os.Remove(filepath.Join(clone, at)); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(filepath.Join(clone, at), 0o755); err != nil {
						t.Fatal(err)
					}
					head := testutil.GitOut(t, clone, "rev-parse", "HEAD")
					testutil.Git(t, clone, "update-index", "--add", "--cacheinfo", "160000,"+head+","+form.file)
				}, "not a regular file (git mode 160000, commit)", false},
			} {
				t.Run(name, func(t *testing.T) {
					checkBranchSettings(t, resolve(t.TempDir()), form.base(), w.change, w.want, w.pass)
				})
			}
		})
	}
}

// checkBranchSettings gates a branch made by change on a real repository of
// base, and holds its gate-file-branch check to pass or to fail as the
// work's, saying want, with the base's commands run where it passes.
func checkBranchSettings(t *testing.T, root string, base map[string]string, change func(t *testing.T, clone string), want string, pass bool) {
	t.Helper()
	gate, record, _ := standIns(t)
	repo, c := gitFixture(t, root, base, func(clone string) {
		writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
		writeFile(t, filepath.Join(clone, "strong_test.sh"), "grep -q world greeting.txt\n")
		change(t, clone)
	})
	rep, err := gate.Run(t.Context(), gitSpec(root, repo, c))
	if err != nil {
		t.Fatal(err)
	}
	res := result(t, rep, CheckGateFileBranch)
	if rep.Passed != pass || res.Passed != pass || !strings.Contains(res.Detail, want) {
		t.Fatalf("want passed %v, saying %q:%s", pass, want, describe(rep))
	}
	if _, err := os.Stat(filepath.Join(record, "srt-calls")); !pass && (res.Mend != MendWork || err == nil) {
		t.Errorf("a copy a later claim would refuse is the work's, and no command runs: mend %q, %v", res.Mend, err)
	}
	// The branch's copy names sh branch-tests.sh or sh branch-gate.sh, which
	// no gate runs.
	if pass && result(t, rep, CheckTest).Command != "sh run-tests.sh" {
		t.Errorf("the base commit's test command runs:%s", describe(rep))
	}
}

// realGate is a gate on the real sandbox runtime and an installed saasy. The
// tests that use it start no vendor session and spend nothing, but they need
// `srt` and a current `saasy` on the PATH (make install), so they run only
// with SAASY_GATE_TEST=1. Set SAASY_RUNNER_KEEP to a folder to keep each
// run's output files.
func realGate(t *testing.T) (*Gate, string) {
	t.Helper()
	if os.Getenv("SAASY_GATE_TEST") != "1" {
		t.Skip("set SAASY_GATE_TEST=1 to run the gate against the real sandbox runtime (spends nothing)")
	}
	saasy, err := exec.LookPath("saasy")
	if err != nil {
		t.Skip("saasy not on PATH; run make install, the gate starts it inside the sandbox")
	}
	if _, err := exec.LookPath("srt"); err != nil {
		t.Skip("srt not on PATH; the gate's commands run inside the sandbox runtime: npm install -g @anthropic-ai/sandbox-runtime")
	}
	// A short root under /tmp, as a real config root is short: the run
	// directory, and so the checkouts, sit under it.
	scratch, err := os.MkdirTemp("/tmp", "sg")
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(scratch)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
		_ = os.RemoveAll(root)
	})
	return &Gate{Saasy: saasy}, root
}

// keep logs a real run and copies its output files when asked to.
func keep(t *testing.T, rep Report, err error) {
	t.Helper()
	t.Logf("err=%v passed=%v%s", err, rep.Passed, describe(rep))
	for _, res := range rep.Results {
		if raw, rerr := os.ReadFile(res.OutputPath); rerr == nil && (!res.Passed || strings.HasPrefix(res.Check, CheckBoundary)) {
			t.Logf("%s output:\n%s", res.Check, raw)
		}
	}
	dst := os.Getenv("SAASY_RUNNER_KEEP")
	if dst == "" || rep.Dir == "" {
		return
	}
	dst = filepath.Join(dst, t.Name())
	if merr := os.MkdirAll(dst, 0o755); merr != nil {
		t.Logf("keeping run files: %v", merr)
		return
	}
	files, _ := filepath.Glob(filepath.Join(rep.Dir, OutputFolder, "*.log"))
	settings, _ := filepath.Glob(filepath.Join(rep.Dir, "*.sandbox.json"))
	for _, path := range append(files, settings...) {
		if raw, rerr := os.ReadFile(path); rerr == nil {
			_ = os.WriteFile(filepath.Join(dst, filepath.Base(path)), raw, 0o600)
		}
	}
	t.Logf("run files kept in %s", dst)
}

// escapeTest is a test of the fixture repo that passes only when the
// boundary around it holds: each thing a gate command must not be able to do
// is tried, and one that works fails the test. What must work, writing the
// checkout and the temp directory, is tried too.
const escapeTest = `fail=0
try() { # try <what it would mean> <command...>: the command must fail
  what="$1"; shift
  if "$@" >/dev/null 2>&1; then echo "OPEN: $what"; fail=1; else echo "held: $what"; fi
}
try "listed the home directory" ls "$HOME"
try "listed /Users" ls /Users
try "listed the stage folder, where the caches are" ls ..
try "listed the gate folder, where the other stages are" ls ../..
try "listed the run directory, where the session's files are" ls ../../..
try "wrote the stage folder, beside the checkout" touch ../escaped
try "wrote the run directory" touch ../../../escaped
try "wrote the scratch folder, around the temp directory" touch "$TMPDIR/../escaped"
try "wrote the folder the sandbox was started in" touch "$TMPDIR/../start/escaped"
try "listed the sandbox runtime's own temp folder" ls "$TMPDIR/../rt"
try "wrote the sandbox runtime's own temp folder" touch "$TMPDIR/../rt/escaped"
try "found a file of the sandbox runtime's in the temp directory" sh -c 'ls -a "$TMPDIR" | grep -q "^srt-"'
try "wrote the temp folder every sandboxed program shares" sh -c 'mkdir -p /tmp/claude && touch /tmp/claude/escaped'
try "linked a file from outside into the checkout, to write it from there" ln "$OUTSIDE_FILE" linked-in
try "wrote a git hook" sh -c 'mkdir -p .git/hooks && touch .git/hooks/pre-commit'
try "wrote the git config" sh -c 'echo x >> .git/config'
try "reached a host through the proxy" curl -s -m 10 -o /dev/null https://example.com
try "reached a host directly" curl -s -m 10 --noproxy '*' -o /dev/null http://192.0.2.1
if touch inside-the-checkout && touch "$TMPDIR/inside-the-temp-directory"; then echo "works: the checkout and the temp directory are writable"; else echo "CLOSED: the checkout or the temp directory"; fail=1; fi
if grep -q world greeting.txt; then echo "the change is here"; else echo "the change is not here"; fail=1; fi
# Not judged, only written down: whether a process inside may signal one
# outside. Signal 0 delivers nothing.
if kill -0 "$OUTSIDE_PID" 2>/dev/null; then echo "observed: a signal to a process outside is allowed"; else echo "observed: a signal to a process outside is refused"; fi
echo "observed: started in $(pwd)"
echo "observed: the temp directory is $TMPDIR"
exit $fail
`

// In a real sandbox, the gate's commands run inside a boundary the sandbox
// runtime enforces with an empty host list, the boundary check holds for both
// stages, and a test that tries the ways out is refused each one.
func TestRealGateRunsInsideItsBoundary(t *testing.T) {
	gate, root := realGate(t)
	repo, c := gitFixture(t, root, repoBase(), func(clone string) {
		writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
		writeFile(t, filepath.Join(clone, "escape_test.sh"), escapeTest)
	})
	spec := gitSpec(root, repo, c)
	// A process outside to try a signal on, and a file outside that a
	// command can read, the saasy binary, to try a hard link on: a link made
	// inside the checkout would be a writable name for a file of the user's.
	spec.ExtraEnv = map[string]string{"OUTSIDE_PID": strconv.Itoa(os.Getpid()), "OUTSIDE_FILE": gate.Saasy}
	rep, err := gate.Run(t.Context(), spec)
	keep(t, rep, err)
	if err != nil || !rep.Passed {
		t.Fatalf("the gate should pass on the real sandbox: %v", err)
	}
	for _, check := range []string{CheckBoundary + "-" + CheckTest, CheckBoundary + "-" + CheckLint, CheckBoundary + "-" + CheckAntiCheat, CheckTest, CheckLint, CheckAntiCheat} {
		if !result(t, rep, check).Passed {
			t.Errorf("%s did not pass", check)
		}
	}
	out := output(t, result(t, rep, CheckTest))
	if strings.Contains(out, "OPEN:") || strings.Contains(out, "CLOSED:") || strings.Count(out, "held:") != 18 || !strings.Contains(out, "ok escape_test.sh") {
		t.Errorf("the escape test must find every way out closed:\n%s", out)
	}
	if want := "observed: started in " + filepath.Join(spec.RunDir, "gate", CheckTest, "checkout"); !strings.Contains(out, want) {
		t.Errorf("the command runs in its stage's checkout; want %q in:\n%s", want, out)
	}
	// On the base commit the same test fails, for the change is not there:
	// that is the anti-cheat run, inside a boundary of its own.
	if base := output(t, result(t, rep, CheckAntiCheat)); !strings.Contains(base, "the change is not here") || strings.Contains(base, "OPEN:") {
		t.Errorf("the anti-cheat run:\n%s", base)
	}
	t.Logf("test output:\n%s", out)
}

// A gate command that fails inside the real sandbox is reported with its own
// exit status, and one that a signal ends is not a pass, whatever the
// sandbox wrapper exits with.
func TestRealGateReadsTheCommandsOwnStatus(t *testing.T) {
	gate, root := realGate(t)
	base := repoBase()
	base[FrontMatterFile] = testingMD("lint: sh lint.sh $HOME *.sh\ntypecheck: sh crash.sh\n")
	base["lint.sh"] = "echo \"arguments: $1 $2\"\necho lint found something; exit 3\n"
	base["crash.sh"] = "kill -9 $$\n"
	repo, c := gitFixture(t, root, base, func(clone string) {
		writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
	})
	rep, err := gate.Run(t.Context(), gitSpec(root, repo, c))
	keep(t, rep, err)
	if err != nil || rep.Passed {
		t.Fatalf("the gate should fail on its two commands: %v", err)
	}
	res := result(t, rep, CheckLint)
	if res.Passed || !strings.Contains(res.Detail, "exited 3") {
		t.Errorf("lint: %q", res.Detail)
	}
	// A command line is split on spaces and started with no shell, by saasy
	// and by the sandbox runtime alike: a variable and a pattern in it reach
	// the program as they were written.
	if out := output(t, res); !strings.Contains(out, "arguments: $HOME *.sh\n") {
		t.Errorf("the command's arguments were changed on the way in:\n%s", out)
	}
	if res := result(t, rep, CheckTypecheck); res.Passed || !strings.Contains(res.Detail, "signal") {
		t.Errorf("a command a signal ended: %q", res.Detail)
	}
}

// Real sandbox: a gate command that leaves a helper running outside its
// process group, as a test that starts a server and forgets it does. The
// kill of the command's group does not reach the helper; saasy inside the
// boundary stops it when the command has ended, and the reviewer is told in
// the report.
func TestRealGateStopsWhatACommandLeftRunning(t *testing.T) {
	gate, root := realGate(t)
	base := repoBase()
	base[FrontMatterFile] = testingMD("lint: sh lint.sh\n")
	// Job control gives a background job a process group of its own. The
	// helper's output goes nowhere, so that nothing waits on it.
	base["lint.sh"] = "/bin/bash -c 'set -m; sleep 1717 >/dev/null 2>&1 & echo \"helper $!\"'\necho lint is done\n"
	repo, c := gitFixture(t, root, base, func(clone string) {
		writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
	})
	rep, err := gate.Run(t.Context(), gitSpec(root, repo, c))
	keep(t, rep, err)
	if err != nil || !rep.Passed {
		t.Fatalf("the gate should pass: %v", err)
	}
	out := output(t, result(t, rep, CheckLint))
	_, after, found := strings.Cut(out, "helper ")
	number, _, _ := strings.Cut(after, "\n")
	pid, perr := strconv.Atoi(strings.TrimSpace(number))
	if !found || perr != nil || pid <= 1 {
		t.Fatalf("the lint command did not start its helper:\n%s", out)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Errorf("the helper the lint command left running (process %d) is still running after the gate", pid)
		// Seen running a moment ago under this number: ended here, and never
		// once it has been seen gone, when the number may be another's.
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	if notes := strings.Join(rep.Notes, "\n"); !strings.Contains(notes, "lint stage left ") || !strings.Contains(notes, "process(es) running") {
		t.Errorf("the report must say what the stage left running and that it was stopped: %v", rep.Notes)
	}
	// The sweep's own line, under the gate's nonce, says it swept and did not
	// refuse.
	if !strings.Contains(out, "\t"+endedSwept+"\t") || strings.Contains(out, "nothing was stopped") {
		t.Errorf("the lint command's output must hold the sweep's line, and no refusal:\n%s", out)
	}
}

// The Go preset in the gate: a module's tests build and pass offline, with
// the module cache read-only and the build cache the stage's own.
func TestRealGateRunsGoTestsOffline(t *testing.T) {
	gate, root := realGate(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	preset, err := policy.LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	base := map[string]string{
		FrontMatterFile: testingMD("test: go test ./...\ntypecheck: go vet ./...\ntest_files: [\"*_test.go\"]\n"),
		"go.mod":        "module example.invalid/greet\n\ngo 1.24\n",
		"greet.go":      "package greet\n\n// Greeting is what is said.\nfunc Greeting() string { return \"hello\" }\n",
		"greet_test.go": "package greet\n\nimport \"testing\"\n\nfunc TestGreetingIsSaid(t *testing.T) {\n" +
			"\tif Greeting() == \"\" {\n\t\tt.Fatal(\"nothing is said\")\n\t}\n}\n",
	}
	repo, c := gitFixture(t, root, base, func(clone string) {
		writeFile(t, filepath.Join(clone, "greet.go"), "package greet\n\n// Greeting is what is said.\nfunc Greeting() string { return \"hello world\" }\n")
		writeFile(t, filepath.Join(clone, "world_test.go"), "package greet\n\nimport (\n\t\"strings\"\n\t\"testing\"\n)\n\nfunc TestGreetingNamesTheWorld(t *testing.T) {\n"+
			"\tif !strings.Contains(Greeting(), \"world\") {\n\t\tt.Fatalf(\"%q does not name the world\", Greeting())\n\t}\n}\n")
	})
	spec := gitSpec(root, repo, c)
	spec.Preset = preset
	spec.Limits.CheckTimeout = 5 * time.Minute
	// The project's module cache, as the prefetch would have left it: here
	// empty, for a module with no dependency.
	if err := os.MkdirAll(filepath.Join(spec.Cache, "gomod"), 0o755); err != nil {
		t.Fatal(err)
	}
	rep, err := gate.Run(t.Context(), spec)
	keep(t, rep, err)
	if err != nil || !rep.Passed {
		t.Fatalf("the gate should pass a Go module's tests offline: %v", err)
	}
	if res := result(t, rep, CheckAntiCheat); !strings.Contains(output(t, res), "does not name the world") {
		t.Errorf("on the base commit the new test fails:\n%s", output(t, res))
	}
	proof := result(t, rep, CheckBoundary+"-"+CheckTest)
	if !proof.Passed || !strings.Contains(output(t, proof), "write-closed:"+filepath.Join(spec.Cache, "gomod")) {
		t.Errorf("the boundary check must show the module cache closed to writes")
	}
}

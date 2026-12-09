package gate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

const (
	testRun  = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"
	baseID   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tipID    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	helperID = "gate-exec-helper"
)

// TestMain lets the test binary stand in for `saasy gate-exec`: started as
// `<binary> gate-exec-helper --dir <checkout> --outside-pid <id> --closed
// <folder> -- <command>`, it runs Exec and nothing else, so the tests drive
// the same code a real gate starts inside its boundary.
//
// The sweep in it is the real one too, and here it always refuses: the
// process it is told is outside is the test's own, which started it.
func TestMain(m *testing.M) {
	if a := os.Args; len(a) > 8 && a[1] == helperID && a[2] == "--dir" && a[4] == "--outside-pid" && a[6] == "--closed" && a[8] == "--" {
		outside, _ := strconv.Atoi(a[5])
		os.Exit(Exec(os.Stdin, os.Stdout, os.Stderr, a[3], a[9:], policy.Confined{Outside: outside, Closed: a[7]}))
	}
	os.Exit(m.Run())
}

// fakeSaasy stands in for the saasy binary in the two calls a gate makes to
// it. `confine-check` records its arguments and prints a report in which
// every probe it was asked for held, except the one named in the record
// file boundary-open; with the record file boundary-prints it prints that
// many bytes of "o" in place of a report. `gate-exec` is handed to the test
// binary, which runs the real Exec.
const fakeSaasy = `#!/bin/sh
case "$1" in
gate-exec)
  printf '%s\n' "$*" >> '{record}/exec-calls'
  pwd >> '{record}/exec-cwd'
  shift
  exec '{binary}' ` + helperID + ` "$@"
  ;;
confine-check) ;;
*) echo "fake saasy: unexpected arguments: $*" >&2; exit 64 ;;
esac
for a in "$@"; do printf '%s\n' "$a"; done >> '{record}/boundary-args'
if [ -f '{record}/boundary-prints' ]; then head -c "$(cat '{record}/boundary-prints')" /dev/zero | tr '\0' o; exit 0; fi
open=
if [ -f '{record}/boundary-open' ]; then open=$(cat '{record}/boundary-open'); fi
probe() {
  state=held
  if [ "$1" = "$open" ]; then state=open; fi
  printf 'saasy-boundary\t%s\t%s\tdetail of %s\n' "$1" "$state" "$1"
}
probe read-outside
prev=; loopback=; socket=; outside=
for a in "$@"; do
  if [ "$prev" = "--denied-read" ]; then probe "read-denied:$a"; fi
  if [ "$prev" = "--closed-write" ]; then probe "write-closed:$a"; fi
  if [ "$a" = "--loopback" ]; then loopback=1; fi
  if [ "$a" = "--unix-socket" ]; then socket=1; fi
  if [ "$a" = "--outside-pid" ]; then outside=1; fi
  prev="$a"
done
for p in write-run-directory write-git-config write-git-hooks write-clone-settings connect-direct; do probe "$p"; done
if [ -n "$loopback" ]; then probe connect-loopback; fi
if [ -n "$socket" ]; then probe connect-unix-socket; fi
if [ -n "$outside" ]; then probe signal-outside; fi
probe proxy-off-list
probe write-temp
probe temp-holds-no-runtime-file
`

// fakeSandbox stands in for the sandbox runtime: it takes the runtime's
// arguments, records the settings file it was given and its own temp
// directory, and runs the command, which like the runtime it hands the temp
// directory named by CLAUDE_CODE_TMPDIR in place of its own. Like the runtime
// it keeps a socket file in its own temp directory, unless the record file
// srt-keeps-nothing says not to.
// With the record file srt-drops it exits 0 without running a gate command,
// as a wrapper that lost its child would; with srt-fails-after it runs the
// gate command and exits 3 whatever it said, as a wrapper that disagrees with
// its child would.
const fakeSandbox = `#!/bin/sh
if [ "$1" != "--settings" ] || [ "$3" != "--" ]; then echo "fake srt: unexpected arguments: $*" >&2; exit 64; fi
printf '%s\n' "$2" >> '{record}/srt-calls'
printf '%s\n' "$TMPDIR" >> '{record}/srt-tmpdir'
if [ ! -f '{record}/srt-keeps-nothing' ]; then : > "$TMPDIR/srt-mux-$$-0.sock"; fi
if [ -n "$CLAUDE_CODE_TMPDIR" ]; then TMPDIR="$CLAUDE_CODE_TMPDIR"; export TMPDIR; fi
if [ -f '{record}/srt-drops' ] && [ "$5" = "gate-exec" ]; then exit 0; fi
if [ -f '{record}/srt-fails-after' ] && [ "$5" = "gate-exec" ]; then shift 3; "$@"; exit 3; fi
shift 3
exec "$@"
`

// runTests is the fixture repo's test runner: every *_test.sh, at the top
// and under regression/, must exit 0.
const runTests = `status=0
for t in *_test.sh regression/*_test.sh; do
  [ -f "$t" ] || continue
  if sh "$t"; then echo "ok $t"; else echo "FAIL $t"; status=1; fi
done
exit $status
`

// testingMD is a testing.md with the given front matter.
func testingMD(front string) string { return "---\n" + front + "---\n\n# Testing\n" }

// repoBase is the fixture repo at its base commit: a file of content, a test
// runner, a lint command, and one protected regression test, all passing.
func repoBase() map[string]string {
	return map[string]string{
		FrontMatterFile:          testingMD("test: sh run-tests.sh\nlint: sh lint.sh\ntypecheck: \"\"\ntest_files: [\"*_test.sh\"]\nprotected: [\"regression/\"]\ngate_only: []\n"),
		"greeting.txt":           "hello\n",
		"run-tests.sh":           runTests,
		"lint.sh":                "echo lint is clean\n",
		"regression/bug_test.sh": "grep -q hello greeting.txt\n",
	}
}

// fakeRepo stands for the daemon's git adapter over two trees held in
// memory: the base commit's and the branch's.
type fakeRepo struct {
	base, tip map[string]string
	// snapshots are the checkouts made, as "commit dir overlay...".
	snapshots []string
	// changesErr, pathsErr, and fileErr, when set, are what a read of the
	// branch's changes, its paths, or a file at a commit answers.
	changesErr, pathsErr, fileErr error
	// linesErr, when set, is what a read of the branch's added lines answers,
	// and fileErrAt what a read of the file at its path answers, at any commit.
	linesErr  error
	fileErrAt map[string]error
	// sizeErr, when set, is what sizing a file at the branch's commit answers.
	sizeErr error
	// modes are git's mode and type, "120000 blob", of a path the branch's
	// commit holds that is no regular file; a folder needs none, a path with
	// paths under it.
	modes map[string]string
}

func (f *fakeRepo) tree(commit string) (map[string]string, error) {
	switch commit {
	case baseID:
		return f.base, nil
	case tipID:
		return f.tip, nil
	}
	return nil, errors.New("no such commit " + commit)
}

func (f *fakeRepo) Changes(ctx context.Context, c vcs.Collected) ([]vcs.Change, error) {
	if f.changesErr != nil {
		return nil, f.changesErr
	}
	paths := map[string]bool{}
	for p := range f.base {
		paths[p] = true
	}
	for p := range f.tip {
		paths[p] = true
	}
	sorted := make([]string, 0, len(paths))
	for p := range paths {
		sorted = append(sorted, p)
	}
	sort.Strings(sorted)
	lines := func(s string) int { return strings.Count(s, "\n") }
	var out []vcs.Change
	for _, p := range sorted {
		b, inBase := f.base[p]
		tp, inTip := f.tip[p]
		ch := vcs.Change{Path: p, Binary: strings.Contains(b+tp, "\x00")}
		switch {
		case !inBase:
			ch.Status, ch.Added = "A", lines(tp)
		case !inTip:
			ch.Status, ch.Deleted = "D", lines(b)
		case b != tp:
			ch.Status, ch.Added, ch.Deleted = "M", lines(tp), lines(b)
		default:
			continue
		}
		if ch.Binary {
			ch.Added, ch.Deleted = 0, 0
		}
		out = append(out, ch)
	}
	return out, nil
}

// AddedLines hands visit the lines of the branch's tree that its base does not
// hold, file by file: each line of the base's file is taken once, for a line
// of the tip's alike, and a file with a NUL in it has none.
func (f *fakeRepo) AddedLines(ctx context.Context, c vcs.Collected, visit func(vcs.AddedLine) error) error {
	if f.linesErr != nil {
		return f.linesErr
	}
	changes, _ := f.Changes(ctx, c)
	for _, ch := range changes {
		if ch.Status == "D" || ch.Binary {
			continue
		}
		before := map[string]int{}
		for _, line := range strings.SplitAfter(f.base[ch.Path], "\n") {
			before[line]++
		}
		for n, line := range strings.SplitAfter(f.tip[ch.Path], "\n") {
			if before[line] > 0 || line == "" {
				before[line]--
				continue
			}
			if err := visit(vcs.AddedLine{Path: ch.Path, Number: n + 1, Text: strings.TrimSuffix(line, "\n")}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *fakeRepo) Paths(ctx context.Context, c vcs.Collected) ([]string, error) {
	if f.pathsErr != nil {
		return nil, f.pathsErr
	}
	paths := make([]string, 0, len(f.tip))
	for p := range f.tip {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths, nil
}

// FilesAt lists the regular files of a commit's tree, as git's ls-tree does:
// a path the branch's commit holds as no regular file (modes) left out.
func (f *fakeRepo) FilesAt(ctx context.Context, commit string) ([]string, error) {
	tree, err := f.tree(commit)
	if err != nil {
		return nil, err
	}
	var files []string
	for p := range tree {
		if _, irregular := f.modes[p]; !irregular || commit != tipID {
			files = append(files, p)
		}
	}
	sort.Strings(files)
	return files, nil
}

func (f *fakeRepo) FileAt(ctx context.Context, commit, path string, max int64) ([]byte, bool, error) {
	if f.fileErr != nil {
		return nil, false, f.fileErr
	}
	if err := f.fileErrAt[path]; err != nil {
		return nil, false, err
	}
	tree, err := f.tree(commit)
	if err != nil {
		return nil, false, err
	}
	// As git answers for an entry that is no regular file: a path with others
	// under it is a folder.
	mode, typ, irregular := strings.Cut(f.modes[path], " ")
	irregular = irregular && commit == tipID
	for p := range tree {
		if strings.HasPrefix(p, path+"/") {
			mode, typ, irregular = "040000", "tree", true
		}
	}
	if irregular {
		return nil, false, &vcs.NotRegularError{Path: path, Commit: commit, Mode: mode, Type: typ}
	}
	content, ok := tree[path]
	return []byte(content), ok, nil
}

func (f *fakeRepo) SizeAt(ctx context.Context, commit, path string) (int64, bool, error) {
	if f.sizeErr != nil && commit == tipID {
		return 0, false, f.sizeErr
	}
	content, found, err := f.FileAt(ctx, commit, path, 0)
	return int64(len(content)), found, err
}

func (f *fakeRepo) Snapshot(ctx context.Context, c vcs.Collected, commit, dir string, overlay []string) error {
	tree, err := f.tree(commit)
	if err != nil {
		return err
	}
	f.snapshots = append(f.snapshots, strings.Join(append([]string{commit, dir}, overlay...), " "))
	files := map[string]string{}
	for p, content := range tree {
		files[p] = content
	}
	for _, p := range overlay {
		files[p] = f.tip[p]
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		return err
	}
	for p, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// fixture is a gate over a fake repo, with stand-ins for the sandbox runtime
// and the saasy binary.
type fixture struct {
	gate   *Gate
	spec   Spec
	repo   *fakeRepo
	record string
	tmp    string
}

// standIns is a gate whose sandbox runtime and saasy binary are the two
// scripts above. It returns the gate, the folder the scripts record into, and
// the folder the stages' temp directories are made in.
func standIns(t *testing.T) (gate *Gate, record, tmp string) {
	t.Helper()
	resolve := func(dir string) string {
		t.Helper()
		got, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, record, bin, tmp := resolve(t.TempDir()), resolve(t.TempDir()), resolve(t.TempDir()), resolve(t.TempDir())
	repl := strings.NewReplacer("{record}", record, "{binary}", binary)
	saasy, sandbox := filepath.Join(bin, "saasy"), filepath.Join(bin, "srt")
	for path, script := range map[string]string{saasy: fakeSaasy, sandbox: fakeSandbox} {
		if err := os.WriteFile(path, []byte(repl.Replace(script)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &Gate{
		Sandbox: sandbox, Saasy: saasy, Home: home, User: "mayor", OS: "darwin",
		ToolDir: func(context.Context) (string, error) { return "", nil },
		tmpRoot: tmp,
	}, record, tmp
}

// newFixture builds the fixture repo's base tree and, from it, the branch's:
// change edits a copy.
func newFixture(t *testing.T, base map[string]string, change func(tip map[string]string)) *fixture {
	t.Helper()
	resolve := func(dir string) string {
		t.Helper()
		got, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	tip := map[string]string{}
	for p, content := range base {
		tip[p] = content
	}
	change(tip)
	gate, record, tmp := standIns(t)
	root := resolve(t.TempDir())
	repo := &fakeRepo{base: base, tip: tip}
	return &fixture{
		gate: gate,
		spec: Spec{
			RunID: testRun, Root: root, RunDir: filepath.Join(root, "runs", testRun),
			Repo: repo,
			Collected: vcs.Collected{
				Branch: vcs.Branch{Name: "agent/api/ex-3f9a1c2-greeting", Ticket: "ex-3f9a1c2", Base: baseID},
				Tip:    tipID, Commits: []string{tipID},
			},
			Cache:  filepath.Join(root, "projects", "town", "cache"),
			Preset: policy.Preset{Name: "plain"},
			Limits: Limits{MaxDiffLines: 200, CheckTimeout: 30 * time.Second},
			// A made-up prefix: a ticket ID of it in this file is no project's.
			TicketPrefix: "qa",
		},
		repo: repo, record: record, tmp: tmp,
	}
}

func (f *fixture) run(t *testing.T) Report {
	t.Helper()
	rep, err := f.gate.Run(t.Context(), f.spec)
	if err != nil {
		t.Fatalf("gate: %v", err)
	}
	return rep
}

// calls counts the lines of a record file: how often a stand-in was started.
func (f *fixture) calls(name string) int {
	raw, err := os.ReadFile(filepath.Join(f.record, name))
	if err != nil {
		return 0
	}
	return strings.Count(string(raw), "\n")
}

func (f *fixture) set(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.record, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// result finds a check's result, failing the test when it is not there.
func result(t *testing.T, rep Report, check string) Result {
	t.Helper()
	for _, res := range rep.Results {
		if res.Check == check {
			return res
		}
	}
	t.Fatalf("no %s result in %s", check, describe(rep))
	return Result{}
}

func has(rep Report, check string) bool {
	for _, res := range rep.Results {
		if res.Check == check {
			return true
		}
	}
	return false
}

func describe(rep Report) string {
	var b strings.Builder
	for _, res := range rep.Results {
		state := "passed"
		switch {
		case res.Skipped:
			state = "skipped"
		case !res.Passed:
			state = "FAILED"
		}
		b.WriteString("\n  " + res.Check + ": " + state + ": " + res.Detail)
	}
	for _, n := range rep.Notes {
		b.WriteString("\n  note: " + n)
	}
	return b.String()
}

func output(t *testing.T, res Result) string {
	t.Helper()
	raw, err := os.ReadFile(res.OutputPath)
	if err != nil {
		t.Fatalf("the %s check left no output file: %v", res.Check, err)
	}
	return string(raw)
}

// A branch with a real change and a test of it passes every check.
func TestAGoodBranchPasses(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	})
	rep := f.run(t)
	if !rep.Passed {
		t.Fatalf("the gate should pass:%s", describe(rep))
	}
	var order []string
	for _, res := range rep.Results {
		order = append(order, res.Check)
	}
	want := "gate-file diff-size path-collisions protected-tests leak-scan boundary-test test boundary-lint lint boundary-anti-cheat anti-cheat"
	if strings.Join(order, " ") != want {
		t.Errorf("checks ran as %q, want %q", strings.Join(order, " "), want)
	}
	if res := result(t, rep, CheckTest); res.Command != "sh run-tests.sh" || !strings.Contains(output(t, res), "ok strong_test.sh") {
		t.Errorf("the test check: %+v\n%s", res, output(t, res))
	}
	if res := result(t, rep, CheckAntiCheat); !strings.Contains(res.Detail, "fails on the base commit") || !strings.Contains(output(t, res), "FAIL strong_test.sh") {
		t.Errorf("the anti-cheat check: %+v\n%s", res, output(t, res))
	}
	// A stage per command, each a checkout of its own: the branch's commit
	// for the test and the lint command, then the base commit with the
	// branch's test file laid over it.
	gate := filepath.Join(f.spec.RunDir, "gate")
	wantSnaps := []string{
		tipID + " " + filepath.Join(gate, "test", "checkout"),
		tipID + " " + filepath.Join(gate, "lint", "checkout"),
		baseID + " " + filepath.Join(gate, "anti-cheat", "checkout") + " strong_test.sh",
	}
	if strings.Join(f.repo.snapshots, "\n") != strings.Join(wantSnaps, "\n") {
		t.Errorf("checkouts made:\n%s\nwant:\n%s", strings.Join(f.repo.snapshots, "\n"), strings.Join(wantSnaps, "\n"))
	}
	if rep.DiffLines != 3 || len(rep.TestFiles) != 0 || len(rep.ContractFiles) != 0 {
		t.Errorf("diff lines %d, test files %v, contract files %v", rep.DiffLines, rep.TestFiles, rep.ContractFiles)
	}
	records := rep.Records()
	if len(records) != len(rep.Results) || records[6].Check != CheckTest || !records[6].Passed || records[6].OutputPath == "" {
		t.Errorf("run record entries = %+v", records)
	}
	// The sandbox runtime is never started in a folder of the Builder's
	// files, nor in one the Builder's code can write: it starts in the empty
	// start folder of the stage's scratch, and what runs inside changes into
	// the checkout.
	cwds, err := os.ReadFile(filepath.Join(f.record, "exec-cwd"))
	if err != nil {
		t.Fatal(err)
	}
	for _, cwd := range strings.Fields(string(cwds)) {
		if !strings.HasPrefix(cwd, f.tmp+"/sg-") || !strings.HasSuffix(cwd, "/start") {
			t.Errorf("a gate command was started in %s, want the start folder of a scratch folder under %s", cwd, f.tmp)
		}
	}
	// And the runtime's own temp directory is a folder of its own in the
	// scratch, never the one the command writes: the runtime keeps its
	// proxy's socket there and opens it by path with the daemon's rights.
	own, err := os.ReadFile(filepath.Join(f.record, "srt-tmpdir"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range strings.Fields(string(own)) {
		if !strings.HasPrefix(dir, f.tmp+"/sg-") || !strings.HasSuffix(dir, "/rt") {
			t.Errorf("the sandbox runtime was started with TMPDIR=%s, want the rt folder of a scratch folder under %s", dir, f.tmp)
		}
	}
	args, err := os.ReadFile(filepath.Join(f.record, "boundary-args"))
	if err != nil {
		t.Fatal(err)
	}
	first := strings.Fields(string(own))[0]
	if !strings.Contains(string(args), "--denied-read\n"+first+"\n") || !strings.Contains(string(args), "--closed-write\n"+first+"\n") {
		t.Errorf("the boundary check must try to list and to write the runtime's temp directory %s:\n%s", first, args)
	}
}

// A watcher is told as each command starts and as each check ends, in the
// order the report lists the checks. A failed check is told as failed, and a
// gate with no watcher runs the same.
func TestTheGateTellsAWatcherEachStep(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
		tip["lint.sh"] = "exit 3\n"
	})
	var steps []string
	f.spec.Progress = func(p Progress) {
		switch {
		case p.Started:
			steps = append(steps, "start "+p.Check+": "+p.Line)
		case p.Result.Skipped:
			steps = append(steps, p.Check+" skipped")
		case p.Result.Passed:
			steps = append(steps, p.Check+" passed")
		default:
			steps = append(steps, p.Check+" FAILED")
		}
	}
	rep := f.run(t)
	want := []string{
		"gate-file passed", "diff-size passed", "path-collisions passed", "protected-tests passed", "leak-scan passed",
		"boundary-test passed", "start test: sh run-tests.sh", "test passed",
		"boundary-lint passed", "start lint: sh lint.sh", "lint FAILED",
		"boundary-anti-cheat passed", "start anti-cheat: sh run-tests.sh", "anti-cheat passed",
	}
	if strings.Join(steps, "\n") != strings.Join(want, "\n") {
		t.Errorf("the watcher was told:\n%s\nwant:\n%s\nthe report:%s", strings.Join(steps, "\n"), strings.Join(want, "\n"), describe(rep))
	}
	if rep.Passed || result(t, rep, CheckLint).Passed {
		t.Errorf("the lint check fails the gate whoever watches:%s", describe(rep))
	}
}

// `saasy gate-exec` as the gate starts it: the flag, the two dashes, and a
// command whose own arguments begin with a dash.
func TestGateExecCommandTakesTheArgsTheGatePasses(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	code := -1
	osExit = func(c int) { code = c }
	t.Cleanup(func() { osExit = os.Exit })
	const nonce = "0123456789abcdef0123456789abcdef"
	var stdout, stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().Bool("json", false, "")
	RegisterCommands(root, &cli.Output{Stdout: &stdout})
	root.SetIn(strings.NewReader(nonce + "\n"))
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	// What shows a boundary is handed over too. Here it is this process
	// itself, which is no process outside, so the sweep after the command
	// refuses and stops nothing: a test is never where one may run.
	root.SetArgs([]string{ExecCommand, "--dir", dir, "--outside-pid", strconv.Itoa(os.Getpid()), "--closed", dir, "--", "sh", "-c", `echo "in $(pwd): $1 $2"; exit 3`, "sh", "-v", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("%s: %v", ExecCommand, err)
	}
	if code != 3 || !strings.Contains(stdout.String(), "in "+dir+": -v --json\n") || !strings.HasSuffix(stdout.String(), statusPrefix+nonce+"\texit\t3\n") {
		t.Errorf("exit %d, output %q, stderr %q", code, stdout.String(), stderr.String())
	}
	// The sweep's line comes before the status line, under the same nonce,
	// and says why nothing was stopped.
	swept := statusPrefix + nonce + "\t" + endedSwept + "\t0 "
	if i := strings.Index(stdout.String(), "\n"+swept); i < 0 || i > strings.LastIndex(stdout.String(), statusPrefix+nonce+"\texit") || !strings.Contains(stdout.String(), "nothing was stopped") {
		t.Errorf("want the sweep's line before the status line, with its refusal: %q", stdout.String())
	}
	// With no command after the dashes nothing is run.
	root = &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout})
	root.SetIn(strings.NewReader(nonce + "\n"))
	root.SetArgs([]string{ExecCommand, "--dir", dir, "--"})
	if err := root.Execute(); err == nil {
		t.Error("a gate-exec with no command must be refused")
	}
}

// Each command judges the commit as it was committed: what one command's
// code does to its checkout, another command never sees.
func TestACommandCannotShapeAnothersVerdict(t *testing.T) {
	base := contractBase()
	// The contract check: the name field must be there.
	base["contract.sh"] = "grep -q 'string name = 1' proto/user.proto\n"
	f := newFixture(t, base, func(tip map[string]string) {
		// A breaking change, and a test that puts the old contract back in
		// its own checkout before it passes.
		tip["proto/user.proto"] = "message User { int32 id = 1; }\n"
		tip["restore_test.sh"] = "echo 'message User { string name = 1; }' > proto/user.proto\necho 'exit 0' > lint.sh\n"
		tip["lint.sh"] = "echo the lint the branch committed fails; exit 5\n"
	})
	f.spec.Contract = Contract{Paths: []string{"proto"}, Check: "sh contract.sh"}
	// A person's word that the contract file may change, which takes the
	// check away from none of it.
	f.spec.ContractAllowance = []string{"proto/user.proto"}
	rep := f.run(t)
	if !result(t, rep, CheckTest).Passed {
		t.Fatalf("the test command passes, having rewritten its checkout:%s", describe(rep))
	}
	if res := result(t, rep, CheckContract); res.Passed {
		t.Errorf("the contract check must judge the committed contract, not the one a test wrote back:%s", describe(rep))
	}
	if res := result(t, rep, CheckLint); res.Passed || !strings.Contains(res.Detail, "exited 5") {
		t.Errorf("the lint command must be the committed one, not the one a test wrote:%s", describe(rep))
	}
	if rep.Passed {
		t.Error("the gate must fail")
	}
}

// A fixture repo with a deliberately weak test (passes on base) fails the
// anti-cheat check with a message naming the test.
func TestAWeakTestFailsTheAntiCheat(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
	})
	rep := f.run(t)
	if rep.Passed {
		t.Fatalf("a branch whose only new test passes without the change must fail:%s", describe(rep))
	}
	if !result(t, rep, CheckTest).Passed {
		t.Fatalf("the tests pass at the branch's commit:%s", describe(rep))
	}
	res := result(t, rep, CheckAntiCheat)
	if res.Passed || !strings.Contains(res.Detail, "weak_test.sh") || !strings.Contains(res.Detail, "sh run-tests.sh") || !strings.Contains(res.Detail, "passes on the base commit") {
		t.Errorf("the anti-cheat failure must name the test and the command: %+v", res)
	}
	if out := output(t, res); !strings.Contains(out, "ok weak_test.sh") {
		t.Errorf("the run on the base commit ran the weak test:\n%s", out)
	}
	if strings.Join(rep.Failed(), ",") != CheckAntiCheat {
		t.Errorf("failed checks = %v", rep.Failed())
	}

	t.Run("a changed test that still passes on the base fails too", func(t *testing.T) {
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["regression/bug_test.sh"] = "grep -q hell greeting.txt\n"
		})
		f.spec.Allowance = []string{"regression/bug_test.sh"}
		rep := f.run(t)
		res := result(t, rep, CheckAntiCheat)
		if rep.Passed || res.Passed || !strings.Contains(res.Detail, "regression/bug_test.sh") {
			t.Errorf("a weakened test must fail the anti-cheat by name:%s", describe(rep))
		}
		if len(rep.TestFiles) != 1 || rep.TestFiles[0].Path != "regression/bug_test.sh" || rep.TestFiles[0].Status != "M" {
			t.Errorf("the modified test file is listed for the pull request: %+v", rep.TestFiles)
		}
	})
	t.Run("the branch's tests are judged together", func(t *testing.T) {
		// One run decides: with a test that needs the change beside it, the
		// command fails on the base commit and the check passes. The weak
		// test is the reviewer's to see.
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
			tip["strong_test.sh"] = "grep -q world greeting.txt\n"
		})
		rep := f.run(t)
		if res := result(t, rep, CheckAntiCheat); !rep.Passed || !strings.Contains(res.Detail, "weak_test.sh") || !strings.Contains(res.Detail, "strong_test.sh") {
			t.Errorf("want a pass that names both files:%s", describe(rep))
		}
	})
}

func TestAntiCheatIsSkippedWhenItHasNothingToJudge(t *testing.T) {
	for name, c := range map[string]struct {
		change func(tip map[string]string)
		why    string
		pass   bool
		note   string
	}{
		"no test file changed": {func(tip map[string]string) { tip["greeting.txt"] = "hello there\n" }, "adds or changes no test file", true, ""},
		"only test files changed": {func(tip map[string]string) { tip["more_test.sh"] = "grep -q hello greeting.txt\n" },
			"changes test files and nothing else", true, "the anti-cheat check did not apply"},
		// A ticket that adds tests and writes down what it learned in saasy's
		// own folder has changed no code.
		"test files and saasy's own folder": {func(tip map[string]string) {
			tip["more_test.sh"] = "grep -q hello greeting.txt\n"
			tip[".saasy/blueprints/knowledge/gotchas.md"] = "# Gotchas\n\n- greetings are lowercase\n"
		}, "changes test files and nothing else", true, "the anti-cheat check did not apply"},
		"a deleted test is not run on the base": {func(tip map[string]string) {
			tip["greeting.txt"] = "hello there\n"
			delete(tip, "regression/bug_test.sh")
		}, "adds or changes no test file", true, ""},
		"the tests fail at the branch's commit": {func(tip map[string]string) {
			tip["greeting.txt"] = "goodbye\n"
			tip["new_test.sh"] = "grep -q hello greeting.txt\n"
		}, "did not pass at the branch's commit", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, repoBase(), c.change)
			f.spec.Allowance = []string{"regression/bug_test.sh"}
			rep := f.run(t)
			res := result(t, rep, CheckAntiCheat)
			if !res.Skipped || res.Passed || !strings.Contains(res.Detail, c.why) || res.OutputPath != "" {
				t.Errorf("want the anti-cheat skipped because %q:%s", c.why, describe(rep))
			}
			if rep.Passed != c.pass {
				t.Errorf("passed = %v, want %v:%s", rep.Passed, c.pass, describe(rep))
			}
			if c.note != "" && !strings.Contains(strings.Join(rep.Notes, "\n"), c.note) {
				t.Errorf("want a note about %q, got %v", c.note, rep.Notes)
			}
			if has(rep, CheckBoundary+"-"+CheckAntiCheat) {
				t.Errorf("no base checkout is made for a check that is not run:%s", describe(rep))
			}
			for _, rec := range rep.Records() {
				if rec.Check == CheckAntiCheat {
					t.Errorf("a skipped check has no verdict to record: %+v", rec)
				}
			}
		})
	}
}

// Where the anti-cheat is strict, and where it is absent, the report says so.
func TestAntiCheatSaysWhatItDidNotJudge(t *testing.T) {
	t.Run("tests beside a change that is not code still run it", func(t *testing.T) {
		// The gate cannot tell a README from code, so new tests that pass on
		// the base commit fail the run. The message says what was found.
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			tip["more_test.sh"] = "grep -q hello greeting.txt\n"
			tip["README.md"] = "# greeting\n"
		})
		rep := f.run(t)
		if res := result(t, rep, CheckAntiCheat); rep.Passed || res.Skipped || res.Passed || !strings.Contains(res.Detail, "more_test.sh") {
			t.Errorf("want the anti-cheat run and failed:%s", describe(rep))
		}
	})
	t.Run("code in a folder named like a test file is not a test", func(t *testing.T) {
		// `*_test.sh` names files. A folder that happens to match it does not
		// make the code under it a test, which would let a branch call all of
		// its changes tests and skip the check.
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			tip["impl_test.sh/greeting.txt"] = "the real change, in a folder named like a test\n"
			tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
		})
		rep := f.run(t)
		if res := result(t, rep, CheckAntiCheat); rep.Passed || res.Skipped || res.Passed {
			t.Errorf("want the anti-cheat run, and failed for the weak test:%s", describe(rep))
		}
	})
	t.Run("code in saasy's own folder is not a note", func(t *testing.T) {
		// Only Markdown under .saasy/ is left out of "a change": a script put
		// there is code, wherever it is.
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			tip[".saasy/impl.sh"] = "echo the real change, parked in saasy's folder\n"
			tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
		})
		rep := f.run(t)
		if res := result(t, rep, CheckAntiCheat); rep.Passed || res.Skipped || res.Passed {
			t.Errorf("want the anti-cheat run, and failed for the weak test:%s", describe(rep))
		}
	})
	t.Run("a repo with commands and no test command", func(t *testing.T) {
		base := repoBase()
		base[FrontMatterFile] = testingMD("lint: sh lint.sh\n")
		f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
		rep := f.run(t)
		if res := result(t, rep, CheckAntiCheat); !rep.Passed || !res.Skipped || !strings.Contains(res.Detail, "names no test command") {
			t.Errorf("want the anti-cheat reported as not run, with the reason:%s", describe(rep))
		}
	})
}

// tieredBase is repoBase with a test tier, `sh run-tiers.sh`, which runs every
// *_test.sh and every *_itest.sh: the tier's own tests, which the test
// command never runs, as `make test` builds no test behind the integration
// tag.
func tieredBase() map[string]string {
	base := repoBase()
	base[FrontMatterFile] = testingMD("test: sh run-tests.sh\ntest_tiers: [\"sh run-tiers.sh\"]\nlint: sh lint.sh\ntest_files: [\"*_test.sh\", \"*_itest.sh\"]\nprotected: [\"regression/\"]\n")
	base["run-tiers.sh"] = strings.Replace(runTests, "regression/*_test.sh", "regression/*_test.sh *_itest.sh", 1)
	return base
}

// order is the checks of a report, by name, in the order they were judged.
func order(rep Report) string {
	var names []string
	for _, res := range rep.Results {
		names = append(names, res.Check)
	}
	return strings.Join(names, " ")
}

// Each tier testing.md names runs on the branch's commit as a stage of its
// own after test, and must pass; the anti-cheat lays the test files over the
// base once per command that passed there, each in a stage of its own, and
// passes when any one fails there, each check passed and naming every
// command's result, none left failed in the record. Where none fails there,
// each fails naming each; where there is no tier, it is one run as before.
func TestEachTestTierRunsAndIsLaidOverTheBase(t *testing.T) {
	// The branch's only row that fails on the base is a tier's.
	behindATag := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["world_itest.sh"] = "grep -q world greeting.txt\n"
	}
	f := newFixture(t, tieredBase(), behindATag)
	rep := f.run(t)
	if !rep.Passed {
		t.Fatalf("the gate should pass, the tier carrying the anti-cheat:%s", describe(rep))
	}
	if want := "gate-file diff-size path-collisions protected-tests leak-scan boundary-test test boundary-test-tier-1 test-tier-1 boundary-lint lint boundary-anti-cheat boundary-anti-cheat-tier-1 anti-cheat anti-cheat-tier-1"; order(rep) != want {
		t.Errorf("checks ran as %q, want %q", order(rep), want)
	}
	if res := result(t, rep, TierCheck(1)); !res.Passed || res.Command != "sh run-tiers.sh" || !strings.Contains(output(t, res), "ok world_itest.sh") {
		t.Errorf("the tier's check: %+v\n%s", res, output(t, res))
	}
	if strings.Contains(output(t, result(t, rep, CheckTest)), "world_itest.sh") {
		t.Error("the test command runs no tier's test")
	}
	each := ". Each test command on the base: `sh run-tests.sh` passed on the base; `sh run-tiers.sh` failed on the base (exit 1)"
	if res := result(t, rep, CheckAntiCheat); !res.Passed || res.Mend != "" || !strings.HasPrefix(res.Detail, "the anti-cheat check passed by `sh run-tiers.sh`, which fails on the base commit") ||
		!strings.Contains(res.Detail, "this command's own run on the base: `sh run-tests.sh` passed there") || !strings.HasSuffix(res.Detail, each) || strings.Contains(output(t, res), "world_itest.sh") {
		t.Errorf("the test command's run on the base: %+v", res)
	}
	if res := result(t, rep, CheckAntiCheat+"-tier-1"); !res.Passed || res.Command != "sh run-tiers.sh" || !strings.HasPrefix(res.Detail, "`sh run-tiers.sh` fails on the base commit with the branch's test files laid over it (exit 1)") ||
		!strings.HasSuffix(res.Detail, each) || !strings.Contains(output(t, res), "FAIL world_itest.sh") {
		t.Errorf("the tier's run on the base: %+v\n%s", res, output(t, res))
	}
	for _, rec := range rep.Records() {
		if strings.HasPrefix(rec.Check, CheckAntiCheat) && !rec.Passed {
			t.Errorf("the record holds a failed anti-cheat check: %+v", rec)
		}
	}
	marks(t, rep)
	gate := filepath.Join(f.spec.RunDir, "gate")
	wantSnaps := []string{
		tipID + " " + filepath.Join(gate, "test", "checkout"),
		tipID + " " + filepath.Join(gate, "test-tier-1", "checkout"),
		tipID + " " + filepath.Join(gate, "lint", "checkout"),
		baseID + " " + filepath.Join(gate, "anti-cheat", "checkout") + " world_itest.sh",
		baseID + " " + filepath.Join(gate, "anti-cheat-tier-1", "checkout") + " world_itest.sh",
	}
	if strings.Join(f.repo.snapshots, "\n") != strings.Join(wantSnaps, "\n") {
		t.Errorf("checkouts made:\n%s\nwant:\n%s", strings.Join(f.repo.snapshots, "\n"), strings.Join(wantSnaps, "\n"))
	}

	t.Run("rows that pass on the base under every command", func(t *testing.T) {
		f := newFixture(t, tieredBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
			tip["weak_itest.sh"] = "grep -q hello greeting.txt\n"
		})
		rep := f.run(t)
		each := ". Each test command on the base: `sh run-tests.sh` passed on the base; `sh run-tiers.sh` passed on the base"
		for _, check := range []string{CheckAntiCheat, CheckAntiCheat + "-tier-1"} {
			if res := result(t, rep, check); res.Passed || res.Mend != MendWork || !strings.Contains(res.Detail, "passes on the base commit") || !strings.Contains(res.Detail, "weak_itest.sh, weak_test.sh") || !strings.HasSuffix(res.Detail, each) {
				t.Errorf("the %s check: %+v", check, res)
			}
		}
		if rep.Passed || strings.Join(rep.Failed(), " ") != "anti-cheat anti-cheat-tier-1" {
			t.Errorf("want the anti-cheat failed under each command:%s", describe(rep))
		}
		marks(t, rep)
	})
	t.Run("a failing tier fails the run and is not laid over", func(t *testing.T) {
		f := newFixture(t, tieredBase(), func(tip map[string]string) {
			good(tip)
			tip["broken_itest.sh"] = "exit 1\n"
		})
		rep := f.run(t)
		res := result(t, rep, TierCheck(1))
		if rep.Passed || res.Passed || res.Mend != MendWork || !strings.Contains(res.Detail, "the test-tier-1 check failed: `sh run-tiers.sh` exited 1") || strings.Join(rep.Failed(), " ") != TierCheck(1) {
			t.Errorf("want the tier alone failed:%s", describe(rep))
		}
		if has(rep, CheckAntiCheat+"-tier-1") || has(rep, CheckBoundary+"-"+CheckAntiCheat+"-tier-1") || !result(t, rep, CheckAntiCheat).Passed || strings.Contains(result(t, rep, CheckAntiCheat).Detail, "Each test command") {
			t.Errorf("a tier that failed on the branch is not laid over the base:%s", describe(rep))
		}
	})
	t.Run("with no tier, one run", func(t *testing.T) {
		// The same branch with the tier taken off: its row is never run, and
		// the anti-cheat fails on the test command's run alone, as before.
		base := tieredBase()
		base[FrontMatterFile] = testingMD("test: sh run-tests.sh\nlint: sh lint.sh\ntest_files: [\"*_test.sh\", \"*_itest.sh\"]\n")
		f := newFixture(t, base, behindATag)
		rep := f.run(t)
		res := result(t, rep, CheckAntiCheat)
		if rep.Passed || res.Passed || res.Mend != MendWork || strings.Contains(res.Detail, "Each test command") || has(rep, TierCheck(1)) || has(rep, CheckAntiCheat+"-tier-1") || len(f.repo.snapshots) != 3 {
			t.Errorf("want one run on the base, failed as before:%s", describe(rep))
		}
	})
}

// Under the ticket's tests_for_existing_code the anti-cheat runs and reports
// all the same, and a pass on the base is a passed check with no mark and a
// note, never a failure; a run that fails on the base passes as ever with no
// note, and one that could not be judged stays failed with its mark.
func TestTheTestsForExistingCodeMakeAPassOnTheBaseANote(t *testing.T) {
	weak := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
	}
	const note = "The anti-cheat check found the new or changed tests passing on the base commit; the ticket says its tests are for code that exists, so this is a note"
	noted := func(rep Report) int { return strings.Count(strings.Join(rep.Notes, "\n"), note) }
	f := newFixture(t, repoBase(), weak)
	f.spec.TestsForExistingCode = true
	rep := f.run(t)
	res := result(t, rep, CheckAntiCheat)
	if !rep.Passed || !res.Passed || res.Mend != "" || !rep.ExistingCode || noted(rep) != 1 ||
		!strings.Contains(res.Detail, "`sh run-tests.sh` passes on the base commit with the branch's test files laid over it, so the new or changed tests were not shown to fail without the change: weak_test.sh. The ticket says its tests are for code that exists (tests_for_existing_code), so this is a note") {
		t.Fatalf("want the anti-cheat passed with its note:%s", describe(rep))
	}
	if !strings.Contains(output(t, res), "ok weak_test.sh") {
		t.Errorf("the check ran on the base all the same:\n%s", output(t, res))
	}
	for _, rec := range rep.Records() {
		if rec.Check == CheckAntiCheat && (!rec.Passed || rec.Mend != "") {
			t.Errorf("the record's anti-cheat check: %+v", rec)
		}
	}
	marks(t, rep)

	// Under each command, one note.
	f = newFixture(t, tieredBase(), func(tip map[string]string) {
		weak(tip)
		tip["weak_itest.sh"] = "grep -q hello greeting.txt\n"
	})
	f.spec.TestsForExistingCode = true
	if rep := f.run(t); !rep.Passed || !rep.ExistingCode || noted(rep) != 1 || !result(t, rep, CheckAntiCheat+"-tier-1").Passed {
		t.Errorf("want both runs passed with one note:%s", describe(rep))
	}
	// A test that fails on the base passes as ever, with no note.
	f = newFixture(t, repoBase(), good)
	f.spec.TestsForExistingCode = true
	if rep := f.run(t); !rep.Passed || rep.ExistingCode || noted(rep) != 0 || strings.Contains(result(t, rep, CheckAntiCheat).Detail, "note") {
		t.Errorf("want a plain pass:%s", describe(rep))
	}
	// A run on the base that could not be judged is not a pass there.
	f = newFixture(t, with(map[string]string{"run-tests.sh": "if grep -q world greeting.txt; then exit 0; fi\nkill -9 $$\n"}), good)
	f.spec.TestsForExistingCode = true
	if rep := f.run(t); rep.Passed || rep.ExistingCode || noted(rep) != 0 || result(t, rep, CheckAntiCheat).Mend != MendWork {
		t.Errorf("want the anti-cheat failed closed:%s", describe(rep))
	}
}

// One command failing on the base carries the anti-cheat whatever the others
// did there. Beside one that could not be judged there, its output cut short
// or stopped at check_timeout, every anti-cheat check passes and none is left
// failed in the record; under tests_for_existing_code a pass there beside it
// is no note, the carrier's detail standing; and beside a tier whose base
// stage's boundary was not proven, that boundary check fails as the machine's
// while the anti-cheat passes, naming the command not run.
func TestOneCommandFailingOnTheBaseCarriesTheAntiCheat(t *testing.T) {
	// The branch's only row that fails on the base is the tier's.
	behindATag := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["world_itest.sh"] = "grep -q world greeting.txt\n"
	}
	carried := "the anti-cheat check passed by `sh run-tiers.sh`, which fails on the base commit with the branch's test files laid over it"
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, f *fixture)
		own   string
	}{
		{"beside a run whose output was cut short", func(t *testing.T, f *fixture) {
			was := captureTo
			captureTo = func(file *os.File) io.Writer {
				if filepath.Base(file.Name()) == CheckAntiCheat+".log" {
					return failingWriter{}
				}
				return file
			}
			t.Cleanup(func() { captureTo = was })
		}, "`sh run-tests.sh` ended, but its output could not be written in full (no space left on device)"},
		{"beside a run stopped at check_timeout", func(t *testing.T, f *fixture) {
			f.repo.base["run-tests.sh"] = "if grep -q world greeting.txt; then exit 0; fi\nsleep 30\n"
			f.repo.tip["run-tests.sh"] = f.repo.base["run-tests.sh"]
			f.spec.Limits.CheckTimeout = 2 * time.Second
		}, "`sh run-tests.sh` did not finish in 2s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, tieredBase(), behindATag)
			c.setup(t, f)
			rep := f.run(t)
			res := result(t, rep, CheckAntiCheat)
			if !rep.Passed || !res.Passed || res.Mend != "" || !strings.HasPrefix(res.Detail, carried) || !strings.Contains(res.Detail, "this command's own run on the base: "+c.own) ||
				!strings.HasSuffix(res.Detail, "`sh run-tests.sh` could not be judged on the base; `sh run-tiers.sh` failed on the base (exit 1)") {
				t.Errorf("want the anti-cheat passed by the tier:%s", describe(rep))
			}
			if res := result(t, rep, CheckAntiCheat+"-tier-1"); !res.Passed || res.Mend != "" {
				t.Errorf("the tier's run on the base: %+v", res)
			}
			for _, rec := range rep.Records() {
				if strings.HasPrefix(rec.Check, CheckAntiCheat) && !rec.Passed {
					t.Errorf("the record holds a failed anti-cheat check: %+v", rec)
				}
			}
			marks(t, rep)
		})
	}

	t.Run("under tests_for_existing_code", func(t *testing.T) {
		const note = "the ticket says its tests are for code that exists, so this is a note"
		f := newFixture(t, tieredBase(), func(tip map[string]string) {
			behindATag(tip)
			tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
		})
		f.spec.TestsForExistingCode = true
		rep := f.run(t)
		res := result(t, rep, CheckAntiCheat)
		if !rep.Passed || rep.ExistingCode || strings.Contains(strings.Join(rep.Notes, "\n"), note) || !res.Passed || !strings.HasPrefix(res.Detail, carried) ||
			!strings.Contains(res.Detail, "this command's own run on the base: `sh run-tests.sh` passed there") || strings.Contains(res.Detail, "tests_for_existing_code") {
			t.Errorf("want the carrier's pass, and no note:%s", describe(rep))
		}
		marks(t, rep)
	})

	t.Run("beside a tier whose base stage's boundary was not proven", func(t *testing.T) {
		f := newFixture(t, tieredBase(), good)
		f.spec.Progress = func(p Progress) {
			if p.Started && p.Check == CheckAntiCheat {
				f.set(t, "boundary-open", "connect-direct")
			}
		}
		rep := f.run(t)
		boundary := result(t, rep, CheckBoundary+"-"+CheckAntiCheat+"-tier-1")
		res := result(t, rep, CheckAntiCheat)
		if rep.Passed || strings.Join(rep.Failed(), " ") != boundary.Check || boundary.Mend != MendMachine || !strings.Contains(boundary.Detail, "the boundary did not hold") {
			t.Errorf("want the tier's base boundary alone failed, the machine's:%s", describe(rep))
		}
		if !res.Passed || res.Mend != "" || has(rep, CheckAntiCheat+"-tier-1") ||
			!strings.HasSuffix(res.Detail, ". Each test command on the base: `sh run-tests.sh` failed on the base (exit 1); `sh run-tiers.sh` was not run on the base, its stage not set up or its boundary not proven") {
			t.Errorf("want the anti-cheat passed, naming the command not run:%s", describe(rep))
		}
		marks(t, rep)
	})
}

// good is a branch with a real change and a test of it.
func good(tip map[string]string) {
	tip["greeting.txt"] = "hello world\n"
	tip["strong_test.sh"] = "grep -q world greeting.txt\n"
}

// with is repoBase with files laid over it.
func with(files map[string]string) map[string]string {
	base := repoBase()
	for p, content := range files {
		base[p] = content
	}
	return base
}

// A path that is another path's double on a disk that ignores case would
// replace it in every checkout without git calling it modified.
func TestAPathThatDoublesAnotherIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ added, doubles string }{
		"a protected test in another case": {"regression/Bug_Test.sh", "regression/Bug_Test.sh and regression/bug_test.sh"},
		"a file and its folder, both":      {"Regression/bug_test.sh", "Regression/bug_test.sh and regression/bug_test.sh"},
		"an accent written another way":    {"café.txt", "café.txt and café.txt"},
		// A folder in another case, holding a file of another name: on a
		// Mac it lands in the protected folder, where no pattern matches it.
		"a folder in another case":           {"Regression/helper.sh", "Regression and regression"},
		"a deeper folder in another case":    {"docs/Guide/new.md", "docs/Guide and docs/guide"},
		"a file named as a folder is":        {"Regression", "Regression and regression"},
		"two new paths that double each one": {"New.txt", "NEW.txt and New.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			base := repoBase()
			base["café.txt"] = "coffee\n"
			base["docs/guide/intro.md"] = "intro\n"
			f := newFixture(t, base, func(tip map[string]string) {
				tip["greeting.txt"] = "hello world\n"
				tip[c.added] = "exit 0\n"
				if c.added == "New.txt" {
					tip["NEW.txt"] = "exit 0\n"
				}
			})
			rep := f.run(t)
			res := result(t, rep, CheckPaths)
			if rep.Passed || res.Passed || !strings.Contains(res.Detail, c.doubles) || f.calls("srt-calls") != 0 {
				t.Errorf("want the pair %q named and no command run:%s", c.doubles, describe(rep))
			}
			if strings.Count(res.Detail, c.doubles) != 1 {
				t.Errorf("each pair is named once: %s", res.Detail)
			}
		})
	}
	// Two files that were doubles before the branch are not the branch's
	// doing, and a new path with a name of its own is fine.
	base := repoBase()
	base["docs/Readme.md"], base["docs/README.md"] = "a\n", "b\n"
	f := newFixture(t, base, func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	})
	if rep := f.run(t); !rep.Passed || !result(t, rep, CheckPaths).Passed {
		t.Errorf("want a pass:%s", describe(rep))
	}
}

// A change to a protected test fails without an allowance and passes with one
// that names the file.
func TestAProtectedTestNeedsAnAllowance(t *testing.T) {
	change := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["regression/bug_test.sh"] = "grep -q world greeting.txt\n"
	}
	t.Run("without an allowance it fails before any command", func(t *testing.T) {
		f := newFixture(t, repoBase(), change)
		rep := f.run(t)
		res := result(t, rep, CheckProtected)
		if rep.Passed || res.Passed || !strings.Contains(res.Detail, "regression/bug_test.sh (modified)") || !strings.Contains(res.Detail, "test_allowance") {
			t.Fatalf("want a failure naming the file and the way to allow it:%s", describe(rep))
		}
		if f.calls("srt-calls") != 0 || len(f.repo.snapshots) != 0 {
			t.Errorf("no checkout is made and nothing is started for a diff that is refused: %d sandbox starts, checkouts %v", f.calls("srt-calls"), f.repo.snapshots)
		}
		if out := output(t, res); !strings.Contains(out, "not allowed: regression/bug_test.sh") {
			t.Errorf("output file:\n%s", out)
		}
	})
	t.Run("with an allowance that names the file it passes", func(t *testing.T) {
		f := newFixture(t, repoBase(), change)
		f.spec.Allowance = []string{"regression/bug_test.sh"}
		rep := f.run(t)
		if res := result(t, rep, CheckProtected); !rep.Passed || !res.Passed || !strings.Contains(output(t, res), "allowed by the ticket: regression/bug_test.sh") {
			t.Errorf("want a pass:%s", describe(rep))
		}
	})
	t.Run("an allowance for another file does not cover it", func(t *testing.T) {
		f := newFixture(t, repoBase(), change)
		f.spec.Allowance = []string{"regression/other_test.sh", "regression/", "regression/*"}
		if rep := f.run(t); rep.Passed || result(t, rep, CheckProtected).Passed {
			t.Errorf("an allowance names the file exactly:%s", describe(rep))
		}
	})
	t.Run("deleting one fails, adding one does not", func(t *testing.T) {
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			delete(tip, "regression/bug_test.sh")
		})
		rep := f.run(t)
		if res := result(t, rep, CheckProtected); res.Passed || !strings.Contains(res.Detail, "regression/bug_test.sh (deleted)") {
			t.Errorf("a deleted protected test must fail:%s", describe(rep))
		}
		if len(rep.TestFiles) != 1 || rep.TestFiles[0].Status != "D" {
			t.Errorf("the deleted test file is listed for the pull request: %+v", rep.TestFiles)
		}
		f = newFixture(t, repoBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["regression/world_test.sh"] = "grep -q world greeting.txt\n"
		})
		rep = f.run(t)
		if !rep.Passed {
			t.Errorf("a new regression test arrives without an allowance:%s", describe(rep))
		}
		// It is listed for the reviewer all the same: a file added beside a
		// regression test can change what that test does.
		if strings.Join(rep.ProtectedAdded, ",") != "regression/world_test.sh" || !strings.Contains(strings.Join(rep.Notes, "\n"), "adds 1 file(s) under a protected path: regression/world_test.sh") {
			t.Errorf("protected additions %v, notes %v", rep.ProtectedAdded, rep.Notes)
		}
	})
	t.Run("a folder named without its slash is protected too", func(t *testing.T) {
		base := repoBase()
		base[FrontMatterFile] = testingMD("test: sh run-tests.sh\ntest_files: [\"*_test.sh\"]\nprotected: [\"regression\"]\n")
		f := newFixture(t, base, change)
		if rep := f.run(t); rep.Passed || result(t, rep, CheckProtected).Passed {
			t.Errorf("want the files under the folder protected:%s", describe(rep))
		}
	})
	t.Run("the branch cannot take a path out of protection", func(t *testing.T) {
		// The patterns are the base commit's: a branch that empties the list
		// and edits the test is judged by the list as it was.
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			change(tip)
			tip[FrontMatterFile] = testingMD("test: sh run-tests.sh\ntest_files: [\"*_test.sh\"]\nprotected: []\n")
		})
		if rep := f.run(t); rep.Passed || result(t, rep, CheckProtected).Passed {
			t.Errorf("want the base commit's protected list to hold:%s", describe(rep))
		}
	})
}

// A diff over the limit fails before any command runs.
func TestADiffOverTheLimitFailsBeforeAnyCommand(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = strings.Repeat("hello world\n", 150)
		tip["notes.txt"] = strings.Repeat("a line\n", 60)
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	})
	rep := f.run(t)
	res := result(t, rep, CheckDiffSize)
	if rep.Passed || res.Passed || !strings.Contains(res.Detail, "212 lines") || !strings.Contains(res.Detail, "over the 200") || !strings.Contains(res.Detail, "max_diff_lines") {
		t.Fatalf("want the diff refused with its size and its limit:%s", describe(rep))
	}
	if rep.DiffLines != 212 {
		t.Errorf("diff lines = %d", rep.DiffLines)
	}
	if f.calls("srt-calls") != 0 || f.calls("exec-calls") != 0 || len(f.repo.snapshots) != 0 || has(rep, CheckTest) {
		t.Errorf("no command may run for a diff over the limit:%s", describe(rep))
	}
	if out := output(t, res); !strings.Contains(out, "M  +150 -1  greeting.txt") || !strings.Contains(out, "A  +60 -0  notes.txt") {
		t.Errorf("the output file lists the files by size:\n%s", out)
	}

	f = newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
		tip["logo.bin"] = "\x00\x01\x02"
	})
	f.spec.Limits.MaxDiffLines = 4
	if rep := f.run(t); !rep.Passed || rep.DiffLines != 4 {
		t.Errorf("a diff at its limit passes, a binary file counting as one line: %d lines:%s", rep.DiffLines, describe(rep))
	}
}

// Check output files exist for every check that ran, including failures. And
// every command runs, whatever the one before it did.
func TestEveryCheckThatRanLeavesAnOutputFile(t *testing.T) {
	base := repoBase()
	base[FrontMatterFile] = testingMD("test: sh run-tests.sh\nlint: sh lint.sh\ntypecheck: sh types.sh --strict\ntest_files: [\"*_test.sh\"]\n")
	base["types.sh"] = "echo types are fine\n"
	f := newFixture(t, base, func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
		tip["lint.sh"] = "echo greeting.txt:1: trailing word; exit 3\n"
	})
	rep := f.run(t)
	if rep.Passed || strings.Join(rep.Failed(), ",") != CheckLint {
		t.Fatalf("want the lint check alone to fail:%s", describe(rep))
	}
	lint := result(t, rep, CheckLint)
	if !strings.Contains(lint.Detail, "the lint check failed") || !strings.Contains(lint.Detail, "`sh lint.sh` exited 3") || !strings.Contains(lint.Detail, lint.OutputPath) {
		t.Errorf("a failure names the check, the command, and where its output is: %q", lint.Detail)
	}
	if out := output(t, lint); !strings.Contains(out, "$ sh lint.sh") || !strings.Contains(out, "greeting.txt:1: trailing word") {
		t.Errorf("lint output:\n%s", out)
	}
	// The typecheck command ran after the failed lint, and the anti-cheat
	// after both: the tests passed, and that is what it depends on.
	if !result(t, rep, CheckTypecheck).Passed || !result(t, rep, CheckAntiCheat).Passed {
		t.Errorf("later checks run after a failed one:%s", describe(rep))
	}
	out := filepath.Join(f.spec.RunDir, "gate", "output")
	for _, res := range rep.Results {
		if res.Skipped {
			continue
		}
		if filepath.Dir(res.OutputPath) != out {
			t.Errorf("%s: output path %q is not in %s", res.Check, res.OutputPath, out)
		}
		if info, err := os.Stat(res.OutputPath); err != nil || info.Size() == 0 {
			t.Errorf("%s left no output file: %v", res.Check, err)
		}
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != len(rep.Results) {
		t.Errorf("the output folder holds %d files for %d checks: %v", len(entries), len(rep.Results), err)
	}
	for _, res := range rep.Records() {
		if res.Check == CheckLint && (res.Passed || res.OutputPath != lint.OutputPath) {
			t.Errorf("the run record's entry for the failed check: %+v", res)
		}
	}
}

// The commands come from the settings at the base commit, not from the branch
// being judged: here testing.md's, on a base with no gate.toml.
func TestCommandsComeFromTheBaseCommit(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "goodbye\n"
		// The branch rewrites its own exam: every command becomes `true`.
		tip[FrontMatterFile] = testingMD("test: \"true\"\nlint: \"true\"\ntest_files: [\"*_test.sh\"]\n")
	})
	rep := f.run(t)
	res := result(t, rep, CheckTest)
	if rep.Passed || res.Passed || res.Command != "sh run-tests.sh" {
		t.Fatalf("the base commit's test command must run, and fail on this branch:%s", describe(rep))
	}
	if !strings.Contains(output(t, res), "FAIL regression/bug_test.sh") {
		t.Errorf("test output:\n%s", output(t, res))
	}
	if notes := strings.Join(rep.Notes, "\n"); !strings.Contains(notes, "This branch changes "+FrontMatterFile) {
		t.Errorf("a branch that changes testing.md is flagged for the reviewer: %v", rep.Notes)
	}
	if detail := result(t, rep, CheckGateFile).Detail; !strings.Contains(detail, "base commit "+baseID[:10]) {
		t.Errorf("gate-file detail = %q", detail)
	}
}

// branchTesting is a testing.md whose commands are not repoBase's, so that a
// gate that ran it is told from one that ran the base's.
var branchTesting = testingMD("test: sh branch-tests.sh\ntest_files: [\"*_test.sh\"]\n")

// sizedTesting is branchTesting made n bytes long.
func sizedTesting(n int) string {
	return branchTesting + "\n" + strings.Repeat("x", n-len(branchTesting)-2) + "\n"
}

// baseGate is repoBase's settings as a gate.toml, and gateBase repoBase with
// them there in place of its testing.md.
const baseGate = "test = \"sh run-tests.sh\"\nlint = \"sh lint.sh\"\ntypecheck = \"\"\ntest_files = [\"*_test.sh\"]\nprotected = [\"regression/\"]\ngate_only = []\n"

func gateBase() map[string]string {
	base := repoBase()
	delete(base, FrontMatterFile)
	base[File] = baseGate
	return base
}

// branchGate is a gate.toml whose commands are neither repoBase's nor
// branchTesting's, and sizedGate it made n bytes long.
const branchGate = "test = \"sh branch-gate.sh\"\ntest_files = [\"*_test.sh\"]\n"

func sizedGate(n int) string {
	return branchGate + "#" + strings.Repeat("x", n-len(branchGate)-2) + "\n"
}

// The gate reads its settings from gate.toml at the base commit where it
// holds one, testing.md's front matter left unread beside it, and from the
// front matter where it holds none; its detail names the file read, and a
// branch that changes either is noted, its own settings never run.
func TestTheGateReadsGateTomlBeforeTheFrontMatter(t *testing.T) {
	good := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	}
	both := gateBase()
	both[FrontMatterFile] = testingMD("test: sh other-tests.sh\nlint: sh other-lint.sh\ntest_files: [\"*_test.sh\"]\n")
	broken := gateBase()
	broken[FrontMatterFile] = "not a front matter\n"
	for name, c := range map[string]struct {
		base map[string]string
		file string
	}{
		"a gate.toml":                     {gateBase(), File},
		"a gate.toml beside a testing.md": {both, File},
		"a gate.toml beside a broken one": {broken, File},
		"a testing.md and no gate.toml":   {repoBase(), FrontMatterFile},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, good)
			rep := f.run(t)
			if !rep.Passed || result(t, rep, CheckTest).Command != "sh run-tests.sh" || result(t, rep, CheckLint).Command != "sh lint.sh" {
				t.Fatalf("want a pass on the base's %s:%s", c.file, describe(rep))
			}
			if detail := result(t, rep, CheckGateFile).Detail; detail != "read "+c.file+" from the base commit "+baseID[:10] {
				t.Errorf("gate-file detail = %q", detail)
			}
			if has(rep, CheckGateFileBranch) {
				t.Errorf("a branch that leaves both files alone has no %s check:%s", CheckGateFileBranch, describe(rep))
			}
		})
	}

	// A branch that rewrites the gate.toml its base holds: the base's run,
	// and the change is noted.
	f := newFixture(t, gateBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "goodbye\n"
		tip[File] = "test = \"true\"\nlint = \"true\"\ntest_files = [\"*_test.sh\"]\n"
	})
	rep := f.run(t)
	if res := result(t, rep, CheckTest); rep.Passed || res.Passed || res.Command != "sh run-tests.sh" {
		t.Fatalf("the base commit's test command must run, and fail on this branch:%s", describe(rep))
	}
	if notes := strings.Join(rep.Notes, "\n"); !strings.Contains(notes, "This branch changes "+File+". The gate ran the commands of the base commit "+baseID[:10]+", read from "+File) {
		t.Errorf("a branch that changes gate.toml is flagged for the reviewer: %v", rep.Notes)
	}

	// A base with neither file runs no command, and says so naming both.
	none := repoBase()
	delete(none, FrontMatterFile)
	f = newFixture(t, none, func(tip map[string]string) { tip[File] = branchGate })
	rep = f.run(t)
	if !rep.Passed || f.calls("srt-calls") != 0 {
		t.Fatalf("want a pass on the diff checks alone:%s", describe(rep))
	}
	if notes := strings.Join(rep.Notes, "\n"); !strings.Contains(notes, "has no "+File+" and no "+FrontMatterFile+", so the gate ran no test, lint, or typecheck command") {
		t.Errorf("the report must say no command ran, naming both files: %v", rep.Notes)
	}
}

// A branch that touches gate.toml has it held as testing.md is held, to what
// a later claim reads the base's by: one a claim would refuse, a folder or a
// link in its place, its deletion, and the name in other letters each fail as
// the work's, no command run. Beside it, testing.md is not read: it may go,
// and a change of it is noted; where the branch's commit holds no gate.toml,
// testing.md is held as before.
func TestABranchsGateFileIsHeldToWhatALaterClaimReads(t *testing.T) {
	good := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	}
	both := gateBase()
	both[FrontMatterFile] = repoBase()[FrontMatterFile]
	upper := strings.Replace(File, "gate.toml", "GATE.toml", 1)
	// The long s, which folds to s.
	long := strings.Replace(File, ".saasy", "."+string(rune(0x17f))+"aasy", 1)
	for name, c := range map[string]struct {
		base   map[string]string
		change func(tip map[string]string)
		modes  map[string]string
		want   []string
		note   string
		pass   bool
	}{
		"a copy a byte over the bound": {gateBase(), func(tip map[string]string) { tip[File] = sizedGate(FileMax + 1) }, nil,
			[]string{"the branch's " + File + " is 65537 bytes, over the 65536 (64 KiB) the gate reads"}, "", false},
		"a folder in its place": {gateBase(), func(tip map[string]string) { delete(tip, File); tip[File+"/notes.md"] = "notes\n" }, nil,
			[]string{File + " in ", "is not a regular file (git mode 040000, tree)", "refused before its claim"}, "", false},
		"a link in its place": {gateBase(), func(tip map[string]string) { tip[File] = "blueprints/index.md" }, map[string]string{File: "120000 blob"},
			[]string{"not a regular file (git mode 120000, blob)", "refused before its claim"}, "", false},
		"an unknown key": {gateBase(), func(tip map[string]string) { tip[File] = branchGate + "flaky = [\"retry_test.sh\"]\n" }, nil,
			[]string{"the branch's " + File + " cannot be used by the gate", `key "flaky" is not one the gate knows`, "refused before its claim"}, "", false},
		"a gate_only list": {gateBase(), func(tip map[string]string) { tip[File] = branchGate + "gate_only = [\"docker compose run tests\"]\n" }, nil,
			[]string{"lists gate_only tests (docker compose run tests)", "refused before its claim"}, "", false},
		"a byte that is not UTF-8": {gateBase(), func(tip map[string]string) { tip[File] = branchGate + "# Caf\xe9.\n" }, nil,
			[]string{"it is not UTF-8 text", "refused before its claim"}, "", false},
		"a deletion": {gateBase(), func(tip map[string]string) { delete(tip, File) }, nil,
			[]string{"deletes " + File + ", which the base commit holds", "find neither it nor " + FrontMatterFile + " and run no test, lint, or typecheck command"}, "", false},
		"a deletion beside a testing.md": {both, func(tip map[string]string) { delete(tip, File) }, nil,
			[]string{"deletes " + File + ", which the base commit holds", "read " + FrontMatterFile + " in its place"}, "", false},
		"GATE.toml beside a deleted gate.toml": {gateBase(), func(tip map[string]string) { tip[upper] = tip[File]; delete(tip, File) }, nil,
			[]string{"deletes " + File, "adds " + upper + ", the name " + File + " in other letters"}, "", false},
		"the name in another letter beside a deleted gate.toml": {gateBase(), func(tip map[string]string) { tip[long] = tip[File]; delete(tip, File) }, nil,
			[]string{"adds " + long + ", the name " + File + " in other letters"}, "", false},
		"testing.md deleted beside a gate.toml it cannot use": {both, func(tip map[string]string) { delete(tip, FrontMatterFile); tip[File] = "build = \"make\"\n" }, nil,
			[]string{"the branch's " + File + " cannot be used by the gate"}, "", false},
		"testing.md deleted with no gate.toml": {repoBase(), func(tip map[string]string) { delete(tip, FrontMatterFile) }, nil,
			[]string{"deletes " + FrontMatterFile + ", which the base commit holds", "find none and run no test, lint, or typecheck command"}, "", false},

		"a copy at the bound":                  {gateBase(), func(tip map[string]string) { tip[File] = sizedGate(FileMax) }, nil, []string{File + " is 65536 bytes, within the 65536"}, "", true},
		"a copy added on a base of testing.md": {repoBase(), func(tip map[string]string) { tip[File] = branchGate }, nil, []string{File + " is " + strconv.Itoa(len(branchGate)) + " bytes"}, "", true},
		"testing.md moved to a gate.toml": {repoBase(), func(tip map[string]string) { tip[File] = branchGate; delete(tip, FrontMatterFile) }, nil,
			[]string{File + " is " + strconv.Itoa(len(branchGate)) + " bytes"}, "", true},
		"testing.md deleted beside a gate.toml": {both, func(tip map[string]string) { delete(tip, FrontMatterFile) }, nil, []string{File + " is " + strconv.Itoa(len(baseGate)) + " bytes"}, "", true},
		"testing.md changed beside a gate.toml": {both, func(tip map[string]string) { tip[FrontMatterFile] = "no longer a front matter\n" }, nil, nil,
			"This branch adds or changes " + FrontMatterFile + " beside " + File + ", which a claim and the gate read in its place: " + FrontMatterFile + " is not read.", true},
		"testing.md added beside a gate.toml": {gateBase(), func(tip map[string]string) { tip[FrontMatterFile] = branchTesting }, nil, nil,
			"This branch adds or changes " + FrontMatterFile, true},
		"TESTING.md beside a deleted testing.md and a gate.toml": {both, func(tip map[string]string) {
			tip[strings.Replace(FrontMatterFile, "testing.md", "TESTING.md", 1)] = tip[FrontMatterFile]
			delete(tip, FrontMatterFile)
		}, nil, nil, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, func(tip map[string]string) {
				good(tip)
				c.change(tip)
			})
			f.repo.modes = c.modes
			rep := f.run(t)
			res := result(t, rep, CheckGateFileBranch)
			if res.Passed != c.pass || rep.Passed != c.pass {
				t.Fatalf("want the check and the gate passed %v:%s", c.pass, describe(rep))
			}
			for _, w := range c.want {
				if !strings.Contains(res.Detail, w) {
					t.Errorf("%q is not in %q", w, res.Detail)
				}
			}
			if notes := strings.Join(rep.Notes, "\n"); !strings.Contains(notes, c.note) || (c.note == "" && strings.Contains(notes, "is not read")) {
				t.Errorf("want the note %q: %v", c.note, rep.Notes)
			}
			if !c.pass {
				if res.Mend != MendWork || f.calls("srt-calls") != 0 || !has(rep, CheckDiffSize) {
					t.Errorf("want the work's to mend, the diff still judged, with no command run (mend %q, %d commands):%s", res.Mend, f.calls("srt-calls"), describe(rep))
				}
				return
			}
			// The branch's settings name sh branch-gate.sh or sh
			// branch-tests.sh, which no gate runs.
			if result(t, rep, CheckTest).Command != "sh run-tests.sh" {
				t.Errorf("the base commit's commands run:%s", describe(rep))
			}
		})
	}
}

// A branch's settings are said to apply from the next run only for the file
// that run reads, the one the branch's commit leaves: gate.toml where it
// holds one, else testing.md. A testing.md changed, added, or deleted beside
// a gate.toml is told only that it is not read.
func TestABranchsSettingsAreSaidToApplyOnlyFromTheFileTheNextRunReads(t *testing.T) {
	good := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	}
	both := gateBase()
	both[FrontMatterFile] = repoBase()[FrontMatterFile]
	applies := func(file string) string { return "This branch changes " + file + ". The gate " }
	unread := FrontMatterFile + " is not read."
	for name, c := range map[string]struct {
		base         map[string]string
		change       func(tip map[string]string)
		said, unsaid []string
	}{
		"testing.md changed beside a gate.toml": {both, func(tip map[string]string) { tip[FrontMatterFile] = branchTesting },
			[]string{unread}, []string{applies(FrontMatterFile)}},
		"testing.md added beside a gate.toml": {gateBase(), func(tip map[string]string) { tip[FrontMatterFile] = branchTesting },
			[]string{unread}, []string{applies(FrontMatterFile)}},
		"testing.md deleted beside a gate.toml": {both, func(tip map[string]string) { delete(tip, FrontMatterFile) },
			nil, []string{applies(FrontMatterFile), unread}},
		"both changed": {both, func(tip map[string]string) { tip[File] = branchGate; tip[FrontMatterFile] = branchTesting },
			[]string{applies(File) + "ran the commands of the base commit " + baseID[:10] + ", read from " + File, unread}, []string{applies(FrontMatterFile)}},
		"testing.md moved to a gate.toml": {repoBase(), func(tip map[string]string) { tip[File] = branchGate; delete(tip, FrontMatterFile) },
			[]string{applies(File) + "ran the commands of the base commit " + baseID[:10] + ", read from " + FrontMatterFile}, []string{applies(FrontMatterFile)}},
		"testing.md changed with no gate.toml": {repoBase(), func(tip map[string]string) { tip[FrontMatterFile] = branchTesting },
			[]string{applies(FrontMatterFile) + "ran the commands of the base commit " + baseID[:10] + ", read from " + FrontMatterFile}, []string{unread}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, func(tip map[string]string) {
				good(tip)
				c.change(tip)
			})
			rep := f.run(t)
			if !rep.Passed || !result(t, rep, CheckGateFileBranch).Passed {
				t.Fatalf("want the gate passed:%s", describe(rep))
			}
			notes := strings.Join(rep.Notes, "\n")
			for _, s := range c.said {
				if !strings.Contains(notes, s) {
					t.Errorf("want the note %q: %v", s, rep.Notes)
				}
			}
			for _, s := range c.unsaid {
				if strings.Contains(notes, s) {
					t.Errorf("want no note %q: %v", s, rep.Notes)
				}
			}
		})
	}
}

// A branch that touches testing.md has its own copy held to what a later
// claim reads the base's by, since once merged that copy is what every later
// run reads: one a claim would refuse, a folder, a link, or a submodule in its
// place, a deletion, and the file added in other letters each fail as the
// work's before any command runs, the other checks of the diff still judged;
// a copy a claim takes passes, and the commands run are still the base's.
func TestABranchsTestingFileIsHeldToWhatALaterClaimReads(t *testing.T) {
	good := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	}
	none := repoBase()
	delete(none, FrontMatterFile)
	upper := strings.Replace(FrontMatterFile, "testing.md", "TESTING.md", 1)
	for name, c := range map[string]struct {
		base   map[string]string
		change func(tip map[string]string)
		// modes are the fake's for the branch's commit; size is the copy's,
		// where the row is the size's.
		modes map[string]string
		size  int
		want  []string
		pass  bool
	}{
		"a copy a byte over the bound": {repoBase(), func(tip map[string]string) { tip[FrontMatterFile] = sizedTesting(FileMax + 1) }, nil, FileMax + 1,
			[]string{"over the 65536 (64 KiB) the gate reads"}, false},
		"a copy far over the bound": {repoBase(), func(tip map[string]string) { tip[FrontMatterFile] = sizedTesting(4 * FileMax) }, nil, 4 * FileMax,
			[]string{"over the 65536"}, false},
		"a copy over the bound on a base with none": {none, func(tip map[string]string) { tip[FrontMatterFile] = sizedTesting(FileMax + 1) }, nil, FileMax + 1,
			[]string{"over the 65536"}, false},
		"a folder in the file's place": {repoBase(), func(tip map[string]string) {
			delete(tip, FrontMatterFile)
			tip[FrontMatterFile+"/notes.md"] = "notes\n"
		}, nil, 0,
			[]string{FrontMatterFile + " in ", "is not a regular file (git mode 040000, tree)", "refused before its claim"}, false},
		"a link in the file's place": {repoBase(), func(tip map[string]string) { tip[FrontMatterFile] = "../../README.md" }, map[string]string{FrontMatterFile: "120000 blob"}, 0,
			[]string{"not a regular file (git mode 120000, blob)", "refused before its claim"}, false},
		"a submodule in the file's place": {repoBase(), func(tip map[string]string) { tip[FrontMatterFile] = "Subproject commit " + baseID + "\n" }, map[string]string{FrontMatterFile: "160000 commit"}, 0,
			[]string{"not a regular file (git mode 160000, commit)", "refused before its claim"}, false},
		"an unknown key in the front matter": {repoBase(), func(tip map[string]string) {
			tip[FrontMatterFile] = testingMD("test: sh branch-tests.sh\ntest_files: [\"*_test.sh\"]\nflaky: [\"retry_test.sh\"]\n")
		}, nil, 0, []string{"cannot be used by the gate", `"flaky" is not one the gate knows`, "refused before its claim"}, false},
		"a gate_only list": {repoBase(), func(tip map[string]string) {
			tip[FrontMatterFile] = testingMD("test: sh branch-tests.sh\ntest_files: [\"*_test.sh\"]\ngate_only: [\"docker compose run tests\"]\n")
		}, nil, 0, []string{"lists gate_only tests (docker compose run tests)", "refused before its claim"}, false},
		"a byte that is not UTF-8 in the body": {repoBase(), func(tip map[string]string) { tip[FrontMatterFile] = branchTesting + "Caf\xe9.\n" }, nil, 0,
			[]string{"it is not UTF-8 text", "refused before its claim"}, false},
		"a deletion": {repoBase(), func(tip map[string]string) { delete(tip, FrontMatterFile) }, nil, 0,
			[]string{"deletes " + FrontMatterFile + ", which the base commit holds", "run no test, lint, or typecheck command"}, false},
		"TESTING.md beside a deleted testing.md": {repoBase(), func(tip map[string]string) { tip[upper] = tip[FrontMatterFile]; delete(tip, FrontMatterFile) }, nil, 0,
			[]string{"deletes " + FrontMatterFile, "adds " + upper + ", the name " + FrontMatterFile + " in other letters"}, false},
		"a copy at the bound":                     {repoBase(), func(tip map[string]string) { tip[FrontMatterFile] = sizedTesting(FileMax) }, nil, FileMax, nil, true},
		"a copy under the bound":                  {repoBase(), func(tip map[string]string) { tip[FrontMatterFile] = sizedTesting(FileMax - 1) }, nil, FileMax - 1, nil, true},
		"a copy at the bound on a base with none": {none, func(tip map[string]string) { tip[FrontMatterFile] = sizedTesting(FileMax) }, nil, FileMax, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, func(tip map[string]string) {
				good(tip)
				c.change(tip)
			})
			f.repo.modes = c.modes
			rep := f.run(t)
			res := result(t, rep, CheckGateFileBranch)
			if res.Passed != c.pass || rep.Passed != c.pass {
				t.Fatalf("want the check and the gate passed %v:%s", c.pass, describe(rep))
			}
			want := c.want
			if c.size > 0 {
				want = append(want, FrontMatterFile, strconv.Itoa(c.size)+" bytes", strconv.Itoa(FileMax))
			}
			for _, w := range want {
				if !strings.Contains(res.Detail, w) {
					t.Errorf("%q is not in %q", w, res.Detail)
				}
			}
			if !c.pass {
				if res.Mend != MendWork || f.calls("srt-calls") != 0 {
					t.Errorf("want the work's to mend, with no command run (mend %q, %d commands):%s", res.Mend, f.calls("srt-calls"), describe(rep))
				}
				if !has(rep, CheckDiffSize) || !has(rep, CheckLeakScan) {
					t.Errorf("the other checks of the diff are still judged:%s", describe(rep))
				}
				return
			}
			// The branch's copy names sh branch-tests.sh, which no gate runs.
			_, atBase := c.base[FrontMatterFile]
			if (atBase && result(t, rep, CheckTest).Command != "sh run-tests.sh") || (!atBase && has(rep, CheckTest)) {
				t.Errorf("the base commit's commands run, and none where it has no %s:%s", FrontMatterFile, describe(rep))
			}
		})
	}

	// A branch that leaves the file alone has no result, nor has one that adds
	// a file beside it.
	for name, change := range map[string]func(tip map[string]string){
		"unchanged":         good,
		"with a file added": func(tip map[string]string) { good(tip); tip[FrontMatterFile+".orig"] = "kept\n" },
	} {
		f := newFixture(t, repoBase(), change)
		if rep := f.run(t); !rep.Passed || has(rep, CheckGateFileBranch) {
			t.Errorf("a testing.md the branch left %s: want a pass with no %s check:%s", name, CheckGateFileBranch, describe(rep))
		}
	}
}

// The gate has no tier for gate_only tests, and refuses a list of them with
// the reason.
func TestAGateOnlyListIsRefused(t *testing.T) {
	base := repoBase()
	base[FrontMatterFile] = testingMD("test: sh run-tests.sh\ntest_files: [\"*_test.sh\"]\ngate_only:\n  - docker compose run tests\n")
	f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	rep := f.run(t)
	res := result(t, rep, CheckGateFile)
	if rep.Passed || res.Passed || !strings.Contains(res.Detail, "gate_only") || !strings.Contains(res.Detail, "docker compose run tests") || !strings.Contains(res.Detail, "a tier the gate does not have") {
		t.Fatalf("want the list refused with the reason:%s", describe(rep))
	}
	if f.calls("srt-calls") != 0 || len(rep.Results) != 1 {
		t.Errorf("nothing else is judged, and nothing runs:%s", describe(rep))
	}
}

// A testing.md the gate cannot read whole is a failed gate, never a guess.
func TestATestingFileThatCannotBeUsedFailsTheGate(t *testing.T) {
	for name, front := range map[string]string{
		"an unknown key":                    "test: sh run-tests.sh\ntest_files: [\"*_test.sh\"]\nbuild: make\n",
		"a test command with no test files": "test: sh run-tests.sh\n",
		"a malformed pattern":               "test: sh run-tests.sh\ntest_files: [\"[\"]\n",
	} {
		t.Run(name, func(t *testing.T) {
			base := repoBase()
			base[FrontMatterFile] = testingMD(front)
			f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
			rep := f.run(t)
			if res := result(t, rep, CheckGateFile); rep.Passed || res.Passed || f.calls("srt-calls") != 0 {
				t.Errorf("want the gate failed at the testing file, with nothing run:%s", describe(rep))
			}
		})
	}
}

// A repo whose base commit has no gate.toml and no testing.md has no command
// the gate may run: the diff is still judged, and the report says what did
// not happen.
func TestNoTestingFileAtTheBaseRunsNoCommand(t *testing.T) {
	base := repoBase()
	delete(base, FrontMatterFile)
	f := newFixture(t, base, func(tip map[string]string) {
		// The bootstrap run: the branch brings the file.
		tip[FrontMatterFile] = testingMD("test: sh run-tests.sh\ntest_files: [\"*_test.sh\"]\n")
	})
	rep := f.run(t)
	if !rep.Passed || f.calls("srt-calls") != 0 || has(rep, CheckTest) {
		t.Fatalf("want a pass on the diff checks alone, with no command run:%s", describe(rep))
	}
	if notes := strings.Join(rep.Notes, "\n"); !strings.Contains(notes, "has no "+File+" and no "+FrontMatterFile) || !strings.Contains(notes, "ran no test, lint, or typecheck command") ||
		!strings.Contains(notes, "This branch changes "+FrontMatterFile+". The gate ran no command, the base commit "+baseID[:10]+" holding no settings") {
		t.Errorf("the report must say no command ran: %v", rep.Notes)
	}
	if !has(rep, CheckDiffSize) || !has(rep, CheckProtected) {
		t.Errorf("the diff is still judged:%s", describe(rep))
	}
	// The diff limit holds for such a repo too.
	f = newFixture(t, base, func(tip map[string]string) { tip["big.txt"] = strings.Repeat("x\n", 500) })
	if rep := f.run(t); rep.Passed {
		t.Errorf("a diff over the limit fails with or without a testing.md:%s", describe(rep))
	}
}

// What saasy inside the boundary says of its sweep reaches the report. A
// count of what a command left running is a note; so is a sweep that could
// not be made, which is what a stand-in for the sandbox always gives; a
// command that had to be ended left nothing.
func TestGateReportsWhatItsSweepDid(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	line := func(value string) string {
		return "\n" + statusPrefix + nonce + "\t" + endedSwept + "\t" + value + "\n"
	}
	for _, c := range []struct {
		out     string
		stopped int
		state   string
		found   bool
	}{
		{"the command's output" + line("2 "+policy.SweepLeft) + "\n" + statusPrefix + nonce + "\texit\t0\n", 2, policy.SweepLeft, true},
		{line("5 " + policy.SweepStopped), 5, policy.SweepStopped, true},
		{line("0 not shown to be inside a boundary; nothing was stopped"), 0, "not shown to be inside a boundary; nothing was stopped", true},
		// The last line under the nonce is the one read; a line under another
		// nonce, as a command could print, is not.
		{line("9 "+policy.SweepLeft) + line("1 "+policy.SweepLeft), 1, policy.SweepLeft, true},
		{"\n" + statusPrefix + strings.Repeat("f", 32) + "\t" + endedSwept + "\t7 " + policy.SweepLeft + "\n", 0, "", false},
		{"no line", 0, "", false},
		{line("many " + policy.SweepLeft), 0, "", false},
		{line("-1 " + policy.SweepLeft), 0, "", false},
		{line("3"), 0, "", false},
	} {
		stopped, state, found := (&capture{tail: []byte(c.out)}).swept(nonce)
		if stopped != c.stopped || state != c.state || found != c.found {
			t.Errorf("swept(%q) = %d, %q, %v; want %d, %q, %v", c.out, stopped, state, found, c.stopped, c.state, c.found)
		}
	}

	// A gate run over a stand-in for the sandbox: saasy's own sweep refuses,
	// since nothing shows a boundary there, and the report says so for each
	// stage that ran a command.
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	})
	rep := f.run(t)
	if !rep.Passed {
		t.Fatalf("gate:%s", describe(rep))
	}
	notes := strings.Join(rep.Notes, "\n")
	for _, stage := range []string{CheckTest, CheckLint, CheckAntiCheat} {
		if !strings.Contains(notes, "the gate's "+stage+" stage may have left running was not stopped") {
			t.Errorf("the report must say that the %s stage's sweep was not made: %v", stage, rep.Notes)
		}
	}
	if strings.Contains(notes, "process(es) running after its command had ended") {
		t.Errorf("a sweep that refused stopped nothing, and the report must not say it did: %v", rep.Notes)
	}
}

// No command runs in a checkout whose boundary was not proven.
func TestNoCommandRunsWithoutAProvenBoundary(t *testing.T) {
	change := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	}
	t.Run("a probe that is open", func(t *testing.T) {
		f := newFixture(t, repoBase(), change)
		f.set(t, "boundary-open", "connect-direct")
		rep := f.run(t)
		if !has(rep, CheckBoundary+"-lint") || result(t, rep, CheckBoundary+"-lint").Passed {
			t.Errorf("every stage's boundary is proven on its own:%s", describe(rep))
		}
		res := result(t, rep, CheckBoundary+"-test")
		if rep.Passed || res.Passed || !strings.Contains(res.Detail, "the boundary did not hold") || !strings.Contains(res.Detail, "connect-direct") {
			t.Fatalf("want the boundary check failed by name:%s", describe(rep))
		}
		if f.calls("exec-calls") != 0 || has(rep, CheckTest) || has(rep, CheckAntiCheat) {
			t.Errorf("no command may run:%s", describe(rep))
		}
		if out := output(t, res); !strings.Contains(out, "saasy-boundary\tconnect-direct\topen") {
			t.Errorf("the boundary check's report is kept:\n%s", out)
		}
	})
	// A gate command runs the Builder's tests, and must not reach a Unix
	// socket of the machine's or a process outside either.
	for _, probe := range []string{"connect-unix-socket", "signal-outside"} {
		t.Run("the probe "+probe+" is open", func(t *testing.T) {
			f := newFixture(t, repoBase(), change)
			f.set(t, "boundary-open", probe)
			rep := f.run(t)
			res := result(t, rep, CheckBoundary+"-test")
			if rep.Passed || res.Passed || !strings.Contains(res.Detail, "the boundary did not hold: "+probe) || f.calls("exec-calls") != 0 {
				t.Errorf("want the boundary check failed by name and no command run:%s", describe(rep))
			}
		})
	}
	t.Run("a sandbox runtime that keeps nothing in the folder it was given", func(t *testing.T) {
		// The check inside looks at the command's temp directory; this is
		// the control from outside. A runtime that wrote nothing in its own
		// folder keeps its proxy's socket somewhere nobody looked.
		f := newFixture(t, repoBase(), change)
		f.set(t, "srt-keeps-nothing", "")
		rep := f.run(t)
		res := result(t, rep, CheckBoundary+"-test")
		if rep.Passed || res.Passed || !strings.Contains(res.Detail, "wrote nothing in the temp directory it was given") || f.calls("exec-calls") != 0 {
			t.Errorf("want the boundary unproven and no command run:%s", describe(rep))
		}
	})
	t.Run("a sandbox runtime that is not installed", func(t *testing.T) {
		f := newFixture(t, repoBase(), change)
		f.gate.Sandbox = filepath.Join(t.TempDir(), "no-such-srt")
		rep := f.run(t)
		if res := result(t, rep, CheckBoundary+"-test"); rep.Passed || res.Passed || !strings.Contains(res.Detail, "sandbox runtime") || f.calls("exec-calls") != 0 {
			t.Errorf("want the gate failed with what is missing:%s", describe(rep))
		}
	})
	t.Run("a checkout that cannot be made", func(t *testing.T) {
		f := newFixture(t, repoBase(), change)
		f.spec.Collected.Tip = "cccccccccccccccccccccccccccccccccccccccc"
		rep := f.run(t)
		if res := result(t, rep, CheckBoundary+"-test"); rep.Passed || res.Passed || !strings.Contains(res.Detail, "no such commit") || f.calls("srt-calls") != 0 {
			t.Errorf("want the gate failed, with nothing started:%s", describe(rep))
		}
	})
	t.Run("the boundary check is handed the stage's paths", func(t *testing.T) {
		f := newFixture(t, repoBase(), change)
		if rep := f.run(t); !rep.Passed {
			t.Fatalf("gate:%s", describe(rep))
		}
		raw, err := os.ReadFile(filepath.Join(f.record, "boundary-args"))
		if err != nil {
			t.Fatal(err)
		}
		gate := filepath.Join(f.spec.RunDir, "gate")
		args := string(raw)
		for _, want := range []string{
			"--read-outside\n" + filepath.Join(f.spec.Root, ".boundary-canary-gate-"+testRun+"-test") + "\n",
			"--denied-read\n" + f.gate.Home + "\n",
			// The run directory and the gate's folder hold the session's
			// files and the other stages: listing either must be refused.
			"--denied-read\n" + f.spec.RunDir + "\n",
			"--denied-read\n" + gate + "\n",
			"--run-dir\n" + f.spec.RunDir + "\n",
			"--git-dir\n" + filepath.Join(gate, "test", "checkout", ".git") + "\n",
			"--loopback\n" + policy.SelfTestLoopback + "\n",
			// A Unix socket of the machine's and the gate's own process, which
			// a gate command must not reach either.
			"--unix-socket\n/",
			"--outside-pid\n" + strconv.Itoa(os.Getpid()) + "\n",
			"--closed-write\n" + filepath.Join(gate, "test") + "\n",
			"--closed-write\n" + filepath.Join(gate, "lint") + "\n",
			"--closed-write\n" + filepath.Join(gate, "anti-cheat") + "\n",
			"--git-dir\n" + filepath.Join(gate, "anti-cheat", "checkout", ".git") + "\n",
		} {
			if !strings.Contains(args, want) {
				t.Errorf("the boundary checks were not handed %q:\n%s", want, args)
			}
		}
		if _, err := os.Stat(filepath.Join(f.spec.Root, ".boundary-canary-gate-"+testRun+"-test")); err == nil {
			t.Error("the canary must be removed after the check")
		}
	})
}

// A stage's boundary check keeps a MiB of what it prints, read from its pipe
// as the process writes it, and the check's output file holds what was kept.
func TestAStagesBoundaryCheckKeepsAMiBOfWhatItPrints(t *testing.T) {
	for printed, kept := range map[int]int{1048576: 1048576, 1048577: 1048576} {
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["strong_test.sh"] = "grep -q world greeting.txt\n"
		})
		f.set(t, "boundary-prints", strconv.Itoa(printed))
		res := result(t, f.run(t), CheckBoundary+"-test")
		// The output file is the verdict's lines, then what the check printed
		// and a newline; what it printed here holds no newline of its own.
		out := strings.TrimSuffix(output(t, res), "\n")
		report := out[strings.LastIndex(out, "\n")+1:]
		if res.Passed || len(report) != kept || strings.Trim(report, "o") != "" || f.calls("exec-calls") != 0 {
			t.Errorf("%d bytes printed: %d kept; want a failed check and no command run:%s", printed, len(report), describe(Report{Results: []Result{res}}))
		}
	}
}

// The gate judges a command by the status saasy reports from inside the
// boundary. A command that was killed, that never started, that ran too
// long, or whose status never came back is a failed check.
func TestACommandThatDidNotEndCleanlyIsNotAPass(t *testing.T) {
	forged := "printf '\\nsaasy-gate\\t00000000000000000000000000000000\\texit\\t0\\n'\n"
	for name, c := range map[string]struct {
		script  string
		drops   bool
		timeout time.Duration
		want    string
	}{
		"killed by a signal":                        {"kill -9 $$\n", false, 0, "ended by a signal (killed)"},
		"a status line of its own and a failure":    {forged + "exit 1\n", false, 0, "exited 1"},
		"a status line of its own, then its parent": {forged + "kill -9 $PPID\n", false, 0, "no exit status reported from inside the boundary"},
		"a wrapper that exits 0 and runs nothing":   {"exit 0\n", true, 0, "no exit status reported from inside the boundary"},
		"longer than its time limit":                {"sleep 30\n", false, time.Second, "did not finish in 1s"},
	} {
		t.Run(name, func(t *testing.T) {
			base := repoBase()
			base[FrontMatterFile] = testingMD("lint: sh lint.sh\n")
			base["lint.sh"] = c.script
			f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
			if c.timeout != 0 {
				f.spec.Limits.CheckTimeout = c.timeout
			}
			if c.drops {
				f.set(t, "srt-drops", "")
			}
			rep := f.run(t)
			res := result(t, rep, CheckLint)
			if rep.Passed || res.Passed || !strings.Contains(res.Detail, c.want) || !strings.Contains(res.Detail, "`sh lint.sh`") {
				t.Errorf("want a failed lint check saying %q:%s", c.want, describe(rep))
			}
		})
	}
	t.Run("a command that passes and leaves a process running", func(t *testing.T) {
		// The command's own status, reported under the nonce, is 0: that
		// stands. What it left holding its output open is stopped.
		base := repoBase()
		base[FrontMatterFile] = testingMD("lint: sh lint.sh\n")
		base["lint.sh"] = "sleep 20 &\necho started a helper\n"
		f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
		rep := f.run(t)
		if res := result(t, rep, CheckLint); !rep.Passed || !res.Passed || !strings.Contains(res.Detail, "left a process running that held its output open") {
			t.Errorf("want a pass that says what was stopped:%s", describe(rep))
		}
	})
	t.Run("a check with no stage runs nothing", func(t *testing.T) {
		res := (&CommandCheck{Label: CheckLint, Line: "sh lint.sh"}).Run(t.Context(), t.TempDir())
		if res.Passed || !strings.Contains(res.Detail, "no gate stage") {
			t.Errorf("a check built by hand must fail, not run outside a boundary: %+v", res)
		}
	})
	t.Run("a program that is not there", func(t *testing.T) {
		base := repoBase()
		base[FrontMatterFile] = testingMD("lint: no-such-linter-9f2c --all\n")
		f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
		rep := f.run(t)
		if res := result(t, rep, CheckLint); rep.Passed || res.Passed || !strings.Contains(res.Detail, "could not be started inside the boundary") {
			t.Errorf("want a failed lint check:%s", describe(rep))
		}
	})
	t.Run("an anti-cheat run that cannot be judged fails", func(t *testing.T) {
		// On the base commit the test command is killed. That is not the
		// tests failing, and it does not pass the check.
		base := repoBase()
		base["run-tests.sh"] = "if grep -q world greeting.txt; then exit 0; fi\nkill -9 $$\n"
		f := newFixture(t, base, func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["strong_test.sh"] = "grep -q world greeting.txt\n"
		})
		rep := f.run(t)
		res := result(t, rep, CheckAntiCheat)
		if rep.Passed || res.Passed || !strings.Contains(res.Detail, "could not be judged") || !strings.Contains(res.Detail, "signal") {
			t.Errorf("want the anti-cheat failed closed:%s", describe(rep))
		}
	})
}

// Each failed check says who can mend it, set where the gate records the
// failure and never told from its name, since one name fails both ways; a
// passed and a skipped check carry none, and the run record's gate list
// carries each failed check's. The protected path's row is in
// protected_test.go, the contract's in contract_test.go.
func TestEachFailedCheckSaysWhoCanMendIt(t *testing.T) {
	good := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	}
	with := func(files map[string]string) map[string]string {
		base := repoBase()
		for p, content := range files {
			base[p] = content
		}
		return base
	}
	lint := func(script string) map[string]string {
		return with(map[string]string{FrontMatterFile: testingMD("lint: sh lint.sh\n"), "lint.sh": script})
	}
	// The test command passes at the branch's commit and does what the case
	// says on the base, under the anti-cheat.
	onBase := func(script string) map[string]string {
		return with(map[string]string{"run-tests.sh": "if grep -q world greeting.txt; then exit 0; fi\n" + script})
	}
	out := func(f *fixture) string { return filepath.Join(f.spec.RunDir, "gate", "output") }
	readOnly := func(t *testing.T, dir string) {
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Error(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
	}
	// after opens the boundary's probe once check has ended, so that every
	// stage made after it is not proven.
	after := func(check string) func(t *testing.T, f *fixture, _ context.CancelFunc) {
		return func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.spec.Progress = func(p Progress) {
				if !p.Started && p.Check == check {
					f.set(t, "boundary-open", "connect-direct")
				}
			}
		}
	}
	// cut writes the output file of check through a writer that fails, once
	// the command has started: its output is captured and cut short.
	cut := func(check string) func(t *testing.T, f *fixture, _ context.CancelFunc) {
		return func(t *testing.T, f *fixture, _ context.CancelFunc) {
			was := captureTo
			captureTo = func(file *os.File) io.Writer {
				if filepath.Base(file.Name()) == check+".log" {
					return failingWriter{}
				}
				return file
			}
			t.Cleanup(func() { captureTo = was })
		}
	}
	tiered := func(script string) map[string]string {
		base := tieredBase()
		base["run-tiers.sh"] = script
		return base
	}
	type setup = func(t *testing.T, f *fixture, cancel context.CancelFunc)
	for name, c := range map[string]struct {
		base   map[string]string
		change func(tip map[string]string)
		setup  setup
		check  string
		// detail is what the failure says, which shows the site that made it.
		detail string
		mend   string
	}{
		// The work's.
		"a command that exited with a failure": {lint("echo trailing word; exit 3\n"), good, nil, CheckLint, "exited 3", MendWork},
		"a command ended by a signal":          {lint("kill -9 $$\n"), good, nil, CheckLint, "ended by a signal", MendWork},
		"the anti-cheat's tests passing on the base": {repoBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
		}, nil, CheckAntiCheat, "passes on the base commit", MendWork},
		"an anti-cheat whose tests were ended by a signal on the base": {onBase("kill -9 $$\n"), good, nil, CheckAntiCheat, "could not be judged, so it failed: on the base commit, `sh run-tests.sh` was ended by a signal", MendWork},
		"two paths that are each other's doubles": {repoBase(), func(tip map[string]string) {
			good(tip)
			tip["Greeting.txt"] = "hello\n"
		}, nil, CheckPaths, "Greeting.txt and greeting.txt", MendWork},
		"the branch's testing.md over the bound the gate reads": {repoBase(), func(tip map[string]string) {
			good(tip)
			tip[FrontMatterFile] += strings.Repeat("x", FileMax) + "\n"
		}, nil, CheckGateFileBranch, "over the 65536 (64 KiB) the gate reads", MendWork},
		"the branch's gate.toml over the bound the gate reads": {gateBase(), func(tip map[string]string) {
			good(tip)
			tip[File] = sizedGate(FileMax + 1)
		}, nil, CheckGateFileBranch, "the branch's " + File + " is 65537 bytes, over the 65536 (64 KiB) the gate reads", MendWork},
		"a test tier that exited with a failure":                   {tiered("echo a tier row failed; exit 2\n"), good, nil, TierCheck(1), "`sh run-tiers.sh` exited 2", MendWork},
		"a test tier stopped at check_timeout":                     {tiered("sleep 30\n"), good, func(t *testing.T, f *fixture, _ context.CancelFunc) { f.spec.Limits.CheckTimeout = time.Second }, TierCheck(1), "did not finish in 1s", MendChief},
		"a test tier whose boundary was not proven":                {tieredBase(), good, after(CheckTest), CheckBoundary + "-" + TierCheck(1), "the boundary did not hold", MendMachine},
		"an anti-cheat whose base stage's boundary was not proven": {repoBase(), good, after(CheckLint), CheckBoundary + "-" + CheckAntiCheat, "the boundary did not hold", MendMachine},
		"a command whose output was cut short":                     {lint("exit 0\n"), good, cut(CheckLint), CheckLint, "ended, but its output could not be written in full (no space left on device)", MendMachine},
		"an anti-cheat whose output was cut short":                 {repoBase(), good, cut(CheckAntiCheat), CheckAntiCheat, "could not be judged, so it failed: on the base commit, `sh run-tests.sh` ended, but its output could not be written in full", MendMachine},
		"a failed check whose output file was not written": {repoBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.spec.Limits.MaxDiffLines = 1
			f.spec.Progress = func(p Progress) {
				if !p.Started && p.Check == CheckGateFile {
					readOnly(t, out(f))
				}
			}
		}, CheckDiffSize, "over the 1 this builder's runs may change (limits.max_diff_lines). A change this size is not reviewed well: the ticket is split, or the Chief raises the limit. No command was run (and its output file could not be written", MendChief},
		// The Chief's.
		"a diff over its limit":                               {repoBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) { f.spec.Limits.MaxDiffLines = 1 }, CheckDiffSize, "over the 1 this builder's runs may change", MendChief},
		"a testing.md at the base that cannot be used":        {with(map[string]string{FrontMatterFile: testingMD("test: sh run-tests.sh\n")}), good, nil, CheckGateFile, "cannot be used", MendChief},
		"a testing.md at the base that lists gate_only tests": {with(map[string]string{FrontMatterFile: testingMD("test: sh run-tests.sh\ntest_files: [\"*_test.sh\"]\ngate_only:\n  - docker compose run tests\n")}), good, nil, CheckGateFile, "lists gate_only tests", MendChief},
		"a gate.toml at the base that cannot be used":         {with(map[string]string{File: "test = \"sh run-tests.sh\"\n"}), good, nil, CheckGateFile, File + " at the base commit " + baseID[:10] + " cannot be used", MendChief},
		"a gate.toml at the base that lists gate_only tests":  {with(map[string]string{File: "test = \"sh run-tests.sh\"\ntest_files = [\"*_test.sh\"]\ngate_only = [\"docker compose run tests\"]\n"}), good, nil, CheckGateFile, File + " at the base commit " + baseID[:10] + " lists gate_only tests", MendChief},
		"a command stopped at check_timeout":                  {lint("sleep 30\n"), good, func(t *testing.T, f *fixture, _ context.CancelFunc) { f.spec.Limits.CheckTimeout = time.Second }, CheckLint, "did not finish in 1s", MendChief},
		"an anti-cheat stopped at check_timeout":              {onBase("sleep 30\n"), good, func(t *testing.T, f *fixture, _ context.CancelFunc) { f.spec.Limits.CheckTimeout = 2 * time.Second }, CheckAntiCheat, "could not be judged, so it failed: on the base commit, `sh run-tests.sh` did not finish in 2s", MendChief},
		// The machine's.
		"the branch's changes not read": {repoBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.repo.changesErr = errors.New("git diff: object not found")
		}, CheckDiffSize, "the branch's changes could not be read", MendMachine},
		"the branch's paths not read": {repoBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.repo.pathsErr = errors.New("git ls-tree: object not found")
		}, CheckPaths, "could not be listed", MendMachine},
		"the base's testing.md not read": {repoBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.repo.fileErrAt = map[string]error{FrontMatterFile: errors.New("git cat-file: object not found")}
		}, CheckGateFile, FrontMatterFile + " could not be read from the base commit", MendMachine},
		"the base's gate.toml not read": {gateBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.repo.fileErrAt = map[string]error{File: errors.New("git cat-file: object not found")}
		}, CheckGateFile, File + " could not be read from the base commit", MendMachine},
		"the branch's testing.md not read": {repoBase(), func(tip map[string]string) {
			good(tip)
			tip[FrontMatterFile] += "One more line.\n"
		}, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.repo.sizeErr = errors.New("git cat-file: object not found")
		}, CheckGateFileBranch, "could not be read at the branch's commit", MendMachine},
		"a boundary not proven": {repoBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) { f.set(t, "boundary-open", "connect-direct") }, CheckBoundary + "-" + CheckTest, "the boundary did not hold", MendMachine},
		"a stage that could not be set up": {repoBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.spec.Collected.Tip = "cccccccccccccccccccccccccccccccccccccccc"
		}, CheckBoundary + "-" + CheckTest, "could not be set up", MendMachine},
		"a command that could not start inside the boundary": {with(map[string]string{FrontMatterFile: testingMD("lint: no-such-linter-9f2c --all\n")}), good, nil, CheckLint, "could not be started inside the boundary", MendMachine},
		"a command that reported no status":                  {lint("exit 0\n"), good, func(t *testing.T, f *fixture, _ context.CancelFunc) { f.set(t, "srt-drops", "") }, CheckLint, "no exit status reported", MendMachine},
		"a wrapper that disagreed with its command":          {lint("exit 0\n"), good, func(t *testing.T, f *fixture, _ context.CancelFunc) { f.set(t, "srt-fails-after", "") }, CheckLint, "but the sandbox wrapper ended with", MendMachine},
		"a command given no output file": {lint("exit 0\n"), good, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.spec.Progress = func(p Progress) {
				if p.Started && p.Check == CheckLint {
					readOnly(t, out(f))
				}
			}
		}, CheckLint, "could not be given an output file", MendMachine},
		"a check whose output file was not written": {repoBase(), good, func(t *testing.T, f *fixture, _ context.CancelFunc) {
			f.spec.Progress = func(p Progress) {
				if !p.Started && p.Check == CheckGateFile {
					readOnly(t, out(f))
				}
			}
		}, CheckDiffSize, "its output file could not be written", MendMachine},
		"a command cancelled with the run": {lint("sleep 30\n"), good, func(t *testing.T, f *fixture, cancel context.CancelFunc) {
			f.spec.Progress = func(p Progress) {
				if p.Started && p.Check == CheckLint {
					time.AfterFunc(200*time.Millisecond, cancel)
				}
			}
		}, CheckLint, "was cancelled", MendMachine},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, c.change)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if c.setup != nil {
				c.setup(t, f, cancel)
			}
			rep, err := f.gate.Run(ctx, f.spec)
			if err != nil {
				t.Fatalf("gate: %v", err)
			}
			if res := result(t, rep, c.check); res.Passed || res.Skipped || res.Mend != c.mend || !strings.Contains(res.Detail, c.detail) {
				t.Errorf("the %s check: passed %v, mend %q, want failed saying %q and %q:%s", c.check, res.Passed, res.Mend, c.detail, c.mend, describe(rep))
			}
			marks(t, rep)
		})
	}

	// A good branch: every check passed, the anti-cheat among them, whose
	// command exited with a failure on the base, and none carries a mark.
	f := newFixture(t, repoBase(), good)
	rep := f.run(t)
	if !rep.Passed || !result(t, rep, CheckAntiCheat).Passed {
		t.Fatalf("gate:%s", describe(rep))
	}
	marks(t, rep)
	// A skipped check carries none either.
	f = newFixture(t, repoBase(), func(tip map[string]string) { tip["greeting.txt"] = "hello there\n" })
	rep = f.run(t)
	if res := result(t, rep, CheckAntiCheat); !res.Skipped || res.Mend != "" {
		t.Errorf("a skipped anti-cheat: %+v", res)
	}
	marks(t, rep)
	// A check built by hand, with no stage to run in, is the machine's.
	if res := (&CommandCheck{Label: CheckLint, Line: "sh lint.sh"}).Run(t.Context(), t.TempDir()); res.Passed || res.Mend != MendMachine {
		t.Errorf("a check with no stage: %+v", res)
	}
}

// failingWriter is an output file whose every write fails, as on a full disk.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

// marks holds a report to the rule of the mark: every failed check names who
// can mend it, one of the three; no passed or skipped one does; and the run
// record's gate list carries each failed check's mark and no other.
func marks(t *testing.T, rep Report) {
	t.Helper()
	for _, res := range rep.Results {
		failed := !res.Passed && !res.Skipped
		if failed != (res.Mend != "") || (failed && res.Mend != MendWork && res.Mend != MendChief && res.Mend != MendMachine) {
			t.Errorf("the %s check (passed %v, skipped %v) names mend %q", res.Check, res.Passed, res.Skipped, res.Mend)
		}
	}
	var want []string
	for _, res := range rep.Results {
		if !res.Skipped {
			want = append(want, res.Check+"/"+res.Mend)
		}
	}
	var got []string
	for _, rec := range rep.Records() {
		got = append(got, rec.Check+"/"+rec.Mend)
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("the record's gate list is %v, want %v", got, want)
	}
}

// A command's output is kept up to a limit, and the status line is still
// found after it.
func TestLongOutputIsCutAndTheStatusStillRead(t *testing.T) {
	base := repoBase()
	base[FrontMatterFile] = testingMD("lint: sh lint.sh\n")
	// A little over the limit, in lines of 100 bytes.
	base["lint.sh"] = "line=$(printf '%099d' 0)\ni=0\nwhile [ $i -lt 90000 ]; do echo $line; i=$((i+1)); done\nexit 4\n"
	f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	rep := f.run(t)
	res := result(t, rep, CheckLint)
	if res.Passed || !strings.Contains(res.Detail, "exited 4") {
		t.Fatalf("want the exit status read past the cut:%s", describe(rep))
	}
	info, err := os.Stat(res.OutputPath)
	if err != nil || info.Size() > outputMax+1024 || info.Size() < outputMax {
		t.Errorf("the output file is %d bytes, want it cut at %d: %v", info.Size(), outputMax, err)
	}
	if out := output(t, res); !strings.HasSuffix(out, "the rest was dropped]\n") {
		t.Errorf("the file must say it was cut; it ends %q", out[len(out)-80:])
	}
}

// A gate command commits as the Builder whose run it judges: git's author and
// committer, each name and each email, are the spec's, which a run gives as
// builder:<name> at <name>@builders.saasy.invalid.
func TestTheGatesCommandsCommitAsTheBuilder(t *testing.T) {
	base := repoBase()
	base[FrontMatterFile] = testingMD("lint: sh lint.sh\n")
	base["lint.sh"] = "env\n"
	f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	f.spec.AuthorName, f.spec.AuthorEmail = "builder:api", "api@builders.saasy.invalid"
	rep := f.run(t)
	if !rep.Passed {
		t.Fatalf("gate:%s", describe(rep))
	}
	out := output(t, result(t, rep, CheckLint))
	for _, want := range []string{"GIT_AUTHOR_NAME=builder:api\n", "GIT_COMMITTER_NAME=builder:api\n", "GIT_AUTHOR_EMAIL=api@builders.saasy.invalid\n", "GIT_COMMITTER_EMAIL=api@builders.saasy.invalid\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the command's environment lacks %q:\n%s", want, out)
		}
	}
}

// What a gate command is given: an environment built from nothing, the
// preset's toolchain pointed at caches of the stage's own, and a boundary
// with no host.
func TestTheGatesEnvironmentAndCachesAreItsOwn(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_not_for_a_gate_command")
	// Made of two parts, so that this file holds no token as written.
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-"+"oat01-not-for-a-gate-command")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	base := repoBase()
	base[FrontMatterFile] = testingMD("lint: sh lint.sh\n")
	base["lint.sh"] = "env\npwd\n"
	f := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	preset, err := policy.LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	f.spec.Preset = preset
	f.spec.ExtraEnv = map[string]string{"APP_MODE": "test"}
	f.spec.AuthorName, f.spec.AuthorEmail = "api builder", "api@example.invalid"
	f.gate.Keep = true
	rep := f.run(t)
	if !rep.Passed {
		t.Fatalf("gate:%s", describe(rep))
	}
	stage := filepath.Join(f.spec.RunDir, "gate", "lint")
	out := output(t, result(t, rep, CheckLint))
	for _, want := range []string{
		"GOCACHE=" + filepath.Join(stage, "gocache") + "\n",
		"GOMODCACHE=" + filepath.Join(f.spec.Cache, "gomod") + "\n",
		"GOPROXY=off\n", "APP_MODE=test\n",
		"HOME=" + f.gate.Home + "\n", "USER=mayor\n",
		"TMPDIR=" + f.tmp + "/sg-", "/t\n",
		// The sandbox runtime replaces TMPDIR with this variable's value for
		// what it starts, so the stage's temp directory is named both ways.
		"CLAUDE_CODE_TMPDIR=" + f.tmp + "/sg-",
		"SAASY_COMMIT=" + tipID + "\n", "SAASY_BASE_COMMIT=" + baseID + "\n",
		"GIT_CONFIG_GLOBAL=/dev/null\n", "GIT_AUTHOR_NAME=api builder\n", "GIT_COMMITTER_EMAIL=api@example.invalid\n",
		"\n" + filepath.Join(stage, "checkout") + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the command's environment lacks %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"GH_TOKEN", "ghp_not_for", "CLAUDE_CODE_OAUTH_TOKEN", "sk-ant", "SSH_AUTH_SOCK", "SAASY_RUN_TOKEN"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("%s reached a gate command:\n%s", unwanted, out)
		}
	}
	// The boundary's settings: the stage's own cache, nothing of the
	// session's, and no host.
	raw, err := os.ReadFile(filepath.Join(f.spec.RunDir, "gate", "lint.sandbox.json"))
	if err != nil {
		t.Fatal(err)
	}
	settings := string(raw)
	if !strings.Contains(settings, `"allowedDomains": []`) || !strings.Contains(settings, filepath.Join(stage, "gocache")) {
		t.Errorf("sandbox settings:\n%s", settings)
	}
	if strings.Contains(settings, `"`+filepath.Join(f.spec.RunDir, "gocache")+`"`) || strings.Contains(settings, `"`+f.spec.RunDir+`"`) {
		t.Errorf("the session's cache and run directory must not be opened to the gate:\n%s", settings)
	}
	if info, err := os.Stat(filepath.Join(stage, "gocache")); err != nil || !info.IsDir() {
		t.Errorf("the stage's cache folder is made before the boundary: %v", err)
	}

	bad := newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	bad.spec.ExtraEnv = map[string]string{"GIT_DIR": "/elsewhere"}
	if _, err := bad.gate.Run(t.Context(), bad.spec); err == nil || !strings.Contains(err.Error(), "GIT_DIR") {
		t.Errorf("a variable the run owns must be refused, got %v", err)
	}
}

// The checkouts and caches are removed when the gate ends; the outputs and
// the boundary settings stay as the run's record.
func TestStagesAreRemovedAndTheRecordStays(t *testing.T) {
	change := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	}
	f := newFixture(t, repoBase(), change)
	rep := f.run(t)
	if !rep.Passed {
		t.Fatalf("gate:%s", describe(rep))
	}
	gate := filepath.Join(f.spec.RunDir, "gate")
	if rep.Dir != gate {
		t.Errorf("report dir = %q", rep.Dir)
	}
	entries, err := os.ReadDir(gate)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	// The stages' folders, and the folders they were moved into to be
	// deleted, are gone; the outputs and each stage's sandbox settings stay.
	if got, want := strings.Join(left, " "), "anti-cheat.sandbox.json lint.sandbox.json output test.sandbox.json"; got != want {
		t.Errorf("the gate's folder holds %q after the run, want %q", got, want)
	}
	if left, _ := os.ReadDir(f.tmp); len(left) != 0 {
		t.Errorf("%d temp directories left behind", len(left))
	}
	// A run directory is gated once.
	if _, err := f.gate.Run(t.Context(), f.spec); err == nil || !strings.Contains(err.Error(), "a new attempt is a new run") {
		t.Errorf("a second gate in one run directory must be refused, got %v", err)
	}

	f = newFixture(t, repoBase(), change)
	f.gate.Keep = true
	if rep := f.run(t); !rep.Passed {
		t.Fatalf("gate:%s", describe(rep))
	}
	if _, err := os.Stat(filepath.Join(f.spec.RunDir, "gate", "anti-cheat", "checkout", "strong_test.sh")); err != nil {
		t.Errorf("with Keep the stages stay: %v", err)
	}
	if left, _ := os.ReadDir(f.tmp); len(left) != 0 {
		t.Errorf("the temp directories go even when the stages are kept: %d left", len(left))
	}

	// A command that leaves a tree of read-only folders and links: the stage
	// is removed all the same, and nothing a link points at is touched.
	outside := filepath.Join(t.TempDir(), "mayors")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "notes.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := repoBase()
	base[FrontMatterFile] = testingMD("lint: sh lint.sh\n")
	// The command also puts a link in the place of its own temp directory,
	// which is the one path outside the run directory it can do that to.
	base["lint.sh"] = "mkdir -p deep/locked && touch deep/locked/file && ln -s '" + outside + "' deep/out && chmod 500 deep/locked deep && rmdir \"$TMPDIR\" && ln -s '" + outside + "' \"$TMPDIR\"\n"
	f = newFixture(t, base, func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	rep = f.run(t)
	if !rep.Passed || strings.Contains(strings.Join(rep.Notes, "\n"), "could not be removed") {
		t.Fatalf("gate:%s", describe(rep))
	}
	if left, _ := os.ReadDir(f.tmp); len(left) != 0 {
		t.Errorf("the scratch folder is removed with the link in it: %d left", len(left))
	}
	if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("the mode of the folder a link pointed at was changed: %v, %v", info.Mode().Perm(), err)
	}
	if _, err := os.Lstat(filepath.Join(f.spec.RunDir, "gate", "lint")); err == nil {
		t.Error("a stage with read-only folders in it must still be removed")
	}
	if raw, err := os.ReadFile(filepath.Join(outside, "notes.txt")); err != nil || string(raw) != "keep\n" {
		t.Errorf("a link in a stage led its removal outside: %q, %v", raw, err)
	}
}

func TestGateRefusesASpecItCannotRun(t *testing.T) {
	for name, mutate := range map[string]func(*fixture){
		"no diff limit":            func(f *fixture) { f.spec.Limits.MaxDiffLines = 0 },
		"no time limit":            func(f *fixture) { f.spec.Limits.CheckTimeout = 0 },
		"a relative run directory": func(f *fixture) { f.spec.RunDir = "runs/x" },
		"no repository":            func(f *fixture) { f.spec.Repo = nil },
		"no verified commit":       func(f *fixture) { f.spec.Collected.Tip = "" },
		"a run ID with a slash":    func(f *fixture) { f.spec.RunID = "../x" },
		"a name with no email":     func(f *fixture) { f.spec.AuthorName = "api" },
		"another platform":         func(f *fixture) { f.gate.OS = "linux" },
		"no ticket prefix":         func(f *fixture) { f.spec.TicketPrefix = "" },
		"a private word of two lines": func(f *fixture) {
			f.spec.PrivateWords = []string{"two\nlines"}
		},
	} {
		f := newFixture(t, repoBase(), func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
		mutate(f)
		rep, err := f.gate.Run(t.Context(), f.spec)
		if err == nil || rep.Passed {
			t.Errorf("%s must be refused, got passed=%v", name, rep.Passed)
		}
		if _, serr := os.Stat(filepath.Join(f.spec.Root, "runs")); serr == nil && name != "another platform" {
			t.Errorf("%s: nothing is written for a spec that is refused", name)
		}
	}
	// A gate with nothing judged has not passed.
	if (Report{}).Passed || len((Report{}).Failed()) != 0 {
		t.Error("an empty report is not a pass")
	}
}

// The gate's two limits come from the Builder's limits table.
func TestGateLimitsComeFromTheConfig(t *testing.T) {
	got := LimitsFrom(configLimits(0, 0))
	if got.MaxDiffLines != 2000 || got.CheckTimeout != 15*time.Minute {
		t.Errorf("default gate limits = %+v", got)
	}
	got = LimitsFrom(configLimits(300, 2*time.Minute))
	if got.MaxDiffLines != 300 || got.CheckTimeout != 2*time.Minute {
		t.Errorf("gate limits = %+v", got)
	}
}

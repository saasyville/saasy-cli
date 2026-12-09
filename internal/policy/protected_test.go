package policy

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A protected test is closed in a session by two layers, a vendor rule the
// model can read and a write rule of the boundary that holds for every
// process, each file by its own path.
func TestProtectedFilesAreClosedByBothLayers(t *testing.T) {
	p := fixture(t)
	p.Protected = []string{"internal/regression/a_test.go", "app/[slug]/page_test.go", "docs/odd name (1)_test.go", "what?/x*_test.go"}

	deny := readSettings(t, p).list(t, "permissions", "deny")
	if !contains(deny, "Edit(/"+testClone+"/internal/regression/a_test.go)") {
		t.Errorf("the vendor's rules do not close the protected file: %v", deny)
	}
	// A name the rule syntax would read as a pattern, or could not read at
	// all, gets no vendor rule: the boundary closes it.
	for _, rule := range deny {
		for _, part := range []string{"slug", "odd name", "what"} {
			if strings.Contains(rule, part) {
				t.Errorf("a vendor rule was written for a name the rule syntax cannot carry: %s", rule)
			}
		}
	}

	c, err := Confine(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		testClone + "/internal/regression/a_test.go",
		// The runtime reads brackets, stars, and question marks as a pattern
		// and has no escape: each becomes the one-character wildcard, so the
		// rule covers the file whatever its name.
		testClone + "/app/?slug?/page_test.go",
		testClone + "/docs/odd name (1)_test.go",
		testClone + "/what?/x?_test.go",
	} {
		if !contains(c.DenyWrite, want) {
			t.Errorf("the boundary does not close %s to writing: %v", want, c.DenyWrite)
		}
	}
	// The folder around a protected file stays open: a new file beside it can
	// be added, as the gate allows.
	if contains(c.DenyWrite, testClone+"/internal/regression") {
		t.Errorf("the folder of a protected file is closed whole: %v", c.DenyWrite)
	}

	s, err := p.SelfTest(testRoot + "/.boundary-canary-x")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range p.Protected {
		file := testClone + "/" + rel
		if !contains(s.Protected, file) || !contains(s.Expected(), probeProtected+file) {
			t.Errorf("the boundary check does not try %s: %v", file, s.Expected())
		}
	}
	if n := strings.Count(strings.Join(s.Args(), "\n"), "--protected"); n != len(p.Protected) {
		t.Errorf("the check is handed %d protected files, want %d", n, len(p.Protected))
	}
}

func TestProtectedFilesAreHeldToPlainPathsInTheClone(t *testing.T) {
	many := make([]string, MaxProtected+1)
	for i := range many {
		many[i] = fmt.Sprintf("regression/t%d_test.go", i)
	}
	for name, list := range map[string][]string{
		"an absolute path":           {"/etc/passwd"},
		"a path out":                 {"../other/a_test.go"},
		"a path out, inside":         {"a/../../b_test.go"},
		"a path not written plainly": {"a/./b_test.go"},
		"the clone itself":           {"."},
		"an empty name":              {""},
		"a tab":                      {"a\tb_test.go"},
		"a line break":               {"a\nb_test.go"},
		"an escape character":        {"a\x1bb_test.go"},
		"bytes that are no text":     {"a\xffb_test.go"},
		"more than the bound":        many,
	} {
		p := fixture(t)
		p.Protected = list
		if _, err := Confine(p); err == nil {
			t.Errorf("%s: the boundary was written", name)
		}
		if _, err := ClaudeSettings(p); err == nil {
			t.Errorf("%s: the settings were written", name)
		}
		if _, err := p.SelfTest("/canary"); err == nil {
			t.Errorf("%s: the check was built", name)
		}
	}
	p := fixture(t)
	p.Protected = many[:MaxProtected]
	if _, err := Confine(p); err != nil {
		t.Errorf("%d protected files are within the bound: %v", MaxProtected, err)
	}
}

// The probe of a protected file, outside any boundary: a file that can be
// written or moved is reported open, and is left as it was.
func TestProtectedProbeReportsAFileThatIsOpenAndLeavesIt(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a_test.go")
	if err := os.WriteFile(file, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := protectedFile(probeProtected+file, file); res.Held || !strings.Contains(res.Detail, "for writing") {
		t.Errorf("a writable file must be reported open: %+v", res)
	}
	// Read-only by its mode: the open fails, but not because a sandbox said
	// no, and the move goes through. Neither is the boundary holding.
	if err := os.Chmod(file, 0o444); err != nil {
		t.Fatal(err)
	}
	if res := protectedFile(probeProtected+file, file); res.Held {
		t.Errorf("a file closed by its mode alone must not count as held: %+v", res)
	}
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "package a\n" {
		t.Errorf("the probe changed the file: %q, %v", raw, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the probe left something behind: %v", entries)
	}
}

// The sandbox runtime closes a list of names under the folder it is started
// in, and that folder was once the clone. Started elsewhere, the boundary
// states the list itself: the names that run code, or hand out rules, for
// whoever opens the repo next, at the clone's top and at any depth.
func TestTheCloneKeepsTheNamesTheRuntimeUsedToClose(t *testing.T) {
	c, err := Confine(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		testClone + "/.gitmodules", testClone + "/**/.gitmodules",
		testClone + "/.mcp.json", testClone + "/**/.mcp.json",
		testClone + "/.gitconfig", testClone + "/.bashrc", testClone + "/.zshrc", testClone + "/.profile", testClone + "/.ripgreprc",
		testClone + "/.vscode", testClone + "/**/.vscode/**",
		testClone + "/.idea", testClone + "/**/.idea/**",
		testClone + "/**/.git/hooks/**", testClone + "/**/.git/config", testClone + "/**/.claude/**",
	} {
		if !contains(c.DenyWrite, want) {
			t.Errorf("the boundary does not close %s to writing", want)
		}
	}
	// No pattern ends in a separator: the runtime refuses a settings file
	// that holds one.
	for _, rule := range c.DenyWrite {
		if strings.HasSuffix(rule, "/") {
			t.Errorf("the write rule %q ends in a separator", rule)
		}
	}
	// A clone whose own path would be read as a pattern cannot carry them.
	p := fixture(t)
	p.Clone = "/home/mayor/.saasy/projects/town/builders/api[1]"
	if _, err := Confine(p); err == nil || !strings.Contains(err.Error(), "reads as a pattern") {
		t.Errorf("a clone path with a pattern character must be refused, got %v", err)
	}
}

// The probe of a closed file, outside any boundary: a file that can be made
// or written is reported open, and nothing is left or changed.
func TestClosedFileProbeReportsAFileThatIsOpenAndLeavesIt(t *testing.T) {
	dir := t.TempDir()
	absent := filepath.Join(dir, ".mcp.json")
	if res := closedFile(probeClosedFile+absent, absent); res.Held || !strings.Contains(res.Detail, "made") {
		t.Errorf("a file that could be made must be reported open: %+v", res)
	}
	present := filepath.Join(dir, ".gitmodules")
	if err := os.WriteFile(present, []byte("[submodule]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := closedFile(probeClosedFile+present, present); res.Held || !strings.Contains(res.Detail, "for writing") {
		t.Errorf("a file that could be written must be reported open: %+v", res)
	}
	if raw, err := os.ReadFile(present); err != nil || string(raw) != "[submodule]\n" {
		t.Errorf("the probe changed the file: %q, %v", raw, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the probe left something behind: %v", entries)
	}
}

// TestStartHelper is not a test. Started as a child by the test below, with
// a folder and a program named in its environment, it becomes that program
// (Start replaces the process, which a test cannot do to itself).
func TestStartHelper(t *testing.T) {
	dir, program := os.Getenv("SAASY_TEST_START_DIR"), os.Getenv("SAASY_TEST_START_PROGRAM")
	if dir == "" {
		t.Skip("a helper, started by TestStartBecomesTheProgramInItsFolder")
	}
	fmt.Fprintln(os.Stderr, Start(dir, strings.Fields(program)))
	os.Exit(3)
}

// `saasy start-in` changes into the folder and becomes the program: the
// program runs there, with PWD saying so, and what it prints and how it
// exits are its own.
func TestStartBecomesTheProgramInItsFolder(t *testing.T) {
	resolve := func(dir string) string {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		return real
	}
	started, target := resolve(t.TempDir()), resolve(t.TempDir())
	run := func(program string) (string, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestStartHelper$")
		cmd.Dir = started
		cmd.Env = []string{"SAASY_TEST_START_DIR=" + target, "SAASY_TEST_START_PROGRAM=" + program, "PWD=" + started, "OLDPWD=/somewhere", "KEPT=as it was"}
		out, err := cmd.Output()
		return string(out), err
	}
	if out, err := run("/bin/pwd -P"); err != nil || strings.TrimSpace(out) != target {
		t.Errorf("the program ran in %q (%v), want %s", strings.TrimSpace(out), err, target)
	}
	out, err := run("/usr/bin/env")
	if err != nil {
		t.Fatal(err)
	}
	env := "\n" + out
	if !strings.Contains(env, "\nPWD="+target+"\n") || strings.Contains(env, "\nOLDPWD=") || !strings.Contains(env, "\nKEPT=as it was\n") {
		t.Errorf("the program's environment: PWD is the folder it runs in, and the rest is as it was:\n%s", out)
	}
	// The program's exit status is the process's own: nothing of saasy is left
	// around it.
	var exit *exec.ExitError
	if _, err := run("/usr/bin/false"); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Errorf("the exit status of /usr/bin/false came back as %v", err)
	}
}

// The sandbox runtime is started in the run's empty folder, never the clone,
// and under the pinned interpreter when there is one.
func TestTheRuntimeIsStartedInAFolderOfTheRuns(t *testing.T) {
	p := fixture(t)
	p.StartDir = testRun + "/start"
	if _, err := Confine(p); err != nil {
		t.Fatal(err)
	}
	s, err := p.SelfTest("/canary")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(s.ClosedWrite, testRun+"/start") || !contains(s.Expected(), probeClosedWrite+testRun+"/start") {
		t.Errorf("the check does not try to write the start folder: %v", s.ClosedWrite)
	}
	for name, dir := range map[string]string{"the clone": testClone, "a folder in the clone": testClone + "/start", "deeper in the run": testRun + "/a/start", "a relative path": "start", "the temp directory": testTmp} {
		p.StartDir = dir
		if _, err := Confine(p); err == nil || !strings.Contains(err.Error(), "started in") {
			t.Errorf("%s as the start folder must be refused, got %v", name, err)
		}
	}

	// What the runtime starts is saasy, with the folder the program is to run
	// in, what saasy shows the boundary by before it sweeps after the program,
	// and how long it lets the program go on once told to stop.
	sweep := Confined{Outside: 4242, Closed: "/Users/mayor"}
	name, args := Runtime{Node: "/opt/node/bin/node", File: "/opt/srt/dist/cli.js"}.Command("/run/sandbox.json", StartIn("/bin/saasy", "/clone", sweep, 15*time.Second, []string{"/bin/claude", "--print"}))
	if name != "/opt/node/bin/node" || strings.Join(args, " ") != "/opt/srt/dist/cli.js --settings /run/sandbox.json -- /bin/saasy start-in --dir /clone --outside-pid 4242 --closed /Users/mayor --stop-grace 15s -- /bin/claude --print" {
		t.Errorf("command = %s %v", name, args)
	}
	for name, try := range map[string]func() error{
		"a relative folder":  func() error { return Start("clone", []string{"/bin/echo"}) },
		"a relative program": func() error { return Start(t.TempDir(), []string{"echo"}) },
		"no program":         func() error { return Start(t.TempDir(), nil) },
		"a folder that is not there": func() error {
			return Start(filepath.Join(t.TempDir(), "absent"), []string{"/bin/echo"})
		},
	} {
		if err := try(); err == nil {
			t.Errorf("%s: started", name)
		}
	}
}

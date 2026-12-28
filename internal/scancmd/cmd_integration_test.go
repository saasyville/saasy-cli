//go:build integration

package scancmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A decision number built from parts, so that no line of this file is one.
var aDecision = "D-" + "130"

// commit writes files into the repository at dir and commits them.
func commit(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "a change")
}

// scanWorld is a config root whose one project's charter has a made-up prefix
// and a made-up private word and sets old_id_forms, with an empty studio, and
// a repository whose main holds an old hit and one the allow-list passes,
// with a branch, work, checked out on it; the test runs in the repository's
// folder.
func scanWorld(t *testing.T) string {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("p"), testutil.CharterHead("qa")+"private_words = [\"zorblax\"]\nold_id_forms = true\n")
	if err := os.MkdirAll(p.Studio("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main", "--template=")
	commit(t, dir, map[string]string{
		"old.go":       "// " + aDecision + "\n",
		"kept.go":      "// " + aDecision + "\n",
		scan.AllowFile: fmt.Sprintf("[[entry]]\ntext = %q\nfile = \"kept.go\"\nwhy = \"kept\"\n", aDecision),
	})
	testutil.Git(t, dir, "checkout", "-q", "-b", "work")
	commit(t, dir, map[string]string{
		"new.go":  "// built on Zorblax\n// see qa-3f9a1c2\n// and ex-3f9a1c2\n",
		"kept.go": "// " + aDecision + "\n// " + aDecision + " again\n",
	})
	t.Chdir(dir)
	return dir
}

// scanCommand runs `saasy scan` with args and returns what it printed and the
// status saasy exits with.
func scanCommand(t *testing.T, jsonOut bool, args ...string) (stdout, stderr string, status int) {
	t.Helper()
	var out bytes.Buffer
	stderr, status = scanTo(t, &out, jsonOut, args...)
	return out.String(), stderr, status
}

func scanTo(t *testing.T, stdout io.Writer, jsonOut bool, args ...string) (stderr string, status int) {
	t.Helper()
	var errOut bytes.Buffer
	o := &cli.Output{Stdout: stdout, Stderr: &errOut, JSON: jsonOut}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, o)
	root.SetArgs(append([]string{"scan"}, args...))
	root.SetContext(t.Context())
	if err := root.Execute(); err != nil {
		status = cli.Fail(o, err)
	}
	return errOut.String(), status
}

// hits is a report's hits as "file:line kind text".
func hits(rep Report) []string {
	var out []string
	for _, h := range rep.Hits {
		out = append(out, fmt.Sprintf("%s:%d %s %s", h.File, h.Line, h.Kind, h.Text))
	}
	return out
}

func TestSaasyScanReportsTheHitsSinceABaseAndInTheWholeTree(t *testing.T) {
	dir := scanWorld(t)

	out, _, status := scanCommand(t, false, "--base", "main")
	if status != 1 || !strings.Contains(out, "new.go:1") || !strings.Contains(out, "private word  Zorblax") || !strings.Contains(out, "new.go:2") || strings.Contains(out, "old.go") || !strings.Contains(out, "2 hit(s) in the 4 lines added since") {
		t.Errorf("the lines since main: exit %d\n%s", status, out)
	}

	out, _, status = scanCommand(t, true, "--base", "main")
	var rep Report
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || status != 1 {
		t.Fatalf("--json: %v, exit %d\n%s", jerr, status, out)
	}
	if got := strings.Join(hits(rep), "|"); got != "new.go:1 private word Zorblax|new.go:2 ticket ID qa-3f9a1c2" || len(rep.Passed) != 1 || rep.Passed[0].File != "kept.go" || rep.Base == "" || len(rep.Problems) != 0 {
		t.Errorf("--json since main: %q, %+v", got, rep)
	}

	out, _, status = scanCommand(t, true, "--all")
	rep = Report{}
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || status != 1 {
		t.Fatalf("--all: %v, exit %d\n%s", jerr, status, out)
	}
	if got := strings.Join(hits(rep), "|"); got != "new.go:1 private word Zorblax|new.go:2 ticket ID qa-3f9a1c2|old.go:1 decision number "+aDecision || rep.Base != "" || len(rep.Passed) != 3 {
		t.Errorf("--all, the allow-list's own lines and kept.go's passed: %q, %+v", got, rep)
	}

	// --all's report in text: each hit of HEAD's tree at its file and line,
	// and a last line that counts them in the tree, not since a commit.
	out, _, status = scanCommand(t, false, "--all")
	for _, says := range []string{"new.go:1  private word  Zorblax", "new.go:2  ticket ID  qa-3f9a1c2", "old.go:1  decision number  " + aDecision, "3 hit(s) in the 10 lines in HEAD's tree (3 passed by the allow-list), 0 problem(s) of the allow-list"} {
		if status != 1 || !strings.Contains(out, says) {
			t.Errorf("--all in text does not say %q: exit %d\n%s", says, status, out)
		}
	}
	if strings.Contains(out, "kept.go") || strings.Contains(out, "added since") {
		t.Errorf("--all in text names a passed hit or a base:\n%s", out)
	}

	if out, _, status := scanCommand(t, false, "--base", "HEAD"); status != 0 || !strings.Contains(out, "ok no hit in the 0 lines added since") {
		t.Errorf("nothing since HEAD: exit %d\n%s", status, out)
	}

	// The allow-list changed since the base, and an entry left matching
	// nothing, are each a problem.
	commit(t, dir, map[string]string{
		scan.AllowFile: fmt.Sprintf("[[entry]]\ntext = %q\nfile = \"gone.go\"\nwhy = \"kept\"\n", aDecision),
		"new.go":       "// plain\n",
	})
	out, _, status = scanCommand(t, true, "--base", "main")
	rep = Report{}
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || status != 1 || len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], "is changed since the base") {
		t.Errorf("a changed allow-list: %v, exit %d, %+v", jerr, status, rep)
	}
	if _, _, status := scanCommand(t, true, "--all"); status != 1 {
		t.Errorf("an entry that matches nothing at HEAD fails --all: exit %d", status)
	}
	if out, _, _ := scanCommand(t, false, "--all"); !strings.Contains(out, `entry for "`+aDecision+`" in gone.go matches nothing at HEAD`) {
		t.Errorf("the entry that matches nothing is named:\n%s", out)
	}

	for _, args := range [][]string{nil, {"--all", "--base", "main"}} {
		if _, stderr, status := scanCommand(t, false, args...); status != 2 || !strings.Contains(stderr, "give --base <ref>") {
			t.Errorf("%q: exit %d, %s", args, status, stderr)
		}
	}
}

// A base whose commit HEAD's history does not hold: the lines are counted
// from where the two histories meet, so what the base's branch added since
// is no line of HEAD's; and a base that shares no history with HEAD is a
// scan that could not be made.
func TestSaasyScanCountsFromWhereHEADsHistoryMeetsABaseThatIsNoAncestor(t *testing.T) {
	dir := scanWorld(t)
	fork := testutil.GitOut(t, dir, "rev-parse", "main")
	testutil.Git(t, dir, "checkout", "-q", "main")
	commit(t, dir, map[string]string{"later.go": "// " + aDecision + " on main alone\n"})
	testutil.Git(t, dir, "checkout", "-q", "work")

	out, _, status := scanCommand(t, true, "--base", "main")
	var rep Report
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || status != 1 {
		t.Fatalf("--json: %v, exit %d\n%s", jerr, status, out)
	}
	if got := strings.Join(hits(rep), "|"); got != "new.go:1 private word Zorblax|new.go:2 ticket ID qa-3f9a1c2" || rep.Base != fork || rep.Lines != 4 {
		t.Errorf("since a base that moved on: %q, base %s (the fork %s), %d lines", got, rep.Base, fork, rep.Lines)
	}

	testutil.Git(t, dir, "checkout", "-q", "--orphan", "apart")
	commit(t, dir, map[string]string{"apart.go": "// apart\n"})
	testutil.Git(t, dir, "checkout", "-q", "work")
	if out, stderr, status := scanCommand(t, true, "--base", "apart"); status != 2 || out != "" || !strings.Contains(stderr, "share no history") {
		t.Errorf("a base that shares no history: exit %d, %q, %s", status, out, stderr)
	}
}

// saasy scan exits 0 on a scan that found nothing, 1 on a hit or a problem of
// the allow-list, and 2 on a scan that could not be made, which prints its
// error on standard error and nothing on standard output, --json or not.
func TestSaasyScanExitsOneOnAFindingAndTwoOnAScanThatCouldNotBeMade(t *testing.T) {
	dir := scanWorld(t)
	if _, _, status := scanCommand(t, true, "--base", "HEAD"); status != 0 {
		t.Errorf("a scan that found nothing: exit %d", status)
	}
	if out, _, status := scanCommand(t, true, "--base", "main"); status != 1 || !strings.Contains(out, `"hits"`) {
		t.Errorf("a hit: exit %d\n%s", status, out)
	}
	commit(t, dir, map[string]string{"new.go": "// plain\n", "kept.go": "// plain\n"})
	if out, _, status := scanCommand(t, true, "--base", "main"); status != 1 || !strings.Contains(out, `"hits": []`) || !strings.Contains(out, "matches nothing at HEAD") {
		t.Errorf("a problem of the allow-list and no hit: exit %d\n%s", status, out)
	}

	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	// A second project, registered with no charter to open; the rows name
	// their project, since the config now holds two.
	cfg.Projects["bare"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args          []string
		says, message string
	}{
		"neither --base nor --all":        {[]string{"--project", "p"}, "give --base <ref>", "neither --base nor --all"},
		"an empty --base":                 {[]string{"--project", "p", "--base", ""}, "give --base <ref>", "an empty --base"},
		"--base and --all":                {[]string{"--project", "p", "--all", "--base", "main"}, "give --base <ref>", "both --base and --all"},
		"an argument":                     {[]string{"--project", "p", "--all", "main"}, "takes no argument", "takes no argument"},
		"an unknown flag":                 {[]string{"--project", "p", "--every"}, "unknown flag: --every", "unknown flag: --every"},
		"a base that names no commit":     {[]string{"--project", "p", "--base", "no-such-branch"}, "names no commit", "names no commit"},
		"a charter that cannot be opened": {[]string{"--project", "bare", "--all"}, "bare", "bare"},
	} {
		for jsonOut, says := range map[bool]string{false: c.says, true: c.message} {
			out, stderr, status := scanCommand(t, jsonOut, c.args...)
			stderr = asText(t, jsonOut, stderr)
			if status != 2 || out != "" || !strings.HasPrefix(stderr, "error: ") || !strings.Contains(stderr, says) {
				t.Errorf("%s, --json %v: exit %d, stdout %q, stderr %q", name, jsonOut, status, out, stderr)
			}
		}
	}
	if _, _, status := scanCommand(t, false, "--project", "p", "--all"); status != 1 {
		t.Errorf("the project named, a scan made: exit %d", status)
	}

	// An allow-list that does not parse is a problem, in the report of a scan
	// made; one whose read failed, here a list over the bound it is read
	// whole under, is a scan that could not be made.
	commit(t, dir, map[string]string{scan.AllowFile: "[[entry]\n"})
	out, _, status := scanCommand(t, true, "--project", "p", "--all")
	var rep Report
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || status != 1 || len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], "does not parse as the allow-list") {
		t.Errorf("a list that does not parse: %v, exit %d, %+v", jerr, status, rep)
	}
	commit(t, dir, map[string]string{scan.AllowFile: "# " + strings.Repeat("x", allowMax) + "\n"})
	for _, jsonOut := range []bool{false, true} {
		if out, stderr, status := scanCommand(t, jsonOut, "--project", "p", "--all"); status != 2 || out != "" || !strings.HasPrefix(asText(t, jsonOut, stderr), "error: reading the allow-list") {
			t.Errorf("a list whose read failed, --json %v: exit %d, stdout %q, stderr %q", jsonOut, status, out, stderr)
		}
	}
}

func asText(t *testing.T, jsonOut bool, stderr string) string {
	t.Helper()
	if !jsonOut {
		return stderr
	}
	return "error: " + inJSON(t, stderr)["message"]
}

func inJSON(t *testing.T, stderr string) map[string]string {
	t.Helper()
	var got map[string]map[string]string
	if err := json.Unmarshal([]byte(stderr), &got); err != nil || len(got) != 1 || got["error"] == nil || strings.Count(stderr, "\n") != 1 {
		t.Errorf("not one line of JSON with the key error: %v, %q", err, stderr)
	}
	return got["error"]
}

// A closed pipe refuses every write, as a full disk does.
func TestAScanWhoseReportCannotBePrintedSaysThatAsItsCode(t *testing.T) {
	scanWorld(t)
	reader, stdout := io.Pipe()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	stderr, status := scanTo(t, stdout, true, "--all")
	if said := inJSON(t, stderr); status != 2 || said["code"] != "report-not-printed" || !strings.Contains(said["message"], "closed pipe") || !strings.Contains(said["hint"], "run the same scan again") {
		t.Errorf("exit %d, %v", status, said)
	}
}

// The rows that end in "error: " hold that the sentence is the hint and
// nothing more.
func TestAScanThatCouldNotBeMadeSaysItsCodeAndItsHint(t *testing.T) {
	scanWorld(t)
	outside, gone, closed := t.TempDir(), t.TempDir(), t.TempDir()
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	for _, row := range []struct {
		name, dir, code string
		args            []string
		message         []string
		join, hint      string
	}{
		{"neither flag, whose whole sentence says what to do", "", "scan-not-made", nil, nil, "error: ", "give --base <ref>"},
		{"an empty --base, whose whole sentence says what to do", "", "scan-not-made", []string{"--base", ""}, nil, "error: ", "give --base <ref>"},
		{"both flags, whose whole sentence says what to do", "", "scan-not-made", []string{"--all", "--base", "main"}, nil, "error: ", "give --base <ref>"},
		{"an argument", "", "scan-not-made", []string{"--all", "main"}, []string{"takes no argument", `"main"`}, ": ", "give --base <ref>"},
		{"a base that names no commit", "", "scan-not-made", []string{"--base", "no-such-branch"}, []string{"no-such-branch", "names no commit"}, "", ""},
		{"a folder in no repository", outside, "scan-not-made", []string{"--all"}, []string{"the repository it runs in", "git rev-parse "}, "", ""},
		{"a folder that is gone", gone, "working-folder-unreadable", []string{"--all"}, []string{"saasy scan could not read the folder it was started in", "no such file or directory"}, ": ", "run it from inside a repository"},
		{"a folder it may not enter", closed, "working-folder-unreadable", []string{"--all"}, []string{"saasy scan could not read the folder it was started in", "permission denied"}, ": ", "run it from inside a repository"},
	} {
		if row.dir != "" {
			t.Chdir(row.dir)
		}
		var err error
		switch row.dir {
		case gone:
			err = os.Remove(gone)
		case closed:
			err = os.Chmod(closed, 0)
		}
		if err != nil {
			t.Fatal(err)
		}
		out, stderr, status := scanCommand(t, true, row.args...)
		said := inJSON(t, stderr)
		if status != 2 || out != "" || said["code"] != row.code || !strings.HasPrefix(said["hint"], row.hint) || (said["hint"] == "") != (row.hint == "") {
			t.Errorf("%s: exit %d, stdout %q, %v", row.name, status, out, said)
		}
		_, text, status := scanCommand(t, false, row.args...)
		if status != 2 || !strings.HasPrefix(text, "error: ") || !strings.HasSuffix(text, row.join+said["hint"]+"\n") {
			t.Errorf("%s, without --json: exit %d, %q", row.name, status, text)
		}
		for _, fact := range row.message {
			if !strings.Contains(said["message"], fact) || !strings.Contains(text, fact) {
				t.Errorf("%s: %q is not said in both forms: %q, %q", row.name, fact, said["message"], text)
			}
		}
	}
}

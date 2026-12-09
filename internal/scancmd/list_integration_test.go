//go:build integration

package scancmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The studio's decisions and code are made up and built from parts at run
// time, so that no line of this file is one.
var (
	firstChoice  = "2026-01-31" + "-the-first-choice"
	secondChoice = "2026-02-01" + "-the-second-choice"
	thirdChoice  = "2026-02-02" + "-the-third-choice"
	listedCode   = "ZO" + "RK"
)

// listWorld is a config root whose one project's charter leaves old_id_forms
// out, its studio holding three decisions and a living spec's code, and a
// repository whose main's own log holds the second decision, with a branch,
// work, checked out on it, which adds the first to its own log and writes the
// four IDs; the test runs in the repository's folder. It returns the studio's
// folder.
func listWorld(t *testing.T) string {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	testutil.Charter(t, p.Charter("p"), testutil.CharterHead("qa"))
	studio := p.Studio("p")
	for name, text := range map[string]string{
		"blueprints/decisions/" + firstChoice + ".md":  "# First\n",
		"blueprints/decisions/" + secondChoice + ".md": "# Second\n",
		"blueprints/decisions/" + thirdChoice + ".md":  "# Third\n",
		"blueprints/specs/alpha.md":                    "---\ncode: " + listedCode + "\n---\n# Alpha\n",
	} {
		path := filepath.Join(studio, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main", "--template=")
	commit(t, dir, map[string]string{
		templates.RepoDecisionsDir + "/" + secondChoice + ".md": "# The repository's own\n",
		"base.md": "plain\n",
	})
	testutil.Git(t, dir, "checkout", "-q", "-b", "work")
	commit(t, dir, map[string]string{
		templates.RepoDecisionsDir + "/" + firstChoice + ".md": "# The branch's own\n",
		"new.md": firstChoice + "\n" + secondChoice + "\n" + strings.ToUpper(thirdChoice) + "\n" + listedCode + "-4 and " + listedCode + " alone\n" + aDecision + "\n",
	})
	t.Chdir(dir)
	return studio
}

// The scan matches the studio's list as its folder stands with nothing taken
// out: a decision file of the repository's own log named for a listed ID, on
// the base or added by the branch, leaves the ID listed, and a line naming it
// is a hit, with --base and with --all alike. A charter that leaves
// old_id_forms out has no numbered form looked for.
func TestSaasyScanMatchesTheStudiosListWithNothingTakenOut(t *testing.T) {
	listWorld(t)
	all := "new.md:1 decision ID " + firstChoice + "|new.md:2 decision ID " + secondChoice + "|new.md:3 decision ID " + strings.ToUpper(thirdChoice) + "|new.md:4 statement ID " + listedCode + "-4"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--base", "main"}, all},
		{[]string{"--all"}, all},
	} {
		out, stderr, status := scanCommand(t, true, c.args...)
		var rep Report
		if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || status != 1 {
			t.Fatalf("%q: %v, exit %d\n%s%s", c.args, jerr, status, out, stderr)
		}
		if got := strings.Join(hits(rep), "|"); got != c.want {
			t.Errorf("%q: the hits %q, want %q", c.args, got, c.want)
		}
	}
}

// An allow-list entry of a decision ID's or a statement ID's form is a
// problem only where its text is gone from its file, whatever the studio
// holds: one that is no hit there, and one that is, pass; one whose file is
// gone does not.
func TestSaasyScanHoldsAnExactEntryToItsTextStandingInItsFile(t *testing.T) {
	listWorld(t)
	other := "2026-03-01" + "-no-studios-choice"
	commit(t, ".", map[string]string{
		"new.md":  "plain\n",
		"kept.md": "from " + other + " and " + listedCode + "-9\n",
		scan.AllowFile: fmt.Sprintf("[[entry]]\ntext = %q\nfile = \"kept.md\"\nwhy = \"kept\"\n\n[[entry]]\ntext = %q\nfile = \"kept.md\"\nwhy = \"kept\"\n\n[[entry]]\ntext = %q\nfile = \"gone.md\"\nwhy = \"kept\"\n",
			other, listedCode+"-9", other),
	})
	out, _, status := scanCommand(t, true, "--all")
	var rep Report
	// The statement ID is passed twice: in its file, and in the allow-list's
	// own line that names it.
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || status != 1 || len(rep.Hits) != 0 || len(rep.Passed) != 2 ||
		len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0], `entry for "`+other+`" in gone.md matches nothing at HEAD`) {
		t.Errorf("the exact entries: %v, exit %d, %+v", jerr, status, rep)
	}
}

// A studio whose folder is missing, or whose list cannot be read, is a scan
// that could not be made: exit 2, the file named on standard error, nothing
// on standard output.
func TestSaasyScanCannotBeMadeOnAStudioListThatCannotBeRead(t *testing.T) {
	studio := listWorld(t)
	if err := os.WriteFile(filepath.Join(studio, "blueprints", "specs", "beta.md"), []byte("# No front matter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, stderr, status := scanCommand(t, true, "--all"); status != 2 || out != "" || !strings.Contains(stderr, "blueprints/specs/beta.md") {
		t.Errorf("a living spec with no code: exit %d, %q, %s", status, out, stderr)
	}
	if err := os.RemoveAll(studio); err != nil {
		t.Fatal(err)
	}
	if out, stderr, status := scanCommand(t, false, "--all"); status != 2 || out != "" || !strings.HasPrefix(stderr, "error: ") || !strings.Contains(stderr, studio) {
		t.Errorf("a missing studio: exit %d, %q, %s", status, out, stderr)
	}
}

// saasy scan finds a private word, a ticket ID, a decision ID, and a
// statement ID with a character that draws nothing inside, the hit's text
// the line's as written; a word after such a character that parts it from a
// letter; and a decision ID before a double hyphen. A space inside a word
// hides it, as it parts two words.
func TestSaasyScanFindsWhatACharacterThatDrawsNothingWouldHide(t *testing.T) {
	scanWorld(t)
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	studio := config.Paths{Root: root}.Studio("p")
	for name, text := range map[string]string{
		"blueprints/decisions/" + firstChoice + ".md": "# First\n",
		"blueprints/specs/alpha.md":                   "---\ncode: " + listedCode + "\n---\n# Alpha\n",
	} {
		path := filepath.Join(studio, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var lines, want []string
	add := func(line, kind, text string) {
		lines = append(lines, line)
		if kind != "" {
			want = append(want, fmt.Sprintf("unseen.md:%d %s %s", len(lines), kind, text))
		}
	}
	for _, c := range []rune{0x200b, 0x200d, 0x00ad, 0xfe0f} {
		in := string(c)
		add("on zorb"+in+"lax", scan.Word, "zorb"+in+"lax")
		add("see qa-3f9"+in+"a1c2", scan.Ticket, "qa-3f9"+in+"a1c2")
		add("as "+firstChoice[:4]+in+firstChoice[4:]+" says", scan.DecisionID, firstChoice[:4]+in+firstChoice[4:])
		add("see "+listedCode[:1]+in+listedCode[1:]+"-3", scan.StatementID, listedCode[:1]+in+listedCode[1:]+"-3")
	}
	add("x"+string(rune(0x200b))+"zorblax", scan.Word, "zorblax")
	add("zorb lax", "", "")
	for _, after := range []string{"--why", "--", "---why"} {
		add(firstChoice+after, scan.DecisionID, firstChoice)
	}
	commit(t, ".", map[string]string{"unseen.md": strings.Join(lines, "\n") + "\n"})
	out, stderr, status := scanCommand(t, true, "--base", "main")
	var rep Report
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil || status != 1 {
		t.Fatalf("%v, exit %d\n%s%s", jerr, status, out, stderr)
	}
	var got []string
	for _, h := range hits(rep) {
		if strings.HasPrefix(h, "unseen.md:") {
			got = append(got, h)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the hits\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

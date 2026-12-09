//go:build integration

package publish

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The studio's decisions and code are made up and built from parts at run
// time, so that no line of this file is one.
var (
	firstChoice  = "2026-01-31" + "-the-first-choice"
	secondChoice = "2026-02-01" + "-the-second-choice"
	listedCode   = "ZO" + "RK"
	aDecision    = "D-" + "130"
)

// studioWrite writes a file of the fixture's studio, by its path from the
// studio's top.
func (f *fixture) studioWrite(name, text string) {
	f.t.Helper()
	path := filepath.Join(f.p.Studio("proj"), filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// found publishes with a line and returns the scan's hits, by their text, and
// its problems; the status is held to 1 where it finds any, and 0 where not.
func (f *fixture) found(line string) (hits []string, problems []string) {
	f.t.Helper()
	stdout, stderr, status := f.run("--kind", "changed", "--line", line, "--json")
	var rep Report
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		f.t.Fatalf("%v: %d %s%s", err, status, stdout, stderr)
	}
	for _, h := range rep.Hits {
		hits = append(hits, h.Kind+" "+h.Text)
	}
	if status != 0 && (status != 1 || rep.Outcome != Found) || status == 0 && rep.Outcome == Found {
		f.t.Fatalf("exit %d, outcome %s: %s", status, rep.Outcome, stdout)
	}
	return hits, rep.Problems
}

// The publication's scan matches the studio's list as its folder stands with
// nothing taken out: a decision file of the merge's own log named for a
// listed ID leaves the ID listed, and its path and a line naming it are each
// a hit; the numbered forms only where the charter sets old_id_forms; and an
// allow-list entry of an exact form is a problem only where its text is gone
// from its file.
func TestThePublicationsScanMatchesTheStudiosListWithNothingTakenOut(t *testing.T) {
	f := newFixture(t)
	f.studioWrite("blueprints/decisions/"+firstChoice+".md", "# First\n")
	f.studioWrite("blueprints/decisions/"+secondChoice+".md", "# Second\n")
	f.studioWrite("blueprints/specs/alpha.md", "---\ncode: "+listedCode+"\n---\n# Alpha\n")
	f.write("README.md", "the code\n", "")
	// published is the last merge published, which each case's merge is made
	// on top of, so that the public side stays at its last record's.
	published := f.merge("a merge")
	if hits, problems := f.found("Publish the code"); len(hits)+len(problems) != 0 {
		t.Fatalf("a plain merge: %q %q", hits, problems)
	}

	for _, c := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"a decision ID of the list", map[string]string{"notes.md": "as " + firstChoice + " says\n"}, []string{scan.DecisionID + " " + firstChoice}},
		{"a statement ID of a listed code", map[string]string{"notes.md": "see " + listedCode + "-candidate-2\n"}, []string{scan.StatementID + " " + listedCode + "-candidate-2"}},
		{"a decision ID of the merge's own log, in its path and a line", map[string]string{templates.RepoDecisionsDir + "/" + secondChoice + ".md": "# Our own\n", "notes.md": "as " + strings.ToUpper(secondChoice) + " says\n"}, []string{scan.DecisionID + " " + secondChoice, scan.DecisionID + " " + strings.ToUpper(secondChoice)}},
		{"a decision number where the charter leaves old_id_forms out", map[string]string{"notes.md": "as " + aDecision + " says\n"}, nil},
	} {
		testutil.Git(t, f.work, "reset", "-q", "--hard", published)
		for name, text := range c.files {
			f.write(name, text, "")
		}
		merge := f.merge(c.name)
		hits, problems := f.found("Add notes")
		if strings.Join(hits, "|") != strings.Join(c.want, "|") || len(problems) != 0 {
			t.Errorf("%s: the hits %q and problems %q, want the hits %q", c.name, hits, problems, c.want)
		}
		if len(hits) == 0 {
			published = merge
		}
	}

	// An entry for a decision ID the studio does not hold, whose text stands
	// in its file, excuses nothing and is no problem; one whose text is gone
	// is.
	other := "2026-03-01" + "-no-studios-choice"
	testutil.Git(t, f.work, "reset", "-q", "--hard", published)
	f.write("notes.md", "from "+other+"\n", "")
	f.write(scan.AllowFile, "[[entry]]\ntext = \""+other+"\"\nfile = \"notes.md\"\nwhy = \"kept\"\n\n[[entry]]\ntext = \""+other+"\"\nfile = \"gone.md\"\nwhy = \"kept\"\n", "")
	f.merge("an exact entry")
	if hits, problems := f.found("Add notes"); len(hits) != 0 || len(problems) != 1 || !strings.Contains(problems[0], `entry for "`+other+`" in gone.md matches nothing in the merge`) {
		t.Errorf("the exact entries: the hits %q and problems %q", hits, problems)
	}

	// The charter that sets old_id_forms has the numbered forms found.
	raw, err := os.ReadFile(filepath.Join(f.p.Charter("proj"), charter.File))
	if err != nil {
		t.Fatal(err)
	}
	set := strings.Replace(string(raw), "\n[mirror]", "old_id_forms = true\n\n[mirror]", 1)
	if set == string(raw) {
		t.Fatalf("the charter holds no [mirror]:\n%s", raw)
	}
	if err := os.WriteFile(filepath.Join(f.p.Charter("proj"), charter.File), []byte(set), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, f.p.Charter("proj"), "commit", "-q", "-a", "-m", "the old forms")
	testutil.Git(t, f.work, "reset", "-q", "--hard", published)
	f.write("notes.md", "again "+aDecision+"\n", "")
	f.merge("a decision number")
	if hits, _ := f.found("Add notes"); strings.Join(hits, "|") != scan.Decision+" "+aDecision {
		t.Errorf("a decision number where the charter sets old_id_forms: %q", hits)
	}
}

// A studio whose folder is missing, or whose list cannot be read, publishes
// nothing and says why, exiting 2.
func TestAStudioListThatCannotBeReadPublishesNothing(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "the code\n", "")
	f.merge("a merge")
	f.studioWrite("blueprints/specs/retired.toml", "[[retired]\n")
	if stdout, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 2 || stdout != "" || !strings.Contains(stderr, "blueprints/specs/retired.toml") || !strings.Contains(stderr, "Nothing is published") || f.publicMain() != "" {
		t.Errorf("a retired list that does not parse: %d %q %s", status, stdout, stderr)
	}
	if err := os.RemoveAll(f.p.Studio("proj")); err != nil {
		t.Fatal(err)
	}
	if stdout, stderr, status := f.run("--kind", "changed", "--line", "Publish the code"); status != 2 || stdout != "" || !strings.Contains(stderr, f.p.Studio("proj")) || f.publicMain() != "" || len(f.publications()) != 0 {
		t.Errorf("a missing studio: %d %q %s", status, stdout, stderr)
	}
}

// The publication's scan finds a private word, a ticket ID, a decision ID,
// and a statement ID with a character that draws nothing inside, written as
// the character or as a backslash escape of it, the hit's text holding the
// character itself either way; a word after such a character that parts it
// from a letter; and a decision ID before a double hyphen. A space inside a
// word hides it, as it parts two words. Nothing is published.
func TestThePublicationsScanFindsWhatACharacterThatDrawsNothingWouldHide(t *testing.T) {
	f := newFixture(t)
	f.studioWrite("blueprints/decisions/"+firstChoice+".md", "# First\n")
	f.studioWrite("blueprints/specs/alpha.md", "---\ncode: "+listedCode+"\n---\n# Alpha\n")
	var lines, want []string
	add := func(line, kind, text string) {
		lines = append(lines, line)
		if kind != "" {
			want = append(want, kind+" "+text)
		}
	}
	forms := func(in, as string) {
		add(`on "zorb`+as+`lax"`, scan.Word, "zorb"+in+"lax")
		add(`see "qa-3f9`+as+`a1c2"`, scan.Ticket, "qa-3f9"+in+"a1c2")
		add(`as "`+firstChoice[:4]+as+firstChoice[4:]+`" says`, scan.DecisionID, firstChoice[:4]+in+firstChoice[4:])
		add(`see "`+listedCode[:1]+as+listedCode[1:]+`-3"`, scan.StatementID, listedCode[:1]+in+listedCode[1:]+"-3")
	}
	for _, c := range []rune{0x200b, 0x200d, 0x00ad, 0xfe0f} {
		forms(string(c), string(c))
		forms(string(c), fmt.Sprintf(`\`+"u%04x", c))
	}
	add("x"+string(rune(0x200b))+"zorblax", scan.Word, "zorblax")
	add("zorb lax", "", "")
	for _, after := range []string{"--why", "--", "---why"} {
		add(firstChoice+after, scan.DecisionID, firstChoice)
	}
	f.write("notes.md", strings.Join(lines, "\n")+"\n", "")
	f.merge("a merge")
	if hits, problems := f.found("Add notes"); !reflect.DeepEqual(hits, want) || len(problems) != 0 || f.publicMain() != "" {
		t.Errorf("the hits\n%s\nwant\n%s\nand the problems %q", strings.Join(hits, "\n"), strings.Join(want, "\n"), problems)
	}
}

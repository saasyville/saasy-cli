package gate

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// The studio's IDs these tests hand the gate are made up and built from parts
// at run time, so that no line of this file is one.
var (
	aDecisionID = "2026-01-31" + "-the-first-choice"
	otherID     = "2026-02-01" + "-the-second-choice"
	aCode       = "ZO" + "RK"
)

// unlistedBase is a repository whose base commit's files cannot be listed.
type unlistedBase struct{ *fakeRepo }

func (u unlistedBase) FilesAt(ctx context.Context, commit string) ([]string, error) {
	if commit == baseID {
		return nil, errors.New("git ls-tree died")
	}
	return u.fakeRepo.FilesAt(ctx, commit)
}

// The gate's leak scan matches the studio's list the run hands it with
// nothing taken out: a decision file of the repository's own log named for a
// listed ID, at the base or added by the branch, leaves the ID listed, and a
// line naming it is a hit, and a base whose files cannot be listed is no
// problem of the scan, which lists none; the old numbered forms only where
// the charter sets them; and an allow-list entry of an exact form is stale
// only where its text is gone from its file at the branch's commit.
func TestTheGatesLeakScanMatchesTheStudiosListWithNothingTakenOut(t *testing.T) {
	own := templates.RepoDecisionsDir + "/" + aDecisionID + ".md"
	withOwn := func() map[string]string {
		b := repoBase()
		b[own] = "# The repository's own\n"
		return b
	}
	withEntry := func(text string) map[string]string {
		b := repoBase()
		b["notes.md"] = "from " + text + "\n"
		b[scan.AllowFile] = allowing(text, "notes.md")
		return b
	}
	for _, c := range []struct {
		name   string
		base   map[string]string
		change func(tip map[string]string)
		old    bool
		setup  func(f *fixture)
		// mend is "" for a pass; find, what the check's sentence names.
		mend, find string
	}{
		{name: "a decision ID of the list", base: repoBase(), change: func(tip map[string]string) {
			tip["new.md"] = "as " + strings.ToUpper(aDecisionID) + " says\n"
		}, mend: MendWork, find: `new.md:1: a decision ID, "` + strings.ToUpper(aDecisionID) + `"`},
		{name: "a statement ID of a listed code", base: repoBase(), change: func(tip map[string]string) {
			tip["new.go"] = "// see " + aCode + "-candidate-3\n"
		}, mend: MendWork, find: `new.go:1: a statement ID, "` + aCode + `-candidate-3"`},
		{name: "a listed code alone", base: repoBase(), change: func(tip map[string]string) {
			tip["new.go"] = "// the " + aCode + " area\n"
		}},
		{name: "a decision ID the repository's own log holds at the base", base: withOwn(), change: func(tip map[string]string) {
			tip["new.md"] = "as " + aDecisionID + " says\n"
		}, mend: MendWork, find: `new.md:1: a decision ID, "` + aDecisionID + `"`},
		{name: "a decision ID the branch adds to the repository's own log", base: repoBase(), change: func(tip map[string]string) {
			tip[own] = "# Not the studio's\n"
			tip["new.md"] = "as " + aDecisionID + " says\n"
		}, mend: MendWork, find: `new.md:1: a decision ID, "` + aDecisionID + `"`},
		{name: "a decision number where the charter does not set the old forms", base: repoBase(), change: func(tip map[string]string) {
			tip["new.go"] = "// see " + aDecision + "\n"
		}},
		{name: "a decision number where it does", base: repoBase(), old: true, change: func(tip map[string]string) {
			tip["new.go"] = "// see " + aDecision + "\n"
		}, mend: MendWork, find: `new.go:1: a decision number, "` + aDecision + `"`},
		{name: "an entry of an exact form whose text stands and is no hit", base: withEntry(otherID), change: func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
		}},
		{name: "an entry of an exact form whose text is gone", base: withEntry(otherID), change: func(tip map[string]string) {
			tip["notes.md"] = "plain\n"
		}, mend: MendChief, find: `the allow-list's entry for "` + otherID + `" in notes.md matches nothing at the branch's commit`},
		{name: "a base whose files cannot be listed", base: repoBase(), setup: func(f *fixture) { f.spec.Repo = unlistedBase{f.repo} }, change: func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c.base, c.change)
			f.spec.OldIDForms = c.old
			f.spec.ScanList = scan.List{Decisions: []string{aDecisionID, "2026-03-01" + "-a-third"}, Codes: []string{aCode}}
			if c.setup != nil {
				c.setup(f)
			}
			rep := f.run(t)
			res := result(t, rep, CheckLeakScan)
			if res.Mend != c.mend || res.Passed != (c.mend == "") || !strings.Contains(res.Detail, c.find) {
				t.Fatalf("want mend %q and the sentence naming %q:%s\n%s", c.mend, c.find, describe(rep), output(t, res))
			}
		})
	}
}

// The gate's leak scan finds a private word, a ticket ID, a decision ID, and
// a statement ID with a character that draws nothing inside, each named with
// that character written as a question mark, and a word after such a
// character that parts it from a letter; a space inside a word hides it, as
// it parts two words. It finds a decision ID before a double hyphen too.
func TestTheGatesLeakScanFindsWhatACharacterThatDrawsNothingWouldHide(t *testing.T) {
	var lines, want []string
	add := func(line, kind, text string) {
		lines = append(lines, line)
		if kind != "" {
			want = append(want, fmt.Sprintf("new.md:%d: a %s, %q", len(lines), kind, text))
		}
	}
	for _, c := range []rune{0x200b, 0x200d, 0x00ad, 0xfe0f} {
		in := string(c)
		add("on zorb"+in+"lax", "private word", "zorb?lax")
		add("see qa-3f9"+in+"a1c2", "ticket ID", "qa-3f9?a1c2")
		add("as "+aDecisionID[:4]+in+aDecisionID[4:]+" says", "decision ID", aDecisionID[:4]+"?"+aDecisionID[4:])
		add("see "+aCode[:1]+in+aCode[1:]+"-3", "statement ID", aCode[:1]+"?"+aCode[1:]+"-3")
	}
	add("x"+string(rune(0x200b))+"zorblax", "private word", "zorblax")
	add("zorb lax", "", "")
	for _, after := range []string{"--why", "--", "---why"} {
		add(aDecisionID+after, "decision ID", aDecisionID)
	}
	f := newFixture(t, repoBase(), func(tip map[string]string) { tip["new.md"] = strings.Join(lines, "\n") + "\n" })
	f.spec.PrivateWords = []string{"zorblax"}
	f.spec.ScanList = scan.List{Decisions: []string{aDecisionID}, Codes: []string{aCode}}
	rep := f.run(t)
	res := result(t, rep, CheckLeakScan)
	out := output(t, res)
	var named []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "new.md:") {
			named = append(named, line)
		}
	}
	if res.Passed || res.Mend != MendWork || !reflect.DeepEqual(named, want) {
		t.Errorf("want the work's hits\n%s\nand the output file names\n%s:%s", strings.Join(want, "\n"), strings.Join(named, "\n"), describe(rep))
	}
}

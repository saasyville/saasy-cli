package scan

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The list's IDs are made up for these tests and built from parts at run
// time, so that no line of this file is one: the scan reads every later
// change of it too.
var (
	aDecisionID = "2026-01-31" + "-the-first-choice"
	aCode       = "ZO" + "RK"
)

// listed is a scanner of the list given, for a project that does not set
// old_id_forms.
func listed(t *testing.T, l List) *Scanner {
	t.Helper()
	s, err := New(Forms{Prefix: "qa", Words: []string{"zorblax"}, List: l})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTheOldNumberedFormsAreLookedForOnlyWhereTheKeyIsSet(t *testing.T) {
	line := "as " + decision + " says, see " + spec + ".4 and " + testName + "(t), qa-3f9a1c2 and zorblax"
	numbered := []Finding{{Decision, decision}, {Spec, spec + ".4"}, {TestName, testName}}
	always := []Finding{{Ticket, "qa-3f9a1c2"}, {Word, "zorblax"}}
	if got := listed(t, List{}).Line(line); !reflect.DeepEqual(got, always) {
		t.Errorf("old_id_forms left out: %v, want %v", got, always)
	}
	on, err := New(Forms{Prefix: "qa", Words: []string{"zorblax"}, OldIDForms: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := on.Line(line), append(numbered, always...); !reflect.DeepEqual(got, want) {
		t.Errorf("old_id_forms set: %v, want %v", got, want)
	}
}

func TestADecisionIDOfTheListIsFoundWholeInAnyCaseAndNeverInsideALongerID(t *testing.T) {
	other := "2026-02-01" + "-another-choice"
	s := listed(t, List{Decisions: []string{aDecisionID, other}})
	upper := strings.ToUpper(aDecisionID)
	for _, c := range []struct {
		name, line string
		want       []Finding
	}{
		{"an ID in prose", "as " + aDecisionID + " says", []Finding{{DecisionID, aDecisionID}}},
		{"an ID in a file's name", "decisions/" + aDecisionID + ".md", []Finding{{DecisionID, aDecisionID}}},
		{"an ID in capitals", "SEE " + upper + "!", []Finding{{DecisionID, upper}}},
		{"an ID between underscores", "_" + aDecisionID + "_", []Finding{{DecisionID, aDecisionID}}},
		{"an ID after a line feed's escape", `"\n` + aDecisionID + `"`, []Finding{{DecisionID, aDecisionID}}},
		{"an ID after a hyphen", "pre-" + aDecisionID, []Finding{{DecisionID, aDecisionID}}},
		{"an ID before a trailing hyphen", aDecisionID + "- and", []Finding{{DecisionID, aDecisionID}}},
		{"two IDs", other + ", " + aDecisionID, []Finding{{DecisionID, other}, {DecisionID, aDecisionID}}},
		{"an ID run on into a longer one", aDecisionID + "-and-more", nil},
		{"an ID run on by a hyphen and a letter of another script", aDecisionID + "-" + "é", nil},
		{"an ID with a letter of another script after it", aDecisionID + "é", nil},
		{"an ID after a letter", "x" + aDecisionID, nil},
		{"an ID after a digit", "1" + aDecisionID, nil},
		{"a part of an ID", "2026-01-31" + "-the-first", nil},
		{"another date", "2026-01-30" + "-the-first-choice", nil},
		{"a short name alone", "the-first-choice", nil},
	} {
		if got := s.Line(c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q found %v, want %v", c.name, c.line, got, c.want)
		}
	}
	// The list is matched in each line as written; the decoded pass of what a
	// publication would publish is the private words' alone.
	if got := s.Published("f", []byte("%20"+aDecisionID+" "+strings.Replace(aDecisionID, "-", "%2D", 1))); len(got) != 1 || got[0].Text != aDecisionID {
		t.Errorf("a publication's line: %v", got)
	}
	if got := listed(t, List{}).Line("as " + aDecisionID + " says"); got != nil {
		t.Errorf("an empty list finds %v", got)
	}
}

func TestAStatementIDOfAListedCodeIsFoundInItsTwoFormsAlone(t *testing.T) {
	s := listed(t, List{Codes: []string{aCode}})
	statement, cand := aCode+"-3", aCode+"-candidate-12"
	for _, c := range []struct {
		name, line string
		want       []Finding
	}{
		{"a statement ID", "as " + statement + " says", []Finding{{StatementID, statement}}},
		{"a candidate's ID", "new: " + cand + ".", []Finding{{StatementID, cand}}},
		{"a statement ID before a full stop and a digit", statement + ".1", []Finding{{StatementID, statement}}},
		{"a statement ID between underscores", "_" + statement + "_", []Finding{{StatementID, statement}}},
		{"a statement ID after an escape", `\n` + statement, []Finding{{StatementID, statement}}},
		{"the code alone", "the " + aCode + " area", nil},
		{"the code in lower case", strings.ToLower(statement), nil},
		{"a number with a leading zero", aCode + "-03", nil},
		{"the number zero", aCode + "-0", nil},
		{"a number run on into a letter", statement + "a", nil},
		{"a longer code", "X" + statement, nil},
		{"a code the list does not hold", "Q" + "Q-3", nil},
		{"a candidate with no number", aCode + "-candidate", nil},
		{"another word for a candidate", aCode + "-candidates-3", nil},
	} {
		if got := s.Line(c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q found %v, want %v", c.name, c.line, got, c.want)
		}
	}
}

func TestTheDecisionAndStatementFormsEachHaveOneTest(t *testing.T) {
	for s, want := range map[string]bool{
		aDecisionID: true, "2026-01-02-example1": true, "2026-02-30-x": false, "2026-1-02-x": false, "2026-01-02": false,
		"2026-01-02-": false, "2026-01-02-X": false, "2026-01-02-a--b": false, "2026-01-02-a-": false, "2026-01-02-a_b": false,
	} {
		if IsDecisionID(s) != want {
			t.Errorf("IsDecisionID(%q) = %v", s, !want)
		}
	}
	for s, want := range map[string]bool{
		aCode + "-3": true, aCode + "-candidate-3": true, "EX-123": true, aCode: false, aCode + "-": false, aCode + "-03": false,
		aCode + "-3a": false, "zork-3": false, aCode + "-candidate-": false, "-3": false, aCode + "-3 ": false,
	} {
		if IsStatementID(s) != want {
			t.Errorf("IsStatementID(%q) = %v", s, !want)
		}
	}
}

func TestTheListsFingerprintIsOverItsSortedEntriesEachOnALine(t *testing.T) {
	other := "2026-01-02" + "-a-choice"
	l := List{Decisions: []string{aDecisionID, other}, Codes: []string{aCode, "EXA"}}
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(other+"\n"+aDecisionID+"\n"+"EXA\n"+aCode+"\n")))
	if got := l.Fingerprint(); got != want || l.Len() != 4 {
		t.Errorf("the fingerprint %s of %d entries, want %s of 4", got, l.Len(), want)
	}
	if got, want := (List{}).Fingerprint(), fmt.Sprintf("%x", sha256.Sum256(nil)); got != want || (List{}).Len() != 0 {
		t.Errorf("an empty list's fingerprint %s, want %s", got, want)
	}
}

// A listed decision ID is a hit in a path as a publication reads it, a
// decision file's of a repository's own log among them, and on a line.
func TestAListedDecisionIDIsAHitInAPathAsAPublicationReadsItAndOnALine(t *testing.T) {
	other := "2026-01-02" + "-a-choice"
	s := listed(t, List{Decisions: []string{aDecisionID, other}, Codes: []string{aCode}})
	own := ".saasy/blueprints/decisions/" + aDecisionID + ".md"
	want := Hit{File: own, Line: 1, Finding: Finding{DecisionID, aDecisionID}}
	if got := s.Published(own, []byte(own)); !reflect.DeepEqual(got, []Hit{want}) {
		t.Errorf("the path of the repository's own decision: %v, want %v", got, want)
	}
	if got, want := s.Line("as "+aDecisionID+" says"), []Finding{{DecisionID, aDecisionID}}; !reflect.DeepEqual(got, want) {
		t.Errorf("a line naming it: %v, want %v", got, want)
	}
}

// An allow-list entry of an exact form, a decision ID's or a statement ID's,
// is stale only where its text no longer stands in its file at word edges,
// whatever the list holds; every other entry is held to a hit, as before.
func TestAnEntryOfAnExactFormIsStaleOnlyWhereItsTextIsGone(t *testing.T) {
	statement := aCode + "-3"
	upper := strings.ToUpper(aDecisionID)
	a, err := ParseAllowed([]byte(entry(aDecisionID, "a.md") + entry(statement, "a.md") + entry(upper, "b.md") +
		entry(aCode+"-candidate-4", "b.md") + entry("zorblax", "b.md") + entry(statement, "c.md") + entry(aDecisionID, "gone.md")))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"a.md": "from " + aDecisionID + " and " + statement + "\n",
		"b.md": "UPPER " + upper + "\nzorblaxes and " + aCode + "-candidate-4x\n",
		"c.md": "X" + statement + "\n",
	}
	for name, s := range map[string]*Scanner{"an empty list": listed(t, List{}), "a list holding both": listed(t, List{Decisions: []string{aDecisionID}, Codes: []string{aCode}})} {
		unmatched, err := s.Unmatched(a, func(file string) ([]byte, bool, error) {
			content, ok := files[file]
			return []byte(content), ok, nil
		})
		var stale []string
		for _, e := range unmatched {
			stale = append(stale, e.Text+" in "+e.File)
		}
		want := []string{aCode + "-candidate-4 in b.md", "zorblax in b.md", statement + " in c.md", aDecisionID + " in gone.md"}
		if err != nil || !reflect.DeepEqual(stale, want) {
			t.Errorf("%s: the stale entries %q, want %q (%v)", name, stale, want, err)
		}
	}
	for text, exact := range map[string]bool{aDecisionID: true, upper: true, statement: true, decision: true, spec: false, "zorblax": false, testName: false} {
		if (Entry{Text: text}).Exact() != exact {
			t.Errorf("%q in an exact form: %v", text, !exact)
		}
	}
}

func TestATextStandsInAFileOnlyAtWordEdges(t *testing.T) {
	for _, c := range []struct {
		content, text string
		stands        bool
	}{
		{"a " + aDecisionID + ".", aDecisionID, true},
		{"x" + aDecisionID + " and " + aDecisionID, aDecisionID, true},
		{"x" + aDecisionID, aDecisionID, false},
		{aDecisionID + "x", aDecisionID, false},
		{"_" + aDecisionID + "_", aDecisionID, true},
		{"", aDecisionID, false},
		{"anything", "", false},
	} {
		if Stands(c.content, c.text) != c.stands {
			t.Errorf("%q in %q stands: %v", c.text, c.content, !c.stands)
		}
	}
}

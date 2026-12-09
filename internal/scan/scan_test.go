package scan

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The forms are built from parts at run time, so that no line of this file is
// one: the scan reads every later change of it too. The project's prefix is a
// made-up one, and the private words are too.
var (
	decision = "D-" + "130"
	spec     = "S-" + "002"
	testName = "Test" + "S002_0_TheThing"
)

// scanner is a scanner of a project that sets old_id_forms.
func scanner(t *testing.T, words ...string) *Scanner {
	t.Helper()
	s, err := New(Forms{Prefix: "qa", Words: words, OldIDForms: true})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTheScanFindsEachFormAtWordEdgesAndEachPrivateWordInAnyCase(t *testing.T) {
	s := scanner(t, "zorblax", "a.person@example.com")
	for _, c := range []struct {
		name, line string
		want       []Finding
	}{
		{"a decision number", "as " + decision + " says", []Finding{{Decision, decision}}},
		{"a decision number in a file's name", decision + "-the-scan.md", []Finding{{Decision, decision}}},
		{"a spec number with its parts", "see " + spec + ".4.", []Finding{{Spec, spec + ".4"}}},
		{"a spec number before a part of letters", spec + ".x", []Finding{{Spec, spec}}},
		{"a test name opening with a spec number", "func " + testName + "(t", []Finding{{TestName, testName}}},
		{"a test name opening with a decision number", "Test" + "D130_Rows", []Finding{{TestName, "Test" + "D130_Rows"}}},
		{"a ticket ID of the project's prefix", "branch agent/a/qa-3f9a1c2-thing", []Finding{{Ticket, "qa-3f9a1c2"}}},
		{"an example's ticket ID", "ex-3f9a1c2", nil},
		{"another prefix's ticket ID", "zz-3f9a1c2", nil},
		{"a ticket-ID shape inside a longer hex run", "/tmp/qa-1234567890 and qa-3f9a1c2b", nil},
		{"a ticket-ID shape after a letter", "aqa-3f9a1c2", nil},
		{"a decision number with a fourth digit", decision + "0", nil},
		{"a decision number inside a word", "X" + decision, nil},
		{"a private word", "on zorblax today", []Finding{{Word, "zorblax"}}},
		{"a private word in another letter case", "on ZorBlax", []Finding{{Word, "ZorBlax"}}},
		{"a private word inside a longer word", "zorblaxes and unzorblax", nil},
		{"a private word that holds punctuation", "mail A.Person@example.com.", []Finding{{Word, "A.Person@example.com"}}},
		{"several, in their order", "zorblax " + spec + " " + decision, []Finding{{Word, "zorblax"}, {Spec, spec}, {Decision, decision}}},
		{"nothing", "a plain line of D- and S-12 and Test_", nil},
	} {
		if got := s.Line(c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q found %v, want %v", c.name, c.line, got, c.want)
		}
	}
	if got := scanner(t).File("x.go", []byte("one\n"+decision+"\n")); len(got) != 1 || got[0] != (Hit{File: "x.go", Line: 2, Finding: Finding{Decision, decision}}) {
		t.Errorf("a file's hit at its line: %v", got)
	}
	examples, err := New(Forms{Prefix: ExamplePrefix})
	if err != nil || len(examples.Line("ex-3f9a1c2")) != 0 {
		t.Errorf("the examples' prefix looks for no ticket ID: %v", err)
	}
}

// An escape's last letter or digit and an underscore join no word, so what
// follows a line feed written in a string, a slash written in a URL's path,
// or an underscore is found; a test name still runs through its underscores,
// and a letter or a digit before a form still hides it.
func TestAnEscapeOrAnUnderscoreBeforeAFormIsAWordsEdge(t *testing.T) {
	s := scanner(t, "zorblax")
	for _, c := range []struct {
		name, line string
		want       []Finding
	}{
		{"a ticket ID after a line feed's escape", `"\nqa-3f9a1c2"`, []Finding{{Ticket, "qa-3f9a1c2"}}},
		{"a ticket ID after a percent-encoded slash", "/branches/agent%2Fapi%2Fqa-3f9a1c2-thing", []Finding{{Ticket, "qa-3f9a1c2"}}},
		{"a ticket ID after a lowercase percent-encoding", "agent%2fqa-3f9a1c2", []Finding{{Ticket, "qa-3f9a1c2"}}},
		{"a decision number after a tab's escape", `"\t` + decision + `"`, []Finding{{Decision, decision}}},
		{"a decision number between underscores", "notes_" + decision + "_kept.md", []Finding{{Decision, decision}}},
		{"a decision number in Markdown's emphasis", "_" + decision + "_", []Finding{{Decision, decision}}},
		{"a spec number with its part before an underscore", spec + ".4_x", []Finding{{Spec, spec + ".4"}}},
		{"a decision number after a hex escape", `\x41` + decision, []Finding{{Decision, decision}}},
		{"a ticket ID after a four-digit escape", `\` + "u" + "00e9qa-3f9a1c2", []Finding{{Ticket, "qa-3f9a1c2"}}},
		{"a ticket ID after an eight-digit escape", `\U0001F600qa-3f9a1c2`, []Finding{{Ticket, "qa-3f9a1c2"}}},
		{"a private word after a line feed's escape", `"\nzorblax"`, []Finding{{Word, "zorblax"}}},
		{"a private word between underscores", "a_ZORBLAX_b", []Finding{{Word, "ZORBLAX"}}},
		{"a private word before an escape", `zorblax\n`, []Finding{{Word, "zorblax"}}},
		{"a test name opening with a spec number after an escape", `\n` + testName + "_Rows(t", []Finding{{TestName, testName + "_Rows"}}},
		{"a test name after an underscore", "_" + testName, []Finding{{TestName, testName}}},
		{"a ticket ID after a letter", "xqa-3f9a1c2", nil},
		{"a decision number after a digit", "1" + decision, nil},
		{"a ticket ID after a percent sign and one hex digit", "%2qa-3f9a1c2", nil},
		{"a private word inside a longer word after an escape", `\nzorblaxes`, nil},
	} {
		if got := s.Line(c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q found %v, want %v", c.name, c.line, got, c.want)
		}
	}
}

func TestPrivateWordsAreHeldToWhatTheScanCanFind(t *testing.T) {
	for name, c := range map[string]struct {
		words []string
		want  string
	}{
		"an empty word":                {[]string{""}, "empty word"},
		"a word with a line break":     {[]string{"two\nlines"}, "line break"},
		"a word with a line separator": {[]string{"two\xe2\x80\xa8lines"}, "line break"},
		"one word twice in two cases":  {[]string{"zorblax", "ZORBLAX"}, "one word twice"},
	} {
		if _, err := New(Forms{Prefix: "qa", Words: c.words}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
	if err := CheckWords([]string{"zorblax", "two words", "x"}); err != nil {
		t.Errorf("words of one or more characters on one line: %v", err)
	}
}

// entry is one [[entry]] table of an allow-list.
func entry(text, file string) string {
	return fmt.Sprintf("[[entry]]\ntext = %q\nfile = %q\nwhy = \"kept\"\n", text, file)
}

func TestTheAllowListPassesAHitByItsExactTextInItsOwnFile(t *testing.T) {
	a, err := ParseAllowed([]byte(entry(decision, "a.go") + entry("zorblax", "b.md")))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		hit  Hit
		pass bool
	}{
		{Hit{File: "a.go", Finding: Finding{Decision, decision}}, true},
		{Hit{File: "c.go", Finding: Finding{Decision, decision}}, false},
		{Hit{File: "a.go", Finding: Finding{Decision, decision + "x"}}, false},
		{Hit{File: "b.md", Finding: Finding{Word, "ZORBLAX"}}, false},
		{Hit{File: AllowFile, Finding: Finding{Word, "zorblax"}}, true},
	} {
		if got := a.Passes(c.hit); got != c.pass {
			t.Errorf("%+v passes %v, want %v", c.hit, got, c.pass)
		}
	}
	files := map[string]string{"a.go": "// " + decision + "\n", "b.md": "zorblaxes\n"}
	unmatched, err := scanner(t, "zorblax").Unmatched(a, func(file string) ([]byte, bool, error) {
		content, ok := files[file]
		return []byte(content), ok, nil
	})
	if err != nil || len(unmatched) != 1 || unmatched[0].File != "b.md" {
		t.Errorf("an entry matching nothing in its file: %v, %v", unmatched, err)
	}
	delete(files, "a.go")
	if unmatched, _ := scanner(t, "zorblax").Unmatched(a, func(file string) ([]byte, bool, error) {
		content, ok := files[file]
		return []byte(content), ok, nil
	}); len(unmatched) != 2 {
		t.Errorf("an entry whose file is gone matches nothing: %v", unmatched)
	}
}

func TestAnAllowListThatDoesNotParseIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"not TOML":                {"[[entry]\n", "does not parse as the allow-list"},
		"no why":                  {"[[entry]]\ntext = \"x\"\nfile = \"a.go\"\n", "needs text, file, and why"},
		"an unknown key":          {entry("x", "a.go") + "line = 3\n", "does not have, entry.line"},
		"a key in capitals":       {"[[entry]]\nTEXT = \"x\"\nfile = \"a.go\"\nwhy = \"w\"\n", "capitals"},
		"a folder's pattern":      {entry("x", "../a.go"), "not a file's path"},
		"a path not clean":        {entry("x", "a//b.go"), "not a file's path"},
		"one text twice in one":   {entry("x", "a.go") + entry("x", "a.go"), "entries 1 and 2"},
		"the allow-list itself":   {entry("x", AllowFile), "the allow-list itself"},
		"a text with a line feed": {entry("x\ny", "a.go"), "line break"},
	} {
		if _, err := ParseAllowed([]byte(c.text)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
	if a, err := ParseAllowed(nil); err != nil || len(a.Entries) != 0 {
		t.Errorf("an empty list: %+v, %v", a, err)
	}
}

// What a publication would publish is read as bytes, a binary file's among
// them, and a private word written with an encoded or escaped character is
// found once the line is decoded; one the plain read finds is said once; an
// ID form in the decoded line is the plain read's alone.
func TestAPublicationsFileIsReadAsBytesAndItsPrivateWordsDecoded(t *testing.T) {
	s := scanner(t, "a.person@example.com", "zorblax")
	at, slash := "@", `\`
	word := func(text string) Hit { return Hit{File: "f", Line: 1, Finding: Finding{Word, text}} }
	for _, c := range []struct {
		name, content string
		want          []Hit
	}{
		{"a binary file", "\x00\x01PNG\x00zorblax\xff\xfe\n", []Hit{word("zorblax")}},
		{"a percent-encoded at sign", "mailto:a.person%40example.com", []Hit{word("a.person" + at + "example.com")}},
		{"a hex escape", `"a.person` + slash + `x40example.com"`, []Hit{word("a.person" + at + "example.com")}},
		{"a four-digit escape", `"a.person` + slash + `u0040example.com"`, []Hit{word("a.person" + at + "example.com")}},
		{"a line feed escaped before a word", `x` + slash + `nzorblax`, []Hit{word("zorblax")}},
		{"the word written plainly and encoded", "zorblax a.person%40example.com", []Hit{word("zorblax"), word("a.person" + at + "example.com")}},
		{"an ID decoded is not found again", "%20" + decision, []Hit{{File: "f", Line: 1, Finding: Finding{Decision, decision}}}},
		{"nothing", "%zz " + slash + "x4 " + slash + "u12", nil},
	} {
		if got := s.Published("f", []byte(c.content)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	if got := Decoded("%41" + slash + "x42" + slash + "u0043" + slash + "U00000044" + slash + "t%4"); got != "ABCD\t%4" {
		t.Errorf("Decoded = %q", got)
	}
}

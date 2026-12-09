package scan

import (
	"reflect"
	"strings"
	"testing"
)

// The characters that draw nothing these tests write inside a form, each
// built from its number at run time, so that no line of this file holds one:
// a zero-width space, a zero-width joiner, a word joiner, a soft hyphen, a
// byte-order mark, a variation selector, a control character, and two of
// them side by side.
var drawNothing = map[string]string{
	"a zero-width space":       string(rune(0x200b)),
	"a zero-width joiner":      string(rune(0x200d)),
	"a word joiner":            string(rune(0x2060)),
	"a soft hyphen":            string(rune(0x00ad)),
	"a byte-order mark":        string(rune(0xfeff)),
	"a variation selector":     string(rune(0xfe0f)),
	"a control character":      "\x01",
	"two of them side by side": string(rune(0x200b)) + string(rune(0x00ad)),
}

// unseenScanner is a scanner of a made-up prefix, private word, decision, and
// code.
func unseenScanner(t *testing.T) *Scanner {
	t.Helper()
	s, err := New(Forms{Prefix: "qa", Words: []string{"zorblax"}, OldIDForms: true, List: List{Decisions: []string{aDecisionID}, Codes: []string{aCode}}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A private word, a ticket ID, a decision ID, a statement ID, and an old
// numbered form with a character that draws nothing inside are each found,
// the text of the finding the line's as written, the character among it.
func TestACharacterThatDrawsNothingInsideAWordOrAnIDIsSkipped(t *testing.T) {
	s := unseenScanner(t)
	for name, c := range drawNothing {
		for _, form := range []struct {
			kind, text string
		}{
			{Word, "zorb" + c + "lax"},
			{Word, "Z" + c + "ORBLAX"},
			{Ticket, "qa-3f9" + c + "a1c2"},
			{Ticket, "q" + c + "a" + c + "-" + c + "3f9a1c2"},
			{DecisionID, "2026" + c + "-01-31" + "-the-first-choice"},
			{DecisionID, strings.Replace(aDecisionID, "first", "fi"+c+"rst", 1)},
			{StatementID, aCode[:1] + c + aCode[1:] + "-3"},
			{StatementID, aCode + "-candidate-1" + c + "2"},
			{Decision, decision[:3] + c + decision[3:]},
		} {
			want := []Finding{{form.kind, form.text}}
			if got := s.Line("see " + form.text + "."); !reflect.DeepEqual(got, want) {
				t.Errorf("%s inside %q: found %q, want %q", name, form.text, got, want)
			}
		}
	}
}

// A space parts two words, whatever its width; where a match starts and ends
// is judged on the line as written, so a character that draws nothing between
// a letter and a form leaves the form found at its edge, and is never part of
// a finding's text outside it; one between a decision ID and a hyphen after
// it, or between that hyphen and a word, ends the ID there; letters that only
// look alike are no match.
func TestASpaceIsNeverSkippedAndAMatchsEdgesAreTheLineAsWritten(t *testing.T) {
	s := unseenScanner(t)
	zwsp, filler := string(rune(0x200b)), string(rune(0x3164))
	for _, c := range []struct {
		name, line string
		want       []Finding
	}{
		{"a space inside a word", "zorb lax", nil},
		{"a no-break space inside a word", "zorb" + string(rune(0x00a0)) + "lax", nil},
		{"an en space inside a ticket ID", "qa-3f9" + string(rune(0x2002)) + "a1c2", nil},
		{"a line separator inside a word", "zorb" + string(rune(0x2028)) + "lax", nil},
		{"a character that draws nothing between a letter and a word", "x" + zwsp + "zorblax", []Finding{{Word, "zorblax"}}},
		{"a character that draws nothing between a word and a letter", "zorblax" + zwsp + "es", []Finding{{Word, "zorblax"}}},
		{"a Hangul filler between a letter and a word", "x" + filler + "zorblax", []Finding{{Word, "zorblax"}}},
		{"a character that draws nothing before a word", zwsp + "zorblax" + zwsp, []Finding{{Word, "zorblax"}}},
		{"a character that draws nothing between a letter and a ticket ID", "x" + zwsp + "qa-3f9a1c2", []Finding{{Ticket, "qa-3f9a1c2"}}},
		{"a character that draws nothing between a ticket ID and a hex digit", "qa-3f9a1c2" + zwsp + "b", []Finding{{Ticket, "qa-3f9a1c2"}}},
		{"a character that draws nothing between a decision ID and a letter", aDecisionID + zwsp + "s", []Finding{{DecisionID, aDecisionID}}},
		{"a character that draws nothing between a statement ID and a digit", "x" + zwsp + aCode + "-3" + zwsp + "4b", []Finding{{StatementID, aCode + "-3"}}},
		{"a character that draws nothing between a decision ID and a hyphen and a word", aDecisionID + zwsp + "-and-more", []Finding{{DecisionID, aDecisionID}}},
		{"a character that draws nothing between a decision ID's hyphen after it and a word", aDecisionID + "-" + zwsp + "more", []Finding{{DecisionID, aDecisionID}}},
		{"a character that draws nothing inside a decision ID run on into a longer one", strings.Replace(aDecisionID, "first", "fi"+zwsp+"rst", 1) + "-and-more", nil},
		{"a word whose letters run on as written", "zorb" + zwsp + "laxes", nil},
		{"a letter that only looks alike", "zorbl" + string(rune(0x0430)) + "x", nil},
		{"a code alone with a character inside", aCode[:2] + zwsp + aCode[2:] + " area", nil},
	} {
		if got := s.Line(c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q found %q, want %q", c.name, c.line, got, c.want)
		}
	}
}

// A line of many starts in one run, capitals each parted as written by a
// character that draws nothing, or old test names joined by their
// underscores, is read no further than a bound from each start: what the
// matcher reads grows with the line's length, never its square. A test name
// longer than the bound is found by its first maxTestName bytes.
func TestALineOfManyStartsInOneRunIsReadABoundFromEach(t *testing.T) {
	s := unseenScanner(t)
	read := 0
	tally = func(n int) { read += n }
	t.Cleanup(func() { tally = func(int) {} })
	const starts = 2000
	for _, c := range []struct {
		name, part string
		bound      int
	}{
		{"capitals each parted by a character that draws nothing", "A" + string(rune(0x200b)), len(aCode) + 1},
		{"old test names joined by their underscores", "Test" + "D130_", maxTestName},
	} {
		read = 0
		line := strings.Repeat(c.part, starts)
		found := s.Line(line)
		if read == 0 || read > starts*c.bound {
			t.Errorf("%s: the matcher read %d bytes from %d starts, want no more than %d from each", c.name, read, starts, c.bound)
		}
		if c.bound == maxTestName && (len(found) != starts || found[0] != Finding{TestName, line[:maxTestName]}) {
			first := Finding{}
			if len(found) > 0 {
				first = found[0]
			}
			t.Errorf("%s: %d findings, want %d; the first a %s of %d bytes, want %d", c.name, len(found), starts, first.Kind, len(first.Text), maxTestName)
		}
	}
}

// A private word the charter writes with a character that draws nothing
// inside is found by what it draws, with or without the character; one made
// only of characters the scan skips could never be found, and is refused, as
// is one that is another word once those are taken out.
func TestAPrivateWordIsHeldToTheCharactersItDraws(t *testing.T) {
	shy := string(rune(0x00ad))
	s, err := New(Forms{Prefix: "qa", Words: []string{"zorb" + shy + "lax"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"zorblax", "ZORB" + shy + "LAX", "zor" + string(rune(0x200b)) + "blax"} {
		if got := s.Line("on " + line); !reflect.DeepEqual(got, []Finding{{Word, line}}) {
			t.Errorf("%q: found %q", line, got)
		}
	}
	for _, word := range []string{shy, string(rune(0x200b)) + string(rune(0xfe0f))} {
		if err := CheckWords([]string{word}); err == nil || !strings.Contains(err.Error(), "holds no character that draws something") {
			t.Errorf("%q: %v", word, err)
		}
	}
	if err := CheckWords([]string{"zorblax", "ZORB" + shy + "LAX"}); err == nil || !strings.Contains(err.Error(), "one word twice") {
		t.Errorf("one word twice, once with a character that draws nothing inside: %v", err)
	}
}

// A decision ID followed by a double hyphen, as a dash typed as two hyphens
// or a heading's anchor writes one, is found: no ID holds one.
func TestADecisionIDBeforeADoubleHyphenIsFound(t *testing.T) {
	s := listed(t, List{Decisions: []string{aDecisionID}})
	for _, line := range []string{
		aDecisionID + "--why",
		"see " + aDecisionID + "--",
		aDecisionID + "---why",
		"#" + strings.ToUpper(aDecisionID) + "--the-reason",
	} {
		text := aDecisionID
		if strings.HasPrefix(line, "#") {
			text = strings.ToUpper(aDecisionID)
		}
		if got := s.Line(line); !reflect.DeepEqual(got, []Finding{{DecisionID, text}}) {
			t.Errorf("%q found %q", line, got)
		}
	}
	for _, line := range []string{aDecisionID + "-why", "2026-01-31" + "-the--first-choice"} {
		if got := s.Line(line); got != nil {
			t.Errorf("%q found %q", line, got)
		}
	}
}

// At a publication's push a character that draws nothing written as an
// escape inside a word or an ID is skipped as the character is: a backslash
// escape, or a percent-encoded or hex-escaped run of its UTF-8 bytes. An
// escape of a character that draws something, or of a space, is not written
// out inside an ID.
func TestAPublicationSkipsAnEscapedCharacterThatDrawsNothingInsideAWordOrAnID(t *testing.T) {
	s := unseenScanner(t)
	slash := `\`
	zwsp := slash + "u" + "200b"
	hit := func(kind, text string) []Hit { return []Hit{{File: "f", Line: 1, Finding: Finding{kind, text}}} }
	written := string(rune(0x200b))
	for _, c := range []struct {
		name, content string
		want          []Hit
	}{
		{"a private word", `"zorb` + zwsp + `lax"`, hit(Word, "zorb"+written+"lax")},
		{"a ticket ID", `"qa-3f9` + zwsp + `a1c2"`, hit(Ticket, "qa-3f9"+written+"a1c2")},
		{"a decision ID", `"2026` + zwsp + `-01-31-the-first-choice"`, hit(DecisionID, "2026"+written+"-01-31-the-first-choice")},
		{"a statement ID", `"` + aCode[:1] + zwsp + aCode[1:] + `-3"`, hit(StatementID, aCode[:1]+written+aCode[1:]+"-3")},
		{"an eight-digit escape", "qa-3f9" + slash + "U0000" + "00ad" + "a1c2", hit(Ticket, "qa-3f9"+string(rune(0x00ad))+"a1c2")},
		{"a percent-encoded run of bytes", "qa-3f9%E2%80%8Ba1c2", hit(Ticket, "qa-3f9"+written+"a1c2")},
		{"a hex-escaped run of bytes", "qa-3f9" + slash + "xe2" + slash + "x80" + slash + "x8ba1c2", hit(Ticket, "qa-3f9"+written+"a1c2")},
		{"a percent-encoded control character", "qa-3f9%01a1c2", hit(Ticket, "qa-3f9\x01a1c2")},
		{"an escaped space", "qa-3f9" + slash + "u0020a1c2", nil},
		{"an escaped line feed", "qa-3f9" + slash + "na1c2", nil},
		{"an escaped letter", "qa-3f9" + slash + "u0061" + "1c2", nil},
		{"a run of bytes that is no character", "qa-3f9%E2%80a1c2", nil},
	} {
		if got := s.Published("f", []byte(c.content)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q found %+v, want %+v", c.name, c.content, got, c.want)
		}
	}
}

package ticket

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// unseenClasses are the classes of character a public line refuses beside
// the controls of old, each by its first and last code point: what draws
// nothing or moves what is drawn (cli.Unseen), and every space but the ASCII
// one.
var unseenClasses = []struct {
	name   string
	lo, hi rune
}{
	{"a C0 control", 0x00, 0x1f},
	{"DEL", 0x7f, 0x7f},
	{"a C1 control", 0x80, 0x9f},
	{"a no-break space", 0xa0, 0xa0},
	{"a soft hyphen", 0xad, 0xad},
	{"an unassigned code point", 0x378, 0x379},
	{"the combining grapheme joiner", 0x34f, 0x34f},
	{"the Arabic letter mark", 0x61c, 0x61c},
	{"the Hangul choseong and jungseong fillers", 0x115f, 0x1160},
	{"the Ogham space mark", 0x1680, 0x1680},
	{"Khmer's inherent vowels", 0x17b4, 0x17b5},
	{"the Mongolian variation selectors and vowel separator", 0x180b, 0x180f},
	{"the spaces of typesetting", 0x2000, 0x200a},
	{"the zero-width characters", 0x200b, 0x200d},
	{"the direction marks", 0x200e, 0x200f},
	{"the line and paragraph separators", 0x2028, 0x2029},
	{"the direction embeddings and overrides", 0x202a, 0x202e},
	{"the narrow no-break space", 0x202f, 0x202f},
	{"the medium mathematical space", 0x205f, 0x205f},
	{"the word joiner and the invisible operators", 0x2060, 0x2064},
	{"a default-ignorable unassigned code point", 0x2065, 0x2065},
	{"the direction isolates", 0x2066, 0x2069},
	{"the blank Braille pattern", 0x2800, 0x2800},
	{"the ideographic space", 0x3000, 0x3000},
	{"the Hangul filler", 0x3164, 0x3164},
	{"private use", 0xe000, 0xf8ff},
	{"the variation selectors", 0xfe00, 0xfe0f},
	{"the byte-order mark", 0xfeff, 0xfeff},
	{"the halfwidth Hangul filler", 0xffa0, 0xffa0},
	{"the default-ignorable specials", 0xfff0, 0xfff8},
	{"the interlinear annotation characters", 0xfff9, 0xfffb},
	{"the tag characters", 0xe0000, 0xe007f},
	{"the supplementary variation selectors", 0xe0100, 0xe01ef},
	{"the last default-ignorable code points", 0xe01f0, 0xe0fff},
}

// lineWith is a public line holding r inside it.
func lineWith(r rune) string { return "Added a" + string(r) + "line." }

// schemaTakes reports whether the records' schema alone, and not Validate,
// takes a version 6 task whose public line's text is text.
func schemaTakes(t *testing.T, text string) bool {
	t.Helper()
	x := validTicket()
	x.PublicLine = PublicLine{Text: text, Kind: "added"}
	x.Normalize()
	raw, err := json.Marshal(&x)
	if err != nil {
		t.Fatal(err)
	}
	_, err = readAt(kindTicket, raw, ticketSteps)
	return err == nil
}

// A task's public line is its text and its kind, both or neither: the text
// one line, not empty, of at most 72 characters, with no control character
// (and no other character that draws nothing, whose rows are
// TestThePublicLineHoldsNoCharacterThatDrawsNothingNorAnEdgeSpace), and the
// kind one of the seven; its track a track ID's form. A note takes neither.
// The rows through the filing's flags are
// TestTheLineIsRequiredWhereTheMirrorPublishes.
func TestThePublicLineAndTheTrackAreHeldToTheirRules(t *testing.T) {
	t.Parallel()
	line := func(text, kind string) func(*Ticket) {
		return func(x *Ticket) { x.PublicLine = PublicLine{Text: text, Kind: kind} }
	}
	for _, c := range []struct {
		name   string
		mutate func(*Ticket)
		want   string
	}{
		{"an empty line", line("  ", "added"), "the public line is empty"},
		{"two lines", line("Added the thing.\nAnd another.", "added"), "holds a line break or another control character"},
		{"a control character", line("Added the \x1b[31mthing.", "added"), "holds a line break or another control character"},
		{"a line separator", line("Added the"+string(rune(0x2028))+"thing.", "added"), "holds a line break or another control character"},
		{"73 characters", line(strings.Repeat("x", 73), "added"), "the public line is 73 characters, and it is at most 72"},
		{"an unknown kind", line("Added the thing.", "feature"), `the public line's kind "feature" is not one of added, changed, fixed, removed, deprecated, security, internal`},
		{"the text without the kind", line("Added the thing.", ""), "the public line's text is given without its kind"},
		{"the kind without the text", line("", "fixed"), `the public line's kind "fixed" is given without its text`},
		{"a note's line", func(x *Ticket) { x.Type, x.Status = TypeNote, StatusOpen; line("Added the thing.", "added")(x) }, "a public line and a track are a task's"},
		{"a note's track", func(x *Ticket) { x.Type, x.Status, x.Track = TypeNote, StatusOpen, "daily" }, "a public line and a track are a task's"},
		{"a track in capitals", func(x *Ticket) { x.Track = "Build-Out" }, `track "Build-Out" is not a track's ID`},
		{"a track with two hyphens", func(x *Ticket) { x.Track = "build--out" }, "is not a track's ID"},
		{"a track past 64 characters", func(x *Ticket) { x.Track = strings.Repeat("a", 65) }, "is not a track's ID"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			x := validTicket()
			c.mutate(&x)
			if err := x.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("want an error holding %q, got %v", c.want, err)
			}
		})
	}
	for _, kind := range PublicKinds {
		x := validTicket()
		x.PublicLine, x.Track = PublicLine{Text: strings.Repeat("é", 72), Kind: kind}, "build-out"
		if err := x.Validate(); err != nil {
			t.Errorf("a line of 72 characters of kind %s: %v", kind, err)
		}
	}
}

// A public line holds no character that draws nothing or moves what is
// drawn, and no space but the ASCII one, which neither begins nor ends it:
// each class is refused at its first and its last code point, its refusal
// naming the character by its number and its place and never holding it
// raw, and so is a byte that is no character; a line with an inner space
// and letters past ASCII is taken. A stored record holding such a line is
// refused at its read. The rows through create and update are
// TestTheLinesCharactersAreRefusedAtCreateAndUpdate.
func TestThePublicLineHoldsNoCharacterThatDrawsNothingNorAnEdgeSpace(t *testing.T) {
	t.Parallel()
	stored := func(text string) error {
		x := validTicket()
		x.PublicLine = PublicLine{Text: text, Kind: "added"}
		x.Normalize()
		raw, err := json.Marshal(&x)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ValidateTicketJSON(raw)
		return err
	}
	for _, c := range unseenClasses {
		for _, r := range []rune{c.lo, c.hi} {
			text := lineWith(r)
			err := CheckPublicLine(text)
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%U at character 8", r)) || strings.ContainsRune(err.Error(), r) {
				t.Errorf("%s, %U: %v", c.name, r, err)
			}
			if stored(text) == nil {
				t.Errorf("%s, %U: a stored record holding it was read", c.name, r)
			}
		}
	}
	for name, c := range map[string]struct{ text, want string }{
		"a leading space":             {" Added a line.", "a space at character 1"},
		"a trailing space":            {"Added a line. ", "a space at character 14, its last"},
		"a byte that is no character": {"Added a \xff line.", `the byte \xff at character 9, which is no character`},
	} {
		if err := CheckPublicLine(c.text); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error holding %q", name, err, c.want)
		}
		if name != "a byte that is no character" && stored(c.text) == nil {
			t.Errorf("%s: a stored record holding it was read", name)
		}
	}
	for _, text := range []string{"Gave the café's menu a résumé", "Fixed it", "A"} {
		if err := CheckPublicLine(text); err != nil || stored(text) != nil {
			t.Errorf("%q: %v, %v", text, err, stored(text))
		}
	}
}

// A public line is empty where it is "" or ASCII spaces alone. One of other
// spaces alone, each a character strings.TrimSpace takes away, is not called
// empty: its first character is named by its number at its place, as in any
// line, and never printed.
func TestALineOfOtherSpacesAloneIsNamedAndNotCalledEmpty(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", " ", "   "} {
		if err := CheckPublicLine(text); err == nil || !strings.Contains(err.Error(), "the public line is empty") {
			t.Errorf("%q: %v, want it called empty", text, err)
		}
	}
	for _, r := range []rune{0x09, 0xa0, 0x2000, 0x200a, 0x2028, 0x3000} {
		for _, text := range []string{string(r), string(r) + string(r), " " + string(r) + " "} {
			at := strings.IndexRune(text, r) + 1
			err := CheckPublicLine(text)
			if err == nil || strings.Contains(err.Error(), "empty") || !strings.Contains(err.Error(), fmt.Sprintf("%U at character %d", r, at)) || strings.ContainsRune(err.Error(), r) {
				t.Errorf("%U in %q: %v, want it named at character %d", r, text, err, at)
			}
		}
	}
}

// The schema's public_line.text says what CheckPublicLine says: the two
// agree on each refused class's first and last code points, on a neighbour
// of each on either side that is taken, on a leading, a trailing, and an
// inner space, and on a line of 72 characters and one of 73; and the schema's
// two patterns agree with it on every code point.
func TestTheSchemaRefusesThePublicLinesCheckPublicLineRefuses(t *testing.T) {
	t.Parallel()
	agree := func(what, text string) {
		t.Helper()
		if took, schema := CheckPublicLine(text) == nil, schemaTakes(t, text); took != schema {
			t.Errorf("%s: CheckPublicLine takes it %v, the schema %v", what, took, schema)
		}
	}
	surrogate := func(r rune) bool { return r >= 0xd800 && r <= 0xdfff }
	for _, c := range unseenClasses {
		for _, r := range []rune{c.lo, c.hi} {
			if CheckPublicLine(lineWith(r)) == nil {
				t.Errorf("%s, %U: taken", c.name, r)
			}
			agree(fmt.Sprintf("%s, %U", c.name, r), lineWith(r))
		}
		// The nearest taken code point on each side, where there is one.
		for r := c.lo - 1; r >= 0; r-- {
			if !surrogate(r) && CheckPublicLine(lineWith(r)) == nil {
				agree(fmt.Sprintf("%s's neighbour below, %U", c.name, r), lineWith(r))
				break
			}
		}
		for r := c.hi + 1; r <= unicode.MaxRune; r++ {
			if !surrogate(r) && CheckPublicLine(lineWith(r)) == nil {
				agree(fmt.Sprintf("%s's neighbour above, %U", c.name, r), lineWith(r))
				break
			}
		}
	}
	for name, text := range map[string]string{
		"a leading space":        " Added a line.",
		"a trailing space":       "Added a line. ",
		"an inner space":         "Added a line.",
		"72 characters":          strings.Repeat("é", 72),
		"73 characters":          strings.Repeat("é", 73),
		"one character":          "A",
		"one space":              " ",
		"a no-break space alone": string(rune(0xa0)),
	} {
		agree(name, text)
	}

	// Every code point, through the schema's own patterns.
	var schema struct {
		Properties struct {
			PublicLine struct {
				Properties struct {
					Text struct {
						Pattern string
						Not     struct{ Pattern string }
					}
				}
			} `json:"public_line"`
		}
	}
	raw, err := schemaFS.ReadFile("schema/" + schemaFiles[kindTicket][SchemaVersion])
	if err != nil || json.Unmarshal(raw, &schema) != nil {
		t.Fatalf("the schema: %v", err)
	}
	text := schema.Properties.PublicLine.Properties.Text
	taken, refused := regexp.MustCompile(text.Pattern), regexp.MustCompile(text.Not.Pattern)
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if surrogate(r) {
			continue
		}
		line := "a" + string(r) + "b"
		if checked, patterns := CheckPublicLine(line) == nil, taken.MatchString(line) && !refused.MatchString(line); checked != patterns {
			t.Errorf("%U: CheckPublicLine takes it %v, the schema's patterns %v", r, checked, patterns)
		}
	}
	if !utf8.ValidString(text.Pattern) || text.Not.Pattern == "" {
		t.Errorf("the schema's patterns: %q, %q", text.Pattern, text.Not.Pattern)
	}
}

// The schema takes public_line and track in place at version 6, each left
// out when unset, and refuses a line with a part missing or one more, a kind
// of no name, a text that is not one line or is past 72 characters, and a
// track that is no text; `ticket get` shows the line with its kind, and the
// track.
func TestTheSchemaTakesThePublicLineAndTheTrackInPlace(t *testing.T) {
	t.Parallel()
	plain := validTicket()
	plain.Normalize()
	raw, err := Encode(&plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateTicketJSON(raw); err != nil || bytes.Contains(raw, []byte("public_line")) || bytes.Contains(raw, []byte(`"track"`)) {
		t.Errorf("a ticket with neither: %v\n%s", err, raw)
	}
	x := validTicket()
	x.PublicLine, x.Track = PublicLine{Text: "Added a line to every published ticket.", Kind: "added"}, "build-out"
	x.Normalize()
	raw, err = Encode(&x)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ValidateTicketJSON(raw)
	if err != nil || back.PublicLine != x.PublicLine || back.Track != "build-out" || back.SchemaVersion != SchemaVersion || SchemaVersion != 8 {
		t.Fatalf("a ticket with both: %+v, %v\n%s", back, err, raw)
	}
	// The line as its record writes it, put back in other shapes.
	written := []byte(`"public_line": {` + "\n" + `    "text": "Added a line to every published ticket.",` + "\n" + `    "kind": "added"` + "\n  }")
	as := func(object string) []byte { return bytes.Replace(raw, written, []byte(`"public_line": `+object), 1) }
	for name, broken := range map[string][]byte{
		"a line with no kind":    as(`{"text": "Added a line to every published ticket."}`),
		"a line with no text":    as(`{"kind": "added"}`),
		"a line with a third":    as(`{"text": "Added a line.", "kind": "added", "issue": 7}`),
		"a kind of no name":      as(`{"text": "Added a line.", "kind": "feature"}`),
		"a line of two lines":    as(`{"text": "Added a line\nand another.", "kind": "added"}`),
		"a line separator":       as(`{"text": "Added a line` + string(rune(0x2028)) + `and another.", "kind": "added"}`),
		"a line past 72":         as(`{"text": "` + strings.Repeat("x", 73) + `", "kind": "added"}`),
		"a track that is a list": bytes.Replace(raw, []byte(`"track": "build-out"`), []byte(`"track": ["build-out"]`), 1),
	} {
		if bytes.Equal(broken, raw) {
			t.Fatalf("%s: the replacement did not apply:\n%s", name, raw)
		}
		if _, err := ValidateTicketJSON(broken); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	var shown bytes.Buffer
	printTicket(&shown, cli.Palette{}, &x, nil, nil)
	if !strings.Contains(shown.String(), "  line      Added a line to every published ticket.  (added, its public commit's message)\n") || !strings.Contains(shown.String(), "  track     build-out\n") {
		t.Errorf("ticket get:\n%s", shown.String())
	}
}

package charter

import (
	"fmt"
	"strings"
	"testing"
)

// What the Chief is shown before a push is allowed is never cut, and two
// lines that differ never print alike. The characters that cannot be seen
// are written here by their numbers, so that this file holds none.
func TestALineIsShownWholeAndWithNothingHidden(t *testing.T) {
	long := strings.Repeat(" ", 400) + "[builders.web]"
	with := func(r rune) string { return "a" + string(r) + "b" }
	for in, want := range map[string]string{
		"plain = \"text\"": "plain = \"text\"",
		long:               long,
		with('\t'):         `a\u{0009}b`,
		with(0x200b):       `a\u{200b}b`,
		with(0x202e):       `a\u{202e}b`,
		with(0x00a0):       `a\u{00a0}b`,
		with(0x1b) + "[2K": `a\u{001b}b[2K`,
		"a\xffb":           `a\xffb`,
		`a\u{200b}b`:       `a\\u{200b}b`,
		with(0x00e9):       "a" + string(rune(0x00e9)) + "b",
		with(0x4e16):       "a" + string(rune(0x4e16)) + "b",
	} {
		if got := whole(in); got != want {
			t.Errorf("whole(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestTheLinesThatGoAndComeAreAllListed(t *testing.T) {
	lines := func(prefix string, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "%s %d\n", prefix, i)
		}
		return b.String()
	}
	t.Run("only what changed, in order", func(t *testing.T) {
		got := lineDiff([]byte("a\nb\nc\nd\n"), []byte("a\nx\nc\ny\nd\n"))
		if want := "- b|+ x|+ y"; strings.Join(got, "|") != want {
			t.Errorf("lineDiff = %q; want %q", strings.Join(got, "|"), want)
		}
		if got := lineDiff([]byte("a\nb\n"), []byte("a\nb\n")); len(got) != 0 {
			t.Errorf("the same text: %q", got)
		}
		if got := lineDiff(nil, []byte("a\nb\n")); strings.Join(got, "|") != "+ a|+ b" {
			t.Errorf("a new file: %q", got)
		}
		if got := lineDiff([]byte("a\nb\n"), nil); strings.Join(got, "|") != "- a|- b" {
			t.Errorf("a removed file: %q", got)
		}
	})
	t.Run("a change inside two long texts that open and end alike", func(t *testing.T) {
		head, tail := lines("head", 5000), lines("tail", 5000)
		got := lineDiff([]byte(head+"old\n"+tail), []byte(head+"new\n"+tail))
		if strings.Join(got, "|") != "- old|+ new" {
			t.Errorf("lineDiff = %d lines, first %q", len(got), got[0])
		}
	})
	t.Run("two texts too long to compare are listed whole, and nothing is left out", func(t *testing.T) {
		const n = 2100
		if n*n <= maxCompared {
			t.Fatal("the texts are not long enough for the test")
		}
		got := lineDiff([]byte(lines("was", n)), []byte(lines("is", n)))
		if len(got) != 2*n || got[0] != "- was 0" || got[n-1] != fmt.Sprintf("- was %d", n-1) || got[n] != "+ is 0" || got[2*n-1] != fmt.Sprintf("+ is %d", n-1) {
			t.Errorf("lineDiff = %d lines; want all %d", len(got), 2*n)
		}
	})
}

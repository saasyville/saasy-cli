package hook

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// The guard judges what a shell would run, so the reader must split a line
// where a shell does and nowhere else.
func TestShellReaderSplitsWhereAShellDoes(t *testing.T) {
	type cmd struct {
		words  []string
		nested bool
	}
	cases := map[string]struct {
		src  string
		want []cmd
	}{
		"operators": {"a b && c || d; e | f & g", []cmd{
			{words: []string{"a", "b"}}, {words: []string{"c"}}, {words: []string{"d"}},
			{words: []string{"e"}}, {words: []string{"f"}}, {words: []string{"g"}},
		}},
		"a line break outside quotes": {"a\nb", []cmd{{words: []string{"a"}}, {words: []string{"b"}}}},
		"a line break inside quotes":  {"a \"x\ny\" 'p\nq'", []cmd{{words: []string{"a", "x\ny", "p\nq"}}}},
		"operators inside quotes":     {"a \"b; c && d\" 'e | f'", []cmd{{words: []string{"a", "b; c && d", "e | f"}}}},
		"quotes joined into a word":   {"a 'b'\"c\"d\\ e", []cmd{{words: []string{"a", "bcd e"}}}},
		"an escaped quote":            {`a "b \" c" d`, []cmd{{words: []string{"a", `b " c`, "d"}}}},
		"a joined line":               {"a \\\nb", []cmd{{words: []string{"a", "b"}}}},
		"a comment":                   {"a # b; c 'd\ne", []cmd{{words: []string{"a"}}, {words: []string{"e"}}}},
		"a hash inside a word":        {"a b#c", []cmd{{words: []string{"a", "b#c"}}}},
		"redirections":                {"a 2>&1 >out b>c", []cmd{{words: []string{"a", "2>&1", ">out", "b", ">c"}}}},
		"a substitution": {"a $(b c; d) e", []cmd{
			{words: []string{"b", "c"}, nested: true}, {words: []string{"d"}, nested: true},
			{words: []string{"a", "$(b c; d)", "e"}},
		}},
		"a substitution with quotes of its own": {`a "$(b "c d")" e`, []cmd{
			{words: []string{"b", "c d"}, nested: true},
			{words: []string{"a", `$(b "c d")`, "e"}},
		}},
		"backticks": {"a `b c` d", []cmd{
			{words: []string{"b", "c"}, nested: true},
			{words: []string{"a", "`b c`", "d"}},
		}},
		"a group":       {"(a; b) && c", []cmd{{words: []string{"a"}}, {words: []string{"b"}}, {words: []string{"c"}}}},
		"a variable":    {"a $HOME ${x} $?", []cmd{{words: []string{"a", "$HOME", "${x}", "$?"}}}},
		"an ansi quote": {`a $'b\'c' d`, []cmd{{words: []string{"a", `b\'c`, "d"}}}},
	}
	for name, c := range cases {
		got, err := readShell(c.src)
		if err != nil {
			t.Errorf("%s: %q: %v", name, c.src, err)
			continue
		}
		var have []cmd
		for _, g := range got {
			have = append(have, cmd{words: g.words, nested: g.nested})
		}
		if !reflect.DeepEqual(have, c.want) {
			t.Errorf("%s: %q\n got %+v\nwant %+v", name, c.src, have, c.want)
		}
	}
}

func TestShellReaderKeepsAHereDocumentAsText(t *testing.T) {
	cases := map[string]struct {
		src   string
		words [][]string
		here  string
	}{
		"plain":                 {"cat <<EOF\ngit push\nEOF\nls", [][]string{{"cat"}, {"ls"}}, "git push\n"},
		"a quoted closing word": {"cat <<'END OF'\na; b\nEND OF\nls", [][]string{{"cat"}, {"ls"}}, "a; b\n"},
		"tabs stripped":         {"cat <<-EOF\n\ta\n\tEOF\nls", [][]string{{"cat"}, {"ls"}}, "a\n"},
		"more of the line":      {"cat <<EOF | wc -l\na\nEOF", [][]string{{"cat"}, {"wc", "-l"}}, "a\n"},
		"the word in the text":  {"cat <<EOF\nEOF is not alone here\nEOF", [][]string{{"cat"}}, "EOF is not alone here\n"},
	}
	for name, c := range cases {
		got, err := readShell(c.src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var words [][]string
		for _, g := range got {
			words = append(words, g.words)
		}
		if !reflect.DeepEqual(words, c.words) {
			t.Errorf("%s: commands %q, want %q", name, words, c.words)
			continue
		}
		if len(got[0].here) != 1 || got[0].here[0] != c.here {
			t.Errorf("%s: here-document %q, want %q", name, got[0].here, c.here)
		}
	}
}

// What a here-document's text holds runs only when its closing word was not
// quoted: a shell expands the substitutions in such a text.
func TestShellReaderRunsWhatAHereDocumentHoldsOnlyWhenAShellDoes(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		want [][]string
	}{
		"an unquoted closing word":    {"cat <<EOF\n$(a b; c)\n`d`\n\\$(e)\nEOF\nf", [][]string{{"cat"}, {"a", "b"}, {"c"}, {"d"}, {"f"}}},
		"a quoted closing word":       {"cat <<'EOF'\n$(a b; c)\n`d`\nEOF\nf", [][]string{{"cat"}, {"f"}}},
		"a backslashed closing word":  {"cat <<\\EOF\n$(a)\nEOF\nf", [][]string{{"cat"}, {"f"}}},
		"a shift is no here-document": {"((1<<2))\na", [][]string{{"1"}, {"<", "<2"}, {"a"}}},
	} {
		got, err := readShell(c.src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var words [][]string
		for _, g := range got {
			words = append(words, g.words)
		}
		if name == "a shift is no here-document" {
			// How the shift's own signs are split does not matter; that the
			// line after it is a command does.
			if last := words[len(words)-1]; len(last) != 1 || last[0] != "a" {
				t.Errorf("%s: commands %q", name, words)
			}
			continue
		}
		if !reflect.DeepEqual(words, c.want) {
			t.Errorf("%s: commands %q, want %q", name, words, c.want)
		}
	}
}

// The reader finds a command wherever a shell would run one, in the forms it
// once missed.
func TestShellReaderFindsACommandWhereAShellRunsOne(t *testing.T) {
	for name, src := range map[string]string{
		"a redirection against the word":     "x y&>/dev/null",
		"a redirection before the command":   ">/dev/null x y",
		"a redirection inside the command":   "x >/dev/null y",
		"a redirection with its file apart":  "x 2> /dev/null y",
		"a case pattern in a substitution":   "echo \"$(case a in a) true; x y;; esac)\"",
		"a case behind the shell's own word": "if true; then case a in a) x y;; esac; fi",
		"an escaped quote in backticks":      "echo \"`echo \\\" \" ; x y ; \" \\\"`\"",
		"a hash after a carriage return":     "echo a\r#; x y",
		"the process ID before a quote":      "echo $$'\\'; x y #'",
		"arithmetic, then a line":            "((1<<2))\nx y",
		"arithmetic in a substitution":       "echo $((1<<2))\nx y",
		// More forms it once missed.
		"an escaped sign before an ampersand":    "echo \\>& x y",
		"a quoted sign before an ampersand":      "echo '>'& x y",
		"a bracket in a parameter":               "echo \"$(echo ${a:-)} ; x y)\"",
		"a substitution in a parameter":          "echo ${a:-$(x y)}",
		"a substitution in a quoted parameter":   "echo \"${a:-`x y`}\"",
		"a parameter with a quote of its own":    "echo ${a:-'}'}; x y",
		"a redirection's middle, then a command": "echo a 2>&1 & x y",
	} {
		got, err := readShell(src)
		if err != nil {
			t.Errorf("%s: %q: %v", name, src, err)
			continue
		}
		found := false
		for _, g := range got {
			words := commandWords(g)
			for len(words) > 0 && leading[words[0]] {
				words = words[1:]
			}
			found = found || reflect.DeepEqual(words, []string{"x", "y"})
		}
		if !found {
			var all [][]string
			for _, g := range got {
				all = append(all, g.words)
			}
			t.Errorf("%s: %q: the command `x y` was not found among %q", name, src, all)
		}
	}
}

// The guard runs under a ten-second limit and reads text a model wrote, up
// to a megabyte of it. No input may cost more than a pass or two over it: a
// line of nothing but brackets, of the shell's own leading words, or of
// nested parameters is read in a moment, or refused in one.
func TestShellReaderTakesTimeInProportionToItsInput(t *testing.T) {
	const n = 300000
	for name, src := range map[string]string{
		"brackets":          strings.Repeat("(", n),
		"closed brackets":   strings.Repeat("(", n/2) + strings.Repeat(")", n/2),
		"leading words":     strings.Repeat("! ", n),
		"open parameters":   strings.Repeat("${", n/2),
		"quoted parameters": strings.Repeat("${\"", n/3),
		"here-documents":    strings.Repeat("a <<b ", n/6),
	} {
		started := time.Now()
		_, _ = readShell(src)
		if took := time.Since(started); took > 2*time.Second {
			t.Errorf("%s: %d bytes took %s to read", name, len(src), took)
		}
	}
}

func TestShellReaderRefusesWhatItCannotFollow(t *testing.T) {
	deep := strings.Repeat("$(", maxNesting+2) + "a" + strings.Repeat(")", maxNesting+2)
	for name, src := range map[string]string{
		"an open single quote": "a 'b",
		"an open double quote": `a "b`,
		"an open substitution": "a $(b",
		"an open backtick":     "a `b",
		"an open ansi quote":   "a $'b",
		"no closing word":      "cat <<",
		// A shell would take such a document to the end of the text. The
		// guard does not: a `<<` it misread as one would swallow every line
		// after it, as the shift in this older form of arithmetic would.
		"a here-document never closed": "cat <<EOF\na\nb",
		"a shift in $[ ]":              "echo $[1<<2]\nx y",
		"an open parameter":            "echo ${x",
		"nested too deep":              deep,
		"too long":                     "a " + strings.Repeat("b", maxCommandBytes),
	} {
		if _, err := readShell(src); err == nil {
			t.Errorf("%s: read without an error", name)
		}
	}
	// And the bound is on the nesting, not on the length a real command has.
	if _, err := readShell(strings.Repeat("$(", maxNesting) + "a" + strings.Repeat(")", maxNesting)); err != nil {
		t.Errorf("%d substitutions deep should be read: %v", maxNesting, err)
	}
}

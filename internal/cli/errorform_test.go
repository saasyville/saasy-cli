package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// lineBound and emptyLine are written out, and never taken from the code.
const (
	lineBound = 65536
	emptyLine = `{"error":{"message":""}}` + "\n"
)

// said is what Fail writes for err under --json, decoded: exactly one line of
// JSON whose one key is error.
func said(t *testing.T, o Output, err error) (values map[string]string, line string, status int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	o.JSON, o.Stdout, o.Stderr = true, &stdout, &stderr
	status = Fail(&o, err)
	line = stderr.String()
	var got map[string]map[string]string
	if jerr := json.Unmarshal([]byte(line), &got); jerr != nil || len(got) != 1 || got["error"] == nil || strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") || stdout.Len() != 0 {
		t.Fatalf("not one line of JSON on standard error alone (%v): %q, standard output %q", jerr, line, stdout.String())
	}
	return got["error"], line, status
}

func TestAnErrorUnderJSONIsItsCodeItsMessageAndItsHint(t *testing.T) {
	inner := WithHint("inner-cause", errors.New("the inside broke"), ": ", "mend the inside")
	outer := WithHint("outer-cause", fmt.Errorf("the outside broke, since %w", inner), "; ", "mend the outside")
	for _, row := range []struct {
		name, text string
		err        error
		want       map[string]string
	}{
		{"no code", "it broke: mend it", errors.New("it broke: mend it"), map[string]string{"message": "it broke: mend it"}},
		{"a hint and no code", "it broke: mend it", WithHint("", errors.New("it broke"), ": ", "mend it"), map[string]string{"message": "it broke: mend it"}},
		{"a code and a hint", "the inside broke: mend the inside", inner, map[string]string{"code": "inner-cause", "message": "the inside broke", "hint": "mend the inside"}},
		{"a code and no hint", "it broke", HintAtEnd("a-cause", "it broke", ": ", ""), map[string]string{"code": "a-cause", "message": "it broke"}},
		{"a hint at the end of its sentence", "it broke: mend it", HintAtEnd("a-cause", "it broke: mend it", ": ", "mend it"), map[string]string{"code": "a-cause", "message": "it broke", "hint": "mend it"}},
		{"a hint inside its sentence", "it broke: mend it: held", &CodedError{Code: "a-cause", Err: errors.New("it broke: mend it: held"), Message: "it broke: held", Hint: "mend it"},
			map[string]string{"code": "a-cause", "message": "it broke: held", "hint": "mend it"}},
		{"a coded error wrapped twice", "first: second: the inside broke: mend the inside (kept)", fmt.Errorf("first: %w", fmt.Errorf("second: %w (kept)", inner)),
			map[string]string{"code": "inner-cause", "message": "first: second: the inside broke (kept)", "hint": "mend the inside"}},
		{"a coded error around another coded one", "the outside broke, since the inside broke: mend the inside; mend the outside", outer,
			map[string]string{"code": "outer-cause", "message": "the outside broke, since the inside broke: mend the inside", "hint": "mend the outside"}},
		{"a coded error with no hint around one with a hint", "outside: the inside broke: mend the inside", &CodedError{Code: "outer-cause", Err: fmt.Errorf("outside: %w", inner)},
			map[string]string{"code": "outer-cause", "message": "outside: the inside broke: mend the inside"}},
		{"git's error inside a coded one", "the base was not read (git fetch: fatal: 'origin' is no repository): mend the remote", WithHint("a-cause", fmt.Errorf("the base was not read (%w)", errors.New("git fetch: fatal: 'origin' is no repository")), ": ", "mend the remote"),
			map[string]string{"code": "a-cause", "message": "the base was not read (git fetch: fatal: 'origin' is no repository)", "hint": "mend the remote"}},
		{"a coded error joined to another error", "other\nthe inside broke: mend the inside", errors.Join(errors.New("other"), inner),
			map[string]string{"code": "inner-cause", "message": "other\nthe inside broke", "hint": "mend the inside"}},
	} {
		values, _, status := said(t, Output{}, row.err)
		if fmt.Sprint(values) != fmt.Sprint(row.want) || status != 1 {
			t.Errorf("%s: status %d, %v, want %v", row.name, status, values, row.want)
		}
		var stderr bytes.Buffer
		if status := Fail(&Output{Stderr: &stderr}, row.err); status != 1 || stderr.String() != "error: "+row.text+"\n" {
			t.Errorf("%s, without --json: status %d, %q, want %q", row.name, status, stderr.String(), row.text)
		}
	}
}

func TestAnExitWithValuesSaysThemUnderJSONAndItsTextWithout(t *testing.T) {
	coded := WithHint("a-cause", errors.New("it broke"), ": ", "mend it")
	hinted := WithHint("", errors.New("it broke"), ": ", "mend it")
	for _, row := range []struct {
		name string
		err  error
		want map[string]string
	}{
		{"no code inside", errors.New("it broke"), map[string]string{"code": "in-general", "message": "it broke"}},
		{"a code inside", fmt.Errorf("said: %w", coded), map[string]string{"code": "a-cause", "message": "said: it broke", "hint": "mend it"}},
		{"a hint with no code inside", fmt.Errorf("said: %w", hinted), map[string]string{"code": "in-general", "message": "said: it broke", "hint": "mend it"}},
	} {
		exit := ExitWith(75, "in-general", row.err)
		values, _, status := said(t, Output{}, fmt.Errorf("around: %w", exit))
		if status != 75 || fmt.Sprint(values) != fmt.Sprint(row.want) {
			t.Errorf("%s: status %d, %v, want 75 and %v", row.name, status, values, row.want)
		}
		var stderr bytes.Buffer
		if status := Fail(&Output{Stderr: &stderr}, exit); status != 75 || stderr.String() != "error: "+row.err.Error()+"\n" {
			t.Errorf("%s, without --json: status %d, %q", row.name, status, stderr.String())
		}
	}
}

func TestAnErrorsLineHoldsNoRawCharacterThatDrawsNothing(t *testing.T) {
	message := "a\nb\tc"
	// An escape, DEL, a C1 control, a soft hyphen, a zero-width space, a
	// direction override, a line separator, a blank Braille pattern, a variation
	// selector, and a tag past the first plane.
	hidden := []rune{0x1b, 0x7f, 0x9b, 0xad, 0x200b, 0x202e, 0x2028, 0x2800, 0xfe0f, 0xe0001}
	for _, r := range hidden {
		message += string(r) + "[31m"
	}
	message += `"\<&>`
	values, line, _ := said(t, Output{}, errors.New(message))
	if values["message"] != message {
		t.Errorf("read back %q, want %q", values["message"], message)
	}
	for _, r := range append(hidden, '\t') {
		if strings.ContainsRune(line, r) {
			t.Errorf("U+%04X, which draws nothing, is raw in %q", r, line)
		}
	}
}

func TestSecretsAreTakenOutOfAnErrorBeforeItIsEscapedAndCut(t *testing.T) {
	// The run's own holds white space, where a cut may fall, and a quote and a
	// backslash, which JSON escapes.
	const own, ownStart, readers = `hun"ter\2 0123456789`, `hun"ter\2`, "readers-0123456789"
	redact := func(s string) string { return strings.ReplaceAll(s, own, "[removed]") }
	quoted, err := json.Marshal(ownStart)
	if err != nil {
		t.Fatal(err)
	}
	// The bound falls a few characters into what comes after fill.
	fill := strings.Repeat("x", lineBound-len(emptyLine)-len(noteAlone(t))-20) + " "
	long := fill + own + strings.Repeat("y", 200)
	if values, _, _ := said(t, Output{}, errors.New(long)); !strings.Contains(values["message"], ownStart) || strings.Contains(values["message"], own) {
		t.Fatalf("the cut does not fall inside the secret: …%q", values["message"][len(values["message"])-100:])
	}
	for _, row := range []struct {
		name string
		err  error
		gone []string
	}{
		{"in the message", errors.New("it said " + own), []string{ownStart, strings.Trim(string(quoted), `"`)}},
		{"in the hint", WithHint("a-cause", errors.New("it broke"), ": ", "take out "+own), []string{ownStart, strings.Trim(string(quoted), `"`)}},
		{"where the message is cut", errors.New(long), []string{ownStart, strings.Trim(string(quoted), `"`)}},
		{"one that only the line's reader knows, where the message is cut", errors.New(fill + readers + strings.Repeat("y", 200)), []string{readers[:3]}},
		{"one that only the line's reader knows, where the hint is cut", WithHint("a-cause", errors.New("it broke"), ": ", strings.Repeat("h ", lineBound/8-30)+readers+strings.Repeat("y", lineBound)), []string{readers[:3]}},
	} {
		values, line, _ := said(t, Output{Redact: redact}, row.err)
		for _, part := range row.gone {
			if strings.Contains(line, part) || strings.Contains(values["message"]+values["hint"], part) {
				t.Errorf("%s: the line holds %q: …%s", row.name, part, line[max(0, len(line)-200):])
			}
		}
	}
}

// noteAlone is the message of an error that is one word too long for a line.
func noteAlone(t *testing.T) string {
	t.Helper()
	values, _, _ := said(t, Output{}, errors.New(strings.Repeat("x", lineBound)))
	if note := values["message"]; !strings.Contains(note, "cut") || strings.Contains(note, "x") {
		t.Fatalf("a word too long for a line leaves %q, want the note that it was cut, alone", note[:min(len(note), 100)])
	}
	return values["message"]
}

func TestALongErrorFitsOneLineAndSaysItWasCut(t *testing.T) {
	const escape = "\x1b" // Six bytes in the line.
	room, note := lineBound-len(emptyLine), " "+noteAlone(t)
	words := strings.Repeat("word ", lineBound)
	for _, row := range []struct {
		name          string
		err           error
		message, hint bool
		length        int
	}{
		{"a message at the edge", errors.New(strings.Repeat("x", room)), false, false, lineBound},
		{"a message one past the edge", errors.New(words[:room+1]), true, false, 0},
		{"a word that ends where the note starts", errors.New(strings.Repeat("x", room-len(note)) + " " + words), true, false, lineBound},
		{"a word that ends one past it", errors.New("word " + strings.Repeat("x", room-len(note)-len("word ")+1) + " " + words), true, false, lineBound - room + len("word"+note)},
		{"escapes at the edge", errors.New(strings.Repeat(escape, room/6) + strings.Repeat("x", room%6)), false, false, lineBound},
		{"escapes past the edge", errors.New(strings.Repeat(escape+" ", room/7+1)), true, false, 0},
		{"wide characters past the edge", errors.New(strings.Repeat("é ", room)), true, false, 0},
		{"a hint past the edge", WithHint("a-cause", errors.New("it broke"), ": ", words), false, true, 0},
		{"both past the edge", WithHint("a-cause", errors.New(words), ": ", words), true, true, 0},
	} {
		values, line, _ := said(t, Output{}, row.err)
		if len(line) > lineBound || row.length != 0 && len(line) != row.length {
			t.Errorf("%s: a line of %d bytes, want %d and at most %d", row.name, len(line), row.length, lineBound)
		}
		for part, cut := range map[string]bool{"message": row.message, "hint": row.hint} {
			if strings.HasSuffix(values[part], note) != cut {
				t.Errorf("%s: the %s says it was cut: %v, want %v: …%q", row.name, part, !cut, cut, values[part][max(0, len(values[part])-80):])
			}
			if kept := strings.TrimSuffix(values[part], note); cut && strings.HasPrefix(kept, "word") && !strings.HasSuffix(kept, "word") {
				t.Errorf("%s: the %s keeps a part of a word: …%q", row.name, part, kept[max(0, len(kept)-20):])
			}
		}
		if row.message && row.length == 0 && len(line) < lineBound-len("word ")-len(note) {
			t.Errorf("%s: cut to %d bytes, with room to %d", row.name, len(line), lineBound)
		}
	}
}

func TestALineIsAnErrorOnlyWhereItIsJSONWithTheKeyError(t *testing.T) {
	want := ErrorValues{Code: "a-cause", Message: "it broke", Hint: "mend it"}
	if got, is := ParseErrorLine(want.Line()); !is || got != want {
		t.Errorf("an error's own line: %+v, %v", got, is)
	}
	for _, line := range []string{"", "error: it broke", "{}", `{"message":"it broke"}`, `{"error":"it broke"}`, `{"error":null}`, `{"error":{"hint":"mend it"}}`, `["error"]`, `{"error":{"message":"it broke"}} and more`} {
		if got, is := ParseErrorLine([]byte(line)); is {
			t.Errorf("%q is taken for an error: %+v", line, got)
		}
	}
}

func TestJSONIsAmongTheArgumentsWhereverItStandsBeforeTheirEnd(t *testing.T) {
	for args, want := range map[string]bool{
		"":                               false,
		"version":                        false,
		"--json version --no-such-flag":  true,
		"version --no-such-flag --json":  true,
		"version --root --json":          true,
		"version --json=true":            true,
		"version --json=1":               true,
		"version --json=perhaps":         true,
		"version --json=false":           false,
		"version --json --json=false":    false,
		"version --json=false --json":    true,
		"version -- --json":              false,
		"version --jsonl":                false,
		"--json version -- --json=false": true,
	} {
		if got := JSONAmong(strings.Fields(args)); got != want {
			t.Errorf("%q: %v, want %v", args, got, want)
		}
	}
}

func TestACommandUnderOneThatKeepsItsOwnErrorsKeepsThemToo(t *testing.T) {
	root, group, under, beside := &cobra.Command{Use: "root"}, &cobra.Command{Use: "group", Annotations: map[string]string{KeepsOwnErrors: "read as they are"}}, &cobra.Command{Use: "under"}, &cobra.Command{Use: "beside"}
	group.AddCommand(under)
	root.AddCommand(group, beside)
	for cmd, want := range map[*cobra.Command]bool{group: true, under: true, beside: false, root: false, nil: false} {
		if got := SaysOwnErrors(cmd); got != want {
			t.Errorf("%v: %v, want %v", cmd, got, want)
		}
	}
}

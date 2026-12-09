package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// --json output written through Emit holds each character that draws
// nothing or moves what is drawn as an escape, never raw, a row each, and a
// byte that is no character as U+FFFD; each value decodes to what it was,
// the byte to the U+FFFD Go's decoder reads it as.
func TestJSONWritesOutEveryCharacterThatDrawsNothing(t *testing.T) {
	emit := func(t *testing.T, v any) string {
		t.Helper()
		var buf bytes.Buffer
		out := &Output{JSON: true, Stdout: &buf, Stderr: io.Discard}
		if err := out.Emit(v, func(io.Writer) { t.Error("the text form was written under --json") }); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	for name, r := range map[string]rune{
		"a direction mark":     0x200f,
		"a direction override": 0x202e,
		"a zero-width space":   0x200b,
		"a zero-width joiner":  0x200d,
		"a C1 control":         0x85,
		"DEL":                  0x7f,
		"a variation selector": 0xfe0f,
		"a variation selector past the first plane": 0xe0101,
	} {
		value := "a" + string(r) + "b"
		escape := fmt.Sprintf(`\u%04x`, r)
		if r > 0xffff {
			hi, lo := utf16.EncodeRune(r)
			escape = fmt.Sprintf(`\u%04x\u%04x`, hi, lo)
		}
		got := emit(t, map[string]string{"v": value})
		if strings.ContainsRune(got, r) || !strings.Contains(got, `"a`+escape+`b"`) {
			t.Errorf("%s: %q; want it written %s", name, got, escape)
		}
		var back map[string]string
		if err := json.Unmarshal([]byte(got), &back); err != nil || back["v"] != value {
			t.Errorf("%s: decoded %q, %v; want %q", name, back["v"], err, value)
		}
	}
	got := emit(t, json.RawMessage("{\"v\": \"a\xffb\"}"))
	if strings.Contains(got, "\xff") || !strings.Contains(got, `"a\`+`ufffdb"`) {
		t.Errorf("a byte that is no character: %q", got)
	}
	var back map[string]string
	if err := json.Unmarshal([]byte(got), &back); err != nil || back["v"] != "a"+string(utf8.RuneError)+"b" {
		t.Errorf("a byte that is no character decoded %q, %v", back["v"], err)
	}
}

// A warning is "warning: <text>" on standard error with --json set as
// without it, and nothing on standard output.
func TestAWarningIsSaidOnStandardErrorWithJSONAsWithout(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		var stdout, stderr bytes.Buffer
		out := &Output{JSON: asJSON, Stdout: &stdout, Stderr: &stderr}
		out.Warnf("the %s is %d", "count", 3)
		if stderr.String() != "warning: the count is 3\n" || stdout.Len() != 0 {
			t.Errorf("--json %v: standard error %q, standard output %q", asJSON, stderr.String(), stdout.String())
		}
	}
}

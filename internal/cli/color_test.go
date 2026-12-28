package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Colour is off for a stream that is no character device, a pipe and a
// file, where NO_COLOR is set and not empty, and where TERM is dumb, a row
// each, and on for a character device, the null device standing in for a
// terminal, with neither; NO_COLOR set and empty is not set. Not parallel: it
// sets the environment.
func TestColourIsOnForACharacterDeviceAlone(t *testing.T) {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { null.Close() })
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "")
	const unset = "\x00"
	for _, c := range []struct {
		name          string
		w             io.Writer
		noColor, term string
		want          bool
	}{
		{"a character device", null, unset, "xterm-256color", true},
		{"a character device with no TERM", null, unset, unset, true},
		{"a pipe", w, unset, "xterm-256color", false},
		{"a file", file, unset, "xterm-256color", false},
		{"a writer that is no file", &bytes.Buffer{}, unset, "xterm-256color", false},
		{"NO_COLOR set", null, "1", "xterm-256color", false},
		{"NO_COLOR set and empty", null, "", "xterm-256color", true},
		{"TERM dumb", null, unset, "dumb", false},
	} {
		for name, v := range map[string]string{"NO_COLOR": c.noColor, "TERM": c.term} {
			if v == unset {
				os.Unsetenv(name)
			} else {
				os.Setenv(name, v)
			}
		}
		if got := DetectColor(c.w); got != c.want {
			t.Errorf("%s: colour %v, want %v", c.name, got, c.want)
		}
	}
}

// A warning and an error on standard error take no colour from standard
// output's judgement: with standard output a terminal, the null device
// standing in for one, and its palette on, each is plain on a standard error
// that is no terminal. That a terminal on standard error colours them is not
// read here, since what is written on the null device cannot be read back.
// Not parallel: it sets the environment.
func TestAWarningAndAnErrorTakeNoColourFromStandardOutput(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { null.Close() })
	var stderr bytes.Buffer
	out := &Output{Stdout: null, Stderr: &stderr, Color: Palette{On: DetectColor(null)}}
	if !out.Color.On {
		t.Fatal("standard output's palette is off on the null device; the row proves nothing")
	}
	out.Warnf("careful")
	out.Errorf("broken")
	if got := stderr.String(); got != "warning: careful\nerror: broken\n" {
		t.Errorf("standard error = %q; want both plain", got)
	}
}

// An error that is no status of a command's own is said as "error: <text>",
// under --json as one line of JSON, and is status 1; a status of a command's
// own that holds no values says its text as the command wrote it, with no
// prefix and no colour, standard output's palette on, --json set or not, and
// is its own code, and an empty text says nothing.
func TestFailSaysAnErrorAndAStatusOfItsOwn(t *testing.T) {
	broke := errors.New("it broke")
	if values, _, status := said(t, Output{Color: Palette{On: true}}, broke); status != 1 || len(values) != 1 || values["message"] != "it broke" {
		t.Errorf("--json, an error: status %d, %v", status, values)
	}
	var stdout, stderr bytes.Buffer
	if status := Fail(&Output{Stdout: &stdout, Stderr: &stderr, Color: Palette{On: true}}, broke); status != 1 || stderr.String() != "error: it broke\n" || stdout.Len() != 0 {
		t.Errorf("an error: status %d, %q, %q", status, stderr.String(), stdout.String())
	}
	for _, asJSON := range []bool{false, true} {
		stderr.Reset()
		out := &Output{JSON: asJSON, Stdout: &stdout, Stderr: &stderr, Color: Palette{On: true}}
		if status := Fail(out, &Exit{Code: 3, Text: "its own words"}); status != 3 || stderr.String() != "its own words\n" || stdout.Len() != 0 {
			t.Errorf("--json %v, a status of its own: status %d, %q, %q", asJSON, status, stderr.String(), stdout.String())
		}
		stderr.Reset()
		if status := Fail(out, &Exit{Code: 75}); status != 75 || stderr.Len() != 0 {
			t.Errorf("--json %v, a status with no text: status %d, %q", asJSON, status, stderr.String())
		}
	}
}

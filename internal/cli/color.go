package cli

import (
	"fmt"
	"io"
	"os"
)

// Palette colors human output. Every method is a no-op when color is off,
// so callers never branch on it. Conventions: red for errors and anything
// that needs a person now, yellow for warnings and waiting states, green
// for healthy states, bold for identifiers, dim for labels.
type Palette struct {
	On bool
}

// DetectColor reports whether w should get color: it is a terminal,
// NO_COLOR is unset, and TERM is not dumb.
func DetectColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func (p Palette) wrap(code, s string) string {
	if !p.On || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Bold is for identifiers and headers.
func (p Palette) Bold(s string) string { return p.wrap("1", s) }

// Dim is for labels and secondary detail.
func (p Palette) Dim(s string) string { return p.wrap("2", s) }

// Red is for errors, conflicts, failures, and urgent flags.
func (p Palette) Red(s string) string { return p.wrap("31", s) }

// Yellow is for warnings and states waiting on a person.
func (p Palette) Yellow(s string) string { return p.wrap("33", s) }

// Green is for healthy states.
func (p Palette) Green(s string) string { return p.wrap("32", s) }

// Cyan is for cross-references such as other ticket IDs.
func (p Palette) Cyan(s string) string { return p.wrap("36", s) }

// Warnf prints a warning to stderr, yellow when stderr is a terminal.
func (o *Output) Warnf(format string, args ...any) {
	p := Palette{On: DetectColor(o.Stderr)}
	fmt.Fprintln(o.Stderr, p.Yellow("warning:"), fmt.Sprintf(format, args...))
}

// Errorf prints an error line to stderr, red when stderr is a terminal.
func (o *Output) Errorf(format string, args ...any) {
	p := Palette{On: DetectColor(o.Stderr)}
	fmt.Fprintln(o.Stderr, p.Red("error:"), fmt.Sprintf(format, args...))
}

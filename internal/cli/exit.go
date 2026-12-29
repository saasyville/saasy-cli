package cli

import (
	"errors"
	"fmt"
)

// Exit is an error that ends saasy with a status of its own, its text said
// on standard error as it is, with no prefix and no color: what a caller
// reads the status and the text of, a Codex hook's refusal, which Codex reads
// only from exit 2 with a reason that is not empty, `saasy bridge`'s three
// ends, `saasy scan`'s scan and `saasy publish`'s publication that could not
// be made, and `saasy run`'s busy exit, a run refused for what frees with no
// change of its ticket, another run or a pause among them, after which the
// daemon picks the ticket again (run.BusyExit).
type Exit struct {
	Code int
	Text string
	// Values are what is said in Text's place under --json. An exit with none
	// says its text there too.
	Values *ErrorValues
}

func (e *Exit) Error() string { return e.Text }

func ExitWith(status int, general ErrorCode, err error) *Exit {
	return ExitRedacted(status, general, err, func(text string) string { return text })
}

// ExitRedacted is ExitWith for a command that takes its secrets out of its
// text too, which Output.Redact leaves as it is.
func ExitRedacted(status int, general ErrorCode, err error, redact func(string) string) *Exit {
	values := ValuesUnder(general, err)
	values.Message, values.Hint = redact(values.Message), redact(values.Hint)
	return &Exit{Code: status, Text: "error: " + redact(err.Error()), Values: &values}
}

// Fail says err on o's standard error and returns the status saasy exits
// with: an Exit's own, its text as it is; for any other error, "error:" and
// its text, and 1. Under --json it says the error's values as one line of
// JSON, the last line saasy writes there, but for an Exit that has none.
func Fail(o *Output, err error) int {
	status, values := 1, ErrorValues{}
	var exit *Exit
	switch {
	case errors.As(err, &exit) && (exit.Values == nil || !o.JSON):
		if exit.Text != "" {
			fmt.Fprintln(o.Stderr, exit.Text)
		}
		return exit.Code
	case exit != nil:
		status, values = exit.Code, *exit.Values
	case !o.JSON:
		o.Errorf("%v", err)
		return status
	default:
		values = ValuesOf(err)
	}
	if o.Redact != nil {
		values.Message, values.Hint = o.Redact(values.Message), o.Redact(values.Hint)
	}
	_, _ = o.Stderr.Write(values.Line())
	return status
}

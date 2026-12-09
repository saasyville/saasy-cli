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
// be made, and `saasy run`'s busy exit, a run refused for another run on its
// repository or for a sign-in or a removal of its account, after which the
// daemon picks the ticket again (run.BusyExit).
type Exit struct {
	Code int
	Text string
}

func (e *Exit) Error() string { return e.Text }

// Fail says err on o's standard error and returns the status saasy exits
// with: an Exit's own, its text as it is; for any other error, "error:" and
// its text, and 1.
func Fail(o *Output, err error) int {
	var exit *Exit
	if errors.As(err, &exit) {
		if exit.Text != "" {
			fmt.Fprintln(o.Stderr, exit.Text)
		}
		return exit.Code
	}
	o.Errorf("%v", err)
	return 1
}

package daemon

import (
	"fmt"
	"io"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
)

// AfterHoursPause is what `saasy serve status` says of the machine's pause for
// after hours, whoever holds the lease: the pause, or why it could not be
// looked for, as from a session, to which the flag is closed.
type AfterHoursPause struct {
	*run.Pause
	Unread string `json:"unread,omitempty"`
}

// afterHoursPauseOf looks for the pause, nil where there is none.
func afterHoursPauseOf(p config.Paths) *AfterHoursPause {
	pause, err := run.ReadAfterHoursPause(p)
	switch {
	case err != nil:
		return &AfterHoursPause{Unread: err.Error()}
	case pause == nil:
		return nil
	}
	return &AfterHoursPause{Pause: pause}
}

// printAfterHoursPause is the pause for a person, the words of whoever paused
// printed as outside text.
func printAfterHoursPause(w io.Writer, c cli.Palette, pause *AfterHoursPause) {
	switch {
	case pause == nil:
	case pause.Pause == nil:
		fmt.Fprintf(w, "%s whether after-hours work is paused on this machine could not be looked at: %s\n", c.Yellow("warning:"), cli.WrittenOut(pause.Unread))
	default:
		why := ""
		if pause.Reason != "" {
			why = ": " + cli.WrittenOut(pause.Reason)
		}
		fmt.Fprintf(w, "%s after-hours work on this machine, by %s, since %s%s; `saasy after-hours unpause` lifts it\n", c.Yellow("paused"), c.Bold(cli.WrittenOut(pause.By)), pause.At.UTC().Format(time.RFC3339), why)
	}
}

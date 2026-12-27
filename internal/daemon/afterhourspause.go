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

// afterHoursPauseOf looks for the pause that stands at now, nil where none does.
func afterHoursPauseOf(p config.Paths, now time.Time) *AfterHoursPause {
	pause, err := run.ReadAfterHoursPause(p, now)
	switch {
	case err != nil:
		return &AfterHoursPause{Unread: err.Error()}
	case pause == nil:
		return nil
	}
	return &AfterHoursPause{Pause: pause}
}

// AfterHoursRequest is what `saasy serve status` says of a person's request to
// begin the project's after-hours work now, whoever holds the lease: the
// request, or why it could not be read, as from a session.
type AfterHoursRequest struct {
	*run.AfterHoursRequest
	Unread string `json:"unread,omitempty"`
}

// afterHoursRequestOf looks for the request, nil where none stands at now. One
// whose night has ended is over, though no daemon has removed it yet.
func afterHoursRequestOf(p config.Paths, project string, now time.Time) *AfterHoursRequest {
	request, err := run.ReadAfterHoursRequest(p, project)
	switch {
	case err != nil:
		return &AfterHoursRequest{Unread: err.Error()}
	case request == nil || !now.Before(request.Until):
		return nil
	}
	return &AfterHoursRequest{AfterHoursRequest: request}
}

// printAfterHoursRequest is the request for a person, the name of whoever asked
// printed as outside text.
func printAfterHoursRequest(w io.Writer, c cli.Palette, request *AfterHoursRequest) {
	switch {
	case request == nil:
	case request.AfterHoursRequest == nil:
		fmt.Fprintf(w, "%s whether a request for the project's after-hours work stands could not be read: %s\n", c.Yellow("warning:"), cli.WrittenOut(request.Unread))
	default:
		fmt.Fprintf(w, "%s the night's after-hours work of the project now, by %s, at %s, until nothing is left or until %s\n", c.Green("asked for"), c.Bold(cli.WrittenOut(request.By)), request.At.UTC().Format(time.RFC3339), request.Until.UTC().Format(time.RFC3339))
	}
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
		if !pause.Until.IsZero() {
			why = ", until " + pause.Until.UTC().Format(time.RFC3339)
		}
		if pause.Reason != "" {
			why += ": " + cli.WrittenOut(pause.Reason)
		}
		fmt.Fprintf(w, "%s after-hours work on this machine, by %s, since %s%s; `saasy after-hours unpause` lifts it\n", c.Yellow("paused"), c.Bold(cli.WrittenOut(pause.By)), pause.At.UTC().Format(time.RFC3339), why)
	}
}

package run

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// Progress lines: what the session and the gate are doing while a run waits
// on them, one line per action, for whoever started the run. They are said
// the way the stage lines are, and Driver.Quiet leaves them out.

// The bounds of what is said of a session. A line shows at most toolShown
// runes of the tool's name and actionShown of its input. A name or an input
// longer than toolSearched or actionSearched bytes is not shown at all: it
// would have to be searched whole for the run's secrets before any of it
// could be, and a session chooses how long it is. At most maxActionsSaid
// lines are said in a run.
const (
	toolShown      = 40
	actionShown    = 100
	toolSearched   = 256
	actionSearched = 64 << 10
	maxActionsSaid = 2000
)

// actionLine is one action of a session as a line for the terminal. The
// tool's name and what it was called with are the session's own words, on
// the terminal of whoever started the run. So, in this order: a path inside
// the clone is shown from the clone's top; whatever a terminal would obey,
// or would show as nothing, becomes a space, and the text one line; the
// run's secrets are taken out of the whole of it, as out of anything the run
// records of a session (before the line is made, so that a token by its form
// broken over lines is found, and after, so that a secret broken up by what
// does not print is found as one broken up by spaces is: redactFlat); and
// only then is it cut to its bound, since a secret cut short would no longer
// be found. A secret that the name and the input hold between them takes the
// whole line with it.
func actionLine(a runner.Action, clone string, secrets []held) string {
	tool := "(a tool with an over-long name)"
	if len(a.Tool) <= toolSearched {
		tool = redactFlat(a.Tool, terminalLine, secrets)
	}
	what := a.What
	switch {
	case len(what) > actionSearched:
		what = fmt.Sprintf("(an input of %d bytes, not shown)", len(what))
	default:
		if clone != "" {
			what = strings.ReplaceAll(what, clone+string(filepath.Separator), "")
		}
		what = redactFlat(what, terminalLine, secrets)
	}
	if held := secretsIn(tool+what, secrets); held != "" {
		return "[removed: this action held " + held + "]"
	}
	tool, what = clipRunes(tool, toolShown, "..."), clipRunes(what, actionShown, "...")
	if what == "" {
		return tool
	}
	return tool + ": " + what
}

// shown reports whether a rune goes to a terminal as it is: it shows
// (cli.Unseen, the letters that print as nothing among what it holds, with
// which a line can be padded to the width of the terminal so that what
// follows reads as a line of saasy's), and it takes room of its own (a mark
// that sits on the letter before it does not, and a stack of them leaves its
// line).
func shown(r rune) bool {
	return !cli.Unseen(r) && !unicode.In(r, unicode.Mn, unicode.Me)
}

// terminalLine is text as one line that is safe to print.
func terminalLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if shown(r) {
			return r
		}
		return ' '
	}, s)), " ")
}

// follow says each action of the session while it runs, when the launcher
// can be followed and the run is not quiet. The stop it returns waits for the
// last lines: one look at the stream, which is bounded.
func (d *Driver) follow(runDir, session, clone string, secrets []held) (stop func()) {
	follower, ok := d.Launcher.(runner.Follower)
	if !ok || d.Quiet || d.Say == nil {
		return func() {}
	}
	// A context of its own: the follower reads on while an interrupted
	// session is being stopped, and ends when the launch has returned.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		said := 0
		follower.Follow(ctx, runDir, session, func(a runner.Action) {
			switch said++; {
			case said <= maxActionsSaid:
				d.say("  session: %s", actionLine(a, clone, secrets))
			case said == maxActionsSaid+1:
				d.say("  session: more than %d actions; the rest are not said here, and the session's stream holds them all", maxActionsSaid)
			}
		})
	}()
	return func() {
		cancel()
		<-done
	}
}

// gateSays is the gate's progress as lines: a command as it starts, every
// check as it ends. nil for a quiet run.
func (d *Driver) gateSays() func(gate.Progress) {
	if d.Quiet || d.Say == nil {
		return nil
	}
	return func(p gate.Progress) {
		check := terminalLine(p.Check)
		switch {
		case p.Started:
			d.say("  gate: %s started: %s", check, clipRunes(terminalLine(p.Line), actionShown, "..."))
		case p.Result.Skipped:
			d.say("  gate: %s skipped", check)
		case p.Result.Passed:
			d.say("  gate: %s passed%s", check, took(p.Result.Duration))
		default:
			d.say("  gate: %s FAILED%s", check, took(p.Result.Duration))
		}
	}
}

// took is how long a check ran, for the checks that say.
func took(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return fmt.Sprintf(" (%s)", d.Round(time.Second))
}

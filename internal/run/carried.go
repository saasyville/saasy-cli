package run

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Carried is the input a new run carries of its ticket's last run: where no
// branch of the ticket is at origin and that run ended declared with nothing
// committed (carriedFrom), what it said and what people wrote on the ticket
// since reach no branch, so the new run's prompt carries them after the
// ticket (Places.Carried), framed as a round's input is. LastEnd makes one.
type Carried struct {
	// Last is the ID of the run whose end it carries.
	Last string
	// text is the block, written as a round's is (roundWriter).
	text string
}

// LastEnd is what a new run's carried input is built from, every text of it
// made printable, then redacted, then cut, as a round's input's is: the
// ticket as the run read it before its claim, whose comments are the answer;
// the record of its last run; Before, the time a comment given was written
// before, a shadow's real run's start, so that a shadow's input is its real
// run's, and zero for a real run; the ticket's version as the run is handed
// it; Handed, the version Service.HandedVersion gives for the last run, its
// own ticket_version where the ticket's text is as that run was handed it,
// and HandedWhy where that could not be told; and the run's redaction.
type LastEnd struct {
	Ticket    *ticket.Ticket
	Last      *ticket.RunRecord
	Before    time.Time
	Version   int
	Handed    int
	HandedWhy string
	Redact    func(string) string
}

// carriedFrom reports whether rec, the record of ticket t's last run, is one
// a new run carries the end of: a real run of the ticket's, never a shadow's,
// whose session ended on a declared reason, any of the bridge's, and that
// failed at its session with no commit verified or refused. A run that
// committed is continued from its branch, or its branch is a person's to
// settle.
func carriedFrom(rec *ticket.RunRecord, t *ticket.Ticket) bool {
	return rec.Ticket == t.ID && !rec.IsShadow() && rec.Declared != "" && rec.SessionEnd == ticket.SessionDeclared &&
		rec.Status == ticket.StatusFailed && rec.Failure != nil && rec.Failure.Stage == StageSession &&
		rec.VerifiedCommit == "" && rec.RefusedCommit == "" && !rec.Pushed
}

// Input is the carried input: a line of the run's own saying what this run
// is and why it is given the last run's end; the ticket's version then and
// now, and whether its text changed since; how the last run ended, as a
// round's input says it (ended), each part cut to endMax runes; and the
// comments people wrote since it started, as a round's input gives them
// (comments), those before Before alone where it is set.
func (e LastEnd) Input() (*Carried, error) {
	switch {
	case e.Redact == nil:
		return nil, errors.New("a new run's carried input is not built without the run's redaction: every text in it has the run's secrets taken out")
	case e.Last == nil || e.Ticket == nil:
		return nil, errors.New("a new run's carried input is built from its ticket and the record of its last run")
	}
	w := &roundWriter{redact: e.Redact}
	rec := e.Last
	run := w.span(rec.RunID)
	// A shadow's declaration whose commits never reached origin is carried
	// too (declaredUnpushed), and says so.
	what := "declared its outcome and committed nothing"
	if rec.VerifiedCommit != "" || rec.RefusedCommit != "" {
		what = "declared its outcome, and what it committed never reached origin"
	}
	w.line(fmt.Sprintf("This run is a new run of the ticket, on a new branch, and no round is counted for it: the ticket's last run, %s, %s, so no branch carries what it said or what was answered. What its record says of how it ended follows, each part cut to its first %d characters, and then what people have written on the ticket since it started, which may answer it.", run, what, endMax))
	switch then := fmt.Sprintf("The ticket was at version `%d` when run %s was claimed, and is at version `%d` now", rec.TicketVersion, run, e.Version); {
	case rec.TicketVersion == 0:
		w.line(fmt.Sprintf("Run %s's record names no version of the ticket it was handed; the ticket is at version `%d` now, as it stands above.", run, e.Version))
	case e.HandedWhy != "":
		w.line(then + ": whether its text has changed since could not be told (" + w.span(e.HandedWhy) + "), so read the ticket above as it stands now.")
	case e.Handed == rec.TicketVersion:
		w.line(then + ": its status and its comments have moved since, and its text, all a run is handed of it, is as run " + run + " was handed it.")
	default:
		w.line(then + ", and its text has changed since: the ticket above is as it stands now, and the change may be the answer.")
	}
	w.line(fmt.Sprintf("Run %s ended %s.", run, w.span(rec.Status)))
	ended(w, rec)
	comments(w, e.Ticket, rec, e.Before)
	return &Carried{Last: rec.RunID, text: w.b.String()}, nil
}

// carried is the input a new run of t carries of the ticket's last run
// (LastEnd), nil where the ticket has none or it ended otherwise
// (carriedFrom): its last run by its comments (Ticket.LatestRun), saasy's,
// so never a shadow's, which writes none, and a gate-again's or a write in a
// claim's place, which declares nothing, carries nothing; where before is
// set, a shadow's real run's start, its last run among the comments before
// it, and the comments given those before it alone. version is the ticket's
// version the run is handed. A record that cannot be read is said, and the
// run goes on without it, as it went before.
func (d *Driver) carried(ctx context.Context, t *ticket.Ticket, before time.Time, version int, redact func(string) string, warn func(string, ...any)) *Carried {
	shown := *t
	if !before.IsZero() {
		shown.Comments = slices.DeleteFunc(slices.Clone(t.Comments), func(c ticket.Comment) bool { return !c.At.Before(before) })
	}
	last := shown.LatestRun()
	if last == "" {
		return nil
	}
	rec, err := d.Service.Store.ReadRun(last)
	if err != nil {
		warn("the record of the ticket's last run, %s, cannot be read, so this new run carries nothing of how it ended: %s", redact(printable(last)), redact(printable(err.Error())))
		return nil
	}
	if !carriedFrom(rec, t) {
		return nil
	}
	handed, why := d.Service.HandedVersion(ctx, rec, t)
	in, err := LastEnd{Ticket: t, Last: rec, Before: before, Version: version, Handed: handed, HandedWhy: why, Redact: redact}.Input()
	if err != nil {
		warn("%v", err)
		return nil
	}
	return in
}

package ticket

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"
)

// unhanded are the fields of a ticket that are none of the text a run is
// handed, so that a change of them alone revises nothing: its status, its
// comments, its version and the time, machine, and author of its last write;
// the daemon's counts and marks; who builds it, its Builder and its shadow's,
// since the work is the same whoever does it; what a person approved, the
// round, which lets the work go on and says nothing of it; the review a
// person asked saasy to post and its post, which a round reads from the code
// host; the word that the pull request is ready to merge, whom the daemon then
// asked, and the merge it asked for, which say that the work is over; a
// request for access; and the
// priority and the urgency, which schedule the work. Every other field counts
// as its text: the title and the body, and what is set beside them, the
// model, the limits, and the allowances among them, and those no prompt holds
// too, such as its track.
var unhanded = []string{"schema_version", "status", "comments", "version", "updated_at", "machine", "author", "run", "retries", "rounds", "returned_by", "round_runs", fieldLane, fieldOwed, "last_review", "to", "shadow", "approved", "review_request", "review_post", "merge_ready", "merge_ask", "merge", "request", "priority", "urgent"}

// Revised reports whether ticket b holds otherwise than ticket a anything a
// run is handed of it: a person's revision between the two, as a run's own
// moves and comments are not.
func Revised(a, b *Ticket) (bool, error) {
	af, err := fieldsOf(a)
	if err != nil {
		return false, err
	}
	bf, err := fieldsOf(b)
	if err != nil {
		return false, err
	}
	for _, name := range ticketFields {
		if !slices.Contains(unhanded, name) && !bytes.Equal(af[name], bf[name]) {
			return true, nil
		}
	}
	return false, nil
}

// HandedVersion is the ticket_version a shadow of real run, real, writes at
// its start, t its ticket as it reads now: the ticket's version stands for
// the text the run was handed, and the real run's moves raise it with no
// revision of that text. So it is real's own ticket_version where the ticket
// as real's claim wrote it, read from the records' history (the commit that
// added real's record, which the claim wrote with the ticket), holds what t
// holds of everything a run is handed (Revised), and t's version where a
// person revised it since, which skews the shadow. A real run's record from
// before version 5, holding none, gives t's version, and the shadow is then
// unknown by its real run's absence. Where the history cannot be read, none
// is given, and why says so.
func (s *Service) HandedVersion(ctx context.Context, real *RunRecord, t *Ticket) (version int, why string) {
	if real.TicketVersion == 0 {
		return t.Version, ""
	}
	if s.Repo == nil {
		return 0, "the records are no git repository, so the ticket as its real run's claim wrote it cannot be read"
	}
	commit, err := s.Repo.AddedIn(ctx, filepath.ToSlash(s.Store.Rel(s.Store.RunPath(real.RunID))))
	if err == nil && commit == "" {
		err = fmt.Errorf("no commit of the records adds real run %s's record", real.RunID)
	}
	var raw []byte
	if err == nil {
		raw, err = s.Repo.FileAt(ctx, commit, filepath.ToSlash(s.Store.Rel(s.Store.TicketPath(t.ID))), maxRecord)
	}
	if err == nil && raw == nil {
		err = fmt.Errorf("the records' commit %s of real run %s's claim holds no ticket %s", commit, real.RunID, t.ID)
	}
	var claimed *Ticket
	if err == nil {
		claimed, err = ValidateTicketJSON(raw)
	}
	var revised bool
	if err == nil {
		revised, err = Revised(claimed, t)
	}
	switch {
	case err != nil:
		return 0, fmt.Sprintf("the ticket as its real run's claim wrote it could not be read from the records' history: %v", err)
	case revised:
		return t.Version, ""
	}
	return real.TicketVersion, ""
}

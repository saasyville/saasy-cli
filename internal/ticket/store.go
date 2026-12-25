package ticket

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Store is the file half of one project's records repo: tickets/, runs/,
// and conflicts/. It knows nothing about git or the index; Service wires
// the three together. Constructed per records path.
type Store struct {
	Dir string
	// Kinds are the kinds of the project's Builders by name, as its charter
	// gives them, which a version 1 run record is read with (runUp); a
	// Builder it does not name is read as code.
	Kinds map[string]string
}

// Tickets is the ticket directory.
func (s Store) Tickets() string { return filepath.Join(s.Dir, "tickets") }

// Runs is the run record directory.
func (s Store) Runs() string { return filepath.Join(s.Dir, "runs") }

// Conflicts holds the remote version of every ticket whose sync conflicted:
// conflicts/<id>.json. Its presence is what "in conflict" means.
func (s Store) Conflicts() string { return filepath.Join(s.Dir, "conflicts") }

// TicketPath is the file for one ticket.
func (s Store) TicketPath(id string) string { return filepath.Join(s.Tickets(), id+".json") }

// RunPath is the file for one run record.
func (s Store) RunPath(runID string) string { return filepath.Join(s.Runs(), runID+".json") }

// ConflictPath is the remote copy kept for a conflicted ticket.
func (s Store) ConflictPath(id string) string { return filepath.Join(s.Conflicts(), id+".json") }

// Rel returns a path relative to the records dir, for git.
func (s Store) Rel(path string) string {
	rel, err := filepath.Rel(s.Dir, path)
	if err != nil {
		return path
	}
	return rel
}

// Ensure creates the directories the store needs.
func (s Store) Ensure() error {
	for _, d := range []string{s.Tickets(), s.Runs()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", d, err)
		}
	}
	return nil
}

// InvalidError is a ticket that fails validation: a file read that is not a
// valid ticket, or one that was to be written and was not (ReadTicket,
// WriteTicket). Nothing is written.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

// ReadTicket loads and validates one ticket file. A file that is not a valid
// ticket is an InvalidError.
func (s Store) ReadTicket(id string) (*Ticket, error) {
	raw, err := os.ReadFile(s.TicketPath(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no ticket %s in %s", id, s.Dir)
		}
		return nil, err
	}
	t, err := ValidateTicketJSON(raw)
	if err != nil {
		return nil, &InvalidError{Err: fmt.Errorf("%s: %w", s.TicketPath(id), err)}
	}
	return t, nil
}

// WriteTicket validates and writes one ticket, atomically (write to a
// temporary file in the same directory, then rename). A ticket that fails
// validation is an InvalidError, and nothing is written.
func (s Store) WriteTicket(t *Ticket) error {
	t.Normalize()
	if err := t.Validate(); err != nil {
		return &InvalidError{Err: err}
	}
	raw, err := Encode(t)
	if err != nil {
		return err
	}
	// Round-trip through the schema so a bug in Encode can never land an
	// invalid file.
	if _, err := ValidateTicketJSON(raw); err != nil {
		return &InvalidError{Err: fmt.Errorf("refusing to write %s: %w", t.ID, err)}
	}
	return writeAtomic(s.TicketPath(t.ID), raw)
}

// ReadRun loads and validates one run record.
func (s Store) ReadRun(runID string) (*RunRecord, error) {
	raw, err := os.ReadFile(s.RunPath(runID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no run %s in %s", runID, s.Dir)
		}
		return nil, err
	}
	r, err := validateRunJSON(raw, s.Kinds)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.RunPath(runID), err)
	}
	// A record under one run's name that says it is another's is neither's.
	if r.RunID != runID {
		return nil, fmt.Errorf("%s: the record names run %q, not the run its file is named for", s.RunPath(runID), r.RunID)
	}
	return r, nil
}

// WriteRun validates and writes one run record atomically.
func (s Store) WriteRun(r *RunRecord) error {
	r.Normalize()
	if err := r.Validate(); err != nil {
		return err
	}
	raw, err := Encode(r)
	if err != nil {
		return err
	}
	if _, err := ValidateRunJSON(raw); err != nil {
		return fmt.Errorf("refusing to write run %s: %w", r.RunID, err)
	}
	if err := writeAtomic(s.RunPath(r.RunID), raw); err != nil {
		return err
	}
	r.Written = r.SchemaVersion
	return nil
}

// Invalid is a file the store could not accept, reported by doctor-state
// and skipped by the index.
type Invalid struct {
	Path string `json:"path"`
	Err  string `json:"error"`
}

// Scan walks the store and returns every valid ticket and run, plus the
// files that failed validation. It never stops at a bad file.
func (s Store) Scan() (tickets []*Ticket, runs []*RunRecord, invalid []Invalid, err error) {
	for _, p := range listJSON(s.Tickets()) {
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			invalid = append(invalid, Invalid{Path: p, Err: rerr.Error()})
			continue
		}
		t, verr := ValidateTicketJSON(raw)
		if verr != nil {
			invalid = append(invalid, Invalid{Path: p, Err: verr.Error()})
			continue
		}
		if want := filepath.Base(p); want != t.ID+".json" {
			invalid = append(invalid, Invalid{Path: p, Err: fmt.Sprintf("file name does not match ticket id %s", t.ID)})
			continue
		}
		tickets = append(tickets, t)
	}
	for _, p := range listJSON(s.Runs()) {
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			invalid = append(invalid, Invalid{Path: p, Err: rerr.Error()})
			continue
		}
		r, verr := validateRunJSON(raw, s.Kinds)
		if verr != nil {
			invalid = append(invalid, Invalid{Path: p, Err: verr.Error()})
			continue
		}
		runs = append(runs, r)
	}
	return tickets, runs, invalid, nil
}

// RunsOf returns the records of a ticket's runs, as the records repo has
// them, in no order. A run file that cannot be read or is not valid is passed
// over: it cannot say whose it is. So is one whose run_id is not the name of
// its file, as ReadRun refuses it: a write made by that run_id would land in
// another file, another ticket's among them.
//
// The records repo is pushed to by every machine of the project, and each
// record carries the clock of whoever wrote it. So the answer is fit for
// refusing with (the records hold a run of the ticket that another machine
// made and has not ended), and for finding a ticket's latest run where the
// records are the truth (LatestRun), never for telling which of two runs'
// commits came first: what a run does with an earlier run's commit it takes
// from this machine's own files. A shadow's record is no run of the ticket's:
// ShadowsOf reads them.
func (s Store) RunsOf(ticketID string) []*RunRecord {
	return s.runsOf(map[string]bool{ticketID: true}, realRun)[ticketID]
}

// ShadowsOf is RunsOf of the ticket's shadows alone, the lookup of their own
// that no rule of the ticket's runs reads.
func (s Store) ShadowsOf(ticketID string) []*RunRecord {
	return s.runsOf(map[string]bool{ticketID: true}, (*RunRecord).IsShadow)[ticketID]
}

// AllRuns is every record of the run files, real or shadow, by ticket, from
// one read: the daemon's shadows read from it the real run each shadows,
// their tries, and their batches' counts.
func (s Store) AllRuns() map[string][]*RunRecord { return s.runsOf(nil, nil) }

// realRun keeps a real run's record, and no shadow's.
func realRun(r *RunRecord) bool { return !r.IsShadow() }

// runsOf is RunsOf for each ticket of ids, every ticket's where ids is nil,
// by ticket, from one read of the run files, of the records keep keeps, every
// one where it is nil.
func (s Store) runsOf(ids map[string]bool, keep func(*RunRecord) bool) map[string][]*RunRecord {
	runs := map[string][]*RunRecord{}
	for _, p := range listJSON(s.Runs()) {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if r, err := validateRunJSON(raw, s.Kinds); err == nil && (ids == nil || ids[r.Ticket]) && (keep == nil || keep(r)) && filepath.Base(p) == r.RunID+".json" {
			runs[r.Ticket] = append(runs[r.Ticket], r)
		}
	}
	return runs
}

// ShadowedRun is the real run a shadow of the ticket shadows: of its real
// runs' records that name a base commit and are no gate-again's, which name
// the run they continue, nor a round's, told by its attempt (FromBranch), the
// limit's record of a round among them though it names no run it continues,
// the one started first, so that every try of the ticket's shadow starts
// where its first real run did, and a batch holds the ticket by that run's
// level, copied at its claim, and its start; nil while none has claimed.
func ShadowedRun(runs []*RunRecord) *RunRecord {
	var first *RunRecord
	for _, r := range runs {
		if r.IsShadow() || r.BaseCommit == "" || r.Continues != "" || r.FromBranch() {
			continue
		}
		if first == nil || r.StartedAt.Before(first.StartedAt) || (r.StartedAt.Equal(first.StartedAt) && r.RunID < first.RunID) {
			first = r
		}
	}
	return first
}

// RealPullSettled reports whether ticket t's real pull request has settled,
// runs being its records, real and shadow: merged or closed, once and for
// good, whatever came after. It is the ticket done, a merge or a person's
// close; or any real run's record naming its merge (merged_commit), or failed
// at the review by the poll's write of a close without merging (StageReview),
// of t's project. No run of a ticket's shadow starts once it has, its first
// among them; it is the one rule the command, the daemon, the run, the
// gate-again, the keep, and the shadows' view (settledSQL, held to it by
// TestTheViewAndTheRuleAgreeOnASettledPullRequest) read.
func RealPullSettled(t *Ticket, runs []*RunRecord) bool {
	if t.Status == StatusDone {
		return true
	}
	for _, r := range runs {
		if r.IsShadow() || r.Ticket != t.ID || r.Project != t.Project {
			continue
		}
		if r.pullSettled() {
			return true
		}
	}
	return false
}

// pullSettled reports whether the record says that its pull request settled:
// its merge (merged_commit), or the poll's write of a close without merging
// (StageReview), which leaves the pull request's URL on the record.
func (r *RunRecord) pullSettled() bool {
	return r.MergedCommit != "" || r.Status == StatusFailed && r.Failure != nil && r.Failure.Stage == StageReview
}

// LatestRun is the ticket's newest record in the records' run files: of the
// records RunsOf finds, the one started last, the greater run ID of two that
// started at once; nil when there is none. The daemon's poll acts on a
// ticket's latest run by its comments (Ticket.LatestRun) only while it is
// this one too: the records are the truth across machines, and a ticket's
// runs follow one another, each claimed after the last one ended, minutes
// apart by any two clocks that agree to within that.
func (s Store) LatestRun(ticketID string) *RunRecord {
	return s.LatestRuns(ticketID)[ticketID]
}

// LatestRuns is LatestRun of each of ids, by ticket, from one read of the
// run files, so that the poll reads them once a tick for every ticket due;
// a ticket with no record has none.
func (s Store) LatestRuns(ids ...string) map[string]*RunRecord {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	latest := map[string]*RunRecord{}
	for id, runs := range s.runsOf(want, realRun) {
		for _, r := range runs {
			if l := latest[id]; l == nil || r.StartedAt.After(l.StartedAt) || (r.StartedAt.Equal(l.StartedAt) && r.RunID > l.RunID) {
				latest[id] = r
			}
		}
	}
	return latest
}

// ConflictIDs lists the tickets that have a kept remote copy.
func (s Store) ConflictIDs() []string {
	var ids []string
	for _, p := range listJSON(s.Conflicts()) {
		ids = append(ids, strings.TrimSuffix(filepath.Base(p), ".json"))
	}
	sort.Strings(ids)
	return ids
}

// InConflict reports whether a ticket has a kept remote copy.
func (s Store) InConflict(id string) bool {
	_, err := os.Stat(s.ConflictPath(id))
	return err == nil
}

// KeepConflict stores the remote version of a ticket beside the local one.
func (s Store) KeepConflict(id string, remote []byte) error {
	if err := os.MkdirAll(s.Conflicts(), 0o755); err != nil {
		return err
	}
	return writeAtomic(s.ConflictPath(id), remote)
}

// ClearConflict removes the kept remote copy.
func (s Store) ClearConflict(id string) error {
	err := os.Remove(s.ConflictPath(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func listJSON(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	sort.Strings(out)
	return out
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

package ticket

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// How two versions of a ticket meet: where the session's version of a ticket
// meets the daemon's side's, in the session's pull of the records folder, in
// the take's merge of the clone, and in the take's check before that merge,
// the session's changes are replayed onto the daemon's version, against the
// virtual base git would make of the merge bases, built a field at a time.
// The same function in all three, so that they agree on what a merged ticket
// is. git's merge stays binary; the records' merge is saasy's, field by
// field, and held by the take after it.

// daemonsOwn are the fields only the daemon's side writes: never replayed,
// and held by the take as a ticket's run is (sessionsWords).
var daemonsOwn = []string{"run", "retries", "rounds", "returned_by", "round_runs", fieldLane, fieldOwed, "last_review", "review_post", "merge_ask", "merge", "request", "author"}

// personsOwn are the fields a person alone sets: that the ticket's tests are
// for code that exists, which nothing before the merge goes by; which
// protected tests a run may change; whether a Builder below the task's level
// may take it; the rounds the Chief approved to start past the threshold,
// which `saasy ticket approve` alone writes; and which contract files a run
// may change. A person's own command from a terminal writes the machine's
// records and never crosses the take, so the Architect's clone is the one
// path they can take that is not a person's: the take holds them to main's
// version (personsWords), and the replay never carries them, as it never
// carries daemonsOwn.
var personsOwn = []string{"tests_for_existing_code", "test_allowance", "allow_below_tier", "approved", "contract_allowance"}

// clearedOnReady are the fields of daemonsOwn a person's move to ready clears
// (SetStatusByHand), which the replay carries and the take allows: the
// retries, the run that sent the ticket back, and the round's runs; not the
// ticket's round, which a person's ready leaves and the clone never changes,
// nor the poll's mark, which belongs to the pull request and outlives a
// person's ready.
var clearedOnReady = []string{"retries", "returned_by", "round_runs"}

// clearedOnMove is the field of daemonsOwn every move of the status a person
// makes clears (SetStatusByHand, Service.Update), whatever status it moves
// to, which the replay carries and the take allows with any such move: the
// run that sent the ticket back describes the machine's move alone.
const clearedOnMove = "returned_by"

// ticketFields are the top-level fields of a ticket by their names in the
// record, in its order.
var ticketFields = func() []string {
	var names []string
	typ := reflect.TypeFor[Ticket]()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		names = append(names, name)
	}
	return names
}()

// replayed are the fields the replay compares, in the record's order: every
// one but the comments, which are replayed as a log, the version and the
// time of the write, which the replay sets, the daemon's side's own, and a
// person's own.
var replayed = slices.DeleteFunc(slices.Clone(ticketFields), func(name string) bool {
	return name == "comments" || name == "version" || name == "updated_at" || slices.Contains(daemonsOwn, name) || slices.Contains(personsOwn, name)
})

// fieldsOf is a ticket's top-level fields by name, each in its canonical
// JSON; a field the record leaves out (omitempty) is absent.
func fieldsOf(t *Ticket) (map[string]json.RawMessage, error) {
	raw, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{}
	return fields, json.Unmarshal(raw, &fields)
}

// replay is the session's version of a ticket replayed onto the daemon's
// side's, against the ticket at the merge bases (bases, nil for none). A
// field is a side's change only where it differs from the virtual base's
// value, the bases folded a field at a time as git folds them (foldBases): a
// field the virtual base gives no value, and every field where it holds no
// ticket or the fold passed its bound, is changed on both sides. A comment is
// the session's new one only where no real merge base holds it, since one the
// daemon's side dropped is not the session's to bring back. Comments: the
// daemon's version's first, as they are, then
// the session's after the two versions' longest common prefix, compared
// whole, which is the comments' base, less any a base holds. Fields
// (replayed): one only the session changed takes the session's value, one
// only the daemon's side changed keeps the daemon's, one both changed to one
// value is no change, and one both changed to different values is a
// conflict, named in conflicts; with fields, the merge holds the session's
// value on every field the session changed, the conflicting ones included,
// and without, none (the comments carried alone). The daemon's own fields,
// and a person's (personsOwn), are the daemon's version's, but for the clears
// a person's moves make, with fields: where the session's version is ready
// with no run that sent it back, no real base's is so, and the merge is at
// ready, each of clearedOnReady is cleared in it; and wherever the session's
// move of the status stands in the merge, the merge's status other than the
// daemon's, the run that sent the ticket back (clearedOnMove) is cleared, so
// that no mark outlives a move it does not describe, and what the merge's
// status ends (endHolds) with it; and where the merge is at the session's
// status, a lane and a gate-again owed that the session let go of are let go of
// in it. When anything of the
// session's was applied, the version is the daemon's plus one and updated_at
// now; else the merge is the daemon's version as it was.
func replay(at *vcs.Bases, daemon, session *Ticket, now time.Time, fields bool) (*Ticket, []string, error) {
	var base folded
	if at != nil && !at.Over {
		var err error
		if base, err = foldBases(at); err != nil {
			return nil, nil, err
		}
	}
	bases := decodeBases(at)
	// changed reports whether a side's value of a field is not the virtual
	// base's.
	changed := func(name string, v json.RawMessage) bool {
		b, ok := base.values[name]
		return !ok || !bytes.Equal(v, b)
	}
	d, err := fieldsOf(daemon)
	if err != nil {
		return nil, nil, err
	}
	s, err := fieldsOf(session)
	if err != nil {
		return nil, nil, err
	}
	merged := maps.Clone(d)
	applied := false
	var conflicts []string
	for _, name := range replayed {
		sv, dv := s[name], d[name]
		if !changed(name, sv) || bytes.Equal(sv, dv) {
			continue
		}
		if changed(name, dv) {
			conflicts = append(conflicts, name)
		}
		if !fields {
			continue
		}
		if sv == nil {
			delete(merged, name)
		} else {
			merged[name] = sv
		}
		applied = true
	}
	if fields && clearedByHand(session) && !slices.ContainsFunc(bases, clearedByHand) && bytes.Equal(merged["status"], s["status"]) {
		for _, f := range clearedOnReady {
			if merged[f] != nil {
				delete(merged, f)
				applied = true
			}
		}
	}
	if fields && !bytes.Equal(merged["status"], d["status"]) && merged[clearedOnMove] != nil {
		delete(merged, clearedOnMove)
		applied = true
	}
	// A lane and a debt that every base held and the session let go of, as the
	// moves between left the ticket: at another status the daemon's side has
	// moved it since, and holds what it holds by its own word.
	for _, f := range []string{fieldLane, fieldOwed} {
		if !fields || s[f] != nil || d[f] == nil || !bytes.Equal(merged["status"], s["status"]) {
			continue
		}
		held, err := heldByAll(bases, f, d[f])
		if err != nil {
			return nil, nil, err
		}
		if held {
			delete(merged, f)
			applied = true
		}
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, nil, err
	}
	var m Ticket
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, err
	}
	common := 0
	for common < len(daemon.Comments) && common < len(session.Comments) && sameComment(daemon.Comments[common], session.Comments[common]) {
		common++
	}
	// based reports whether a base holds a comment: one the daemon's side has
	// dropped since is not the session's to bring back.
	based := func(c Comment) bool {
		return slices.ContainsFunc(bases, func(base *Ticket) bool {
			return base != nil && slices.ContainsFunc(base.Comments, func(x Comment) bool { return sameComment(x, c) })
		})
	}
	m.Comments = slices.Clone(daemon.Comments)
	for _, c := range session.Comments[common:] {
		if !based(c) {
			m.Comments = append(m.Comments, c)
			applied = true
		}
	}
	if applied {
		m.Version, m.UpdatedAt = daemon.Version+1, now.UTC()
	}
	m.Normalize()
	return &m, conflicts, nil
}

// encodeValid is a ticket as its record, held to the schema as a write is.
func encodeValid(t *Ticket) ([]byte, error) {
	raw, err := Encode(t)
	if err != nil {
		return nil, err
	}
	if _, err := ValidateTicketJSON(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// clearedByHand reports whether a version is ready with no run that sent it
// back, as a person's move to ready leaves it (Ticket.ReadiedByHand), whatever
// its counts.
func clearedByHand(t *Ticket) bool {
	return t != nil && t.ReadiedByHand()
}

// heldByAll reports whether there is a base and each holds v for the field.
func heldByAll(bases []*Ticket, field string, v json.RawMessage) (bool, error) {
	for _, b := range bases {
		if b == nil {
			return false, nil
		}
		held, err := fieldsOf(b)
		if err != nil || !bytes.Equal(held[field], v) {
			return false, err
		}
	}
	return len(bases) > 0, nil
}

// ticketOf is the ID a path names under tickets/, "" for any other path.
func ticketOf(path string) string {
	id, ok := strings.CutSuffix(strings.TrimPrefix(path, takenTickets), ".json")
	if !ok || !strings.HasPrefix(path, takenTickets) || !ValidID(id) {
		return ""
	}
	return id
}

// decodeBases are the real merge bases' versions of a ticket, decoded, nil
// for one that lacks it or holds no valid ticket.
func decodeBases(at *vcs.Bases) []*Ticket {
	if at == nil {
		return nil
	}
	bases := make([]*Ticket, len(at.Versions))
	for i, r := range at.Versions {
		if t, err := ValidateTicketJSON(r); len(r) > 0 && err == nil {
			bases[i] = t
		}
	}
	return bases
}

// folded is a ticket in the fold of the merge bases, a field at a time: held
// is false where it holds no ticket, and values are the replayed fields it
// gives a value, nil for one the record leaves out; a field it gives none is
// not among them.
type folded struct {
	held   bool
	values map[string]json.RawMessage
}

// foldedOf is one version at a commit of the fold: none for no file (nil), a
// ticket with no value where it holds no valid one, the empty version of a
// link, a folder, or a submodule at the path among them (vcs.BasesAt), and
// else its fields.
func foldedOf(raw []byte) (folded, error) {
	if raw == nil {
		return folded{}, nil
	}
	t, err := ValidateTicketJSON(raw)
	if err != nil {
		return folded{held: true}, nil
	}
	f, err := fieldsOf(t)
	if err != nil {
		return folded{}, err
	}
	values := map[string]json.RawMessage{}
	for _, name := range replayed {
		values[name] = f[name]
	}
	return folded{held: true, values: values}, nil
}

// foldBases is git's virtual base of the merge bases, built for a ticket a
// field at a time: the first base's version, and each next one met with the
// fold so far against the fold of their own merge bases (meet). None for no
// base.
func foldBases(at *vcs.Bases) (folded, error) {
	if at == nil || len(at.Versions) == 0 {
		return folded{}, nil
	}
	acc, err := foldedOf(at.Versions[0])
	if err != nil {
		return folded{}, err
	}
	for k := 1; k < len(at.Versions); k++ {
		next, err := foldedOf(at.Versions[k])
		if err != nil {
			return folded{}, err
		}
		var under *vcs.Bases
		if k < len(at.Under) {
			under = at.Under[k]
		}
		base, err := foldBases(under)
		if err != nil {
			return folded{}, err
		}
		acc = meet(acc, next, base)
	}
	return acc, nil
}

// meet is two versions of the fold met against their own merge base's, as
// git's inner merge meets two bases, a field at a time: a field the two hold
// alike, that value; held apart, the value of the one that differs from their
// merge base's; apart from each other and from it, or without a value on
// either side or at the base, none. A ticket one lacks is the other's where
// their merge base lacks it too, and else has no value for any field.
func meet(a, b, base folded) folded {
	switch {
	case !a.held && !b.held:
		return folded{}
	case !a.held || !b.held:
		if base.held {
			return folded{held: true}
		}
		if a.held {
			return a
		}
		return b
	}
	met := folded{held: true, values: map[string]json.RawMessage{}}
	for _, name := range replayed {
		av, aok := a.values[name]
		bv, bok := b.values[name]
		at, ok := base.values[name]
		switch {
		case !aok || !bok:
		case bytes.Equal(av, bv):
			met.values[name] = av
		case !ok:
		case bytes.Equal(av, at):
			met.values[name] = bv
		case bytes.Equal(bv, at):
			met.values[name] = av
		}
	}
	return met
}

// carried is the daemon's version with the session's comments carried onto
// it (the replay without fields), as a record.
func carried(bases *vcs.Bases, daemon, session *Ticket, now time.Time) ([]byte, error) {
	t, _, err := replay(bases, daemon, session, now, false)
	if err != nil {
		return nil, err
	}
	return encodeValid(t)
}

// replayPulled is the ConflictFunc of the Architect's clone's pull: ours is
// the session's version, theirs the records folder's. With no field in
// conflict the ticket is the replay, and nothing is kept; with one, tickets/
// holds the folder's version with the session's comments carried onto it and
// conflicts/ the replay with the session's value on every field it changed,
// so that resolve chooses fields alone and either keep passes the take. A
// ticket held in conflict already (held, the tickets with a conflicts/ file
// before the pull) takes the folder's version with the session's comments in
// tickets/, and its conflicts/ file follows after the merge (followConflicts).
// A replay that is no valid ticket, or a side that is none, is kept the same
// way round: the folder's version in tickets/, with the session's comments
// when that is valid, and the session's own under conflicts/, or, for a
// ticket held in conflict already, conflicts/ left as it was. A run's record
// is the folder's version. kept records each kept conflict's warning by path.
func (s *Service) replayPulled(held map[string][]byte, kept map[string]string) vcs.ConflictFunc {
	return func(path string, bases *vcs.Bases, ours, theirs []byte) ([]byte, []string, error) {
		id := ticketOf(path)
		switch {
		case id == "" && strings.HasPrefix(path, takenRuns) && len(theirs) > 0:
			return theirs, nil, nil
		case id == "" || len(ours) == 0 || len(theirs) == 0:
			return s.keepRemoteOnConflict(path, ours, theirs)
		}
		now, why := s.now(), ""
		folder, ferr := ValidateTicketJSON(theirs)
		session, serr := ValidateTicketJSON(ours)
		switch {
		case ferr != nil:
			why = "the records' version is no ticket this binary can read: " + ferr.Error()
		case serr != nil:
			why = "this session's version is no valid ticket: " + serr.Error()
		}
		if why == "" {
			merged, conflicts, err := replay(bases, folder, session, now, true)
			if err != nil {
				return nil, nil, err
			}
			full, err := encodeValid(merged)
			switch {
			case err != nil:
				why = "this session's changes replayed onto the records' version are no valid ticket: " + err.Error()
			case held[id] != nil:
				if local, err := carried(bases, folder, session, now); err == nil {
					return local, nil, nil
				}
			case len(conflicts) == 0:
				return full, nil, nil
			default:
				local, err := carried(bases, folder, session, now)
				if err != nil {
					return nil, nil, err
				}
				if err := s.Store.KeepConflict(id, full); err != nil {
					return nil, nil, err
				}
				kept[path] = fmt.Sprintf("conflict kept for %s: the records and this session both changed %s, each to its own value; %s%s", path, strings.Join(conflicts, ", "), keepsSay(id), bothKeep)
				return local, []string{s.Store.Rel(s.Store.ConflictPath(id))}, nil
			}
		}
		if why == "" {
			why = "the records' version with this session's comments is no valid ticket"
		}
		local := theirs
		if folder != nil && session != nil {
			if c, err := carried(bases, folder, session, now); err == nil {
				local = c
			}
		}
		conflicts := "conflicts/ this session's own"
		if held[id] == nil {
			if err := s.Store.KeepConflict(id, ours); err != nil {
				return nil, nil, err
			}
		} else {
			conflicts = "conflicts/ is left as it was"
		}
		kept[path] = fmt.Sprintf("conflict kept for %s: %s, so the two versions are not merged: tickets/ holds the records' version and %s; %s", path, why, conflicts, keepsSay(id))
		return local, []string{s.Store.Rel(s.Store.ConflictPath(id))}, nil
	}
}

// keepsSay is what the pull's warning says of resolve's two keeps.
func keepsSay(id string) string {
	return fmt.Sprintf("`saasy ticket resolve %s --keep local|remote` shows both: --keep local keeps the records' version and drops every field this session changed, the conflicting ones and the rest, and --keep remote keeps this session's", id)
}

// bothKeep is said of a conflict whose two versions both carry the session's
// comments.
const bothKeep = "; this session's comments are kept either way"

// replayTaken is the ConflictFunc of the take's merge: ours is the records'
// version, theirs the session's. With no field in conflict the ticket is the
// replay, which the result check then holds to main's version; with one, or a
// replay that is no valid ticket, the merge is refused, naming the ticket, for
// the session's next command to settle in its clone; a path one side deleted
// refuses it too. Any other file is main's version, a run's record among
// them. Nothing is ever written beside the merge: a refusal aborts it, and
// the records' work tree is as it was.
func (s *Service) replayTaken(path string, bases *vcs.Bases, ours, theirs []byte) ([]byte, []string, error) {
	if len(ours) == 0 || len(theirs) == 0 {
		side := "the records"
		if len(theirs) == 0 {
			side = "the session"
		}
		return nil, nil, &TakeRefusedError{Why: fmt.Sprintf("changes %s, which %s deleted, and a record one side deleted is not merged: nothing of the session's is written into the records for it", vcs.Printable(path, 120), side)}
	}
	id := ticketOf(path)
	if id == "" {
		return ours, nil, nil
	}
	invalid := func(err error) error {
		return &TakeRefusedError{Ticket: id, Why: fmt.Sprintf("changes %s, which replayed onto the records' version is no valid ticket: %v", path, err)}
	}
	records, err := ValidateTicketJSON(ours)
	if err != nil {
		return nil, nil, invalid(err)
	}
	session, err := ValidateTicketJSON(theirs)
	if err != nil {
		return nil, nil, invalid(err)
	}
	merged, conflicts, err := replay(bases, records, session, s.now(), true)
	if err != nil {
		return nil, nil, err
	}
	if len(conflicts) > 0 {
		return nil, nil, &TakeRefusedError{Ticket: id, Fields: conflicts, Why: fmt.Sprintf("changes %s, whose %s the records changed too, to another value, so the two versions do not meet", path, strings.Join(conflicts, ", "))}
	}
	out, err := encodeValid(merged)
	if err != nil {
		return nil, nil, invalid(err)
	}
	return out, nil, nil
}

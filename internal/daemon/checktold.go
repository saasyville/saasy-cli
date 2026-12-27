package daemon

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What the fail-to-pass check found is told by the daemon, since the check
// writes nothing to the records: a verdict by a comment on its ticket, and by
// a note to the Architect where that brings one, and a group's failed machine
// tests by a note. What is told, and in which words, is package run's
// (run.TellFailToPass). The check's own files say what is untold, and say it
// was told only once the write was made, so a stop between the two is mended
// by a look in the records before each write.

// checkTold is what the daemon keeps from tick to tick of what it tells. The
// tick's goroutine's alone.
type checkTold struct {
	// files are the project's files of the check as last looked at, by path.
	files map[string]*checkFile
	// written are what was written and is not marked in its file yet, with the
	// note's ID. A comment whose landing at origin is not known is in no record
	// here, and only this keeps it from a second write.
	written map[checkKey]string
	// failed are the tellings whose write failed, by how many had failed by
	// then (fails).
	failed map[checkKey]int
	fails  int
	// said is what was last said of a file, or of a telling's write or mark.
	said map[checkKey]string
}

// checkKey is one of the check's files, or a telling by what it tells: its
// file, which of its writes it is, and the facts that its mark compares. The
// words are no part of it, since they change with the ticket's title and with
// what the ticket says of its tests.
type checkKey struct {
	path  string
	note  bool
	facts run.FailToPassFacts
}

// checkFile is one file as last looked at: its time and its size on the disk,
// and whether a later look is needed though neither has changed, for something
// left to tell, or for a read that failed.
type checkFile struct {
	at    time.Time
	size  int64
	again bool
}

// checkTelling is one comment or one note to write.
type checkTelling struct {
	key checkKey
	// told is what the write tells, for its mark.
	told run.FailToPassTold
	// ticket is the merged ticket the comment goes on, or the one a note is
	// about, and version the version the comment goes on at.
	ticket  string
	version int
	// comment is the comment's text, "" for a note.
	comment string
	note    run.FailToPassNote
}

// noteToArchitect is the write of a note (ticket.Service.Create), and markTelling
// the mark in the check's file; a test stands in for each.
var (
	noteToArchitect = (*ticket.Service).Create
	markTelling     = run.MarkFailToPassTold
)

// tellCheck writes one comment or one note of what the check found, where
// something is untold: a group's failed machine tests first, then the
// verdicts, the one that ended first ahead, and behind them all what a write
// failed for, the one that failed longest ago ahead. It is the last step of a
// tick whose records are up to date and were read, whatever else kept that tick
// from starting a run. It waits for a tick that finds the machine's lock free,
// since only then can the mark be made and no piece of work is changing the
// files.
//
// What the records hold already is only marked: a write whose mark a stop or a
// held lock prevented. A mark that finds the lock held again is the last thing
// the tick does, since a piece of work goes on by then.
func (s *server) tellCheck(ctx context.Context) {
	paths := s.checkFilesToRead()
	if len(paths) == 0 || ctx.Err() != nil {
		return
	}
	if run.ReadFailToPassLock(s.o.Paths).State != run.LockFree {
		// Not looked at: each is there to be read at the next tick too.
		return
	}
	tellings := s.checkTellings(paths)
	slices.SortStableFunc(tellings, func(a, b checkTelling) int {
		return cmp.Compare(s.checkTold.failed[a.key], s.checkTold.failed[b.key])
	})
	for _, t := range tellings {
		note, there, err := s.checkInRecords(t)
		if err != nil {
			s.sayOfCheck(t.key, "the records could not be asked whether they hold what the fail-to-pass check found; it is told once they can", err, "ticket", t.ticket)
			return
		}
		if there {
			if s.markTold(t, note) == run.ToldLockHeld {
				return
			}
			continue
		}
		// None is begun once the daemon is stopping. One begun is finished
		// inside its own bound.
		if ctx.Err() != nil {
			return
		}
		if note, there = s.writeTelling(ctx, t); there {
			s.markTold(t, note)
		}
		return
	}
}

// checkFilesToRead are the paths of the project's files of the check that may
// hold something untold: each at the daemon's start, then those that changed
// since they were read, by their time and size on the disk, and those to be
// read again. It opens none. The lock's text is no sign of a change, since
// another project's work writes over it.
func (s *server) checkFilesToRead() []string {
	c := &s.checkTold
	folder := s.o.Paths.FailToPass(s.o.Project)
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.sayOfCheck(checkKey{path: folder}, "the fail-to-pass check's folder could not be read; nothing of it is told until it can", err)
		return nil
	}
	delete(c.said, checkKey{path: folder})
	nights := s.o.Paths.FailToPassNights(s.o.Project)
	there := map[string]bool{}
	var paths []string
	for _, e := range entries {
		path := filepath.Join(folder, e.Name())
		if id, ok := strings.CutSuffix(e.Name(), ".json"); path != nights && (!ok || !ticket.ValidID(id)) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			// Gone, or replaced in this instant: the next tick finds it.
			continue
		}
		there[path] = true
		was := c.files[path]
		if was != nil && !was.again && was.at.Equal(info.ModTime()) && was.size == info.Size() {
			continue
		}
		if c.files == nil {
			c.files = map[string]*checkFile{}
		}
		// The time is taken before the read, so that a change after it is seen.
		// It is read again until a read finds nothing left.
		c.files[path] = &checkFile{at: info.ModTime(), size: info.Size(), again: true}
		paths = append(paths, path)
	}
	for path := range c.files {
		if !there[path] {
			delete(c.files, path)
			delete(c.said, checkKey{path: path})
		}
	}
	return paths
}

// checkTellings reads the files at paths and gives what they hold untold: the
// failed machine tests' notes, then each verdict's comment and note, the
// verdict that ended first ahead. A file that cannot be read, or whose ticket
// cannot, is said once and holds back no other.
func (s *server) checkTellings(paths []string) []checkTelling {
	redact := run.FailToPassRedact(s.o.Secrets.Redact)
	note := func(n run.FailToPassNote) run.FailToPassNote {
		return run.FailToPassNote{Title: s.o.Secrets.Redact(n.Title), Body: s.o.Secrets.Redact(n.Body)}
	}
	nights := s.o.Paths.FailToPassNights(s.o.Project)
	var groups, verdicts []checkTelling
	for _, path := range paths {
		var found []checkTelling
		file := checkKey{path: path}
		if path == nights {
			n, err := run.ReadFailToPassNights(s.o.Paths, s.o.Project)
			if err != nil {
				s.sayOfCheck(file, "a file of the fail-to-pass check cannot be read; nothing in it is told until it can", err)
				continue
			}
			if n != nil {
				for _, g := range n.UntoldGroups() {
					told := run.FailToPassTold{Group: &g}
					found = append(found, checkTelling{key: checkKey{path, true, told.Facts()}, told: told, ticket: g.Pending[0].Ticket, note: note(*g.MachineNote(redact))})
				}
			}
			groups = append(groups, found...)
		} else {
			v, err := run.ReadFailToPassVerdict(s.o.Paths, s.o.Project, strings.TrimSuffix(filepath.Base(path), ".json"))
			if err != nil {
				s.sayOfCheck(file, "a file of the fail-to-pass check cannot be read; nothing in it is told until it can", err)
				continue
			}
			if v != nil && v.Owes() {
				e, err := s.svc.Index.Get(s.o.Project, v.Ticket)
				if err != nil {
					s.sayOfCheck(file, "the ticket of a fail-to-pass verdict cannot be read; the verdict is told once it can", err)
					continue
				}
				told := run.FailToPassTold{Verdict: v}
				left, facts := v.Untold(e.Ticket, redact), told.Facts()
				if left.Comment != "" {
					found = append(found, checkTelling{key: checkKey{path, false, facts}, told: told, ticket: v.Ticket, version: e.Ticket.Version, comment: s.o.Secrets.Redact(left.Comment)})
				}
				if left.Note != nil {
					found = append(found, checkTelling{key: checkKey{path, true, facts}, told: told, ticket: v.Ticket, note: note(*left.Note)})
				}
			}
			verdicts = append(verdicts, found...)
		}
		delete(s.checkTold.said, file)
		s.checkTold.files[path].again = len(found) > 0
	}
	slices.SortStableFunc(verdicts, func(a, b checkTelling) int {
		return a.told.Verdict.EndedAt.Compare(b.told.Verdict.EndedAt)
	})
	return append(groups, verdicts...)
}

// checkInRecords is whether t was written already: by this daemon, whatever
// its words were then, or by the records as pulled, which know it by its words:
// a comment of saasy's with its text on its ticket, or a note of saasy's to the
// Architect with its title and its body, whatever became of the note since. note
// is the note's ID.
func (s *server) checkInRecords(t checkTelling) (note string, there bool, err error) {
	if note, there = s.checkTold.written[t.key]; there {
		return note, true, nil
	}
	if t.comment != "" {
		e, err := s.svc.Index.Get(s.o.Project, t.ticket)
		if err != nil {
			return "", false, err
		}
		return "", slices.ContainsFunc(e.Ticket.Comments, func(c ticket.Comment) bool {
			return c.Author == config.ActorSaasy && c.Text == t.comment
		}), nil
	}
	notes, err := s.svc.Index.List(ticket.Filter{Project: s.o.Project, To: config.RoleArchitect, Type: ticket.TypeNote, IncludeClosed: true})
	if err != nil {
		return "", false, err
	}
	for _, e := range notes {
		if n := e.Ticket; n.Author == config.ActorSaasy && n.Title == t.note.Title && n.Body == t.note.Body {
			return n.ID, true, nil
		}
	}
	return "", false, nil
}

// writeTelling writes t, and reports whether it counts as told, with the
// note's ID. One that failed goes behind those not tried yet.
func (s *server) writeTelling(ctx context.Context, t checkTelling) (note string, told bool) {
	c := &s.checkTold
	var err error
	what := "the Architect"
	if t.comment != "" {
		what = "the ticket"
		told, err = s.sayAtOrigin(ctx, t.ticket, t.version, t.comment)
	} else {
		note, err = s.noteOfCheck(ctx, t)
		told = err == nil
	}
	switch {
	case !told:
		if c.failed == nil {
			c.failed = map[checkKey]int{}
		}
		c.fails++
		c.failed[t.key] = c.fails
		s.sayOfCheck(t.key, what+" could not be told what the fail-to-pass check found; a later tick tries again", err, "ticket", t.ticket)
		return "", false
	case err != nil:
		s.log.Warn(what+" may not be told what the fail-to-pass check found: whether the comment is at origin is not known, or it could not be undone here, so it is counted as told", "ticket", t.ticket, "error", err.Error())
	case note != "":
		s.log.Info(what+" is told what the fail-to-pass check found", "ticket", t.ticket, "note", note)
	default:
		s.log.Info(what+" is told what the fail-to-pass check found", "ticket", t.ticket)
	}
	return note, true
}

// noteOfCheck files t's note to the Architect, bounded as a retry is and
// whatever becomes of ctx.
func (s *server) noteOfCheck(ctx context.Context, t checkTelling) (id string, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), retryTimeout)
	defer cancel()
	own := s.svc.As(config.ActorSaasy, "")
	// The charter gives the prefix of a new ticket's ID, and it may not read at
	// this tick, so it is the one of the ticket the note is about.
	own.Prefix, _, _ = strings.Cut(t.ticket, "-")
	filed, err := noteToArchitect(own, ctx, ticket.Ticket{Type: ticket.TypeNote, To: config.RoleArchitect, Title: t.note.Title, Body: t.note.Body})
	if err != nil {
		return "", err
	}
	return filed.ID, nil
}

// markTold marks in its file that t was told, by the note of the ID note where
// it is one. Where another holds the machine's lock by then, or the file cannot
// be written, it is kept as written, and only marked at a later tick.
func (s *server) markTold(t checkTelling, note string) run.FailToPassMarked {
	c := &s.checkTold
	if c.written == nil {
		c.written = map[checkKey]string{}
	}
	c.written[t.key] = note
	t.told.Note = note
	marked, err := markTelling(s.o.Paths, s.o.Project, t.told)
	switch {
	case err != nil:
		s.sayOfCheck(t.key, "what the fail-to-pass check found was told, and its file does not say so yet; a later tick marks it, and tells it no second time", err, "ticket", t.ticket)
	case marked != run.ToldLockHeld:
		delete(c.written, t.key)
		delete(c.failed, t.key)
		delete(c.said, t.key)
	}
	return marked
}

// sayOfCheck logs once what stands in the way of a file or a telling, by key,
// until its words change or it is over.
func (s *server) sayOfCheck(key checkKey, msg string, why error, attrs ...any) {
	c := &s.checkTold
	if c.said[key] == why.Error() {
		return
	}
	if c.said == nil {
		c.said = map[checkKey]string{}
	}
	c.said[key] = why.Error()
	s.log.Warn(msg, append(attrs, "why", why.Error())...)
}

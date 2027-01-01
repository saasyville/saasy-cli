package daemon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// pullsSweepEvery is how long the sweep of the project's pulls folder waits
// after its last before it runs again, and how old a half-made copy is when
// it takes it, by the wall clock: a copy and its history are made within a
// bound well under it, held by the wall clock as well as by the process's
// clock (internal/vcs/pulls.go), past which their staging folders are
// removed.
const pullsSweepEvery = time.Hour

// A shadowed ticket's folder for the reads and its shadow's outlive its end
// for its shadow's grade, which saasy cannot see: the keep (keptForShadow).
const (
	// keptFromFirstTry is how long they are kept from the start of the
	// ticket's first try, the real run its shadow builds beside
	// (ticket.ShadowedRun): room for a grade after a week away.
	keptFromFirstTry = 14 * 24 * time.Hour
	// keptFromShadowEnd is how long they are kept from the end of its newest
	// shadow, so that a shadow that ends late is graded still.
	keptFromShadowEnd = 3 * 24 * time.Hour
	// keptPastShadowBound is how long past its bound a shadow in_progress
	// keeps them, whatever the ticket's mark: as long as it may still be
	// going, by the measure of a dead shadow on another machine
	// (settleShadow), so that one never settled does not keep them for good.
	keptPastShadowBound = deadPast
)

// keptForShadow says why ticket t's folders for the reads, its own and its
// shadow's, are kept for its shadow at now, by runs, its records real and
// shadow: a shadow of it in_progress within its bound and
// keptPastShadowBound; or, where it holds a shadow's record, or is marked for
// a shadow and not judged owed none (owedNone, as judgedOwedNone asks the
// daemon's book), its first try started within keptFromFirstTry, or its
// newest shadow ended within keptFromShadowEnd. A shadow of the Builder its
// mark names that has run and not ended (run.ShadowOf: waiting to be
// continued, continued, or owed its next run) keeps them while its real pull
// request has not settled, whatever those days; once it has, by the one rule
// (ticket.RealPullSettled), which ends it, its wait ended at the ticket's last
// write, the settle's, from which its newest end counts, that newest end the
// graded Builder's (ticket.GradedShadows). "" where none holds.
func keptForShadow(t *ticket.Ticket, runs []*ticket.RunRecord, now time.Time, owedNone bool) string {
	shadowed := t.Shadow != "" && !owedNone
	for _, r := range runs {
		if !r.IsShadow() {
			continue
		}
		shadowed = true
		if r.Status == ticket.StatusInProgress && now.Before(r.LatestEnd().Add(keptPastShadowBound)) {
			return fmt.Sprintf("its shadow, run %s, is in_progress within its bound of %s%s, and %s", r.RunID, boundOf(r), waitsSaid(r), keptPastShadowBound)
		}
	}
	var ended time.Time
	for _, r := range ticket.GradedShadows(t, runs) {
		if r.EndedAt != nil && r.EndedAt.After(ended) {
			ended = *r.EndedAt
		}
	}
	if !shadowed {
		return ""
	}
	switch state := run.ShadowOf(t, runs, ""); {
	case state.Last == nil || state.Done || state.Going:
		// None run, one done, or one in_progress past its bound, held above.
	case state.Settled:
		if t.UpdatedAt.After(ended) {
			ended = t.UpdatedAt
		}
	default:
		return fmt.Sprintf("its shadow, run %s, has not ended (%s), and its real pull request has not settled", state.Last.RunID, state.Why)
	}
	if first := ticket.ShadowedRun(runs); first != nil && now.Before(first.StartedAt.Add(keptFromFirstTry)) {
		return fmt.Sprintf("its first try, run %s, started fewer than %d days ago", first.RunID, keptFromFirstTry/(24*time.Hour))
	}
	if !ended.IsZero() && now.Before(ended.Add(keptFromShadowEnd)) {
		return fmt.Sprintf("its shadow ended fewer than %d days ago", keptFromShadowEnd/(24*time.Hour))
	}
	return ""
}

// judgedOwedNone reports whether the daemon has judged ticket id's mark owed
// no shadow (notOwedNow), whatever the version or the charter's commit it was
// judged at, so that a merge that moves the ticket's version keeps nothing for
// a shadow never owed. A ticket not judged yet, after a restart among the
// cases, is not: its folders are kept as a mark keeps them until it is.
func (s *server) judgedOwedNone(id string) bool {
	_, judged := s.notOwed[id]
	return judged
}

// keepRuns are the records' runs, real and shadow, by ticket, which the keep
// reads (keptForShadow), read from one listing of the run files. It errs
// where their folder is there and cannot be listed, or where a run file in it
// cannot be read, is not valid, or is not named by its run ID, each such file
// said: a shadow's record among them may be the one that keeps a done
// ticket's folders, so that none is removed for runs not read whole.
func (s *server) keepRuns() (map[string][]*ticket.RunRecord, error) {
	entries, err := os.ReadDir(s.svc.Store.Runs())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	runs, unread := map[string][]*ticket.RunRecord{}, 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		r, err := s.svc.Store.ReadRun(strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			unread++
			s.log.Warn("a run file cannot be read, and no done ticket's copies for the reads are removed while it cannot", "file", filepath.Join(s.svc.Store.Runs(), e.Name()), "error", err.Error())
			continue
		}
		runs[r.Ticket] = append(runs[r.Ticket], r)
	}
	if unread > 0 {
		return nil, fmt.Errorf("%d run files cannot be read", unread)
	}
	return runs, nil
}

// onceRuns is keepRuns read at most once, at its first call: a pass of the
// sweep reads the runs only where a done ticket's folder is there to judge,
// and says each run file it cannot read once.
func (s *server) onceRuns() func() (map[string][]*ticket.RunRecord, error) {
	var (
		runs map[string][]*ticket.RunRecord
		err  error
		read bool
	)
	return func() (map[string][]*ticket.RunRecord, error) {
		if !read {
			read = true
			runs, err = s.keepRuns()
		}
		return runs, err
	}
}

// sweepPulls makes the project's pulls folder where it is missing, where the
// runs copy their verified commits for the reads (vcs.BuilderRepo.ForReads),
// and, at the daemon's start and then at most once each pullsSweepEvery,
// removes what no reader needs there and in its shadows folder: the folders
// of each ticket the records hold done, but those kept for its shadow
// (keptForShadow) or whose runs cannot all be read (onceRuns), or do not
// hold, and in each other ticket's folder a
// half-made copy or history left over pullsSweepEvery (vcs.SweepHalfMade). A
// name at either folder's top that is no ticket's folder, the shadows folder
// aside at the pulls folder's, is left alone and said, and nothing is removed
// where the records' tickets folder is not there to judge by. Called on the
// tick's goroutine, as the reconcile is.
func (s *server) sweepPulls() {
	now := s.now()
	if !s.pullsSwept.IsZero() && now.Sub(s.pullsSwept) < pullsSweepEvery {
		return
	}
	s.pullsSwept = now
	dir := s.o.Paths.Pulls(s.o.Project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.log.Warn("the project's pulls folder could not be made, and no run copies its commit for the reads until it is", "folder", dir, "error", err.Error())
		return
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		s.log.Warn("the project's pulls folder is no folder of its own, and is not swept: put a folder there", "folder", dir)
		return
	}
	if info, err := os.Stat(s.svc.Store.Tickets()); err != nil || !info.IsDir() {
		s.log.Warn("the records' tickets cannot be read, and the project's pulls folder is not swept until they can", "folder", s.svc.Store.Tickets())
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		s.log.Warn("the project's pulls folder cannot be listed, and is not swept", "folder", dir, "error", err.Error())
		return
	}
	runs := s.onceRuns()
	for _, e := range entries {
		if e.Name() == vcs.ShadowsDir {
			continue
		}
		if !ticket.ValidID(e.Name()) || !e.IsDir() {
			s.log.Warn("the project's pulls folder holds what is no ticket's folder, and it is left alone: move it away", "path", filepath.Join(dir, e.Name()))
			continue
		}
		s.sweepTicketPulls(e.Name(), filepath.Join(dir, e.Name()), runs, now)
	}
	shadows := s.o.Paths.ShadowPulls(s.o.Project)
	switch info, err := os.Lstat(shadows); {
	case errors.Is(err, fs.ErrNotExist):
		return
	case err != nil || !info.IsDir():
		s.log.Warn("the project's pulls folder's shadows folder is no folder of its own, and is not swept: put a folder there", "folder", shadows)
		return
	}
	if entries, err = os.ReadDir(shadows); err != nil {
		s.log.Warn("the project's pulls folder's shadows folder cannot be listed, and is not swept", "folder", shadows, "error", err.Error())
		return
	}
	for _, e := range entries {
		if !ticket.ValidID(e.Name()) || !e.IsDir() {
			s.log.Warn("the project's pulls folder's shadows folder holds what is no ticket's folder, and it is left alone: move it away", "path", filepath.Join(shadows, e.Name()))
			continue
		}
		s.sweepTicketPulls(e.Name(), filepath.Join(shadows, e.Name()), runs, now)
	}
}

// sweepTicketPulls is the sweep of one folder of ticket id, its own or its
// shadow's at path: removed where the records do not hold the ticket, or
// hold it done and keep it not for its shadow, judged by runs, read only
// here; kept whole where the ticket or, done, its runs cannot be read; and
// otherwise swept of its half-made copies.
func (s *server) sweepTicketPulls(id, path string, runs func() (map[string][]*ticket.RunRecord, error), now time.Time) {
	t, err := s.svc.Store.ReadTicket(id)
	_, missing := os.Lstat(s.svc.Store.TicketPath(id))
	gone := errors.Is(missing, fs.ErrNotExist)
	if !gone && err == nil && t.Status == ticket.StatusDone {
		all, runsErr := runs()
		if runsErr != nil {
			s.log.Warn("a done ticket's runs cannot be read, so whether its shadow keeps its copies for the reads is not known, and its folder is kept", "ticket", id, "folder", path, "error", runsErr.Error())
			return
		}
		gone = keptForShadow(t, all[id], now, s.judgedOwedNone(id)) == ""
	}
	switch {
	case gone:
		if err := vcs.RemovePulls(path); err != nil {
			s.log.Warn("a ticket's copies for the reads were not removed whole; the next sweep tries again", "ticket", id, "folder", path, "error", err.Error())
			return
		}
		s.log.Info("a ticket's copies for the reads are removed: the records hold it done, or do not hold it", "ticket", id, "folder", path)
		return
	case err != nil:
		s.log.Warn("a ticket whose copies for the reads are kept cannot be read, and its folder is kept", "ticket", id, "folder", path, "error", err.Error())
		return
	}
	removed, err := vcs.SweepHalfMade(path, now.Add(-pullsSweepEvery))
	if err != nil {
		s.log.Warn("a half-made copy for the reads was not removed whole; the next sweep tries again", "ticket", id, "folder", path, "error", err.Error())
	} else if len(removed) > 0 {
		s.log.Info("half-made copies for the reads are removed", "ticket", id, "folder", path, "removed", removed)
	}
}

// removePulls removes the copies for the reads of ticket t, its own and its
// shadow's, once the poll has written its merge: no reader needs them, unless
// they are kept for its shadow (keptForShadow), which the sweep then removes
// once the keep has ended. The runs are read only where either folder is
// there to judge. Folders kept for runs that cannot all be read (keepRuns),
// or one not removed, are said, and the sweep tries again; nothing is
// removed through a link at the pulls folder or its shadows folder
// (vcs.RemovePulls), by either.
func (s *server) removePulls(t *ticket.Ticket, attrs []any) {
	dirs := []string{s.o.Paths.PullsOf(s.o.Project, t.ID), s.o.Paths.ShadowPullsOf(s.o.Project, t.ID)}
	if !slices.ContainsFunc(dirs, func(dir string) bool {
		_, err := os.Lstat(dir)
		return !errors.Is(err, fs.ErrNotExist)
	}) {
		return
	}
	runs, err := s.keepRuns()
	if err != nil {
		s.log.Warn("the merged ticket's runs cannot be read, so whether its shadow keeps its copies for the reads is not known, and they are kept; the sweep judges them again", append(attrs, "error", err.Error())...)
		return
	}
	if why := keptForShadow(t, runs[t.ID], s.now(), s.judgedOwedNone(t.ID)); why != "" {
		s.log.Info("the merged ticket's copies for the reads, and its shadow's, are kept for its shadow's grade; the sweep removes them once the keep ends", append(attrs, "why", why)...)
		return
	}
	for _, dir := range dirs {
		if err := vcs.RemovePulls(dir); err != nil {
			s.log.Warn("the merged ticket's copies for the reads were not removed whole; the sweep tries again", append(attrs, "folder", dir, "error", err.Error())...)
		}
	}
}

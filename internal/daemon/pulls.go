package daemon

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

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

// sweepPulls makes the project's pulls folder where it is missing, where the
// runs copy their verified commits for the reads (vcs.BuilderRepo.ForReads),
// and, at the daemon's start and then at most once each pullsSweepEvery,
// removes what no reader needs there: the folder of each ticket the records
// hold done or do not hold, and in each other ticket's folder a half-made
// copy or history left over pullsSweepEvery (vcs.SweepHalfMade). A name at
// the folder's top that is no ticket's folder is left alone and said, and
// nothing is removed where the records' tickets folder is not there to judge
// by. Called on the tick's goroutine, as the reconcile is.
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
	for _, e := range entries {
		id, path := e.Name(), filepath.Join(dir, e.Name())
		if !ticket.ValidID(id) || !e.IsDir() {
			s.log.Warn("the project's pulls folder holds what is no ticket's folder, and it is left alone: move it away", "path", path)
			continue
		}
		t, err := s.svc.Store.ReadTicket(id)
		_, missing := os.Lstat(s.svc.Store.TicketPath(id))
		switch {
		case errors.Is(missing, fs.ErrNotExist), err == nil && t.Status == ticket.StatusDone:
			if err := vcs.RemovePulls(path); err != nil {
				s.log.Warn("a ticket's copies for the reads were not removed whole; the next sweep tries again", "ticket", id, "error", err.Error())
				continue
			}
			s.log.Info("a ticket's copies for the reads are removed: the records hold it done, or do not hold it", "ticket", id)
		case err != nil:
			s.log.Warn("a ticket whose copies for the reads are kept cannot be read, and its folder is kept", "ticket", id, "error", err.Error())
		default:
			removed, err := vcs.SweepHalfMade(path, now.Add(-pullsSweepEvery))
			if err != nil {
				s.log.Warn("a half-made copy for the reads was not removed whole; the next sweep tries again", "ticket", id, "error", err.Error())
			} else if len(removed) > 0 {
				s.log.Info("half-made copies for the reads are removed", "ticket", id, "removed", removed)
			}
		}
	}
}

// removePulls removes the copies for the reads of the ticket id, once the
// poll has written its merge: no reader needs them. One not removed is said,
// and the sweep tries again; nothing is removed through a link at the pulls
// folder (vcs.RemovePulls), by either.
func (s *server) removePulls(id string, attrs []any) {
	if err := vcs.RemovePulls(s.o.Paths.PullsOf(s.o.Project, id)); err != nil {
		s.log.Warn("the merged ticket's copies for the reads were not removed whole; the sweep tries again", append(attrs, "error", err.Error())...)
	}
}

package entries

import (
	"context"
	"errors"
	"time"
)

// The note as a command reads it, and whether it counts as now. No start, wait,
// or hold goes by it: it is what a command says, and nothing more.

// maxAhead is how far a note's time may be past this machine's clock, which may
// have been set back since, for the note to count as now.
const maxAhead = time.Minute

// NotNow is why a note does not count as now, "" where it does. A lease that its
// writer does not hold gives its own reason, a LeaseNotHeld.
type NotNow string

const (
	NotNowStarting NotNow = "the daemon had only started when it wrote it, and had looked at nothing yet"
	NotNowStopping NotNow = "the daemon was stopping when it wrote it"
	NotNowStopped  NotNow = "the daemon that wrote it has stopped"
	NotNowState    NotNow = "it gives the daemon a state that this saasy does not know"
	NotNowOld      NotNow = "it is more than 13 minutes old, so the daemon that wrote it was killed, could not renew its lease, or could not write its note"
	NotNowAhead    NotNow = "its time is more than a minute ahead of this machine's clock"
	NotNowNoLease  NotNow = "whether the daemon that wrote it still holds the project's lease is not known"
)

// notNow is why the note does not count as now, "" where it does. notHeld is why
// its writer is not known to hold the project's lease.
func (n *Note) notNow(notHeld NotNow, now time.Time) NotNow {
	switch {
	case n.State == Stopping:
		return NotNowStopping
	case n.State == Stopped:
		return NotNowStopped
	case notHeld != "":
		return notHeld
	case n.State == Starting:
		return NotNowStarting
	case n.State != AtWork:
		return NotNowState
	case now.Sub(n.WrittenAt) > MaxAge:
		return NotNowOld
	case n.WrittenAt.Sub(now) > maxAhead:
		return NotNowAhead
	}
	return ""
}

// Reading is what a command has of the note: none where both Note and Err are
// nil, and Err where there is one that could not be read.
type Reading struct {
	Note   *Note
	Err    error
	NotNow NotNow
	// LeaseErr is why the records here gave no lease to judge the note by, nil
	// where they gave one or hold none.
	LeaseErr error
}

// Store is what a reader needs of the project's records on this machine:
// vcs.Repo.
type Store interface {
	LeaseReader
	KeptStatus(ctx context.Context, ref string) ([]byte, error)
}

// Read reads the note, and judges it by notHeld, which says why the process pid
// of machine is not known to hold the project's lease unexpired, "" where it
// does.
func Read(ctx context.Context, s Store, now time.Time, notHeld func(machine string, pid int) NotNow) Reading {
	raw, err := s.KeptStatus(ctx, NoteRef)
	if err != nil || raw == nil {
		return Reading{Err: err}
	}
	n, err := DecodeNote(raw)
	if err != nil {
		return Reading{Err: err}
	}
	return Reading{Note: n, NotNow: n.notNow(notHeld(n.Machine, n.PID), now)}
}

// ReadHere is Read by the lease as this machine's records have it, which is this
// machine's own daemon's as it stands (LeaseHere).
func ReadHere(ctx context.Context, s Store, now time.Time) Reading {
	id, holder, err := LeaseHere(ctx, s)
	r := Read(ctx, s, now, func(machine string, pid int) NotNow {
		var none *NotALeaseError
		if err != nil && !errors.As(err, &none) {
			return NotNowNoLease
		}
		return NotNow(NotHeldBy(id != "", holder, holder != nil && holder.Expired(now), machine, pid))
	})
	r.LeaseErr = err
	return r
}

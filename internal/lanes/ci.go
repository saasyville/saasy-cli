package lanes

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// The machine's CI lanes (config.Paths.CILanes) and the one queue for them. A CI
// job, which is one gate's commands, holds a lane for as long as they go, and one
// that finds none free waits in the queue. A lane and a queue entry are each a
// lock that the job's own process holds, so both end with it however it ends. The
// night's check of merged tests takes every lane at once (TakeEveryCILane).

// CIJobKind is what a CI job is of, by its place in the queue: a job of a lower
// kind goes before one of a higher, whenever each came.
type CIJobKind int

// The numbers leave room, before a real run, for a check of the main branch and
// for work that a person approved.
const (
	CIRealRun CIJobKind = 30
	CIShadow  CIJobKind = 40
)

// What errors call the files, and what a file's own line calls its holder.
const (
	ciLaneFile  = "the CI lane"
	ciLaneLine  = "CI lane"
	ciEntryFile = "the entry in the CI queue"
	ciEntryLine = "CI job"
	ciCountLock = "the lock under which the CI lanes are counted"
)

type CILane struct{ f *os.File }

func (l *CILane) Close() error { return locks.LetGo(l.f) }

// CIStanding is what a job that must wait found: how many jobs wait before it,
// and whose hold the lanes. Whether everything is free it does not say, since it
// counts no job behind its own (CILook.Free).
type CIStanding struct {
	Before int
	Held   []PlaceHolder
	// Every is the check of merged tests that has all the lanes, nil where none
	// has. It names no ticket.
	Every *PlaceHolder
}

// CITurn is one job's asking for a lane, by one goroutine alone.
type CITurn struct {
	p    config.Paths
	kind CIJobKind
	says PlaceHolder
	// entry is nil until a look finds no lane.
	entry *os.File
	n     int
}

func NewCITurn(p config.Paths, kind CIJobKind, says PlaceHolder) *CITurn {
	return &CITurn{p: p, kind: kind, says: says}
}

// Take takes a lane where fewer than lanes are held, no check of merged tests has
// them all, and no job that still waits stands before it. Else lane is nil, and
// the job stands in the queue from then on, until a later call gives it a lane or
// Leave takes it out. An error is of lanes or a queue that could not be looked at,
// made, or written: the job has no lane, keeps the place it had, and asks again.
// All a call does is one step beside any other process's.
func (t *CITurn) Take(lanes int) (lane *CILane, before CIStanding, err error) {
	err = ciCounted(t.p, func() error {
		waiting, next, err := t.waiting()
		if err != nil {
			return err
		}
		every, err := everyCILane(t.p)
		if err != nil {
			return err
		}
		held, f, number, err := ciLaneFiles(t.p).look(os.O_RDWR)
		if err != nil {
			return err
		}
		if before = (CIStanding{Before: waiting, Held: held, Every: every}); waiting > 0 || len(held) >= lanes || every != nil {
			if f != nil {
				locks.LetGo(f)
			}
			return t.enter(next)
		}
		if f == nil {
			if f, err = newLock(t.p.CILane(number), ciLaneFile); err != nil {
				return err
			}
		}
		// The job may have asked for its lane long before.
		says := t.says
		says.Since = time.Now()
		if err := writeLock(f, says.line(ciLaneLine)); err != nil {
			f.Close()
			return fmt.Errorf("writing whose run holds %s %s: %w", ciLaneFile, f.Name(), err)
		}
		if err := t.leave(); err != nil {
			f.Close()
			return err
		}
		lane = &CILane{f}
		return nil
	})
	return lane, before, err
}

// Leave takes the job out of the queue. Where that fails, its entry is let go of
// all the same, and counts for nothing.
func (t *CITurn) Leave() error {
	if t.entry == nil {
		return nil
	}
	err := ciCounted(t.p, t.leave)
	if t.entry != nil {
		t.entry.Close()
		t.entry = nil
	}
	return err
}

func ciLaneFiles(p config.Paths) laneFiles {
	return laneFiles{folder: p.CILanes(), file: p.CILane, what: ciLaneFile, line: ciLaneLine}
}

func ciCounted(p config.Paths, do func() error) error {
	f, err := takeCount(p.CILanesLock(), ciCountLock, PlacesWait)
	if err != nil {
		return err
	}
	defer locks.LetGo(f)
	return do()
}

// ciEntry is an entry in the CI queue, by its file's name.
type ciEntry struct{ rank, n int }

// ciEntries are the queue's entries in the order of their turns: by kind and then
// by number, which is not the order of their names.
func ciEntries(p config.Paths) (entries []ciEntry, err error) {
	files, err := os.ReadDir(p.CIQueue())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading the folder of the CI queue: %w", err)
	}
	for _, f := range files {
		if rank, n, ok := config.CIQueueNumbers(f.Name()); ok {
			entries = append(entries, ciEntry{rank, n})
		}
	}
	slices.SortFunc(entries, func(a, b ciEntry) int { return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.n, b.n)) })
	return entries, nil
}

// waiting looks at the queue: how many jobs wait before this one, or would once
// it entered, and the number above every one there. An entry that no process
// holds is of a job whose process has ended, and is removed. An entry of its own
// that somebody removed is let go of, so that enter makes another.
func (t *CITurn) waiting() (before, next int, err error) {
	entries, err := ciEntries(t.p)
	if err != nil {
		return 0, 0, err
	}
	next, stands := 1, false
	for _, e := range entries {
		next = max(next, e.n+1)
		if t.entry != nil && e.n == t.n && e.rank == int(t.kind) {
			stands = true
			continue
		}
		going, err := t.goes(e)
		if err != nil {
			return 0, 0, err
		}
		if going && (e.rank < int(t.kind) || e.rank == int(t.kind) && (t.entry == nil || e.n < t.n)) {
			before++
		}
	}
	if t.entry != nil && !stands {
		t.entry.Close()
		t.entry = nil
	}
	return before, next, nil
}

// goes tells whether the job of another entry still waits, and removes the entry
// where it does not.
func (t *CITurn) goes(e ciEntry) (bool, error) {
	path := t.p.CIQueueEntry(e.rank, e.n)
	switch look := locks.LookAt(path, ciEntryFile); {
	case look.State == locks.NotKnown:
		return false, look.Err
	case look.State == locks.Held || look.NoFile:
		return look.State == locks.Held, nil
	}
	if err := os.Remove(path); err != nil {
		return false, fmt.Errorf("removing %s of a run that ended: %w", ciEntryFile, err)
	}
	return false, nil
}

// enter puts the job in the queue as number n, where it does not stand yet.
func (t *CITurn) enter(n int) error {
	if t.entry != nil {
		return nil
	}
	path := t.p.CIQueueEntry(int(t.kind), n)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("making the folder of the CI queue: %w", err)
	}
	f, err := newLock(path, ciEntryFile)
	if err != nil {
		return err
	}
	t.entry, t.n = f, n
	if err := writeLock(f, t.says.line(ciEntryLine)); err != nil {
		return fmt.Errorf("writing whose run waits in %s: %w", path, err)
	}
	return nil
}

func (t *CITurn) leave() error {
	if t.entry == nil {
		return nil
	}
	if err := os.Remove(t.entry.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing the run's own entry in the CI queue: %w", err)
	}
	t.entry.Close()
	t.entry = nil
	return nil
}

//go:build integration

package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Whole runs and what they hold on the machine: the place of each, and what a
// run is refused for that says nothing of its ticket.

// anew makes the scratch's driver another process's, which holds no place.
func (s *scratch) anew() {
	if s.driver.Place != nil {
		s.driver.Place.Close()
		s.driver.Place = nil
	}
}

func roomFor(limit int) func([]lanes.PlaceHolder) bool {
	return func(held []lanes.PlaceHolder) bool { return len(held) < limit }
}

// comeTo waits until want places are held, and returns whose they are at the
// end of the wait. A place let go of here may be held on for a moment, by a
// program that another test is just starting.
func (s *scratch) comeTo(want int) (held []lanes.PlaceHolder) {
	s.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if held = heldPlaces(s.t, s.p); len(held) == want || time.Now().After(deadline) {
			return held
		}
	}
}

// A run that cannot use its ticket's lock, or its own, for each of the four
// causes, is refused with exit 75 before its claim: nothing of it is left, and
// the ticket is as it was. Mended, it goes.
func TestARunThatCannotUseItsLocksExitsSeventyFive(t *testing.T) {
	write, wait := writeLock, lockWait
	t.Cleanup(func() { writeLock, lockWait = write, wait })
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.driver.newID = func() (string, error) { return lockRunA, nil }
	ticketLock := s.p.TicketLock("proj", tk.ID)
	for lock, path := range map[string]string{"its ticket's lock": ticketLock, "its own lock": s.p.RunLock("proj", "api", lockRunA)} {
		for cause, row := range lockCauses() {
			name := lock + ", " + cause
			broken := false
			breaks := func() {
				broken = true
				if err := row.breaks(path); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			if path == ticketLock {
				breaks()
			} else {
				// The run's own lock is asked for next after an older saasy's, which
				// it waits for here with its place written.
				release := holdBuilderLock(t, s.p, "api", lockRunB)
				lockWait = func() {
					lockWait = wait
					release()
					if err := os.Remove(s.p.BuilderLock("proj", "api")); err != nil {
						t.Fatal(err)
					}
					if held := heldPlaces(t, s.p); len(held) != 1 || held[0].Ticket != tk.ID {
						t.Errorf("%s: before the run asks for its own lock, held: %+v", name, held)
					}
					breaks()
				}
			}
			unchanged := s.asItWas(tk.ID)
			res, err := s.driver.Start(t.Context(), tk.ID, false, "")
			writeLock, lockWait = write, wait
			refusedNotNow(t, name, err, row.code)
			unchanged(name, res)
			if !broken {
				t.Fatalf("%s: the run was refused before the cause was there: %v", name, err)
			}
			if err := row.mends(path); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if look := LookAtLock(ticketLock); look.State != locks.Free {
				t.Errorf("%s: the refused run left its ticket's lock %+v", name, look)
			}
			s.anew()
		}
	}
	if res, err := s.driver.Start(t.Context(), tk.ID, false, ""); err != nil || res.Status != ticket.StatusInReview {
		t.Errorf("the run once all is mended: %+v, %v", res, err)
	}
}

// Places that cannot be looked at refuse a run that a person starts, in each of
// its forms, with exit 75 before its claim; mended, it goes.
func TestARunByHandIsRefusedWhileThePlacesCannotBeLookedAt(t *testing.T) {
	t.Parallel()
	for _, row := range formRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			s, tk := row.ready(t)
			s.anew()
			places := s.p.RunPlaces()
			if err := errors.Join(os.RemoveAll(places), os.WriteFile(places, nil, 0o600)); err != nil {
				t.Fatal(err)
			}
			unchanged := s.asItWas(tk.ID)
			res, err := row.start(t, s.driver, tk.ID)
			refusedNotNow(t, "the run", err, lanes.CodeRunPlaceUnusable)
			unchanged("the run", res)
			if err := os.Remove(places); err != nil {
				t.Fatal(err)
			}
			if res, err := row.start(t, s.driver, tk.ID); err != nil || res.Status != row.ends {
				t.Errorf("the run once the places are mended: %+v, %v; want it %s", res, err, row.ends)
			}
		})
	}
}

// A run that a person starts, in each of its forms, goes though the machine's
// limit is reached, and takes a place past it: a daemon counts the run after
// its claim, in its gate, and once it has returned, while its process goes.
func TestARunByHandTakesAPlacePastTheLimit(t *testing.T) {
	t.Parallel()
	for _, row := range formRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			s, tk := row.ready(t)
			s.anew()
			s.comeTo(0)
			const limit = config.DefaultMaxBuilderLanesPerMachine
			var others []*lanes.Place
			for range limit {
				place, err := lanes.TakePlace(s.p, placesWait, holderOf("ex-7777777", 4242), roomFor(limit))
				if err != nil {
					t.Fatal(err)
				}
				others = append(others, place)
			}
			countedAlone := func(when string) {
				held := s.comeTo(1)
				if len(held) != 1 || held[0].Ticket != tk.ID || held[0].Project != "proj" || held[0].PID != os.Getpid() {
					t.Errorf("%s: the places held: %+v", when, held)
				}
				if _, err := lanes.TakePlace(s.p, placesWait, holderOf("ex-8888888", 4343), roomFor(1)); !errors.Is(err, lanes.ErrNoPlace) {
					t.Errorf("%s: a start under a limit of one beside it: %v", when, err)
				}
			}
			judged := false
			s.driver.Gate = meanwhileGate{func() {
				judged = true
				if held := heldPlaces(t, s.p); len(held) != limit+1 || !slices.ContainsFunc(held, func(h lanes.PlaceHolder) bool { return h.Ticket == tk.ID }) {
					t.Errorf("the run past the limit of %d: %+v held", limit, held)
				}
				for _, place := range others {
					place.Close()
				}
				countedAlone("in its gate")
			}}
			if res, err := row.start(t, s.driver, tk.ID); err != nil || res.Status != row.ends || !judged {
				t.Fatalf("the run with the limit reached: %+v, %v, judged %v; want it %s", res, err, judged, row.ends)
			}
			countedAlone("once it has returned")
			s.anew()
			if held := s.comeTo(0); len(held) != 0 {
				t.Errorf("once its process has let go of the place: %+v held", held)
			}
		})
	}
}

// swapped puts a plain file, or a folder, in the place of what is at path, until
// mend is called.
func swapped(t *testing.T, path string, folder bool) (mend func()) {
	t.Helper()
	away := filepath.Join(t.TempDir(), "away")
	err := os.Rename(path, away)
	if folder {
		err = errors.Join(err, os.Mkdir(path, 0o755))
	} else {
		err = errors.Join(err, os.WriteFile(path, nil, 0o600))
	}
	if err != nil {
		t.Error(err)
	}
	return func() {
		t.Helper()
		if err := errors.Join(os.Remove(path), os.Rename(away, path)); err != nil {
			t.Fatal(err)
		}
	}
}

// A shadow whose first write is refused before it took the record up writes
// nothing, waits for nothing, and leaves no copy of its record and no clone:
// with exit 75 where its record cannot be looked for, and without where it never
// got the records' lock. It goes once the cause is mended.
func TestAShadowWhoseFirstWriteIsRefusedLeavesNothing(t *testing.T) {
	t.Parallel()
	for _, row := range formRows() {
		if row.shadow() == "" {
			continue
		}
		for _, locked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, the lock out of reach %v", row.name, locked), func(t *testing.T) {
				t.Parallel()
				s, tk := row.ready(t)
				s.driver.newID = func() (string, error) { return lockRunA, nil }
				path := filepath.Dir(s.svc.Store.RunPath(lockRunA))
				if locked {
					path = s.p.RecordsLock("proj")
				}
				var mend func()
				unchanged := s.asItWas(tk.ID)
				s.atTheWrite(func() { mend = swapped(t, path, locked) })
				res, err := row.start(t, s.driver, tk.ID)
				if mend == nil {
					t.Fatalf("the shadow never came to its first write: %+v, %v", res, err)
				}
				mend()
				var exit *cli.Exit
				if !locked {
					refusedNotNow(t, "the shadow", err, ticket.CodeRunRecordUnseen)
				} else if err == nil || errors.As(err, &exit) && exit.Code == BusyExit {
					t.Errorf("the shadow that never got the records' lock: %v", err)
				}
				unchanged("the shadow", res)
				if res.Held != nil {
					t.Errorf("the refused shadow waits to be continued: %+v", res.Held)
				}
				if rec, err := Kept(s.p, lockRunA); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("this machine's copy of the refused shadow's record: %+v, %v", rec, err)
				}
				if left := s.unrecorded(); len(left) != 0 {
					t.Errorf("clones of the refused shadow: %q", left)
				}
				if res, err := row.start(t, s.driver, tk.ID); err != nil || res.Status != row.ends {
					t.Errorf("the shadow once all is mended: %+v, %v; want it %s", res, err, row.ends)
				}
			})
		}
	}
}

// A shadow that has run, and whose record cannot be looked for at a later write,
// keeps the code of that, is not told to start again, and does not exit 75,
// which would have a daemon start it again; this machine keeps its copy.
func TestAShadowThatHasRunIsNotToldToStartAgainForARecordOutOfSight(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.driver.newID = func() (string, error) { return lockRunA, nil }
	var mend func()
	s.driver.Gate = meanwhileGate{func() { mend = swapped(t, filepath.Dir(s.svc.Store.RunPath(lockRunA)), false) }}
	res, err := s.driver.Start(t.Context(), tk.ID, false, "web")
	if mend == nil {
		t.Fatalf("the shadow never came to its gate: %+v, %v", res, err)
	}
	mend()
	var exit *cli.Exit
	if err == nil || errors.As(err, &exit) && exit.Code == BusyExit {
		t.Fatalf("the shadow that has run: %+v, %v", res, err)
	}
	if v := cli.ValuesOf(err); v.Code != ticket.CodeRunRecordUnseen || v.Hint == "" || strings.Contains(err.Error(), "start the run again") {
		t.Errorf("the shadow that has run is told: %+v", v)
	}
	if rec, err := Kept(s.p, lockRunA); err != nil || rec.EndedAt == nil {
		t.Errorf("this machine's copy of its record: %+v, %v", rec, err)
	}
}

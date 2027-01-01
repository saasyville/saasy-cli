package lanes

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// All the CI lanes at once: when the check of merged tests gets them, whom that
// keeps waiting, what ends it, and the look of one that takes none.

func takeEvery(t *testing.T, p config.Paths) (*EveryCILane, CILook) {
	t.Helper()
	every, found, err := TakeEveryCILane(p, holderOf("", os.Getpid()))
	noError(t, err)
	return every, found
}

// queueDead puts an entry in the queue whose process has ended.
func queueDead(t *testing.T, p config.Paths) {
	t.Helper()
	noError(t, errors.Join(os.MkdirAll(p.CIQueue(), 0o755), os.WriteFile(p.CIQueueEntry(int(CIRealRun), 7), nil, 0o600)))
}

// With no job that goes or waits the check takes every lane, an entry of a run
// that ended counting for none. Where a job goes, or waits while a lane is free, or
// another check has the lanes, it takes none, is told which, and leaves the lanes
// and the queue as they were.
func TestTheCheckTakesEveryCILaneOrNone(t *testing.T) {
	for name, c := range map[string]struct {
		stands func(t *testing.T, p config.Paths) (done func())
		found  func(CILook) bool
	}{
		"no lane was ever taken": {func(*testing.T, config.Paths) func() { return func() {} }, nil},
		"every job has ended": {func(t *testing.T, p config.Paths) func() {
			lane, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
			lane.Close()
			queueDead(t, p)
			return func() {}
		}, nil},
		"a job goes, in one lane of two": {func(t *testing.T, p config.Paths) func() {
			lane, _ := take(t, ciTurn(p, CIShadow, "ex-1111111"), 2)
			queueDead(t, p)
			return func() { lane.Close() }
		}, func(l CILook) bool {
			return len(l.Held) == 1 && l.Held[0].Ticket == "ex-1111111" && len(l.Waiting) == 0 && l.Every == nil
		}},
		"a job waits while a lane is free": {func(t *testing.T, p config.Paths) func() {
			going, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
			waits := ciTurn(p, CIShadow, "ex-2222222")
			take(t, waits, 1)
			going.Close()
			return func() { noError(t, waits.Leave()) }
		}, func(l CILook) bool { return len(l.Held) == 0 && len(l.Waiting) == 1 && l.Every == nil }},
		"another check has them": {func(t *testing.T, p config.Paths) func() {
			every, _ := takeEvery(t, p)
			return func() { noError(t, every.Close()) }
		}, func(l CILook) bool { return l.Every != nil && l.Every.Project == "proj" }},
	} {
		t.Run(name, func(t *testing.T) {
			p := config.Paths{Root: t.TempDir()}
			done := c.stands(t, p)
			before := filesUnder(t, p.Root)
			every, found := takeEvery(t, p)
			if (every != nil) != (c.found == nil) || found.Free() != (c.found == nil) || c.found != nil && !c.found(found) {
				t.Errorf("the check has the lanes: %v; it found %+v", every != nil, found)
			}
			if c.found != nil {
				if changed := changedFiles(before, filesUnder(t, p.Root)); len(changed) != 0 {
					t.Errorf("it took none and changed %v", changed)
				}
				done()
				every, _ = takeEvery(t, p)
			}
			if every == nil {
				t.Fatal("the check got no lanes once nothing kept it from them")
			}
			noError(t, every.Close())
		})
	}
}

// While the check has the lanes no job gets one, however many the config gives
// the machine, then or from now on, and each is told which project's check has
// them and keeps its place in the queue. Once the check is done they go by it.
func TestNoJobGetsACILaneWhileTheCheckHasThemAllWhateverTheirNumber(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	every, _ := takeEvery(t, p)
	first, second := ciTurn(p, CIRealRun, "ex-1111111"), ciTurn(p, CIRealRun, "ex-2222222")
	for _, c := range []struct {
		turn          *CITurn
		lanes, before int
	}{{first, 1, 0}, {second, 2, 1}, {first, 2, 0}, {first, 9, 0}} {
		lane, standing := take(t, c.turn, c.lanes)
		if lane != nil || standing.Every == nil || standing.Every.Project != "proj" || standing.Every.PID != os.Getpid() || standing.Before != c.before || len(standing.Held) != 0 {
			t.Fatalf("%s, of %d lanes: one taken %v; %+v", c.turn.says.Ticket, c.lanes, lane != nil, standing)
		}
	}
	noError(t, every.Close())
	if lane, standing := take(t, second, 1); lane != nil || standing.Before != 1 || standing.Every != nil {
		t.Errorf("the second, before the first had its turn: a lane %v, %+v", lane != nil, standing)
	}
	for _, turn := range []*CITurn{first, second} {
		lane, standing := take(t, turn, 1)
		if lane == nil {
			t.Fatalf("%s got no lane once the check was done: %+v", turn.says.Ticket, standing)
		}
		lane.Close()
	}
}

// Of a check and several jobs that ask for two lanes at the same moment, now the
// one and now the other first by a hair, the check never goes beside a job. In the
// first round the jobs ask once the check has the lanes, so that one round at least
// has a check that goes while they ask.
func TestOfACheckAndJobsThatAskAtOnceTheCheckNeverGoesBesideOne(t *testing.T) {
	const jobs = 3
	for round := range 5 * (jobs + 1) {
		sure := round == 0
		p := config.Paths{Root: t.TempDir()}
		var going, checking atomic.Int32
		goes := func(mine *atomic.Int32) {
			mine.Add(1)
			defer mine.Add(-1)
			if g, c := going.Load(), checking.Load(); g > 0 && c > 0 {
				t.Errorf("round %d: the check went beside %d jobs", round, g)
			}
			// Long beside the poll of the count's lock, so that one let in too many
			// would come while the others still go.
			time.Sleep(2 * filesPoll)
		}
		start := make(chan struct{})
		asks := func(who int, ask func() error) func() {
			return func() {
				if !sure && who == round%(jobs+1) {
					close(start)
				}
				if !sure || who != 0 {
					<-start
				}
				if err := ask(); err != nil {
					t.Error(err)
				}
			}
		}
		var all sync.WaitGroup
		all.Go(asks(0, func() error {
			every, _, err := TakeEveryCILane(p, holderOf("", os.Getpid()))
			if sure {
				close(start)
				if every == nil {
					t.Error("the check, which asked before any job, got no lanes")
				}
			}
			if every == nil {
				return err
			}
			goes(&checking)
			return every.Close()
		}))
		for who := range jobs {
			all.Go(asks(who+1, func() error {
				turn := ciTurn(p, CIRealRun, "ex-1111111")
				lane, _, err := turn.Take(2)
				for ; lane == nil && err == nil; lane, _, err = turn.Take(2) {
					time.Sleep(time.Millisecond)
				}
				if err != nil {
					return err
				}
				goes(&going)
				return lane.Close()
			}))
		}
		all.Wait()
	}
}

// startsPrograms has the process start programs all the while, until the returned
// call, each of which has a copy of every open file for a moment.
func startsPrograms(t *testing.T) (stop func()) {
	var starting sync.WaitGroup
	var over atomic.Bool
	for range 4 {
		starting.Go(func() {
			for !over.Load() {
				if err := exec.Command("/usr/bin/true").Run(); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	return func() {
		over.Store(true)
		starting.Wait()
	}
}

// A look at free lanes, and a check and a job that give theirs back, leave them free
// at once, though the process is starting programs all the while.
func TestTheCILanesAreFreeAtOnceBesideProgramsThatJustStart(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	for n := range 3 {
		noError(t, errors.Join(os.MkdirAll(p.CILanes(), 0o755), os.WriteFile(p.CILane(n+1), nil, 0o600)))
	}
	defer startsPrograms(t)()
	for i := range 300 {
		if look, err := SeeCILanes(p, PlacesWait); err != nil || !look.Free() {
			t.Fatalf("look %d finds the free lanes held: %+v, %v", i, look, err)
		}
		every, found, err := TakeEveryCILane(p, holderOf("", os.Getpid()))
		if every == nil {
			t.Fatalf("after look %d the check gets no lanes: %+v, %v", i, found, err)
		}
		noError(t, every.Close())
		lane, standing := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
		if lane == nil {
			t.Fatalf("after check %d a job gets no lane: %+v", i, standing)
		}
		noError(t, lane.Close())
	}
}

// A check killed while it works gives the lanes back as it ends, though a program
// that it started goes on.
func TestACheckKilledWhileItWorksHoldsNoCILane(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	kill, got := startCIJob(t, p, checkRole)
	turn := ciTurn(p, CIRealRun, "ex-2222222")
	if lane, standing := take(t, turn, 2); !got || lane != nil || standing.Every == nil {
		t.Fatalf("while the check goes, it has the lanes %v and a job has one %v; %+v", got, lane != nil, standing)
	}
	kill()
	lane, standing := take(t, turn, 1)
	if lane == nil {
		t.Fatalf("the killed check's lanes are still held: %+v", standing)
	}
	lane.Close()
}

// The line of every lane's lock says to a person that the check has them, of which
// project, by which process, and since when; nothing is decided by it, so with the
// line gone they are as held, by a check that names nobody.
func TestTheLineOfEveryCILaneIsForAPersonAlone(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	says := PlaceHolder{Project: "proj", PID: 4242, Since: time.Now().Truncate(time.Second)}
	every, _, err := TakeEveryCILane(p, says)
	noError(t, err)
	raw, err := os.ReadFile(p.CIEveryLane())
	noError(t, err)
	for _, fact := range []string{"every CI lane", "check of merged tests", "project proj,", "process 4242", "since " + says.Since.UTC().Format(time.RFC3339)} {
		if !strings.Contains(string(raw), fact) || strings.Contains(string(raw), "ticket") || strings.Count(string(raw), "\n") != 1 {
			t.Errorf("the line does not say %q, or not that alone: %q", fact, raw)
		}
	}
	turn := ciTurn(p, CIRealRun, "ex-1111111")
	if _, standing := take(t, turn, 1); standing.Every == nil || standing.Every.Project != "proj" || standing.Every.PID != 4242 || !standing.Every.Since.Equal(says.Since) {
		t.Errorf("read back: %+v", standing.Every)
	}
	noError(t, os.WriteFile(p.CIEveryLane(), []byte("anything"), 0o600))
	if lane, standing := take(t, turn, 1); lane != nil || standing.Every == nil || standing.Every.Project != "" {
		t.Errorf("with the line gone: a lane %v, %+v", lane != nil, standing)
	}
	noError(t, every.Close())
}

// The look of one that takes none finds nobody where no lane was ever asked for,
// and among files that can only be read each job that goes or waits and the check
// that has every lane. It makes, writes, and removes nothing, an entry of a run
// that ended least of all.
func TestALookAtTheCILanesMakesWritesAndRemovesNothing(t *testing.T) {
	asNoRoot(t)
	p := config.Paths{Root: t.TempDir()}
	sees := func(when string, free bool) CILook {
		t.Helper()
		before := filesUnder(t, p.Root)
		look, err := SeeCILanes(p, PlacesWait)
		if err != nil || look.Free() != free {
			t.Errorf("%s: %+v, %v; want them free: %v", when, look, err, free)
		}
		if changed := changedFiles(before, filesUnder(t, p.Root)); len(changed) != 0 {
			t.Errorf("%s: the look changed %v", when, changed)
		}
		return look
	}
	sees("no folder", true)
	noError(t, os.MkdirAll(p.CILanes(), 0o755))
	sees("no lock of the count", true)
	every, _ := takeEvery(t, p)
	if standing := sees("a check goes", false); standing.Every == nil || standing.Every.Project != "proj" {
		t.Errorf("a check goes: %+v", standing)
	}
	noError(t, every.Close())
	queueDead(t, p)
	sees("only a run that ended in the queue", true)
	going, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
	waits := ciTurn(p, CIShadow, "ex-2222222")
	take(t, waits, 1)
	queueDead(t, p)
	files := []string{p.CILanesLock(), p.CILane(1), p.CIEveryLane(), p.CIQueueEntry(int(CIRealRun), 7)}
	modes(t, 0o400, files...)
	modes(t, 0o500, p.CIQueue(), p.CILanes())
	t.Cleanup(func() { modes(t, 0o700, p.CILanes(), p.CIQueue()) })
	if look := sees("files that can only be read", false); len(look.Held) != 1 || look.Held[0].Ticket != "ex-1111111" || len(look.Waiting) != 1 || look.Waiting[0].Ticket != "ex-2222222" || look.Every != nil {
		t.Errorf("one goes and one waits: %+v", look)
	}
	going.Close()
	if look := sees("one waits while the lane is free", false); len(look.Held) != 0 || len(look.Waiting) != 1 {
		t.Errorf("one waits while the lane is free: %+v", look)
	}
	if _, _, err := waits.Take(1); err == nil {
		t.Error("the look of a job that takes one opened the files too, so nothing was shown")
	}
}

// Where the lanes or the queue cannot be looked at the check takes none and the
// look of one that takes none has no answer, each with the cause; where every
// lane's lock cannot be made or written the check takes none, and leaves them free.
// Once that is mended it gets them.
func TestTheCheckTakesNoCILaneWhereTheyCannotBeLookedAtMadeOrWritten(t *testing.T) {
	asNoRoot(t)
	write := writeLock
	t.Cleanup(func() { writeLock = write })
	folderAt := func(path func(config.Paths) string) func(config.Paths) (func() error, error) {
		return func(p config.Paths) (func() error, error) {
			return func() error { return os.Remove(path(p)) }, os.MkdirAll(path(p), 0o755)
		}
	}
	for name, c := range map[string]struct {
		breaks func(p config.Paths) (mend func() error, err error)
		seen   bool
	}{
		"a folder at a lane's path":   {breaks: folderAt(func(p config.Paths) string { return p.CILane(2) })},
		"a folder at an entry's path": {breaks: folderAt(func(p config.Paths) string { return p.CIQueueEntry(int(CIShadow), 1) })},
		"a folder at their own lock":  {breaks: folderAt(config.Paths.CIEveryLane)},
		"a file at the queue's path": {breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.Remove(p.CIQueue()) }, os.WriteFile(p.CIQueue(), nil, 0o600)
		}},
		"a lock of their own that cannot be made": {seen: true, breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.Chmod(p.CILanes(), 0o755) }, os.Chmod(p.CILanes(), 0o500)
		}},
		"a line that cannot be written": {seen: true, breaks: func(config.Paths) (func() error, error) {
			writeLock = func(*os.File, string) error { return errors.New("the line cannot be written") }
			return func() error { writeLock = write; return nil }, nil
		}},
	} {
		p := config.Paths{Root: t.TempDir()}
		lane, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
		lane.Close()
		mend, err := c.breaks(p)
		if err != nil {
			t.Fatalf("%s could not be broken: %v", name, err)
		}
		if standing, err := SeeCILanes(p, PlacesWait); (err == nil) != c.seen {
			t.Errorf("%s: the look says %+v, %v", name, standing, err)
		}
		if every, _, err := TakeEveryCILane(p, holderOf("", os.Getpid())); err == nil || every != nil {
			t.Errorf("%s: the check has the lanes %v, %v", name, every != nil, err)
		}
		if err := mend(); err != nil {
			t.Fatalf("%s could not be mended: %v", name, err)
		}
		every, standing, err := TakeEveryCILane(p, holderOf("", os.Getpid()))
		if every == nil {
			t.Fatalf("%s, mended: the check got no lanes; %+v, %v", name, standing, err)
		}
		noError(t, every.Close())
	}
}

// A look at the lanes goes under the lock of their count, for which it waits only
// so long, as it takes each free file's lock for an instant: one that is counted
// meanwhile would be taken for a job that goes.
func TestALookAtTheCILanesWaitsForTheLockOfTheirCount(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	count, _, err := locks.Take(p.CILanesLock(), "the lock", func(string) bool { return false })
	noError(t, err)
	defer count.Close()
	standing, err := SeeCILanes(p, 50*time.Millisecond)
	if held := new(countHeldError); !errors.As(err, &held) {
		t.Errorf("with the lock of the count held: %+v, %v", standing, err)
	}
	time.AfterFunc(3*filesPoll, func() { _ = locks.LetGo(count) })
	if standing, err := SeeCILanes(p, PlacesWait); err != nil || !standing.Free() {
		t.Errorf("with the lock of the count let go of during the wait: %+v, %v", standing, err)
	}
}

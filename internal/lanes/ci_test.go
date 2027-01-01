package lanes

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The machine's CI lanes and their queue: who takes a lane, in what order, and
// what ends a hold of one and a wait for one.

// ciRole, set in its environment, has the test binary stand in for a run whose
// gate asks for a CI lane, or for the check that asks for every one (asCIJob).
const ciRole = "SAASY_TEST_CI_JOB"

const (
	gateRole  = "gate"
	checkRole = "check"
)

// asCIJob asks for a CI lane once, or for every one, starts a program that
// outlives it, as a gate's command may, says whether it got what it asked for, and
// goes on until it is killed. The program says again what comes on the test's
// pipe, and ends with that pipe.
func asCIJob() int {
	root, err := config.Root()
	p := config.Paths{Root: root}
	var lane *CILane
	var every *EveryCILane
	turn := NewCITurn(p, CIRealRun, holderOf("ex-1234567", os.Getpid()))
	switch {
	case err != nil:
	case os.Getenv(ciRole) == checkRole:
		every, _, err = TakeEveryCILane(p, holderOf("", os.Getpid()))
	default:
		lane, _, err = turn.Take(1)
	}
	left := exec.Command("/bin/cat")
	left.Stdin, left.Stdout = os.Stdin, os.Stdout
	if err == nil {
		err = left.Start()
	}
	if err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		return 1
	}
	os.Stdout.WriteString(strconv.FormatBool(lane != nil || every != nil) + "\n")
	_ = left.Wait()
	runtime.KeepAlive(lane)
	runtime.KeepAlive(every)
	runtime.KeepAlive(turn)
	return 0
}

// startCIJob starts another process that asks for a lane, or for every one, by its
// role (asCIJob), and returns what kills it, with whether it got what it asked for.
func startCIJob(t *testing.T, p config.Paths, role string) (kill func(), got bool) {
	t.Helper()
	self, err := os.Executable()
	noError(t, err)
	// Pipes of the test's own, which the end of the process leaves open.
	in, letGo, err := os.Pipe()
	noError(t, err)
	t.Cleanup(func() { letGo.Close() })
	said, out, err := os.Pipe()
	noError(t, err)
	t.Cleanup(func() { said.Close() })
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), ciRole+"="+role, config.EnvHome+"="+p.Root)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, os.Stderr
	err = cmd.Start()
	in.Close()
	out.Close()
	noError(t, err)
	lines := bufio.NewReader(said)
	took, err := lines.ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("the other process said %q: %v; it ended %v", took, err, cmd.Wait())
	}
	return func() {
		t.Helper()
		noError(t, cmd.Process.Kill())
		_ = cmd.Wait()
		_, werr := letGo.WriteString("still here\n")
		if line, err := lines.ReadString('\n'); line != "still here\n" {
			t.Fatalf("the program it started is gone, so nothing is shown: %q, %v, %v", line, err, werr)
		}
	}, took == "true\n"
}

func noError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func take(t *testing.T, turn *CITurn, lanes int) (*CILane, CIStanding) {
	t.Helper()
	lane, before, err := turn.Take(lanes)
	noError(t, err)
	return lane, before
}

func ciTurn(p config.Paths, kind CIJobKind, ticket string) *CITurn {
	return NewCITurn(p, kind, holderOf(ticket, os.Getpid()))
}

func queued(t *testing.T, p config.Paths) (names []string) {
	t.Helper()
	entries, err := os.ReadDir(p.CIQueue())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// With one lane, the jobs that wait for it take it one at a time, a real run's
// before a shadow's though it came last, and of two real runs' the one that came
// first; each is told how many wait before it, and whose job holds the lane.
func TestARealRunsJobGoesBeforeAShadowsAndEachKindInTheOrderItCame(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	going, _ := take(t, ciTurn(p, CIShadow, "ex-1111111"), 1)
	if going == nil {
		t.Fatal("the first job got no lane")
	}
	shadow, first, second := ciTurn(p, CIShadow, "ex-2222222"), ciTurn(p, CIRealRun, "ex-3333333"), ciTurn(p, CIRealRun, "ex-4444444")
	for _, c := range []struct {
		turn   *CITurn
		before int
	}{{shadow, 0}, {first, 0}, {second, 1}, {shadow, 2}, {first, 0}} {
		lane, before := take(t, c.turn, 1)
		if lane != nil || before.Before != c.before || len(before.Held) != 1 || before.Held[0].Ticket != "ex-1111111" || before.Held[0].Project != "proj" {
			t.Fatalf("%s: a lane %v, standing %+v, want %d before it and one lane held", c.turn.says.Ticket, lane != nil, before, c.before)
		}
	}
	going.Close()
	waits := []*CITurn{shadow, second, first}
	for _, next := range []*CITurn{first, second, shadow} {
		var lane *CILane
		for _, turn := range waits {
			if got, _ := take(t, turn, 1); got != nil {
				if lane = got; turn != next {
					t.Fatalf("%s took the lane before %s", turn.says.Ticket, next.says.Ticket)
				}
			}
		}
		if lane == nil {
			t.Fatalf("%s got no lane at its turn", next.says.Ticket)
		}
		lane.Close()
		waits = waits[:len(waits)-1]
	}
	if left := queued(t, p); len(left) != 0 {
		t.Errorf("once all had their turn, the queue holds %v", left)
	}
}

// With two lanes two jobs go and a third waits; the number is the one each look
// is given, so a third that waits starts once it is raised, and once it is
// lowered no job starts until fewer go than it says, and none that goes loses its
// lane.
func TestAsManyJobsGoAsTheNumberAtEachLookSays(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	first, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 2)
	second, _ := take(t, ciTurn(p, CIRealRun, "ex-2222222"), 2)
	third := ciTurn(p, CIRealRun, "ex-3333333")
	got, before := take(t, third, 2)
	if first == nil || second == nil || got != nil || len(before.Held) != 2 {
		t.Fatalf("of three jobs with two lanes: %v, %v, %v; %+v", first != nil, second != nil, got != nil, before)
	}
	if got, _ = take(t, third, 3); got == nil {
		t.Fatal("the third got no lane once there were three")
	}
	fourth := ciTurn(p, CIRealRun, "ex-4444444")
	for _, done := range []*CILane{first, second, got} {
		if lane, before := take(t, fourth, 1); lane != nil || len(before.Held) == 0 {
			t.Fatalf("with one lane left and others still held, a job got one; %+v", before)
		}
		done.Close()
	}
	lane, _ := take(t, fourth, 1)
	if lane == nil {
		t.Fatal("no job goes, and the fourth got no lane")
	}
	lane.Close()
}

// Many that ask at the same moment for two lanes never hold more than two.
func TestOfManyThatAskAtOnceNoMoreHoldALaneThanThereAre(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	var going atomic.Int32
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			turn := ciTurn(p, CIRealRun, "ex-1111111")
			for {
				lane, _, err := turn.Take(2)
				if err != nil {
					t.Error(err)
					return
				}
				if lane == nil {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if n := going.Add(1); n > 2 {
					t.Errorf("%d held a lane at once, of two", n)
				}
				// Long beside the poll of the count's lock, so that one too many
				// would come in while the others still go.
				time.Sleep(20 * filesPoll)
				going.Add(-1)
				lane.Close()
				return
			}
		})
	}
	all.Wait()
}

// A run killed while its gate's commands go gives its lane back as it ends,
// though a program that it started goes on: no such program has the lane's file
// open.
func TestARunKilledWhileItsCommandsGoHoldsNoCILane(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	kill, got := startCIJob(t, p, gateRole)
	turn := ciTurn(p, CIRealRun, "ex-2222222")
	if lane, before := take(t, turn, 1); !got || lane != nil || len(before.Held) != 1 || before.Held[0].Ticket != "ex-1234567" {
		t.Fatalf("while the other goes, it has a lane %v and this one has %v; %+v", got, lane != nil, before)
	}
	kill()
	lane, before := take(t, turn, 1)
	if lane == nil {
		t.Fatalf("the killed run's lane is still held: %+v", before)
	}
	lane.Close()
}

// A run killed while it waits counts for nothing in the queue, and the next look
// removes its entry.
func TestARunKilledWhileItWaitsForACILaneStandsBeforeNobody(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	going, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
	kill, got := startCIJob(t, p, gateRole)
	turn := ciTurn(p, CIRealRun, "ex-2222222")
	if lane, before := take(t, turn, 1); got || lane != nil || before.Before != 1 || len(queued(t, p)) != 2 {
		t.Fatalf("behind a run that waits: a lane %v, %v; %+v; the queue %v", got, lane != nil, before, queued(t, p))
	}
	kill()
	if lane, before := take(t, turn, 1); lane != nil || before.Before != 0 || len(queued(t, p)) != 1 {
		t.Errorf("once it was killed: %+v; the queue %v", before, queued(t, p))
	}
	going.Close()
	lane, before := take(t, turn, 1)
	if lane == nil {
		t.Fatalf("no lane once the only job that stood before it was killed: %+v", before)
	}
	lane.Close()
}

// A job that leaves the queue stands before nobody, and one whose own entry
// somebody removed enters the queue again.
func TestAJobLeavesTheCIQueueAndEntersItAgain(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	going, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
	defer going.Close()
	first, second := ciTurn(p, CIRealRun, "ex-2222222"), ciTurn(p, CIRealRun, "ex-3333333")
	take(t, first, 1)
	if _, before := take(t, second, 1); before.Before != 1 {
		t.Fatalf("the second: %+v", before)
	}
	noError(t, first.Leave())
	if _, before := take(t, second, 1); before.Before != 0 || len(queued(t, p)) != 1 {
		t.Errorf("once the first left: %+v; the queue %v", before, queued(t, p))
	}
	noError(t, errors.Join(first.Leave(), os.Remove(filepath.Join(p.CIQueue(), queued(t, p)[0]))))
	if take(t, second, 1); len(queued(t, p)) != 1 {
		t.Errorf("a job whose entry was removed did not enter again: %v", queued(t, p))
	}
	if err := second.Leave(); err != nil || len(queued(t, p)) != 0 {
		t.Errorf("once all left: %v; the queue %v", err, queued(t, p))
	}
}

// The line in a lane's file says to a person whose job took it and when, and an
// entry's whose job waits and since when, and nothing is decided by it: with the
// lines gone, the lane is as held and the queue in the same order.
func TestTheLinesOfTheCILanesAreForAPersonAlone(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	from := time.Now().Truncate(time.Second)
	asked := func(ticket string) *CITurn {
		says := holderOf(ticket, os.Getpid())
		says.Since = from.Add(-time.Hour)
		return NewCITurn(p, CIRealRun, says)
	}
	going, _ := take(t, asked("ex-1111111"), 1)
	defer going.Close()
	first, second := asked("ex-2222222"), asked("ex-3333333")
	take(t, first, 1)
	take(t, second, 1)
	for path, c := range map[string]struct {
		what, ticket string
		took         bool
	}{p.CILane(1): {"CI lane", "ex-1111111", true}, filepath.Join(p.CIQueue(), queued(t, p)[0]): {"CI job", "ex-2222222", false}} {
		raw, err := os.ReadFile(path)
		noError(t, err)
		said, line := holderOn(string(raw), c.what), strings.TrimRight(string(raw), "\n")
		if said.Project != "proj" || said.Ticket != c.ticket || said.PID != os.Getpid() || string(raw) != line+"\n" ||
			c.took && said.Since.Before(from) || !c.took && !said.Since.Equal(from.Add(-time.Hour)) {
			t.Errorf("%s says %q", path, raw)
		}
		noError(t, os.WriteFile(path, []byte("anything"), 0o600))
	}
	lane, before := take(t, second, 1)
	if lane != nil || before.Before != 1 || len(before.Held) != 1 || before.Held[0].Ticket != "" {
		t.Errorf("with the lines gone: a lane %v, %+v", lane != nil, before)
	}
	// Its entry holds the place only while its file is open.
	runtime.KeepAlive(first)
}

// Where the lanes or the queue cannot be looked at, made, or written, a job gets
// no lane, though one is free, and is told why; once they are mended it gets one.
func TestNoLaneIsTakenWhereTheLanesOrTheQueueCannotBeRead(t *testing.T) {
	write := writeLock
	t.Cleanup(func() { writeLock = write })
	unwritten := errors.New("the line cannot be written")
	for name, c := range map[string]struct {
		breaks func(p config.Paths) (mend func() error, err error)
		held   bool
	}{
		"a file at the queue's path": {breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.Remove(p.CIQueue()) }, os.WriteFile(p.CIQueue(), nil, 0o600)
		}},
		"a folder at a lane's path": {breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.Remove(p.CILane(2)) }, os.Mkdir(p.CILane(2), 0o755)
		}},
		"a folder at an entry's path": {breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.RemoveAll(p.CIQueue()) }, os.MkdirAll(p.CIQueueEntry(int(CIRealRun), 1), 0o755)
		}},
		"a folder at the path of every lane's lock": {breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.Remove(p.CIEveryLane()) }, os.Mkdir(p.CIEveryLane(), 0o755)
		}},
		"a lane's line that cannot be written": {breaks: func(config.Paths) (func() error, error) {
			writeLock = func(*os.File, string) error { return unwritten }
			return func() error { writeLock = write; return nil }, nil
		}},
		"an entry that cannot be made": {held: true, breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.Chmod(p.CIQueue(), 0o755) }, os.Mkdir(p.CIQueue(), 0o500)
		}},
	} {
		p := config.Paths{Root: t.TempDir()}
		going, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
		if !c.held {
			going.Close()
		}
		mend, err := c.breaks(p)
		if err != nil {
			t.Fatalf("%s could not be broken: %v", name, err)
		}
		turn := ciTurn(p, CIRealRun, "ex-2222222")
		if lane, _, err := turn.Take(1); err == nil || lane != nil {
			t.Errorf("%s: a lane %v, %v", name, lane != nil, err)
		}
		if err := mend(); err != nil {
			t.Fatalf("%s could not be mended: %v", name, err)
		}
		going.Close()
		lane, before, err := turn.Take(1)
		if lane == nil || err != nil {
			t.Fatalf("%s, mended: a lane %v; %+v, %v", name, lane != nil, before, err)
		}
		lane.Close()
	}
}

package lanes

import (
	"bufio"
	"cmp"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// The machine's places for runs: how one is taken, held, handed over, and let
// go of, and what is made of places that cannot be looked at.

// placeRole, set in its environment, has the test binary stand in for a run
// that a daemon handed a place as descriptor 3 (asPlacedRun).
const placeRole = "SAASY_TEST_RUN_PLACE"

// TestMain lets the test binary be a run handed a place when placeRole is set,
// or one whose gate asks for a CI lane when ciRole is, before the testing package
// writes anything.
func TestMain(m *testing.M) {
	if os.Getenv(placeRole) != "" {
		os.Exit(asPlacedRun())
	}
	if os.Getenv(ciRole) != "" {
		os.Exit(asCIJob())
	}
	os.Exit(m.Run())
}

// asPlacedRun takes the place it was handed and writes itself in it, as a run
// does, starts a program that outlives it, says that program's process, and
// goes on until its standard input ends.
func asPlacedRun() int {
	var place *Place
	root, err := config.Root()
	if err == nil {
		place, err = HandedPlace(config.Paths{Root: root}, 3)
	}
	if err == nil {
		err = place.Names(config.Paths{Root: root}, PlacesWait, holderOf("ex-1234567", os.Getpid()))
	}
	left := exec.Command("/bin/sleep", "60")
	if err == nil {
		err = left.Start()
	}
	if err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		return 1
	}
	os.Stdout.WriteString(strconv.Itoa(left.Process.Pid) + "\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	runtime.KeepAlive(place)
	return 0
}

func holderOf(ticket string, pid int) PlaceHolder {
	return PlaceHolder{Project: "proj", Ticket: ticket, PID: pid, Since: time.Now()}
}

func roomFor(limit int) func([]PlaceHolder) bool {
	return func(held []PlaceHolder) bool { return len(held) < limit }
}

func heldPlaces(t *testing.T, p config.Paths) []PlaceHolder {
	t.Helper()
	held, err := HeldPlaces(p, PlacesWait)
	if err != nil {
		t.Fatal(err)
	}
	return held
}

func isFile(t *testing.T, path string) bool {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil && info.Mode().IsRegular()
}

// faultUnder checks that err says why a place could not be had, under code, and
// returns what it says to do.
func faultUnder(t *testing.T, what string, err error, code cli.ErrorCode) (hint string) {
	t.Helper()
	var fault PlaceFault
	if !errors.As(err, &fault) || fault.Code != code || fault.Hint == "" {
		t.Errorf("%s: %v, want one under %s with a hint", what, err, code)
	}
	return fault.Hint
}

// Two that ask for the last place at the same moment, each slow to judge
// whether there is room, are answered one after the other: one takes it, and the
// other finds none free.
func TestOfTwoThatAskForTheLastPlaceOneTakesIt(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	slowly := func(held []PlaceHolder) bool {
		time.Sleep(100 * time.Millisecond)
		return len(held) < 1
	}
	type answer struct {
		place *Place
		err   error
	}
	answers := make(chan answer, 2)
	for _, id := range []string{"ex-1111111", "ex-2222222"} {
		go func() {
			place, err := TakePlace(p, PlacesWait, holderOf(id, os.Getpid()), slowly)
			answers <- answer{place, err}
		}()
	}
	took, refused := 0, 0
	for range 2 {
		switch a := <-answers; {
		case a.err == nil:
			took++
			defer a.place.Close()
		case errors.Is(a.err, ErrNoPlace):
			refused++
		default:
			t.Error(a.err)
		}
	}
	if took != 1 || refused != 1 || len(heldPlaces(t, p)) != 1 {
		t.Errorf("of two that asked for the last place %d took one and %d were refused; %+v held", took, refused, heldPlaces(t, p))
	}
}

// A place's line says whose run holds it; one let go of is taken again, its
// file reused and none removed; and one taken with no limit is taken past any.
func TestAPlaceSaysWhoseItIsAndItsFileIsReused(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	if held := heldPlaces(t, p); len(held) != 0 {
		t.Errorf("before any was taken, held: %+v", held)
	}
	first, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), roomFor(2))
	if err != nil {
		t.Fatal(err)
	}
	second, err := TakePlace(p, PlacesWait, holderOf("ex-2222222", 4343), roomFor(2))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	held := heldPlaces(t, p)
	if len(held) != 2 || held[0].Project != "proj" || held[0].Ticket != "ex-1111111" || held[0].PID != 4242 || time.Since(held[0].Since) > time.Minute || held[1].PID != 4343 {
		t.Errorf("held: %+v", held)
	}
	raw, err := os.ReadFile(p.RunPlace(1))
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range []string{"machine Builder lane", "project proj", "ticket ex-1111111", "process 4242", "since " + held[0].Since.Format(time.RFC3339)} {
		if !strings.Contains(string(raw), fact) {
			t.Errorf("the first place's text does not say %q: %q", fact, raw)
		}
	}
	if _, err := TakePlace(p, PlacesWait, holderOf("ex-3333333", 4444), roomFor(2)); !errors.Is(err, ErrNoPlace) {
		t.Errorf("a third, of two: %v", err)
	}
	third, err := TakePlace(p, PlacesWait, holderOf("ex-3333333", 4444), nil)
	if err != nil || len(heldPlaces(t, p)) != 3 {
		t.Fatalf("a third taken with no limit: %v; held %+v", err, heldPlaces(t, p))
	}
	defer third.Close()

	first.Close()
	if held := heldPlaces(t, p); len(held) != 2 || !isFile(t, p.RunPlace(1)) {
		t.Errorf("once the first is let go of: %+v held, its file there %v", held, isFile(t, p.RunPlace(1)))
	}
	again, err := TakePlace(p, PlacesWait, holderOf("ex-4444444", 4545), roomFor(3))
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if held := heldPlaces(t, p); len(held) != 3 || held[0].Ticket != "ex-4444444" || isFile(t, p.RunPlace(4)) {
		t.Errorf("the place taken again: %+v held, a fourth file %v", held, isFile(t, p.RunPlace(4)))
	}
}

// Places that cannot be looked at, or whose folder cannot be read or made, are
// not counted and none is taken, under a code for the cause whose hint says to
// mend something only where something is broken; and what was free before is free
// once they are mended. That a run by hand is refused for them is run's test of
// this name.
func TestPlacesThatCannotBeLookedAtAreNotKnownAndRefuseARun(t *testing.T) {
	write := writeLock
	t.Cleanup(func() { writeLock = write })
	unwritten := errors.New("the line cannot be written")
	for name, row := range map[string]struct {
		code      cli.ErrorCode
		breaks    func(p config.Paths) (mend func() error, err error)
		countable bool
		wait      time.Duration
	}{
		"a file at the folder's path": {code: CodeRunPlaceUnusable, breaks: func(p config.Paths) (func() error, error) {
			away := p.RunPlaces() + ".away"
			return func() error { return errors.Join(os.Remove(p.RunPlaces()), os.Rename(away, p.RunPlaces())) },
				errors.Join(os.Rename(p.RunPlaces(), away), os.WriteFile(p.RunPlaces(), nil, 0o600))
		}},
		"a folder at a place's path": {code: CodeRunPlaceUnreadable, breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.Remove(p.RunPlace(2)) }, os.Mkdir(p.RunPlace(2), 0o755)
		}},
		"a link at a place's path": {code: CodeRunPlaceUnreadable, breaks: func(p config.Paths) (func() error, error) {
			return func() error { return os.Remove(p.RunPlace(2)) }, os.Symlink(p.RunPlace(1), p.RunPlace(2))
		}},
		"their count's lock held on and on": {code: CodeMachineLanesNotCounted, wait: 50 * time.Millisecond, breaks: func(p config.Paths) (func() error, error) {
			f, _, err := locks.Take(p.RunPlacesLock(), "the lock", func(string) bool { return false })
			return func() error { return f.Close() }, err
		}},
		"a line that cannot be written": {code: CodeRunPlaceUnusable, countable: true, breaks: func(config.Paths) (func() error, error) {
			writeLock = func(*os.File, string) error { return unwritten }
			return func() error { writeLock = write; return nil }, nil
		}},
	} {
		p := config.Paths{Root: t.TempDir()}
		first, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", os.Getpid()), nil)
		if err != nil {
			t.Fatal(err)
		}
		first.Close()
		mend, err := row.breaks(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wait := cmp.Or(row.wait, PlacesWait)
		if held, err := HeldPlaces(p, wait); (err == nil) != row.countable {
			t.Errorf("%s: %+v held, %v", name, held, err)
		}
		place, err := TakePlace(p, wait, holderOf("ex-2222222", os.Getpid()), roomFor(5))
		if err == nil || errors.Is(err, ErrNoPlace) {
			t.Errorf("%s: a place taken %v, %v", name, place != nil, err)
		}
		if hint := faultUnder(t, name, err, row.code); strings.Contains(hint, "mend") != (row.code != CodeMachineLanesNotCounted) || !strings.Contains(hint, "start the run again") {
			t.Errorf("%s: the hint: %q", name, hint)
		}
		if err := mend(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if held := heldPlaces(t, p); len(held) != 0 {
			t.Errorf("%s, mended: %+v held", name, held)
		}
		if place, err = TakePlace(p, PlacesWait, holderOf("ex-2222222", os.Getpid()), nil); err != nil {
			t.Fatalf("%s, mended: %v", name, err)
		}
		place.Close()
	}
}

// A place handed to a run is the run's from its start: the one who took it lets
// go of its own copy, the run writes itself in it, and once the run is killed
// the place is free, though a program that the run started goes on.
func TestAHandedPlaceIsTheRunsAloneAndEndsWithIt(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: t.TempDir()}
	place, err := TakePlace(p, PlacesWait, holderOf("ex-1234567", os.Getpid()), roomFor(1))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), placeRole+"=1", config.EnvHome+"="+p.Root)
	cmd.ExtraFiles, cmd.Stderr = []*os.File{place.File()}, os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	place.Close()
	line, rerr := bufio.NewReader(out).ReadString('\n')
	left, err := strconv.Atoi(strings.TrimSpace(line))
	if rerr != nil || err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("the run said %q: %v, %v; it ended %v", line, rerr, err, cmd.Wait())
	}
	defer func() { _ = syscall.Kill(left, syscall.SIGKILL) }()
	if held := heldPlaces(t, p); len(held) != 1 || held[0].PID != cmd.Process.Pid {
		t.Errorf("while the run %d goes, held: %+v", cmd.Process.Pid, held)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if held := heldPlaces(t, p); len(held) != 0 {
		t.Errorf("once the run was killed, held: %+v", held)
	}
	if err := syscall.Kill(left, 0); err != nil {
		t.Errorf("the program the run left behind is gone, so nothing was shown: %v", err)
	}
}

// A descriptor that is no place of this config root's, or is one that another
// holds, is refused, its file as it was and, where it is no place's, left open.
// That the command refuses the run for it is run's test of this name.
func TestADescriptorThatIsNoPlaceRefusesTheRun(t *testing.T) {
	p, other := config.Paths{Root: t.TempDir()}, config.Paths{Root: t.TempDir()}
	for _, root := range []config.Paths{p, other} {
		place, err := TakePlace(root, PlacesWait, holderOf("ex-1234567", os.Getpid()), nil)
		if err != nil {
			t.Fatal(err)
		}
		if root == p {
			defer place.Close()
		} else {
			place.Close()
		}
	}
	notes := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notes, []byte("a person's own words"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"a person's file": notes, "the lock of the places' count": p.RunPlacesLock(), "a free place of another root": other.RunPlace(1), "a place another holds": p.RunPlace(1)} {
		was, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// By a call and not an os.File, which would close it behind the check.
		fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := HandedPlace(p, fd)
		if err == nil || got != nil {
			t.Fatalf("%s was taken for the run's place", name)
		}
		faultUnder(t, name, err, CodeRunPlaceFlagRefused)
		if now, err := os.ReadFile(path); err != nil || string(now) != string(was) {
			t.Errorf("%s, refused, holds %q, %v; it held %q", name, now, err, was)
		}
		if closed := syscall.Close(fd) != nil; closed != (path == p.RunPlace(1)) {
			t.Errorf("%s, refused: closed %v", name, closed)
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	missing, st := 900, syscall.Stat_t{}
	for syscall.Fstat(missing, &st) == nil {
		missing++
	}
	pipe := int(r.Fd())
	for name, fd := range map[string]int{"no descriptor": missing, "a negative one": -1, "a pipe": pipe} {
		if got, err := HandedPlace(p, fd); err == nil || got != nil {
			t.Errorf("%s was taken for a place: %v", name, err)
		}
	}
	if err := syscall.Fstat(pipe, &st); err != nil {
		t.Errorf("the refusal closed a pipe that may be the process's own: %v", err)
	}
}

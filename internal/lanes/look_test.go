package lanes

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// The look at the machine's places that takes none, and what each hint says of a
// file that can only be read.

// asNoRoot skips a test of what a file's mode refuses, which refuses root
// nothing.
func asNoRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root opens a file whatever its mode")
	}
}

// filesUnder is every file and folder under root, with what each file holds.
func filesUnder(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			files[path] = "a folder"
			return err
		}
		raw, err := os.ReadFile(path)
		files[path] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// changedFiles are the paths made, taken away, or written between the two.
func changedFiles(before, now map[string]string) (paths []string) {
	for path, held := range before {
		if holds, ok := now[path]; !ok || holds != held {
			paths = append(paths, path)
		}
	}
	for path := range now {
		if _, ok := before[path]; !ok {
			paths = append(paths, path)
		}
	}
	return paths
}

func modes(t *testing.T, mode fs.FileMode, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
}

// The look finds none held where no place was ever taken, and each one held
// among files that can only be read, and leaves every file and folder as it was.
func TestALookAtThePlacesMakesAndWritesNothing(t *testing.T) {
	asNoRoot(t)
	p := config.Paths{Root: t.TempDir()}
	sees := func(when string, want int) []PlaceHolder {
		t.Helper()
		before := filesUnder(t, p.Root)
		held, err := SeePlaces(p, PlacesWait)
		if err != nil || len(held) != want {
			t.Errorf("%s: %+v held, %v, want %d", when, held, err, want)
		}
		if changed := changedFiles(before, filesUnder(t, p.Root)); len(changed) != 0 {
			t.Errorf("%s: the look changed %v", when, changed)
		}
		return held
	}
	sees("no folder", 0)
	if err := os.Mkdir(p.RunPlaces(), 0o755); err != nil {
		t.Fatal(err)
	}
	sees("no lock of the count", 0)

	free, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	if err != nil {
		t.Fatal(err)
	}
	taken, err := TakePlace(p, PlacesWait, holderOf("ex-2222222", 4343), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	free.Close()
	modes(t, 0o400, p.RunPlacesLock(), p.RunPlace(1), p.RunPlace(2))
	modes(t, 0o500, p.RunPlaces())
	t.Cleanup(func() { modes(t, 0o700, p.RunPlaces()) })
	if held := sees("files that can only be read", 1); len(held) == 1 && (held[0].Project != "proj" || held[0].Ticket != "ex-2222222" || held[0].PID != 4343 || held[0].Since.IsZero()) {
		t.Errorf("the one held: %+v", held[0])
	}
	if _, err := HeldPlaces(p, PlacesWait); err == nil {
		t.Error("the look of one that takes a place next opened the files too, so nothing was shown")
	}
}

// A look goes under the lock of the places' count, for which it waits and which
// it holds to its end, so that one who counts them meanwhile counts no look as a
// run. A look holds the first free place until it has seen the last, so whoever
// has the lock of the count while a look goes on over many finds that one held.
func TestALookAtThePlacesIsNeverCountedAsARun(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	var places []*Place
	for range 60 {
		place, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), nil)
		if err != nil {
			t.Fatal(err)
		}
		places = append(places, place)
	}
	for _, place := range places {
		place.Close()
	}
	looked := make(chan error, 1)
	go func() {
		for range 40 {
			if held, err := SeePlaces(p, PlacesWait); err != nil || len(held) != 0 {
				looked <- errors.Join(err, errors.New("the look found a place held, or failed"))
				return
			}
		}
		looked <- nil
	}()
	counting := func() *os.File {
		start := time.Now()
		count, _, err := locks.Take(p.RunPlacesLock(), "the lock", func(string) bool { return time.Since(start) < PlacesWait })
		if err != nil {
			t.Fatal(err)
		}
		return count
	}
	counted := 0
	for going := true; going; {
		count := counting()
		for range 5 {
			if locks.LookAt(p.RunPlace(1), "the lock").State != locks.Free {
				counted++
			}
		}
		count.Close()
		select {
		case err := <-looked:
			going = false
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Millisecond):
		}
	}
	if counted != 0 {
		t.Errorf("under the lock of the count, a look was found holding a place %d times", counted)
	}

	defer counting().Close()
	_, err := SeePlaces(p, 50*time.Millisecond)
	faultUnder(t, "the lock of the count held on and on", err, CodeMachineLanesNotCounted)
}

// A look at the places, and a run that finds no room, leave every free place and the
// lock of their count free at once, though the process is starting programs all the
// while. The close of a place that was handed to a run takes it from nobody, so the
// run's copy holds it for as long as that is open.
func TestAPlaceOnlyLookedAtIsFreeAtOnceAndAClosedOneStaysItsRuns(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	var places []*Place
	for range 3 {
		place, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), nil)
		noError(t, err)
		places = append(places, place)
	}
	for _, place := range places {
		noError(t, locks.LetGo(place.File()))
	}
	// Each program starts beside one look or another, and the next look is at once.
	stop := startsPrograms(t)
	for i := range 300 {
		for what, looks := range map[string]func() error{
			"a look of one that takes none": func() error { _, err := SeePlaces(p, 0); return err },
			"a look of one that takes next": func() error { _, err := HeldPlaces(p, 0); return err },
			"a run refused for their number": func() error {
				if _, err := TakePlace(p, 0, holderOf("ex-1111111", 4242), roomFor(0)); !errors.Is(err, ErrNoPlace) {
					return errors.Join(err, errors.New("it was not refused for their number"))
				}
				return nil
			},
		} {
			if err := looks(); err != nil {
				t.Errorf("round %d, %s: %v", i, what, err)
			}
			if held, err := SeePlaces(p, 0); err != nil || len(held) != 0 {
				t.Errorf("round %d, after %s, the free places: %+v held, %v", i, what, held, err)
			}
		}
		if t.Failed() {
			break
		}
	}
	stop()

	place, err := TakePlace(p, PlacesWait, holderOf("ex-2222222", 4343), nil)
	noError(t, err)
	runs, err := syscall.Dup(int(place.File().Fd()))
	noError(t, err)
	place.Close()
	if held := heldPlaces(t, p); len(held) != 1 || held[0].Ticket != "ex-2222222" {
		t.Errorf("the place whose run has a copy of it, closed by the one who took it: %+v held", held)
	}
	noError(t, syscall.Close(runs))
	if held := heldPlaces(t, p); len(held) != 0 {
		t.Errorf("once the run's copy is closed: %+v held", held)
	}
}

// A place, or the lock of the count, that cannot be read leaves the look with no
// answer, and is to be mended and never waited for.
func TestALookAtPlacesThatCannotBeReadSaysWhatToMend(t *testing.T) {
	asNoRoot(t)
	for name, path := range map[string]func(config.Paths) string{
		"a place's file":     func(p config.Paths) string { return p.RunPlace(1) },
		"the count's lock":   config.Paths.RunPlacesLock,
		"the places' folder": config.Paths.RunPlaces,
	} {
		p := config.Paths{Root: t.TempDir()}
		place, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer place.Close()
		modes(t, 0, path(p))
		held, err := SeePlaces(p, PlacesWait)
		modes(t, 0o700, path(p))
		hint := faultUnder(t, name, err, CodeRunPlaceUnreadable)
		if held != nil || !strings.Contains(hint, "mend what keeps saasy from reading it") || strings.Contains(hint, "wait") {
			t.Errorf("%s: %+v held, the hint %q", name, held, hint)
		}
		if said := cli.ValuesOf(forALook(err)); said.Code != CodeRunPlaceUnreadable || said.Hint == "" || strings.Contains(said.Hint, "start the run") {
			t.Errorf("%s, to one that only looks: %+v", name, said)
		}
	}
}

// A place's file, or the lock of the count, that can be read and not written has
// a hint of its own, and one that opens for neither has not.
func TestAPlaceThatCanBeReadAndNotWrittenHasAHintOfItsOwn(t *testing.T) {
	asNoRoot(t)
	const own = "which saasy can read and not write"
	for name, path := range map[string]func(config.Paths) string{
		"a place's file":   func(p config.Paths) string { return p.RunPlace(1) },
		"the count's lock": config.Paths.RunPlacesLock,
	} {
		p := config.Paths{Root: t.TempDir()}
		place, err := TakePlace(p, PlacesWait, holderOf("ex-1111111", 4242), nil)
		if err != nil {
			t.Fatal(err)
		}
		place.Close()
		modes(t, 0o400, path(p))
		_, looked := HeldPlaces(p, PlacesWait)
		_, taken := TakePlace(p, PlacesWait, holderOf("ex-2222222", 4343), nil)
		for how, err := range map[string]error{"looked at": looked, "taken": taken} {
			if hint := faultUnder(t, name+", "+how, err, CodeRunPlaceUnusable); !strings.Contains(hint, own) || !strings.Contains(hint, "start the run again") {
				t.Errorf("%s, %s: the hint %q", name, how, hint)
			}
		}
		modes(t, 0, path(p))
		var fault PlaceFault
		if _, err := TakePlace(p, PlacesWait, holderOf("ex-2222222", 4343), nil); !errors.As(err, &fault) || strings.Contains(fault.Hint, own) {
			t.Errorf("%s that opens for nothing: %v, the hint %q", name, err, fault.Hint)
		}
	}
}

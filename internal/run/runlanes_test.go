package run

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// A run's place on the machine: what the run is refused for, and how long its
// process holds it.

func holderOf(ticket string, pid int) lanes.PlaceHolder {
	return lanes.PlaceHolder{Project: "proj", Ticket: ticket, PID: pid, Since: time.Now()}
}

func heldPlaces(t *testing.T, p config.Paths) []lanes.PlaceHolder {
	t.Helper()
	held, err := lanes.HeldPlaces(p, placesWait)
	if err != nil {
		t.Fatal(err)
	}
	return held
}

// A run by hand is refused, exit 75, for places that cannot be looked at, or
// whose folder cannot be read or made, under a code for the cause whose hint says
// to mend something only where something is broken; and it has its place once they
// are mended. That none is counted or taken meanwhile is the lanes' test of this
// name.
func TestPlacesThatCannotBeLookedAtAreNotKnownAndRefuseARun(t *testing.T) {
	wait := placesWait
	t.Cleanup(func() { placesWait = wait })
	for name, row := range map[string]struct {
		code   cli.ErrorCode
		breaks func(d *Driver, p config.Paths) (mend func() error, err error)
	}{
		"a file at the folder's path": {lanes.CodeRunPlaceUnusable, func(_ *Driver, p config.Paths) (func() error, error) {
			away := p.RunPlaces() + ".away"
			return func() error { return errors.Join(os.Remove(p.RunPlaces()), os.Rename(away, p.RunPlaces())) },
				errors.Join(os.Rename(p.RunPlaces(), away), os.WriteFile(p.RunPlaces(), nil, 0o600))
		}},
		"a folder at a place's path": {lanes.CodeRunPlaceUnreadable, func(_ *Driver, p config.Paths) (func() error, error) {
			return func() error { return os.Remove(p.RunPlace(2)) }, os.Mkdir(p.RunPlace(2), 0o755)
		}},
		"a link at a place's path": {lanes.CodeRunPlaceUnreadable, func(_ *Driver, p config.Paths) (func() error, error) {
			return func() error { return os.Remove(p.RunPlace(2)) }, os.Symlink(p.RunPlace(1), p.RunPlace(2))
		}},
		"their count's lock held on and on": {lanes.CodeMachineLanesNotCounted, func(_ *Driver, p config.Paths) (func() error, error) {
			placesWait = 50 * time.Millisecond
			f, _, err := locks.Take(p.RunPlacesLock(), "the lock", func(string) bool { return false })
			return func() error { placesWait = wait; return f.Close() }, err
		}},
		"a line that cannot be written": {lanes.CodeRunPlaceUnusable, func(d *Driver, p config.Paths) (func() error, error) {
			// A place handed over whose file is closed takes no line.
			place, err := lanes.TakePlace(p, placesWait, holderOf("ex-2222222", os.Getpid()), nil)
			if err == nil {
				place.Close()
				d.Place = place
			}
			return func() error { d.Place = nil; return nil }, err
		}},
	} {
		p := config.Paths{Root: t.TempDir()}
		first, err := lanes.TakePlace(p, placesWait, holderOf("ex-1111111", os.Getpid()), nil)
		if err != nil {
			t.Fatal(err)
		}
		first.Close()
		d := &Driver{Paths: p, Project: "proj"}
		mend, err := row.breaks(d, p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		err = d.holdPlace("ex-2222222")
		refusedUnder(t, name, err, row.code, true)
		if hint := cli.ValuesOf(err).Hint; strings.Contains(hint, "mend") != (row.code != lanes.CodeMachineLanesNotCounted) || !strings.Contains(hint, "start the run again") {
			t.Errorf("%s: the hint: %q", name, hint)
		}
		if err := mend(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if held := heldPlaces(t, p); len(held) != 0 || d.holdPlace("ex-2222222") != nil {
			t.Errorf("%s, mended: %+v held", name, held)
		}
		if d.Place != nil {
			d.Place.Close()
		}
	}
}

// The command refuses a run whose descriptor is no place, exit 75, before it
// reads or writes anything of the machine's. Which descriptors are none is the
// lanes' test of this name.
func TestADescriptorThatIsNoPlaceRefusesTheRun(t *testing.T) {
	missing, st := 900, syscall.Stat_t{}
	for syscall.Fstat(missing, &st) == nil {
		missing++
	}
	root := filepath.Join(t.TempDir(), "no-root")
	t.Setenv(config.EnvHome, root)
	_, err := lanes.HandedPlace(config.Paths{Root: root}, missing)
	refusedUnder(t, "a descriptor that is none", placeRefused(err), lanes.CodeRunPlaceFlagRefused, true)
	err = runCommand("run", "ex-1234567", "--"+lanes.PlaceFlag, strconv.Itoa(missing))
	var exit *cli.Exit
	if !errors.As(err, &exit) || exit.Code != BusyExit || exit.Values == nil || exit.Values.Code != lanes.CodeRunPlaceFlagRefused || !strings.Contains(exit.Values.Hint, "--"+lanes.PlaceFlag) {
		t.Errorf("the command, its place none: %#v", err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused run made its config root: %v", err)
	}
}

// runCommand runs saasy with args in this process and returns its error.
func runCommand(args ...string) error {
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: io.Discard, Stderr: io.Discard}, "t")
	root.SetArgs(args)
	return root.Execute()
}

// The command holds the place it was handed until its process ends, and not
// only until the run returns: a file that the program no longer reaches is
// closed by the collector, and its lock goes with it.
func TestTheCommandHoldsItsPlacePastTheRunsReturn(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	t.Setenv(config.EnvHome, p.Root)
	place, err := lanes.TakePlace(p, placesWait, holderOf("ex-1234567", os.Getpid()), nil)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := syscall.Dup(int(place.File().Fd()))
	if err != nil {
		t.Fatal(err)
	}
	place.Close()
	t.Cleanup(func() {
		if kept := placeToTheEnd.Swap(nil); kept != nil {
			kept.Close()
		}
	})
	// Its secrets' pipe is one that is refused, so the run returns at once.
	if err := runCommand("run", "ex-1234567", "--"+lanes.PlaceFlag, strconv.Itoa(fd), "--"+SecretsFlag, "-1"); err == nil {
		t.Fatal("a run with no secrets' pipe went on")
	}
	for range 3 {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if held := heldPlaces(t, p); len(held) != 1 {
		t.Errorf("once the run has returned, held: %+v", held)
	}
}

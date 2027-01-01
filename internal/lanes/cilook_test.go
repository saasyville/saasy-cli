package lanes

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// The one look at the CI lanes: what it says of each lane held, of each job that
// waits, and of their order.

// The look has every job that waits in the order in which they take a lane: the
// real runs' first, then one of a kind that is not known between the two, then the
// shadows', and of each kind, of more than ten, the one that came first. A job
// whose line says nothing keeps its place and its kind. An entry whose process has
// ended is not in it and stays on disk. Each job's own standing counts as many
// before it as the look has.
func TestTheLookHasEveryJobThatWaitsInTheOrderInWhichTheyTakeALane(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	going, _ := take(t, ciTurn(p, CIRealRun, "ex-0000000"), 1)
	defer going.Close()
	var real, shadows []*CITurn
	for n := range 12 {
		shadow, job := ciTurn(p, CIShadow, fmt.Sprintf("ex-2%06d", n)), ciTurn(p, CIRealRun, fmt.Sprintf("ex-1%06d", n))
		take(t, shadow, 1)
		take(t, job, 1)
		real, shadows = append(real, job), append(shadows, shadow)
	}
	between := ciTurn(p, CIJobKind(35), "ex-3000000")
	take(t, between, 1)
	turns := slices.Concat(real, []*CITurn{between}, shadows)
	const nameless = 10
	noError(t, os.WriteFile(turns[nameless].entry.Name(), []byte("anything"), 0o600))
	queueDead(t, p)

	look, err := SeeCILanes(p, PlacesWait)
	noError(t, err)
	if len(look.Held) != 1 || look.Held[0].Ticket != "ex-0000000" || look.Every != nil || look.Free() || len(look.Waiting) != len(turns) {
		t.Fatalf("the look: %+v", look)
	}
	var files []string
	for i, turn := range turns {
		files = append(files, turn.entry.Name())
		want, w := CIWaiting{turn.says, turn.kind}, look.Waiting[i]
		if i == nameless {
			want.PlaceHolder = PlaceHolder{}
		}
		if w.Ticket != want.Ticket || w.Project != want.Project || w.PID != want.PID || !w.Since.Equal(want.Since.Truncate(time.Second)) || w.Kind != want.Kind || w.Err != nil {
			t.Errorf("at place %d: %+v, want %+v", i+1, w, want)
		}
	}
	if slices.IsSorted(files) {
		t.Error("the files' names are in the order of the queue, so nothing is shown of them")
	}
	if !isFile(t, p.CIQueueEntry(int(CIRealRun), 7)) {
		t.Error("the look removed the entry of a run that ended")
	}
	for i, turn := range turns {
		if _, standing := take(t, turn, 1); standing.Before != i {
			t.Errorf("%s, at place %d, is told of %d before it", turn.says.Ticket, i+1, standing.Before)
		}
	}
}

// A held lock whose line cannot be read counts as held all the same: a lane, a job
// at its place before one whose line reads, and the check, each with why. A file
// that is open for writing alone is one whose line cannot be read.
func TestAHeldLockOfTheCILanesWhoseLineCannotBeReadKeepsItsPlaceWithWhy(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	lane, _ := take(t, ciTurn(p, CIRealRun, "ex-1111111"), 1)
	defer lane.Close()
	unread, reads := ciTurn(p, CIRealRun, "ex-2222222"), ciTurn(p, CIShadow, "ex-3333333")
	take(t, unread, 1)
	take(t, reads, 1)
	every, _, err := locks.Take(p.CIEveryLane(), ciEveryFile, func(string) bool { return false })
	noError(t, err)
	defer every.Close()
	was := lookAtLock
	t.Cleanup(func() { lookAtLock = was })
	lookAtLock = func(path, what string) locks.Look {
		if path == reads.entry.Name() {
			return was(path, what)
		}
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		noError(t, err)
		defer f.Close()
		return locks.Try(f)
	}
	look, err := SeeCILanes(p, PlacesWait)
	noError(t, err)
	held, _, _, err := ciLaneFiles(p).look(os.O_WRONLY)
	noError(t, err)
	if len(held) != 1 || len(look.Waiting) != 2 || look.Waiting[1].Ticket != "ex-3333333" || look.Every == nil {
		t.Fatalf("the lanes held are %+v, and the look %+v", held, look)
	}
	for what, h := range map[string]PlaceHolder{"the lane": held[0], "the job": look.Waiting[0].PlaceHolder, "the check": *look.Every} {
		if h.Err == nil || h.Project != "" || h.Ticket != "" {
			t.Errorf("%s: %+v, want why its line could not be read", what, h)
		}
	}
}

// An output names a job's kind, and one that this saasy does not know as not known.
func TestAJobsKindIsNamedAndOneThatIsNotKnownSaysSo(t *testing.T) {
	for kind, want := range map[CIJobKind]entries.RunKind{CIRealRun: entries.RunReal, CIShadow: entries.RunShadow, 35: entries.RunUnknown} {
		if got := kind.Named(); got != want {
			t.Errorf("kind %d is named %q, want %q", kind, got, want)
		}
	}
}

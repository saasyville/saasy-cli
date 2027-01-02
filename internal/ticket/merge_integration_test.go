//go:build integration

package ticket

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// originWorld is a ticket that stands for mergeA on this machine, at origin,
// and on another machine, with the daemon's service here.
type originWorld struct {
	remote           string
	here, own, other *Service
	session          *Service
	id               string
	try              MergeTry
}

func newOriginWorld(t *testing.T) *originWorld {
	t.Helper()
	testutil.RequireGit(t)
	var warned []string
	w := &originWorld{remote: testutil.BareRemote(t)}
	w.here, w.other = heldService(t, w.remote, "host-a", &warned), heldService(t, w.remote, "host-b", &warned)
	refresh(t, w.here)
	w.id, w.try = aboutToMerge(t, w.here)
	rec, err := w.here.Store.ReadRun(requestRun)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.here.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	w.session = architectService(t, w.here, &warned)
	refresh(t, w.session)
	w.try.Clone = w.session.Store.Dir
	refresh(t, w.other)
	w.own = w.here.As(config.ActorSaasy, requestRun)
	return w
}

// away takes origin away until the test's end, or until back.
func (w *originWorld) away(t *testing.T) (back func()) {
	t.Helper()
	if err := os.Rename(w.remote, w.remote+".away"); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Rename(w.remote+".away", w.remote); err != nil {
			t.Fatal(err)
		}
	}
}

// What another machine or the Architect's session wrote since the daemon's
// last pull holds a merge back, whether or not the ticket holds the same merge
// already: the records are pulled before they are looked at, and nothing is
// written.
func TestAMergeIsHeldToTheRecordsAsOriginHasThem(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		elsewhere func(context.Context, *originWorld) error
		why       string
	}{
		"a pause": {func(ctx context.Context, w *originWorld) error { _, err := w.other.Pause(ctx, "a look"); return err }, "paused"},
		"a request for changes": {func(ctx context.Context, w *originWorld) error {
			_, err := w.other.FileRequest(ctx, w.id, "Rename it.")
			return err
		}, wordA},
		"the word taken back": {func(ctx context.Context, w *originWorld) error {
			_, _, err := w.other.TakeBackReadyToMerge(ctx, w.id)
			return err
		}, wordA},
		"another status": {func(ctx context.Context, w *originWorld) error {
			_, err := w.other.SetStatus(ctx, w.id, StatusFailed)
			return err
		}, StatusFailed},
		"the session's own write": {func(ctx context.Context, w *originWorld) error {
			_, err := w.session.FileRequest(ctx, w.id, "Rename it.")
			return err
		}, "not taken yet, commits: 1"},
	} {
		for _, held := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", the same merge held already"}[held], func(t *testing.T) {
				t.Parallel()
				w := newOriginWorld(t)
				if held {
					if _, err := w.own.WriteMerge(t.Context(), w.id, w.try); err != nil {
						t.Fatal(err)
					}
					refresh(t, w.other)
					refresh(t, w.session)
				}
				if err := c.elsewhere(t.Context(), w); err != nil {
					t.Fatal(err)
				}
				at := testutil.GitOut(t, w.remote, "rev-parse", "main")
				var refusal *RefusedError
				if got, err := w.own.WriteMerge(t.Context(), w.id, w.try); !errors.As(err, &refusal) || !strings.Contains(err.Error(), c.why) {
					t.Errorf("the merge was written: %+v, %v; want a refusal that says %q", got, err, c.why)
				}
				if head(t, w.here.Store.Dir) != at || testutil.GitOut(t, w.remote, "rev-parse", "main") != at {
					t.Errorf("a refusal left a commit at %s or at origin, which was at %s", head(t, w.here.Store.Dir), at)
				}
			})
		}
	}
}

// A merge whose write origin did not take, or did not say it took, and one
// where origin gives no answer to the pull, is not written, and leaves no
// commit here for a later push. One that landed and lost its answer stands.
func TestAMergeThatIsNotKnownToBeAtOriginIsNotWritten(t *testing.T) {
	t.Parallel()
	w := newOriginWorld(t)
	ctx, records := t.Context(), w.here.Store.Dir
	before, version := head(t, records), indexVersion(t, w.here, w.id)
	noAnswer := errors.New("no answer")
	for _, c := range []struct {
		name  string
		push  func(ctx context.Context, commit, expect string) error
		facts []string
	}{
		{"another commit lands first", func(ctx context.Context, commit, expect string) error {
			if _, err := w.other.Pause(ctx, "a look"); err != nil {
				return err
			}
			return w.here.Repo.PushCommitExpecting(ctx, commit, expect)
		}, []string{"did not land at origin and was undone", "another commit landed"}},
		{"whether it landed is not known", func(context.Context, string, string) error { t.Cleanup(w.away(t)); return noAnswer },
			[]string{"could not be found out", "undone here"}},
	} {
		w.own.claimPush = c.push
		got, err := w.own.WriteMerge(ctx, w.id, w.try)
		if err == nil || len(without(err.Error(), append(c.facts, w.id)...)) != 0 {
			t.Errorf("%s: %+v, %v; want %q", c.name, got, err, c.facts)
		}
		if kept, err := w.here.Store.ReadTicket(w.id); head(t, records) != before || indexVersion(t, w.here, w.id) != version || err != nil || kept.Merge != nil {
			t.Errorf("%s: the records are at %s, want %s, and hold %+v, %v", c.name, head(t, records), before, kept.Merge, err)
		}
		if _, err := w.other.Unpause(ctx); err != nil && c.name == "another commit lands first" {
			t.Fatal(err)
		}
		if c.name == "another commit lands first" {
			refresh(t, w.here)
			before = head(t, records)
		}
	}

	w.own.claimPush = nil
	if got, err := w.own.WriteMerge(ctx, w.id, w.try); err == nil || len(without(err.Error(), "nothing was written of a merge", "could not be fetched")) != 0 || head(t, records) != before {
		t.Errorf("with origin away: %+v, %v", got, err)
	}
}

func TestAMergeThatLandedIsAtOriginAndIsWrittenOnce(t *testing.T) {
	t.Parallel()
	w := newOriginWorld(t)
	ctx, records := t.Context(), w.here.Store.Dir
	w.own.claimPush = func(ctx context.Context, commit, expect string) error {
		if err := w.here.Repo.PushCommitExpecting(ctx, commit, expect); err != nil {
			return err
		}
		return errors.New("the connection dropped")
	}
	got, err := w.own.WriteMerge(ctx, w.id, w.try)
	if err != nil || *got.Merge != mergeA || atOrigin(t, w.other, w.id).Merge == nil {
		t.Fatalf("a merge that landed with its answer lost: %+v, %v", got, err)
	}
	w.own.claimPush = nil
	before := head(t, records)
	if _, err := w.own.WriteMerge(ctx, w.id, w.try); err != nil || head(t, records) != before {
		t.Errorf("the same merge again: %v, the records at %s, want %s", err, head(t, records), before)
	}

	// A write that this machine could not push is no ground for a merge until
	// it is at origin with the rest.
	back := w.away(t)
	if _, err := w.here.Comment(ctx, w.id, "kept here"); err != nil {
		t.Fatal(err)
	}
	back()
	w.own.claimPush = func(context.Context, string, string) error { return errors.New("refused") }
	before = head(t, records)
	if got, err := w.own.WriteMerge(ctx, w.id, w.try); err == nil || len(without(err.Error(), "not known to be at origin", "refused")) != 0 || head(t, records) != before {
		t.Errorf("the same merge in records that origin does not hold: %+v, %v", got, err)
	}
	w.own.claimPush = nil
	if _, err := w.own.WriteMerge(ctx, w.id, w.try); err != nil || testutil.GitOut(t, w.remote, "rev-parse", "main") != before {
		t.Errorf("the same merge with the records pushed: %v", err)
	}
}

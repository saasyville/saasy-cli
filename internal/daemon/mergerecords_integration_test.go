//go:build integration

package daemon

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// originMergeWorld is mergeWorld with its records at an origin, and another
// machine's service and the Architect's session's over clones of them.
type originMergeWorld struct {
	*mergeWorld
	remote         string
	other, session *ticket.Service
}

func newOriginMergeWorld(t *testing.T) *originMergeWorld {
	t.Helper()
	testutil.RequireGit(t)
	w := &originMergeWorld{mergeWorld: newMergeWorld(t), remote: testutil.BareRemote(t)}
	records := w.p.Records("p")
	testutil.Git(t, records, "init", "-q", "-b", "main")
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "records")
	testutil.Git(t, records, "remote", "add", "origin", w.remote)
	testutil.Git(t, records, "push", "-q", "origin", "main")
	w.svc.Warn = func(msg string) { w.s.log.Warn(msg) }
	w.svc.Repo = w.repo(records, "mayor", w.remote, false)

	clone := w.p.ArchitectRecords("p")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), records, clone); err != nil {
		t.Fatal(err)
	}
	w.session = w.service(clone, "architect", "host-a", records)
	w.session.Architect = true
	w.other = w.service(testutil.CloneOf(t, w.remote), "mayor", "host-b", w.remote)
	return w
}

func (w *originMergeWorld) repo(dir, actor, origin string, architect bool) *vcs.Repo {
	w.t.Helper()
	repo := &vcs.Repo{Dir: dir, Name: actor, Email: actor + "@host-a", Timeout: 30 * time.Second, Held: true, Origin: origin, NoPush: architect}
	if err := repo.Guard(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	return repo
}

func (w *originMergeWorld) service(dir, actor, machine, origin string) *ticket.Service {
	w.t.Helper()
	ix, err := ticket.OpenIndex(filepath.Join(w.t.TempDir(), "index.db"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { ix.Close() })
	svc := &ticket.Service{Project: "p", Prefix: "sv", Store: ticket.Store{Dir: dir}, Index: ix, Actor: actor, Machine: machine, Builders: []string{"b"},
		Repo: w.repo(dir, actor, origin, actor == "architect"), Warn: func(msg string) { w.t.Error(machine, msg) }}
	if err := svc.Refresh(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	return svc
}

// pausedElsewhere pauses the project on the other machine, and at origin.
func (w *originMergeWorld) pausedElsewhere(ctx context.Context, reason string) error {
	if err := w.other.Refresh(ctx); err != nil {
		return err
	}
	_, err := w.other.Pause(ctx, reason)
	return err
}

// tick is what a tick does of a merge: the take, and then the poll.
func (w *originMergeWorld) tick() {
	w.clk.Advance(pollEvery)
	w.s.takeArchitectRecords(w.t.Context())
	w.s.poll(w.t.Context())
}

// What was written since the tick's own pull and take, on another machine or
// in the Architect's session, holds the merge back right before the call.
func TestAWriteElsewhereDuringTheLooksHoldsTheMergeBack(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		elsewhere func(context.Context, *originMergeWorld) error
		logged    string
	}{
		"a pause on another machine": {func(ctx context.Context, w *originMergeWorld) error { return w.pausedElsewhere(ctx, "a look") }, "the project is paused now"},
		"a request for changes in the Architect's session": {func(ctx context.Context, w *originMergeWorld) error {
			_, err := w.session.FileRequest(ctx, w.id, "Rename it.")
			return err
		}, "not taken yet, commits: 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newOriginMergeWorld(t)
			written := false
			w.gh.onAsk(func(key string) {
				if key == rulesPath && !written {
					written = true
					if err := c.elsewhere(context.Background(), w); err != nil {
						t.Error(err)
					}
				}
			})
			w.tick()
			if tk := w.ticket(w.id); !written || len(w.merges()) != 0 || tk.Merge != nil || countLines(w.logged.String(), c.logged) != 1 {
				t.Errorf("asked for %q, the ticket's merge %+v\n%s", w.merges(), tk.Merge, w.logged.String())
			}
		})
	}
}

// A clone whose take is refused merges nothing and the ticket says so, while a
// pull request that is merged already still ends its ticket.
func TestARefusedTakeMergesNothingAndStillSettlesAMerge(t *testing.T) {
	t.Parallel()
	w := newOriginMergeWorld(t)
	clone := w.session.Store.Dir
	if err := os.WriteFile(filepath.Join(clone, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, clone, "add", "-A")
	testutil.Git(t, clone, "commit", "-q", "-m", "notes")
	w.tick()
	w.tick()
	w.saysOnce(2, ticket.WaitNotTaken, "nothing is merged", "could not take what the Architect's session wrote")
	if got := w.merges(); len(got) != 0 {
		t.Fatalf("asked for %q", got)
	}
	w.gh.set(pulls7, mergedPR("mayor"))
	w.tick()
	if got := w.ticket(w.id).Status; got != ticket.StatusDone {
		t.Errorf("a person's merge left the ticket at %s\n%s", got, w.logged.String())
	}
}

// The records are pulled before the project is paused for a merge, so that a
// pause another machine set meanwhile is the one that stays; and where origin
// is away, the project is paused here all the same.
func TestTheRecordsArePulledBeforeTheProjectIsPausedForAMerge(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		meanwhile func(w *originMergeWorld) error
		by        string
		facts     []string
	}{
		"another machine's pause": {func(w *originMergeWorld) error { return w.pausedElsewhere(context.Background(), "the vendor is down") }, "mayor@host-b", []string{"was paused already, by `mayor@host-b`", `"the vendor is down"`, "stays as it was"}},
		"origin away": {func(w *originMergeWorld) error { return os.Rename(w.remote, w.remote+".away") },
			config.ActorSaasy + "@host-a", []string{"the project is paused for it"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newOriginMergeWorld(t)
			w.commit(mergeSHA, otherTree, baseSHA)
			w.merge = func(rw http.ResponseWriter) {
				if err := c.meanwhile(w); err != nil {
					t.Error(err)
				}
				w.gh.set(pulls7, mergedPR(saasysBot))
				io.WriteString(rw, `{"sha":"`+mergeSHA+`","merged":true}`)
			}
			w.tick()
			w.endedUnlike(append(c.facts, "its files are not those of")...)
			if p := w.paused(); p == nil || p.By+"@"+p.Machine != c.by {
				t.Errorf("the project's pause is %+v, want one by %s", p, c.by)
			}
		})
	}
}

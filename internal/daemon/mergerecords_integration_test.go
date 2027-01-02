//go:build integration

package daemon

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

func TestAFileAloneNeverVouchesForTheMergeAtOrigin(t *testing.T) {
	t.Parallel()
	for _, push := range []bool{true, false} {
		t.Run(map[bool]string{true: "pushed", false: "refused"}[push], func(t *testing.T) {
			t.Parallel()
			w := newOriginMergeWorld(t)
			w.hand(func(x *ticket.Ticket) { x.LastReview = "3001" })
			tk, m := w.ticket(w.id), w.aboutToMerge()
			tk.Merge = &m
			tk.Version++
			c := tk.Comments[len(tk.Comments)-1]
			c.Text = "about to squash"
			tk.Comments = append(tk.Comments, c)
			if err := w.svc.Store.WriteTicket(tk); err != nil {
				t.Fatal(err)
			}
			w.svc.Repo.NoPush = !push
			check := func() {
				if err := w.other.Refresh(t.Context()); err != nil {
					t.Fatal(err)
				}
				got, err := w.other.Store.ReadTicket(w.id)
				if err != nil || got.Merge == nil || *got.Merge != m || len(got.Comments) != len(tk.Comments) {
					t.Fatalf("at origin before merge: %+v, %v", got, err)
				}
			}
			w.before = check
			w.merge = func(rw http.ResponseWriter) { rw.WriteHeader(http.StatusConflict) }
			w.later(pollEvery)
			if !push {
				if len(w.merges()) != 0 || w.ticket(w.id).Merge != nil {
					t.Fatalf("the push failed: %v\n%s", w.merges(), w.logged.String())
				}
				return
			}
			w.before = func() {}
			before := testutil.GitOut(t, w.remote, "rev-parse", "main")
			w.later(pollEvery)
			if len(w.merges()) != 2 || testutil.GitOut(t, w.remote, "rev-parse", "main") != before || len(w.ticket(w.id).Comments) != len(tk.Comments)+1 {
				t.Fatalf("the same record again: %v\n%s", w.merges(), w.logged.String())
			}
		})
	}
}

func TestTheMergeGoesByWhatSettlingALostPushBrought(t *testing.T) {
	for _, pause := range []bool{true, false} {
		t.Run(map[bool]string{true: "pause", false: "another ticket"}[pause], func(t *testing.T) {
			w := newOriginMergeWorld(t)
			lost := false
			w.s.mergeWrite = func(s *ticket.Service, ctx context.Context, id string, try ticket.MergeTry) (*ticket.Ticket, error) {
				write, cancel := context.WithCancel(ctx)
				defer cancel()
				was := vcs.Observe
				defer func() { vcs.Observe = was }()
				vcs.Observe = func(cmd *exec.Cmd) {
					if !slices.Contains(cmd.Args, "update-ref") || !strings.Contains(strings.Join(cmd.Args, " "), "refs/remotes/origin/main") {
						return
					}
					// The push landed. Cut its local acknowledgement alone.
					vcs.Observe = was
					lost = true
					cancel()
					if err := w.other.Refresh(ctx); err != nil {
						t.Fatal(err)
					}
					var err error
					if pause {
						_, err = w.other.Pause(ctx, "look first")
					} else {
						_, err = w.other.Create(ctx, ticket.Ticket{Title: "another", To: "b"})
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				return s.WriteMerge(write, id, try)
			}
			w.later(pollEvery)
			if !lost || w.ticket(w.id).Merge == nil || countLines(w.logged.String(), "landed at origin") == 0 {
				t.Fatalf("did not settle a lost push: %s", w.logged.String())
			}
			if !pause {
				w.isMerged(1)
			} else if w.paused() == nil || len(w.merges()) != 0 {
				t.Fatalf("merged past the pause: %s", w.logged.String())
			} else {
				w.saysOnce(3, ticket.WaitProjectPaused, "project is paused")
			}
		})
	}
}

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

func TestTheMergeHoldStopsThePickGateAgainsAndShadows(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c", "e", "f"}, map[string]string{"b": onApi["b"], "c": onApi["b"], "e": onApi["e"], "f": "git@example.invalid:o/f.git"}, 4)
	d.clock.Advance(inBatch.Add(time.Hour).Sub(d.clock.Now()))
	marked := d.markedClaimed("b", "c", realRun, inBatch)
	shadow := marked.ID + "-shadow"
	owed := d.file("e", "gate again", false, ticket.PriorityNormal)
	d.failedRun(owed, pollRunB, "Run failed at pull-request.")
	ready := d.file("f", "ready", false, ticket.PriorityNormal)
	for _, id := range []string{ready.ID, owed.ID, shadow} {
		d.mode(id, "claim")
	}
	d.opts.serverSet = func(s *server) {
		d.server = s
		s.polls.mergeHolds = map[string]*mergeHold{marked.ID: {run: realRun, reason: "merge record unknown"}}
	}
	d.start()
	defer func() { must(t, d.stop()) }()
	d.clock.Advance(Tick)
	d.tick()
	if d.started(ready.ID) || d.started(owed.ID) || d.started(shadow) || d.server.children.Count() != 0 || !slices.Equal(d.server.owedTickets(), []string{owed.ID}) {
		t.Fatalf("under the hold: %s", d.logged.String())
	}
	clear(d.server.polls.mergeHolds)
	d.tick()
	d.await("all three starts after the hold", func() bool {
		return d.started(ready.ID) && d.started(owed.ID) && d.started(shadow)
	})
}

func TestTheMergeCheckLeavesTimeForAPauseWhenOriginNeverAnswers(t *testing.T) {
	pull, bound := pullAtTick, pollBound
	t.Cleanup(func() { pullAtTick, pollBound = pull, bound })
	pollBound = 4 * time.Second
	w := newOriginMergeWorld(t)
	w.hand(func(x *ticket.Ticket) {
		m := w.aboutToMerge()
		x.Merge = &m
	})
	w.takes(discard{})
	w.commit(mergeSHA, otherTree, baseSHA)
	blocked := false
	pullAtTick = func(_ *ticket.Service, ctx context.Context) (ticket.RecordsPull, error) {
		blocked = true
		<-ctx.Done()
		return ticket.RecordsPull{FetchErr: ctx.Err()}, ctx.Err()
	}
	w.later(pollEvery)
	if !blocked || w.paused() == nil {
		t.Fatalf("pull stalled %v, pause %+v\n%s", blocked, w.paused(), w.logged.String())
	}
	w.endedUnlike("its files")
}

func TestTheCheckUsesThePulledRecordAndOnlyConcludesAbsenceOnline(t *testing.T) {
	t.Parallel()
	for _, row := range []string{"record arrives", "no record", "offline missing", "offline mismatch", "offline match", "person"} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			w := newOriginMergeWorld(t)
			m := w.aboutToMerge()
			if row == "record arrives" || row == "person" {
				if _, err := w.other.Update(t.Context(), w.id, "merge", func(x *ticket.Ticket) error { x.Merge = &m; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if row == "offline mismatch" || row == "offline match" {
				w.hand(func(x *ticket.Ticket) { x.Merge = &m })
			}
			if strings.HasPrefix(row, "offline") {
				if err := os.Rename(w.remote, w.remote+".away"); err != nil {
					t.Fatal(err)
				}
			}
			if row == "offline mismatch" {
				w.commit(mergeSHA, otherTree, baseSHA)
			}
			w.takes(discard{})
			if row == "person" {
				w.gh.set(pulls7, mergedPR("mayor"))
			}
			w.later(pollEvery)
			got := w.ticket(w.id)
			switch row {
			case "record arrives", "offline match":
				if got.Status != ticket.StatusDone || !got.HoldsMerge(&m) || w.paused() != nil || !strings.Contains(got.Comments[len(got.Comments)-1].Text, "as saasy was about to ask") {
					t.Fatalf("record %+v, pause %+v\n%s", got.Merge, w.paused(), w.logged.String())
				}
			case "offline missing":
				if got.Status != ticket.StatusInReview || w.paused() != nil || len(w.s.problemsNow()) != 1 {
					t.Fatalf("offline: %s, pause %+v\n%s", got.Status, w.paused(), w.logged.String())
				}
				if err := os.Rename(w.remote+".away", w.remote); err != nil {
					t.Fatal(err)
				}
				w.later(pollEvery)
				w.endedUnlike("no record")
			case "no record":
				w.endedUnlike("no record")
			case "offline mismatch":
				w.endedUnlike("its files")
				if w.paused() == nil {
					t.Fatal("no local pause")
				}
			case "person":
				if got.Status != ticket.StatusDone || got.Merge != nil || w.paused() != nil {
					t.Fatalf("person's merge: %+v", got)
				}
			}
		})
	}
}

func TestACloneCommitAfterTheWriteStopsBeforeTheLastAskOfMain(t *testing.T) {
	t.Parallel()
	w := newOriginMergeWorld(t)
	asked := 0
	w.s.mergeWrite = func(s *ticket.Service, ctx context.Context, id string, try ticket.MergeTry) (*ticket.Ticket, error) {
		tk, err := s.WriteMerge(ctx, id, try)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.session.FileRequest(ctx, id, "Rename it."); err != nil {
			t.Fatal(err)
		}
		asked = len(w.gh.Asked())
		return tk, nil
	}
	w.tick()
	got := w.ticket(w.id)
	if got.Merge == nil || *got.Merge != w.aboutToMerge() || got.MergeAsk.Waits != "" || len(w.said()) != 2 || asked == 0 || len(w.gh.Asked()) != asked || countLines(w.logged.String(), "not taken yet") != 1 {
		t.Fatalf("asks after the push %q, ticket says %q\n%s", w.gh.paths(asked), w.said(), w.logged.String())
	}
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

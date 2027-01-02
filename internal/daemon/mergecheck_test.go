package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// endedUnlike fails the test unless the ticket is done and its last comment
// says how the merge differs from the one on the ticket.
func (w *mergeWorld) endedUnlike(facts ...string) {
	w.t.Helper()
	w.endedUnlikeBy(saasysBot, facts...)
}

// endedUnlikeBy is endedUnlike of a merge that the host says by made.
func (w *mergeWorld) endedUnlikeBy(by string, facts ...string) {
	w.t.Helper()
	tk := w.ticket(w.id)
	last := tk.Comments[len(tk.Comments)-1].Text
	if tk.Status != ticket.StatusDone || !hasAll(last, append(facts, "merged as `"+mergeSHA+"` by `"+by+"`", "not what saasy was about to ask for", "`"+ticket.UnpauseCommand("p")+"` lifts the pause")...) {
		w.t.Fatalf("at %s, its last comment %q; want it with %q\n%s", tk.Status, last, facts, w.logged.String())
	}
}

// A merge of saasy's whose commit is not the squash it asked for pauses the
// project with the reason, and its ticket is done and says what did not match
// and how the pause is lifted.
func TestAMergeOfSaasysThatIsNotWhatItAskedForPausesTheProject(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		made  func(w *mergeWorld)
		asks  int
		facts []string
	}{
		{"another parent", func(w *mergeWorld) { w.commit(mergeSHA, headTree, otherSHA) }, 1, []string{"its parent is eeeeeeeeee", "main stood at 1111111111"}},
		{"two parents", func(w *mergeWorld) { w.commit(mergeSHA, headTree, baseSHA, headSHA) }, 1, []string{"2 parents"}},
		{"other files", func(w *mergeWorld) { w.commit(mergeSHA, otherTree, baseSHA) }, 1, []string{"its files are not those of aaaaaaaaaa"}},
		{"another parent and other files", func(w *mergeWorld) { w.commit(mergeSHA, otherTree, otherSHA) }, 1, []string{"its parent is eeeeeeeeee", "its files are not those of aaaaaaaaaa"}},
		{"no record of it on the ticket", func(w *mergeWorld) { w.takes(discard{}) }, 0, []string{"no record of a merge that saasy was about to ask for"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			c.made(w)
			w.later(pollEvery)
			w.endedUnlike(append(c.facts, "the project is paused for it")...)
			p := w.paused()
			if p == nil || p.By != config.ActorSaasy || !hasAll(p.Reason, append(c.facts, w.id)...) {
				t.Errorf("the project's pause: %+v; want it with %q", p, c.facts)
			}
			if len(w.merges()) != c.asks || logLine(w.logged.String(), "level=ERROR", saasysBot, "not what saasy was about to ask for", "the project is paused") == "" {
				t.Errorf("asked for %d merges, the log:\n%s", len(w.merges()), w.logged.String())
			}
		})
	}
}

// discard is an answer that goes nowhere.
type discard struct{}

func (discard) Header() http.Header         { return http.Header{} }
func (discard) Write(b []byte) (int, error) { return len(b), nil }
func (discard) WriteHeader(int)             {}

// A project that was paused in the meantime keeps its pause as it is, and the
// ticket says whose it is and why it was set.
func TestAPauseThatIsThereIsKeptAsItIsByAMergeThatDoesNotMatch(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.commit(mergeSHA, otherTree, baseSHA)
	w.merge = func(rw http.ResponseWriter) {
		if _, err := w.svc.Pause(context.Background(), "the vendor is down"); err != nil {
			t.Error(err)
		}
		w.takes(rw)
	}
	w.later(pollEvery)
	p := w.paused()
	if p == nil || p.Reason != "the vendor is down" {
		t.Fatalf("the project's pause is %+v", p)
	}
	w.endedUnlike("its files are not those of", "was paused already, by `"+p.By+"@"+p.Machine+"`", `"the vendor is down"`, "stays as it was")
}

// Where the pause cannot be written, the ticket stays as it is, and the next
// look pauses the project and ends the ticket.
func TestAPauseThatCannotBeWrittenLeavesTheTicketForTheNextLook(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes in a read-only directory")
	}
	w := newMergeWorld(t)
	w.commit(mergeSHA, otherTree, baseSHA)
	records := w.svc.Store.Dir
	mode := func(m os.FileMode) {
		if err := os.Chmod(records, m); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { mode(0o755) })
	w.merge = func(rw http.ResponseWriter) { mode(0o555); w.takes(rw) }
	w.later(pollEvery)
	if got := w.ticket(w.id).Status; got != ticket.StatusInReview || w.paused() != nil || countLines(w.logged.String(), "the project could not be paused for it", "permission denied") != 1 {
		t.Fatalf("at %s, the project's pause %+v\n%s", got, w.paused(), w.logged.String())
	}
	mode(0o755)
	w.later(pollEvery)
	w.endedUnlike("its files are not those of", "the project is paused for it")
	if w.paused() == nil || len(w.merges()) != 1 {
		t.Errorf("the project's pause %+v, asked for %d merges", w.paused(), len(w.merges()))
	}
}

// stopAt is a log that calls stop once it is given a line with msg.
type stopAt struct {
	slog.Handler
	msg  string
	stop func()
}

func (h stopAt) Handle(ctx context.Context, r slog.Record) error {
	if strings.Contains(r.Message, h.msg) {
		h.stop()
	}
	return h.Handler.Handle(ctx, r)
}

// A daemon that stops once the project is paused, and before the ticket is
// done, ends the ticket at its next start with the one pause as it was. The
// ticket names it as any pause that is there, and its reason says that it is
// for this merge.
func TestADaemonStoppedBetweenThePauseAndTheTicketsEndKeepsThePause(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.commit(mergeSHA, otherTree, baseSHA)
	ctx, stop := context.WithCancel(t.Context())
	log := w.s.log
	w.s.log = slog.New(stopAt{log.Handler(), "the project is paused", stop})
	w.clk.Advance(pollEvery)
	w.s.poll(ctx)
	paused := w.paused()
	if got := w.ticket(w.id).Status; got != ticket.StatusInReview || paused == nil {
		t.Fatalf("stopped after the pause: the ticket at %s, the pause %+v\n%s", got, paused, w.logged.String())
	}
	w.s.log = log
	w.anotherDaemon()
	w.later(pollEvery)
	w.endedUnlike("its files are not those of", "was paused already, by `"+config.ActorSaasy+"@"+paused.Machine+"`", `"`+paused.Reason+`"`, "stays as it was")
	if p := w.paused(); *p != *paused || !hasAll(p.Reason, w.id, "its files are not those of") || len(w.merges()) != 1 {
		t.Errorf("the pause %+v after %+v, asked for %d merges", p, paused, len(w.merges()))
	}
}

// While the host does not give what the check goes by, the ticket stays as it
// is, nothing is paused, and the log says it once; the next look that has it
// ends the ticket.
func TestAMergeThatCannotBeCheckedYetLeavesTheTicketForTheNextLook(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ hide, show func(w *mergeWorld) }{
		"the merged commit": {func(w *mergeWorld) { w.gh.set(commitsPath+mergeSHA, `{}`) }, func(w *mergeWorld) { w.commit(mergeSHA, headTree, baseSHA) }},
		"the head's commit": {func(w *mergeWorld) { w.gh.set(commitsPath+headSHA, `{}`) }, func(w *mergeWorld) { w.commit(headSHA, headTree, thirdSHA) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			c.hide(w)
			for range 3 {
				w.later(pollEvery)
			}
			if got := w.ticket(w.id).Status; got != ticket.StatusInReview || w.paused() != nil {
				t.Fatalf("at %s, the project's pause %+v", got, w.paused())
			}
			if n := countLines(w.logged.String(), "could not be told, so the ticket stays as it is"); n != 1 {
				t.Errorf("said %d times:\n%s", n, w.logged.String())
			}
			c.show(w)
			w.later(pollEvery)
			w.isMerged(1)
		})
	}
}

// A bot's merge on a ticket that holds none of saasy's is told apart by
// saasy's own login, and the ticket waits for that.
func TestABotsMergeThatTheTicketDoesNotHoldWaitsForSaasysOwnLogin(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.gh.set("/user", `{}`)
	w.takes(discard{})
	for range 3 {
		w.later(pollEvery)
	}
	if got := w.ticket(w.id).Status; got != ticket.StatusInReview || w.paused() != nil || countLines(w.logged.String(), "could not be told, so the ticket stays as it is") != 1 {
		t.Fatalf("at %s, the project's pause %+v\n%s", got, w.paused(), w.logged.String())
	}
	w.gh.set("/user", `{"login":"saasy-app"}`)
	w.later(pollEvery)
	w.endedUnlike("no record of a merge that saasy was about to ask for")
}

// A merge by anyone but saasy ends its ticket at any time as it does where no
// approver is named, whatever the commit is: nothing is checked, no commit is
// asked for, and nothing is paused.
func TestAMergeThatSaasyDidNotMakeIsNotChecked(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		by  string
		set func(w *mergeWorld)
	}{
		"a person's, of a pull request never said to be ready": {"mayor", func(w *mergeWorld) {
			w.hand(func(x *ticket.Ticket) { x.MergeReady, x.MergeAsk = nil, nil })
		}},
		"a person's, past the approval": {"mayor", func(*mergeWorld) {}},
		"a person's, after saasy asked for one in vain": {"mayor", func(w *mergeWorld) {
			w.merge = func(rw http.ResponseWriter) { rw.WriteHeader(http.StatusConflict) }
			w.later(pollEvery)
		}},
		"another App's":                                                     {"merger[bot]", func(*mergeWorld) {}},
		"one that the host names nobody for":                                {"", func(*mergeWorld) {}},
		"a person's, where no approver is named":                            {"mayor", func(w *mergeWorld) { w.charter.MergeQueue = charter.MergeQueue{} }},
		"saasy's own bot, where no approver is named and it asked for none": {saasysBot, func(w *mergeWorld) { w.charter.MergeQueue = charter.MergeQueue{} }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			w.commit(mergeSHA, otherTree, otherSHA)
			c.set(w)
			w.gh.set(pulls7, mergedPR(c.by))
			w.later(pollEvery)
			tk := w.ticket(w.id)
			if last := tk.Comments[len(tk.Comments)-1].Text; tk.Status != ticket.StatusDone || last != "merged as `"+mergeSHA+"` by `"+orUnknown(c.by)+"` at `2026-10-12T13:00:00Z`" {
				t.Errorf("at %s, saying %q\n%s", tk.Status, last, w.logged.String())
			}
			if asked := strings.Join(w.gh.paths(0), " "); w.paused() != nil || strings.Contains(asked, commitsPath) {
				t.Errorf("the project's pause %+v, the host asked %q", w.paused(), asked)
			}
		})
	}
}

// Where the ticket holds what saasy was about to merge, a merge by any bot, and
// one whose merger the host does not name, is checked, whatever the setup is
// by then, and saasy's own login is not asked for it.
func TestAMergeThatNoPersonMadeIsCheckedWhereTheTicketHoldsOne(t *testing.T) {
	t.Parallel()
	for setup, unset := range map[string]func(w *mergeWorld){
		"as it was":                         func(*mergeWorld) {},
		"no approver named":                 func(w *mergeWorld) { w.charter.MergeQueue = charter.MergeQueue{} },
		"token mode":                        func(w *mergeWorld) { w.writeHosts(tokenHost) },
		"the Architect's records not taken": func(w *mergeWorld) { w.architectsClone(true) },
	} {
		for _, by := range []string{saasysBot, "saasy-app-renamed[bot]", ""} {
			t.Run(setup+", by "+orUnknown(by), func(t *testing.T) {
				t.Parallel()
				w := newMergeWorld(t)
				w.commit(mergeSHA, otherTree, baseSHA)
				ctx, stop := context.WithCancel(t.Context())
				w.merge, w.after = func(rw http.ResponseWriter) { w.takes(rw); w.gh.set(pulls7, mergedPR(by)) }, stop
				w.clk.Advance(pollEvery)
				w.s.poll(ctx)
				unset(w)
				from := len(w.gh.Asked())
				w.later(pollEvery)
				w.endedUnlikeBy(orUnknown(by), "its files are not those of", "the project is paused for it")
				if p := w.paused(); p == nil || !hasAll(p.Reason, orUnknown(by), "not what saasy was about to ask for") || logLine(w.logged.String(), "level=ERROR", orUnknown(by), "not what saasy was about to ask for", "its files") == "" {
					t.Errorf("pause %+v, log %s", p, w.logged.String())
				}
				if asked := w.gh.paths(from); slices.Contains(asked, "/user") {
					t.Errorf("the host was asked %q", asked)
				}
			})
		}
	}
}

func TestDoneRequiresTheRecordThatWasChecked(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.gh.onAsk(func(key string) {
		if key == commitsPath+headSHA {
			w.hand(func(x *ticket.Ticket) { x.Merge.Base = otherSHA })
		}
	})
	w.later(pollEvery)
	tk := w.ticket(w.id)
	if tk.Status != ticket.StatusInReview || tk.Merge.Base != otherSHA || w.paused() != nil {
		t.Fatalf("changed during check: %+v\n%s", tk, w.logged.String())
	}
	w.gh.onAsk(nil)
	w.later(pollEvery)
	w.endedUnlike("its parent", "the project is paused")
}

// A folder in place of the lock makes a pause fail even as root.
func (w *mergeWorld) failPause() func() {
	path := w.svc.Store.Dir + ".lock"
	w.commit(mergeSHA, otherTree, baseSHA)
	w.gh.onAsk(func(key string) {
		if key == commitsPath+headSHA {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				w.t.Error(err)
			}
			if err := os.Mkdir(path, 0o755); err != nil {
				w.t.Error(err)
			}
		}
	})
	return func() {
		w.gh.onAsk(nil)
		if err := os.Remove(path); err != nil {
			w.t.Fatal(err)
		}
	}
}

func TestAFailedCheckStopsOtherApprovalsAndMergesUntilThePauseStands(t *testing.T) {
	t.Parallel()
	for _, approved := range []bool{false, true} {
		t.Run(map[bool]string{true: "merge", false: "ask"}[approved], func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			// Poll in ID order. Whichever ticket sorts first has already merged.
			id := w.inReview("also ready", pollRunB, pollPR8).ID
			w.edit(pollRunB, func(r *ticket.RunRecord) { gatePassed(r); r.BaseCommit = baseSHA })
			if _, err := w.svc.SayReadyToMerge(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			first, second, merged, open, url := w.id, id, pulls7, pulls8, pollPR8
			number := func(s string) string { return strings.Replace(s, `"number":7`, `"number":8`, 1) }
			if id < w.id {
				first, second, merged, open, url = id, w.id, pulls8, pulls7, pollPR
			}
			for _, key := range []string{first, second} {
				_, err := w.svc.Update(t.Context(), key, "prepare", func(x *ticket.Ticket) error {
					if key == first {
						m := w.aboutToMerge()
						m.Word = x.MergeReady.ID
						x.Merge = &m
					} else if approved {
						x.MergeAsk = &ticket.MergeAsk{ID: x.MergeReady.ID, Commit: headSHA, Login: "mayor", AskedAt: noon}
					} else {
						x.MergeAsk = nil
					}
					return nil
				})
				must(t, err)
			}
			for path, body := range map[string]string{merged: mergedPR(saasysBot), open: openPR(headSHA, "main", false)} {
				if path == pulls8 {
					body = number(body)
				}
				w.gh.set(path, body)
			}
			w.gh.set(open+"/reviews?per_page=100", "["+approval+"]")
			w.gh.set(open+"/comments?per_page=100", "[]")
			free := w.failPause()
			// All writes for the next ticket must be possible.
			w.s.log = slog.New(stopAt{w.s.log.Handler(), "could not be paused for it", free})
			for _, d := range []time.Duration{pollEvery, Tick} {
				delete(w.s.polls.polled, url)
				from := len(w.gh.Asked())
				w.later(d)
				asked := w.gh.paths(from)
				if !slices.Contains(asked, open) || slices.Contains(asked, open+"/merge") || slices.Contains(asked, open+"/requested_reviewers") {
					t.Fatalf("host asked %q\n%s", asked, w.logged.String())
				}
				if tk := w.ticket(second); tk.Merge != nil || tk.MergeAsk != nil && tk.MergeAsk.Waits != "" {
					t.Fatalf("second ticket changed: %+v", tk)
				}
			}
			if w.paused() == nil {
				t.Fatal("no retry of the pause")
			}
		})
	}
}

func TestTheMergeHoldStopsAfterHoursWork(t *testing.T) {
	w := newNightWorld(t)
	w.holdsBack(nightHold{func(w *nightWorld) {
		w.s.polls.mergeHolds = map[string]*mergeHold{"ex-1000001": {reason: "the merge differs"}}
	}, holdMergeCheck, 0})
	clear(w.s.polls.mergeHolds)
	w.starts()
}

func TestALocalMergeRecordCannotSettleAFailedRecordsRead(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.s.mergeWrite = func(s *ticket.Service, ctx context.Context, id string, try ticket.MergeTry) (*ticket.Ticket, error) {
		tk, err := s.WriteMerge(ctx, id, try)
		if err != nil {
			t.Fatal(err)
		}
		path := w.svc.Store.Conflicts()
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		must(t, os.WriteFile(path, nil, 0o644))
		return tk, nil
	}
	w.later(pollEvery)
	if len(w.merges()) != 0 || w.ticket(w.id).Merge == nil || !strings.Contains(w.logged.String(), "not a directory") {
		t.Fatalf("an unreadable conflict path: %s", w.logged.String())
	}
}

func TestAFailedPauseIsRetriedEachTickAndReportedAsAProjectProblem(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	free := w.failPause()
	w.later(pollEvery)
	since := w.clk.Now()
	asked := len(w.gh.Asked())
	w.later(Tick)
	w.s.sayView()
	h, err := ReadHolds(w.p, "p")
	if err != nil || len(h.Problems) != 1 {
		t.Fatalf("holds %+v, %v\n%s", h, err, w.logged.String())
	}
	p := h.Problems[0]
	if !p.Since.Equal(since) || !p.Found.Equal(w.clk.Now()) || countLines(w.logged.String(), p.Said) != 1 {
		t.Errorf("problem %+v\n%s", p, w.logged.String())
	}
	var terminal, session strings.Builder
	printPassedOver(&terminal, cli.Palette{}, ServeStatus{Problems: h.Problems, HoldsInForce: true})
	st := holdsOfNote(&StatusNote{Work: w.s.workNow(t.Context())})
	printPassedOver(&session, cli.Palette{}, st)
	if !hasAll(terminal.String(), "merge_check", w.id, "its files", "last found") || !hasAll(session.String(), "merge_check", p.Said) || strings.Contains(session.String(), w.id) || strings.Contains(session.String(), "its files") {
		t.Errorf("terminal %q, session %q", terminal.String(), session.String())
	}
	free()
	w.later(Tick)
	if len(w.gh.Asked()) != asked || w.paused() == nil || len(w.s.problemsNow()) != 0 {
		t.Fatalf("the next tick: asks %q, pause %+v\n%s", w.gh.paths(asked), w.paused(), w.logged.String())
	}
}

func TestAStalledPollLeavesTimeToRetryAFailedPause(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	free := w.failPause()
	w.later(pollEvery)
	free()
	if w.paused() != nil || len(w.s.problemsNow()) != 1 {
		t.Fatal(w.logged.String())
	}
	stalled := false
	w.s.charterOf = func(ctx context.Context) (*charter.Charter, error) {
		<-ctx.Done()
		stalled = true
		return nil, ctx.Err()
	}
	w.clk.Advance(pollEvery)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	w.s.poll(ctx)
	if !stalled || w.paused() == nil || len(w.s.problemsNow()) != 0 {
		t.Fatalf("the stall prevented a retry: %s", w.logged.String())
	}
}

func TestTheMergeHoldEndsAtAPauseAGoodCheckOrAnUnwatchedTicketAndReturnsOnRestart(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"person paused", "good check", "moved", "restart"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			free := w.failPause()
			w.later(pollEvery)
			free()
			if len(w.s.problemsNow()) != 1 || w.paused() != nil {
				t.Fatal(w.logged.String())
			}
			switch end {
			case "person paused":
				if _, err := w.svc.Pause(t.Context(), "look first"); err != nil {
					t.Fatal(err)
				}
				w.later(Tick)
				if p := w.paused(); p == nil || p.Reason != "look first" {
					t.Fatal(p)
				}
			case "good check":
				w.commit(mergeSHA, headTree, baseSHA)
				w.later(pollEvery)
				w.isMerged(1)
			case "moved":
				w.hand(func(x *ticket.Ticket) { x.Status, x.HoldsLane = ticket.StatusFailed, false })
				w.later(Tick)
				if w.paused() != nil {
					t.Fatal(w.paused())
				}
			case "restart":
				w.anotherDaemon()
				if len(w.s.problemsNow()) != 0 {
					t.Fatal("the hold survived a restart")
				}
				again := w.failPause()
				w.later(Tick)
				again()
				if len(w.s.problemsNow()) != 1 {
					t.Fatal("the check did not hold the new daemon")
				}
				w.later(Tick)
			}
			if len(w.s.problemsNow()) != 0 {
				t.Fatal(w.s.problemsNow())
			}
		})
	}
}

package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// endedUnlike fails the test unless the ticket is done and its last comment
// says that saasy's merge is not what it asked for, with facts.
func (w *mergeWorld) endedUnlike(facts ...string) {
	w.t.Helper()
	w.endedUnlikeBy(saasysBot, facts...)
}

// endedUnlikeBy is endedUnlike of a merge that the host says by made.
func (w *mergeWorld) endedUnlikeBy(by string, facts ...string) {
	w.t.Helper()
	tk := w.ticket(w.id)
	last := tk.Comments[len(tk.Comments)-1].Text
	if tk.Status != ticket.StatusDone || !hasAll(last, append(facts, "merged as `"+mergeSHA+"` by `"+by+"`", "not what saasy asked for", "`"+ticket.UnpauseCommand("p")+"` lifts the pause")...) {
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
		{"no record of it on the ticket", func(w *mergeWorld) { w.takes(discard{}) }, 0, []string{"no record of a merge that saasy asked for"}},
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
			if len(w.merges()) != c.asks || logLine(w.logged.String(), "level=ERROR", "not what it asked for", "the project is paused") == "" {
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
	w.endedUnlike("no record of a merge that saasy asked for")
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
				if asked := w.gh.paths(from); slices.Contains(asked, "/user") {
					t.Errorf("the host was asked %q", asked)
				}
			})
		}
	}
}

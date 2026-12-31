package daemon

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What becomes of a start that was refused before its claim, or could not be
// made: its wait, what ends the wait, and what its ticket, serve status, and the
// status note say of it.

// waiting are the keys of the starts of which a refusal is kept, in their order.
func (s *server) waiting() []string {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	return slices.Sorted(maps.Keys(s.backoffs))
}

// refusedBefore has the start by key wait as after a refusal that no ticket was
// told of, made with the ticket at version.
func (s *server) refusedBefore(key string, version int) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	if s.backoffs == nil {
		s.backoffs = map[string]refusedStart{}
	}
	s.backoffs[key] = refusedStart{inARow: 1, until: s.now().Add(backoffMost), version: version}
}

// playedEnd is how a run that the tests' program plays ends: after its claim
// where claims is set and the line says, once the file until is there, by signal
// or with its exit code, and with its error, where it has a message.
type playedEnd struct {
	claims              bool
	says, until, signal string
	exit                int
	code                cli.ErrorCode
	message, hint       string
}

// playing makes the daemon's program one that ends each run as ends last said for
// its ticket, and refuses that of any other for what ends by itself. starts is as
// refusing's.
func (w *waitWorld) playing() (starts func(id string) int, ends func(id string, e playedEnd)) {
	w.t.Helper()
	dir := w.t.TempDir()
	starts = w.recording(fmt.Sprintf("[ -f '%[1]s/'\"$2\" ] || exit %[2]d\n. '%[1]s/'\"$2\"", dir, run.BusyExit))
	return starts, func(id string, e playedEnd) {
		w.t.Helper()
		says, text := filepath.Join(dir, "says-"+id), ""
		if e.claims {
			text = "echo 'run " + pollRunA + "'\n"
		}
		if e.says != "" {
			text += "echo '" + e.says + "' >&2\n"
		}
		if e.until != "" {
			text += fmt.Sprintf("n=0\nwhile [ ! -e '%s' ] && [ $n -lt 1000 ]; do n=$((n+1)); sleep 0.02; done\n", e.until)
		}
		if e.signal != "" {
			text += "kill -" + e.signal + " $$\n"
		}
		if e.message != "" {
			must(w.t, os.WriteFile(says, cli.ErrorValues{Code: e.code, Message: e.message, Hint: e.hint}.Line(), 0o600))
			text += "cat '" + says + "' >&2\n"
		}
		must(w.t, os.WriteFile(filepath.Join(dir, id), fmt.Appendf(nil, "%sexit %d\n", text, e.exit), 0o600))
	}
}

// inATerminal is what serve status shows in a terminal of what the daemon says.
func (w *waitWorld) inATerminal() string {
	w.t.Helper()
	var out bytes.Buffer
	lease := LeaseStatus{Held: true, Holder: &LeaseBlob{Machine: "host-a", PID: os.Getpid()}}
	printDaemonSays(&out, cli.Palette{}, serveStatus(lease, w.s.o.Paths, "p", "host-a", w.clk.Now()))
	return out.String()
}

// viewed has the daemon keep what serve status shows from now on.
func (w *waitWorld) viewed() { must(w.t, os.MkdirAll(filepath.Dir(w.s.o.Paths.Holds("p")), 0o755)) }

// again lets the longest wait pass and has one tick start what waited, and, where
// that waits again, a second say why.
func (w *waitWorld) again(starts func(id string) int, id string) {
	w.t.Helper()
	w.clk.Advance(backoffMost)
	before := starts(id)
	w.tick()
	if n := starts(id); n != before+1 {
		w.t.Fatalf("started %d times once its wait was over, want once\n%s", n-before, w.logged.String())
	}
	if w.s.backedOff(id) || w.s.backedOff(keyOf(id, true)) {
		w.tick()
	}
}

// notStarted makes a ticket of e's whose child cannot be started: its account's
// secret is more than the child's pipe takes.
func (w *waitWorld) notStarted() *ticket.Ticket {
	w.t.Helper()
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountAPIKey, Secret: "PLAN_KEY"}, "large": {Kind: config.AccountAPIKey, Secret: "LARGE_KEY"}}}
	must(w.t, config.Save(w.s.o.Paths, cfg))
	w.s.o.Secrets.Accounts["LARGE_KEY"] = runner.Secret(strings.Repeat("k", run.MaxSecretsPipe))
	b := w.ch.Builders["e"]
	b.Account = "large"
	w.ch.Builders["e"] = b
	return w.file("e", "its child is not started", false)
}

// A start refused before its claim, or not made at all, waits a minute, and twice
// as long at each refusal in a row, to 15 minutes at most, whatever its ticket
// holds, while another ticket starts at every tick.
func TestARefusedStartWaitsLongerEachTimeWhileAnotherStarts(t *testing.T) {
	for name, ready := range map[string]func(w *waitWorld) *ticket.Ticket{
		"a ticket that holds a lane": func(w *waitWorld) *ticket.Ticket {
			tk := w.file("b", "holds a lane", false)
			holdsLane(t, w.svc, tk.ID)
			return tk
		},
		"a ticket that holds none":       func(w *waitWorld) *ticket.Ticket { return w.file("e", "holds none", false) },
		"a shadow":                       startForms()["a shadow"].ready,
		"a child that cannot be started": (*waitWorld).notStarted,
		"a shadow that cannot be started": func(w *waitWorld) *ticket.Ticket {
			_ = w.notStarted()
			w.shadowsNotStarted()
			return startForms()["a shadow"].ready(w)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWaitWorld(t)
			starts, ends := w.playing()
			tk, other := ready(w), w.file("f", "another's", false)
			ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
			tries := func() int {
				return starts(tk.ID) + countLines(w.logged.String(), "the run could not be started", "ticket="+tk.ID)
			}
			w.tick()
			for i, wait := range []time.Duration{1, 2, 4, 8, 15, 15} {
				before := starts(other.ID)
				w.clk.Advance(wait*time.Minute - time.Second)
				w.tick()
				early := tries()
				w.clk.Advance(time.Second)
				w.tick()
				if n := tries(); early != i+1 || n != i+2 || starts(other.ID) != before+2 {
					t.Fatalf("after %d refusals: tried %d times before %d minutes were over and %d after, the other started %d times\n%s", i+1, early, wait, n, starts(other.ID)-before, w.logged.String())
				}
			}
			if never := strings.Contains(name, "cannot be started"); never != (starts(tk.ID) == 0) {
				t.Errorf("its child was started %d times\n%s", starts(tk.ID), w.logged.String())
			}
		})
	}
}

// shadowsNotStarted puts c on the account whose secret no child's pipe takes.
func (w *waitWorld) shadowsNotStarted() {
	b := w.ch.Builders["c"]
	b.Account = "large"
	w.ch.Builders["c"] = b
}

// The wait of a start and its count end with a change of its ticket, at the next
// tick, and what it said is said again; the daemon's own comment ends neither.
func TestAChangeOfItsTicketEndsAStartsWaitAndTheDaemonsOwnCommentDoesNot(t *testing.T) {
	for name, form := range startForms() {
		if name == "a gate-again" {
			continue // settled at once
		}
		w := newWaitWorld(t)
		starts, ends := w.playing()
		tk := form.ready(w)
		ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
		version := w.read(tk.ID).Version // before the first tick, which may comment already
		w.tick()
		_ = starts(tk.ID)
		w.tick()
		w.tick()
		if n := starts(tk.ID); n != 1 || len(w.told(tk.ID)) != 1 || w.read(tk.ID).Version != version+1 {
			t.Fatalf("%s, over the daemon's own comment: started %d times, told %q, the version %d, was %d\n%s", name, n, w.told(tk.ID), w.read(tk.ID).Version, version, w.logged.String())
		}
		w.again(starts, tk.ID) // refused twice in a row

		_, err := w.svc.Comment(t.Context(), tk.ID, "mended")
		must(t, err)
		before := starts(tk.ID)
		w.tick()
		if n := starts(tk.ID); n != before+1 {
			t.Errorf("%s, the tick after its ticket's change: started %d times, want once\n%s", name, n-before, w.logged.String())
		}
		w.clk.Advance(time.Minute - time.Second)
		w.tick()
		early := starts(tk.ID)
		w.clk.Advance(time.Second)
		w.tick()
		if n := starts(tk.ID); early != before+1 || n != before+2 {
			t.Errorf("%s, refused after its ticket's change: started %d times before a minute was over and %d after\n%s", name, early-before, n-before, w.logged.String())
		}
		if told := w.told(tk.ID); len(told) != 2 || told[0] != told[1] {
			t.Errorf("%s, refused as before after its ticket's change: told %q", name, told)
		}
	}
}

// A change of the ticket is found whatever comments of the daemon's came before
// and after it, and a comment of the daemon's hides none that it did not make: not
// where it may not have landed itself, and not where the version went back.
func TestTheDaemonsCommentsHideNoChangeOfATicket(t *testing.T) {
	was := sayOnTicket
	t.Cleanup(func() { sayOnTicket = was })
	for name, row := range map[string]struct {
		comments []int // the versions that the daemon's comments moved it from
		landing  error
		now      int
		waits    bool
	}{
		"nothing changed":                              {nil, nil, 5, true},
		"the daemon's comment":                         {[]int{5}, nil, 6, true},
		"two of them":                                  {[]int{5, 6}, nil, 7, true},
		"another's change":                             {nil, nil, 6, false},
		"another's after the daemon's":                 {[]int{5}, nil, 7, false},
		"another's before the daemon's":                {[]int{6}, nil, 7, false},
		"another's between two of the daemon's":        {[]int{5, 7}, nil, 8, false},
		"the daemon's before the start":                {[]int{4}, nil, 6, false},
		"the daemon's on both sides of it":             {[]int{4, 5}, nil, 6, true},
		"another's where the daemon's may have landed": {[]int{5}, &ticket.CommentUnknownError{Why: "no answer"}, 6, false},
		"the daemon's that could not undo itself":      {[]int{5}, &ticket.CommentKeptError{Why: "the undo failed"}, 6, true},
		"a version that went back":                     {[]int{4, 5}, nil, 4, false},
	} {
		w := newWaitWorld(t)
		w.s.refusedBefore("ex-1111111", 5)
		sayOnTicket = func(*ticket.Service, context.Context, string, int, string) (*ticket.Ticket, error) {
			return nil, row.landing
		}
		for _, from := range row.comments {
			if said, _ := w.s.sayAtOrigin(t.Context(), "ex-1111111", from, "why it waits"); !said {
				t.Errorf("%s: the comment does not count as said", name)
			}
		}
		w.s.endChanged([]*ticket.Entry{{Ticket: &ticket.Ticket{ID: "ex-1111111", Version: row.now}}})
		if w.s.backedOff("ex-1111111") != row.waits {
			t.Errorf("%s: the start waits %v, want %v", name, !row.waits, row.waits)
		}
	}
}

// A ticket is told once why its start waits, however often it is refused for that
// reason and whatever words the refusals have; again where another code takes its
// place, and where the first comes back after that. All refusals with no code are
// one reason.
func TestATicketIsToldOncePerReasonOfItsRefusedStart(t *testing.T) {
	for name, form := range startForms() {
		if name == "a gate-again" {
			continue // settled at once
		}
		w := newWaitWorld(t)
		starts, ends := w.playing()
		tk := form.ready(w)
		tries := 0
		refused := func(code cli.ErrorCode, want int) {
			t.Helper()
			tries++
			ends(tk.ID, playedEnd{exit: 1, code: code, message: fmt.Sprintf("the words of try %d", tries)})
			w.again(starts, tk.ID)
			told := w.told(tk.ID)
			if len(told) != want {
				t.Fatalf("%s, try %d, refused with the code %q: told %d times, want %d: %q", name, tries, code, len(told), want, told)
			}
		}
		refused("", 1)
		refused("", 1)
		refused("a-code-that-no-list-has", 1)
		refused(run.CodeRunLocksUnlistable, 2)
		refused(run.CodeRunLocksUnlistable, 2)
		refused(run.CodeRunLocksUnlistable, 2)
		refused(run.CodePauseUnreadable, 3)
		refused("", 4)
		for i, try := range []string{"the words of try 1", "the words of try 4", "the words of try 7", "the words of try 8"} {
			what := "host-a did not start this ticket's run: Builder " + form.builder + ": its run was refused before its claim: "
			if form.builder == "c" {
				what = "host-a did not start this ticket's shadow: Builder c: its shadow was refused before it started: "
			}
			if said := w.told(tk.ID)[i]; !strings.HasPrefix(said, what+try+"; it is tried again by itself") {
				t.Errorf("%s, comment %d: %q", name, i+1, said)
			}
		}
	}
}

// A child that could not be started is said on its ticket as a refusal is, with
// what stopped it.
func TestATicketIsToldWhyItsChildCouldNotBeStarted(t *testing.T) {
	for says, ready := range map[string]func(w *waitWorld) *ticket.Ticket{
		"host-a did not start this ticket's run: Builder e: its run could not be started: ": (*waitWorld).notStarted,
		"host-a did not start this ticket's shadow: Builder c: its shadow could not be started: ": func(w *waitWorld) *ticket.Ticket {
			_ = w.notStarted()
			w.shadowsNotStarted()
			return startForms()["a shadow"].ready(w)
		},
	} {
		w := newWaitWorld(t)
		w.playing()
		tk := ready(w)
		for range 4 {
			w.tick()
			w.clk.Advance(backoffMost)
		}
		if told := w.told(tk.ID); len(told) != 1 || !strings.HasPrefix(told[0], says+"the run's secrets are ") || !strings.Contains(told[0], "over the 65536 it takes, so no run is started; it is tried again by itself") {
			t.Errorf("want %q, told %q\n%s", says, told, w.logged.String())
		}
	}
}

// A ticket whose real run and whose shadow are both refused has a wait for each,
// that goes by its own refusals, and is told of each once.
func TestARealRunAndItsShadowEachWaitAndAreEachTold(t *testing.T) {
	w := newWaitWorld(t)
	starts, ends := w.playing()
	tk, real := w.markedFor("both", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbc07")
	real.Failure = &ticket.RunFailure{Stage: run.StageGate, Reason: "it broke"}
	w.step(tk.ID, real, ticket.StatusClaimed, ticket.StatusFailed)
	_, err := w.svc.Update(t.Context(), tk.ID, "", func(x *ticket.Ticket) error { x.Status = ticket.StatusReady; return nil })
	must(t, err)
	ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
	tried := func(when string, runs, shadows int) {
		t.Helper()
		w.tick()
		_ = starts(tk.ID)
		if r, s := countLines(w.logged.String(), `msg="run started"`, tk.ID), countLines(w.logged.String(), `msg="shadow started"`, tk.ID); r != runs || s != shadows {
			t.Fatalf("%s: the run started %d times, want %d, and the shadow %d, want %d\n%s", when, r, runs, s, shadows, w.logged.String())
		}
	}
	must(t, run.SetPause(w.s.o.Paths, "p", run.Pause{Builder: "c", By: "mayor", At: w.clk.Now()}))
	tried("the shadow's Builder paused", 1, 0)
	_, err = run.ClearPause(w.s.o.Paths, "p", "c")
	must(t, err)
	w.clk.Advance(30 * time.Second)
	tried("half a minute on", 1, 1)
	w.clk.Advance(30 * time.Second)
	tried("the run's wait over", 2, 1)
	w.clk.Advance(30 * time.Second)
	tried("the shadow's over too", 2, 2)
	told := w.told(tk.ID)
	slices.Sort(told)
	if len(told) != 2 || !strings.HasPrefix(told[0], "host-a did not start this ticket's run: Builder b: ") || !strings.HasPrefix(told[1], "host-a did not start this ticket's shadow: Builder c: ") {
		t.Errorf("told %q, want once of each", told)
	}
}

// A start that is refused while a tick goes on, after the tick listed what is
// asked for and left that start out since it went, waits as any other and is told
// once.
func TestAStartRefusedDuringATickWaitsAsAnyOther(t *testing.T) {
	for name, row := range map[string]struct {
		end  playedEnd
		told int
	}{
		"a shadow":     {playedEnd{exit: 1, message: "the rules do not read"}, 1},
		"a gate-again": {playedEnd{exit: run.BusyExit, code: run.CodeRunLockUnusable, message: "its lock is out of reach"}, 0},
	} {
		w := newWaitWorld(t)
		starts, ends := w.playing()
		tk := startForms()[name].ready(w)
		row.end.until = filepath.Join(t.TempDir(), "ends")
		ends(tk.ID, row.end)
		w.tick()
		candidates, owed, err := w.s.candidates()
		must(t, err)
		shadows := w.s.shadowsOwed()
		must(t, os.WriteFile(row.end.until, nil, 0o600))
		_ = starts(tk.ID)
		w.s.keepAsked(candidates, owed, shadows, nil)
		w.tick()
		w.tick()
		if n, told := starts(tk.ID), w.told(tk.ID); n != 1 || len(told) != row.told || len(w.s.waiting()) != 1 {
			t.Errorf("%s: started %d times, want once, told %q, waiting %q\n%s", name, n, told, w.s.waiting(), w.logged.String())
		}
	}
}

// A shadow's wait goes on over a tick that could not list the shadows, with what
// was said of it, and over one in which another process holds the shadow's lock.
func TestAShadowsWaitOutlastsATickThatDoesNotSeeIt(t *testing.T) {
	for name, unseen := range map[string]func(w *waitWorld, id string){
		"the list does not read": func(w *waitWorld, id string) {
			candidates, owed, err := w.s.candidates()
			must(t, err)
			ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
			must(t, err)
			must(t, ix.Close())
			path, reads := w.s.ticketLock(id, true), w.svc.Index
			w.s.unreadLocks = map[string]string{path: "said"}
			w.s.standing[keyOf(id, true)] = &standing{ticket: id, start: startShadow, reason: reason{kind: waitUnregistered}, said: true}
			w.svc.Index = ix
			for range 2 {
				w.s.keepAsked(candidates, owed, w.s.shadowsOwed(), nil)
			}
			w.svc.Index = reads
			if w.s.unreadLocks[path] == "" || w.s.standing[keyOf(id, true)] == nil || countLines(w.logged.String(), "level=WARN", "which tickets are owed a shadow could not be read") != 1 {
				t.Errorf("what was said: %q\n%s", w.s.unreadLocks, w.logged.String())
			}
		},
		"another process holds its lock": func(w *waitWorld, id string) {
			lock := takeLockAt(t, w.s.o.Paths.TicketShadowLock("p", id), "")
			w.tick()
			must(t, lock.Close())
		},
	} {
		w := newWaitWorld(t)
		starts, ends := w.playing()
		tk := startForms()["a shadow"].ready(w)
		ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
		w.again(starts, tk.ID)
		unseen(w, tk.ID)
		w.tick()
		w.tick()
		if n, told := starts(tk.ID), w.told(tk.ID); n != 1 || len(told) != 1 {
			t.Errorf("%s: started %d times, want once, told %q\n%s", name, n, told, w.logged.String())
		}
	}
}

// A ticket is told the whole of a run's error, each problem of it and then how to
// mend it, on one line; and, of a run that gave none, how it ended before what it
// said last.
func TestATicketIsToldTheWholeReason(t *testing.T) {
	for name, row := range map[string]struct {
		end  playedEnd
		says string
	}{
		"two problems of preflight": {
			playedEnd{exit: 1, message: "the ticket does not pass preflight (2 problem(s)):\n  its Goal is empty.\n  its Inputs name no file"},
			"the ticket does not pass preflight (2 problem(s)): its Goal is empty; its Inputs name no file"},
		"an error with a hint": {
			playedEnd{exit: 1, says: "a line of progress", message: "the rules are not known here.", hint: "sync the studio"},
			"the rules are not known here; sync the studio"},
		"a signal after a line of progress": {
			playedEnd{says: "prefetching dependencies", signal: "TERM"},
			"it was ended by a signal, terminated, and said last: prefetching dependencies"},
		"an exit after a line of progress": {
			playedEnd{says: "prefetching dependencies", exit: 3},
			"it ended with exit status 3, and said last: prefetching dependencies"},
		"an exit with nothing said": {playedEnd{exit: 3}, "it ended with exit status 3, and said nothing"},
	} {
		w := newWaitWorld(t)
		starts, ends := w.playing()
		tk := w.file("e", "refused", false)
		ends(tk.ID, row.end)
		w.again(starts, tk.ID)
		if told := w.told(tk.ID); len(told) != 1 || !strings.Contains(told[0], ": its run was refused before its claim: "+row.says+"; it is tried again by itself") {
			t.Errorf("%s: told %q", name, told)
		}
	}
}

// The same refusal is told again once a start got past it, by its claim, though
// the daemon looks at the claim only while the run goes or after its end.
func TestARefusalIsToldAgainOnceAStartGotPastIt(t *testing.T) {
	w := newWaitWorld(t)
	starts, ends := w.playing()
	tk := w.file("e", "refused, claimed, refused", false)
	refused := playedEnd{exit: 1, code: run.CodeRunLocksUnlistable, message: "the rules are not known here"}
	ends(tk.ID, refused)
	w.again(starts, tk.ID)
	ends(tk.ID, playedEnd{claims: true, exit: 1, message: "it broke"})
	w.again(starts, tk.ID)
	ends(tk.ID, refused)
	w.again(starts, tk.ID)
	if told := w.told(tk.ID); len(told) != 2 || told[0] != told[1] {
		t.Errorf("the refusal that came back: told %q\n%s", told, w.logged.String())
	}
}

// The comment that the daemon writes once it judged a run ends no wait of its
// ticket's shadow either.
func TestTheCommentAfterAJudgedRunEndsNoWait(t *testing.T) {
	w := newWaitWorld(t)
	starts, ends := w.playing()
	tk := w.file("b", "failed, its shadow refused", false)
	w.mark(tk.ID, "c")
	failAt(t, w.s.o.Paths, w.svc, tk, owedRun, run.StagePR, true, func(r *ticket.RunRecord) {
		r.Machine, r.Level, r.BaseCommit = "host-b", 3, strings.Repeat("a", 40)
	})
	rec, err := run.Kept(w.s.o.Paths, owedRun)
	must(t, err)
	ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
	w.again(starts, tk.ID)
	before := w.read(tk.ID).Version
	w.s.retry(tk.ID, "b", owedRun, rec)
	w.tick()
	w.tick()
	if now := w.read(tk.ID).Version; now != before+1 || starts(tk.ID) != 1 || !w.s.backedOff(keyOf(tk.ID, true)) {
		t.Errorf("the ticket's version %d, was %d; its shadow started %d times, want once\n%s", now, before, starts(tk.ID), w.logged.String())
	}
}

// Why a shadow was refused is not said on its ticket while the real run is
// another machine's and goes, since the comment would meet that run's own moves;
// it is said once that run has ended.
func TestARefusedShadowsCommentWaitsForAnotherMachinesRun(t *testing.T) {
	w := newWaitWorld(t)
	starts, ends := w.playing()
	tk, real := w.markedFor("shadowed", "host-b", "77777777-8888-4999-8aaa-bbbbbbbbbc06")
	ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
	w.again(starts, tk.ID)
	w.again(starts, tk.ID)
	if told := w.told(tk.ID); len(told) != 0 {
		t.Errorf("while the other machine's run goes: told %q", told)
	}
	w.step(tk.ID, real, ticket.StatusClaimed, ticket.StatusInReview)
	w.again(starts, tk.ID)
	if told := w.told(tk.ID); len(told) != 1 {
		t.Errorf("once it has ended: told %q\n%s", told, w.logged.String())
	}
}

// A refusal for what ends by itself, and one for a lock or a place out of reach,
// is said on no ticket, and lets go of nothing that was said of a refusal before.
func TestARefusalForWhatEndsByItselfIsSaidOnNoTicket(t *testing.T) {
	for _, code := range []cli.ErrorCode{"", run.CodeBuilderPaused, run.CodeRunLockUnusable, lanes.CodeRunPlaceUnusable} {
		w := newWaitWorld(t)
		starts, ends := w.playing()
		tk := w.file("e", "refused", false)
		busy := playedEnd{exit: run.BusyExit, code: code, message: "busy"}
		ends(tk.ID, busy)
		for range 3 {
			w.again(starts, tk.ID)
		}
		if told := w.told(tk.ID); len(told) != 0 {
			t.Errorf("exit %d with the code %q: told %q", run.BusyExit, code, told)
		}
		for _, end := range []playedEnd{{exit: 1, message: "the rules do not read"}, busy, {exit: 1, message: "the rules do not read"}} {
			ends(tk.ID, end)
			w.again(starts, tk.ID)
		}
		if told := w.told(tk.ID); len(told) != 1 {
			t.Errorf("one with the code %q between two refusals for one reason: told %q", code, told)
		}
	}
}

// A daemon that starts again says a refusal once more.
func TestADaemonStartedAgainTellsARefusalOnceMore(t *testing.T) {
	w := newWaitWorld(t)
	starts, ends := w.playing()
	tk := w.file("e", "refused", false)
	ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
	w.again(starts, tk.ID)
	next, _, _ := daemonOver(t, w.s.o.Paths, w.svc)
	next.o, next.log, next.cap, next.program = w.s.o, w.s.log, w.s.cap, w.s.program
	next.lastCharter, next.charterCommit = w.s.lastCharter, w.s.charterCommit
	w.s = next
	w.again(starts, tk.ID)
	w.again(starts, tk.ID)
	if told := w.told(tk.ID); len(told) != 2 {
		t.Errorf("told %q, want once by each daemon\n%s", told, w.logged.String())
	}
}

// A comment has the run's own words on one line, with a secret taken out before
// the cut could part it, and with no folder of this machine.
func TestARefusalsCommentHasNoSecretAndNoFolderOfThisMachine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	long := strings.Repeat("s3cr3t-", 40)
	for name, row := range map[string]struct {
		message func(w *waitWorld) string
		says    string
		never   []string
	}{
		"a secret that the cut would part": {func(*waitWorld) string { return strings.Repeat("word ", (againReasonMax-50)/5) + long }, "word word", []string{"s3cr3t"}},
		"a path in the config's root":      {func(w *waitWorld) string { return "cannot read " + w.s.o.Paths.Project("p") + "/made-up.toml: no" }, "cannot read <root>/projects/p/made-up.toml: no;", nil},
		"a path in the home folder":        {func(*waitWorld) string { return "cannot read " + home + "/made-up/notes.txt" }, "cannot read ~/made-up/notes.txt;", nil},
		"a path of any other folder":       {func(*waitWorld) string { return "cannot run '/usr/made-up/bin/tool': no such file" }, "cannot run '…/tool': no such file;", []string{"/usr"}},
		"the path of a host's request":     {func(*waitWorld) string { return "GET /repos/o/x answered 404" }, "GET …/x answered 404;", []string{"/repos"}},
		"folders with a space, in quotes": {func(*waitWorld) string {
			return `cannot move "/Made Up/a \"folder\" here/notes.txt" to '/Made Up/a folder/two notes' or ` + "`/Made Up/a folder/more`: no"
		}, `cannot move "…/notes.txt" to '…/two notes' or ` + "`…/more`: no;", []string{"Made", "folder"}},
		"the address of a file": {func(w *waitWorld) string {
			return "fetching file:///made-up/of.git, then file://" + w.s.o.Paths.Root + "/x.git"
		}, "fetching …/of.git, then <root>/x.git;", []string{"file:", "made-up"}},
		"a login in an address": {func(*waitWorld) string {
			return "fetching https://someone:made-up@example.invalid/o/x.git: git fetch https://someone:made-up@example.invalid/o/x.git: no"
		}, "fetching https://example.invalid/o/x.git: git fetch https://example.invalid/o/x.git: no;", []string{"someone", "made-up"}},
		"a login whose password is a secret": {func(*waitWorld) string { return "fetching https://someone:" + long + "@example.invalid/o/x.git: no" }, "fetching https://example.invalid/o/x.git: no;", []string{"s3cr3t", "someone"}},
		"an address with no login of a person": {func(*waitWorld) string {
			return "fetching git@example.invalid:o/x.git, not ssh://git@example.invalid/o/x.git"
		}, "fetching git@example.invalid:o/x.git, not ssh://git@example.invalid/o/x.git;", nil},
		"characters that do not print": {func(*waitWorld) string {
			return "one" + string(rune(0x2028)) + "two" + string(rune(0x1b)) + "[31mthree"
		}, "one two [31mthree;", []string{string(rune(0x2028)), string(rune(0x1b))}},
	} {
		w := newWaitWorld(t)
		w.s.o.Secrets.Accounts["ANOTHER_KEY"] = runner.Secret(long)
		starts, ends := w.playing()
		tk := w.file("e", "refused", false)
		ends(tk.ID, playedEnd{exit: 1, message: row.message(w)})
		w.again(starts, tk.ID)
		told := w.told(tk.ID)
		if len(told) != 1 || !strings.Contains(told[0], row.says) || strings.Contains(told[0], "\n") {
			t.Errorf("%s: told %q", name, told)
			continue
		}
		for _, never := range append(row.never, w.s.o.Paths.Root, home) {
			if strings.Contains(told[0], never) {
				t.Errorf("%s: the comment holds %q: %q", name, never, told[0])
			}
		}
	}
}

// In a terminal serve status shows each ticket whose start waits after a refusal
// on a line of its own, though one Builder's were refused alike, with its reason
// in its comment's words and that it is tried again by itself.
func TestATerminalShowsEachRefusedStartOnALineOfItsOwn(t *testing.T) {
	w := newWaitWorld(t)
	starts, ends := w.playing()
	tks := []*ticket.Ticket{w.file("e", "one", false), w.file("e", "two", false)}
	for i, tk := range tks {
		ends(tk.ID, playedEnd{exit: 1, message: fmt.Sprintf("its dependency %d is not done", i)})
	}
	w.viewed()
	for range 4 { // each refused once, and each told
		w.tick()
		_ = starts("")
	}
	shown := w.inATerminal()
	lines := strings.Split(strings.TrimSpace(shown), "\n")
	if len(lines) != len(tks) {
		t.Fatalf("%d lines, want one a ticket:\n%s", len(lines), shown)
	}
	for i, tk := range tks {
		words := fmt.Sprintf("its run was refused before its claim: its dependency %d is not done; it is tried again by itself", i)
		told := w.told(tk.ID)
		if len(told) != 1 || !strings.Contains(told[0], words) {
			t.Errorf("ticket %d: told %q", i, told)
		}
		if !slices.ContainsFunc(lines, func(line string) bool {
			return strings.HasPrefix(line, "passed over builder e: "+waitRefusedStart+", since ") && strings.Contains(line, "waiting "+tk.ID+" ("+words)
		}) {
			t.Errorf("no line shows ticket %d with %q:\n%s", i, words, shown)
		}
	}
}

// A start that got past its refusal is not shown as refused any more while its run
// still goes.
func TestARunThatClaimedAndGoesIsNotShownAsRefused(t *testing.T) {
	w := newWaitWorld(t)
	starts, ends := w.playing()
	tk, ending := w.file("e", "refused, then claimed", false), filepath.Join(t.TempDir(), "ends")
	w.viewed()
	ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
	w.again(starts, tk.ID)
	if shown := w.inATerminal(); !strings.Contains(shown, "the rules do not read") {
		t.Fatalf("a refused start is not shown:\n%s", shown)
	}
	ends(tk.ID, playedEnd{claims: true, until: ending})
	w.clk.Advance(backoffMost)
	w.tick()
	await(t, w.logged, "the run's claim", func() bool { return countLines(w.logged.String(), "ticket claimed", tk.ID) == 1 })
	w.tick()
	if shown := w.inATerminal(); !w.s.children.Running(tk.ID) || strings.Contains(shown, "refused") {
		t.Errorf("a run that has claimed and goes, %v:\n%s", w.s.children.Running(tk.ID), shown)
	}
	must(t, os.WriteFile(ending, nil, 0o600))
	_ = starts(tk.ID)
}

// A change of a ticket takes its refusal out of what serve status shows and out of
// the note at the next tick, though that tick has no lane to start it in.
func TestAChangeOfATicketIsSeenWithNoLaneFree(t *testing.T) {
	w, shelf := noteWorld(t)
	starts, ends := w.playing()
	tk := w.file("e", "refused", false)
	w.viewed()
	ends(tk.ID, playedEnd{exit: 1, message: "the rules do not read"})
	w.again(starts, tk.ID)
	setCap(t, w.s.o.Paths, 1)
	placeOf(t, w.s.o.Paths, "another-project", "ex-1000009", 400)
	for changed, passed := range []int{1, 0} {
		if changed == 1 {
			w.address(tk.ID, "f")
		}
		must(t, w.s.tick(t.Context()))
		if shown, noted := w.inATerminal(), shelf.newest(t).Work.PassedOver; strings.Contains(shown, "refused") != (passed == 1) || len(noted) != passed {
			t.Errorf("after %d changes of the ticket the note has %+v, and serve status says:\n%s", changed, noted, shown)
		}
	}
	if n := starts(tk.ID); n != 1 {
		t.Errorf("started %d times with no lane free, want none after the first", n-1)
	}
}

// The status note has a refused start by its kind alone, the refusal's code or the
// one kind of those with none. A try refused again for the same reason writes no
// new note, and the Architect's session is told by the kind, and that the ticket
// is told the run's own words.
func TestTheNoteHasARefusedStartByItsKindAndTheSessionItsWords(t *testing.T) {
	for _, row := range []struct {
		code       cli.ErrorCode
		kind, says string
	}{
		{run.CodeRunLocksUnlistable, string(run.CodeRunLocksUnlistable), "the last start was refused with the code " + string(run.CodeRunLocksUnlistable)},
		{"", waitRefusedStart, "for a reason that has no code"},
	} {
		w, shelf := noteWorld(t)
		starts, ends := w.playing()
		tk := w.file("e", "refused", false)
		for try := range 3 {
			ends(tk.ID, playedEnd{exit: 1, code: row.code, message: fmt.Sprintf("made-up words %d", try)})
			w.again(starts, tk.ID)
			must(t, w.s.lease.Renew(t.Context()))
			w.s.sayWork(t.Context(), false)
		}
		if len(shelf.landed) != 1 {
			t.Errorf("the code %q: three refusals for one reason wrote %d notes:\n%s", row.code, len(shelf.landed), strings.Join(shelf.landed, ""))
		}
		passed := shelf.newest(t).Work.PassedOver
		if len(passed) != 1 || string(passed[0].Kind) != row.kind || !slices.Equal(passed[0].Tickets, []string{tk.ID}) || strings.Contains(shelf.landed[0], "made-up") {
			t.Errorf("the code %q in the note: %+v\n%s", row.code, passed, shelf.landed[0])
		}
		w.s.sayWork(t.Context(), true)
		text, _ := w.sessionSees(w.held(), shelf.read())
		line := ""
		for l := range strings.Lines(text) {
			if strings.HasPrefix(l, "passed over builder e: "+row.kind) {
				line = l
			}
		}
		if !strings.Contains(line, "waiting "+tk.ID) || !strings.Contains(line, row.says) || !strings.Contains(line, "the ticket is told the run's own words") || !strings.Contains(line, "tried again by itself") || strings.Contains(text, "made-up") {
			t.Errorf("the code %q in the session:\n%s", row.code, text)
		}
	}
}

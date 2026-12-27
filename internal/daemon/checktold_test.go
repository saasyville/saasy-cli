package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// toldWorld is a daemon over records with no git whose project's fail-to-pass
// check has left files to tell of. wrote are the writes it tried, in order:
// "comment" with the ticket's title, or "note" with the ticket its body names
// first.
type toldWorld struct {
	t      *testing.T
	p      config.Paths
	svc    *ticket.Service
	s      *server
	clk    *clock
	logged *lockedLog
	titles map[string]string
	wrote  []string
	// failing is what a write whose name it holds fails with.
	failing map[string]error
}

func newToldWorld(t *testing.T) *toldWorld {
	t.Helper()
	p, svc := recordsWithoutGit(t)
	svc.Prefix = "ex"
	w := &toldWorld{t: t, p: p, svc: svc, titles: map[string]string{}, failing: map[string]error{}}
	say, note := sayOnTicket, noteToArchitect
	t.Cleanup(func() { sayOnTicket, noteToArchitect = say, note })
	sayOnTicket = func(svc *ticket.Service, ctx context.Context, id string, version int, text string) (*ticket.Ticket, error) {
		if err := w.try("comment " + w.titles[id]); err != nil {
			return nil, err
		}
		return say(svc, ctx, id, version, text)
	}
	noteToArchitect = func(svc *ticket.Service, ctx context.Context, n ticket.Ticket) (*ticket.Ticket, error) {
		about, at := "", len(n.Body)
		for id, title := range w.titles {
			if i := strings.Index(n.Body, id); i >= 0 && i < at {
				about, at = title, i
			}
		}
		if err := w.try("note " + about); err != nil {
			return nil, err
		}
		return note(svc, ctx, n)
	}
	w.again()
	return w
}

func (w *toldWorld) try(name string) error {
	w.wrote = append(w.wrote, name)
	return w.failing[name]
}

// again starts another daemon over the same files, as after a restart.
func (w *toldWorld) again() {
	w.t.Helper()
	w.s, w.clk, w.logged = daemonOver(w.t, w.p, w.svc)
}

// keep writes v to path as the check keeps it.
func (w *toldWorld) keep(path string, v any) {
	w.t.Helper()
	keepCheckFile(w.t, path, v)
}

func keepCheckFile(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err == nil {
		err = errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, append(raw, '\n'), 0o600))
	}
	if err != nil {
		t.Fatal(err)
	}
}

// verdictOn is a verdict of ticket id that ended at hour h of a night: a
// finding, which brings a comment and a note, or one that is met, which brings
// a comment.
func verdictOn(id string, h int, end run.FailToPassEnd) *run.FailToPassVerdict {
	at := time.Date(2026, 12, 2, h, 0, 0, 0, time.UTC)
	v := &run.FailToPassVerdict{
		Version: 1, Ticket: id, Run: pollRunA, Builder: "b", Base: strings.Repeat("b", 40), Verified: strings.Repeat("a", 40),
		Verdict: end, LaidOver: []string{"a_test.go"}, Commands: []run.FailToPassCommand{{Line: "make test", End: gate.BasePassed}},
		BeganAt: at, EndedAt: at.Add(time.Minute), Folder: "/r/tries/one",
	}
	if end == run.FailToPassMet {
		v.Commands[0].End, v.Folder = gate.BaseFailed, ""
	}
	return v
}

// merged files a ticket that is done.
func (w *toldWorld) merged(title string) *ticket.Ticket {
	w.t.Helper()
	tk, err := w.svc.Create(w.t.Context(), ticket.Ticket{To: "b", Title: title, Status: ticket.StatusDone})
	if err != nil {
		w.t.Fatal(err)
	}
	w.titles[tk.ID] = title
	return tk
}

// judged files a ticket that is done, with its verdict (verdictOn).
func (w *toldWorld) judged(title string, h int, end run.FailToPassEnd) *ticket.Ticket {
	w.t.Helper()
	tk := w.merged(title)
	w.keep(w.p.FailToPassVerdict("p", tk.ID), verdictOn(tk.ID, h, end))
	return tk
}

func (w *toldWorld) verdict(id string) *run.FailToPassVerdict {
	w.t.Helper()
	v, err := run.ReadFailToPassVerdict(w.p, "p", id)
	if err != nil || v == nil {
		w.t.Fatalf("the verdict of %s is read as %+v, %v", id, v, err)
	}
	return v
}

// failedGroup is a group's failed machine test of night on ticket id.
func failedGroup(repository, night, id string) run.FailToPassGroupNight {
	return run.FailToPassGroupNight{
		FailToPassShare: run.FailToPassShare{Repository: repository, Preset: "go"}, Test: run.MachineTestNone,
		Pending: []run.FailToPassFailure{{Night: night, Ticket: id, Commit: strings.Repeat("1", 40), Reason: "disk full"}},
	}
}

func (w *toldWorld) keepNights(night string, groups ...run.FailToPassGroupNight) {
	w.t.Helper()
	w.keep(w.p.FailToPassNights("p"), &run.FailToPassNights{Version: 1, Night: night, BeganAt: w.s.now().UTC(), Groups: groups})
}

func (w *toldWorld) untoldGroups() []run.FailToPassGroupNight {
	w.t.Helper()
	n, err := run.ReadFailToPassNights(w.p, "p")
	if err != nil || n == nil {
		w.t.Fatalf("the nights are read as %+v, %v", n, err)
	}
	return n.UntoldGroups()
}

// ticks makes n ticks and holds the writes they tried to want.
func (w *toldWorld) ticks(n int, want ...string) {
	w.t.Helper()
	w.wrote = nil
	for range n {
		w.s.dispatch(w.t.Context())
	}
	if !slices.Equal(w.wrote, want) {
		w.t.Fatalf("%d ticks tried to write %q, want %q\n%s", n, w.wrote, want, w.logged.String())
	}
}

// notes are the notes to the Architect in the records.
func (w *toldWorld) notes() []*ticket.Ticket {
	w.t.Helper()
	entries, err := w.svc.Index.List(ticket.Filter{Project: "p", To: config.RoleArchitect, Type: ticket.TypeNote, IncludeClosed: true})
	if err != nil {
		w.t.Fatal(err)
	}
	var out []*ticket.Ticket
	for _, e := range entries {
		out = append(out, e.Ticket)
	}
	return out
}

func (w *toldWorld) comments(id string) []ticket.Comment {
	w.t.Helper()
	tk, err := w.svc.Store.ReadTicket(id)
	if err != nil {
		w.t.Fatal(err)
	}
	return tk.Comments
}

// Each tick writes one thing the check found: the notes of failed machine
// tests, then the verdicts, the one that ended first ahead, each by its
// comment and then its note. All are saasy's, and each is marked in its file
// once it is written. With nothing left no tick writes.
func TestWhatTheCheckFoundIsToldOneWriteATickInItsOrder(t *testing.T) {
	w := newToldWorld(t)
	met := w.judged("met", 5, run.FailToPassMet)
	finding := w.judged("finding", 3, run.FailToPassFinding)
	one, two := w.merged("one"), w.merged("two")
	w.keepNights("2026-12-02", failedGroup("api", "2026-12-02", one.ID), failedGroup("web", "2026-12-02", two.ID))
	for i, want := range []string{"note one", "note two", "comment finding", "note finding", "comment met"} {
		w.ticks(1, want)
		if n := len(w.untoldGroups()); n != max(0, 1-i) {
			t.Errorf("after tick %d there are %d groups untold", i+1, n)
		}
	}
	w.ticks(3)
	for _, tk := range []*ticket.Ticket{met, finding} {
		said := w.comments(tk.ID)
		if len(said) != 1 || said[0].Author != config.ActorSaasy || said[0].Run != "" || !strings.HasPrefix(said[0].Text, "Fail-to-pass check: ") {
			t.Errorf("the %s ticket has the comments %+v", tk.Title, said)
		}
		if v := w.verdict(tk.ID); v.CommentedAt.IsZero() || v.NotedAt.IsZero() == (tk == finding) {
			t.Errorf("the %s ticket's file says it was told as %+v", tk.Title, v)
		}
	}
	notes := w.notes()
	if len(notes) != 3 {
		t.Fatalf("the Architect has %d notes", len(notes))
	}
	for _, n := range notes {
		if n.Author != config.ActorSaasy || n.Run != "" || !strings.HasPrefix(n.ID, "ex-") || n.Status != ticket.StatusOpen {
			t.Errorf("a note is %+v", n)
		}
	}
	if id := w.verdict(finding.ID).Note; !slices.ContainsFunc(notes, func(n *ticket.Ticket) bool { return n.ID == id && strings.Contains(n.Body, finding.ID) }) {
		t.Errorf("the finding's file names the note %q", id)
	}
}

// What keeps a tick from starting a run does not keep it from telling: the
// project's pause, a charter that does not read, and no room left.
func TestATickThatMayStartNothingStillTells(t *testing.T) {
	for name, hinder := range map[string]func(w *toldWorld){
		"the project's pause": func(w *toldWorld) {
			if _, err := w.svc.Pause(w.t.Context(), "the vendor is down"); err != nil {
				w.t.Fatal(err)
			}
		},
		"a charter that does not read": func(w *toldWorld) { w.s.cap = 2 },
		"no room":                      func(w *toldWorld) { w.s.cap = 0 },
	} {
		w := newToldWorld(t)
		w.judged("met", 3, run.FailToPassMet)
		if _, err := w.svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "ready"}); err != nil {
			t.Fatal(err)
		}
		hinder(w)
		w.ticks(1, "comment met")
		if unread := name == "a charter that does not read"; (w.s.charterSaid != "") != unread {
			t.Errorf("%s: the charter was said as %q", name, w.s.charterSaid)
		}
	}
}

// Nothing is told where the records are not origin's as of this tick, while
// the machine's lock is held or cannot be looked at, and once the daemon is
// stopping; and it is told at the first tick after that.
func TestNothingIsToldByOldRecordsBesideACheckOrOnceStopping(t *testing.T) {
	pull := pullAtTick
	t.Cleanup(func() { pullAtTick = pull })
	for name, hinder := range map[string]func(w *toldWorld) (ctx context.Context, over func()){
		"the pull failed": func(w *toldWorld) (context.Context, func()) {
			pullAtTick = func(*ticket.Service, context.Context) (bool, error) { return false, errors.New("no network") }
			return w.t.Context(), func() { pullAtTick = pull }
		},
		"origin did not answer": func(w *toldWorld) (context.Context, func()) {
			pullAtTick = func(svc *ticket.Service, ctx context.Context) (bool, error) {
				_, err := pull(svc, ctx)
				return false, err
			}
			return w.t.Context(), func() { pullAtTick = pull }
		},
		"a check goes on": func(w *toldWorld) (context.Context, func()) {
			return w.t.Context(), holdCheckLock(w.t, w.p, holderLine(w.t, checkHolder(os.Getpid(), w.clk.Now())))
		},
		"the lock cannot be looked at": func(w *toldWorld) (context.Context, func()) {
			if err := os.Mkdir(w.p.FailToPassLock(), 0o700); err != nil {
				w.t.Fatal(err)
			}
			return w.t.Context(), func() {
				if err := os.Remove(w.p.FailToPassLock()); err != nil {
					w.t.Fatal(err)
				}
			}
		},
		"the daemon stops": func(w *toldWorld) (context.Context, func()) {
			ctx, stop := context.WithCancel(w.t.Context())
			stop()
			return ctx, func() {}
		},
	} {
		w := newToldWorld(t)
		w.judged("met", 3, run.FailToPassMet)
		w.keepNights("2026-12-02", failedGroup("api", "2026-12-02", w.merged("one").ID))
		ctx, over := hinder(w)
		w.s.dispatch(ctx)
		w.s.dispatch(ctx)
		over()
		if len(w.wrote) != 0 {
			t.Errorf("%s: the ticks tried to write %q", name, w.wrote)
		}
		w.ticks(2, "note one", "comment met")
	}
}

// A lease that does not let the daemon start runs does not let it write.
func TestNothingIsToldWhileTheLeaseIsNotTheDaemons(t *testing.T) {
	w := newToldWorld(t)
	w.judged("met", 3, run.FailToPassMet)
	store := newFakeStore()
	w.s.lease = newLease(store, "host-a", w.clk)
	w.s.lease.Log = w.s.log
	if err := w.s.lease.Take(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	store.down = errors.New("no network")
	w.clk.Advance(LeaseFor + time.Minute)
	if err := w.s.tick(t.Context()); err != nil || len(w.wrote) != 0 {
		t.Errorf("with the lease run out the tick ended with %v and tried to write %q", err, w.wrote)
	}
	store.down = nil
	w.clk.Advance(LeaseFor)
	if err := w.s.tick(t.Context()); err != nil || !slices.Equal(w.wrote, []string{"comment met"}) {
		t.Errorf("with the lease back the tick ended with %v and tried to write %q\n%s", err, w.wrote, w.logged.String())
	}
}

// What a stop, or a held lock, kept from being marked is only marked later: by
// the daemon that wrote it, and by the next one, which finds it in the
// records, though the note was closed since.
func TestWhatWasWrittenAndNotMarkedIsToldNoSecondTime(t *testing.T) {
	for name, restart := range map[string]bool{"the same daemon": false, "the next daemon": true} {
		w := newToldWorld(t)
		finding := w.judged("finding", 3, run.FailToPassFinding)
		one := w.merged("one")
		w.keepNights("2026-12-02", failedGroup("api", "2026-12-02", one.ID))
		say, note := sayOnTicket, noteToArchitect
		var release func()
		// Work begins between each write and its mark.
		sayOnTicket = func(svc *ticket.Service, ctx context.Context, id string, version int, text string) (*ticket.Ticket, error) {
			defer func() { release = holdCheckLock(t, w.p, "") }()
			return say(svc, ctx, id, version, text)
		}
		noteToArchitect = func(svc *ticket.Service, ctx context.Context, n ticket.Ticket) (*ticket.Ticket, error) {
			defer func() { release = holdCheckLock(t, w.p, "") }()
			return note(svc, ctx, n)
		}
		for i, want := range []string{"note one", "comment finding", "note finding"} {
			w.ticks(1, want)
			v := w.verdict(finding.ID)
			if marked := []bool{len(w.untoldGroups()) == 0, !v.CommentedAt.IsZero(), !v.NotedAt.IsZero()}; marked[i] {
				t.Fatalf("%s: with the lock held %q was marked", name, want)
			}
			release()
			for _, n := range w.notes() {
				if n.Status == ticket.StatusOpen {
					if _, err := w.svc.Ack(t.Context(), n.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			if restart {
				w.again()
			}
		}
		w.ticks(2)
		v := w.verdict(finding.ID)
		if len(w.untoldGroups()) != 0 || v.CommentedAt.IsZero() || v.NotedAt.IsZero() {
			t.Errorf("%s: with the lock free the files hold %+v and %+v", name, w.untoldGroups(), v)
		}
		if notes := w.notes(); len(notes) != 2 || !slices.ContainsFunc(notes, func(n *ticket.Ticket) bool { return n.ID == v.Note }) || len(w.comments(finding.ID)) != 1 {
			t.Errorf("%s: there are %d notes and %d comments, and the file names note %q", name, len(notes), len(w.comments(finding.ID)), v.Note)
		}
		sayOnTicket, noteToArchitect = say, note
	}
}

// heldAtMark has another hold the machine's lock at every mark until over, and
// not at the look before it. marks is how many were tried.
func (w *toldWorld) heldAtMark() (marks *int, over func()) {
	mark := markTelling
	marks, over = new(int), func() { markTelling = mark }
	w.t.Cleanup(over)
	markTelling = func(p config.Paths, project string, told run.FailToPassTold) (run.FailToPassMarked, error) {
		*marks++
		defer holdCheckLock(w.t, p, "")()
		return mark(p, project, told)
	}
	return marks, over
}

func (w *toldWorld) change(id string, change func(x *ticket.Ticket)) {
	w.t.Helper()
	if _, err := w.svc.Update(w.t.Context(), id, "", func(x *ticket.Ticket) error { change(x); return nil }); err != nil {
		w.t.Fatal(err)
	}
}

// What was written, or failed, is known by what it tells. Its words change
// with the ticket's title, which a note holds, and with what the ticket says of
// its tests, which a comment holds.
func TestWhatWasWrittenOrFailedIsKnownThoughItsWordsChangeSince(t *testing.T) {
	retitle := func(x *ticket.Ticket) { x.Title = "another title" }
	existing := func(x *ticket.Ticket) { x.TestsForExistingCode = true }

	w := newToldWorld(t)
	finding := w.judged("finding", 3, run.FailToPassFinding)
	w.ticks(1, "comment finding")
	_, over := w.heldAtMark()
	w.ticks(1, "note finding")
	w.change(finding.ID, retitle)
	over()
	w.ticks(3)
	if v := w.verdict(finding.ID); len(w.notes()) != 1 || v.Note != w.notes()[0].ID {
		t.Errorf("the title changed before the mark: there are %d notes, and the file names %q", len(w.notes()), v.Note)
	}

	w = newToldWorld(t)
	finding = w.judged("finding", 3, run.FailToPassFinding)
	_, over = w.heldAtMark()
	w.ticks(1, "comment finding")
	w.change(finding.ID, existing)
	over()
	w.ticks(3)
	if n := len(w.comments(finding.ID)); n != 1 || w.verdict(finding.ID).CommentedAt.IsZero() {
		t.Errorf("the flag was set before the mark: there are %d comments, and the file holds %+v", n, w.verdict(finding.ID))
	}

	w = newToldWorld(t)
	finding = w.judged("finding", 3, run.FailToPassFinding)
	w.judged("met", 4, run.FailToPassMet)
	w.failing["comment finding"] = errors.New("no disk")
	w.ticks(1, "comment finding")
	w.change(finding.ID, existing)
	w.ticks(2, "comment met", "comment finding")
}

// A mark that finds the lock held is the last thing its tick does: what is
// behind it is neither written nor marked before the next.
func TestAMarkThatFindsTheLockHeldEndsTheTick(t *testing.T) {
	w := newToldWorld(t)
	w.judged("first", 2, run.FailToPassMet)
	second := w.judged("second", 3, run.FailToPassMet)
	marks, over := w.heldAtMark()
	w.ticks(1, "comment first")
	*marks = 0
	w.ticks(1)
	if *marks != 1 || len(w.comments(second.ID)) != 0 {
		t.Errorf("the tick tried %d marks", *marks)
	}
	over()
	w.ticks(1, "comment second")
}

// A daemon that is stopped once it has chosen what to tell, here as it marks
// what is ahead, begins no write.
func TestADaemonStoppedAfterItChoseWhatToTellWritesNothing(t *testing.T) {
	w := newToldWorld(t)
	w.judged("first", 2, run.FailToPassMet)
	w.judged("second", 3, run.FailToPassMet)
	_, over := w.heldAtMark()
	w.ticks(1, "comment first")
	over()
	ctx, stop := context.WithCancel(t.Context())
	mark := markTelling
	markTelling = func(p config.Paths, project string, told run.FailToPassTold) (run.FailToPassMarked, error) {
		stop()
		return mark(p, project, told)
	}
	w.wrote = nil
	w.s.dispatch(ctx)
	if ctx.Err() == nil || len(w.wrote) != 0 {
		t.Errorf("stopped: %v, and it tried to write %q", ctx.Err(), w.wrote)
	}
}

// A comment whose landing at origin cannot be found out, or that could not be
// undone, counts as told. It is in no record here, so a daemon that could not
// mark it remembers it.
func TestACommentWhoseLandingIsNotKnownCountsAsTold(t *testing.T) {
	for name, err := range map[string]error{"unknown": &ticket.CommentUnknownError{Why: "no answer"}, "kept": &ticket.CommentKeptError{Why: "no answer"}} {
		for _, held := range []bool{false, true} {
			w := newToldWorld(t)
			tk := w.judged("met", 3, run.FailToPassMet)
			w.failing["comment met"] = err
			release := func() {}
			if held {
				say := sayOnTicket
				sayOnTicket = func(svc *ticket.Service, ctx context.Context, id string, version int, text string) (*ticket.Ticket, error) {
					release = holdCheckLock(t, w.p, "")
					return say(svc, ctx, id, version, text)
				}
			}
			w.ticks(1, "comment met")
			if marked := !w.verdict(tk.ID).CommentedAt.IsZero(); marked == held {
				t.Errorf("%s, the lock held %t: marked %t", name, held, marked)
			}
			release()
			w.ticks(2)
			if w.verdict(tk.ID).CommentedAt.IsZero() {
				t.Errorf("%s, the lock held %t: the comment is not marked as told", name, held)
			}
		}
	}
}

// One whose write failed goes behind those that were not tried, and among
// those that failed the one that failed longest ago goes first. Each failure
// is said once.
func TestAFailedWriteGoesBehindWhatWasNotTriedYet(t *testing.T) {
	w := newToldWorld(t)
	first, second := w.judged("first", 2, run.FailToPassMet), w.judged("second", 3, run.FailToPassMet)
	w.judged("third", 4, run.FailToPassMet)
	w.failing["comment first"] = &ticket.CommentLostError{Why: "another commit landed"}
	w.failing["comment second"] = errors.New("no disk")
	w.ticks(5, "comment first", "comment second", "comment third", "comment first", "comment second")
	if n := countLines(w.logged.String(), "level=WARN", "ticket=", "why="); n != 2 {
		t.Errorf("two failures were said %d times:\n%s", n, w.logged.String())
	}
	for _, id := range []string{first.ID, second.ID} {
		if n := countLines(w.logged.String(), "level=WARN", "ticket="+id, "why="); n != 1 {
			t.Errorf("the failure on %s was said %d times:\n%s", id, n, w.logged.String())
		}
	}
	delete(w.failing, "comment second")
	w.ticks(3, "comment first", "comment second", "comment first")
	delete(w.failing, "comment first")
	w.ticks(2, "comment first")

	w = newToldWorld(t)
	w.keepNights("2026-12-02", failedGroup("api", "2026-12-02", w.merged("one").ID))
	w.judged("met", 3, run.FailToPassMet)
	w.failing["note one"] = errors.New("no disk")
	w.ticks(3, "note one", "comment met", "note one")
}

// A file that cannot be read is said once for each cause and tells nothing,
// the others are told, and it is told once it reads. A verdict on a ticket
// that the records do not hold is such a file.
func TestAFileOfTheCheckThatDoesNotReadHoldsBackNoOther(t *testing.T) {
	w := newToldWorld(t)
	broken, good := w.judged("broken", 2, run.FailToPassMet), w.judged("good", 3, run.FailToPassMet)
	path, nights := w.p.FailToPassVerdict("p", broken.ID), w.p.FailToPassNights("p")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "{")
	write(nights, "{}")
	gone := *w.verdict(good.ID)
	gone.Ticket = "ex-0000001"
	w.keep(w.p.FailToPassVerdict("p", gone.Ticket), gone)
	w.ticks(3, "comment good")
	for _, part := range []string{path, nights, gone.Ticket} {
		if n := countLines(w.logged.String(), part); n != 1 {
			t.Errorf("%s was said %d times:\n%s", part, n, w.logged.String())
		}
	}
	write(path, "[]")
	w.ticks(2)
	if n := countLines(w.logged.String(), path); n != 2 {
		t.Errorf("the file, broken in another way, was said %d times:\n%s", n, w.logged.String())
	}
	write(path, string(raw))
	w.keepNights("2026-12-02", failedGroup("api", "2026-12-02", w.merged("one").ID))
	w.ticks(3, "note one", "comment broken")
}

// Each file is read at the daemon's start, after a change, and while
// something in it is left to tell, and at no other tick. The lock's text
// changes nothing.
func TestAFileOfTheCheckIsReadOnlyWhereSomethingMayBeUntold(t *testing.T) {
	w := newToldWorld(t)
	first := w.p.FailToPassVerdict("p", w.judged("first", 2, run.FailToPassMet).ID)
	second := w.p.FailToPassVerdict("p", w.judged("second", 3, run.FailToPassMet).ID)
	w.keepNights("2026-12-02")
	nights := w.p.FailToPassNights("p")
	if err := errors.Join(os.MkdirAll(filepath.Join(w.p.FailToPass("p"), "tries"), 0o700), os.WriteFile(filepath.Join(w.p.FailToPass("p"), "a person's.json"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	reads := func(when string, want ...string) {
		t.Helper()
		got := w.s.checkFilesToRead()
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s the daemon reads %q, want %q", when, got, want)
		}
		w.s.checkTellings(got)
	}
	reads("at its start", first, second, nights)
	reads("with two verdicts left to tell", first, second)
	w.ticks(1, "comment first")
	reads("after a comment", first, second)
	reads("with one verdict left to tell", second)
	w.ticks(2, "comment second")
	reads("with nothing left")
	writeCheckLock(t, w.p, holderLine(t, checkHolder(os.Getpid(), w.clk.Now())))
	reads("after another project's work")
	info, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	dated := func(at time.Time) {
		t.Helper()
		if err := os.Chtimes(first, at, at); err != nil {
			t.Fatal(err)
		}
	}
	dated(info.ModTime().Add(time.Second))
	reads("after a change of a file's time alone", first)
	dated(info.ModTime())
	reads("after the time is put back", first)
	longer := w.verdict(strings.TrimSuffix(filepath.Base(first), ".json"))
	longer.Pull = "https://example.invalid/pull/7"
	w.keep(first, longer)
	dated(info.ModTime())
	reads("after a change of a file's size alone", first)
	reads("with nothing changed since")
	w.keepNights("2026-12-03", failedGroup("api", "2026-12-03", w.merged("one").ID))
	reads("after a night's work", nights)
	w.again()
	reads("at another daemon's start", first, second, nights)
}

// Two failures of one group that differ in their night alone, with a pass
// between them, are each told.
func TestAMachineTestThatFailsAgainAfterAPassIsToldAgain(t *testing.T) {
	w := newToldWorld(t)
	one := w.merged("one")
	w.keepNights("2026-12-01", failedGroup("api", "2026-12-01", one.ID))
	w.ticks(2, "note one")
	w.keepNights("2026-12-02", run.FailToPassGroupNight{FailToPassShare: run.FailToPassShare{Repository: "api", Preset: "go"}, Test: run.MachineTestPassed})
	w.ticks(1)
	w.keepNights("2026-12-03", failedGroup("api", "2026-12-03", one.ID))
	w.ticks(2, "note one")
	if n := len(w.notes()); n != 2 {
		t.Errorf("the Architect has %d notes", n)
	}
}

// A secret is taken out of what is told before it is cut to its bound, in a
// comment and in a note, so that no part of it is left at the cut.
func TestASecretIsTakenOutOfWhatIsToldBeforeTheCut(t *testing.T) {
	w := newToldWorld(t)
	const secret = claudeLogin
	w.s.o.Secrets = run.Secrets{Accounts: map[string]runner.Secret{"PLAN_KEY": claudeLogin}}
	// The bound of one name is 200 characters, which the secret lies across.
	name := strings.Repeat("x", 190) + " " + secret
	tk := w.judged(name, 3, run.FailToPassFinding)
	v := w.verdict(tk.ID)
	v.LaidOver, v.Commands[0].Line, v.Pull = []string{name}, name, name
	w.keep(w.p.FailToPassVerdict("p", tk.ID), v)
	w.ticks(3, "comment "+name, "note "+name)
	texts := []string{w.comments(tk.ID)[0].Text, w.notes()[0].Body}
	for _, text := range texts {
		if strings.Contains(text, secret[:8]) || !strings.Contains(text, strings.Repeat("x", 190)) {
			t.Errorf("what is told holds a part of the secret, or not the name:\n%s", text)
		}
	}
}

// With no lock file and no file of the check's, a tick goes on to the pick,
// says and writes nothing of the check, and makes none of its files.
func TestATickOnAMachineWithNoCheckIsAsItWas(t *testing.T) {
	w := newToldWorld(t)
	w.s.cap = 2
	tk, err := w.svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	w.ticks(3)
	w.s.stopStuckCheck()
	if w.s.charterSaid == "" {
		t.Errorf("the tick did not go on to the charter:\n%s", w.logged.String())
	}
	if got, err := w.svc.Store.ReadTicket(tk.ID); err != nil || got.Version != tk.Version || len(w.notes()) != 0 || strings.Contains(w.logged.String(), "fail-to-pass") {
		t.Errorf("the ticket is %+v, %v, with %d notes:\n%s", got, err, len(w.notes()), w.logged.String())
	}
	for _, path := range []string{w.p.FailToPassLock(), w.p.FailToPass("p")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the ticks made %s: %v", path, err)
		}
	}
}

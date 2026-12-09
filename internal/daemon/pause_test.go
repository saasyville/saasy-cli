package daemon

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// While pause.json is there, a tick over records with no git stops before the
// pick and never reads the charter, and says the pause once with who, where,
// when, and why; once it is gone the lift is said once and the tick goes on to
// the charter, which this root does not have. A pause.json that cannot be read
// holds the tick too. The daemon over a bare remote is in
// pause_integration_test.go.
func TestATickOverAPausedProjectStopsBeforeThePick(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	svc := &ticket.Service{Project: "p", Prefix: "sv", Store: ticket.Store{Dir: p.Records("p")}, Index: ix, Actor: "mayor", Machine: "host-b", Builders: []string{"b"}}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: "ready"}); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	s := &server{o: Options{Paths: p, Project: "p"}, log: slog.New(slog.NewTextHandler(&logged, nil)), svc: svc, children: NewChildren(), cap: 2, held: map[string]int{}}

	if _, err := svc.Pause(ctx, "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.dispatch(ctx)
	}
	log := logged.String()
	if s.charterSaid != "" || s.children.Count() != 0 {
		t.Errorf("a paused tick went on to the pick: charter %q, %d children", s.charterSaid, s.children.Count())
	}
	if n := strings.Count(log, "the project is paused"); n != 1 {
		t.Errorf("the pause was said %d times:\n%s", n, log)
	}
	for _, want := range []string{"by=mayor", "machine=host-b", `reason="the vendor is down"`, "at=20"} {
		if !strings.Contains(log, want) {
			t.Errorf("want %q in the log:\n%s", want, log)
		}
	}

	if _, err := svc.Unpause(ctx); err != nil {
		t.Fatal(err)
	}
	s.dispatch(ctx)
	s.dispatch(ctx)
	if n := strings.Count(logged.String(), "the project's pause is lifted; dispatching again"); n != 1 {
		t.Errorf("the lift was said %d times:\n%s", n, logged.String())
	}
	if s.charterSaid == "" {
		t.Errorf("the tick after the lift did not go on to the charter:\n%s", logged.String())
	}

	s.charterSaid = ""
	if err := os.WriteFile(svc.Store.PausePath(), []byte("paused\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.dispatch(ctx)
	if s.charterSaid != "" {
		t.Error("an unreadable pause did not hold the tick")
	}
	if !strings.Contains(logged.String(), "pause.json is there and could not be read") || !strings.Contains(logged.String(), "by=unknown") {
		t.Errorf("the unreadable pause, as said:\n%s", logged.String())
	}
}

// A project's pause file that cannot be looked at holds the project, said once
// over the ticks that find it so, and again when its reason changes: here its
// folder's path through a file, then through a name too long.
func TestAPauseThatCannotBeLookedAtIsSaidOnceUntilItsReasonChanges(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	file := filepath.Join(t.TempDir(), "a file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir  string
		says string
	}{
		{filepath.Join(file, "records"), "not a directory"},
		{filepath.Join(t.TempDir(), strings.Repeat("x", 300), "records"), "too long"},
	} {
		svc.Store.Dir = c.dir
		for i := 0; i < 3; i++ {
			if !s.projectPaused() {
				t.Errorf("%s: a pause that cannot be looked at is not taken for one", c.says)
			}
		}
		if n := strings.Count(logged.String(), c.says); n != 1 {
			t.Errorf("a pause whose look says %q was said %d times over three ticks:\n%s", c.says, n, logged.String())
		}
	}
	if n := strings.Count(logged.String(), "the project's pause could not be looked at; the project is taken for paused"); n != 2 {
		t.Errorf("the pause that cannot be looked at was said %d times, want once for each reason:\n%s", n, logged.String())
	}
}

// While the project is paused, the tick's rule 3 fails a ticket whose run is
// past its bound, and its poll moves a merged pull request's ticket to done;
// nothing is picked. Rule 2 under the pause is TestRuleTwoRunsWhileTheProjectIsPaused.
func TestRuleThreeAndThePollGoOnWhileTheProjectIsPaused(t *testing.T) {
	w := newPollWorld(t)
	ctx := t.Context()
	overdue, _ := hungRun(t, w.p, w.svc)
	merged := w.inReview("merged", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`))
	if _, err := w.svc.Create(ctx, ticket.Ticket{To: "b", Title: "to pick"}); err != nil {
		t.Fatal(err)
	}
	w.s.cap = 2
	if _, err := w.svc.Pause(ctx, "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	w.clk.Advance(72 * time.Hour)
	w.s.dispatch(ctx)
	if got := w.ticket(overdue.ID); got.Status != ticket.StatusFailed {
		t.Errorf("the ticket past its bound is %s under the pause, want failed\n%s", got.Status, w.logged.String())
	}
	if got := w.ticket(merged.ID); got.Status != ticket.StatusDone {
		t.Errorf("the merged pull request's ticket is %s under the pause, want done\n%s", got.Status, w.logged.String())
	}
	if !strings.Contains(w.logged.String(), "the project is paused") || w.s.charterSaid != "" || w.s.children.Count() != 0 {
		t.Errorf("the tick under the pause went on to the pick: charter %q, %d children\n%s", w.s.charterSaid, w.s.children.Count(), w.logged.String())
	}
}

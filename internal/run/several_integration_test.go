//go:build integration

package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// onOneRepository commits a charter of the scratch's Builder api and a
// second Builder, web, on its repository, and has the service address it.
func (s *scratch) onOneRepository() {
	s.t.Helper()
	web := strings.Replace(testutil.CharterBuilder("web", s.remote, "plain"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + web}, "web on api's repository")
	s.svc.Builders, s.svc.Place = s.driver.Charter.Builders.Names(), s.driver.Charter.Place
}

// webAt files a ticket of web's and moves it to status as a real run's
// records do, its run's record naming web.
func (s *scratch) webAt(status string) *ticket.Ticket {
	s.t.Helper()
	tk, err := s.svc.Create(s.t.Context(), ticket.Ticket{To: "web", Title: "web's work", Body: goodBody, Level: 2})
	if err != nil {
		s.t.Fatal(err)
	}
	const run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e51"
	own := s.svc.As(config.ActorSaasy, run)
	rec := &ticket.RunRecord{RunID: run, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now(), BuilderPart: ticket.BuilderPart{Builder: "web"}}
	from := ticket.StatusReady
	for _, to := range []string{ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying} {
		if tk, err = own.Transition(s.t.Context(), tk.ID, []string{from}, to, "", rec); err != nil {
			s.t.Fatal(err)
		}
		if from = to; to == status {
			break
		}
	}
	return tk
}

// One real run on a repository, the run's half: a run by hand,
// and a gate judged again, of one Builder's ticket is refused before its
// claim while another Builder's ticket on its repository is claimed, in
// progress, or verifying in the records, naming that ticket and its Builder,
// nothing claimed and no session started; and goes once that one has moved
// on. The pick's half is daemon's test of this name.
func TestOneRealRunPerRepository(t *testing.T) {
	t.Parallel()
	for _, status := range []string{ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying} {
		s := newScratch(t, nil)
		s.onOneRepository()
		web := s.webAt(status)
		tk := s.ticket(goodBody)
		res, err := s.driver.Run(t.Context(), tk.ID)
		want := "ticket " + web.ID + " of builder web is " + status + ", a real run on the repository builder api shares with it"
		if err == nil || !strings.Contains(err.Error(), want) || res.Status != "" || s.read(tk.ID).Status != ticket.StatusReady || s.session.launched != 0 {
			t.Errorf("%s: %+v, %v", status, res, err)
		}
	}

	// Once web's run has ended, api's goes.
	s := newScratch(t, nil)
	s.onOneRepository()
	web := s.webAt(ticket.StatusClaimed)
	if _, err := s.svc.SetStatus(t.Context(), web.ID, ticket.StatusInReview); err != nil {
		t.Fatal(err)
	}
	if res, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID); err != nil || res.Status != ticket.StatusInReview {
		t.Errorf("api's run once web's has ended: %+v, %v", res, err)
	}

	// Web's run claimed while api's waits for the checkout, after api's first
	// look at the records: the look before its claim refuses it, no session
	// started and its clone taken away.
	s = newScratch(t, nil)
	s.onOneRepository()
	repo, err := vcs.RepoName(s.remote)
	if err != nil {
		t.Fatal(err)
	}
	release, err := acquireCheckoutLock(t.Context(), s.p, "proj", repo, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e53", nil)
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan struct{})
	var once sync.Once
	s.driver.Say = func(format string, args ...any) {
		if strings.Contains(format, "waiting for the daemon's checkout") {
			once.Do(func() { close(waiting) })
		}
	}
	type ended struct {
		res Result
		err error
	}
	done := make(chan ended, 1)
	api := s.ticket(goodBody)
	go func() {
		res, err := s.driver.Run(t.Context(), api.ID)
		done <- ended{res, err}
	}()
	<-waiting
	web = s.webAt(ticket.StatusClaimed)
	release()
	got := <-done
	if got.err == nil || !strings.Contains(got.err.Error(), "ticket "+web.ID+" of builder web is claimed") || got.res.Status != "" || s.read(api.ID).Status != ticket.StatusReady || s.session.launched != 0 {
		t.Errorf("a run on the repository claimed during the setup: %+v, %v", got.res, got.err)
	}

	// A gate judged again, held the same.
	s, tk, _ := failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	s.onOneRepository()
	web = s.webAt(ticket.StatusInProgress)
	if res, err := s.driver.GateAgain(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "ticket "+web.ID+" of builder web is in_progress") || res.Status != "" || s.read(tk.ID).Status != ticket.StatusFailed {
		t.Errorf("a gate judged again: %+v, %v", res, err)
	}
}

// A run holds its
// repository's checkout lock through its whole setup, from Base to its clone,
// each step said with it held (the base's fetch, a round's FetchRound, the
// prefetch, and BranchAt or ContinueAt); and two setups on one repository,
// a round of api's and a new run of web's started at once, never overlap, the
// second's steps all after the first's.
func TestTheCheckoutsLockIsHeldThroughTheWholeSetup(t *testing.T) {
	t.Parallel()
	s, tk, _ := failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	s.ready(tk.ID)
	s.onOneRepository()
	// Whichever claims first commits a file of its own; the other is refused
	// at its claim, the first's being in the records (realRunOn).
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "setup.txt", "setup\n") }
	repo, err := vcs.RepoName(s.remote)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var steps []string
	s.driver.Say = func(format string, args ...any) {
		run, step, _ := strings.Cut(fmt.Sprintf(format, args...), ": ")
		for _, name := range []string{"fetching", "continuing", "prefetching", "making the clone"} {
			if strings.HasPrefix(step, name) {
				held, _, err := ProbeLock(s.p.CheckoutLock("proj", repo))
				mu.Lock()
				steps = append(steps, fmt.Sprintf("%s|%s|%v", run, name, held && err == nil))
				mu.Unlock()
			}
		}
	}
	web, err := s.svc.Create(t.Context(), ticket.Ticket{To: "web", Title: "web's work", Body: goodBody, Level: 2})
	if err != nil {
		t.Fatal(err)
	}
	other := *s.driver
	var wg sync.WaitGroup
	for _, run := range []func(){func() { _, _ = s.driver.Run(t.Context(), tk.ID) }, func() { _, _ = other.Run(t.Context(), web.ID) }} {
		wg.Add(1)
		go func() { defer wg.Done(); run() }()
	}
	wg.Wait()
	// Each run's steps in one stretch, the lock held at each, a round's
	// FetchRound among them.
	runs, round := []string{}, false
	for _, step := range steps {
		fields := strings.Split(step, "|")
		if fields[2] != "true" {
			t.Errorf("a step without the checkout's lock: %s", step)
		}
		if len(runs) == 0 || runs[len(runs)-1] != fields[0] {
			runs = append(runs, fields[0])
		}
		round = round || fields[1] == "continuing"
	}
	if len(runs) != 2 || !round || len(steps) != 7 {
		t.Errorf("the two setups overlapped, or a step went unsaid: %q", steps)
	}
}

// The one-real-run
// rule passes over the run's own ticket alone, not its Builder's other
// tickets: a ticket of api's claimed in the records refuses a run of api's
// other ticket, naming it; the run's refusal is a RepositoryBusyError, which
// the command exits BusyExit for.
func TestTheOneRealRunRulePassesOverTheRunsOwnTicketAlone(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	claimed := s.ticket(goodBody)
	own := s.svc.As(config.ActorSaasy, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e54")
	rec := &ticket.RunRecord{RunID: own.Run, Ticket: claimed.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now(), BuilderPart: ticket.BuilderPart{Builder: "api"}}
	if _, err := own.Transition(t.Context(), claimed.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", rec); err != nil {
		t.Fatal(err)
	}
	tk := s.ticket(goodBody)
	res, err := s.driver.Run(t.Context(), tk.ID)
	var busy *RepositoryBusyError
	if !errors.As(err, &busy) || !strings.Contains(err.Error(), "ticket "+claimed.ID+" of builder api is claimed, a real run on its own repository") || res.Status != "" || s.session.launched != 0 {
		t.Errorf("a run beside its Builder's other ticket claimed: %+v, %v", res, err)
	}
}

func TestARunRefusedForItsRepositorysOtherRunSaysToStartItAgain(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.onOneRepository()
	going := s.webAt(ticket.StatusClaimed)
	tk := s.ticket(goodBody)
	_, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil {
		t.Fatal("the run is not refused")
	}
	v := cli.ValuesOf(err)
	if v.Code != "repository-busy" || !strings.Contains(v.Message, "ticket "+going.ID+" of builder web is claimed") || !strings.HasSuffix(v.Message, "Nothing was claimed") || !strings.Contains(v.Hint, "start ticket "+tk.ID+" again") {
		t.Errorf("the refusal's values: %+v", v)
	}
	if whole := v.Message + "; " + v.Hint; whole != err.Error() {
		t.Errorf("the message and the hint are %q, and the sentence %q", whole, err)
	}
}

// A clone's git folder, the run's half: a session that
// left a commondir in its clone's git folder has its run fail at collect,
// nothing of the clone taken, the path named and the kept clone's notice said
// in the reason, on the ticket, and beside the clone the result keeps. The
// refusal's rows are vcs's test of this name.
func TestTheClonesGitFolderIsClosedByName(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.session.work = func(spec runner.RunSpec) {
		goodWork(t)(spec)
		if err := os.WriteFile(filepath.Join(spec.Clone, ".git", "commondir"), []byte("/elsewhere\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tk := s.ticket(goodBody)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || res.Failure == nil || res.Failure.Stage != StageCollect || !strings.Contains(res.Failure.Reason, "it holds `.git/commondir`") || !strings.Contains(res.Failure.Reason, vcs.KeptNotice) || res.Clone == "" {
		t.Fatalf("a clone holding commondir: %+v, %v", res, err)
	}
	if got := s.read(tk.ID); got.Status != ticket.StatusFailed || !strings.Contains(got.Comments[len(got.Comments)-1].Text, vcs.KeptNotice) {
		t.Errorf("the ticket: %s, %q", got.Status, got.Comments[len(got.Comments)-1].Text)
	}
	if rec := s.record(res.RunID); rec.VerifiedCommit != "" || rec.RefusedCommit != "" {
		t.Errorf("something of the clone was taken: %+v", rec.BuilderPart)
	}
}

// The checkout's lock, the run's half: a run takes
// its repository's checkout lock from the base's fetch until its clone is
// made, and lets go of it before its session: one held by another run past
// its bound refuses it before its claim, naming that run, nothing claimed;
// one held for a moment has it wait, saying so, and go. The lock itself is
// TestTwoRunsOnOneRepositoryNeverMoveItsCheckoutAtOnce.
func TestARunHoldsItsRepositorysCheckoutUntilItsClone(t *testing.T) {
	const other = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52"
	wait, poll := checkoutWait, checkoutPoll
	t.Cleanup(func() { checkoutWait, checkoutPoll = wait, poll })
	s := newScratch(t, nil)
	repo, err := vcs.RepoName(s.remote)
	if err != nil {
		t.Fatal(err)
	}
	checkoutWait, checkoutPoll = 300*time.Millisecond, 20*time.Millisecond
	release, err := acquireCheckoutLock(t.Context(), s.p, "proj", repo, other, nil)
	if err != nil {
		t.Fatal(err)
	}
	tk := s.ticket(goodBody)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || !strings.Contains(err.Error(), "ticket "+tk.ID+" was not claimed") || !strings.Contains(err.Error(), "is being moved by another run on this machine (run "+other) || res.Status != "" || s.read(tk.ID).Status != ticket.StatusReady {
		t.Errorf("a checkout held past the bound: %+v, %v", res, err)
	}

	checkoutWait = time.Minute
	var said []string
	s.driver.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	var held atomic.Bool
	held.Store(true)
	s.session.work = func(spec runner.RunSpec) {
		// The clone is made and the session started: the checkout is free.
		if locked, _, err := ProbeLock(s.p.CheckoutLock("proj", repo)); locked || err != nil {
			t.Errorf("the checkout's lock is held during the session: %v, %v", locked, err)
		}
		goodWork(t)(spec)
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		held.Store(false)
		release()
	}()
	res, err = s.driver.Run(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || held.Load() {
		t.Errorf("a run that waited for the checkout: %+v, %v", res, err)
	}
	waited := false
	for _, line := range said {
		waited = waited || strings.Contains(line, "waiting for the daemon's checkout of "+repo+", which another run on this machine is moving (run "+other)
	}
	if !waited {
		t.Errorf("the wait was not said: %q", said)
	}
}

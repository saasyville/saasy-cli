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

// webLeftAt is webAt's ticket once its run has ended, moved to status with
// what its claim gave it.
func (s *scratch) webLeftAt(status string) *ticket.Ticket {
	s.t.Helper()
	tk, err := s.svc.Update(s.t.Context(), s.webAt(ticket.StatusVerifying).ID, "a hand write", func(x *ticket.Ticket) error { x.Status = status; return nil })
	if err != nil {
		s.t.Fatal(err)
	}
	return tk
}

// landed is ticket id's merge, which frees its lane for the test's next ticket.
func (s *scratch) landed(id string) {
	s.t.Helper()
	s.set(id, func(x *ticket.Ticket) { x.Status = ticket.StatusDone })
}

// One repo Builder lane, the run's half: a run by hand of one Builder's ticket
// is refused before its claim while another Builder's ticket on its repository
// holds the lane, its run going or ended, naming that ticket, its Builder, and
// its status, nothing claimed and no session started; and goes once that one
// is merged or closed, or parked. A gate judged again goes on beside it, its
// ticket holding a lane of its own from its first run, and is refused where a
// person's parking let go of that. The pick's half is daemon's test of this
// name.
func TestOneRealRunPerRepository(t *testing.T) {
	t.Parallel()
	refused := func(s *scratch, web *ticket.Ticket) {
		t.Helper()
		tk := s.ticket(goodBody)
		res, err := s.driver.Run(t.Context(), tk.ID)
		want := "ticket " + web.ID + " of builder web, which is " + web.Status
		var full *LanesFullError
		v := cli.ValuesOf(err)
		if !errors.As(err, &full) || v.Code != CodeRepoLanesFull || !strings.Contains(v.Hint, "merge the pull request of ticket "+web.ID) || !strings.Contains(v.Hint, "`saasy ticket update "+web.ID+" --status backlog`") || !strings.Contains(v.Hint, "`saasy ticket close "+web.ID+"`") || !strings.Contains(err.Error(), want) || res.Status != "" || s.read(tk.ID).Status != ticket.StatusReady || s.session.launched != 0 {
			t.Errorf("%s: %+v, %v", web.Status, res, err)
		}
	}
	for _, status := range []string{ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying} {
		s := newScratch(t, nil)
		s.onOneRepository()
		refused(s, s.webAt(status))
	}
	s := newScratch(t, nil)
	s.onOneRepository()
	web := s.webLeftAt(ticket.StatusFailed)
	refused(s, web)
	for _, status := range []string{ticket.StatusBlocked, ticket.StatusInReview, ticket.StatusChangesRequested, ticket.StatusReady} {
		if _, err := s.svc.Update(t.Context(), web.ID, "a hand write", func(x *ticket.Ticket) error { x.Status = status; return nil }); err != nil {
			t.Fatal(err)
		}
		refused(s, s.read(web.ID))
	}

	// Once web's is merged or closed, or parked, api's goes.
	for _, status := range []string{ticket.StatusDone, ticket.StatusBacklog} {
		s := newScratch(t, nil)
		s.onOneRepository()
		s.webLeftAt(status)
		if res, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID); err != nil || res.Status != ticket.StatusInReview {
			t.Errorf("api's run once web's is %s: %+v, %v", status, res, err)
		}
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
	if got.err == nil || !strings.Contains(got.err.Error(), "ticket "+web.ID+" of builder web, which is claimed") || got.res.Status != "" || s.read(api.ID).Status != ticket.StatusReady || s.session.launched != 0 {
		t.Errorf("a run on the repository claimed during the setup: %+v, %v", got.res, got.err)
	}

	// Web's claimed after api's last look before its claim: the look inside the
	// claim, under the records lock, refuses it alone.
	s = newScratch(t, nil)
	s.onOneRepository()
	s.atTheWrite(func() { web = s.webAt(ticket.StatusClaimed) })
	api = s.ticket(goodBody)
	var full *LanesFullError
	if res, err := s.driver.Run(t.Context(), api.ID); !errors.As(err, &full) || !strings.Contains(err.Error(), "ticket "+web.ID+" of builder web, which is claimed") || res.Status != "" || s.read(api.ID).Status != ticket.StatusReady || s.session.launched != 0 {
		t.Errorf("a run on the repository claimed right before the claim: %+v, %v", res, err)
	}

	// A gate judged again: of a ticket that let go of its lane when a person
	// parked it, held the same; and of one that holds its own, two lanes held
	// where there is one, not held.
	for _, parked := range []bool{true, false} {
		s, tk, _ := failedAtTheGate(t)
		s.setLimit(tk.ID, 10)
		s.onOneRepository()
		if parked {
			for _, status := range []string{ticket.StatusBacklog, ticket.StatusReady, ticket.StatusFailed} {
				if _, err := s.svc.SetStatus(t.Context(), tk.ID, status); err != nil {
					t.Fatal(err)
				}
			}
		}
		web = s.webAt(ticket.StatusInProgress)
		res, err := s.driver.GateAgain(t.Context(), tk.ID)
		if parked && (err == nil || !strings.Contains(err.Error(), "ticket "+web.ID+" of builder web, which is in_progress") || res.Status != "" || s.read(tk.ID).Status != ticket.StatusFailed) {
			t.Errorf("a gate judged again of a ticket with no lane: %+v, %v", res, err)
		}
		if !parked && (err != nil || res.Status != ticket.StatusInReview) {
			t.Errorf("a gate judged again of a lane's holder: %+v, %v", res, err)
		}
	}
}

// A ticket closed or parked while its run goes on this machine keeps the lane
// until the run lets go of the ticket's lock, by a lock that is held and by one
// that cannot be looked at; and the lock of a ticket that has claimed nothing,
// held or out of reach, keeps none.
func TestALaneIsHeldUntilTheRunOfAClosedTicketLetsGoOfItsLock(t *testing.T) {
	t.Parallel()
	const other = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e55"
	for _, c := range []struct {
		status, look, want string
	}{
		{ticket.StatusDone, "held", "while its run still goes on this machine (run " + other},
		{ticket.StatusBacklog, "held", "while its run still goes on this machine (run " + other},
		{ticket.StatusDone, "not known", "whether its run still goes on this machine could not be told"},
		{ticket.StatusBacklog, "not known", "whether its run still goes on this machine could not be told"},
		{ticket.StatusReady, "held", ""},
		{ticket.StatusReady, "not known", ""},
	} {
		s := newScratch(t, nil)
		s.onOneRepository()
		var web *ticket.Ticket
		if c.status == ticket.StatusReady {
			var err error
			if web, err = s.svc.Create(t.Context(), ticket.Ticket{To: "web", Title: "web's work", Body: goodBody, Level: 2}); err != nil {
				t.Fatal(err)
			}
		} else {
			web = s.webLeftAt(c.status)
		}
		path := s.p.TicketLock("proj", web.ID)
		release, err := acquireTicketLock(s.p, "proj", web.ID, other, false)
		if err != nil {
			t.Fatal(err)
		}
		if c.look == "not known" {
			release()
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			release = func() { _ = os.Chmod(path, 0o600) }
		}
		tk := s.ticket(goodBody)
		err = s.driver.laneFor(s.svc, tk)
		if (err == nil) != (c.want == "") || err != nil && (!strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "ticket "+web.ID+" of builder web, which is "+c.status)) {
			t.Errorf("%s, its lock %s: %v; want %q", c.status, c.look, err, c.want)
		}
		frees := map[string]string{"held": "wait for the run of ticket ", "not known": "mend what keeps saasy from reading the lock of ticket "}[c.look]
		if err != nil && (!strings.Contains(cli.ValuesOf(err).Hint, frees+web.ID) || strings.Contains(cli.ValuesOf(err).Hint, "ticket close")) {
			t.Errorf("%s, its lock %s: the hint is %q", c.status, c.look, cli.ValuesOf(err).Hint)
		}
		release()
		if err := s.driver.laneFor(s.svc, tk); err != nil {
			t.Errorf("%s, its lock let go of: %v", c.status, err)
		}
	}
}

// Where the number of lanes is lowered below those held, no ticket that holds
// none is given one until fewer are held than there are, and each that holds
// one passes meanwhile.
func TestALoweredNumberOfLanesStopsNoHolder(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.onOneRepository()
	first, second, third := s.webLeftAt(ticket.StatusFailed), s.webLeftAt(ticket.StatusInReview), s.ticket(goodBody)
	lanes := func(n int) {
		for _, name := range []string{"api", "web"} {
			b := s.driver.Charter.Builders[name]
			b.MaxBuilderLanesPerRepo = n
			s.driver.Charter.Builders[name] = b
		}
	}
	given := func(tk *ticket.Ticket) bool {
		t.Helper()
		err := s.driver.laneFor(s.svc, s.read(tk.ID))
		var full *LanesFullError
		if err != nil && !errors.As(err, &full) {
			t.Fatal(err)
		}
		return err == nil
	}
	lanes(3)
	if !given(third) {
		t.Error("the third of three lanes was not given")
	}
	lanes(1)
	for _, held := range []*ticket.Ticket{first, second} {
		if !given(held) {
			t.Errorf("a holder's later run was refused, its ticket %s", held.Status)
		}
		if given(third) {
			t.Errorf("a lane was given with %s and its like holding one of 1", held.Status)
		}
		if _, err := s.svc.SetStatus(t.Context(), held.ID, ticket.StatusDone); err != nil {
			t.Fatal(err)
		}
	}
	if !given(third) {
		t.Error("the one lane was not given once no ticket held it")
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
	// at its claim, the first's being in the records (LaneFor): the ticket of
	// api's is parked first, since one that holds the lane keeps web's out
	// before its setup.
	for _, status := range []string{ticket.StatusBacklog, ticket.StatusReady} {
		if _, err := s.svc.SetStatus(t.Context(), tk.ID, status); err != nil {
			t.Fatal(err)
		}
	}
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
				look := LookAtLock(s.p.CheckoutLock("proj", repo))
				mu.Lock()
				steps = append(steps, fmt.Sprintf("%s|%s|%v", run, name, look.State == LookHeld && look.Err == nil))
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

// The count of the lanes held passes over the run's own ticket alone, not its
// Builder's other tickets: a ticket of api's claimed in the records refuses a
// run of api's other ticket, naming it; the run's refusal is a LanesFullError,
// which the command exits BusyExit for.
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
	var full *LanesFullError
	var exit *cli.Exit
	if !errors.As(err, &full) || !strings.Contains(err.Error(), "ticket "+claimed.ID+" of builder api, which is claimed") || res.Status != "" || s.session.launched != 0 {
		t.Errorf("a run beside its Builder's other ticket claimed: %+v, %v", res, err)
	}
	if !errors.As(refusal(err), &exit) || exit.Code != BusyExit {
		t.Errorf("the command's error: %v", refusal(err))
	}
	if err := s.driver.laneFor(s.svc, s.read(claimed.ID)); err != nil {
		t.Errorf("the ticket that is claimed is refused for itself: %v", err)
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
	if v.Code != "repo-builder-lanes-full" || !strings.Contains(v.Message, "ticket "+going.ID+" of builder web, which is claimed") || !strings.HasSuffix(v.Message, "Nothing was claimed") || !strings.Contains(v.Hint, "start ticket "+tk.ID+" again") {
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
		if look := LookAtLock(s.p.CheckoutLock("proj", repo)); look.State != LookFree {
			t.Errorf("the checkout's lock is held during the session: %+v", look)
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

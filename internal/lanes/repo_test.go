package lanes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The lanes of a repository as a run asks for one, over records with no git.

// world is a project's records and its charter, whose Builders api and web are
// on one repository.
type world struct {
	t     *testing.T
	p     config.Paths
	svc   *ticket.Service
	ch    *charter.Charter
	index string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	p := config.Paths{Root: t.TempDir()}
	index := filepath.Join(t.TempDir(), "index.db")
	ix, err := ticket.OpenIndex(index)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	on := config.Builder{Remote: "https://example.com/acme/shop.git"}
	ch := &charter.Charter{Project: "proj", Builders: config.Builders{"api": on, "web": on}}
	svc := &ticket.Service{Project: "proj", Prefix: "sv", Store: ticket.Store{Dir: p.Records("proj")}, Index: ix, Actor: "mayor", Machine: "host-a", Builders: ch.Builders.Names()}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	return &world{t, p, svc, ch, index}
}

func (w *world) file(builder string) *ticket.Ticket {
	w.t.Helper()
	tk, err := w.svc.Create(w.t.Context(), ticket.Ticket{To: builder, Title: builder + "'s work"})
	if err != nil {
		w.t.Fatal(err)
	}
	return tk
}

// webLeftAt files a ticket of web's, has a run claim it and bring it to its gate,
// as a real run's records do, and moves it to status with what the claim gave it.
func (w *world) webLeftAt(status string) *ticket.Ticket {
	w.t.Helper()
	const run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e51"
	tk := w.file("web")
	rec := &ticket.RunRecord{RunID: run, Ticket: tk.ID, RunEntry: ticket.BuilderEntry("", config.VendorClaudeCode, "claude-opus-5-5", "high"), Attempt: ticket.AttemptFirst, StartedAt: time.Now(),
		BuilderPart: ticket.BuilderPart{Builder: "web", Gate: []ticket.GateResult{}}}
	var err error
	from := ticket.StatusReady
	for _, to := range []string{ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying} {
		if _, err = w.svc.As(config.ActorSaasy, run).Transition(w.t.Context(), tk.ID, []string{from}, to, "", rec); err != nil {
			w.t.Fatal(err)
		}
		from = to
	}
	if tk, err = w.svc.Update(w.t.Context(), tk.ID, "a hand write", func(x *ticket.Ticket) error { x.Status = status; return nil }); err != nil {
		w.t.Fatal(err)
	}
	return tk
}

// asks is what a run of ticket id is answered that asks for a lane.
func (w *world) asks(id string) error {
	w.t.Helper()
	tk, err := w.svc.Store.ReadTicket(id)
	if err != nil {
		w.t.Fatal(err)
	}
	return For(w.p, w.svc, w.ch, tk, locks.Wait)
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
		w := newWorld(t)
		var web *ticket.Ticket
		if c.status == ticket.StatusReady {
			web = w.file("web")
		} else {
			web = w.webLeftAt(c.status)
		}
		path := w.p.TicketLock("proj", web.ID)
		lock, _, err := locks.Take(path, "the lock", func(string) bool { return false })
		if err == nil {
			err = locks.Write(lock, "run "+other+", process 4242, since 2026-10-11T09:30:00Z\n")
		}
		if err != nil {
			t.Fatal(err)
		}
		release := func() { _ = lock.Close() }
		if c.look == "not known" {
			release()
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			release = func() { _ = os.Chmod(path, 0o600) }
		}
		tk := w.file("api")
		err = w.asks(tk.ID)
		if (err == nil) != (c.want == "") || err != nil && (!strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "ticket "+web.ID+" of builder web, which is "+c.status)) {
			t.Errorf("%s, its lock %s: %v; want %q", c.status, c.look, err, c.want)
		}
		frees := map[string]string{"held": "wait for the run of ticket ", "not known": "mend what keeps saasy from reading the lock of ticket "}[c.look]
		if err != nil && (!strings.Contains(cli.ValuesOf(err).Hint, frees+web.ID) || strings.Contains(cli.ValuesOf(err).Hint, "ticket close") || strings.Contains(cli.ValuesOf(err).Hint, "wait for") != (c.look == "held")) {
			t.Errorf("%s, its lock %s: the hint is %q", c.status, c.look, cli.ValuesOf(err).Hint)
		}
		release()
		if err := w.asks(tk.ID); err != nil {
			t.Errorf("%s, its lock let go of: %v", c.status, err)
		}
	}
}

// A run refused for a full repository is told what frees the lane where its
// holder stands: a parking exactly where a person can park the holder, and at any
// other status what comes first.
func TestAFullRepositorysHintNamesAParkingOnlyWhereItIsTaken(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status string
		rounds int
		first  string
	}{
		{ticket.StatusReady, 1, "merge the pull request of ticket "},
		{ticket.StatusClaimed, 1, "wait for the run of ticket "},
		{ticket.StatusInProgress, 1, "wait for the run of ticket "},
		{ticket.StatusVerifying, 1, "wait for the run of ticket "},
		{ticket.StatusInReview, 1, "merge the pull request of ticket "},
		{ticket.StatusChangesRequested, 1, "merge the pull request of ticket "},
		{ticket.StatusBlocked, 1, "merge the pull request of ticket "},
		{ticket.StatusBlocked, config.DefaultRoundsBeforeApproval + 1, "merge the pull request of ticket "},
		{ticket.StatusFailed, 1, "merge the pull request of ticket "},
	} {
		w := newWorld(t)
		holder := w.webLeftAt(c.status)
		if _, err := w.svc.Update(t.Context(), holder.ID, "rounds", func(x *ticket.Ticket) error { x.Rounds = c.rounds; return nil }); err != nil {
			t.Fatal(err)
		}
		hint := cli.ValuesOf(w.asks(w.file("api").ID)).Hint
		if !strings.HasPrefix(hint, "to free one, "+c.first+holder.ID) || !strings.Contains(hint, "`saasy ticket close "+holder.ID+"`") {
			t.Errorf("%s at round %d: the hint is %q", c.status, c.rounds, hint)
		}
		waits := c.rounds > config.DefaultRoundsBeforeApproval
		if approves := strings.Contains(hint, "`saasy ticket approve "+holder.ID+"`), which starts the round"); approves != waits {
			t.Errorf("%s at round %d, waiting for an approval %v: the hint is %q", c.status, c.rounds, waits, hint)
		}
		_, err := w.svc.SetStatus(t.Context(), holder.ID, ticket.StatusBacklog)
		if parks := strings.Contains(hint, "--status backlog") || strings.Contains(hint, "park"); parks != (err == nil) {
			t.Errorf("%s at round %d: the parking gave %v, and the hint is %q", c.status, c.rounds, err, hint)
		}
	}
}

// The end of a run that has not claimed yet frees no lane, since it claims and
// then holds one until its merge, so the hint goes on to that merge; the end of
// a run whose ticket is closed frees the lane at once.
func TestTheHintOverARunFitsWhatItsEndFrees(t *testing.T) {
	t.Parallel()
	for status, merges := range map[string]bool{ticket.StatusReady: true, ticket.StatusDone: false} {
		w := newWorld(t)
		var going *ticket.Ticket
		if status == ticket.StatusReady {
			going = w.file("web")
		} else {
			going = w.webLeftAt(status)
		}
		l, err := Of(w.p, w.svc, w.ch, "api", locks.Wait, Going{Ticket: going.ID, Builder: "web"})
		if err != nil {
			t.Fatal(err)
		}
		hint := cli.ValuesOf(l.For(w.file("api"))).Hint
		ends := "to free one, wait for the run of ticket " + going.ID + " to end"
		if !strings.HasPrefix(hint, ends) || strings.HasPrefix(hint, ends+", then merge the pull request of ticket "+going.ID) != merges || strings.Contains(hint, "`saasy ticket close "+going.ID+"`") != merges {
			t.Errorf("a run going of a ticket at %s: the hint is %q", status, hint)
		}
	}
}

// One that only looks at a repository's lanes over records that do not read is
// told what to mend; a run refused for it is told that nothing was claimed, and
// to start again.
func TestLanesThatCannotBeReadAreSaidToALookAndToARun(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tk := w.file("api")
	if err := w.svc.Index.Close(); err != nil {
		t.Fatal(err)
	}
	_, looked := Of(w.p, w.svc, w.ch, "api", locks.Wait)
	for what, c := range map[string]struct {
		err error
		run bool
	}{"a look": {looked, false}, "a run": {For(w.p, w.svc, w.ch, tk, locks.Wait), true}} {
		if c.err == nil {
			t.Fatalf("%s over an index that is closed was answered", what)
		}
		v := cli.ValuesOf(c.err)
		if v.Code != CodeRepoLanesUnread || !strings.Contains(v.Message, "example.com/acme/shop") || !strings.Contains(v.Hint, "mend") || strings.Contains(v.Message, "Nothing was claimed") != c.run || strings.Contains(v.Hint, "start the run again") != c.run {
			t.Errorf("%s: %+v", what, v)
		}
	}
}

// Where the number of lanes is lowered below those held, no ticket that holds
// none is given one until fewer are held than there are, and each that holds
// one passes meanwhile.
func TestALoweredNumberOfLanesStopsNoHolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	first, second, third := w.webLeftAt(ticket.StatusFailed), w.webLeftAt(ticket.StatusInReview), w.file("api")
	number := func(n int) {
		for _, name := range []string{"api", "web"} {
			b := w.ch.Builders[name]
			b.MaxBuilderLanesPerRepo = n
			w.ch.Builders[name] = b
		}
	}
	given := func(tk *ticket.Ticket) bool {
		t.Helper()
		err := w.asks(tk.ID)
		var full *FullError
		if err != nil && !errors.As(err, &full) {
			t.Fatal(err)
		}
		return err == nil
	}
	number(3)
	if !given(third) {
		t.Error("the third of three lanes was not given")
	}
	number(1)
	for _, held := range []*ticket.Ticket{first, second} {
		if !given(held) {
			t.Errorf("a holder's later run was refused, its ticket %s", held.Status)
		}
		if given(third) {
			t.Errorf("a lane was given with %s and its like holding one of 1", held.Status)
		}
		if _, err := w.svc.SetStatus(t.Context(), held.ID, ticket.StatusDone); err != nil {
			t.Fatal(err)
		}
	}
	if !given(third) {
		t.Error("the one lane was not given once no ticket held it")
	}
}

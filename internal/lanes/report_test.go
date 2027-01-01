package lanes

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What `saasy lanes` says, over records with no git.

// seen is the report over the world's records and its machine, with two machine
// Builder lanes and one CI lane.
func (w *world) seen() report {
	r := report{Project: "proj"}
	r.seeRepos(w.t.Context(), w.p, w.svc, w.ch, nil)
	r.seeMachine(w.p, 2, 50*time.Millisecond)
	r.seeCILanes(w.p, 1, 50*time.Millisecond)
	return r
}

func said(r report) string {
	var b bytes.Buffer
	r.print(&b, cli.Palette{})
	return b.String()
}

func inJSON(t *testing.T, r report) string {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// failsFor holds the report to the codes that the command fails with.
func failsFor(t *testing.T, what string, r report, codes ...cli.ErrorCode) {
	t.Helper()
	var got []cli.ErrorCode
	for _, err := range r.errs {
		got = append(got, cli.ValuesOf(err).Code)
	}
	if !slices.Equal(got, codes) {
		t.Errorf("%s: it fails for %v, want %v", what, got, codes)
	}
}

// lineWith is the one line of text that holds each of parts, "" for none or
// several.
func lineWith(text string, parts ...string) string {
	var found []string
	for _, line := range strings.Split(text, "\n") {
		if !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(line, part) }) {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		return ""
	}
	return found[0]
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// busyWorld has every kind of thing the report shows.
type busyWorld struct {
	*world
	review, closed, urgent, plain, round, waits, unread, conflict, gone, elsewhere *ticket.Ticket
	other                                                                          *ticket.Ticket // the dependency that is not done
}

func newBusyWorld(t *testing.T) *busyWorld {
	w := &busyWorld{world: newWorld(t)}
	w.ch.Builders["tool"] = config.Builder{Remote: "https://example.com/acme/tool.git"}
	w.svc.Builders = append(w.ch.Builders.Names(), "gone")
	file := func(tk ticket.Ticket) *ticket.Ticket {
		t.Helper()
		tk.Title = "work"
		filed, err := w.svc.Create(t.Context(), tk)
		w.must(err)
		return filed
	}
	w.review = w.webLeftAt(ticket.StatusInReview)
	w.closed = w.webLeftAt(ticket.StatusDone)
	lock, _, err := locks.Take(w.p.TicketLock("proj", w.closed.ID), "the lock", func(string) bool { return false })
	w.must(err)
	t.Cleanup(func() { lock.Close() })
	w.must(locks.Write(lock, "run 0b5c1c9e, process 4242\n"))
	w.plain = file(ticket.Ticket{To: "api"})
	w.urgent = file(ticket.Ticket{To: "web", Urgent: true})
	w.round = file(ticket.Ticket{To: "api", Status: ticket.StatusChangesRequested, HoldsLane: true})
	w.other = file(ticket.Ticket{To: "tool", Status: ticket.StatusBacklog})
	w.waits = file(ticket.Ticket{To: "api", DependsOn: []string{w.other.ID}})
	missing := file(ticket.Ticket{To: "tool", Status: ticket.StatusBacklog})
	w.unread = file(ticket.Ticket{To: "web", DependsOn: []string{missing.ID}})
	w.must(w.svc.Index.Delete("proj", missing.ID))
	w.conflict = file(ticket.Ticket{To: "web"})
	w.must(w.svc.Index.SetConflict("proj", w.conflict.ID, true))
	w.gone = file(ticket.Ticket{To: "gone"})
	w.elsewhere = file(ticket.Ticket{To: "tool"})
	return w
}

func TestTheReportShowsEachRepositorysHoldersAndItsQueue(t *testing.T) {
	w := newBusyWorld(t)
	r := w.seen()
	if len(r.errs) != 0 || len(r.Repos) != 2 {
		t.Fatalf("the report: %+v", r)
	}
	shop, tool := r.Repos[0], r.Repos[1]
	if shop.Repository != "example.com/acme/shop" || !slices.Equal(shop.Builders, []string{"api", "web"}) || shop.Number != 1 || tool.Repository != "example.com/acme/tool" {
		t.Errorf("the repositories: %+v", r.Repos)
	}
	whys := map[string]HolderWhy{}
	for _, h := range shop.Held {
		whys[h.Ticket] = h.Why
	}
	if len(shop.Held) != 3 || whys[w.review.ID] != "" || whys[w.round.ID] != "" || whys[w.closed.ID] != HeldByLeftRun {
		t.Errorf("who holds a lane: %+v", shop.Held)
	}
	var queue []string
	for _, x := range shop.Waiting {
		queue = append(queue, x.Ticket)
	}
	if want := []string{w.round.ID, w.urgent.ID, w.plain.ID}; !slices.Equal(queue, want) || !shop.Waiting[0].HoldsLane || shop.Waiting[1].HoldsLane {
		t.Errorf("the queue: %+v, want %v", shop.Waiting, want)
	}
	if len(tool.Held) != 0 || len(tool.Waiting) != 1 || tool.Waiting[0].Ticket != w.elsewhere.ID {
		t.Errorf("the other repository: %+v", tool)
	}
	if len(shop.LeftOut) != 3 || len(r.OnNoRepo) != 1 || r.OnNoRepo[0].Ticket != w.gone.ID {
		t.Errorf("left out: %+v, on no repository %+v", shop.LeftOut, r.OnNoRepo)
	}

	text := said(r)
	for what, c := range map[string]struct{ parts, facts []string }{
		"the repository":                      {[]string{"example.com/acme/shop"}, []string{"1 repo Builder lane, 3 held", "builders api, web"}},
		"a holder by the records":             {[]string{"held", w.review.ID}, []string{"builder web", "in_review"}},
		"a holder closed while its run goes":  {[]string{"held", w.closed.ID}, []string{"builder web", "done", "its run still goes on this machine", "process 4242"}},
		"the first that waits":                {[]string{"waits 1", w.round.ID}, []string{"builder api", "changes_requested", "holds a repo Builder lane already"}},
		"the second":                          {[]string{"waits 2", w.urgent.ID}, []string{"builder web", "ready"}},
		"the third":                           {[]string{"waits 3", w.plain.ID}, []string{"builder api", "ready"}},
		"one whose dependency is not done":    {[]string{"left out", w.waits.ID}, []string{"ticket " + w.other.ID, "backlog"}},
		"one whose dependency cannot be read": {[]string{"left out", w.unread.ID}, []string{"could not be read"}},
		"one in conflict":                     {[]string{"left out", w.conflict.ID}, []string{"in conflict"}},
		"one of no registered builder":        {[]string{"left out", w.gone.ID}, []string{"builder gone"}},
	} {
		if line := lineWith(text, c.parts...); line == "" {
			t.Errorf("%s has no line of its own:\n%s", what, text)
		} else {
			testutil.SaysEach(t, what, line, c.facts...)
		}
	}
}

// A place's line may hold any character, and one that names nobody is of an
// unknown run.
func TestTheReportShowsTheMachinesLanesWithNothingATerminalActsOn(t *testing.T) {
	w := newWorld(t)
	if r := w.seen(); r.Machine.Number != 2 || r.Machine.Held == nil || len(r.Machine.Held) != 0 {
		t.Errorf("before any was taken: %+v", r.Machine)
	}
	since := time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)
	for _, says := range []PlaceHolder{
		{Project: "shop", Ticket: "ex-1111111", PID: 4242, Since: since},
		{Project: "\x1b[2Jcleared", Ticket: "ex-2222222" + string(rune(0x202e)), PID: 4343, Since: since},
		{Project: "of two words", Ticket: "ex-3333333", PID: 4444, Since: since},
	} {
		place, err := TakePlace(w.p, PlacesWait, says, nil)
		w.must(err)
		defer place.Close()
	}
	r := w.seen()
	if held := r.Machine.Held; len(held) != 3 || held[0] != (machineLaneReport{Project: "shop", Ticket: "ex-1111111", Process: 4242, Since: since}) || held[1].Process != 4343 || !held[2].UnknownRun || held[2].Ticket != "" {
		t.Errorf("the machine's: %+v", held)
	}
	text := said(r)
	for _, c := range text {
		if c != '\n' && cli.Unseen(c) {
			t.Errorf("the report holds %U:\n%q", c, text)
		}
	}
	testutil.SaysEach(t, "the report", text, "2 machine Builder lanes, 3 held", "project shop, ticket ex-1111111, process 4242, since 2026-10-11T09:30:00Z", "cleared", "ex-2222222", "process 4343", "by an unknown run")
}

// The three kinds each have a heading, and no text or key says "lanes" for one of
// them alone, whether they are known or not, nor does the help, nor what
// `saasy lanes set` says.
func TestNothingTheReportPrintsSaysLanesOfOneKindAlone(t *testing.T) {
	asNoRoot(t)
	w := newBusyWorld(t)
	place, err := TakePlace(w.p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	w.must(err)
	defer place.Close()
	lane, _ := take(t, ciTurn(w.p, CIRealRun, "ex-1111111"), 1)
	defer lane.Close()
	waits := ciTurn(w.p, CIShadow, "ex-2222222")
	take(t, waits, 1)
	known := w.seen()
	w.must(w.svc.Index.Close())
	modes(t, 0, w.p.RunPlacesLock(), w.p.CILanesLock())
	unknown := w.seen()
	modes(t, 0o600, w.p.CILanesLock())
	w.must(errors.Join(waits.Leave(), lane.Close()))
	every, _ := takeEvery(t, w.p)
	defer every.Close()
	noCharter := report{Project: "proj"}
	noCharter.seeRepos(t.Context(), w.p, nil, nil, errors.New("the charter does not read"))
	noCharter.seeCILanes(w.p, 2, PlacesWait)
	if len(known.errs) != 0 || len(unknown.errs) != 3 || len(noCharter.errs) != 1 || len(known.CI.Waiting) != 1 || noCharter.CI.Check == nil {
		t.Fatalf("the reports' errors: %v; %v; %v; the CI lanes %+v; %+v", known.errs, unknown.errs, noCharter.errs, known.CI, noCharter.CI)
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	inSession := w.seen()
	of := regexp.MustCompile(`Builder lanes per (repo|machine)|(repo|machine) Builder lane|max_builder_lanes_per_(repo|machine)|each Builder lane|saasy lanes|builder_lanes_per_(repo|machine)|repo_builder_lane|repo-builder-lanes-unreadable|CI lane|(max_|every_)?ci_lane|ci-lanes`)
	texts := map[string]string{"the help": lanesHelp, "the help of set": lanesSetHelp, "the summary of set": newSetCmd(nil).Short}
	for _, s := range laneSettings {
		for _, written := range []bool{true, false} {
			texts[fmt.Sprintf("set of %s, written %v", s.key, written)] = s.said(cli.Palette{}, setResult{Setting: s.key, Was: 1, Now: 2, Written: written})
		}
	}
	_, _, fromSession := askedFor("max_ci_lanes_per_machine", "2")
	t.Setenv(config.EnvSession, "")
	refusals := map[string]error{"from a session": fromSession}
	for name, args := range map[string][2]string{"an unknown setting": {"of_none", "2"}, "the repository's": {"max_builder_lanes_per_repo", "2"}, "no number": {"max_ci_lanes_per_machine", "two"}, "too large": {"max_builder_lanes_per_machine", "99999999999999999999"}} {
		_, _, refusals[name] = askedFor(args[0], args[1])
	}
	for name, refused := range refusals {
		if refused == nil {
			t.Fatalf("set is not refused: %s", name)
		}
		texts["the refusal of set, "+name] = refused.Error()
	}
	for name, r := range map[string]report{"known": known, "not known": unknown, "with no charter": noCharter, "from the Architect's session": inSession} {
		text := said(r)
		if repo, machine, ci := strings.Index(text, "Builder lanes per repo\n"), strings.Index(text, "Builder lanes per machine\n"), strings.Index(text, "\nCI lanes per machine\n"); repo < 0 || machine < repo || ci < machine {
			t.Errorf("%s: the three headings are not there in their order:\n%s", name, text)
		}
		texts[name], texts[name+", --json"] = text, inJSON(t, r)
	}
	for name, text := range texts {
		// The temporary folder's path has this test's name in it.
		text = strings.ReplaceAll(text, w.p.Root, "")
		if rest := of.ReplaceAllString(strings.Join(strings.Fields(text), " "), ""); strings.Contains(strings.ToLower(rest), "lane") {
			t.Errorf("%s says lanes and not which:\n%s", name, rest)
		}
	}
}

// What cannot be looked at is said in its place, its lists null and not empty,
// with what is known beside it, and the command fails for it.
func TestWhatCannotBeLookedAtIsSaidInItsPlaceBesideTheRest(t *testing.T) {
	asNoRoot(t)
	w := newBusyWorld(t)
	place, err := TakePlace(w.p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	w.must(err)
	defer place.Close()

	modes(t, 0, w.p.RunPlacesLock())
	r := w.seen()
	failsFor(t, "the machine's out of reach", r, CodeRunPlaceUnreadable)
	if r.Machine.Held != nil || r.Machine.Unread == nil || r.Machine.Number != 2 || len(r.Repos) != 2 || len(r.Repos[0].Held) != 3 {
		t.Errorf("the machine's out of reach: %+v", r)
	}
	testutil.SaysEach(t, "the machine's out of reach", said(r), w.review.ID, "2 machine Builder lanes", "not known: ", "permission denied", "mend what keeps saasy from reading it")
	modes(t, 0o600, w.p.RunPlacesLock())

	count, _, err := locks.Take(w.p.RunPlacesLock(), "the lock", func(string) bool { return false })
	w.must(err)
	r = w.seen()
	failsFor(t, "the machine's count held on and on", r, CodeMachineLanesNotCounted)
	testutil.SaysEach(t, "the machine's count held on and on", said(r), "not known: ", "run `saasy lanes` again")
	count.Close()

	// A charter's refusal is several lines, which stay lines, none of them
	// where the report's own begin.
	r = report{Project: "proj"}
	r.seeRepos(t.Context(), w.p, nil, nil, errors.New("the charter does not check:\n  one problem\nmend \x1b[2Jit"))
	r.seeMachine(w.p, 2, PlacesWait)
	failsFor(t, "the charter out of reach", r, CodeRepoLanesUnread)
	if r.Repos != nil || r.OnNoRepo != nil || r.ReposUnread == nil || r.TicketsUnread != nil {
		t.Errorf("the charter out of reach: %+v", r)
	}
	testutil.SaysEach(t, "the charter out of reach", said(r), "\n  not known: the project's repositories could not be read: the charter does not check:\n          one problem\n        mend \\u{001b}[2Jit; mend what keeps", "ticket ex-1111111")
}

// A failure stands where it is and is said once: one of the project's tickets at
// the top, whatever the charter registers, with each repository's number still
// shown; and one of a repository's holders at that repository, beside its queue.
func TestAFailureIsSaidOnceWhereItIs(t *testing.T) {
	const once = "the project's tickets could not be read"
	for name, repos := range map[string]int{"two repositories": 2, "no Builder in the charter": 0} {
		w := newBusyWorld(t)
		if repos == 0 {
			w.ch.Builders = config.Builders{}
		}
		w.must(w.svc.Index.Close())
		r := w.seen()
		failsFor(t, name, r, CodeRepoLanesUnread)
		if len(r.Repos) != repos || r.Repos == nil || r.TicketsUnread == nil || r.ReposUnread != nil || r.OnNoRepo != nil {
			t.Errorf("%s: %+v", name, r)
		}
		for _, repo := range r.Repos {
			if repo.Held != nil || repo.Waiting != nil || repo.LeftOut != nil || repo.Unread != nil || repo.Number != 1 {
				t.Errorf("%s: %+v", name, repo)
			}
		}
		text, raw := said(r), inJSON(t, r)
		if strings.Count(text, once) != 1 || strings.Count(raw, once) != 1 || !strings.Contains(raw, `"tickets_unread":{"code":"`+string(CodeRepoLanesUnread)) {
			t.Errorf("%s: the failure is not said once:\n%s\n%s", name, text, raw)
		}
		if strings.Contains(text, "nothing") || strings.Contains(text, "repo Builder lane, ") || strings.Count(text, "1 repo Builder lane") != repos {
			t.Errorf("%s: what is not known is said to be nothing, or a number is gone:\n%s", name, text)
		}
	}

	w := newBusyWorld(t)
	unreadable := w.webLeftAt(ticket.StatusDone)
	db, err := sql.Open("sqlite", w.index)
	w.must(err)
	defer db.Close()
	_, err = db.Exec(`UPDATE tickets SET json = '{"id": 1}' WHERE id = ?`, unreadable.ID)
	w.must(err)
	r := w.seen()
	failsFor(t, "one repository's holders", r, CodeRepoLanesUnread)
	shop, tool := r.Repos[0], r.Repos[1]
	if shop.Held != nil || shop.Unread == nil || len(shop.Waiting) != 3 || tool.Held == nil || tool.Unread != nil || r.TicketsUnread != nil || r.OnNoRepo == nil {
		t.Errorf("one repository's holders: %+v", r)
	}
	testutil.SaysEach(t, "one repository's holders", said(r), "held      not known: which tickets hold a repo Builder lane of example.com/acme/shop could not be read", "waits 1   "+w.round.ID)
}

// Nothing is broken where another process held the records all the while, or
// where the command was stopped, so the hint is to look again; and at any other
// failure it is to mend.
func TestAFailedReadIsMendedOnlyWhereSomethingIsBroken(t *testing.T) {
	stopped, stop := context.WithCancel(t.Context())
	stop()
	for name, c := range map[string]struct {
		ctx  context.Context
		err  error
		hint string
	}{
		"another process held the records": {t.Context(), fmt.Errorf("around: %w", &ticket.LockTimeoutError{Project: "proj", Wait: time.Minute}), "run `saasy lanes` again"},
		"the command was stopped":          {stopped, errors.New("signal: killed"), "run `saasy lanes` again"},
		"the records do not read":          {t.Context(), errors.New("no such table"), "mend what keeps saasy from reading it"},
	} {
		w := newWorld(t)
		noCharter, noTickets := report{}, report{}
		noCharter.seeRepos(c.ctx, w.p, nil, nil, c.err)
		noTickets.seeRepos(c.ctx, w.p, nil, w.ch, c.err)
		if noCharter.ReposUnread == nil || noTickets.TicketsUnread == nil {
			t.Fatalf("%s: %+v; %+v", name, noCharter, noTickets)
		}
		if a, b := noCharter.ReposUnread.Hint, noTickets.TicketsUnread.Hint; a != c.hint || b != c.hint {
			t.Errorf("%s: the hints are %q and %q, want %q", name, a, b, c.hint)
		}
	}
}

// From the Architect's session no ticket's lock and none of the machine's files
// is looked at, whether they would open or not: the holders are by the records
// alone, both forms say so once for each of the three, and nothing fails.
func TestFromTheArchitectsSessionNoLockIsLookedAtAndNothingFails(t *testing.T) {
	asNoRoot(t)
	w := newBusyWorld(t)
	place, err := TakePlace(w.p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	w.must(err)
	defer place.Close()
	lane, _ := take(t, ciTurn(w.p, CIRealRun, "ex-2222222"), 1)
	defer lane.Close()
	if raw := inJSON(t, w.seen()); strings.Contains(raw, "not_looked_at") || !strings.Contains(raw, "ex-1111111") || !strings.Contains(raw, "ex-2222222") {
		t.Errorf("from a terminal: %s", raw)
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	closed := []string{w.p.Locks("proj"), w.p.RunPlaces()}
	t.Cleanup(func() { modes(t, 0o700, closed...) })
	for _, name := range []string{"the locks open", "the locks closed"} {
		if name == "the locks closed" {
			modes(t, 0, closed...)
		}
		r := w.seen()
		failsFor(t, name, r)
		var held []string
		for _, h := range r.Repos[0].Held {
			held = append(held, h.Ticket)
		}
		want := []string{w.review.ID, w.round.ID}
		slices.Sort(want)
		if !slices.Equal(held, want) || r.Machine.Held != nil || r.Machine.Unread != nil || r.Machine.Number != 2 {
			t.Errorf("%s: the holders %v, want %v; the machine's %+v", name, held, want, r.Machine)
		}
		if r.CI.Held != nil || r.CI.Waiting != nil || r.CI.Unread != nil || r.CI.Check != nil || r.CI.Number != 1 {
			t.Errorf("%s: the CI lanes %+v", name, r.CI)
		}
		var v struct {
			NotLookedAt string `json:"not_looked_at"`
			Machine     struct {
				Held        []json.RawMessage
				NotLookedAt string `json:"not_looked_at"`
			} `json:"builder_lanes_per_machine"`
			CI struct {
				NotLookedAt string `json:"not_looked_at"`
			} `json:"ci_lanes_per_machine"`
		}
		raw, text := inJSON(t, r), said(r)
		w.must(json.Unmarshal([]byte(raw), &v))
		repos, machine, _ := strings.Cut(text, "Builder lanes per machine\n")
		machine, ci, _ := strings.Cut(machine, "CI lanes per machine\n")
		for of, x := range map[string]struct{ said, part, what string }{
			"the tickets' locks": {v.NotLookedAt, repos, "whether a run of a closed or parked ticket still goes"},
			"the machine's":      {v.Machine.NotLookedAt, machine, "who holds a machine Builder lane"},
			"the CI lanes'":      {v.CI.NotLookedAt, ci, "who has a CI lane or waits for one"},
		} {
			testutil.SaysEach(t, name+", "+of, x.said, x.what, "is not looked at from the Architect's session", "`saasy lanes` in your own terminal says")
			if strings.Count(text, x.said) != 1 || !strings.Contains(x.part, x.said) {
				t.Errorf("%s, %s: not said once under its heading:\n%s", name, of, text)
			}
		}
		if strings.Contains(text, w.closed.ID) || !strings.Contains(machine, "2 machine Builder lanes\n") || !strings.Contains(ci, "1 CI lane\n") {
			t.Errorf("%s: a closed ticket is shown, or a number of the machine's is not:\n%s", name, text)
		}
	}
}

// A look whose answer is thrown away is a look still: from the Architect's session
// no lock's file is so much as opened, with a note and without one, where the same
// report from a terminal opens each. A pipe stands at the lock's path, since one
// that waits to write to it goes on only once somebody opens it to read.
func TestFromTheArchitectsSessionNoLocksFileIsOpened(t *testing.T) {
	w := newBusyWorld(t)
	place, err := TakePlace(w.p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	w.must(err)
	place.Close()
	lane, _ := take(t, ciTurn(w.p, CIRealRun, "ex-1111111"), 1)
	noError(t, lane.Close())
	queueDead(t, w.p)
	every, _ := takeEvery(t, w.p)
	noError(t, every.Close())
	note := entries.Reading{Note: noteWith(entries.AtWork, &entries.Work{Runs: []entries.Run{noteRun(w.closed.ID, "web")}, Machine: counts(1, 0, 0), CI: ciCounts(entries.CheckOfNobody, ciCount{}, ciCount{}, ciCount{})})}
	for name, path := range map[string]string{
		"a closed ticket's lock":                   w.p.TicketLock("proj", w.closed.ID),
		"the count of the machine Builder lanes":   w.p.RunPlacesLock(),
		"a machine Builder lane":                   w.p.RunPlace(1),
		"the count of the CI lanes":                w.p.CILanesLock(),
		"a CI lane":                                w.p.CILane(1),
		"the lock of every CI lane":                w.p.CIEveryLane(),
		"an entry in the queue of those that wait": w.p.CIQueueEntry(int(CIRealRun), 7),
	} {
		away := path + ".away"
		w.must(errors.Join(os.Rename(path, away), syscall.Mkfifo(path, 0o600)))
		opened := make(chan error, 1)
		waits := func() {
			go func() {
				f, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err == nil {
					err = f.Close()
				}
				opened <- err
			}()
		}
		// The report is made again and again, since the one that waits to write may
		// not wait yet at the first.
		opens := func(within time.Duration, looks func()) bool {
			for start := time.Now(); time.Since(start) < within; time.Sleep(time.Millisecond) {
				looks()
				select {
				case err := <-opened:
					w.must(err)
					return true
				default:
				}
			}
			return false
		}
		waits()
		t.Setenv(config.EnvSession, config.SessionArchitect)
		if opens(50*time.Millisecond, func() { w.seen(); w.inSession(note) }) {
			t.Errorf("%s was opened from the session", name)
			waits()
		}
		t.Setenv(config.EnvSession, "")
		if !opens(10*time.Second, func() { w.seen() }) {
			t.Fatalf("%s was not opened from a terminal, so nothing is shown", name)
		}
		w.must(os.Rename(away, path))
	}
}

// From a terminal a closed ticket whose lock cannot be looked at still counts as
// holding its lane, as it does for the daemon and for a run, and both forms say
// that this is why.
func TestAClosedTicketWhoseLockCannotBeReadIsShownAsHolding(t *testing.T) {
	asNoRoot(t)
	w := newBusyWorld(t)
	path := w.p.TicketLock("proj", w.closed.ID)
	modes(t, 0, path)
	r := w.seen()
	failsFor(t, "a lock out of reach", r)
	line := lineWith(said(r), "held", w.closed.ID)
	testutil.SaysEach(t, "the holder's line", line, "builder web", "done", "whether its run still goes on this machine could not be told", "permission denied")
	var v struct {
		Repos []struct {
			Held []struct{ Ticket, Why, Lock string }
		} `json:"builder_lanes_per_repo"`
	}
	raw := inJSON(t, r)
	w.must(json.Unmarshal([]byte(raw), &v))
	found := false
	for _, h := range v.Repos[0].Held {
		found = found || h.Ticket == w.closed.ID && h.Why == string(HeldByLock) && strings.Contains(h.Lock, path)
	}
	if !found || len(v.Repos[0].Held) != 3 {
		t.Errorf("--json: %s", raw)
	}
}

// A ticket whose Builder is not registered is shown with whatever else keeps it
// out of a queue, which would keep it out once the Builder is registered.
func TestATicketOnNoRepositoryIsShownWithEveryReason(t *testing.T) {
	w := newBusyWorld(t)
	file := func(deps ...string) *ticket.Ticket {
		t.Helper()
		tk, err := w.svc.Create(t.Context(), ticket.Ticket{To: "gone", Title: "work", DependsOn: deps})
		w.must(err)
		return tk
	}
	missing := w.file("tool")
	conflict, waits, unread := file(), file(w.other.ID), file(missing.ID)
	w.must(w.svc.Index.SetConflict("proj", conflict.ID, true))
	w.must(w.svc.Index.Delete("proj", missing.ID))
	r := w.seen()
	failsFor(t, "tickets on no repository", r)
	if len(r.OnNoRepo) != 4 {
		t.Fatalf("on no repository: %+v", r.OnNoRepo)
	}
	var v struct {
		OnNoRepo []map[string]json.RawMessage `json:"on_no_repo"`
	}
	w.must(json.Unmarshal([]byte(inJSON(t, r)), &v))
	text := said(r)
	for name, c := range map[string]struct {
		id, why, dependencies string
		says                  []string
	}{
		"nothing else":                        {w.gone.ID, "", "", nil},
		"a conflict":                          {conflict.ID, `"in conflict"`, "", []string{"in conflict", "`saasy ticket resolve " + conflict.ID}},
		"a dependency that is not done":       {waits.ID, `"a dependency"`, `[{"ticket":"` + w.other.ID + `","status":"backlog"}]`, []string{"waits for ticket " + w.other.ID + ", which is backlog"}},
		"a dependency that could not be read": {unread.ID, `"a dependency"`, `[{"ticket":"` + missing.ID + `","unread":{`, []string{"waits for ticket " + missing.ID + ", which could not be read ("}},
	} {
		i := slices.IndexFunc(v.OnNoRepo, func(e map[string]json.RawMessage) bool { return string(e["ticket"]) == `"`+c.id+`"` })
		if i < 0 {
			t.Errorf("%s: not in --json", name)
			continue
		}
		e := v.OnNoRepo[i]
		if string(e["why"]) != c.why || !strings.HasPrefix(string(e["dependencies"]), c.dependencies) || c.dependencies == "" && e["dependencies"] != nil {
			t.Errorf("%s: --json: why %s, dependencies %s", name, e["why"], e["dependencies"])
		}
		line := lineWith(text, "left out", c.id, "builder gone")
		testutil.SaysEach(t, name, line, append(c.says, c.id)...)
		if c.says == nil && !strings.HasSuffix(line, "ready") {
			t.Errorf("%s: %q", name, line)
		}
	}
}

// The look at the lanes makes and changes no file of theirs, where they are
// there and where they are not.
func TestTheReportMakesNoFileOfALanes(t *testing.T) {
	w := newBusyWorld(t)
	looks := func(when string) {
		t.Helper()
		before := filesUnder(t, w.p.Root)
		if r := w.seen(); len(r.errs) != 0 {
			t.Errorf("%s: %v", when, r.errs)
		}
		if changed := changedFiles(before, filesUnder(t, w.p.Root)); len(changed) != 0 {
			t.Errorf("%s: the look changed %v", when, changed)
		}
	}
	looks("no machine Builder lane and no CI lane ever taken")
	if _, err := os.Lstat(filepath.Dir(w.p.RunPlacesLock())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the folder was there, so nothing was shown: %v", err)
	}
	place, err := TakePlace(w.p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	w.must(err)
	defer place.Close()
	looks("a machine Builder lane taken, and no CI lane")
	if _, err := os.Lstat(w.p.CILanes()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the CI lanes' folder was there, so nothing was shown: %v", err)
	}
	lane, _ := take(t, ciTurn(w.p, CIRealRun, "ex-1111111"), 1)
	defer lane.Close()
	waits := ciTurn(w.p, CIShadow, "ex-2222222")
	take(t, waits, 1)
	queueDead(t, w.p)
	looks("a CI lane held, one that waits for it, and one that ended")
	noError(t, waits.Leave())
}

func TestTheHelpSaysWhatTheCommandCannotShow(t *testing.T) {
	help := strings.Join(strings.Fields(lanesHelp), " ")
	testutil.SaysEach(t, "the help", help,
		"cannot show: that a run which the daemon has started and that has not claimed its ticket yet is about to take its repository's repo Builder lane",
		"its machine Builder lane is shown, and its ticket among those that wait",
		"a run of an older saasy, which holds no machine Builder lane",
		"since when a ticket holds its repo Builder lane, which no record says",
		"takes no CI lane", "place in the queue could not be written",
		"the tickets' locks and those files are closed", "looks at none of them",
		"CI lanes cannot be looked at", "exits 1",
		`"CI lanes per machine"`, "max_ci_lanes_per_machine",
		"a real run's before a shadow's", "the first to come first", "since when it waits", "for how long",
		"the night's check of merged tests has every one")
}

package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The poll of the open pull requests: at each tick, after the Architect's
// records are taken and before the pick, under the project's pause and the
// vendor hold too, since a merge is a fact about the host and nothing is
// launched here. The hosts table is read again from the machine's config.
// Every task at in_review or changes_requested whose latest run, by its
// comments and by its newest record in the records' run files alike, names a
// pull request on its Builder's repository, by the rule `saasy review` holds
// a ticket's pull request to as well (ticket.LatestPull), is asked of its
// host, at most once in pollEvery a pull request however many tickets name
// it, or at each tick once it has settled while a run of its ticket goes
// here, and its answer judged for each of them on its own; and once the host
// answers its head as the ticket's own branch, the record's, in the pull
// request's own repository, a merge moves the ticket to done, a close without merging to failed, and the first review after the
// ticket's mark that requests changes, from an author the host confirms holds
// write or more, who is not the run's own login, and who is among the
// Builder's reviewers when the charter names any, moves a ticket at in_review
// to changes_requested, starting its next round, its rounds raised by one and
// the runs of its round counted again; a round past the rounds of its
// Builder that start on their own, unapproved, waits for the Chief instead,
// the ticket written blocked in the same write. Every other
// review is passed over; the mark moves to each review read up to and
// including the one acted on, and not at all while the ticket waits at
// changes_requested, so that it names the review the round answers
// (judgeReviews); a mark that names no review of the pull request is cleared
// (clearMark), at either status. A ticket blocked waiting for the Chief's
// approval is watched for a merge or a close, no review read on it for a
// round. A failed, a ready, or any other blocked ticket that holds its
// repository's lane is watched for them too, since the lane waits on them, and
// for nothing else (watch.rests), but a close leaves a ticket that a person made
// ready. A merge or a close moves no ticket while a run of it goes here. On
// the answer of an open pull request, once the reviews read on it
// have gone to judgeReviews, or on a blocked ticket's with none read, the
// Architect's request for changes the ticket holds is posted under saasy's
// reviewer App where the charter allows, or said to wait (post.go); a
// request whose post began is first looked for among the pull request's
// reviews read whole, a blocked ticket's too. No answer whose reviews could
// not be read, are for a person, or have lost the mark reaches the post. The
// App's post of the ticket's request starts a round as a person's review
// would. After the request, and never on a blocked ticket's answer, the
// charter's approver is asked for their review where the Architect has said
// that the pull request is ready to merge, but only on an answer whose reviews
// were all judged and that nothing came of (onAnswer, mergeask.go). Once they
// have approved it, and everything else that a merge is held to holds, the
// pull request is merged (mergepull.go). That moves no ticket: the ask of the
// pull request right after it does, or the next one, and a merge that saasy
// may have made is checked before its ticket is done (mergecheck.go).
// Each write is made only while the ticket stands where the poll read it,
// that run still its latest by its comments, and the whole poll, its writes
// with it, is held to pollBound. A ticket at changes_requested waits there
// for its round, which claims it from there, or, with the runs of its round
// at their limit, writes blocked in place of its claim; where the round is
// refused before its claim, the ticket says why and the round is tried again by
// itself (refused.go), until a person's --status in_review or a close ends that.

// pollEvery is how often one pull request is asked at most: a tick is a
// minute, and a review takes longer than that to write.
const pollEvery = 5 * time.Minute

// pollBound bounds one tick's poll, its requests and its writes to the
// records alike, so that the tick goes on to the backstop and the lease in
// time; the pull requests left when it runs out are asked at the next tick.
// A variable for the tests, as sessionGrace is.
var pollBound = 2 * time.Minute

// poller is the poll's memory, this daemon's alone, which the tick's
// goroutine alone reads and writes.
type poller struct {
	// Each failed check holds starts and approvals until it is settled.
	mergeHolds map[string]*mergeHold
	// hosts is the hosts table the poll goes by: the last read from the
	// config, or the start's.
	hosts map[string]config.Host
	// adapters are the adapters made, by host, each kept with the entry it
	// was made from while the entry is unchanged, so that an App's kept
	// tokens live across ticks.
	adapters map[string]keptHost
	// polled is when each pull request was last asked, by its URL; throttled
	// is when each host may be asked again after it said its rate limit was
	// reached.
	polled    map[string]time.Time
	throttled map[string]time.Time
	// latest is each watched ticket's newest record as the records' run
	// files last said it, by ticket (watched).
	latest map[string]latestKept
	// said is what was said once of each subject, a pull request, a host, a
	// ticket, or a ticket's latest run, until it changes; configSaid and
	// charterSaid the config and the charter that did not read, as said.
	said        map[string]string
	configSaid  string
	charterSaid string
	// waiting is the last review said as passed over of each ticket that
	// waits at changes_requested for its round, by ticket (saidWaiting).
	waiting map[string]saidReview
}

// saidReview is a review saidWaiting said last: its ID, and when it was
// submitted, which tells the reviews after it once the host lists it no more.
type saidReview struct {
	id string
	at time.Time
}

// keptHost is an adapter the poll made, and the entry it was made from; the
// same adapter as what merges, nil where it cannot; and the reviewer App's
// adapter the entry names, nil where it names none or the App is unused
// (reviewerAdapter), made, kept, and dropped with it.
type keptHost struct {
	entry    config.Host
	host     codehost.Host
	merger   codehost.Merger
	reviewer codehost.Reviewer
}

// latestKept is a ticket's newest record as the records' run files said it,
// nil for none, with the ticket's version and the time they were read. Where
// the record is another Builder's than the ticket's, other is why its run is
// not one the poll acts on, by the charter as it read last
// (ticket.LatestPull.OtherBuilder), "" where it is one; and unjudged is true
// until the charter has read, so that nothing is known of it yet: the record
// is kept its five minutes all the same, and the charter alone asked again at
// the next tick. unread is why the record of the run that a lane's holder names
// as its latest cannot be read, "" for one that reads and for any other ticket.
type latestKept struct {
	version  int
	rec      *ticket.RunRecord
	read     time.Time
	other    string
	unjudged bool
	unread   string
}

// watch is a ticket the poll asks about, as the index has it, and the
// record of its latest run, which names the pull request. rests is set where
// the ticket waits for no answer on its pull request, so that its merge or its
// close alone is looked for: no review is read on it, and no request posted.
type watch struct {
	t     *ticket.Ticket
	rec   *ticket.RunRecord
	rests bool
}

// pollTick is what one tick's poll asks once and goes by for every pull
// request: when the tick began, the run's own login on each host, or why the
// host did not say, the charter, nil when it did not read, and the hosts
// that answered with a throttle in this tick, which are asked nothing more
// in it.
type pollTick struct {
	at          time.Time
	logins      map[string]hostLogin
	charter     *charter.Charter
	charterRead bool
	held        map[string]bool
}

// poll is the tick's poll of the open pull requests, held whole to
// pollBound. Nothing here ends the daemon: what fails is said, once until it
// changes, and asked again at a later tick.
func (s *server) poll(ctx context.Context) {
	p := &s.polls
	if p.said == nil {
		p.adapters, p.polled, p.throttled, p.said, p.latest = map[string]keptHost{}, map[string]time.Time{}, map[string]time.Time{}, map[string]string{}, map[string]latestKept{}
		p.waiting = map[string]saidReview{}
	}
	// The tick's start, from which a throttle is held to the next tick; now
	// for a poll asked outside a tick.
	tick := &pollTick{at: s.now(), logins: map[string]hostLogin{}, held: map[string]bool{}}
	if !s.tickAt.IsZero() && s.tickAt.Before(tick.at) {
		tick.at = s.tickAt
	}
	ctx, cancel := context.WithTimeout(ctx, pollBound)
	defer cancel()
	pauseCtx := ctx
	for _, h := range p.mergeHolds {
		if h.pause {
			ctx, cancel = reserveForPause(pauseCtx)
			defer cancel()
			break
		}
	}
	hosts := s.readHosts()
	watched, live, ok := s.watched(ctx, tick)
	if !ok {
		return
	}
	if len(p.mergeHolds) != 0 {
		retry := s.pendingPauses()
		defer s.retryMergePauses(pauseCtx, retry)
	}
	// What is remembered of a pull request no ticket waits on any more goes;
	// what is remembered of one whose ticket is not asked for in this tick
	// alone stays, so that it is not asked sooner whatever kept its ticket
	// back.
	for url := range p.polled {
		if !live[url] {
			delete(p.polled, url)
		}
	}
	for subject := range p.said {
		if url, ok := strings.CutPrefix(subject, "pull request "); ok && !live[url] {
			delete(p.said, subject)
		}
	}
	if len(watched) == 0 {
		return
	}
	for _, group := range byPull(watched) {
		if ctx.Err() != nil {
			s.log.Warn("the poll of the pull requests was cut short; those not asked are asked at the next tick", "bound", pollBound.String(), "why", context.Cause(ctx).Error())
			return
		}
		s.pollOne(ctx, group, hosts, tick)
	}
}

// byPull groups the watched tickets by the pull request their latest records
// name, by its URL as the records hold it, so that a pull request is asked
// once for every ticket that names it and its five minutes are its own: a
// ticket the holds leave alone, a record of its edited to name another's pull
// request, never spends them for the ticket the pull request is of, nor
// keeps it from being asked in the same tick, whatever the order of their
// IDs. Each group is in the order of its tickets' IDs, as watched gives
// them, and the groups in the order of their first.
func byPull(watched []watch) [][]watch {
	at := map[string]int{}
	var groups [][]watch
	for _, w := range watched {
		i, ok := at[w.rec.PRURL]
		if !ok {
			i = len(groups)
			at[w.rec.PRURL] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], w)
	}
	return groups
}

// readHosts reads the hosts table from the machine's config, as a run reads
// it at its start, and returns it. A change is said by the names of the
// hosts added, removed, and changed, and a removed host's adapter goes, and
// what was said of it, so that a host put back with the same fault is said
// again. A config that does not load is said once until it changes, and the
// table read last stands.
func (s *server) readHosts() map[string]config.Host {
	p := &s.polls
	cfg, err := config.Read(s.o.Paths)
	if err != nil {
		s.sayOnce(&p.configSaid, "the machine's config could not be read; the poll goes by the hosts table it read last", err.Error())
		return p.hosts
	}
	if p.configSaid != "" {
		s.log.Info("the machine's config reads again")
		p.configSaid = ""
	}
	table := cfg.CodeHosts()
	var added, removed, changed []string
	for _, name := range config.HostNames(table) {
		if was, ok := p.hosts[name]; !ok {
			added = append(added, name)
		} else if was != table[name] {
			changed = append(changed, name)
		}
	}
	for _, name := range config.HostNames(p.hosts) {
		if _, ok := table[name]; !ok {
			removed = append(removed, name)
			delete(p.adapters, name)
			delete(p.said, "host "+name)
			delete(p.said, reviewerOf+name)
		}
	}
	if len(added)+len(removed)+len(changed) > 0 {
		s.log.Info("the hosts table changed; the poll goes by it from this tick", "added", strings.Join(added, ", "), "removed", strings.Join(removed, ", "), "changed", strings.Join(changed, ", "))
	}
	p.hosts = table
	return table
}

// watched lists, by ticket, the project's tasks at in_review or
// changes_requested, or blocked waiting for the Chief's approval by their
// Builder's threshold in the tick's charter (waits), whose latest run the poll
// acts on: the run of saasy's last comment on the ticket that carries a run
// (ticket.Ticket.LatestRun, as Retry finds it, which no clock decides), while
// it is also the newest of the ticket's records in the records' run files by
// started_at (ticket.Store.LatestRun), names a pull request, and is of the
// project (ticket.LatestPull.Unheld) and of the ticket's Builder or of another
// on its repository, which the ticket was addressed to when that run built it
// (OtherBuilder). The records are the truth across machines: a pull request a
// run opened on any machine is watched, and an earlier run's is not once a
// later run of its ticket is in the records. A ticket whose two answers
// disagree, or whose latest record names no pull request, another project, or
// a Builder of no such repository, is said once by ticket until the reason
// changes, with the way out, and left alone. The run files are read once, for
// every ticket whose five minutes are up or whose version moved, and what they
// said is kept till then (poller.latest), so that a tick with nothing due
// reads none of them; and only for a ticket whose record is another Builder's
// is the charter read with them, which says who shares the repository. Where
// it does not read, which is said of the charter, that ticket's record is kept
// as read and the charter's judgement of it made again at the next tick. What
// was said of a ticket, its latest run or a write of the poll's, is forgotten
// once it leaves the watched statuses, so that it is said again if it comes
// back as it was. A waiting
// ticket whose latest record names no pull request, a hold's write in a
// claim's place, is left alone with nothing said. Beside these it lists the
// tasks at failed, ready, or blocked for any other reason that hold a repo
// Builder lane (watch.rests), by the same rule, but with nothing said of one
// whose latest record names no pull request, or one that it says has settled:
// most have none. A lane's holder whose latest record is missing or does not
// read is said, with the cause, whatever its status. Beside them it returns
// live, the pull requests that the watched statuses' tickets name, by URL, those left alone in this tick
// among them, whose memory the poll keeps; and whether the records could be
// read at all, without which nothing is known and nothing forgotten.
func (s *server) watched(ctx context.Context, tick *pollTick) (out []watch, live map[string]bool, ok bool) {
	p := &s.polls
	entries, err := s.svc.Index.List(ticket.Filter{Project: s.o.Project, Type: ticket.TypeTask})
	if err != nil {
		s.pollSay("records", "the records could not be read; no pull request is asked until they can", err.Error())
		return nil, nil, false
	}
	delete(p.said, "records")
	now := s.now()
	kept, rests := map[string]bool{}, map[string]bool{}
	var open, due []*ticket.Ticket
	for _, e := range entries {
		t := e.Ticket
		if e.Conflict || !slices.Contains(ticket.NoRunStatuses, t.Status) {
			continue
		}
		switch t.Status {
		case ticket.StatusBlocked:
			waits, known := s.waits(ctx, tick, t)
			// One the charter does not say it of is asked nothing in this tick,
			// and what is remembered of it stays for the next.
			kept[t.ID] = !known
			if !known {
				continue
			}
			rests[t.ID] = !waits
		case ticket.StatusFailed, ticket.StatusReady:
			rests[t.ID] = true
		}
		if rests[t.ID] && !t.HoldsLane {
			continue
		}
		open = append(open, t)
		if k, ok := p.latest[t.ID]; !ok || k.version != t.Version || !now.Before(k.read.Add(pollEvery)) {
			due = append(due, t)
		}
	}
	if len(due) > 0 {
		ids := make([]string, 0, len(due))
		for _, t := range due {
			ids = append(ids, t.ID)
		}
		newest := s.latestRuns(ids)
		for _, t := range due {
			rec := newest[t.ID]
			k := latestKept{version: t.Version, rec: rec, read: now, unjudged: rec != nil && rec.Builder != t.To}
			// The walk of the run files passes over a record that does not read.
			if latest := t.LatestRun(); t.HoldsLane && latest != "" && (rec == nil || rec.RunID != latest) {
				if _, err := s.svc.Store.ReadRun(latest); err != nil {
					k.unread = err.Error()
				}
			}
			p.latest[t.ID] = k
		}
	}
	for _, t := range open {
		kept[t.ID] = true
		latest, subject := p.latest[t.ID], "latest run of ticket "+t.ID
		rec := latest.rec
		if latest.unread == "" && (t.Status == ticket.StatusBlocked || rests[t.ID]) && (rec == nil || rec.PRURL == "" || rests[t.ID] && rec.PullSettled()) {
			delete(p.said, subject)
			continue
		}
		held := ticket.LatestPull{Ticket: t, Record: rec, Project: s.o.Project}
		why := held.Unheld()
		if latest.unread != "" {
			why += "; it holds its repository's lane, and that run's record cannot be read: " + latest.unread
		}
		if why == "" && latest.unjudged {
			if ch := s.tickCharter(ctx, tick); ch != nil {
				held.On = ch.Builders.OnRepository(t.To)
				latest.other, latest.unjudged = held.OtherBuilder(), false
				p.latest[t.ID] = latest
			}
		}
		if why == "" {
			why = latest.other
		}
		if why != "" {
			s.sayNotActedOn(t.ID, why)
			continue
		}
		if latest.unjudged {
			continue
		}
		delete(p.said, subject)
		if rec != nil {
			out = append(out, watch{t: t, rec: rec, rests: rests[t.ID]})
		}
	}
	live = map[string]bool{}
	for id, k := range p.latest {
		if kept[id] && k.rec != nil {
			live[k.rec.PRURL] = true
		}
		if !kept[id] {
			delete(p.latest, id)
			delete(p.said, "latest run of ticket "+id)
			delete(p.said, "ticket "+id)
			delete(p.said, "mark of ticket "+id)
			delete(p.said, "repository of ticket "+id)
			delete(p.said, "head of ticket "+id)
			delete(p.said, requestOf+id)
			delete(p.said, mergeAskOf+id)
			delete(p.said, "merge pause of "+id)
			delete(p.said, "merge record of "+id)
			delete(p.waiting, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].t.ID < out[j].t.ID })
	return out, live, true
}

// sayNotActedOn says once of ticket id, until it changes, why its latest run
// is not one the poll acts on (ticket.LatestPull.Unheld, OtherBuilder).
func (s *server) sayNotActedOn(id, why string) {
	s.pollSay("latest run of ticket "+id, "a ticket's latest run is not one the poll acts on; the ticket is left as it stands, and nothing is asked of its pull request", why, "ticket", id)
}

// latestRuns is the newest record of each ticket of ids in the records' run
// files, by ticket, from one read of them.
func (s *server) latestRuns(ids []string) map[string]*ticket.RunRecord {
	if s.latestOf != nil {
		return s.latestOf(ids...)
	}
	return s.svc.Store.LatestRuns(ids...)
}

// asker is a ticket of a pull request's group that may ask of it: its
// Builder's entry in the charter, whose repository the pull request is on,
// the rule it is held by, and what its lines are said with.
type asker struct {
	watch
	b     config.Builder
	held  ticket.LatestPull
	attrs []any
}

// pollOne asks the host about the pull request that every ticket of group
// names (byPull) when it is due, and its host is not held, and moves the one
// ticket it is of by the answer: PullRequest, then, while it is open, Reviews
// after that ticket's mark. The pull request is asked once for the group, and
// only when one of its tickets may ask of it, its latest run being its
// Builder's or another's on the repository, and the pull request on that
// repository, each by the charter as the tick read it, which a ticket of its
// own Builder's run has read only once the host's adapter is made; each other
// ticket is said once by ticket and left as it stands. Where the charter does
// not read, nothing is asked, and the pull request stays due for the next
// tick. The answer is judged for each ticket that may ask on its own, and
// acted on only for the one whose head it is, the ticket's own branch under
// its Builder's name or another's on its repository, the latest record's, in
// the pull request's own repository (ticket.LatestPull.OtherHead): a branch's
// name carries its ticket's ID, so at most one is. Each other is said once by
// ticket, and left as it stands, its mark with it. What is said of the pull
// request is said once until it changes, and forgotten only once it was read
// whole.
func (s *server) pollOne(ctx context.Context, group []watch, hosts map[string]config.Host, tick *pollTick) {
	p := &s.polls
	url := group[0].rec.PRURL
	subject := "pull request " + url
	// A record is text a person can edit: a URL that does not parse is said
	// by the tickets and the runs that carry it, never by its own text, and
	// each run's ID through the filter the take says it through, since the
	// terminal's handler quotes a value only for a space, a tab, a line
	// break, a quote, or "=" (cli.LogHandler).
	ids, runs := make([]string, 0, len(group)), make([]string, 0, len(group))
	for _, w := range group {
		ids, runs = append(ids, w.t.ID), append(runs, vcs.Printable(w.rec.RunID, 80))
	}
	attrs := []any{"ticket", strings.Join(ids, ", "), "run", strings.Join(runs, ", ")}
	repo, number, err := codehost.ParsePullURL(url)
	if err != nil {
		s.pollSay(subject, "a run's pull request is not at a URL of the one shape saasy opens one at, and is not asked", err.Error(), attrs...)
		return
	}
	attrs = append(attrs, "pr", url)
	entry, ok := hosts[repo.Host]
	if !ok {
		s.pollSay(subject, "a run's pull request is on a host the hosts table does not name, and is not asked", "host "+repo.Host+" is not in the table", attrs...)
		return
	}
	now := s.now()
	if last, ok := p.polled[url]; tick.held[repo.Host] || now.Before(p.throttled[repo.Host]) || (ok && now.Before(last.Add(pollEvery))) {
		return
	}
	// A pull request whose host has no adapter, or that is on none of its
	// tickets' Builders' repositories, is looked at again in five minutes, as
	// one asked is.
	p.polled[url] = now
	// The adapter first, so that a host it cannot be made for costs the
	// tickets of their own Builders' runs no read of the charter: one whose
	// latest run is another Builder's had it read before, to be watched at all.
	host := s.adapter(repo.Host, entry)
	if host == nil {
		return
	}
	// Where the charter alone does not read, the pull request was not asked,
	// and is due still at the next tick.
	if s.tickCharter(ctx, tick) == nil {
		delete(p.polled, url)
		return
	}
	// The host is asked of no repository but a Builder's on a record's
	// say-so: each ticket is held to its own Builder's.
	var asking []asker
	for _, w := range group {
		a := asker{watch: w, held: ticket.LatestPull{Ticket: w.t, Record: w.rec, Project: s.o.Project}, attrs: []any{"ticket", w.t.ID, "run", vcs.Printable(w.rec.RunID, 80), "pr", url}}
		var ok bool
		if a.b, ok = s.builderOf(w, tick.charter, a.attrs); !ok {
			continue
		}
		a.held.On = tick.charter.Builders.OnRepository(w.t.To)
		// The Builder of the latest run by this same charter, as the repository
		// and the head are held: what is kept of it may be an older charter's
		// answer, and the Builder moved off the repository since.
		if why := a.held.OtherBuilder(); why != "" {
			k := p.latest[w.t.ID]
			k.other = why
			p.latest[w.t.ID] = k
			s.sayNotActedOn(w.t.ID, why)
			continue
		}
		elsewhere := "repository of ticket " + w.t.ID
		if why := a.held.Elsewhere(a.b.Remote); why != "" {
			s.pollSay(elsewhere, "a run's pull request is not on its Builder's repository, which the charter names, and is not asked for its ticket, which is left as it stands: the host is asked of no other repository on a record's say-so", why, a.attrs...)
			continue
		}
		delete(p.said, elsewhere)
		asking = append(asking, a)
	}
	if len(asking) == 0 {
		return
	}
	pr, err := host.PullRequest(ctx, repo, number)
	if err != nil {
		s.pollFailed(err, repo.Host, url, "the pull request could not be read; it is asked again in five minutes", tick, attrs)
		for _, a := range asking {
			s.sayFailedTake(ctx, openPull{watch: a.watch, host: p.adapters[repo.Host], tick: tick, attrs: a.attrs})
		}
		return
	}
	// The head is the host's fact against every writer of the records: an
	// answer about another branch's pull request, or a fork's, or one whose
	// head's repository the host names in part, a merge, a close, or a
	// review, moves nothing of a ticket. The branch and its
	// repository are the host's text, said through the one-line filter.
	var own *asker
	for i := range asking {
		a := &asking[i]
		head := "head of ticket " + a.t.ID
		if why := a.held.OtherHead(pr); why != "" {
			s.pollSay(head, "a run's pull request has a head the host's answer does not show to be the ticket's own branch in the pull request's own repository, and the ticket is left as it stands: nothing the host says of a pull request moves a ticket whose own head it is not shown to be", run.Printable(why), a.attrs...)
			continue
		}
		delete(p.said, head)
		own = a
	}
	if own == nil {
		return
	}
	w, b, attrs := own.watch, own.b, own.attrs
	open := openPull{watch: w, repo: repo, number: number, host: p.adapters[repo.Host], tick: tick, attrs: attrs}
	if pr.State == codehost.PullMerged || pr.State == codehost.PullClosed {
		s.settled(ctx, open, pr)
		return
	}
	if w.rests {
		delete(p.said, subject)
		return
	}
	// A ticket that waits for the Chief's approval is watched for its merge or
	// its close: no review is read on it for a round, and its mark stays at
	// the review its round would answer. A request it holds is said to wait,
	// or, where its post began, looked for among the pull request's reviews
	// read whole, and recorded as posted or left to a person (post.go).
	if w.t.Status == ticket.StatusBlocked {
		delete(p.said, subject)
		s.postRequest(ctx, w, pr, repo, number, tick, attrs)
		return
	}
	list, err := host.Reviews(ctx, repo, number, w.t.LastReview)
	if err != nil {
		s.pollFailed(err, repo.Host, url, "the reviews on the pull request could not be read; they are asked again in five minutes", tick, attrs)
		s.sayFailedTake(ctx, open)
		return
	}
	if list.MarkGone {
		s.clearMark(ctx, w, attrs)
		return
	}
	if list.ForAPerson {
		s.pollSay(subject, "the reviews on the pull request cannot all be read in one call, or the ticket's mark is not among them; the ticket is left as it stands, for a person", fmt.Sprintf("after the mark %q", w.t.LastReview), attrs...)
		return
	}
	came := s.judgeReviews(ctx, w, list.Reviews, repo, host, tick, b, attrs)
	if came == answerClear && list.Young {
		came = answerYoung
	}
	// The Architect's request for changes, posted on this answer of the open
	// pull request where every condition holds, or said to wait (post.go):
	// after judgeReviews, so that no request is posted on a ticket a review
	// has just moved on, whose round it would not be. Where judgeReviews
	// left the reviews unjudged, the run's own login not read, the post
	// comes all the same, as on an answer whose new review is under a minute
	// old and unseen.
	if did := s.postRequest(ctx, w, pr, repo, number, tick, attrs); came == answerClear {
		came = did
	}
	open.came = came
	s.askApprover(ctx, open, pr)
}

// settled moves the ticket of o, which the host answers as merged or closed,
// by pr: at the poll's own look, and at the one right after saasy asked for a
// merge. A merge that saasy made is checked first (checkMerge), and one that
// could not be checked yet leaves the ticket for the next ask.
func (s *server) settled(ctx context.Context, o openPull, pr codehost.PullState) {
	p, w, subject := &s.polls, o.watch, "pull request "+o.rec.PRURL
	goes, why := s.runGoes(w.t.ID)
	checked := ""
	if !goes && pr.State == codehost.PullMerged {
		var ok bool
		if checked, ok = s.checkMerge(ctx, &o, pr); !ok {
			return
		}
		w = o.watch
		delete(p.mergeHolds, w.t.ID)
	}
	delete(p.said, subject)
	switch {
	case goes:
		delete(p.polled, w.rec.PRURL)
		s.pollSay("ticket "+w.t.ID, "the ticket's pull request merged or was closed, and a run of the ticket goes here; it is moved once that run has ended", why, o.attrs...)
	case pr.State == codehost.PullMerged:
		s.pollMerged(ctx, w, pr, checked, o.attrs)
	case w.t.GateAgainOwed != "":
		// The debt is settled first: a close ends no gate-again owed, whose
		// own run finds its pull request closed.
	case w.t.Status == ticket.StatusReady && w.t.ReturnedBy == "":
		// A person made it ready, whatever became of its pull request.
	default:
		s.pollClosed(ctx, w, pr, o.attrs)
	}
}

// runGoes reports whether a run of ticket id goes here, one that has not claimed
// yet among them, and by what: this daemon's child, or the ticket's lock, held
// or not known.
func (s *server) runGoes(id string) (goes bool, why string) {
	switch ours, look := s.ticketsRun(id, false); {
	case ours:
		return true, "a run this daemon started"
	case look.State == locks.Held:
		return true, "its lock is held"
	case look.State == locks.NotKnown:
		return true, "its lock could not be looked at: " + look.Err.Error()
	}
	return false, ""
}

// adapter is the poll's adapter for host name, whose entry in the table is
// entry: the one kept while the entry is unchanged, or one made now. A host
// whose secret the daemon was not started with is skipped, since the
// secrets are read once at start and the environment scrubbed; so is one
// whose adapter cannot be made, a key refused or a kind not built, since a
// tick never stops the daemon. Each is said once until it changes, and nil
// is returned.
func (s *server) adapter(name string, entry config.Host) codehost.Host {
	p := &s.polls
	if k, ok := p.adapters[name]; ok && k.entry == entry {
		return k.host
	}
	delete(p.adapters, name)
	subject := "host " + name
	if v := s.o.Secrets.Lacks(entry); v != "" {
		how := "restart it with the variable set"
		if s.o.Secrets.Sealed(v) {
			how = "the sealed credentials folder holds it, and the daemon started with the folder closed: restart it on a terminal, which asks for the folder's passphrase, or with the variable set"
		}
		s.pollSay(subject, fmt.Sprintf("host `%s` is a `%s` host in `%s` mode and needs `%s`, which was not set when the daemon started; %s", name, entry.Kind, entry.Identity, v, how), "lacks "+v)
		return nil
	}
	if s.o.HostFor == nil {
		s.pollSay(subject, "the daemon was started with no way to make an adapter for a host, so no pull request is asked; that is a mistake in how it was started", "no adapter maker")
		return nil
	}
	host, err := s.o.HostFor(name, entry)
	if err == nil && host == nil {
		err = errors.New("no adapter was made, and no reason given")
	}
	if err != nil {
		var refused *codehost.KeyRefusedError
		var unmade *codehost.ConfigError
		msg := "an adapter for the host could not be made; its pull requests are skipped until one can"
		if errors.As(err, &refused) || errors.As(err, &unmade) {
			msg = "the host's entry or its key is refused; its pull requests are skipped until the config or the key is mended"
		}
		s.pollSay(subject, msg, err.Error(), "host", name)
		return nil
	}
	delete(p.said, subject)
	merger, _ := host.(codehost.Merger)
	p.adapters[name] = keptHost{entry: entry, host: host, merger: merger, reviewer: s.reviewerAdapter(name, entry)}
	return host
}

// reviewerOf leads the subject a reviewer App's fault is said under.
const reviewerOf = "reviewer of host "

// reviewerAdapter is the reviewer App's adapter for host name, whose entry
// is entry, made with the host's own: nil where the entry names none. One
// whose key the daemon lacks, since the secrets are read once at start, or
// whose entry or key is refused, is nil too, the host's poll going on as it
// is and the App unused, said once until its reason changes.
func (s *server) reviewerAdapter(name string, entry config.Host) codehost.Reviewer {
	subject := reviewerOf + name
	if entry.Kind != config.HostGitHub || entry.ReviewerAppClientID == "" {
		delete(s.polls.said, subject)
		return nil
	}
	unused := fmt.Sprintf("host `%s`'s reviewer App `%s` is unused, and the host's pull requests are asked as before", name, entry.ReviewerAppClientID)
	if s.o.Secrets.GitHubReviewerKey == "" {
		s.pollSay(subject, fmt.Sprintf("%s: the daemon holds no key of it; %s", unused, reviewerKeyAt(s.o.Secrets.Sealed(run.EnvGitHubReviewerKey))), "lacks "+run.EnvGitHubReviewerKey)
		return nil
	}
	if s.o.ReviewerFor == nil {
		s.pollSay(subject, unused+": the daemon was started with no way to make its adapter; that is a mistake in how it was started", "no reviewer maker")
		return nil
	}
	r, err := s.o.ReviewerFor(name, entry)
	if err == nil && r == nil {
		err = errors.New("no adapter was made, and no reason given")
	}
	if err != nil {
		s.pollSay(subject, unused+": its entry or its key is refused, until the config or the key is mended", err.Error(), "host", name)
		return nil
	}
	delete(s.polls.said, subject)
	return r
}

// pollFailed says why an ask of the host about the pull request at url
// failed, once until it changes. A throttled answer instead holds every ask
// of the host for the rest of the tick it came in, whatever time the clamp
// below gives (pollTick.held: a throttle more than a minute into its tick
// would otherwise get a hold already past), and after that for the time it
// names, until the next tick at most, counted from the start of the tick it
// came in, so that the host waits one tick and never two whenever in the
// poll's bound it answered; it is said, and the pull request is then asked
// again, its five minutes not counted.
func (s *server) pollFailed(err error, name, url, msg string, tick *pollTick, attrs []any) {
	var throttled *codehost.ThrottledError
	if !errors.As(err, &throttled) {
		s.pollSay("pull request "+url, msg, err.Error(), attrs...)
		return
	}
	tick.held[name] = true
	until := throttled.At
	if next := tick.at.Add(Tick); until.After(next) {
		until = next
	}
	s.polls.throttled[name] = until
	delete(s.polls.polled, url)
	s.log.Warn("the host's rate limit was reached; it is asked nothing more in this tick, nor after it until the time it named or the next tick", append(attrs, "host", name, "until", until.UTC().Format(time.RFC3339))...)
}

// pollMerged moves the ticket of a merged pull request to done, with the
// run's record and its merged_commit in the same commit, and the pull
// request's head at the merge as its merged_head where the host's answer
// gives a commit's ID: one that is not the record's verified_commit was
// pushed after the gate, so the record's behaviour lines, the merge's count,
// are an earlier head's. A pull request merged before the poll was built is
// caught the same way. The record written done names no failure, whatever
// the record read carried: a round whose session the machine cut short
// leaves a failed record with the pull request on it, which the poll watches
// as any other. Once the move is written, the ticket's copies for the reads,
// and its shadow's, are removed where its shadow keeps them not
// (removePulls). checked is what the check of a merge of saasy's own found, as
// the comment goes on with it, "" for a person's.
func (s *server) pollMerged(ctx context.Context, w watch, pr codehost.PullState, checked string, attrs []any) {
	rec := *w.rec
	rec.MergedCommit, rec.Failure = pr.MergeCommit, nil
	if ticket.IsCommit(pr.Head) {
		rec.MergedHead = pr.Head
	}
	comment := fmt.Sprintf("merged as `%s` by `%s` at `%s`", orUnknown(pr.MergeCommit), orUnknown(pr.MergedBy), timeOrUnknown(pr.MergedAt)) + checked
	if s.pollMove(ctx, w, ticket.StatusDone, comment, &rec, attrs, !config.IsPersonsLogin(pr.MergedBy)) {
		s.log.Info("the pull request was merged; the ticket is done", append(attrs, "commit", pr.MergeCommit, "by", pr.MergedBy, "at", timeOrUnknown(pr.MergedAt))...)
		s.removePulls(w.t, attrs)
	}
}

// pollClosed moves the ticket of a pull request closed without merging to
// failed, the run's record failed at the stage review with the close's
// failure alone, whatever failure the record read carried. Nothing judges the
// failure, which is no child's end: the Chief returns the ticket.
func (s *server) pollClosed(ctx context.Context, w watch, pr codehost.PullState, attrs []any) {
	rec := *w.rec
	reason := "the pull request was closed without merging"
	if pr.ClosedBy != "" {
		reason += " by `" + pr.ClosedBy + "`"
	}
	rec.Failure = &ticket.RunFailure{Stage: run.StageReview, Reason: s.o.Secrets.Redact(reason)}
	comment := fmt.Sprintf("Run %s failed at %s on %s: %s; the Chief returns the ticket by hand", rec.RunID, run.StageReview, rec.Machine, reason)
	if s.pollMove(ctx, w, ticket.StatusFailed, comment, &rec, attrs, false) {
		s.log.Warn("the pull request was closed without merging; the ticket is failed and waits for the Chief", append(attrs, "stage", run.StageReview, "by", pr.ClosedBy)...)
	}
}

// pollMove moves w's ticket from the status the poll read to to, as saasy on
// behalf of the run, with rec, in one commit, while that run is still the
// ticket's latest by its comments (ticket.Service.TransitionLatest), within
// the poll's bound (pollWrite).
func (s *server) pollMove(ctx context.Context, w watch, to, comment string, rec *ticket.RunRecord, attrs []any, guardMerge bool) bool {
	return s.pollWrite(ctx, w, "the ticket could not be moved by what its pull request says; it is tried again at the next ask", attrs, func(ctx context.Context) error {
		svc := s.svc.As(config.ActorSaasy, rec.RunID)
		said := s.o.Secrets.Redact(comment)
		if guardMerge {
			_, err := svc.TransitionMerged(ctx, w.t, said, rec)
			return err
		}
		_, err := svc.TransitionLatest(ctx, w.t.ID, w.t.Status, to, said, rec)
		return err
	})
}

// pollWrite makes one of the poll's writes to the records within the poll's
// bound, which ctx carries: a write that would start once the bound ran out,
// or that the bound cut, waits for the next tick, when its pull request is
// asked again; a ticket that moved on since the poll read it
// (ticket.MovedOnError) is left as it stands; any other failure is said as
// failed, and the write made again at the next ask. Each is said once until
// it changes; true when the write was made.
func (s *server) pollWrite(ctx context.Context, w watch, failed string, attrs []any, write func(context.Context) error) bool {
	subject := "ticket " + w.t.ID
	err := ctx.Err()
	if err == nil {
		err = write(ctx)
	}
	var moved *ticket.MovedOnError
	switch {
	case err == nil:
		delete(s.polls.said, subject)
		return true
	case errors.As(err, &moved):
		s.pollSay(subject, "the ticket moved on since its pull request was read, and is left as it stands", moved.Error(), attrs...)
	case ctx.Err() != nil:
		delete(s.polls.polled, w.rec.PRURL)
		end := "at a stop"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			end = "at its bound"
		}
		s.pollSay(subject, "the poll ended "+end+" before what the ticket's pull request says was written. It is asked again and written at the next tick", err.Error(), append(attrs, "bound", pollBound.String())...)
	default:
		s.pollSay(subject, failed, err.Error(), attrs...)
	}
	return false
}

// clearMark clears w's mark, which names no review of the pull request the
// poll read whole: one an earlier pull request of the ticket left, its move
// to in_review made by hand after the run's own write failed: the mark
// belongs to the pull request. It is said once by ticket, and cleared in a
// write of its own, as saasy with the run, its comment naming the mark and
// the pull request, within the poll's bound (pollWrite); the reviews are
// read from the start at the next ask.
func (s *server) clearMark(ctx context.Context, w watch, attrs []any) {
	s.pollSay("mark of ticket "+w.t.ID, "the ticket's mark names no review of its pull request, which another pull request of the ticket left; it is cleared, and the reviews are read from the start at the next ask", "mark "+w.t.LastReview, attrs...)
	comment := s.o.Secrets.Redact(fmt.Sprintf("the poll's mark, review `%s`, names no review of %s, the pull request of run %s: it is cleared, and the reviews there are read from the start", w.t.LastReview, w.rec.PRURL, w.rec.RunID))
	s.pollWrite(ctx, w, "the ticket's mark, which names no review of its pull request, was not cleared; it is cleared at the next ask", attrs, func(ctx context.Context) error {
		_, err := s.svc.As(config.ActorSaasy, w.rec.RunID).MarkReviews(ctx, w.t.ID, w.t.Status, w.t.LastReview, "", "", config.DefaultRoundsBeforeApproval, comment, "")
		return err
	})
}

// judgeReviews judges the reviews read after w's mark, in their order: the
// first that requests changes, from an author the host confirms holds write
// or more, who is not the run's own login, and who is among the Builder's
// reviewers when the charter names any, or from saasy's reviewer App posting
// the request the ticket's review_post names (ticket.Ticket.AppsReview),
// whatever the reviewers name, moves a ticket at in_review to
// changes_requested, which starts its next round, the comment saying which;
// or, where that round is past the rounds of the Builder that start on their
// own and not approved, to blocked in the same write, the round waiting for
// the Chief's approval, the comment and the log saying the round, the review,
// and the two ways on (ticket.WaitComment). Every other review is passed
// over, and every one on a ticket at changes_requested. b is the Builder's
// entry in the charter: its reviewers, and its threshold. The
// run's own login is asked only when a review might act, and without it no
// review is judged: the mark stays, the reviews are read again, and what was
// said of the pull request stands. Each review is said by its ID, its
// verdict, its standing, and what was done with it, its author's login only
// when the host confirmed its standing, and never its text.
//
// The mark is the review a round answers, and belongs to its pull request:
// it moves to each submitted review read up to and including the one acted
// on, and no further in that read, in the commit of the move or in one of its
// own, and only when it changes, within the poll's bound (pollWrite). On a
// ticket at changes_requested it moves not at all and nothing is written: the
// reviews after it are read again once a round has pushed and the ticket is
// at in_review. A review passed over there, or after the one acted on, is
// said once by ticket (saidWaiting), not at every poll while the ticket
// waits. The poll's writes on a ticket that waits, beside a merge or a
// close, are the clear of a mark that names no review of the pull request
// (clearMark, before this is called), made at either status, since such a
// mark names no review a round could answer, and the round's refusal of an
// empty mark sends the ticket to a person; and the post's, after this
// (post.go): the comment that its request waits, a posting mark the reviews
// read whole show never went out cleared with it, the record of a post found
// among them, or the request left to a person. It returns answerClear only
// where every review was judged, none moved the ticket, and the mark is
// written.
func (s *server) judgeReviews(ctx context.Context, w watch, reviews []codehost.Review, repo codehost.Repo, host codehost.Host, tick *pollTick, b config.Builder, attrs []any) onAnswer {
	allowed := b.Reviewers
	inReview := w.t.Status == ticket.StatusInReview
	// The reviewer App's post of the request the ticket's review_post names,
	// by the bot the charter's [reviewer] names: its standing confirmed by
	// the charter and the request, since the host confirms no App's, and its
	// author held to no Builder's reviewers, which name no App.
	var app charter.Reviewer
	if tick.charter != nil {
		app = tick.charter.Reviewer
	}
	reviews = slices.Clone(reviews)
	vouched := make([]bool, len(reviews))
	for i, r := range reviews {
		if vouched[i] = w.t.AppsReview(r.Author, r.AuthorID, r.Body, app); vouched[i] {
			reviews[i].Standing = true
		}
	}
	var own string
	if inReview && slices.ContainsFunc(reviews, func(r codehost.Review) bool { return r.Verdict == codehost.VerdictChangesRequested && r.Standing }) {
		var ok bool
		if own, ok = s.ownLogin(ctx, repo, host, tick, w.rec.PRURL, attrs); !ok {
			return answerUnjudged
		}
	}
	// The pull request was read whole: what was said of it is said again
	// when it comes again.
	delete(s.polls.said, "pull request "+w.rec.PRURL)
	if !inReview {
		s.saidWaiting(w.t.ID, reviews, "the ticket is at changes_requested already", attrs)
		return answerUnjudged
	}
	delete(s.polls.waiting, w.t.ID)
	acted, mark := -1, w.t.LastReview
	for i, r := range reviews {
		why := ""
		switch {
		case r.Verdict != codehost.VerdictChangesRequested:
			why = "it does not request changes"
		case !r.Standing:
			why = "the host does not confirm that its author holds write or more on the repository"
		case strings.EqualFold(r.Author, own):
			why = "its author is the run's own login"
		case !vouched[i] && len(allowed) > 0 && !slices.ContainsFunc(allowed, func(l string) bool { return strings.EqualFold(l, r.Author) }):
			why = "its author is not among the Builder's reviewers"
		default:
			acted = i
		}
		if !r.SubmittedAt.IsZero() {
			mark = r.ID
		}
		if acted == i {
			s.log.Info("review read", append(reviewSaid(r, attrs), "done", "acted on")...)
			break
		}
		s.log.Info("review read", append(reviewSaid(r, attrs), "done", "passed over", "why", why)...)
	}
	if acted < 0 && mark == w.t.LastReview {
		return answerClear
	}
	to, comment, waiting := "", "", ""
	threshold := b.Threshold()
	if acted >= 0 {
		r := reviews[acted]
		to = ticket.StatusChangesRequested
		// The round the move starts is said as the write raises it, under the
		// records lock (ticket.RoundsPlace).
		asked := fmt.Sprintf("review `%s` by `%s` requests changes on `%s` at `%s`", r.ID, r.Author, orUnknown(r.Commit), timeOrUnknown(r.SubmittedAt))
		comment = s.o.Secrets.Redact(fmt.Sprintf("%s, which starts round `%s`; the ticket waits at `changes_requested` for its round, which claims it from there, or, with the runs of its round at their limit (`runs_per_round`), writes `blocked` in place of its claim; where the round is refused before its claim, the ticket says why and the round is tried again by itself, until a person's `saasy ticket update %s --status in_review` or a close ends that", asked, ticket.RoundsPlace, w.t.ID))
		waiting = s.o.Secrets.Redact(asked + "; " + ticket.WaitComment(w.t.ID, r.ID))
	}
	var moved *ticket.Ticket
	written := s.pollWrite(ctx, w, "what the reviews on the ticket's pull request say was not written; they are read again at the next ask", attrs, func(ctx context.Context) (err error) {
		moved, err = s.svc.As(config.ActorSaasy, w.rec.RunID).MarkReviews(ctx, w.t.ID, w.t.Status, w.t.LastReview, mark, to, threshold, comment, waiting)
		return err
	})
	switch {
	case !written:
		return answerUnwritten
	case acted < 0:
		return answerClear
	}
	said := append(attrs, "review", reviews[acted].ID, "mark", mark, "round", moved.Round())
	if moved.Status == ticket.StatusBlocked {
		s.log.Info(fmt.Sprintf("a review requests changes and starts round %d, which waits for the Chief's approval to answer it: the ticket is blocked, watched for a merge or a close, until `saasy ticket approve %s`, or `saasy ticket close %s`", moved.Round(), w.t.ID, w.t.ID), append(said, "threshold", threshold)...)
	} else {
		s.log.Info("a review requests changes and starts the ticket's next round; the ticket waits at changes_requested for it, which claims it from there, or, with the runs of its round at their limit (runs_per_round), writes blocked in place of its claim; where the round is refused before its claim, the ticket says why and the round is tried again by itself, until a person's --status in_review or a close ends that", said...)
	}
	s.saidWaiting(w.t.ID, reviews[acted+1:], "an earlier review moved the ticket to "+moved.Status, attrs)
	return answerMoved
}

// saidWaiting says each of reviews, those read after the mark of ticket id,
// which waits at changes_requested for its round, or after the review that
// moved it there, as passed over for why, once by ticket: what was said is
// the last review said, with its submission time (poller.waiting), and a
// review at or before it in the list, which is in the order of submission
// (codehost.Host.Reviews), is not said again. Where the host lists that
// review no more, only the reviews submitted after it are said, so that the
// ones before it are not said a second time. It is forgotten once the ticket
// is read at in_review or leaves the watched statuses (watched).
func (s *server) saidWaiting(id string, reviews []codehost.Review, why string, attrs []any) {
	from := 0
	if last, ok := s.polls.waiting[id]; ok {
		from = slices.IndexFunc(reviews, func(r codehost.Review) bool { return r.ID == last.id }) + 1
		if from == 0 {
			from = slices.IndexFunc(reviews, func(r codehost.Review) bool { return r.SubmittedAt.After(last.at) })
			if from < 0 {
				from = len(reviews)
			}
		}
	}
	for _, r := range reviews[from:] {
		s.log.Info("review read", append(reviewSaid(r, attrs), "done", "passed over", "why", why)...)
		s.polls.waiting[id] = saidReview{id: r.ID, at: r.SubmittedAt}
	}
}

// reviewSaid are the attributes a review is said by: its ID, its verdict, its
// standing, and its author's login only when the host confirmed its standing.
func reviewSaid(r codehost.Review, attrs []any) []any {
	said := append(slices.Clone(attrs), "review", r.ID, "verdict", r.Verdict, "standing", r.Standing)
	if r.Standing {
		said = append(said, "author", r.Author)
	}
	return said
}

// ownLogin is loginHere for the judgement of reviews, so that the run never
// sends its own Builder back, whatever the host says it is now; false when the
// host did not say, which is said, and holds the judgement.
func (s *server) ownLogin(ctx context.Context, repo codehost.Repo, host codehost.Host, tick *pollTick, url string, attrs []any) (string, bool) {
	_, asked := tick.logins[repo.Host]
	login, err := s.loginHere(ctx, repo, host, tick)
	if err != nil && !asked {
		s.pollFailed(err, repo.Host, url, "the host did not say who the run is there, so no review on it is judged before the next ask", tick, attrs)
	}
	return login, err == nil
}

// hostLogin is a host's answer to who the run is there.
type hostLogin struct {
	login string
	err   error
}

// loginHere is the run's own login on the host of repo, asked once a tick for
// each host (Identity) and kept no longer.
func (s *server) loginHere(ctx context.Context, repo codehost.Repo, host codehost.Host, tick *pollTick) (string, error) {
	if said, asked := tick.logins[repo.Host]; asked {
		return said.login, said.err
	}
	id, err := host.Identity(ctx, repo)
	if err == nil && id.Login == "" {
		err = errors.New("the host gave no login")
	}
	tick.logins[repo.Host] = hostLogin{id.Login, err}
	return id.Login, err
}

// builderOf is the entry in ch, the tick's charter, of w's Builder, whose
// remote names the one repository its pull requests are asked of and whose
// reviewers, when it names any, the only logins that may send it back. False
// when it does not register the Builder, said once by ticket, as a pull
// request of another repository is (pollOne): the pull request is then not
// asked for the ticket.
func (s *server) builderOf(w watch, ch *charter.Charter, attrs []any) (config.Builder, bool) {
	b, ok := ch.Builders[w.t.To]
	if !ok {
		s.pollSay("repository of ticket "+w.t.ID, "the ticket's builder is not registered in the charter, so its pull request is not asked for it", "builder "+w.t.To, attrs...)
		return config.Builder{}, false
	}
	return b, true
}

// tickCharter is the charter the tick goes by, read once a tick as the pick
// reads it, nil where it does not read, which is said once until it changes.
func (s *server) tickCharter(ctx context.Context, tick *pollTick) *charter.Charter {
	if !tick.charterRead {
		tick.charterRead = true
		ch, err := s.openCharter(ctx)
		if err != nil {
			s.sayOnce(&s.polls.charterSaid, "the charter does not read, so no review is judged and no pull request asked until it does: it names the one repository a Builder's pull requests are asked of", err.Error())
		} else {
			if s.polls.charterSaid != "" {
				s.log.Info("the charter reads again; pull requests are asked and reviews judged", "commit", ch.Commit)
				s.polls.charterSaid = ""
			}
			tick.charter = ch
		}
	}
	return tick.charter
}

// waits reports whether t, a blocked task, waits for the Chief's approval by
// its Builder's threshold in the tick's charter (ticket.WaitsForApproval),
// and whether that is known: neither where the charter does not read. A
// ticket whose Builder it does not register does not wait, and the poll goes by
// it as by every other blocked ticket (watch.rests).
func (s *server) waits(ctx context.Context, tick *pollTick, t *ticket.Ticket) (waits, known bool) {
	ch := s.tickCharter(ctx, tick)
	if ch == nil {
		return false, false
	}
	b, ok := ch.Builders[t.To]
	return ok && t.WaitsForApproval(b.Threshold()), true
}

// openCharter reads the charter as the pick reads it, at origin's commit.
// Where the pick's own read found it holding dispatch, a read here that
// succeeds ends that problem, and one that fails finds it again (found).
func (s *server) openCharter(ctx context.Context) (*charter.Charter, error) {
	var ch *charter.Charter
	var err error
	if s.charterOf != nil {
		ch, err = s.charterOf(ctx)
	} else {
		ch, err = charter.At(s.o.Paths, s.o.Project, s.o.Proj).OpenForRun(ctx)
	}
	switch {
	case s.charterSaid == "":
	case err != nil:
		s.found(problemCharter)
	default:
		s.log.Info("the charter reads again", "commit", ch.Commit)
		s.charterSaid = ""
	}
	if err == nil {
		s.noteJobs(ch)
	}
	return ch, err
}

// pollSay says msg of subject once, until why changes.
func (s *server) pollSay(subject, msg, why string, attrs ...any) {
	if s.polls.said[subject] == why {
		return
	}
	s.polls.said[subject] = why
	s.log.Warn(msg, append(attrs, "why", why)...)
}

// orUnknown is what the host said, or "unknown" when it did not say it.
func orUnknown(said string) string {
	if said == "" {
		return "unknown"
	}
	return said
}

// timeOrUnknown is a time the host said, or "unknown".
func timeOrUnknown(at time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	return at.UTC().Format(time.RFC3339)
}

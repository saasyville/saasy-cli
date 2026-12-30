package run

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// branchRound is what a run that continues its ticket's branch knows before
// its claim: the ticket's
// latest record, which the round continues; the record its input is built
// from, that one, or after a round the machine cut short the one that round
// continued (SentBackRecord); the branch and the commit origin holds it at,
// which the latest record says is there; what the round answers
// (RoundReview, RoundGate, RoundGateReview, or RoundWork) and, for a review,
// the one the mark names; after a settled record (settledAt), the record of
// the run it continued, whose start the comments shown count from (earlier);
// the URL of the pull request the round keeps from before its claim (pull),
// and where it could not be had or confirmed, the claim's line saying why
// (untold), or where the host answers it settled, that pull request
// (settled); and the cause as the claim's comment names it.
type branchRound struct {
	continued, input *ticket.RunRecord
	earlier          *ticket.RunRecord
	branch, commit   string
	what             string
	review           *codehost.Review
	pull, untold     string
	settled          *codehost.PullState
	on               string
}

// kept is the pull request the round had at its claim (attempt.pull), which
// its record names at every end where none was found open after its push, its
// sent-back end and the gate's two among them, and which it asks for by its
// number where none is open after its gate: the host's answer before the
// claim, for a review the one its review is read on (markedReview); at ready
// after a person's move there the one open for the branch (claimOpen), never
// the continued record's pr_url, which can name one the person closed before
// their ready; and at ready after the machine's own return the continued
// record's pr_url, which the host answers open into the base by its number
// (claimNumbered), or which the host could not be asked for, kept unconfirmed
// for the ask by its number after the gate to settle or keep.
func (r *branchRound) kept() string { return r.pull }

// named is the pull request that a record which starts no session names: the one
// kept, or, where the host was not had for it, the continued record's, unless
// that one says it settled. The poll goes by the ticket's latest record alone,
// so a merge would never be seen of one that this record left out.
func (r *branchRound) named() string {
	if r.pull != "" || r.untold == "" || r.continued.PullSettled() {
		return r.pull
	}
	return r.continued.PRURL
}

// SentBackRecord reports whether rec is the record of a round whose session
// the machine cut short with nothing committed, which returned its ticket to
// where its claim took it from (attempt.failBack), told by its own shape:
// failed at session, continuing a run, its session_end the vendor's or an
// interrupt's, no commit verified, and none refused; a refused salvage, and
// the poll's close of a sent-back record (failed at review), are not one.
// It is the one rule of that shape: a gate-again refuses such a record
// (GateAgain), the next round builds its input from the record it continued
// (branchRound), and the daemon's retry tells a record whose run returned its
// ticket by it.
func SentBackRecord(rec *ticket.RunRecord) bool {
	return rec.Status == ticket.StatusFailed && rec.Failure != nil && rec.Failure.Stage == StageSession && rec.Continues != "" &&
		sentBack(rec.SessionEnd) && rec.VerifiedCommit == "" && rec.RefusedCommit == ""
}

// claimable is the check of a ticket before its setup: the round's form of
// Claimable at changes_requested, from which only a round claims, and
// Claimable as a new run's otherwise.
func claimable(svc *ticket.Service, t *ticket.Ticket) error {
	if t.Status == ticket.StatusChangesRequested {
		return svc.RoundClaimable(t)
	}
	return svc.Claimable(t)
}

// readAgain reads ticket t again where it changed since the run read it, and
// holds it to what the run may still claim: claimable, and still addressed to
// the Builder whose entry, account, and clone the run was set up with. One
// addressed to another since is that Builder's to run.
func (d *Driver) readAgain(t *ticket.Ticket) (*ticket.Ticket, error) {
	read, err := d.Service.Store.ReadTicket(t.ID)
	if err != nil {
		return nil, err
	}
	if read.To != t.To {
		return nil, fmt.Errorf("it is addressed to builder %s now, and this run was set up for builder %s: its next run is %s's", printable(read.To), t.To, printable(read.To))
	}
	return read, claimable(d.Service, read)
}

// personsWork ends a refusal to continue a branch: what is at origin that no
// record says is there is a person's to settle.
const personsWork = "; a branch at origin that the ticket's latest record does not say is there is a person's work: look at it on the code host, and delete it there if it is not wanted, after which the ticket runs anew"

// sharing are the Builders whose run and branch of a ticket a run of builder
// may go on with: builder itself, and each other the charter registers on its
// repository, since a person may address a ticket to another of them, and the
// ticket goes on with the branch and the pull request it has. builder alone
// where the charter registers it nowhere.
func (d *Driver) sharing(builder string) []string {
	if d.Charter != nil {
		if on := d.Charter.Builders.OnRepository(builder); len(on) > 0 {
			return on
		}
	}
	return []string{builder}
}

// takenOver is branch, which a run of ticket t goes on with, where it is under
// the name of another Builder, which opened it: the one branch besides its own
// Builder's that the run's repository may take over
// (vcs.BuilderRepo.TakesOver). "" where the ticket's Builder opened it.
func takenOver(branch string, t *ticket.Ticket) string {
	if vcs.TicketBranchOf(branch, t.To, t.ID) {
		return ""
	}
	return branch
}

// heldPull is the rule by which a pull request is held to ticket t, whose
// latest record is rec: the poll's, over the Builders whose branch t may be on
// (sharing), the names its reasons say redacted with redact (heldNames).
func (d *Driver) heldPull(t *ticket.Ticket, rec *ticket.RunRecord, redact func(string) string) ticket.LatestPull {
	return ticket.LatestPull{Ticket: t, Record: rec, Project: d.Project, On: d.sharing(t.To), Redact: heldNames(redact)}
}

// continuedAt decides whether a run continues ticket t's branch, from what
// origin holds of the ticket's branches (on, each by name with its commit, as
// OriginBranches answers under any Builder's name), the ticket's latest
// record, rec, and the Builders on the repository (sharing): one branch, the
// one rec names, at the commit rec says is there, its verified_commit where it
// says pushed and else its continued_commit; rec's Builder and the one the
// branch is named for, which opened it, each the ticket's or another on its
// repository, the two not always one, since a branch keeps its name from one
// Builder's run to another's. It returns the branch and that commit, or why
// not, naming what it held, in words a refusal before the claim says: more
// than one branch, a shadow's record, a record of another ticket, a record or
// a branch of a Builder that is not on the repository, or no longer
// registered, a branch the record does not name, a record that names no base,
// one that names no commit by the rule, and the branch at any other commit.
// The record's text is a person's to edit, and is said through the filter.
func continuedAt(on map[string]string, t *ticket.Ticket, rec *ticket.RunRecord, sharing []string) (branch, commit string, err error) {
	names := make([]string, 0, len(on))
	for name := range on {
		names = append(names, printable(name))
	}
	sort.Strings(names)
	run := printable(rec.RunID)
	switch {
	case len(on) != 1:
		return "", "", fmt.Errorf("origin holds %d branches of ticket %s (%s), and a run continues one, the ticket's own%s", len(on), t.ID, strings.Join(names, ", "), personsWork)
	case rec.IsShadow():
		return "", "", fmt.Errorf("the ticket's latest run, %s, is a shadow of builder %s's, whose branch is its own, so it says nothing of where the branch %s is%s", run, printable(rec.Builder), names[0], personsWork)
	case rec.Ticket != t.ID:
		return "", "", fmt.Errorf("the ticket's latest run, %s, is recorded for ticket %s of builder %s, not for this ticket of builder %s, so it says nothing of where the branch %s is%s", run, printable(rec.Ticket), printable(rec.Builder), t.To, names[0], personsWork)
	case !slices.Contains(sharing, rec.Builder):
		return "", "", fmt.Errorf("the ticket's latest run, %s, is recorded for builder %s, which is neither this ticket's, %s, nor another registered on its repository, so it says nothing of where the branch %s is; %s%s", run, printable(rec.Builder), t.To, names[0], ticket.RegisterAgain(printable(rec.Builder)), personsWork)
	}
	for name, at := range on {
		branch, commit = name, at
	}
	opened, ticketed := vcs.TicketBranchBuilder(branch, t.ID)
	switch {
	case !ticketed:
		return "", "", fmt.Errorf("origin holds the ticket's branch as %s, which is neither builder %s's nor that of another builder registered on its repository%s", names[0], t.To, personsWork)
	case !slices.Contains(sharing, opened):
		return "", "", fmt.Errorf("origin holds the ticket's branch as %s, which is neither builder %s's nor that of another builder registered on its repository; %s%s", names[0], t.To, ticket.RegisterAgain(printable(opened)), personsWork)
	case rec.Branch != branch:
		return "", "", fmt.Errorf("origin holds %s, and the ticket's latest run, %s, names the branch %s: a branch of the ticket that its latest run does not name is not continued%s", names[0], run, printable(rec.Branch), personsWork)
	case rec.BaseCommit == "":
		return "", "", fmt.Errorf("the ticket's latest run, %s, names no base commit for %s, so the branch cannot be judged from its base%s", run, names[0], personsWork)
	}
	want, field := rec.ContinuedCommit, "continued_commit"
	if rec.Pushed {
		want, field = rec.VerifiedCommit, "verified_commit"
	}
	switch {
	case want == "" && rec.Pushed:
		return "", "", fmt.Errorf("the ticket's latest run, %s, says pushed and names no verified_commit, so it names no commit %s is at%s", run, names[0], personsWork)
	case want == "":
		return "", "", fmt.Errorf("the ticket's latest run, %s, does not say pushed and names no continued_commit, so it names no commit %s is at%s", run, names[0], personsWork)
	case commit != want:
		return "", "", fmt.Errorf("origin holds %s at %s, and the ticket's latest run, %s, says it is at %s (its %s): a branch that moved since is not continued%s", names[0], shortCommit(commit), run, shortCommit(want), field, personsWork)
	}
	return branch, commit, nil
}

// roundWhat is what a round of ticket t answers, from the ticket and the
// record its input is built from, rec, its latest or the one a round the
// machine cut short continued: the
// review the mark names at changes_requested, after a record failed at the
// gate the gate's report and then that review, since the branch answers
// both; the gate's report after a
// record failed at the gate; and else how the last run ended, the hold's
// record and any other a person's ready sends on among them.
func roundWhat(t *ticket.Ticket, rec *ticket.RunRecord) string {
	gate := rec.Failure != nil && rec.Failure.Stage == StageGate
	switch {
	case t.Status == ticket.StatusChangesRequested && gate:
		return RoundGateReview
	case t.Status == ticket.StatusChangesRequested:
		return RoundReview
	case gate:
		return RoundGate
	}
	return RoundWork
}

// unread ends a refusal for a record that cannot be read: it is no person's
// work on origin, and the branch stays until the record reads.
const unread = "; read it again once it is mended, and delete no branch of the ticket before then: the record may say origin's branch is where it is"

// branchRound reads what a run of ticket t needs to continue its branch,
// whose branches origin holds as on, before its claim and before the first of
// its two calls: the ticket's latest run by its comments (Ticket.LatestRun)
// and that run's record from the records (Store.ReadRun), judged by
// continuedAt; after a round the machine cut short (SentBackRecord), at
// either status, the record that round continued, read once by name and
// never followed further, and held to the ticket and the Builders on its
// repository as the latest is, whichever of them ran it, which the input is
// built from, so that a gate's report the
// cut-off round answered beside a review is shown again; after a settled
// record (settledAt), the record that one continued, read and held the same
// way, whose start the comments shown count from, so that what a person
// wrote at their merge or close is among them; at changes_requested, the
// review the mark names, read and judged as the round's input reads it, on
// the pull request open for the branch (markedReview); at ready after the
// machine's own return there (not Ticket.ReadiedByHand), the machine's
// return told by the run the ticket names as the one that sent it back
// (ReturnedBy) and not by the counts, where the latest record names a pull
// request, that one asked by its number, kept where the host answers it open
// into the base and settled where merged, closed, or into another base
// (claimNumbered, settled), since a person may have settled it during the
// session the machine ended, and kept unconfirmed where
// the host's answer alone failed (errNotAnswered), and else the pull request
// open for the branch; either ask best effort, a URL or an answer not held,
// or a failed ask for the open one, leaving the round with none, the claim's
// line saying why (claimOpen, untold); and
// the cause named as the claim's comment names it (Round.On), with no block
// built and no file read. Each refusal is the run's before its claim, made
// printable and then redacted, since a record is text a person can edit.
func (d *Driver) branchRound(ctx context.Context, t *ticket.Ticket, on map[string]string, b config.Builder, limits config.Limits, host codehost.Host, login string, redact func(string) string) (*branchRound, error) {
	r, err := d.readRound(ctx, t, on, b, limits, host, login, redact)
	if err != nil {
		return nil, errors.New(redact(err.Error()))
	}
	return r, nil
}

// readRound is branchRound before its refusals are redacted.
func (d *Driver) readRound(ctx context.Context, t *ticket.Ticket, on map[string]string, b config.Builder, limits config.Limits, host codehost.Host, login string, redact func(string) string) (*branchRound, error) {
	if len(on) == 0 {
		return nil, fmt.Errorf("it is %s, and origin holds no branch of it: a ticket at %s is claimed only to continue its branch, so a person sets it %s to run it anew, or closes it", t.Status, t.Status, ticket.StatusReady)
	}
	latest := t.LatestRun()
	if latest == "" {
		names := make([]string, 0, len(on))
		for name := range on {
			names = append(names, printable(name))
		}
		sort.Strings(names)
		return nil, fmt.Errorf("origin holds a branch of this ticket (%s), and no run of saasy's has written on the ticket, so no record says where its branch is%s", strings.Join(names, ", "), personsWork)
	}
	rec, err := d.Service.Store.ReadRun(latest)
	if err != nil {
		return nil, fmt.Errorf("the record of the ticket's latest run, %s, cannot be read, so whether origin's branch is where it says cannot be told: %s%s", printable(latest), printable(err.Error()), unread)
	}
	r := &branchRound{continued: rec, input: rec}
	sharing := d.sharing(t.To)
	if r.branch, r.commit, err = continuedAt(on, t, rec, sharing); err != nil {
		return nil, err
	}
	// The record the latest continued, read beside it once by name and held
	// to the ticket and the Builders on its repository, any one of which may
	// have run it: after a sent-back round the one the input is built from,
	// after a settled record the one whose start the comments given count from.
	beside := func(as string) (*ticket.RunRecord, error) {
		read, err := d.Service.Store.ReadRun(rec.Continues)
		switch {
		case err != nil:
			return nil, fmt.Errorf("the record of run %s, which the ticket's latest run %s continued and %s, cannot be read: %s%s", printable(rec.Continues), printable(rec.RunID), as, printable(err.Error()), unread)
		case read.IsShadow():
			return nil, fmt.Errorf("the record of run %s, which the ticket's latest run %s continued and %s, is a shadow of builder %s's, and no real run continues a shadow%s", printable(rec.Continues), printable(rec.RunID), as, printable(read.Builder), unread)
		case read.Ticket != t.ID:
			return nil, fmt.Errorf("the record of run %s, which the ticket's latest run %s continued and %s, is recorded for ticket %s of builder %s, not for this ticket of builder %s%s", printable(rec.Continues), printable(rec.RunID), as, printable(read.Ticket), printable(read.Builder), t.To, unread)
		case !slices.Contains(sharing, read.Builder):
			return nil, fmt.Errorf("the record of run %s, which the ticket's latest run %s continued and %s, is recorded for builder %s, which is neither this ticket's, %s, nor another registered on its repository; %s%s", printable(rec.Continues), printable(rec.RunID), as, printable(read.Builder), t.To, ticket.RegisterAgain(printable(read.Builder)), unread)
		}
		return read, nil
	}
	switch {
	case SentBackRecord(rec):
		if r.input, err = beside("which the round's input is built from"); err != nil {
			return nil, err
		}
	case settledAt(rec):
		if r.earlier, err = beside("since whose start the round's input gives the Chief's and the Architect's comments"); err != nil {
			return nil, err
		}
	}
	r.what = roundWhat(t, r.input)
	switch {
	case r.what == RoundReview || r.what == RoundGateReview:
		review, url, err := d.markedReview(ctx, t, rec, b, host, login, redact)
		if err != nil {
			return nil, err
		}
		r.review, r.pull = &review, url
	case t.Status == ticket.StatusReady && rec.PRURL != "" && !t.ReadiedByHand():
		// The machine's own return: a person's act on the host since is
		// theirs to settle, and never a second pull request's.
		switch pr, err := d.claimNumbered(ctx, t, rec, b, host, redact); {
		case errors.Is(err, errNotAnswered):
			// The URL holds to the Builder's repository and only the host's
			// answer failed: kept unconfirmed, for the ask after the gate.
			r.pull = printable(rec.PRURL)
			r.untold = fmt.Sprintf("This round keeps the pull request the ticket's latest run names, %s, unconfirmed: %s; it is asked again by its number after the gate, which settles or keeps it", redact(r.pull), redact(printable(err.Error())))
		case errors.Is(err, errPullNotHeld):
			// Best effort: the round goes on with none.
			r.untold = fmt.Sprintf("This round keeps no pull request from before its claim: the one the ticket's latest run names, %s: %s", redact(printable(rec.PRURL)), redact(printable(err.Error())))
		case err != nil:
			// The URL itself is not held, and is not said: its reason alone.
			r.untold = "This round keeps no pull request from before its claim: the one the ticket's latest run names is not asked for by its number: " + redact(printable(err.Error()))
		case pullSettled(pr, printable) != "":
			r.settled = &pr
		default:
			r.pull = pr.URL
		}
	default:
		if _, pr, err := d.claimOpen(ctx, t, rec, b, host, redact); err != nil {
			// Best effort: the round goes on with none.
			r.untold = fmt.Sprintf("This round keeps no pull request from before its claim: the one open for %s was not had of the code host: %s", redact(printable(rec.Branch)), redact(printable(err.Error())))
		} else {
			r.pull = pr.URL
		}
	}
	src := RoundSources{Ticket: t, Continued: r.input, Round: t.Round(), Machine: d.Service.Machine, Redact: redact}
	var review codehost.Review
	if r.review != nil {
		review = *r.review
	}
	if r.on, err = src.On(r.what, review); err != nil {
		return nil, err
	}
	return r, nil
}

// markedReview is the review the ticket's mark names, read and judged before
// the claim as the round's input gives it: on the pull request the host
// answers open for the branch of the latest record, rec, into its base
// (OpenPullFor, on the repository of the Builder's remote), held as the poll
// holds it (ticket.LatestPull's OtherHead), and refused where none is open, a
// merge or a close, or a person's work; its reviews read from the start
// (Reviews with the mark ""), and picked by MarkedReviewOf with the run's own
// login, the Builder's reviewers, the charter's [reviewer], and the run's
// redaction. It returns the
// review and the URL of the pull request it was read on, which a round sent
// back keeps (branchRound.kept).
func (d *Driver) markedReview(ctx context.Context, t *ticket.Ticket, rec *ticket.RunRecord, b config.Builder, host codehost.Host, login string, redact func(string) string) (codehost.Review, string, error) {
	refused := func(why string) (codehost.Review, string, error) {
		return codehost.Review{}, "", fmt.Errorf("the review the ticket's mark names is not read on the open pull request of the branch %s: %s", redact(printable(rec.Branch)), redact(printable(why)))
	}
	repo, pr, err := d.claimOpen(ctx, t, rec, b, host, redact)
	switch {
	case err != nil:
		return refused(err.Error())
	case pr.Number == 0:
		return refused("no pull request is open for the branch into " + baseBranch + ": the poll moves the ticket after a merge or a close only where its latest record names that pull request (pr_url), and a person settles it otherwise")
	}
	list, err := host.Reviews(ctx, repo, pr.Number, "")
	if err != nil {
		return refused(err.Error())
	}
	var app charter.Reviewer
	if d.Charter != nil {
		app = d.Charter.Reviewer
	}
	review, err := MarkedReviewOf(t, list, login, b.Reviewers, app, redact)
	return review, pr.URL, err
}

// claimOpen asks the host before a round's claim for the pull request open
// for the branch of the latest record, rec, into its base, on the repository
// of the Builder's remote (OpenPullFor), and holds it as the poll holds one,
// the head's names made printable, then redacted, then cut (heldNames,
// ticket.LatestPull's OtherHead): the repository and the pull request,
// number 0 where none is open; an error where the host could not be asked or
// the answer fails the hold, saying why.
func (d *Driver) claimOpen(ctx context.Context, t *ticket.Ticket, rec *ticket.RunRecord, b config.Builder, host codehost.Host, redact func(string) string) (codehost.Repo, codehost.PullState, error) {
	repo, err := codehost.ParseRemote(b.Remote)
	if err != nil {
		return repo, codehost.PullState{}, err
	}
	pr, err := host.OpenPullFor(ctx, repo, rec.Branch, baseBranch)
	if err != nil || pr.Number == 0 {
		return repo, codehost.PullState{}, err
	}
	if why := d.heldPull(t, rec, redact).OtherHead(pr); why != "" {
		return repo, codehost.PullState{}, errors.New(why)
	}
	return repo, pr, nil
}

// errNotAnswered is claimNumbered's error where the record's URL holds to the
// Builder's repository and the host's answer alone failed (a 5xx, a throttle,
// a timeout, the network): the round keeps that pull request unconfirmed.
var errNotAnswered = errors.New("the code host was not asked whole for it by its number")

// claimNumbered asks the host before a round's claim, at ready after the
// machine's own return there, for the pull request the latest record, rec,
// names (pr_url):
// its URL held to the repository of the Builder's remote as the poll holds a
// record's (ticket.LatestPull's Elsewhere), which parses it, since a record
// is text a person can edit and no other repository is asked on its say-so;
// then asked by its number (PullRequest) and held as claimOpen holds the open
// one (OtherHead). It returns the pull request, its URL the record's made
// printable, in whatever state the host answers it; or why not, of three
// kinds: the URL not held (Elsewhere's words alone, which name no URL); the
// host's answer not had, wrapping errNotAnswered; and an answer that fails
// the hold, wrapping errPullNotHeld.
func (d *Driver) claimNumbered(ctx context.Context, t *ticket.Ticket, rec *ticket.RunRecord, b config.Builder, host codehost.Host, redact func(string) string) (codehost.PullState, error) {
	held := d.heldPull(t, rec, redact)
	if why := held.Elsewhere(b.Remote); why != "" {
		return codehost.PullState{}, errors.New(why)
	}
	// Elsewhere parsed both and held them to each other: neither fails here.
	repo, _ := codehost.ParseRemote(b.Remote)
	_, number, _ := codehost.ParsePullURL(rec.PRURL)
	pr, err := host.PullRequest(ctx, repo, number)
	if err != nil {
		return codehost.PullState{}, fmt.Errorf("%w: %v", errNotAnswered, err)
	}
	if why := held.OtherHead(pr); why != "" {
		return codehost.PullState{}, fmt.Errorf("the code host answers it, and %w: %s", errPullNotHeld, why)
	}
	pr.URL = printable(rec.PRURL)
	return pr, nil
}

// roundComment is the comment of a round's claim: the round, the ticket's
// said as the claim reads it under the records lock (ticket.RoundsPlace), on
// the cause the round answers; and
// a line saying why the round keeps no pull request from before its claim, or
// keeps one unconfirmed, where it does (untold).
func roundComment(r *branchRound) string {
	said := fmt.Sprintf("round `%s` on %s", ticket.RoundsPlace, r.on)
	if r.untold != "" {
		said += "\n" + r.untold
	}
	return said
}

// holdComment is the comment of the write a run makes in place of its claim
// at a round that waits for the Chief's approval: the wait's own
// (ticket.WaitComment), the round as the write reads it and the review the
// mark holds where there is one, and for a round, r, the commit the branch is
// at.
func holdComment(t *ticket.Ticket, r *branchRound) string {
	said := ticket.WaitComment(t.ID, t.LastReview)
	if r != nil {
		said += fmt.Sprintf("; the branch is at `%s`", shortCommit(r.commit))
	}
	return said
}

// waitRecord is the record of a write in place of a round's claim that starts
// no session, the hold's whole, rec being
// the run's own: the run rec names, of the continued run's branch and base,
// the commit the branch is at as continued_commit, continues that run; its
// round the ticket's, which the write names under the records lock; no
// session, no verified commit, pushed not set, and no failure, as every round
// that pushed nothing, so that the next round continues the branch from that
// commit (continuedAt); and the pull request the ticket has (named).
func waitRecord(rec ticket.RunRecord, r *branchRound) *ticket.RunRecord {
	c := r.continued
	rec.Continues, rec.Branch, rec.BaseCommit, rec.ContinuedCommit = c.RunID, r.branch, c.BaseCommit, r.commit
	rec.PRURL = r.named()
	rec.Gate = []ticket.GateResult{}
	return &rec
}

// holdRecord is the record of the hold's write in place of a claim, rec being
// the run's own: for a round, r, waitRecord's; for a new run, nothing of a
// branch, as the limit's (limitRecord). Either names the ticket's round,
// which the write gives it under the records lock.
func holdRecord(rec ticket.RunRecord, r *branchRound) *ticket.RunRecord {
	if r == nil {
		return limitRecord(rec, nil)
	}
	return waitRecord(rec, r)
}

// holdForApproval is the write a run makes in place of its claim at a round
// that waits for the Chief's approval, a new run's or a round's, threshold
// being the rounds of its Builder that start on their own, a's record the
// hold's (holdRecord): the ticket moved to blocked from the status the run
// read it at, the approval judged again under the records lock
// (ticket.Service.HoldForApproval), with holdComment, pushed as a claim is,
// and the run's ID announced as a claim's is. Nothing is said to the code
// host. A refusal under the lock writes nothing: a *ticket.ApprovedError
// where the round needs no approval it lacks there, and the claim's other
// refusals, a person's move since among them. Any other error leaves the
// records as a claim's write leaves them on that error (ticket.Service's
// transition: an unattended push lost is undone).
func (d *Driver) holdForApproval(a *attempt, t *ticket.Ticket, r *branchRound, threshold int) error {
	at := a.now()
	a.rec.EndedAt = &at
	if err := a.write(func(ctx context.Context, comment string) error {
		_, err := a.own.HoldForApproval(ctx, t.ID, []string{t.Status}, threshold, comment, a.rec)
		return err
	}, holdComment(t, r)); err != nil {
		return err
	}
	res := a.res
	res.RunID, res.Status, res.RunDir, res.Waits, res.Attempt, res.Round = a.rec.RunID, ticket.StatusBlocked, a.dir, true, a.rec.Attempt, a.rec.Round
	if r != nil {
		res.Branch, res.Continues, res.ContinuedCommit = r.branch, a.rec.Continues, a.rec.ContinuedCommit
	}
	if d.Announce != nil {
		d.Announce(a.rec.RunID)
	}
	d.say("run %s: ticket %s is blocked: round %d waits for the Chief's approval; no session was started", a.rec.RunID, t.ID, a.rec.Round)
	return nil
}

// heldEnded is what a run that wrote its ticket blocked at a round that waits
// for the Chief's approval ends with, res being its result: it started no
// session.
func heldEnded(res *Result, id string, r *branchRound) error {
	at := ""
	if r != nil {
		at = fmt.Sprintf(", its branch %s at origin at %s", r.branch, shortCommit(r.commit))
	}
	return fmt.Errorf("run %s of ticket %s started no session: round %d waits for the Chief's approval, so the ticket is blocked%s. `saasy ticket approve %s` approves that round, or `saasy ticket close %s` ends it", res.RunID, id, res.Round, at, id, id)
}

// limitComment is the comment of the write a run makes in place of its claim
// at the runs of its ticket's round (blockAtLimit): the runs as the write
// reads them (ticket.RunsPlace), the limit, the commit the branch is at where
// the run is a round, r, and the way on.
func limitComment(id string, limit int, r *branchRound) string {
	at, on := "", "runs it again"
	if r != nil {
		at, on = fmt.Sprintf("; the branch is at `%s`", shortCommit(r.commit)), "continues the branch; a comment before it is the Builder's input"
	}
	return fmt.Sprintf("runs of the round exhausted (`%s` of `%d`, runs_per_round)%s, and no session is started. `saasy ticket update %s --status ready` %s; or `saasy ticket close %s`. `saasy ticket update %s --status backlog` parks it.", ticket.RunsPlace, limit, at, id, on, id, id)
}

// limitRecord is the record of the write in place of a claim at the runs of
// its ticket's round, rec being the run's own: for a round, r, the hold's
// record's shape (waitRecord) but for the run it would have continued, which
// it does not name, so that the round after it tells the two apart (limited)
// and continues the branch from the commit it names, its attempt saying it is
// a round's; for a new run, nothing of a branch. Either names the ticket's
// round, which the write gives it under the records lock.
func limitRecord(rec ticket.RunRecord, r *branchRound) *ticket.RunRecord {
	if r == nil {
		rec.Gate = []ticket.GateResult{}
		return &rec
	}
	limited := waitRecord(rec, r)
	limited.Continues = ""
	return limited
}

// blockAtLimit is the write a run makes in place of its claim at the runs of
// its ticket's round, limit being the limits' runs_per_round, a's record the
// limit's (limitRecord): the ticket moved to blocked from the status the run
// read it at, the round's runs judged again under the records lock
// (ticket.Service.BlockAtLimit), with limitComment, pushed as a claim is, and
// the run's ID announced as a claim's is. Nothing is said to the code host. A
// refusal under the lock writes nothing: a *ticket.BelowLimitError where the
// runs are below the limit there, as a person's ready leaves them, and the
// claim's other refusals.
func (d *Driver) blockAtLimit(a *attempt, t *ticket.Ticket, r *branchRound, limit int) error {
	at := a.now()
	a.rec.EndedAt = &at
	if err := a.write(func(ctx context.Context, comment string) error {
		_, err := a.own.BlockAtLimit(ctx, t.ID, []string{t.Status}, limit, comment, a.rec)
		return err
	}, limitComment(t.ID, limit, r)); err != nil {
		return err
	}
	res := a.res
	res.RunID, res.Status, res.RunDir, res.AtLimit, res.Attempt, res.Round = a.rec.RunID, ticket.StatusBlocked, a.dir, true, a.rec.Attempt, a.rec.Round
	if r != nil {
		res.Branch, res.Continues, res.ContinuedCommit = r.branch, r.continued.RunID, r.commit
	}
	if d.Announce != nil {
		d.Announce(a.rec.RunID)
	}
	d.say("run %s: ticket %s is blocked at the runs of round %d, %d at most; no session was started", a.rec.RunID, t.ID, a.rec.Round, limit)
	return nil
}

// limitEnded is what a run that wrote its ticket blocked at the runs of its
// round ends with, res being its result: it started no session.
func limitEnded(res *Result, id string, r *branchRound, limit int) error {
	at := ""
	if r != nil {
		at = fmt.Sprintf(", its branch %s at origin at %s", r.branch, shortCommit(r.commit))
	}
	return fmt.Errorf("run %s of ticket %s started no session: the runs of its round are at the limit of %d (runs_per_round), so the ticket is blocked%s. `saasy ticket update %s --status ready` starts the round's runs again, `saasy ticket update %s --status backlog` parks it, or `saasy ticket close %s` ends it", res.RunID, id, limit, at, id, id, id)
}

// settledAnswer is what the host answered of a round's settled pull request,
// r.settled (pullSettled), its base's name made printable, with the run's
// secrets taken out by redact, and only then cut, in oneLine's order
// (body.go).
func settledAnswer(r *branchRound, redact func(string) string) string {
	return pullSettled(*r.settled, func(name string) string { return clipRunes(redact(name), baseSaid, "...") })
}

// settledComment is the comment of the write a round makes in place of its
// claim on a settled pull request (settleAtClaim): the run, the pull request
// and what the host answered of it, the run after whose end the machine
// returned the ticket to ready, that a person settled it during the session
// the machine ended, and that the poll settles the ticket from it; and where
// the host answers its head at another commit than the one origin holds the
// branch at, both, and nothing of which commit a merge holds, which the host's
// answer does not say. The host's text is made printable, has the run's
// secrets taken out, and only then is cut.
func settledComment(id string, r *branchRound, redact func(string) string) string {
	pr := r.settled
	said := fmt.Sprintf("run `%s` found the pull request `%s` %s before its claim: the machine returned the ticket to ready after run `%s` ended, and a person settled the pull request during the session the machine ended. No session is started and no pull request is opened, and the poll settles the ticket from it, a merge to done and a close to failed", id, pr.URL, settledAnswer(r, redact), printable(r.continued.RunID))
	if pr.Head != r.commit {
		said += fmt.Sprintf(". The host answers its head as `%s`, and origin holds the branch at `%s`", shortCommit(redact(printable(pr.Head))), shortCommit(r.commit))
	}
	return said
}

// settledRecord is the record of the write in place of a round's claim on a
// settled pull request, rec being the run's own: the hold's record's shape
// (waitRecord), no session, no verified commit, pushed not set, and no
// failure, so that a person's ready after the poll's close continues the
// branch from the commit it names (continuedAt), with the pull request as its
// pr_url, which the poll watches.
func settledRecord(rec ticket.RunRecord, r *branchRound) *ticket.RunRecord {
	settled := waitRecord(rec, r)
	settled.PRURL = r.settled.URL
	return settled
}

// settleAtClaim is the write a round makes in place of its claim at ready
// where the machine made the last move there and the host answers the pull
// request the latest record names merged, closed, or into another base
// (r.settled), a's
// record the settled one's (settledRecord): the ticket moved to in_review,
// for the poll to settle, the machine's move and the latest run judged again
// under the records lock (ticket.Service.SettleAtClaim), with
// settledComment, pushed as a claim is, and the run's ID announced as a
// claim's is. No session is started, no branch fetched, no clone made, and
// nothing said to the code host. A refusal under the lock (a person's ready
// since, another run since) writes nothing; any other error leaves the
// records as a claim's write leaves them on that error (ticket.Service's
// transition: an unattended push lost is undone).
func (d *Driver) settleAtClaim(a *attempt, t *ticket.Ticket, r *branchRound) error {
	at := a.now()
	a.rec.EndedAt = &at
	if err := a.write(func(ctx context.Context, comment string) error {
		_, err := a.own.SettleAtClaim(ctx, t.ID, comment, a.rec)
		return err
	}, settledComment(a.rec.RunID, r, func(s string) string { return redact(s, a.secrets) })); err != nil {
		return err
	}
	res := a.res
	res.RunID, res.Status, res.Branch, res.RunDir, res.PRURL, res.Settled = a.rec.RunID, ticket.StatusInReview, r.branch, a.dir, a.rec.PRURL, true
	res.Continues, res.Round, res.ContinuedCommit, res.Attempt = a.rec.Continues, a.rec.Round, a.rec.ContinuedCommit, a.rec.Attempt
	if d.Announce != nil {
		d.Announce(a.rec.RunID)
	}
	d.say("run %s: ticket %s is in_review on the pull request %s, which a person settled on the code host; no session was started", a.rec.RunID, t.ID, a.rec.PRURL)
	return nil
}

// settledEnded is what a run that wrote its ticket in_review on a settled
// pull request ends with, res being its result: it started no session. The
// record's text it names is said through redact.
func settledEnded(res *Result, id string, r *branchRound, redact func(string) string) error {
	return errors.New(redact(fmt.Sprintf("run %s of ticket %s started no session: the pull request %s, which the machine's return to ready after run %s would have kept, is %s on the code host, settled by a person during the session the machine ended, so the ticket is in_review for the poll to settle, a merge to done and a close to failed", res.RunID, id, res.PRURL, printable(r.continued.RunID), settledAnswer(r, redact))))
}

// roundInput is the input of round r of ticket t, as the ticket was read
// before the claim: the branch's
// commits since its base, read in the daemon's checkout once the first call
// has fetched the branch (fetched.From), the round the claim will write,
// this machine's name, and the run's redaction; then the review, the gate's
// report, the report and then the review, or how the last run ended, as r
// answers.
func (d *Driver) roundInput(ctx context.Context, repo vcs.BuilderRepo, r *branchRound, t *ticket.Ticket, fetched vcs.Branch, redact func(string) string) (*Round, error) {
	commits, err := repo.Subjects(ctx, r.continued.BaseCommit, fetched.From)
	if err != nil {
		return nil, err
	}
	src := RoundSources{Ticket: t, Continued: r.input, Earlier: r.earlier, Commits: commits, Round: t.Round(), Machine: d.Service.Machine, Redact: redact}
	switch {
	case (r.what == RoundReview || r.what == RoundGateReview) && r.review == nil:
		return nil, fmt.Errorf("a round that answers a review is not built without the review")
	case r.what == RoundReview:
		return src.Review(*r.review)
	case r.what == RoundGateReview:
		return src.GateAndReview(d.Paths, *r.review)
	case r.what == RoundGate:
		return src.Gate(d.Paths)
	}
	return src.End()
}

// continued is the second of a round's two calls, which makes the clone
// (vcs.BuilderRepo.ContinueAt), or the Driver's continueAt where a test sets
// one.
func (d *Driver) continued(ctx context.Context, repo vcs.BuilderRepo, round vcs.Branch) (vcs.Branch, error) {
	if d.continueAt != nil {
		return d.continueAt(ctx, repo, round)
	}
	return repo.ContinueAt(ctx, round)
}

// roundAgain reads ticket *t again after its round's claim was refused as
// moved (ticket.RoundMovedError), and builds its round anew into *r from the
// ticket as it reads now, on the branches origin held, on: held to what the
// run fetched and cloned, the branch, its commit, and its base, since the
// clone is not made again, and refused where its pull request is now settled
// on the host, whose write the next run makes with no clone (settleAtClaim).
// Each refusal is the run's before its claim.
func (d *Driver) roundAgain(ctx context.Context, t **ticket.Ticket, r **branchRound, on map[string]string, b config.Builder, limits config.Limits, host codehost.Host, login string, redact func(string) string) error {
	read, err := d.readAgain(*t)
	if err != nil {
		return err
	}
	again, err := d.branchRound(ctx, read, on, b, limits, host, login, redact)
	if err != nil {
		return err
	}
	was := *r
	switch {
	case again.branch != was.branch || again.commit != was.commit || again.continued.BaseCommit != was.continued.BaseCommit:
		return fmt.Errorf("the ticket's latest run, read again, does not say the branch is where the clone was made, %s at %s on its base: start the run again", was.branch, shortCommit(was.commit))
	case again.settled != nil:
		return fmt.Errorf("the ticket, read again, has its pull request %s %s on the code host, which the machine's return to ready would have kept: start the run again, which writes it in_review for the poll with no session", redact(again.settled.URL), settledAnswer(again, redact))
	}
	*t, *r = read, again
	return nil
}

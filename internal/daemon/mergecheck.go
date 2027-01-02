package daemon

// This file checks a merge that saasy made, or may have, before its ticket is
// done: nothing in the ask for a merge holds main to the commit that the gate
// judged, so what came of it is looked at after. A merge that a person made is
// never checked.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A slow fetch or poll must leave time to write a local pause within
// the poll's original deadline, including a pause owed from a prior tick.
func reserveForPause(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, _ := ctx.Deadline()
	return context.WithTimeout(ctx, time.Until(deadline)/2)
}

// Keep the poll's guards on status and run. Only the merge record comes
// from the pull here, and the move to done checks it again under the lock.
func (s *server) checkMerge(ctx context.Context, o *openPull, pr codehost.PullState) (said string, ok bool) {
	if config.IsPersonsLogin(pr.MergedBy) || o.host.merger == nil {
		return "", true
	}
	var fetchErr error
	if s.svc.Repo != nil {
		pull, cancel := reserveForPause(ctx)
		result, err := pullAtTick(s.svc, pull)
		cancel()
		if err != nil && result.FetchErr == nil {
			s.holdForMerge(*o, fmt.Sprintf("the records for ticket %s could not be pulled: %v", o.t.ID, err), false)
			return "", false
		}
		fetchErr = errors.Join(result.RequireFetch(), err)
	}
	fresh, readErr := s.svc.Store.ReadTicket(o.t.ID)
	if readErr != nil || fresh.Merge == nil && fetchErr != nil {
		why := fmt.Sprintf("the merge record of ticket %s could not be confirmed: %v", o.t.ID, errors.Join(fetchErr, readErr))
		s.holdForMerge(*o, why, false)
		return "", false
	}
	if fetchErr != nil {
		s.pollSay("merge record of "+o.t.ID, "the merge is checked by this machine's copy of the records", fetchErr.Error(), o.attrs...)
	} else {
		delete(s.polls.said, "merge record of "+o.t.ID)
	}
	checked := *o.t
	checked.Merge = fresh.Merge
	o.t = &checked
	check, err := s.checksMerger(ctx, *o, pr)
	why := ""
	if check && err == nil {
		why, err = s.mergeMismatch(ctx, *o, pr)
	}
	switch {
	case err != nil:
		s.pollFailed(err, o.repo.Host, o.rec.PRURL, "the pull request is merged, and whether the merge needs a check or matches the record could not be told, so the ticket stays as it is. It is looked at again in five minutes", o.tick, o.attrs)
		return "", false
	case !check:
		return "", true
	case why == "":
		return fmt.Sprintf(", as saasy was about to ask: its one parent is `%s`, and its files are those of `%s`", o.t.Merge.Base, testedCommit(o.t.Merge)), true
	}
	return s.pauseForMerge(ctx, *o, pr, why)
}

// With a record, check even an unnamed merger. The App may have changed.
func (s *server) checksMerger(ctx context.Context, o openPull, pr codehost.PullState) (bool, error) {
	switch {
	case o.t.Merge != nil:
		return true, nil
	case pr.MergedBy == "" || o.host.entry.Identity != config.IdentityApp || o.tick.charter.MergeQueue.Approver == "":
		return false, nil
	}
	own, err := s.loginHere(ctx, o.repo, o.host.host, o.tick)
	return err == nil && strings.EqualFold(pr.MergedBy, own), err
}

// The gate ran on the head with the recorded base. Both the comparison
// and what the ticket says of it must use that same source of files.
func testedCommit(m *ticket.Merge) string { return m.Head }

// Two commits with the same tree hold the same files.
func (s *server) mergeMismatch(ctx context.Context, o openPull, pr codehost.PullState) (string, error) {
	asked := o.t.Merge
	if pr.MergeCommit == "" {
		return "", errors.New("the host names no merged commit")
	}
	if asked == nil {
		return "the ticket holds no record of a merge that saasy was about to ask for", nil
	}
	made, err := o.host.merger.CommitObject(ctx, o.repo, pr.MergeCommit)
	if err != nil {
		return "", err
	}
	tested, err := o.host.merger.CommitObject(ctx, o.repo, testedCommit(asked))
	if err != nil {
		return "", err
	}
	var not []string
	switch {
	case len(made.Parents) != 1:
		not = append(not, fmt.Sprintf("it has %d parents, and a squash has one", len(made.Parents)))
	case made.Parents[0] != asked.Base:
		not = append(not, fmt.Sprintf("its parent is %s, and %s stood at %s in the record", shortID(made.Parents[0]), run.BaseBranch, shortID(asked.Base)))
	}
	if made.Tree != tested.Tree {
		not = append(not, fmt.Sprintf("its files are not those of %s, the head that the gate passed", shortID(testedCommit(asked))))
	}
	return strings.Join(not, ", and "), nil
}

// A pause already there may be a person's or our own before a restart.
func (s *server) pauseForMerge(ctx context.Context, o openPull, pr codehost.PullState, why string) (said string, ok bool) {
	reason := s.o.Secrets.RedactPrintable(fmt.Sprintf("the merge of ticket %s's pull request by %s, %s, is not what saasy was about to ask for: %s", o.t.ID, orUnknown(pr.MergedBy), shortID(pr.MergeCommit), why))
	before, err := s.pauseAfterCheck(ctx, o.rec.RunID, reason)
	if err != nil {
		s.holdForMerge(o, reason, true)
		s.pollSay("merge pause of "+o.t.ID, reason+", and the project could not be paused for it", err.Error(), o.attrs...)
		return "", false
	}
	said = fmt.Sprintf(", and that is not what saasy was about to ask for: %s. So `%s` may hold work that no gate judged, and ", why, run.BaseBranch)
	if before == nil {
		said += "the project is paused for it. "
	} else {
		said += fmt.Sprintf("the project was paused already, by `%s@%s`, with the reason \"%s\", and that pause stays as it was. ", before.Pause.By, before.Pause.Machine, before.Pause.Reason)
	}
	return said + fmt.Sprintf("Once a person has looked at `%s`, `%s` lifts the pause", run.BaseBranch, ticket.UnpauseCommand(s.o.Project)), true
}

func (s *server) pauseAfterCheck(ctx context.Context, runID, reason string) (*ticket.PausedError, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	var before *ticket.PausedError
	_, err := s.svc.As(config.ActorSaasy, runID).Pause(ctx, reason)
	if err != nil && !errors.As(err, &before) {
		return nil, err
	}
	clear(s.polls.mergeHolds)
	s.log.Error(reason + ". Now the project is paused")
	return before, nil
}

// A missing record while offline is a hold too, but never a reason to
// write a pause. Only a fresh check can establish that mismatch.
type mergeHold struct {
	run    string
	record *ticket.Merge
	reason string
	pause  bool
}

func (s *server) mergePauseStands() bool {
	pause, err := s.svc.Store.ReadPause()
	if err != nil {
		s.pollSay("merge pause", "the project's pause could not be confirmed after a merge", err.Error())
		return false
	}
	delete(s.polls.said, "merge pause")
	if pause != nil {
		clear(s.polls.mergeHolds)
	}
	return pause != nil
}

func (s *server) holdForMerge(o openPull, reason string, pause bool) {
	if s.mergePauseStands() {
		return
	}
	if s.polls.mergeHolds == nil {
		s.polls.mergeHolds = make(map[string]*mergeHold)
	}
	if len(s.polls.mergeHolds) == 0 {
		s.log.Error(problemWords(problemMerge), "why", reason)
	}
	s.polls.mergeHolds[o.t.ID] = &mergeHold{o.rec.RunID, o.t.Merge, reason, pause}
	s.found(problemMerge)
}

func (s *server) pendingPauses() map[string]*mergeHold {
	p := &s.polls
	if s.mergePauseStands() {
		return nil
	}
	retry := make(map[string]*mergeHold)
	for id, h := range p.mergeHolds {
		k, watched := p.latest[id]
		if !watched {
			delete(p.mergeHolds, id)
			continue
		}
		s.found(problemMerge)
		if h.pause && k.rec != nil && k.rec.RunID == h.run {
			retry[id] = h
		}
	}
	return retry
}

// Retry the pause between polls without asking the host sooner. A check
// made in this poll supersedes the saved result, even when it failed too.
func (s *server) retryMergePauses(ctx context.Context, retry map[string]*mergeHold) {
	for id, h := range retry {
		if s.polls.mergeHolds[id] != h {
			continue
		}
		t, err := s.svc.Store.ReadTicket(id)
		if err == nil && t.HoldsMerge(h.record) && t.LatestRun() == h.run {
			_, err = s.pauseAfterCheck(ctx, h.run, h.reason)
		}
		if err != nil {
			s.pollSay("merge pause of "+id, h.reason+", and the project could not be paused for it", err.Error(), "ticket", id)
		}
	}
}

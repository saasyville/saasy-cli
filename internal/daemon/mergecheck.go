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

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// checkMerge is what the ticket says of o's merge, pr, beside that it was
// made: "" for a person's. A merge of saasy's that is not what it asked for
// pauses the project before the ticket is done, so that a daemon that stops
// between the two looks at the merge again. ok is false where the host did
// not say enough yet, which is said, or the pause was not written.
func (s *server) checkMerge(ctx context.Context, o openPull, pr codehost.PullState) (said string, ok bool) {
	ours, err := s.saasysMerge(ctx, o, pr)
	why := ""
	if ours && err == nil {
		why, err = s.mergeMismatch(ctx, o, pr)
	}
	switch {
	case err != nil:
		s.pollFailed(err, o.repo.Host, o.rec.PRURL, "the pull request is merged, and whether saasy made the merge, and as it asked, could not be told, so the ticket stays as it is; it is looked at again in five minutes", o.tick, o.attrs)
		return "", false
	case !ours:
		return "", true
	case why == "":
		return fmt.Sprintf(", as saasy asked: its one parent is `%s`, and its files are those of `%s`", o.t.Merge.Base, o.t.Merge.Head), true
	}
	return s.pauseForMerge(ctx, o, pr, why)
}

// saasysMerge says whether the merge is taken as saasy's. A person's never is.
// Where the ticket holds what saasy was about to merge, any other is, a bot's of
// whatever name and one whose merger the host does not name among them: the App
// may have been renamed or replaced since, and the setup be gone. Where the
// ticket holds none, it goes by the App's own login, and where nothing in the
// setup says that saasy may have merged, it asks the host nothing.
func (s *server) saasysMerge(ctx context.Context, o openPull, pr codehost.PullState) (bool, error) {
	switch {
	case o.host.merger == nil || config.IsPersonsLogin(pr.MergedBy):
		return false, nil
	case o.t.Merge != nil:
		return true, nil
	case pr.MergedBy == "" || o.host.entry.Identity != config.IdentityApp || o.tick.charter.MergeQueue.Approver == "":
		return false, nil
	}
	own, err := s.loginHere(ctx, o.repo, o.host.host, o.tick)
	return err == nil && strings.EqualFold(pr.MergedBy, own), err
}

// mergeMismatch is how the merged commit is not the squash that the ticket
// says saasy asked for, "" where it is. Two commits with one tree hold the
// same files, so neither is fetched.
func (s *server) mergeMismatch(ctx context.Context, o openPull, pr codehost.PullState) (string, error) {
	asked := o.t.Merge
	if asked == nil {
		return "the ticket holds no record of a merge that saasy asked for", nil
	}
	if pr.MergeCommit == "" {
		return "", errors.New("the host names no merged commit")
	}
	made, err := o.host.merger.CommitObject(ctx, o.repo, pr.MergeCommit)
	if err != nil {
		return "", err
	}
	head, err := o.host.merger.CommitObject(ctx, o.repo, asked.Head)
	if err != nil {
		return "", err
	}
	var not []string
	switch {
	case len(made.Parents) != 1:
		not = append(not, fmt.Sprintf("it has %d parents, and a squash has one", len(made.Parents)))
	case made.Parents[0] != asked.Base:
		not = append(not, fmt.Sprintf("its parent is %s, and %s stood at %s when saasy asked", shortID(made.Parents[0]), run.BaseBranch, shortID(asked.Base)))
	}
	if made.Tree != head.Tree {
		not = append(not, fmt.Sprintf("its files are not those of %s, the head that the gate passed", shortID(asked.Head)))
	}
	return strings.Join(not, ", and "), nil
}

// pauseForMerge pauses the project for a merge that is not what saasy asked
// for. A pause that is there stays as it is, one that an earlier try of this
// wrote among them, and the ticket says whose it is and why, so that nothing
// has to tell the two apart. The records are pulled first, so that another
// machine's is seen; where origin gives no answer, the project is paused here
// all the same.
func (s *server) pauseForMerge(ctx context.Context, o openPull, pr codehost.PullState, why string) (said string, ok bool) {
	reason := fmt.Sprintf("saasy's merge of ticket %s's pull request, %s, is not what it asked for: %s", o.t.ID, orUnknown(shortID(pr.MergeCommit)), why)
	if err := s.svc.Refresh(ctx); err != nil {
		s.log.Warn("the records could not be brought up to date before the project's pause, which is set on this machine all the same", append(o.attrs, "why", err.Error())...)
	}
	var before *ticket.PausedError
	if !s.pollWrite(ctx, o.watch, "a merge that saasy made is not what it asked for, and the project could not be paused for it; it is tried again at the next ask", o.attrs, func(ctx context.Context) error {
		_, err := s.svc.As(config.ActorSaasy, o.rec.RunID).Pause(ctx, reason)
		if errors.As(err, &before) {
			return nil
		}
		return err
	}) {
		return "", false
	}
	s.log.Error("a merge that saasy made is not what it asked for, and the project is paused", append(o.attrs, "commit", pr.MergeCommit, "why", why)...)
	said = fmt.Sprintf(", and that is not what saasy asked for: %s. So `%s` may hold work that no gate judged, and ", why, run.BaseBranch)
	if before == nil {
		said += "the project is paused for it. "
	} else {
		said += fmt.Sprintf("the project was paused already, by `%s@%s`, with the reason \"%s\", and that pause stays as it was. ", before.Pause.By, before.Pause.Machine, before.Pause.Reason)
	}
	return said + fmt.Sprintf("Once a person has looked at `%s`, `%s` lifts the pause", run.BaseBranch, ticket.UnpauseCommand(s.o.Project)), true
}

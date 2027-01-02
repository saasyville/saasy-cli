package daemon

// This file merges a pull request that the charter's approver has approved
// after they were asked. It moves no ticket: whatever the host answers, the
// poll's next look at the pull request does.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// coAuthorTrailer is the trailer by which a host counts a commit's second
// author.
const coAuthorTrailer = "Co-authored-by"

// mergeApproved merges o, whose word stands and was asked by, as ask says,
// where everything that a merge is held to holds, and else says why not. The
// approval is looked for among all the reviews, since the poll's mark may have
// passed it, and everything else is asked after it was seen, so that nothing
// older than the approval is gone by.
func (s *server) mergeApproved(ctx context.Context, o openPull, ask ticket.MergeAsk) {
	const notNow = "nothing is merged on this answer of a pull request that is said to be ready to merge; the next ask of it looks again"
	queue, words := o.tick.charter.MergeQueue, waitWords{merging: true}
	switch {
	case queue.Approver == "":
		s.waitMerge(ctx, o, ask, ticket.WaitNoApprover, words)
		return
	case o.host.entry.Identity != config.IdentityApp:
		s.waitMerge(ctx, o, ask, ticket.WaitTokenMode, words)
		return
	case o.host.merger == nil:
		s.logOfWord(o, notNow, "saasy has no way to merge on the host")
		return
	case o.tick.held[o.repo.Host]:
		s.logOfWord(o, notNow, "the host answered for its rate limit, and is asked nothing more in this tick")
		return
	}
	list, err := o.host.merger.Verdicts(ctx, o.repo, o.number)
	if err != nil {
		s.lookFailed(o, err)
		return
	}
	approval, wait := approvalOf(list.Reviews, queue, o.t.MergeReady.Commit, ask.AskedAt)
	words.approval = approval
	switch {
	case list.ForAPerson:
		s.logOfWord(o, notNow, "the host holds more reviews of it than saasy reads, so which is the approver's last is not known")
		return
	case wait == ticket.MayMerge:
	// A young review may be the approver's next.
	case list.Young:
		s.logOfWord(o, notNow, string(answerYoung))
		return
	case wait == "":
		s.waitsNoMore(ctx, o, ask)
		return
	default:
		s.waitMerge(ctx, o, ask, wait, words)
		return
	}
	passes := ""
	switch {
	case o.came != answerClear:
		passes = string(o.came)
	case list.Young:
		passes = string(answerYoung)
	case unjudged(list.Reviews, o.t.LastReview):
		passes = string(answerLate)
	}

	pr, wait, err := s.hostWait(ctx, o, &words)
	switch {
	case err != nil:
		s.lookFailed(o, err)
		return
	case pr.State != codehost.PullOpen:
		s.settled(ctx, o, pr)
		return
	}
	paused, ok := s.readWord(&o)
	if !ok {
		return
	}
	ask = o.t.AskOfWord()
	// Every kind but these two is a reason to wait, and is said as it is.
	//exhaustive:ignore
	switch here := s.mergeWait(o.watch, ask, pr.Head, o.repo.Host, queue, paused); here {
	case ticket.AskedAlready:
		if held := s.heldWait(o.watch, paused); held != "" && !o.postsNow(held) {
			wait = held
		}
	case ticket.MayAsk:
		// Another word was said meanwhile, which nobody is asked by yet.
		return
	default:
		wait = here
	}
	if wait == ticket.MayMerge && s.architectNotTaken {
		wait = ticket.WaitNotTaken
	}
	if goes, why := s.runGoes(o.t.ID); goes && passes == "" {
		passes = "a run of the ticket goes here: " + why
	}
	switch {
	case wait != ticket.MayMerge:
		s.waitMerge(ctx, o, ask, wait, words)
		return
	case passes != "":
		s.logOfWord(o, notNow, passes)
		return
	}
	merge := ticket.Merge{Word: ask.ID, Head: ask.Commit, Base: words.main, Approval: approval.ID, Login: approval.Author}
	if s.writeMerge(ctx, &o, ask, merge, approval) {
		s.mergeNow(ctx, o, pr, words)
	}
}

// approvalOf is the approver's last review that says yes or no, and MayMerge
// where it approves commit and was given after they were asked. The kind is ""
// where no approval is there yet, one of earlier work from before the ask
// among them. A dismissed review counts as their last, since what it said
// first is not told.
func approvalOf(reviews []codehost.Review, queue charter.MergeQueue, commit string, asked time.Time) (codehost.Review, ticket.MergeWait) {
	var last codehost.Review
	for _, r := range reviews {
		if queue.IsApprover(r.Author) && r.Verdict != codehost.VerdictCommented {
			last = r
		}
	}
	after := last.SubmittedAt.After(asked)
	switch {
	case last.Verdict != codehost.VerdictApproved || last.Commit != commit && !after:
		return last, ""
	case last.Commit != commit:
		return last, ticket.WaitOtherApproval
	case !after:
		return last, ticket.WaitEarlyApproval
	}
	return last, ticket.MayMerge
}

// unjudged says whether reviews, all there are in their order, hold one after
// mark, the last that the poll has judged.
func unjudged(reviews []codehost.Review, mark string) bool {
	return slices.IndexFunc(reviews, func(r codehost.Review) bool { return r.ID == mark })+1 < len(reviews)
}

// hostWait asks the host, now that the approval is there, for the pull
// request again, for the rule that wants an approval, and for main last: the
// merge itself holds the head by its ID and main by nothing.
func (s *server) hostWait(ctx context.Context, o openPull, words *waitWords) (codehost.PullState, ticket.MergeWait, error) {
	pr, err := o.host.host.PullRequest(ctx, o.repo, o.number)
	if err != nil || pr.State != codehost.PullOpen {
		return pr, "", err
	}
	words.base = pr.BaseBranch
	switch {
	case pr.Head != o.t.MergeReady.Commit:
		return pr, ticket.WaitAnotherHead, nil
	case pr.BaseBranch != run.BaseBranch:
		return pr, ticket.WaitAnotherBase, nil
	case pr.Draft:
		return pr, ticket.WaitDraft, nil
	}
	rule, err := o.host.host.CheckRule(ctx, o.repo, run.BaseBranch)
	switch {
	case err != nil:
		return pr, "", err
	case rule.State == codehost.RuleNotHeld:
		return pr, ticket.WaitNoRule, nil
	case rule.State != codehost.RuleHeld:
		return pr, ticket.WaitRuleNotKnown, nil
	}
	if words.main, err = o.host.merger.BranchHead(ctx, o.repo, run.BaseBranch); err != nil {
		return pr, "", err
	}
	if words.main != o.rec.BaseCommit {
		return pr, ticket.WaitMainMoved, nil
	}
	return pr, ticket.MayMerge, nil
}

// titleOf is pr's title as an ask keeps it and a merge has it.
func (s *server) titleOf(pr codehost.PullState) string {
	const cut = "..."
	title := []rune(strings.Join(strings.Fields(s.o.Secrets.RedactPrintable(pr.Title)), " "))
	if len(title) > ticket.MaxAskTitle {
		return string(title[:ticket.MaxAskTitle-len(cut)]) + cut
	}
	return string(title)
}

// squashOf is what saasy asks the host to make of o, by the merge that its
// ticket holds. Its message is the trailers alone, in the last paragraph where
// git reads them, so words of the title are never taken for one.
func squashOf(o openPull, title string) codehost.Squash {
	builder := o.rec.Builder
	return codehost.Squash{
		Head:    o.t.Merge.Head,
		Title:   strings.TrimSpace(fmt.Sprintf("%s (#%d)", title, o.number)),
		Message: fmt.Sprintf("%s: %s\n%s: %s <%s>", vcs.TicketTrailer, o.t.ID, coAuthorTrailer, run.AuthorName(builder), run.AuthorEmail(builder)),
	}
}

// writeMerge writes what is about to be asked for, before the ask, so that a
// daemon that stops in between still knows what the merge is checked against.
// It leaves o's ticket as the records had it under their lock, at origin, and
// nothing is merged where it is not written.
func (s *server) writeMerge(ctx context.Context, o *openPull, ask ticket.MergeAsk, m ticket.Merge, approval codehost.Review) bool {
	said := fmt.Sprintf("saasy is about to ask the host to squash `%s` onto `%s` at `%s`: `%s` approved it in review `%s` at `%s`", m.Head, run.BaseBranch, m.Base, m.Login, m.Approval, timeOrUnknown(approval.SubmittedAt))
	try := ticket.MergeTry{Word: *o.t.MergeReady, Ask: ask, Merge: m, Clone: s.o.Paths.ArchitectRecords(s.o.Project), Said: s.o.Secrets.Redact(said)}
	write := s.mergeWrite
	if write == nil {
		write = (*ticket.Service).WriteMerge
	}
	return s.pollWrite(ctx, o.watch, "what saasy was about to merge was not written at origin, so nothing is merged; the next ask looks again", o.attrs, func(ctx context.Context) error {
		t, err := write(s.svc.As(config.ActorSaasy, o.rec.RunID), ctx, o.t.ID, try)
		if err == nil {
			o.t = t
		}
		return err
	})
}

// mergeNow looks at main once more, asks for the merge, and then for the pull
// request whatever the answer was: a lost answer may have merged, and a
// refusal may be of a pull request that a person merged meanwhile. Only a rate
// limit ends the asks.
func (s *server) mergeNow(ctx context.Context, o openPull, pr codehost.PullState, words waitWords) {
	ask := o.t.AskOfWord()
	var err error
	if words.main, err = o.host.merger.BranchHead(ctx, o.repo, run.BaseBranch); err != nil {
		s.lookFailed(o, err)
		return
	}
	if words.main != o.t.Merge.Base {
		s.waitMerge(ctx, o, ask, ticket.WaitMainMoved, words)
		return
	}
	title := ask.Title
	if title == "" {
		title = s.titleOf(pr)
	}
	squash := squashOf(o, title)
	err = o.host.merger.Merge(ctx, o.repo, o.number, squash)
	kind, status := onMerge.of(err)
	switch {
	case err == nil:
		delete(s.polls.said, mergeAskOf+o.t.ID)
		s.log.Info("the host took saasy's merge of a pull request that the charter's approver approved", append(o.attrs, "head", squash.Head, "main", words.main)...)
	case kind == onMerge.silent:
		s.logOfWord(o, "the host gave no answer that saasy could read to the merge of an approved pull request, so whether it was made is not known; the pull request is looked at again", err.Error())
	default:
		s.logOfWord(o, "the host did not take the merge of an approved pull request; it is asked for again at the next ask of it", err.Error())
	}
	if err != nil && kind == onMerge.limited {
		s.pollFailed(err, o.repo.Host, o.rec.PRURL, "", o.tick, o.attrs)
	} else if pr, lookErr := o.host.host.PullRequest(ctx, o.repo, o.number); lookErr != nil {
		s.pollFailed(lookErr, o.repo.Host, o.rec.PRURL, "the pull request could not be read after saasy asked for its merge; it is asked again in five minutes", o.tick, o.attrs)
	} else if pr.State != codehost.PullOpen {
		s.settled(ctx, o, pr)
		return
	}
	if err != nil {
		words.status = status
		s.sayWait(ctx, o, ask, kind, words)
	}
}

// waitMerge says on the ticket a reason that lasts, and forgets what the log
// said of one that did not.
func (s *server) waitMerge(ctx context.Context, o openPull, ask ticket.MergeAsk, wait ticket.MergeWait, words waitWords) {
	delete(s.polls.said, mergeAskOf+o.t.ID)
	s.sayWait(ctx, o, ask, wait, words)
}

// waitsNoMore takes the last reason off a word that waits for nothing but an
// approval, with no comment, so that the ticket says it if it comes again.
func (s *server) waitsNoMore(ctx context.Context, o openPull, ask ticket.MergeAsk) {
	delete(s.polls.said, mergeAskOf+o.t.ID)
	if ask.Waits != "" {
		ask.Waits = ""
		s.writeOfWord(ctx, o, ask, "")
	}
}

// lookFailed says in the log alone that a fact the merge is held to was not
// read, which the next ask may end.
func (s *server) lookFailed(o openPull, err error) {
	s.logOfWord(o, "what a merge is held to could not be read from the host, so nothing is merged; it is asked again at the next ask of the pull request", err.Error())
	if kind, _ := onMerge.of(err); kind == onMerge.limited {
		s.pollFailed(err, o.repo.Host, o.rec.PRURL, "", o.tick, o.attrs)
	}
}

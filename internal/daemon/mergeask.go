package daemon

// This file asks the person whose approval counts for their review of a pull
// request, once the Architect has said that it is ready to merge, and holds
// the words of every reason that such a pull request waits for, before the ask
// and before the merge.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// mergeAskOf leads the subject that the log says what it says of a word under.
const mergeAskOf = "ready to merge of ticket "

// onAnswer is what a step of the poll did with an open pull request's answer
// before the ask for the approver's review and before the merge, which
// answerClear alone lets through.
type onAnswer string

const (
	answerClear     onAnswer = "nothing came of it"
	answerYoung     onAnswer = "a review on it is under a minute old, and is judged at the next ask"
	answerLate      onAnswer = "a review on it came after those that were judged, and is judged at the next ask"
	answerUnjudged  onAnswer = "the reviews on it were not judged"
	answerUnwritten onAnswer = "what the reviews on it say was not written"
	answerMoved     onAnswer = "a review on it moved the ticket"
	answerPosted    onAnswer = "a request for changes was posted on it"
	answerUnknown   onAnswer = "whether a request for changes was posted on it is not known"
)

// openPull is a ticket's own pull request as the poll's steps after its
// reviews go by it. came is what those before did with the answer.
type openPull struct {
	watch
	repo   codehost.Repo
	number int
	host   keptHost
	tick   *pollTick
	came   onAnswer
	attrs  []any
}

// postsNow says whether wait is for a request for changes that the post has
// just dealt with on this answer. What it did is written, or found, at the next
// ask, so such a wait does not last.
func (o openPull) postsNow(wait ticket.MergeWait) bool {
	return wait == ticket.WaitRequestNotPosted && (o.came == answerPosted || o.came == answerUnknown)
}

// errUntimed is an ask that the host took without saying when. An approval is
// held to that time by the host's clock, and this machine's is no stand-in.
var errUntimed = errors.New("the host's answer gives no time that reads, so an approval could not be told from one given before the ask")

// askApprover goes by the ticket as it is now and not as o has it, because
// the steps before it on the same answer may have written it, and by pr as the
// poll read the pull request. It marks nothing before it asks: a second ask
// for one person's review does no harm, so an ask whose answer or whose write
// was lost is made again. A reason that lasts is said on the ticket whatever
// became of the answer, and one that the next ask ends by itself in the log
// alone.
func (s *server) askApprover(ctx context.Context, o openPull, pr codehost.PullState) {
	if len(s.polls.mergeHolds) != 0 {
		return
	}
	paused, ok := s.readWord(&o)
	if !ok {
		return
	}
	ask, queue := o.t.AskOfWord(), o.tick.charter.MergeQueue
	o.attrs = append(o.attrs, "word", ask.ID)
	wait := s.mergeWait(o.watch, ask, pr.Head, o.repo.Host, queue, paused)
	switch {
	case wait == ticket.AskedAlready:
		s.mergeApproved(ctx, o, ask)
		return
	case wait != ticket.MayAsk && !o.postsNow(wait):
		delete(s.polls.said, mergeAskOf+o.t.ID)
		s.sayWait(ctx, o, ask, wait, waitWords{})
		return
	case o.came != answerClear:
		s.logOfWord(o, "nobody is asked on this answer for their review of a pull request that is said to be ready to merge; the next ask of it looks again", string(o.came))
		return
	}
	o.attrs = append(o.attrs, "approver", queue.Approver)
	at, err := o.host.host.RequestReview(ctx, o.repo, o.number, queue.Approver)
	if err == nil && at.IsZero() {
		err = errUntimed
	}
	if err != nil {
		s.logOfWord(o, "the charter's approver could not be asked for their review of a pull request that is said to be ready to merge; they are asked again at the next ask of it", err.Error())
		wait, status := onAsk.of(err)
		if wait == onAsk.limited {
			s.pollFailed(err, o.repo.Host, o.rec.PRURL, "", o.tick, o.attrs)
		}
		s.sayWait(ctx, o, ask, wait, waitWords{status: status})
		return
	}
	delete(s.polls.said, mergeAskOf+o.t.ID)
	ask.Login, ask.AskedAt, ask.Title, ask.Waits = queue.Approver, at.UTC(), s.titleOf(pr), ""
	said := fmt.Sprintf("`%s` is asked for their review of the pull request at `%s`. Once they have approved it, saasy merges it at the daemon's next ask of it, or the ticket says why it waits; a person may merge it by hand at any time", ask.Login, ask.Commit)
	if s.writeOfWord(ctx, o, ask, said) {
		s.log.Info("the charter's approver is asked for their review of a pull request that is said to be ready to merge", o.attrs...)
	}
}

// readWord reads o's ticket again and says whether the project is paused. ok
// is false where either does not read, which is said, and where the ticket
// holds no word or is not at in_review, where nothing is asked or said.
func (s *server) readWord(o *openPull) (paused, ok bool) {
	t, err := s.svc.Store.ReadTicket(o.t.ID)
	var pause *ticket.ProjectPause
	if err == nil {
		pause, err = s.svc.Store.ReadPause()
	}
	if err != nil {
		s.pollSay(mergeAskOf+o.t.ID, "the ticket or the project's pause could not be read, so nobody is asked for their review of the ticket's pull request and nothing is merged", err.Error(), o.attrs...)
		return false, false
	}
	o.t = t
	return pause != nil, t.MergeReady != nil && t.Status == ticket.StatusInReview
}

// mergeWait looks first at whether the word still stands, since one that was
// asked by goes stale too. AskedAlready comes back before anything else that
// could keep a merge is looked at (mergeApproved does).
func (s *server) mergeWait(w watch, ask ticket.MergeAsk, head, host string, queue charter.MergeQueue, paused bool) ticket.MergeWait {
	if wait := staleWait(w, head); wait != "" {
		return wait
	}
	if ask.Login != "" && (queue.Approver == "" || queue.IsApprover(ask.Login)) {
		return ticket.AskedAlready
	}
	if wait := s.heldWait(w, paused); wait != "" {
		return wait
	}
	switch {
	case queue.Approver == "":
		return ticket.WaitNoApprover
	case s.polls.adapters[host].entry.Identity != config.IdentityApp:
		return ticket.WaitTokenMode
	}
	return ticket.MayAsk
}

// staleWait is how w's word is past the work it was said of, "" where it
// stands.
func staleWait(w watch, head string) ticket.MergeWait {
	word := w.t.MergeReady
	switch {
	case word.Round != w.t.Round():
		return ticket.WaitAnotherRound
	case word.Commit != w.rec.VerifiedCommit:
		return ticket.WaitAnotherCommit
	case word.Commit != head:
		return ticket.WaitAnotherHead
	// A request takes the word away, but the two may cross where a person filed
	// the request on this machine and the Architect said the word in a clone
	// that did not hold it yet.
	case w.t.UnseenRequest() != "":
		return ticket.WaitAnotherRequest
	}
	return ""
}

// heldWait is what on this machine keeps a word that stands from the ask and
// from the merge alike, "" for nothing.
func (s *server) heldWait(w watch, paused bool) ticket.MergeWait {
	switch {
	case paused:
		return ticket.WaitProjectPaused
	case s.builderPaused(w.t.To):
		return ticket.WaitBuilderPaused
	case !w.rec.GatePassed():
		return ticket.WaitGateNotPassed
	// The command refuses such a word, so this is one whose request a hand, or
	// another copy of the records, left unposted since.
	case w.t.UnpostedRequest(w.t.MergeReady.Commit) != "":
		return ticket.WaitRequestNotPosted
	}
	return ""
}

// hostWaits are the kinds of what the host did not take: a refusal, one for
// its rate limit, and no answer.
type hostWaits struct{ refused, limited, silent ticket.MergeWait }

var (
	onAsk   = hostWaits{ticket.WaitHostRefused, ticket.WaitHostRateLimit, ticket.WaitHostNoAnswer}
	onMerge = hostWaits{ticket.WaitMergeRefused, ticket.WaitMergeRateLimit, ticket.WaitMergeNoAnswer}
)

// of is the kind of err, and the host's status where it answered.
func (k hostWaits) of(err error) (ticket.MergeWait, int) {
	var throttled *codehost.ThrottledError
	var refused *codehost.AnswerError
	switch {
	case errors.As(err, &throttled):
		return k.limited, throttled.Status
	case errors.As(err, &refused):
		return k.refused, refused.Status
	}
	return k.silent, 0
}

// waitWords is what the words of a wait name beside the pull request. merging
// says that the word was asked by, so that what waits is the merge. base and
// main are where the host has the pull request's base and main, and approval
// is the approver's last review.
type waitWords struct {
	merging    bool
	status     int
	base, main string
	approval   codehost.Review
}

// of are the words of every kind of wait as the ticket says them. They hold
// no time and no error's text, which the log has.
func (v waitWords) of(wait ticket.MergeWait, o openPull) string {
	t, rec, word, approver := o.t, o.rec, o.t.MergeReady, o.tick.charter.MergeQueue.Approver
	stale := func(format string, args ...any) string {
		return "is stale, and nobody is asked and nothing is merged by it: " + fmt.Sprintf(format, args...)
	}
	again := fmt.Sprintf(". Once the work as it is now has been read, `saasy ticket ready-to-merge %s` says it again", t.ID)
	waits := func(format string, args ...any) string {
		kept := "nobody is asked for their review"
		if v.merging {
			kept = "nothing is merged"
		}
		return "waits, and " + kept + ": " + fmt.Sprintf(format, args...)
	}
	failed := func(format string, args ...any) string {
		return fmt.Sprintf("waits: `%s` could not be asked for their review, and is asked again at the daemon's next ask of the pull request. ", approver) + fmt.Sprintf(format, args...)
	}
	refused := func(limit string) string {
		return fmt.Sprintf("waits: the host did not take the merge, and is asked for it again at the daemon's next ask of the pull request. The host answered %d%s. The pull request shows why: %s", v.status, limit, rec.PRURL)
	}
	switch wait {
	case ticket.MayAsk, ticket.AskedAlready, ticket.MayMerge:
		return ""
	case ticket.WaitAnotherRound:
		return stale("it was said in round %d, and the ticket is at round %d", word.Round, t.Round()) + again
	case ticket.WaitAnotherCommit:
		return stale("it was said of commit %s, and the ticket's latest run verified %s", shortID(word.Commit), orUnknown(shortID(rec.VerifiedCommit))) + again
	case ticket.WaitAnotherHead:
		return stale("it was said of commit %s, and the pull request's head on the host is another, which is not the commit that the gate of the ticket's latest run passed. Said again, it names the same commit: a person merges the pull request by hand, or the branch goes back to %s", shortID(word.Commit), shortID(word.Commit))
	case ticket.WaitAnotherRequest:
		return stale("the request for changes %s is of the same round and the same commit, and the word does not name it, so whoever said the word may not have seen it", t.UnseenRequest()) + again
	case ticket.WaitProjectPaused:
		return waits("the project is paused")
	case ticket.WaitBuilderPaused:
		return waits("its Builder %s is paused on this machine", t.To)
	case ticket.WaitGateNotPassed:
		return waits("the gate of the ticket's latest run did not pass commit %s", shortID(word.Commit))
	case ticket.WaitRequestNotPosted:
		return waits("the request for changes %s is of the same commit, and the ticket names no review that posted it", t.UnpostedRequest(word.Commit))
	case ticket.WaitNoApprover:
		return waits("the charter has no [merge_queue], whose approver is the person whose approval counts")
	case ticket.WaitTokenMode:
		return waits("saasy works on %s with a person's own token now, and asks for an approver's review, and merges by it, only where the host's identity is %q in the machine's config", o.repo.Host, config.IdentityApp)
	case ticket.WaitHostRefused:
		if v.status == http.StatusUnprocessableEntity {
			return failed("The host answered %d, and a login that is no collaborator on the repository is one cause of that", v.status)
		}
		return failed("The host answered %d", v.status)
	case ticket.WaitHostRateLimit:
		return failed("The host answered %d for its rate limit", v.status)
	case ticket.WaitHostNoAnswer:
		return failed("The host gave no answer that saasy could read, as the daemon's log says")
	case ticket.WaitEarlyApproval:
		return waits("`%s` gave their approval, review `%s`, before they were asked by this word, by the host's clock, and saasy merges by one given after the ask alone. They approve once more, or a person merges the pull request by hand", approver, v.approval.ID)
	case ticket.WaitOtherApproval:
		return waits("`%s`'s approval, review `%s`, is of commit %s, and the word is of %s. They approve that one, or a person merges the pull request by hand", approver, v.approval.ID, orUnknown(shortID(v.approval.Commit)), shortID(word.Commit))
	case ticket.WaitAnotherBase:
		return waits("the pull request is into %s on the host, and saasy merges into %s alone", orUnknown(run.Printable(v.base)), run.BaseBranch)
	case ticket.WaitDraft:
		return waits("the pull request is a draft on the host")
	case ticket.WaitNoRule:
		return waits("the host shows saasy's App no rule on %s of %s that asks for an approval, so what would stop the App from merging what nobody approved is not known. A ruleset with the pull request rule and one required approval is such a rule", run.BaseBranch, o.repo)
	case ticket.WaitRuleNotKnown:
		return waits("the host did not say which rules %s of %s holds, so whether one asks for an approval is not known", run.BaseBranch, o.repo)
	case ticket.WaitMainMoved:
		return waits("%s stands at %s, and the gate of the ticket's latest run judged the work against %s. saasy cannot bring a pull request up to date yet, so a person merges this one by hand", run.BaseBranch, shortID(v.main), orUnknown(shortID(rec.BaseCommit)))
	case ticket.WaitNotTaken:
		return waits("the daemon could not take what the Architect's session wrote into the records, as its log says, and a request for changes may be among it")
	case ticket.WaitMergeRefused:
		return refused("")
	case ticket.WaitMergeRateLimit:
		return refused(" for its rate limit")
	case ticket.WaitMergeNoAnswer:
		return "waits: the host gave no answer to the merge that saasy could read, as the daemon's log says, so whether it was made is not known. The daemon looks at the pull request again at its next ask of it, and asks for the merge again only where it is still open: " + rec.PRURL
	}
	return string(wait)
}

// sayWait says on the ticket why o's word waits where the ticket did not say a
// reason of that kind last.
func (s *server) sayWait(ctx context.Context, o openPull, ask ticket.MergeAsk, wait ticket.MergeWait, words waitWords) {
	if ask.Waits == wait {
		return
	}
	ask.Waits = wait
	if s.writeOfWord(ctx, o, ask, words.of(wait, o)) {
		s.log.Info("a pull request that is said to be ready to merge waits; the ticket says why", append(o.attrs, "waits", string(wait))...)
	}
}

// logOfWord says msg of o's word in the daemon's log alone, once until msg or
// why changes, and again of another word. What is said or done of the word in
// between forgets it.
func (s *server) logOfWord(o openPull, msg, why string) {
	subject, said := mergeAskOf+o.t.ID, o.t.MergeReady.ID+" "+msg+" "+why
	if s.polls.said[subject] == said {
		return
	}
	s.polls.said[subject] = said
	s.log.Warn(msg, append(o.attrs, "why", why)...)
}

func (s *server) writeOfWord(ctx context.Context, o openPull, ask ticket.MergeAsk, said string) bool {
	return s.pollWrite(ctx, o.watch, "what became of the word that the ticket's pull request is ready to merge was not written; it is tried again at the next ask", o.attrs, func(ctx context.Context) error {
		_, err := s.svc.As(config.ActorSaasy, o.rec.RunID).WriteMergeAsk(ctx, o.t.ID, *o.t.MergeReady, o.t.MergeAsk, ask, s.o.Secrets.Redact(said))
		return err
	})
}

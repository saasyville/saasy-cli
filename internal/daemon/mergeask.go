package daemon

// This file asks the person whose approval counts for their review of a pull
// request, once the Architect has said that it is ready to merge.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// mergeAskOf leads the subject that the log says an ask not made under.
const mergeAskOf = "ready to merge of ticket "

// onAnswer is what a step of the poll did with an open pull request's answer
// before the ask for the approver's review, which answerClear alone lets
// through.
type onAnswer string

const (
	answerClear     onAnswer = "nothing came of it"
	answerYoung     onAnswer = "a review on it is under a minute old, and is judged at the next ask"
	answerUnjudged  onAnswer = "the reviews on it were not judged"
	answerUnwritten onAnswer = "what the reviews on it say was not written"
	answerMoved     onAnswer = "a review on it moved the ticket"
	answerPosted    onAnswer = "a request for changes was posted on it"
)

// askApprover goes by the ticket as it is now and not as w has it, because
// the steps before it on the same answer may have written it. It marks
// nothing before it asks: a second ask for one person's review does no harm,
// so an ask whose answer or whose write was lost is made again.
func (s *server) askApprover(ctx context.Context, w watch, pr codehost.PullState, repo codehost.Repo, number int, host codehost.Host, tick *pollTick, came onAnswer, attrs []any) {
	t, err := s.svc.Store.ReadTicket(w.t.ID)
	var pause *ticket.ProjectPause
	if err == nil {
		pause, err = s.svc.Store.ReadPause()
	}
	if err != nil {
		s.pollSay(mergeAskOf+w.t.ID, "the ticket or the project's pause could not be read, so nobody is asked for their review of the ticket's pull request", err.Error(), attrs...)
		return
	}
	if t.MergeReady == nil || t.Status != ticket.StatusInReview {
		return
	}
	w.t = t
	ask, queue := t.AskOfWord(), tick.charter.MergeQueue
	attrs = append(attrs, "word", ask.ID)
	wait := s.mergeWait(w, ask, pr.Head, repo.Host, queue, pause != nil)
	switch {
	case wait == ticket.AskedAlready:
		// A word that was stale and stands again waits no more, so that the
		// ticket says it if it goes stale once more.
		if ask.Waits != "" {
			ask.Waits = ""
			s.writeOfWord(ctx, w, ask, "", attrs)
		}
		return
	case came != answerClear:
		s.pollSay(mergeAskOf+t.ID, "nobody is asked on this answer for their review of a pull request that is said to be ready to merge; the next ask of it looks again", string(came), attrs...)
		return
	case wait != ticket.MayAsk:
		s.sayWait(ctx, w, ask, wait, waitWords{host: repo.Host}, attrs)
		return
	}
	attrs = append(attrs, "approver", queue.Approver)
	if err := host.RequestReview(ctx, repo, number, queue.Approver); err != nil {
		s.pollSay(mergeAskOf+t.ID, "the charter's approver could not be asked for their review of a pull request that is said to be ready to merge; they are asked again at the next ask of it", err.Error(), attrs...)
		wait, status := waitOnHost(err)
		if wait == ticket.WaitHostRateLimit {
			s.pollFailed(err, repo.Host, w.rec.PRURL, "", tick, attrs)
		}
		s.sayWait(ctx, w, ask, wait, waitWords{host: repo.Host, approver: queue.Approver, status: status}, attrs)
		return
	}
	delete(s.polls.said, mergeAskOf+t.ID)
	ask.Login, ask.AskedAt, ask.Waits = queue.Approver, s.now().UTC(), ""
	if s.writeOfWord(ctx, w, ask, fmt.Sprintf("`%s` is asked for their review of the pull request at `%s`, and merges it by hand", ask.Login, ask.Commit), attrs) {
		s.log.Info("the charter's approver is asked for their review of a pull request that is said to be ready to merge", attrs...)
	}
}

// mergeWait looks first at whether the word still stands, since one that was
// asked by goes stale too, and of one that stands nothing more is said.
func (s *server) mergeWait(w watch, ask ticket.MergeAsk, head, host string, queue charter.MergeQueue, paused bool) ticket.MergeWait {
	t, word := w.t, w.t.MergeReady
	switch {
	case word.Round != t.Round():
		return ticket.WaitAnotherRound
	case word.Commit != w.rec.VerifiedCommit:
		return ticket.WaitAnotherCommit
	case word.Commit != head:
		return ticket.WaitAnotherHead
	case ask.Login != "" && (queue.Approver == "" || queue.IsApprover(ask.Login)):
		return ticket.AskedAlready
	case paused:
		return ticket.WaitProjectPaused
	case s.builderPaused(t.To):
		return ticket.WaitBuilderPaused
	case !w.rec.GatePassed():
		return ticket.WaitGateNotPassed
	// The command refuses such a word and a request takes one away, but the two
	// may meet where a person filed the request on this machine and the
	// Architect said the word in a clone that did not hold it yet.
	case t.UnpostedRequest(word.Commit) != "":
		return ticket.WaitRequestNotPosted
	case queue.Approver == "":
		return ticket.WaitNoApprover
	case s.polls.adapters[host].entry.Identity != config.IdentityApp:
		return ticket.WaitTokenMode
	}
	return ticket.MayAsk
}

// waitOnHost is the kind of an ask that failed, and the host's status where
// it answered.
func waitOnHost(err error) (ticket.MergeWait, int) {
	var throttled *codehost.ThrottledError
	var refused *codehost.AnswerError
	switch {
	case errors.As(err, &throttled):
		return ticket.WaitHostRateLimit, throttled.Status
	case errors.As(err, &refused):
		return ticket.WaitHostRefused, refused.Status
	}
	return ticket.WaitHostNoAnswer, 0
}

// waitWords is what the words of a wait name beside the ticket and its run.
type waitWords struct {
	host, approver string
	status         int
}

// of are the words of every kind of wait as the ticket says them. They hold
// no time and no error's text, which the log has.
func (v waitWords) of(wait ticket.MergeWait, w watch) string {
	t, word := w.t, w.t.MergeReady
	stale := func(format string, args ...any) string {
		return "is stale, and nobody is asked by it: " + fmt.Sprintf(format, args...)
	}
	again := fmt.Sprintf(". Once the work as it is now has been read, `saasy ticket ready-to-merge %s` says it again", t.ID)
	waits := func(format string, args ...any) string {
		return "waits, and nobody is asked for their review: " + fmt.Sprintf(format, args...)
	}
	failed := func(format string, args ...any) string {
		return fmt.Sprintf("waits: `%s` could not be asked for their review, and is asked again at the daemon's next ask of the pull request. ", v.approver) + fmt.Sprintf(format, args...)
	}
	switch wait {
	case ticket.MayAsk, ticket.AskedAlready:
		return ""
	case ticket.WaitAnotherRound:
		return stale("it was said in round %d, and the ticket is at round %d", word.Round, t.Round()) + again
	case ticket.WaitAnotherCommit:
		return stale("it was said of commit %s, and the ticket's latest run verified %s", shortID(word.Commit), orUnknown(shortID(w.rec.VerifiedCommit))) + again
	case ticket.WaitAnotherHead:
		return stale("it was said of commit %s, and the pull request's head on the host is another, which no gate passed. Said again, it names the same commit: a person merges the pull request by hand, or the branch goes back to %s", shortID(word.Commit), shortID(word.Commit))
	case ticket.WaitProjectPaused:
		return waits("the project is paused")
	case ticket.WaitBuilderPaused:
		return waits("its Builder %s is paused on this machine", t.To)
	case ticket.WaitGateNotPassed:
		return waits("the gate of the ticket's latest run did not pass commit %s", shortID(word.Commit))
	case ticket.WaitRequestNotPosted:
		return waits("the request for changes %s is of the same commit, and the ticket names no review that posted it", t.UnpostedRequest(word.Commit))
	case ticket.WaitNoApprover:
		return waits("the charter has no [merge_queue], whose approver is the person to ask")
	case ticket.WaitTokenMode:
		return waits("saasy works on %s with a person's own token now, and asks for an approver's review only where the host's identity is %q in the machine's config", v.host, config.IdentityApp)
	case ticket.WaitHostRefused:
		if v.status == http.StatusUnprocessableEntity {
			return failed("The host answered %d, and a login that is no collaborator on the repository is one cause of that", v.status)
		}
		return failed("The host answered %d", v.status)
	case ticket.WaitHostRateLimit:
		return failed("The host answered %d for its rate limit", v.status)
	case ticket.WaitHostNoAnswer:
		return failed("The host gave no answer that saasy could read, as the daemon's log says")
	}
	return string(wait)
}

// sayWait says why w's word waits where the ticket did not say a reason of
// that kind last.
func (s *server) sayWait(ctx context.Context, w watch, ask ticket.MergeAsk, wait ticket.MergeWait, words waitWords, attrs []any) {
	if ask.Waits == wait {
		return
	}
	ask.Waits = wait
	if s.writeOfWord(ctx, w, ask, words.of(wait, w), attrs) {
		s.log.Info("nobody is asked by the word that a pull request is ready to merge; the ticket says why", append(attrs, "waits", string(wait))...)
	}
}

func (s *server) writeOfWord(ctx context.Context, w watch, ask ticket.MergeAsk, said string, attrs []any) bool {
	return s.pollWrite(ctx, w, "what became of the word that the ticket's pull request is ready to merge was not written; it is tried again at the next ask", attrs, func(ctx context.Context) error {
		_, err := s.svc.As(config.ActorSaasy, w.rec.RunID).WriteMergeAsk(ctx, w.t.ID, *w.t.MergeReady, w.t.MergeAsk, ask, s.o.Secrets.Redact(said))
		return err
	})
}

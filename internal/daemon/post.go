package daemon

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The post of the Architect's request for changes. Where the poll has asked
// the host for a ticket's open pull request, its head the ticket's own, and
// the ticket holds a request the daemon has not posted (ticket.ReviewRequest),
// the daemon posts it as saasy's reviewer App, once, where every condition
// of whyWaits holds on that answer, and else says on the ticket, once until
// its reason changes, what the request waits for. It writes review_post's
// posting_at before anything is sent and the review's ID after; where it
// finds posting_at with no review, a post a crash or a lost answer cut short,
// it looks among the pull request's reviews read whole before anything is
// sent again, and where they cannot be read whole leaves the request to a
// person, so that no request is ever posted twice. The poll judges the
// reviews it read on the same answer first, so that no request is posted on
// a ticket a review has just moved on, and reaches the post on no answer
// whose reviews it could not read, that are for a person, or that lost the
// mark; on a ticket blocked waiting for the Chief's approval it reads no
// review and comes here all the same, where only a look for a post that
// began reads any. The poll runs before the tick's pause check, so the post
// asks the project's pause and the Builder's itself. The App's review then
// starts the round as a person's would (judgeReviews).

// requestOf leads the subject what is said of a ticket's request in the
// daemon's log is said under.
const requestOf = "request of ticket "

// postRequest posts w's request for changes on pull request number of repo,
// whose answer is pr, or says why it waits, as the lines above say: the
// ticket read again from its file, as the judgement of the reviews may have
// moved it, and each write made only while it stands as read
// (ticket.Service.RequestPost). It returns answerPosted where a review that
// posts the request is on the pull request, written down or not; answerUnknown
// where the ticket did not read, its mark was not written, or the post was not
// answered, so that the request may be on the pull request or come there at
// the next ask; and else answerClear.
func (s *server) postRequest(ctx context.Context, w watch, pr codehost.PullState, repo codehost.Repo, number int, tick *pollTick, attrs []any) (came onAnswer) {
	came = answerClear
	t, err := s.svc.Store.ReadTicket(w.t.ID)
	if err != nil {
		s.pollSay(requestOf+w.t.ID, "the ticket could not be read, so whether it holds a request for changes to post is not known, and nobody is asked for their review and nothing is merged on this answer", err.Error(), attrs...)
		return answerUnknown
	}
	if tick.charter == nil {
		return
	}
	w.t = t
	req, was := t.ReviewRequest, t.ReviewPost
	taken := req != nil && was != nil && was.Request == req.ID
	if req == nil || taken && !was.Posting() {
		return
	}
	attrs = append(attrs, "request", req.ID)
	app, reviewer := tick.charter.Reviewer, s.polls.adapters[repo.Host].reviewer
	// What a wait writes: the review_post as it was read, or none where a
	// post that began is found never to have gone out.
	stays := was
	if taken {
		switch {
		case reviewer == nil:
			s.requestSays(ctx, w, req.ID, was, was, waits(fmt.Sprintf("its post began at %s and may have gone out, and host %s names no reviewer App whose key the daemon holds, to look for it among the pull request's reviews", was.PostingAt.UTC().Format(time.RFC3339), repo.Host)), attrs)
			return
		case app.Login == "":
			s.requestSays(ctx, w, req.ID, was, was, waits("its post began and may have gone out, and the charter names no [reviewer] to know its review by"), attrs)
			return
		}
		whole, err := reviewer.ReviewsWhole(ctx, repo, number)
		switch {
		case err != nil:
			s.leaveRequest(ctx, w, req.ID, was, "the pull request's reviews could not be read to find whether it went out: "+err.Error(), attrs)
			return
		case !whole.Whole:
			s.leaveRequest(ctx, w, req.ID, was, "the host could not list the pull request's reviews whole to find whether it went out", attrs)
			return
		}
		for _, r := range whole.Reviews {
			if ticket.PostedByApp(r.Author, r.AuthorID, r.Body, app, req.ID) {
				s.posted(ctx, w, req, was, strconv.FormatInt(r.ID, 10), r.Author, attrs)
				return answerPosted
			}
		}
		stays = nil
	}
	why, bot := s.whyWaits(ctx, w, pr, repo, req, app, reviewer, attrs)
	if why != "" {
		s.requestSays(ctx, w, req.ID, was, stays, why, attrs)
		return
	}
	posting := &ticket.ReviewPost{Request: req.ID, PostingAt: s.now().UTC()}
	if w.t = s.requestWrite(ctx, w, req.ID, was, posting, "", attrs); w.t == nil {
		return answerUnknown
	}
	id, err := reviewer.RequestChanges(ctx, repo, number, req.Commit, ticket.RequestBody(req.ID, req.Text))
	if err != nil {
		s.pollSay(requestOf+w.t.ID, "the request for changes was sent and no review of it was read back, or it was not sent; the pull request's reviews are read for it at the next ask, and it is never posted twice", err.Error(), attrs...)
		return answerUnknown
	}
	s.posted(ctx, w, req, posting, strconv.FormatInt(id, 10), bot.Login, attrs)
	return answerPosted
}

// waits is the comment of a request that waits for why.
func waits(why string) string { return "waits, and the daemon posts nothing: " + why }

// shownBy says where the person a request of ticket id is left to reads its
// text, its round, and its commit.
func shownBy(id string) string {
	return "; its text, its round, and its commit are shown whole by `saasy ticket get " + id + "`"
}

// whyWaits is why w's request req may not be posted now, judged on pr, the
// host's answer, by the charter's [reviewer], app, and the reviewer App's
// adapter kept with the host's, nil where the App is unused, as the
// comment's words after the request's ID; "" where it may, with the bot it
// is posted as. Each condition is asked in turn, the host last: the ticket
// at in_review, neither the project nor its Builder paused, its round 1 or 2
// and the request's, the request's commit the latest record's verified
// commit and the pull request's head, the charter naming [reviewer] and
// setting unseen_requests, the body held to CheckRequest and clear of the
// daemon's secrets (run.Secrets.ScanRequest), and a reviewer App whose bot is
// the charter's, on a private repository, whose installation holds no
// contents write. An installation that holds it is said in the daemon's log
// too, with the mend.
func (s *server) whyWaits(ctx context.Context, w watch, pr codehost.PullState, repo codehost.Repo, req *ticket.ReviewRequest, app charter.Reviewer, reviewer codehost.Reviewer, attrs []any) (why string, bot codehost.BotUser) {
	t, rec := w.t, w.rec
	if t.Status != ticket.StatusInReview {
		return waits(fmt.Sprintf("the ticket is at %s, and a request is posted while it waits at in_review alone", t.Status)), bot
	}
	if pause, err := s.svc.Store.ReadPause(); err != nil || pause != nil {
		return waits("the project is paused, and nothing is posted while it is"), bot
	}
	if s.builderPaused(t.To) {
		return waits(fmt.Sprintf("its Builder %s is paused on this machine, and nothing is posted for it while it is", t.To)), bot
	}
	switch round := t.Round(); {
	case round > 2:
		return waits(fmt.Sprintf("the ticket is at round %d, and a request is posted in rounds 1 and 2 alone: from round 3 it is the Chief's to post", round) + shownBy(t.ID)), bot
	case req.Round != round:
		return waits(fmt.Sprintf("it was filed in round %d, and the ticket is at round %d: a request is posted in its own round alone, so one filed in this round takes its place", req.Round, round)), bot
	}
	switch {
	case req.Commit != rec.VerifiedCommit:
		return waits(fmt.Sprintf("it was written on commit %s, and the ticket's latest run verified %s: a request is posted on the commit it was written on alone", shortID(req.Commit), shortID(rec.VerifiedCommit))), bot
	case req.Commit != pr.Head:
		return waits(fmt.Sprintf("it was written on commit %s, and the host answers the pull request's head as %s: a request is posted while the commit it was written on is the head alone", shortID(req.Commit), orUnknown(shortID(pr.Head)))), bot
	}
	switch {
	case app.Login == "" || app.UserID <= 0:
		return waits("the charter names no [reviewer], the login and user_id of saasy's reviewer App that a request is posted as, so a person posts it" + shownBy(t.ID)), bot
	case !app.UnseenRequests:
		return waits("the charter's [reviewer] does not set unseen_requests = true, the opt-in by which the daemon posts a request with no person's look, so a person posts it" + shownBy(t.ID)), bot
	}
	if err := ticket.CheckRequest(req.ID, req.Text); err != nil {
		return waits(err.Error()), bot
	}
	if found := s.o.Secrets.ScanRequest(ticket.RequestBody(req.ID, req.Text)); found != "" {
		return waits("saasy's secret scan refuses it, and a request is never posted holding a secret the daemon holds or a credential by its form: " + found), bot
	}
	if reviewer == nil {
		return waits(fmt.Sprintf("host %s names no reviewer App whose key the daemon holds, as the daemon's log says", repo.Host)), bot
	}
	bot, err := reviewer.Bot(ctx)
	switch {
	case err != nil:
		return waits("the reviewer App's bot could not be read: " + err.Error()), bot
	case !app.Is(bot.Login, bot.ID):
		return waits(fmt.Sprintf("the reviewer App's bot is %s, user ID %d, and the charter's [reviewer] names %s, user ID %d: a request is posted as the bot the charter names alone", bot.Login, bot.ID, app.Login, app.UserID)), bot
	}
	private, err := reviewer.Private(ctx, repo)
	switch {
	case err != nil:
		return waits("whether the repository is private could not be read: " + err.Error()), bot
	case !private:
		return waits(fmt.Sprintf("%s is public, and a request is posted with no person's look on a private repository alone, so a person posts it", repo) + shownBy(t.ID)), bot
	}
	if err := reviewer.InstallationAllows(ctx, repo); err != nil {
		var contents *codehost.ContentsWriteError
		if errors.As(err, &contents) {
			s.pollSay(requestOf+t.ID, "a request for changes is not posted: saasy's reviewer App holds contents write on the repository, and its approval could count toward a merge", contents.Reason, attrs...)
			return "is not posted, and the post is skipped: " + contents.Reason, bot
		}
		return waits("the reviewer App's installation on the repository could not be judged: " + err.Error()), bot
	}
	return "", bot
}

// posted writes w's request req posted as review, by login, from was, its
// review_post as read, with the comment naming the request, the review, the
// login, the commit, and the time, and says so in the daemon's log.
func (s *server) posted(ctx context.Context, w watch, req *ticket.ReviewRequest, was *ticket.ReviewPost, review, login string, attrs []any) {
	post := *was
	post.Review, post.PostedAt = review, s.now().UTC()
	comment := fmt.Sprintf("request `%s` posted as review `%s` by `%s` on `%s` at `%s`, with no person's look, under the charter's `unseen_requests`", req.ID, review, login, req.Commit, post.PostedAt.Format(time.RFC3339))
	if s.requestWrite(ctx, w, req.ID, was, &post, comment, attrs) != nil {
		delete(s.polls.said, requestOf+w.t.ID)
		s.log.Info("the Architect's request for changes is posted as saasy's reviewer App, with no person's look, under the charter's unseen_requests", append(attrs, "review", review)...)
	}
}

// leaveRequest leaves w's request, whose post began and may have gone out,
// to a person, for why, from was, its review_post as read: left written,
// nothing sent, and the comment and the daemon's log saying so.
func (s *server) leaveRequest(ctx context.Context, w watch, req string, was *ticket.ReviewPost, why string, attrs []any) {
	left := *was
	left.Left = s.o.Secrets.Redact(why)
	comment := fmt.Sprintf("request `%s` is left to a person to post: %s; the daemon never posts a request twice, so a person who finds no review of it on the pull request posts it (`saasy review %s --request-changes <file>`)%s", req, why, w.t.ID, shownBy(w.t.ID))
	if s.requestWrite(ctx, w, req, was, &left, comment, attrs) != nil {
		s.log.Warn("a request for changes whose post may have gone out is left to a person to post, and is never posted twice", append(attrs, "why", why)...)
	}
}

// requestSays writes w's review_post from was to post, with the comment
// "request `<req>` " and said, once until said changes (ticket.Service.
// RequestPost), and says in the daemon's log that it was written.
func (s *server) requestSays(ctx context.Context, w watch, req string, was, post *ticket.ReviewPost, said string, attrs []any) {
	if t := s.requestWrite(ctx, w, req, was, post, "request `"+req+"` "+said, attrs); t != nil && t.Version != w.t.Version {
		s.log.Info("a request for changes is not posted; the ticket says why", append(attrs, "why", said)...)
	}
}

// requestWrite makes one of the post's writes (ticket.Service.RequestPost)
// as saasy with the run, within the poll's bound (pollWrite), the comment
// redacted, and returns the ticket as it left it; nil where it was not made.
func (s *server) requestWrite(ctx context.Context, w watch, req string, was, post *ticket.ReviewPost, comment string, attrs []any) *ticket.Ticket {
	var t *ticket.Ticket
	s.pollWrite(ctx, w, "what the post of the ticket's request for changes found was not written; it is tried again at the next ask", attrs, func(ctx context.Context) (err error) {
		t, err = s.svc.As(config.ActorSaasy, w.rec.RunID).RequestPost(ctx, w.t.ID, w.t.Status, req, was, post, s.o.Secrets.Redact(comment))
		return err
	})
	return t
}

package ticket

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
)

// The Architect's request for changes: filed on a task's pull request by
// `saasy ticket request-changes`, in the Architect's clone like every command
// of its session, and posted by the daemon as saasy's reviewer App, once,
// where the charter allows (internal/daemon/post.go), which writes its
// review_post before and after it sends.

// MaxRequestBody bounds the body the daemon posts for a request, in
// characters: the bound of a review's text a round gives its Builder (run's
// reviewMax), so that the Builder reads every request whole and none is cut.
const MaxRequestBody = 20000

// RequestLead is the first line of every request's body.
const RequestLead = "A request for changes from this project's Architect, filed through saasy and posted with no person's look under the project's charter."

// NewRequestID returns a fresh request's ID: rq- and 16 lowercase hex digits
// of 64 random bits.
func NewRequestID() (string, error) { return randomID("rq-") }

func randomID(lead string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("making an ID for %s: %w", lead, err)
	}
	return lead + hex.EncodeToString(b[:]), nil
}

// RequestLine is the last line of the body posted for request id, by which
// the review that posted it is known.
func RequestLine(id string) string { return "saasy-request: " + id }

// RequestBody is what the daemon posts for request id with text: the lead
// line, a blank line, text inside a fenced code block whose fence is a run of
// backticks longer than any in text and at least three, so that no line of
// text closes it and the host fetches no image and acts on no mention in it,
// a blank line, and the request's line (RequestLine).
func RequestBody(id, text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return RequestLead + "\n\n" + fence + "\n" + text + "\n" + fence + "\n\n" + RequestLine(id)
}

// CheckRequest holds a request's text to what is posted: not blank, UTF-8,
// with no control character but a line break or a tab, and its body as
// RequestBody makes it for id at most MaxRequestBody characters, so that a
// request is refused and never cut. Each refusal says where, never the text.
func CheckRequest(id, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("the request's text is blank: it says what the Builder is to change")
	}
	if !utf8.ValidString(text) {
		return errors.New("the request's text is not UTF-8: it is text, posted on the pull request as it is written")
	}
	at := 0
	for _, r := range text {
		at++
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return fmt.Errorf("the request's text holds the control character %U at character %d: it is text of lines and tabs alone", r, at)
		}
	}
	if n := utf8.RuneCountInString(RequestBody(id, text)); n > MaxRequestBody {
		return fmt.Errorf("the request's body, its text with the lines saasy posts around it, is %d characters, and it is at most %d, the most of a review a Builder's round is given whole: a request is refused, never cut, so it is shortened", n, MaxRequestBody)
	}
	return nil
}

// PostedByApp reports whether a review by author, whose user ID is authorID
// and whose text is body, is the post of request by saasy's reviewer App:
// its author the bot the charter's [reviewer] names (charter.Reviewer.Is),
// and its body's last line the request's (RequestLine), which no line of the
// request's own text can be, since the code block holds those.
func PostedByApp(author string, authorID int64, body string, app charter.Reviewer, request string) bool {
	if !app.Is(author, authorID) || request == "" {
		return false
	}
	body = strings.TrimRight(body, " \t\r\n")
	return strings.TrimSpace(body[strings.LastIndex(body, "\n")+1:]) == RequestLine(request)
}

// AppsReview reports whether a review by author, of user ID authorID, whose
// text is body, is the reviewer App's post of the request the task's
// review_post names (PostedByApp): such a review counts as of confirmed
// standing, whatever its Builder's reviewers name, since the host confirms no
// App's access and the charter and the request the daemon recorded vouch for
// it.
func (t *Ticket) AppsReview(author string, authorID int64, body string, app charter.Reviewer) bool {
	return t.ReviewPost != nil && PostedByApp(author, authorID, body, app, t.ReviewPost.Request)
}

// FileRequest files the Architect's request for changes, text, on task ref,
// as `saasy ticket request-changes` does: a new ID, the text, the latest
// record's verified commit, and the ticket's round, in place of any earlier
// request, in one commit. It is refused, writing nothing, but on a task at
// in_review whose latest record names a pull request and a verified commit;
// for a text CheckRequest refuses; and while the request the ticket holds is
// posting (ReviewPost.Posting), which the daemon posts once or leaves to a
// person. The same write takes away the word that the pull request is ready
// to merge. Its name is not the reviewer App's RequestChanges, the one sender
// of a review, so that a reading of the code tells the two apart.
func (s *Service) FileRequest(ctx context.Context, ref, text string) (*Ticket, error) {
	return s.Update(ctx, ref, "request for changes", func(t *Ticket) error {
		if t.Type != TypeTask || t.Status != StatusInReview {
			return fmt.Errorf("ticket %s is a %s at %s; a request for changes is filed on a task at in_review, whose pull request waits for its review", t.ID, t.Type, t.Status)
		}
		rec := s.Store.LatestRun(t.ID)
		if rec == nil || rec.PRURL == "" || rec.VerifiedCommit == "" {
			return fmt.Errorf("ticket %s's latest run names no pull request and verified commit, so there is no pull request a request for changes is posted on", t.ID)
		}
		if r, p := t.ReviewRequest, t.ReviewPost; r != nil && p.Posting() && p.Request == r.ID {
			return fmt.Errorf("ticket %s's request %s is posting, and no request takes its place until the daemon has posted it or left it to a person, which `saasy ticket get %s` shows of its post", t.ID, r.ID, t.ID)
		}
		id, err := NewRequestID()
		if err != nil {
			return err
		}
		if err := CheckRequest(id, text); err != nil {
			return err
		}
		t.ReviewRequest = &ReviewRequest{ID: id, Text: text, Commit: rec.VerifiedCommit, Round: t.Round()}
		t.MergeReady = nil
		return nil
	})
}

// errSaid stops a write of RequestPost's that would add nothing.
var errSaid = errors.New("said already")

// RequestPost is the daemon's write of task id's review_post for its request
// request: from was, the review_post the poll read, to post, with comment
// where it is not empty, as the run whose pull request the poll asked (As).
// It is made only while the ticket is a task at from whose latest run is the
// service's (movedOn), whose request is still request, and whose review_post
// is still was; else a MovedOnError, nothing written. A write that changes no
// review_post and whose comment is the last saasy wrote of the request
// writes nothing, and returns the ticket as it stands, so that what a request
// waits for is said once until it changes, across the daemon's restarts too.
func (s *Service) RequestPost(ctx context.Context, id, from, request string, was, post *ReviewPost, comment string) (*Ticket, error) {
	t, err := s.Update(ctx, id, "request "+request+" of the pull request of run "+s.Run, func(t *Ticket) error {
		if err := movedOn(t, from, s.Run); err != nil {
			return err
		}
		switch {
		case t.ReviewRequest == nil || t.ReviewRequest.ID != request:
			return &MovedOnError{ID: t.ID, Why: "its request for changes is no longer " + request}
		case !samePost(t.ReviewPost, was):
			return &MovedOnError{ID: t.ID, Why: "its review_post is no longer what the poll read"}
		case samePost(was, post) && (comment == "" || lastSaid(t, request) == comment):
			return errSaid
		}
		t.ReviewPost = post
		if comment != "" {
			t.Comments = append(t.Comments, s.newComment(comment))
		}
		return nil
	})
	if errors.Is(err, errSaid) {
		return s.Store.ReadTicket(id)
	}
	return t, err
}

// samePost reports whether two review_posts say the same, their times as
// instants.
func samePost(a, b *ReviewPost) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Request == b.Request && a.PostingAt.Equal(b.PostingAt) && a.Review == b.Review && a.PostedAt.Equal(b.PostedAt) && a.Left == b.Left
}

// lastSaid is the last comment saasy wrote on t of request, "" for none.
func lastSaid(t *Ticket, request string) string {
	for i := len(t.Comments) - 1; i >= 0; i-- {
		if c := t.Comments[i]; c.Author == config.ActorSaasy && strings.HasPrefix(c.Text, "request `"+request+"`") {
			return c.Text
		}
	}
	return ""
}

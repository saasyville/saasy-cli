package ticket

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// requestRun is the run whose pull request a request test's ticket waits on.
const requestRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6a01"

// requestCommit is the commit that run verified.
var requestCommit = strings.Repeat("c", 40)

// inReviewWithPull is a task of svc at in_review at round rounds whose latest
// run, run, has a record naming a pull request and its verified commit, as a
// run leaves it; rec changes that record before it is written.
func inReviewWithPull(t *testing.T, svc *Service, run string, rounds int, rec func(*RunRecord)) *Ticket {
	t.Helper()
	tk := mustCreate(t, svc, Ticket{Title: "in review", Status: StatusInReview, Rounds: rounds})
	r := &RunRecord{RunID: run, SchemaVersion: SchemaVersion, Project: svc.Project, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(), Machine: "m1",
		BuilderPart: BuilderPart{Builder: "b", Gate: []GateResult{}, VerifiedCommit: requestCommit, PRURL: "https://github.com/o/api/pull/7"}}
	if rec != nil {
		rec(r)
	}
	if err := svc.Store.WriteRun(r); err != nil {
		t.Fatal(err)
	}
	return tk
}

// `request-changes` writes the ticket's review_request: a new ID, the text,
// the latest record's verified commit, and the ticket's round, each request
// in place of the one before. It refuses, writing nothing, a ticket that is
// no task at in_review, one whose latest record names no pull request or no
// verified commit, a text that is blank, not UTF-8, or holds a control
// character but a line break or a tab, a text whose posted body is 20,001
// characters, and a new request while the ticket's request is posting; once
// that one is posted or left, a new request is taken.
func TestARequestForChangesIsFiledOnATaskInReview(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	ctx := t.Context()
	tk := inReviewWithPull(t, svc, requestRun, 2, nil)
	got, err := svc.FileRequest(ctx, tk.ID, "Rename it.\n\tAnd keep\ttabs.")
	if err != nil {
		t.Fatal(err)
	}
	first := got.ReviewRequest
	if first == nil || !regexp.MustCompile(`^rq-[0-9a-f]{16}$`).MatchString(first.ID) || first.Text != "Rename it.\n\tAnd keep\ttabs." || first.Commit != requestCommit || first.Round != 2 || got.Version != tk.Version+1 {
		t.Fatalf("the request filed: %+v at version %d", first, got.Version)
	}
	again, err := svc.FileRequest(ctx, tk.ID, "Rename it again.")
	if err != nil || again.ReviewRequest.ID == first.ID || again.ReviewRequest.Text != "Rename it again." {
		t.Fatalf("a second request: %+v, %v", again.ReviewRequest, err)
	}

	overhead := utf8.RuneCountInString(RequestBody(first.ID, ""))
	note := mustCreate(t, svc, Ticket{Title: "a note", Type: TypeNote, To: "chief"})
	ready := mustCreate(t, svc, Ticket{Title: "ready"})
	noPull := inReviewWithPull(t, svc, approvalRun(901), 1, func(r *RunRecord) { r.PRURL = "" })
	unverified := inReviewWithPull(t, svc, approvalRun(902), 1, func(r *RunRecord) { r.VerifiedCommit = "" })
	noRun := mustCreate(t, svc, Ticket{Title: "in review, no run", Status: StatusInReview})
	for _, c := range []struct {
		name, id, text, want string
	}{
		{"a note", note.ID, "Rename it.", "a request for changes is filed on a task at in_review"},
		{"a ready task", ready.ID, "Rename it.", "is a task at ready; a request for changes is filed on a task at in_review"},
		{"no pull request", noPull.ID, "Rename it.", "latest run names no pull request and verified commit"},
		{"no verified commit", unverified.ID, "Rename it.", "latest run names no pull request and verified commit"},
		{"no run", noRun.ID, "Rename it.", "latest run names no pull request and verified commit"},
		{"a blank text", tk.ID, " \n\t ", "the request's text is blank"},
		{"a text not UTF-8", tk.ID, "Rename \xff it.", "the request's text is not UTF-8"},
		{"a carriage return", tk.ID, "Rename it.\r\n", "the control character U+000D at character 11"},
		{"an escape", tk.ID, "\x1b[31mRename it.", "the control character U+001B at character 1"},
		{"a body of 20,001 characters", tk.ID, strings.Repeat("é", MaxRequestBody-overhead+1), "the request's body, its text with the lines saasy posts around it, is 20001 characters, and it is at most 20000, the most of a review a Builder's round is given whole: a request is refused, never cut, so it is shortened"},
	} {
		before, err := svc.Store.ReadTicket(c.id)
		if err != nil {
			t.Fatal(err)
		}
		_, err = svc.FileRequest(ctx, c.id, c.text)
		var refused *RefusedError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want a refusal holding %q", c.name, err, c.want)
		}
		if after, _ := svc.Store.ReadTicket(c.id); after.Version != before.Version {
			t.Errorf("%s: the refusal wrote the ticket", c.name)
		}
	}
	if got, err := svc.FileRequest(ctx, tk.ID, strings.Repeat("é", MaxRequestBody-overhead)); err != nil || utf8.RuneCountInString(RequestBody(got.ReviewRequest.ID, got.ReviewRequest.Text)) != MaxRequestBody {
		t.Errorf("a body of 20,000 characters: %v", err)
	}

	// The daemon's post of the request, as its poll writes it, as the run.
	own := svc.As(config.ActorSaasy, requestRun)
	if _, err := own.Comment(ctx, tk.ID, "Run opened its pull request."); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	for _, end := range []struct {
		name string
		post func(p ReviewPost) ReviewPost
	}{
		{"posted", func(p ReviewPost) ReviewPost { p.Review, p.PostedAt = "5551", at; return p }},
		{"left", func(p ReviewPost) ReviewPost { p.Left = "the host could not list the reviews whole"; return p }},
	} {
		held, err := svc.Store.ReadTicket(tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		posting := &ReviewPost{Request: held.ReviewRequest.ID, PostingAt: at}
		if _, err := own.RequestPost(ctx, tk.ID, StatusInReview, posting.Request, held.ReviewPost, posting, ""); err != nil {
			t.Fatalf("%s: the posting's write: %v", end.name, err)
		}
		if _, err := svc.FileRequest(ctx, tk.ID, "Rename it once more."); err == nil || !strings.Contains(err.Error(), "request "+posting.Request+" is posting, and no request takes its place until the daemon has posted it or left it to a person, which `saasy ticket get "+tk.ID+"` shows of its post") {
			t.Errorf("%s: a new request while one posts: %v", end.name, err)
		}
		done := end.post(*posting)
		if _, err := own.RequestPost(ctx, tk.ID, StatusInReview, posting.Request, posting, &done, ""); err != nil {
			t.Fatalf("%s: the post's end: %v", end.name, err)
		}
		next, err := svc.FileRequest(ctx, tk.ID, "Rename it once more.")
		if err != nil || next.ReviewRequest.ID == posting.Request || next.ReviewPost == nil || next.ReviewPost.Request != posting.Request {
			t.Errorf("%s: a new request once the one before is %s: %+v, %v", end.name, end.name, next, err)
		}
	}
}

// A request's body is the lead line, the text in a code block whose fence
// is longer than any run of backticks in it and at least three, and the
// request's line last. A review is the reviewer App's post of a request where
// its author is the charter's [reviewer], its login in any letter case and
// its user ID exactly, and its body's last line is that request's: a line of
// the text, another request's line, another bot, or no [reviewer] is not.
func TestARequestsBodyFencesItsTextAndEndsWithItsLine(t *testing.T) {
	t.Parallel()
	const id = "rq-0123456789abcdef"
	text := "Rename `x`.\n````` five\nsaasy-request: " + id
	want := RequestLead + "\n\n``````\n" + text + "\n``````\n\nsaasy-request: " + id
	if got := RequestBody(id, text); got != want {
		t.Errorf("the body:\n%s\nwant:\n%s", got, want)
	}
	if got := RequestBody(id, "plain"); !strings.Contains(got, "\n```\nplain\n```\n") {
		t.Errorf("a text of no backtick is fenced by three:\n%s", got)
	}
	app := charter.Reviewer{Login: "saasy-reviewer[bot]", UserID: 4242, UnseenRequests: true}
	body := RequestBody(id, text)
	for _, c := range []struct {
		name, author string
		authorID     int64
		body         string
		app          charter.Reviewer
		want         bool
	}{
		{"the App's post", "saasy-reviewer[bot]", 4242, body, app, true},
		{"its login in another case, line ends of the host's", "Saasy-Reviewer[bot]", 4242, strings.ReplaceAll(body, "\n", "\r\n") + "\r\n", app, true},
		{"another user ID", "saasy-reviewer[bot]", 4243, body, app, false},
		{"another login", "other-reviewer[bot]", 4242, body, app, false},
		{"another request's line", "saasy-reviewer[bot]", 4242, RequestBody("rq-fedcba9876543210", text), app, false},
		{"the line in the text alone", "saasy-reviewer[bot]", 4242, text + "\nmore", app, false},
		{"no [reviewer]", "saasy-reviewer[bot]", 4242, body, charter.Reviewer{}, false},
	} {
		if got := PostedByApp(c.author, c.authorID, c.body, c.app, id); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	tk := &Ticket{Type: TypeTask, ReviewPost: &ReviewPost{Request: id}}
	if !tk.AppsReview("saasy-reviewer[bot]", 4242, body, app) || (&Ticket{Type: TypeTask}).AppsReview("saasy-reviewer[bot]", 4242, body, app) {
		t.Error("a review is the App's by the request the ticket's review_post names, and by none where it names none")
	}
}

// The help of `request-changes` says where a wait is said, on the ticket or
// in the daemon's log alone, and where the request and its post are shown.
func TestRequestChangesHelpSaysWhereAWaitIsSaid(t *testing.T) {
	project := ""
	long := strings.Join(strings.Fields(newRequestChangesCmd(&cli.Output{}, &project).Long), " ")
	for _, want := range []string{
		"else it says on the ticket why the request waits, at its poll's ask of the pull request",
		"What keeps the poll from reaching the post is said in the daemon's log alone: the take refusing the session's clone",
		"saasy ticket get <id> shows the request and its post",
	} {
		if !strings.Contains(long, want) {
			t.Errorf("the help does not say %q:\n%s", want, long)
		}
	}
}

// `saasy ticket get` shows a task's request for changes, its ID, its round,
// its commit, and its text whole, each line written out, and the state of
// its post: not begun, posting since its time, posted as its review at its
// time, or left with why; a post of an earlier request is named by it.
func TestTicketGetShowsTheRequestAndItsPost(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	const id, earlier = "rq-0123456789abcdef", "rq-00000000000000a1"
	request := &ReviewRequest{ID: id, Text: "Rename it.\n\tKeep the tab.\n\x1b[31mRed\r and " + string(rune(0x202e)) + "back.", Commit: requestCommit, Round: 2}
	posting := &ReviewPost{Request: id, PostingAt: at}
	for _, c := range []struct {
		name string
		post *ReviewPost
		want string
	}{
		{"filed", nil, "post      not begun\n"},
		{"posting", posting, "post      posting since 2026-12-13T09:00:00Z\n"},
		{"posted", &ReviewPost{Request: id, PostingAt: at, Review: "5551", PostedAt: at.Add(time.Second)}, "post      posted as review 5551 at 2026-12-13T09:00:01Z\n"},
		{"left", &ReviewPost{Request: id, PostingAt: at, Left: "the host could not list the reviews whole"}, "post      left to a person to post: the host could not list the reviews whole\n"},
		{"an earlier request's post", &ReviewPost{Request: earlier, PostingAt: at, Review: "5551", PostedAt: at}, "post      not begun; the last, of request " + earlier + ", posted as review 5551 at 2026-12-13T09:00:00Z\n"},
	} {
		var shown strings.Builder
		printTicket(&shown, cli.Palette{}, &Ticket{ID: "ex-0123abc", Type: TypeTask, Status: StatusInReview, ReviewRequest: request, ReviewPost: c.post}, nil, nil)
		got := shown.String()
		head := "\n  request for changes\n  request   " + id + "\n  round     2\n  commit    " + requestCommit + "\n  "
		text := "  text\n    Rename it.\n    \\u{0009}Keep the tab.\n    \\u{001b}[31mRed\\u{000d} and \\u{202e}back.\n"
		if !strings.Contains(got, head+c.want+text) || strings.ContainsAny(got, "\x1b\r"+string(rune(0x202e))) {
			t.Errorf("%s: shown\n%s\nwant\n%s", c.name, got, head+c.want+text)
		}
	}
	var shown strings.Builder
	printTicket(&shown, cli.Palette{}, &Ticket{ID: "ex-0123abc", Type: TypeTask, Status: StatusInReview, ReviewPost: posting}, nil, nil)
	if want := "\n  request for changes\n  post      of request " + id + ", posting since 2026-12-13T09:00:00Z\n"; !strings.Contains(shown.String(), want) {
		t.Errorf("a post with no request: shown\n%s\nwant\n%s", shown.String(), want)
	}
}

// review_request and review_post are a task's, each held to its form: a
// valid one is read back as it was written; the schema refuses an ID, a
// commit, or a round not of its form; and Validate refuses those too and
// what the schema does not hold, a note's, a blank text, a zero posting_at, a
// review with no posted_at, and a review and left together. A file is read
// through both (ValidateTicketJSON), the schema first.
func TestTheRequestAndItsPostAreATasksAndHeldToTheirForm(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	request := &ReviewRequest{ID: "rq-0123456789abcdef", Text: "Rename it.", Commit: requestCommit, Round: 1}
	posted := &ReviewPost{Request: request.ID, PostingAt: at, Review: "5551", PostedAt: at.Add(time.Second)}
	base := func(fn func(*Ticket)) *Ticket {
		tk := &Ticket{ID: "ex-1234567", SchemaVersion: SchemaVersion, Project: "p", To: "b", Type: TypeTask, Status: StatusInReview, Priority: PriorityNormal, Title: "t", Version: 1, Author: "tester", Machine: "m1", CreatedAt: at, UpdatedAt: at, ReviewRequest: request, ReviewPost: posted}
		fn(tk)
		tk.Normalize()
		return tk
	}
	raw, err := Encode(base(func(*Ticket) {}))
	if err != nil {
		t.Fatal(err)
	}
	back, err := ValidateTicketJSON(raw)
	if err != nil || *back.ReviewRequest != *request || !samePost(back.ReviewPost, posted) {
		t.Fatalf("read back: %+v %+v, %v", back.ReviewRequest, back.ReviewPost, err)
	}
	for _, c := range []struct {
		name   string
		fn     func(*Ticket)
		schema bool
	}{
		{"a note's", func(x *Ticket) { x.Type, x.Status, x.To = TypeNote, StatusOpen, "chief" }, false},
		{"an ID of another form", func(x *Ticket) {
			x.ReviewRequest = &ReviewRequest{ID: "rq-0123", Text: "t", Commit: requestCommit, Round: 1}
		}, true},
		{"a blank text", func(x *Ticket) {
			x.ReviewRequest = &ReviewRequest{ID: request.ID, Text: " ", Commit: requestCommit, Round: 1}
		}, false},
		{"no commit", func(x *Ticket) { x.ReviewRequest = &ReviewRequest{ID: request.ID, Text: "t", Commit: "main", Round: 1} }, true},
		{"round 0", func(x *Ticket) { x.ReviewRequest = &ReviewRequest{ID: request.ID, Text: "t", Commit: requestCommit} }, true},
		{"no posting_at", func(x *Ticket) { x.ReviewPost = &ReviewPost{Request: request.ID} }, false},
		{"a review with no posted_at", func(x *Ticket) { x.ReviewPost = &ReviewPost{Request: request.ID, PostingAt: at, Review: "5551"} }, false},
		{"a review and left", func(x *Ticket) {
			x.ReviewPost = &ReviewPost{Request: request.ID, PostingAt: at, Review: "5551", PostedAt: at, Left: "why"}
		}, false},
	} {
		tk := base(c.fn)
		if err := tk.Validate(); err == nil {
			t.Errorf("%s: valid", c.name)
		}
		raw, err := Encode(tk)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ValidateTicketJSON(raw)
		if bySchema := err != nil && strings.HasPrefix(err.Error(), "schema: "); err == nil || bySchema != c.schema {
			t.Errorf("%s: the file is read with %v; want it refused, by the schema %v", c.name, err, c.schema)
		}
	}
}

package codehost

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// The reads of a pull request bring the host's text into the process: a
// reviewer's login, a path, a review. Each is carried as data and held to a
// bound: an answer to MaxAnswer, a list to its pages, a login to loginRe. No
// error of these reads repeats anything GitHub said: it names the pull
// request and the status.

// The most pages of a hundred read of a pull request's reviews and of its
// inline comments: two hundred reviews and two thousand comments.
const (
	perPage         = 100
	maxReviewPages  = 2
	maxCommentPages = 20
)

// reviewAge is how old a review is, by the host's clock, before Reviews
// returns it: two reviews submitted in one second are both in the list by
// then, so neither is left behind a mark on the other.
const reviewAge = time.Minute

// markRe is a review's ID as a mark holds it.
var markRe = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)

// verdicts are GitHub's review states that a verdict is read from; any other
// state, DISMISSED and PENDING among them, is VerdictOther.
var verdicts = map[string]string{"CHANGES_REQUESTED": VerdictChangesRequested, "APPROVED": VerdictApproved, "COMMENTED": VerdictCommented}

// standingPermissions are the permissions that let a reviewer send a Builder
// back.
var standingPermissions = []string{"write", "maintain", "admin"}

// PullRequest reads pull request number of repo, GET /repos/{o}/{r}/pulls/{n}:
// merged when GitHub says merged, whatever its state says, closed when it says
// closed and not merged. Who closed it without merging is on its issue, which
// wants Issues read: asked in token mode alone, never of the App, which is not
// registered with it. Its head is head.sha, which must read as a commit,
// head.ref, the branch, which must not be empty and is carried as GitHub gave
// it, and head.repo, the branch's repository, its full_name carried as GitHub
// gave it and its id: none when head.repo is null, as GitHub answers it once
// that repository is deleted, and an answer whose head.repo names none, or has
// no id, refused. The pull request's own repository is base.repo.id, which an
// answer must give, as it gives head.ref; the branch it is into is base.ref,
// carried as GitHub gave it, "" where it gave none.
func (g *GitHub) PullRequest(ctx context.Context, repo Repo, number int) (PullState, error) {
	path, what, cred, err := g.pull(ctx, repo, number, "reading")
	if err != nil {
		return PullState{}, err
	}
	res, err := g.request(ctx, "GET", path, nil, jsonAccept, cred.Token, nil)
	if err != nil {
		return PullState{}, fmt.Errorf("%s: %w", what, err)
	}
	if res.Status != http.StatusOK || res.Cut {
		return PullState{}, g.unanswered(what, res)
	}
	var pr struct {
		Number int    `json:"number"`
		State  string `json:"state"`
		Title  string `json:"title"`
		Draft  bool   `json:"draft"`
		Merged bool   `json:"merged"`
		Head   struct {
			SHA  string `json:"sha"`
			Ref  string `json:"ref"`
			Repo *struct {
				ID       int64  `json:"id"`
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"head"`
		Base struct {
			Ref  string `json:"ref"`
			Repo *struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"base"`
		MergeCommit string     `json:"merge_commit_sha"`
		MergedAt    *time.Time `json:"merged_at"`
		MergedBy    *account   `json:"merged_by"`
	}
	if err := json.Unmarshal(res.Body, &pr); err != nil || pr.Number != number || !shaRe.MatchString(pr.Head.SHA) {
		return PullState{}, fmt.Errorf("%s: GitHub answered 200 with no pull request saasy can read", what)
	}
	if pr.Head.Ref == "" {
		return PullState{}, fmt.Errorf("%s: GitHub answered 200 with a pull request whose head names no branch", what)
	}
	if pr.Base.Repo == nil || pr.Base.Repo.ID <= 0 {
		return PullState{}, fmt.Errorf("%s: GitHub answered 200 with a pull request whose base names no repository", what)
	}
	out := PullState{Number: number, Title: pr.Title, Draft: pr.Draft, Head: pr.Head.SHA, HeadBranch: pr.Head.Ref, BaseBranch: pr.Base.Ref, BaseRepoID: pr.Base.Repo.ID}
	if pr.Head.Repo != nil {
		if pr.Head.Repo.FullName == "" || pr.Head.Repo.ID <= 0 {
			return PullState{}, fmt.Errorf("%s: GitHub answered 200 with a pull request whose head's repository names none", what)
		}
		out.HeadRepo, out.HeadRepoID = pr.Head.Repo.FullName, pr.Head.Repo.ID
	}
	switch {
	case pr.Merged:
		out.State, out.MergedBy = PullMerged, pr.MergedBy.login()
		if shaRe.MatchString(pr.MergeCommit) {
			out.MergeCommit = pr.MergeCommit
		}
		if pr.MergedAt != nil {
			out.MergedAt = *pr.MergedAt
		}
	case pr.State == "closed":
		out.State = PullClosed
		if g.App == nil {
			out.ClosedBy = g.closedBy(ctx, repo, number, cred.Token)
		}
	case pr.State == "open":
		out.State = PullOpen
	default:
		return PullState{}, fmt.Errorf("%s: GitHub answered 200 with a state saasy does not know", what)
	}
	return out, nil
}

// OpenPullFor is the open pull request of repo whose head is the branch head
// and whose base is base: GET /repos/{o}/{r}/pulls with state=open,
// head=<owner>:<head>, the owner the repository's and the colon always sent,
// since a head with none is reported to list every pull request, and
// base=<base>, one page, under the credential of the moment. Each listed pull
// request is held as PullRequest holds one: its number positive, head.sha a
// commit, head.ref head exactly, head.repo named with an id equal to
// base.repo.id, base.ref base exactly, its state open, and its html_url the
// one shape OpenPR takes, of repo; one that fails the hold is dropped, since
// the list's filters are GitHub's word alone, and a run keeps no pull request
// of another base. One left is the answer, none is Number 0, and more than one
// is an error for a person that names their numbers, as is a list longer than
// the page read (a full page, or one the client cut). Errors name what was
// asked and the status, and repeat nothing GitHub said (unanswered).
func (g *GitHub) OpenPullFor(ctx context.Context, repo Repo, head, base string) (PullState, error) {
	what := fmt.Sprintf("asking for the open pull request of %s into %s on %s", head, base, repo)
	found, more, err := g.listPulls(ctx, repo, head, base, "open", what)
	switch {
	case err != nil:
		return PullState{}, err
	case more:
		return PullState{}, fmt.Errorf("%s: GitHub's list of the head's open pull requests is longer than one read, and a run keeps one: a person settles them", what)
	case len(found) > 1:
		numbers := make([]string, len(found))
		for i, pr := range found {
			numbers[i] = strconv.Itoa(pr.Number)
		}
		return PullState{}, fmt.Errorf("%s: GitHub lists %d open pull requests for the head (%s), and a run keeps one: a person closes the others", what, len(found), strings.Join(numbers, ", "))
	case len(found) == 0:
		return PullState{}, nil
	}
	return found[0], nil
}

// PullsFor is every pull request of repo whose head is the branch head and
// whose base is base, in any state: GitHub's list as OpenPullFor asks it,
// with state=all, each listed pull request held as OpenPullFor holds one but
// for its state, which is open, merged where merged_at names a time, or
// closed. None is an empty list, and a list longer than the page read is an
// error for a person.
func (g *GitHub) PullsFor(ctx context.Context, repo Repo, head, base string) ([]PullState, error) {
	what := fmt.Sprintf("asking for the pull requests of %s into %s on %s, in any state", head, base, repo)
	found, more, err := g.listPulls(ctx, repo, head, base, "all", what)
	switch {
	case err != nil:
		return nil, err
	case more:
		return nil, fmt.Errorf("%s: GitHub's list of the head's pull requests is longer than one read: a person settles them", what)
	}
	return found, nil
}

// listPulls is GitHub's list of repo's pull requests in state, open or all,
// whose head is the branch head and whose base is base (OpenPullFor,
// PullsFor), one page, each held as the two say, and whether the list is
// longer than the page read; what names the ask in its errors.
func (g *GitHub) listPulls(ctx context.Context, repo Repo, head, base, state, what string) ([]PullState, bool, error) {
	if err := g.serves(repo); err != nil {
		return nil, false, err
	}
	if !validRef(head) || !validRef(base) {
		return nil, false, fmt.Errorf("asking for the pull requests of a head on %s: head %q and base %q must be plain branch names", repo, head, base)
	}
	cred, err := g.Credential(ctx, repo)
	if err != nil {
		return nil, false, err
	}
	query := url.Values{"state": {state}, "head": {repo.Owner + ":" + head}, "base": {base}}
	found := []PullState{}
	more, err := g.pages(ctx, "repos/"+repo.String()+"/pulls", query, 1, cred.Token, what, func(res *Response) (int, bool) {
		var page []struct {
			Number   int        `json:"number"`
			URL      string     `json:"html_url"`
			State    string     `json:"state"`
			MergedAt *time.Time `json:"merged_at"`
			Head     struct {
				SHA  string `json:"sha"`
				Ref  string `json:"ref"`
				Repo *struct {
					ID       int64  `json:"id"`
					FullName string `json:"full_name"`
				} `json:"repo"`
			} `json:"head"`
			Base struct {
				Ref  string `json:"ref"`
				Repo *struct {
					ID int64 `json:"id"`
				} `json:"repo"`
			} `json:"base"`
		}
		if json.Unmarshal(res.Body, &page) != nil {
			return 0, false
		}
		for _, pr := range page {
			own := "https://" + GitHubHost + "/" + repo.String() + "/pull/" + strconv.Itoa(pr.Number)
			listed := map[string]string{"open": PullOpen, "closed": PullClosed}[pr.State]
			if pr.Number <= 0 || !strings.EqualFold(pr.URL, own) || listed == "" || (state == "open" && listed != PullOpen) || !shaRe.MatchString(pr.Head.SHA) || pr.Head.Ref != head || pr.Base.Ref != base ||
				pr.Head.Repo == nil || pr.Head.Repo.FullName == "" || pr.Base.Repo == nil || pr.Base.Repo.ID <= 0 || pr.Head.Repo.ID != pr.Base.Repo.ID {
				continue
			}
			if listed == PullClosed && pr.MergedAt != nil {
				listed = PullMerged
			}
			found = append(found, PullState{Number: pr.Number, URL: pr.URL, State: listed, Head: pr.Head.SHA, HeadBranch: pr.Head.Ref, BaseBranch: pr.Base.Ref,
				HeadRepo: pr.Head.Repo.FullName, HeadRepoID: pr.Head.Repo.ID, BaseRepoID: pr.Base.Repo.ID})
		}
		return len(page), true
	})
	if err != nil {
		return nil, false, err
	}
	return found, more, nil
}

// closedBy is who closed pull request number, as its issue's closed_by says,
// or "" when GitHub does not say.
func (g *GitHub) closedBy(ctx context.Context, repo Repo, number int, token runner.Secret) string {
	res, err := g.request(ctx, "GET", "repos/"+repo.String()+"/issues/"+strconv.Itoa(number), nil, jsonAccept, token, nil)
	if err != nil || res.Status != http.StatusOK || res.Cut {
		return ""
	}
	var issue struct {
		ClosedBy *account `json:"closed_by"`
	}
	if json.Unmarshal(res.Body, &issue) != nil {
		return ""
	}
	return issue.ClosedBy.login()
}

// Reviews reads the reviews on pull request number of repo after the mark
// after: GET /repos/{o}/{r}/pulls/{n}/reviews, two pages of a hundred at most.
// after is "" for every review; else the reviews after the mark's own review
// by submission time and ID (afterMark). A review not yet submitted, which
// GitHub lists to its author alone, is dropped as it is read: it is never
// returned, so it is never the mark, and a review submitted before it is not
// left behind it. A review is returned only once it is reviewAge old by the
// host's clock, the earliest Date of the pages read (hostTime); a younger one
// is left for the next call, though the mark is still found among them. A list
// GitHub holds more of than is read, one whose page the client cut (pages), or
// one that does not hold the mark is for a person (ReviewList.ForAPerson), and
// is returned as it was read, with no standing asked and no comment read.
//
// Each distinct author of the reviews returned is asked of GitHub once for
// their standing (standing). The inline comments are read only when a review
// is returned, from the first page, since GitHub's since filters on a
// comment's last update, which a review's submission may not move; twenty
// pages at most. Each is attached to its review by pull_request_review_id
// when its own login is that review's author's, so no other account's words
// ride on a review; the rest are dropped.
func (g *GitHub) Reviews(ctx context.Context, repo Repo, number int, after string) (ReviewList, error) {
	out := ReviewList{Reviews: []Review{}}
	if after != "" && !markRe.MatchString(after) {
		return out, fmt.Errorf("reading the reviews on pull request %d of %s: the mark %q is not a review's ID", number, repo, clip(after))
	}
	path, what, cred, err := g.pull(ctx, repo, number, "reading the reviews on")
	if err != nil {
		return out, err
	}
	all, read, more, err := g.listReviews(ctx, path, cred.Token, what)
	if err != nil {
		return out, err
	}
	reviews, young, found := afterMark(all, after, read.Add(-reviewAge))
	if more || !found {
		return ReviewList{Reviews: reviews, ForAPerson: true, MarkGone: !more && !found, Young: young}, nil
	}
	if len(reviews) == 0 {
		return ReviewList{Reviews: reviews, Young: young}, nil
	}

	asked := map[string]int{}
	for i, r := range reviews {
		if r.Author == "" {
			continue
		}
		if j, ok := asked[r.Author]; ok {
			reviews[i].Standing, reviews[i].Permission = reviews[j].Standing, reviews[j].Permission
			continue
		}
		asked[r.Author] = i
		if reviews[i].Standing, reviews[i].Permission, err = g.standing(ctx, repo, r.Author, cred.Token, what); err != nil {
			return out, err
		}
	}

	byID := map[string]int{}
	for i, r := range reviews {
		byID[r.ID] = i
	}
	more, err = g.pages(ctx, path+"/comments", nil, maxCommentPages, cred.Token, what, func(res *Response) (int, bool) {
		var page []struct {
			Review       *int64   `json:"pull_request_review_id"`
			User         *account `json:"user"`
			Path         string   `json:"path"`
			Line         *int     `json:"line"`
			OriginalLine *int     `json:"original_line"`
			Body         string   `json:"body"`
		}
		if json.Unmarshal(res.Body, &page) != nil {
			return 0, false
		}
		for _, c := range page {
			if c.Review == nil {
				continue
			}
			i, ok := byID[strconv.FormatInt(*c.Review, 10)]
			if !ok || reviews[i].Author == "" || c.User.login() != reviews[i].Author {
				continue
			}
			comment := InlineComment{Path: c.Path, Body: c.Body}
			switch {
			case c.Line != nil:
				comment.Line = *c.Line
			case c.OriginalLine != nil:
				comment.Line = *c.OriginalLine
			}
			reviews[i].Comments = append(reviews[i].Comments, comment)
		}
		return len(page), true
	})
	if err != nil {
		return out, err
	}
	return ReviewList{Reviews: reviews, ForAPerson: more, Young: young}, nil
}

// listReviews is every submitted review that GitHub lists at path, a pull
// request's, two pages of a hundred at most, with the host's clock at the
// earliest page and whether the list is longer than was read.
func (g *GitHub) listReviews(ctx context.Context, path string, token runner.Secret, what string) (all []listed, read time.Time, more bool, err error) {
	more, err = g.pages(ctx, path+"/reviews", nil, maxReviewPages, token, what, func(res *Response) (int, bool) {
		var page []struct {
			ID          int64      `json:"id"`
			User        *account   `json:"user"`
			Body        string     `json:"body"`
			State       string     `json:"state"`
			SubmittedAt *time.Time `json:"submitted_at"`
			Commit      string     `json:"commit_id"`
		}
		if json.Unmarshal(res.Body, &page) != nil {
			return 0, false
		}
		if at := g.hostTime(res.Header); read.IsZero() || at.Before(read) {
			read = at
		}
		for _, r := range page {
			if r.ID <= 0 {
				return 0, false
			}
			if r.SubmittedAt == nil {
				continue
			}
			review := Review{ID: strconv.FormatInt(r.ID, 10), Author: r.User.login(), AuthorID: r.User.id(), Verdict: VerdictOther, Body: r.Body, SubmittedAt: *r.SubmittedAt, Comments: []InlineComment{}}
			if v, ok := verdicts[r.State]; ok {
				review.Verdict = v
			}
			if shaRe.MatchString(r.Commit) {
				review.Commit = r.Commit
			}
			all = append(all, listed{id: r.ID, review: review})
		}
		return len(page), true
	})
	return all, read, more, err
}

// listed is a review as GitHub's list gave it, with its ID as a number.
type listed struct {
	id     int64
	review Review
}

// afterMark is the reviews of all after the mark after, by submission time and
// then ID, that were submitted at ripe or before: a review's ID is fixed when
// it is drafted, and GitHub's list is not said to be in the order reviews were
// submitted, so a review drafted before the mark's and submitted after it can
// stand before it in the list. Every review of all is a submitted one (Reviews
// drops the rest). after "" is every review. young is true when one after the
// mark was submitted later than ripe and is left out. found is false when no
// review of all is the mark's, a review later than ripe included: which come
// after it is not then guessed from the IDs, and none is returned.
func afterMark(all []listed, after string, ripe time.Time) (reviews []Review, young, found bool) {
	order := func(a, b listed) int {
		if c := a.review.SubmittedAt.Compare(b.review.SubmittedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	}
	sorted := slices.SortedStableFunc(slices.Values(all), order)
	reviews = []Review{}
	var mark *listed
	if after != "" {
		i := slices.IndexFunc(sorted, func(l listed) bool { return l.review.ID == after })
		if i < 0 {
			return reviews, false, false
		}
		mark = &sorted[i]
	}
	for _, l := range sorted {
		switch {
		case mark != nil && order(l, *mark) <= 0:
		case l.review.SubmittedAt.After(ripe):
			young = true
		default:
			reviews = append(reviews, l.review)
		}
	}
	return reviews, young, true
}

// hostTime is the host's clock as an answer's Date header gives it, or this
// machine's (clock) when the header is missing or does not read as a time.
func (g *GitHub) hostTime(h http.Header) time.Time {
	if at, ok := dateOf(h); ok {
		return at
	}
	return g.clock()
}

// dateOf is an answer's Date header, and the zero time and false where it is
// missing or does not read as a time.
func dateOf(h http.Header) (time.Time, bool) {
	at, err := http.ParseTime(h.Get("Date"))
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}

// standing is whether login holds write or more on repo, as GET
// /repos/{o}/{r}/collaborators/{login}/permission answers it (Metadata read),
// and the permission as GitHub gave it. A 404 is none, and so is a login
// that is not a user's (userRe: an Enterprise Managed User's is one), which
// is never put in a path. An error says what of the read failed, and names
// neither the login nor what GitHub said: an answer not read is not taken for
// none, since the poll moves its mark past every review it reads.
func (g *GitHub) standing(ctx context.Context, repo Repo, login string, token runner.Secret, what string) (bool, string, error) {
	if !userRe.MatchString(login) {
		return false, "", nil
	}
	what += ": asking a reviewer's standing"
	res, err := g.request(ctx, "GET", "repos/"+repo.String()+"/collaborators/"+login+"/permission", nil, jsonAccept, token, nil)
	var throttled *ThrottledError
	switch {
	case errors.As(err, &throttled):
		return false, "", fmt.Errorf("%s: %w", what, throttled)
	case err != nil && ctx.Err() != nil:
		return false, "", fmt.Errorf("%s: %w", what, ctx.Err())
	case err != nil:
		return false, "", fmt.Errorf("%s: no answer was read", what)
	case res.Status == http.StatusNotFound:
		return false, "", nil
	case res.Status != http.StatusOK || res.Cut:
		return false, "", g.unanswered(what, res)
	}
	var p struct {
		Permission string `json:"permission"`
	}
	if json.Unmarshal(res.Body, &p) != nil {
		return false, "", fmt.Errorf("%s: GitHub answered 200 with no permission saasy can read", what)
	}
	return slices.Contains(standingPermissions, p.Permission), clip(p.Permission), nil
}

// Diff reads pull request number's diff as GitHub renders it, GET
// /repos/{o}/{r}/pulls/{n} with the diff's media type: at most MaxAnswer
// bytes, with Cut said when GitHub's was longer.
func (g *GitHub) Diff(ctx context.Context, repo Repo, number int) (PullDiff, error) {
	path, what, cred, err := g.pull(ctx, repo, number, "reading the diff of")
	if err != nil {
		return PullDiff{}, err
	}
	res, err := g.request(ctx, "GET", path, nil, diffAccept, cred.Token, nil)
	if err != nil {
		return PullDiff{}, fmt.Errorf("%s: %w", what, err)
	}
	if res.Status != http.StatusOK {
		return PullDiff{}, g.unanswered(what, res)
	}
	return PullDiff{Body: res.Body, Cut: res.Cut}, nil
}

// pull checks a read of pull request number of repo before any request: the
// number positive, the repository one the adapter serves. It returns the
// pull request's path, the words its errors start with, and the credential
// of the moment.
func (g *GitHub) pull(ctx context.Context, repo Repo, number int, doing string) (string, string, Credential, error) {
	if err := g.serves(repo); err != nil {
		return "", "", Credential{}, err
	}
	what := fmt.Sprintf("%s pull request %d of %s", doing, number, repo)
	if number <= 0 {
		return "", "", Credential{}, fmt.Errorf("%s: a pull request's number is positive", what)
	}
	cred, err := g.Credential(ctx, repo)
	if err != nil {
		return "", "", Credential{}, err
	}
	return "repos/" + repo.String() + "/pulls/" + strconv.Itoa(number), what, cred, nil
}

// pages reads the list at path perPage to a page, at most most pages, each
// page's answer through read, which says how many items the page held, and
// reports whether the list may hold more than was read: a page past the last
// one read that GitHub's Link header names or that a full page leaves open,
// or a page the client cut at its bound, which ends the read there and is not
// read. A page is asked by its number, never at a URL GitHub gave, and the
// page after a full one is asked whatever the Link header says: a 304 is
// answered with the kept page's headers but its Date (request), and the kept
// Link was written before a hundred-and-first item made a page two. A page
// not answered 200, or that read refuses, fails the list.
func (g *GitHub) pages(ctx context.Context, path string, query url.Values, most int, token runner.Secret, what string, read func(*Response) (int, bool)) (bool, error) {
	for page := 1; page <= most; page++ {
		q := url.Values{"per_page": {strconv.Itoa(perPage)}}
		for k, v := range query {
			q[k] = v
		}
		if page > 1 {
			q.Set("page", strconv.Itoa(page))
		}
		res, err := g.request(ctx, "GET", path, q, jsonAccept, token, nil)
		if err != nil {
			return false, fmt.Errorf("%s: %w", what, err)
		}
		if res.Status == http.StatusOK && res.Cut {
			return true, nil
		}
		if res.Status != http.StatusOK {
			return false, g.unanswered(what, res)
		}
		n, ok := read(res)
		if !ok {
			return false, fmt.Errorf("%s: GitHub answered 200 with a page saasy cannot read", what)
		}
		if n < perPage && !slices.ContainsFunc(res.Header.Values("Link"), func(v string) bool { return strings.Contains(v, `rel="next"`) }) {
			return false, nil
		}
	}
	return true, nil
}

// unanswered says that a call about a pull request was not answered as
// wanted, by its status alone.
func (g *GitHub) unanswered(what string, res *Response) error {
	return g.unansweredOf(what, "the pull request", res)
}

// unansweredOf is unanswered for a call about thing.
func (g *GitHub) unansweredOf(what, thing string, res *Response) error {
	who := "GH_TOKEN"
	if g.App != nil {
		who = "the App's installation"
	}
	said := fmt.Sprintf("GitHub answered %d", res.Status)
	switch {
	case res.Cut:
		said = fmt.Sprintf("GitHub answered %d: %s, so it was not read", res.Status, res.Note())
	case res.Status == http.StatusUnauthorized && g.App != nil:
		said = fmt.Sprintf("GitHub did not accept %s (401): it is dropped, and the next call mints another", g.tokenName())
	case res.Status == http.StatusUnauthorized:
		said = "GitHub did not accept the token (401); GH_TOKEN is wrong, expired, or revoked"
	case res.Status == http.StatusNotFound:
		said = fmt.Sprintf("GitHub answered 404: %s is not there, or %s may not see it", thing, who)
	}
	return &AnswerError{Status: res.Status, text: what + ": " + said}
}

// account is an account as GitHub's answers carry one. Its ID is kept as
// written, so that one of another form costs the page nothing (id).
type account struct {
	Login string          `json:"login"`
	ID    json.RawMessage `json:"id"`
}

// id is the account's numeric user ID, or 0 when there is none or it does
// not read as a whole number above zero.
func (a *account) id() int64 {
	if a == nil {
		return 0
	}
	n, err := strconv.ParseInt(string(a.ID), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// login is the account's login, or "" when there is none or it does not read
// as one.
func (a *account) login() string {
	if a == nil || !loginRe.MatchString(a.Login) {
		return ""
	}
	return a.Login
}

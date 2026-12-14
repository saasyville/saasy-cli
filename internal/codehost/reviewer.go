package codehost

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// Reviewer is what saasy's reviewer App does on a github host: a GitHub App of
// the person's own, registered with Pull requests write and Metadata read
// alone, whose key the daemon alone holds. It is an interface apart from
// Host, which a run, the poll, and `saasy review` use, so that nothing that
// holds a Host can post a review as the reviewer, and no Host can be asked
// for one. Every call on a repository carries the reviewer's installation
// token for that one repository, asked with exactly Pull requests write and
// Metadata read; InstallationAllows asks as the App itself, and Bot's user
// with no credential.
type Reviewer interface {
	// Bot is the reviewer's bot as the charter's [reviewer] names it.
	Bot(ctx context.Context) (BotUser, error)
	// RequestChanges posts a review requesting changes on pull request number
	// of repo at commit, with body as its text, and answers the review's ID.
	// It sends no other event.
	RequestChanges(ctx context.Context, repo Repo, number int, commit, body string) (int64, error)
	// ReviewsWhole is every review of pull request number, submitted or not,
	// or none and not whole where the host's list cannot be read whole.
	ReviewsWhole(ctx context.Context, repo Repo, number int) (WholeReviews, error)
	// Private is whether repo is private, as the host says it.
	Private(ctx context.Context, repo Repo) (bool, error)
	// InstallationAllows reads the reviewer's installation on repo, and
	// refuses with a *ContentsWriteError where it holds Contents write.
	InstallationAllows(ctx context.Context, repo Repo) error
}

var _ Reviewer = (*GitHubReviewer)(nil)

// GitHubReviewer is saasy's reviewer App on github.com. Its adapter is a
// GitHub of its own, never one a run or the poll holds, so its tokens and
// what it keeps are its own.
type GitHubReviewer struct {
	g *GitHub
}

// NewGitHubReviewer is the reviewer App with clientID whose private key is
// key, over a client of its own whose User-Agent names saasy at version,
// made by the daemon and by nothing else. A key that is not one PEM-encoded
// RSA private key is refused, and the refusal says nothing of it.
func NewGitHubReviewer(clientID string, key runner.Secret, version string) (*GitHubReviewer, error) {
	g, err := newGitHubApp(reviewerApp, clientID, key, version)
	if err != nil {
		return nil, err
	}
	return &GitHubReviewer{g: g}, nil
}

// BotUser is an App's bot as the charter's [reviewer] names it: its login,
// <slug>[bot], and its user's numeric ID, which a review GitHub lists carries
// as its author.
type BotUser struct {
	Login string `json:"login"`
	ID    int64  `json:"user_id"`
}

// ValidBotLogin reports whether login is an App's bot's login as GitHub
// gives one, <slug>[bot], the slug as GET /app answers it.
func ValidBotLogin(login string) bool {
	slug, ok := strings.CutSuffix(login, "[bot]")
	return ok && slugRe.MatchString(slug)
}

// ReviewerSeen is what the daemon's start learns of the reviewer App (AtStart):
// its bot, and the permissions GET /app says it is registered with whose
// levels are strings, nil where the answer gave them as no object.
type ReviewerSeen struct {
	Bot         BotUser
	Permissions map[string]string
}

// Beyond are the permissions s holds beyond Pull requests and Metadata, each
// as "name: level", in order: none where the permissions were not read.
func (s ReviewerSeen) Beyond() []string {
	var beyond []string
	for _, name := range slices.Sorted(maps.Keys(s.Permissions)) {
		if name != "pull_requests" && name != "metadata" {
			beyond = append(beyond, clip(name)+": "+clip(s.Permissions[name]))
		}
	}
	return beyond
}

// AtStart is the daemon's check of the reviewer App at its start: GET /app
// with a JSON Web Token, a 401 a *KeyRefusedError, and permissions that hold
// Contents beyond read a *ContentsWriteError (mayNotWrite), both before
// anything else is asked; then its bot's user ID, asked with no credential,
// as AppBot asks it. Where the answer's permissions read, they are judged
// before any other part of it is refused, so that a slug saasy cannot read
// never lets an App holding Contents write start as a warning. It never
// reads the App's installation (InstallationAllows).
func (r *GitHubReviewer) AtStart(ctx context.Context) (ReviewerSeen, error) {
	if err := r.g.canAsk(); err != nil {
		return ReviewerSeen{}, err
	}
	app, err := r.g.askApp(ctx)
	if refused := r.mayNotWrite(app.permissions, "as GitHub says it is registered (GET /app)"); refused != nil {
		return ReviewerSeen{}, refused
	}
	if err != nil {
		return ReviewerSeen{}, err
	}
	login, id, err := r.g.botUser(ctx)
	if err != nil {
		return ReviewerSeen{}, err
	}
	return ReviewerSeen{Bot: BotUser{Login: login, ID: id}, Permissions: app.permissions.levels()}, nil
}

// Bot is the reviewer's bot: its login from GET /app and its user's numeric
// ID from GET /users/<login>, asked with no credential and kept, as AppBot
// asks them of the publishing App.
func (r *GitHubReviewer) Bot(ctx context.Context) (BotUser, error) {
	if err := r.g.canAsk(); err != nil {
		return BotUser{}, err
	}
	login, id, err := r.g.botUser(ctx)
	if err != nil {
		return BotUser{}, err
	}
	return BotUser{Login: login, ID: id}, nil
}

// requestChanges is the one event a review of saasy's reviewer carries: no
// method of saasy's sends a review of another event, so the App can neither
// approve nor comment through saasy.
const requestChanges = "REQUEST_CHANGES"

// RequestChanges posts a review of pull request number of repo at commit,
// POST /repos/{o}/{r}/pulls/{n}/reviews with the event REQUEST_CHANGES, the
// commit as commit_id, and body as its text, which GitHub requires of a
// request for changes. A commit that is not a commit's ID, and a body that
// is blank or longer than MaxBody characters, are refused before the host is
// asked. It is taken on a 200 or a 201 whose answer holds the review's ID,
// which it returns; any other answer is an error that says its status alone.
func (r *GitHubReviewer) RequestChanges(ctx context.Context, repo Repo, number int, commit, body string) (int64, error) {
	what := fmt.Sprintf("requesting changes on pull request %d of %s", number, repo)
	switch {
	case !shaRe.MatchString(commit):
		return 0, fmt.Errorf("%s: the commit is not a commit's ID", what)
	case strings.TrimSpace(body) == "":
		return 0, fmt.Errorf("%s: the request's text is blank, and GitHub requires one", what)
	case len([]rune(body)) > MaxBody:
		return 0, fmt.Errorf("%s: the request's text is %d characters and GitHub takes at most %d", what, len([]rune(body)), MaxBody)
	}
	g := r.g
	path, what, cred, err := g.pull(ctx, repo, number, "requesting changes on")
	if err != nil {
		return 0, err
	}
	payload, err := json.Marshal(map[string]string{"commit_id": commit, "body": body, "event": requestChanges})
	if err != nil {
		return 0, err
	}
	res, err := g.request(ctx, "POST", path+"/reviews", nil, jsonAccept, cred.Token, payload)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	if res.Status != 200 && res.Status != 201 {
		return 0, fmt.Errorf("%s: GitHub answered %d", what, res.Status)
	}
	var made struct {
		ID int64 `json:"id"`
	}
	if res.Cut || json.Unmarshal(res.Body, &made) != nil || made.ID <= 0 {
		return 0, fmt.Errorf("%s: GitHub answered %d with no review ID saasy can read, so a review may stand on the pull request that saasy did not record", what, res.Status)
	}
	return made.ID, nil
}

// WholeReviews is every review of a pull request as ReviewsWhole read them:
// Whole true and Reviews the list, or Whole false and no review, where the
// host's list could not be read whole.
type WholeReviews struct {
	Whole   bool
	Reviews []WholeReview
}

// WholeReview is one review as ReviewsWhole reads it, submitted or not. Its
// author's login, its body, and its state are the host's data; the state is
// GitHub's as given (APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, or
// PENDING), "" where it is of another form, and the commit "" where it is no
// commit's ID.
type WholeReview struct {
	ID       int64
	Author   string
	AuthorID int64
	State    string
	Commit   string
	Body     string
}

// stateRe is a review's state as GitHub writes one.
var stateRe = regexp.MustCompile(`^[A-Z_]{1,32}$`)

// ReviewsWhole reads every review of pull request number of repo, GET
// /repos/{o}/{r}/pulls/{n}/reviews, up to maxReviewPages pages of perPage, as
// Reviews reads them but with no mark, no age, and no review dropped for
// being unsubmitted. A list the host holds more of than that, a page the
// client cut, or a page whose Link names a next one past the last read is not
// whole, and is returned as such, with no review: never as a shorter list.
func (r *GitHubReviewer) ReviewsWhole(ctx context.Context, repo Repo, number int) (WholeReviews, error) {
	g := r.g
	path, what, cred, err := g.pull(ctx, repo, number, "reading every review on")
	if err != nil {
		return WholeReviews{}, err
	}
	all := []WholeReview{}
	more, err := g.pages(ctx, path+"/reviews", nil, maxReviewPages, cred.Token, what, func(res *Response) (int, bool) {
		var page []struct {
			ID     int64    `json:"id"`
			User   *account `json:"user"`
			Body   string   `json:"body"`
			State  string   `json:"state"`
			Commit string   `json:"commit_id"`
		}
		if json.Unmarshal(res.Body, &page) != nil {
			return 0, false
		}
		for _, p := range page {
			if p.ID <= 0 {
				return 0, false
			}
			review := WholeReview{ID: p.ID, Author: p.User.login(), AuthorID: p.User.id(), Body: p.Body}
			if stateRe.MatchString(p.State) {
				review.State = p.State
			}
			if shaRe.MatchString(p.Commit) {
				review.Commit = p.Commit
			}
			all = append(all, review)
		}
		return len(page), true
	})
	switch {
	case err != nil:
		return WholeReviews{}, err
	case more:
		return WholeReviews{}, nil
	}
	return WholeReviews{Whole: true, Reviews: all}, nil
}

// Private reads whether repo is private, GET /repos/{o}/{r}'s private, with
// the reviewer's token for it: an answer that is not a 200 holding true or
// false is an error that says its status.
func (r *GitHubReviewer) Private(ctx context.Context, repo Repo) (bool, error) {
	g := r.g
	if err := g.serves(repo); err != nil {
		return false, err
	}
	cred, err := g.Credential(ctx, repo)
	if err != nil {
		return false, err
	}
	what := "asking whether " + repo.String() + " is private"
	res, err := g.request(ctx, "GET", "repos/"+repo.String(), nil, jsonAccept, cred.Token, nil)
	switch {
	case err != nil:
		return false, fmt.Errorf("%s: %w", what, err)
	case res.Cut:
		return false, fmt.Errorf("%s: GitHub answered %d: %s, so it was not read", what, res.Status, res.Note())
	case res.Status != 200:
		return false, fmt.Errorf("%s: GitHub answered %d", what, res.Status)
	}
	var got struct {
		Private *bool `json:"private"`
	}
	if json.Unmarshal(res.Body, &got) != nil || got.Private == nil {
		return false, fmt.Errorf("%s: GitHub answered 200 with no private saasy can read", what)
	}
	return *got.Private, nil
}

// InstallationAllows reads the reviewer's installation on repo, GET
// /repos/{o}/{r}/installation as the App itself, and refuses with a
// *ContentsWriteError where its permissions hold Contents beyond read
// (mayNotWrite, as AtStart judges them); an answer that names no
// permissions is refused too, since what it holds is then not known.
func (r *GitHubReviewer) InstallationAllows(ctx context.Context, repo Repo) error {
	g := r.g
	if err := g.serves(repo); err != nil {
		return err
	}
	inst, err := g.installation(ctx, repo)
	if err != nil {
		return err
	}
	if len(inst.Permissions) == 0 {
		return fmt.Errorf("asking GitHub for the installation of %s on %s: it answered with no permissions, so whether it holds Contents write is not known", g.App.name(), repo)
	}
	return r.mayNotWrite(inst.Permissions, "on its installation on "+repo.String())
}

// mayNotWrite refuses permissions, as held where says, that hold Contents at
// any level but read: its key and read are each matched in any letter case,
// and a level that is no string is refused too, since what it allows is not
// known, so that no form GitHub gives it lets an App that could merge
// through.
func (r *GitHubReviewer) mayNotWrite(permissions grants, where string) error {
	for _, name := range slices.Sorted(maps.Keys(permissions)) {
		var level *string
		held := "Contents at a level saasy cannot read"
		switch {
		case !strings.EqualFold(name, "contents"):
			continue
		case json.Unmarshal(permissions[name], &level) != nil || level == nil:
		case strings.EqualFold(*level, "read"):
			continue
		default:
			held = "Contents " + clip(*level)
		}
		return &ContentsWriteError{Reason: fmt.Sprintf("%s holds %s %s: an App with it could merge, and its approval could count toward a merge, which saasy's reviewer may never do. Take Contents off on the App's settings page, under Permissions, so that it holds Pull requests write and Metadata read alone, and accept the change on its installation", r.g.App.name(), held, where)}
	}
	return nil
}

// canAsk refuses an adapter that cannot ask GitHub about its App.
func (g *GitHub) canAsk() error {
	switch {
	case g == nil || g.App == nil:
		return fmt.Errorf("the reviewer's adapter has no App: NewGitHubReviewer makes it with one")
	case g.Client == nil:
		return fmt.Errorf("the GitHub adapter was made with no HTTP client: NewGitHubReviewer makes it with one")
	}
	return nil
}

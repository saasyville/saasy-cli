package codehost

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
)

var _ Host = (*GitHub)(nil)

// GitHub talks to github.com's REST API through saasy's own client: one
// request per call, the request's body in the request, the status read from
// the response. Nothing of a ticket or a Builder is ever in a path, and no
// CLI of the host's runs. A call carries the credential it is handed, sent by
// saasy itself, and never a login stored on the machine: in token mode the
// token saasy was started with, in app mode a token minted for the repository
// alone (app.go).
type GitHub struct {
	// Client carries the requests; its base is GitHubAPI (NewGitHub).
	Client *Client
	// Token is the GitHub token saasy was started with (GH_TOKEN), which
	// Credential hands out in token mode.
	Token runner.Secret
	// App is the App the adapter acts as: the Builders' App, a run's
	// identity in app mode (NewGitHubApp), the publishing App
	// (NewGitHubPublisher), or saasy's reviewer, inside a GitHubReviewer
	// alone (NewGitHubReviewer); nil in token mode.
	App *App
	// Git is the root of the repositories' git URLs (GitRemote); GitHubGit
	// when empty. A test points it at a server of its own.
	Git string

	// now is the clock a throttled answer's time is read by, and a review's
	// age when the host's answer has no Date it can read; time.Now when nil.
	now func() time.Time
	// mu guards kept, order, and keptBytes: the last 200 answer of each GET
	// that carried one entity tag, by what was asked (request), their keys,
	// the least recently used first, and their size, at most maxKept of them
	// and maxKeptBytes in all.
	mu        sync.Mutex
	kept      map[string]*keptAnswer
	order     []string
	keptBytes int
}

// keptAnswer is a GET's last 200 answer, which a 304 to the same GET stands
// for: the GET is made conditional on it, and GitHub does not count a 304
// against its rate limit.
type keptAnswer struct {
	etag   string
	header http.Header
	body   []byte
}

// size is what a kept answer holds, in bytes: its tag, its headers' names
// and values, and its body.
func (a *keptAnswer) size() int {
	n := len(a.etag) + len(a.body)
	for name, values := range a.header {
		for _, v := range values {
			n += len(name) + len(v)
		}
	}
	return n
}

// maxKept and maxKeptBytes bound the answers an adapter keeps for its
// conditional requests: 256 of them, and sixteen mebibytes in all, which is
// sixteen whole answers at the client's bound.
const (
	maxKept      = 256
	maxKeptBytes = 16 << 20
)

// maxETag bounds an entity tag that is kept.
const maxETag = 256

// entityTag reports whether tag is one entity tag, strong or weak, that a GET
// can be made conditional on: "..." or W/"...", at most maxETag bytes, holding
// printable ASCII but the quote and the space, so no control character. A
// list of tags, or *, which matches any, is not one.
func entityTag(tag string) bool {
	opaque := strings.TrimPrefix(tag, "W/")
	if len(tag) > maxETag || len(opaque) < 2 || opaque[0] != '"' || opaque[len(opaque)-1] != '"' {
		return false
	}
	for _, c := range []byte(opaque[1 : len(opaque)-1]) {
		if c <= ' ' || c >= 0x7f || c == '"' {
			return false
		}
	}
	return true
}

// The media types a request accepts: GitHub's JSON for every call but Diff.
const (
	jsonAccept = "application/vnd.github+json"
	diffAccept = "application/vnd.github.diff"
)

// GitHubHost is the one host this adapter serves. A GitHub Enterprise Server
// has its API elsewhere and has not been tried.
const GitHubHost = "github.com"

// GitHubGit is the root of github.com's git URLs over HTTPS.
const GitHubGit = "https://" + GitHubHost

// GitHubAPI is the root of github.com's REST API.
const GitHubAPI = "https://api.github.com"

// NewGitHub is the adapter for github.com with token, over a client of its
// own whose User-Agent names saasy at version.
func NewGitHub(token runner.Secret, version string) (*GitHub, error) {
	client, err := NewClient(GitHubAPI, version)
	if err != nil {
		return nil, err
	}
	return &GitHub{Client: client, Token: token}, nil
}

// Identity in token mode is the user the token belongs to, asked of GET
// /user: the weaker mode, since whatever the user may do, their token may
// do. In app mode it is the App (appIdentity).
func (g *GitHub) Identity(ctx context.Context, repo Repo) (Identity, error) {
	if err := g.serves(repo); err != nil {
		return Identity{}, err
	}
	if g.App != nil {
		return g.appIdentity(ctx, repo)
	}
	cred, err := g.Credential(ctx, repo)
	if err != nil {
		return Identity{}, err
	}
	res, err := g.request(ctx, "GET", "user", nil, jsonAccept, cred.Token, nil)
	switch {
	case err != nil:
		return Identity{}, fmt.Errorf("asking GitHub whose GH_TOKEN is: %w", err)
	case res.Status == 401:
		return Identity{}, fmt.Errorf("asking GitHub whose GH_TOKEN is: GitHub did not accept the token (401: %s); GH_TOKEN is wrong, expired, or revoked", apiMessage(res.Body))
	case res.Cut:
		return Identity{}, fmt.Errorf("asking GitHub whose GH_TOKEN is: GET /user answered %d: %s, so it was not read", res.Status, res.Note())
	case res.Status != 200:
		return Identity{}, fmt.Errorf("asking GitHub whose GH_TOKEN is: GET /user answered %d (%s)", res.Status, said(res))
	}
	var user struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(res.Body, &user); err != nil || !ownerRe.MatchString(user.Login) {
		return Identity{}, fmt.Errorf("asking GitHub whose GH_TOKEN is: GET /user answered 200 with no login saasy can read")
	}
	return Identity{Mode: config.IdentityToken, Login: user.Login, Weaker: true}, nil
}

// Credential in token mode is the token itself; in app mode an installation
// token minted for repo alone (appCredential), with the App's own
// permissions and never Workflows.
func (g *GitHub) Credential(ctx context.Context, repo Repo) (Credential, error) {
	if err := g.serves(repo); err != nil {
		return Credential{}, err
	}
	if g.App != nil {
		return g.appCredential(ctx, repo, false)
	}
	if g.Token == "" {
		return Credential{}, errNoToken
	}
	return Credential{Token: g.Token}, nil
}

// PublicationCredential is a token of the publishing App for repo alone,
// asked with Contents write and Metadata read, and with Workflows write beside
// them where workflows is set: for a publication that adds, changes, or
// removes a file under .github/workflows/, which GitHub refuses from a token
// without it. Every other publication's token asks for the two alone, as
// Credential's does. An adapter that is not the publishing App's
// (NewGitHubPublisher) is refused: the Builders' App never asks for Workflows,
// and a token of the user's is no publication's.
func (g *GitHub) PublicationCredential(ctx context.Context, repo Repo, workflows bool) (Credential, error) {
	if err := g.serves(repo); err != nil {
		return Credential{}, err
	}
	if g.App == nil || !g.App.role.workflows {
		return Credential{}, errors.New("a publication's token is minted by the publishing App alone, which NewGitHubPublisher makes: this adapter is the Builders' App's or a token's, and never asks for Workflows")
	}
	return g.appCredential(ctx, repo, workflows)
}

// CheckAccess asks for the repository itself. Anything but 200 is a refusal:
// GitHub answers 401 for a token it does not accept and 404 for a repository
// the token cannot see, as for one that is not there. The status is the
// answer, so a body the client cut is no matter.
func (g *GitHub) CheckAccess(ctx context.Context, repo Repo, cred Credential) error {
	if err := g.serves(repo); err != nil {
		return err
	}
	if cred.Token == "" {
		return errNoToken
	}
	res, err := g.request(ctx, "GET", "repos/"+repo.String(), nil, jsonAccept, cred.Token, nil)
	switch {
	case err != nil:
		return fmt.Errorf("asking GitHub for %s: %w", repo, err)
	case res.Status == 200:
		return nil
	case res.Status == 401:
		return fmt.Errorf("asking GitHub for %s: GitHub did not accept the token (401: %s); %s is wrong, expired, or revoked", repo, apiMessage(res.Body), g.tokenName())
	}
	if g.App != nil {
		return fmt.Errorf("asking GitHub for %s: it answered %d (%s): the repository is not there, or the App's installation may not see it", repo, res.Status, said(res))
	}
	// The push carries GH_TOKEN too: a token that may not write the
	// repository's contents would pay for a whole session and fail there.
	return fmt.Errorf("asking GitHub for %s: it answered %d (%s): the repository is not there, or GH_TOKEN may not see it. A fine-grained token names the repositories it covers, and the run needs Contents write of it on this one, since the branch is pushed with it, and Pull requests write (a classic token: the repo scope)", repo, res.Status, said(res))
}

// OpenPR opens the pull request and returns its URL, its number, and the head
// commit GitHub answers it opened it at (head.sha), "" when that is not a
// commit's ID.
func (g *GitHub) OpenPR(ctx context.Context, cred Credential, pr PullRequest) (Opened, error) {
	if err := g.serves(pr.Repo); err != nil {
		return Opened{}, err
	}
	if cred.Token == "" {
		return Opened{}, errNoToken
	}
	if !validRef(pr.Head) || !validRef(pr.Base) {
		return Opened{}, fmt.Errorf("opening a pull request: head %q and base %q must be plain branch names", pr.Head, pr.Base)
	}
	if strings.TrimSpace(pr.Title) == "" {
		return Opened{}, fmt.Errorf("opening a pull request for %s: the title is empty", pr.Head)
	}
	if n := len([]rune(pr.Body)); n > MaxBody {
		return Opened{}, fmt.Errorf("opening a pull request for %s: the body is %d characters and GitHub takes at most %d", pr.Head, n, MaxBody)
	}
	body, err := json.Marshal(map[string]any{"title": pr.Title, "head": pr.Head, "base": pr.Base, "body": pr.Body})
	if err != nil {
		return Opened{}, err
	}
	path := "repos/" + pr.Repo.String() + "/pulls"
	res, err := g.request(ctx, "POST", path, nil, jsonAccept, cred.Token, body)
	if err != nil {
		return Opened{}, fmt.Errorf("opening a pull request for %s on %s: %w", pr.Head, pr.Repo, err)
	}
	if res.Cut {
		// The pull request's URL and number are in the body, and a part of it
		// can read as a whole one.
		return Opened{}, fmt.Errorf("opening a pull request for %s on %s: POST /%s answered %d: %s, so it was not read", pr.Head, pr.Repo, path, res.Status, res.Note())
	}
	if res.Status == http.StatusUnprocessableEntity && openAlready(res.Body) {
		return Opened{}, &PullExistsError{Repo: pr.Repo, Head: pr.Head, Status: res.Status}
	}
	if res.Status != 201 {
		return Opened{}, fmt.Errorf("opening a pull request for %s on %s: GitHub answered %d: %s", pr.Head, pr.Repo, res.Status, said(res))
	}
	var made struct {
		URL    string `json:"html_url"`
		Number int    `json:"number"`
		Head   struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if err := json.Unmarshal(res.Body, &made); err != nil {
		return Opened{}, fmt.Errorf("opening a pull request for %s on %s: GitHub answered 201 with a body that does not read as a pull request: %w", pr.Head, pr.Repo, err)
	}
	// The URL goes into the run record, the ticket, and notes to other
	// Builders, so it is taken only in the one shape it can have.
	want := "https://" + GitHubHost + "/" + pr.Repo.String() + "/pull/" + strconv.Itoa(made.Number)
	if made.Number <= 0 || !strings.EqualFold(made.URL, want) {
		return Opened{}, fmt.Errorf("opening a pull request for %s on %s: GitHub answered 201 with number %d and URL %q, which is not a pull request of this repository", pr.Head, pr.Repo, made.Number, clip(made.URL))
	}
	// The head the pull request was opened at, taken only as a commit's ID: the
	// run holds it to the commit its gate judged. The base as GitHub answers
	// it, which the run compares exactly before it copies the commit.
	opened := Opened{URL: made.URL, Number: made.Number, Base: made.Base.Ref}
	if shaRe.MatchString(made.Head.SHA) {
		opened.Head = made.Head.SHA
	}
	return opened, nil
}

// Comment says text on pull request number of repo, POST
// /repos/{o}/{r}/issues/{n}/comments with the text as its body: a pull
// request's number is its issue's, and the App's Pull requests write covers
// it. It asks the credential of the moment itself, as the reads do (pull),
// and takes a 201 alone; any other answer is an error that says its status
// and repeats nothing GitHub said (unanswered).
func (g *GitHub) Comment(ctx context.Context, repo Repo, number int, text string) error {
	_, what, cred, err := g.pull(ctx, repo, number, "commenting on")
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"body": text})
	if err != nil {
		return err
	}
	res, err := g.request(ctx, "POST", "repos/"+repo.String()+"/issues/"+strconv.Itoa(number)+"/comments", nil, jsonAccept, cred.Token, body)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if res.Status != http.StatusCreated {
		return g.unanswered(what, res)
	}
	return nil
}

// RequestReview asks login to review pull request number of repo, POST
// /repos/{o}/{r}/pulls/{n}/requested_reviewers with {"reviewers": [login]},
// under the App's Pull requests write. A login that is not one (loginRe) is
// refused before anything is asked, and not repeated. It asks the credential
// of the moment itself, as Comment does, and takes a 201 alone; any other
// answer, a 422 for a login that is not a collaborator among them, is an
// error that says the pull request and the status and repeats nothing GitHub
// said (unanswered). Its time is the 201's Date, and zero where that is
// missing or reads as no time: hostTime's fallback, this machine's clock, is
// for a review's age alone.
func (g *GitHub) RequestReview(ctx context.Context, repo Repo, number int, login string) (time.Time, error) {
	if !loginRe.MatchString(login) {
		return time.Time{}, fmt.Errorf("asking for a review of pull request %d of %s: the reviewer's login is not one", number, repo)
	}
	path, what, cred, err := g.pull(ctx, repo, number, "asking for a review of")
	if err != nil {
		return time.Time{}, err
	}
	body, err := json.Marshal(map[string][]string{"reviewers": {login}})
	if err != nil {
		return time.Time{}, err
	}
	res, err := g.request(ctx, "POST", path+"/requested_reviewers", nil, jsonAccept, cred.Token, body)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: %w", what, err)
	}
	if res.Status != http.StatusCreated {
		return time.Time{}, g.unanswered(what, res)
	}
	at, _ := dateOf(res.Header)
	return at, nil
}

// CheckRule says whether GitHub will stop the run's identity from merging into
// branch without a person's approval. In token mode it never does: whatever
// the user may do, their token may do. In app mode the branch's active rules
// alone say, which every App may read: held when a pull_request rule requires
// one approving review or more, since the App cannot approve its own pull
// request and the approval must be a person's with write access; not held when
// none does, as on a private repository of the free plan; not confirmed when
// GitHub would not say. A not-held reason never says the App could merge: the
// classic protection, which an App does not read, may require an approval, so
// what was read does not confirm it.
//
// The two warnings of today are read in either mode: from the rulesets,
// which anyone who can read the repository can list, and in token mode from
// the older branch protection too, which only an administrator's token can
// read. An App does not read it, so in app mode it is among what could not
// be read. A rule found in either counts. What neither shows is a warning;
// when one of them could not be read, the branch itself is asked whether it
// is protected, and a protected branch whose rules stay unread gets one
// warning that says so, not one for each rule as if it had none. A branch
// that says it is not protected has no classic protection, so in either mode
// nothing of it is left unread.
func (g *GitHub) CheckRule(ctx context.Context, repo Repo, branch string) (Rule, error) {
	p := Rule{Warnings: []string{}}
	if err := g.serves(repo); err != nil {
		return p, err
	}
	if !validRef(branch) {
		return p, fmt.Errorf("checking the rule: %q is not a plain branch name", branch)
	}
	cred, err := g.Credential(ctx, repo)
	if err != nil {
		return p, err
	}

	// Rulesets: every active rule that applies to the branch, with its type.
	// A request GitHub refuses says in a header what it wants of a
	// fine-grained token, and the warning says it too. An answer the client
	// cut is unread, as a refused one is: a part of a list can read as a
	// whole one that lacks the rule.
	var unread []string
	approvals, rulesRead := 0, false
	res, err := g.request(ctx, "GET", "repos/"+repo.String()+"/rules/branches/"+branch, nil, jsonAccept, cred.Token, nil)
	switch {
	case err != nil:
		return p, fmt.Errorf("checking the protection of %s on %s: %w", branch, repo, err)
	case res.Status == 401:
		// Not a missing rule: the token itself was refused, and the pull
		// request at the end of the run would be refused the same way.
		return p, fmt.Errorf("checking the protection of %s on %s: GitHub did not accept the token (401: %s); %s is wrong, expired, or revoked", branch, repo, apiMessage(res.Body), g.tokenName())
	case res.Cut:
		unread = append(unread, fmt.Sprintf("its rulesets were longer than saasy reads (GitHub answered %d with more than %d bytes)", res.Status, MaxAnswer))
	case res.Status == 200:
		var rules []struct {
			Type       string `json:"type"`
			Parameters struct {
				Approvals int `json:"required_approving_review_count"`
			} `json:"parameters"`
		}
		if err := json.Unmarshal(res.Body, &rules); err != nil {
			unread = append(unread, "its rulesets came back in a form that could not be read")
			break
		}
		rulesRead = true
		for _, rule := range rules {
			switch rule.Type {
			case "pull_request":
				p.PullRequest = true
				approvals = max(approvals, rule.Parameters.Approvals)
			case "non_fast_forward":
				p.NoForcePush = true
			}
		}
	default:
		unread = append(unread, fmt.Sprintf("its rulesets could not be read (GitHub answered %d: %s%s)", res.Status, said(res), g.wants(res.Header)))
	}

	// Classic branch protection, in token mode. An App reads the branch's
	// rules alone, and is never asked to be registered for more, so in app
	// mode the classic protection is unread: a branch under it is said to be
	// protected (below), and never open. classic is the line of the classic
	// protection left unread, in either mode.
	classic := ""
	if g.App != nil && (!p.PullRequest || !p.NoForcePush) {
		classic = appUnread
	}
	if g.App == nil && (!p.PullRequest || !p.NoForcePush) {
		res, err = g.request(ctx, "GET", "repos/"+repo.String()+"/branches/"+branch+"/protection", nil, jsonAccept, cred.Token, nil)
		switch {
		case err != nil:
			return p, fmt.Errorf("checking the protection of %s on %s: %w", branch, repo, err)
		case res.Cut:
			classic = fmt.Sprintf("its branch protection was longer than saasy reads (GitHub answered %d with more than %d bytes)", res.Status, MaxAnswer)
		case res.Status == 200:
			var protection struct {
				Reviews *json.RawMessage `json:"required_pull_request_reviews"`
				Force   *struct {
					Enabled bool `json:"enabled"`
				} `json:"allow_force_pushes"`
			}
			if err := json.Unmarshal(res.Body, &protection); err != nil {
				classic = "its branch protection came back in a form that could not be read"
				break
			}
			if protection.Reviews != nil && string(*protection.Reviews) != "null" {
				p.PullRequest = true
			}
			if protection.Force != nil && !protection.Force.Enabled {
				p.NoForcePush = true
			}
		case res.Status == 404 && strings.Contains(strings.ToLower(apiMessage(res.Body)), "not protected"):
			// No classic protection is set: nothing to add, nothing unread.
		default:
			classic = fmt.Sprintf("its branch protection could not be read with this token (GitHub answered %d: %s%s)", res.Status, said(res), g.wants(res.Header))
		}
	}
	if classic != "" {
		unread = append(unread, classic)
	}

	switch {
	case g.App == nil:
		p.State, p.Reason = RuleNotHeld, "a user's own token may do whatever its user may, so no rule GitHub holds keeps it from merging into "+branch
	case !rulesRead:
		p.State, p.Reason = RuleNotConfirmed, fmt.Sprintf("GitHub would not say which rules %s of %s holds, so whether the App could merge its own pull request there is not confirmed", branch, repo)
	case approvals > 0:
		p.State, p.Reason = RuleHeld, fmt.Sprintf("%s of %s has an active pull_request rule that requires %d approving review(s): the App cannot approve its own pull request, and the approval must be a person's with write access", branch, repo, approvals)
	default:
		p.State, p.Reason = RuleNotHeld, fmt.Sprintf("no ruleset rule the App can read on %s of %s requires an approving review, and whether the App could merge its own pull request there is not confirmed by what it read (a private repository on GitHub's free plan has no such rule to give)", branch, repo)
	}

	// What neither place showed, when one of them could not be read: GitHub
	// still says whether the branch is protected at all, to whoever may read
	// the repository. A rule GitHub enforces can sit in the protection this
	// token may not read, and a branch that requires a pull request would then
	// be warned of as requiring none. An answer that does not come, or comes
	// cut, or does not say, changes nothing. A branch that says it is not
	// protected has no classic protection, so in either mode nothing of it is
	// left unread; the rulesets' own line stays.
	if (!p.PullRequest || !p.NoForcePush) && len(unread) > 0 {
		if res, err := g.request(ctx, "GET", "repos/"+repo.String()+"/branches/"+branch, nil, jsonAccept, cred.Token, nil); err == nil && res.Status == 200 && !res.Cut {
			var b struct {
				Protected *bool `json:"protected"`
			}
			if json.Unmarshal(res.Body, &b) == nil && b.Protected != nil {
				p.Protected = *b.Protected
				if !p.Protected {
					unread = slices.DeleteFunc(unread, func(s string) bool { return s == classic })
				}
			}
		}
	}
	if p.Protected {
		var open []string
		if !p.PullRequest {
			open = append(open, "requires a pull request")
		}
		if !p.NoForcePush {
			open = append(open, "refuses a force push")
		}
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s of %s is protected, but whether it %s could not be confirmed: %s", branch, repo, strings.Join(open, " and "), strings.Join(unread, ", and ")))
		return p, nil
	}

	// What was read says what is so. What could not be read says only what
	// was not found, and what follows if no rule is there after all.
	if len(unread) > 0 {
		note := strings.Join(unread, ", and ") + ", so a rule may exist that saasy cannot see"
		if !p.PullRequest {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s of %s was not found to require a pull request, and %s. If none does, whoever can push can change it directly, and nothing reaches it through review alone", branch, repo, note))
		}
		if !p.NoForcePush {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s of %s was not found to refuse a force push, and %s. If none does, its history can be rewritten", branch, repo, note))
		}
		return p, nil
	}
	if !p.PullRequest {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s of %s was not found to require a pull request: whoever can push can change it directly, and nothing reaches it through review alone", branch, repo))
	}
	if !p.NoForcePush {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s of %s was not found to refuse a force push: its history can be rewritten", branch, repo))
	}
	return p, nil
}

// appUnread is the line for what an App never reads of a branch's rules: its
// classic branch protection, which wants Administration read.
const appUnread = "its classic branch protection is not read by an App"

// serves refuses a repository this adapter cannot talk to.
func (g *GitHub) serves(repo Repo) error {
	if repo.Host != GitHubHost {
		return fmt.Errorf("%s is on %s: saasy opens pull requests on %s only (a GitHub Enterprise Server has not been tried)", repo, repo.Host, GitHubHost)
	}
	if !ownerRe.MatchString(repo.Owner) || !nameRe.MatchString(repo.Name) || repo.Name == "." || repo.Name == ".." {
		return fmt.Errorf("%q is not an owner and a repository name", repo.String())
	}
	if g.Client == nil {
		return errors.New("the GitHub adapter was made with no HTTP client: NewGitHub makes it with one")
	}
	return nil
}

// errNoToken refuses a call with no credential.
var errNoToken = errors.New("no GitHub token: a call carries the credential Credential handed out for its stage, in token mode GH_TOKEN from the environment saasy is started in; saasy sends it itself and never uses a login stored on the machine")

// tokenName names the credential a call carried, for a message.
func (g *GitHub) tokenName() string {
	if g.App != nil {
		return "the installation token minted for the App"
	}
	return "GH_TOKEN"
}

// request makes one request to GitHub's API and returns its answer. The
// error is non-nil when no answer was read: the request was refused before it
// was sent, it did not finish, or GitHub said its rate limit was reached (a
// *ThrottledError). token is the request's Credential, which the client puts
// in the Authorization header and nowhere else; accept is jsonAccept but for
// Diff; the body, when there is one, is JSON. An answer longer than the
// client keeps comes back cut, with its flag, and each caller says what a cut
// one means for it without reading it as if it were whole.
//
// A GET is conditional: the last 200 answer of the same GET is kept with its
// ETag when that is one entity tag (entityTag), the next one sends
// If-None-Match, and a 304 is answered from what was kept as a 200, with the
// 304's own Date. The key holds the media type beside the path and query,
// since Diff asks the pull request's own path. In app mode a 401 to a token
// the App kept drops it, so that the next ask of a token of its kind mints
// another, a kept token of the other ask of Workflows staying (App.forget);
// where the token is in its first seconds (App.young), the request is first
// sent again as it was, with the same token, after each of newTokenWaits, and
// an answer other than 401 is taken and the token kept. A context that ends
// during such a wait is the request stopped, an error.
func (g *GitHub) request(ctx context.Context, method, path string, query url.Values, accept string, token runner.Secret, body []byte) (*Response, error) {
	header := http.Header{}
	header.Set("Accept", accept)
	header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		header.Set("Content-Type", "application/json")
	}
	key, kept := "", (*keptAnswer)(nil)
	if method == http.MethodGet {
		key = accept + " " + path + "?" + query.Encode()
		if kept = g.lookup(key); kept != nil {
			header.Set("If-None-Match", kept.etag)
		}
	}
	req := Request{Method: method, Path: path, Query: query, Header: header, Credential: token, Body: body}
	res, err := g.Client.Do(ctx, req)
	for _, wait := range newTokenWaits {
		if err != nil || res.Status != http.StatusUnauthorized || !g.App.young(token) {
			break
		}
		if err := g.App.wait(ctx, wait); err != nil {
			return nil, fmt.Errorf("%s /%s was stopped while it waited to be sent again with a token GitHub had just minted: %w", method, path, err)
		}
		res, err = g.Client.Do(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	switch {
	case res.Status == http.StatusNotModified && kept != nil:
		g.keep(key, kept, kept)
		// The Date is the 304's own, or none: the kept one is the host's clock
		// when the 200 came, and Reviews reads a review's age by it.
		header := kept.header.Clone()
		if header == nil {
			header = http.Header{}
		}
		header.Del("Date")
		if date := res.Header.Values("Date"); len(date) > 0 {
			header["Date"] = date
		}
		return &Response{Status: http.StatusOK, Header: header, Body: bytes.Clone(kept.body)}, nil
	case res.Status == http.StatusOK && key != "" && !res.Cut && len(res.Header.Values("ETag")) == 1 && entityTag(res.Header.Get("ETag")):
		g.keep(key, &keptAnswer{etag: res.Header.Get("ETag"), header: res.Header.Clone(), body: bytes.Clone(res.Body)}, nil)
	case res.Status == http.StatusUnauthorized && g.App != nil:
		g.App.forget(token)
	}
	if t := g.throttled(res); t != nil {
		return nil, t
	}
	return res, nil
}

// lookup is the answer kept for key, or nil.
func (g *GitHub) lookup(key string) *keptAnswer {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.kept[key]
}

// keep keeps a as key's answer, the most recently used, and drops the least
// recently used while more than maxKept are kept or more than maxKeptBytes.
// was, when not nil, is the answer a 304 was sent against: a is kept only
// while that is still key's, since a 200 to another request may have
// replaced it.
func (g *GitHub) keep(key string, a, was *keptAnswer) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if was != nil && g.kept[key] != was {
		return
	}
	if g.kept == nil {
		g.kept = map[string]*keptAnswer{}
	}
	if old, ok := g.kept[key]; ok {
		g.keptBytes -= old.size()
	}
	g.kept[key] = a
	g.keptBytes += a.size()
	g.order = append(slices.DeleteFunc(g.order, func(k string) bool { return k == key }), key)
	for len(g.order) > maxKept || g.keptBytes > maxKeptBytes {
		g.keptBytes -= g.kept[g.order[0]].size()
		delete(g.kept, g.order[0])
		g.order = g.order[1:]
	}
}

// throttled is res as a *ThrottledError when it says GitHub's rate limit was
// reached: a 429, or a 403 whose message says a rate limit or that carries
// Retry-After or X-RateLimit-Remaining: 0. The time to ask again is
// Retry-After's seconds, else X-RateLimit-Reset, else a minute from now.
// Every other 403 is the caller's to judge.
func (g *GitHub) throttled(res *Response) *ThrottledError {
	h := res.Header
	switch {
	case res.Status == http.StatusTooManyRequests:
	case res.Status != http.StatusForbidden:
		return nil
	case strings.Contains(strings.ToLower(apiMessage(res.Body)), "rate limit"), h.Get("Retry-After") != "", strings.TrimSpace(h.Get("X-RateLimit-Remaining")) == "0":
	default:
		return nil
	}
	now := g.clock()
	at := now.Add(time.Minute)
	if n, err := strconv.ParseInt(strings.TrimSpace(h.Get("Retry-After")), 10, 32); err == nil && n >= 0 {
		at = now.Add(time.Duration(n) * time.Second)
	} else if n, err := strconv.ParseInt(strings.TrimSpace(h.Get("X-RateLimit-Reset")), 10, 64); err == nil && n > 0 {
		at = time.Unix(n, 0)
	}
	return &ThrottledError{Status: res.Status, At: at}
}

// clock is this machine's time: now, or time.Now when now is nil.
func (g *GitHub) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// said is what GitHub said in an answer, in one line: its message
// (apiMessage), and for a redirect the client did not follow, where the
// answer's Location header pointed, so that a person can see it.
func said(res *Response) string {
	msg := apiMessage(res.Body)
	loc := strings.TrimSpace(res.Header.Get("Location"))
	if res.Status < 300 || res.Status > 399 || loc == "" {
		return msg
	}
	if msg != "" {
		msg += "; "
	}
	return msg + "it pointed to " + clip(loc)
}

// wants is what a refused request wants of a fine-grained token, as GitHub
// says in the answer's X-Accepted-GitHub-Permissions header, as a clause for
// a warning; "" when the answer does not say, and always in app mode: the App
// reads the branch's rules with the Metadata read every App has, and its
// registration is never to gain a permission for it.
func (g *GitHub) wants(h http.Header) string {
	v := strings.TrimSpace(h.Get("X-Accepted-GitHub-Permissions"))
	if v == "" || g.App != nil {
		return ""
	}
	return "; the request wants " + clip(v) + " of a fine-grained token"
}

// GitRemote is the repository's git URL on github.com and the header git
// sends there with cred: Basic, of x-access-token and the token. GitHub
// documents that form for an installation's token alone. For a user's token,
// GitHub's documentation has git over HTTPS take the token as the password,
// in place of the user's own, beside the user's name; x-access-token in that
// name's place has not been seen with one.
func (g *GitHub) GitRemote(repo Repo, cred Credential) (string, runner.Secret, error) {
	if err := g.serves(repo); err != nil {
		return "", "", err
	}
	if cred.Token == "" {
		return "", "", errNoToken
	}
	root := g.Git
	if root == "" {
		root = GitHubGit
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + cred.Token.Reveal()))
	return root + "/" + repo.String() + ".git", runner.Secret("Authorization: Basic " + basic), nil
}

// apiMessage is what GitHub said in an error answer, in one line: its
// message, and the message of each error under it.
func apiMessage(answer []byte) string {
	var e struct {
		Message string `json:"message"`
		Errors  []any  `json:"errors"`
	}
	if err := json.Unmarshal(answer, &e); err != nil || e.Message == "" {
		return clip(strings.Join(strings.Fields(string(answer)), " "))
	}
	msg := e.Message
	for _, item := range e.Errors {
		switch v := item.(type) {
		case string:
			msg += "; " + v
		case map[string]any:
			if m, _ := v["message"].(string); m != "" {
				msg += "; " + m
			}
		}
	}
	return clip(msg)
}

// openAlready reports whether an error answer, in apiMessage's shape, says
// a pull request exists for the head already: an error under it whose
// message begins so, as GitHub's 422 to a second pull request of a head has
// it.
func openAlready(answer []byte) bool {
	var e struct {
		Errors []any `json:"errors"`
	}
	if json.Unmarshal(answer, &e) != nil {
		return false
	}
	return slices.ContainsFunc(e.Errors, func(item any) bool {
		v, _ := item.(map[string]any)
		m, _ := v["message"].(string)
		return strings.HasPrefix(m, "A pull request already exists")
	})
}

// clip bounds text taken from outside for a message, and keeps it on one
// printable line.
func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if runes := []rune(s); len(runes) > 300 {
		return string(runes[:300]) + "..."
	}
	return s
}

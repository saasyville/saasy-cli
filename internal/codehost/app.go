package codehost

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// App is a GitHub App the user registered for themselves, one of saasy's three
// (role): the Builders' App, a run's identity on github.com in app mode; the
// publishing App, which a command that publishes pushes to a public
// repository as, and which is no run's identity; or saasy's reviewer, which
// the daemon alone acts as (reviewer.go). Its client ID is the
// machine's hosts table's, its private key a secret saasy holds in memory and
// writes nowhere. GitHub is asked about the App with a JSON Web Token the key
// signs, the lookup of its installation on a repository among it; every other
// call on a repository carries an installation access token minted for that
// repository alone, which the App keeps by installation, repository, and
// what it was asked with, and hands out again while it has more than five
// minutes to run; and the App's bot's user, which is public, is asked with
// no token at all (AppBot).
type App struct {
	// ClientID is the App's client ID, the issuer of its JSON Web Tokens.
	ClientID string
	key      *rsa.PrivateKey
	// role is which of saasy's three Apps this is: what its tokens are asked
	// with and how it is named.
	role role
	// now is the clock the tokens are dated and judged by; time.Now when nil.
	now func() time.Time
	// pause waits d, or until ctx ends, before a request answered 401 with a
	// token in its first seconds is sent again (request); a timer when nil.
	pause func(ctx context.Context, d time.Duration) error

	mu sync.Mutex
	// login is the App's bot, <slug>[bot], once GitHub has said it, and
	// botID its bot's numeric user ID, once GitHub has said that (AppBot).
	login    string
	botID    int64
	installs map[Repo]installation
	// tokens are the tokens minted, kept by what they were minted for, and
	// dropped when GitHub answers 401 to one, a token in its first seconds
	// only once it has been asked again (forget, young). The lock is not held
	// across a mint: flights are the mints under way, kept as the tokens are,
	// one at a time for each installation, repository, and ask of Workflows,
	// which a call that misses while one is under way waits for and takes the
	// token of (appCredential), since the daemon's poll shares one adapter
	// across its goroutines.
	tokens  map[tokenFor]minted
	flights map[tokenFor]*flight
}

// flight is one mint under way. tok and err are written before done is
// closed and read after; stopped is true when the mint ended because its
// caller was stopped, which says nothing to a caller that was not.
type flight struct {
	done    chan struct{}
	tok     minted
	err     error
	stopped bool
}

// KeyRefusedError is the App's key refused: GitHub did not take a JSON Web
// Token it signed, or it does not parse as an RSA private key. The daemon
// stops at start on it, on a ConfigError, and on the reviewer App's
// ContentsWriteError, and on no other error of an App's: GitHub not reached,
// or not answering as it should, is said and the daemon goes on, each run
// asking again before its claim.
type KeyRefusedError struct {
	// Reason says why, and names the App and what to do; nothing of the key.
	Reason string
}

func (e *KeyRefusedError) Error() string { return e.Reason }

// ConfigError is an adapter that cannot be made from the machine's config: a
// host it does not serve, an App with no client ID, an API root that is not
// one. GitHub was never asked, and nothing but an edit of the config clears
// it, so the daemon stops at start on it as on a refused key.
type ConfigError struct {
	// Reason says what in the config is wrong and what it may be.
	Reason string
}

func (e *ConfigError) Error() string { return e.Reason }

// ContentsWriteError is saasy's reviewer found holding Contents at a level
// beyond read, or at one saasy cannot read, as GitHub says it of the App's
// registration (GET /app) or of its installation on a repository: an App
// with Contents write could merge, and its approval could count toward a
// merge, so the daemon does not start on it, as on a refused key, and no use
// of the App goes on past it.
type ContentsWriteError struct {
	// Reason names the App and what to take off; nothing of its key.
	Reason string
}

func (e *ContentsWriteError) Error() string { return e.Reason }

// installation is the App's installation that covers a repository, as GET
// /repos/{o}/{r}/installation answers it.
type installation struct {
	ID          int64  `json:"id"`
	Permissions grants `json:"permissions"`
}

// grants are an App's permissions as GitHub answers them, GET /app's or an
// installation's, each level kept as it came, so that one not of a form saasy
// reads costs the others nothing and is judged on its own.
type grants map[string]json.RawMessage

// levels are the permissions of p whose levels are strings, by name: nil
// where p is.
func (p grants) levels() map[string]string {
	if p == nil {
		return nil
	}
	out := map[string]string{}
	for name, raw := range p {
		var level *string
		if json.Unmarshal(raw, &level) == nil && level != nil {
			out[name] = *level
		}
	}
	return out
}

// tokenFor is what a minted token is kept by: the installation it was minted
// from, the one repository it was narrowed to, and whether it was asked with
// Workflows write, so that a token asked without it is never handed out for
// a publication that needs it, nor one asked with it for one that does not.
type tokenFor struct {
	installation int64
	repo         Repo
	workflows    bool
}

// minted is an installation token, when GitHub stops taking it, and when it
// was minted, by the App's clock once GitHub's answer was read.
type minted struct {
	token   runner.Secret
	expires time.Time
	at      time.Time
}

// credential is the token as a Credential hands it out.
func (m minted) credential() Credential {
	return Credential{Token: m.token, Expires: m.expires, Minted: m.at}
}

// The lives of the two tokens: a JSON Web Token is dated thirty seconds
// back, Octokit's margin, for a clock a little ahead of GitHub's, and runs
// ten minutes from that date, the most GitHub takes, so that its end is as
// far under GitHub's ceiling as its date is behind; an installation token
// runs an hour, and is minted anew when asked for within five minutes of its
// end.
const (
	jwtBack     = 30 * time.Second
	jwtLife     = 10 * time.Minute
	renewBefore = 5 * time.Minute
)

// permission is one permission an installation token is asked with, at its
// level.
type permission struct{ name, level string }

// role is one of saasy's three GitHub Apps. permissions are what each of its
// tokens is asked with, the permissions it is registered with and never more,
// in the order a message says them; workflows says whether a token of it may
// be asked with Workflows write beside them (workflowsWrite). called is what
// a message calls it, short what it calls it after "the", and token the token
// its permissions are said for; idKey is its client ID's key in the machine's
// hosts table, and keyVar the variable of its private key, beside which the
// variable with _FILE added names the key's file.
type role struct {
	permissions          []permission
	workflows            bool
	called, short, token string
	idKey, keyVar        string
}

// workflowsWrite is the permission GitHub wants of an App's token that pushes
// a commit adding, changing, or removing a file under .github/workflows/: it
// refuses such a push from a token without it.
var workflowsWrite = permission{"workflows", "write"}

var (
	// buildersApp is a run's identity: Contents write, since the branch is
	// pushed with its token, Pull requests write, and the Metadata read every
	// App has. It never asks for Workflows: a Builder's branch that touches a
	// workflow is refused at its push.
	buildersApp = role{
		permissions: []permission{{"contents", "write"}, {"pull_requests", "write"}, {"metadata", "read"}},
		called:      "GitHub App", short: "App", token: "the run's token",
		idKey: "app_client_id", keyVar: "SAASY_GITHUB_APP_KEY",
	}
	// publisherApp is the publishing App, an App of its own installed on a
	// public repository, which no run's token reaches: it pushes the
	// repository's contents and does nothing else, so its tokens are asked
	// with Contents write and the Metadata read every App has, and Workflows
	// write beside them only for a publication that needs it
	// (PublicationCredential), so that every other token cannot rewrite the
	// public repository's workflows, and a project with none registers the
	// App without it.
	publisherApp = role{
		permissions: []permission{{"contents", "write"}, {"metadata", "read"}},
		workflows:   true,
		called:      "publishing App", short: "publishing App", token: "a publication's token",
		idKey: "publisher_app_client_id", keyVar: "SAASY_GITHUB_PUBLISHER_KEY",
	}
	// reviewerApp is saasy's reviewer, an App of its own whose key the daemon
	// alone holds: it requests changes on a Builder's pull request and does
	// nothing else, so its tokens are asked with Pull requests write and the
	// Metadata read every App has, and never Contents write, with which its
	// approval could count toward a merge, nor Workflows.
	reviewerApp = role{
		permissions: []permission{{"pull_requests", "write"}, {"metadata", "read"}},
		called:      "reviewer App", short: "reviewer App", token: "the reviewer App's token",
		idKey: "reviewer_app_client_id", keyVar: "SAASY_GITHUB_REVIEWER_KEY",
	}
)

// asking is what a token of r is asked with: its permissions, and Workflows
// write after them where workflows is set and r may ask for it.
func (r role) asking(workflows bool) []permission {
	if !workflows || !r.workflows {
		return r.permissions
	}
	return append(slices.Clone(r.permissions), workflowsWrite)
}

// asked is r's permissions as a token is asked with them (asking).
func (r role) asked(workflows bool) map[string]string {
	perms := r.asking(workflows)
	out := make(map[string]string, len(perms))
	for _, p := range perms {
		out[p.name] = p.level
	}
	return out
}

// registration says what r is registered with, as the App's settings page
// names the permissions, for a message that tells a person to mend it.
func (r role) registration() string {
	if r.workflows {
		return words(r.permissions, true) + ", and " + words([]permission{workflowsWrite}, true) + " where the code holds workflow files"
	}
	return "exactly " + words(r.permissions, true)
}

// words says perms in a message: as a token is asked with them, "contents
// write and metadata read", or, capital, as the App's settings page names
// them, "Contents write and Metadata read".
func words(perms []permission, capital bool) string {
	said := make([]string, len(perms))
	for i, p := range perms {
		name := strings.ReplaceAll(p.name, "_", " ")
		if capital {
			name = strings.ToUpper(name[:1]) + name[1:]
		}
		said[i] = name + " " + p.level
	}
	if len(said) < 3 {
		return strings.Join(said, " and ")
	}
	return strings.Join(said[:len(said)-1], ", ") + ", and " + said[len(said)-1]
}

// slugRe is an App's slug as GET /app gives it.
var slugRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,99}$`)

// b64 is the encoding of a JSON Web Token's three parts.
var b64 = base64.RawURLEncoding

// jwtHeader is every JSON Web Token's header, encoded.
var jwtHeader = b64.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))

// NewGitHubApp is the adapter for github.com in app mode, as the App with
// clientID whose private key is key, over a client of its own whose
// User-Agent names saasy at version. A key that is not one PEM-encoded RSA
// private key is refused, and the refusal says nothing of it.
func NewGitHubApp(clientID string, key runner.Secret, version string) (*GitHub, error) {
	return newGitHubApp(buildersApp, clientID, key, version)
}

// NewGitHubPublisher is the adapter for github.com as the publishing App with
// clientID whose private key is key, made by a command that publishes and by
// nothing else: an App of its own, whose every token is minted for the one
// repository asked for, with Contents write and Metadata read, and Workflows
// write beside them only where its caller asks (PublicationCredential). A key
// that is not one PEM-encoded RSA private key is refused, and the refusal
// says nothing of it.
func NewGitHubPublisher(clientID string, key runner.Secret, version string) (*GitHub, error) {
	return newGitHubApp(publisherApp, clientID, key, version)
}

// newGitHubApp is the adapter for github.com as the App of role r.
func newGitHubApp(r role, clientID string, key runner.Secret, version string) (*GitHub, error) {
	app, err := newAppAs(r, clientID, key)
	if err != nil {
		return nil, err
	}
	client, err := NewClient(GitHubAPI, version)
	if err != nil {
		return nil, &ConfigError{Reason: err.Error()}
	}
	return &GitHub{Client: client, App: app}, nil
}

// newAppAs is the App of role r with clientID and key.
func newAppAs(r role, clientID string, key runner.Secret) (*App, error) {
	if clientID == "" {
		return nil, &ConfigError{Reason: fmt.Sprintf("a %s is named by its client ID, and none was given: set %s on the host's table", r.called, r.idKey)}
	}
	k, err := ParseAppKey(key)
	if err != nil {
		return nil, &KeyRefusedError{Reason: fmt.Sprintf("the private key of the %s with client ID %s: %s", r.called, clientID, err)}
	}
	return &App{ClientID: clientID, key: k, role: r}, nil
}

// Format prints the App by its client ID, which is no secret, and nothing of
// its key or the tokens it keeps, under every verb.
func (a *App) Format(f fmt.State, verb rune) {
	if a == nil {
		fmt.Fprint(f, "<nil>")
		return
	}
	fmt.Fprintf(f, "%s %s %s", a.role.called, a.ClientID, redacted)
}

// ParseAppKey reads a GitHub App's private key: one unencrypted PEM block and
// nothing else, holding an RSA private key in PKCS#1 (RSA PRIVATE KEY, as the
// App's settings page gives it) or PKCS#8 (PRIVATE KEY). The error says
// nothing of the key.
func ParseAppKey(key runner.Secret) (*rsa.PrivateKey, error) {
	block, rest := pem.Decode([]byte(key.Reveal()))
	if block == nil || len(block.Headers) > 0 || strings.TrimSpace(string(rest)) != "" {
		return nil, errors.New("it is not one unencrypted PEM block and nothing else")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
			return k, nil
		}
	case "PRIVATE KEY":
		if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if rk, ok := k.(*rsa.PrivateKey); ok {
				return rk, nil
			}
		}
	}
	return nil, errors.New("its PEM block does not parse as an RSA private key")
}

func (a *App) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// name names the App for a message: by its client ID, and by its bot once
// GitHub has said it.
func (a *App) name() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.login != "" {
		return fmt.Sprintf("the %s %s (client ID %s)", a.role.called, a.login, a.ClientID)
	}
	return "the " + a.role.called + " with client ID " + a.ClientID
}

// jwt is a JSON Web Token for the App: RS256 over the key, iss the client ID,
// iat thirty seconds back, exp ten minutes after iat. One is signed for each
// call that carries one, and none is kept.
func (a *App) jwt() (runner.Secret, error) {
	issued := a.clock().Add(-jwtBack)
	claims, err := json.Marshal(struct {
		IssuedAt  int64  `json:"iat"`
		ExpiresAt int64  `json:"exp"`
		Issuer    string `json:"iss"`
	}{issued.Unix(), issued.Add(jwtLife).Unix(), a.ClientID})
	if err != nil {
		return "", err
	}
	signed := jwtHeader + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("signing a JSON Web Token for %s: %w", a.name(), err)
	}
	return runner.Secret(signed + "." + b64.EncodeToString(sig)), nil
}

// keyRefused says that GitHub did not take a JSON Web Token the key signed.
func (a *App) keyRefused(res *Response) error {
	return &KeyRefusedError{Reason: fmt.Sprintf("GitHub did not take the JSON Web Token signed with the private key of %s (401: %s): the key is not this App's, or it was deleted on the App's settings page, or this machine's clock is off by more than half a minute. Give %s, or the file %s_FILE names, a key the App's settings page made", a.name(), apiMessage(res.Body), a.role.keyVar, a.role.keyVar)}
}

// asApp makes one request as the App itself, with a JSON Web Token.
func (g *GitHub) asApp(ctx context.Context, method, path string, body []byte) (*Response, error) {
	jwt, err := g.App.jwt()
	if err != nil {
		return nil, err
	}
	return g.request(ctx, method, path, nil, jsonAccept, jwt, body)
}

// AppLogin is the App's bot, <slug>[bot], asked of GET /app with a JSON Web
// Token the first time and kept: the daemon asks it at start, so a key
// GitHub refuses stops the daemon there.
func (g *GitHub) AppLogin(ctx context.Context) (string, error) {
	switch {
	case g.App == nil:
		return "", errors.New("the GitHub adapter is in token mode: it has no App to ask about")
	case g.Client == nil:
		return "", errors.New("the GitHub adapter was made with no HTTP client: NewGitHubApp makes it with one")
	}
	a := g.App
	a.mu.Lock()
	login := a.login
	a.mu.Unlock()
	if login != "" {
		return login, nil
	}
	app, err := g.askApp(ctx)
	if err != nil {
		return "", err
	}
	return app.slug + "[bot]", nil
}

// appAnswer is GET /app as the App asked it of itself: its slug, and the
// permissions GitHub says it is registered with, nil where the answer gives
// them as no object.
type appAnswer struct {
	slug        string
	permissions grants
}

// askApp asks GitHub about the App, GET /app with a JSON Web Token, every
// time, and keeps its bot's login (AppLogin). The answer's slug and its
// permissions are each read apart from the other: a form of the permissions
// saasy does not read costs the login nothing, and a slug saasy does not read
// is an error that still answers the permissions, so that a caller judging
// them (GitHubReviewer.AtStart) judges them first.
func (g *GitHub) askApp(ctx context.Context) (appAnswer, error) {
	a := g.App
	res, err := g.asApp(ctx, "GET", "app", nil)
	switch {
	case err != nil:
		return appAnswer{}, fmt.Errorf("asking GitHub about %s: %w", a.name(), err)
	case res.Status == 401:
		return appAnswer{}, a.keyRefused(res)
	case res.Status != 200 || res.Cut:
		return appAnswer{}, fmt.Errorf("asking GitHub about %s: GET /app answered %s", a.name(), answered(res))
	}
	noSlug := fmt.Errorf("asking GitHub about %s: GET /app answered 200 with no slug saasy can read", a.name())
	var app struct {
		Slug        json.RawMessage `json:"slug"`
		Permissions json.RawMessage `json:"permissions"`
	}
	if json.Unmarshal(res.Body, &app) != nil {
		return appAnswer{}, noSlug
	}
	var permissions grants
	if json.Unmarshal(app.Permissions, &permissions) != nil {
		permissions = nil
	}
	var slug string
	if json.Unmarshal(app.Slug, &slug) != nil || !slugRe.MatchString(slug) {
		return appAnswer{permissions: permissions}, noSlug
	}
	a.mu.Lock()
	a.login = slug + "[bot]"
	a.mu.Unlock()
	return appAnswer{slug: slug, permissions: permissions}, nil
}

// Bot is an App's bot as a commit names its author and committer: its login,
// <slug>[bot], and the email GitHub ties to that user,
// <id>+<slug>[bot]@users.noreply.github.com, by its numeric ID.
type Bot struct {
	Name  string
	Email string
}

// AppBot is the App's bot for a commit: its login (AppLogin), and its user's
// numeric ID, asked of GET /users/<slug>[bot] the first time and kept with
// the App as its login is. The user is public, and is asked with no token at
// all: the App's own JSON Web Token is for the App's own endpoints, and no
// installation's token is minted to read it. An answer that is not that bot,
// a user of type Bot whose login is the App's and whose ID is a number above
// zero, is refused.
func (g *GitHub) AppBot(ctx context.Context) (Bot, error) {
	login, id, err := g.botUser(ctx)
	if err != nil {
		return Bot{}, err
	}
	return Bot{Name: login, Email: strconv.FormatInt(id, 10) + "+" + login + "@users.noreply.github.com"}, nil
}

// botUser is the App's bot's login (AppLogin) and its user's numeric ID, as
// AppBot asks and keeps them.
func (g *GitHub) botUser(ctx context.Context) (string, int64, error) {
	login, err := g.AppLogin(ctx)
	if err != nil {
		return "", 0, err
	}
	a := g.App
	a.mu.Lock()
	id := a.botID
	a.mu.Unlock()
	if id == 0 {
		// The brackets of the login escaped, as a path's segment takes them.
		path := "users/" + strings.TrimSuffix(login, "[bot]") + "%5Bbot%5D"
		res, err := g.request(ctx, "GET", path, nil, jsonAccept, "", nil)
		switch {
		case err != nil:
			return "", 0, fmt.Errorf("asking GitHub for the user of %s: %w", a.name(), err)
		case res.Status != 200 || res.Cut:
			return "", 0, fmt.Errorf("asking GitHub for the user of %s: GET /users/%s answered %s", a.name(), login, answered(res))
		}
		var user struct {
			Login string `json:"login"`
			ID    int64  `json:"id"`
			Type  string `json:"type"`
		}
		if err := json.Unmarshal(res.Body, &user); err != nil || user.ID <= 0 || user.Type != "Bot" || !strings.EqualFold(user.Login, login) {
			return "", 0, fmt.Errorf("asking GitHub for the user of %s: GET /users/%s answered 200 with no bot user of that login and an ID saasy can read", a.name(), login)
		}
		id = user.ID
		a.mu.Lock()
		a.botID = id
		a.mu.Unlock()
	}
	return login, id, nil
}

// appIdentity is the App's bot: refused when GitHub does not take the key or
// the App is not installed on repo. The installation is looked up afresh, and
// kept for the tokens.
func (g *GitHub) appIdentity(ctx context.Context, repo Repo) (Identity, error) {
	login, err := g.AppLogin(ctx)
	if err != nil {
		return Identity{}, err
	}
	if _, err := g.installation(ctx, repo); err != nil {
		return Identity{}, err
	}
	return Identity{Mode: config.IdentityApp, Login: login}, nil
}

// installation looks up the App's installation that covers repo, and keeps
// it for the tokens.
func (g *GitHub) installation(ctx context.Context, repo Repo) (installation, error) {
	a := g.App
	res, err := g.asApp(ctx, "GET", "repos/"+repo.String()+"/installation", nil)
	switch {
	case err != nil:
		return installation{}, fmt.Errorf("asking GitHub for the installation of %s on %s: %w", a.name(), repo, err)
	case res.Status == 401:
		return installation{}, a.keyRefused(res)
	case res.Status == 404:
		return installation{}, fmt.Errorf("%s is not installed on %s (GitHub answered 404: %s): install it from the App's settings page (Install App) on the account %s, with %s among the repositories it may reach, then run again", a.name(), repo, said(res), repo.Owner, repo.Name)
	case res.Status != 200 || res.Cut:
		return installation{}, fmt.Errorf("asking GitHub for the installation of %s on %s: it answered %s", a.name(), repo, answered(res))
	}
	var inst installation
	if err := json.Unmarshal(res.Body, &inst); err != nil || inst.ID <= 0 {
		return installation{}, fmt.Errorf("asking GitHub for the installation of %s on %s: it answered 200 with no installation saasy can read", a.name(), repo)
	}
	a.mu.Lock()
	if a.installs == nil {
		a.installs = map[Repo]installation{}
	}
	a.installs[repo] = inst
	a.mu.Unlock()
	return inst, nil
}

// appCredential is an installation token for repo alone, asked with Workflows
// write beside the App's own permissions where workflows is set: the one kept
// while it has more than five minutes to run, or else one minted now from the
// installation that covers repo, and kept in its place. A call that misses
// while another mints for the same installation, repository, and permissions
// waits for that mint and takes its token or its error, so calls that miss at
// once mint once; it mints itself only when that mint was stopped with its
// own caller.
func (g *GitHub) appCredential(ctx context.Context, repo Repo, workflows bool) (Credential, error) {
	a := g.App
	a.mu.Lock()
	inst, known := a.installs[repo]
	a.mu.Unlock()
	if !known {
		var err error
		if inst, err = g.installation(ctx, repo); err != nil {
			return Credential{}, err
		}
	}
	key := tokenFor{inst.ID, repo, workflows}
	for {
		a.mu.Lock()
		if kept, ok := a.tokens[key]; ok && a.clock().Before(kept.expires.Add(-renewBefore)) {
			a.mu.Unlock()
			return kept.credential(), nil
		}
		f, under := a.flights[key]
		if !under {
			f = &flight{done: make(chan struct{})}
			if a.flights == nil {
				a.flights = map[tokenFor]*flight{}
			}
			a.flights[key] = f
		}
		a.mu.Unlock()
		if under {
			select {
			case <-f.done:
			case <-ctx.Done():
				return Credential{}, fmt.Errorf("waiting for a token of %s for %s: %w", a.name(), repo, ctx.Err())
			}
			if f.stopped && ctx.Err() == nil {
				continue
			}
		} else {
			f.tok, f.err = g.mint(ctx, repo, inst, workflows)
			f.stopped = f.err != nil && ctx.Err() != nil
			a.mu.Lock()
			delete(a.flights, key)
			if f.err == nil {
				if a.tokens == nil {
					a.tokens = map[tokenFor]minted{}
				}
				a.tokens[key] = f.tok
			}
			a.mu.Unlock()
			close(f.done)
		}
		if f.err != nil {
			return Credential{}, f.err
		}
		return f.tok.credential(), nil
	}
}

// A token GitHub has just minted may be refused for a short while, until
// every server of GitHub's has it: a 401 to a kept token under newWithin old
// is asked again with that same token after each of newTokenWaits in turn,
// and only then believed and the token dropped (request, forget), since a
// token minted again would be as new.
const newWithin = 5 * time.Second

var newTokenWaits = []time.Duration{time.Second, 2 * time.Second, 3 * time.Second}

// young reports whether token is a token the App keeps and minted under
// newWithin ago. A JSON Web Token is never kept, so its 401 is never asked
// again.
func (a *App) young(token runner.Secret) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, m := range a.tokens {
		if m.token == token {
			return a.clock().Sub(m.at) < newWithin
		}
	}
	return false
}

// wait waits d, or until ctx ends (pause).
func (a *App) wait(ctx context.Context, d time.Duration) error {
	if a.pause != nil {
		return a.pause(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// forget drops the kept token that is token, and the installation it was
// minted from: GitHub answered 401 to a request made with it, past its first
// seconds or on every try of them (young), so it was revoked or the
// installation changed, and the next ask of that token's kind looks the
// installation up and mints anew. A token of the same repository kept for
// the other ask of Workflows is not dropped: an ask of it may still hand it
// out, until GitHub refuses it in turn. A JSON Web Token is never kept, so its 401
// drops nothing and stays the key's refusal (KeyRefusedError).
func (a *App) forget(token runner.Secret) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, m := range a.tokens {
		if m.token == token {
			delete(a.tokens, key)
			if a.installs[key.repo].ID == key.installation {
				delete(a.installs, key.repo)
			}
		}
	}
}

// mint asks GitHub for a token of inst narrowed to repo and to the App's own
// permissions, so that it is never wider than the one repository and what its
// caller needs: the Builders' App's three; the publishing App's two, and
// Workflows write beside them where workflows is set; the reviewer's two.
func (g *GitHub) mint(ctx context.Context, repo Repo, inst installation, workflows bool) (minted, error) {
	a := g.App
	body, err := json.Marshal(map[string]any{"repositories": []string{repo.Name}, "permissions": a.role.asked(workflows)})
	if err != nil {
		return minted{}, err
	}
	path := "app/installations/" + strconv.FormatInt(inst.ID, 10) + "/access_tokens"
	what := fmt.Sprintf("minting a token of %s for %s", a.name(), repo)
	res, err := g.asApp(ctx, "POST", path, body)
	switch {
	case err != nil:
		return minted{}, fmt.Errorf("%s: %w", what, err)
	case res.Status == 401:
		return minted{}, a.keyRefused(res)
	case res.Status == 422:
		return minted{}, fmt.Errorf("%s: %s", what, short(a.role, workflows, inst, res))
	case res.Status == 404:
		a.mu.Lock()
		delete(a.installs, repo)
		a.mu.Unlock()
		return minted{}, fmt.Errorf("%s: GitHub answered 404 (%s) for its installation %d: the App was uninstalled from %s, or %s taken from it, since saasy looked it up", what, said(res), inst.ID, repo.Owner, repo.Name)
	case res.Status == 403:
		// Suspended only when GitHub's message says so: a 403 has other causes.
		is := "is suspended"
		if !strings.Contains(strings.ToLower(apiMessage(res.Body)), "suspended") {
			is = "may be suspended, or GitHub refused the token for the reason its message gives"
		}
		return minted{}, fmt.Errorf("%s: GitHub answered %s for its installation %d: the installation %s. Unsuspend it on the installation settings of the account %s (its installed GitHub Apps, Configure on the App), then run again", what, unrepeated(res), inst.ID, is, repo.Owner)
	case res.Status != 201 || res.Cut:
		return minted{}, fmt.Errorf("%s: POST /%s answered %s", what, path, unrepeated(res))
	}
	var made struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	// The token goes into a header: nothing in it but printable ASCII.
	if err := json.Unmarshal(res.Body, &made); err != nil || len(made.Token) < 20 || made.ExpiresAt.IsZero() ||
		strings.ContainsFunc(made.Token, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
		return minted{}, fmt.Errorf("%s: GitHub answered 201 with no token and end saasy can read", what)
	}
	return minted{token: runner.Secret(made.Token), expires: made.ExpiresAt, at: a.clock()}, nil
}

// short says, for a token GitHub would not mint (422), which permission the
// installation lacks of those the token of an App of role r was asked with,
// Workflows write among them where workflows is set, from what the
// installation said it holds: the App's registration is short of it, and it
// names what the App is registered with. Where the installation said it holds
// every one of them, it names the permissions the token was asked with alone.
func short(r role, workflows bool, inst installation, res *Response) string {
	rank := map[string]int{"read": 1, "write": 2, "admin": 3}
	asked, holds := r.asked(workflows), inst.Permissions.levels()
	var lacks []string
	for _, name := range slices.Sorted(maps.Keys(asked)) {
		want, has := asked[name], holds[name]
		if rank[has] < rank[want] {
			if has == "" {
				has = "none"
			}
			lacks = append(lacks, fmt.Sprintf("%s: %s (it holds %s)", name, want, clip(has)))
		}
	}
	if len(lacks) == 0 {
		return fmt.Sprintf("GitHub answered 422 (%s) to a token asked with %s: the %s's registration may be short of one of them", said(res), words(r.asking(workflows), false), r.short)
	}
	token := r.token
	if workflows && r.workflows {
		token += " for a publication that adds, changes, or removes a file under .github/workflows/"
	}
	return fmt.Sprintf("GitHub answered 422 (%s): the %s's registration is short of %s, which %s is asked with. The %s holds %s: add what is missing on the App's settings page, under Permissions, and accept the new permissions on its installation", said(res), r.short, strings.Join(lacks, " and "), token, r.short, r.registration())
}

// answered says, in one line, what an answer that is not the one wanted
// held: its status and its message, or that it was cut.
func answered(res *Response) string {
	if res.Cut {
		return fmt.Sprintf("%d, and %s", res.Status, res.Note())
	}
	return fmt.Sprintf("%d (%s)", res.Status, said(res))
}

// unrepeated is answered for the token endpoint, which never repeats the
// body: a 2xx other than 201 can carry a token. It says the message GitHub
// put in the body when the body reads as one, and else only that there was
// a body.
func unrepeated(res *Response) string {
	if res.Cut {
		return fmt.Sprintf("%d, and %s", res.Status, res.Note())
	}
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(res.Body, &e) == nil && e.Message != "" {
		return fmt.Sprintf("%d (%s)", res.Status, clip(e.Message))
	}
	return fmt.Sprintf("%d, with a body saasy does not repeat", res.Status)
}

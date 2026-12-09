package codehost

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

var hall = Repo{Host: "github.com", Owner: "saasyville", Name: "example"}

// onHost is the adapter with token, against a test host that answers each
// request with answer.
func onHost(t *testing.T, token runner.Secret, answer http.HandlerFunc) (*GitHub, *testHost) {
	t.Helper()
	h := newTestHost(t, answer)
	return &GitHub{Client: h.client(t), Token: token}, h
}

// asIs is the credential a token-mode adapter hands out: its token, as it
// stands when the call is made.
func asIs(g *GitHub) Credential { return Credential{Token: g.Token} }

// replay answers with a recorded answer as the adapter's tests recorded
// them from gh: a status line, the headers, an empty line, the body. An
// empty one is no answer at all: the connection is closed.
func replay(t *testing.T, w http.ResponseWriter, recorded string) {
	if recorded == "" {
		noAnswer(w)
		return
	}
	r := textproto.NewReader(bufio.NewReader(strings.NewReader(recorded)))
	line, err := r.ReadLine()
	fields := strings.Fields(line)
	if err != nil || len(fields) < 2 {
		t.Errorf("not a recorded answer: %q", recorded)
		noAnswer(w)
		return
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Errorf("not a recorded answer: %q", recorded)
		noAnswer(w)
		return
	}
	header, err := r.ReadMIMEHeader()
	if err != nil && err != io.EOF {
		t.Errorf("the headers of %q: %v", recorded, err)
	}
	body, _ := io.ReadAll(r.R)
	for name, values := range header {
		w.Header()[name] = values
	}
	w.WriteHeader(status)
	w.Write(body)
}

func TestParseRemote(t *testing.T) {
	for remote, want := range map[string]Repo{
		"git@github.com:saasyville/example.git":       hall,
		"git@github.com:saasyville/example":           hall,
		"ssh://git@github.com/saasyville/example.git": hall,
		"https://github.com/saasyville/example":       hall,
		"https://github.com/saasyville/example.git/":  hall,
		"https://GitHub.com/saasyville/example":       hall,
		"ssh://git@github.com:22/saasyville/example":  hall,
		"git@ghe.example.com:team/api.git":            {Host: "ghe.example.com", Owner: "team", Name: "api"},
	} {
		got, err := ParseRemote(remote)
		if err != nil || got != want {
			t.Errorf("ParseRemote(%q) = %+v, %v; want %+v", remote, got, err, want)
		}
	}
	for _, remote := range []string{
		"/srv/git/api.git", "../api", "", "file:///srv/git/api.git",
		"git@github.com:example.git", "https://github.com/a/b/c",
		"https://github.com/-bad/repo", "https://github.com/owner/..", "git@github.com:owner/re po",
	} {
		if got, err := ParseRemote(remote); err == nil {
			t.Errorf("ParseRemote(%q) = %+v, want a refusal", remote, got)
		}
	}
}

func TestOpenPRSendsTheRequestInItsBodyAndNothingOfItInThePath(t *testing.T) {
	g, host := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
		replay(t, w, "HTTP/2.0 201 Created\r\nContent-Type: application/json\r\n\r\n"+
			`{"number": 41, "html_url": "https://github.com/saasyville/example/pull/41"}`)
	})
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	t.Setenv("GITHUB_TOKEN", "the-users-own")
	t.Setenv("GH_TOKEN", "the-environments-own")
	title, body := "--title that starts like a flag (ex-3f9a1c2)", "## Summary\n\n$(touch /tmp/x) `backticks` and a --flag\n"
	got, err := g.OpenPR(context.Background(), asIs(g), PullRequest{
		Repo: hall, Head: "agent/example/ex-3f9a1c2-add-a-thing", Base: "main", Title: title, Body: body,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != 41 || got.URL != "https://github.com/saasyville/example/pull/41" {
		t.Errorf("got %+v", got)
	}

	sent := host.asked()
	if len(sent) != 1 {
		t.Fatalf("the host was asked %d times", len(sent))
	}
	a := sent[0]
	if a.Method != "POST" || a.Path != "/repos/saasyville/example/pulls" || a.Query != "" {
		t.Errorf("the request was %s %s?%s, want POST /repos/saasyville/example/pulls", a.Method, a.Path, a.Query)
	}
	if a.Header.Get("Accept") != "application/vnd.github+json" || a.Header.Get("X-GitHub-Api-Version") != "2022-11-28" || a.Header.Get("Content-Type") != "application/json" {
		t.Errorf("the request's headers: %v", a.Header)
	}
	var fields map[string]string
	if err := json.Unmarshal(a.Body, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["title"] != title || fields["body"] != body || fields["head"] != "agent/example/ex-3f9a1c2-add-a-thing" || fields["base"] != "main" {
		t.Errorf("request body: %+v", fields)
	}

	// The token it was handed, and nothing else of saasy's environment: no
	// header but these, none of them holding the environment's own token or
	// the agent's socket, and no cookie or stored login.
	if auth := a.Header.Get("Authorization"); auth != "Bearer tok-123" {
		t.Errorf("Authorization = %q", auth)
	}
	for name, values := range a.Header {
		switch name {
		case "Accept", "Accept-Encoding", "Authorization", "Content-Length", "Content-Type", "User-Agent", "X-Github-Api-Version":
		default:
			t.Errorf("the request carried %s: %q; it gets the token and nothing else of saasy's environment", name, values)
		}
		for _, v := range values {
			for _, never := range []string{"the-users-own", "the-environments-own", "/tmp/agent.sock"} {
				if strings.Contains(v, never) {
					t.Errorf("the request's %s holds %q from saasy's environment", name, never)
				}
			}
		}
	}
}

func TestOpenPRRefusals(t *testing.T) {
	ok := "HTTP/2.0 201 Created\r\n\r\n"
	pr := PullRequest{Repo: hall, Head: "agent/example/ex-3f9a1c2", Base: "main", Title: "t", Body: "b"}
	for _, c := range []struct {
		name   string
		answer string
		edit   func(*GitHub, *PullRequest)
		want   string
	}{
		{"already exists", "HTTP/2.0 422 Unprocessable Entity\r\n\r\n" + `{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","message":"A pull request already exists for saasyville:agent/x."}]}`, nil, "the host answered 422, that a pull request is open for the head already"},
		{"forbidden", "HTTP/2.0 403 Forbidden\r\n\r\n" + `{"message":"Resource not accessible by personal access token"}`, nil, "GitHub answered 403: Resource not accessible"},
		{"no answer", "", nil, "gave no answer"},
		{"a url of another repository", ok + `{"number": 7, "html_url": "https://github.com/someone/else/pull/7"}`, nil, "not a pull request of this repository"},
		{"a url that is not the number's", ok + `{"number": 7, "html_url": "https://github.com/saasyville/example/pull/8"}`, nil, "not a pull request of this repository"},
		{"not json", ok + "<html>", nil, "does not read as a pull request"},
		{"no token", ok, func(g *GitHub, _ *PullRequest) { g.Token = "" }, "no GitHub token"},
		{"another host", ok, func(_ *GitHub, p *PullRequest) { p.Repo.Host = "ghe.example.com" }, "github.com only"},
		{"a head that is not a branch name", ok, func(_ *GitHub, p *PullRequest) { p.Head = "--delete" }, "plain branch names"},
		{"a head with two dots", ok, func(_ *GitHub, p *PullRequest) { p.Head = "a/../b" }, "plain branch names"},
		{"an empty title", ok, func(_ *GitHub, p *PullRequest) { p.Title = " " }, "title is empty"},
		{"a body past the limit", ok, func(_ *GitHub, p *PullRequest) { p.Body = strings.Repeat("é", MaxBody+1) }, "at most 65536"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, _ := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) { replay(t, w, c.answer) })
			p := pr
			if c.edit != nil {
				c.edit(g, &p)
			}
			_, err := g.OpenPR(context.Background(), asIs(g), p)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one naming %q", err, c.want)
			}
			if strings.Contains(err.Error(), "tok-123") {
				t.Errorf("the token is in the error: %v", err)
			}
		})
	}
}

// A host that cannot be reached is no answer, as a missing gh was.
func TestOpenPRWithNoRouteToTheHost(t *testing.T) {
	g, host := onHost(t, "tok", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201) })
	host.Unplug()
	_, err := g.OpenPR(context.Background(), asIs(g), PullRequest{Repo: hall, Head: "agent/a/ex-3f9a1c2", Base: "main", Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "POST /repos/saasyville/example/pulls gave no answer") {
		t.Fatalf("err = %v", err)
	}
}

// protectionHost is the adapter against a host that answers the two
// protection requests, each with its own recorded answer.
func protectionHost(t *testing.T, rules, classic string) *GitHub {
	return protectionHostWithBranch(t, rules, classic, "")
}

// protectionHostWithBranch also answers the request for the branch itself;
// with no text for it, that request gets no answer, as any other does.
func protectionHostWithBranch(t *testing.T, rules, classic, branch string) *GitHub {
	t.Helper()
	g, _ := onHost(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/repos/saasyville/example/rules/branches/main":
			replay(t, w, rules)
		case "/repos/saasyville/example/branches/main/protection":
			replay(t, w, classic)
		case "/repos/saasyville/example/branches/main":
			replay(t, w, branch)
		default:
			noAnswer(w)
		}
	})
	return g
}

func TestMissingProtectionIsAWarningNotAFailure(t *testing.T) {
	const (
		head         = "HTTP/2.0 200 OK\r\n\r\n"
		notProtected = "HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Branch not protected","status":"404"}`
		forbidden    = "HTTP/2.0 403 Forbidden\r\n\r\n" + `{"message":"Resource not accessible by personal access token"}`
	)
	for _, c := range []struct {
		name, rules, classic string
		pr, force            bool
		warnings             []string
	}{
		{"rulesets hold both", head + `[{"type":"deletion"},{"type":"pull_request","ruleset_id":1},{"type":"non_fast_forward"}]`, "HTTP/2.0 500 x\r\n\r\n", true, true, nil},
		{"nothing set", head + `[]`, notProtected, false, false,
			[]string{"main of saasyville/example was not found to require a pull request", "main of saasyville/example was not found to refuse a force push"}},
		{"classic protection holds both", head + `[]`, head + `{"required_pull_request_reviews":{"required_approving_review_count":1},"allow_force_pushes":{"enabled":false}}`, true, true, nil},
		{"classic protection without reviews and with force pushes", head + `[]`, head + `{"required_pull_request_reviews":null,"allow_force_pushes":{"enabled":true}}`, false, false,
			[]string{"require a pull request", "refuse a force push"}},
		{"one from each", head + `[{"type":"pull_request"}]`, head + `{"allow_force_pushes":{"enabled":false}}`, true, true, nil},
		{"classic unreadable", head + `[{"type":"pull_request"}]`, forbidden, true, false,
			// What could not be read is not stated as a fact about the branch.
			[]string{"was not found to refuse a force push, and its branch protection could not be read with this token (GitHub answered 403: Resource not accessible by personal access token), so a rule may exist that saasy cannot see. If none does, its history can be rewritten"}},
		{"rulesets unreadable", "HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Not Found"}`, notProtected, false, false,
			[]string{"its rulesets could not be read (GitHub answered 404: Not Found)", "its rulesets could not be read"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := protectionHost(t, c.rules, c.classic)
			p, err := g.CheckRule(context.Background(), hall, "main")
			if err != nil {
				t.Fatalf("a branch without protection must not fail the check: %v", err)
			}
			// A user's token is never held, whatever the rules.
			if p.State != RuleNotHeld || !strings.Contains(p.Reason, "a user's own token may do whatever its user may") || len(p.Lines()) != len(p.Warnings)+1 {
				t.Errorf("in token mode: %q, %q", p.State, p.Reason)
			}
			if p.PullRequest != c.pr || p.NoForcePush != c.force {
				t.Errorf("pull request %v, no force push %v; want %v, %v", p.PullRequest, p.NoForcePush, c.pr, c.force)
			}
			if len(p.Warnings) != len(c.warnings) {
				t.Fatalf("warnings = %q, want %d", p.Warnings, len(c.warnings))
			}
			for i, want := range c.warnings {
				if !strings.Contains(p.Warnings[i], want) {
					t.Errorf("warning %d = %q, want it to hold %q", i, p.Warnings[i], want)
				}
			}
		})
	}
}

// A protected branch whose rules this token may not read is said to be
// protected, in one warning, and never that whoever can push can change it
// directly, which GitHub may be refusing exactly.
func TestAProtectedBranchWhoseRulesCannotBeReadIsSaidToBeProtected(t *testing.T) {
	const (
		head      = "HTTP/2.0 200 OK\r\n\r\n"
		forbidden = "HTTP/2.0 403 Forbidden\r\n\r\n" + `{"message":"Resource not accessible by personal access token"}`
		unread    = "its branch protection could not be read with this token (GitHub answered 403: Resource not accessible by personal access token)"
	)
	for _, c := range []struct {
		name, rules, branch string
		pr, protected       bool
		warnings            []string
	}{
		{"protected, nothing readable", head + `[]`, head + `{"name":"main","protected":true,"protection":{"enabled":true}}`, false, true,
			[]string{"main of saasyville/example is protected, but whether it requires a pull request and refuses a force push could not be confirmed: " + unread}},
		{"protected, one rule in a ruleset", head + `[{"type":"pull_request"}]`, head + `{"name":"main","protected":true}`, true, true,
			[]string{"is protected, but whether it refuses a force push could not be confirmed: " + unread}},
		{"not protected, says the branch", head + `[]`, head + `{"name":"main","protected":false}`, false, false,
			[]string{"was not found to require a pull request", "was not found to refuse a force push"}},
		{"the branch cannot be read either", head + `[]`, "HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Not Found"}`, false, false,
			[]string{"was not found to require a pull request", "so a rule may exist that saasy cannot see"}},
		{"an answer that is not a branch", head + `[]`, head + `<html>`, false, false,
			[]string{"was not found to require a pull request", "was not found to refuse a force push"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := protectionHostWithBranch(t, c.rules, forbidden, c.branch)
			p, err := g.CheckRule(context.Background(), hall, "main")
			if err != nil {
				t.Fatalf("CheckProtection: %v", err)
			}
			if p.PullRequest != c.pr || p.NoForcePush || p.Protected != c.protected {
				t.Errorf("pull request %v, no force push %v, protected %v", p.PullRequest, p.NoForcePush, p.Protected)
			}
			if len(p.Warnings) != len(c.warnings) {
				t.Fatalf("warnings = %q, want %d", p.Warnings, len(c.warnings))
			}
			for i, want := range c.warnings {
				if !strings.Contains(p.Warnings[i], want) {
					t.Errorf("warning %d = %q, want it to hold %q", i, p.Warnings[i], want)
				}
			}
		})
	}
	// With both rules read, the branch is not asked.
	g := protectionHostWithBranch(t, head+`[{"type":"pull_request"},{"type":"non_fast_forward"}]`, forbidden, head+`{"protected":true}`)
	if p, err := g.CheckRule(context.Background(), hall, "main"); err != nil || len(p.Warnings) != 0 || p.Protected {
		t.Errorf("rules that were read need no more: %+v, %v", p, err)
	}
}

// In token mode a branch that says it is not protected has no classic
// protection, so a refused read of it leaves nothing unread and the lines are
// the plain two, with no rule that saasy cannot see; the rulesets' own line
// stays when they were refused. A protected branch is as it was.
func TestATokensRefusedProtectionIsNotUnreadOnABranchNotProtected(t *testing.T) {
	const (
		head      = "HTTP/2.0 200 OK\r\n\r\n"
		forbidden = "HTTP/2.0 403 Forbidden\r\n\r\n" + `{"message":"Resource not accessible by personal access token"}`
		refused   = "(GitHub answered 403: Resource not accessible by personal access token)"
	)
	for _, c := range []struct {
		name, rules, branch string
		protected           bool
		warnings            []string
	}{
		{"not protected", head + `[]`, head + `{"name":"main","protected":false}`, false, []string{
			"main of saasyville/example was not found to require a pull request: whoever can push can change it directly, and nothing reaches it through review alone",
			"main of saasyville/example was not found to refuse a force push: its history can be rewritten"}},
		{"not protected, the rulesets refused", forbidden, head + `{"protected":false}`, false, []string{
			"main of saasyville/example was not found to require a pull request, and its rulesets could not be read " + refused + ", so a rule may exist that saasy cannot see. If none does, whoever can push can change it directly, and nothing reaches it through review alone",
			"main of saasyville/example was not found to refuse a force push, and its rulesets could not be read " + refused + ", so a rule may exist that saasy cannot see. If none does, its history can be rewritten"}},
		{"protected", head + `[]`, head + `{"name":"main","protected":true}`, true, []string{
			"main of saasyville/example is protected, but whether it requires a pull request and refuses a force push could not be confirmed: its branch protection could not be read with this token " + refused}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, err := protectionHostWithBranch(t, c.rules, forbidden, c.branch).CheckRule(t.Context(), hall, "main")
			if err != nil || p.State != RuleNotHeld || p.Protected != c.protected || !reflect.DeepEqual(p.Warnings, c.warnings) {
				t.Errorf("%+v, %v;\nwant the warnings %q", p, err, c.warnings)
			}
		})
	}
}

// The run command asks for the repository before it claims a ticket: only a
// 200 lets the run go on. Refused in token mode, it says what the token needs
// of the repository: the push carries GH_TOKEN, so a token that may not write
// the repository's contents pays a whole session and fails at the push.
func TestCheckAccessRefusesATokenThatCannotSeeTheRepository(t *testing.T) {
	const needs = "A fine-grained token names the repositories it covers, and the run needs Contents write of it on this one, since the branch is pushed with it, and Pull requests write (a classic token: the repo scope)"
	for name, c := range map[string]struct{ answer, want string }{
		"the repository is seen":       {"HTTP/2.0 200 OK\r\n\r\n" + `{"full_name":"saasyville/example"}`, ""},
		"a token GitHub refuses":       {"HTTP/2.0 401 Unauthorized\r\n\r\n" + `{"message":"Bad credentials"}`, "did not accept the token (401: Bad credentials)"},
		"a repository it cannot see":   {"HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Not Found"}`, "it answered 404 (Not Found): the repository is not there, or GH_TOKEN may not see it. " + needs},
		"a token with no right to ask": {"HTTP/2.0 403 Forbidden\r\n\r\n" + `{"message":"Resource not accessible by personal access token"}`, "it answered 403 (Resource not accessible by personal access token): the repository is not there, or GH_TOKEN may not see it. " + needs},
	} {
		t.Run(name, func(t *testing.T) {
			g, host := onHost(t, "tok", func(w http.ResponseWriter, _ *http.Request) { replay(t, w, c.answer) })
			err := g.CheckAccess(context.Background(), hall, asIs(g))
			if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if got := host.asked(); len(got) != 1 || got[0].Method != "GET" || got[0].Path != "/repos/saasyville/example" {
				t.Errorf("the request is a GET of the repository itself, got: %+v", got)
			}
		})
	}
	// Refused before any request: the host fails the test if it is asked.
	g, _ := onHost(t, "tok", func(w http.ResponseWriter, r *http.Request) { t.Errorf("the host was asked %s", r.URL) })
	for _, name := range []string{".", ".."} {
		if err := g.CheckAccess(context.Background(), Repo{Host: GitHubHost, Owner: "saasyville", Name: name}, asIs(g)); err == nil || !strings.Contains(err.Error(), "is not an owner and a repository name") {
			t.Errorf("a repository named %q: %v", name, err)
		}
	}
	if err := (&GitHub{Client: g.Client}).CheckAccess(context.Background(), hall, Credential{}); err == nil || !strings.Contains(err.Error(), "no GitHub token") {
		t.Errorf("a call with no token: %v", err)
	}
}

func TestCheckRuleRefusals(t *testing.T) {
	g, _ := onHost(t, "tok", func(w http.ResponseWriter, _ *http.Request) { noAnswer(w) })
	if _, err := g.CheckRule(context.Background(), hall, "main"); err == nil || !strings.Contains(err.Error(), "gave no answer") {
		t.Errorf("a host that answers nothing: err = %v", err)
	}
	if _, err := g.CheckRule(context.Background(), hall, "../main"); err == nil {
		t.Error("a branch name with .. was taken")
	}
	// A token GitHub refuses is not a missing rule: the run finds out here,
	// before a session, and not at the pull request.
	refused := protectionHost(t, "HTTP/2.0 401 Unauthorized\r\n\r\n"+`{"message":"Bad credentials"}`, "")
	if _, err := refused.CheckRule(context.Background(), hall, "main"); err == nil || !strings.Contains(err.Error(), "did not accept the token (401: Bad credentials)") {
		t.Errorf("a refused token: err = %v", err)
	}
}

// Every request of the three carries the token it was handed as a bearer
// header, the API's version and media type, and the User-Agent; no path or
// query holds the token.
func TestEveryGitHubRequestCarriesTheTokenAsABearerHeader(t *testing.T) {
	const forbidden = "HTTP/2.0 403 Forbidden\r\n\r\n" + `{"message":"Resource not accessible by personal access token"}`
	g, host := onHost(t, "tok-123", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/repos/saasyville/example":
			replay(t, w, "HTTP/2.0 200 OK\r\n\r\n"+`{"full_name":"saasyville/example"}`)
		case "/repos/saasyville/example/pulls":
			replay(t, w, "HTTP/2.0 201 Created\r\n\r\n"+`{"number": 41, "html_url": "https://github.com/saasyville/example/pull/41"}`)
		case "/repos/saasyville/example/branches/main":
			replay(t, w, "HTTP/2.0 200 OK\r\n\r\n"+`{"protected":true}`)
		default:
			replay(t, w, forbidden)
		}
	})
	if err := g.CheckAccess(t.Context(), hall, asIs(g)); err != nil {
		t.Fatal(err)
	}
	if _, err := g.CheckRule(t.Context(), hall, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.OpenPR(t.Context(), asIs(g), PullRequest{Repo: hall, Head: "agent/example/ex-3f9a1c2", Base: "main", Title: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	got := host.asked()
	if len(got) != 5 {
		t.Fatalf("the host was asked %d times, want the repository, two rules, the branch, and the pull request: %+v", len(got), got)
	}
	for _, a := range got {
		if a.Header.Get("Authorization") != "Bearer tok-123" || a.Header.Get("User-Agent") != "saasy/1.2.3" ||
			a.Header.Get("Accept") != "application/vnd.github+json" || a.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
			t.Errorf("%s %s carried %v", a.Method, a.Path, a.Header)
		}
		if strings.Contains(a.Path+"?"+a.Query, "tok-123") {
			t.Errorf("%s %s?%s holds the token", a.Method, a.Path, a.Query)
		}
	}
}

// A protection request GitHub refuses names, in its answer's
// X-Accepted-GitHub-Permissions header, what it wants of a fine-grained
// token, and the warning says it. In app mode it says nothing of the kind
// (TestTheRuleIsReadWhereTheHostLetsIt): the App reads the branch's
// rules alone, and its registration is never to gain a permission for it.
func TestTheAcceptedPermissionsAreNamedInTheWarning(t *testing.T) {
	const (
		head         = "HTTP/2.0 200 OK\r\n\r\n"
		notProtected = "HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Branch not protected","status":"404"}`
	)
	for _, c := range []struct {
		mode string
		app  *App
		of   string
	}{
		{"token", nil, "of a fine-grained token"},
	} {
		g := protectionHost(t, head+`[]`, "HTTP/2.0 403 Forbidden\r\nX-Accepted-GitHub-Permissions: administration=read\r\n\r\n"+`{"message":"Resource not accessible by personal access token"}`)
		g.App = c.app
		p, err := g.CheckRule(t.Context(), hall, "main")
		if err != nil {
			t.Fatal(err)
		}
		want := "its branch protection could not be read with this token (GitHub answered 403: Resource not accessible by personal access token; the request wants administration=read " + c.of + ")"
		if len(p.Warnings) != 2 || !strings.Contains(p.Warnings[0], want) || !strings.Contains(p.Warnings[1], want) {
			t.Errorf("%s mode: warnings = %q, want each to hold %q", c.mode, p.Warnings, want)
		}
		g = protectionHost(t, "HTTP/2.0 404 Not Found\r\nX-Accepted-GitHub-Permissions: metadata=read\r\n\r\n"+`{"message":"Not Found"}`, notProtected)
		g.App = c.app
		if p, err = g.CheckRule(t.Context(), hall, "main"); err != nil || len(p.Warnings) == 0 || !strings.Contains(p.Warnings[0], "its rulesets could not be read (GitHub answered 404: Not Found; the request wants metadata=read "+c.of+")") {
			t.Errorf("%s mode: warnings = %q, %v", c.mode, p.Warnings, err)
		}
	}
}

// cutAnswer answers with status and a body one byte past the client's
// bound, its length said, whose first MaxAnswer bytes are value and spaces:
// what the client keeps of it reads as value, whole, and the test host's
// pipe, which has no buffer, is not left holding a longer write the client
// never reads.
func cutAnswer(w http.ResponseWriter, status int, value string) {
	body := value + strings.Repeat(" ", MaxAnswer-len(value)) + "x"
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	io.WriteString(w, body)
}

// An answer longer than the client keeps is not read as if it were whole,
// and each call says what one means for it, as the port promises: OpenPR
// refuses it, since the pull request's URL is in it; CheckProtection counts
// it as unread, a warning and never an error; CheckAccess reads the status
// alone, which is its answer. Each cut answer's kept part reads as a whole
// answer that would pass.
func TestACutAnswerIsNotReadAsWhole(t *testing.T) {
	g, _ := onHost(t, "tok", func(w http.ResponseWriter, _ *http.Request) {
		cutAnswer(w, 200, `{"full_name":"saasyville/example"}`)
	})
	if err := g.CheckAccess(t.Context(), hall, asIs(g)); err != nil {
		t.Errorf("CheckAccess of a repository answered 200 at length: %v", err)
	}

	g, _ = onHost(t, "tok", func(w http.ResponseWriter, _ *http.Request) {
		cutAnswer(w, 201, `{"number": 41, "html_url": "https://github.com/saasyville/example/pull/41"}`)
	})
	_, err := g.OpenPR(t.Context(), asIs(g), PullRequest{Repo: hall, Head: "agent/example/ex-3f9a1c2", Base: "main", Title: "t", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "opening a pull request for agent/example/ex-3f9a1c2 on saasyville/example: POST /repos/saasyville/example/pulls answered 201: the answer was longer than 1048576 bytes, and only its first 1048576 were kept, so it was not read") {
		t.Errorf("OpenPR with a cut answer: err = %v", err)
	}

	const (
		head         = "HTTP/2.0 200 OK\r\n\r\n"
		notProtected = "HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Branch not protected","status":"404"}`
	)
	for _, c := range []struct {
		name                   string
		rules, classic, branch string
		cutRules, cutClassic   bool
		cutBranch              bool
		warnings               []string
	}{
		{"the rulesets", "", notProtected, head + `{"protected":false}`, true, false, false, []string{
			"main of saasyville/example was not found to require a pull request, and its rulesets were longer than saasy reads (GitHub answered 200 with more than 1048576 bytes), so a rule may exist that saasy cannot see",
			"main of saasyville/example was not found to refuse a force push, and its rulesets were longer than saasy reads",
		}},
		{"the branch protection and the branch", head + `[]`, "", "", false, true, true, []string{
			"was not found to require a pull request, and its branch protection was longer than saasy reads (GitHub answered 200 with more than 1048576 bytes), so a rule may exist",
			"was not found to refuse a force push, and its branch protection was longer than saasy reads",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, _ := onHost(t, "tok", func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.EscapedPath() {
				case "/repos/saasyville/example/rules/branches/main":
					if c.cutRules {
						cutAnswer(w, 200, `[{"type":"pull_request"},{"type":"non_fast_forward"}]`)
						return
					}
					replay(t, w, c.rules)
				case "/repos/saasyville/example/branches/main/protection":
					if c.cutClassic {
						cutAnswer(w, 200, `{"required_pull_request_reviews":{"required_approving_review_count":1},"allow_force_pushes":{"enabled":false}}`)
						return
					}
					replay(t, w, c.classic)
				case "/repos/saasyville/example/branches/main":
					if c.cutBranch {
						cutAnswer(w, 200, `{"name":"main","protected":true}`)
						return
					}
					replay(t, w, c.branch)
				default:
					noAnswer(w)
				}
			})
			p, err := g.CheckRule(t.Context(), hall, "main")
			if err != nil {
				t.Fatalf("a cut answer is a warning, never an error: %v", err)
			}
			if p.PullRequest || p.NoForcePush || p.Protected {
				t.Errorf("a cut answer was read: pull request %v, no force push %v, protected %v", p.PullRequest, p.NoForcePush, p.Protected)
			}
			if len(p.Warnings) != len(c.warnings) {
				t.Fatalf("warnings = %q, want %d", p.Warnings, len(c.warnings))
			}
			for i, want := range c.warnings {
				if !strings.Contains(p.Warnings[i], want) {
					t.Errorf("warning %d = %q, want it to hold %q", i, p.Warnings[i], want)
				}
			}
		})
	}
}

// A redirect the client did not follow is named in the adapter's message
// with where the host pointed, clipped: a POST answered 301 on the host
// itself, which Go would have followed as a GET, and a GET sent elsewhere.
func TestARedirectsMessageNamesWhereTheHostPointed(t *testing.T) {
	far := "https://elsewhere.example/" + strings.Repeat("a", 400)
	g, host := onHost(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/repos/saasyville/example/pulls":
			http.Redirect(w, r, "/repositories/1/pulls", http.StatusMovedPermanently)
		case "/repos/saasyville/example":
			http.Redirect(w, r, far, http.StatusFound)
		case "/repos/saasyville/example/rules/branches/main":
			http.Redirect(w, r, "https://elsewhere.example/rules", http.StatusTemporaryRedirect)
		case "/repos/saasyville/example/branches/main/protection":
			replay(t, w, "HTTP/2.0 404 Not Found\r\n\r\n"+`{"message":"Branch not protected"}`)
		case "/repos/saasyville/example/branches/main":
			replay(t, w, "HTTP/2.0 200 OK\r\n\r\n"+`{"protected":false}`)
		default:
			replay(t, w, "HTTP/2.0 200 OK\r\n\r\n"+`{"message":"followed"}`)
		}
	})
	_, err := g.OpenPR(t.Context(), asIs(g), PullRequest{Repo: hall, Head: "agent/example/ex-3f9a1c2", Base: "main", Title: "t", Body: "b"})
	if err == nil || !strings.HasSuffix(err.Error(), ": GitHub answered 301: it pointed to /repositories/1/pulls") {
		t.Errorf("OpenPR answered 301: err = %v, want the 301 and where it pointed", err)
	}
	if got := host.asked(); len(got) != 1 {
		t.Errorf("a 301 on the pull request's POST was followed: %+v", got)
	}
	err = g.CheckAccess(t.Context(), hall, asIs(g))
	if err == nil || !strings.Contains(err.Error(), "it answered 302 (") || !strings.Contains(err.Error(), "it pointed to "+far[:300]+"...)") || strings.Contains(err.Error(), far[:301]) {
		t.Errorf("CheckAccess answered 302: err = %v, want the 302 and where it pointed, clipped", err)
	}
	p, err := g.CheckRule(t.Context(), hall, "main")
	if err != nil || len(p.Warnings) == 0 || !strings.Contains(p.Warnings[0], "its rulesets could not be read (GitHub answered 307: ") || !strings.Contains(p.Warnings[0], "it pointed to https://elsewhere.example/rules)") {
		t.Errorf("CheckProtection with its rulesets answered 307: %q, %v", p.Warnings, err)
	}
}

// The identity's message names where a redirect the client did not follow
// pointed: GET /user answered 302 to another host in token mode, and GET /app
// in app mode.
func TestTheIdentitysMessageNamesWhereARedirectPointed(t *testing.T) {
	g, _ := onHost(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example/user", http.StatusFound)
	})
	_, err := g.Identity(t.Context(), hall)
	if err == nil || !strings.Contains(err.Error(), "GET /user answered 302 (") || !strings.Contains(err.Error(), "it pointed to https://elsewhere.example/user)") {
		t.Errorf("token mode, GET /user answered 302: %v, want where it pointed", err)
	}
	app, w, _ := newAppWorld(t)
	w.answers["/app"] = "HTTP/2.0 302 Found\r\nLocation: https://elsewhere.example/app\r\n\r\n"
	_, err = app.Identity(t.Context(), hall)
	if err == nil || !strings.Contains(err.Error(), "GET /app answered 302 (it pointed to https://elsewhere.example/app)") {
		t.Errorf("app mode, GET /app answered 302: %v, want where it pointed", err)
	}
}

// A base that is not a plain branch name is refused, and the host is asked
// nothing.
func TestAPullRequestsBaseIsAPlainBranchName(t *testing.T) {
	g, host := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
		replay(t, w, "HTTP/2.0 201 Created\r\n\r\n"+`{"number": 41, "html_url": "https://github.com/saasyville/example/pull/41"}`)
	})
	for _, base := range []string{"--main", "a/../b", "main/"} {
		_, err := g.OpenPR(t.Context(), asIs(g), PullRequest{Repo: hall, Head: "agent/example/ex-3f9a1c2", Base: base, Title: "t", Body: "b"})
		if err == nil || !strings.Contains(err.Error(), "must be plain branch names") {
			t.Errorf("a base of %q: %v, want it refused", base, err)
		}
	}
	if got := host.asked(); len(got) != 0 {
		t.Errorf("the host was asked %d times for a base that is no plain branch name", len(got))
	}
}

// A body of exactly 65,536 characters, each a letter of two bytes, is sent
// whole; one of 65,537 is refused, and nothing is sent.
func TestAPullRequestsBodyIsBoundedInCharacters(t *testing.T) {
	g, host := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
		replay(t, w, "HTTP/2.0 201 Created\r\n\r\n"+`{"number": 41, "html_url": "https://github.com/saasyville/example/pull/41"}`)
	})
	pr := PullRequest{Repo: hall, Head: "agent/example/ex-3f9a1c2", Base: "main", Title: "t"}
	pr.Body = strings.Repeat("é", 65536)
	if _, err := g.OpenPR(t.Context(), asIs(g), pr); err != nil {
		t.Fatalf("a body of 65536 characters: %v", err)
	}
	sent := host.asked()
	var fields map[string]string
	if len(sent) != 1 || json.Unmarshal(sent[0].Body, &fields) != nil || fields["body"] != pr.Body {
		t.Fatalf("a body of 65536 characters was not sent whole: %d requests", len(sent))
	}
	pr.Body = strings.Repeat("é", 65537)
	if _, err := g.OpenPR(t.Context(), asIs(g), pr); err == nil || !strings.Contains(err.Error(), "the body is 65537 characters and GitHub takes at most 65536") {
		t.Errorf("a body of 65537 characters: %v, want it refused", err)
	}
	if n := len(host.asked()); n != 1 {
		t.Errorf("a body of 65537 characters was sent: %d requests in all", n)
	}
}

// Only a 201 opens a pull request: a 200 or a 202 that carries a number and a
// URL as a new pull request's are refused.
func TestOnlyA201OpensAPullRequest(t *testing.T) {
	for _, status := range []string{"200 OK", "202 Accepted"} {
		g, _ := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
			replay(t, w, "HTTP/2.0 "+status+"\r\n\r\n"+`{"number": 41, "html_url": "https://github.com/saasyville/example/pull/41"}`)
		})
		got, err := g.OpenPR(t.Context(), asIs(g), PullRequest{Repo: hall, Head: "agent/example/ex-3f9a1c2", Base: "main", Title: "t", Body: "b"})
		if code, _, _ := strings.Cut(status, " "); err == nil || !strings.Contains(err.Error(), "GitHub answered "+code) || got != (Opened{}) {
			t.Errorf("answered %s: %+v, %v; want it refused", status, got, err)
		}
	}
}

// No gh is started by the adapter, wherever one is on the PATH.
func TestNoGhIsStarted(t *testing.T) {
	gh, record := testutil.FakeCLI(t, "gh", "HTTP/2.0 200 OK\r\n\r\n[]", 0)
	t.Setenv("PATH", filepath.Dir(gh)+string(os.PathListSeparator)+os.Getenv("PATH"))
	g, _ := onHost(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/repos/saasyville/example/pulls":
			replay(t, w, "HTTP/2.0 201 Created\r\n\r\n"+`{"number": 41, "html_url": "https://github.com/saasyville/example/pull/41"}`)
		default:
			replay(t, w, "HTTP/2.0 200 OK\r\n\r\n"+`[{"type":"pull_request"},{"type":"non_fast_forward"}]`)
		}
	})
	if err := g.CheckAccess(t.Context(), hall, asIs(g)); err != nil {
		t.Fatal(err)
	}
	if _, err := g.CheckRule(t.Context(), hall, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.OpenPR(t.Context(), asIs(g), PullRequest{Repo: hall, Head: "agent/example/ex-3f9a1c2", Base: "main", Title: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(record, "args")); !os.IsNotExist(err) {
		t.Errorf("gh was started (%v)", err)
	}
}

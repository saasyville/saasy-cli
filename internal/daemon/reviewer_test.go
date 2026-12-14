package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
)

const testReviewer = "Iv23liReviewerApp0001"

// unheld is where a line saying the reviewer App is unused for want of its key
// says the key is read; unheldSealed adds the credentials folder holding it
// sealed and closed at the daemon's start.
const (
	unheld       = "give its key as SAASY_GITHUB_REVIEWER_KEY, the file SAASY_GITHUB_REVIEWER_KEY_FILE names, or the credentials folder's secrets/SAASY_GITHUB_REVIEWER_KEY, and start the daemon again"
	unheldSealed = unheld + "; the sealed credentials folder holds it, and the daemon started with the folder closed: start it on a terminal, which asks for the folder's passphrase and opens it"
)

// sealedReviewer is the daemon's secrets as its start reads them where the
// credentials folder alone holds the reviewer's key, sealed, and is closed.
func sealedReviewer(t *testing.T) run.Secrets {
	t.Helper()
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	folder := credentials.Folder{Dir: filepath.Join(t.TempDir(), "sealed")}
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", run.EnvGitHubReviewerKey), []byte("sealed by the test"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := folder.Encrypt([]byte("a passphrase long enough"), nil); err != nil {
		t.Fatal(err)
	}
	var s run.Secrets
	if err := s.FromFolder(&folder, []run.Source{{Name: run.EnvGitHubReviewerKey, From: run.FromNowhere}}, nil); err != nil || !s.Sealed(run.EnvGitHubReviewerKey) {
		t.Fatalf("the sealed folder: %v", err)
	}
	return s
}

// A daemon whose reviewer App's key GitHub refuses, whose entry saasy cannot
// serve, or which GitHub says holds Contents write, does not start, naming
// the host and the App; only a github host whose entry names one is asked.
// Every other answer is a line of the reviewer's after the hosts': its bot's
// login and user ID, which the charter names it by, at info; a warning for a
// permission beyond its two, each named, for permissions not named, for
// GitHub not reached, and for no key held, which asks nothing and leaves the
// App unused, naming where the key is read and the sealed folder that holds
// it closed.
func TestTheReviewerAppIsAskedAtStartAndStopsTheDaemonOnContentsWrite(t *testing.T) {
	hosts := map[string]config.Host{
		"github.com":         {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient", ReviewerAppClientID: testReviewer},
		"ghe.example.com":    {Kind: config.HostGitHub, Identity: config.IdentityToken},
		"gitlab.example.org": {Kind: config.HostGitLab, Identity: config.IdentityToken},
	}
	stops := "host github.com, whose entry names the reviewer App " + testReviewer + ", so the daemon does not start: "
	holding, lacking := run.Secrets{GitHubReviewerKey: "held"}, run.Secrets{}
	for name, refusal := range map[string]error{
		"a refused key":    fmt.Errorf("a github host's reviewer App in the hosts table, and %w", &codehost.KeyRefusedError{Reason: "GitHub did not take the JSON Web Token"}),
		"Contents write":   &codehost.ContentsWriteError{Reason: "the reviewer App holds Contents write: an App with it could merge, and its approval could count toward a merge"},
		"an entry unmade":  &codehost.ConfigError{Reason: "a github host in the hosts table: saasy's GitHub adapter talks to github.com's API alone"},
		"Contents wrapped": fmt.Errorf("asking: %w", &codehost.ContentsWriteError{Reason: "Contents write"}),
	} {
		var asked []string
		_, err := askReviewers(t.Context(), hosts, holding, func(_ context.Context, name string, _ config.Host) (codehost.ReviewerSeen, error) {
			asked = append(asked, name)
			return codehost.ReviewerSeen{}, refusal
		})
		if err == nil || err.Error() != stops+refusal.Error() || !slices.Equal(asked, []string{"github.com"}) {
			t.Errorf("%s: %v, asked %v", name, err, asked)
		}
	}
	ghe := map[string]config.Host{"ghe.example.com": {Kind: config.HostGitHub, Identity: config.IdentityToken, ReviewerAppClientID: testReviewer}}
	if _, err := askReviewers(t.Context(), ghe, holding, run.AskReviewer("test", holding)); err == nil || !strings.HasPrefix(err.Error(), "host ghe.example.com, whose entry names the reviewer App "+testReviewer+", so the daemon does not start") {
		t.Errorf("a host saasy cannot serve, through run's own adapter: %v", err)
	}
	if _, err := askReviewers(t.Context(), hosts, holding, nil); err == nil || !strings.Contains(err.Error(), "no way to ask GitHub about a reviewer App") {
		t.Errorf("no way to ask: %v", err)
	}

	line := "host github.com: reviewer App " + testReviewer
	taken := line + `, its key read and taken by GitHub, as saasy-reviewer[bot], user ID 4242, which the charter's [reviewer] names it by: login = "saasy-reviewer[bot]" and user_id = 4242`
	said := func(held bool, seen codehost.ReviewerSeen, failure error) (string, string) {
		t.Helper()
		secrets := lacking
		if held {
			secrets = holding
		}
		reviewers, err := askReviewers(t.Context(), hosts, secrets, func(context.Context, string, config.Host) (codehost.ReviewerSeen, error) {
			if !held {
				t.Error("asked with no key held")
			}
			return seen, failure
		})
		if err != nil {
			t.Fatalf("the daemon does not start: %v", err)
		}
		var out bytes.Buffer
		sayReviewers(slog.New(slog.NewJSONHandler(&out, nil)), hosts, reviewers)
		var rec map[string]any
		if lines := strings.Split(strings.TrimSpace(out.String()), "\n"); len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &rec) != nil {
			t.Fatalf("said:\n%s", out.String())
		}
		return rec["level"].(string), rec["msg"].(string)
	}
	bot := codehost.BotUser{Login: "saasy-reviewer[bot]", ID: 4242}
	two := map[string]string{"pull_requests": "write", "metadata": "read"}
	for name, c := range map[string]struct {
		held        bool
		seen        codehost.ReviewerSeen
		failure     error
		level, said string
	}{
		"exactly its two":    {true, codehost.ReviewerSeen{Bot: bot, Permissions: two}, nil, "INFO", taken},
		"more than its two":  {true, codehost.ReviewerSeen{Bot: bot, Permissions: map[string]string{"pull_requests": "write", "metadata": "read", "issues": "write", "checks": "read"}}, nil, "WARN", taken + "; GitHub says it holds checks: read, issues: write beyond the Pull requests write and Metadata read it needs: take them off on the App's settings page"},
		"none named":         {true, codehost.ReviewerSeen{Bot: bot}, nil, "WARN", taken + "; GitHub's answer named none of its permissions, so each use of the App reads its installation first"},
		"GitHub not reached": {true, codehost.ReviewerSeen{}, errors.New("asking GitHub about the reviewer App: GET /app answered 503 (Service Unavailable)"), "WARN", line + ", its key read; GitHub not reached at start: asking GitHub about the reviewer App: GET /app answered 503 (Service Unavailable)"},
		"no key held":        {false, codehost.ReviewerSeen{}, nil, "WARN", line + ", and the daemon holds no key of it, so the App is unused: " + unheld},
	} {
		if level, msg := said(c.held, c.seen, c.failure); level != c.level || msg != c.said {
			t.Errorf("%s: %s %q\nwant %s %q", name, level, msg, c.level, c.said)
		}
	}
	lacking = sealedReviewer(t)
	if level, msg := said(false, codehost.ReviewerSeen{}, nil); level != "WARN" || msg != line+", and the daemon holds no key of it, so the App is unused: "+unheldSealed {
		t.Errorf("no key held, the folder holding it sealed and closed: %s %q", level, msg)
	}
	if reviewers, err := askReviewers(t.Context(), map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityToken}}, holding, nil); err != nil || len(reviewers) != 0 {
		t.Errorf("a table naming no reviewer: %v, %v", reviewers, err)
	}
}

// The reviewer App's check comes before the serve lock and the lease: a
// refusal there takes nothing, and a key not held lets the start go on to its
// next step, here a program file that is not read.
func TestADaemonWhoseReviewerAppIsRefusedStopsBeforeTheServeLock(t *testing.T) {
	wasGit, wasProgram := readGitVersion, readProgram
	readGitVersion = func(context.Context) (string, error) { return "2.50.1", nil }
	readProgram = func() (Program, error) { return Program{}, errors.New("the start went past the reviewer's check") }
	t.Cleanup(func() { readGitVersion, readProgram = wasGit, wasProgram })
	p := config.Paths{Root: t.TempDir()}
	opts := Options{
		Paths: p, Project: "p", VerifyPin: func() error { return nil }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Hosts:   map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityToken, ReviewerAppClientID: testReviewer}},
		Secrets: run.Secrets{GitHubReviewerKey: "held"},
		AskReviewer: func(context.Context, string, config.Host) (codehost.ReviewerSeen, error) {
			return codehost.ReviewerSeen{}, &codehost.ContentsWriteError{Reason: "it holds Contents write"}
		},
	}
	if err := Serve(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "so the daemon does not start: it holds Contents write") {
		t.Errorf("Contents write: %v", err)
	}
	if _, err := os.Lstat(p.ServeLock("p")); err == nil {
		t.Error("the serve lock was made with the reviewer App holding Contents write")
	}
	opts.Secrets = run.Secrets{}
	if err := Serve(t.Context(), opts); err == nil || err.Error() != "the start went past the reviewer's check" {
		t.Errorf("no key held: %v", err)
	}
}

// `saasy serve` reads the reviewer App's key from its variable, before the
// rest are taken out, and holds it: it is in the daemon's secrets, its
// redaction among them, and the start asks and makes the reviewer with it.
// No child is handed it, on its pipe or in its environment; a key of no form
// refuses the start.
func TestServeReadsTheReviewersKeyAndHandsItToNoChild(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.EnvSession, "")
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{}
	tool := config.PinnedTool{Version: "1.0.0", Path: "/nowhere/tool", SHA256: strings.Repeat("0", 64)}
	cfg.Pin = &config.Pin{Claude: tool, Runtime: tool, Node: tool}
	cfg.Hosts = map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityToken, ReviewerAppClientID: testReviewer}}
	if err := config.Save(config.Paths{Root: root}, cfg); err != nil {
		t.Fatal(err)
	}
	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })
	var got Options
	was := startServe
	startServe = func(_ context.Context, o Options) error { got = o; return nil }
	t.Cleanup(func() { startServe = was })
	serve := func() error {
		cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, "test")
		cmd.SetArgs([]string{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(t.Context())
		return cmd.Execute()
	}
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})))
	line := strings.Split(key, "\n")[2]
	t.Setenv(run.EnvGitHubToken, "github-token-of-twenty-chars")
	t.Setenv(run.EnvGitHubReviewerKey, key)
	if err := serve(); err != nil || got.Secrets.GitHubReviewerKey.Reveal() != key || got.AskReviewer == nil || got.ReviewerFor == nil {
		t.Fatalf("serve with the reviewer's key: %v", err)
	}
	for _, name := range []string{run.EnvGitHubReviewerKey, run.EnvGitHubReviewerKeyFile} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("the daemon's own environment still holds %s", name)
		}
	}
	if said := got.Secrets.Redact("said: " + key); strings.Contains(said, line) {
		t.Errorf("the daemon's redaction leaves the reviewer's key: %q", said)
	}
	raw, err := got.Secrets.Pipe(nil)
	if err != nil || strings.Contains(string(raw), line) || !strings.Contains(string(raw), "github-token-of-twenty-chars") {
		t.Errorf("the child's pipe: %v, holding the reviewer's key %v", err, strings.Contains(string(raw), line))
	}
	if env := childEnv([]string{"PATH=/usr/bin", run.EnvGitHubReviewerKey + "=" + key, run.EnvGitHubReviewerKeyFile + "=/keys/reviewer.pem"}); !slices.Equal(env, []string{"PATH=/usr/bin"}) {
		t.Errorf("the child's environment: %q", env)
	}
	t.Setenv(run.EnvGitHubReviewerKey, "-----BEGIN RSA PRIVATE KEY-----\nbm90IGEga2V5\n-----END RSA PRIVATE KEY-----")
	if err := serve(); err == nil || !strings.Contains(err.Error(), "SAASY_GITHUB_REVIEWER_KEY, or the file SAASY_GITHUB_REVIEWER_KEY_FILE names, holds a PEM block that does not parse") {
		t.Errorf("a key of no form: %v", err)
	}
}

// The reviewer App's adapter is made with its host's at a tick, kept while
// the entry is unchanged, and dropped with it. With no key held, said with
// where it is read and the sealed folder that holds it closed, or with its
// entry or key refused, it is unused, said once until its reason changes,
// and the host's pull requests are asked as before; an entry naming none
// makes none and says nothing.
func TestTheReviewerAppsAdapterFollowsTheHostsTable(t *testing.T) {
	w := newPollWorld(t)
	made := 0
	var refuse error
	w.s.o.ReviewerFor = func(string, config.Host) (codehost.Reviewer, error) {
		if refuse != nil {
			return nil, refuse
		}
		made++
		return &codehost.GitHubReviewer{}, nil
	}
	w.inReview("on github.com", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(pulls7+"/reviews?per_page=100", `[]`)
	naming := func(id string) { w.writeHosts(tokenHost + "reviewer_app_client_id = \"" + id + "\"\n") }
	kept := func() codehost.Reviewer { return w.s.polls.adapters["github.com"].reviewer }
	check := func(when string, reviewer bool, asked, makes int, said string) {
		t.Helper()
		if (kept() != nil) != reviewer || len(w.gh.paths(0)) != asked || made != makes || said != "" && strings.Count(w.logged.String(), said) != 1 {
			t.Errorf("%s: a reviewer kept %v, %d asked, %d made\n%s", when, kept() != nil, len(w.gh.paths(0)), made, w.logged.String())
		}
	}

	naming(testReviewer)
	w.s.poll(t.Context())
	w.later(pollEvery)
	check("no key held", false, 4, 0, "host `github.com`'s reviewer App `"+testReviewer+"` is unused, and the host's pull requests are asked as before: the daemon holds no key of it; "+unheld+"\"")

	w.s.o.Secrets.GitHubReviewerKey = "held"
	naming("Iv23liReviewerApp0002")
	w.later(pollEvery)
	w.later(pollEvery)
	check("its key held", true, 8, 1, "")

	refuse = &codehost.KeyRefusedError{Reason: "the reviewer's key does not parse"}
	naming("Iv23liReviewerApp0003")
	w.later(pollEvery)
	w.later(pollEvery)
	check("its key refused", false, 12, 1, "its entry or its key is refused, until the config or the key is mended\" host=github.com why=\"the reviewer's key does not parse\"")

	refuse = nil
	w.writeHosts(tokenHost)
	w.later(pollEvery)
	check("an entry naming none", false, 14, 1, "")
	naming("Iv23liReviewerApp0002")
	w.later(pollEvery)
	check("named again", true, 16, 2, "")
	sealed := sealedReviewer(t)
	sealed.Login, sealed.GitHub = w.s.o.Secrets.Login, w.s.o.Secrets.GitHub
	w.s.o.Secrets = sealed
	naming("Iv23liReviewerApp0004")
	w.later(pollEvery)
	check("its key sealed in a closed folder", false, 18, 2, "the daemon holds no key of it; "+unheldSealed+"\"")
	w.writeHosts("[hosts.\"gitlab.example.org\"]\nkind = \"gitlab\"\nidentity = \"token\"\n")
	w.later(pollEvery)
	if _, ok := w.s.polls.adapters["github.com"]; ok {
		t.Error("the host taken out of the table kept its adapters")
	}
}

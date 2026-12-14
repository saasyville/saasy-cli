package run

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// The reviewer App's key is serve's alone: read from its variable or the file
// its _FILE names, never both, both taken out of saasy's environment whatever
// comes of the read, and from the credentials folder only where the reading
// command's sources name it, which a run's never do. Held, it is judged by
// its form as the other Apps' keys are, searched for and taken out of text as
// every secret held is, and never handed on: ForAccount and the pipe have no
// place for it. Each other command's start takes the pair out unread, which is
// cmd/saasy's TestEveryCommandButServeHasTheReviewersKeyTakenOut.
func TestTheReviewersKeyIsServesAloneAndNoRunsOwn(t *testing.T) {
	key := appKey()
	gone := func(when string) {
		t.Helper()
		for _, name := range []string{EnvGitHubReviewerKey, EnvGitHubReviewerKeyFile} {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("%s: %s is still in saasy's environment", when, name)
			}
		}
	}
	file := filepath.Join(t.TempDir(), "reviewer.pem")
	if err := os.WriteFile(file, []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, value, file, from, want string }{
		{"by value", key, "", FromEnvironment, ""},
		{"from its file", "", file, EnvGitHubReviewerKeyFile, ""},
		{"neither", "", "", FromNowhere, ""},
		{"both", key, file, "", "SAASY_GITHUB_REVIEWER_KEY and SAASY_GITHUB_REVIEWER_KEY_FILE are both set: the reviewer App's private key is read from one of them"},
	} {
		t.Setenv(EnvGitHubReviewerKey, c.value)
		t.Setenv(EnvGitHubReviewerKeyFile, c.file)
		got, src, err := ReviewerFromEnv()
		switch {
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), bodyLines(key)[0])):
			t.Errorf("%s: %v", c.name, err)
		case c.want == "" && (err != nil || src != Source{Name: EnvGitHubReviewerKey, From: c.from} || (c.from != FromNowhere) != (got.Reveal() == key)):
			t.Errorf("%s: %v, %v", c.name, src, err)
		}
		gone(c.name)
	}
	t.Setenv(EnvGitHubReviewerKey, key)
	t.Setenv(EnvGitHubReviewerKeyFile, "not a path")
	if err := ScrubReviewer(); err != nil {
		t.Fatal(err)
	}
	gone("ScrubReviewer")

	// The folder, where the sources name it.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", EnvGitHubReviewerKey), []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var run Secrets
	if err := run.FromFolder(&folder, SecretSources(), nil); err != nil || run.GitHubReviewerKey != "" {
		t.Errorf("a run's sources read the reviewer's key from the folder: %v", err)
	}
	var serve Secrets
	sources := append(SecretSources(), Source{Name: EnvGitHubReviewerKey, From: FromNowhere})
	if err := serve.FromFolder(&folder, sources, nil); err != nil || serve.GitHubReviewerKey.Reveal() != key || sources[len(sources)-1].From != FromFolder {
		t.Errorf("serve's sources did not read it from the folder: %v, %v", sources, err)
	}

	// Its form, its search, and no hand-over.
	if err := (Secrets{GitHubReviewerKey: "-----BEGIN RSA PRIVATE KEY-----\nbm90IGEga2V5\n-----END RSA PRIVATE KEY-----"}).Check(map[string]config.Host{}); err == nil || !strings.Contains(err.Error(), "SAASY_GITHUB_REVIEWER_KEY, or the file SAASY_GITHUB_REVIEWER_KEY_FILE names, holds a PEM block that does not parse") {
		t.Errorf("a key of no form: %v", err)
	}
	s := Secrets{GitHub: testGitHub, GitHubReviewerKey: runner.Secret(key)}
	if err := s.Check(map[string]config.Host{}); err != nil {
		t.Errorf("a key of its form: %v", err)
	}
	if found := secretsIn("leaked: "+bodyLines(key)[3], s.held()); !strings.Contains(found, "the reviewer App's key (SAASY_GITHUB_REVIEWER_KEY)") {
		t.Errorf("the scan does not find the reviewer's key: %q", found)
	}
	if said := s.Redact("said: " + key); strings.Contains(said, bodyLines(key)[1]) {
		t.Errorf("the redaction leaves the reviewer's key: %q", said)
	}
	for _, kind := range []string{config.AccountAPIKey, config.AccountSubscription} {
		if s.ForAccount(config.ServerAnthropic, "TEAM_KEY", kind).GitHubReviewerKey != "" {
			t.Errorf("ForAccount on a %s account hands on the reviewer's key", kind)
		}
	}
	raw, err := s.Pipe(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bodyLines(key) {
		if strings.Contains(string(raw), line) {
			t.Fatal("the pipe holds the reviewer's key")
		}
	}
	if got := piped(t, s); got.GitHubReviewerKey != "" || got.GitHub != testGitHub {
		t.Error("the pipe hands on the reviewer's key, or not the run's own")
	}
}

// The daemon's reviewer is made from the host's entry and the reviewer's key:
// a github host other than github.com, a gitlab host, and an entry with no
// client ID are refused as the config's, and a key that does not parse as a
// refused key, each before GitHub is asked.
func TestTheReviewersAdapterIsMadeAsTheHostsIs(t *testing.T) {
	secrets := Secrets{GitHubReviewerKey: runner.Secret(appKey())}
	if r, err := ReviewerFor("test", secrets)("github.com", config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken, ReviewerAppClientID: "Iv23liReviewerApp0001"}); err != nil || r == nil {
		t.Errorf("a reviewer on github.com: %v", err)
	}
	for name, h := range map[string]config.Host{
		"ghe.example.com": {Kind: config.HostGitHub, Identity: config.IdentityApp, ReviewerAppClientID: "Iv23liReviewerApp0001"},
		"gitlab.com":      {Kind: config.HostGitLab, Identity: config.IdentityToken},
		"github.com":      {Kind: config.HostGitHub, Identity: config.IdentityToken},
	} {
		if _, err := AskReviewer("test", secrets)(t.Context(), name, h); !errors.As(err, new(*codehost.ConfigError)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ReviewerFor("test", Secrets{GitHubReviewerKey: "-----BEGIN RSA PRIVATE KEY-----\nbm90IGEga2V5\n-----END RSA PRIVATE KEY-----"})("github.com", config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken, ReviewerAppClientID: "Iv23liReviewerApp0001"}); !errors.As(err, new(*codehost.KeyRefusedError)) || !strings.Contains(err.Error(), "the private key of the reviewer App with client ID Iv23liReviewerApp0001") {
		t.Errorf("a key that does not parse: %v", err)
	}
	if slices.Contains(SecretSources(), Source{Name: EnvGitHubReviewerKey, From: FromNowhere}) {
		t.Error("a run's sources name the reviewer's key")
	}
}

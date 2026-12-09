package run

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
)

// What the credentials folder holds: each fixed secret is found in
// the environment, then in its _FILE variable where it has one, then in the
// credentials folder's secrets/, the first found winning; the start's lines
// name each and its source, and no value. What `saasy credentials list`
// prints is credentialscmd's test of this name.
func TestASecretComesFromTheEnvironmentThenTheFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	for _, dir := range []string{folder.Dir, filepath.Join(folder.Dir, "secrets")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	inFolder := map[string]string{EnvAPIKey: "folder-login-token-0123456789", EnvGitHubToken: "folder-github-token-0123456789", EnvGitHubAppKey: "the folder's key"}
	for name, value := range inFolder {
		if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", name), []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keyFile := filepath.Join(base, "app.pem")
	if err := os.WriteFile(keyFile, []byte("the _FILE's key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvAPIKey, testLogin)
	t.Setenv(EnvGitHubToken, "")
	t.Setenv(EnvGitHubAppKey, "")
	t.Setenv(EnvGitHubAppKeyFile, keyFile)
	t.Setenv(EnvGitLabToken, "")

	sources := SecretSources()
	s, err := SecretsFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	// The API key is an account's secret by its name, its source after the
	// hosts'.
	if err := s.AccountsFromEnv([]string{EnvAPIKey}, &sources); err != nil {
		t.Fatal(err)
	}
	if err := s.FromFolder(&folder, sources, nil); err != nil {
		t.Fatal(err)
	}
	if s.Accounts[EnvAPIKey].Reveal() != testLogin || s.GitHub.Reveal() != inFolder[EnvGitHubToken] || s.GitHubAppKey.Reveal() != "the _FILE's key" || s.GitLab != "" {
		t.Errorf("the first found does not win: %q %q %q %q", s.Accounts[EnvAPIKey].Reveal(), s.GitHub.Reveal(), s.GitHubAppKey.Reveal(), s.GitLab.Reveal())
	}
	want := []Source{{EnvGitHubToken, FromFolder}, {EnvGitHubAppKey, EnvGitHubAppKeyFile}, {EnvGitLabToken, FromNowhere}, {EnvAPIKey, FromEnvironment}}
	if !slices.Equal(sources, want) {
		t.Errorf("the sources: %v", sources)
	}
	var logged bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(was)
	SaySources(sources)
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], "secret GH_TOKEN") || !strings.Contains(lines[0], `from="the credentials folder"`) || !strings.Contains(lines[2], `from="not set"`) {
		t.Errorf("the start's lines:\n%s", logged.String())
	}
	for _, value := range []string{testLogin, "the _FILE's key", inFolder[EnvGitHubToken]} {
		if strings.Contains(logged.String(), value) {
			t.Errorf("a line holds a secret's value:\n%s", logged.String())
		}
	}
	// A secret's file the folder may not hold is refused, never read.
	if err := os.Chmod(filepath.Join(folder.Dir, "secrets", EnvGitHubToken), 0o644); err != nil {
		t.Fatal(err)
	}
	var again Secrets
	if err := again.FromFolder(&folder, []Source{{EnvGitHubToken, FromNowhere}}, nil); err == nil || !strings.Contains(err.Error(), "wider than 0600") || again.GitHub != "" {
		t.Errorf("a secret of a wider mode: %v", err)
	}
	if err := os.Chmod(filepath.Join(folder.Dir, "secrets", EnvGitHubToken), 0o600); err != nil {
		t.Fatal(err)
	}

	// Each start that reads the secrets, review's among them: the folder read
	// behind the start's refusals, and not at all past one.
	tm := credentials.TimeMachine
	credentials.TimeMachine = excludesAll{}
	defer func() { credentials.TimeMachine = tm }()
	// A home folder the start can list for its OneDrive folders (gotchas).
	t.Setenv("HOME", t.TempDir())
	p := config.Paths{Root: filepath.Join(base, ".saasy")}
	cfg := config.Default()
	cfg.CredentialsDir = folder.Dir
	if _, err := again.FromMachine(t.Context(), p, cfg, []Source{{EnvGitHubToken, FromNowhere}}, Opener{}); err != nil || again.GitHub.Reveal() != inFolder[EnvGitHubToken] {
		t.Errorf("the folder behind the start's refusals: %v", err)
	}
	cfg.Projects["town"] = config.Project{ArchitectGrants: []string{base}}
	var refused Secrets
	if _, err := refused.FromMachine(t.Context(), p, cfg, []Source{{EnvGitHubToken, FromNowhere}}, Opener{}); err == nil || !strings.Contains(err.Error(), "holds it") || refused.GitHub != "" {
		t.Errorf("a grant over the folder: %v", err)
	}
}

// Who asks for the passphrase: run and review ask for the
// passphrase only when a secret they would take from the folder is sealed,
// once for every such secret; with no terminal to ask at, as for a run the
// daemon starts, that secret is not found, and the refusal names the sealed
// folder; serve opens it at its start whatever it takes (AtStart).
func TestOnlyAReadAsksForThePassphrase(t *testing.T) {
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	base, _ := filepath.EvalSymlinks(t.TempDir())
	folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	inFolder := map[string]string{EnvGitHubToken: "folder-github-token-0123456789", EnvGitLabToken: "folder-gitlab-token-0123456789"}
	for name, value := range inFolder {
		if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const pass = "the passphrase of the folder"
	if err := folder.Encrypt([]byte(pass), nil); err != nil {
		t.Fatal(err)
	}
	asked := 0
	open := func(f credentials.Folder) (*credentials.Key, error) { asked++; return f.OpenKey([]byte(pass)) }
	// Each in the environment: nothing asked, though the folder holds both.
	inEnv := Secrets{Login: testLogin, GitHub: testGitHub}
	f := folder
	if err := inEnv.FromFolder(&f, []Source{{EnvAPIKey, FromEnvironment}, {EnvGitHubToken, FromEnvironment}}, open); err != nil || asked != 0 || f.Key != nil {
		t.Errorf("secrets the environment holds: asked %d, %v", asked, err)
	}
	// Two from the folder: asked once, both read.
	fromFolder := Secrets{Login: testLogin}
	sources := []Source{{EnvAPIKey, FromEnvironment}, {EnvGitHubToken, FromNowhere}, {EnvGitLabToken, FromNowhere}}
	if err := fromFolder.FromFolder(&f, sources, open); err != nil || asked != 1 || f.Key == nil || fromFolder.GitHub.Reveal() != inFolder[EnvGitHubToken] || fromFolder.GitLab.Reveal() != inFolder[EnvGitLabToken] || sources[2].From != FromFolder {
		t.Errorf("two sealed secrets taken: asked %d, %v, %v", asked, sources, err)
	}
	// No terminal: not found, and the refusal names the sealed folder.
	closed := Secrets{Login: testLogin}
	sources = []Source{{EnvGitHubToken, FromNowhere}}
	f = folder
	if err := closed.FromFolder(&f, sources, nil); err != nil || closed.GitHub != "" || sources[0].From != FromClosed {
		t.Errorf("a sealed secret with no terminal: %v, %v", sources, err)
	}
	err := closed.Check(map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityToken}})
	if err == nil || !strings.Contains(err.Error(), "GH_TOKEN is not set (the credentials folder holds it sealed, and is closed") {
		t.Errorf("the refusal of a sealed secret: %v", err)
	}
	// A key that does not open ends the start, naming the secret.
	wrong := func(credentials.Folder) (*credentials.Key, error) { return nil, credentials.ErrWrongPassphrase }
	if err := (&Secrets{}).FromFolder(&f, []Source{{EnvGitLabToken, FromNowhere}}, wrong); err == nil || !strings.Contains(err.Error(), "GITLAB_TOKEN is sealed in the credentials folder, whose key was not opened: the passphrase is wrong") {
		t.Errorf("a key not opened: %v", err)
	}
	// serve's: opened at the start, every secret in the environment.
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.CredentialsDir = folder.Dir
	asked = 0
	at, err := inEnv.FromMachine(t.Context(), config.Paths{Root: filepath.Join(base, ".saasy")}, cfg, []Source{{EnvAPIKey, FromEnvironment}}, Opener{Open: open, AtStart: true})
	if err != nil || at.Key == nil || asked != 1 {
		t.Errorf("opened at the start: asked %d, %v", asked, err)
	}
	// run's: a run the daemon started (--unattended) never asks, a hand run
	// does, each by its opener (fromMachine).
	was := opener
	t.Cleanup(func() { opener = was })
	opener = func() func(credentials.Folder) (*credentials.Key, error) { return open }
	for _, c := range []struct {
		unattended bool
		asks       int
		from       string
	}{{true, 0, FromClosed}, {false, 1, FromFolder}} {
		asked = 0
		s, sources := Secrets{Login: testLogin}, []Source{{EnvGitHubToken, FromNowhere}}
		if _, err := fromMachine(t.Context(), config.Paths{Root: filepath.Join(base, ".saasy")}, cfg, &s, sources, c.unattended, nil); err != nil || asked != c.asks || sources[0].From != c.from {
			t.Errorf("a run, unattended %v: asked %d, %v, %v", c.unattended, asked, sources, err)
		}
	}
}

// excludesAll is a Time Machine that excludes every folder.
type excludesAll struct{}

func (excludesAll) Excluded(context.Context, string) (bool, error) { return true, nil }
func (excludesAll) Exclude(string) error                           { return nil }

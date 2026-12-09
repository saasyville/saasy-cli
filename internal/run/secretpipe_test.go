package run

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// pipeOf is a pipe holding text whole, its write end closed, as the daemon
// leaves it for the run, and its read end's descriptor.
func pipeOf(t *testing.T, text []byte) int {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// A text past the pipe's buffer is written beside the reader.
	go func() {
		_, _ = w.Write(text)
		w.Close()
	}()
	fd, err := syscall.Dup(int(r.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	return fd
}

// A run the daemon starts takes its tokens and the credentials folder's key
// from the pipe it inherits, once, core dumps off first, and the pipe closed
// before anything starts; a sealed secret is then read with that key, no
// passphrase asked; a pipe named and missing, not a pipe, cut short, past its
// bound, or not in its form refuses the run before its claim, with the reason;
// a run started by hand reads its secrets as before, from its environment.
// What the daemon writes and what the child's environment holds is daemon's
// test of this name; the session's environment, claudecode's.
func TestARunsSecretsComeOnAPipe(t *testing.T) {
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	base, _ := filepath.EvalSymlinks(t.TempDir())
	folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	const sealedToken = "folder-gitlab-token-0123456789"
	if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", EnvGitLabToken), []byte(sealedToken), 0o600); err != nil {
		t.Fatal(err)
	}
	const pass = "the passphrase of the folder"
	if err := folder.Encrypt([]byte(pass), nil); err != nil {
		t.Fatal(err)
	}
	key, err := folder.OpenKey([]byte(pass))
	if err != nil {
		t.Fatal(err)
	}
	appKey := testKey()
	held := Secrets{Login: testLogin, LoginVar: EnvAPIKey, GitHub: testGitHub, GitHubAppKey: runner.Secret(appKey)}
	text, err := held.Pipe(key)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), `"ANTHROPIC_API_KEY":`) || strings.Contains(string(text), EnvSetupToken) {
		t.Errorf("the login is not on the pipe as the API key alone")
	}
	// A login named for another variable, or for none, is not written: no
	// session is handed one there.
	for name, s := range map[string]Secrets{
		"the setup token's variable": {Login: testLogin, LoginVar: EnvSetupToken},
		"no variable":                {Login: testLogin},
		"a variable with no login":   {LoginVar: EnvSetupToken},
	} {
		if raw, err := s.Pipe(nil); err == nil || raw != nil || !strings.Contains(err.Error(), "a Claude session is handed its account's key in ANTHROPIC_API_KEY alone") {
			t.Errorf("a login named for %s: %v", name, err)
		}
	}
	// A pipe with no login, a subscription account's run's, names no login
	// among its sources.
	if _, _, none, err := SecretsFromPipe(pipeOf(t, mustPipe(t, Secrets{GitHub: testGitHub}))); err != nil || slices.ContainsFunc(none, func(s Source) bool { return s.Name == EnvAPIKey || s.Name == "" }) || len(none) != 3 {
		t.Errorf("the sources of a pipe with no login: %v, %v", none, err)
	}

	// Read once, core dumps off first, and the pipe closed after.
	var order []string
	was := noCoreDumps
	t.Cleanup(func() { noCoreDumps = was })
	noCoreDumps = func() error { order = append(order, "core dumps off"); return nil }
	fd := pipeOf(t, text)
	s, got, sources, err := SecretsFromPipe(fd)
	if err != nil {
		t.Fatal(err)
	}
	if s.Login != held.Login || s.GitHub != held.GitHub || s.GitHubAppKey.Reveal() != appKey || s.GitLab != "" || got == nil || got.Encoded() != key.Encoded() {
		t.Errorf("the secrets and the key are not the daemon's")
	}
	if len(order) != 1 {
		t.Errorf("core dumps were turned off %d times", len(order))
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); !errors.Is(err, syscall.EBADF) {
		t.Errorf("the pipe is open after it was read: %v", err)
	}
	want := []Source{{EnvAPIKey, FromPipe}, {EnvGitHubToken, FromPipe}, {EnvGitHubAppKey, FromPipe}, {EnvGitLabToken, FromNowhere}}
	if strings.Join(sourceNames(sources), ";") != strings.Join(sourceNames(want), ";") {
		t.Errorf("the sources: %v", sources)
	}
	// Core dumps that cannot be turned off: nothing is read.
	noCoreDumps = func() error { return errors.New("setrlimit refused") }
	fd = pipeOf(t, text)
	if _, _, _, err := SecretsFromPipe(fd); err == nil || !strings.Contains(err.Error(), "setrlimit refused") {
		t.Errorf("core dumps on: %v", err)
	}
	left := make([]byte, len(text)+1)
	if n, _ := syscall.Read(fd, left); n != len(text) {
		t.Errorf("the pipe was read before core dumps were off: %d of %d bytes left", n, len(text))
	}
	syscall.Close(fd)
	noCoreDumps = func() error { return nil }

	// A sealed secret is read with the key from the pipe, and no passphrase
	// is asked; the folder handed on holds the key.
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.CredentialsDir = folder.Dir
	asked := 0
	wasOpener := opener
	t.Cleanup(func() { opener = wasOpener })
	opener = func() func(credentials.Folder) (*credentials.Key, error) {
		return func(credentials.Folder) (*credentials.Key, error) { asked++; return nil, errors.New("asked") }
	}
	opened, err := fromMachine(t.Context(), config.Paths{Root: filepath.Join(base, ".saasy")}, cfg, &s, sources, true, got)
	if err != nil || asked != 0 || s.GitLab.Reveal() != sealedToken || sources[3].From != FromFolder || opened.Key != got {
		t.Errorf("the sealed secret with the pipe's key: asked %d, %v, %v", asked, sources, err)
	}

	// The refusals, each before anything else is done.
	header := func(n int) string { return pipeMagic + " " + strconv.Itoa(n) + "\n" }
	body := `{"ANTHROPIC_API_KEY":"` + testLogin + `"}`
	for name, c := range map[string]struct {
		text, why string
	}{
		"empty":                      {"", "cut short"},
		"no line's end":              {pipeMagic + " 12", "cut short"},
		"a body cut short":           {header(len(body)) + body[:10], "cut short"},
		"a length past its bound":    {header(MaxSecretsPipe+1) + body, "past its bound"},
		"a pipe past its bound":      {header(len(body)) + body + strings.Repeat(" ", MaxSecretsPipe), "past its bound"},
		"another form":               {"saasy-run-secrets/2 " + strconv.Itoa(len(body)) + "\n" + body, "not in the pipe's form"},
		"a length that is no number": {pipeMagic + " +12\n" + body, "not in the pipe's form"},
		"more than the length":       {header(len(body)) + body + "x", "not in the pipe's form"},
		"a key it does not know":     {header(len(`{"GH":"x"}`)) + `{"GH":"x"}`, "not in the pipe's form"},
		"the setup token's field":    {header(len(`{"CLAUDE_CODE_OAUTH_TOKEN":"`+testLogin+`"}`)) + `{"CLAUDE_CODE_OAUTH_TOKEN":"` + testLogin + `"}`, "not in the pipe's form"},
		"not JSON":                   {header(4) + "a=b\n", "not in the pipe's form"},
		"a key that is no key":       {header(len(`{"credentials_key":"AGE-SECRET-KEY-1X"}`)) + `{"credentials_key":"AGE-SECRET-KEY-1X"}`, "not in the pipe's form"},
		"null":                       {header(4) + "null", "not in the pipe's form"},
		"a bracket after the object": {header(len(body)+1) + body + "]", "not in the pipe's form"},
		"a second object":            {header(len(body)+2) + body + "{}", "not in the pipe's form"},
	} {
		_, _, _, err := SecretsFromPipe(pipeOf(t, []byte(c.text)))
		if err == nil || !strings.Contains(err.Error(), c.why) || !strings.Contains(err.Error(), "The run claims nothing") {
			t.Errorf("%s: %v; want %q", name, err, c.why)
		}
		if err != nil && strings.Contains(err.Error(), testLogin) {
			t.Errorf("%s: the refusal says a secret", name)
		}
	}
	// White space after the object is taken.
	if s, _, _, err := SecretsFromPipe(pipeOf(t, []byte(header(len(body)+2)+body+" \n"))); err != nil || s.Login != testLogin {
		t.Errorf("an object and white space after it: %v", err)
	}
	plain, err := os.CreateTemp(t.TempDir(), "plain")
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if _, _, _, err := SecretsFromPipe(int(plain.Fd())); err == nil || !strings.Contains(err.Error(), "not a pipe") {
		t.Errorf("a file that is no pipe: %v", err)
	}
	unused := 900
	for syscall.Fstat(unused, &st) == nil {
		unused++
	}
	if _, _, _, err := SecretsFromPipe(unused); err == nil || !strings.Contains(err.Error(), "no such descriptor open") {
		t.Errorf("a pipe named and missing: %v", err)
	}

	// The command: a pipe that is refused ends the run with its reason before
	// the run reads anything of its own, the credentials folder, the hosts
	// table, and the project among them, and before it writes anything: its
	// config root, which does not exist, is not made. (The root command reads
	// the config for the log level before any command runs, and that read
	// makes nothing.) A pipe named and missing too.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		fd   string
		pipe []byte
		why  string
	}{
		"a pipe cut short":         {"3", []byte(header(len(body)) + body[:5]), "cut short"},
		"a pipe named and missing": {"200", nil, "no such descriptor open"},
	} {
		root := filepath.Join(t.TempDir(), "no-root")
		cmd := exec.Command(self, "run", "ex-1234abc", "--unattended", "--"+SecretsFlag, c.fd)
		cmd.Env = []string{pipeRole + "=1", "HOME=" + t.TempDir(), config.EnvHome + "=" + root, "PATH=" + os.Getenv("PATH")}
		if c.pipe != nil {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write(c.pipe)
			w.Close()
			cmd.ExtraFiles = []*os.File{r}
			defer r.Close()
		}
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), c.why) || !strings.Contains(string(out), "The run claims nothing") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the run made its config root before it read its pipe: %v", name, err)
		}
	}

	// A run started by hand reads its secrets as before: its environment,
	// every variable of them taken out; with a pipe, the environment's are
	// taken out all the same, and none taken.
	t.Setenv(EnvAPIKey, "an-environment-login-token-0123")
	t.Setenv(EnvSetupToken, "an-environment-setup-token-0123")
	t.Setenv(EnvGitHubToken, testGitHub)
	byHand, noKey, handSources, err := secretsAtStart(false, -1)
	if err == nil {
		// The login is an account's secret by its name.
		err = accountsAtStart(false, &byHand, &handSources, []string{EnvAPIKey})
	}
	if err != nil || byHand.Accounts[EnvAPIKey].Reveal() != "an-environment-login-token-0123" || noKey != nil || handSources[0].From != FromEnvironment || handSources[len(handSources)-1] != (Source{EnvAPIKey, FromEnvironment}) {
		t.Errorf("a run by hand: %v, %v", handSources, err)
	}
	for _, name := range EnvNames {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("by hand, %s is left in the environment", name)
		}
	}
	t.Setenv(EnvAPIKey, "an-environment-login-token-0123")
	t.Setenv(EnvSetupToken, "an-environment-setup-token-0123")
	t.Setenv(EnvGitLabToken, "an-environment-gitlab-token-0123")
	daemons, _, _, err := secretsAtStart(true, pipeOf(t, text))
	if err != nil || daemons.Login != held.Login || daemons.GitLab != "" {
		t.Errorf("a run the daemon started takes its environment's secrets: %v", err)
	}
	for _, name := range EnvNames {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("with a pipe, %s is left in the environment", name)
		}
	}
}

// mustPipe is what the daemon writes on the pipe of a run holding s, with no
// folder's key.
func mustPipe(t *testing.T, s Secrets) []byte {
	t.Helper()
	raw, err := s.Pipe(nil)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sourceNames(sources []Source) []string {
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = s.Name + "=" + s.From
	}
	return out
}

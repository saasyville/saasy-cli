package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `saasy serve` moves the machine's config into its own folder at its start,
// run from a terminal, once every project's workspace closes the folder, and
// says so in one line, before anything else of its start refuses it (here, the
// secrets missing); with a workspace whose settings do not close it yet, it
// starts on the old place and says, in one line, to run `saasy charter sync`;
// started from the Architect's session it does not start, and moves nothing.
func TestTheConfigMovesIntoItsOwnFolder(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	// A home folder the start can list for its OneDrive folders
	// (.saasy/blueprints/knowledge/gotchas.md).
	t.Setenv("HOME", t.TempDir())
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	p := config.Paths{Root: root}
	if err := os.WriteFile(p.OldConfig(), []byte("schema_version = 1\n[projects.town]\nrecords_remote = \"\"\nstudio_remote = \"\"\ncharter_remote = \"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serve := func() (string, error) {
		var stderr bytes.Buffer
		cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &stderr}, "test")
		cmd.SetArgs([]string{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(t.Context())
		err := cmd.Execute()
		return stderr.String(), err
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	if said, err := serve(); err == nil || said != "" {
		t.Errorf("serve from the session: %q, %v", said, err)
	}
	if _, err := os.Lstat(p.OldConfig()); err != nil {
		t.Fatalf("serve from the session moved the config: %v", err)
	}
	t.Setenv(config.EnvSession, "")
	// The workspace has no settings yet: the config stays, and serve reads it
	// at its old place.
	said, err := serve()
	if err == nil || !strings.Contains(err.Error(), "is not set") {
		t.Fatalf("serve started with no secrets, or stopped before reading the config: %v", err)
	}
	if want := "the machine's config stays at its old place, " + p.OldConfig() + ", until every project's workspace closes its own folder, " + p.ConfigDir() + ", and project town's does not yet: run `saasy charter sync --project town` from a terminal, which writes it and moves the config\n"; said != want {
		t.Errorf("serve said %q, want %q", said, want)
	}
	if _, err := os.Lstat(p.OldConfig()); err != nil {
		t.Fatalf("the config moved before the workspace closed its folder: %v", err)
	}
	// Once the workspace's settings close the folder, as saasy writes them.
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(p.Workspace("town"), ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	closed := `{"permissions": {"deny": ["Edit(/` + real + `/config/**)"]}, "sandbox": {"filesystem": {"denyWrite": ["` + real + `/config"]}}}`
	if err := os.WriteFile(settings, []byte(closed), 0o600); err != nil {
		t.Fatal(err)
	}
	if said, err = serve(); err == nil {
		t.Fatal("serve started with no secrets")
	}
	if want := "moved the machine's config from " + p.OldConfig() + " into its own folder, " + p.ConfigDir() + "\n"; said != want {
		t.Errorf("serve said %q, want %q", said, want)
	}
	if _, err := os.Lstat(p.OldConfig()); err == nil {
		t.Error("the config is still at its old place")
	}
	if _, err := config.Read(p); err != nil {
		t.Errorf("the config in its own folder: %v", err)
	}
}

// `saasy serve` is refused at its start wherever the session's marker is set
// to the Architect's value or another that is not empty, naming a terminal,
// before it takes a secret out of its environment or moves the config, and
// starts no daemon; with the marker empty its start goes on past the
// refusal, the secret read and the config moved. Its help says so.
func TestServeIsRefusedUnderAnySessionsMarker(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv("HOME", t.TempDir())
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	p := config.Paths{Root: root}
	old := "schema_version = 1\n"
	if err := os.WriteFile(p.OldConfig(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	started := false
	was := startServe
	startServe = func(context.Context, Options) error { started = true; return nil }
	t.Cleanup(func() { startServe = was })
	serve := func() (string, error) {
		var stderr bytes.Buffer
		cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &stderr}, "test")
		cmd.SetArgs([]string{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(t.Context())
		err := cmd.Execute()
		return stderr.String(), err
	}
	for _, value := range []string{config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, value)
		t.Setenv(run.EnvGitHubToken, "github-token-of-twenty-chars")
		said, err := serve()
		for _, want := range []string{config.EnvSession + " is set", "start it from a terminal"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s=%s: %v; want it refused saying %q", config.EnvSession, value, err, want)
			}
		}
		if said != "" {
			t.Errorf("%s=%s: serve said %q", config.EnvSession, value, said)
		}
		if raw, err := os.ReadFile(p.OldConfig()); err != nil || string(raw) != old {
			t.Errorf("%s=%s: the config moved: %v", config.EnvSession, value, err)
		}
		if _, set := os.LookupEnv(run.EnvGitHubToken); !set {
			t.Errorf("%s=%s: the refused start took %s out of its environment", config.EnvSession, value, run.EnvGitHubToken)
		}
	}
	if started {
		t.Error("a daemon was started under the session's marker")
	}
	t.Setenv(config.EnvSession, "")
	said, err := serve()
	if err == nil || strings.Contains(err.Error(), config.EnvSession) || !strings.Contains(said, "moved the machine's config") {
		t.Errorf("serve with the marker empty: %q, %v; want its start past the refusal", said, err)
	}
	if _, set := os.LookupEnv(run.EnvGitHubToken); set {
		t.Errorf("serve with the marker empty left %s in its environment", run.EnvGitHubToken)
	}

	if help := strings.Join(strings.Fields(newServeCmd(&cli.Output{}, "test").Long), " "); !strings.Contains(help, "refused wherever "+config.EnvSession+" is set to any value but the empty one") {
		t.Errorf("serve's help does not say the marker refuses it:\n%s", help)
	}
}

// `saasy serve`, at its start from a terminal, writes a config in its folder
// whose accounts table has the shape before this one again in the new shape,
// every account kept, and says so in one line, before anything else of its
// start refuses it; started from the Architect's session it writes nothing.
// The config package holds the rest (the test of this name there), and
// charter sync's the charter's.
func TestTheAccountsMoveToTheNewShapeAtServesStartAndCharterSync(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv("HOME", t.TempDir())
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	p := config.Paths{Root: root}
	old := "schema_version = 1\n[accounts.claude]\nserver = \"anthropic\"\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n"
	if err := os.MkdirAll(p.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Config(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	serve := func() string {
		var stderr bytes.Buffer
		cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &stderr}, "test")
		cmd.SetArgs([]string{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(t.Context())
		if err := cmd.Execute(); err == nil {
			t.Fatal("serve started with no secrets")
		}
		return stderr.String()
	}
	readFile := func(t *testing.T, path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	if said := serve(); said != "" || readFile(t, p.Config()) != old {
		t.Errorf("serve from the session: %q", said)
	}
	t.Setenv(config.EnvSession, "")
	if said, want := serve(), "wrote the machine's config, "+p.Config()+", again with its accounts table in its new shape, [accounts.<server>.<name>], every account keeping its name, kind, and secret\n"; said != want {
		t.Errorf("serve said %q, want %q", said, want)
	}
	if text := readFile(t, p.Config()); strings.Contains(text, "server =") || !strings.Contains(text, "[accounts.anthropic.claude]") || !strings.Contains(text, `secret = "TEAM_KEY"`) {
		t.Errorf("the config after serve's start:\n%s", text)
	}
}

// Serve's start reads an account's secret named after the login variable
// from its _FILE alone, which the scrub of run.EnvNames takes out first, and
// refuses it with both set. Run's and the list's rows are the tests of run
// and credentialscmd.
func TestServeReadsALoginNamesFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv("HOME", t.TempDir())
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	missing := filepath.Join(t.TempDir(), "no-such-file")
	for _, name := range []string{run.EnvAPIKey} {
		cfg := config.Default()
		cfg.Accounts = config.Accounts{config.ServerAnthropic: {"claude": {Kind: config.AccountAPIKey, Secret: name}}}
		if err := config.Save(config.Paths{Root: root}, cfg); err != nil {
			t.Fatal(err)
		}
		serve := func() error {
			cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, "test")
			cmd.SetArgs([]string{})
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetContext(t.Context())
			return cmd.Execute()
		}
		t.Setenv(name, "")
		t.Setenv(name+"_FILE", missing)
		if err := serve(); err == nil || !strings.Contains(err.Error(), name+"_FILE names \""+missing+"\"") {
			t.Errorf("%s's file is not read at serve's start: %v", name, err)
		}
		t.Setenv(name, "a-value-0123456789012345")
		t.Setenv(name+"_FILE", missing)
		if err := serve(); err == nil || !strings.Contains(err.Error(), name+" and "+name+"_FILE are both set") {
			t.Errorf("%s and its file both set at serve's start: %v", name, err)
		}
	}
}

// With a config naming an anthropic account's secret and an openai api_key
// account's, each by a name outside run.EnvNames, neither variable nor its
// _FILE variable is left in the daemon's own environment once its start goes
// on, so no child inherits one (childEnv drops run.EnvNames alone); the openai
// one is read as the anthropic one is, a value that is no token refused at
// the start. run's, review's, and architect's halves are their tests of this
// name.
func TestNoProgramSaasyStartsHoldsAnAccountsSecret(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv("HOME", t.TempDir())
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	cfg := config.Default()
	cfg.Accounts = config.Accounts{
		config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}},
		config.ServerOpenAI:    {"okey": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}},
	}
	if err := config.Save(config.Paths{Root: root}, cfg); err != nil {
		t.Fatal(err)
	}
	// Made of two parts, so that this file holds no token as written.
	t.Setenv("TEAM_CLAUDE_KEY", "sk-ant-"+"api03-not-a-real-key-0123456789")
	t.Setenv("TEAM_CLAUDE_KEY_FILE", "")
	t.Setenv("TEAM_OPENAI_KEY", "sk-proj-"+"not-a-real-key-0123456789")
	t.Setenv("TEAM_OPENAI_KEY_FILE", "")
	serve := func() error {
		cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, "test")
		cmd.SetArgs([]string{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(t.Context())
		return cmd.Execute()
	}
	// Refused by the hosts' check, after the secrets are read and taken out.
	if err := serve(); err == nil || !strings.Contains(err.Error(), run.EnvGitHubToken+" is not set") {
		t.Errorf("serve's start: %v", err)
	}
	for _, name := range []string{"TEAM_CLAUDE_KEY", "TEAM_CLAUDE_KEY_FILE", "TEAM_OPENAI_KEY", "TEAM_OPENAI_KEY_FILE"} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("the daemon's own environment still holds %s", name)
		}
	}
	// The openai one read: a value that is no token refused before the hosts.
	t.Setenv("TEAM_OPENAI_KEY", "x")
	if err := serve(); err == nil || !strings.Contains(err.Error(), "TEAM_OPENAI_KEY is 1 bytes long") {
		t.Errorf("serve's start on an openai key that is no token: %v", err)
	}
	if _, set := os.LookupEnv("TEAM_OPENAI_KEY"); set {
		t.Error("the daemon's own environment still holds TEAM_OPENAI_KEY")
	}
}

// With a config that lacks the pin, serve is refused, saying it has no pin,
// once the hosts' check has passed: before it, the hosts' refusal is said.
// The daemon is not started, so neither a serve lock nor a lease is made.
func TestServeWithNoPinIsRefusedAfterTheHostsCheck(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.EnvSession, "")
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	p := config.Paths{Root: root}
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	started := false
	was := startServe
	startServe = func(context.Context, Options) error { started = true; return nil }
	t.Cleanup(func() { startServe = was })
	serve := func() error {
		cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, "test")
		cmd.SetArgs([]string{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(t.Context())
		return cmd.Execute()
	}
	const noPin = "this machine has no pin, so no daemon starts on it"
	if err := serve(); err == nil || !strings.Contains(err.Error(), run.EnvGitHubToken+" is not set") || strings.Contains(err.Error(), noPin) {
		t.Errorf("serve with no pin and the hosts' secret missing: %v", err)
	}
	t.Setenv(run.EnvGitHubToken, "github-token-of-twenty-chars")
	if err := serve(); err == nil || !strings.Contains(err.Error(), noPin) || !strings.Contains(err.Error(), "`saasy pin set` pins it") {
		t.Errorf("serve with no pin once the hosts' check passed: %v", err)
	}
	if started {
		t.Error("the daemon was started with no pin")
	}
	if _, err := os.Lstat(p.ServeLock("p")); err == nil {
		t.Error("the serve lock was made with no pin")
	}
}

// The command hands the daemon how many lanes of each kind the machine's config
// gives it, for the time until a tick has read the config.
func TestServeHandsTheDaemonTheMachinesNumbersOfLanes(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.EnvSession, "")
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	t.Setenv(run.EnvGitHubToken, "github-token-of-twenty-chars")
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{}
	tool := config.PinnedTool{Version: "1.0.0", Path: "/nowhere/tool", SHA256: strings.Repeat("0", 64)}
	cfg.Pin = &config.Pin{Claude: tool, Runtime: tool, Node: tool}
	cfg.Daemon.MaxBuilderLanesPerMachine, cfg.Daemon.MaxCILanesPerMachine = 7, 3
	must(t, config.Save(config.Paths{Root: root}, cfg))
	logger, was := slog.Default(), startServe
	t.Cleanup(func() { slog.SetDefault(logger); startServe = was })
	var got Options
	startServe = func(_ context.Context, o Options) error { got = o; return nil }
	cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, "test")
	cmd.SetArgs([]string{})
	cmd.SetContext(t.Context())
	if err := cmd.Execute(); err != nil || got.Cap != 7 || got.CILanes != 3 {
		t.Errorf("the daemon was handed %d machine Builder lanes and %d CI lanes, want 7 and 3: %v", got.Cap, got.CILanes, err)
	}
}

// `saasy serve` exits as main ends it (cli.Fail): 0 after a clean stop, and 1
// on an error, a lost lease among them, the error it prints holding none of
// the secrets the daemon holds, here the host's token and an account's key,
// each of no form the scrub knows, so that it is taken out only because the
// daemon holds it.
func TestServeExitsZeroAfterACleanStopAndOneOnAnError(t *testing.T) {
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
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}}}
	if err := config.Save(config.Paths{Root: root}, cfg); err != nil {
		t.Fatal(err)
	}
	token, key := "github-token-of-twenty-chars", "team-claude-key-of-no-form-0123456789"
	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })
	var ends error
	started := 0
	was := startServe
	startServe = func(context.Context, Options) error { started++; return ends }
	t.Cleanup(func() { startServe = was })
	exit := func() (int, string) {
		// Set again for each start, which takes them out of its environment.
		t.Setenv(run.EnvGitHubToken, token)
		t.Setenv("TEAM_CLAUDE_KEY", key)
		t.Setenv("TEAM_CLAUDE_KEY_FILE", "")
		var stderr bytes.Buffer
		out := &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &stderr}
		cmd := newServeCmd(out, "test")
		cmd.SetArgs([]string{})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(t.Context())
		if err := cmd.Execute(); err != nil {
			return cli.Fail(out, err), stderr.String()
		}
		return 0, stderr.String()
	}

	if code, said := exit(); code != 0 || said != "" {
		t.Errorf("serve after a clean stop: exit %d, %q", code, said)
	}
	for name, err := range map[string]error{
		"a lost lease": fmt.Errorf("%w: the daemon held %s and %s", ErrLeaseLost, token, key),
		"an error":     fmt.Errorf("the records could not be read with %s and %s", token, key),
	} {
		ends = err
		code, said := exit()
		if words, _, _ := strings.Cut(err.Error(), token); code != 1 || !strings.HasPrefix(said, "error: "+words) {
			t.Errorf("serve after %s: exit %d, %q", name, code, said)
		}
		if strings.Contains(said, token) || strings.Contains(said, key) || strings.Contains(said, "key-of-no-form") {
			t.Errorf("serve after %s printed a secret: %q", name, said)
		}
	}
	if started != 3 {
		t.Errorf("the daemon was started %d times, want once for each serve", started)
	}
}

// Neither a regular file, nor a pipe, nor a writer that is no file is taken
// for a terminal: the daemon's log is said in text on none of them.
func TestARegularFileAPipeAndANonFileWriterAreNotTakenForATerminal(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	for name, out := range map[string]io.Writer{"a regular file": file, "a pipe": w, "a writer that is no file": &bytes.Buffer{}} {
		if isTerminal(out) {
			t.Errorf("%s is taken for a terminal", name)
		}
	}
}

// The daemon's signals: a hang-up reopens the log; the first stop is
// logged and the daemon goes on to its clean stop; the second exits at once.
func TestSignalsReopenStopAndExit(t *testing.T) {
	hup := make(chan os.Signal, 1)
	stop := make(chan os.Signal, 2)
	reopened := 0
	reopen := func() error {
		reopened++
		if reopened == 2 {
			return errors.New("disk full")
		}
		return nil
	}
	exited := make(chan int, 1)
	exit := func(code int) { exited <- code }
	killed := 0
	kill := func() { killed++ }
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	done := make(chan struct{})
	go func() {
		handleSignals(hup, stop, reopen, kill, exit, log)
		close(done)
	}()

	hup <- syscall.SIGHUP
	hup <- syscall.SIGHUP
	stop <- os.Interrupt
	// Each is handled in order on the one goroutine: the next send is taken
	// only after the one before was handled.
	select {
	case code := <-exited:
		t.Fatalf("exited with %d on the first stop", code)
	case <-time.After(50 * time.Millisecond):
	}
	stop <- syscall.SIGTERM
	select {
	case code := <-exited:
		if code != 130 {
			t.Errorf("exit code %d, want 130", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second stop did not exit")
	}
	<-done
	got := logged.String()
	for _, want := range []string{"log reopened", "disk full", "stop asked", "signal=interrupt", "a second stop", "signal=terminated"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in the log:\n%s", want, got)
		}
	}
	if reopened != 2 {
		t.Errorf("the log was reopened %d times, want 2", reopened)
	}
	if killed != 1 {
		t.Errorf("the children were killed %d times, want once, on the second stop", killed)
	}
}

// Serve's help gives the bound a stopping daemon gives its children,
// childStopBound, which counts the retry's write, the salvage, and the ask
// of the open pull request.
func TestServesHelpGivesTheStopsBound(t *testing.T) {
	if got := childStopBound.Round(time.Minute); got != 22*time.Minute {
		t.Fatalf("the stop bound is %s; the help says twenty-two minutes", got)
	}
	long := newServeCmd(nil, "test").Long
	help := strings.Join(strings.Fields(long), " ")
	if !strings.Contains(help, "kills what is left after twenty-two minutes") || strings.Contains(help, "sixteen") || strings.Contains(help, "twenty-one") {
		t.Errorf("serve's help does not give the stop's bound of twenty-two minutes:\n%s", long)
	}
}

// Serve's help says the pick as it is, one queue for a repository in which the
// tasks that hold a lane go first, and the mark as the poll moves it,
// no further than the review acted on and not at all while the ticket waits.
func TestServesHelpSaysThePickAndTheMarkAsTheyAre(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	for _, want := range []string{
		"starts a run for each task at ready or at changes_requested whose dependencies are done",
		"A repository's tasks wait in one queue, whichever builder each is for: those that hold a repo Builder lane first, then the urgent, then by priority, then the oldest. A task that cannot start holds up none behind it",
		"the ticket's last_review moves to each review read up to and including the one acted on, and not at all while the ticket waits at changes_requested",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("serve's help lacks %q:\n%s", want, help)
		}
	}
	if strings.Contains(help, "a builder's turn") || strings.Contains(help, "each ready task") || strings.Contains(help, "moves past every review read") {
		t.Errorf("serve's help keeps the old words:\n%s", help)
	}
}

// Serve's help names the config's key for how many machine Builder lanes there
// are, with its default, and no older one.
func TestServesHelpNamesTheKeyOfTheMachinesBuilderLanes(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	for _, want := range []string{"max_builder_lanes_per_machine", "[daemon]", fmt.Sprintf("%d by default", config.DefaultMaxBuilderLanesPerMachine), "machine Builder lane"} {
		if !strings.Contains(help, want) {
			t.Errorf("serve's help lacks %q:\n%s", want, help)
		}
	}
	if strings.Contains(help, "max_runs") {
		t.Errorf("serve's help names the old key:\n%s", help)
	}
}

// Serve's help names the command that changes each of the machine's two numbers of
// lanes, beside what the number counts.
func TestServesHelpNamesTheCommandThatChangesTheMachinesNumbersOfLanes(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	_, builders, _ := strings.Cut(help, "max_builder_lanes_per_machine, in the [daemon] table of the config")
	builders, ci, _ := strings.Cut(builders, "max_ci_lanes_per_machine, in the same table")
	testutil.SaysEach(t, "serve's help of the machine Builder lanes", builders, "`saasy lanes set` changes the number", "with no restart", "stops no run that goes")
	testutil.SaysEach(t, "serve's help of the CI lanes", ci, "`saasy lanes set` changes this number too", "with no restart", "stops no gate that goes")
}

// Serve's help says that the check of merged tests and the gates keep out of
// each other's way: which of them waits, and for how long.
func TestServesHelpSaysThatTheCheckTakesEveryCILane(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	testutil.SaysEach(t, "serve's help", help,
		"check of merged tests, below, takes every CI lane for each piece of its work, however many there are",
		"starts one only where no gate goes or waits, of any project", "a gate that comes while a piece goes waits for that piece",
		"a run a person starts is not held back, though its gate waits for the piece",
		"only while no run of the project goes on this machine and no gate of any project runs its commands here or waits for a CI lane")
}

// Serve's help says what a second Ctrl-C leaves: the runs and their sessions
// killed at once, and each run's clone spared for a person with the commits it
// holds that origin does not.
func TestServesHelpSaysWhatASecondCtrlCLeaves(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	if want := "A second Ctrl-C kills the runs and their sessions at once, leaving each run's clone, with the commits it holds that origin does not, spared for a person, and exits without releasing the lease"; !strings.Contains(help, want) {
		t.Errorf("serve's help lacks %q:\n%s", want, help)
	}
}

// Serve's help says what starts a round, round 1 being the opening pull
// request, and that a round past the threshold waits for the Chief's
// approval.
func TestServesHelpSaysWhatStartsARound(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	if want := "That move starts the ticket's next round, its rounds raised by one, round 1 being its opening pull request; a round past the Builder's rounds_before_approval (2 by default, in its table of the charter) waits for the Chief, the ticket written blocked in that move and watched for a merge or a close, until saasy ticket approve or a close"; !strings.Contains(help, want) {
		t.Errorf("serve's help lacks %q:\n%s", want, help)
	}
}

// The stop bound is the sum of what a child's end can take after the stop
// signal, the salvage, the ask that tells the open pull request of a push no
// gate verdict follows, and the end's records write after them among them,
// and the backstop's kill comes before the time after which a run is dead on
// any machine.
func TestTheStopBoundCountsTheSalvage(t *testing.T) {
	const grace, bridgeCall, salvage, unjudgedAsk, endWrite = 20 * time.Second, 5 * time.Minute, 5 * time.Minute, time.Minute, 5 * time.Minute
	if want := grace + bridgeCall + salvage + unjudgedAsk + endWrite + retryTimeout + 40*time.Second; childStopBound != want {
		t.Errorf("childStopBound is %s, want %s", childStopBound, want)
	}
	if backstopGrace+childStopBound >= deadPast {
		t.Errorf("the backstop kills %s past the bound, not before a run is dead anywhere, %s past it", backstopGrace+childStopBound, deadPast)
	}
}

// Serve's help names no gh, and says each run sends the credential of its
// host's mode itself: GH_TOKEN in token mode, a token minted for its
// repository in app mode.
func TestServesHelpSaysTheRunSendsTheTokenItself(t *testing.T) {
	long := newServeCmd(nil, "test").Long
	help := strings.Join(strings.Fields(long), " ")
	if regexp.MustCompile(`\bgh\b`).MatchString(help) {
		t.Errorf("serve's help names gh:\n%s", long)
	}
	if want := "each run sends GitHub's API the credential of its host's mode itself, GH_TOKEN in token mode and a token minted for its repository alone in app mode, and no host CLI is run by the daemon or its runs"; !strings.Contains(help, want) {
		t.Errorf("serve's help lacks %q:\n%s", want, long)
	}
	if stale := "each run sends GH_TOKEN to GitHub's API itself"; strings.Contains(help, stale) {
		t.Errorf("serve's help says %q, which app mode does not:\n%s", stale, long)
	}
}

// Serve's help carries the table of secrets and how the hosts table is
// read, and says what the daemon says of each host at start.
func TestServesHelpCarriesTheSecretsAndTheHosts(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	for _, want := range []string{
		run.EnvAPIKey, run.EnvGitHubToken, run.EnvGitHubAppKey, run.EnvGitHubAppKeyFile, run.EnvGitLabToken,
		`[hosts."<name>"]`, "A config with no hosts table is read as github.com in token mode",
		`"host <name>: <kind>, <mode>", and nothing of any secret`, "naming the host, the mode, and the variable",
		"in app mode the mode is followed by the App's client ID, which is not one, that its key was read and taken by GitHub, and the App's bot",
		"asks GitHub at start who the App is, with a token the App's key signs, and does not start, naming the host, when GitHub does not take the key",
		"when GitHub does not take the key, or when the host's table names an App saasy cannot ask about (no client ID, a host other than github.com), which no wait mends, and on nothing else: when GitHub is not reached, answers with a server error, or does not answer in time, the daemon starts, says so as a warning in the host's line, and every run asks GitHub again before its claim",
		"unless the Builder's entry in the charter says unattended_in_weaker_mode = true",
		`or "its key read; GitHub not reached at start:" and why`,
	} {
		if !strings.Contains(help, want) {
			t.Errorf("serve's help lacks %q:\n%s", want, help)
		}
	}
}

// The daemon says at start, per host of the table and in order, its kind
// and its mode, the App's client ID after app mode, that the App's key was
// read and GitHub took it, and the App's bot, and nothing of any secret, with
// every one set in its environment.
func TestTheDaemonSaysEachHostAndNoSecret(t *testing.T) {
	t.Setenv(run.EnvAPIKey, "login-token-of-twenty-chars")
	t.Setenv(run.EnvGitHubToken, "github-token-of-twenty-chars")
	t.Setenv(run.EnvGitHubAppKey, "-----BEGIN RSA PRIVATE KEY-----\nbm90IGEga2V5\n-----END RSA PRIVATE KEY-----")
	t.Setenv(run.EnvGitLabToken, "gitlab-token-of-twenty-chars")
	hosts := map[string]config.Host{
		"gitlab.example.org": {Kind: config.HostGitLab, Identity: config.IdentityToken},
		"github.com":         {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient"},
		"ghe.example.com":    {Kind: config.HostGitHub, Identity: config.IdentityToken},
	}
	apps, err := askApps(t.Context(), hosts, func(_ context.Context, name string, h config.Host) (string, error) {
		return "example[bot]", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	sayHosts(slog.New(slog.NewJSONHandler(&out, nil)), hosts, apps)
	var said []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("not a JSON line: %s", line)
		}
		said = append(said, rec["msg"].(string))
	}
	if strings.Join(said, "\n") != "host ghe.example.com: github, token\nhost github.com: github, app Iv23liTestClient, its key read and taken by GitHub, as example[bot]\nhost gitlab.example.org: gitlab, token" {
		t.Errorf("the daemon said:\n%s", out.String())
	}
	for _, value := range []string{"login-token", "github-token", "PRIVATE KEY", "bm90IGEga2V5", "gitlab-token"} {
		if strings.Contains(out.String(), value) {
			t.Errorf("the daemon said a secret's value (%s):\n%s", value, out.String())
		}
	}
}

// A daemon whose App's key GitHub does not take fails to start, naming the
// host and the App; only a host in app mode is asked, and a daemon started
// with no way to ask refuses one. Nothing but a refused key stops it: GitHub
// not reached is a warning in the host's line, and the daemon goes on.
func TestADaemonWhoseAppIsRefusedDoesNotStart(t *testing.T) {
	hosts := map[string]config.Host{
		"github.com":         {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient"},
		"gitlab.example.org": {Kind: config.HostGitLab, Identity: config.IdentityToken},
	}
	var asked []string
	_, err := askApps(t.Context(), hosts, func(_ context.Context, name string, _ config.Host) (string, error) {
		asked = append(asked, name)
		return "", &codehost.KeyRefusedError{Reason: "GitHub did not take the JSON Web Token signed with the private key of the GitHub App with client ID Iv23liTestClient (401: A JSON web token could not be decoded)"}
	})
	if err == nil || !strings.HasPrefix(err.Error(), "host github.com, a github host in app mode with the App Iv23liTestClient, so the daemon does not start: GitHub did not take the JSON Web Token") {
		t.Errorf("a refused key: %v", err)
	}
	if len(asked) != 1 {
		t.Errorf("the hosts asked: %v, want github.com alone", asked)
	}
	// A key that does not parse, wrapped as run.AskApp wraps it, stops it too.
	if _, err := askApps(t.Context(), hosts, func(context.Context, string, config.Host) (string, error) {
		return "", fmt.Errorf("a github host in app mode in the hosts table, and %w", &codehost.KeyRefusedError{Reason: "its PEM block does not parse as an RSA private key"})
	}); err == nil || !strings.Contains(err.Error(), "so the daemon does not start") {
		t.Errorf("a key that does not parse: %v", err)
	}
	// A host the config cannot make an App's adapter of never asked GitHub:
	// it stops the daemon too, through run's own adapter, and is never said
	// to be GitHub not reached.
	for name, h := range map[string]config.Host{
		"ghe.example.com": {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient"},
		"github.com":      {Kind: config.HostGitHub, Identity: config.IdentityApp},
	} {
		_, err := askApps(t.Context(), map[string]config.Host{name: h}, run.AskApp("test", run.Secrets{}))
		if err == nil || !strings.Contains(err.Error(), "host "+name+", a github host in app mode") || !strings.Contains(err.Error(), "so the daemon does not start") || strings.Contains(err.Error(), "not reached") {
			t.Errorf("%s, a config refusal: %v", name, err)
		}
	}
	for _, failure := range []string{
		`asking GitHub about the GitHub App with client ID Iv23liTestClient: Get "https://api.github.com/app": dial tcp: lookup api.github.com: no such host`,
		"asking GitHub about the GitHub App with client ID Iv23liTestClient: GET /app answered 503 (Service Unavailable)",
		`asking GitHub about the GitHub App with client ID Iv23liTestClient: Get "https://api.github.com/app": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`,
	} {
		apps, err := askApps(t.Context(), hosts, func(context.Context, string, config.Host) (string, error) {
			return "", errors.New(failure)
		})
		if err != nil {
			t.Errorf("GitHub not reached stops the daemon: %v", err)
			continue
		}
		var out bytes.Buffer
		sayHosts(slog.New(slog.NewJSONHandler(&out, nil)), hosts, apps)
		want := "host github.com: github, app Iv23liTestClient, its key read; GitHub not reached at start: " + failure
		var rec map[string]any
		if err := json.Unmarshal([]byte(strings.Split(out.String(), "\n")[0]), &rec); err != nil || rec["msg"] != want || rec["level"] != "WARN" {
			t.Errorf("the host's line:\n%s\nwant a warning: %s", out.String(), want)
		}
	}
	if _, err := askApps(t.Context(), hosts, nil); err == nil || !strings.Contains(err.Error(), "no way to ask GitHub about an App") {
		t.Errorf("no way to ask: %v", err)
	}
	if apps, err := askApps(t.Context(), map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityToken}}, nil); err != nil || len(apps) != 0 {
		t.Errorf("a table with no App: %v, %v", apps, err)
	}
}

// A child gets each secret the daemon holds by its name, the App's key by its
// value whichever way it came, and nothing of a secret's variable that the
// daemon's own environment still held: a key file's variable beside the key's
// value would have the child refuse both. The secrets are on the child's pipe,
// and its environment holds none of them.
func TestAChildGetsEachSecretByName(t *testing.T) {
	const key = "-----BEGIN RSA PRIVATE KEY-----\nbm90IGEga2V5\n-----END RSA PRIVATE KEY-----"
	secrets := run.Secrets{Login: "login-token-of-twenty-chars", LoginVar: run.EnvAPIKey, GitHub: "github-token-of-twenty-chars", GitHubAppKey: key, GitLab: "gitlab-token-of-twenty-chars"}
	environ := []string{"PATH=/usr/bin", config.EnvSession + "=architect", run.EnvGitHubAppKeyFile + "=/keys/app.pem", run.EnvGitHubToken + "=an-old-one", "HOME=/home/mayor"}
	got := strings.Join(childEnv(environ), "\n")
	if want := "PATH=/usr/bin\nHOME=/home/mayor"; got != want {
		t.Errorf("the child's environment:\n%s\nwant:\n%s", got, want)
	}
	raw, err := secrets.Pipe(nil)
	if err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(key)
	for _, want := range []string{
		`"` + run.EnvAPIKey + `":"login-token-of-twenty-chars"`, `"` + run.EnvGitHubToken + `":"github-token-of-twenty-chars"`,
		`"` + run.EnvGitHubAppKey + `":` + string(quoted), `"` + run.EnvGitLabToken + `":"gitlab-token-of-twenty-chars"`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the child's pipe does not hand on %s by its name", want[:strings.Index(want, ":")])
		}
	}
	if strings.Contains(string(raw), "/keys/app.pem") || strings.Contains(string(raw), run.EnvGitHubAppKeyFile) {
		t.Error("the child's pipe names the key's file, which it would read again")
	}
}

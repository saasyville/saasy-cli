package credentialscmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// pinClaude pins a copy of the vendor CLI where `saasy pin set` keeps it,
// the runtime, and its interpreter in the machine's config, and returns the
// copy's real path. Each is pinned at its real path, which the pin's check
// holds a pinned file to, so a temp folder reached through a link refuses
// none of them.
func pinClaude(t *testing.T, p config.Paths) string {
	t.Helper()
	if err := os.MkdirAll(p.Tools(), 0o700); err != nil {
		t.Fatal(err)
	}
	tools, _ := filepath.EvalSymlinks(p.Tools())
	cli := filepath.Join(tools, "claude", pin.TestedClaude, "claude")
	others, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{cli: "claude", filepath.Join(others, "node"): "node", filepath.Join(others, "srt", "cli.js"): "srt",
		filepath.Join(others, "srt", "package.json"): `{"name": "@anthropic-ai/sandbox-runtime", "version": "1.0.0"}`}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sum, _ := pin.HashFile(cli)
	nodeSum, _ := pin.HashInterpreter(filepath.Join(others, "node"))
	srtSum, _ := pin.HashTree(filepath.Join(others, "srt"))
	cfg, _ := config.Read(p)
	cfg.Pin = &config.Pin{Claude: config.PinnedTool{Version: pin.TestedClaude, Path: cli, SHA256: sum}, Runtime: config.PinnedTool{Version: "1.0.0", Path: filepath.Join(others, "srt", "cli.js"), SHA256: srtSum},
		Node: config.PinnedTool{Version: "1.0.0", Path: filepath.Join(others, "node"), SHA256: nodeSum}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	return cli
}

// standIn puts a stand-in for the pinned CLI's sign-in and sign-out, and a
// terminal, in place for the test: the sign-in leaves a login file of mode
// 0, which no open can read, and the boundary each was given is kept.
func standIn(t *testing.T) (*credentials.ClaudeBoundary, *int) {
	t.Helper()
	wasTerminal, wasRun, wasNow := terminal, runClaude, now
	t.Cleanup(func() { terminal, runClaude, now = wasTerminal, wasRun, wasNow })
	terminal = func() bool { return true }
	var given credentials.ClaudeBoundary
	signedOut := 0
	runClaude = func(b credentials.ClaudeBoundary) (func(context.Context, string) error, func(context.Context, string) error) {
		given = b
		return func(_ context.Context, folder string) error {
				os.Remove(filepath.Join(folder, ".credentials.json"))
				return os.WriteFile(filepath.Join(folder, ".credentials.json"), nil, 0)
			}, func(context.Context, string) error {
				signedOut++
				return nil
			}
	}
	return &given, &signedOut
}

// `saasy login claude` is refused from a session, with no terminal, for an
// account the config lacks or of another kind than subscription, and with no
// pin, each before the logins folder is made; then, pinned and verified, it
// makes logins/, logins/claude/, and the account's folder (0700), runs the
// pinned CLI's
// sign-in in the boundary of the user's home, saasy's root, and the
// credentials folder, records the sign-in's time, and says where the login
// is and the date to sign in again by.
func TestASignInIsRefusedBeforeItStarts(t *testing.T) {
	p, folder := machine(t, config.Accounts{config.ServerAnthropic: {
		"plan": {Kind: config.AccountSubscription},
		"key":  {Kind: config.AccountAPIKey, Secret: "ANTHROPIC_API_KEY"},
	}})
	given, _ := standIn(t)
	t.Setenv(config.EnvSession, "architect")
	if _, err := saasy(t, "login", "claude", "plan"); err == nil || !strings.Contains(err.Error(), "is not run from a session") {
		t.Errorf("from a session: %v", err)
	}
	t.Setenv(config.EnvSession, "")
	terminal = func() bool { return false }
	if _, err := saasy(t, "login", "claude", "plan"); err == nil || !strings.Contains(err.Error(), "saasy login claude is run in your own terminal") {
		t.Errorf("with no terminal: %v", err)
	}
	// A character device that is no terminal is not one.
	if null, err := os.Open(os.DevNull); err != nil || isTerminal(null) {
		t.Errorf("%s is taken for a terminal: %v", os.DevNull, err)
	}
	terminal = func() bool { return true }
	for account, want := range map[string]string{"nobody": "has no [accounts.anthropic.nobody]", "key": "account key is of kind api_key", "plan": "this machine has no pin"} {
		if _, err := saasy(t, "login", "claude", account); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", account, err)
		}
	}
	if _, err := os.Lstat(p.Logins()); !os.IsNotExist(err) {
		t.Errorf("a refused sign-in made the logins folder: %v", err)
	}

	cli := pinClaude(t, p)
	signed := time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC)
	now = func() time.Time { return signed }
	said, err := saasy(t, "login", "claude", "plan")
	if err != nil {
		t.Fatalf("a sign-in: %v\n%s", err, said)
	}
	home, _ := os.UserHomeDir()
	for name, pair := range map[string][2]string{"the CLI": {given.Claude, cli}, "the home folder": {given.Home, home}, "saasy's root": {given.Root, p.Root}, "the credentials folder": {given.Credentials, folder.Dir}} {
		if want, _ := filepath.EvalSymlinks(filepath.Dir(pair[1])); filepath.Dir(pair[0]) != want {
			t.Errorf("%s is given as %s, want %s", name, pair[0], pair[1])
		}
	}
	for _, want := range []string{"open the address it prints", "sign in with the Claude account that account plan's Builders run on", "may ask for claude.ai's own sign-in first", filepath.Join(p.Login("plan"), ".credentials.json"), "sign in again by 2026-12-09", "`saasy login claude plan`"} {
		if !strings.Contains(said, want) {
			t.Errorf("the sign-in does not say %q:\n%s", want, said)
		}
	}
	for _, dir := range []string{p.Logins(), p.ClaudeLogins(), p.Login("plan")} {
		if info, err := os.Lstat(dir); err != nil || info.Mode() != os.ModeDir|0o700 {
			t.Errorf("%s: %v, %v", dir, info, err)
		}
	}
	if at, err := credentials.SignedIn(p, "plan"); err != nil || !at.Equal(signed) {
		t.Errorf("the sign-in's time: %s, %v", at, err)
	}

	// With --json, the result alone on standard output, what is said before
	// it on standard error: over the login there, signed out first.
	signed = signed.Add(time.Hour)
	var done credentials.SignInDone
	said, err = saasyJSON(t, &done, "login", "claude", "plan")
	if want := (credentials.SignInDone{Account: "plan", Folder: p.Login("plan"), Login: filepath.Join(p.Login("plan"), ".credentials.json"), SignedOut: true, SignedIn: signed, AgainBy: "2026-12-09"}); err != nil || done != want || !strings.Contains(said, "open the address it prints") || !strings.Contains(said, "holds a login: Claude Code's sign-out ends it first") {
		t.Errorf("a sign-in with --json: %+v, %v, want %+v; said:\n%s", done, err, want, said)
	}
}

// `saasy login claude` over a login says in its result line that the earlier
// login was signed out first, its JSON naming the login file's path apart
// from the list's word on whether the file is there; a sign-out that fails is
// warned of, naming claude.ai's page, the sign-in run, and said again in the
// result line and the JSON.
func TestASignInOverALoginSaysItsSignOut(t *testing.T) {
	p, _ := machine(t, config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}})
	pinClaude(t, p)
	_, signedOut := standIn(t)
	if _, err := saasy(t, "login", "claude", "plan"); err != nil {
		t.Fatal(err)
	}
	said, err := saasy(t, "login", "claude", "plan")
	if err != nil || *signedOut != 1 || !strings.Contains(said, "account plan is signed in: Claude Code keeps its login in "+filepath.Join(p.Login("plan"), ".credentials.json")) || !strings.Contains(said, ". Its earlier login was signed out first. Its login ends about four weeks after a sign-in") {
		t.Errorf("a sign-in over a login: %v, signed out %d times:\n%s", err, *signedOut, said)
	}
	asJSON, err := saasy(t, "login", "claude", "plan", "--json")
	if err != nil || !strings.Contains(asJSON, `"login_path": "`+filepath.Join(p.Login("plan"), ".credentials.json")+`"`) || strings.Contains(asJSON, `"login_file"`) || !strings.Contains(asJSON, `"signed_out": true`) {
		t.Errorf("a sign-in's JSON: %v\n%s", err, asJSON)
	}
	wasRun := runClaude
	runClaude = func(b credentials.ClaudeBoundary) (func(context.Context, string) error, func(context.Context, string) error) {
		signIn, _ := wasRun(b)
		return signIn, func(context.Context, string) error { return errors.New("exit status 1") }
	}
	said, err = saasy(t, "login", "claude", "plan")
	if err != nil || !strings.Contains(said, "warning: Claude Code's sign-out of the folder "+p.Login("plan")+" did not succeed (exit status 1), so its earlier login may stay live on the Claude account until it ends or you remove it on claude.ai (Settings > Account); the sign-in goes on") ||
		!strings.Contains(said, ". Its earlier login could not be signed out, and may stay live on the Claude account until it ends or you remove it on claude.ai (Settings > Account). Its login ends") {
		t.Errorf("a sign-in whose sign-out fails: %v\n%s", err, said)
	}
	var done credentials.SignInDone
	if _, err := saasyJSON(t, &done, "login", "claude", "plan"); err != nil || done.SignedOut || done.SignOutFailed != "exit status 1" {
		t.Errorf("a sign-in whose sign-out fails, with --json: %+v, %v", done, err)
	}
}

// --remove says what it did in its line: a folder that held its login file
// was signed out, and one that held none was not, and either is removed with
// its sign-in and sign-out times, each named.
func TestARemovalSaysWhetherItSignedOut(t *testing.T) {
	p, _ := machine(t, config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}})
	pinClaude(t, p)
	_, signedOut := standIn(t)
	for _, c := range []struct {
		name, says string
		plant      func()
	}{
		{"a folder holding its login file", "was signed out; it, its sign-in time", func() {}},
		{"a folder holding none", "held no login file, so nothing was signed out; it, its sign-in time", func() {
			if err := os.Remove(filepath.Join(p.Login("plan"), ".credentials.json")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		if _, err := saasy(t, "login", "claude", "plan"); err != nil {
			t.Fatal(err)
		}
		c.plant()
		said, err := saasy(t, "login", "claude", "plan", "--remove")
		if want := "account plan's folder " + p.Login("plan") + " " + c.says + " " + p.SignedIn("plan") + ", and its sign-out time " + p.SignedOut("plan") + " are removed\n"; err != nil || !strings.HasSuffix(said, "\n"+want) && said != want || *signedOut != 1 {
			t.Errorf("%s: %v, signed out %d times: %q, want %q", c.name, err, *signedOut, said, want)
		}
	}
}

// `saasy login claude` and its --remove are refused while logins/ holds a
// folder of the layout before logins/claude/ holding Claude Code's own files,
// logins/claude/ itself or another, naming how to clear it and the login's
// row on claude.ai, nothing signed out and no folder made; a leftover file of
// the times or the lock alone refuses nothing; `saasy credentials list` warns
// of each, folder and file, and nothing is moved.
func TestALoginOfTheLayoutBeforeRefusesTheSignInAndIsWarnedOf(t *testing.T) {
	p, _ := machine(t, config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}})
	pinClaude(t, p)
	_, signedOut := standIn(t)
	old := map[string]string{filepath.Join(p.Logins(), "claude"): ".credentials.json", filepath.Join(p.Logins(), "team"): ".claude.json"}
	file := filepath.Join(p.Logins(), "team.saasy-lock")
	for dir, name := range old {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for dir := range old {
		for _, args := range [][]string{{"login", "claude", "plan"}, {"login", "claude", "plan", "--remove"}} {
			_, err := saasy(t, args...)
			for _, want := range []string{" is a Claude account's folder of the layout before this saasy's", "remove it by hand (`rm -r ", "and remove its login on claude.ai (Settings > Account, \"Where you're logged in\")", "Nothing was signed in or out"} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%v with %s there: want %q, got %v", args, dir, want, err)
				}
			}
		}
		if _, err := os.Lstat(p.Login("plan")); !os.IsNotExist(err) || *signedOut != 0 {
			t.Errorf("a refused sign-in made the account's folder or signed out: %v, %d", err, *signedOut)
		}
	}
	said, err := saasy(t, "credentials", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"warning: " + filepath.Join(p.Logins(), "claude") + " is a Claude account's folder", "(`rm -r " + filepath.Join(p.Logins(), "team") + "`)",
		"warning: " + file + " is a Claude account's sign-in time, sign-out time, or lock of the layout before this saasy's", "remove it (`rm " + file + "`)",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the list lacks %q:\n%s", want, said)
		}
	}
	for dir := range old {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := saasy(t, "login", "claude", "plan"); err != nil {
		t.Errorf("a sign-in with a leftover file alone: %v", err)
	}
	if _, err := os.Lstat(file); err != nil {
		t.Errorf("the leftover file was moved: %v", err)
	}
}

// busyOn matches a run's record by its account's server and its name: a run
// on anthropic.plan holds the sign-in of plan, and one on openai.plan does
// not.
func TestARunOnAnotherServersAccountOfTheNameDoesNotHoldTheSignIn(t *testing.T) {
	p, _ := machine(t, config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}, config.ServerOpenAI: {"plan": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}}})
	cfg, _ := config.Read(p)
	cfg.Projects = map[string]config.Project{"town": {}}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e34"
	_, unshare, _ := heldRun(t, p, runID, "plan")
	unshare()
	if err := busyOn(p, cfg, anthropicPlan); err == nil || !strings.Contains(err.Error(), "run "+runID+" of builder api") {
		t.Errorf("a run on anthropic.plan: %v", err)
	}
	path := filepath.Join(p.Run(runID), "record.json")
	raw, err := os.ReadFile(path)
	var rec ticket.RunRecord
	if err == nil {
		err = json.Unmarshal(raw, &rec)
	}
	if err != nil {
		t.Fatal(err)
	}
	rec.Server, rec.Account.Kind = config.ServerOpenAI, config.AccountAPIKey
	if raw, err = json.Marshal(rec); err == nil {
		err = os.WriteFile(path, raw, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := busyOn(p, cfg, anthropicPlan); err != nil {
		t.Errorf("a run on openai.plan holds the sign-in of anthropic.plan: %v", err)
	}
	if err := busyOn(p, cfg, config.AccountKey{Server: config.ServerOpenAI, Name: "plan"}); err == nil || !strings.Contains(err.Error(), "run "+runID+" of builder api") {
		t.Errorf("a run on openai.plan does not hold the sign-in of openai.plan: %v", err)
	}
}

// anthropicPlan is the Claude account plan, whose sign-in busyOn is asked of.
var anthropicPlan = config.AccountKey{Server: config.ServerAnthropic, Name: "plan"}

// saasyJSON is saasy with --json and args, its standard output decoded into
// v, and what it said on its standard error.
func saasyJSON(t *testing.T, v any, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	out := &cli.Output{Stdout: &stdout, Stderr: &stderr}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	RegisterCommands(root, out)
	root.SetArgs(append(args, "--json"))
	root.SetContext(t.Context())
	if err := root.Execute(); err != nil {
		return stderr.String(), err
	}
	return stderr.String(), json.Unmarshal(stdout.Bytes(), v)
}

// heldRun holds the own lock of builder api's run runID in project town, as
// that run does while it goes, with this machine's copy of its record naming
// account, and account's lock shared, as a run on a subscription account holds
// it until its launch returns; unshare lets the share go, end both, and so does
// the test's end.
func heldRun(t *testing.T, p config.Paths, runID, account string) (lock *os.File, unshare, end func()) {
	t.Helper()
	return heldRunAt(t, p, p.RunLock("town", "api", runID), runID, account)
}

// heldRunAt is heldRun holding the lock at path.
func heldRunAt(t *testing.T, p config.Paths, path, runID, account string) (lock *os.File, unshare, end func()) {
	t.Helper()
	shared, err := credentials.ShareAccount(p, account)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Locks("town"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	end = func() { f.Close(); shared() }
	t.Cleanup(end)
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte(run.LockLine(runID, os.Getpid(), time.Now())), 0); err != nil {
		t.Fatal(err)
	}
	rec := ticket.RunRecord{RunID: runID, SchemaVersion: ticket.SchemaVersion, Project: "town", Ticket: "tw-3f9a1c2", RunEntry: ticket.BuilderEntry("", config.VendorClaudeCode, "", ""), Attempt: ticket.AttemptFirst,
		StartedAt: time.Now().UTC().Truncate(time.Second), Machine: "host-a", BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}}, Status: ticket.StatusInProgress,
		Account: &ticket.RunAccount{Name: account, Kind: config.AccountSubscription}, Server: config.ServerAnthropic}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Run(runID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Run(runID), "record.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return f, shared, end
}

// `saasy login claude --remove`, and a sign-in, which signs the folder's
// login out first, are refused while a run on the account holds the
// account's lock, naming the run its own lock names, or, before the run
// holds one, the account's lock, and while its own lock alone is held,
// nothing signed out and the sign-in's time kept; a run on another account
// does not refuse it; once the run is over, the folder is signed out and
// removed with its time.
func TestARemovedLoginIsRefusedWhileARunOnTheAccountGoes(t *testing.T) {
	p, _ := machine(t, config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}})
	cfg, _ := config.Read(p)
	cfg.Projects = map[string]config.Project{"town": {}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	pinClaude(t, p)
	_, signedOut := standIn(t)
	if _, err := saasy(t, "login", "claude", "plan"); err != nil {
		t.Fatal(err)
	}
	const going = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e31"
	// A run before its own lock, which holds the account's alone.
	early, err := credentials.ShareAccount(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"login", "claude", "plan"}, {"login", "claude", "plan", "--remove"}} {
		if _, err := saasy(t, args...); err == nil || !strings.Contains(err.Error(), "account plan's lock "+p.LoginLock("plan")+" is held, by a run on the account that has not yet claimed its ticket") || *signedOut != 0 {
			t.Errorf("%v with a run on the account before its claim: %v, signed out %d times", args, err, *signedOut)
		}
	}
	early()
	_, unshare, end := heldRun(t, p, going, "plan")
	if _, err := saasy(t, "login", "claude", "plan", "--remove"); err == nil || !strings.Contains(err.Error(), "run "+going+" of builder api of project town") || *signedOut != 0 {
		t.Errorf("with a run on the account going: %v, signed out %d times", err, *signedOut)
	}
	signed, _ := credentials.SignedIn(p, "plan")
	if _, err := saasy(t, "login", "claude", "plan"); err == nil || !strings.Contains(err.Error(), "run "+going+" of builder api of project town") || *signedOut != 0 {
		t.Errorf("a sign-in with a run on the account going: %v, signed out %d times", err, *signedOut)
	}
	// Its run lock held and no share: a run whose launch has returned and
	// whose end is not yet written, or one of a saasy from before the
	// account's lock, which shares none.
	unshare()
	for _, args := range [][]string{{"login", "claude", "plan"}, {"login", "claude", "plan", "--remove"}} {
		if _, err := saasy(t, args...); err == nil || !strings.Contains(err.Error(), "run "+going+" of builder api of project town") || *signedOut != 0 {
			t.Errorf("%v with a run on the account holding no share: %v, signed out %d times", args, err, *signedOut)
		}
	}
	if again, err := credentials.SignedIn(p, "plan"); err != nil || !again.Equal(signed) || signed.IsZero() {
		t.Errorf("a refused sign-in changed the time: %s, %v", again, err)
	}
	for _, path := range []string{p.Login("plan"), p.SignedIn("plan")} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s is gone: %v", path, err)
		}
	}
	end()
	heldRun(t, p, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e32", "team")
	var removal credentials.Removal
	if _, err := saasyJSON(t, &removal, "login", "claude", "plan", "--remove"); err != nil || *signedOut != 1 || removal != (credentials.Removal{Account: "plan", Folder: p.Login("plan"), TimeFile: p.SignedIn("plan"), SignOutFile: p.SignedOut("plan"), SignedOut: true}) {
		t.Fatalf("with a run on another account going, and --json: %v, signed out %d times, %+v", err, *signedOut, removal)
	}
	for _, path := range []string{p.Login("plan"), p.SignedIn("plan")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s is left: %v", path, err)
		}
	}
}

// A sign-in and a removal are refused while either of two runs of one Builder
// is on the account, each named with its Builder and its project, and beside
// them one that an older saasy started, which holds its Builder's lock; the end
// of one leaves the others refusing, and the end of the last refuses nothing.
func TestALoginIsRefusedWhileAnyRunOfOneBuilderIsOnTheAccount(t *testing.T) {
	p, _ := machine(t, config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}})
	cfg, _ := config.Read(p)
	cfg.Projects = map[string]config.Project{"town": {}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	pinClaude(t, p)
	_, signedOut := standIn(t)
	if _, err := saasy(t, "login", "claude", "plan"); err != nil {
		t.Fatal(err)
	}
	runs := []string{"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e34", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e35", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e36"}
	var ends []func()
	for i, runID := range runs {
		path := p.RunLock("town", "api", runID)
		if i == 2 {
			path = p.BuilderLock("town", "api")
		}
		_, _, end := heldRunAt(t, p, path, runID, "plan")
		ends = append(ends, end)
	}
	for ended := range runs {
		for _, args := range [][]string{{"login", "claude", "plan"}, {"login", "claude", "plan", "--remove"}} {
			_, err := saasy(t, args...)
			if err == nil || *signedOut != 0 {
				t.Fatalf("%v with %d of three runs over: %v, signed out %d times", args, ended, err, *signedOut)
			}
			for i, runID := range runs {
				if named := strings.Contains(err.Error(), "run "+runID+" of builder api of project town"); named != (i >= ended) {
					t.Errorf("%v with %d of three runs over: run %d named %v: %v", args, ended, i+1, named, err)
				}
			}
		}
		ends[ended]()
	}
	if _, err := saasy(t, "login", "claude", "plan", "--remove"); err != nil || *signedOut != 1 {
		t.Errorf("a removal with every run over: %v, signed out %d times", err, *signedOut)
	}
}

// Whether a run on the account goes is not known, so --remove is refused,
// where a run lock cannot be probed, where a held lock's line does not read,
// and where the run a held lock names has no record that can be read.
func TestARemovedLoginIsRefusedWhereARunsLockDoesNotRead(t *testing.T) {
	p, _ := machine(t, config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}})
	cfg, _ := config.Read(p)
	cfg.Projects = map[string]config.Project{"town": {}}
	const runID, otherRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e33", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e34"
	unprobed := func(path string) func() {
		return func() {
			if err := os.WriteFile(path, nil, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name, says string
		plant      func()
	}{
		{"a lock that cannot be probed", "run " + runID + " of builder desk of project town, whose lock could not be read (opening the run lock", unprobed(p.RunLock("town", "desk", runID))},
		{"an older saasy's lock that cannot be probed", "a run of builder desk of project town, whose lock could not be read (opening the run lock", unprobed(p.BuilderLock("town", "desk"))},
		{"a held lock's line that does not read", "run " + runID + " of builder api of project town, whose lock's line could not be read (its line", func() {
			f, _, _ := heldRun(t, p, runID, "plan")
			if err := f.Truncate(0); err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt([]byte("not a run's line\n"), 0); err != nil {
				t.Fatal(err)
			}
		}},
		{"a line that names a run of another account than its file does", "run " + runID + " of builder api of project town, whose lock's line could not be read (its line names run " + otherRun, func() {
			heldRunAt(t, p, p.RunLock("town", "api", runID), otherRun, "team")
		}},
		{"a record that cannot be read", "run " + runID + " of builder api of project town, whose record names no account yet", func() {
			heldRun(t, p, runID, "plan")
			if err := os.Remove(filepath.Join(p.Run(runID), "record.json")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		if err := os.RemoveAll(p.Locks("town")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(p.Locks("town"), 0o700); err != nil {
			t.Fatal(err)
		}
		c.plant()
		if err := busyOn(p, cfg, anthropicPlan); err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "so the account is neither signed in nor removed, and nothing was signed out") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// `saasy credentials list` lists every account of the config with its server
// and kind, and for a subscription account its folder, whether its login
// file is there, its sign-in time or none recorded, and from 25 days after
// it, with none, with one that does not read, said with why, or with no login
// file, the warning naming the command; in its JSON too.
func TestTheListNamesEveryAccountsKind(t *testing.T) {
	p, _ := machine(t, config.Accounts{
		config.ServerAnthropic: {
			"plan": {Kind: config.AccountSubscription},
			"team": {Kind: config.AccountSubscription},
			"desk": {Kind: config.AccountSubscription},
			"key":  {Kind: config.AccountAPIKey, Secret: "ANTHROPIC_API_KEY"},
		},
		config.ServerOpenAI: {"codex": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}},
	})
	var folder string
	for _, account := range []string{"desk", "plan"} {
		var err error
		if folder, err = credentials.MakeLoginFolder(p, account); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, ".credentials.json"), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	signed := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	if err := credentials.RecordSignIn(p, "plan", signed); err != nil {
		t.Fatal(err)
	}
	was := now
	t.Cleanup(func() { now = was })
	now = func() time.Time { return signed.Add(24 * time.Hour) }
	said, err := saasy(t, "credentials", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"accounts\n", "codex            openai api_key\n", "key              anthropic api_key\n",
		"plan             anthropic subscription: folder " + folder + ", its login file there, signed in 2026-11-01T08:00:00Z\n",
		"team             anthropic subscription: folder " + p.Login("team") + ", no login file, signed in: none recorded\n    warning: account anthropic.team needs a sign-in",
		"desk             anthropic subscription: folder " + p.Login("desk") + ", its login file there, signed in: none recorded\n    warning: account anthropic.desk needs a sign-in: no sign-in recorded, as for a folder signed in by hand; `saasy login claude desk`",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the list lacks %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, "account anthropic.plan needs a sign-in") {
		t.Errorf("a sign-in a day old is warned of:\n%s", said)
	}
	now = func() time.Time { return signed.Add(credentials.SignInDue) }
	asJSON, err := saasy(t, "credentials", "list", "--json")
	var l struct {
		Accounts []struct {
			Name, Server, Kind, Folder, Warning string
			LoginFile                           bool      `json:"login_file"`
			SignedIn                            time.Time `json:"signed_in"`
		}
	}
	if err != nil || json.Unmarshal([]byte(asJSON), &l) != nil || len(l.Accounts) != 5 {
		t.Fatalf("--json: %v\n%s", err, asJSON)
	}
	byName := map[string]int{}
	for i, a := range l.Accounts {
		byName[a.Name] = i
	}
	if a := l.Accounts[byName["plan"]]; a.Kind != config.AccountSubscription || a.Folder != folder || !a.LoginFile || !a.SignedIn.Equal(signed) || !strings.Contains(a.Warning, "`saasy login claude plan`") {
		t.Errorf("plan at 25 days: %+v", a)
	}
	if a := l.Accounts[byName["key"]]; a.Kind != config.AccountAPIKey || a.Folder != "" || a.Warning != "" {
		t.Errorf("key: %+v", a)
	}
	now = func() time.Time { return signed.Add(24 * time.Hour) }
	for form := range testutil.UnreadTimeFiles(t, p.SignedIn("plan")) {
		said, err := saasy(t, "credentials", "list")
		if err != nil || !strings.Contains(said, "warning: account anthropic.plan needs a sign-in: its recorded sign-in could not be read (the sign-in time "+p.SignedIn("plan")) {
			t.Errorf("a time file %s: %v\n%s", form, err, said)
		}
	}
}

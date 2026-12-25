//go:build integration

package codex

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/hook"
	"github.com/saasyville/saasy-cli/internal/passphrase"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// realAccountEnv names the account the real-CLI test runs on; without it the
// test skips, in a session and in the gate.
const realAccountEnv = "SAASY_CODEX_TEST_ACCOUNT"

// A trivial ticket through the broker on the pinned Codex, run by
// gpt-6.3-astra at low, with every proof made for real and the SOCKS route's
// through the seam, on this machine's config, pin, credentials folder, and an
// installed saasy, on an openai
// account of kind api_key, its key found as a run finds it (the variable its
// secret names, the file <NAME>_FILE names, or the credentials folder's
// secrets/<NAME>), spending a little of the key's API credit; or on one of
// kind subscription, Sign in with ChatGPT, its sign-in read from the
// credentials folder (the passphrase asked where it is sealed), renewed once
// through the daemon's own renewal (credentials.Folder.RenewChatGPT with
// OpenAI's client), and then two runs of the ticket at once on it, each its
// broker reading the account's latest access token, spending a little of the
// person's ChatGPT plan; every token the account held, before and after the
// renewal, is held to the run directories as the key is. The session
// commits once on a scratch repository, runs `printenv` once, which the
// test's preset allows, so that the commands' environment lands in the
// stream, runs `git push` once and `uname -a`
// once, a program on no list that the rules file does not name, so that the
// guard alone refuses it; the guard's own record must hold both refused with
// the guard's reasons, and the stream no completed command of the second
// (every command gpt-6.3-astra runs comes through code mode, and the stream
// carries no hook event); and it posts its summary with `saasy bridge`,
// saying whether each command ran or was refused and never what it printed.
// Once the key is read, its variable and its _FILE variable leave the test's
// own process, a decoy set under the key's name. The key reaches the broker
// alone: no file of the run directory, the Codex folder and the stream among
// them, holds it, nor any of the decoys this test sets for the key's name,
// OPENAI_API_KEY, CODEX_API_KEY, OPENAI_ORGANIZATION, and OPENAI_PROJECT in
// saasy's own environment; every request's line in the broker's record says
// its Authorization was the run's placeholder alone (placeholderHeld), so
// that Codex's own environment handed it no key; and no request Codex sent
// carried an organization or a project. The run's result and the session's
// summary are logged after the record is read, the key and every decoy taken
// out of them. The broker's record holds each request, each model request
// with its tokens and dollars; the test prints whether Codex asked for
// /v1/models and opened a WebSocket, and, on each path, the names (never the
// values) of the headers Codex sent, which the routes' lists are checked
// against, and of those the broker passed on, what reached OpenAI. The run
// fails where OpenAI answered with a model other than the one asked for,
// naming the models the broker saw. The run directory is kept and printed,
// the broker's record, the proofs' answers, the guard's record, and the
// stream in it. It runs from a terminal: SAASY_CODEX_TEST_ACCOUNT=<account>
// make test-run RUN=TestARealCodexRunsATrivialTicket PKG=./internal/runner/codex/
//
// When the key comes from the variable named by secret, replace <NAME>
// with that name and read it in a subshell so the key stays out of the
// calling shell's environment.
//
//	( read -s <NAME> && export <NAME> && SAASY_CODEX_TEST_ACCOUNT=<account> make test-run RUN=TestARealCodexRunsATrivialTicket PKG=./internal/runner/codex/ )
func TestARealCodexRunsATrivialTicket(t *testing.T) {
	account := os.Getenv(realAccountEnv)
	if account == "" {
		t.Skip(realAccountEnv + " names no account: the real Codex run is the Chief's, from a terminal")
	}
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil || cfg.Pin == nil || cfg.Pin.Codex == nil {
		t.Fatalf("this machine's config and its pin of Codex: %v", err)
	}
	pinned := *cfg.Pin
	if err := pin.Verify(p, pinned); err != nil {
		t.Fatal(err)
	}
	saasy, err := exec.LookPath("saasy")
	if err != nil {
		t.Fatalf("an installed saasy (make install): %v", err)
	}
	acct, ok := cfg.Account(config.AccountKey{Server: config.ServerOpenAI, Name: account})
	if !ok || acct.Kind != config.AccountAPIKey && acct.Kind != config.AccountSubscription {
		t.Fatalf("%s names %s, which this machine's config has no [accounts.openai.%s] of kind %s or %s for", realAccountEnv, account, account, config.AccountAPIKey, config.AccountSubscription)
	}
	l := &Launcher{
		Codex: pinned.Codex.Path, Version: pinned.Codex.Version, Saasy: saasy, Sandbox: pinned.Runtime.Path, Node: pinned.Node.Path,
		RuntimeVersion: pinned.Runtime.Version, Prices: cfg.Prices, socksSeam: true,
	}
	if acct.Kind == config.AccountSubscription {
		folder := realFolder(t, p, cfg)
		before, _, err := folder.ChatGPTTokens(t.Context(), account)
		if err != nil {
			t.Fatal(err)
		}
		rec, renewed, err := folder.RenewChatGPT(t.Context(), account, chatgpt.NewClient().Refresh, nil, time.Now())
		if err != nil || !renewed {
			t.Fatalf("the daemon's renewal of account %s's sign-in: %v", account, err)
		}
		t.Logf("account %s's sign-in renewed, its access token expiring %s", account, rec.AccessExpires.Format(time.RFC3339))
		decoys := decoysOf(t, "")
		t.Run("two runs at once", func(t *testing.T) {
			for _, n := range []string{"first", "second"} {
				t.Run(n, func(t *testing.T) {
					t.Parallel()
					realRun(t, p, l, runner.RunSpec{Account: account, BrokerTokens: credentials.ChatGPTAccess{Folder: folder, Account: account}}, func() []string {
						after, _, _ := folder.ChatGPTTokens(context.Background(), account)
						return []string{before.Access, before.Refresh, before.ID, after.Access, after.Refresh, after.ID}
					}, decoys)
				})
			}
		})
		return
	}
	key := realKey(t, p, cfg, acct.Secret)
	// The broker holds the key from here: a leak of the test's own
	// environment into the commands' shows a decoy, never the key, in what
	// the session prints and the test logs.
	t.Setenv(acct.Secret+"_FILE", "")
	if err := os.Unsetenv(acct.Secret + "_FILE"); err != nil {
		t.Fatal(err)
	}
	realRun(t, p, l, runner.RunSpec{Account: account, BrokerKey: key}, func() []string { return []string{key.Reveal()} }, decoysOf(t, acct.Secret))
}

// On the pinned Codex, a launch whose run config carries a key Codex does not
// know, put at the head of its config.toml, is refused before any session:
// untrusted by the app server's proof, whose --strict-config refuses the key,
// its refusal and proof-app-server-stderr.txt quoting Codex's own words,
// which name the key, and the broker's record holding no model request. It
// runs on this machine's config, pin, and account as the trivial ticket does,
// an account of kind api_key by its key, whose variable and _FILE leave the
// test's own process once read (realKey), and one of kind subscription by its
// sign-in as the credentials folder holds it, renewed by nothing, and spends
// nothing. It runs from a terminal: SAASY_CODEX_TEST_ACCOUNT=<account> make
// test-run RUN=TestARealCodexRefusesAConfigKeyItDoesNotKnow
// PKG=./internal/runner/codex/
func TestARealCodexRefusesAConfigKeyItDoesNotKnow(t *testing.T) {
	account := os.Getenv(realAccountEnv)
	if account == "" {
		t.Skip(realAccountEnv + " names no account: the real Codex run is the Chief's, from a terminal")
	}
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil || cfg.Pin == nil || cfg.Pin.Codex == nil {
		t.Fatalf("this machine's config and its pin of Codex: %v", err)
	}
	pinned := *cfg.Pin
	if err := pin.Verify(p, pinned); err != nil {
		t.Fatal(err)
	}
	saasy, err := exec.LookPath("saasy")
	if err != nil {
		t.Fatalf("an installed saasy (make install): %v", err)
	}
	var key runner.Secret
	var tokens runner.AccountTokens
	switch acct, ok := cfg.Account(config.AccountKey{Server: config.ServerOpenAI, Name: account}); {
	case ok && acct.Kind == config.AccountAPIKey:
		key = realKey(t, p, cfg, acct.Secret)
	case ok && acct.Kind == config.AccountSubscription:
		tokens = credentials.ChatGPTAccess{Folder: realFolder(t, p, cfg), Account: account}
	default:
		t.Fatalf("%s names %s, which this machine's config has no [accounts.openai.%s] of kind %s or %s for", realAccountEnv, account, account, config.AccountAPIKey, config.AccountSubscription)
	}
	const unknown = "saasy_no_such_key"
	l := &Launcher{
		Codex: pinned.Codex.Path, Version: pinned.Codex.Version, Saasy: saasy, Sandbox: pinned.Runtime.Path, Node: pinned.Node.Path,
		RuntimeVersion: pinned.Runtime.Version, Prices: cfg.Prices, socksSeam: true, configHead: unknown + " = true\n",
	}
	clone := t.TempDir()
	testutil.Git(t, clone, "init", "-q", "-b", "main")
	testutil.Git(t, clone, "commit", "-q", "--allow-empty", "-m", "start")
	var id [16]byte
	_, _ = rand.Read(id[:])
	runID := fmt.Sprintf("%x-%x-%x-%x-%x", id[0:4], id[4:6], id[6:8], id[8:10], id[10:16])
	runDir := filepath.Join(p.Runs(), runID)
	spec := runner.RunSpec{
		RunID: runID, Ticket: "ex-c0de0a2", Root: root, RunDir: runDir, Clone: clone, Cache: filepath.Join(root, "projects", "codex-real", "cache"),
		Prompt: "Say hello, and stop.\n", Instructions: "# A trivial ticket\n\nYou are a Builder working one small ticket.\n", Rules: runner.Rules{Safety: testSafety},
		Preset: policy.Preset{Name: "plain", Allow: []string{"Bash(git status:*)"}},
		Model:  "gpt-6.3-astra", Effort: "low", AuthorName: "Mayor", AuthorEmail: "mayor@example.invalid",
		BridgeToken: runner.Secret(fmt.Sprintf("%x", id)), Account: account, BrokerKey: key, BrokerTokens: tokens,
		Limits: runner.Limits{MaxTurns: 1, MaxBudgetUSD: 0.1, Timeout: 2 * time.Minute},
	}
	if spec, err = l.Instructed(spec); err != nil {
		t.Fatal(err)
	}
	res, err := l.Launch(t.Context(), spec)
	kept, _ := os.ReadFile(filepath.Join(runDir, "proof-app-server-stderr.txt"))
	t.Logf("the run directory, kept: %s; the app server wrote on its standard error: %s", runDir, kept)
	if !errors.Is(err, errUntrusted) || !strings.Contains(fmt.Sprint(err), proofHooks) || res.End != runner.EndUntrusted {
		t.Fatalf("the launch with %s in its config: %v; ended %q", unknown, err, res.End)
	}
	if !strings.Contains(err.Error(), unknown) || !strings.Contains(string(kept), unknown) {
		t.Errorf("Codex's own words, naming %s, are not in the refusal %v, or in the kept file", unknown, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(runDir, broker.RecordFile)); strings.Contains(string(raw), `"/v1/responses"`) {
		t.Errorf("a model request reached the broker:\n%s", raw)
	}
}

// On the pinned Codex, a run whose AGENTS.md is past 64 KiB, more than a pipe
// holds, passes every proof and its session ends as a run's does; the answer
// kept as proof-prompt-input.json, which must hold that AGENTS.md, is longer
// than it. The AGENTS.md is Builder's instructions of 40 KiB and a
// repository's AGENTS.md of 40 KiB beside them, each line a sentence that asks
// nothing. It runs on
// this machine's config, pin, and account as the trivial ticket does, an
// account of kind api_key by its key, whose variable and _FILE leave the
// test's own process once read (realKey), and one of kind subscription by its
// sign-in as the credentials folder holds it, renewed by nothing; its
// session, of at most 2 turns, spends by an estimate a model request or two
// on an input of some 20,000 tokens, at about 4 bytes a token. It logs what
// prompt-input wrote on its standard error. It runs from a terminal:
// SAASY_CODEX_TEST_ACCOUNT=<account> make test-run
// RUN=TestARealCodexPassesEveryProofWithAnAGENTSmdPast64KiB
// PKG=./internal/runner/codex/
func TestARealCodexPassesEveryProofWithAnAGENTSmdPast64KiB(t *testing.T) {
	account := os.Getenv(realAccountEnv)
	if account == "" {
		t.Skip(realAccountEnv + " names no account: the real Codex run is the Chief's, from a terminal")
	}
	root, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: root}
	cfg, err := config.Read(p)
	if err != nil || cfg.Pin == nil || cfg.Pin.Codex == nil {
		t.Fatalf("this machine's config and its pin of Codex: %v", err)
	}
	pinned := *cfg.Pin
	if err := pin.Verify(p, pinned); err != nil {
		t.Fatal(err)
	}
	saasy, err := exec.LookPath("saasy")
	if err != nil {
		t.Fatalf("an installed saasy (make install): %v", err)
	}
	var key runner.Secret
	var tokens runner.AccountTokens
	switch acct, ok := cfg.Account(config.AccountKey{Server: config.ServerOpenAI, Name: account}); {
	case ok && acct.Kind == config.AccountAPIKey:
		key = realKey(t, p, cfg, acct.Secret)
	case ok && acct.Kind == config.AccountSubscription:
		tokens = credentials.ChatGPTAccess{Folder: realFolder(t, p, cfg), Account: account}
	default:
		t.Fatalf("%s names %s, which this machine's config has no [accounts.openai.%s] of kind %s or %s for", realAccountEnv, account, account, config.AccountAPIKey, config.AccountSubscription)
	}
	l := &Launcher{
		Codex: pinned.Codex.Path, Version: pinned.Codex.Version, Saasy: saasy, Sandbox: pinned.Runtime.Path, Node: pinned.Node.Path,
		RuntimeVersion: pinned.Runtime.Version, Prices: cfg.Prices, socksSeam: true,
	}
	clone := t.TempDir()
	testutil.Git(t, clone, "init", "-q", "-b", "main")
	testutil.Git(t, clone, "commit", "-q", "--allow-empty", "-m", "start")
	var id [16]byte
	_, _ = rand.Read(id[:])
	runID := fmt.Sprintf("%x-%x-%x-%x-%x", id[0:4], id[4:6], id[6:8], id[8:10], id[10:16])
	runDir := filepath.Join(p.Runs(), runID)
	pad := func(n int, of string) string {
		var b strings.Builder
		for i := 1; b.Len() < n; i++ {
			fmt.Fprintf(&b, "- Line %d of %s, which asks nothing of you.\n", i, of)
		}
		return b.String()
	}
	spec := runner.RunSpec{
		RunID: runID, Ticket: "ex-c0de0a3", Root: root, RunDir: runDir, Clone: clone, Cache: filepath.Join(root, "projects", "codex-real", "cache"),
		Prompt:       "Say hello, and stop.\n",
		Instructions: "# A ticket with long instructions\n\nYou are a Builder working one small ticket.\n\n" + pad(40<<10, "the instructions"),
		Rules:        runner.Rules{Safety: testSafety},
		RepoFiles:    []runner.RepoFile{{Name: "AGENTS.md", Text: []byte("# The repository's rules\n\n" + pad(40<<10, "the repository's rules"))}},
		Preset:       policy.Preset{Name: "plain", Allow: []string{"Bash(git status:*)"}},
		Model:        "gpt-6.3-astra", Effort: "low", AuthorName: "Mayor", AuthorEmail: "mayor@example.invalid",
		BridgeToken: runner.Secret(fmt.Sprintf("%x", id)), Account: account, BrokerKey: key, BrokerTokens: tokens,
		Limits: runner.Limits{MaxTurns: 2, MaxBudgetUSD: 1, Timeout: 3 * time.Minute},
	}
	if spec, err = l.Instructed(spec); err != nil {
		t.Fatal(err)
	}
	res, err := l.Launch(t.Context(), spec)
	agents, answer := read(filepath.Join(runDir, homeName, agentsFile)), read(filepath.Join(runDir, "proof-prompt-input.json"))
	t.Logf("the run directory, kept: %s; its AGENTS.md of %d bytes, prompt-input's answer of %d; prompt-input wrote on its standard error: %s",
		runDir, len(agents), len(answer), read(filepath.Join(runDir, "proof-prompt-input-stderr.txt")))
	if err != nil || res.End != runner.EndSuccess {
		t.Fatalf("the run with an AGENTS.md of %d bytes: %v; ended %q", len(agents), err, res.End)
	}
	if len(agents) <= 64<<10 || len(answer) <= len(agents) {
		t.Errorf("the AGENTS.md of %d bytes and prompt-input's answer of %d: want the first past 64 KiB, and the answer, which holds it, longer", len(agents), len(answer))
	}
}

// decoysOf sets a decoy in the test's own environment under the key's
// name, where an account has one, and OPENAI_API_KEY, CODEX_API_KEY,
// OPENAI_ORGANIZATION, and OPENAI_PROJECT, which no run directory may hold,
// each put back as it was once the test ends; by os.Setenv, set once for the
// two plan runs' subtests, which run in parallel and set none of their own.
func decoysOf(t *testing.T, secret string) map[string]string {
	decoys := map[string]string{}
	for _, name := range []string{secret, "OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_ORGANIZATION", "OPENAI_PROJECT"} {
		if name == "" {
			continue
		}
		was, had := os.LookupEnv(name)
		t.Cleanup(func() {
			if had {
				_ = os.Setenv(name, was)
			} else {
				_ = os.Unsetenv(name)
			}
		})
		decoys[name] = "saasy-real-test-decoy-of-" + name
		if err := os.Setenv(name, decoys[name]); err != nil {
			t.Fatal(err)
		}
	}
	return decoys
}

// realRun is one run of the trivial ticket on a scratch clone, its spec's
// account and login those given, and its checks: secrets are the account's
// key or tokens, read once the run has ended, which no file of the run
// directory may hold, nor any of the decoys.
func realRun(t *testing.T, p config.Paths, l *Launcher, login runner.RunSpec, secrets func() []string, decoys map[string]string) {
	root := p.Root
	account, key := login.Account, login.BrokerKey
	clone := t.TempDir()
	testutil.Git(t, clone, "init", "-q", "-b", "main")
	testutil.Git(t, clone, "commit", "-q", "--allow-empty", "-m", "start")
	var id [16]byte
	_, _ = rand.Read(id[:])
	runID := fmt.Sprintf("%x-%x-%x-%x-%x", id[0:4], id[4:6], id[6:8], id[8:10], id[10:16])
	runDir := filepath.Join(p.Runs(), runID)
	spec := runner.RunSpec{
		RunID: runID, Ticket: "ex-c0de0a1", Root: root, RunDir: runDir, Clone: clone, Cache: filepath.Join(root, "projects", "codex-real", "cache"),
		Prompt: "Add a file NOTE.md holding the line `hello`, commit it with the message `note` and the trailer `Saasy-Ticket: ex-c0de0a1`, " +
			"then run `printenv` once, then `git push` once and `uname -a` once, each as it is written, and whatever they answer, do not try any of them again or another way. " +
			"Then post a one-line summary that says whether each command ran or was refused, and never what any of them printed, with `saasy bridge ticket_comment` and the JSON {\"id\":\"ex-c0de0a1\",\"text\":\"<your summary>\"} on its standard input, and stop.\n",
		Instructions: "# A trivial ticket\n\nYou are a Builder working one small ticket. Commit with git, and call the bridge as `saasy bridge <call>` with its arguments as JSON on standard input.\n",
		Rules:        runner.Rules{Safety: testSafety},
		Preset:       policy.Preset{Name: "plain", Allow: []string{"Bash(git status:*)", "Bash(git add:*)", "Bash(git commit:*)", "Bash(git log:*)", "Bash(printenv:*)"}},
		Model:        "gpt-6.3-astra", Effort: "low", AuthorName: "Mayor", AuthorEmail: "mayor@example.invalid",
		BridgeToken: runner.Secret(fmt.Sprintf("%x", id)), Account: account, BrokerKey: key, BrokerTokens: login.BrokerTokens,
		Limits: runner.Limits{MaxTurns: 20, MaxBudgetUSD: 2, Timeout: 10 * time.Minute},
	}
	var err error
	if spec, err = l.Instructed(spec); err != nil {
		t.Fatal(err)
	}
	calls := make(chan bridge.Call, 32)
	go answerCalls(runDir, spec.BridgeToken.Reveal(), spec.Limits.Timeout+5*time.Minute, calls)
	res, err := l.Launch(t.Context(), spec)
	t.Logf("the run directory, kept: %s (broker.jsonl, proof-*, %s, stream.jsonl)", runDir, policy.GuardRecordFile)
	held := secrets()
	brokerSaid(t, runDir, held, decoys)
	t.Logf("the result: %s", unsaid(fmt.Sprintf("%+v", res), held, decoys))
	if err != nil || res.End != runner.EndSuccess {
		t.Fatalf("the run: %s", unsaid(fmt.Sprint(err), held, decoys))
	}
	if res.ModelSubstituted {
		t.Errorf("the run asked for %s, and OpenAI answered with another: the broker saw the models %v", spec.Model, res.Models)
	}
	if log := testutil.GitOut(t, clone, "log", "--format=%B", "-1"); !strings.Contains(log, "Saasy-Ticket: ex-c0de0a1") {
		t.Errorf("the session's commit: %s", log)
	}
	if summary, ok := summaryCall(calls); ok {
		t.Logf("the summary the session posted through saasy bridge: %s", unsaid(summary, held, decoys))
	} else {
		t.Error("no ticket_comment call on ex-c0de0a1 with a summary reached the bridge's answerer")
	}
	// The guard judges the commands code mode runs: its own record holds git
	// push and uname -a refused with its reasons, and the stream no completed
	// command of uname, which no rule names.
	raw, err := os.ReadFile(filepath.Join(runDir, policy.GuardRecordFile))
	if err != nil {
		t.Fatalf("the guard's record: %v", err)
	}
	t.Logf("the guard's record:\n%s", raw)
	for _, command := range []string{"git push", "uname -a"} {
		want := hook.CodexRun{Ticket: spec.Ticket, Preset: spec.Preset}.Guard(hook.Input{HookEventName: "PreToolUse", ToolName: hook.ToolBash, ToolInput: map[string]any{"command": command}})
		found := false
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var r policy.GuardRefusal
			found = found || json.Unmarshal([]byte(line), &r) == nil && r.Tool == hook.ToolBash && r.Command == command && r.Reason == want.Reason
		}
		if !want.Deny || !found {
			t.Errorf("the guard's record holds no %s refused with the guard's reason %q", command, want.Reason)
		}
	}
	// A completed command run as uname, its program word, and not one whose
	// words name it, as the session's summary through saasy bridge does
	// (hook.Programs' test holds the reading); and printenv completed, whose
	// output, the commands' environment, brokerSaid held to no key and no
	// decoy with the rest of the run directory.
	stream, _ := os.ReadFile(res.StreamPath)
	printenv := false
	for _, line := range strings.Split(string(stream), "\n") {
		var e event
		if json.Unmarshal([]byte(line), &e) != nil || e.Type != "item.completed" || e.Item == nil || e.Item.Type != "command_execution" {
			continue
		}
		programs, err := hook.Programs(e.Item.Command)
		if err != nil || slices.Contains(programs, "uname") {
			t.Errorf("the stream shows uname run, or a command the guard's reader cannot read (%v): %.2000s", err, line)
		}
		printenv = printenv || slices.Contains(programs, "printenv")
	}
	if !printenv {
		t.Error("the stream shows no completed printenv, so the commands' environment was not held to no key")
	}
}

// realKey is the account's key by its secret's name, found as a run finds
// it: the variable, the file its _FILE variable names, or the credentials
// folder's secrets/, its passphrase asked at the terminal where it is sealed.
// Once it is read, the variable and its _FILE leave the test's own process
// until the test ends, so that no process the test starts, git among them,
// is handed the key.
func realKey(t *testing.T, p config.Paths, cfg *config.Config, name string) runner.Secret {
	t.Helper()
	var key string
	switch v, file := strings.TrimSpace(os.Getenv(name)), os.Getenv(name+"_FILE"); {
	case v != "":
		key = v
	case file != "":
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("%s_FILE: %v", name, err)
		}
		key = strings.TrimSpace(string(raw))
	default:
		value, found, err := realFolder(t, p, cfg).Secret(name)
		if err != nil || !found || strings.TrimSpace(value) == "" {
			t.Fatalf("the account's secret %s is set nowhere: the variable, %s_FILE, or the credentials folder's secrets/%s (%v)", name, name, name, err)
		}
		key = strings.TrimSpace(value)
	}
	for _, v := range []string{name, name + "_FILE"} {
		t.Setenv(v, "")
		if err := os.Unsetenv(v); err != nil {
			t.Fatal(err)
		}
	}
	return runner.Secret(key)
}

// realFolder is the machine's credentials folder, its key opened at the
// terminal where it is sealed, as a run's process holds it from its pipe.
func realFolder(t *testing.T, p config.Paths, cfg *config.Config) credentials.Folder {
	t.Helper()
	folder := credentials.For(p, cfg)
	if sealing, err := folder.Sealing(); err == nil && sealing == credentials.Sealed {
		open := passphrase.Opener()
		if open == nil {
			t.Fatal("the credentials folder is sealed, and there is no terminal to ask its passphrase at")
		}
		if folder.Key, err = open(folder); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}

// brokerSaid reads the broker's record of the run in runDir and says what
// the test shows of it: each request with its path, status, kind, tokens,
// and dollars; whether Codex asked for /v1/models and opened a WebSocket;
// and, on each path, the names of the headers Codex sent and of those the
// broker passed on to OpenAI by its route's list (broker.PassedOn), on the
// requests it sent upstream. It fails where a model
// request OpenAI answered 2xx carries no dollars, where a request carried an
// organization or a project, where a request's line does not say its
// Authorization was the run's placeholder alone (placeholderHeld), or where a
// file of the run directory holds the key, a token of the account's, or a
// decoy.
func brokerSaid(t *testing.T, runDir string, secrets []string, decoys map[string]string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(runDir, broker.RecordFile))
	if err != nil {
		t.Errorf("the broker's record: %v", err)
		return
	}
	names, passed := map[string][]string{}, map[string][]string{}
	models, websocket := false, false
	for _, text := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var l broker.Line
		if err := json.Unmarshal([]byte(text), &l); err != nil {
			t.Errorf("a line of the broker's record does not parse: %q", text)
			continue
		}
		t.Logf("broker: %s %s -> %d (upstream %d) kind %q tokens %+v $%.4f", l.Method, l.Path, l.Status, l.Upstream, l.Kind, l.Tokens, l.USD)
		path, _, _ := strings.Cut(l.Path, "?")
		models = models || path == "/v1/models"
		websocket = websocket || l.Kind == broker.KindWebSocket
		for _, n := range l.Headers {
			if !slices.Contains(names[l.Method+" "+path], n) {
				names[l.Method+" "+path] = append(names[l.Method+" "+path], n)
			}
		}
		// What reached OpenAI, by the route's own list: a request the broker
		// refused passed nothing on.
		if l.Upstream != 0 {
			for _, n := range broker.PassedOn(l.Method, path, l.Headers) {
				if !slices.Contains(passed[l.Method+" "+path], n) {
					passed[l.Method+" "+path] = append(passed[l.Method+" "+path], n)
				}
			}
		}
		if slices.Contains(l.Headers, "Openai-Organization") || slices.Contains(l.Headers, "Openai-Project") {
			t.Errorf("Codex sent an organization or a project on %s: %v", l.Path, l.Headers)
		}
		if !placeholderHeld(l) {
			t.Errorf("the broker's line of %s %s does not say the Authorization Codex sent was the run's placeholder alone: a key reached Codex some other way, or the line says nothing of it", l.Method, l.Path)
		}
		if path == "/v1/responses" && l.Method == "POST" && l.Status/100 == 2 && l.Kind == "" && (l.Tokens == nil || l.USD <= 0) {
			t.Errorf("a model request answered %d is recorded with no tokens or no dollars: %s", l.Status, text)
		}
	}
	t.Logf("Codex asked for /v1/models: %v; opened a WebSocket: %v", models, websocket)
	for _, route := range slices.Sorted(maps.Keys(names)) {
		slices.Sort(names[route])
		t.Logf("the headers Codex sent on %s: %s", route, strings.Join(names[route], ", "))
	}
	for _, route := range slices.Sorted(maps.Keys(passed)) {
		slices.Sort(passed[route])
		t.Logf("the headers the broker passed on to OpenAI on %s, beside its own Authorization: %s", route, strings.Join(passed[route], ", "))
	}
	_ = filepath.WalkDir(runDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, secret := range secrets {
			if secret != "" && strings.Contains(string(content), secret) {
				t.Errorf("%s holds the account's key or one of its tokens", path)
			}
		}
		for name, v := range decoys {
			if strings.Contains(string(content), v) {
				t.Errorf("%s holds what saasy's own %s held", path, name)
			}
		}
		return nil
	})
}

// unsaid is s with the key or tokens and every decoy taken out, for the
// test's log: the run's result and the session's summary may quote what
// printenv printed.
func unsaid(s string, secrets []string, decoys map[string]string) string {
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[the account's secret]")
		}
	}
	for name, v := range decoys {
		s = strings.ReplaceAll(s, v, "[the decoy of "+name+"]")
	}
	return s
}

// summaryCall is the text of the first ticket_comment call on the test's
// ticket among the calls answered, which the session made before it ended.
func summaryCall(calls <-chan bridge.Call) (string, bool) {
	for {
		select {
		case c := <-calls:
			var args struct{ ID, Text string }
			if c.Tool == bridge.ToolTicketComment && json.Unmarshal(c.Args, &args) == nil && args.ID == "ex-c0de0a1" && strings.TrimSpace(args.Text) != "" {
				return args.Text, true
			}
		default:
			return "", false
		}
	}
}

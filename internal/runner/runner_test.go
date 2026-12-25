package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

func validSpec(t *testing.T) RunSpec {
	t.Helper()
	root := t.TempDir()
	return RunSpec{
		RunID:  "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10",
		Ticket: "ex-3f9a1c2",
		Root:   root, RunDir: filepath.Join(root, "runs", "r"), Clone: t.TempDir(),
		Cache:  filepath.Join(root, "projects", "town", "cache"),
		Prompt: "work the ticket", Instructions: "You are the Builder of this repository.\n",
		Rules: Rules{Safety: "## Safety rules\n\n- **Keep the tests** (`saasy-keep-the-tests`). Fix the code.\n"},
		Model: "claude-sonnet-5-5", Effort: "medium",
		AuthorName: "Mayor", AuthorEmail: "mayor@example.invalid",
		LoginToken: "sk-ant-api03-not-a-real-key", LoginVar: EnvAnthropicKey,
		Limits: DefaultLimits,
	}
}

func TestRunSpecValidate(t *testing.T) {
	if err := validSpec(t).Validate(); err != nil {
		t.Fatalf("baseline spec should validate: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*RunSpec)
		want   string
	}{
		{"run ID that is not a UUID", func(s *RunSpec) { s.RunID = "run-1" }, "UUID"},
		{"run ID that would be read as a flag", func(s *RunSpec) { s.RunID = "--dangerously-skip-permissions" }, "UUID"},
		{"ticket that is not an ID", func(s *RunSpec) { s.Ticket = "sv-1; rm -rf ~" }, "ticket"},
		{"relative clone", func(s *RunSpec) { s.Clone = "clone" }, "absolute"},
		{"no project cache", func(s *RunSpec) { s.Cache = "" }, "project cache"},
		{"a relative denied folder", func(s *RunSpec) { s.DenyRead = []string{"data"} }, "denied folder"},
		{"clone that does not exist", func(s *RunSpec) { s.Clone = "/nonexistent/clone" }, "not a directory"},
		{"empty prompt", func(s *RunSpec) { s.Prompt = " \n" }, "no prompt"},
		{"no Builder's instructions", func(s *RunSpec) { s.Instructions = "" }, "no Builder's instructions"},
		{"Builder's instructions past their size", func(s *RunSpec) { s.Instructions = strings.Repeat("x", InstructionsMax+1) }, "over the"},
		{"Builder's instructions with a NUL byte", func(s *RunSpec) { s.Instructions = "ways\x00" }, "not plain text"},
		// No run is without saasy's safety rules, whatever else it is given.
		{"no safety rules", func(s *RunSpec) { s.Rules.Safety = "" }, "no safety rules"},
		{"safety rules of white space alone, beside the other groups", func(s *RunSpec) {
			s.Rules = Rules{Default: "## Default rules\n", Project: "## This project's rules\n", Safety: " \n"}
		}, "no safety rules"},
		{"model that would be read as a flag", func(s *RunSpec) { s.Model = "--settings=/tmp/x" }, "model"},
		{"model with a space", func(s *RunSpec) { s.Model = "sonnet --bare" }, "model"},
		{"no model, which would run the account default", func(s *RunSpec) { s.Model = "" }, "model"},
		{"no effort", func(s *RunSpec) { s.Effort = "" }, "effort"},
		{"no commit author", func(s *RunSpec) { s.AuthorName = "" }, "commit author"},
		{"author email that is not one", func(s *RunSpec) { s.AuthorEmail = "mayor" }, "commit author"},
		{"author name with a newline", func(s *RunSpec) { s.AuthorName = "Mayor\nGIT_DIR=/x" }, "commit author"},
		{"no API key", func(s *RunSpec) { s.LoginToken = "" }, "no API key"},
		{"an API key with a line break", func(s *RunSpec) { s.LoginToken = "tok\nEVIL=1" }, "no API key, or one with white space"},
		// The login's variable is the API key's alone, never the setup
		// token's.
		{"a login in another variable", func(s *RunSpec) { s.LoginVar = "ANTHROPIC_AUTH_TOKEN" }, "handed its account's API key in ANTHROPIC_API_KEY alone"},
		{"a login in the setup token's variable", func(s *RunSpec) { s.LoginVar = "CLAUDE_CODE_OAUTH_TOKEN" }, "handed its account's API key in ANTHROPIC_API_KEY alone"},
		{"bad extra variable name", func(s *RunSpec) { s.ExtraEnv = map[string]string{"A=B": "c"} }, "variable name"},
		{"an extra variable the run sets itself", func(s *RunSpec) { s.ExtraEnv = map[string]string{"HOME": "/elsewhere"} }, "sets HOME"},
		{"an extra variable that steers the vendor CLI", func(s *RunSpec) { s.ExtraEnv = map[string]string{"ANTHROPIC_BASE_URL": "https://example.invalid"} }, "sets ANTHROPIC_BASE_URL"},
		{"a bridge token with a line break", func(s *RunSpec) { s.BridgeToken = "tok\nEVIL=1" }, "bridge token"},
		{"an API key that is the printed form of a secret", func(s *RunSpec) { s.LoginToken = "[redacted]" }, "what a secret prints as"},
		{"no turn cap", func(s *RunSpec) { s.Limits.MaxTurns = 0 }, "turn cap"},
		{"no budget cap", func(s *RunSpec) { s.Limits.MaxBudgetUSD = 0 }, "budget cap"},
		{"no timeout", func(s *RunSpec) { s.Limits.Timeout = 0 }, "timeout"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := validSpec(t)
			c.mutate(&s)
			if err := s.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
}

// A ticket ID is taken at its pattern's edges, a prefix of two letters and of
// eight, and refused just past them: a prefix of one or of nine, a capital,
// six hex digits, and a letter past f. A run ID is a lowercase UUID, never
// an uppercase one.
func TestRunAndTicketIDsAreHeldAtTheirPatternsEdges(t *testing.T) {
	for id, taken := range map[string]bool{
		"ab-0123abc": true, "abcdefgh-0123abc": true,
		"a-0123abc": false, "abcdefghi-0123abc": false, "Ab-0123abc": false, "ab-0123ab": false, "ab-0123abg": false,
	} {
		s := validSpec(t)
		s.Ticket = id
		if err := s.Validate(); taken && err != nil || !taken && (err == nil || !strings.Contains(err.Error(), "is not a ticket ID")) {
			t.Errorf("ticket %q, taken %v: %v", id, taken, err)
		}
	}
	s := validSpec(t)
	s.RunID = strings.ToUpper(s.RunID)
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "must be a lowercase UUID") {
		t.Errorf("an uppercase run ID: %v", err)
	}
}

// A relative config root, run directory, or cache, a clone that is a plain
// file, and an empty prompt each refuse the spec.
func TestARelativeFolderAFileForACloneAndAnEmptyPromptAreRefused(t *testing.T) {
	file := filepath.Join(t.TempDir(), "clone")
	if err := os.WriteFile(file, []byte("not a folder\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		mutate func(*RunSpec)
		want   string
	}{
		"a relative config root":   {func(s *RunSpec) { s.Root = "root" }, `config root "root" must be an absolute path`},
		"a relative run directory": {func(s *RunSpec) { s.RunDir = "runs/r" }, `run directory "runs/r" must be an absolute path`},
		"a relative cache":         {func(s *RunSpec) { s.Cache = "cache" }, `project cache "cache" must be an absolute path`},
		"a clone that is a file":   {func(s *RunSpec) { s.Clone = file }, "is not a directory"},
		"an empty prompt":          {func(s *RunSpec) { s.Prompt = "" }, "the run has no prompt"},
	} {
		s := validSpec(t)
		c.mutate(&s)
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
}

// A budget of one cent is taken, and one a hair under it refused.
func TestTheBudgetIsTakenFromOneCent(t *testing.T) {
	s := validSpec(t)
	s.Limits.MaxBudgetUSD = 0.01
	if err := s.Validate(); err != nil {
		t.Errorf("a budget of $0.01: %v", err)
	}
	s.Limits.MaxBudgetUSD = 0.0099
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "a budget cap of at least one cent") {
		t.Errorf("a budget of $0.0099: %v", err)
	}
}

// signIn stands in for a subscription account's sign-in.
type signIn string

func (s signIn) AccessToken(context.Context) (string, error) { return string(s), nil }

// A Codex run's broker key holding white space of any kind is refused; so is
// a broker key beside a login variable or a login folder, a broker sign-in
// beside a login folder, and a bridge token or a broker key that is the
// printed form of a secret.
func TestABrokersLoginIsRefusedBesideASessionsLoginOrHoldingWhiteSpace(t *testing.T) {
	codexSpec := func() RunSpec {
		s := validSpec(t)
		s.LoginToken, s.LoginVar, s.BrokerKey = "", "", "sk-proj-not-a-real-key"
		return s
	}
	if err := codexSpec().Validate(); err != nil {
		t.Fatalf("a Codex run's spec should validate: %v", err)
	}
	for _, space := range []string{" ", "\t", "\r", "\n", "\x00"} {
		s := codexSpec()
		s.BrokerKey = "sk-proj-not" + Secret(space) + "a-real-key"
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "the run's key for its broker has white space in it") {
			t.Errorf("a broker key holding %q: %v", space, err)
		}
	}
	both := "names both a key for its broker and a login of its session's"
	for name, c := range map[string]struct {
		spec func() RunSpec
		want string
	}{
		"a broker key beside a login variable": {func() RunSpec {
			s := validSpec(t)
			s.BrokerKey = "sk-proj-not-a-real-key"
			return s
		}, both},
		"a broker key beside a login folder": {func() RunSpec {
			s := codexSpec()
			s.LoginDir = "/home/mayor/.saasy/logins/plan"
			return s
		}, both},
		"a broker sign-in beside a login folder": {func() RunSpec {
			s := codexSpec()
			s.BrokerKey, s.BrokerTokens, s.LoginDir = "", signIn("tok_plan_0a1b2c"), "/home/mayor/.saasy/logins/plan"
			return s
		}, both},
		"a bridge token that is the printed form of a secret": {func() RunSpec {
			s := codexSpec()
			s.BridgeToken = "[redacted]"
			return s
		}, "what a secret prints as"},
		"a broker key that is the printed form of a secret": {func() RunSpec {
			s := codexSpec()
			s.BrokerKey = "[redacted]"
			return s
		}, "what a secret prints as"},
	} {
		if err := c.spec().Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
}

// The Builder's instructions are taken at 64 KiB and refused at one byte more,
// and so are ones that are not UTF-8.
func TestAProtocolIsTakenToItsCapInUTF8(t *testing.T) {
	s := validSpec(t)
	s.Instructions = strings.Repeat("x", 65536)
	if err := s.Validate(); err != nil {
		t.Errorf("Builder's instructions of 65536 bytes: %v", err)
	}
	s.Instructions += "x"
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "Builder's instructions are 65537 bytes") || !strings.Contains(err.Error(), "over the 65536 they may be") {
		t.Errorf("Builder's instructions of 65537 bytes: %v", err)
	}
	s.Instructions = "You are the Builder \xff\xfe of this repository.\n"
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "not plain text") {
		t.Errorf("Builder's instructions that are not UTF-8: %v", err)
	}
}

// A run on a subscription account names its account's folder and takes no
// login variable or login; with a folder, either is refused, and so is a
// folder given by a relative path. The launcher's half is the claudecode
// test of the account's folder.
func TestASubscriptionRunTakesItsFolderAndNoLogin(t *testing.T) {
	folder := func(s *RunSpec) { s.LoginDir, s.LoginVar, s.LoginToken = "/home/mayor/.saasy/logins/plan", "", "" }
	s := validSpec(t)
	folder(&s)
	if err := s.Validate(); err != nil {
		t.Fatalf("a run on its account's folder: %v", err)
	}
	for name, c := range map[string]struct {
		mutate func(*RunSpec)
		want   string
	}{
		"a login variable beside it": {func(s *RunSpec) { s.LoginVar = EnvAnthropicKey }, "a session on one is handed no login variable"},
		"a login beside it":          {func(s *RunSpec) { s.LoginToken = "a-login-0123456789012345" }, "a session on one is handed no login variable"},
		"a relative folder":          {func(s *RunSpec) { s.LoginDir = "logins/plan" }, "must be an absolute path"},
	} {
		s := validSpec(t)
		folder(&s)
		c.mutate(&s)
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
}

// A secret in a spec does not come out when the spec is printed, logged, or
// marshalled; only Reveal gives it up.
func TestSecretsDoNotPrint(t *testing.T) {
	const token = "sk-ant-api03-not-a-real-key"
	s := validSpec(t)
	s.BridgeToken = "run-token-9f2c1d"
	texts := map[string]string{}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		texts["the spec with "+verb] = fmt.Sprintf(verb, s)
		texts["the token with "+verb] = fmt.Sprintf(verb, s.LoginToken)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	texts["the spec as JSON"] = string(raw)
	var log bytes.Buffer
	slog.New(slog.NewTextHandler(&log, nil)).Info("launch", "token", s.LoginToken, "spec", s)
	texts["a log line"] = log.String()
	for name, text := range texts {
		for _, secret := range []string{token, "run-token-9f2c1d", fmt.Sprintf("%x", token)} {
			if strings.Contains(text, secret) {
				t.Errorf("%s carries a secret: %s", name, text)
			}
		}
	}
	if s.LoginToken.Reveal() != token {
		t.Errorf("Reveal = %q", s.LoginToken.Reveal())
	}
}

// The names a run sets itself, or that steer the vendor CLI, git, or the
// sandbox wrapper, are not a preset's or a builder's to set.
func TestReservedEnv(t *testing.T) {
	for _, name := range []string{
		"HOME", "USER", "LOGNAME", "PATH", "TMPDIR", "SHELL", "ENV", "BASH_ENV", "DISABLE_AUTOUPDATER",
		"NODE_OPTIONS", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL",
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_ORGANIZATION", "OPENAI_PROJECT", "CODEX_API_KEY", "CODEX_HOME",
		"GIT_DIR", "GIT_AUTHOR_NAME", "GIT_CONFIG_GLOBAL", "SAASY_HOME", "SAASY_TICKET", "DYLD_INSERT_LIBRARIES", "LD_PRELOAD",
		// Trust and routing of the connection the login token travels on.
		"NODE_TLS_REJECT_UNAUTHORIZED", "SSL_CERT_FILE", "SSL_CERT_DIR", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "https_proxy", "no_proxy",
		// The runtime under the vendor CLI, vendor switches with no vendor prefix, and the shell.
		"BUN_BE_BUN", "MCP_TIMEOUT", "DISABLE_TELEMETRY", "ENABLE_TOOL_SEARCH", "API_TIMEOUT_MS", "IS_SANDBOX", "MAX_THINKING_TOKENS",
		"SHELLOPTS", "BASHOPTS", "PS4", "CDPATH", "GLOBIGNORE", "IFS",
		// The code hosts' tokens, which a run sends itself.
		"GH_TOKEN",
		"GITLAB_TOKEN",
	} {
		if !ReservedEnv(name) {
			t.Errorf("%s must be reserved", name)
		}
	}
	for _, name := range []string{"APP_MODE", "GOFLAGS", "GOCACHE", "GOMODCACHE", "NODE_ENV", "CGO_ENABLED", "DATABASE_URL"} {
		if ReservedEnv(name) {
			t.Errorf("%s is a toolchain's or an application's variable and must be allowed", name)
		}
	}
	if err := CheckEnv("preset go", map[string]string{"GOFLAGS": "-mod=mod", "GIT_DIR": "/x"}); err == nil || !strings.Contains(err.Error(), "preset go sets GIT_DIR") {
		t.Errorf("want the reserved name refused with its source, got %v", err)
	}
	if err := CheckEnv("preset go", map[string]string{"GOFLAGS": "a\x00b"}); err == nil {
		t.Error("a value with a NUL byte must be refused")
	}
}

// A variable under OpenAI's or Codex's prefix is refused from a preset and
// from a Builder's own environment, as one under Anthropic's is, so that no
// key, organization, or project reaches a session's commands that way; the
// refusal gives that reason, and never says the variables are the
// application's, which an application's own key under one would be.
func TestAVendorsVariableIsRefusedFromAPresetAndABuilder(t *testing.T) {
	vendorsReason := func(err error) bool {
		return strings.Contains(err.Error(), "a key, an organization, or a project into the commands of a session that holds no key of its own") && !strings.Contains(err.Error(), "its application's")
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENAI_ORGANIZATION", "OPENAI_PROJECT", "OPENAI_BASE_URL", "CODEX_API_KEY", "CODEX_HOME"} {
		t.Run(name+" from a preset", func(t *testing.T) {
			err := CheckEnv("preset go", map[string]string{"GOFLAGS": "-mod=mod", name: "a-value-of-the-test"})
			if err == nil || !strings.Contains(err.Error(), "preset go sets "+name) || !vendorsReason(err) {
				t.Errorf("want the preset's %s refused with the vendors' reason, got %v", name, err)
			}
		})
		t.Run(name+" from a Builder", func(t *testing.T) {
			s := validSpec(t)
			s.ExtraEnv = map[string]string{"APP_MODE": "test", name: "a-value-of-the-test"}
			if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "the builder's extra environment sets "+name) || !vendorsReason(err) {
				t.Errorf("want the Builder's %s refused with the vendors' reason, got %v", name, err)
			}
		})
	}
}

// The ticket's model and effort win over the builder's, and there is no
// default behind the builder's. The claim's Resolve refuses an alias the
// harness documents, the Builder's or the ticket's, naming it; an exact ID is
// taken.
func TestModelsAreExactIDs(t *testing.T) {
	for _, args := range [][2]string{{"sonnet", ""}, {"claude-opus-5-5", "haiku"}} {
		if _, _, err := Resolve("claudecode", args[0], "high", args[1], ""); err == nil || !strings.Contains(err.Error(), "is an alias claudecode documents") {
			t.Errorf("Resolve of %q over %q: %v", args[1], args[0], err)
		}
	}
	if model, _, err := Resolve("claudecode", "claude-opus-5-5", "high", "claude-fable-5-1", ""); err != nil || model != "claude-fable-5-1" {
		t.Errorf("an exact ID: %q, %v", model, err)
	}
}

func TestResolveModelAndEffort(t *testing.T) {
	cases := []struct {
		name                        string
		builderModel, builderEffort string
		ticketModel, ticketEffort   string
		wantModel, wantEffort       string
	}{
		{"builder config", "claude-opus-5-5", "high", "", "", "claude-opus-5-5", "high"},
		{"ticket overrides both", "claude-opus-5-5", "high", "claude-fable-5-1", "xhigh", "claude-fable-5-1", "xhigh"},
		{"ticket overrides one", "claude-opus-5-5", "high", "", "max", "claude-opus-5-5", "max"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			model, effort, err := Resolve("claudecode", c.builderModel, c.builderEffort, c.ticketModel, c.ticketEffort)
			if err != nil || model != c.wantModel || effort != c.wantEffort {
				t.Errorf("Resolve = %q, %q, %v; want %q, %q", model, effort, err, c.wantModel, c.wantEffort)
			}
		})
	}
	refusals := []struct {
		name string
		args [4]string
		want string
	}{
		{"no model anywhere", [4]string{"", "high", "", ""}, "names a model"},
		{"no effort anywhere", [4]string{"claude-opus-5-5", "", "", ""}, "names an effort"},
		{"nothing set, where a default used to apply", [4]string{"", "", "", ""}, "names a model"},
		{"an effort the vendor does not list", [4]string{"claude-opus-5-5", "ultra", "", ""}, `effort "ultra"`},
		{"the workflow toggle as an effort", [4]string{"claude-opus-5-5", "high", "", "ultracode"}, `effort "ultracode"`},
		{"a model that is a flag", [4]string{"--bare", "high", "", ""}, `model "--bare"`},
		{"a ticket model that is a flag", [4]string{"claude-opus-5-5", "high", "--bare", ""}, `model "--bare"`},
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := Resolve("claudecode", c.args[0], c.args[1], c.args[2], c.args[3])
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
	// Codex's efforts are listed too (TestACodexBuilderRunsAtLowToMax);
	// a harness saasy has no list for is still refused.
	if _, _, err := Resolve("gemini", "gpt", "high", "", ""); err == nil || !strings.Contains(err.Error(), "no runner yet") {
		t.Errorf("a harness with no runner, got %v", err)
	}
}

// A Codex Builder runs at low to max, the efforts Codex sends as configured;
// ultra, for which Codex sends a level the model's list picks, is refused at
// the config's check and at Resolve, whether the Builder or the ticket names
// it.
func TestACodexBuilderRunsAtLowToMax(t *testing.T) {
	builder := func(effort string) config.Builders {
		return config.Builders{"api": {Remote: "git@github.com:org/api.git", Harness: config.VendorCodex, Model: "gpt-6-astra", Effort: effort, Account: "plan"}}
	}
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		if _, got, err := Resolve(config.VendorCodex, "gpt-6-astra", effort, "", ""); err != nil || got != effort {
			t.Errorf("effort %s: %q, %v", effort, got, err)
		}
		if err := builder(effort).Validate(); err != nil {
			t.Errorf("a Codex Builder at %s: %v", effort, err)
		}
	}
	for _, args := range [][2]string{{"ultra", ""}, {"high", "ultra"}} {
		if _, _, err := Resolve(config.VendorCodex, "gpt-6-astra", args[0], "", args[1]); err == nil || !strings.Contains(err.Error(), `effort "ultra" is not one codex accepts; use one of low, medium, high, xhigh, max`) {
			t.Errorf("ultra from %v at Resolve: %v", args, err)
		}
	}
	if err := builder("ultra").Validate(); err == nil || !strings.Contains(err.Error(), `effort "ultra" is not one codex accepts`) {
		t.Errorf("a Codex Builder at ultra: %v", err)
	}
}

func TestBaseEnvCarriesNothingElse(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_secret")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")
	t.Setenv("TMPDIR", "/tmp/x")
	env := BaseEnv()
	for k := range env {
		if k != "PATH" && k != "HOME" && k != "TMPDIR" {
			t.Errorf("BaseEnv carries %s", k)
		}
	}
	if env["TMPDIR"] != "/tmp/x" || env["PATH"] == "" {
		t.Errorf("BaseEnv = %v", env)
	}
	if got := EnvList(map[string]string{"B": "2", "A": "1"}); len(got) != 2 || got[0] != "A=1" || got[1] != "B=2" {
		t.Errorf("EnvList = %v, want sorted pairs", got)
	}
}

func TestPathAheadOfShims(t *testing.T) {
	const dev = "/Library/Developer/CommandLineTools/usr/bin"
	cases := []struct{ name, list, dir, want string }{
		{"just ahead of the stand-ins", "/opt/homebrew/bin:/usr/bin:/bin", dev, "/opt/homebrew/bin:" + dev + ":/usr/bin:/bin"},
		{"stand-ins first", "/usr/bin:/bin", dev, dev + ":/usr/bin:/bin"},
		{"a trailing slash is the same directory", "/bin:/usr/bin/", dev, "/bin:" + dev + ":/usr/bin/"},
		{"already ahead", dev + ":/usr/bin", dev, dev + ":/usr/bin"},
		{"no stand-ins on the list", "/opt/homebrew/bin:/bin", dev, "/opt/homebrew/bin:/bin"},
		{"nothing found", "/usr/bin:/bin", "", "/usr/bin:/bin"},
		{"the stand-ins' own directory", "/usr/bin:/bin", "/usr/bin", "/usr/bin:/bin"},
	}
	for _, c := range cases {
		if got := PathAheadOfShims(c.list, c.dir); got != c.want {
			t.Errorf("%s: PathAheadOfShims(%q, %q) = %q, want %q", c.name, c.list, c.dir, got, c.want)
		}
	}
}

func TestDeveloperBinAsksXcrun(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_secret")
	old := xcrun
	t.Cleanup(func() { xcrun = old })
	tools := t.TempDir()

	fake, record := testutil.FakeCLI(t, "xcrun", filepath.Join(tools, "git")+"\n", 0)
	xcrun = fake
	dir, err := DeveloperBin(t.Context())
	if err != nil || dir != tools {
		t.Fatalf("DeveloperBin = %q, %v; want %s", dir, err, tools)
	}
	if raw, err := os.ReadFile(filepath.Join(record, "args")); err != nil || string(raw) != "--find\ngit\n" {
		t.Errorf("xcrun was asked %q, %v", raw, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(record, "env")); strings.Contains(string(raw), "GH_TOKEN") {
		t.Error("the lookup runs with the base environment only")
	}

	for name, out := range map[string]string{
		"a directory that does not exist": "/nonexistent/usr/bin/git\n",
		"an answer that is no path":       "git\n",
		"no answer":                       "",
	} {
		xcrun, _ = testutil.FakeCLI(t, "xcrun", out, 0)
		if dir, err := DeveloperBin(t.Context()); err == nil {
			t.Errorf("%s: want an error, got %q", name, dir)
		}
	}
	xcrun, _ = testutil.FakeCLI(t, "xcrun", "xcrun: error: no developer tools\n", 1)
	if _, err := DeveloperBin(t.Context()); err == nil || !strings.Contains(err.Error(), "--find git") {
		t.Errorf("a failing xcrun must be reported, got %v", err)
	}
}

// git inside a builder session reads nothing of the user's or the machine's.
func TestGitEnvReadsNoConfigOutsideTheClone(t *testing.T) {
	env := GitEnv()
	for k, want := range map[string]string{"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0"} {
		if env[k] != want {
			t.Errorf("%s = %q, want %q", k, env[k], want)
		}
	}
	// The counted pairs must be complete, or git refuses to run at all.
	if env["GIT_CONFIG_COUNT"] != "2" {
		t.Fatalf("GIT_CONFIG_COUNT = %q", env["GIT_CONFIG_COUNT"])
	}
	for _, i := range []string{"0", "1"} {
		if env["GIT_CONFIG_KEY_"+i] == "" || env["GIT_CONFIG_VALUE_"+i] != "/dev/null" {
			t.Errorf("config pair %s = %q, %q", i, env["GIT_CONFIG_KEY_"+i], env["GIT_CONFIG_VALUE_"+i])
		}
	}
}

func TestPrefetchRunsInTheCheckoutWithACleanEnvironment(t *testing.T) {
	t.Setenv("GH_TOKEN", "ghp_secret")
	fetch, record := testutil.FakeCLI(t, "fetchdeps", "fetched\n", 0)
	checkout, runDir := t.TempDir(), filepath.Join(t.TempDir(), "run")
	vars := policy.Vars{Home: "/home/mayor", Run: runDir, Clone: "/home/mayor/clone", Cache: "/home/mayor/.saasy/projects/town/cache"}
	preset := policy.Preset{Name: "fake", Prefetch: []string{fetch + " mod download all"},
		PrefetchEnv: map[string]string{"GOFLAGS": "-mod=mod", "GOMODCACHE": "{cache}/gomod"}}

	if err := Prefetch(t.Context(), preset, vars, checkout); err != nil {
		t.Fatalf("Prefetch: %v", err)
	}
	read := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(record, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if got := read("args"); got != "mod\ndownload\nall\n" {
		t.Errorf("args = %q", got)
	}
	if got, err := filepath.EvalSymlinks(strings.TrimSpace(read("cwd"))); err != nil || got != mustEval(t, checkout) {
		t.Errorf("prefetch ran in %q, want the checkout %s", got, checkout)
	}
	env := read("env")
	if strings.Contains(env, "GH_TOKEN") || !strings.Contains(env, "GOFLAGS=-mod=mod") || !strings.Contains(env, "GOMODCACHE=/home/mayor/.saasy/projects/town/cache/gomod") {
		t.Errorf("prefetch environment must be the base plus the expanded prefetch_env, got:\n%s", env)
	}
	log, err := os.ReadFile(filepath.Join(runDir, "prefetch.log"))
	if err != nil || !strings.Contains(string(log), "fetched") {
		t.Errorf("prefetch output should be kept in the run directory: %q, %v", log, err)
	}

	failing, _ := testutil.FakeCLI(t, "fetchdeps", "no network\n", 1)
	err = Prefetch(t.Context(), policy.Preset{Name: "fake", Prefetch: []string{failing}}, vars, checkout)
	if err == nil || !strings.Contains(err.Error(), "the run does not start") {
		t.Errorf("a failed prefetch must stop the run, got %v", err)
	}
	if err := Prefetch(t.Context(), policy.Preset{Name: "none"}, vars, checkout); err != nil {
		t.Errorf("a preset with no prefetch is fine: %v", err)
	}
}

func TestDefaultLimitsAreAllSet(t *testing.T) {
	if DefaultLimits.MaxTurns <= 0 || DefaultLimits.MaxBudgetUSD <= 0 || DefaultLimits.Timeout < time.Minute {
		t.Errorf("DefaultLimits = %+v", DefaultLimits)
	}
}

// A session's limits come from the Builder's limits table, with the default
// for each key it leaves out.
func TestSessionLimitsComeFromTheConfig(t *testing.T) {
	if got := LimitsFrom(config.Limits{}); got != DefaultLimits || got != (Limits{MaxTurns: 300, MaxBudgetUSD: 20, Timeout: 60 * time.Minute}) {
		t.Errorf("limits with no table = %+v, defaults %+v", got, DefaultLimits)
	}
	got := LimitsFrom(config.Limits{MaxTurns: 40, Timeout: config.Duration(25 * time.Minute)})
	if got != (Limits{MaxTurns: 40, MaxBudgetUSD: 20, Timeout: 25 * time.Minute}) {
		t.Errorf("limits = %+v", got)
	}
}

func mustEval(t *testing.T, path string) string {
	t.Helper()
	got, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

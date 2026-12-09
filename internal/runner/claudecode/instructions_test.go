package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// The Claude launcher passes the run's instructions as runner.Instructions
// builds them for either harness, the run's bounds last, where it passed its
// own text before, naming each path its boundary opens to writing; the skills'
// list the run carried from before its claim, a launch whose skills it would
// list otherwise refused; and instructions past ProtocolMax refuse the run
// before the vendor CLI starts, never cut. The text itself is runner's test
// of this name, the list made and carried before the claim run's.
func TestOneInstructionsTextForEitherHarness(t *testing.T) {
	l, spec, record := fixture(t, stream(t), 0)
	spec.Protected = []string{"internal/x_test.go"}
	spec.Preset.Hosts = []string{"proxy.golang.org"}
	spec.BridgeToken = "token-9f2c1d"
	spec.RepoFiles = []runner.RepoFile{{Name: "AGENTS.md", Text: []byte("Tabs, not spaces.\n")}}
	// What the run says of the launch before its claim, the run directory's
	// paths the bounds name, which the bounds below are written with.
	var err error
	if _, spec.RunWrites, err = l.Instructed(spec); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	got := readFile(t, filepath.Join(spec.RunDir, protocolFile))
	if !strings.Contains(recorded(t, record, "args"), "--append-system-prompt-file\n"+filepath.Join(spec.RunDir, protocolFile)+"\n") {
		t.Error("the instructions' file is not passed")
	}
	rules := strings.Index(got, "## This repository's own instruction files")
	bounds := strings.Index(got, runner.Bounds(spec))
	if !strings.HasPrefix(got, strings.TrimRight(testProtocol, "\n")) || rules < 0 || bounds < rules || !strings.HasSuffix(got, runner.Bounds(spec)+"\n") {
		t.Errorf("the system prompt file is not the run's instructions, the bounds last:\n%s", got)
	}
	if !strings.Contains(got, "`internal/x_test.go`") || !strings.Contains(got, "`"+spec.Clone+"`") {
		t.Errorf("the bounds are not the run's:\n%s", got)
	}
	// The bounds' words hold to the run's boundary as the launcher wrote it:
	// every path it opens to writing is the run's temp folder or one the
	// bounds name exactly, the run directory's each by its own; every host it
	// lets through is the model's or one the bounds name.
	var boundary struct {
		Filesystem struct {
			AllowWrite []string `json:"allowWrite"`
		} `json:"filesystem"`
		Network struct {
			AllowedDomains []string `json:"allowedDomains"`
		} `json:"network"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(spec.RunDir, "sandbox.json"))), &boundary); err != nil || len(boundary.Filesystem.AllowWrite) == 0 || len(boundary.Network.AllowedDomains) == 0 {
		t.Fatalf("the run's boundary: %v", err)
	}
	tmp := envOf(t, record)["TMPDIR"]
	_, preset, _ := strings.Cut(got, "in the preset's folders, ")
	preset, _, _ = strings.Cut(preset, "; ")
	for _, dir := range boundary.Filesystem.AllowWrite {
		// A path in the run directory, the run directory itself among them, is
		// named by the bounds' list of the paths open there or the preset's
		// folders, and by nothing else.
		if dir == spec.RunDir || strings.HasPrefix(dir, spec.RunDir+string(filepath.Separator)) {
			if !slices.Contains(spec.RunWrites, dir) && !strings.Contains(preset, "`"+dir+"`") {
				t.Errorf("the boundary opens %s to writing, which the bounds' paths in the run directory, %q, and the preset's, %s, do not name", dir, spec.RunWrites, preset)
			}
			continue
		}
		if !(dir == tmp && strings.Contains(got, "`$TMPDIR`")) && !strings.Contains(got, "`"+dir+"`") {
			t.Errorf("the boundary opens %s to writing, which the bounds do not name", dir)
		}
	}
	for _, host := range boundary.Network.AllowedDomains {
		if !slices.Contains(vendorHosts, host) && !strings.Contains(got, "`"+host+"`") {
			t.Errorf("the boundary lets the session reach %s, which the bounds do not say", host)
		}
	}
	if !strings.Contains(got, "no network but the model's own hosts and the ones the preset names") {
		t.Errorf("the bounds do not say the network the run has:\n%s", got)
	}

	// A repository's own large instruction file is passed whole and never
	// refuses the run, the whole past ProtocolMax.
	l, spec, record = fixture(t, stream(t), 0)
	spec.Protocol = strings.Repeat("A line of the protocol.\n", 512)
	large := strings.Repeat("a line of the owners' rules\n", 60<<10/28)
	spec.RepoFiles = []runner.RepoFile{{Name: "AGENTS.md", Text: []byte(large)}}
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("a repository's 60 KiB AGENTS.md: %v", err)
	}
	if got := readFile(t, filepath.Join(spec.RunDir, protocolFile)); !strings.Contains(got, large) || len(got) <= runner.ProtocolMax {
		t.Errorf("the repository's 60 KiB AGENTS.md is not passed whole: %d bytes", len(got))
	}

	// saasy's own parts past ProtocolMax: the launch is refused and nothing
	// is cut. The run refuses them before its claim (run's test of this
	// name); the launch holds them again with the skills' list.
	l, spec, record = fixture(t, stream(t), 0)
	spec.Protocol = strings.Repeat("p", runner.ProtocolMax-10)
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "the run is refused") {
		t.Fatalf("saasy's own parts past ProtocolMax: %v", err)
	}
	if _, err := os.Stat(filepath.Join(record, "started-as")); err == nil {
		t.Error("the vendor CLI was started")
	}
	if _, err := os.Stat(filepath.Join(spec.RunDir, protocolFile)); err == nil {
		t.Error("instructions past ProtocolMax were written, cut or whole")
	}

	// The skills' list is the one the run checked before its claim and
	// carried: a launch whose skills would be listed otherwise is refused
	// before the vendor CLI starts.
	skills := t.TempDir()
	skillFile(t, skills, "saasy-ticket", "name: saasy-ticket\ndescription: Writing a saasy ticket.\n", "Read the ticket template.\n")
	for name, list := range map[string]string{"none carried": "", "another list": "\n\n## Skills\n\n- `saasy:other`: Another.\n"} {
		l, spec, record = fixture(t, stream(t), 0)
		spec.SkillDirs, spec.SkillList = []string{skills}, list
		if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "not the ones its instructions were checked with before its claim") {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(record, "started-as")); err == nil {
			t.Errorf("%s: the vendor CLI was started", name)
		}
	}
	if list, _, err := l.Instructed(spec); err != nil || list != "\n\n## Skills\n\nThese skills are available in this session. Each is a short pointer to a document or a procedure. To use one, call the Skill tool with the skill's name exactly as written here.\n\n- `saasy:saasy-ticket`: Writing a saasy ticket.\n" {
		t.Errorf("Instructed's list: %q, %v", list, err)
	}
}

// The repository's own files a Claude session is handed are the ones the run
// read from the base's commit (RunSpec.RepoFiles), never the clone's, which a
// round's branch may have changed: neither the clone's AGENTS.md nor a
// CLAUDE.md only the clone holds reaches the instructions, and a run whose
// base holds neither file passes no section of them. The Codex launcher's
// half is codex's test of this name, the read at the base runner's
// TestTheFilesAreTheCommitsAndNeverABranchsOrAWorkTrees, and a round's run's
// TestARoundIsHandedTheBasesInstructionFilesAndNotItsBranchs.
func TestTheReposFilesPassedAreTheBasesAndNeverTheClones(t *testing.T) {
	for _, base := range [][]runner.RepoFile{{{Name: "AGENTS.md", Text: []byte("The base's rules.\n")}}, nil} {
		l, spec, _ := fixture(t, stream(t), 0)
		for name, text := range map[string]string{"AGENTS.md": "The branch's rules.\n", "CLAUDE.md": "The branch's own.\n"} {
			if err := os.WriteFile(filepath.Join(spec.Clone, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		spec.RepoFiles = base
		if _, err := l.Launch(t.Context(), spec); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		got := readFile(t, filepath.Join(spec.RunDir, protocolFile))
		passed := strings.Contains(got, " path=\"AGENTS.md\">\nThe base's rules.\n</repo-file-")
		section := strings.Contains(got, "## This repository's own instruction files")
		if strings.Contains(got, "branch's") || strings.Contains(got, "CLAUDE.md") || passed != (base != nil) || section != (base != nil) {
			t.Errorf("the base's files %v: want them alone, and nothing of the clone's:\n%s", base, got)
		}
	}
}

// listed sets the skills' list spec carries to its launch, as a run writes
// it before its claim (Launcher.Instructed).
func listed(t *testing.T, l *Launcher, spec *runner.RunSpec) {
	t.Helper()
	list, _, err := l.Instructed(*spec)
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	spec.SkillList = list
}

// Of the run's secrets, an api_key account's key alone reaches its session's
// environment, where the vendor's CLI reads it; every other secret, the
// bridge's token among them, goes to saasy's own client alone, whatever
// saasy's own environment holds. This row holds what the launcher already did,
// building the session's environment from nothing, and passes without the
// pipe; the pipe itself is run's and daemon's test of this name, whose rows
// fail without it.
func TestARunsSecretsComeOnAPipe(t *testing.T) {
	others := map[string]string{
		"GH_TOKEN": "github-token-of-twenty-chars", "SAASY_GITHUB_APP_KEY": "-----BEGIN RSA PRIVATE KEY-----", "SAASY_GITHUB_APP_KEY_FILE": "/keys/app.pem",
		"GITLAB_TOKEN": "gitlab-token-of-twenty-chars", policy.BridgeTokenEnv: "a-bridge-token-of-twenty-chars",
	}
	for k, v := range others {
		t.Setenv(k, v)
	}
	_, spec, _ := fixture(t, stream(t), 0)
	spec.BridgeToken = "the-runs-own-bridge-token-0123456789"
	env := buildEnv(spec, policy.Preset{}, "/home/run", "mayor", "/tmp/sv-1", "/tmp/sr-1", "/r/claude-config")
	if env[runner.EnvAnthropicKey] != spec.LoginToken.Reveal() {
		t.Errorf("the session's environment lacks the account's API key")
	}
	for k, v := range env {
		for name, secret := range others {
			if k == name || strings.Contains(v, secret) {
				t.Errorf("the session's environment holds %s, in %s", name, k)
			}
		}
		if strings.Contains(v, spec.BridgeToken.Reveal()) {
			t.Errorf("the session's environment holds the bridge token, in %s", k)
		}
	}
}

// The session's environment holds its api_key account's secret in
// ANTHROPIC_API_KEY, and never a setup token in CLAUDE_CODE_OAUTH_TOKEN,
// whatever saasy's own environment holds; a run that names no variable is
// refused at the launch, and so is one that names the setup token's. The
// other halves are the tests of this name in config, charter, run, and
// daemon.
func TestAClaudeBuilderNamesItsAccount(t *testing.T) {
	const setupToken = "CLAUDE_CODE_OAUTH_TOKEN"
	t.Setenv(setupToken, "saasys-own-login-token-0123456789")
	t.Setenv(runner.EnvAnthropicKey, "saasys-own-api-key-0123456789")
	_, spec, _ := fixture(t, stream(t), 0)
	spec.LoginToken, spec.LoginVar = "the-accounts-secret-0123456789", runner.EnvAnthropicKey
	env := buildEnv(spec, policy.Preset{}, "/home/run", "mayor", "/tmp/sv-1", "/tmp/sr-1", "/r/claude-config")
	if env[runner.EnvAnthropicKey] != "the-accounts-secret-0123456789" {
		t.Errorf("the session's environment lacks the account's secret")
	}
	if _, set := env[setupToken]; set {
		t.Errorf("the session's environment holds %s", setupToken)
	}
	for k, v := range env {
		if strings.Contains(v, "saasys-own") {
			t.Errorf("saasy's own login reached the session, in %s", k)
		}
	}
	l, spec, _ := fixture(t, stream(t), 0)
	spec.LoginVar = ""
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "names no variable its login is handed in") {
		t.Errorf("a run with no login's variable: %v", err)
	}
	l, spec, _ = fixture(t, stream(t), 0)
	spec.LoginVar = setupToken
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "a Claude session is handed its account's API key in ANTHROPIC_API_KEY alone") {
		t.Errorf("a run handing its login in the setup token's variable: %v", err)
	}
}

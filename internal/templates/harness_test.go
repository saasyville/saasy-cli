package templates

import (
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The built-in protocol rendered for claudecode holds Claude's blocks alone
// and for codex Codex's alone, the bridge as `saasy bridge` and the shell
// rules as saasy's guard's; a rule both enforce stays one sentence, the
// agent folders' among them. A template whose block has no part for the
// harness is refused, naming the block and the harness, wherever the block
// stands; a template that names no harness renders for claudecode as it
// always did and is refused for codex. The risk levels' skill says where
// the levels are, "at the end of your prompt, after the ticket", never "the
// launch prompt".
func TestTheProtocolHasABlockPerHarness(t *testing.T) {
	if !slices.Equal(Harnesses, []string{config.VendorClaudeCode, config.VendorCodex}) {
		t.Fatalf("the harnesses a block names, %v, are not the config's", Harnesses)
	}
	claude, codex := sample(), sample()
	codex.Builder.Harness = HarnessCodex
	forClaude, err := Protocol(Set{}, claude)
	if err != nil {
		t.Fatal(err)
	}
	forCodex, err := Protocol(Set{}, codex)
	if err != nil {
		t.Fatal(err)
	}
	claudes := []string{
		"- The bridge's calls are tools of yours, each by the name this protocol gives it.\n",
		"- One command per call, or literal paths in a chain. A chained command containing `$VAR` is refused.\n",
		"- No wrapper commands (`xargs`, `env`, `timeout`, `nohup`, shells, interpreters). Run the inner command directly.\n",
	}
	codexs := []string{
		"`saasy bridge <call>`, the call's arguments as one JSON object on standard input",
		"`saasy bridge --list` prints every call and its arguments.",
		"It prints the answer as JSON and exits 0; it exits 1 when the call was refused, saying why, and 2 when it could not be made.",
		"saasy's guard refuses a chained command containing `$VAR`.",
		// The shells Codex runs every command in are the guard's alone, which
		// the rules file leaves out.
		"saasy's guard refuses them all, and its command rules all but `sh`, `bash`, and `zsh`, which your commands run in and the guard alone refuses. Run the inner command directly.",
		"saasy's command rules forbid what a Builder never runs, each with its reason",
		"The guard refuses the same, the shells too, but for what the preset may allow.",
		// Every patch from the shell, a cd before it or not.
		"the guard refuses `apply_patch` from the shell, whose folder for the patch's paths it is not told.",
	}
	for _, s := range claudes {
		if !strings.Contains(forClaude, s) || strings.Contains(forCodex, s) {
			t.Errorf("Claude's part %q is not Claude's alone", s)
		}
	}
	for _, s := range codexs {
		if !strings.Contains(forCodex, s) || strings.Contains(forClaude, s) {
			t.Errorf("Codex's part %q is not Codex's alone", s)
		}
	}
	// Shared sentences, one for both: the calls by name, the agent folders,
	// named once, and a program named as a plain word, which the guard holds
	// under both.
	folders := "Never touch `.git/hooks` or `.git/config`, nor any agent folder, `.claude/`, `.codex/`, or `.agents/`, wherever it is in the repository."
	plain := "- Name the program a command runs as a plain word (`git status`, never `$g status` or `$(which git) status`): the guard refuses a program the shell makes from a variable, a substitution, or a pattern.\n"
	for name, text := range map[string]string{"claudecode": forClaude, "codex": forCodex} {
		if strings.Count(text, folders) != 1 || strings.Count(text, "`.codex/`") != 1 || strings.Count(text, plain) != 1 {
			t.Errorf("%s: the agent folders or the plain program are not said in one sentence:\n%s", name, text)
		}
		for _, call := range []string{"`ticket_create`", "`note_send`", "`ticket_search`", "`note_list_unacked`", "`note_ack`", "`request_access`", "`ticket_update`", "`ticket_comment`"} {
			if !strings.Contains(text, call) {
				t.Errorf("%s: the call %s is not named", name, call)
			}
		}
		if strings.Contains(text, "{{") || strings.Contains(text, "harness") {
			t.Errorf("%s: a block's marks are left in the text", name)
		}
	}

	// A block with no part for the harness: refused, naming both, even where
	// the block stands in a branch this run does not take.
	own := []byte("Rules.\n{{if harness \"claudecode\" \"bridge\"}}Tools.{{end}}\n{{if eq .Project \"elsewhere\"}}{{if harness \"codex\" \"shell\"}}x{{end}}{{if harness \"claudecode\" \"shell\"}}y{{end}}{{end}}\n")
	set := With(map[string][]byte{ProtocolFile: own})
	if _, err := Protocol(set, codex); err == nil || !strings.Contains(err.Error(), `block "bridge" has a part for claudecode and none for codex`) {
		t.Errorf("a block with no codex part: %v", err)
	}
	if out, err := Protocol(set, claude); err != nil || out != "Rules.\nTools.\n\n" {
		t.Errorf("rendered for claudecode: %q, %v", out, err)
	}
	shell := With(map[string][]byte{ProtocolFile: []byte("{{if eq .Project \"elsewhere\"}}{{if harness \"claudecode\" \"shell\"}}y{{end}}{{end}}")})
	if _, err := Protocol(shell, codex); err == nil || !strings.Contains(err.Error(), `block "shell"`) {
		t.Errorf("a block in a branch not taken: %v", err)
	}
	// A template that names no harness: claudecode's alone.
	old := With(map[string][]byte{ProtocolFile: []byte("You are {{.Builder.Name}}. Never push.\n")})
	if out, err := Protocol(old, claude); err != nil || out != "You are api. Never push.\n" {
		t.Errorf("a protocol of before the blocks, for claudecode: %q, %v", out, err)
	}
	if _, err := Protocol(old, codex); err == nil || !strings.Contains(err.Error(), "names no harness") || !strings.Contains(err.Error(), "a codex Builder is refused") {
		t.Errorf("a protocol of before the blocks, for codex: %v", err)
	}
	// What a block may not be written as.
	for name, text := range map[string]string{
		"a harness saasy does not run": `{{if harness "claude" "bridge"}}x{{end}}`,
		"a word that is not quoted":    `{{if harness .Builder.Harness "bridge"}}x{{end}}`,
		"one word":                     `{{if harness "codex"}}x{{end}}`,
	} {
		bad := With(map[string][]byte{ProtocolFile: []byte(text)})
		if _, err := Protocol(bad, claude); err == nil {
			t.Errorf("%s is rendered", name)
		}
	}

	// The built-in skills never say "the launch prompt": a Codex run reads
	// its instructions as a file. The risk levels are in a run's prompt,
	// after the ticket, and not in its instructions.
	names, err := Names()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if !strings.HasPrefix(name, SkillsDir) {
			continue
		}
		raw, _, err := Read(Set{}, name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "launch prompt") {
			t.Errorf("%s says \"the launch prompt\"", name)
		}
	}
	if raw, _, _ := Read(Set{}, "skills/shared/saasy-risk-levels/SKILL.md"); !strings.Contains(string(raw), "at the end of your prompt, after the ticket, whole, and not in your instructions") {
		t.Error("the risk levels' skill does not say they are in your prompt, after the ticket")
	}
}

// One line of the protocol, for both harnesses, asks for git rm or git mv
// for a removal or a rename of a tracked file. The preset's rules and the
// guard's are hook's test of this name.
func TestABuilderRemovesAndRenamesThroughGit(t *testing.T) {
	const line = "- A removal or a rename of a tracked file is made with `git rm` or `git mv`, so that the branch's diff shows it.\n"
	for _, harness := range Harnesses {
		data := sample()
		data.Builder.Harness = harness
		text, err := Protocol(Set{}, data)
		if err != nil || strings.Count(text, line) != 1 {
			t.Errorf("%s: the protocol's line on git rm and git mv: %v\n%s", harness, err, text)
		}
	}
}

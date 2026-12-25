package templates

import (
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The built-in instructions rendered for claudecode hold Claude's blocks
// alone and for codex Codex's alone, the bridge as `saasy bridge` and what
// runs from the preset; what both harnesses hold stays one line, the shell's
// rules and the agent folders' among them. A template whose block has no part
// for the harness is refused, naming the block and the harness, wherever the
// block stands; a template that names no harness renders for claudecode as it
// always did and is refused for codex. The risk levels' skill says where
// the levels are, "at the end of your prompt, after the ticket", never "the
// launch prompt".
func TestTheProtocolHasABlockPerHarness(t *testing.T) {
	if !slices.Equal(Harnesses, []string{config.VendorClaudeCode, config.VendorCodex}) {
		t.Fatalf("the harnesses a block names, %v, are not the config's", Harnesses)
	}
	claude, codex := sample(), sample()
	codex.Builder.Harness = HarnessCodex
	forClaude, forCodex := instructionsFor(t, HarnessClaudeCode, "code"), instructionsFor(t, HarnessCodex, "code")
	claudes := []string{"calls are tools of yours", "Claude Code's own refusal", "you may try other tools"}
	codexs := []string{
		"with the command `saasy bridge <call>`", "as one JSON object on standard input",
		"`saasy bridge --list`", "prints every call and its arguments",
		"prints JSON and exits 0", "exits 1 when the call was refused", "saying why", "2 when it could not be made",
		"the programs that your preset allows", "a set of read-only ones", "A variable set before a command is refused",
		// Every patch from the shell, a cd before it or not.
		"with the `apply_patch` tool itself", "refuses `apply_patch` from the shell", "not told which folder",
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
	// Shared lines, one for both, each found by the phrase it is said with
	// once in the whole text: the calls by name, the agent folders, and what
	// the guard holds under both, a chain with a $, a program that is no plain
	// word, a wrapper, and the git commands it refuses.
	shared := []struct {
		line  string
		facts []string
	}{
		{"nor any agent folder", []string{"Never touch", "`.git/hooks`", "`.git/config`", "`.claude/`", "`.codex/`", "`.agents/`", "wherever it is in the repository"}},
		{"one command per call", []string{"In a chain, write every path out", "a chain that holds a `$` is refused"}},
		{"as a plain word", []string{"Name the program that a command runs", "`git status`", "never `$g status`", "`$(which git) status`", "The guard refuses", "from a variable", "a substitution", "a pattern"}},
		{"with no wrapper", []string{"Run the inner command directly", "`xargs`", "`env`", "`timeout`", "`nohup`", "a shell", "an interpreter", "saasy refuses them all"}},
		{"Never `git push`", []string{"merge", "rebase", "reset", "force", "delete branches", "`pull`", "`fetch`", "`clone`", "`tag`", "`remote`", "`clean`", "`config`", "a branch moved",
			"git's options before its subcommand", "`-C`", "`-c`", "`--no-pager`", "`gh`", "`sudo`", "`su`", "unless your repository's preset allows them", "`curl`", "`wget`", "package installs"}},
	}
	for name, text := range map[string]string{"claudecode": forClaude, "codex": forCodex} {
		for _, said := range shared {
			line := lineWith(section(text, "Shell"), said.line)
			saysOnce(t, name+": the shell's section", line, text, said.line)
			testutil.SaysEach(t, name+": the shell's line on "+said.line, line, said.facts...)
		}
		if strings.Count(text, "`.codex/`") != 1 {
			t.Errorf("%s: the agent folders are not named in one sentence:\n%s", name, text)
		}
		testutil.SaysEach(t, name+": the line on the bridge's calls", lineWith(section(text, "Tickets"), "The bridge's calls")+lineWith(section(text, "Tickets"), "Make the bridge's calls"), "by the name this text gives it")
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
	set := With(map[string][]byte{BuilderFile: own})
	if _, err := BuilderInstructions(set, codex); err == nil || !strings.Contains(err.Error(), `block "bridge" has a part for claudecode and none for codex`) {
		t.Errorf("a block with no codex part: %v", err)
	}
	if out, err := BuilderInstructions(set, claude); err != nil || out != "Rules.\nTools.\n\n" {
		t.Errorf("rendered for claudecode: %q, %v", out, err)
	}
	shell := With(map[string][]byte{BuilderFile: []byte("{{if eq .Project \"elsewhere\"}}{{if harness \"claudecode\" \"shell\"}}y{{end}}{{end}}")})
	if _, err := BuilderInstructions(shell, codex); err == nil || !strings.Contains(err.Error(), `block "shell"`) {
		t.Errorf("a block in a branch not taken: %v", err)
	}
	// A template that names no harness: claudecode's alone.
	old := With(map[string][]byte{BuilderFile: []byte("You are {{.Builder.Name}}. Never push.\n")})
	if out, err := BuilderInstructions(old, claude); err != nil || out != "You are api. Never push.\n" {
		t.Errorf("a template of before the blocks, for claudecode: %q, %v", out, err)
	}
	if _, err := BuilderInstructions(old, codex); err == nil || !strings.Contains(err.Error(), "names no harness") || !strings.Contains(err.Error(), "a codex Builder is refused") {
		t.Errorf("a template of before the blocks, for codex: %v", err)
	}
	// What a block may not be written as.
	for name, text := range map[string]string{
		"a harness saasy does not run": `{{if harness "claude" "bridge"}}x{{end}}`,
		"a word that is not quoted":    `{{if harness .Builder.Harness "bridge"}}x{{end}}`,
		"one word":                     `{{if harness "codex"}}x{{end}}`,
	} {
		bad := With(map[string][]byte{BuilderFile: []byte(text)})
		if _, err := BuilderInstructions(bad, claude); err == nil {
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

// One line of the instructions, for both harnesses, asks for git rm or git mv
// for a removal or a rename of a tracked file. The preset's rules and the
// guard's are hook's test of this name.
func TestABuilderRemovesAndRenamesThroughGit(t *testing.T) {
	for _, harness := range Harnesses {
		text := instructionsFor(t, harness, "code")
		saysOnce(t, harness+": the shell's line on git rm and git mv", lineWith(section(text, "Shell"), "`git rm`"), text,
			"Remove or rename a tracked file", "`git rm`", "`git mv`", "the branch's diff shows it")
	}
}

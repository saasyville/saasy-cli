package hook

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// presetFile writes the guard's file of a preset allowing allow, and returns
// its path.
func presetFile(t *testing.T, allow ...string) string {
	t.Helper()
	raw, err := policy.GuardPresetJSON(policy.Preset{Name: "test", Allow: allow})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), policy.GuardPresetFile)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// goPresetFile is the guard's file of the built-in go preset.
func goPresetFile(t *testing.T) string {
	t.Helper()
	p, err := policy.LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	return presetFile(t, p.Allow...)
}

// The go preset allows git rm and git mv, and no plain rm; under Codex the
// guard's allowlist takes both from it as Claude Code's permission list does
// (policy's golden settings), and refuses rm, which no rule names; under both
// harnesses git's options before the subcommand stay refused, git -C . rm
// among them.
func TestABuilderRemovesAndRenamesThroughGit(t *testing.T) {
	p, err := policy.LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	for _, words := range [][]string{{"git", "rm", "old.go"}, {"git", "mv", "old.go", "new.go"}} {
		if policy.AllowedBy(p.Allow, words) == "" {
			t.Errorf("the go preset does not allow %q", words)
		}
	}
	if rule := policy.AllowedBy(p.Allow, []string{"rm", "old.go"}); rule != "" {
		t.Errorf("the go preset allows plain rm, by %s", rule)
	}
	codex := CodexRun{Ticket: "ex-1234abc"}
	codex.Preset, codex.PresetErr = policy.ReadGuardPreset(goPresetFile(t))
	for cmd, allowed := range map[string]bool{
		"git rm old.go":                     true,
		"git rm -r --cached internal/old":   true,
		"git mv old.go new.go":              true,
		"git -C . rm old.go":                false,
		"git -c core.excludesFile=x mv a b": false,
		"git --git-dir=.git rm old.go":      false,
		"rm old.go":                         false,
		"rm -rf internal":                   false,
	} {
		if d := codex.Guard(bash(cmd)); d.Deny == allowed {
			t.Errorf("under Codex %q: %+v", cmd, d)
		}
		if d := Guard(bash(cmd), "ex-1234abc"); strings.HasPrefix(cmd, "git") && d.Deny == allowed {
			t.Errorf("under Claude Code %q: %+v", cmd, d)
		}
	}
}

// Under Codex the guard learns the run's preset from the file its command
// line names, and is an allowlist. An entry a preset may lift is judged by
// the preset's own allow rules, matched as a Claude Builder's permission list
// matches them, so a narrow rule lifts no more than it names; with no preset
// read, every entry is refused. A program not on the run's list (the preset's
// rules, the commands a Builder reads files with, saasy bridge) is refused,
// zsh's prefixes and a pattern in a program word among them, and so are the
// forms of a listed command that run another program; PowerShell is refused
// under both harnesses whatever the preset says. Under Claude Code the guard
// judges as before, its permission list the allowlist there.
func TestTheGuardUnderCodexJudgesByThePreset(t *testing.T) {
	const ticket = "ex-1234abc"
	codex := func(file, cmd string) Decision {
		t.Helper()
		run := CodexRun{Ticket: ticket}
		run.Preset, run.PresetErr = policy.ReadGuardPreset(file)
		return run.Guard(bash(cmd))
	}
	goPreset := goPresetFile(t)
	tsc := presetFile(t, "Bash(npx tsc)", "Bash(go:*)")
	curl := presetFile(t, "Bash(curl:*)", "Bash(pwsh:*)")
	for _, c := range []struct {
		file, cmd string
		allowed   bool
		says      string
	}{
		{tsc, "npx tsc", true, ""},
		{tsc, "npx other", false, "a package install outside the repository's own toolchain"},
		{tsc, "npx tsc --watch", false, "a package install"},
		{goPreset, "curl https://example.com/x > f", false, "reach no network but the hosts its preset names"},
		{curl, "curl https://example.com/x > f", true, ""},
		{goPreset, "go install golang.org/x/tools@latest", true, ""},
		{goPreset, "go test ./... 2>&1 | tail -5", true, ""},
		{goPreset, "git status && git diff --stat", true, ""},
		{goPreset, "cat go.mod; sed -n '1,20p' main.go; rg -n TODO internal; [ -f go.mod ]", true, ""},
		{goPreset, "cd internal && ls -la", true, ""},
		{goPreset, "saasy bridge ticket_get <<'EOF'\n{\"id\":\"ex-1234abc\"}\nEOF", true, ""},
		{goPreset, "echo $(git log --oneline -1)", true, ""},
		// zsh's prefixes, a pattern in a program word, and programs not on the
		// list; each is refused by the list, the push behind it never judged.
		{goPreset, "noglob git push", false, "`noglob`, which is none of them"},
		{goPreset, "nocorrect git push", false, "`nocorrect`"},
		{goPreset, "- git push", false, "`-`"},
		{goPreset, "builtin exec git push", false, "`builtin`"},
		{goPreset, "repeat 1 git push", false, "`repeat`"},
		{goPreset, "coproc git push", false, "`coproc`"},
		{goPreset, "time -p git push", false, "`-p`"},
		{goPreset, "frobnicate --all", false, "`frobnicate`, which is none of them"},
		{goPreset, "/usr/bin/g(i|i)t reset --hard", false, "only the run's commands run"},
		{goPreset, "/bin/ls", false, "`/bin/ls`"},
		{goPreset, "git checkout -- main.go", false, "`git`"},
		{goPreset, "GIT_CONFIG_COUNT=1 git status", false, "a variable set before a command (`GIT_CONFIG_COUNT`=...)"},
		// A listed command's forms that run another program, whatever allows
		// it: the go preset allows find:* and rg:*.
		{goPreset, "find . -exec git push \\;", false, "find -exec runs another program"},
		{goPreset, "find . -name '*.go' -execdir ls {} +", false, "find -execdir"},
		{goPreset, "rg --pre git x", false, "rg --pre runs another program"},
		{goPreset, "rg -z x", false, "rg -z"},
		{goPreset, "sed -n '1e git push' main.go", false, "sed is taken in its plain forms alone"},
		{goPreset, "sed 's/a/b/e' main.go", false, "sed is taken in its plain forms alone"},
		{goPreset, "sed -f script.sed main.go", false, "sed is taken in its plain forms alone"},
		{goPreset, "sed -i '' 's/a/b/g' main.go", true, ""},
		{goPreset, "sed -e '/^func/,$d' -e 's/x/y/2' main.go", true, ""},
		{goPreset, "sort --compress-program=sh x", false, "sort --compress-program"},
		// PowerShell, whatever the preset says.
		{curl, "pwsh -Command 'git push'", false, "never PowerShell"},
		{goPreset, "powershell -c ls", false, "never PowerShell"},
	} {
		d := codex(c.file, c.cmd)
		if d.Deny == c.allowed || c.says != "" && !strings.Contains(d.Reason, c.says) {
			t.Errorf("under Codex, %q: %+v; want allowed %v, saying %q", c.cmd, d, c.allowed, c.says)
		}
	}
	// The preset's entries as a Claude Builder's permission list judges them:
	// a command the rules match is the guard's to let through, one they do not
	// is refused, the read list's commands aside.
	allow := []string{"Bash(npx tsc)", "Bash(npm install --offline)", "Bash(curl https://proxy.golang.org/*)", "Bash(go:*)"}
	file := presetFile(t, allow...)
	for _, cmd := range []string{"npx tsc", "npx tsc x", "npm install --offline", "npm install left-pad", "curl https://proxy.golang.org/x", "curl https://example.com",
		"go get x", "go install x", "pip install x", "wget x", "cargo install x"} {
		words := strings.Fields(cmd)
		if want, got := policy.AllowedBy(allow, words) != "", !codex(file, cmd).Deny; want != got {
			t.Errorf("%q: the guard under Codex lets it through %v, and a Claude Builder's permission list %v", cmd, got, want)
		}
	}
	// No preset read: every entry a preset may lift refused, and every other
	// program, with the reason why; a patch is judged by its paths alone.
	for name, file := range map[string]string{
		"a missing file":  filepath.Join(t.TempDir(), "gone.json"),
		"a link":          linkTo(t, goPreset),
		"not a preset":    writeText(t, `{"name":"go","allow":["Bash(*)"]}`),
		"another member":  writeText(t, `{"name":"go","allow":[],"hosts":["x"]}`),
		"not JSON":        writeText(t, "allow = []"),
		"a relative path": "guard-preset.json",
	} {
		for _, f := range policy.NeverRun {
			if !f.Liftable {
				continue
			}
			if d := codex(file, strings.Join(f.Words(), " ")+" x"); !d.Deny || !strings.Contains(d.Reason, "could not read the run's preset") {
				t.Errorf("%s: %v: %+v", name, f.Words(), d)
			}
		}
		if d := codex(file, "ls"); !d.Deny {
			t.Errorf("%s: ls passed with no preset read", name)
		}
	}
	if d := (CodexRun{PresetErr: errors.New("x")}).Guard(applyPatch(patch("*** Add File: a.go", "+x"))); d.Deny {
		t.Errorf("a patch of the clone's own with no preset read: %q", d.Reason)
	}
	// Under Claude Code, as before: the guard refuses what the list refuses,
	// PowerShell now among it, and the permission list is the allowlist.
	for _, cmd := range []string{"pwsh -Command ls", "powershell"} {
		if d := Guard(bash(cmd), ticket); !d.Deny || !strings.Contains(d.Reason, "never PowerShell") {
			t.Errorf("under Claude Code, %q: %+v", cmd, d)
		}
	}
	for _, cmd := range []string{"noglob git push", "frobnicate", "find . -exec git push \\;", "rg --pre git x", "npx other", "GIT_CONFIG_COUNT=1 git status"} {
		if d := Guard(bash(cmd), ticket); d.Deny {
			t.Errorf("under Claude Code, %q is the permission list's to judge, and the guard refused it: %q", cmd, d.Reason)
		}
	}
	// The hook's own command line: the ticket and the preset named, as a
	// run's hooks.json names them; the trailer rule held by the flag's ticket.
	commit := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m 'x'"}}`
	if _, stderr, status := runHook(t, commit, "guard", "--codex", "--ticket", ticket, "--preset", goPreset); status != 2 || !strings.Contains(stderr, TrailerKey+" "+ticket) {
		t.Errorf("a commit with no trailer, the ticket on the command line: %d, %q", status, stderr)
	}
	if _, stderr, status := runHook(t, strings.Replace(commit, "'x'", "'x' -m 'Saasy-Ticket: "+ticket+"'", 1), "guard", "--codex", "--ticket", ticket, "--preset", goPreset); status != 0 {
		t.Errorf("a commit with its trailer: %d, %q", status, stderr)
	}
}

func linkTo(t *testing.T, target string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func writeText(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "preset.json")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

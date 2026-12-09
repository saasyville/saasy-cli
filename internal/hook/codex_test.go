package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// patch is a patch of Codex's around its file lines.
func patch(lines ...string) string {
	return "*** Begin Patch\n" + strings.Join(lines, "\n") + "\n*** End Patch\n"
}

func applyPatch(p string) Input {
	return Input{HookEventName: "PreToolUse", ToolName: ToolApplyPatch, ToolInput: map[string]any{"command": p}}
}

// Under Codex the guard appends each refusal to its own record, the file its
// command line names, one JSON line of the tool, the command or the patch's
// paths, and the reason; an allowed call writes none; and a line it cannot
// write leaves the call refused, exit 2 with the reason on stderr. The
// launcher's reading of the record is the codex runner's test of this name.
func TestTheGuardKeepsItsOwnRecord(t *testing.T) {
	record := filepath.Join(t.TempDir(), policy.GuardRecordFile)
	preset := goPresetFile(t)
	guard := func(record string, tool string, input map[string]any) (string, int) {
		raw, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": input})
		_, stderr, status := runHook(t, string(raw), "guard", "--codex", "--ticket", "ex-1234abc", "--preset", preset, "--record", record)
		return stderr, status
	}
	if _, status := guard(record, ToolBash, map[string]any{"command": "go test ./..."}); status != 0 {
		t.Fatalf("an allowed call: status %d", status)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Errorf("an allowed call wrote the record: %v", err)
	}
	pushed, status := guard(record, ToolBash, map[string]any{"command": "git push"})
	edited, status2 := guard(record, ToolApplyPatch, map[string]any{"command": patch("*** Update File: .codex/config.toml", "@@", "+x", "*** Add File: notes.md", "+y")})
	if status != 2 || status2 != 2 {
		t.Fatalf("the refusals: %d, %d", status, status2)
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var lines []policy.GuardRefusal
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var r policy.GuardRefusal
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("a line of the record: %q, %v", line, err)
		}
		lines = append(lines, r)
	}
	if len(lines) != 2 || lines[0].Tool != ToolBash || lines[0].Command != "git push" || lines[0].Reason != strings.TrimSpace(pushed) || lines[0].Paths != nil ||
		lines[1].Tool != ToolApplyPatch || !slices.Equal(lines[1].Paths, []string{".codex/config.toml", "notes.md"}) || lines[1].Command != "" || lines[1].Reason != strings.TrimSpace(edited) {
		t.Errorf("the record: %+v", lines)
	}
	// A record it cannot write: a link where the file is, and none named.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(record, link); err != nil {
		t.Fatal(err)
	}
	for name, at := range map[string]string{"a link": link, "none": ""} {
		if stderr, status := guard(at, ToolBash, map[string]any{"command": "git push"}); status != 2 || !strings.Contains(stderr, "never push") || !strings.Contains(stderr, "could not write this refusal in its own record") {
			t.Errorf("%s for its record: %d, %q", name, status, stderr)
		}
	}
}

// runHook runs `saasy hook <args>` with stdin as a harness starts it, and
// returns what it printed and the status saasy exits with (cli.Fail).
func runHook(t *testing.T, stdin string, args ...string) (stdout, stderr string, status int) {
	t.Helper()
	var out, errOut bytes.Buffer
	o := &cli.Output{Stdout: &out, Stderr: &errOut}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, o)
	root.SetArgs(append([]string{"hook"}, args...))
	root.SetIn(strings.NewReader(stdin))
	if err := root.Execute(); err != nil {
		status = cli.Fail(o, err)
	}
	return out.String(), errOut.String(), status
}

// The guard reads Codex's two shapes. A shell command, Bash with
// tool_input.command, is judged as a Claude one is, every refusal row held; a
// file edit, apply_patch with the patch in tool_input.command, has every path
// its four kinds of file line name judged as a Claude edit's path is; a patch
// it cannot read, and any other tool, is refused. Under Codex every refusal
// is exit 2 with saasy's reason on stderr, never empty, the guard's own
// failures included, since Codex runs the tool on anything else; Claude's
// form, the JSON decision, is as it was. The agent folders are refused to
// both harnesses, and the size budget reads a patch's paths. A Claude
// Builder's settings denying edits under the agent folders is policy's test
// of this name.
func TestTheGuardReadsCodexsShapes(t *testing.T) {
	const ticket = "ex-1234abc"
	for _, c := range blockedRows {
		if d := GuardCodex(bash(c.cmd), ticket); !d.Deny || !strings.Contains(d.Reason, c.reason) {
			t.Errorf("under Codex, %q: %+v, want it refused saying %q", c.cmd, d, c.reason)
		}
	}
	for _, cmd := range allowedRows {
		if d := GuardCodex(bash(cmd), ticket); d.Deny {
			t.Errorf("under Codex, %q should be allowed, got %q", cmd, d.Reason)
		}
	}
	// The shells Codex runs every command in, which its rules leave out, are
	// refused by the guard; so is a shell call with no command.
	for _, cmd := range []string{"bash -c 'go test ./... > out.txt'", "zsh -c 'git status'", "sh -c ls", "/bin/zsh -lc ls"} {
		if d := GuardCodex(bash(cmd), ticket); !d.Deny || !strings.Contains(d.Reason, "wrapper") {
			t.Errorf("under Codex, %q: %+v", cmd, d)
		}
	}
	for _, cmd := range []string{"", "  \n"} {
		if d := GuardCodex(bash(cmd), ticket); !d.Deny || !strings.Contains(d.Reason, "no command") {
			t.Errorf("under Codex, the empty command %q: %+v", cmd, d)
		}
	}
	// Each of a patch's four kinds of file line, a path under each folder no
	// Builder writes, at the top or deeper, in any letter case.
	for _, p := range []string{".git/hooks/pre-commit", ".claude/settings.json", ".codex/config.toml", ".agents/skills/x/SKILL.md", "sub/.codex/hooks.json", "/repo/.git/config", "a/../.agents/x",
		".Codex/config.toml", ".AGENTS/skills/x", ".Claude/settings.json", "sub/.GIT/config"} {
		for _, lines := range [][]string{
			{"*** Add File: " + p, "+x"},
			{"*** Update File: " + p, "@@", "-a", "+b"},
			{"*** Delete File: " + p},
			{"*** Update File: internal/x.go", "*** Move to: " + p, "@@", "-a", "+b"},
			{"*** Add File: README.md", "+ok", "*** Delete File: " + p},
		} {
			if d := GuardCodex(applyPatch(patch(lines...)), ticket); !d.Deny || d.Reason == "" {
				t.Errorf("a patch naming %s on %q passed", p, lines[0])
			}
		}
	}
	fine := patch("*** Add File: internal/new.go", "+package x", "*** Update File: internal/x.go", "*** Move to: internal/y.go", "@@ func x()", "-a", "+b", "*** End of File", "*** Delete File: old.txt")
	if d := GuardCodex(applyPatch(fine), ticket); d.Deny {
		t.Errorf("a patch of the clone's own files: %q", d.Reason)
	}
	if d := GuardCodex(applyPatch("  \r\n"+strings.ReplaceAll(fine, "\n", "\r\n")), ticket); d.Deny {
		t.Errorf("a patch with carriage returns: %q", d.Reason)
	}
	// What it cannot read.
	for name, p := range map[string]string{
		"no beginning":              "*** Add File: a.go\n+x\n*** End Patch\n",
		"no end":                    "*** Begin Patch\n*** Add File: a.go\n+x\n",
		"a header with no path":     patch("*** Update File:   ", "+x"),
		"a header it does not know": patch("*** Add File: a.go", "+x", "*** Copy File: .codex/x"),
		"no file":                   patch("+x"),
		"empty":                     "",
	} {
		if d := GuardCodex(applyPatch(p), ticket); !d.Deny || !strings.Contains(d.Reason, "could not read this patch") {
			t.Errorf("a patch with %s: %+v", name, d)
		}
	}
	// The patch tool run from the shell, a cd before it or not: the shell
	// tool's workdir sets the folder its paths are read under, which the hook
	// is not given, so under Codex every one is refused, the clone's own files
	// too.
	for _, cmd := range []string{
		"apply_patch <<'EOF'\n" + patch("*** Add File: .codex/x", "+y") + "EOF",
		"apply_patch <<'EOF'\n" + fine + "EOF",
		"apply_patch",
		"cd .agents && apply_patch <<'EOF'\n" + patch("*** Add File: skills/x/SKILL.md", "+y") + "EOF",
		"pushd .codex; applypatch <<'EOF'\n" + patch("*** Add File: config.toml", "+y") + "EOF",
	} {
		if d := GuardCodex(bash(cmd), ticket); !d.Deny || !strings.Contains(d.Reason, "make the edit with the apply_patch tool itself") {
			t.Errorf("under Codex, a patch from the shell: %q, %+v", cmd, d)
		}
	}
	// A program the shell makes as the command runs, from a variable, a
	// substitution, or a pattern, is refused under both harnesses, since what
	// runs cannot be judged; a plain one, quoted or by its path, is judged.
	for name, guard := range map[string]func(Input, string) Decision{"Claude": Guard, "Codex": GuardCodex} {
		for _, cmd := range []string{"$g push", "${g} push", "$(echo git) reset --hard", "`echo git` push", "\"$g\" push", "\"$(echo git)\" push",
			"x=1 $g push", "ls; $g push", "$HOME/bin/git push", "/usr/bin/gi? push", "/usr/bin/g*t push", "/usr/bin/gi[t] push", "{git,push}", "$'\\x67it' push", "echo $($g push)",
			// Arithmetic's own words name no program, and a substitution
			// inside it is a command; one with a quote is read as commands.
			"echo $(( $($g push) ))", "echo $(( `$g push` ))", "echo $(( ${x:-$($g push)} ))", "echo $((2*\"3\"))"} {
			if d := guard(bash(cmd), ticket); !d.Deny || !strings.Contains(d.Reason, "name the program as a plain word") {
				t.Errorf("%s: %q: %+v", name, cmd, d)
			}
		}
		for _, cmd := range []string{"'$g' status", "\\$g status", "[ -f go.mod ]", "{ go vet ./...; }", "echo $g *.go \"$(go env GOPATH)\"",
			"echo $((2*3))", "echo $(($i+1)) $(( (n*2) << 1 ))", "echo \"$((2*3))\""} {
			if d := guard(bash(cmd), ticket); d.Deny {
				t.Errorf("%s: %q: %q", name, cmd, d.Reason)
			}
		}
		for _, cmd := range []string{"\"git\" push", "echo $(( $(git push) ))"} {
			if d := guard(bash(cmd), ticket); !d.Deny || !strings.Contains(d.Reason, "daemon pushes") {
				t.Errorf("%s: %q: %+v", name, cmd, d)
			}
		}
	}
	// Any other tool, or one of the two with no command, is refused.
	for _, in := range []Input{
		{ToolName: "Write", ToolInput: map[string]any{"file_path": "a.go"}},
		{ToolName: "Read", ToolInput: map[string]any{"file_path": "a.go"}},
		{ToolName: "mcp__saasy__ticket_get", ToolInput: map[string]any{"id": "sv-1"}},
		{ToolName: "", ToolInput: map[string]any{"command": "ls"}},
		{ToolName: ToolBash, ToolInput: map[string]any{"cmd": "git push"}},
		{ToolName: ToolApplyPatch, ToolInput: map[string]any{"command": 7}},
	} {
		if d := GuardCodex(in, ticket); !d.Deny || d.Reason == "" {
			t.Errorf("under Codex, %+v passed", in)
		}
	}
	// A name of the model's in a reason is data: what draws nothing, and a
	// backtick, written out (cli.WrittenOut).
	if d := GuardCodex(Input{ToolName: "x`\n" + string(rune(0x202e)) + string(rune(0x2028)) + "y"}, ticket); !strings.Contains(d.Reason, "`x\\u{0060}\\u{000a}\\u{202e}\\u{2028}y`") {
		t.Errorf("a tool's name in the reason: %q", d.Reason)
	}

	// The agent folders, for both harnesses, in any letter case.
	for _, p := range []string{".codex/config.toml", "sub/.agents/skills/x/SKILL.md", ".claude/settings.json", ".Codex/config.toml", ".AGENTS/skills/x", ".Claude/settings.json"} {
		if d := Guard(Input{ToolName: "Edit", ToolInput: map[string]any{"file_path": p}}, ""); !d.Deny || !strings.Contains(d.Reason, ".claude, .codex, .agents") {
			t.Errorf("Claude's edit of %s: %+v", p, d)
		}
	}

	// Every refusal under Codex is exit 2 with a reason, nothing on stdout;
	// its own failures too; an allow is exit 0 and silent.
	call := func(tool string, input map[string]any) string {
		raw, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": input})
		return string(raw)
	}
	for name, stdin := range map[string]string{
		"a push":           call(ToolBash, map[string]any{"command": "git push"}),
		"a chained $VAR":   call(ToolBash, map[string]any{"command": "ls $HOME && ls"}),
		"a patch":          call(ToolApplyPatch, map[string]any{"command": patch("*** Add File: .agents/x", "+y")}),
		"another tool":     call("Write", map[string]any{"file_path": "a.go"}),
		"an unread patch":  call(ToolApplyPatch, map[string]any{"command": "not a patch"}),
		"empty stdin":      "",
		"not JSON":         "git push",
		"a JSON array":     `["Bash"]`,
		"no input at all":  `{}`,
		"an empty command": call(ToolBash, map[string]any{"command": ""}),
		"another event": func() string {
			raw, _ := json.Marshal(map[string]any{"hook_event_name": "PostToolUse", "tool_name": ToolBash, "tool_input": map[string]any{"command": "ls"}})
			return string(raw)
		}(),
		"no event":       `{"tool_name":"Bash","tool_input":{"command":"ls"}}`,
		"past its bound": call(ToolBash, map[string]any{"command": "ls # " + strings.Repeat("x", maxInput)}),
	} {
		stdout, stderr, status := runHook(t, stdin, "guard", "--codex")
		if status != 2 || strings.TrimSpace(stderr) == "" || stdout != "" {
			t.Errorf("%s under Codex: status %d, stderr %q, stdout %q; want 2 and a reason", name, status, stderr, stdout)
		}
	}
	for stdin, why := range map[string]string{
		call(ToolBash, map[string]any{"command": "ls # " + strings.Repeat("x", maxInput)}):   "over the 16777216 bytes a hook reads",
		`{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}`: "was given the event `PostToolUse`",
	} {
		if _, stderr, _ := runHook(t, stdin, "guard", "--codex"); !strings.Contains(stderr, why) {
			t.Errorf("the refusal does not say %q: %q", why, stderr)
		}
	}
	for name, args := range map[string][]string{"a flag it cannot read": {"guard", "--codex", "--codexx"}, "an argument": {"guard", "--codex", "push"}} {
		if _, stderr, status := runHook(t, call(ToolBash, map[string]any{"command": "ls"}), args...); status != 2 || strings.TrimSpace(stderr) == "" {
			t.Errorf("%s: status %d, stderr %q", name, status, stderr)
		}
	}
	// The guard under Codex runs only the run's list, so an allowed command is
	// one its preset allows, named on its command line as a run's hooks.json
	// names it.
	if stdout, stderr, status := runHook(t, call(ToolBash, map[string]any{"command": "go test ./..."}), "guard", "--codex", "--preset", goPresetFile(t)); status != 0 || stdout != "" || stderr != "" {
		t.Errorf("an allowed command under Codex: status %d, %q, %q", status, stdout, stderr)
	}
	if stdout, stderr, status := runHook(t, call(ToolApplyPatch, map[string]any{"command": fine}), "guard", "--codex"); status != 0 || stdout != "" || stderr != "" {
		t.Errorf("an allowed patch under Codex: status %d, %q, %q", status, stdout, stderr)
	}
	// Claude's form is unchanged: the JSON decision on stdout, status 0.
	stdout, _, status := runHook(t, call(ToolBash, map[string]any{"command": "git push"}), "guard")
	var raw map[string]map[string]string
	if err := json.Unmarshal([]byte(stdout), &raw); err != nil || status != 0 {
		t.Fatalf("Claude's refusal: %q, status %d, %v", stdout, status, err)
	}
	if out := raw["hookSpecificOutput"]; out["hookEventName"] != "PreToolUse" || out["permissionDecision"] != "deny" || !strings.Contains(out["permissionDecisionReason"], "daemon pushes") || len(out) != 3 {
		t.Errorf("Claude's decision: %v", raw)
	}
	if stdout, _, status := runHook(t, call(ToolBash, map[string]any{"command": "ls"}), "guard"); stdout != "" || status != 0 {
		t.Errorf("Claude's allow: %q, %d", stdout, status)
	}

	// The size budget reads a patch's added, updated, and moved-to paths,
	// warning for each over its tier, and never a deleted one.
	repo := t.TempDir()
	long := bytes.Repeat([]byte("x\n"), 450)
	for _, rel := range []string{".saasy/blueprints/index.md", ".saasy/blueprints/decisions/added.md", ".saasy/blueprints/decisions/moved.md", ".saasy/blueprints/decisions/gone.md"} {
		path := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, long, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edit := patch("*** Update File: .saasy/blueprints/index.md", "@@", "-a", "+b", "*** Add File: .saasy/blueprints/decisions/added.md", "+x",
		"*** Update File: .saasy/blueprints/decisions/old.md", "*** Move to: .saasy/blueprints/decisions/moved.md", "@@", "-a", "+b", "*** Delete File: .saasy/blueprints/decisions/gone.md")
	raw2, _ := json.Marshal(map[string]any{"hook_event_name": "PostToolUse", "tool_name": ToolApplyPatch, "tool_input": map[string]any{"command": edit}, "cwd": repo})
	stdout, _, status = runHook(t, string(raw2), "size-budget")
	if status != 0 {
		t.Fatalf("the size budget on a patch: status %d", status)
	}
	for _, rel := range []string{"index.md is 450 lines", "added.md is 450 lines", "moved.md is 450 lines"} {
		if !strings.Contains(stdout, rel) {
			t.Errorf("the size budget does not warn %q:\n%s", rel, stdout)
		}
	}
	if strings.Contains(stdout, "gone.md") || !strings.Contains(stdout, `"additionalContext"`) {
		t.Errorf("the size budget's warning:\n%s", stdout)
	}
}

// The guard refuses what policy's one list names, from the list itself, under
// either harness: every entry no preset lifts, with the entry's own reason.
// An entry a preset may lift is the preset's to refuse, and the guard passes
// it. The rules file's golden text is policy's test of this name.
func TestTheCommandRulesComeFromOneList(t *testing.T) {
	for _, f := range policy.NeverRun {
		cmd := strings.Join(f.Words(), " ") + " x"
		if f.GitPlace() {
			cmd = strings.Join(f.Command, " ") + " . status"
		}
		for name, guard := range map[string]func(Input, string) Decision{"Claude": Guard, "Codex": GuardCodex} {
			d := guard(bash(cmd), "")
			switch {
			case f.Liftable && d.Deny:
				t.Errorf("%s: %q, which a preset may lift, is refused by the guard: %q", name, cmd, d.Reason)
			case !f.Liftable && f.GitPlace() && (!d.Deny || !strings.Contains(d.Reason, f.Command[1]+" before the subcommand")):
				t.Errorf("%s: %q: %+v", name, cmd, d)
			case !f.Liftable && !f.GitPlace() && (!d.Deny || d.Reason != f.Reason):
				t.Errorf("%s: %q: %+v, want the list's reason %q", name, cmd, d, f.Reason)
			}
		}
	}
	// And it refuses nothing by a list of its own beside it.
	inList := func(words ...string) bool {
		return slices.ContainsFunc(policy.NeverRun, func(f policy.Forbidden) bool { return !f.Liftable && slices.Equal(f.Words(), words) })
	}
	for prog := range programs {
		if !inList(prog) {
			t.Errorf("the guard refuses %s, which the list does not name", prog)
		}
	}
	for sub := range gitSubs {
		if !inList("git", sub) {
			t.Errorf("the guard refuses git %s, which the list does not name", sub)
		}
	}
	for sf := range gitFlags {
		if !inList("git", sf[0], sf[1]) {
			t.Errorf("the guard refuses git %s %s, which the list does not name", sf[0], sf[1])
		}
	}
	for opt := range gitPlace {
		if !inList("git", opt) {
			t.Errorf("the guard refuses git %s, which the list does not name", opt)
		}
	}
}

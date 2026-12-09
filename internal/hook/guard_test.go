package hook

import (
	"strings"
	"testing"
)

func bash(cmd string) Input {
	return Input{HookEventName: "PreToolUse", ToolName: "Bash", ToolInput: map[string]any{"command": cmd}}
}

// blockedRows are the commands the guard refuses, each with what its reason
// says, under Claude Code (TestGuardBlocksKnownShapesWithReasons) and under
// Codex (TestTheGuardReadsCodexsShapes), for the ticket ex-1234abc.
var blockedRows = []struct {
	cmd, reason string
}{
	{"git push", "daemon pushes"},
	{"git push origin main --force", "daemon pushes"},
	{"git -C . push", "daemon pushes"},
	{"/usr/bin/git push", "daemon pushes"},
	{"git -c core.hooksPath=/dev/null push", "daemon pushes"},
	{"git pull", "never pull"},
	{"git pull --rebase origin main", "never pull"},
	{"git -C . pull", "never pull"},
	{"git fetch", "nothing to fetch"},
	{"git fetch origin main", "nothing to fetch"},
	{"git status && git fetch --all", "nothing to fetch"},
	{"git merge main", "never merge"},
	{"git rebase main", "never rebase"},
	{"git reset --hard HEAD~1", "never reset"},
	{"git branch -D feature", "never delete"},
	{"git checkout -b other", "stay on the branch"},
	{"git switch -c other", "stay on the branch"},
	{"git tag v1", "Chief"},
	{"git remote set-url origin x", "fixed by the daemon"},
	{"git config user.name x", "pinned at launch"},
	{"git clean -fd", "by name"},
	{"gh pr merge 1", "daemon's"},
	{"gh pr create", "daemon's"},
	{"git status && gh pr list", "daemon's"},
	{"xargs rm", "wrapper"},
	{"env FOO=1 ls", "wrapper"},
	{"timeout 5 go test", "wrapper"},
	{"sh -c 'git push'", "wrapper"},
	{"python3 -c 'print(1)'", "wrapper"},
	{"FOO=1 bash -c ls", "wrapper"},
	{"mkdir -p \"$TMPDIR/x\" && ls \"$TMPDIR/x\"", "literal paths"},
	// What a part does is named before the chain rule: a push in a chain
	// with a $VAR is refused as a push, not as "a chain with a $VAR".
	{"git push 2>&1; echo \"exit: $?\"", "daemon pushes"},
	{"git commit -m 'no trailer'", TrailerKey},
	{"git commit", TrailerKey},
	{"git add . && git commit -m 'fix' -m 'Saasy-Ticket: sv-other01'", TrailerKey},
	// A line break outside quotes still separates commands.
	{"git status\ngit push", "daemon pushes"},
	{"git commit -m \"subject\n\nbody\" -m 'Saasy-Ticket: ex-1234abc'\ngit push", "daemon pushes"},
	{"git commit -m \"subject\n\nbody with no trailer\"", TrailerKey},
	// A here-document's lines are text; the command after it is a command.
	{"cat > notes.txt <<EOF\nsome text\nEOF\ngit push", "daemon pushes"},
	// A command inside a substitution, a group, or a quoted name is judged
	// like any other.
	{"echo \"$(git push)\"", "daemon pushes"},
	{"echo `git push`", "daemon pushes"},
	{"{ git push; }", "daemon pushes"},
	{"if git push; then ls; fi", "daemon pushes"},
	{"\"git\" push", "daemon pushes"},
	{"git push>out.txt", "daemon pushes"},
	{"FOO=\"a b\" git push", "daemon pushes"},
	// Each of these was read more loosely than the splitter this reader
	// replaced read it: a redirection written against a word or before the
	// command, a here-document whose closing word is not quoted, so that a
	// shell runs what is in it, a case pattern's bracket inside a
	// substitution, a quote escaped inside backticks, a carriage return before
	// a hash, a shift in arithmetic taken for a here-document, and the shell's
	// own process ID before a quote.
	{"git push&>/dev/null", "daemon pushes"},
	{"gh&>out pr list", "daemon's"},
	{">/dev/null git push", "daemon pushes"},
	{"git >/dev/null push", "daemon pushes"},
	{"git > /dev/null 2>&1 push", "daemon pushes"},
	{"cat <<EOF\n$(true; git push origin HEAD)\nEOF", "daemon pushes"},
	{"cat <<EOF\n`git push`\nEOF", "daemon pushes"},
	{"echo \"$(case x in x) true; git push origin HEAD;; esac)\"", "daemon pushes"},
	{"echo \"`echo \\\" \" ; git push ; \" \\\"`\"", "daemon pushes"},
	{"echo x\r#; git push", "daemon pushes"},
	{"((1<<2))\ngit push", "daemon pushes"},
	{"echo $((1<<2))\ngit push", "daemon pushes"},
	{"echo $$'\\'; git push #'", "daemon pushes"},
	{"if true; then case a in a) git push;; esac; fi", "daemon pushes"},
	// And three more: an ampersand after a sign that is no redirection, a
	// bracket inside a parameter, and a shift in the older form of arithmetic,
	// which is refused as unreadable with the line after it.
	{"echo \\>& git push", "daemon pushes"},
	{"echo \"$(echo ${a:-)} ; git push)\"", "daemon pushes"},
	{"echo $[1<<2]\ngit push", "could not read"},
	// git told where to work or with what config: refused by the vendor's
	// rules without a word, so the guard says why.
	{"git -C . status", "before the subcommand"},
	{"git -C /some/clone log --oneline -5", "before the subcommand"},
	{"git -c core.hooksPath=/dev/null status --short", "before the subcommand"},
	{"git --git-dir=.git status", "before the subcommand"},
	{"git --work-tree . diff", "before the subcommand"},
	// git's options before the subcommand from the one list, that take no
	// value and that do: each read with its value, if it has one, to find the
	// subcommand. A Claude Builder's permission rules allow `git log` as
	// written, never `git --no-pager log`, which was an allowed row of this
	// test before.
	{"git --no-pager log -3", "before the subcommand"},
	{"git --no-pager push", "daemon pushes"},
	{"git -p push", "daemon pushes"},
	{"git -P diff", "before the subcommand"},
	{"git --paginate status", "before the subcommand"},
	{"git --namespace x push", "daemon pushes"},
	{"git --config-env x=y status", "before the subcommand"},
	{"git --attr-source HEAD reset --hard", "never reset"},
	// zsh's =<program> names the program's full path.
	{"=git reset --hard", "never reset"},
	{"=git push", "daemon pushes"},
	{"=gh pr list", "daemon's"},
	// Every shell is a wrapper, the ones Codex runs commands in too.
	{"zsh -c 'go test ./... > out.txt'", "wrapper"},
	{"bash -c ls", "wrapper"},
	{"ksh -c ls", "wrapper"},
	{"dash -c ls", "wrapper"},
	{"csh -c ls", "wrapper"},
	{"tcsh -c ls", "wrapper"},
	{"=zsh -c ls", "wrapper"},
	// What the guard cannot follow it refuses, and says so.
	{"git commit -m \"never closed", "could not read"},
	{"echo 'never closed", "could not read"},
	{"echo $(ls", "could not read"},
}

func TestGuardBlocksKnownShapesWithReasons(t *testing.T) {
	const ticket = "ex-1234abc"
	for _, c := range blockedRows {
		d := Guard(bash(c.cmd), ticket)
		if !d.Deny {
			t.Errorf("%q should be denied", c.cmd)
			continue
		}
		if !strings.Contains(d.Reason, c.reason) {
			t.Errorf("%q: reason %q should mention %q", c.cmd, d.Reason, c.reason)
		}
	}
}

// allowedRows are the commands the guard lets through under either harness,
// for the ticket ex-1234abc.
var allowedRows = []string{
	"git status",
	"git diff --stat",
	"git log --oneline -5",
	"git branch --list",
	"git checkout -- README.md",
	"git add -A",
	"git commit -m 'feat: thing' -m 'Saasy-Ticket: ex-1234abc'",
	"git commit --amend --no-edit",
	"go test ./...",
	"make lint && make test",
	"ls -la /tmp/x",
	"echo $HOME",
	"rg -n 'TODO' internal",
	"GOFLAGS=-mod=mod go build ./...",
	// Forms an earlier guard refused: a quoted message that spans lines, with
	// the trailer in it or in a trailing -m.
	"git commit -m \"subject\n\nbody line one\nbody line two; with a semicolon\n\nSaasy-Ticket: ex-1234abc\"",
	"git commit -m \"subject\n\nbody line one\nbody && more\" -m \"Saasy-Ticket: ex-1234abc\"",
	"git commit -m 'subject\n\nit'\\''s a body | with a pipe' -m 'Saasy-Ticket: ex-1234abc'",
	"git add -A && git commit -m \"subject\n\nbody\" -m 'Saasy-Ticket: ex-1234abc'",
	// The vendor's own commit form: the message from a here-document, whose
	// quotes are its own.
	"git commit -m \"$(cat <<'EOF'\nsubject\n\na \"quoted\" word and a $VAR; and more\n\nSaasy-Ticket: ex-1234abc\nEOF\n)\"",
	"git commit -F - <<EOF\nsubject\n\nSaasy-Ticket: ex-1234abc\nEOF",
	// Text that only looks like a command.
	"cat > notes.txt <<'EOF'\ngit push is the daemon's\nEOF",
	"echo 'git push; gh pr create'",
	"rg -n \"git push\" internal # don't push",
	"go test ./... 2>&1",
	"go vet ./... &>vet.log",
	"echo $((1+2))",
	"echo $((1<<2))",
	"echo ${HOME}",
	"echo \"${x:-a b}\" ${y:-)}",
	"(( 1 << 2 ))",
	"case foo in a) echo one;; *) echo other;; esac",
	// A here-document whose closing word is quoted is text and nothing
	// else: a shell runs nothing in it.
	"cat <<'EOF'\n$(git push)\nEOF",
	"cat <<\\EOF\n`git push`\nEOF",
	"go test ./... >out.txt 2>&1",
	"go test ./... > out.txt",
	"ls \\\n  -la",
}

func TestGuardAllowsReadOnlyAndCorrectCommits(t *testing.T) {
	const ticket = "ex-1234abc"
	for _, cmd := range allowedRows {
		if d := Guard(bash(cmd), ticket); d.Deny {
			t.Errorf("%q should be allowed, got %q", cmd, d.Reason)
		}
	}
	if d := Guard(bash("git commit -m 'no trailer'"), ""); d.Deny {
		t.Errorf("without a ticket the trailer rule is off, got %q", d.Reason)
	}
}

// The vendor reads a hook's ordinary error exit as "no objection", so the
// guard turns its own failures into deny decisions.
func TestGuardRefusesWhatItCannotRead(t *testing.T) {
	for name, stdin := range map[string]string{
		"empty stdin":  "",
		"not JSON":     "git push",
		"a JSON array": `["Bash"]`,
	} {
		if d := guardDecision(strings.NewReader(stdin), "ex-1234abc"); !d.Deny || !strings.Contains(d.Reason, "could not read") {
			t.Errorf("%s: want a deny that says why, got %+v", name, d)
		}
	}
	ok := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"go test ./..."}}`
	if d := guardDecision(strings.NewReader(ok), "ex-1234abc"); d.Deny {
		t.Errorf("a readable, allowed call must pass, got %q", d.Reason)
	}
	push := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push"}}`
	if d := guardDecision(strings.NewReader(push), "ex-1234abc"); !d.Deny {
		t.Error("a readable git push must be denied")
	}
}

// gh is still refused in a session, with a reason that no longer calls it
// the daemon's: the daemon runs no gh, and opens a pull request through
// saasy's own client.
func TestTheGuardRefusesGhWithoutCallingItTheDaemons(t *testing.T) {
	const want = "pull requests are the daemon's: it opens them after the gate through saasy's own client, and a session has no GitHub access"
	for _, cmd := range []string{"gh pr create", "gh api repos/o/n", "/opt/homebrew/bin/gh auth status", "git status && gh pr list"} {
		if d := Guard(bash(cmd), "ex-1234abc"); !d.Deny || d.Reason != want {
			t.Errorf("%q: %+v, want it refused with %q", cmd, d, want)
		}
	}
}

func TestGuardBlocksWritesIntoGitAndClaude(t *testing.T) {
	for _, p := range []string{".git/hooks/pre-commit", "/repo/.git/config", ".claude/settings.json", "sub/.claude/hooks.json"} {
		in := Input{ToolName: "Write", ToolInput: map[string]any{"file_path": p}}
		if d := Guard(in, ""); !d.Deny {
			t.Errorf("write to %q should be denied", p)
		}
	}
	for _, p := range []string{"internal/x.go", "blueprints/index.md", "AGENTS.md"} {
		in := Input{ToolName: "Edit", ToolInput: map[string]any{"file_path": p}}
		if d := Guard(in, ""); d.Deny {
			t.Errorf("edit of %q should be allowed, got %q", p, d.Reason)
		}
	}
	if d := Guard(Input{ToolName: "Read", ToolInput: map[string]any{"file_path": ".git/config"}}, ""); d.Deny {
		t.Error("guard only judges Bash and file writes")
	}
}

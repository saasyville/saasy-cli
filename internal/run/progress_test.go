package run

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// u is the text of the given code points. The runes these tests are about
// do not show in a source file, so they are written by number.
func u(points ...rune) string { return string(points) }

// A line about a session's action is the session's words on the Chief's
// terminal: nothing the run holds is in it, nothing in it is obeyed by a
// terminal, and it is bounded.
func TestAnActionLineIsSafeToPrint(t *testing.T) {
	t.Parallel()
	secrets := testSecrets()
	const clone = "/root/projects/p/builders/api/run-1"
	const esc, bel, nul = "\x1b", "\x07", "\x00"
	var (
		zeroWidth  = u(0x200b)
		bidi       = u(0x202e)
		blanks     = u(0x2800, 0x3164, 0x115f, 0x1160, 0xffa0)
		marks      = u(0x301, 0x301, 0x20dd)
		c1         = u(0x9b)
		nextLine   = u(0x85)
		everything = esc + "[0m" + u(0x2028) + "é\t" + nextLine + c1 + u(0x200e) + bidi + u(0x2066, 0xfeff, 0xa0, 0x3000, 0x2800, 0x301, 0xe0001)
	)
	for _, c := range []struct {
		name string
		in   runner.Action
		want string
	}{
		{"a command", runner.Action{Tool: "Bash", What: "make test"}, "Bash: make test"},
		{"a tool alone", runner.Action{Tool: "mcp__saasy__note_list_unacked"}, "mcp__saasy__note_list_unacked"},
		{"a file of the clone", runner.Action{Tool: "Edit", What: clone + "/internal/run/cmd.go"}, "Edit: internal/run/cmd.go"},
		{"a file elsewhere", runner.Action{Tool: "Read", What: "/root/projects/p/studio/blueprints/index.md"}, "Read: /root/projects/p/studio/blueprints/index.md"},
		{"several lines", runner.Action{Tool: "Bash", What: "git commit -F - <<'EOF'\nadd a thing\r\n\n\tEOF"}, "Bash: git commit -F - <<'EOF' add a thing EOF"},
		{"what a terminal obeys", runner.Action{Tool: "Bash" + esc + "[2J", What: "echo " + esc + "]0;title" + bel + " " + esc + "[31mred" + bidi + " " + zeroWidth + "x" + nul}, "Bash [2J: echo ]0;title [31mred x"},
		{"a secret", runner.Action{Tool: "Bash", What: "curl -H 'Authorization: " + testGitHub + "' https://example.com"}, "Bash: curl -H 'Authorization: [the GitHub token removed]' https://example.com"},
		{"a secret over lines", runner.Action{Tool: "Bash", What: "echo " + testLogin[:20] + "\n" + testLogin[20:]}, "Bash: [removed: this text held the login token]"},
		{"a secret as the tool", runner.Action{Tool: testBridge, What: "x"}, "[the bridge token removed]: x"},
		// A secret broken up by what does not print is found as one broken
		// up by spaces is: the line is made first, then searched.
		{"a secret split by runes that do not print", runner.Action{Tool: "Bash", What: "echo " + testLogin[:20] + nul + testLogin[20:30] + zeroWidth + testLogin[30:40] + esc + testLogin[40:]}, "Bash: [removed: this text held the login token]"},
		{"a secret split between the name and the input", runner.Action{Tool: testGitHub[:10], What: testGitHub[10:]}, "[removed: this action held the GitHub token]"},
		// What prints as nothing, or sits on the letter before it, could pad
		// a line to the terminal's width or stack out of it; the C1 controls
		// are obeyed by some terminals.
		{"runes that take no room", runner.Action{Tool: "Bash", What: "a" + blanks + "b e" + marks + " " + c1 + "31m" + nextLine + "x"}, "Bash: a b e 31m x"},
		{"an input too long to search", runner.Action{Tool: "Bash", What: strings.Repeat("x", actionSearched+1)}, fmt.Sprintf("Bash: (an input of %d bytes, not shown)", actionSearched+1)},
		{"a name too long to search", runner.Action{Tool: strings.Repeat("T", toolSearched+1), What: "x"}, "(a tool with an over-long name): x"},
	} {
		if got := actionLine(c.in, clone, secrets); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	// A secret that the bound would cut is taken out whole first: no part of
	// it is shown.
	cut := actionLine(runner.Action{Tool: "Bash", What: strings.Repeat("a", actionShown-10) + " " + testLogin}, clone, secrets)
	if strings.Contains(cut, testLogin[:8]) || len([]rune(cut)) > toolShown+actionShown+10 {
		t.Errorf("a secret at the bound: %q", cut)
	}
	// Dropping the clone's path must not put a secret together.
	joined := actionLine(runner.Action{Tool: "Bash", What: testGitHub[:10] + clone + "/" + testGitHub[10:]}, clone, secrets)
	if strings.Contains(joined, testGitHub) {
		t.Errorf("a secret put together by dropping the clone's path: %q", joined)
	}
	// Whatever is sent, the line is one line of bounded length, of runes
	// that are safe on a terminal. Judged by the code points themselves, not
	// by the predicate the code uses: no control (C0, DEL, C1), no separator
	// or format rune, no mark, no blank letter.
	wild := actionLine(runner.Action{Tool: "T" + esc + "]0;x" + bel + u(0x9d), What: strings.Repeat(everything, 500)}, clone, secrets)
	for _, r := range wild {
		switch {
		case r < 0x20, r >= 0x7f && r <= 0x9f,
			r == 0xa0, r == 0xad, r >= 0x300 && r <= 0x36f,
			r >= 0x2000 && r <= 0x200f, r >= 0x2028 && r <= 0x202f, r >= 0x2060 && r <= 0x206f,
			r == 0x2800, r == 0x3000, r == 0x3164, r == 0xfeff, r >= 0xe0000 && r <= 0xe007f:
			t.Fatalf("a rune that is not safe on a terminal (%U) in %q", r, wild)
		}
	}
	if n := len([]rune(wild)); n > toolShown+actionShown+10 || strings.ContainsAny(wild, "\r\n") || !strings.Contains(wild, "é") {
		t.Errorf("the line is %d runes: %q", n, wild)
	}
}

// followed is a launcher that can be followed: it reports its actions while
// it is launched.
type followed struct {
	fakeLauncher
	actions []runner.Action
}

type fakeLauncher struct{}

func (fakeLauncher) Launch(context.Context, runner.RunSpec) (runner.RunResult, error) {
	return runner.RunResult{}, nil
}

func (f *followed) Follow(ctx context.Context, runDir, session string, emit func(runner.Action)) {
	for _, a := range f.actions {
		emit(a)
	}
	<-ctx.Done()
	emit(runner.Action{Tool: "Bash", What: "the last call of " + session})
}

// The run says each action of a session it can follow, the last ones
// included, with its secrets out; a quiet run and a launcher that cannot be
// followed say none.
func TestARunSaysWhatItsSessionDoes(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var lines []string
	say := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	launcher := &followed{actions: []runner.Action{
		{Tool: "Read", What: "/clone/AGENTS.md"},
		{Tool: "Bash", What: "echo " + testLogin},
	}}
	d := &Driver{Launcher: launcher, Say: say}
	stop := d.follow("/runs/r", "run-1", "/clone", testSecrets())
	stop()
	want := "  session: Read: AGENTS.md\n  session: Bash: echo [the login token removed]\n  session: Bash: the last call of run-1"
	if got := strings.Join(lines, "\n"); got != want {
		t.Errorf("said:\n%s\nwant:\n%s", got, want)
	}

	// A session that makes calls without end is said up to a bound, and then
	// once that the rest is not: what a run prints is not the session's to
	// set the length of.
	lines = nil
	launcher.actions = make([]runner.Action, maxActionsSaid+50)
	for i := range launcher.actions {
		launcher.actions[i] = runner.Action{Tool: "Bash", What: "true"}
	}
	d.follow("/runs/r", "run-1", "/clone", testSecrets())()
	if len(lines) != maxActionsSaid+1 || !strings.Contains(lines[maxActionsSaid], "the rest are not said here") || lines[maxActionsSaid-1] != "  session: Bash: true" {
		t.Errorf("a session of %d calls was said in %d lines, the last %q", len(launcher.actions)+1, len(lines), lines[len(lines)-1])
	}

	lines = nil
	(&Driver{Launcher: launcher, Say: say, Quiet: true}).follow("/runs/r", "run-1", "/clone", nil)()
	(&Driver{Launcher: fakeLauncher{}, Say: say}).follow("/runs/r", "run-1", "/clone", nil)()
	(&Driver{Launcher: launcher}).follow("/runs/r", "run-1", "/clone", nil)()
	if len(lines) != 0 {
		t.Errorf("a quiet run, a launcher that cannot be followed, and a run with nobody to tell say nothing: %v", lines)
	}
}

// The gate's steps as lines: a command as it starts, each check as it ends.
func TestARunSaysWhatTheGateDoes(t *testing.T) {
	t.Parallel()
	var lines []string
	d := &Driver{Say: func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }}
	says := d.gateSays()
	says(gate.Progress{Check: gate.CheckDiffSize, Result: gate.Result{Check: gate.CheckDiffSize, Passed: true}})
	says(gate.Progress{Check: gate.CheckTest, Started: true, Line: "make test\x1b[2J\nsecond"})
	says(gate.Progress{Check: gate.CheckTest, Result: gate.Result{Check: gate.CheckTest, Passed: true, Duration: 83400 * time.Millisecond}})
	says(gate.Progress{Check: gate.CheckLint, Result: gate.Result{Check: gate.CheckLint, Duration: 2 * time.Second}})
	says(gate.Progress{Check: gate.CheckAntiCheat, Result: gate.Result{Check: gate.CheckAntiCheat, Skipped: true}})
	want := []string{
		"  gate: diff-size passed",
		"  gate: test started: make test [2J second",
		"  gate: test passed (1m23s)",
		"  gate: lint FAILED (2s)",
		"  gate: anti-cheat skipped",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("said:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if (&Driver{Say: d.Say, Quiet: true}).gateSays() != nil || (&Driver{}).gateSays() != nil {
		t.Error("a quiet run gives the gate no watcher")
	}
}

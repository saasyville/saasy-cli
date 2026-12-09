package architect

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// saasy asks tmux, with the environment it is handed, whether it has the
// session by its exact name, and then whether that session's pane is dead, by
// #{pane_dead} on the session's own target, its name and a colon. A session
// tmux does not have is not there; one whose pane tmux says is 1 is dead, and
// 0 or no answer is a live pane.
func TestADeadTmuxPaneIsAskedFor(t *testing.T) {
	asked := filepath.Join(t.TempDir(), "asked")
	tmux := filepath.Join(t.TempDir(), "tmux")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + asked + "'\ncase \"$1\" in has-session) exit \"$HAS\";; display-message) printf '%s\\n' \"$DEAD\"; exit \"$SAYS\";; esac\n"
	if err := os.WriteFile(tmux, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		row         string
		env         []string
		there, dead bool
		calls       string
	}{
		{"a dead pane", []string{"HAS=0", "DEAD=1", "SAYS=0"}, true, true, "has-session -t =town-architect\ndisplay-message -p -t =town-architect: #{pane_dead}\n"},
		{"a live pane", []string{"HAS=0", "DEAD=0", "SAYS=0"}, true, false, "has-session -t =town-architect\ndisplay-message -p -t =town-architect: #{pane_dead}\n"},
		{"a pane tmux says nothing of", []string{"HAS=0", "DEAD=1", "SAYS=1"}, true, false, "has-session -t =town-architect\ndisplay-message -p -t =town-architect: #{pane_dead}\n"},
		{"no session", []string{"HAS=1"}, false, false, "has-session -t =town-architect\n"},
	} {
		if err := os.RemoveAll(asked); err != nil {
			t.Fatal(err)
		}
		there, dead := askTmux(t.Context(), tmux, "town-architect", c.env)
		calls, err := os.ReadFile(asked)
		if there != c.there || dead != c.dead || err != nil || string(calls) != c.calls {
			t.Errorf("%s: there %v, dead %v; tmux was asked %q (%v)", c.row, there, dead, calls, err)
		}
	}
}

// tmux's two answers are given 10 seconds together: a tmux that does not say
// within them whether it has the session counts as no session, and one that
// says it has and does not say within what is left whether the pane is dead
// counts as a session whose pane is live. The rows shorten the bound to 2
// seconds, and the stand-in takes 1.2 seconds over each answer: either alone
// within the bound, the two past it.
func TestTmuxsTwoAnswersAreGivenTenSecondsTogether(t *testing.T) {
	if tmuxTimeout != 10*time.Second {
		t.Errorf("tmux's answers are given %v; want 10s", tmuxTimeout)
	}
	was := tmuxTimeout
	t.Cleanup(func() { tmuxTimeout = was })
	tmuxTimeout = 2 * time.Second
	tmux := filepath.Join(t.TempDir(), "tmux")
	script := "#!/bin/sh\ncase \"$1\" in has-session) exec sleep \"$HAS\";; display-message) sleep \"$DEAD\"; echo 1;; esac\n"
	if err := os.WriteFile(tmux, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		row         string
		env         []string
		there, dead bool
	}{
		{"a tmux that does not say whether it has the session", []string{"HAS=20", "DEAD=0"}, false, false},
		{"each answer within the bound, the two past it", []string{"HAS=1.2", "DEAD=1.2"}, true, false},
		{"both answers at once", []string{"HAS=0", "DEAD=0"}, true, true},
	} {
		start := time.Now()
		there, dead := askTmux(t.Context(), tmux, "town-architect", c.env)
		if took := time.Since(start); there != c.there || dead != c.dead || took > 5*time.Second {
			t.Errorf("%s: there %v, dead %v, after %v; want there %v, dead %v", c.row, there, dead, took, c.there, c.dead)
		}
	}
}

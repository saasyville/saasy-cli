package run

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

func TestPauseIsAFlagFileWithItsReason(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	if got, err := ReadPause(p, "proj", "api"); got != nil || err != nil {
		t.Fatalf("a builder that was never paused: %v, %v", got, err)
	}
	at := time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC)
	if err := SetPause(p, "proj", Pause{Builder: "api", Reason: "working in  the repo\nby hand", By: "mayor", At: at}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPause(p, "proj", "api")
	if err != nil || got == nil {
		t.Fatalf("after pause: %v, %v", got, err)
	}
	if got.By != "mayor" || got.Reason != "working in the repo by hand" || !got.At.Equal(at) {
		t.Errorf("pause = %+v", got)
	}
	if s := got.String(); !strings.HasPrefix(s, "paused by mayor on ") || !strings.HasSuffix(s, ": working in the repo by hand") {
		t.Errorf("as a refusal names it: %q", s)
	}
	// Another builder of the project is not paused by it.
	if other, _ := ReadPause(p, "proj", "web"); other != nil {
		t.Errorf("web is paused: %+v", other)
	}

	// A second pause keeps the first and names it.
	err = SetPause(p, "proj", Pause{Builder: "api", Reason: "another reason", By: "someone", At: at})
	if err == nil || !strings.Contains(err.Error(), "already paused by mayor") || !strings.Contains(err.Error(), "saasy unpause api") {
		t.Errorf("a second pause: %v", err)
	}
	if got, _ := ReadPause(p, "proj", "api"); got == nil || got.By != "mayor" {
		t.Errorf("the first pause was replaced: %+v", got)
	}

	was, err := ClearPause(p, "proj", "api")
	if !was || err != nil {
		t.Errorf("unpause: %v, %v", was, err)
	}
	if got, _ := ReadPause(p, "proj", "api"); got != nil {
		t.Errorf("still paused after unpause: %+v", got)
	}
	if was, err := ClearPause(p, "proj", "api"); was || err != nil {
		t.Errorf("unpausing a builder that is not paused: %v, %v", was, err)
	}
}

// The file being there is the pause. One that cannot be read, or holds
// something else, still holds the builder.
func TestAnUnreadablePauseFlagStillPauses(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.Paused("proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"api": "not json", "web": "{}", "ops": ""} {
		if err := os.WriteFile(p.Pause("proj", name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := ReadPause(p, "proj", name)
		if err != nil || got == nil || !strings.Contains(got.Reason, "could not be read") {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	// A link in the flag's place is a flag too, and is not followed.
	if err := os.Symlink("/etc/hosts", p.Pause("proj", "linked")); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadPause(p, "proj", "linked"); err != nil || got == nil {
		t.Errorf("a link at the flag's path: %+v, %v", got, err)
	}
	if err := SetPause(p, "proj", Pause{Builder: "api", By: "mayor", Reason: strings.Repeat("x", 501)}); err == nil {
		t.Error("a reason of 501 characters was taken")
	}
}

func TestPausedHelpGivesBothCommandsToLiftAPause(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newPausedCmd(&cli.Output{}).Long), " ")
	testutil.SaysEach(t, "the help of paused", help, "saasy unpause --project <name>", "saasy unpause <builder>")
}

// The help of the project's pause and of its lift says who sets it, the
// daemon among them, and that only a person lifts it. It says what keeps a
// session from them, the floor and the take, and gives the check of
// SAASY_SESSION for what it is: a courtesy that names a terminal, not what
// holds.
func TestThePausesHelpSaysWhatHoldsASessionOff(t *testing.T) {
	t.Parallel()
	out := &cli.Output{}
	for name, long := range map[string]string{"pause": newPauseCmd(out).Long, "unpause": newUnpauseCmd(out).Long} {
		help := strings.Join(strings.Fields(long), " ")
		for _, want := range []string{
			"Only a person lifts", "from a terminal, ", "saasy's daemon set", "after a failed merge check",
			"who merged", "how the merge differs from what saasy was about to ask for", "record is missing",
			"The floor closes the machine's records to the Architect's session",
			"the daemon's take from the session's own clone refuses pause.json",
			"Started with " + config.EnvSession + " set, the command says so and names a terminal",
		} {
			if !strings.Contains(help, want) {
				t.Errorf("saasy %s's help lacks %q:\n%s", name, want, long)
			}
		}
		if strings.Contains(help, "refused from the Architect's session") {
			t.Errorf("saasy %s's help gives the session check as what holds:\n%s", name, long)
		}
	}
}

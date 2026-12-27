package run

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// afterHours runs one `saasy after-hours` command, which needs no project and
// no git, and returns what it printed.
func afterHours(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var stdout bytes.Buffer
	out := &cli.Output{Stdout: &stdout, Stderr: &stdout}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	root.AddCommand(newAfterHoursCmd(out))
	root.SetArgs(append([]string{"after-hours"}, args...))
	root.SetContext(t.Context())
	err := root.Execute()
	return stdout.String(), err
}

// The pause for after hours is one flag file for the machine, in the form of a
// Builder's: who, when, and why. A second pause is refused, naming the one in
// place, which stays; the lift removes the file, and says so where there was
// none. Neither needs a config that can be read.
func TestAfterHoursIsPausedByOneFlagOfTheMachine(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	if got, err := ReadAfterHoursPause(p); got != nil || err != nil {
		t.Fatalf("a machine that was never paused: %+v, %v", got, err)
	}
	before := time.Now().Add(-time.Minute)
	if text, err := afterHours(t, "pause", "--reason", "building  on\nthe machine"); err != nil || !strings.Contains(text, "saasy after-hours unpause") {
		t.Fatalf("pause: %q, %v", text, err)
	}
	raw, err := os.ReadFile(p.AfterHoursPause())
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil || len(keys) != 3 || keys["reason"] != "building on the machine" || keys["by"] == "" || keys["at"] == nil {
		t.Errorf("the flag file: %s, %v", raw, err)
	}
	first, err := ReadAfterHoursPause(p)
	if err != nil || first == nil || first.Reason != "building on the machine" || first.By == "" || first.At.Before(before) {
		t.Fatalf("the pause read: %+v, %v", first, err)
	}
	if _, err := afterHours(t, "pause", "--reason", "another"); err == nil {
		t.Error("a second pause was taken")
	} else {
		testutil.SaysEach(t, "a second pause", err.Error(), "already paused by "+first.By, "building on the machine", "saasy after-hours unpause")
	}
	if again, err := ReadAfterHoursPause(p); err != nil || again == nil || *again != *first {
		t.Errorf("the pause in place was changed: %+v, %v", again, err)
	}
	if text, err := afterHours(t, "unpause", "--json"); err != nil || !strings.Contains(text, `"was_paused": true`) {
		t.Errorf("unpause: %q, %v", text, err)
	}
	if got, err := ReadAfterHoursPause(p); got != nil || err != nil {
		t.Errorf("still paused after unpause: %+v, %v", got, err)
	}
	if text, err := afterHours(t, "unpause"); err != nil || !strings.Contains(text, "not paused") {
		t.Errorf("an unpause where none stands: %q, %v", text, err)
	}
	if text, err := afterHours(t, "pause", "--json"); err != nil || !strings.Contains(text, `"by"`) || strings.Contains(text, "builder") {
		t.Errorf("a pause with no reason, as JSON: %q, %v", text, err)
	}
}

// The file being there is the pause for after hours, whatever it holds; one
// that cannot be looked for is an error, which starts nothing either.
func TestAnUnreadableAfterHoursFlagIsAPause(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{"no JSON": "paused", "nobody named": "{}", "an empty file": ""} {
		p := config.Paths{Root: t.TempDir()}
		if err := os.WriteFile(p.AfterHoursPause(), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadAfterHoursPause(p); err != nil || got == nil || !strings.Contains(got.Reason, "could not be read") {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	file := config.Paths{Root: t.TempDir()}.AfterHoursPause()
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadAfterHoursPause(config.Paths{Root: file}); err == nil {
		t.Errorf("a flag that could not be looked for is read as %+v", got)
	}
}

// No session sets or lifts the pause for after hours, whichever it is, and
// nothing is written.
func TestAfterHoursIsNeitherPausedNorUnpausedFromASession(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	for _, session := range []string{config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, session)
		if _, err := afterHours(t, "pause"); err == nil {
			t.Errorf("%s=%s: paused", config.EnvSession, session)
		} else {
			testutil.SaysEach(t, "the pause's refusal", err.Error(), "saasy after-hours pause", config.EnvSession, "terminal")
		}
		if got, _ := ReadAfterHoursPause(p); got != nil {
			t.Errorf("%s=%s: a refused pause wrote %+v", config.EnvSession, session, got)
		}
		if err := SetAfterHoursPause(p, Pause{By: "a person", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if _, err := afterHours(t, "unpause"); err == nil {
			t.Errorf("%s=%s: unpaused", config.EnvSession, session)
		} else {
			testutil.SaysEach(t, "the unpause's refusal", err.Error(), "saasy after-hours unpause", config.EnvSession, "terminal")
		}
		if was, err := ClearAfterHoursPause(p); !was || err != nil {
			t.Errorf("%s=%s: a refused unpause lifted the pause: %v", config.EnvSession, session, err)
		}
	}
}

// The help of the pause for after hours and of its lift says which command
// holds back ordinary runs, and that a project paused so has none of this work
// started either.
func TestTheAfterHoursHelpTellsItsPauseFromTheProjects(t *testing.T) {
	t.Parallel()
	for _, command := range newAfterHoursCmd(&cli.Output{}).Commands() {
		if command.Hidden {
			continue
		}
		help := strings.Join(strings.Fields(command.Long), " ")
		testutil.SaysEach(t, "the help of after-hours "+command.Name(), help, "holds back no ordinary run", "saasy pause does that", "a project paused with it starts no after-hours work either")
	}
	if group := newAfterHoursCmd(&cli.Output{}); group.Runnable() {
		t.Error("saasy after-hours alone does more than print its help")
	}
}

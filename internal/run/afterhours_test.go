package run

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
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
	if got, err := ReadAfterHoursPause(p, time.Now()); got != nil || err != nil {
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
	first, err := ReadAfterHoursPause(p, time.Now())
	if err != nil || first == nil || first.Reason != "building on the machine" || first.By == "" || first.At.Before(before) {
		t.Fatalf("the pause read: %+v, %v", first, err)
	}
	if _, err := afterHours(t, "pause", "--reason", "another"); err == nil {
		t.Error("a second pause was taken")
	} else {
		testutil.SaysEach(t, "a second pause", err.Error(), "already paused by "+first.By, "building on the machine", "saasy after-hours unpause")
	}
	if again, err := ReadAfterHoursPause(p, time.Now()); err != nil || again == nil || *again != *first {
		t.Errorf("the pause in place was changed: %+v, %v", again, err)
	}
	if text, err := afterHours(t, "unpause", "--json"); err != nil || !strings.Contains(text, `"was_paused": true`) {
		t.Errorf("unpause: %q, %v", text, err)
	}
	if got, err := ReadAfterHoursPause(p, time.Now()); got != nil || err != nil {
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
		if got, err := ReadAfterHoursPause(p, time.Now()); err != nil || got == nil || !strings.Contains(got.Reason, "could not be read") {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	file := config.Paths{Root: t.TempDir()}.AfterHoursPause()
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadAfterHoursPause(config.Paths{Root: file}, time.Now()); err == nil {
		t.Errorf("a flag that could not be looked for is read as %+v", got)
	}
}

// With --tonight the pause ends with the night that is on, or else with the
// next one, by the config's hours, and the command says when. Up to that moment
// it is a pause as any other, and from then on none, though its flag is there.
func TestAPauseForTonightEndsWithTheNightAndIsNoneFromThenOn(t *testing.T) {
	for name, row := range map[string]struct {
		hours config.AfterHours
		now   string
		until string
	}{
		"by day":                {config.AfterHours{}, "2026-12-01 20:00", "2026-12-02 06:00"},
		"in the hours":          {config.AfterHours{}, "2026-12-02 03:00", "2026-12-02 06:00"},
		"hours over midnight":   {config.AfterHours{Start: "22:00", End: "04:00"}, "2026-12-01 23:00", "2026-12-02 04:00"},
		"before hours that are": {config.AfterHours{Start: "22:00", End: "04:00"}, "2026-12-01 12:00", "2026-12-02 04:00"},
	} {
		at := func(text string) time.Time {
			moment, err := time.ParseInLocation(minuteLayout, text, time.Local)
			if err != nil {
				t.Fatal(err)
			}
			return moment
		}
		p := startsAt(t, at(row.now), "p")
		cfg, err := config.Read(p)
		if err != nil {
			t.Fatal(err)
		}
		cfg.AfterHours = row.hours
		if err := config.Save(p, cfg); err != nil {
			t.Fatal(err)
		}
		text, err := afterHours(t, "pause", "--tonight", "--reason", "guests")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		testutil.SaysEach(t, name, text, "paused", row.until, "saasy after-hours unpause")
		until := at(row.until)
		if got, err := ReadAfterHoursPause(p, until.Add(-time.Second)); err != nil || got == nil || got.Reason != "guests" || !got.Until.Equal(until) {
			t.Errorf("%s: a second before its end the pause is %+v, %v", name, got, err)
		}
		if _, err := afterHours(t, "start"); err == nil {
			t.Errorf("%s: started beside the pause", name)
		} else {
			testutil.SaysEach(t, name+", a refused start", err.Error(), "guests", "until "+row.until, "saasy after-hours unpause")
		}
		if got, err := ReadAfterHoursPause(p, until); got != nil || err != nil {
			t.Errorf("%s: at its end the pause is %+v, %v", name, got, err)
		}
		if _, err := os.Lstat(p.AfterHoursPause()); err != nil {
			t.Errorf("%s: the flag of a pause that is over is gone: %v", name, err)
		}
		// Over, it is nothing that a person has to lift.
		afterHoursNow = func() time.Time { return until }
		if text, err := afterHours(t, "start", "--json"); err == nil || !strings.Contains(text, string(StartNoDaemon)) {
			t.Errorf("%s: a pause that is over keeps start from its projects: %q, %v", name, text, err)
		}
		if text, err := afterHours(t, "unpause"); err != nil || !strings.Contains(text, "not paused") {
			t.Errorf("%s: an unpause of a pause that is over: %q, %v", name, text, err)
		}
	}
}

// The commands take the hours by the machine's own zone, and print each time
// with its offset from UTC: the pause's end, a refusal's pause, and a paused
// project's. While the zone cannot be read the process's own stands in, which
// each command that goes by it warns of.
func TestTheAfterHoursCommandsGoByTheMachinesZoneAndSayTheirOffset(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	for name, row := range map[string]struct {
		zone  *time.Location
		fault error
		until string
	}{
		"the machine's":        {time.FixedZone("EAST", 9*60*60), nil, "2026-12-02 06:00 +09:00"},
		"one that is not read": {time.FixedZone("OWN", -3*60*60), errors.New("a broken zone"), "2026-12-02 06:00 -03:00"},
	} {
		p := startsAt(t, now, "p")
		machineZone = func() (*time.Location, error) { return row.zone, row.fault }
		text, err := afterHours(t, "pause", "--tonight")
		if err != nil {
			t.Fatal(err)
		}
		_, refused := afterHours(t, "start")
		if refused == nil {
			t.Fatalf("%s: started beside the pause", name)
		}
		at := "on " + now.In(row.zone).Format("2006-01-02 15:04 -07:00")
		testutil.SaysEach(t, name+", the pause", text, "until "+row.until)
		testutil.SaysEach(t, name+", the refused start", refused.Error(), at, "until "+row.until)
		if warned := strings.Count(text, "warning:"); warned != 0 && row.fault == nil || row.fault != nil && (warned != 1 || !strings.Contains(text, "a broken zone")) {
			t.Errorf("%s: the pause warned %d times: %s", name, warned, text)
		}
		if _, err := ClearAfterHoursPause(p); err != nil {
			t.Fatal(err)
		}
		daemonServes(t, p, "p")
		if err := errors.Join(os.MkdirAll(p.Records("p"), 0o755), os.WriteFile(filepath.Join(p.Records("p"), ticket.PauseFile), []byte("{"), 0o600)); err != nil {
			t.Fatal(err)
		}
		if text, _ := afterHours(t, "start"); !strings.Contains(text, row.until[len(row.until)-6:]+": ") || !strings.Contains(text, "paused by unknown@unknown on ") {
			t.Errorf("%s: a paused project is said as %q", name, text)
		}
		if said := (ProjectStarted{Outcome: StartAsked}).said(now.In(row.zone)); !strings.Contains(said, now.In(row.zone).Format("2006-01-02 15:04 -07:00")) {
			t.Errorf("%s: a project that was asked is said as %q", name, said)
		}
	}
}

// A pause with no end stays, whichever pause comes after it, and is named. One
// with an end, or that is over, gives way to the next. A flag that cannot be
// read is a pause with no end.
func TestOnlyAPauseWithAnEndGivesWayToAnother(t *testing.T) {
	now := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	for name, row := range map[string]struct {
		standing *Pause
		stays    bool
	}{
		"none":          {nil, false},
		"with no end":   {&Pause{By: "mayor", Reason: "building"}, true},
		"with an end":   {&Pause{By: "mayor", Reason: "building", Until: now.Add(time.Hour)}, false},
		"over":          {&Pause{By: "mayor", Reason: "building", Until: now.Add(-time.Hour)}, false},
		"with no words": {&Pause{}, true},
	} {
		for _, args := range [][]string{{"pause", "--reason", "another"}, {"pause", "--reason", "another", "--tonight"}} {
			p := startsAt(t, now)
			if row.standing != nil {
				if err := writeFlag(p.AfterHoursPause(), *row.standing); err != nil {
					t.Fatal(err)
				}
			}
			_, err := afterHours(t, args...)
			got, rerr := ReadAfterHoursPause(p, now)
			if rerr != nil || got == nil {
				t.Fatalf("%s, then %q: the pause is %+v, %v", name, args, got, rerr)
			}
			if tonight := len(args) > 3; !row.stays && (err != nil || got.Reason != "another" || got.Until.IsZero() == tonight) {
				t.Errorf("%s, then %q: %+v, %v; want the new pause", name, args, got, err)
			}
			if !row.stays {
				continue
			}
			if err == nil || got.Reason == "another" || !got.Until.IsZero() {
				t.Errorf("%s, then %q: %+v, %v; want the pause that stood", name, args, got, err)
				continue
			}
			testutil.SaysEach(t, name+", the refusal", err.Error(), "already paused by "+got.By, got.Reason, "saasy after-hours unpause")
		}
	}
}

// While one pause takes another's place, a look finds the one or the other,
// whole, and never none.
func TestAPauseThatTakesAnothersPlaceLeavesNoMomentWithNone(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	now := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	set := func(i int) error {
		return SetAfterHoursPause(p, Pause{By: "a-person", At: now, Until: now.Add(time.Duration(i+1) * time.Hour)})
	}
	if err := set(0); err != nil {
		t.Fatal(err)
	}
	over := make(chan error, 1)
	go func() {
		var err error
		for i := 0; i < 300 && err == nil; i++ {
			err = set(i)
		}
		over <- err
	}()
	for looks := 0; ; looks++ {
		if got, err := ReadAfterHoursPause(p, now); err != nil || got == nil || got.By != "a-person" {
			t.Fatalf("look %d finds %+v, %v", looks, got, err)
		}
		select {
		case err := <-over:
			if entries, rerr := os.ReadDir(p.Root); err != nil || rerr != nil || len(entries) != 1 {
				t.Errorf("the last pause set: %v; the folder then holds %v, %v", err, entries, rerr)
			}
			return
		default:
		}
	}
}

// The end of the night is by the config's hours, so a config that cannot be
// read keeps --tonight from being set, and says what can be set without it.
func TestAPauseForTonightNeedsAConfigThatReads(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	_, err := afterHours(t, "pause", "--tonight")
	if err == nil {
		t.Fatal("paused until an end that nobody knows")
	}
	testutil.SaysEach(t, "the refusal", err.Error(), "config", "saasy after-hours pause", "--tonight")
	if _, err := os.Lstat(p.AfterHoursPause()); !os.IsNotExist(err) {
		t.Errorf("a refused pause left a flag: %v", err)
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
		if got, _ := ReadAfterHoursPause(p, time.Now()); got != nil {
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
	group := strings.Join(strings.Fields(newAfterHoursCmd(&cli.Output{}).Long), " ")
	testutil.SaysEach(t, "the help of after-hours", group, "pause holds", "unpause lifts", "what the last night did", "what waits")
}

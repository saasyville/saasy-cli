package run

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// startsAt gives this process a config root with the projects named, and the
// after-hours commands a clock that stands at now, in now's own zone.
func startsAt(t *testing.T, now time.Time, projects ...string) config.Paths {
	t.Helper()
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := &config.Config{SchemaVersion: config.SchemaVersion, Projects: map[string]config.Project{}}
	for _, name := range projects {
		cfg.Projects[name] = config.Project{}
	}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	wasNow, wasZone := afterHoursNow, machineZone
	t.Cleanup(func() { afterHoursNow, machineZone = wasNow, wasZone })
	afterHoursNow = func() time.Time { return now }
	machineZone = func() (*time.Location, error) { return now.Location(), nil }
	return p
}

// daemonServes has a daemon of the project hold its lock until the test ends.
func daemonServes(t *testing.T, p config.Paths, project string) {
	t.Helper()
	release, err := servelock.Acquire(p, project)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
}

// requestOf is the project's request, or nil.
func requestOf(t *testing.T, p config.Paths, project string) *AfterHoursRequest {
	t.Helper()
	r, err := ReadAfterHoursRequest(p, project)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// startSaid is what `saasy after-hours start --json` printed.
func startSaid(t *testing.T, text string) (did AfterHoursStarted, outcomes map[string]StartOutcome) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &did); err != nil {
		t.Fatalf("start printed no JSON: %v\n%s", err, text)
	}
	outcomes = map[string]StartOutcome{}
	for _, s := range did.Projects {
		outcomes[s.Project] = s.Outcome
	}
	return did, outcomes
}

// A request is read back as it was written, the night's date by the zone it was
// written in, and one written after it takes its place. Its removal leaves none.
func TestARequestForAfterHoursWorkIsReadBackAsItWasWritten(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	if r := requestOf(t, p, "p"); r != nil {
		t.Fatalf("with no file the request is %+v", r)
	}
	zone := time.FixedZone("", -5*60*60)
	first := AfterHoursRequest{By: "a-person", At: time.Date(2026, 12, 1, 23, 0, 0, 7, time.UTC), Night: time.Date(2026, 12, 1, 22, 0, 0, 0, zone), Until: time.Date(2026, 12, 2, 4, 0, 0, 0, zone)}
	second := first
	second.At = first.At.Add(time.Nanosecond)
	for _, r := range []AfterHoursRequest{first, second} {
		if err := SetAfterHoursRequest(p, "p", r); err != nil {
			t.Fatal(err)
		}
		got := requestOf(t, p, "p")
		if got == nil || !got.Is(r) || got.Night.Format(time.DateOnly) != "2026-12-01" {
			t.Errorf("%+v is read back as %+v", r, got)
		}
	}
	if second.Is(first) {
		t.Error("a request made again is taken for the one before it")
	}
	if other := requestOf(t, p, "q"); other != nil {
		t.Errorf("another project has the request %+v", other)
	}
	for range 2 {
		if err := ClearAfterHoursRequest(p, "p"); err != nil || requestOf(t, p, "p") != nil {
			t.Errorf("after the removal the request is %+v, %v", requestOf(t, p, "p"), err)
		}
	}
}

// A file that does not hold a request whole is an error that names it, never
// half a request; one that would be is not written.
func TestAFileThatHoldsNoWholeRequestIsAnError(t *testing.T) {
	t.Parallel()
	whole := AfterHoursRequest{By: "a-person", At: time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC), Night: time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC), Until: time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)}
	raw, err := encodeKept(whole)
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: t.TempDir()}
	path := p.AfterHoursRequest("p")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"an empty file": "", "no JSON": "now", "no object": "[]", "half of it": string(raw[:len(raw)/2]),
		"a key it does not know": strings.Replace(string(raw), "{", `{ "days": 3,`, 1),
		"a key twice":            strings.Replace(string(raw), "{", `{ "by": "another",`, 1),
		"far too long":           string(raw) + strings.Repeat(" ", maxRequest),
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if r, err := ReadAfterHoursRequest(p, "p"); err == nil || r != nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s is read as %+v, %v", name, r, err)
		}
	}
	for name, change := range map[string]func(r *AfterHoursRequest){
		"nobody":               func(r *AfterHoursRequest) { r.By = "" },
		"no time":              func(r *AfterHoursRequest) { r.At = time.Time{} },
		"no night":             func(r *AfterHoursRequest) { r.Night = time.Time{} },
		"no end":               func(r *AfterHoursRequest) { r.Until = time.Time{} },
		"an end at its start":  func(r *AfterHoursRequest) { r.Until = r.Night },
		"an end before it all": func(r *AfterHoursRequest) { r.Until = r.Night.Add(-time.Hour) },
	} {
		half := whole
		change(&half)
		if err := SetAfterHoursRequest(p, "q", half); err == nil {
			t.Errorf("%s: a request nobody could read back is written", name)
		}
		if _, err := os.Lstat(p.AfterHoursRequest("q")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the refused request left a file: %v", name, err)
		}
	}
}

// While a pause of after hours stands nothing is asked: the refusal names the
// pause and says how to lift it, and no project is looked at.
func TestAfterHoursStartIsRefusedWhileAfterHoursIsPaused(t *testing.T) {
	now := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	p := startsAt(t, now, "p")
	daemonServes(t, p, "p")
	if err := SetAfterHoursPause(p, Pause{By: "mayor", At: now, Reason: "building here"}); err != nil {
		t.Fatal(err)
	}
	text, err := afterHours(t, "start")
	if err == nil || text != "" {
		t.Fatalf("beside a pause start printed %q, %v", text, err)
	}
	testutil.SaysEach(t, "the refusal", err.Error(), "paused by mayor", "building here", "saasy after-hours unpause")
	if r := requestOf(t, p, "p"); r != nil {
		t.Errorf("a refused start left %+v", r)
	}
}

// No session starts after-hours work, whichever it is.
func TestAfterHoursStartIsRefusedFromEverySession(t *testing.T) {
	p := startsAt(t, time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC), "p")
	daemonServes(t, p, "p")
	for _, session := range []string{config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, session)
		_, err := afterHours(t, "start")
		if err == nil {
			t.Fatalf("%s=%s: started", config.EnvSession, session)
		}
		testutil.SaysEach(t, "the refusal", err.Error(), "saasy after-hours start", config.EnvSession, "terminal")
		if r := requestOf(t, p, "p"); r != nil {
			t.Errorf("%s=%s: a refused start left %+v", config.EnvSession, session, r)
		}
	}
}

// Where no daemon was asked the command fails, after it said why for each
// project; with no project registered there is none to say it of.
func TestAfterHoursStartFailsWhereItAskedNoDaemon(t *testing.T) {
	now := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	p := startsAt(t, now, "one", "two")
	text, err := afterHours(t, "start", "--json")
	if err == nil {
		t.Error("with no daemon serving, start did not fail")
	}
	if _, outcomes := startSaid(t, text); len(outcomes) != 2 || outcomes["one"] != StartNoDaemon || outcomes["two"] != StartNoDaemon {
		t.Errorf("with no daemon serving the projects came to %v", outcomes)
	}
	for _, name := range []string{"one", "two"} {
		if _, err := os.Lstat(p.FailToPass(name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a project that was not asked has the check's folder: %v", err)
		}
	}
	startsAt(t, now)
	if text, err := afterHours(t, "start"); err == nil || text != "" {
		t.Errorf("with no project registered start printed %q, %v", text, err)
	}
}

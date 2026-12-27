//go:build integration

package run

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// withCharter gives the project a charter that lists the check for after hours,
// or one that lists nothing.
func withCharter(t *testing.T, p config.Paths, project string, lists bool) {
	t.Helper()
	toml := testutil.CharterHead("sv")
	if lists {
		toml += "\n[[after_hours]]\njob = \"fail-to-pass\"\n"
	}
	testutil.Charter(t, p.Charter(project), toml)
}

// Each registered project is asked by itself: one that lists the job and has a
// daemon gets the request and the wake, the request there before the wake. Each
// other is said with why it was not asked, gets no request, and holds back none.
// The request is of the night to come, or of the one that is on.
func TestAfterHoursStartAsksEachProjectItMayAndSaysWhyNotOfTheOthers(t *testing.T) {
	now := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	p := startsAt(t, now, "asleep", "broken", "ended", "jobless", "lists", "paused")
	for _, name := range []string{"broken", "ended", "jobless", "lists", "paused"} {
		daemonServes(t, p, name)
	}
	for _, name := range []string{"asleep", "ended", "lists", "paused"} {
		withCharter(t, p, name, true)
	}
	withCharter(t, p, "jobless", false)
	raw, err := ticket.Encode(&ticket.ProjectPause{SchemaVersion: ticket.SchemaVersion, By: "mayor", Machine: "host-a", At: now, Reason: "the vendor is down"})
	if err != nil {
		t.Fatal(err)
	}
	pause := ticket.Store{Dir: p.Records("paused")}.PausePath()
	if err := errors.Join(os.MkdirAll(filepath.Dir(pause), 0o755), os.WriteFile(pause, raw, 0o644)); err != nil {
		t.Fatal(err)
	}
	was := wakeDaemon
	t.Cleanup(func() { wakeDaemon = was })
	var woken []string
	wakeDaemon = func(p config.Paths, project string) bool {
		if requestOf(t, p, project) == nil {
			t.Errorf("the daemon of %s is woken before its request is there", project)
		}
		woken = append(woken, project)
		return project != "ended"
	}

	text, err := afterHours(t, "start", "--json")
	if err != nil {
		t.Fatalf("start: %v\n%s", err, text)
	}
	did, outcomes := startSaid(t, text)
	want := map[string]StartOutcome{"asleep": StartNoDaemon, "broken": StartFailed, "ended": StartNoDaemon, "jobless": StartNoJob, "lists": StartAsked, "paused": StartPaused}
	for name, outcome := range want {
		if outcomes[name] != outcome {
			t.Errorf("%s came to %q, want %q", name, outcomes[name], outcome)
		}
		if r := requestOf(t, p, name); (r != nil) != (outcome == StartAsked) {
			t.Errorf("%s, %q, has the request %+v", name, outcome, r)
		}
	}
	if len(outcomes) != len(want) || !slices.Equal(woken, []string{"ended", "lists"}) {
		t.Errorf("the projects are %v, and the daemons woken those of %v", outcomes, woken)
	}
	night, until := time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC), time.Date(2026, 12, 2, 6, 0, 0, 0, time.UTC)
	if r := requestOf(t, p, "lists"); r == nil || r.By != ticket.Actor() || !r.At.Equal(now) || !r.Night.Equal(night) || !r.Until.Equal(until) || !did.Night.Equal(night) || !did.Until.Equal(until) {
		t.Errorf("the request is %+v, said as of %s until %s", r, did.Night, did.Until)
	}

	// In words, one line a project; and asked again inside the hours, the night
	// is the one that is on.
	afterHoursNow = func() time.Time { return night.Add(3*time.Hour + 45*time.Minute) }
	text, err = afterHours(t, "start")
	if err != nil {
		t.Fatalf("start again: %v\n%s", err, text)
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != len(want) {
		t.Fatalf("start says %d lines for %d projects:\n%s", len(lines), len(want), text)
	}
	for i, facts := range [][]string{
		{"asleep", "no daemon"}, {"broken", "charter"}, {"ended", "no daemon"}, {"jobless", "no job"}, {"lists", "asked", "2026-12-02 06:00"}, {"paused", "mayor", "the vendor is down"},
	} {
		testutil.SaysEach(t, "the line of a project", lines[i], facts...)
	}
	if r := requestOf(t, p, "lists"); r == nil || !r.Night.Equal(night) || !r.Until.Equal(until) || !r.At.After(now) {
		t.Errorf("asked again in the hours, the request is %+v", r)
	}
}

package daemon

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The help of serve and of serve status names what starts the work early and
// what holds it for one night, and serve status owns to the one thing it changes.
func TestTheHelpOfServeSaysHowAPersonStartsOrHoldsAfterHoursWork(t *testing.T) {
	t.Parallel()
	serve := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	testutil.SaysEach(t, "serve's help", serve, "saasy after-hours start", "--tonight", "time zone read again each tick")
	status := strings.Join(strings.Fields(newStatusCmd(&cli.Output{}).Long), " ")
	testutil.SaysEach(t, "serve status's help", status, "saasy after-hours start", "until when where the pause has an end", "fetches the lease's ref into this machine's clone of the records")
	if strings.Contains(status, "change nothing") {
		t.Errorf("serve status's help says that it changes nothing:\n%s", status)
	}
}

// serve status says who paused after hours on this machine, when, why, and until
// when, while the pause stands and whoever holds the lease, and gives the same under
// a key of its own; with no pause it says nothing of one, and a flag it cannot
// look for is a warning.
func TestServeStatusSaysWhoPausedAfterHours(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	now := newClock().Now()
	says := func(p config.Paths) (text string, pause map[string]any) {
		t.Helper()
		st := serveStatus(LeaseStatus{}, p, "p", "host-a", now)
		var out bytes.Buffer
		printAfterHoursPause(&out, cli.Palette{}, st.AfterHoursPause)
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		var all map[string]any
		if err := json.Unmarshal(raw, &all); err != nil {
			t.Fatal(err)
		}
		pause, _ = all["after_hours_pause"].(map[string]any)
		return out.String(), pause
	}
	if text, pause := says(p); text != "" || pause != nil {
		t.Errorf("with no pause: %q, %v", text, pause)
	}
	if err := run.SetAfterHoursPause(p, run.Pause{By: "a-person" + string(rune(0x1b)), Reason: "building here", At: now}); err != nil {
		t.Fatal(err)
	}
	text, pause := says(p)
	testutil.SaysEach(t, "the pause's line", text, "paused", "by a-person", now.Format(time.RFC3339), "building here", "saasy after-hours unpause")
	if strings.Count(text, "\n") != 1 || strings.ContainsRune(text, 0x1b) {
		t.Errorf("the pause is not one line of plain text: %q", text)
	}
	if at, _ := pause["at"].(string); pause["until"] != nil || pause["reason"] != "building here" || !strings.HasPrefix(pause["by"].(string), "a-person") || at != now.Format(time.RFC3339) || pause["unread"] != nil {
		t.Errorf("the pause as JSON: %v", pause)
	}
	if _, err := run.ClearAfterHoursPause(p); err != nil {
		t.Fatal(err)
	}
	if text, pause := says(p); text != "" || pause != nil {
		t.Errorf("once lifted: %q, %v", text, pause)
	}
	// One with an end is said with it, and not at all once it is over.
	until := now.Add(time.Minute)
	if err := run.SetAfterHoursPause(p, run.Pause{By: "a-person", Reason: "guests", At: now, Until: until}); err != nil {
		t.Fatal(err)
	}
	text, pause = says(p)
	testutil.SaysEach(t, "the line of a pause with an end", text, "by a-person", "until "+until.Format(time.RFC3339), "guests")
	if pause["until"] != until.Format(time.RFC3339) {
		t.Errorf("a pause with an end as JSON: %v", pause)
	}
	was := now
	now = until
	if text, pause := says(p); text != "" || pause != nil {
		t.Errorf("once it is over: %q, %v", text, pause)
	}
	now = was
	closed := config.Paths{Root: p.AfterHoursPause()}
	if err := run.SetAfterHoursPause(p, run.Pause{By: "a-person", At: now}); err != nil {
		t.Fatal(err)
	}
	text, pause = says(closed)
	testutil.SaysEach(t, "a flag that cannot be looked for", text, "warning: ", "could not be looked at", closed.AfterHoursPause())
	if pause["unread"] == nil || pause["by"] != nil {
		t.Errorf("a flag that cannot be looked for, as JSON: %v", pause)
	}
}

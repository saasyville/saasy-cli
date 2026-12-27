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

// serve status says who paused after hours on this machine, when, and why,
// while the pause stands and whoever holds the lease, and gives the same under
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
	if at, _ := pause["at"].(string); pause["reason"] != "building here" || !strings.HasPrefix(pause["by"].(string), "a-person") || at != now.Format(time.RFC3339) || pause["unread"] != nil {
		t.Errorf("the pause as JSON: %v", pause)
	}
	if _, err := run.ClearAfterHoursPause(p); err != nil {
		t.Fatal(err)
	}
	if text, pause := says(p); text != "" || pause != nil {
		t.Errorf("once lifted: %q, %v", text, pause)
	}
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

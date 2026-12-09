//go:build integration

package run

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// `records export` prints CSV with a header, and with --json JSON lines in
// its place, one JSON object a run and nothing else. Not parallel: it sets
// the config root.
func TestRecordsExportWritesJSONLinesUnderJSON(t *testing.T) {
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	if _, err := s.driver.Run(t.Context(), tk.ID); err != nil {
		t.Fatalf("Run: %v", err)
	}
	t.Setenv(config.EnvHome, s.p.Root)
	t.Setenv(config.EnvSession, "")
	csv, _, err := saasyBoth(t, "records", "export", "--project", "proj")
	if err != nil || !strings.HasPrefix(csv, "run,ticket,pr,") || strings.Count(csv, "\n") != 2 {
		t.Fatalf("records export: %v\n%s", err, csv)
	}
	asJSON, _, err := saasyBoth(t, "records", "export", "--project", "proj", "--json")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(asJSON, "\n"), "\n")
	for _, line := range lines {
		var row struct {
			Row map[string]any `json:"row"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil || row.Row["ticket"] != tk.ID {
			t.Errorf("a line under --json: %q, %v", line, err)
		}
	}
	if len(lines) != 1 {
		t.Errorf("records export --json: %d lines, want the run's one:\n%s", len(lines), asJSON)
	}
}

// `run --unattended` prints the run's ID on a line of its own before its
// result, under --json as without it, the result then the JSON alone; a run
// by hand prints no such line. The run itself stands in, saying its ID as a
// run says it once its ticket is claimed. Not parallel: it sets the config
// root and the start of the command's run.
func TestAnUnattendedRunPrintsItsIDBeforeItsResultUnderJSON(t *testing.T) {
	p := home(t)
	withRecords(t, p)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	tool := config.PinnedTool{Version: "1.0.0", Path: "/pinned/tool", SHA256: strings.Repeat("a", 64)}
	cfg.Pin = &config.Pin{Claude: tool, Runtime: tool, Node: tool}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"
	was := startRun
	startRun = func(d *Driver, _ context.Context, ref string, _ bool, _ string) (Result, error) {
		if d.Announce != nil {
			d.Announce(runID)
		}
		return Result{RunID: runID, Ticket: ref, Status: ticket.StatusInReview}, nil
	}
	t.Cleanup(func() { startRun = was })
	for _, c := range []struct {
		name string
		args []string
		line bool
	}{
		{"unattended, under --json", []string{"run", "ex-1234abc", "--unattended", "--json"}, true},
		{"by hand, under --json", []string{"run", "ex-1234abc", "--json"}, false},
	} {
		stdout, _, err := saasyBoth(t, c.args...)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		result, said := strings.CutPrefix(stdout, "run "+runID+"\n")
		var res Result
		if jerr := json.Unmarshal([]byte(result), &res); said != c.line || jerr != nil || res.RunID != runID {
			t.Errorf("%s: printed %q", c.name, stdout)
		}
	}
}

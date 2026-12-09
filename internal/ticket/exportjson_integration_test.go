//go:build integration

package ticket

import (
	"encoding/json"
	"strings"
	"testing"
)

// `ticket export` writes its JSON lines whatever --json says: the same lines
// under --json as without it, one JSON object a line and no result of
// saasy's own.
func TestTicketExportWritesItsJSONLinesUnderJSON(t *testing.T) {
	charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	for _, title := range []string{"the first", "the second"} {
		if _, _, err := command(t, false, "ticket", "create", "--to", "api", "--title", title, "--level", "2"); err != nil {
			t.Fatalf("ticket create: %v", err)
		}
	}
	plain, _, err := command(t, false, "ticket", "export")
	if err != nil {
		t.Fatal(err)
	}
	asJSON, _, err := command(t, true, "ticket", "export")
	if err != nil || asJSON != plain {
		t.Fatalf("ticket export under --json: %v\n%s\nwithout it:\n%s", err, asJSON, plain)
	}
	lines := strings.Split(strings.TrimSuffix(asJSON, "\n"), "\n")
	for _, line := range lines {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Errorf("a line that is no JSON object: %q, %v", line, err)
		}
	}
	if len(lines) < 2 {
		t.Errorf("the export holds %d lines, want one a ticket at least:\n%s", len(lines), asJSON)
	}
}

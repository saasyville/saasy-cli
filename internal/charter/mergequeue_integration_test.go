//go:build integration

package charter

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// `charter status` and its JSON name the approver of the commit's
// [merge_queue], and neither holds a word of one where the charter names
// nobody. The charter read at the commit holds the same.
func TestStatusNamesTheApproverOfTheCommit(t *testing.T) {
	m, _ := seeded(t, base+api+approverTable("octocat"))
	shown := func() (string, map[string]any) {
		t.Helper()
		st := m.c.Status(t.Context())
		if len(st.Problems) != 0 {
			t.Fatalf("the charter's problems: %q", st.Problems)
		}
		var text strings.Builder
		printStatus(&text, cli.Palette{}, st)
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		var held map[string]any
		if err := json.Unmarshal(raw, &held); err != nil {
			t.Fatal(err)
		}
		return text.String(), held
	}
	if text, held := shown(); !strings.Contains(text, "\n  approver octocat ") || held["approver"] != "octocat" {
		t.Errorf("status of a charter naming octocat: %v\n%s", held["approver"], text)
	}
	if ch, err := m.c.Open(t.Context()); err != nil || ch.MergeQueue.Approver != "octocat" {
		t.Errorf("the charter read at its commit: %+v, %v", ch, err)
	}

	m.write(File, base+api)
	if _, err := m.c.Sync(t.Context(), SyncOptions{Message: "name nobody"}); err != nil {
		t.Fatal(err)
	}
	text, held := shown()
	if _, there := held["approver"]; there || strings.Contains(text, "approver") {
		t.Errorf("status of a charter naming nobody: %v\n%s", held["approver"], text)
	}
}

//go:build integration

package charter

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// `charter status` and its JSON name the approver of the commit's
// [merge_queue], and neither holds a word of one where the charter names
// nobody. The charter read at the commit holds the same.
func TestStatusNamesTheApproverOfTheCommit(t *testing.T) {
	m, _ := seeded(t, base+api+approverTable("octocat"))
	// merges is the status's entry for the one repository.
	merges := func(held map[string]any, lacks ...any) {
		t.Helper()
		want := []any{map[string]any{"repo": "example.invalid/town/api", "merges": false, "missing": lacks, "host_rule": "asked-at-each-merge"}}
		if !reflect.DeepEqual(held["merges"], want) {
			t.Errorf("where saasy merges: %v, want %v", held["merges"], want)
		}
	}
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
	// says fails the test unless one line of text on merges holds facts.
	says := func(text string, facts ...string) {
		t.Helper()
		for _, line := range strings.Split(text, "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "merges "); ok && !slices.ContainsFunc(facts, func(f string) bool { return !strings.Contains(rest, f) }) {
				return
			}
		}
		t.Errorf("no line on merges holds %q:\n%s", facts, text)
	}
	text, held := shown()
	if !strings.Contains(text, "\n  approver octocat ") || held["approver"] != "octocat" {
		t.Errorf("status of a charter naming octocat: %v\n%s", held["approver"], text)
	}
	merges(held, "host-not-served")
	says(text, "example.invalid/town/api", "a person merges by hand", "only on a host that it serves")
	if ch, err := m.c.Open(t.Context()); err != nil || ch.MergeQueue.Approver != "octocat" {
		t.Errorf("the charter read at its commit: %+v, %v", ch, err)
	}

	m.write(File, base+api)
	if _, err := m.c.Sync(t.Context(), SyncOptions{Message: "name nobody"}); err != nil {
		t.Fatal(err)
	}
	text, held = shown()
	if _, there := held["approver"]; there || strings.Contains(text, "approver") {
		t.Errorf("status of a charter naming nobody: %v\n%s", held["approver"], text)
	}
	merges(held, "no-approver", "host-not-served")
	says(text, "example.invalid/town/api", "saasy merges nothing", "no [merge_queue]")
}

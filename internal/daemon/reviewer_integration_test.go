//go:build integration

package daemon

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `saasy serve status` names each registered project whose charter, at the
// commit its clone here is on, sets [reviewer] unseen_requests = true, and no
// other: one that leaves it out or false, and one with no clone here, which
// names nothing. It says nothing else of a charter: a roster that warns at
// every load says nothing here.
func TestServeStatusNamesEachProjectThatOptsIntoUnseenRequests(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	cfg := config.Default()
	const reviewer = "[reviewer]\nlogin = \"saasy-reviewer[bot]\"\nuser_id = 4242\n"
	for name, more := range map[string]string{"west": "unseen_requests = false\n", "north": "", "south": "unseen_requests = true\n"} {
		cfg.Projects[name] = config.Project{}
		if name != "south" {
			testutil.Charter(t, p.Charter(name), testutil.CharterHead(name[:2])+reviewer+more)
		}
	}
	// East's Builder runs on a model too new for saasy's list, on the
	// project's own line of the roster, which every load warns of.
	cfg.Projects["east"] = config.Project{}
	own := "builder;code;claudecode;claude-opus-6;high"
	text, _ := testutil.Completed(testutil.CharterHead("ea") + reviewer + "unseen_requests = true\n" + strings.Replace(testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go"), `"claude-fable-5-1"`, `"claude-opus-6"`, 1))
	roster := testutil.RosterEntry("architect;design;claudecode;"+testutil.ArchitectModel+";"+testutil.ArchitectEffort) + strings.Replace(testutil.RosterEntry(own), `by = "saasy"`, `by = "project"`, 1)
	testutil.CharterWith(t, p.Charter("east"), text, map[string]string{"roster.toml": roster})
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(logger) })
	want := []string{"project east: the charter's [reviewer] sets unseen_requests = true, an opt-in: the daemon posts the Architect's request for changes as saasy's reviewer App saasy-reviewer[bot] with no person's look at it, on a private repository, in rounds 1 and 2"}
	if got := unseenRequests(t.Context(), p, cfg); !slices.Equal(got, want) || logged.Len() != 0 {
		t.Errorf("serve status names %q, want %q; and logs:\n%s", got, want, logged.String())
	}
}

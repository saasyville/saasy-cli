//go:build integration

package charter

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// Where the charter sets [reviewer] unseen_requests = true, `charter sync`
// says so at the commit it ends on, `charter status` at the commit the clone
// is on, and `charter apply` before its question, of the charter as the draft
// would leave it; with the key left out or false, none of them does. The
// warning's words are TestTheUnseenRequestsWarningNamesTheProjectTheKeyAndWhatItAllows.
func TestTheUnseenRequestsOptInIsWarnedOfByStatusSyncAndApply(t *testing.T) {
	m, _ := seeded(t, base+api+reviewerTable(""))
	warning := Reviewer{Login: "saasy-reviewer[bot]", UserID: 4242, UnseenRequests: true}.Warning("town")
	if st := m.c.Status(t.Context()); st.UnseenRequests != "" || len(st.Problems) != 0 {
		t.Fatalf("status with the opt-in left out: %q, %q", st.UnseenRequests, st.Problems)
	}

	m.write(File, base+api+reviewerTable("unseen_requests = true\n"))
	res, err := m.c.Sync(t.Context(), SyncOptions{Message: "turn the opt-in on"})
	if err != nil || !res.Committed || res.UnseenRequests != warning {
		t.Fatalf("sync turning it on: %q, %v", res.UnseenRequests, err)
	}
	st := m.c.Status(t.Context())
	var shown strings.Builder
	printStatus(&shown, cli.Palette{}, st)
	if st.UnseenRequests != warning || !strings.Contains(shown.String(), "  warning: "+warning+"\n") {
		t.Errorf("status with the opt-in on:\n%s", shown.String())
	}

	m.draft(ArchitectInstructions, "# Town\n\nDrafted by the Architect.\n")
	if res, err, shown := m.apply("no\n", true); err != nil || res.UnseenRequests != warning || !strings.Contains(shown, "  warning: "+warning+"\nCommit this as you") {
		t.Errorf("apply with the opt-in kept: %v\n%s", err, shown)
	}
	m.draft(File, base+api+reviewerTable("unseen_requests = false\n"))
	if res, err, shown := m.apply("no\n", true); err != nil || res.UnseenRequests != "" || strings.Contains(shown, "unseen_requests = true, an opt-in") {
		t.Errorf("apply turning it off: %v\n%s", err, shown)
	}

	m.write(File, base+api+reviewerTable("unseen_requests = false\n"))
	if res, err := m.c.Sync(t.Context(), SyncOptions{Message: "turn the opt-in off"}); err != nil || res.UnseenRequests != "" {
		t.Errorf("sync turning it off: %q, %v", res.UnseenRequests, err)
	}
	if st := m.c.Status(t.Context()); st.UnseenRequests != "" {
		t.Errorf("status with the opt-in off: %q", st.UnseenRequests)
	}
}

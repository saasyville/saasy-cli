package bridge

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// `saasy bridge <call>` prints the call's answer as its own JSON whatever
// --json says: the same under --json as without it. --list taking --json is
// TestTheBridgeIsACommand's.
func TestTheBridgesAnswerIsItsOwnJSONUnderJSON(t *testing.T) {
	runDir := t.TempDir()
	folders, err := Prepare(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy.BridgeTokenPath(runDir), []byte(testToken+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Setenv(policy.BridgeDirEnv, folders.Dir)
	was := AnswerTimeout
	AnswerTimeout = 5 * time.Second
	t.Cleanup(func() { AnswerTimeout = was })
	answered := func(args ...string) string {
		t.Helper()
		calls := answerNext(t, folders, testToken, func(c Call) Answer {
			return Answer{ID: c.ID, Result: json.RawMessage(`{"id":"ex-3f9a1c2","title":"t"}`)}
		})
		stdout, stderr, status := runBridge(t, `{"id": "ex-3f9a1c2"}`, args...)
		<-calls
		if status != 0 || stderr != "" {
			t.Fatalf("%q: status %d, %q", args, status, stderr)
		}
		return stdout
	}
	want := "{\n  \"id\": \"ex-3f9a1c2\",\n  \"title\": \"t\"\n}\n"
	if plain, asJSON := answered(ToolTicketGet), answered(ToolTicketGet, "--json"); plain != want || asJSON != want {
		t.Errorf("the answer: %q, under --json %q; want %q", plain, asJSON, want)
	}
}

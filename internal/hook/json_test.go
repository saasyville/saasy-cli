package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// The guard and the size hook write the harness's JSON whatever --json says:
// the guard's refusal and the size hook's warning are the same decision under
// --json as without it, a row each, and nothing else on standard output.
func TestTheHooksWriteTheHarnessesJSONUnderJSON(t *testing.T) {
	repo := t.TempDir()
	big := filepath.Join(repo, ".saasy", "blueprints", "index.md")
	if err := os.MkdirAll(filepath.Dir(big), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(big, bytes.Repeat([]byte("x\n"), 150), 0o644); err != nil {
		t.Fatal(err)
	}
	hook := func(t *testing.T, stdin string, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		out := &cli.Output{Stdout: &stdout, Stderr: &stderr}
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
		RegisterCommands(root, out)
		root.SetArgs(append([]string{"hook"}, args...))
		root.SetIn(strings.NewReader(stdin))
		if err := root.Execute(); err != nil {
			t.Fatalf("hook %q: %v", args, err)
		}
		return stdout.String()
	}
	for _, c := range []struct {
		name, command, stdin, key string
	}{
		{"the guard's refusal", "guard", `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push"}}`, "permissionDecision"},
		{"the size hook's warning", "size-budget", `{"hook_event_name":"PostToolUse","tool_name":"Write","tool_input":{"file_path":"` + big + `"},"cwd":"` + repo + `"}`, "additionalContext"},
	} {
		plain, asJSON := hook(t, c.stdin, c.command), hook(t, c.stdin, c.command, "--json")
		var decided struct {
			Output map[string]any `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(asJSON), &decided); err != nil || decided.Output[c.key] == nil || asJSON != plain {
			t.Errorf("%s under --json: %q, %v; without it %q", c.name, asJSON, err, plain)
		}
	}
}

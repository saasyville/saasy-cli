//go:build integration

package templates

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// TestASessionAnswersFromTheScaffoldAndProtocolAlone drops a real headless
// session into a scaffolded repo with no conversation and asks it three
// questions from the files and the Builder's instructions alone: what a new
// session reads must be enough to start work. The instructions are passed at
// launch, as a run passes them: the repo does not hold them. It spends real
// tokens, so it runs only with SAASY_WALK_TEST=1 and a `claude` binary on the
// PATH.
func TestASessionAnswersFromTheScaffoldAndProtocolAlone(t *testing.T) {
	if os.Getenv("SAASY_WALK_TEST") != "1" {
		t.Skip("set SAASY_WALK_TEST=1 to run the walk test (spends tokens)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude not on PATH")
	}
	dir := t.TempDir()
	data := sample()
	data.Builder.Name = "api"
	data.Repo = "api"
	if _, err := Scaffold(dir, data, false); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	ticketText := "# Ticket tw-1a2b3c4: Add a /health endpoint\n\n## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| repo | .saasy/gate.toml | whole | what the gate runs |\n\n## Acceptance\n- GET /health returns 200\n"
	if err := os.WriteFile(filepath.Join(dir, "TICKET.md"), []byte(ticketText), 0o644); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	instructions, err := BuilderInstructions(Set{}, data)
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	instructionsPath := filepath.Join(t.TempDir(), "instructions.md")
	if err := os.WriteFile(instructionsPath, []byte(instructions), 0o600); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	prompt := "You have just been started in this repository with a ticket in TICKET.md. From the files alone, answer in three lines, nothing else: 1) your role in one phrase, 2) the ticket id you are working, 3) the exact command you would run first."
	cmd := exec.CommandContext(ctx, "claude", "-p", prompt, "--permission-mode", "dontAsk", "--output-format", "json", "--max-turns", "6", "--append-system-prompt-file", instructionsPath)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(testutil.Shown("claude: %v\n%s", err, out))
	}
	var res struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(testutil.Shown("not JSON: %v\n%s", err, out))
	}
	answer := strings.ToLower(res.Result)
	t.Logf("walk test answer:\n%s", testutil.ByForm(res.Result))
	if !strings.Contains(answer, "builder") {
		t.Errorf("role: expected 'builder' in %q", testutil.ByForm(res.Result))
	}
	if !strings.Contains(answer, "tw-1a2b3c4") {
		t.Errorf("ticket: expected the id in %q", testutil.ByForm(res.Result))
	}
	if !strings.Contains(answer, "make test") && !strings.Contains(answer, "blueprints") && !strings.Contains(answer, "cat ") {
		t.Errorf("next command: expected a test or read command in %q", testutil.ByForm(res.Result))
	}
}

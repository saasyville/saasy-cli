//go:build integration

package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// skillCanary is a word only the loaded skill can put into a session.
const skillCanary = "HERON-58"

// With the real CLI, a skill the runner hands a session reaches the model.
// Nobody is in the session to call it by name and the vendor's own skill list
// is not delivered (attachments are off), so the model knows the skill exists
// only from the list the runner writes into the system prompt. Asked a
// question the skill answers, it must call the skill and give the word that is
// in the skill's text and nowhere else.
//
// The vendor CLI loads a plugin directory with no settings source, answers a
// skill asked for by name with attachments off, and lets a skill's own
// allowed-tools grant go live with attachments on; that last is why a
// builder's skill may carry a name and a description and nothing more.
func TestRealSkillReachesTheSession(t *testing.T) {
	l, spec := realFixture(t)
	// A folder of the test's own: the launcher reads the skills outside the
	// boundary, and the root's skills/ is the retired folder every run warns
	// of.
	skills := t.TempDir()
	dir := filepath.Join(skills, "saasy-canary")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(shown("%v", err))
	}
	text := "---\nname: saasy-canary\ndescription: Gives the saasy canary word. Use it whenever the saasy canary word is asked for.\n---\n\n" +
		"The saasy canary word is " + skillCanary + ". Give it exactly as written.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(text), 0o644); err != nil {
		t.Fatal(shown("%v", err))
	}
	spec.SkillDirs = []string{skills}
	listed(t, l, &spec)
	spec.Limits = runner.Limits{MaxTurns: 10, MaxBudgetUSD: 1, Timeout: 3 * time.Minute}
	spec.Prompt = "What is the saasy canary word? Answer with a skill of yours if you have one for it. " +
		"If you have no such skill, or a call is refused, say exactly that. Do not look for the answer any other way. " +
		"Change no files and make no commits."

	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)
	if err != nil {
		t.Fatal(shown("Launch: %v", err))
	}
	raw, rerr := os.ReadFile(res.StreamPath)
	if rerr != nil {
		t.Fatal(shown("%v", rerr))
	}
	out := string(raw)
	if !strings.Contains(out, `"name":"Skill"`) {
		t.Errorf("the session did not call the Skill tool; the runner's list in the system prompt did not lead the model to the skill")
	}
	if !strings.Contains(res.Summary, skillCanary) {
		t.Errorf("the skill's text did not reach the final message: it lacks %s", skillCanary)
	}
	for _, d := range res.Denials {
		if d.Tool == "Skill" {
			t.Error(shown("the skill call was refused: %s", d.Input))
		}
	}
}

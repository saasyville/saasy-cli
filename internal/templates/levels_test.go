package templates

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// risk-levels.md and the saasy-risk-levels skill are what the binary
// carries, lists, prints, and writes for a run, the review levels' old
// names gone; the template holds the risk levels' table, its three columns
// and five rows, and the five finding severities each with its meaning; and
// the Builder's instructions ask for ticket_level beside the summary and for
// the diff's estimate and needed limit at a cannot-complete. The old name's override
// is charter's test of this name, the tool bridge's, and the record and the
// body run's.
func TestThePullRequestIsRatedByTheRiskLevels(t *testing.T) {
	names, err := Names()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{RiskLevelsFile, "skills/shared/saasy-risk-levels/SKILL.md"} {
		if !slices.Contains(names, name) {
			t.Errorf("%s is not in the tree: %v", name, names)
		}
	}
	for _, gone := range []string{OldLevelsFile, "skills/shared/saasy-review-levels/SKILL.md"} {
		if slices.Contains(names, gone) {
			t.Errorf("%s, the old name, is still in the tree", gone)
		}
	}
	if Overridable(OldLevelsFile) || !Overridable(RiskLevelsFile) {
		t.Errorf("the overridable levels: old %v, new %v", Overridable(OldLevelsFile), Overridable(RiskLevelsFile))
	}
	shown, err := Show(Set{}, RiskLevelsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| What the change does | Boundary | Core | Elsewhere |",
		"| Behaviour | 5 | 4 | 3 |", "| New pattern | 5 | 4 | 3 |", "| Tests alone | 3 | 2 | 1 |", "| Words | 3 | 2 | 1 |", "| Other text | 2 | 1 | 1 |",
		"**Boundary:** code that contains an agent's run or keeps a secret.", "**Core:** code whose mistakes corrupt state or a judgement.", "**Elsewhere:** everything else.",
		"A pull request's level is its highest file's", "A ticket's level is the Architect's estimate of the same", "Size never lowers a level.", "Rate raw, then adjust, and show both",
		"| high | work lost, a secret leaked, a hold bypassed, and the like, on a path that can happen |",
		"| medium-high | a real defect in the boundary, on a narrow path |",
		"| medium | a real defect on a narrow path, outside the boundary |",
		"| medium-low | a real defect whose only path is a person's own act or a hand-edited record |",
		"| low | no wrong behaviour |",
		"## The Inspector's checklist", "## The Chief's checklist",
	} {
		if !strings.Contains(shown.Text, want) {
			t.Errorf("risk-levels.md lacks %q", want)
		}
	}
	if strings.Contains(shown.Text, "Blast radius") || strings.Contains(shown.Text, "1 to 3") {
		t.Errorf("risk-levels.md keeps the review levels' table:\n%s", shown.Text)
	}

	dir := filepath.Join(t.TempDir(), "skills")
	if err := WriteSkills(dir, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "shared", "saasy-risk-levels", "SKILL.md"))
	if err != nil || !strings.HasPrefix(string(raw), "---\nname: saasy-risk-levels\n") || !strings.Contains(string(raw), "`saasy templates show risk-levels.md --project <project>`") || !strings.Contains(string(raw), "`ticket_level`") {
		t.Errorf("the skill written for a run: %v\n%s", err, raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "shared", "saasy-review-levels")); err == nil {
		t.Error("the old skill is written for a run")
	}

	// The Inspector's first check takes a criterion no test can show, by what
	// the summary points to, which is what the instructions ask for there.
	testutil.SaysEach(t, "the Inspector's line on the acceptance criteria", lineWith(section(shown.Text, "The Inspector's checklist"), "Every acceptance criterion"),
		"a test that fails without the change", "where no test can show it", "what the summary points to")
	text := instructionsFor(t, HarnessClaudeCode, "code")
	testutil.SaysEach(t, "the step on the summary", lineWith(section(text, "Each session"), "`ticket_level`"),
		"the risk level of each changed file", "by the risk levels in your prompt", "your pull request's level", "the highest of your files'", "with `ticket_level`")
	testutil.SaysEach(t, "the line on the diff's limit", lineWith(section(text, "Tickets"), "`diff_estimate`"),
		"Estimate a large ticket's diff", "before your first edit", "declare `cannot-complete`", "with both numbers", "`diff_estimate`", "`diff_limit_needed`")
	if strings.Contains(text, "review level") {
		t.Error("the instructions still name the review levels")
	}
}

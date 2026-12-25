package hook

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
)

func TestSizeBudgetTiers(t *testing.T) {
	b, err := LoadBudgets(templates.Set{})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		rel   string
		tier  string
		limit int
	}{
		{"blueprints/index.md", "always-loaded", 100},
		{"tracks/plan.toml", "board", 400},
		{"blueprints/specs/example.md", "living-specs", 400},
		{"tracks/first/steps.md", "working", 200},
		{"blueprints/architecture.md", "reference", 400},
		{"blueprints/decisions/example.md", "reference", 400},
		{"blueprints/domain/glossary.md", "reference", 400},
		{"skills/builder/testing/SKILL.md", "skills", 500},
	}
	for _, c := range cases {
		tier := b.TierFor(c.rel)
		if tier == nil || tier.Name != c.tier || tier.Lines != c.limit {
			t.Errorf("%s: got %+v, want %s/%d", c.rel, tier, c.tier, c.limit)
		}
	}
	// The root's instruction files are the repo owners', and have no budget of
	// saasy's, and neither have the Architect's instructions, which left the
	// studio for the charter. The old layout's folders match no tier, a
	// repository's own knowledge/ among them.
	for _, rel := range []string{"internal/config/config.go", "AGENTS.md", "CLAUDE.md", "docs/AGENTS.md", "workspace/CLAUDE.md",
		"blueprints/knowledge/architecture.md", "blueprints/knowledge/decisions/example.md", "blueprints/plans/v1.md"} {
		if b.TierFor(rel) != nil {
			t.Errorf("%s has no budget", rel)
		}
	}
	over := bytes.Repeat([]byte("line\n"), 101)
	w := SizeCheck(b, "blueprints/index.md", over)
	if !strings.Contains(w, "101 lines") || !strings.Contains(w, "always-loaded") {
		t.Errorf("warning should name lines and tier, got %q", w)
	}
	if SizeCheck(b, "blueprints/index.md", bytes.Repeat([]byte("line\n"), 100)) != "" {
		t.Error("exactly at budget is fine")
	}
	// A living spec is held to 400 lines, in a studio and in a code
	// repository's .saasy folder, and a track's file still to 200.
	if w := SizeCheck(b, "blueprints/specs/runner.md", bytes.Repeat([]byte("line\n"), 400)); w != "" {
		t.Errorf("a living spec of 400 lines is within its tier: %q", w)
	}
	if w := SizeCheck(b, "blueprints/specs/runner.md", bytes.Repeat([]byte("line\n"), 401)); !strings.Contains(w, "is 401 lines, over its living-specs budget of 400") {
		t.Errorf("a living spec of 401 lines: %q", w)
	}
	if w := SizeCheck(b, "tracks/first/steps.md", bytes.Repeat([]byte("line\n"), 201)); !strings.Contains(w, "is 201 lines, over its working budget of 200") {
		t.Errorf("a track's file of 201 lines: %q", w)
	}
	repo := t.TempDir()
	spec := filepath.Join(repo, ".saasy", "blueprints", "specs", "runner.md")
	if err := os.MkdirAll(filepath.Dir(spec), 0o755); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int]string{400: "", 401: ".saasy/blueprints/specs/runner.md is 401 lines, over its living-specs budget of 400"} {
		if err := os.WriteFile(spec, bytes.Repeat([]byte("line\n"), n), 0o644); err != nil {
			t.Fatal(err)
		}
		if w, err := SizeCheckFile(b, repo, spec); err != nil || !strings.HasPrefix(w, want) || (want == "") != (w == "") {
			t.Errorf("a code repository's spec of %d lines: %q, %v", n, w, err)
		}
	}
}

func TestTheSizeHookSuggestsAFolderForARepoHandoffPast200Lines(t *testing.T) {
	b, err := LoadBudgets(templates.Set{})
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	file := filepath.Join(repo, ".saasy", "handoff.md")
	if err := os.Mkdir(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{200, 201} {
		if err := os.WriteFile(file, bytes.Repeat([]byte("line\n"), n), 0o644); err != nil {
			t.Fatal(err)
		}
		w, err := SizeCheckFile(b, repo, file)
		if err != nil {
			t.Fatal(err)
		}
		if n == 200 {
			if w != "" {
				t.Errorf("at the limit: %q", w)
			}
			continue
		}
		for _, fact := range []string{".saasy/handoff.md", "201 lines", "working budget of 200", "split it into a folder", "handoff/", "index.md", "its parts"} {
			if !strings.Contains(w, fact) {
				t.Errorf("warning lacks %q: %q", fact, w)
			}
		}
	}
}

// The hook counts lines alone: a file within its tier's lines is not warned
// of however many characters it holds, and a warning names the mend for its
// kind of file, a living spec's here.
func TestTheSizeHookJudgesLinesAloneAndNamesTheSplit(t *testing.T) {
	b, err := LoadBudgets(templates.Set{})
	if err != nil {
		t.Fatal(err)
	}
	if w := SizeCheck(b, "blueprints/index.md", []byte(strings.Repeat("x", 50000)+"\n")); w != "" {
		t.Errorf("one line of 50,000 characters is within the always-loaded tier's lines: %q", w)
	}
	w := SizeCheck(b, "blueprints/specs/runner.md", bytes.Repeat([]byte("line\n"), 401))
	if !strings.HasSuffix(w, "is 401 lines, over its living-specs budget of 400: split its area into two areas, each a living spec of its own name and code: a statement the last synced commit holds keeps its ID as it moves, and one new since then is numbered in the code of the spec it lands in; where the last synced commit holds the spec, list its old code in blueprints/specs/retired.toml, and where it does not, write the spec as two areas, each numbering its own") {
		t.Errorf("the warning: %q", w)
	}
}

// A warning names the mend for the file's kind (config.SizeMend, whose test
// holds each one's words): a studio's kinds for a path from the studio's
// root, as preflight passes one, and a code repository's for a file of its
// .saasy folder, where a spec splits by part and the architecture and the
// contracts move a part into the specs.
func TestTheSizeHookNamesTheMendForEachKindOfFile(t *testing.T) {
	b, err := LoadBudgets(templates.Set{})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"blueprints/index.md", "tracks/plan.toml", "blueprints/specs/runner.md", "blueprints/specs/S-" + "002-thing.md",
		"tracks/first/steps.md", "blueprints/decisions/2026-01-02-a.md", "blueprints/gotchas.md", "blueprints/gotchas/git.md",
		"criteria/tiers.md", "blueprints/domain/glossary.md", "skills/builder/testing/SKILL.md", "skills/builder/testing/examples.md",
	} {
		w := SizeCheck(b, rel, bytes.Repeat([]byte("line\n"), 501))
		if want := ": " + config.SizeMend(rel, false); !strings.HasPrefix(w, rel+" is 501 lines") || !strings.HasSuffix(w, want) {
			t.Errorf("%s: %q, want it to end %q", rel, w, want)
		}
	}
	repo := t.TempDir()
	for rel, says := range map[string]string{
		"blueprints/index.md":                  "keeping it a page of pointers",
		"blueprints/decisions/2026-01-02-a.md": "write it as two decisions",
		"blueprints/gotchas.md":                "gotchas/, holding its index.md and its parts",
		"blueprints/gotchas/git.md":            "git/, holding its index.md and its parts",
		"blueprints/specs/runner.md":           "split it into two specs by part",
		"blueprints/architecture.md":           "move a part into a spec of its own in the specs folder beside it",
		"blueprints/contracts.md":              "move each part's contracts into that part's spec",
	} {
		file := filepath.Join(repo, ".saasy", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, bytes.Repeat([]byte("line\n"), 401), 0o644); err != nil {
			t.Fatal(err)
		}
		w, err := SizeCheckFile(b, repo, file)
		if want := ": " + config.SizeMend(rel, true); err != nil || !strings.HasPrefix(w, ".saasy/"+rel+" is 401 lines") || !strings.HasSuffix(w, want) || !strings.Contains(w, says) {
			t.Errorf("%s: %q, %v, want it to end %q", rel, w, err, want)
		}
	}
}

// In a code repo only saasy's own folder is budgeted. A top-level blueprints/
// there is the repo's code, whatever its files are called. The hook reads the
// run's copy of the budgets when its command names one, saasy's own when it
// names none; a relative path and a file that is no budgets table are
// refused.
func TestTheSizeHookReadsTheRunsBudgets(t *testing.T) {
	own := filepath.Join(t.TempDir(), "budgets.toml")
	if err := os.WriteFile(own, []byte("[[tier]]\nname = \"tiny\"\nlines = 2\npaths = [\"**/*.md\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := budgetsFor(own)
	if err != nil || len(b.Tiers) != 1 || b.Tiers[0].Name != "tiny" {
		t.Errorf("the run's budgets: %+v, %v", b, err)
	}
	if got := SizeCheck(b, "blueprints/index.md", []byte("a\nb\nc\n")); !strings.Contains(got, "tiny budget of 2") {
		t.Errorf("the run's tier should apply: %q", got)
	}
	carried, err := budgetsFor("")
	if err != nil || len(carried.Tiers) == 0 || carried.Tiers[0].Name == "tiny" {
		t.Errorf("with none named, saasy's own: %+v, %v", carried, err)
	}
	if _, err := budgetsFor("budgets.toml"); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("a relative path: %v", err)
	}
	if _, err := budgetsFor(filepath.Join(t.TempDir(), "missing.toml")); err == nil {
		t.Error("a missing file must be an error, not no budget")
	}
	if err := os.WriteFile(own, []byte("[[tier]]\nname = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := budgetsFor(own); err == nil || !strings.Contains(err.Error(), "tier 1 needs") {
		t.Errorf("a table that is not a budgets table: %v", err)
	}
}

func TestSizeCheckFileBudgetsOnlySaasysFolder(t *testing.T) {
	b, _ := LoadBudgets(templates.Set{})
	repo := t.TempDir()
	lines := bytes.Repeat([]byte("x\n"), 150)
	for _, rel := range []string{".saasy/blueprints/index.md", "blueprints/index.md", "AGENTS.md", ".saasy/blueprints/knowledge/architecture.md"} {
		path := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		text := lines
		if strings.Contains(rel, "/knowledge/") {
			// Past every tier's lines but the skills', which no path here
			// reaches: only matching no tier leaves it unwarned.
			text = bytes.Repeat([]byte("x\n"), 450)
		}
		if err := os.WriteFile(path, text, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	big := filepath.Join(repo, ".saasy", "blueprints", "index.md")
	w, err := SizeCheckFile(b, repo, big)
	if err != nil || !strings.Contains(w, ".saasy/blueprints/index.md is 150 lines") {
		t.Errorf("absolute path inside repo: %q, %v", w, err)
	}
	w, _ = SizeCheckFile(b, repo, ".saasy/blueprints/index.md")
	if !strings.Contains(w, "150 lines") {
		t.Errorf("relative path: %q", w)
	}
	for _, rel := range []string{"blueprints/index.md", "AGENTS.md"} {
		if w, _ := SizeCheckFile(b, repo, rel); w != "" {
			t.Errorf("%s is the repo owners' and not budgeted, got %q", rel, w)
		}
	}
	// In the old layout's knowledge/ folder, which no tier matches, past the
	// 400 lines the old reference tier held it to.
	if w, _ := SizeCheckFile(b, repo, ".saasy/blueprints/knowledge/architecture.md"); w != "" {
		t.Errorf("a path no tier matches is not budgeted, got %q", w)
	}
	w, _ = SizeCheckFile(b, repo, filepath.Join(t.TempDir(), "elsewhere.md"))
	if w != "" {
		t.Errorf("outside the repo is not budgeted, got %q", w)
	}
}

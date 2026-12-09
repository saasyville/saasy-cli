package hook

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// LoadBudgets reads the tier table: the project's own when the Set has one,
// the embedded one otherwise.
func LoadBudgets(s templates.Set) (templates.Budgets, error) {
	raw, _, err := templates.Read(s, templates.BudgetsFile)
	if err != nil {
		return templates.Budgets{}, err
	}
	return templates.ParseBudgets(raw)
}

// SizeCheck reports whether the file at rel, a path from a studio's root,
// exceeds its tier, naming the mend for a studio's file of its kind. The
// returned warning is empty when it does not apply.
func SizeCheck(b templates.Budgets, rel string, content []byte) string {
	return sizeWarning(b, rel, rel, content, false)
}

// sizeWarning matches rel against the tiers, names the file as shown, and
// names the mend for its kind (config.SizeMend), a code repository's where
// repo is set.
func sizeWarning(b templates.Budgets, rel, shown string, content []byte, repo bool) string {
	tier := b.TierFor(rel)
	if tier == nil {
		return ""
	}
	lines := bytes.Count(content, []byte("\n"))
	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		lines++
	}
	if lines <= tier.Lines {
		return ""
	}
	return fmt.Sprintf("%s is %d lines, over its %s budget of %d: %s", shown, lines, tier.Name, tier.Lines, config.SizeMend(rel, repo))
}

// SizeCheckFile resolves the hook's file path against cwd, a code repo's
// root, and checks it, its path from the repo's .saasy folder matched
// against the tiers and naming the mend for a repo's file of its kind. Only
// saasy's own folder there has budgets: a file anywhere else in the repo is
// its owners', whatever its name.
func SizeCheckFile(b templates.Budgets, cwd, filePath string) (string, error) {
	abs := filePath
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, abs)
	}
	rel, err := filepath.Rel(cwd, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", nil // outside the repo: not ours to budget
	}
	rel = filepath.ToSlash(rel)
	inside, ok := strings.CutPrefix(rel, templates.RepoDir+"/")
	if !ok {
		return "", nil
	}
	content, err := os.ReadFile(abs)
	if err != nil {
		return "", nil // deleted or unreadable: nothing to measure
	}
	return sizeWarning(b, inside, rel, content, true), nil
}

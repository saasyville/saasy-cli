package charter

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// The project's own rules in the workspace's AGENTS.md. A project keeps them
// in its studio, and saasy writes the Architect's among them after its own
// default rules and before its safety rules, but those the charter's own
// architect/AGENTS.md already holds. They are those of the commit this
// machine last synced the studio at (studioindex.RulesInForce), which the
// commands that write the file and those that compare it read alike, so a
// rule edited and not synced is in none of them. The check a charter is
// opened with reads none: a studio with no such commit stops no run, no
// dispatch, and no sync that would mend it.

// ProjectRules is which of the project's own rules for the Architect the
// workspace's AGENTS.md is written without: Held, those the charter's own
// architect/AGENTS.md holds by their IDs, in their file's order.
type ProjectRules struct {
	Held []string `json:"held"`
}

// projectRulesOf is which of rules, the project's, a charter that holds the
// rules held by their IDs leaves out.
func projectRulesOf(rules []studioindex.Rule, held []string) ProjectRules {
	out := ProjectRules{Held: []string{}}
	for _, r := range rules {
		if slices.Contains(r.Roles, templates.RoleArchitect) && slices.Contains(held, r.ID) {
			out.Held = append(out.Held, r.ID)
		}
	}
	return out
}

// projectRulesPart is the part of the workspace's AGENTS.md that holds the
// Architect's rules of rules, the project's, but those leaveOut names, whole
// and as they stand in their file; nil where none is left.
func projectRulesPart(rules []studioindex.Rule, leaveOut []string) []byte {
	said := studioindex.RulesFor(rules, templates.RoleArchitect, leaveOut)
	if said == "" {
		return nil
	}
	return []byte("## Project rules\n\nThese are this project's own rules, from `studio/" + config.StudioRulesFile + "`. A change there is in force once the Chief has synced the studio.\n\n" + said)
}

// projectRules reads the project's rules in force on this machine, for every
// role; an error is a studioindex.UnknownRulesError, on which a workspace is
// neither written nor compared. A project whose studio is no repository here
// has none.
func (where place) projectRules(ctx context.Context) ([]studioindex.Rule, error) {
	if where.noStudio() {
		return nil, nil
	}
	return studioindex.RulesInForce(ctx, where.studio)
}

// noStudio is whether the project's studio is no repository on this machine.
func (where place) noStudio() bool {
	_, err := os.Lstat(filepath.Join(where.studio.Dir, ".git"))
	return errors.Is(err, fs.ErrNotExist)
}

// keepCloned keeps, in the studio `saasy project add` has just cloned or made,
// the commit it was cloned at, so that the rules that commit holds are in
// force here before the first sync. An empty studio has none to keep.
func (where place) keepCloned(ctx context.Context) error {
	if where.noStudio() {
		return nil
	}
	head, err := where.studio.Head(ctx)
	if err == nil && head != "" {
		err = where.studio.KeepCommit(ctx, studioindex.SyncedRef, head)
	}
	if err != nil {
		return fmt.Errorf("keeping the commit the studio was cloned at: %w", err)
	}
	return nil
}

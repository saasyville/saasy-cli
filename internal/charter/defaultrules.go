package charter

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// saasy's default rules beside a charter: saasy writes each into the
// workspace's AGENTS.md after the instructions, unless charter.toml's [rules]
// off names it or the charter's own architect/AGENTS.md holds it already.
// `saasy charter` init, sync, apply, and status, `saasy project add`, and
// `saasy studio sync` say which are left out and why, with the project's own
// rules that file holds (projectrules.go) and what is said of its size;
// `saasy architect`, which compares it, does not. The safety rules, which
// stand after them, are left out by neither. A Builder's run is given the
// Builders' default rules, which [rules] off alone leaves out
// (builderrules.go).

// Rules is charter.toml's [rules]: Off, the IDs of saasy's default rules the
// project turns off, each once. A default rule's old ID, an older saasy's or
// one its words had as a project's rule, is taken and turns nothing off, so
// that a charter outlives a rule's renaming.
type Rules struct {
	Off []string `toml:"off,omitempty"`
}

// check holds [rules] off to default rules' IDs, each named once: a safety
// rule and a name no default rule has or had are refused. Such a name may be
// a rule a newer saasy has, which this one cannot tell from a typo, so its
// refusal gives the mend of each.
func (r Rules) check() error {
	if len(r.Off) == 0 {
		return nil
	}
	builtin, err := templates.ReadRules()
	if err != nil {
		return err
	}
	there := "this saasy's default rules are " + strings.Join(builtin.DefaultIDs(), ", ")
	for i, id := range r.Off {
		if slices.Contains(r.Off[:i], id) {
			return fmt.Errorf("[rules] off names \"%s\" twice: name each rule once; %s", printable(id), there)
		}
		switch kind, _ := builtin.Kind(id); kind {
		case templates.SafetyRule:
			return fmt.Errorf("[rules] off names \"%s\", a safety rule, which no charter turns off; %s", printable(id), there)
		case templates.NoRule:
			return fmt.Errorf("[rules] off names \"%s\", which is no default rule this saasy knows (a typo, or a rule of a newer saasy: then upgrade saasy on this machine); %s", printable(id), there)
		case templates.DefaultRule, templates.OldDefaultRule:
		}
	}
	return nil
}

// DefaultRules is which of saasy's default rules are left out, and why: those
// turned off, of the workspace's AGENTS.md and of each Builder's run, and those
// held, of the workspace's alone. A rule of the Architect's that is turned off
// and held is in both lists, since each is true of it; one written for the
// Builders alone is never in the second.
type DefaultRules struct {
	// Off are the rules charter.toml's [rules] off names, whichever role each is
	// written for, since the key turns a rule off for every role and nothing
	// else says so of a Builders' one. Held are those of the Architect's that
	// the charter's own architect/AGENTS.md holds by their IDs: another role's
	// there leaves nothing out of the file. Each is in the order saasy writes
	// the rules.
	Off  []string `json:"off"`
	Held []string `json:"held"`
	// Old are the IDs in [rules] off that turn nothing off, as it names them.
	Old []OldRule `json:"old"`
}

// OldRule is a default rule's old ID, and Now the rule that holds its words,
// "" where none does.
type OldRule struct {
	ID  string `json:"id"`
	Now string `json:"now,omitempty"`
}

// defaultRulesOf is what a charter whose [rules] is rules does to the default
// rules; own is its own architect/AGENTS.md, nil where it has none
// (heldRules).
func defaultRulesOf(rules Rules, own []byte) (DefaultRules, error) {
	out := DefaultRules{Off: []string{}, Held: []string{}, Old: []OldRule{}}
	builtin, err := templates.ReadRules()
	if err != nil {
		return out, err
	}
	held := heldRules(own)
	for _, rule := range builtin.Default {
		if slices.Contains(rules.Off, rule.ID) {
			out.Off = append(out.Off, rule.ID)
		}
		if slices.Contains(held, rule.ID) && slices.Contains(rule.Roles, templates.RoleArchitect) {
			out.Held = append(out.Held, rule.ID)
		}
	}
	for _, id := range rules.Off {
		if kind, now := builtin.Kind(id); kind == templates.OldDefaultRule {
			out.Old = append(out.Old, OldRule{ID: id, Now: now})
		}
	}
	return out, nil
}

// heldRules are the IDs of the rules a charter's own architect/AGENTS.md, own,
// holds, saasy's or the project's: a rule is held where own has a list item
// opening with a bold title and the rule's ID in a code span in parentheses,
// as saasy writes a rule, at any depth. An ID its prose names holds nothing.
func heldRules(own []byte) []string {
	var held []string
	for _, item := range markdown.Parse(own).TaggedItems() {
		if item.Exact {
			held = append(held, item.Code)
		}
	}
	return held
}

// leftOut are the rules saasy does not write, for either reason.
func (d DefaultRules) leftOut() []string {
	return slices.Concat(d.Off, d.Held)
}

// instructionsLimit is the most Codex reads of a project's instruction files,
// in bytes. The safety rules stand near the end of AGENTS.md, so they are the
// first a longer file would lose.
const instructionsLimit = 32 << 10

// shortens is which texts of a finished AGENTS.md a person can shorten: the
// charter's own architect/AGENTS.md, where it holds one; the project's rules,
// where any of them is written; and the default rules, where saasy still
// writes one, which turning it off takes out.
type shortens struct{ own, project, defaults bool }

// sizeWarning is what a command says of a finished AGENTS.md of n bytes past
// instructionsLimit, "" for one within it, offering what of there shortens
// it. Turning off a default rule never does where the charter's own file holds
// the rule, held being those.
func sizeWarning(n int, there shortens, held []string) string {
	if n <= instructionsLimit {
		return ""
	}
	said := fmt.Sprintf("the workspace's %s, as the charter and the project's rules give it, is %d bytes, past %d: Codex reads no more than that of a project's instruction files, and saasy's safety rules stand near the end", policy.WorkspaceInstructions, n, instructionsLimit)
	var ways []string
	if there.own {
		ways = append(ways, "shorten the charter's "+ArchitectInstructions)
	}
	if there.project {
		ways = append(ways, "shorten the studio's "+config.StudioRulesFile+" and sync the studio")
	}
	if there.defaults {
		ways = append(ways, fmt.Sprintf("turn off a default rule that saasy still writes, in %s's [rules] off, which turns it off for each Builder's run too", File))
	}
	if way := strings.Join(ways, ", or "); way != "" {
		said += ". " + strings.ToUpper(way[:1]) + way[1:]
	}
	if len(held) > 0 {
		said += fmt.Sprintf(". The charter's %s holds %s by ID, which turning off leaves there: taking the rule out of the file is what shortens it, its ID in [rules] off too, since saasy writes its own in its place otherwise, and the rule is then off for each Builder's run as well", ArchitectInstructions, strings.Join(held, ", "))
	}
	return said
}

// mend is what to do about old, an ID in [rules] off that turns nothing off:
// naming the rule that holds its words now is offered only where that would
// turn them off.
func (d DefaultRules) mend(old OldRule) string {
	switch {
	case old.Now == "":
		return "it is no rule any more. Take it out"
	case slices.Contains(d.Off, old.Now):
		return fmt.Sprintf("its words are in %s now, which is turned off too. Take this one out", old.Now)
	case slices.Contains(d.Held, old.Now):
		return fmt.Sprintf("its words are in %s now, which the charter's %s holds. Take this one out", old.Now, ArchitectInstructions)
	}
	return fmt.Sprintf("its words are in %s now. Name that one to turn them off, or take this one out", old.Now)
}

// heldSaid is what follows of a rule the charter's own architect/AGENTS.md
// holds, saasy's or the project's: that file is the Architect's, so what it
// holds leaves nothing out of a Builder's run.
const heldSaid = "saasy does not write them a second time in the workspace's " + policy.WorkspaceInstructions + ", and in that file alone: each Builder's run is still given its own rules whole"

// rulesSaid is what every command that writes the workspace's AGENTS.md, and
// `saasy charter status`, says of it: notes, the default rules and the
// project's own rules it is written without, and why; and warnings, each old
// ID that turns nothing off and size, the warning of its size, where there is
// one.
func rulesSaid(d DefaultRules, p ProjectRules, size string) (notes, warnings []string) {
	if len(d.Off) > 0 {
		notes = append(notes, fmt.Sprintf("%s's [rules] off turns off %d of saasy's default rules, and saasy does not write them, for the Architect or for a Builder's run: %s", File, len(d.Off), strings.Join(d.Off, ", ")))
	}
	if len(d.Held) > 0 {
		notes = append(notes, fmt.Sprintf("the charter's %s holds %d of saasy's default rules by ID, %s, and %s", ArchitectInstructions, len(d.Held), strings.Join(d.Held, ", "), heldSaid))
	}
	if len(p.Held) > 0 {
		notes = append(notes, fmt.Sprintf("the charter's %s holds %d of the project's own rules, of the studio's %s, by ID, %s, and %s", ArchitectInstructions, len(p.Held), config.StudioRulesFile, strings.Join(p.Held, ", "), heldSaid))
	}
	for _, old := range d.Old {
		warnings = append(warnings, fmt.Sprintf("%s's [rules] off names %s, an older saasy's default rule or one that was a project's, which turns nothing off: %s", File, old.ID, d.mend(old)))
	}
	if size != "" {
		warnings = append(warnings, size)
	}
	return notes, warnings
}

// RulesSaid is what a command that wrote the workspace's AGENTS.md says of the
// rules it is written without, as notes, and what it warns of in the file.
func (res *WorkspaceResult) RulesSaid() (notes, warnings []string) {
	return rulesSaid(res.DefaultRules, res.ProjectRules, res.SizeWarning)
}

// printRules prints what rulesSaid says, for `saasy charter` status, init,
// sync, and apply.
func printRules(w io.Writer, c cli.Palette, d DefaultRules, p ProjectRules, size string) {
	notes, warnings := rulesSaid(d, p, size)
	for _, note := range notes {
		fmt.Fprintf(w, "  %s %s\n", c.Dim("note:"), note)
	}
	for _, warning := range warnings {
		fmt.Fprintf(w, "  %s %s\n", c.Yellow("warning:"), warning)
	}
}

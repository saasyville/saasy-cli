package templates

import (
	"bytes"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/markdown"
)

// saasy's own rules, none of them a project may override: SafetyFile, the
// safety rules, which nothing turns off; DefaultRulesFile, the default rules,
// each of which a charter may turn off by its ID; and RolesFile, which says
// which role is given which rule and each one's old IDs. The two texts hold
// the rules' words, and RolesFile holds none.
const (
	SafetyFile       = "rules/safety.md.tmpl"
	DefaultRulesFile = "rules/defaults.md.tmpl"
	RolesFile        = "rules/roles.toml"
)

// RulePrefix opens the ID of each of saasy's own rules, and no project's. An
// old ID that a project's rule had before its words were saasy's lacks it.
const RulePrefix = "saasy-"

// The roles a rule is written for, as RolesFile names them (config's
// RoleBuilder, RoleArchitect, and RoleInspector, which this package cannot
// import).
const (
	RoleBuilder   = "builder"
	RoleArchitect = "architect"
	RoleInspector = "inspector"
)

// Roles are the roles a rule may be written for.
var Roles = []string{RoleBuilder, RoleArchitect, RoleInspector}

// Rule is one of saasy's own rules, as its table of RolesFile gives it: its
// ID, the roles it is written for, and the IDs that words it holds now once
// had, in an older saasy or among a project's own rules.
type Rule struct {
	ID    string   `toml:"id"`
	Roles []string `toml:"roles"`
	Was   []string `toml:"was"`
}

// Rules are saasy's own rules: the safety rules and the default rules, each in
// its text's order, and Retired, the IDs of an older saasy's default rules
// that are no rule any more.
type Rules struct {
	Safety  []Rule
	Default []Rule
	Retired []string
}

// ReadRules reads saasy's own rules from the binary.
func ReadRules() (Rules, error) {
	var texts [3][]byte
	for i, name := range []string{RolesFile, SafetyFile, DefaultRulesFile} {
		raw, _, err := Read(Set{}, name)
		if err != nil {
			return Rules{}, err
		}
		texts[i] = raw
	}
	return ParseRules(texts[0], texts[1], texts[2])
}

// ParseRules reads the text of a RolesFile against the two texts of rules it
// speaks of, each rule a list item opening with its bold title and its ID in a
// code span in parentheses. A key it does not know is refused, and so are a
// role saasy does not have, a table with no ID or no role, a rule of the texts
// with no table, a table with no rule, and an ID given twice, in the tables,
// among the old IDs, or in the texts: one ID means one rule for good, since a
// charter turns a rule off by it.
func ParseRules(roles, safety, defaults []byte) (Rules, error) {
	var file struct {
		Retired []string `toml:"retired"`
		Rules   []Rule   `toml:"rule"`
	}
	md, err := toml.Decode(string(roles), &file)
	if err != nil {
		return Rules{}, fmt.Errorf("%s: %w", RolesFile, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		return Rules{}, fmt.Errorf("%s has keys saasy does not know: %s", RolesFile, strings.Join(keys, ", "))
	}
	given := map[string]bool{}
	give := func(id string) error {
		if given[id] {
			return fmt.Errorf("%s gives the ID %q twice: an ID is one rule's, or an old one's, alone", RolesFile, id)
		}
		given[id] = true
		return nil
	}
	rows := map[string]Rule{}
	for i, r := range file.Rules {
		if r.ID == "" || len(r.Roles) == 0 {
			return Rules{}, fmt.Errorf("%s: rule %d needs an id and at least one role", RolesFile, i+1)
		}
		for _, role := range r.Roles {
			if !slices.Contains(Roles, role) {
				return Rules{}, fmt.Errorf("%s gives %s to the role %q, which saasy does not have (%s)", RolesFile, r.ID, role, strings.Join(Roles, ", "))
			}
		}
		for _, id := range append([]string{r.ID}, r.Was...) {
			if err := give(id); err != nil {
				return Rules{}, err
			}
		}
		rows[r.ID] = r
	}
	for _, id := range file.Retired {
		if err := give(id); err != nil {
			return Rules{}, err
		}
	}
	out := Rules{Retired: file.Retired}
	written := map[string]bool{}
	for _, text := range []struct {
		name  string
		raw   []byte
		rules *[]Rule
	}{{SafetyFile, safety, &out.Safety}, {DefaultRulesFile, defaults, &out.Default}} {
		for _, item := range markdown.Parse(text.raw).TaggedItems() {
			row, ok := rows[item.Code]
			switch {
			case !ok:
				return Rules{}, fmt.Errorf("%s, line %d, holds the rule %q, which has no table in %s", text.name, item.Line, item.Code, RolesFile)
			case written[item.Code]:
				return Rules{}, fmt.Errorf("%s, line %d, gives the ID %q twice: an ID is one rule's alone", text.name, item.Line, item.Code)
			}
			written[item.Code] = true
			*text.rules = append(*text.rules, row)
		}
	}
	for _, r := range file.Rules {
		if !written[r.ID] {
			return Rules{}, fmt.Errorf("%s has a table for %q, which is no rule of %s or %s", RolesFile, r.ID, SafetyFile, DefaultRulesFile)
		}
	}
	return out, nil
}

// RuleKind is what an ID is among saasy's own rules.
type RuleKind int

const (
	// NoRule is an ID no rule of saasy's has or had.
	NoRule RuleKind = iota
	// SafetyRule is a safety rule's, one an older saasy had for it among them.
	SafetyRule
	// DefaultRule is a default rule's.
	DefaultRule
	// OldDefaultRule is an old one: a default rule holds its words now, or
	// none does.
	OldDefaultRule
)

// Kind is what id is among the rules, and for an OldDefaultRule the ID of the
// default rule that holds its words now, "" where none does.
func (r Rules) Kind(id string) (kind RuleKind, now string) {
	for _, rule := range r.Safety {
		if rule.ID == id || slices.Contains(rule.Was, id) {
			return SafetyRule, ""
		}
	}
	for _, rule := range r.Default {
		switch {
		case rule.ID == id:
			return DefaultRule, ""
		case slices.Contains(rule.Was, id):
			return OldDefaultRule, rule.ID
		}
	}
	if slices.Contains(r.Retired, id) {
		return OldDefaultRule, ""
	}
	return NoRule, ""
}

// DefaultIDs are the default rules' IDs, in their text's order.
func (r Rules) DefaultIDs() []string {
	return ids(r.Default)
}

// IDs are every ID saasy's rules have or had: the safety rules', the default
// rules', then the old ones.
func (r Rules) IDs() []string {
	out := append(ids(r.Safety), ids(r.Default)...)
	for _, rule := range slices.Concat(r.Safety, r.Default) {
		out = append(out, rule.Was...)
	}
	return append(out, r.Retired...)
}

func ids(rules []Rule) []string {
	out := make([]string, 0, len(rules))
	for _, rule := range rules {
		out = append(out, rule.ID)
	}
	return out
}

// Safety renders role's safety rules with data, read from the binary: a Set's
// text under their name is never taken. The Architect's name folders of the
// machine, which data gives; the Builders' name none.
func Safety(role string, data Data) ([]byte, error) {
	rules, err := ReadRules()
	if err != nil {
		return nil, err
	}
	return renderRules(SafetyFile, idsFor(rules.Safety, role, nil), data)
}

// DefaultRules renders role's default rules but those leaveOut names, from
// the studio's layout alone, read from the binary as Safety is. Where none is
// left the text is nil, its heading and its opening words gone with the rules.
func DefaultRules(role string, layout Layout, leaveOut []string) ([]byte, error) {
	rules, err := ReadRules()
	if err != nil {
		return nil, err
	}
	return renderRules(DefaultRulesFile, idsFor(rules.Default, role, leaveOut), Data{Layout: layout})
}

// idsFor are the IDs of the rules written for role, but those leaveOut names.
func idsFor(rules []Rule, role string, leaveOut []string) []string {
	var out []string
	for _, rule := range rules {
		if slices.Contains(rule.Roles, role) && !slices.Contains(leaveOut, rule.ID) {
			out = append(out, rule.ID)
		}
	}
	return out
}

// renderRules renders the rules of the text name that keep names, with data.
// The others are taken out before the text is rendered, so that a path of
// data cannot change where a rule begins or ends.
func renderRules(name string, keep []string, data Data) ([]byte, error) {
	raw, _, err := Read(Set{}, name)
	if err != nil {
		return nil, err
	}
	if raw = keepRules(raw, keep); raw == nil {
		return nil, nil
	}
	return RenderText(name, raw, data)
}

// keepRules is a text of rules with those keep names alone: what stands
// before the first rule, then each rule kept, from its item's line to the
// next rule's. nil where none is kept.
func keepRules(raw []byte, keep []string) []byte {
	lines := bytes.SplitAfter(raw, []byte("\n"))
	items := markdown.Parse(raw).TaggedItems()
	var out []byte
	for i, item := range items {
		if !slices.Contains(keep, item.Code) {
			continue
		}
		if out == nil {
			out = append(out, bytes.Join(lines[:items[0].Line-1], nil)...)
		}
		end := len(lines)
		if i+1 < len(items) {
			end = items[i+1].Line - 1
		}
		out = append(out, bytes.Join(lines[item.Line-1:end], nil)...)
	}
	return out
}

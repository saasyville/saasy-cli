package config

import (
	"fmt"
	"path"
	"strings"
)

// SizeMend gives the advice a size warning or refusal names for file.
// Its path is relative to the studio's top or, where repo is set, to a
// code repository's .saasy folder. The repository's kinds are its index,
// specs, decisions, gotchas, architecture, and contracts. The layout
// determines the kind even where a charter overrides the budgets.
//
// The project's rules stay in one file because saasy reads them from one.
// Its handoff stays in one file because a session looks for it at one path.
// Track work goes in the track's own handoff. A file with no specific mend
// below, including a gotchas, criteria, or domain file, splits into a folder
// of the same name.
// A living spec's mend says both of its cases, since whether the last synced
// commit holds the spec is not known here.
func SizeMend(file string, repo bool) string {
	dir, name := path.Split(file)
	dir = strings.TrimSuffix(dir, "/")
	md := path.Ext(name) == ".md"
	switch {
	case file == path.Join(StudioBlueprintsDir, StudioIndexFile):
		return "move detail into the files it points to, keeping it a page of pointers"
	case dir == StudioDecisionsDir && md:
		return "if it is new, write it as two decisions; if its status line grew it, cut that line to short pointers naming the decisions that revise it, keeping who decided, the layer, and what it rests on, each entry with no decision of its own first written as one"
	case dir == path.Join(StudioBlueprintsDir, StudioSpecsDir) && md && repo:
		return "split it into two specs by part"
	case dir == path.Join(StudioBlueprintsDir, StudioSpecsDir) && md && !OldSpecName(name):
		return fmt.Sprintf("split its area into two areas, each a living spec of its own name and code: a statement the last synced commit holds keeps its ID as it moves, and one new since then is numbered in the code of the spec it lands in; where the last synced commit holds the spec, list its old code in %s, and where it does not, write the spec as two areas, each numbering its own", path.Join(StudioBlueprintsDir, StudioRetiredFile))
	case repo && file == path.Join(StudioBlueprintsDir, "architecture.md"):
		return "move a part into a spec of its own in the specs folder beside it"
	case repo && file == path.Join(StudioBlueprintsDir, "contracts.md"):
		return "move each part's contracts into that part's spec in the specs folder beside it"
	case repo:
		// Studio rules, handoffs, tracks, and skills have no special
		// meaning under .saasy/, even where their paths match a tier.
	case file == StudioRulesFile:
		return fmt.Sprintf("keep of each rule what to do and why, or move the steps of one kind of work into the skill for it; a rule that goes there whole takes its table out of %s with it", StudioRuleRolesFile)
	case file == path.Join(StudioTracksDir, StudioPlanFile):
		return "shrink it by ending, dropping, or merging tracks"
	case file == path.Join(StudioTracksDir, StudioBoardFile):
		return fmt.Sprintf("shrink %s, which it is written from, by ending, dropping, or merging tracks", path.Join(StudioTracksDir, StudioPlanFile))
	case file == StudioHandoffFile:
		return "move what belongs to a track into that track's handoff and cut the rest to what is current"
	case path.Dir(dir) == StudioTracksDir && md:
		return "cut it to what is current: move settled text with no code behind it into the decisions or the living specs, and keep a spec change waiting for its code in the track until its ticket takes it"
	case strings.HasPrefix(file, StudioSkillsDir+"/") && name == "SKILL.md":
		return "move detail into files beside it that it names"
	case strings.HasPrefix(file, StudioSkillsDir+"/"):
		return "split it into parts beside it"
	}
	return fmt.Sprintf("split it into a folder of the same name beside it, %s/, holding its %s and its parts", strings.TrimSuffix(name, path.Ext(name)), StudioIndexFile)
}

// OldSpecName reports whether name, of an entry directly in the specs'
// folder, is an old spec's: a file or a folder named by its S-number, an
// S-file or an S-folder, which is no living spec. It is the one test of it,
// the sync's, preflight's, and the size mend's, by which an old spec is split
// into a folder, an S-folder, as it always was.
func OldSpecName(name string) bool {
	return len(name) > 2 && strings.HasPrefix(name, "S-") && name[2] >= '0' && name[2] <= '9'
}

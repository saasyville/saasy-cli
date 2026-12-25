package charter

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// saasy's built-in Architect instructions beside a charter's own: the
// built-in text, rendered from the project's name and the studio's layout
// alone; its version against the one charter.toml's [architect]
// instructions_version records for the charter's own architect/AGENTS.md;
// the notice written after saasy's rules where an update waits
// (renderWorkspace); and the IDs saasy's own rules have or had, which a sync
// lets no rule of the project's take.

// keptProject is the project's name the built-in instructions' kept texts
// are rendered for, and the one a change from one of them is shown at: a
// kept text is in the binary, the same for every project.
const keptProject = "example"

// studioLayout is the studio's folders and files the built-in instructions
// and the default rules name, from config, the layout's one home, and a code
// repo's own blueprints folder, from the templates' names for it.
func studioLayout() templates.Layout {
	return templates.Layout{
		Blueprints: config.StudioBlueprintsDir,
		Index:      path.Join(config.StudioBlueprintsDir, config.StudioIndexFile),
		Decisions:  config.StudioDecisionsDir,
		Gotchas:    config.StudioGotchasFile,
		Glossary:   config.StudioGlossaryFile,
		InBlueprints: templates.InBlueprints{
			Domain:    inBlueprints(config.StudioDomainDir),
			Specs:     config.StudioSpecsDir,
			Decisions: inBlueprints(config.StudioDecisionsDir),
			Gotchas:   inBlueprints(config.StudioGotchasFile),
		},
		Tracks:         config.StudioTracksDir,
		Plan:           path.Join(config.StudioTracksDir, config.StudioPlanFile),
		Board:          path.Join(config.StudioTracksDir, config.StudioBoardFile),
		Ended:          path.Join(config.StudioTracksDir, config.StudioEndedFile),
		Track:          config.StudioTrackFile,
		Handoff:        config.StudioHandoffFile,
		Rules:          config.StudioRulesDir,
		RulesFile:      config.StudioRulesFile,
		RuleRoles:      config.StudioRuleRolesFile,
		Criteria:       config.StudioCriteriaDir,
		Research:       config.StudioResearchDir,
		Results:        config.StudioResultsDir,
		Skills:         config.StudioSkillsDir,
		Subagents:      config.StudioSubagentsDir,
		Workflows:      config.StudioWorkflowsDir,
		FolderIndex:    config.StudioIndexFile,
		RepoBlueprints: path.Dir(templates.RepoDecisionsDir),
	}
}

// inBlueprints is a path of the studio's as the blueprints folder holds it.
func inBlueprints(name string) string {
	return strings.TrimPrefix(name, config.StudioBlueprintsDir+"/")
}

// BuiltinInstructions are saasy's built-in instructions as a project's
// workspace is given them where its charter holds no architect/AGENTS.md,
// before saasy's rules.
func BuiltinInstructions(project string) ([]byte, error) {
	return templates.Instructions(project, studioLayout())
}

// BuiltinRules are the IDs saasy's own rules have or had: the safety rules'
// and the default rules', each in its text's order, then the old ones. A sync
// refuses a rule of the project's that takes one, an old one too, since a
// charter or a finding may still name a rule of saasy's by it.
func BuiltinRules() ([]string, error) {
	rules, err := templates.ReadRules()
	if err != nil {
		return nil, err
	}
	return rules.IDs(), nil
}

// InstructionsStanding is how a charter's Architect instructions stand
// against this saasy's built-in ones.
type InstructionsStanding struct {
	// Builtin is the version of the built-in instructions this saasy carries.
	Builtin int `json:"builtin_version"`
	// Own is whether the charter holds its own architect/AGENTS.md, and
	// Version the version its [architect] instructions_version records, 0
	// where it names none; without the file the key is ignored, and Version
	// is 0.
	Own     bool `json:"own_file"`
	Version int  `json:"charter_version"`
	// Waiting is whether an update waits: the charter's own file follows a
	// version below the built-in's, and the workspace's instructions carry
	// the notice once a command has written them from this saasy. Ahead is
	// whether its version is above the built-in's, as a newer saasy recorded
	// it: said, and refused nothing.
	Waiting bool `json:"update_waiting"`
	Ahead   bool `json:"ahead"`
}

// builtinVersion and keptText are the built-in instructions' version and the
// text kept of a version, as the binary holds them: the tests' seams.
var (
	builtinVersion = templates.InstructionsVersion
	keptText       = templates.KeptInstructions
)

// standingOf is the standing of a charter whose [architect] is arch; own is
// whether it holds its own architect/AGENTS.md.
func standingOf(own bool, arch Architect) (InstructionsStanding, error) {
	builtin, err := builtinVersion()
	if err != nil {
		return InstructionsStanding{}, err
	}
	st := InstructionsStanding{Builtin: builtin, Own: own}
	if own {
		st.Version = arch.InstructionsVersion
		st.Waiting, st.Ahead = st.Version < builtin, st.Version > builtin
	}
	return st, nil
}

// notice is what the workspace's instructions carry after the safety rules
// where an update waits, "" where none does. Every machine is installed first
// because an older saasy reads any version in the key and refuses none: a
// project's file brought up to a version that lost a rule to saasy's own
// texts would be written there with that rule nowhere.
func (st InstructionsStanding) notice() string {
	if !st.Waiting {
		return ""
	}
	return fmt.Sprintf(`## saasy's instructions have changed

saasy's built-in Architect instructions are at version %[1]d, and this project's own, the charter's %[3]s, follow version %[2]d (`+"`[architect] instructions_version`"+` in `+"`charter.toml`"+`, 0 where it names none). Every machine of the project runs this saasy before the key is raised: an older one takes the raised key too, and does not write the rules that have left the instructions since, so a session there would go without them. To take the change: run `+"`saasy charter status --instructions`"+`, which prints it; draft into `+"`charter-draft/`"+` the project's file with that change merged in, keeping what the project changed, and `+"`charter.toml`"+` with the key raised to %[1]d; and hand the draft to the Chief. To decline it, the draft raises the key alone. This notice stands until the key reaches %[1]d.
`, st.Builtin, st.Version, ArchitectInstructions)
}

// instructionsFile is the workspace's instructions file: the instructions,
// then each part that is not empty after a blank line, the instructions'
// own bytes kept whole.
func instructionsFile(instructions []byte, parts ...[]byte) []byte {
	out := append([]byte{}, instructions...)
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
			out = append(out, '\n')
		}
		out = append(append(out, '\n'), part...)
	}
	return out
}

// InstructionsChange is what `saasy charter status --instructions` says: how
// the charter's instructions stand, and saasy's text for the Architect to
// merge into the project's own file.
type InstructionsChange struct {
	Project string `json:"project"`
	InstructionsStanding
	// Whole is saasy's current text, whole, as the project is given it:
	// where the charter has no file of its own, or its own follows version 0.
	Whole string `json:"whole,omitempty"`
	// Change is the change from the text kept of the version the charter's
	// own file follows to the current one, both rendered for a project named
	// keptProject, every line of both after its mark (marked): where an
	// update waits from a version of 1 or more.
	Change []string `json:"change,omitempty"`
	// RulesGone are the IDs of the rules the older text of Change holds, in
	// its order, which Change shows as lines that go: saasy writes its rules
	// itself now, after any instructions, and the current text holds none.
	RulesGone []string `json:"rules_gone,omitempty"`
}

// InstructionsChange reads the charter at its clone's commit, as Open does,
// and says what `saasy charter status --instructions` prints. A charter that
// does not check is refused.
func (c Clone) InstructionsChange(ctx context.Context) (InstructionsChange, error) {
	ch, err := c.Open(ctx)
	if err != nil {
		return InstructionsChange{}, err
	}
	_, own := ch.entries[ArchitectInstructions]
	return changeOf(ch.Project, own, ch.Architect)
}

// changeOf is the InstructionsChange of a project whose charter's [architect]
// is arch; own is whether the charter holds its own architect/AGENTS.md.
func changeOf(project string, own bool, arch Architect) (InstructionsChange, error) {
	st, err := standingOf(own, arch)
	if err != nil {
		return InstructionsChange{}, err
	}
	res := InstructionsChange{Project: project, InstructionsStanding: st}
	switch {
	case !own || st.Version == 0:
		whole, err := BuiltinInstructions(project)
		if err != nil {
			return res, err
		}
		res.Whole = string(whole)
	case st.Waiting:
		was, err := keptText(st.Version)
		if err != nil {
			return res, err
		}
		now, err := BuiltinInstructions(keptProject)
		if err != nil {
			return res, err
		}
		res.Change = marked(was, now)
		for _, item := range markdown.Parse(was).TaggedItems() {
			if item.Exact {
				res.RulesGone = append(res.RulesGone, item.Code)
			}
		}
	}
	return res, nil
}

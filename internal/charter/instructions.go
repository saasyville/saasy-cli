package charter

import (
	"bytes"
	"context"
	"fmt"
	"path"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// saasy's built-in Architect instructions beside a charter's own: the
// built-in text, rendered from the project's name and the studio's layout
// alone; its version against the one charter.toml's [architect]
// instructions_version records for the charter's own architect/AGENTS.md;
// the safety part and the notice rendered after the instructions, whichever
// they are (renderWorkspace); and the rule IDs saasy's two texts hold, which
// no rule of a studio's handbook may take.

// keptProject is the project's name the built-in instructions' kept texts
// are rendered for, and the one a change from one of them is shown at: a
// kept text is in the binary, the same for every project.
const keptProject = "example"

// studioLayout is the studio's folders and files the built-in instructions
// name, from config, the layout's one home.
func studioLayout() templates.Layout {
	return templates.Layout{
		Blueprints:  config.StudioBlueprintsDir,
		Index:       path.Join(config.StudioBlueprintsDir, config.StudioIndexFile),
		Domain:      config.StudioDomainDir,
		Specs:       path.Join(config.StudioBlueprintsDir, config.StudioSpecsDir),
		Decisions:   config.StudioDecisionsDir,
		Criteria:    config.StudioCriteriaDir,
		Gotchas:     config.StudioGotchasFile,
		Handbook:    config.StudioHandbookFile,
		Tracks:      config.StudioTracksDir,
		Plan:        path.Join(config.StudioTracksDir, config.StudioPlanFile),
		Board:       path.Join(config.StudioTracksDir, config.StudioBoardFile),
		Ended:       path.Join(config.StudioTracksDir, config.StudioEndedFile),
		Track:       config.StudioTrackFile,
		Handoff:     config.StudioHandoffFile,
		Research:    config.StudioResearchDir,
		Skills:      config.StudioSkillsDir,
		FolderIndex: config.StudioIndexFile,
	}
}

// BuiltinInstructions are saasy's built-in instructions as a project's
// workspace is given them where its charter holds no architect/AGENTS.md,
// before the safety part.
func BuiltinInstructions(project string) ([]byte, error) {
	return templates.Instructions(project, studioLayout())
}

// BuiltinRules are the IDs of saasy's own rules, in their order: each rule
// of the built-in instructions, then each of the safety part, a list item
// opening with its bold title and its ID in a code span in parentheses
// (markdown.Document.TaggedItems). A studio's handbook takes none of them.
func BuiltinRules() ([]string, error) {
	instructions, err := BuiltinInstructions(keptProject)
	if err != nil {
		return nil, err
	}
	safety, err := templates.Safety(templates.Data{})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, text := range [][]byte{instructions, safety} {
		for _, item := range markdown.Parse(text).TaggedItems() {
			ids = append(ids, item.Code)
		}
	}
	return ids, nil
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
	// the notice. Ahead is whether its version is above the built-in's, as a
	// newer saasy recorded it: said, and refused nothing.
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

// notice is what the workspace's instructions carry after the safety part
// where an update waits, "" where none does.
func (st InstructionsStanding) notice() string {
	if !st.Waiting {
		return ""
	}
	return fmt.Sprintf(`## saasy's instructions have changed

saasy's built-in Architect instructions are at version %[1]d, and this project's own, the charter's %[3]s, follow version %[2]d (`+"`[architect] instructions_version`"+` in `+"`charter.toml`"+`, 0 where it names none). Every machine of the project runs this saasy before the key is raised, since an older one refuses it. To take the change: run `+"`saasy charter status --instructions`"+`, which prints it; draft into `+"`charter-draft/`"+` the project's file with that change merged in, keeping what the project changed, and `+"`charter.toml`"+` with the key raised to %[1]d; and hand the draft to the Chief. To decline it, the draft raises the key alone. This notice stands until the key reaches %[1]d.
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
	st, err := standingOf(own, ch.Architect)
	if err != nil {
		return InstructionsChange{}, err
	}
	res := InstructionsChange{Project: ch.Project, InstructionsStanding: st}
	switch {
	case !own || st.Version == 0:
		whole, err := BuiltinInstructions(ch.Project)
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
	}
	return res, nil
}

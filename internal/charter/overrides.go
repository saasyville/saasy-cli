package charter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/skill"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// TemplatesDir is the folder of a charter that holds the project's own
// versions of built-in templates, and nothing else.
const TemplatesDir = "templates/"

// overridableNames says in a message which files that folder may hold.
const overridableNames = "instructions/builder.md.tmpl, ticket.md.tmpl, spec.md.tmpl, risk-levels.md, hooks.json.tmpl, budgets.toml, and presets/<name>.toml"

// ArchitectDir is the folder of a charter that holds what the Architect's
// session is given: its instructions, and one folder per vendor saasy knows
// with that vendor's settings template.
const ArchitectDir = "architect/"

// The two files under ArchitectDir, by their paths in the charter. The
// vendor folder is the one vendor saasy has a runner for; a folder for
// another is refused until a runner exists.
const (
	ArchitectInstructions = ArchitectDir + "AGENTS.md"
	ArchitectSettings     = ArchitectDir + "claudecode/settings.json.tmpl"
)

// architectNames says in a message which files that folder may hold.
const architectNames = "AGENTS.md and claudecode/settings.json.tmpl"

// mayHold reports whether a charter may hold a file at this path: the one
// file every charter has, the roster beside it, the README nothing reads, the
// templates a project may override, each under the name its built-in has,
// and the Architect's two files.
func mayHold(path string) bool {
	if path == File || path == RosterFile || path == Readme || path == ArchitectInstructions || path == ArchitectSettings {
		return true
	}
	name, ok := strings.CutPrefix(path, TemplatesDir)
	return ok && templates.Overridable(name)
}

// checkOverrides holds every template the charter overrides to what its
// reader needs, and every Builder's policy to a preset that exists and
// launches: a file that is accepted and then cannot be used would fail a run
// at its launch, after the ticket is claimed, or worse, be used as far as it
// goes. So each is held to the very code the run uses, with the data the run
// uses (checkOverride, policy.CheckForLaunch). files are the charter's files
// by path, as read from one commit or from the folder; c is its
// charter.toml. It returns the overrides as the Set every reader takes them
// from, what is wrong, one line each, and the paths the check of the
// Architect's settings could not look at from here (workspaceFiles).
//
// What a file's own reader says of it quotes the file's text or name, a
// control character with it: a template's render error, the budgets' parse
// error, and the hooks' and a preset's refusals, every Builder's among them.
// Its caller, judge, writes every problem out; none is written out here.
func checkOverrides(where place, c *Contents, files map[string][]byte) (templates.Set, []string, []string) {
	overrides := map[string][]byte{}
	for path, raw := range files {
		if name, ok := strings.CutPrefix(path, TemplatesDir); ok {
			overrides[name] = raw
		}
	}
	set := templates.With(overrides)
	var problems []string
	// The hooks every preset is judged with: the charter's own where they
	// render, the built-in otherwise (the hooks file's own line says so).
	hooks, err := templates.Render(set, templates.HooksFile, templates.Data{})
	if err != nil {
		hooks, _ = templates.Render(templates.Set{}, templates.HooksFile, templates.Data{})
	}
	data := renders(where.project, c)
	launches := func(p policy.Preset) error { return policy.CheckForLaunch(p, hooks, where.home, where.root) }
	for _, name := range set.Overrides() {
		if err := checkOverride(set, name, overrides[name], data, launches); err != nil {
			problems = append(problems, fmt.Sprintf("%s%s cannot be used: %v", TemplatesDir, name, err))
		}
	}
	for _, name := range c.Builders.Names() {
		preset := c.Builders[name].Policy
		if preset == "" {
			problems = append(problems, fmt.Sprintf("builder %q has no policy, and every run of it needs the preset that says what it may run; saasy carries go", name))
			continue
		}
		if _, own := overrides[templates.PresetDir+preset+templates.PresetSuffix]; own {
			// Checked above, as the file it is.
			continue
		}
		p, err := policy.LoadPreset(set, preset)
		if err == nil {
			err = launches(p)
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("builder %q: %v", name, err))
		}
	}
	// The Architect's files, rendered for this machine and held to the floor
	// (workspace.go): a charter whose settings would leave the charter open
	// to the session is not read. The project's own rules are no part of it:
	// they are the studio's, and an open that asked for them would stop every
	// command that opens a charter, the sync that mends them among them. A run
	// asks for them itself (BuilderRules).
	rendered, wrong := renderWorkspace(where, c.TicketPrefix, c.Architect, c.Rules, files)
	problems = append(problems, wrong...)
	return set, problems, rendered.unexamined
}

// place is what of this machine the check judges a charter against: the
// project, and the home directory and config root a launch here would use,
// so that a path a preset writes out in full is judged as the launch would
// judge it (policy.CheckForLaunch).
type place struct {
	project, home, root string
	// grants are the folders this machine opens to the Architect's session
	// (config.toml's architect_grants, then its architect_reads), which its
	// settings render with.
	grants []config.Grant
	// studio is the project's studio on this machine, whose rules in force a
	// workspace is written with and a Builder's run is given (projectRules).
	studio vcs.Repo
}

// here is the place a clone's charter is checked at.
func (c Clone) here() place {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		home = filepath.Dir(c.root)
	}
	return place{project: c.Project, home: home, root: c.root, grants: c.grants, studio: c.studio}
}

// sampleDiffLimit stands for a diff limit in the renders of the check.
const sampleDiffLimit = 400

// renders is every Data a template is rendered with for the check: one of
// each shape a run renders with, for every Builder the charter registers,
// with the diff limit its runs have (its own, or the default), with none,
// and with a sample one (run.loadFiles sets the project, the prefix, the
// repo, and the Builder, and nothing else), and one with every field set. A
// branch of a template that only one of them takes is a branch only that
// render would find broken. A limit a ticket sets for one run is not among
// them.
func renders(project string, c *Contents) []templates.Data {
	full := templates.Data{
		Project: project, TicketPrefix: c.TicketPrefix, Repo: "repo",
		Builder: templates.Builder{Name: "builder", Kind: "code", Remote: "git@host:org/repo.git", Harness: "claudecode", Policy: "go", MaxDiffLines: sampleDiffLimit},
		Root:    "/root", Studio: "/root/studio", Workspace: "/root/workspace", Chief: "chief",
		Ticket: templates.Ticket{ID: c.TicketPrefix + "-0000000", Title: "title"},
	}
	all := []templates.Data{full}
	for _, name := range c.Builders.Names() {
		b := c.Builders[name]
		repo, err := vcs.RepoName(b.Remote)
		if err != nil {
			repo = "repo"
		}
		for _, limit := range []int{b.Limits.WithDefaults().MaxDiffLines, 0, sampleDiffLimit} {
			all = append(all, templates.Data{
				Project: project, TicketPrefix: c.TicketPrefix, Repo: repo,
				Builder: templates.Builder{Name: name, Kind: b.Kind, Remote: b.Remote, Harness: b.Harness, Policy: b.Policy, MaxDiffLines: limit},
			})
		}
	}
	if len(c.Builders) == 0 {
		// The shape a run would render with, for a Builder not yet registered.
		all = append(all, templates.Data{Project: project, TicketPrefix: c.TicketPrefix, Repo: "repo", Builder: full.Builder})
	}
	return all
}

// checkOverride holds one override to what reads it; launches is the
// launch's own judgement of a preset, with the charter's hooks.
func checkOverride(set templates.Set, name string, raw []byte, data []templates.Data, launches func(policy.Preset) error) error {
	if !utf8.Valid(raw) {
		return errors.New("it is not UTF-8 text")
	}
	switch name {
	case templates.BuilderFile:
		for _, d := range data {
			out, err := templates.BuilderInstructions(set, d)
			if err != nil {
				return err
			}
			if strings.TrimSpace(out) == "" {
				return fmt.Errorf("it renders to nothing for builder %s, and a Builder's session would start with no instructions", d.Builder.Name)
			}
		}
	case templates.TicketFile:
		// A Builder's run hands it over inside the ticket skill, as rendered
		// for that Builder: the text itself and each render are held to what
		// a skill's text may be.
		if err := skill.CheckText(string(raw)); err != nil {
			return fmt.Errorf("a Builder gets it as part of a skill's text, and %w", err)
		}
		for _, d := range data {
			out, err := templates.Render(set, name, d)
			if err != nil {
				return err
			}
			if strings.TrimSpace(string(out)) == "" {
				return errors.New("it renders to nothing")
			}
			if err := skill.CheckText(string(out)); err != nil {
				return fmt.Errorf("a Builder gets it as part of a skill's text, and rendered for builder %s %w", d.Builder.Name, err)
			}
		}
		// Its level-two headings are the sections preflight holds every
		// ticket's body to, as run.OpenStudio reads them.
		if _, err := templates.TicketSections(raw); err != nil {
			return err
		}
	case templates.SpecFile:
		for _, d := range data {
			if _, err := templates.Render(set, name, d); err != nil {
				return err
			}
		}
		if len(templates.SpecSections(raw)) == 0 {
			return errors.New("it has no level-two heading, so preflight would have no required section to check a spec for")
		}
		// Preflight and the sync hold every top-level item under these
		// headings of a living spec as a statement.
		if len(templates.StatementSections(raw)) == 0 {
			return errors.New("it shows no example statement under any level-two heading, a list item opening with its ID in bold alone, as - **EX-1** <the statement>, so preflight would read no heading of a living spec as one that holds statements")
		}
	case templates.RiskLevelsFile:
		if strings.TrimSpace(string(raw)) == "" {
			return errors.New("it is empty, and every Builder rates its files by it")
		}
	case templates.HooksFile:
		out, err := templates.Render(set, name, templates.Data{})
		if err != nil {
			return err
		}
		return policy.CheckHooks(out)
	case templates.BudgetsFile:
		_, err := templates.ParseBudgets(raw)
		return err
	default:
		preset, ok := templates.PresetName(name)
		if !ok {
			return errors.New("it is not a template a project may override")
		}
		p, err := policy.ParsePreset(preset, raw)
		if err != nil {
			return err
		}
		return launches(p)
	}
	return nil
}

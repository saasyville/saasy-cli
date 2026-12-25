package charter

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The rules a Builder's run is given, beside the Architect's in the workspace
// (defaultrules.go, projectrules.go): the same two sources, each rule by the
// roles it is written for, and only the Builders' here. They go into the run's
// own instructions, so no repository keeps a copy that could fall behind. What
// the charter's own architect/AGENTS.md holds counts for nothing here: that
// file is the Architect's, and a run never sees it.

// BuilderRules are the rules of one run, each group with its heading and its
// opening words before its rules: Default, saasy's default rules, and Project,
// the project's own, each "" where it has none to give; and Safety, saasy's
// safety rules, which nothing turns off. Commit is the studio's commit Project
// was read at, "" where this machine keeps none.
type BuilderRules struct {
	Default, Project, Safety string
	Commit                   string
}

// BuilderRules are the rules a run that starts now is given: the default rules
// by the charter's [rules] at the commit it was read at, and the project's
// rules in force on this machine. The error is a studioindex.UnknownRulesError
// where those are not known.
func (ch *Charter) BuilderRules(ctx context.Context) (BuilderRules, error) {
	project, commit, err := ch.where.projectRules(ctx)
	if err != nil {
		return BuilderRules{}, err
	}
	return builderRules(ch.Rules, project, commit)
}

// RulesCommit is the studio's commit BuilderRules reads the project's rules at
// now, "" where this machine keeps none and the project has none, and its
// error: what the daemon tells a sync of the studio by, which may mend what a
// run was refused for.
func (ch *Charter) RulesCommit(ctx context.Context) (string, error) {
	_, commit, err := ch.where.projectRules(ctx)
	return commit, err
}

// BuilderRulesAt are the rules a run was given that read the charter at
// charterCommit and the project's rules at rulesCommit, whatever either says
// now: a shadow is judged beside such a run, so it is told the same. saasy's
// own words are this saasy's. A commit that cannot be read on this machine is
// an error that names it, and for the studio's what mends it, by its cause.
func (ch *Charter) BuilderRulesAt(ctx context.Context, charterCommit, rulesCommit string) (BuilderRules, error) {
	rules, err := rulesTableAt(ctx, ch.repo, charterCommit)
	if err != nil {
		return BuilderRules{}, fmt.Errorf("which default rules the charter turned off at its commit %q cannot be read on this machine: %w", charterCommit, err)
	}
	var project []studioindex.Rule
	if err = errNoStudio; !ch.where.noStudio() {
		project, err = studioindex.RulesAt(ctx, ch.where.studio, rulesCommit)
	}
	if err != nil {
		return BuilderRules{}, fmt.Errorf("the project's rules at the studio's commit %q cannot be read on this machine: %w%s", rulesCommit, err, mendRulesAt(err, rulesCommit, ch.where.studio.Origin != ""))
	}
	return builderRules(rules, project, rulesCommit)
}

// errNoStudio is a project whose studio is no repository on this machine.
var errNoStudio = errors.New("the project's studio is no repository here")

// mendRulesAt is what mends err, for which the rules that commit of the studio
// holds could not be read, or that nothing does, as the sentences that follow
// it. A sync of the studio is offered only for a commit that is not here, where
// the studio has an origin to bring it from: it reads no older commit, and it
// is refused itself where git's folder is. origin is whether there is one.
func mendRulesAt(err error, commit string, origin bool) string {
	missing := (*vcs.MissingError)(nil)
	switch {
	case errors.Is(err, errNoStudio):
		return ". `saasy project add` sets the studio up"
	case errors.As(err, new(*vcs.OwnConfigError)):
		// The refusal ends with its own mend.
		return ""
	case errors.As(err, new(*studioindex.BrokenRulesError)), errors.As(err, new(*vcs.TreeBoundError)), errors.As(err, new(*vcs.TooLargeError)):
		return ". What a commit holds never changes, so nothing mends this, and no run can be given the rules of that commit"
	case errors.As(err, &missing) && missing.ID == commit && origin:
		return ". `saasy studio sync` brings the commit here once the machine that made it has pushed it to the studio's origin"
	case errors.As(err, &missing) && missing.ID == commit:
		return ". The studio has no origin that could bring the commit, so nothing mends this here"
	}
	return ". `saasy studio sync` does not mend this: mend what is named in the studio's folder"
}

// builderRules renders the Builders' rules: the default ones but those rules
// turns off, and project's, read at commit.
func builderRules(rules Rules, project []studioindex.Rule, commit string) (BuilderRules, error) {
	defaults, err := templates.DefaultRules(templates.RoleBuilder, studioLayout(), rules.Off)
	if err != nil {
		return BuilderRules{}, fmt.Errorf("the default rules of a Builder's run do not render: %w", err)
	}
	// No data: a Builder's safety rules name no folder of the machine.
	safety, err := templates.Safety(templates.RoleBuilder, templates.Data{})
	if err != nil {
		return BuilderRules{}, fmt.Errorf("the safety rules of a Builder's run do not render: %w", err)
	}
	return BuilderRules{
		Default: string(defaults), Project: string(projectRulesPart(project, templates.RoleBuilder, builderOpening, nil)), Safety: string(safety),
		Commit: commit,
	}, nil
}

// rulesTableAt is charter.toml's [rules] as commit holds it, and nothing else
// of the file: an older commit may hold what a newer saasy refuses elsewhere in
// it, which stopped nothing when a run read it. An ID there that is no default
// rule of this saasy's turns nothing off.
func rulesTableAt(ctx context.Context, repo vcs.Repo, commit string) (Rules, error) {
	top, err := repo.FolderAt(ctx, commit, "")
	if err != nil {
		return Rules{}, err
	}
	at := slices.IndexFunc(top, func(e vcs.Entry) bool { return e.Path == File })
	if at < 0 {
		return Rules{}, fmt.Errorf("it holds no %s", File)
	}
	raw, err := repo.Blob(ctx, top[at], maxFile)
	if err != nil {
		return Rules{}, err
	}
	var file struct {
		Rules Rules `toml:"rules"`
	}
	if _, err := toml.Decode(string(raw), &file); err != nil {
		// The reader quotes the file's text as it stands.
		return Rules{}, fmt.Errorf("its %s cannot be read: %s", File, cli.WrittenOut(err.Error()))
	}
	return file.Rules, nil
}

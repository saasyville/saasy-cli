package config

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Git is what project registration needs from the vcs package. Tests pass
// a recorder.
type Git interface {
	Clone(ctx context.Context, remote, dir string) error
	Init(ctx context.Context, dir string) error
}

// AddProjectOptions are the flags of `saasy project add`.
type AddProjectOptions struct {
	Name string
	// TicketPrefix for the project. Empty means the one a cloned charter
	// already holds, or DefaultTicketPrefix for a charter made here.
	TicketPrefix string
	// RecordsRemote, StudioRemote, and CharterRemote are cloned when set; an
	// empty remote means an empty local repo is initialised instead.
	RecordsRemote string
	StudioRemote  string
	CharterRemote string
}

// AddProjectResult reports what was created, for both output modes.
type AddProjectResult struct {
	Name          string `json:"name"`
	Dir           string `json:"dir"`
	Records       string `json:"records"`
	RecordsCloned bool   `json:"records_cloned"`
	Studio        string `json:"studio"`
	StudioCloned  bool   `json:"studio_cloned"`
	Charter       string `json:"charter"`
	CharterCloned bool   `json:"charter_cloned"`
	// TicketPrefix is the prefix the project's charter holds.
	TicketPrefix string `json:"ticket_prefix"`
	Workspace    string `json:"workspace"`
	Config       string `json:"config"`
	// Notes is what the workspace's instructions were written without, and
	// why: each of saasy's rules and the project's that the charter leaves
	// out.
	Notes []string `json:"notes,omitempty"`
	// Warning is what the workspace's rendering wanted the Chief to hear
	// without stopping the registration.
	Warning string `json:"warning,omitempty"`
}

// AddProject registers a project: creates projects/<name>/ with its records,
// studio, and charter repos (cloned or initialised), the fixed workspace
// directory with its link to the studio, and writes the config entry.
// On any failure once it starts making the directory, making one of its
// subfolders among them, the directory is removed again and the config is
// left untouched, so a retry starts clean.
func AddProject(ctx context.Context, root string, opts AddProjectOptions, git Git) (*AddProjectResult, error) {
	p := Paths{Root: root}
	if err := Writable(p); err != nil {
		return nil, err
	}
	cfg, err := Read(p)
	if err != nil {
		return nil, err
	}
	if err := validateProjectName(opts.Name); err != nil {
		return nil, err
	}
	if _, dup := cfg.Projects[opts.Name]; dup {
		return nil, fmt.Errorf("project %q is already registered in %s", opts.Name, p.Config())
	}
	if exists(p.Project(opts.Name)) {
		return nil, fmt.Errorf("%s exists but project %q is not in the config; move the directory away, or add the entry by hand if it is a valid layout", p.Project(opts.Name), opts.Name)
	}
	if opts.TicketPrefix != "" && !ticketPrefixRe.MatchString(opts.TicketPrefix) {
		return nil, fmt.Errorf("ticket prefix %q must be 2 to 8 lowercase letters or digits, starting with a letter", opts.TicketPrefix)
	}
	// A remote that is a folder on this machine is kept as an absolute path:
	// the config's remote and a clone's origin are held to each other by
	// every later command, wherever it is started from.
	for _, remote := range []*string{&opts.RecordsRemote, &opts.StudioRemote, &opts.CharterRemote} {
		if *remote, err = vcs.NormalizeRemote(*remote); err != nil {
			return nil, err
		}
	}

	res := &AddProjectResult{
		Name:      opts.Name,
		Dir:       p.Project(opts.Name),
		Records:   p.Records(opts.Name),
		Studio:    p.Studio(opts.Name),
		Charter:   p.Charter(opts.Name),
		Workspace: p.Workspace(opts.Name),
		Config:    p.Config(),
	}
	// From the first folder made on, undo the directory on failure, a
	// subfolder that cannot be made among them. It did not exist before this
	// call, so removing it cannot take anything of the user's.
	fail := func(err error) (*AddProjectResult, error) {
		_ = os.RemoveAll(p.Project(opts.Name))
		return nil, err
	}
	for _, dir := range p.projectDirs(opts.Name) {
		if _, err := mkdir(dir); err != nil {
			return fail(err)
		}
	}

	if err := setUpRepo(ctx, git, opts.RecordsRemote, p.Records(opts.Name), "records"); err != nil {
		return fail(err)
	}
	res.RecordsCloned = opts.RecordsRemote != ""
	if err := setUpRepo(ctx, git, opts.StudioRemote, p.Studio(opts.Name), "studio"); err != nil {
		return fail(err)
	}
	res.StudioCloned = opts.StudioRemote != ""
	if err := setUpRepo(ctx, git, opts.CharterRemote, p.Charter(opts.Name), "charter"); err != nil {
		return fail(err)
	}
	res.CharterCloned = opts.CharterRemote != ""
	// The charter's first commit, or the one its remote already holds. The
	// prefix is the charter's from here on.
	prefix := opts.TicketPrefix
	if charterSetup != nil {
		if prefix, err = charterSetup(ctx, root, opts.Name, opts.CharterRemote, opts.TicketPrefix); err != nil {
			return fail(fmt.Errorf("charter: %w", err))
		}
	} else if prefix == "" {
		prefix = DefaultTicketPrefix
	}
	res.TicketPrefix = prefix

	link := p.WorkspaceStudioLink(opts.Name)
	if err := os.Symlink(WorkspaceStudioTarget, link); err != nil {
		return fail(fmt.Errorf("linking %s to the studio: %w", link, err))
	}
	proj := Project{RecordsRemote: opts.RecordsRemote, StudioRemote: opts.StudioRemote, CharterRemote: opts.CharterRemote}
	if workspaceRenderer != nil {
		if res.Notes, res.Warning, err = workspaceRenderer(ctx, root, opts.Name, proj); err != nil {
			return fail(fmt.Errorf("rendering the workspace: %w", err))
		}
	}

	cfg.Projects[opts.Name] = proj
	if err := cfg.Validate(); err != nil {
		return fail(err)
	}
	if err := Save(p, cfg); err != nil {
		return fail(err)
	}
	return res, nil
}

// WorkspaceRenderer writes the Architect session's files for a new project
// from its charter's commit and its studio's rules, and the Architect's
// skills. The charter package registers itself here; proj is the project's
// entry, which the config does not yet hold when this is called: the clones
// are held to its remotes. notes is which rules the instructions were written
// without, and warning what did not stop the registration and the Chief
// should hear (a skill that was refused).
type WorkspaceRenderer func(ctx context.Context, root, project string, proj Project) (notes []string, warning string, err error)

var workspaceRenderer WorkspaceRenderer

// SetWorkspaceRenderer is called once from main wiring.
func SetWorkspaceRenderer(fn WorkspaceRenderer) { workspaceRenderer = fn }

// CharterSetup gives a new project's charter, already cloned or initialised
// at its place, its first commit: charter.toml with the ticket prefix and no
// Builders, committed as the Chief and pushed. A charter that came with a
// commit is taken as it is. prefix is the one asked for, or empty for the
// charter's own (or the default); the prefix the charter holds is returned.
// The charter package registers itself here, so config does not import it.
type CharterSetup func(ctx context.Context, root, project, remote, prefix string) (string, error)

var charterSetup CharterSetup

// SetCharterSetup is called once from main wiring.
func SetCharterSetup(fn CharterSetup) { charterSetup = fn }

func setUpRepo(ctx context.Context, git Git, remote, dir, what string) error {
	if remote != "" {
		if err := git.Clone(ctx, remote, dir); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		return nil
	}
	if err := git.Init(ctx, dir); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// ProjectFor picks the project a command acts on: the named one, or the
// only one registered when name is empty. The error lists the choices.
func ProjectFor(cfg *Config, name string) (string, Project, error) {
	if name != "" {
		p, ok := cfg.Projects[name]
		if !ok {
			return "", Project{}, fmt.Errorf("project %q is not registered; registered: %s", name, projectNames(cfg))
		}
		return name, p, nil
	}
	switch len(cfg.Projects) {
	case 0:
		return "", Project{}, fmt.Errorf("no projects registered; run: saasy project add <name>")
	case 1:
		for n, p := range cfg.Projects {
			return n, p, nil
		}
	}
	return "", Project{}, fmt.Errorf("several projects are registered (%s); pass --project", projectNames(cfg))
}

// ProjectNames lists the registered projects, sorted.
func (c *Config) ProjectNames() []string {
	names := make([]string, 0, len(c.Projects))
	for n := range c.Projects {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func projectNames(cfg *Config) string {
	names := cfg.ProjectNames()
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// ProjectInfo is one row of `saasy project list`.
type ProjectInfo struct {
	Name          string `json:"name"`
	Dir           string `json:"dir"`
	RecordsRemote string `json:"records_remote"`
	StudioRemote  string `json:"studio_remote"`
	CharterRemote string `json:"charter_remote"`
}

// ListProjects returns the registered projects sorted by name.
func ListProjects(root string) ([]ProjectInfo, error) {
	p := Paths{Root: root}
	cfg, err := Read(p)
	if err != nil {
		return nil, err
	}
	names := cfg.ProjectNames()
	out := make([]ProjectInfo, 0, len(names))
	for _, name := range names {
		proj := cfg.Projects[name]
		out = append(out, ProjectInfo{
			Name:          name,
			Dir:           p.Project(name),
			RecordsRemote: proj.RecordsRemote,
			StudioRemote:  proj.StudioRemote,
			CharterRemote: proj.CharterRemote,
		})
	}
	return out, nil
}

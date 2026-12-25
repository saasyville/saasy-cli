package charter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/skill"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/subagent"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
	"golang.org/x/sys/unix"
)

// The Architect's session runs in the project's workspace, and what it is
// told and allowed comes from the charter, so that it is the same on every
// machine and only the Chief changes it. saasy writes three files there from
// the charter's commit: AGENTS.md, the instructions; CLAUDE.md, whose whole
// content imports them, which is how the vendor reads AGENTS.md once any
// CLAUDE.md exists; and the vendor's settings, rendered from the charter's
// template with what is this machine's own (the paths, the grants, which the
// built-in names none of) and held to the floor
// (policy.CheckArchitectSettings) before anything is written. The charter
// holds the project's own version of the first and the third under
// architect/; the binary's is used where it has none. After the
// instructions, whichever they are, AGENTS.md carries saasy's default rules,
// but those the charter turns off or its own instructions hold
// (defaultrules.go); then the project's own rules for the Architect, from the
// studio's commit this machine last synced, but those its own instructions
// hold (projectrules.go); then saasy's safety rules, rendered with this
// machine's paths; then, where the charter's own instructions follow an older
// version of the built-in ones, a notice of the update (instructions.go).
// saasy's rules come from the binary alone. Beside the three files saasy
// installs the Architect's skills and the studio's subagents, each subagent
// with the same safety rules after its body.
//
// Rendered files are output: the session cannot write them (the floor), and
// a change is made in the charter, or in the studio's rules, and is the
// Chief's to put in force. They are written by the commands that change the
// charter (init, sync, apply) and by project add, and AGENTS.md alone by
// studio sync, which puts the project's rules in force; never by run.

// importLine is the whole of the workspace's CLAUDE.md.
const importLine = "@" + policy.WorkspaceInstructions + "\n"

// architectData is the Data the Architect's files render with on this
// machine: the paths, the actor of the process that renders (machineData),
// the grants, the floor, and the built-in defaults arch carries. The home
// folder is the one the check judges the read floor from.
func architectData(where place, prefix string, arch Architect) (templates.Data, error) {
	p := config.Paths{Root: where.root}
	project := where.project
	// The machine's other projects are closed to this one's session, whole:
	// a config that is there and does not load refuses the render, since a
	// floor without them would be a weaker one than the machine's; a machine
	// with no config has no projects to close.
	cfg, err := machineConfig(p)
	if err != nil {
		return templates.Data{}, fmt.Errorf("the machine's projects, for the floor: %w", err)
	}
	floor, err := policy.ArchitectFloor(p, project, cfg.ProjectNames(), cfg.Credentials(p), where.grants...)
	if err != nil {
		return templates.Data{}, err
	}
	defaults, err := policy.ArchitectDefaults(arch.DropDefaults, arch.DenyCommands)
	if err != nil {
		return templates.Data{}, err
	}
	data := machineData(where)
	data.TicketPrefix, data.Floor, data.Defaults = prefix, floor, defaults
	return data, nil
}

// machineData is the part of the Architect's Data that is this machine's
// alone and reads nothing of the charter: the project, its paths, the actor
// of the process that renders (config.Actor: the Chief's handle at a
// terminal, and inside the Architect's session the session's, `architect` on
// saasy's built-in settings), the home folder, and the grants, the reads not
// among them. The records the session writes are its own clone: a template
// that opens .Records to writing opens the clone, and the machine's records
// are on the floor.
func machineData(where place) templates.Data {
	p := config.Paths{Root: where.root}
	project := where.project
	return templates.Data{
		Project: project,
		Root:    where.root, Studio: p.Studio(project), Workspace: p.Workspace(project),
		Charter: p.Charter(project), Records: p.ArchitectRecords(project), DaemonRecords: p.Records(project),
		Chief: config.Actor(), Home: where.home,
		Grants: grantedFolders(where.grants, false),
	}
}

// grantedFolders are the folders of grants as the config names them: the
// reads where readOnly, the grants that open writes otherwise.
func grantedFolders(grants []config.Grant, readOnly bool) []string {
	folders := []string{}
	for _, g := range grants {
		if g.ReadOnly == readOnly {
			folders = append(folders, g.Folder)
		}
	}
	return folders
}

// safetyRules are saasy's safety rules as this machine renders them for the
// project, from the binary alone and with this machine's paths: the one
// render the workspace's AGENTS.md and every subagent saasy installs carry,
// so that the texts are the same.
func safetyRules(where place) ([]byte, error) {
	return templates.Safety(templates.RoleArchitect, machineData(where))
}

// workspaceFiles are the three files as they would be written on this
// machine from the charter's files: AGENTS.md, CLAUDE.md, and the settings,
// each checked. files are the charter's files by path (a commit's, or the
// folder's).
type workspaceFiles struct {
	instructions, settings []byte
	// defaultRules is which of saasy's default rules AGENTS.md is written
	// without, and why, projectRules which of the project's, and sizeWarning
	// what is said of the file past instructionsLimit, "" within it.
	defaultRules DefaultRules
	projectRules ProjectRules
	sizeWarning  string
	// safety are the safety rules AGENTS.md carries near its end, which each
	// subagent saasy installs carries after its body.
	safety []byte
	// fromCharter says for each whether the charter supplied it.
	instructionsFromCharter, settingsFromCharter bool
	// unexamined are the paths the check of the settings could not look at
	// from here, each compared as written alone (policy.CheckArchitectSettings).
	unexamined []string
	// leftOut are the groups of saasy's defaults the charter keeps and the
	// settings do not carry whole (policy.DefaultsLeftOut): a note.
	leftOut []string
}

// renderWorkspace is renderWithRules with none of the project's rules: what
// the charter and this machine alone make of the workspace.
func renderWorkspace(where place, prefix string, arch Architect, rules Rules, files map[string][]byte) (workspaceFiles, []string) {
	return renderWithRules(where, prefix, arch, rules, nil, files)
}

// renderWithRules renders and checks the Architect's files, with the
// settings' defaults arch carries, saasy's default rules but those rules
// turns off, and project, the project's own rules, of either but those the
// charter's own instructions hold. Each problem names the charter file it is
// with, as checkOverrides does, and is written out here, where they are
// collected (writtenOut): WriteWorkspace and WorkspaceDiffers print them as
// they are, and the template engine's error quotes the file's text raw.
func renderWithRules(where place, prefix string, arch Architect, rules Rules, project []studioindex.Rule, files map[string][]byte) (out workspaceFiles, problems []string) {
	defer func() { problems = writtenOut(problems) }()
	data, err := architectData(where, prefix, arch)
	if err != nil {
		return out, []string{fmt.Sprintf("the Architect's files cannot be rendered on this machine: %v", err)}
	}
	raw, own := files[ArchitectInstructions]
	if own {
		out.instructions, out.instructionsFromCharter = raw, true
		if err := checkInstructions(raw); err != nil {
			problems = append(problems, fmt.Sprintf("%s cannot be used: %v", ArchitectInstructions, err))
		}
	} else if out.instructions, err = BuiltinInstructions(where.project); err != nil {
		problems = append(problems, fmt.Sprintf("the built-in %s does not render: %v", policy.WorkspaceInstructions, err))
	}
	// After the instructions, whichever they are, come the default rules, the
	// project's own, the safety rules, and the notice of an update that waits,
	// all but the project's from the binary. The charter's own file may leave
	// out a default rule and a rule of the project's, and its [rules] a
	// default rule; nothing leaves out a safety rule.
	if out.defaultRules, err = defaultRulesOf(rules, raw); err != nil {
		problems = append(problems, fmt.Sprintf("saasy's own rules cannot be read: %v", err))
	}
	defaults, err := templates.DefaultRules(templates.RoleArchitect, studioLayout(), out.defaultRules.leftOut())
	if err != nil {
		problems = append(problems, fmt.Sprintf("the default rules of %s do not render: %v", policy.WorkspaceInstructions, err))
	}
	safety, err := safetyRules(where)
	if err != nil {
		problems = append(problems, fmt.Sprintf("the safety rules of %s do not render: %v", policy.WorkspaceInstructions, err))
	}
	out.safety = safety
	standing, err := standingOf(own, arch)
	if err != nil {
		problems = append(problems, fmt.Sprintf("the version of saasy's built-in instructions cannot be read: %v", err))
	}
	out.projectRules = projectRulesOf(project, heldRules(raw))
	ours := projectRulesPart(project, templates.RoleArchitect, architectOpening, out.projectRules.Held)
	out.instructions = instructionsFile(out.instructions, defaults, ours, safety, []byte(standing.notice()))
	out.sizeWarning = sizeWarning(len(out.instructions), shortens{own: own, project: len(ours) > 0, defaults: len(defaults) > 0}, out.defaultRules.Held)
	raw, own = files[ArchitectSettings]
	if own {
		out.settingsFromCharter = true
		if !utf8.Valid(raw) {
			return out, append(problems, ArchitectSettings+" cannot be used: it is not UTF-8 text")
		}
	} else if raw, _, err = templates.Read(templates.Set{}, "workspace/claudecode/settings.json"+templates.Suffix); err != nil {
		return out, append(problems, err.Error())
	}
	out.settings, err = renderSettings(raw, data)
	if err == nil {
		out.unexamined, err = policy.CheckArchitectSettings(out.settings, data.Floor, data.Home)
	}
	if err == nil {
		out.leftOut, err = policy.DefaultsLeftOut(out.settings, arch.DropDefaults)
	}
	if err != nil {
		name := "the built-in settings template"
		if own {
			name = ArchitectSettings
		}
		problems = append(problems, fmt.Sprintf("%s cannot be used: %v", name, err))
	}
	return out, problems
}

// renderSettings renders a settings template's text with data. The text is
// the charter's or the binary's; it is rendered as a template of that name
// so that an error names it.
func renderSettings(raw []byte, data templates.Data) ([]byte, error) {
	return templates.RenderText(ArchitectSettings, raw, data)
}

// checkInstructions holds the charter's AGENTS.md to what the session loads:
// text, and not empty. No size refuses it, since a project's own way of
// working is as long as it is: the finished file is warned of past
// instructionsLimit.
func checkInstructions(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("it is not UTF-8 text")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("it is empty, and the Architect's session would start with no instructions")
	}
	return nil
}

// render is the workspace whole as this machine writes it, and as it compares
// one: from the charter's commit, with the project's rules in force here
// (projectRules), without which there is none to write or to compare.
func (ch *Charter) render(ctx context.Context) (workspaceFiles, []string, error) {
	project, _, err := ch.where.projectRules(ctx)
	if err != nil {
		return workspaceFiles{}, nil, err
	}
	return ch.renderWith(ctx, project)
}

// renderWith reads the Architect's two files at the commit and renders the
// workspace from them on this machine, with project, the project's rules
// (renderWithRules).
func (ch *Charter) renderWith(ctx context.Context, project []studioindex.Rule) (workspaceFiles, []string, error) {
	files := map[string][]byte{}
	for _, path := range []string{ArchitectInstructions, ArchitectSettings} {
		raw, found, err := ch.ReadFile(ctx, path, maxFile)
		if err != nil {
			return workspaceFiles{}, nil, fmt.Errorf("the charter of project %s: %s: %w", ch.Project, path, err)
		}
		if found {
			files[path] = raw
		}
	}
	rendered, problems := renderWithRules(ch.where, ch.TicketPrefix, ch.Architect, ch.Rules, project, files)
	return rendered, problems, nil
}

// Settings are the workspace's settings file as the charter's commit renders
// it on this machine, held to the floor: the bytes WriteWorkspace writes and
// WorkspaceDiffers compares, which `saasy architect` and `saasy pin set
// --untested` prove the harness loads whole. No rule of the project's is in
// them, so none is read.
func (ch *Charter) Settings(ctx context.Context) ([]byte, error) {
	rendered, problems, err := ch.renderWith(ctx, nil)
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		return nil, &CheckError{Project: ch.Project, What: "its commit " + short(ch.Commit) + ", for the workspace", Problems: problems, Fix: "Nothing was started."}
	}
	return rendered.settings, nil
}

// WorkspaceResult says what WriteWorkspace wrote, or WriteInstructions, whose
// result says nothing of the skills, the subagents, or the records.
type WorkspaceResult struct {
	// Written are the files written, by their paths.
	Written []string `json:"written"`
	// FromCharter names the files the charter supplied its own version of,
	// by their paths in the charter.
	FromCharter []string `json:"from_charter"`
	// DefaultRules is which of saasy's default rules AGENTS.md was written
	// without, and why, ProjectRules which of the project's own, and
	// SizeWarning what is said of that file where it is longer than Codex
	// reads.
	DefaultRules DefaultRules `json:"default_rules"`
	ProjectRules ProjectRules `json:"project_rules"`
	SizeWarning  string       `json:"size_warning,omitempty"`
	// Skills is what installing the Architect's skills did; SkillsWarning
	// says why they were not installed, when a skill in the studio was
	// refused. The three files are written either way: a skill the session
	// drafted wrong must not stop the charter's commands.
	Skills        *skill.InstallResult `json:"skills,omitempty"`
	SkillsWarning string               `json:"skills_warning,omitempty"`
	// Subagents is what installing the studio's subagents did;
	// SubagentsWarning says why none was installed, when the studio's were
	// refused or the install could not be made (SubagentsWarning). The three
	// files are written either way.
	Subagents        *subagent.InstallResult `json:"subagents,omitempty"`
	SubagentsWarning string                  `json:"subagents_warning,omitempty"`
	// Records is the session's records clone when this call made it;
	// RecordsWarning says why it could not be made. The files are written
	// either way, and the session's ticket commands say what to do until the
	// clone is there.
	Records        string `json:"records,omitempty"`
	RecordsWarning string `json:"records_warning,omitempty"`
}

// WriteWorkspace writes the Architect's three files into the project's
// workspace from the charter's commit, and installs the Architect's skills
// and the studio's subagents beside them. Whatever is at a name is taken
// away first: a link there is replaced, never written through, and the files
// are written through the workspace opened as a root, so a link planted on
// the way cannot carry a write elsewhere. Nothing is written when the
// settings fall below the floor; the check at Open has already refused such
// a charter, so this is the second look, on the same code.
func (ch *Charter) WriteWorkspace(ctx context.Context) (*WorkspaceResult, error) {
	w, err := ch.openWorkspace(ctx)
	if err != nil {
		return nil, err
	}
	defer w.root.Close()
	p := config.Paths{Root: ch.where.root}
	workspace, root, rendered, res := w.folder, w.root, w.rendered, w.res
	if err := w.writeInstructions(); err != nil {
		return nil, err
	}
	if err := w.write(policy.WorkspaceImport, []byte(importLine)); err != nil {
		return nil, err
	}
	// The vendor's folder must be a plain folder of the workspace: a link
	// there would put the settings wherever it pointed.
	settingsDir, err := safefs.OpenDir(root, policy.WorkspaceSettingsDir, true)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; the vendor's settings folder must be a plain folder", filepath.Join(workspace, policy.WorkspaceSettingsDir), err)
	}
	defer settingsDir.Close()
	settingsName := filepath.Base(policy.WorkspaceSettings)
	if err := settingsDir.RemoveAll(settingsName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", filepath.Join(workspace, policy.WorkspaceSettings), err)
	}
	if err := safefs.Create(settingsDir, settingsName, rendered.settings, 0o600); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(workspace, policy.WorkspaceSettings), err)
	}
	res.Written = append(res.Written, filepath.Join(workspace, policy.WorkspaceSettings))
	if rendered.settingsFromCharter {
		res.FromCharter = append(res.FromCharter, ArchitectSettings)
	}
	// The session's records clone, when it is missing: made by the commands
	// that write the Architect's side, which this is the one place of.
	cfg, err := machineConfig(p)
	if err != nil {
		return nil, fmt.Errorf("the machine's config, for the Architect's records: %w", err)
	}
	made, err := ensureArchitectRecords(ctx, p, ch.Project, cfg.Projects[ch.Project].RecordsRemote)
	switch {
	case err != nil:
		res.RecordsWarning = fmt.Sprintf("the Architect's records clone was not made: %v", err)
	case made:
		res.Records = p.ArchitectRecords(ch.Project)
	}
	// The Architect's skills, the built-in ones and the studio's, so that a
	// saasy upgraded since the last studio sync has its skills in place. A
	// skill the studio holds that the parser refuses is the Architect's own
	// to mend; it is a warning here, as it is for studio sync, and the
	// workspace's copies stay as they were.
	skills, err := InstallArchitectSkills(p, ch.Project)
	if err != nil {
		res.SkillsWarning = fmt.Sprintf("the Architect's skills were not installed into the workspace: %v", err)
	} else {
		res.Skills = skills
	}
	// The studio's subagents beside them, each with the safety rules AGENTS.md
	// was just written with. A definition the studio holds that the parser
	// refuses is the Architect's own to mend, a warning as a skill's is; the
	// definitions saasy installed before are taken out then.
	res.Subagents, err = installSubagents(p, ch.Project, rendered.safety)
	res.SubagentsWarning = SubagentsWarning(res.Subagents, err)
	return res, nil
}

// WriteInstructions writes the workspace's AGENTS.md alone, as WriteWorkspace
// writes it, from the commit the clone is on and the project's rules in force
// here: what `studio sync` does once it has put a commit's rules in force. The
// other files, which no rule of the project's is in, are left as they are.
// Nothing is written where the charter does not open or any of the three
// files does not render: every error but a HalfWrittenError has left the file
// as it was.
func (c Clone) WriteInstructions(ctx context.Context) (*WorkspaceResult, error) {
	ch, err := c.Quiet().Open(ctx)
	if err != nil {
		return nil, err
	}
	w, err := ch.openWorkspace(ctx)
	if err != nil {
		return nil, err
	}
	defer w.root.Close()
	if err := w.writeInstructions(); err != nil {
		return nil, &HalfWrittenError{Err: err}
	}
	return w.res, nil
}

// HalfWrittenError is a write of the workspace's AGENTS.md that stopped after
// it had begun to take the old file away: the file may be missing or cut
// short.
type HalfWrittenError struct{ Err error }

func (e *HalfWrittenError) Error() string { return e.Err.Error() }

func (e *HalfWrittenError) Unwrap() error { return e.Err }

// workspaceWriter is a write of a workspace under way: what is written, the
// workspace's folder opened as a root, and the result so far.
type workspaceWriter struct {
	rendered workspaceFiles
	folder   string
	root     *os.Root
	res      *WorkspaceResult
}

// openWorkspace renders the workspace and opens its folder to write it, the
// caller closing the root. A render with a problem opens nothing.
func (ch *Charter) openWorkspace(ctx context.Context) (*workspaceWriter, error) {
	rendered, problems, err := ch.render(ctx)
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		return nil, &CheckError{Project: ch.Project, What: "its commit " + short(ch.Commit) + ", for the workspace", Problems: problems, Fix: "Nothing was written into the workspace."}
	}
	folder := config.Paths{Root: ch.where.root}.Workspace(ch.Project)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	return &workspaceWriter{rendered: rendered, folder: folder, root: root, res: &WorkspaceResult{Written: []string{}, FromCharter: []string{},
		DefaultRules: rendered.defaultRules, ProjectRules: rendered.projectRules, SizeWarning: rendered.sizeWarning}}, nil
}

// writeInstructions writes AGENTS.md.
func (w *workspaceWriter) writeInstructions() error {
	if err := w.write(policy.WorkspaceInstructions, w.rendered.instructions); err != nil {
		return err
	}
	if w.rendered.instructionsFromCharter {
		w.res.FromCharter = append(w.res.FromCharter, ArchitectInstructions)
	}
	return nil
}

// write writes a file at the workspace's top. Whatever is at the name goes: a
// file, a link, or a folder with anything in it; RemoveAll works inside the
// root and follows no link.
func (w *workspaceWriter) write(name string, content []byte) error {
	if err := w.root.RemoveAll(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: %w", filepath.Join(w.folder, name), err)
	}
	if err := safefs.Create(w.root, name, content, 0o644); err != nil {
		return fmt.Errorf("%s: %w", filepath.Join(w.folder, name), err)
	}
	w.res.Written = append(w.res.Written, filepath.Join(w.folder, name))
	return nil
}

// installSubagents installs the project's studio's subagents into its
// workspace, each with safety after its body (subagent.Install).
func installSubagents(p config.Paths, project string, safety []byte) (*subagent.InstallResult, error) {
	return subagent.Install(p.Studio(project), p.Workspace(project), safety)
}

// InstallSubagents installs the studio's subagents into the workspace, each
// with the safety rules as this machine renders them: `studio sync`'s install,
// which reads nothing of the charter, as its skills' install does not.
func (c Clone) InstallSubagents() (*subagent.InstallResult, error) {
	safety, err := safetyRules(c.here())
	if err != nil {
		return nil, fmt.Errorf("the safety rules do not render: %w", err)
	}
	return installSubagents(config.Paths{Root: c.root}, c.Project, safety)
}

// SubagentsWarning is what a command says of an install of the studio's
// subagents that installed none, every name and path in it written out: why
// the studio's were refused, after which none of saasy's is in the workspace,
// or what stopped the install. "" when they were installed.
func SubagentsWarning(res *subagent.InstallResult, err error) string {
	switch {
	case err != nil:
		return cli.WrittenOut("the studio's subagents were not installed into the workspace: " + err.Error())
	case res != nil && res.Refused != "":
		return "the studio's subagents were refused, and saasy took every one it had installed out of the workspace: " + res.Refused + ". Mend the definition in the studio's " + config.StudioSubagentsDir + "/ folder, and sync again"
	}
	return ""
}

// machineConfig is the machine's config, or an empty one with no projects when
// the file is not there; a file that is there and does not load is the error
// it is, never read as no projects, which would leave the other projects off
// the floor. It is read as `charter init` reads it, since that command renders
// the workspace of a project whose config still holds the keys it is about to
// move into the charter.
func machineConfig(p config.Paths) (*config.Config, error) {
	for _, path := range []string{p.Config(), p.OldConfig()} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return config.ReadForInit(p)
		}
	}
	return config.Default(), nil
}

// ensureArchitectRecords makes the project's Architect records clone when it
// is missing and the machine's records are a repository: cloned from the
// records folder with no hard links, its one remote that folder, never pushed,
// and started at the commit the folder knows its origin to hold (recordsRemote
// names one), since the folder's own branch may hold a claim whose push is not
// settled. It reports whether it made one. Nothing is done to a clone that is
// there, whatever it holds: it is the session's.
//
// The session can write the project's folder, so nothing here goes by a
// path a link could redirect while it runs: the architect folder is opened
// by its name with no link followed and held as a handle; the clone is made
// in a staging folder under the runs' folder, which the floor closes to the
// session; and it is moved to its name between the two handles, so neither
// end is looked up again.
func ensureArchitectRecords(ctx context.Context, p config.Paths, project, recordsRemote string) (bool, error) {
	records := p.Records(project)
	if _, err := os.Lstat(filepath.Join(records, ".git")); err != nil {
		// No records to clone: a project whose records are not a repository
		// has no daemon to take from a clone either.
		return false, nil
	}
	archPath := p.Architect(project)
	if err := os.Mkdir(archPath, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return false, err
	}
	archFd, err := unix.Open(archPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false, fmt.Errorf("%s is not a plain folder (a link is refused): %w", archPath, err)
	}
	defer unix.Close(archFd)
	cloneName := filepath.Base(p.ArchitectRecords(project))
	var st unix.Stat_t
	err = unix.Fstatat(archFd, cloneName, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case err == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR:
		if err := unix.Fstatat(archFd, cloneName+"/.git", &st, unix.AT_SYMLINK_NOFOLLOW); err == nil {
			return false, nil
		}
		return false, fmt.Errorf("%s is there and is not a repository; move it away", p.ArchitectRecords(project))
	case err == nil:
		return false, fmt.Errorf("%s is there and is not a folder; move it away", p.ArchitectRecords(project))
	case !errors.Is(err, fs.ErrNotExist):
		return false, fmt.Errorf("%s: %w", p.ArchitectRecords(project), err)
	}
	if err := os.MkdirAll(p.Runs(), 0o755); err != nil {
		return false, err
	}
	staged, err := os.MkdirTemp(p.Runs(), ".architect-records-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(staged)
	if err := vcs.CloneNoLocal(ctx, records, staged); err != nil {
		return false, err
	}
	if recordsRemote != "" {
		folder := vcs.Repo{Dir: records, Name: config.Actor(), Email: config.Actor() + "@" + config.Machine(), Held: true, Origin: recordsRemote}
		origin, err := folder.OriginHead(ctx)
		if err != nil {
			return false, fmt.Errorf("reading what the records folder knows its origin to hold: %w", err)
		}
		if origin != "" {
			if err := vcs.PutBranchAt(ctx, staged, vcs.RecordsBranch, origin); err != nil {
				return false, err
			}
		}
	}
	runsFd, err := unix.Open(p.Runs(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false, fmt.Errorf("%s: %w", p.Runs(), err)
	}
	defer unix.Close(runsFd)
	if err := unix.Renameat(runsFd, filepath.Base(staged), archFd, cloneName); err != nil {
		return false, fmt.Errorf("moving the new clone to %s: %w", p.ArchitectRecords(project), err)
	}
	return true, nil
}

// WorkspaceState is how the workspace stands against the charter's commit on
// this machine, for status. Differs lists the written files that are not what
// the commit gives: one that is missing, that is not a plain file, or whose
// bytes differ, and the vendor's folder when it is not a plain folder.
// Unreadable lists the files this process was not allowed to open, which it
// cannot compare: the Architect's own session runs under the vendor's read
// fence, which covers the settings file saasy writes, so `charter status`
// run from there is told nothing about it, and says so rather than call it a
// difference. VendorLocal is the vendor's own local settings file when one is
// there: not a difference, since saasy never writes it, but named, since the
// rules it holds are nobody's charter. Unexamined are the paths the check of
// the settings could not look at from here, the read floor's among them
// when it runs in that session, each compared with the folders the settings
// name as written alone. DefaultsLeftOut names each group of saasy's
// defaults charter.toml keeps that the settings do not carry whole: a note,
// since a charter's own template may leave a default out. DefaultRules,
// ProjectRules, and SizeWarning are of AGENTS.md as the commit and the
// project's rules in force give it, whatever the workspace holds: which
// default rules and which of the project's it is written without, and what
// is said of its size.
//
// The subagents saasy installed are compared too (subagent.Compare): a
// definition its manifest lists that is missing, not a plain file, or not
// what the manifest's fields and body render to with this machine's safety
// rules, and a manifest that is a link, not a plain file, or does not parse,
// are in Differs. SubagentsRefused is the refusal the last install
// recorded, and SubagentsUnlisted the files in the agents folder saasy did
// not write: each named, neither a difference.
type WorkspaceState struct {
	Differs           []string
	Unreadable        []string
	VendorLocal       string
	Unexamined        []string
	DefaultsLeftOut   []string
	DefaultRules      DefaultRules
	ProjectRules      ProjectRules
	SizeWarning       string
	SubagentsRefused  string
	SubagentsUnlisted []string
}

// WorkspaceDiffers compares the workspace with the charter's commit and the
// project's rules in force here, as a sync would write it; where those are
// not known the error is a studioindex.UnknownRulesError. The files are read
// as plain files, since the workspace is the session's folder.
func (ch *Charter) WorkspaceDiffers(ctx context.Context) (WorkspaceState, error) {
	var state WorkspaceState
	rendered, problems, err := ch.render(ctx)
	if err != nil {
		return state, err
	}
	if len(problems) > 0 {
		return state, errors.New(strings.Join(problems, "; "))
	}
	state.Unexamined, state.DefaultsLeftOut = rendered.unexamined, rendered.leftOut
	state.DefaultRules, state.ProjectRules, state.SizeWarning = rendered.defaultRules, rendered.projectRules, rendered.sizeWarning
	workspace := config.Paths{Root: ch.where.root}.Workspace(ch.Project)
	for name, want := range map[string][]byte{
		policy.WorkspaceInstructions: rendered.instructions,
		policy.WorkspaceImport:       []byte(importLine),
		policy.WorkspaceSettings:     rendered.settings,
	} {
		path := filepath.Join(workspace, filepath.FromSlash(name))
		got, err := safefs.Read(path, maxFile)
		switch {
		case errors.Is(err, fs.ErrPermission):
			state.Unreadable = append(state.Unreadable, path)
		case err != nil || !bytes.Equal(got, want):
			state.Differs = append(state.Differs, path)
		}
	}
	// The vendor's folder as a link would have the settings read from
	// wherever it points, matching or not; the writer refuses it, and so
	// does this.
	settingsDir := filepath.Join(workspace, policy.WorkspaceSettingsDir)
	if info, err := os.Lstat(settingsDir); err != nil || !info.IsDir() {
		state.Differs = append(state.Differs, settingsDir)
	} else {
		// The subagents, against what saasy's manifest says it installed, never
		// against the studio, whose unsynced drafts are the Architect's.
		agents, err := subagent.Compare(workspace, rendered.safety)
		if err != nil {
			return state, err
		}
		state.Differs = append(state.Differs, agents.Differs...)
		state.Unreadable = append(state.Unreadable, agents.Unreadable...)
		state.SubagentsRefused, state.SubagentsUnlisted = agents.Refused, agents.Unlisted
	}
	sort.Strings(state.Differs)
	sort.Strings(state.Unreadable)
	local := filepath.Join(settingsDir, "settings.local.json")
	if _, err := os.Lstat(local); err == nil {
		state.VendorLocal = local
	}
	return state, nil
}

// InstallArchitectSkills writes the Architect's skills into the project's
// workspace: the built-in ones from the binary and the studio's
// `skills/architect` and `skills/shared`. The built-in ones are written into a
// folder made for the call and read from there, so that they are never read
// from a copy a person could edit; the folder is removed before this returns.
// The ticket template is not put into the ticket skill here: the Architect's
// session asks saasy for a template.
func InstallArchitectSkills(p config.Paths, project string) (*skill.InstallResult, error) {
	builtin, err := os.MkdirTemp("", "saasy-skills-")
	if err != nil {
		return nil, fmt.Errorf("installing the Architect's skills: %w", err)
	}
	defer os.RemoveAll(builtin)
	if err := templates.WriteSkills(builtin, nil); err != nil {
		return nil, fmt.Errorf("installing the Architect's skills: %w", err)
	}
	return skill.Install(p.SkillDirs(builtin, project, config.RoleArchitect), p.Workspace(project), config.WorkspaceSkillsDir)
}

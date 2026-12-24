package charter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// starting fills what a charter saasy writes must hold and the caller left
// out: threat_level 5, the [architect] pointing to the Architect's entry,
// and the roster turning on saasy's starting entries
// (config.SaasyvilleEntries) and the entry of each Builder's table.
func starting(want *Contents) *Roster {
	if want.ThreatLevel == 0 {
		want.ThreatLevel = MaxThreatLevel
	}
	if want.Architect.Model == "" && want.Architect.Effort == "" {
		want.Architect.Model, want.Architect.Effort = "claude-opus-5-6", "xhigh"
	}
	keys := []config.Key{want.Architect.Key()}
	for _, name := range want.Builders.Names() {
		keys = append(keys, want.Builders[name].Key())
	}
	return StartingRoster(DayOf(rosterToday()), keys...)
}

// ensure gives the clone a charter.toml when the commit it is on has none,
// or when it has no commit: want is written into the folder, with the roster
// starting gives it, checked, and committed as the Chief. A commit that
// already holds a charter.toml is taken as it is, checked, and want is not
// looked at. created says which happened. The guard has run, and the caller
// has pulled.
func (c Clone) ensure(ctx context.Context, want *Contents, message string) (ch *Charter, created bool, err error) {
	head, err := c.repo.Head(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if head != "" {
		got, err := c.checkCommit(ctx, head)
		if err != nil {
			return nil, false, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
		// Whatever is at the name, a link included: read says what is wrong
		// with it, with the rest of the check.
		if _, found := got.entries[File]; found {
			ch, err := c.read(ctx)
			return ch, false, err
		}
	}
	if want == nil {
		return nil, false, fmt.Errorf("the charter of project %s, at %s, holds no %s, and this machine's config holds no ticket_prefix or builders to write one from. Write %s there by hand, with schema_version = %d and a ticket_prefix, and run `saasy charter sync`", c.Project, c.Dir, File, File, SchemaVersion)
	}
	roster := starting(want)
	if err := want.check(); err != nil {
		return nil, false, fmt.Errorf("what would be written into the charter of project %s is not a valid charter: %w", c.Project, err)
	}
	raw, err := want.Encode()
	if err != nil {
		return nil, false, err
	}
	rosterRaw, err := roster.Encode()
	if err != nil {
		return nil, false, err
	}
	for name, content := range map[string][]byte{File: raw, RosterFile: rosterRaw} {
		if err := c.writeFile(name, content); err != nil {
			return nil, false, fmt.Errorf("writing %s into the charter of project %s: %w", name, c.Project, err)
		}
	}
	if _, err := c.commit(ctx, message, head); err != nil {
		return nil, false, err
	}
	ch, err = c.read(ctx)
	return ch, true, err
}

// writeFile writes one file at the top of the clone's folder. Whatever is at
// the name is taken away first: a link there is replaced, never written
// through.
func (c Clone) writeFile(name string, content []byte) error {
	root, err := os.OpenRoot(c.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return safefs.Create(root, name, content, 0o644)
}

// pushNew pushes the commit ensure read or made, and is an error when the
// push does not go through: the caller is setting a charter up, and one that
// origin does not have is not set up.
func (c Clone) pushNew(ctx context.Context, commit string) (pushed bool, err error) {
	if c.Remote == "" {
		return false, nil
	}
	origin, err := vcs.RemoteHead(ctx, c.Remote, Branch)
	if err != nil {
		return false, fmt.Errorf("the charter of project %s is committed in %s and was not pushed to its origin (%v)", c.Project, c.Dir, err)
	}
	var res SyncResult
	if err := c.push(ctx, &res, origin, commit); err != nil {
		return false, fmt.Errorf("the charter of project %s is committed in %s, and the push to its origin stopped: %w", c.Project, c.Dir, err)
	}
	if res.PushWarning != "" {
		return false, fmt.Errorf("the charter of project %s is committed in %s and was not pushed to its origin (%v)", c.Project, c.Dir, res.pushErr)
	}
	return res.Pushed, nil
}

// Setup is config.CharterSetup: the first commit of a new project's charter,
// which `saasy project add` has just cloned or initialised.
func Setup(ctx context.Context, root, project, remote, prefix string) (string, error) {
	c := At(config.Paths{Root: root}, project, config.Project{CharterRemote: remote})
	if err := c.guard(ctx); err != nil {
		return "", err
	}
	want := &Contents{SchemaVersion: SchemaVersion, TicketPrefix: prefix, Builders: config.Builders{}}
	if want.TicketPrefix == "" {
		want.TicketPrefix = config.DefaultTicketPrefix
	}
	ch, created, err := c.ensure(ctx, want, "charter: "+File+" written by `saasy project add` on "+config.Machine())
	if err != nil {
		return "", err
	}
	if !created && prefix != "" && ch.TicketPrefix != prefix {
		return "", fmt.Errorf("the charter at %s already holds ticket_prefix %q, and --ticket-prefix asks for %q. A project has one prefix on every machine: leave the flag out to take the charter's", remote, ch.TicketPrefix, prefix)
	}
	if created {
		if _, err := c.pushNew(ctx, ch.Commit); err != nil {
			return "", err
		}
	}
	return ch.TicketPrefix, nil
}

// RenderWorkspace is config.WorkspaceRenderer: the workspace of a project
// `saasy project add` is about to register, written from its charter's first
// commit, which Setup has made or taken, and from the project's rules at the
// commit its studio was cloned at, which is kept as the one last synced here.
// An error leaves the project out of the config, so none names a command that
// needs it there.
func RenderWorkspace(ctx context.Context, root, project string, proj config.Project) (notes []string, warning string, err error) {
	ch, err := At(config.Paths{Root: root}, project, proj).Open(ctx)
	if err != nil {
		return nil, "", err
	}
	if err := ch.where.keepCloned(ctx); err != nil {
		return nil, "", err
	}
	res, err := ch.WriteWorkspace(ctx)
	if broken := (*studioindex.UnknownRulesError)(nil); errors.As(err, &broken) && broken.SyncMends {
		return nil, "", fmt.Errorf("%w. The project is not registered here, so mend its rules on a machine that has it, sync the studio there, and add it here again", broken.Cause)
	}
	if err != nil {
		return nil, "", err
	}
	notes, warnings := res.RulesSaid()
	for _, w := range []string{res.SkillsWarning, res.SubagentsWarning} {
		if w != "" {
			warnings = append(warnings, w)
		}
	}
	return notes, strings.Join(warnings, "; "), nil
}

// InitOptions are the flags of `saasy charter init`.
type InitOptions struct {
	// Project is the project, "" for the only one registered.
	Project string
	// Remote is the charter's remote, "" for the one the config names, or
	// for a charter that is local only.
	Remote string
}

// InitResult is what `saasy charter init` did.
type InitResult struct {
	Project string `json:"project"`
	Charter string `json:"charter"`
	Remote  string `json:"remote"`
	// Cloned is true when the clone was made here from the remote, Made when
	// a local repo was initialised.
	Cloned bool `json:"cloned"`
	Made   bool `json:"made"`
	// Wrote is true when charter.toml was written from the config and
	// committed; otherwise the charter that was there was taken.
	Wrote  bool   `json:"wrote"`
	Commit string `json:"commit"`
	Pushed bool   `json:"pushed"`
	// ConfigRewritten is true when config.toml was rewritten without the
	// keys that moved, or with the charter's remote.
	ConfigRewritten bool     `json:"config_rewritten"`
	TicketPrefix    string   `json:"ticket_prefix"`
	Builders        []string `json:"builders"`
	// Workspace is what was written into the workspace from the charter.
	Workspace *WorkspaceResult `json:"workspace,omitempty"`
}

// Init gives a project that was registered before the charter existed its
// charter: it makes or clones the charter, writes charter.toml from the
// ticket_prefix and builders the config holds, commits as the Chief, pushes,
// and rewrites the config without the two keys and with the charter's
// remote. Where the remote already holds a charter, that one is taken, and
// what the config holds must equal it.
//
// Each step looks at what is there before it acts, so the command can be run
// again after a failure at any point, and a run that finds everything done
// changes nothing. The config is rewritten last: until the charter is
// committed and pushed, the config still holds what it was written from.
func Init(ctx context.Context, p config.Paths, opts InitOptions) (InitResult, error) {
	var res InitResult
	cfg, err := config.ReadForInit(p)
	if err != nil {
		return res, err
	}
	name, proj, err := config.ProjectFor(cfg, opts.Project)
	if err != nil {
		return res, err
	}
	// A remote that is a folder on this machine is kept as an absolute path.
	if opts.Remote, err = vcs.NormalizeRemote(opts.Remote); err != nil {
		return res, err
	}
	remote := proj.CharterRemote
	if opts.Remote != "" {
		if remote != "" && remote != opts.Remote {
			// Named where it was read, its old place while only that holds it.
			where, err := config.Locate(p)
			if err != nil {
				return res, err
			}
			return res, fmt.Errorf("project %s's charter remote is %s in %s, and --remote names %s; change the config by hand if the charter has moved", name, remote, where, opts.Remote)
		}
		remote = opts.Remote
	}
	// The config is rewritten last, into its own folder: a config still at its
	// old place is refused before anything is done.
	rewrite := proj.Legacy() || proj.CharterRemote != remote
	if rewrite {
		if err := config.Writable(p); err != nil {
			return res, err
		}
	}
	// The machine's grants and reads come along, and the studio's remote: the
	// workspace is written from this clone, and renders with them, and with
	// the project's rules, as every later command does.
	c := At(p, name, config.Project{CharterRemote: remote, StudioRemote: proj.StudioRemote, ArchitectGrants: proj.ArchitectGrants, ArchitectReads: proj.ArchitectReads})
	res.Project, res.Charter, res.Remote = name, c.Dir, remote
	var want *Contents
	if proj.Legacy() {
		want = &Contents{SchemaVersion: SchemaVersion, TicketPrefix: proj.LegacyTicketPrefix, Builders: proj.LegacyBuilders}
		if want.Builders == nil {
			want.Builders = config.Builders{}
		}
	}

	// The clone.
	if _, err := os.Lstat(filepath.Join(c.Dir, ".git")); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(c.Dir); err == nil {
			return res, fmt.Errorf("%s exists and is not a git repository; move it away, and run `saasy charter init` again", c.Dir)
		}
		if remote != "" {
			if err := vcs.Clone(ctx, remote, c.Dir); err != nil {
				return res, err
			}
			res.Cloned = true
		} else {
			if err := vcs.Init(ctx, c.Dir); err != nil {
				return res, err
			}
			res.Made = true
		}
	} else if err != nil {
		return res, err
	}
	if err := c.guard(ctx); err != nil {
		return res, err
	}
	// saasy fetches from and pushes to the URL it is given here, and later
	// the one the config names: a clone that was made with no origin is
	// given none, so a failure further down leaves nothing in it that the
	// config does not name.
	if _, err := c.pull(ctx); err != nil {
		return res, err
	}

	// Its charter.toml.
	ch, created, err := c.ensure(ctx, want, "charter: "+File+" written by `saasy charter init` from the config of "+config.Machine())
	if err != nil {
		return res, err
	}
	res.Wrote, res.Commit, res.TicketPrefix, res.Builders = created, ch.Commit, ch.TicketPrefix, ch.Builders.Names()
	if !created && want != nil {
		held := &Contents{TicketPrefix: ch.TicketPrefix, Builders: ch.Builders}
		if diff := differences(want, held); len(diff) > 0 {
			return res, fmt.Errorf("the charter of project %s already holds a %s, and what this machine's config holds differs from it:\n  %s\nNothing was changed. The charter is what every machine follows. If it is right, remove ticket_prefix and the builders tables of project %s from %s by hand and run this again. If the config is right, change the charter on a machine that already follows it (edit %s there, then `saasy charter sync`) and run this again", name, File, strings.Join(diff, "\n  "), name, p.Config(), File)
		}
	}
	if res.Pushed, err = c.pushNew(ctx, ch.Commit); err != nil {
		return res, fmt.Errorf("%w. The config was left as it was; run `saasy charter init` again once the push can go through", err)
	}

	done := landed{project: name, commit: ch.Commit, made: created, remote: remote != "", atOrigin: remote != ""}

	// The config, last.
	if rewrite {
		cfg.Projects[name] = config.Project{RecordsRemote: proj.RecordsRemote, StudioRemote: proj.StudioRemote, CharterRemote: remote, ArchitectGrants: proj.ArchitectGrants, ArchitectReads: proj.ArchitectReads}
		err := cfg.Validate()
		if err == nil {
			err = config.Save(p, cfg)
		}
		if err != nil {
			return res, fmt.Errorf("%s; this machine's config could not be rewritten to follow it: %w. Once that is mended, run `saasy charter init` again, which goes on from there", done, err)
		}
		res.ConfigRewritten, done.rewrote = true, true
	}
	// The workspace, from the commit the charter is on.
	if res.Workspace, err = ch.WriteWorkspace(ctx); err != nil {
		return res, done.stopped(err)
	}
	return res, nil
}

package charter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Branch is the branch of a charter saasy reads. A clone on another branch,
// or on a commit and no branch, is refused: which commit counts would
// otherwise depend on what somebody last checked out.
const Branch = "main"

// syncTimeout bounds one fetch or one push of a charter: a remote that does
// not answer is given up on.
var syncTimeout = 2 * time.Minute

// Clone is a project's charter clone on this machine.
type Clone struct {
	Project string
	// Dir is the clone's folder (config.Paths.Charter).
	Dir string
	// Remote is the URL the machine's config names for the charter, "" for a
	// charter that is local only.
	Remote string
	repo   vcs.Repo
	// root is the config root the clone sits under: what a launch on this
	// machine would run from, which the check of a preset judges against.
	root string
	// grants are this machine's architect_grants for the project, then its
	// architect_reads (config.Project.Grants), which the Architect's settings
	// render with (workspace.go) and its session is launched with
	// (SessionFolders).
	grants []config.Grant
	// studio is the project's studio on this machine, which a workspace and a
	// Builder's run take the project's own rules from (projectrules.go,
	// builderrules.go).
	studio vcs.Repo
	// quiet keeps the roster's warnings unsaid at a read (Quiet).
	quiet bool
}

// Quiet is the clone, read without saying the roster's warnings: for a
// command that shows one key of the charter, and not the charter's state.
func (c Clone) Quiet() Clone {
	c.quiet = true
	return c
}

// At names the charter clone of a registered project. Commits made through
// it are the Chief's: the person running saasy, on this machine.
func At(p config.Paths, project string, proj config.Project) Clone {
	actor, machine := config.Actor(), config.Machine()
	dir := p.Charter(project)
	return Clone{
		Project: project, Dir: dir, Remote: proj.CharterRemote, root: p.Root, grants: proj.Grants(),
		studio: vcs.Repo{Dir: p.Studio(project), Name: actor, Email: actor + "@" + machine, Held: true, Origin: proj.StudioRemote},
		repo: vcs.Repo{
			Dir: dir, Name: actor, Email: actor + "@" + machine, Branch: Branch, Timeout: syncTimeout,
			Held: true, Origin: proj.CharterRemote,
		},
	}
}

// Charter is a project's charter as one commit holds it. Everything a
// command takes from the charter it takes from one Charter, so no command
// sees two versions of it.
type Charter struct {
	Project string
	// Dir is the clone the commit was read from.
	Dir string
	// Commit is the commit that was read.
	Commit string
	// TicketPrefix and Builders are what charter.toml holds at the commit.
	TicketPrefix string
	Builders     config.Builders
	// Architect is charter.toml's [architect], which the Architect's files
	// render with, and Rules its [rules], the default rules of saasy's that
	// the project turns off.
	Architect Architect
	Rules     Rules
	// ThreatLevel is charter.toml's threat_level, and Tags its project's own
	// tag words.
	ThreatLevel int
	Tags        config.ProjectTags
	// ShadowUsageMax is charter.toml's shadow_usage_max, its default where
	// left out (Contents.ShadowUsage), and ShadowBatches its [[shadow_batch]]
	// tables, outside which no shadow is owed.
	ShadowUsageMax int
	ShadowBatches  []ShadowBatch
	// AfterHours are the jobs of charter.toml's [[after_hours]] tables, in the
	// file's order; none for a charter that has nothing done after hours.
	AfterHours []Job
	// PrivateWords are charter.toml's private_words, which the leak scan
	// refuses in public text, and OldIDForms its old_id_forms, which turns on
	// the scan's old numbered forms.
	PrivateWords []string
	OldIDForms   bool
	// Mirror is charter.toml's [mirror], empty for a charter that publishes
	// nothing.
	Mirror Mirror
	// Reviewer is charter.toml's [reviewer], empty for a charter that names
	// no reviewer App.
	Reviewer Reviewer
	// MergeQueue is charter.toml's [merge_queue], empty for a charter that
	// names nobody whose approval counts.
	MergeQueue MergeQueue
	// Roster is roster.toml at the commit, every table's entry in it, and
	// Warnings what the load warned of, the roster's and charter.toml's own
	// (Contents.warnings), each said once at the read too.
	Roster   *Roster
	Warnings []string
	// Templates are the templates the project overrides, as templates/ holds
	// them at the commit, each held to what its reader needs. Every template
	// a command reads it reads through this Set, so an override and the rest
	// of the charter are of one commit.
	Templates templates.Set
	// Uncommitted are the paths of the clone's folder that differ from the
	// commit, which saasy goes by: they are named so that a person is told.
	// saasy publish alone reads charter.toml from the folder, its [mirror] and
	// Builders, to learn which secret to read before git starts, and refuses
	// where the file's private_words, ticket_prefix, old_id_forms, or
	// [mirror] differ from the commit's, or the commit's Builder is on
	// another host.
	Uncommitted []string

	repo vcs.Repo
	// entries are the commit's files by path, each with the ID its bytes are
	// held to when they are read.
	entries map[string]vcs.Entry
	// where is the machine the charter was read on, for the Architect's
	// files (workspace.go) and a run's rules (builderrules.go).
	where place
}

// ReadFile reads one file of the charter as its commit holds it: a regular
// file of at most max bytes, held to the ID the commit's tree gives it.
// found is false when the commit has no such path.
func (ch *Charter) ReadFile(ctx context.Context, path string, max int64) (content []byte, found bool, err error) {
	e, ok := ch.entries[path]
	if !ok {
		return nil, false, nil
	}
	content, err = ch.repo.Blob(ctx, e, max)
	return content, err == nil, err
}

// Warning is the one line a command that only reads the charter says when
// its folder holds changes nobody committed, or "" when there are none: what
// saasy publish refuses of them is said as the Uncommitted field says it.
func (ch *Charter) Warning() string {
	if len(ch.Uncommitted) == 0 {
		return ""
	}
	return fmt.Sprintf("the charter of project %s has uncommitted changes (%s), and saasy goes by its commit, %s: only saasy publish reads charter.toml as a file, refusing where its private_words, ticket_prefix, old_id_forms, or [mirror] differ from the commit's, or the commit's Builder is on another host. `saasy charter sync` checks them, commits them, and pushes them", ch.Project, paths(ch.Uncommitted), short(ch.Commit))
}

// CheckError is the refusal of a charter that does not check.
type CheckError struct {
	Project string
	// What was checked: the commit, or the files on disk.
	What     string
	Problems []string
	// Fix says what to do about it.
	Fix string
}

func (e *CheckError) Error() string {
	return fmt.Sprintf("the charter of project %s does not check (%s):\n  %s\n%s", e.Project, e.What, strings.Join(e.Problems, "\n  "), e.Fix)
}

// guard is what comes before any other git call in the clone. The clone must
// be there. Its own git config must hold nothing saasy does not expect, and
// its index no repository inside it (vcs.Repo.Guard). Its git folder must hold
// no attributes file: one there has git store and check out a file in another
// form than the folder holds it in, with no key in the config. And it must be
// on the branch saasy reads.
func (c Clone) guard(ctx context.Context) error {
	if _, err := os.Lstat(filepath.Join(c.Dir, ".git")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("project %s has no charter at %s. `saasy charter init --project %s` makes one, or clones it from the remote the config names", c.Project, c.Dir, c.Project)
		}
		return fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if err := c.repo.Guard(ctx); err != nil {
		return fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	attributes := filepath.Join(c.Dir, ".git", "info", "attributes")
	if info, err := os.Lstat(attributes); err == nil && (!info.Mode().IsRegular() || info.Size() > 0) {
		return fmt.Errorf("the charter of project %s: its git folder holds an attributes file, %s, and a charter's clone has none: attributes there make git hold a file in another form than the folder does, so what is on disk and what a commit holds would differ. If you did not put it there yourself, read it before anything else; then remove it", c.Project, attributes)
	}
	branch, err := c.repo.CurrentBranch(ctx)
	if err != nil {
		return fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if branch == Branch {
		return nil
	}
	back := fmt.Sprintf("Put the clone back with `git -C %s checkout %s`; where the remote's own branch has another name, rename it to %s on the remote", c.Dir, Branch, Branch)
	if branch == "" {
		return fmt.Errorf("the charter of project %s is on a commit and no branch, and saasy reads a charter from its branch %s and no other. %s", c.Project, Branch, back)
	}
	// A clone with no commit yet is on whatever branch a clone of an empty
	// remote was given: whoever writes its first commit names the branch
	// (commit). There is nothing to read from it either way.
	head, err := c.repo.Head(ctx)
	if err != nil {
		return fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if head == "" {
		return nil
	}
	return fmt.Errorf("the charter of project %s is on branch %s, and saasy reads a charter from its branch %s and no other. %s", c.Project, printable(branch), Branch, back)
}

// Open reads the charter at the commit its clone is on. It fetches nothing
// and changes nothing. A clone with no commit, and a commit that does not
// check, are refused.
func (c Clone) Open(ctx context.Context) (*Charter, error) {
	if err := c.guard(ctx); err != nil {
		return nil, err
	}
	return c.read(ctx)
}

// read is Open after the guard.
func (c Clone) read(ctx context.Context) (*Charter, error) {
	head, err := c.repo.Head(ctx)
	if err != nil {
		return nil, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if head == "" {
		return nil, fmt.Errorf("the charter of project %s, at %s, has no commit, and a charter is read from its commit. `saasy charter init --project %s` writes its first one", c.Project, c.Dir, c.Project)
	}
	got, err := c.checkCommit(ctx, head)
	if err != nil {
		return nil, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if len(got.problems) > 0 {
		return nil, &CheckError{
			Project: c.Project, What: "its commit " + short(head), Problems: got.problems,
			Fix: fmt.Sprintf("Nothing is read from a charter that does not check. Mend the files in %s and run `saasy charter sync`; `saasy charter status` lists what is wrong on disk as well.", c.Dir) + got.blocks,
		}
	}
	uncommitted, err := c.uncommitted(ctx, got)
	if err != nil {
		return nil, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	// The load's warnings, the roster's and charter.toml's own, at every load
	// but a quiet one, each once a command, and each naming its project, so
	// that two projects' alike are each said.
	warnings := ofProject(c.Project, got.warnings)
	if !c.quiet {
		sayOnce(warnings)
	}
	return &Charter{
		ShadowUsageMax: got.contents.ShadowUsage(), ShadowBatches: got.contents.ShadowBatches, AfterHours: got.contents.Jobs(), PrivateWords: got.contents.PrivateWords, OldIDForms: got.contents.OldIDForms, Mirror: got.contents.Mirror, Reviewer: got.contents.Reviewer, MergeQueue: got.contents.MergeQueue,
		Project: c.Project, Dir: c.Dir, Commit: head,
		TicketPrefix: got.contents.TicketPrefix, Builders: got.contents.Builders, Architect: got.contents.Architect, Rules: got.contents.Rules,
		ThreatLevel: got.contents.ThreatLevel, Tags: got.contents.Tags, Roster: got.roster, Warnings: warnings,
		Templates:   got.templates,
		Uncommitted: uncommitted, repo: c.repo, entries: got.entries, where: c.here(),
	}, nil
}

// Placement is a ticket's place among the tiers, as the one lookup finds it
// (Place): the entry it runs as, with its tier; its Builder table's tags, each
// as its word; Tiers, the tier of each Builder on the ticket's Builder's
// repository (the repository's key, vcs.RepoKey, one however its remote is
// spelled) whose table's entry takes work, by the Builder's name, which the
// shadow rule reads whole; KeptForShadowing, those of them kept for shadowing,
// whom the tier rule does not count, since no task is ever addressed to one;
// and Top, the highest tier of the others, the Builders that take tasks, which
// says whether the repository has a Builder a ticket at its level can go to at
// all. The Builders on other repositories are not counted.
type Placement struct {
	Entry            Entry
	Tags             []string
	Top              int
	Tiers            map[string]int
	KeptForShadowing map[string]bool
}

// Reaching are the Builders of the placement's repository that take tasks,
// none kept for shadowing, whose tables' entries are at level's tier or above,
// sorted.
func (p Placement) Reaching(level int) []string {
	var at []string
	for name, tier := range p.Tiers {
		if tier >= level && !p.KeptForShadowing[name] {
			at = append(at, name)
		}
	}
	slices.Sort(at)
	return at
}

// Place is the one lookup of a ticket's entry, for every check that needs it
// (filing, scheduling, an update, preflight, and the claim): its Builder's
// table with the ticket's --model or --effort laid over it, held to the roster
// as a table is, and found there with its tier. A Builder the charter does not
// register, and an entry the roster refuses, are errors that name it.
func (ch *Charter) Place(builder, model, effort string) (Placement, error) {
	b, ok := ch.Builders[builder]
	if !ok {
		return Placement{}, fmt.Errorf("builder %q is not registered in the charter of project %s (%s)", builder, ch.Project, ch.Builders.Described())
	}
	k := b.Key()
	if model != "" {
		k.Model = model
	}
	if effort != "" {
		k.Effort = effort
	}
	if err := ch.Roster.Takes(k); err != nil {
		return Placement{}, err
	}
	e, _ := ch.Roster.Find(k)
	tags, err := ch.Tags.Canonical(b.Tags)
	if err != nil {
		return Placement{}, fmt.Errorf("builder %q: %w", builder, err)
	}
	// The repository's Builders alone: a Builder at a ticket's level on
	// another repository cannot take it, and neither can one kept for
	// shadowing, which a shadow's mark may still name.
	p := Placement{Entry: e, Tags: tags, Tiers: map[string]int{}, KeptForShadowing: map[string]bool{}}
	for _, name := range ch.Builders.OnRepository(builder) {
		other := ch.Builders[name]
		e, ok := ch.Roster.Find(other.Key())
		switch {
		case !ok || !e.takes():
		case other.KeptForShadowing:
			p.Tiers[name], p.KeptForShadowing[name] = e.Tier, true
		default:
			p.Top, p.Tiers[name] = max(p.Top, e.Tier), e.Tier
		}
	}
	return p, nil
}

// said are the roster's warnings this process has said: a command that opens
// a charter more than once, or several, says each once.
var said = struct {
	sync.Mutex
	lines map[string]bool
}{lines: map[string]bool{}}

// ofProject are the roster's warnings of project, each led by its name.
func ofProject(project string, warnings []string) []string {
	out := make([]string, 0, len(warnings))
	for _, w := range warnings {
		out = append(out, "project "+project+": "+w)
	}
	return out
}

// sayOnce logs each warning this process has not said yet.
func sayOnce(warnings []string) {
	said.Lock()
	defer said.Unlock()
	for _, w := range warnings {
		if !said.lines[w] {
			said.lines[w] = true
			slog.Warn(w)
		}
	}
}

// ArchitectEntry is the Architect's entry in the roster, which the charter's
// check found there, active, and not retired.
func (ch *Charter) ArchitectEntry() (Entry, bool) { return ch.Roster.Find(ch.Architect.Key()) }

// uncommitted lists the paths in which the clone's folder is not the commit
// that was checked (differing).
func (c Clone) uncommitted(ctx context.Context, commit checked) ([]string, error) {
	disk, err := c.checkDisk()
	if err != nil {
		return nil, err
	}
	return c.differing(ctx, commit, disk)
}

// pulled is what a pull did.
type pulled struct {
	// HasRemote is false for a charter with no origin: there was nothing to
	// pull.
	HasRemote bool
	// Updated is true when the clone moved forward, From and To the commits.
	Updated  bool
	From, To string
	// Origin is the commit origin's branch is on, "" when origin has none.
	Origin string
	// Ahead counts the commits the clone has that origin does not, as git
	// counts them. What must not be bent rests on Level, not on this.
	Ahead int
}

// Level reports whether the clone is on the very commit origin's branch is
// on: the two IDs are the same. A charter with no origin is not level with
// anything.
func (p pulled) Level() bool { return p.HasRemote && p.To != "" && p.To == p.Origin }

// pull fetches origin and moves the clone forward to its commit, and never
// merges: a merge nobody read would be a rule nobody chose. A clone that is
// ahead is left as it is. A clone that has diverged is an error, and so is a
// fetch that fails: the caller is one that must not go on with a charter it
// could not bring up to date. The guard has run.
//
// Which commit origin's branch is on is asked of origin itself, at the URL
// the machine's config names (vcs.RemoteHead). Nothing in the clone's git
// folder is taken for origin's word.
func (c Clone) pull(ctx context.Context) (pulled, error) {
	var res pulled
	if c.Remote == "" {
		return res, nil
	}
	res.HasRemote = true
	origin, err := vcs.RemoteHead(ctx, c.Remote, Branch)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s could not be fetched from its origin: %w", c.Project, err)
	}
	if err := c.repo.Fetch(ctx); err != nil {
		return res, fmt.Errorf("the charter of project %s could not be fetched from its origin: %w", c.Project, err)
	}
	if origin != "" {
		if has, err := c.repo.Has(ctx, origin); err != nil || !has {
			return res, fmt.Errorf("the charter of project %s: origin's %s is at %s, and the fetch did not bring that commit into the clone (%v)", c.Project, Branch, short(origin), err)
		}
	}
	st, err := c.repo.Standing(ctx, origin)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	res.From, res.To, res.Origin, res.Ahead = st.Head, st.Head, st.Origin, st.Ahead
	switch {
	case st.Diverged():
		return res, fmt.Errorf("the charter of project %s has diverged from its origin: the clone is at %s with %d commit(s) origin does not have, and origin's %s is at %s with %d commit(s) that are not here. saasy never merges a charter: a merge nobody read would be a rule nobody chose. `saasy charter status` lists the commits that are only here. Settle it in %s by hand, with a rebase onto origin's commit or a reset to it", c.Project, short(st.Head), st.Ahead, Branch, short(st.Origin), st.Behind, c.Dir)
	case st.Behind > 0:
		if st.Head == "" {
			if err := c.repo.StartOnBranch(ctx); err != nil {
				return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
			}
		}
		if err := c.repo.FastForwardTo(ctx, st.Origin); err != nil {
			return res, fmt.Errorf("the charter of project %s could not be moved forward to origin's commit %s: %w. A file changed in %s that origin changed too stops it: `saasy charter status` lists what differs there", c.Project, short(st.Origin), err, c.Dir)
		}
		// Where the move arrived is read, not taken from what was asked for.
		head, err := c.repo.Head(ctx)
		if err != nil {
			return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
		if head != st.Origin {
			return res, fmt.Errorf("the charter of project %s was moved forward and is at %s, not at origin's commit %s: look at the clone's git folder before anything else", c.Project, short(head), short(st.Origin))
		}
		res.Updated, res.To = true, head
	}
	return res, nil
}

// OpenForRun is Open for a command that starts a run: the charter is fetched
// and moved forward to origin's commit first, and the run is refused when the
// fetch fails, when the clone has diverged, when its folder holds uncommitted
// changes, and when it holds a commit origin does not have. No run then uses a
// rule that is stale, that nobody committed, or that origin, where only the
// Chief pushes, has not been given. With every object read held to its ID,
// what the run reads under origin's commit is what origin holds under it.
func (c Clone) OpenForRun(ctx context.Context) (*Charter, error) {
	// One process at a time moves the clone and reads it (lock.go).
	release, err := c.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := c.guard(ctx); err != nil {
		return nil, err
	}
	dirty := func(uncommitted []string) error {
		return fmt.Errorf("the charter of project %s has uncommitted changes (%s), and no run is started while it does: the run would follow the committed charter while the folder says something else. `saasy charter sync` checks them, commits them, and pushes them; putting the files in %s back as the commit has them drops them", c.Project, paths(uncommitted), c.Dir)
	}
	// Before the pull: a file changed on disk can stop the move forward, and
	// the refusal that names the paths is the one that helps.
	if head, err := c.repo.Head(ctx); err != nil {
		return nil, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	} else if head != "" {
		got, err := c.checkCommit(ctx, head)
		if err != nil {
			return nil, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
		uncommitted, err := c.uncommitted(ctx, got)
		if err != nil {
			return nil, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
		if len(uncommitted) > 0 {
			return nil, dirty(uncommitted)
		}
	}
	res, err := c.pull(ctx)
	if err != nil {
		return nil, fmt.Errorf("no run is started: %w", err)
	}
	// By the two commit IDs, and by nothing git counts: with an origin, the
	// run's charter is the very commit origin's branch is on, or there is no
	// run.
	if res.HasRemote && res.To != "" && !res.Level() {
		return nil, fmt.Errorf("the charter of project %s is at %s, and its origin's %s is at %s: the clone has %d commit(s) its origin does not have, and no run is started on a charter origin has not been given. `saasy charter sync` lists them and shows what they change, and pushes nothing until it is told to", c.Project, short(res.To), Branch, orNone(res.Origin), res.Ahead)
	}
	ch, err := c.read(ctx)
	if err != nil {
		return nil, err
	}
	if res.HasRemote && ch.Commit != res.Origin {
		return nil, fmt.Errorf("no run is started: the charter of project %s was read at %s, and its origin is at %s; the clone moved while the command ran", c.Project, short(ch.Commit), short(res.Origin))
	}
	if len(ch.Uncommitted) > 0 {
		return nil, dirty(ch.Uncommitted)
	}
	return ch, nil
}

func orNone(commit string) string {
	if commit == "" {
		return "no commit"
	}
	return short(commit)
}

// BuilderFor picks the Builder a command acts on, and opens the charter it
// is registered in. With a project it looks only there; without one it
// opens the charter of every project and wants exactly one match, since the
// same name may be registered in several. The error lists the choices.
func BuilderFor(ctx context.Context, p config.Paths, cfg *config.Config, project, name string) (*Charter, config.Builder, error) {
	if project != "" {
		proj, ok := cfg.Projects[project]
		if !ok {
			return nil, config.Builder{}, fmt.Errorf("project %q is not registered; registered: %s", project, described(cfg.ProjectNames()))
		}
		ch, err := At(p, project, proj).Open(ctx)
		if err != nil {
			return nil, config.Builder{}, err
		}
		b, ok := ch.Builders[name]
		if !ok {
			return nil, config.Builder{}, fmt.Errorf("builder %q is not registered in the charter of project %s; registered there: %s", name, project, ch.Builders.Described())
		}
		return ch, b, nil
	}
	var in []string
	var found *Charter
	for _, pname := range cfg.ProjectNames() {
		ch, err := At(p, pname, cfg.Projects[pname]).Open(ctx)
		if err != nil {
			return nil, config.Builder{}, fmt.Errorf("looking for builder %q in every project: %w. Pass --project to look in one", name, err)
		}
		if _, ok := ch.Builders[name]; ok {
			in = append(in, pname)
			found = ch
		}
	}
	switch len(in) {
	case 0:
		return nil, config.Builder{}, fmt.Errorf("builder %q is not registered in any project; add it as [builders.%s] in the project's charter.toml and run `saasy charter sync`", name, name)
	case 1:
		return found, found.Builders[name], nil
	}
	return nil, config.Builder{}, fmt.Errorf("builder %q is registered in several projects (%s); pass --project", name, strings.Join(in, ", "))
}

func described(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// paths lists up to a handful of paths for a message.
func paths(list []string) string {
	const most = 8
	shown := make([]string, 0, most)
	for i, p := range list {
		if i == most {
			shown = append(shown, fmt.Sprintf("and %d more", len(list)-most))
			break
		}
		shown = append(shown, printable(p))
	}
	return strings.Join(shown, ", ")
}

func short(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}

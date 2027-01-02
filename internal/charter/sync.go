package charter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The words Status.Standing uses for where a clone stands against its
// origin.
const (
	StandingLevel      = "level"
	StandingAhead      = "ahead"
	StandingBehind     = "behind"
	StandingDiverged   = "diverged"
	StandingNotFetched = "not fetched"
	StandingNoOrigin   = "no origin"
)

// maxUnpushedListed bounds the commits a report or a refusal lists.
const maxUnpushedListed = 20

// Status is what `saasy charter status` reports. It is a report: it holds
// what was found, whatever that is.
type Status struct {
	Project string `json:"project"`
	Charter string `json:"charter"`
	Remote  string `json:"remote"`
	// Commit is the commit the clone is on, "" when it has none.
	Commit string `json:"commit"`
	// Standing is where the clone stands against its origin, which was asked
	// for the commit its branch is on; Ahead and Behind count commits. When
	// origin could not be asked, it is "not fetched" and nothing is counted.
	Standing     string `json:"standing"`
	Ahead        int    `json:"ahead"`
	Behind       int    `json:"behind"`
	FetchWarning string `json:"fetch_warning,omitempty"`
	// Unpushed are the commits the clone has that origin does not, newest
	// first: who made each, when, and its subject, as the commit says them.
	Unpushed []vcs.Unpushed `json:"unpushed"`
	// Uncommitted are the paths in which the folder is not the commit.
	Uncommitted []string `json:"uncommitted"`
	// Problems is everything the check found: in the clone itself, in its
	// commit, and in the files on disk where they differ from the commit;
	// one of saasy's own folders of the Architect's session that would refuse
	// its start (SessionFolders); and the project's rules in force where this
	// machine does not know them (studioindex.UnknownRulesError), the
	// workspace then compared with nothing.
	Problems []string `json:"problems"`
	// TicketPrefix and Builders are what the commit holds, when it checks.
	TicketPrefix string   `json:"ticket_prefix,omitempty"`
	Builders     []string `json:"builders"`
	// Workspace lists the workspace files that are not what the commit gives
	// on this machine, the subagents saasy installed and its list of them
	// among them: edited by hand, missing, or not a plain file.
	// `saasy charter sync` writes them again. Unreadable lists the ones this
	// process was not allowed to open, so not compared (the Architect's
	// session's read fence covers the settings file): named, not a difference.
	// VendorLocal is the vendor's own local settings file when one is there:
	// named, not a difference.
	Workspace   []string `json:"workspace"`
	Unreadable  []string `json:"unreadable"`
	VendorLocal string   `json:"vendor_local,omitempty"`
	// SubagentsRefused is why the last install of the studio's subagents was
	// refused, as it recorded it, and SubagentsUnlisted the files in the
	// workspace's agents folder that saasy did not write, which the harness
	// loads all the same: each named, neither a difference.
	SubagentsRefused  string   `json:"subagents_refused,omitempty"`
	SubagentsUnlisted []string `json:"subagents_unlisted"`
	// Unexamined are the paths the check of the Architect's settings could
	// not look at from here, each compared with the folders the settings name
	// as written alone: named, not a difference.
	Unexamined []string `json:"unexamined"`
	// DefaultsLeftOut names each group of saasy's built-in defaults that
	// charter.toml keeps and the rendered settings do not carry whole: a
	// note, not a difference, since a charter's own template may leave a
	// default out.
	DefaultsLeftOut []string `json:"defaults_left_out"`
	// AddDirs are the folders `saasy architect` launches this machine's
	// Architect session with, one --add-dir flag each (SessionFolders), which
	// status names the command for and does not print as flags.
	AddDirs []string `json:"add_dirs"`
	// Grants and Reads are this machine's architect_grants for the project,
	// folders the session reads and writes, and its architect_reads, folders
	// it reads alone, as the config names them. Missing are the session's
	// folders that are not there, and LeftOut the grants and reads whose real
	// location a permission rule cannot carry: the launch hands neither to
	// the session, and status names each, the second as a warning.
	Grants  []string  `json:"grants"`
	Reads   []string  `json:"reads"`
	Missing []string  `json:"missing"`
	LeftOut []LeftOut `json:"left_out"`
	// ArchitectInstructions is how the commit's Architect instructions stand
	// against this saasy's built-in ones, when the commit checks: a waiting
	// update and a charter ahead of this saasy are said, and neither is a
	// problem.
	ArchitectInstructions *InstructionsStanding `json:"architect_instructions,omitempty"`
	// DefaultRules is which of saasy's default rules the commit's AGENTS.md
	// for the workspace is written without, and why, when the commit checks,
	// ProjectRules which of the project's own, and SizeWarning what is said of
	// that file where it is longer than Codex reads: none is a problem.
	DefaultRules *DefaultRules `json:"default_rules,omitempty"`
	ProjectRules *ProjectRules `json:"project_rules,omitempty"`
	SizeWarning  string        `json:"size_warning,omitempty"`
	// Instructions is the user's instructions file when it is a link that
	// leads outside the session's folders, and InstructionsTarget where it
	// leads (InstructionsOutside): a warning.
	Instructions       string `json:"instructions,omitempty"`
	InstructionsTarget string `json:"instructions_target,omitempty"`
	// GitConfig are the files git reads that ~/.config/git holds, which the
	// floor hides from the session's commands; GitConfigUnchecked is that
	// folder when this process could not look in it (hiddenGitFiles).
	GitConfig          []string `json:"git_config"`
	GitConfigUnchecked string   `json:"git_config_unchecked,omitempty"`
	// Accounts are the warnings of a Builder's account this machine's config
	// lacks on its harness's server, or holds of a kind no longer run, or
	// that needs a sign-in, and of each Claude login of the layout before
	// logins/claude/ (accountsSaid); BuilderAccounts are each Builder's
	// account and its kind in this machine's config (accountsOf).
	Accounts        []string         `json:"accounts"`
	BuilderAccounts []BuilderAccount `json:"builder_accounts"`
	// UnseenRequests is the warning of the commit's [reviewer]
	// unseen_requests, where it is set (Reviewer.Warning).
	UnseenRequests string `json:"unseen_requests,omitempty"`
	// Approver is the login the commit's [merge_queue] names, whose approval
	// of a pull request counts, left out where it names nobody.
	Approver string `json:"approver,omitempty"`
	// Merges is, for each repository of the commit's Builders, whether saasy
	// merges there by that approval; ReviewersWithoutApprover are the Builders
	// whose reviewers leave the approver out.
	Merges                   []MergesOn `json:"merges"`
	ReviewersWithoutApprover []string   `json:"reviewers_without_approver,omitempty"`
	// Clean is true when the clone checks, its folder is its commit, its
	// workspace is what the commit gives as far as it could be read, and it
	// is on the commit origin is on, or has no origin.
	Clean bool `json:"clean"`
}

// Status reports where the charter stands. It asks origin which commit its
// branch is on and fetches it, which moves only what the clone keeps of
// origin, and changes nothing else. Whatever it meets is in the report: a
// clone git cannot be run in, or one whose objects are not what their IDs
// say, is a problem like any other, and what could not be looked at after it
// is left out.
func (c Clone) Status(ctx context.Context) Status {
	st := Status{Project: c.Project, Charter: c.Dir, Remote: c.Remote, Unpushed: []vcs.Unpushed{}, Uncommitted: []string{}, Problems: []string{}, Builders: []string{}, Workspace: []string{}, Unreadable: []string{}, SubagentsUnlisted: []string{}, Unexamined: []string{}, DefaultsLeftOut: []string{}, Accounts: []string{}, BuilderAccounts: []BuilderAccount{}, LeftOut: []LeftOut{}, Merges: []MergesOn{}}
	// The machine's side of the Architect's session, whatever the clone holds:
	// the folders it is launched with, the grants and the reads and those of
	// them left out, the user's instructions file the read fence withholds,
	// and git's files the floor hides. A folder that would refuse the
	// session's start is a problem.
	p := config.Paths{Root: c.root}
	folders, err := SessionFolders(p, c.Project, c.grants)
	if err != nil {
		st.Problems = append(st.Problems, "`saasy architect` would refuse to start: "+err.Error())
	}
	st.AddDirs, st.Grants, st.Reads = folders.Add, grantedFolders(c.grants, false), grantedFolders(c.grants, true)
	st.Missing = append([]string{}, folders.Missing...)
	st.LeftOut = append(st.LeftOut, folders.LeftOut...)
	st.Instructions, st.InstructionsTarget = InstructionsOutside(HarnessUserDir(c.here().home, os.Getenv("CLAUDE_CONFIG_DIR")), append([]string{p.Workspace(c.Project)}, st.AddDirs...))
	st.GitConfig, st.GitConfigUnchecked = hiddenGitFiles(c.here().home)
	problem := func(err error) Status {
		st.Problems = append(st.Problems, err.Error())
		return st
	}
	// A clone that does not pass the guard is one no git command is run in.
	if err := c.guard(ctx); err != nil {
		return problem(err)
	}
	head, err := c.repo.Head(ctx)
	if err != nil {
		return problem(err)
	}
	st.Commit, st.Standing = head, StandingNoOrigin
	if c.Remote != "" {
		origin, err := vcs.RemoteHead(ctx, c.Remote, Branch)
		if err == nil {
			err = c.repo.Fetch(ctx)
		}
		if err == nil && origin != "" {
			if has, herr := c.repo.Has(ctx, origin); herr != nil || !has {
				err = fmt.Errorf("origin's commit %s was not brought into the clone", short(origin))
			}
		}
		if err != nil {
			st.Standing = StandingNotFetched
			st.FetchWarning = "origin could not be asked where it stands, so the clone is not compared with it: " + err.Error()
		} else {
			standing, err := c.repo.Standing(ctx, origin)
			if err != nil {
				return problem(err)
			}
			st.Ahead, st.Behind = standing.Ahead, standing.Behind
			switch {
			case standing.Level() || (head == "" && origin == ""):
				st.Standing = StandingLevel
			case standing.Diverged():
				st.Standing = StandingDiverged
			case standing.Behind > 0:
				st.Standing = StandingBehind
			default:
				st.Standing = StandingAhead
			}
			unpushed, err := c.repo.UnpushedCommits(ctx, origin, maxUnpushedListed)
			if err != nil {
				return problem(err)
			}
			st.Unpushed = append(st.Unpushed, unpushed...)
		}
	}
	var held checked
	if st.Commit == "" {
		st.Problems = append(st.Problems, fmt.Sprintf("the clone has no commit; `saasy charter init --project %s` writes the first one", c.Project))
	} else {
		if held, err = c.checkCommit(ctx, st.Commit); err != nil {
			return problem(err)
		}
		for _, p := range held.problems {
			st.Problems = append(st.Problems, "in the commit "+short(st.Commit)+": "+p)
		}
		if held.contents != nil {
			st.TicketPrefix, st.Builders = held.contents.TicketPrefix, held.contents.Builders.Names()
			st.Accounts = append(st.Accounts, accountsSaid(p, held.contents.Builders)...)
			st.BuilderAccounts = append(st.BuilderAccounts, accountsOf(p, held.contents.Builders)...)
			st.UnseenRequests = held.contents.Reviewer.Warning(c.Project)
			st.Approver = held.contents.MergeQueue.Approver
			st.Merges = mergesOf(p, held.contents.MergeQueue, held.contents.Builders)
			st.ReviewersWithoutApprover = withoutApprover(held.contents.MergeQueue, held.contents.Builders)
			_, own := held.entries[ArchitectInstructions]
			standing, err := standingOf(own, held.contents.Architect)
			if err != nil {
				return problem(err)
			}
			st.ArchitectInstructions = &standing
			// The workspace against the commit, as a sync would write it.
			ch := &Charter{Project: c.Project, Dir: c.Dir, Commit: st.Commit, TicketPrefix: held.contents.TicketPrefix, Architect: held.contents.Architect, Rules: held.contents.Rules, Templates: held.templates, repo: c.repo, entries: held.entries, where: c.here()}
			ws, err := ch.WorkspaceDiffers(ctx)
			// Rules that are not known are the studio's to mend, and leave
			// the charter's own files to be looked at all the same.
			unknown := (*studioindex.UnknownRulesError)(nil)
			switch {
			case errors.As(err, &unknown):
				st.Problems = append(st.Problems, err.Error())
			case err != nil:
				return problem(err)
			default:
				st.Workspace = append(st.Workspace, ws.Differs...)
				st.Unreadable = append(st.Unreadable, ws.Unreadable...)
				st.Unexamined = append(st.Unexamined, ws.Unexamined...)
				st.DefaultsLeftOut = append(st.DefaultsLeftOut, ws.DefaultsLeftOut...)
				st.DefaultRules, st.ProjectRules, st.SizeWarning = &ws.DefaultRules, &ws.ProjectRules, ws.SizeWarning
				st.VendorLocal = ws.VendorLocal
				st.SubagentsRefused = ws.SubagentsRefused
				st.SubagentsUnlisted = append(st.SubagentsUnlisted, ws.SubagentsUnlisted...)
			}
		}
	}
	// The folder against the commit, as saasy reads both: nothing git's
	// index or its ignore rules say can hide a file from this.
	disk, err := c.checkDisk()
	if err != nil {
		return problem(err)
	}
	if st.Uncommitted, err = c.differing(ctx, held, disk); err != nil {
		st.Uncommitted = []string{}
		return problem(err)
	}
	if len(st.Uncommitted) > 0 {
		for _, p := range disk.problems {
			st.Problems = append(st.Problems, "on disk: "+p)
		}
	}
	st.Clean = len(st.Problems) == 0 && len(st.Uncommitted) == 0 && len(st.Workspace) == 0 && (st.Standing == StandingLevel || st.Standing == StandingNoOrigin)
	return st
}

// SyncResult is what `saasy charter sync` did.
type SyncResult struct {
	Project string `json:"project"`
	Charter string `json:"charter"`
	// Pulled is true when the clone moved forward to origin's commit first.
	Pulled bool `json:"pulled"`
	// Committed is true when the files on disk were committed; Commit is the
	// commit the clone is on afterwards.
	Committed bool   `json:"committed"`
	Commit    string `json:"commit"`
	// Earlier are the commits origin was sent that this sync did not make:
	// they are pushed only when the Chief asks for it (SyncOptions.Earlier).
	// At most a screenful is listed; EarlierCount is how many there were.
	Earlier      []vcs.Unpushed `json:"earlier"`
	EarlierCount int            `json:"earlier_count"`
	// Changed is everything origin was sent, or is still to be sent: the
	// paths that differ between origin's commit and the clone's. With no
	// origin, it is what this sync committed.
	Changed []vcs.Change `json:"changed"`
	// HasRemote is false for a charter with no origin. Pushed is true when
	// origin, asked afterwards, is on the clone's commit; PushWarning says
	// why it is not, and Unpushed counts the commits origin still lacks.
	HasRemote   bool   `json:"has_remote"`
	Pushed      bool   `json:"pushed"`
	PushWarning string `json:"push_warning,omitempty"`
	Unpushed    int    `json:"unpushed"`
	// Workspace is what was written into the workspace from the commit the
	// clone ends on.
	Workspace *WorkspaceResult `json:"workspace,omitempty"`
	// UnseenRequests is the warning of [reviewer] unseen_requests at the
	// commit the clone ends on, where it is set (Reviewer.Warning).
	UnseenRequests string `json:"unseen_requests,omitempty"`
	// pushErr is why the push did not go through.
	pushErr error
}

// SyncOptions are the flags of `saasy charter sync`.
type SyncOptions struct {
	// Message is the commit's; a default names the machine.
	Message string
	// Earlier lets the sync push commits the clone holds that it did not
	// make itself. It is the commit the clone is on, whole, as the refusal
	// prints it: what is pushed is then what the Chief was shown, and not
	// whatever the clone holds by the time the command is run again.
	Earlier string
}

// EarlierError is the refusal of a sync that would push commits it did not
// make.
type EarlierError struct {
	Project, Dir string
	// Head is the commit the clone is on; Named the one --earlier named, ""
	// when the flag was not given.
	Head, Named string
	Commits     []vcs.Unpushed
	Count       int
	// Shown is what those commits change, as saasy read it: the files origin
	// would be sent, each against what origin holds.
	Shown string
}

func (e *EarlierError) Error() string {
	lines := make([]string, 0, len(e.Commits))
	for _, u := range e.Commits {
		lines = append(lines, "  "+u.String())
	}
	if e.Count > len(e.Commits) {
		lines = append(lines, fmt.Sprintf("  and %d more", e.Count-len(e.Commits)))
	}
	why := "A sync pushes what it commits itself, from the files it has just checked; a commit that was already in the clone is one it did not check being made. They are yours when an earlier sync could not push, or when you committed in the clone by hand."
	if e.Named != "" {
		why = fmt.Sprintf("--earlier names %s, and the clone is at %s: it has moved since those commits were listed.", printable(e.Named), short(e.Head))
	}
	return fmt.Sprintf("the charter of project %s holds %d commit(s) its origin does not have, made before this sync:\n%s\nNothing was committed or pushed. %s\nWhat origin would be sent, against what it holds, as saasy reads both:\n%s\nIf that is what you mean origin to have, `saasy charter sync --earlier %s` pushes it, up to that commit, with whatever this sync commits. If it is not, take the commits back in %s by hand, with a reset of its branch to origin's commit", e.Project, e.Count, strings.Join(lines, "\n"), why, e.Shown, e.Head, e.Dir)
}

// Sync is the Chief's command: pull, check the files on disk as a charter,
// commit them, and push. Nothing is committed when origin cannot be reached,
// when the clone has diverged, when the files do not check, or when the
// clone holds commits this sync did not make and was not told to push. A
// push that fails is a warning, and the commit is kept; until origin has it
// no run starts on this machine (OpenForRun).
func (c Clone) Sync(ctx context.Context, opts SyncOptions) (SyncResult, error) {
	res := SyncResult{Project: c.Project, Charter: c.Dir, Earlier: []vcs.Unpushed{}, Changed: []vcs.Change{}}
	if err := c.guard(ctx); err != nil {
		return res, err
	}
	pull, err := c.pull(ctx)
	if err != nil {
		return res, fmt.Errorf("nothing was committed: %w", err)
	}
	res.Pulled, res.HasRemote = pull.Updated, pull.HasRemote
	// By the two commit IDs: a clone that is not on origin's very commit
	// holds commits this sync did not make.
	earlier := pull.HasRemote && pull.To != "" && !pull.Level()
	if !earlier && opts.Earlier != "" {
		return res, fmt.Errorf("--earlier names %s, and the charter of project %s holds no commit its origin does not have: there is nothing earlier to push. Leave the flag out", printable(opts.Earlier), c.Project)
	}
	if earlier {
		commits, err := c.repo.UnpushedCommits(ctx, pull.Origin, maxUnpushedListed)
		if err != nil {
			return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
		if opts.Earlier != pull.To {
			shown, err := c.show(ctx, pull.Origin, pull.To)
			if err != nil {
				return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
			}
			return res, &EarlierError{Project: c.Project, Dir: c.Dir, Head: pull.To, Named: opts.Earlier, Commits: commits, Count: pull.Ahead, Shown: shown}
		}
		res.Earlier, res.EarlierCount = commits, pull.Ahead
	}
	before := pull.To
	if !pull.HasRemote {
		if before, err = c.repo.Head(ctx); err != nil {
			return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
	}
	message := opts.Message
	if message == "" {
		message = "charter sync from " + config.Machine()
	}
	commit, err := c.commit(ctx, message, before)
	if err != nil {
		return res, err
	}
	res.Committed, res.Commit = commit != before, commit
	if !res.HasRemote {
		if res.Committed {
			if res.Changed, err = c.repo.ChangedBetween(ctx, before, res.Commit); err != nil {
				return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
			}
		}
	} else if err := c.push(ctx, &res, pull.Origin, commit); err != nil {
		return res, landed{project: c.Project, commit: commit, made: res.Committed, remote: true}.pushStopped(err)
	}
	// The workspace follows the commit the clone is on, after the push: it is
	// this machine's, and the commit is what every command here reads; a
	// workspace that cannot be written must not leave a commit unpushed.
	done := landed{project: c.Project, commit: commit, made: res.Committed, remote: res.HasRemote, atOrigin: res.HasRemote && res.PushWarning == ""}
	ch, err := c.read(ctx)
	if err != nil {
		return res, done.stopped(err)
	}
	res.UnseenRequests = ch.Reviewer.Warning(c.Project)
	if res.Workspace, err = ch.WriteWorkspace(ctx); err != nil {
		return res, done.stopped(err)
	}
	return res, nil
}

// landed is what `saasy charter` sync, init, or apply has done by the time a
// later step of it fails: commit, the one the charter's clone is on, and made,
// whether the command made it; remote, whether the charter has an origin, and
// atOrigin, whether that has the commit; drafted, the draft's files that are
// in the commit and out of the draft, apply's alone; and rewrote, whether the
// machine's config was rewritten, init's alone. An error that says only what
// stopped the command reads as if nothing had been done.
type landed struct {
	project, commit                 string
	made, remote, atOrigin, rewrote bool
	drafted                         []string
}

func (l landed) String() string {
	said := fmt.Sprintf("the charter of project %s is committed as %s", l.project, short(l.commit))
	if !l.made {
		said = fmt.Sprintf("the charter of project %s is at %s", l.project, short(l.commit))
	}
	switch {
	case !l.remote:
	case !l.atOrigin:
		said += ", which its origin is not known to have"
	case l.made:
		said += " and pushed"
	default:
		said += ", which its origin has"
	}
	if len(l.drafted) > 0 {
		said += fmt.Sprintf("; the draft's files are in that commit, and out of the draft: %s", strings.Join(l.drafted, ", "))
	}
	if l.rewrote {
		said += "; this machine's config is rewritten to follow it"
	}
	return said
}

// sync is the command that goes on from the commit, and what it does: a
// commit its origin is not known to have is pushed only where it is named.
func (l landed) sync() string {
	if l.remote && !l.atOrigin {
		return fmt.Sprintf("`saasy charter sync --earlier %s`, which pushes the commit and writes the workspace", l.commit)
	}
	return "`saasy charter sync`, which writes the workspace"
}

// stopped is the error of a command stopped by err before the workspace was
// written from the commit: what is done, what stopped it, and the commands
// left to run, in their order. The rules in force are put right first, since
// no workspace is written without them.
func (l landed) stopped(err error) error {
	left := "Once that is mended, run " + l.sync() + "; `saasy charter status` names what differs"
	if unknown := (*studioindex.UnknownRulesError)(nil); errors.As(err, &unknown) && unknown.SyncMends {
		err = &studioindex.UnknownRulesError{Cause: unknown.Cause}
		left = "Left to run, in this order: `saasy studio sync`, which puts the project's rules in force here, then " + l.sync()
	}
	return fmt.Errorf("%s; the workspace could not be written from it: %w. %s", l, err, left)
}

// pushStopped is the error of a command that err stopped at the push, where
// it is not known what origin has. A push that origin refuses is a warning
// instead, and the command goes on.
func (l landed) pushStopped(err error) error {
	return fmt.Errorf("%s; the push stopped, and the workspace was not written: %w. `saasy charter status` says where the two stand", l, err)
}

// commit checks the files in the clone's folder as a charter and commits
// them, as the Chief: exactly the files that were checked, with exactly the
// bytes that were read for the check (vcs.Repo.CommitFiles). Neither git's
// index nor an attribute of the clone has a say in what the commit holds.
// before is the commit the clone is on, "" for none. It returns the commit
// the clone is on afterwards: before itself when the folder's files are that
// commit already. A sync never ends on a charter that does not check.
func (c Clone) commit(ctx context.Context, message, before string) (string, error) {
	disk, err := c.checkDisk()
	if err != nil {
		return before, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if len(disk.problems) > 0 {
		return before, &CheckError{Project: c.Project, What: "the files in " + c.Dir, Problems: disk.problems, Fix: "Nothing was committed. Mend them and run `saasy charter sync` again." + disk.blocks}
	}
	if before != "" {
		held, err := c.checkCommit(ctx, before)
		if err != nil {
			return before, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
		differing, err := c.differing(ctx, held, disk)
		if err != nil {
			return before, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
		if len(differing) == 0 {
			// The files are the commit's. Whatever git's index holds beyond
			// that is nothing saasy reads: it is rebuilt from the commit, so
			// that a git command typed by hand sees what saasy sees.
			if err := c.repo.ResetIndex(ctx); err != nil {
				return before, fmt.Errorf("the charter of project %s: %w", c.Project, err)
			}
			return before, nil
		}
	}
	if before == "" {
		// The first commit names the branch: a clone of an empty remote is
		// on whatever branch the remote or the user's git config said.
		if err := c.repo.StartOnBranch(ctx); err != nil {
			return before, fmt.Errorf("the charter of project %s: %w", c.Project, err)
		}
	}
	commit, err := c.repo.CommitFiles(ctx, before, disk.files, message)
	if err != nil {
		if commit == "" {
			commit = before
		}
		return commit, fmt.Errorf("committing the charter of project %s: %w", c.Project, err)
	}
	return commit, nil
}

// push sends head to origin, which was on the commit origin when it was
// asked, and says in res everything origin was to receive. head is the
// commit this command read or made, and it is pushed by its ID, to the URL
// the machine's config names: the branch is not asked again which commit to
// send, and a branch that has left head since is refused. Whether origin has
// the commit is asked of origin afterwards. A push that fails is a warning
// in res, not an error.
func (c Clone) push(ctx context.Context, res *SyncResult, origin, head string) error {
	if head == "" || head == origin {
		return nil
	}
	st, err := c.repo.Standing(ctx, origin)
	if err != nil {
		return fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if st.Head != head {
		return fmt.Errorf("the charter of project %s: this command read or made the commit %s, and the clone's branch is now on %s: something else moved it meanwhile. Nothing was pushed; look at %s, then run `saasy charter status`", c.Project, short(head), orNone(st.Head), c.Dir)
	}
	if res.Changed, err = c.repo.ChangedBetween(ctx, origin, head); err != nil {
		return fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	res.Unpushed = st.Ahead
	warn := func(why error) {
		res.pushErr = why
		res.PushWarning = fmt.Sprintf("the charter's %d commit(s) were not pushed (%v). They are kept, and `saasy charter sync --earlier %s` pushes them; until origin has them, no run starts on this machine and no other machine sees the change", st.Ahead, why, head)
	}
	if err := c.repo.PushCommit(ctx, head); err != nil {
		var pe *vcs.PushError
		if !errors.As(err, &pe) {
			return fmt.Errorf("pushing the charter of project %s: %w", c.Project, err)
		}
		warn(pe.Err)
		return nil
	}
	now, err := vcs.RemoteHead(ctx, c.Remote, Branch)
	if err != nil || now != head {
		if err == nil {
			err = fmt.Errorf("origin's %s is at %s after the push, not at %s", Branch, orNone(now), short(head))
		}
		warn(err)
		return nil
	}
	res.Pushed, res.Unpushed = true, 0
	return nil
}

// show says what origin would be sent. First every path that differs
// between origin's commit ("" for none) and the clone's, one line each. Then
// every file of them that saasy reads, charter.toml first and the project's
// own templates after it, line by line: the lines that go and the lines that
// come. A README is named and not shown.
//
// Nothing of it is cut to fit: no path is left out, no line that changed in
// a file saasy reads, and no end of a line. The Chief allows the push on
// what is shown here, and a part that was cut away would be allowed unseen.
//
// Both commits are read by saasy, each object held to its ID, so what is
// shown under a commit's ID is what that ID was made from. A `git log` typed
// in the clone is not: it follows whatever the clone's git folder tells git
// to show in an object's place.
func (c Clone) show(ctx context.Context, origin, head string) (string, error) {
	changes, err := c.repo.ChangedBetween(ctx, origin, head)
	if err != nil {
		return "", err
	}
	if len(changes) == 0 {
		return "  (the files are the same; only the commits differ)", nil
	}
	tree := func(commit string) (map[string]vcs.Entry, error) {
		held := map[string]vcs.Entry{}
		if commit == "" {
			return held, nil
		}
		entries, err := c.repo.TreeAt(ctx, commit)
		for _, e := range entries {
			held[e.Path] = e
		}
		return held, err
	}
	was, err := tree(origin)
	if err != nil {
		return "", err
	}
	is, err := tree(head)
	if err != nil {
		return "", err
	}
	out := []string{fmt.Sprintf("  %d file(s) differ (A added, M changed, D removed):", len(changes))}
	// The files something reads, charter.toml first: each is shown line by
	// line.
	var rules, read []string
	for _, ch := range changes {
		line := "    " + ch.Status + " " + whole(ch.Path)
		if a, b := was[ch.Path], is[ch.Path]; a.Mode != "" && b.Mode != "" && a.Mode != b.Mode {
			line += "  (git mode " + b.Mode + ", was " + a.Mode + ")"
		}
		out = append(out, line)
		switch {
		case ch.Path == File:
			rules = append(rules, ch.Path)
		case ch.Path != Readme && mayHold(ch.Path):
			read = append(read, ch.Path)
		}
	}
	if len(rules) == 0 {
		out = append(out, "  "+File+" is the same in both.")
	}
	sort.Strings(read)
	const closing = "  Every file saasy reads from a charter is shown line by line, and no other is."
	content := func(held map[string]vcs.Entry, path string) ([]byte, error) {
		e, found := held[path]
		switch {
		case !found:
			return nil, nil
		case !e.Regular():
			return []byte("(not a regular file: git mode " + e.Mode + ")\n"), nil
		}
		return c.repo.Blob(ctx, e, maxFile)
	}
	for _, path := range append(rules, read...) {
		a, err := content(was, path)
		if err != nil {
			return "", err
		}
		b, err := content(is, path)
		if err != nil {
			return "", err
		}
		out = append(out, "  "+whole(path)+", the lines that go (-) and the lines that come (+), each whole:")
		lines := lineDiff(a, b)
		if len(lines) == 0 {
			out = append(out, "    (its lines are the same)")
		}
		for _, line := range lines {
			out = append(out, "    "+line)
		}
	}
	return strings.Join(append(out, closing), "\n"), nil
}

// maxCompared bounds the table lineDiff compares two texts with, in cells.
const maxCompared = 4_000_000

// lineDiff lists the lines only a has, each after "- ", and the lines only b
// has, each after "+ ", in the order of the two texts; lines both have are
// left out. Every line is whole, and made safe to print (whole). Two texts
// too long to compare line by line are listed as they are, all of a's lines
// that are not its shared opening or ending as gone and all of b's as come:
// more is then shown than changed, and nothing less.
func lineDiff(a, b []byte) []string {
	x, y := splitLines(a), splitLines(b)
	// The lines the two open with and end on alike are no part of the answer.
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		x, y = x[1:], y[1:]
	}
	for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
		x, y = x[:len(x)-1], y[:len(y)-1]
	}
	if len(x)*len(y) > maxCompared {
		out := make([]string, 0, len(x)+len(y))
		for _, line := range x {
			out = append(out, "- "+whole(line))
		}
		for _, line := range y {
			out = append(out, "+ "+whole(line))
		}
		return out
	}
	var out []string
	compare(x, y, func(mark, line string) {
		if mark != markShared {
			out = append(out, mark+whole(line))
		}
	})
	return out
}

// marked lists every line of a and of b in the order of the two texts, each
// after its mark: two spaces for a line both have, "- " for a line only a
// has, "+ " for a line only b has. It is for two texts saasy carries, whose
// lines it prints as they are, a change shown whole for the Architect to
// merge (InstructionsChange), never for a charter's file.
func marked(a, b []byte) []string {
	var out []string
	compare(splitLines(a), splitLines(b), func(mark, line string) {
		out = append(out, mark+line)
	})
	return out
}

// The marks compare gives each line.
const (
	markShared = "  "
	markGone   = "- "
	markCome   = "+ "
)

// splitLines is a text's lines, its last line's break taken off.
func splitLines(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

// compare calls each with every line of x and of y in the order of the two
// texts, with its mark: markShared for a line of the longest run of lines the
// two share, markGone for one only x has, markCome for one only y has.
func compare(x, y []string, each func(mark, line string)) {
	// The longest run of lines the two share, by the usual table.
	lcs := make([][]int, len(x)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			switch {
			case x[i] == y[j]:
				lcs[i][j] = lcs[i+1][j+1] + 1
			case lcs[i+1][j] >= lcs[i][j+1]:
				lcs[i][j] = lcs[i+1][j]
			default:
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	i, j := 0, 0
	for i < len(x) && j < len(y) {
		switch {
		case x[i] == y[j]:
			each(markShared, x[i])
			i, j = i+1, j+1
		case lcs[i+1][j] >= lcs[i][j+1]:
			each(markGone, x[i])
			i++
		default:
			each(markCome, y[j])
			j++
		}
	}
	for ; i < len(x); i++ {
		each(markGone, x[i])
	}
	for ; j < len(y); j++ {
		each(markCome, y[j])
	}
}

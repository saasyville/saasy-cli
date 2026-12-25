package vcs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// Collect's refusals. Each is a distinct sentinel so the run command can
// record which rule a builder broke; the wrapped message says what was
// found and what the builder does instead. A clone with uncommitted changes
// is not one: what was never committed was never the work, and Collected
// lists it.
var (
	ErrWrongBranch = errors.New("the builder's clone is not on the ticket branch")
	// ErrNotDescended is a tip not built on the commit its run was given: the
	// base, or for a round the commit it continued (Branch.From).
	ErrNotDescended = errors.New("the ticket branch is not built on the commit its run was given")
	ErrNoCommits    = errors.New("the ticket branch has no commits")
	ErrNoChanges    = errors.New("the ticket branch changes nothing")
	ErrTrailer      = errors.New("a commit does not carry the ticket trailer")
	// ErrAgentFolder is a commit that adds, changes, deletes, or renames to or
	// from a path in an agent folder (AgentFolders).
	ErrAgentFolder = errors.New("a commit touches an agent folder")
	// ErrGitFolder is a clone whose git folder holds a name that sends git
	// elsewhere or gives its commits another history (RedirectFiles), or that
	// holds a repository nested in it.
	ErrGitFolder = errors.New("the builder's clone holds what sends git elsewhere")
)

// KeptNotice is what saasy says beside a Builder's clone it keeps, wherever it
// names one: a refused collect, a failed or blocked run's end, the sweep's
// spare. A person's git there runs under the clone's own git folder, its
// config and hooks and whatever else the session left in it, outside any
// boundary, where saasy's reads the clone through its upload-pack alone
// (BuilderRepo's rule) and only once gitFolderHeld has passed it.
const KeptNotice = "the clone is the session's: git run in it, or in a repository below it, runs under what the session left there (its git folder, config, and hooks), outside any boundary, so look at it with plain file tools and run no git in it"

// AgentFolders are the folders of a repository that configure an agent
// harness, at any depth, which no Builder writes (policy.AgentFolders, which
// is this list).
var AgentFolders = []string{".claude", ".codex", ".agents"}

// The names in a repository's git folder, by their paths in it, that send
// git to another folder for its config, its hooks, and its objects, or give
// its commits another history: commondir, the alternates, a grafts or a
// shallow file, and the folders of a submodule's and a work tree's own git
// folders. No session writes one in its clone, at the clone's top or in a
// git folder below it (policy's closed names, which are these lists), and
// Collect refuses a clone that holds one (gitFolderHeld). Nothing git add,
// git commit, git rm, or git mv writes is among them. RedirectDirs are the
// folders of them.
var (
	RedirectFiles = []string{"commondir", "objects/info/alternates", "objects/info/http-alternates", "info/grafts", "shallow"}
	RedirectDirs  = []string{"modules", "worktrees"}
)

// dirtyShown bounds how many changed paths a refusal lists.
const dirtyShown = 8

// excludeMax bounds the clone's info/exclude file the status check reads.
// The runner writes a few lines there; anything large is not its work.
const excludeMax = 1 << 20

// Collected is a ticket branch that passed Collect.
type Collected struct {
	Branch Branch `json:"branch"`
	// Tip is the verified commit, held at refs/saasy/verified/<branch> in
	// the daemon checkout. The gate checks it out and Push sends exactly it.
	Tip string `json:"tip"`
	// Commits are the commits Collect verified, oldest first: from base to
	// tip, a round's as a new run's, as Recollect lists them.
	Commits []string `json:"commits"`
	// Uncommitted are the paths the clone's work tree holds beyond tip,
	// modified, deleted, or untracked, as git names them: left out of the
	// branch, and said.
	Uncommitted []string `json:"uncommitted,omitempty"`
	// Refused is set beside a refusal, ErrTrailer, ErrAgentFolder,
	// ErrNotDescended, ErrWrongBranch, or ErrNoChanges, and only then: the
	// commit refused, which origin may or may not hold (an earlier commit of
	// the base branch, or of the branch a round continued, is named as new
	// work is), and never the base or, for a round, Branch.From
	// (refusedCommit). The daemon's judgement reads it, through the run
	// record's refused_commit, to know that Collect refused at all, so that a
	// refusal made under the daemon's stop waits for a person; the sweep reads
	// it to keep the run's clone. Tip is then empty, so nothing of it can be
	// pushed.
	Refused string `json:"refused,omitempty"`
}

// Refusal is a refusal of Collect's whose message holds what a Builder wrote:
// the branch its clone is on, a commit's subject, a trailer's value, a path.
// Each stands in Error whole, made printable, set as code, and not cut, since
// a cut before the caller takes its secrets out could leave a secret's prefix,
// which no search finds; Said cuts each with the caller's own cut, to its
// bound.
type Refusal struct {
	// Err is the rule broken, ErrWrongBranch, ErrTrailer, ErrAgentFolder, or
	// ErrGitFolder, whose words the message starts with.
	Err error
	// Parts are the rest of the message, in order.
	Parts []Part
}

// Part is a piece of a refusal's message: saasy's own words, or, with Max
// above zero, a Builder's, which a message gives at most Max runes.
type Part struct {
	Text string
	Max  int
}

func (e *Refusal) Error() string { return e.Said(func(s string, _ int) string { return s }) }

func (e *Refusal) Unwrap() error { return e.Err }

// Said is the message with each Builder's part through cut, which is handed
// the part and its bound, and then set as code nothing in it can end
// (cli.CodeSpan), so that no path, subject, or value stands in saasy's own
// words, and a cut never takes the closing backtick.
func (e *Refusal) Said(cut func(s string, max int) string) string {
	var b strings.Builder
	b.WriteString(e.Err.Error() + ": ")
	for _, p := range e.Parts {
		if p.Max > 0 {
			b.WriteString(cli.CodeSpan(cut(p.Text, p.Max)))
		} else {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// whole is builder-authored text made printable for a message and not cut:
// a Refusal's caller cuts it once its secrets are out.
func whole(s string) string { return printable(s, len(s)) }

// Collect brings a finished session's branch from the builder's clone into the
// daemon checkout and verifies it: the clone is on the ticket branch, the
// branch descends from its base, there is at least one commit, the commits
// change something, every commit carries the ticket trailer, and no commit
// touches an agent folder (agentPaths), which holds for either runner, before
// the gate and before any push; what the work tree holds uncommitted is listed
// (Uncommitted), and a branch with none of its own commits is still refused.
// The branch lands under refs/saasy/incoming, and refs/saasy/verified is set
// only when every check has passed; a refusal clears it, so an earlier pass of
// the same branch cannot be pushed. A refusal of the branch's commits returns
// the tip it fetched as Collected.Refused; a clone on another branch, the
// commit its HEAD is at, or else its ticket branch's tip, as the clone's
// upload-pack names them; each the commit refused, which origin may or may not
// hold, and never the base or From (refusedCommit): the daemon's judgement
// reads it to know that Collect refused, and the sweep to keep the clone. A
// refusal that says what the Builder wrote is a *Refusal.
//
// A round, a Branch whose From is set and is not its base (FetchRound and
// ContinueAt), is verified as a new run's branch is, over base..tip: it
// descends from the base, every commit carries the trailer, and the tip's tree
// is not the base's, since the branch as a whole must change something. Then
// by the round's own rules, from From: the tip descends from it, at least one
// commit lies beyond it, and the tip's tree is not From's. A round whose tip
// has no commit over the base, its branch reset to the base, is refused as not
// built on From (ErrNotDescended), and not as a branch with no commits. From
// narrows what passes and never widens it, and a refusal names neither From
// nor the base, though it names an earlier commit of the branch, a reset's, as
// it names any other.
//
// No git process runs with the clone as its repository. A clone whose git
// folder holds a name that sends git elsewhere, or that holds a repository
// nested in it, is refused before anything of it is taken, its Refused empty
// (gitFolderHeld, ErrGitFolder). The branch and HEAD are read through
// upload-pack, which runs no hooks and takes no command from the config of
// the repository it serves. The work tree is compared with the daemon
// checkout's own git directory pointed at the clone's files, so the clone's
// config, hooks, and index are never read.
func (r BuilderRepo) Collect(ctx context.Context, br Branch) (Collected, error) {
	if err := r.validate(); err != nil {
		return Collected{}, err
	}
	// The name and the ticket must agree: the trailer is checked against
	// the ticket, the push goes to the name.
	if !r.ownsFor(br.Name, br.Ticket) || !commitRe.MatchString(br.Base) || (br.From != "" && !commitRe.MatchString(br.From)) {
		return Collected{}, fmt.Errorf("refusing to collect %+v: not a branch made for builder %q and that ticket, among its %s", br, r.Builder, r.owned())
	}
	from, _ := br.start()
	git := r.checkout(local)
	if _, err := git.run(ctx, "update-ref", "-d", verifiedRef+br.Name); err != nil {
		return Collected{}, err
	}
	// Before anything of the clone is taken: its upload-pack would follow
	// what its git folder holds.
	if err := gitFolderHeld(r.Clone); err != nil {
		return Collected{Branch: br}, err
	}

	head, err := r.cloneHead(ctx, r.Clone, br.Name)
	if err != nil {
		return Collected{}, fmt.Errorf("reading the builder's clone at %s: %w", r.Clone, err)
	}
	if on := strings.TrimPrefix(head.ref, "refs/heads/"); !head.born || on != br.Name {
		// The branch's name is the Builder's, and saasy's words around it are
		// not set as code with it.
		parts := []Part{{Text: "it is on "}, {Text: whole(on), Max: 120}}
		switch {
		case !head.born && on != "":
			parts = append(parts, Part{Text: ", a branch with no commits"})
		case !head.born:
			parts = []Part{{Text: "it is on a branch with no commits"}}
		case on == "":
			parts = []Part{{Text: "it is on a detached HEAD"}}
		}
		refused := Collected{Branch: br}
		for _, commit := range []string{head.commit, head.branch} {
			if refused.Refused == "" {
				refused.Refused = refusedCommit(commit, br.Base, from)
			}
		}
		return refused, &Refusal{Err: ErrWrongBranch, Parts: append(parts,
			Part{Text: ", expected " + br.Name + "; work stays on the branch the daemon created, because only that branch is collected"})}
	}

	// The fetch starts no housekeeping in the daemon checkout (housekeepingOff).
	incoming := incomingRef + br.Name
	fetch := git
	fetch.config = append(fetch.config, housekeepingOff...)
	if _, err := fetch.run(ctx, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", r.Clone, "+refs/heads/"+br.Name+":"+incoming); err != nil {
		return Collected{}, fmt.Errorf("fetching %s from the builder's clone: %w", br.Name, err)
	}
	tip, err := r.revParse(ctx, incoming)
	if err != nil {
		return Collected{}, err
	}
	// A refusal of the commits names the tip, whatever origin holds.
	held := func(err error) (Collected, error) {
		if refusing(err) {
			return Collected{Branch: br, Refused: refusedCommit(tip, br.Base, from)}, err
		}
		return Collected{}, err
	}
	if err := r.onBase(ctx, br, tip); err != nil {
		return held(err)
	}

	changes, err := r.cloneChanges(ctx, tip)
	if err != nil {
		return Collected{}, fmt.Errorf("comparing the builder's work tree with %s: %w", short(tip), err)
	}
	var uncommitted []string
	for _, c := range changes {
		_, path, _ := strings.Cut(c, " ")
		uncommitted = append(uncommitted, path)
	}
	left := ""
	if len(changes) > 0 {
		left = "; it left uncommitted " + summarize(changes)
	}

	ids, err := r.commitsHeld(ctx, br, tip, left)
	if err != nil {
		return held(err)
	}
	if _, err := git.run(ctx, "update-ref", verifiedRef+br.Name, tip); err != nil {
		return Collected{}, err
	}
	return Collected{Branch: br, Tip: tip, Commits: ids, Uncommitted: uncommitted}, nil
}

// start is the commit a run of br started at, which a refusal of Collect's
// never names: its base, or for a round, a From that is set and is not its
// base, From; and whether it is a round's.
func (br Branch) start() (string, bool) {
	if br.From != "" && br.From != br.Base {
		return br.From, true
	}
	return br.Base, false
}

// refusing reports whether err is a refusal of a branch's commits, which
// Collect answers naming the commit refused (Collected.Refused): one not
// built on what its run was given, one that changes nothing, a commit with no
// trailer, and a commit that touches an agent folder. A branch with no
// commits is not one, nor is git's own error.
func refusing(err error) bool {
	return errors.Is(err, ErrNotDescended) || errors.Is(err, ErrNoChanges) || errors.Is(err, ErrTrailer) || errors.Is(err, ErrAgentFolder)
}

// onBase holds tip, br's tip, to what a new run's branch is held to, and a
// round's with it: built on its base.
func (r BuilderRepo) onBase(ctx context.Context, br Branch, tip string) error {
	if _, err := r.checkout(local).run(ctx, "merge-base", "--is-ancestor", br.Base, tip); err != nil {
		if exitCode(err) != 1 {
			return fmt.Errorf("checking %s against its base %s: %w", br.Name, short(br.Base), err)
		}
		return fmt.Errorf("%w: %s at %s is not built on %s, its base; add commits on top of the branch as it was given, history is never rewritten (no rebase, no reset, no amending the base)", ErrNotDescended, br.Name, short(tip), short(br.Base))
	}
	return nil
}

// commitsHeld holds the commits of base..tip, br's base to its tip, built on
// its base (onBase), to Collect's rules, and returns their IDs, oldest first:
// at least one commit, a tree that is not the base's, every commit carrying
// the ticket's trailer, and no agent folder touched; then, for a round, its
// own rules from the commit it continued (Branch.start), the tip built on it,
// at least one commit past it, and a tree that is not its. left ends a refusal
// of a branch with no commits, what the clone left uncommitted, "" for none.
func (r BuilderRepo) commitsHeld(ctx context.Context, br Branch, tip, left string) ([]string, error) {
	from, round := br.start()
	// A round's tip not built on the commit it continued.
	notOnFrom := func() ([]string, error) {
		return nil, fmt.Errorf("%w: %s at %s is not built on %s, the commit this round continued; the round must add commits on top of the branch as it was given, history is never rewritten (no rebase, no reset, no amending)", ErrNotDescended, br.Name, short(tip), short(from))
	}
	commits, err := r.commitTickets(ctx, br.Base, tip)
	if err != nil {
		return nil, err
	}
	switch {
	case len(commits) == 0 && round:
		// A round with no commit over the base was reset to it, and gave up
		// the commit it continued: refused for that, in the round's words, and
		// not as a branch that is still at its base.
		return notOnFrom()
	case len(commits) == 0:
		return nil, fmt.Errorf("%w: %s is still at its base %s, so there is nothing to gate or review%s", ErrNoCommits, br.Name, short(br.Base), left)
	}
	// Commits that cancel out would open a pull request with no diff, or add a
	// round that changes nothing: the gate has nothing to check and the Chief
	// nothing to review.
	baseTree, err := r.tree(ctx, br.Base)
	if err != nil {
		return nil, err
	}
	tipTree, err := r.tree(ctx, tip)
	if err != nil {
		return nil, err
	}
	switch {
	case baseTree == tipTree && round:
		return nil, fmt.Errorf("%w: the %d commit(s) on %s since its base %s add up to exactly the base's tree, so with this round the branch as a whole now changes nothing against its base. If the ticket needs no change, say so in a ticket comment and make no commits", ErrNoChanges, len(commits), br.Name, short(br.Base))
	case baseTree == tipTree:
		return nil, fmt.Errorf("%w: the %d commit(s) on %s add up to exactly the tree it started from, so the pull request would be empty. If the ticket needs no change, say so in a ticket comment and make no commits", ErrNoChanges, len(commits), br.Name)
	}
	ids := make([]string, 0, len(commits))
	for _, c := range commits {
		if err := r.checkTrailer(ctx, c, br.Ticket); err != nil {
			return nil, err
		}
		ids = append(ids, c.ID)
	}
	if err := r.agentPaths(ctx, br.Base, tip); err != nil {
		return nil, err
	}

	// A round's own rules, from the commit it continued: From narrows what
	// passes, and never widens it.
	if round {
		if _, err := r.checkout(local).run(ctx, "merge-base", "--is-ancestor", from, tip); err != nil {
			if exitCode(err) != 1 {
				return nil, fmt.Errorf("checking %s against the commit it continued, %s: %w", br.Name, short(from), err)
			}
			return notOnFrom()
		}
		beyond, err := r.commitTickets(ctx, from, tip)
		if err != nil {
			return nil, err
		}
		if len(beyond) == 0 {
			return nil, fmt.Errorf("%w: %s is still at %s, the commit it continued, so this round has nothing new to gate or review%s", ErrNoCommits, br.Name, short(from), left)
		}
		fromTree, err := r.tree(ctx, from)
		if err != nil {
			return nil, err
		}
		if fromTree == tipTree {
			return nil, fmt.Errorf("%w: the %d commit(s) this round added on %s add up to exactly the tree of %s, the commit it continued, so the round changes nothing. If the review or the report needs no change, say so in a ticket comment and make no commits", ErrNoChanges, len(beyond), br.Name, short(from))
		}
	}
	return ids, nil
}

// CollectFromOrigin's refusals, told apart by their cause, which errors.Is
// finds beside the error each wraps, its words unchanged (marked): origin's
// branch at another commit than the one to verify (ErrMovedAtOrigin), or held
// no more (ErrGoneFromOrigin), a person's act on the host since; and the
// commit itself refused by Collect's checks of a branch's commits, or its base
// by inBase (ErrNotVerifiedAgain), which no try again mends. A failure of
// git's own or of the host's credential is none of them, and a fetch's failure
// none but for a branch origin no longer holds.
var (
	ErrMovedAtOrigin    = errors.New("origin holds the branch at another commit")
	ErrGoneFromOrigin   = errors.New("origin no longer holds the branch")
	ErrNotVerifiedAgain = errors.New("the commit is refused by the checks it is verified again by")
)

// marked is an error whose words are its own error's, which errors.Is takes
// for mark too.
type marked struct {
	error
	mark error
}

func (e marked) Is(target error) bool { return target == e.mark }

func (e marked) Unwrap() error { return e.error }

// errNotInBase marks inBase's refusal, apart from git's own failure there.
var errNotInBase = errors.New("not a commit of origin's base branch")

// noRemoteRef reports whether err is a fetch's failure for a ref origin does
// not hold, as git says it under LC_ALL=C (gitEnv).
func noRemoteRef(err error) bool {
	var ge *gitError
	return errors.As(err, &ge) && strings.Contains(ge.Stderr, "couldn't find remote ref")
}

// CollectFromOrigin verifies again tip, the commit an earlier run of br's
// ticket verified and pushed, which the daemon checkout no longer holds as
// verified, a later run's clone of the ticket having cleared it
// (clearTicketRefs): for a run that judges it with no new session. Nothing of
// a Builder's clone is read. br's branch is fetched from origin into the
// checkout under refs/saasy/incoming, as Collect lands a branch, unverified,
// starting no housekeeping (housekeepingOff), and held to tip by its ID, a
// branch origin holds anywhere else refused; tip is held to Collect's rules
// for a branch's commits, a round's among them where br.From is set
// (commitsHeld), and br's base to be a commit of origin's base branch as the
// checkout holds it (inBase), as the gate holds a verified commit's base
// (verified). The verified ref is deleted at its start and set only once
// every check has passed, as Collect's is. Its refusals of the branch at
// origin and of the commit are marked by their cause (ErrMovedAtOrigin,
// ErrGoneFromOrigin, ErrNotVerifiedAgain); its refusal of a branch or commit
// IDs of the wrong form, before any git, is not. The fetch moves the
// checkout's refs, so the caller holds the checkout's lock.
func (r BuilderRepo) CollectFromOrigin(ctx context.Context, br Branch, tip string) (Collected, error) {
	if err := r.validate(); err != nil {
		return Collected{}, err
	}
	if !r.ownsFor(br.Name, br.Ticket) || !commitRe.MatchString(br.Base) || !commitRe.MatchString(tip) || (br.From != "" && !commitRe.MatchString(br.From)) {
		return Collected{}, fmt.Errorf("refusing to verify %+v at %q again: not a branch of builder %q and that ticket, among its %s, with commit IDs", br, printable(tip, 80), r.Builder, r.owned())
	}
	git := r.checkout(local)
	if _, err := git.run(ctx, "update-ref", "-d", verifiedRef+br.Name); err != nil {
		return Collected{}, err
	}
	fetch, addr, err := r.toOrigin(ctx)
	if err != nil {
		return Collected{}, err
	}
	// --refmap= keeps git from updating refs/remotes/origin/<name>, as
	// FetchRound's fetch does; and the fetch is tried again where the host
	// refused a credential it has just made (fetchTried).
	incoming := incomingRef + br.Name
	fetch.config = append(fetch.config, housekeepingOff...)
	if err := r.fetchTried(ctx, "the fetch of "+br.Name+" from "+r.Remote+" to verify it again", fetch, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--refmap=", addr, "+refs/heads/"+br.Name+":"+incoming); err != nil {
		if noRemoteRef(err) {
			return Collected{}, marked{fmt.Errorf("refusing to verify %s again: origin no longer holds it, deleted since: %w", br.Name, err), ErrGoneFromOrigin}
		}
		return Collected{}, fmt.Errorf("fetching %s from %s to verify it again: %w", br.Name, r.Remote, err)
	}
	at, err := r.revParse(ctx, incoming)
	if err != nil {
		return Collected{}, fmt.Errorf("reading %s as fetched from %s: %w", br.Name, r.Remote, err)
	}
	if at != tip {
		return Collected{}, marked{fmt.Errorf("refusing to verify %s again: origin holds it at %s, not at %s, the commit to verify; a branch that moved since is a person's work", br.Name, short(at), short(tip)), ErrMovedAtOrigin}
	}
	// The commit refused by a check, apart from git's own failure in one.
	refused := func(err error) (Collected, error) {
		if refusing(err) || errors.Is(err, ErrNoCommits) || errors.Is(err, errNotInBase) {
			err = marked{err, ErrNotVerifiedAgain}
		}
		return Collected{}, err
	}
	if err := r.onBase(ctx, br, tip); err != nil {
		return refused(err)
	}
	ids, err := r.commitsHeld(ctx, br, tip, "")
	if err != nil {
		return refused(err)
	}
	if err := r.inBase(ctx, "verify again", br.Name, br.Base, "the gate takes its settings from the base"); err != nil {
		return refused(err)
	}
	if _, err := git.run(ctx, "update-ref", verifiedRef+br.Name, tip); err != nil {
		return Collected{}, err
	}
	return Collected{Branch: br, Tip: tip, Commits: ids}, nil
}

// Recollect returns, for a branch a run's record names, the Collected that
// Collect returned for it when it verified the commit tip: for a later run
// that judges the same commit again with no new session. Nothing of the
// record is taken at its word: the branch must be the ticket's and this
// Builder's, or the one it takes over (TakesOver), the commit must be the one
// the daemon checkout holds as verified
// for the branch, and it must be built on the base the record names, a commit
// of origin's base branch (verified). The Builder's clone is not read.
func (r BuilderRepo) Recollect(ctx context.Context, br Branch, tip string) (Collected, error) {
	if err := r.validate(); err != nil {
		return Collected{}, err
	}
	c := Collected{Branch: br, Tip: tip}
	if err := r.verified(ctx, c); err != nil {
		return Collected{}, err
	}
	commits, err := r.commitTickets(ctx, br.Base, tip)
	if err != nil {
		return Collected{}, err
	}
	if len(commits) == 0 {
		return Collected{}, fmt.Errorf("%w: %s is at its base %s", ErrNoCommits, br.Name, short(br.Base))
	}
	// Checked again, so that a commit verified before Collect made the check
	// is not pushed on the old verification.
	if err := r.agentPaths(ctx, br.Base, tip); err != nil {
		return Collected{}, err
	}
	for _, commit := range commits {
		c.Commits = append(c.Commits, commit.ID)
	}
	return c, nil
}

// redirectWhy says what each of the git folder's redirecting names does
// (RedirectFiles, RedirectDirs).
var redirectWhy = map[string]string{
	"commondir":                    "which sends git to another folder for its config, its hooks, its objects, and its refs",
	"objects/info/alternates":      "which has git read another folder's objects as this repository's",
	"objects/info/http-alternates": "which has git read another place's objects as this repository's",
	"info/grafts":                  "which gives commits other parents than they have",
	"shallow":                      "which gives commits other parents than they have",
	"modules":                      "the git folders of submodules, each with its own config and hooks",
	"worktrees":                    "the git folders of other work trees, each with its own HEAD and config",
}

// gitFolderHeld refuses a Builder's clone whose git folder holds one of the
// names that send git elsewhere or give its commits another history
// (RedirectFiles, RedirectDirs), in whatever form, or whose .git is not a
// folder, or that holds a repository nested in it, a .git in any letter case
// anywhere below its top, before any git touches it, as noRedirects refuses
// one in a repository saasy syncs. A session can write its clone's git folder
// but for the names the boundary closes, and a nested repository's own
// settings, which no list of names closes; saasy's git takes none of it, and a
// person's git in a kept clone would run under it. The refusal is a *Refusal
// naming the path as data, with KeptNotice. A folder that cannot be read is an
// error, since what it holds cannot then be told.
func gitFolderHeld(clone string) error {
	refuse := func(path, what string) error {
		return &Refusal{Err: ErrGitFolder, Parts: []Part{
			{Text: "it holds "}, {Text: whole(path), Max: 160},
			{Text: ", " + what + ", which no clone saasy makes holds. Nothing of it is collected, and it is kept: " + KeptNotice},
		}}
	}
	gitDir := filepath.Join(clone, ".git")
	switch info, err := os.Lstat(gitDir); {
	case err != nil:
		return fmt.Errorf("reading the builder's clone's git folder %s: %w", gitDir, err)
	case !info.IsDir():
		return refuse(".git", "which is not a folder, and so names a git folder somewhere else")
	}
	for _, name := range append(append([]string{}, RedirectFiles...), RedirectDirs...) {
		path := filepath.Join(gitDir, filepath.FromSlash(name))
		switch _, err := os.Lstat(path); {
		case err == nil:
			return refuse(".git/"+name, redirectWhy[name])
		case !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR):
			return fmt.Errorf("looking for %s in the builder's clone: %w", path, err)
		}
	}
	nested := ""
	err := filepath.WalkDir(clone, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case path == gitDir:
			return filepath.SkipDir
		case path != clone && strings.EqualFold(d.Name(), ".git"):
			nested = path
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("looking through the builder's clone %s for a repository nested in it: %w", clone, err)
	}
	if nested != "" {
		rel, _ := filepath.Rel(clone, nested)
		return refuse(filepath.ToSlash(rel), "a repository nested in the clone, whose own git folder git run there takes")
	}
	return nil
}

// refusedCommit is the commit a refusal of Collect's names
// (Collected.Refused): commit, the one refused, whatever origin holds, and ""
// for no commit, the base, and from (the base, or the commit a round
// continued). No git is asked whether origin holds it: the judgement reads the
// name to know that Collect refused at all, and a refusal that named none
// under the daemon's stop would be tried again with a new session where it
// should wait for a person.
func refusedCommit(commit, base, from string) string {
	if commit == base || commit == from {
		return ""
	}
	return commit
}

// tree resolves a commit to its tree in the daemon checkout.
func (r BuilderRepo) tree(ctx context.Context, commit string) (string, error) {
	out, err := r.checkout(local).run(ctx, "rev-parse", "--verify", "--quiet", commit+"^{tree}")
	if err != nil {
		return "", fmt.Errorf("reading the tree of %s: %w", short(commit), err)
	}
	return strings.TrimSpace(out), nil
}

// headState is where a repository's HEAD points, as its upload-pack
// reports it.
type headState struct {
	// ref is the branch HEAD is attached to; "" when detached, or when an
	// unborn HEAD's branch is not reported.
	ref string
	// born is false when HEAD resolves to no commit; commit is the one it
	// resolves to.
	born   bool
	commit string
	// branch is the commit the ticket's branch is at, "" when it has none.
	branch string
}

// cloneHead reads a clone's HEAD and the ticket's branch, name. ls-remote
// asks the clone's upload-pack, so nothing but the transport touches the
// clone.
func (r BuilderRepo) cloneHead(ctx context.Context, clone, name string) (headState, error) {
	out, err := r.lsClone(ctx, clone, name)
	if err != nil {
		return headState{}, err
	}
	return parseHead(out, name), nil
}

// lsClone is a clone's upload-pack's answer for its HEAD and branch name.
func (r BuilderRepo) lsClone(ctx context.Context, clone, name string) (string, error) {
	return r.checkout(local).run(ctx, "ls-remote", "--symref", "--", clone, "HEAD", "refs/heads/"+name)
}

// Tips is where an earlier run's clone stands as its upload-pack answers:
// Branch is the commit its ticket branch is at, "" when the clone does not
// advertise the branch (its config can hide it); Head the commit its HEAD
// resolves to, "" when HEAD is unborn or not advertised (its config can hide
// HEAD too); and HeadRef the ref HEAD is on, "" when it is detached, or not
// advertised as on one.
type Tips struct {
	Branch  string
	Head    string
	HeadRef string
}

// TipsOf asks the clone of run, an earlier run of this Builder's beside this
// run's clone, where its ticket branch, branch, and its HEAD stand, and the
// ref HEAD is on, as Collect reads a clone (cloneHead), with no git run inside
// the clone: for the sweep's Spare, about a clone whose run's kept record
// names no commit, and for a gate-again of a round that committed nothing,
// whose clone must hold nothing past the commit it continued. An answer that
// holds a line it cannot read is an error, since what the clone holds is then
// not known. Its git runs in a process group of its own, as the salvage's does
// (OwnGroup), so that the end of ctx, the caller's bound on the question,
// stops the upload-pack ls-remote starts in the clone too: one a session can
// keep from answering, with a named pipe at its HEAD.
func (r BuilderRepo) TipsOf(ctx context.Context, run, branch string) (Tips, error) {
	if err := r.validate(); err != nil {
		return Tips{}, err
	}
	// Of either namespace: the sweep asks of a shadow's clone, by its record's
	// branch, as of any run's. A real run's branch may be another Builder's, one
	// that run took over: the clone asked is still in this Builder's own folder,
	// and a refusal here would keep it for good.
	_, _, ticketed := branchParts(branch)
	if !runIDRe.MatchString(run) || !ticketed && !r.ownsIn(ShadowPrefix, branch) {
		return Tips{}, fmt.Errorf("refusing to ask the clone of %q about %q: the first is not a run's ID, or the second not a branch of builder %s's nor another builder's branch of a ticket", printable(run, 80), printable(branch, 120), r.Builder)
	}
	asked := r
	asked.OwnGroup = true
	clone := filepath.Join(filepath.Dir(r.Clone), run)
	// Asked nothing where its git folder would send its upload-pack elsewhere
	// (gitFolderHeld): the sweep then keeps it, its question unanswered.
	if err := gitFolderHeld(clone); err != nil {
		return Tips{}, err
	}
	out, err := asked.lsClone(ctx, clone, branch)
	if err != nil {
		return Tips{}, err
	}
	h, err := readHead(out, branch)
	return Tips{Branch: h.branch, Head: h.commit, HeadRef: h.ref}, err
}

// readHead is parseHead held to the whole answer: every line is a ref's, a
// commit or a symbolic ref's target, then a tab and the ref's name, or the
// answer is an error naming the line, since a line passed over could hide a
// commit. A ref other than HEAD and the branch is one ls-remote's patterns
// matched by their tail (refs/remotes/origin/HEAD), and is passed over.
func readHead(out, name string) (headState, error) {
	for _, line := range strings.Split(out, "\n") {
		left, ref, tab := strings.Cut(line, "\t")
		target, symbolic := strings.CutPrefix(left, "ref: ")
		if line != "" && (!tab || ref == "" || (symbolic && target == "") || (!symbolic && !commitRe.MatchString(left))) {
			return headState{}, fmt.Errorf("the clone's answer for HEAD and %s holds a line that cannot be read: %q", name, printable(line, 120))
		}
	}
	return parseHead(out, name), nil
}

// parseHead reads `ls-remote --symref <repo> HEAD refs/heads/<name>`: a
// "ref: <target>\tHEAD" line when HEAD is attached, a "<commit>\tHEAD" line
// when it resolves to a commit, and a "<commit>\trefs/heads/<name>" line
// when the branch is there.
func parseHead(out, name string) headState {
	var h headState
	for _, line := range strings.Split(out, "\n") {
		if commit, ok := strings.CutSuffix(line, "\trefs/heads/"+name); ok && commitRe.MatchString(commit) {
			h.branch = commit
		}
		head, ok := strings.CutSuffix(line, "\tHEAD")
		if !ok {
			continue
		}
		if ref, ok := strings.CutPrefix(head, "ref: "); ok {
			h.ref = ref
		} else if commitRe.MatchString(head) {
			h.born, h.commit = true, head
		}
	}
	return h
}

// cloneExcludes returns the exclude file the status check may read: the
// clone's own .git/info/exclude when it is a plain file of sane size,
// nothing when it is absent. A symlink or a special file there is refused;
// git would follow the one and block on the other.
func (r BuilderRepo) cloneExcludes() (string, error) {
	path := filepath.Join(r.Clone, ".git", "info", "exclude")
	info, err := os.Lstat(path)
	if err != nil {
		return os.DevNull, nil // absent, or .git is not a directory
	}
	if !info.Mode().IsRegular() || info.Size() > excludeMax {
		return "", fmt.Errorf("the clone's .git/info/exclude is not a plain file under %d bytes (mode %s, %d bytes); the runner writes a few ignore patterns there, and the daemon reads nothing else from that path", excludeMax, info.Mode(), info.Size())
	}
	return path, nil
}

// cloneChanges lists what the clone's work tree holds beyond commit tip:
// modified, deleted, and untracked files, as porcelain status entries.
//
// It runs the daemon checkout's git directory over the clone's files with
// a throwaway index read from tip. The clone's .gitignore files apply, as
// tree content. Its info/exclude applies too, read as plain patterns,
// because that is where the runner lists what it links into the clone.
// Submodules are not entered: a nested repository is the builder's, and
// status would run git inside it.
func (r BuilderRepo) cloneChanges(ctx context.Context, tip string) ([]string, error) {
	excludes, err := r.cloneExcludes()
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "saasy-collect-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	git := call{
		profile: local,
		dir:     r.Checkout,
		config:  []string{"core.excludesFile=" + excludes},
		env:     []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")},
		group:   r.OwnGroup,
	}
	over := []string{"--git-dir=" + filepath.Join(r.Checkout, ".git"), "--work-tree=" + r.Clone}
	if _, err := git.run(ctx, append(over, "read-tree", tip)...); err != nil {
		return nil, err
	}
	out, err := git.run(ctx, append(over, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignore-submodules=all", "--no-renames")...)
	if err != nil {
		return nil, err
	}
	return parseStatus(out), nil
}

// parseStatus reads `status --porcelain=v1 -z` and keeps what differs
// between the index and the work tree: the second status column, plus
// untracked files. The first column compares the index with HEAD, and HEAD
// here is the daemon checkout's, which says nothing about the builder's
// branch. With --no-renames every entry is one NUL-terminated record.
func parseStatus(out string) []string {
	var entries []string
	for _, rec := range strings.Split(out, "\x00") {
		if len(rec) < 4 {
			continue
		}
		switch xy, path := rec[:2], rec[3:]; {
		case xy == "??":
			entries = append(entries, "?? "+path)
		case xy[1] != ' ':
			entries = append(entries, xy[1:]+" "+path)
		}
	}
	return entries
}

// summarize lists the first dirtyShown of changes, each whole but for its
// control characters, and counts the rest: a path is not cut here, since the
// run takes its secrets out of the message before it cuts it, and a cut
// before that could leave a secret's prefix.
func summarize(changes []string) string {
	n := min(len(changes), dirtyShown)
	shown := make([]string, 0, n)
	for _, c := range changes[:n] {
		shown = append(shown, printable(c, len(c)))
	}
	s := strings.Join(shown, ", ")
	if more := len(changes) - n; more > 0 {
		s += fmt.Sprintf(", and %d more", more)
	}
	return s
}

// commitTickets is one commit and the values of its ticket trailers.
type commitTickets struct {
	ID      string
	Tickets []string
}

// commitTickets lists the commits in base..tip, oldest first, with their
// ticket trailer values as git's own trailer parser reads them.
func (r BuilderRepo) commitTickets(ctx context.Context, base, tip string) ([]commitTickets, error) {
	out, err := r.checkout(local).run(ctx, "log", "-z", "--reverse", "--format=%H%n%(trailers:key="+TicketTrailer+",valueonly,unfold)", base+".."+tip)
	if err != nil {
		return nil, fmt.Errorf("listing commits %s..%s: %w", short(base), short(tip), err)
	}
	return parseTrailerLog(out), nil
}

// parseTrailerLog reads NUL-terminated records of a commit ID line followed
// by one trailer value per line. NUL cannot occur in a commit message and
// the ID comes first, so a message cannot forge a record or a value.
func parseTrailerLog(out string) []commitTickets {
	var commits []commitTickets
	for _, rec := range strings.Split(out, "\x00") {
		lines := strings.Split(strings.Trim(rec, "\n"), "\n")
		id := strings.TrimSpace(lines[0])
		if id == "" {
			continue
		}
		c := commitTickets{ID: id}
		for _, l := range lines[1:] {
			if v := strings.TrimSpace(l); v != "" {
				c.Tickets = append(c.Tickets, v)
			}
		}
		commits = append(commits, c)
	}
	return commits
}

// agentPaths refuses the commits of base..tip when one adds, changes,
// deletes, or renames to or from a path of which a part is, in any letter
// case, an agent folder's name: a session's git can write such a path into a
// commit with no folder ever made on disk (`git hash-object`, `git
// update-index --cacheinfo`), which no rule on the work tree sees. Each
// commit is read against its first parent, a merge too, which alone sees a
// path added and taken out again; and the tip against the base, which alone
// sees what a merge whose first parent is an older commit the base reaches
// hides. A rename is read as the delete and the add it is, so a path the base
// holds and the branch leaves alone is no reason. The refusal is a *Refusal
// naming the first such path whole, and how many more there are.
func (r BuilderRepo) agentPaths(ctx context.Context, base, tip string) error {
	git := r.checkout(local)
	out, err := git.run(ctx, "log", "-z", "--format=", "--name-only", "--no-renames", "--diff-merges=first-parent", "--root", "--no-show-signature", base+".."+tip)
	if err != nil {
		return fmt.Errorf("listing the paths the commits %s..%s touch: %w", short(base), short(tip), err)
	}
	branch, err := git.run(ctx, "diff", "-z", "--name-only", "--no-renames", base, tip)
	if err != nil {
		return fmt.Errorf("listing the paths %s changes against its base %s: %w", short(tip), short(base), err)
	}
	var found []string
	for _, p := range strings.Split(out+"\x00"+branch, "\x00") {
		// A line break git may set between a commit's paths and the next is
		// taken off, which can only make more of a path match.
		if p = strings.Trim(p, "\n"); p != "" && inAgentFolder(p) && !slices.Contains(found, p) {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		return nil
	}
	parts := []Part{{Text: "its commits touch "}, {Text: whole(found[0]), Max: 120}}
	if len(found) > 1 {
		parts = append(parts, Part{Text: fmt.Sprintf(", and %d more such path(s)", len(found)-1)})
	}
	parts = append(parts, Part{Text: "; no agent folder (" + strings.Join(AgentFolders, ", ") + "), in any letter case and at any depth, is a Builder's to change, so a branch whose commits add, change, delete, or rename one is never gated or pushed"})
	return &Refusal{Err: ErrAgentFolder, Parts: parts}
}

// inAgentFolder reports whether a part of path, with forward slashes, is an
// agent folder's name in any letter case.
func inAgentFolder(path string) bool {
	for _, part := range strings.Split(path, "/") {
		for _, dir := range AgentFolders {
			if strings.EqualFold(part, dir) {
				return true
			}
		}
	}
	return false
}

// checkTrailer refuses a commit with no ticket trailer, or with one that
// names another ticket, as a *Refusal with the commit's subject and the
// trailer's value whole.
func (r BuilderRepo) checkTrailer(ctx context.Context, c commitTickets, ticket string) error {
	want := TicketTrailer + ": " + ticket
	var problem []Part
	switch {
	case len(c.Tickets) == 0:
		problem = []Part{{Text: "has no trailer"}}
	default:
		for _, v := range c.Tickets {
			if v != ticket {
				problem = []Part{{Text: "carries the trailer " + TicketTrailer + " with the value "}, {Text: whole(v), Max: 40}}
				break
			}
		}
	}
	if problem == nil {
		return nil
	}
	subject, _ := r.checkout(local).run(ctx, "log", "-1", "--format=%s", c.ID)
	parts := []Part{{Text: "commit " + short(c.ID) + " ("}, {Text: whole(strings.TrimSpace(subject)), Max: 72}, {Text: ") "}}
	parts = append(append(parts, problem...), Part{Text: fmt.Sprintf("; every commit message on this branch ends with the line %q", want)})
	return &Refusal{Err: ErrTrailer, Parts: parts}
}

// Printable is printable for a caller outside the package: a path or an ID
// read from a repository somebody else wrote, made safe for a message.
func Printable(s string, max int) string { return printable(s, max) }

// quoted is a name or a git answer for a message, whole: quoted as Go's %q
// quotes it, and written out (cli.WrittenOut), so that no character of it
// reaches a terminal raw.
func quoted(s string) string { return cli.WrittenOut(strconv.Quote(s)) }

// printable makes builder-authored text safe to put in a message: control
// characters dropped, length bounded to max runes.
func printable(s string, max int) string {
	runes := make([]rune, 0, len(s))
	for _, r := range s {
		if !unicode.IsControl(r) {
			runes = append(runes, r)
		}
	}
	if len(runes) > max {
		return string(runes[:max]) + "..."
	}
	return string(runes)
}

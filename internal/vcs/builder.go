package vcs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/safefs"
)

// TicketTrailer is the key of the trailer every builder commit carries, as
// in "Saasy-Ticket: ex-3f9a1c2". The guard hook asks for it at commit time;
// Collect is what enforces it.
const TicketTrailer = "Saasy-Ticket"

// The namespaces of ticket branches (BuilderRepo.Prefix): a real run's,
// branchPrefix, and a shadow's, ShadowPrefix. Push refuses any other.
const (
	branchPrefix = "agent/"
	ShadowPrefix = "shadow/"
)

// The daemon checkout keeps ticket branches out of refs/heads, in namespaces
// of its own. incomingRef is where Collect lands a fetched branch,
// unverified. verifiedRef is set only when every check has passed, and is
// the only thing Push will send. Branch clears both, so a verdict never
// outlives the attempt it was given to. continuedRef is where FetchRound
// lands a ticket's branch from origin for a round, under the run's ID
// (continued), for as long as the round takes to clone from it: a clone of
// the checkout takes refs/heads alone, so no clone carries it.
const (
	incomingRef  = "refs/saasy/incoming/"
	verifiedRef  = "refs/saasy/verified/"
	continuedRef = "refs/saasy/continued/"
)

// dropTimeout bounds the deletion of a round's fetched ref, which runs
// whatever became of the caller's context (dropContinued).
const dropTimeout = 15 * time.Second

// slugMax bounds the title part of a branch name.
const slugMax = 40

var (
	builderRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	// ticketRe is the shape of a full ticket ID, the same as ticket.ValidID
	// (which this package cannot import): a prefix, one dash, seven hex
	// digits. One dash exactly is what makes "<ticket>-" an unambiguous
	// prefix of that ticket's branches and of no other ticket's.
	ticketRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,7}-[0-9a-f]{7}$`)
	// branchLeafRe is the last component of a ticket branch: the ticket ID,
	// then an optional slug.
	branchLeafRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,7}-[0-9a-f]{7}(-[a-z0-9]+)*$`)
	baseBranchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	repoNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	commitRe     = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	slugDropRe   = regexp.MustCompile(`[^a-z0-9]+`)
	// runIDRe is the shape of a run's ID, the same as the runner requires: a
	// lowercase UUID. It is the last element of a run's clone path, and the
	// only kind of name the sweep of a Builder's folder removes.
	runIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// stagedPrefix names the folder a clone, a copy for the reads, or a ticket's
// history (pulls.go) is built in before it is moved to its path. A clone's ends
// in its run's ID, which the sweep asks about.
const stagedPrefix = ".new-"

// osRename is os.Rename, a variable so a test can fail the clone swap.
var osRename = os.Rename

// BuilderRepo is one builder's repository as the daemon handles it: the
// daemon's own checkout, which talks to the remote, and the builder's
// clone, which a session works in.
//
// The rule every method keeps: git never runs with the builder's clone as
// its repository once a session may have touched it. The clone's config and
// hooks are the builder's to write, and a daemon git call that read them
// would run the builder's script with the daemon's credentials. So the
// clone is created whole from the checkout, read back only through
// upload-pack, and replaced, never updated. upload-pack is the one path
// git hardens against the repository it serves; git's own documentation
// still calls its attack surface large, which is why the minimum version
// and GIT_NO_LAZY_FETCH are enforced in git.go and the planted-clone tests
// are rerun after a git upgrade.
//
// A clone has a path of its own per run, and nothing is made at that path
// twice: a process that outlived its session keeps the sandbox it was started
// in, and with it the right to write that session's clone. What it can still
// write is then a folder no later run reads.
type BuilderRepo struct {
	// Builder is the registered builder name; it becomes a ref component.
	Builder string
	// Remote is the git URL or absolute path the daemon clones and pushes to.
	// With Origin set it is the checkout's origin by name and nothing else:
	// every call that reaches the repository goes where Origin says.
	Remote string
	// Origin, when set, is asked for the URL and the credential's header
	// before each call that reaches the repository.
	Origin Origin
	// Waiting, when set, is handed the one line that says a fetch from origin,
	// refused with a credential its host has just made, waits to be run again
	// (fetchTried).
	Waiting func(line string)
	// Checkout is the daemon's own checkout of the repo (config.Paths.Checkout).
	Checkout string
	// Clone is the builder's clone for one run (config.Paths.RunClone): a
	// folder named for the run's ID inside the folder named for the builder.
	// Branch makes it, once; the clones of the builder's earlier runs are
	// removed then. validate holds the path to that shape, since everything
	// else in the builder's folder that looks like a run's clone is deleted.
	Clone string
	// BaseBranch is the branch tickets start from and PRs target; "main"
	// when empty. Always main in v1, a parameter so stacked PRs stay a
	// config change.
	BaseBranch string
	// Spare, when set, is asked by the sweep for each earlier run's clone, by
	// the run's ID: why the clone is left in place, or "" to remove it, as for
	// a run whose verified commit never reached origin. The answer comes from
	// what the run command keeps of the run, and where that names no commit,
	// from the clone's upload-pack (TipsOf), never from git run inside the
	// clone.
	Spare func(run string) string
	// Goes, when set, is asked by the sweep before Spare whether the run that a
	// clone, or the folder a clone is being made in, is named for still goes.
	// What is named for a run that goes stays, and so does what is named for one
	// that cannot be asked about.
	Goes func(run string) (bool, error)
	// OwnGroup starts each git call in a process group of its own, as the
	// gate starts a check: the form the run's salvage takes for its collect,
	// its search, and its push, within the run's bound, so that a signal to
	// the run's group (the daemon's stop or backstop, a terminal's interrupt
	// or hang-up) ends none of them, and only the context each is given does;
	// and the form the sweep's question of an earlier clone takes (TipsOf),
	// so that the end of its context reaches the upload-pack ls-remote starts.
	// The cost: a call the run's own kill leaves runs on alone, unreached by
	// the kill of the group, and dies at its next write once the run is gone,
	// its output going through the run's pipes. A git that never writes does
	// not die so: a run killed by a signal it cannot catch, sent to its whole
	// group (kill -9 -<group>), while the sweep's question waits on a clone
	// that never answers, leaves ls-remote and its upload-pack blocked until
	// someone kills them. The daemon's stop and backstop send SIGTERM first,
	// which the run takes, and which ends the question within its bound.
	OwnGroup bool
	// Prefix is the namespace of the branches this repository makes, collects,
	// verifies, and pushes: agent/ when empty, ShadowPrefix for a shadow run's
	// shadow/<builder>/<ticket>, which a new run of the shadow pushes only where
	// origin has no such branch, and a run that continues it from the commit it
	// continued. OriginBranches and TicketBranchOf, the reads of a ticket's own
	// branch, take agent/ alone whatever it is.
	Prefix string
	// TakesOver is the one branch of another Builder that this repository
	// continues, collects, verifies, and pushes beside its own Builder's: a
	// ticket's branch keeps the name of the Builder that opened it when the
	// ticket goes to another Builder of the same repository. It is one exact
	// name, agent/<other builder>/<ticket> with or without a slug, never a
	// Builder's name or a pattern, so that a mistake of the caller's reaches one
	// branch and not another Builder's others; "" for none, as in every run on
	// a branch of its own Builder's. The caller reads the name from the ticket's
	// latest record and holds that Builder to the repository first, which this
	// package cannot know. A shadow's repository takes none (validate).
	TakesOver string
}

// prefix is the repository's branch namespace (Prefix).
func (r BuilderRepo) prefix() string {
	if r.Prefix == "" {
		return branchPrefix
	}
	return r.Prefix
}

// Branch is a ticket branch the daemon created.
type Branch struct {
	// Name is agent/<builder>/<ticket>-<slug>.
	Name string `json:"name"`
	// Ticket is the ticket ID the branch belongs to.
	Ticket string `json:"ticket"`
	// Base is the commit of origin's base branch the branch started from.
	// Collect verifies against it, and the gate diffs against it.
	Base string `json:"base"`
	// From is the commit the run's clone started at: "" for a new run, read as
	// Base; for a round, which continues the branch where origin holds it
	// (FetchRound and ContinueAt), that commit, and Collect holds the commits
	// beyond it to the round's own rules besides holding the branch from Base
	// as a new run's.
	From string `json:"from,omitempty"`
}

// RepoName derives the checkout directory name from a remote:
// "git@github.com:org/api.git" and "https://github.com/org/api" both give
// "api".
func RepoName(remote string) (string, error) {
	s := strings.TrimSuffix(strings.TrimRight(remote, "/"), ".git")
	name := s[strings.LastIndexAny(s, "/:")+1:]
	if !repoNameRe.MatchString(name) {
		return "", fmt.Errorf("cannot derive a repo name from remote %q: its last path segment must be letters, digits, dots, dashes, or underscores", remote)
	}
	return name, nil
}

var (
	scpRemoteRe = regexp.MustCompile(`^[A-Za-z0-9._-]+@([^:/]+):(.+)$`)
	urlRemoteRe = regexp.MustCompile(`^(?:https|ssh)://(?:[A-Za-z0-9._-]+@)?([^:/]+)(?::[0-9]+)?/(.+)$`)
)

// SplitRemote reads the host and the path after it out of a remote in one
// of the two forms a code host names a repository by, ssh's short form
// ("git@github.com:org/api.git") or an https or ssh URL
// ("https://github.com/org/api"), the path with its slashes and its .git
// taken off the ends; ok is false for anything else, a folder on this
// machine among it. codehost.ParseRemote holds what it gives to a host, an
// owner, and a name, and RepoKey folds it into a repository's key.
func SplitRemote(remote string) (host, path string, ok bool) {
	m := scpRemoteRe.FindStringSubmatch(remote)
	if m == nil {
		m = urlRemoteRe.FindStringSubmatch(remote)
	}
	if m == nil {
		return "", "", false
	}
	return m[1], strings.TrimSuffix(strings.Trim(m[2], "/"), ".git"), true
}

// RepoKey is a repository's identity: its remote's host, owner, and name as
// SplitRemote reads them, codehost.ParseRemote's way, with letter case folded,
// so that "git@github.com:Org/API.git" and "https://github.com/org/api" are
// one repository, github.com/org/api; a remote that names no code host, a
// folder on this machine, is its own key, its trailing slashes taken off. Two
// Builders whose remotes give one key share the repository's checkout and its
// lock and carry the same tags, and the tier rule counts them together where
// both take tasks.
func RepoKey(remote string) string {
	host, path, ok := SplitRemote(remote)
	if !ok {
		if trimmed := strings.TrimRight(remote, "/"); trimmed != "" {
			return trimmed
		}
		return remote
	}
	return strings.ToLower(host + "/" + path)
}

// BranchName builds agent/<builder>/<ticket>-<slug>. The slug is the title
// in lowercase ASCII with every other run of characters turned into one
// dash, so the result is always a valid ref; a title with nothing usable
// gives agent/<builder>/<ticket>.
func BranchName(builder, ticket, title string) (string, error) {
	if !builderRe.MatchString(builder) {
		return "", fmt.Errorf("builder name %q must be 1 to 32 lowercase letters, digits, or dashes, starting with a letter (it becomes a branch and a directory name)", builder)
	}
	if !ticketRe.MatchString(ticket) {
		return "", fmt.Errorf("ticket %q is not a ticket ID; pass the full ID, such as ex-3f9a1c2", ticket)
	}
	slug := slugDropRe.ReplaceAllString(strings.ToLower(title), "-")
	slug = strings.Trim(slug, "-")
	if len(slug) > slugMax {
		slug = strings.TrimRight(slug[:slugMax], "-")
	}
	name := branchPrefix + builder + "/" + ticket
	if slug != "" {
		name += "-" + slug
	}
	return name, nil
}

func (r BuilderRepo) baseBranch() string {
	if r.BaseBranch == "" {
		return "main"
	}
	return r.BaseBranch
}

func (r BuilderRepo) validate() error {
	if !builderRe.MatchString(r.Builder) {
		return fmt.Errorf("builder name %q must be 1 to 32 lowercase letters, digits, or dashes, starting with a letter", r.Builder)
	}
	if r.Remote == "" {
		return fmt.Errorf("builder %q has no remote", r.Builder)
	}
	if !filepath.IsAbs(r.Checkout) || !filepath.IsAbs(r.Clone) {
		return fmt.Errorf("builder %q: checkout %q and clone %q must be absolute paths from config.Paths", r.Builder, r.Checkout, r.Clone)
	}
	checkout, clone := filepath.Clean(r.Checkout), filepath.Clean(r.Clone)
	if checkout == clone {
		return fmt.Errorf("builder %q: the daemon checkout and the builder's clone are the same directory %s; they are separate repositories by design", r.Builder, checkout)
	}
	if within(clone, checkout) || within(checkout, clone) {
		return fmt.Errorf("builder %q: the daemon checkout %s and the builder's clone %s must not contain one another; clones are deleted and the checkout is the daemon's alone", r.Builder, checkout, clone)
	}
	// Clones are removed, a run's own and the ones before it in the same
	// folder, so the path must be one that can only be a run's clone: a wrong
	// path here would delete whatever it named, or what lies beside it.
	if !runIDRe.MatchString(filepath.Base(clone)) || filepath.Base(filepath.Dir(clone)) != r.Builder {
		return fmt.Errorf("builder %q: clone path %s must be a folder named for the run's ID inside one named for the builder, as config.Paths.RunClone builds it", r.Builder, clone)
	}
	if !baseBranchRe.MatchString(r.baseBranch()) {
		return fmt.Errorf("builder %q: base branch %q must be a plain branch name such as main", r.Builder, r.baseBranch())
	}
	if p := r.prefix(); p != branchPrefix && p != ShadowPrefix {
		return fmt.Errorf("builder %q: branch namespace %q is neither %s nor %s", r.Builder, p, branchPrefix, ShadowPrefix)
	}
	if r.TakesOver == "" {
		return nil
	}
	switch of, _, ok := branchParts(r.TakesOver); {
	case !ok:
		return fmt.Errorf("builder %q: the branch to take over, %q, is not a ticket branch, %s<builder>/<ticket> with or without a slug", r.Builder, printable(r.TakesOver, 120), branchPrefix)
	case of == r.Builder:
		return fmt.Errorf("builder %q: the branch to take over, %s, is the builder's own", r.Builder, r.TakesOver)
	case r.prefix() != branchPrefix:
		return fmt.Errorf("builder %q: a repository of %s branches takes over none, and %s was named; a shadow goes on under its own builder alone", r.Builder, r.prefix(), r.TakesOver)
	}
	return nil
}

// within reports whether path is strictly inside dir. Both are clean and
// absolute.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// owns reports whether name is a ticket branch of this builder, or the one
// branch of another's it takes over. Collect and Push refuse anything else, so
// a caller's mistake cannot reach main or any other branch of another
// builder's.
func (r BuilderRepo) owns(name string) bool { return r.ownsIn(r.prefix(), name) || r.takesOver(name) }

// takesOver reports whether name is the one branch of another builder this
// repository goes on with (TakesOver), by its whole name. The form is held
// here as well as in validate, so that a value validate would refuse owns
// nothing.
func (r BuilderRepo) takesOver(name string) bool {
	of, _, ok := branchParts(name)
	return ok && name == r.TakesOver && of != r.Builder && r.prefix() == branchPrefix
}

// owned are the names of the branches owns takes, for a refusal.
func (r BuilderRepo) owned() string {
	own := r.prefix() + r.Builder + "/<ticket> branches"
	if r.TakesOver != "" {
		return own + " and " + printable(r.TakesOver, 120) + ", the one branch it takes over"
	}
	return own
}

// ownsIn is owns in the namespace prefix.
func (r BuilderRepo) ownsIn(prefix, name string) bool {
	leaf, ok := strings.CutPrefix(name, prefix+r.Builder+"/")
	return ok && branchLeafRe.MatchString(leaf)
}

// ShadowBranch is a shadow run's branch, shadow/<builder>/<ticket>, refused
// as BranchName refuses.
func ShadowBranch(builder, ticket string) (string, error) {
	name, err := BranchName(builder, ticket, "")
	return ShadowPrefix + strings.TrimPrefix(name, branchPrefix), err
}

// ownsFor reports whether name is this builder's branch for that ticket, or
// the one it takes over and that ticket's: the ticket ID itself, or the ID and
// a slug.
func (r BuilderRepo) ownsFor(name, ticket string) bool {
	if !r.owns(name) || !ticketRe.MatchString(ticket) {
		return false
	}
	leaf := name[strings.LastIndexByte(name, '/')+1:]
	return leaf == ticket || strings.HasPrefix(leaf, ticket+"-")
}

// checkout is a git call in the daemon's checkout.
func (r BuilderRepo) checkout(p profile) call {
	return call{profile: p, dir: r.Checkout, group: r.OwnGroup}
}

// toOrigin is a git call in the daemon's checkout that reaches origin, and
// the address it names origin by (reach): with no Origin, origin itself,
// whose address is Remote (EnsureCheckout holds the checkout to it), with the
// global config for a URL and with none for a folder (remoteProfile).
func (r BuilderRepo) toOrigin(ctx context.Context) (call, string, error) {
	return r.reach(ctx, r.Checkout, "origin")
}

// revParse resolves rev to a commit in the daemon checkout.
func (r BuilderRepo) revParse(ctx context.Context, rev string) (string, error) {
	out, err := r.checkout(local).run(ctx, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// EnsureCheckout makes the daemon's checkout exist and current: cloned from
// the remote when missing, origin's base branch fetched, HEAD detached. The
// detached HEAD is what lets the daemon move local branch refs freely
// without the work tree ever disagreeing with a checked-out branch.
func (r BuilderRepo) EnsureCheckout(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	base := r.baseBranch()
	info, err := os.Stat(r.Checkout)
	switch {
	case errors.Is(err, os.ErrNotExist):
		parent := filepath.Dir(r.Checkout)
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", parent, err)
		}
		// Run from the parent so no stray repo config applies to the clone.
		clone, addr, err := r.reach(ctx, parent, r.Remote)
		if err != nil {
			return err
		}
		if _, err := clone.run(ctx, "clone", "--quiet", "--template=", "--", addr, r.Checkout); err != nil {
			return fmt.Errorf("cloning %s into the daemon checkout %s: %w", r.Remote, r.Checkout, err)
		}
		// Cloned from Origin's URL: the checkout keeps Remote as its origin's
		// name, and is given the URL at every call.
		if addr != r.Remote {
			if _, err := r.checkout(local).run(ctx, "config", "remote.origin.url", r.Remote); err != nil {
				return err
			}
		}
	case err != nil:
		return fmt.Errorf("daemon checkout %s: %w", r.Checkout, err)
	case !info.IsDir():
		return fmt.Errorf("daemon checkout %s exists and is not a directory; move it away and rerun", r.Checkout)
	default:
		out, err := r.checkout(local).run(ctx, "config", "--get", "remote.origin.url")
		if err != nil {
			return fmt.Errorf("%s exists but is not a checkout with an origin; move it away and rerun so the daemon can clone %s: %w", r.Checkout, r.Remote, err)
		}
		// By the repository's key, not the remote's spelling: the checkout is
		// the repository's, shared by its Builders, and its origin is named as
		// the Builder that first made it named it.
		if got := strings.TrimSpace(out); RepoKey(got) != RepoKey(r.Remote) {
			return fmt.Errorf("daemon checkout %s tracks %s, which is not the repository builder %q is registered with, %s (its key %s, the checkout's %s); fix the charter, or move the checkout away so it is cloned again", r.Checkout, printable(got, 200), r.Builder, r.Remote, RepoKey(r.Remote), printable(RepoKey(got), 200))
		}
	}

	// The fetch starts no housekeeping in the checkout (housekeepingOff), and
	// is tried again where the host refused a credential it has just made
	// (fetchTried).
	fetch, addr, err := r.toOrigin(ctx)
	if err != nil {
		return err
	}
	fetch.config = append(fetch.config, housekeepingOff...)
	if err := r.fetchTried(ctx, "the fetch of "+base+" from "+r.Remote, fetch, "fetch", "--quiet", "--no-recurse-submodules", addr, "+refs/heads/"+base+":refs/remotes/origin/"+base); err != nil {
		return fmt.Errorf("fetching %s from %s: %w (the daemon branches from origin/%s only, so a run cannot start without it; an empty remote needs a first commit on %s)", base, r.Remote, err, base, base)
	}

	_, err = r.checkout(local).run(ctx, "symbolic-ref", "--quiet", "HEAD")
	switch {
	case err == nil:
		if _, err := r.checkout(local).run(ctx, "checkout", "--quiet", "--force", "--detach", "refs/remotes/origin/"+base); err != nil {
			return fmt.Errorf("detaching the daemon checkout %s: %w", r.Checkout, err)
		}
	case exitCode(err) != 1: // 1 is "HEAD is already detached"
		return fmt.Errorf("daemon checkout %s: %w", r.Checkout, err)
	}
	return nil
}

// refresh is EnsureCheckout plus the base commit, mirrored onto the
// checkout's local base branch so a clone made from the checkout sees it as
// origin/<base>, and checked out in the checkout's own work tree: the
// prefetch runs there, for a round as for a new run, and must read the
// dependency list of origin's base branch as fetched, not the one of
// whichever commit the checkout was first made at.
func (r BuilderRepo) refresh(ctx context.Context) (string, error) {
	if err := r.EnsureCheckout(ctx); err != nil {
		return "", err
	}
	base, err := r.revParse(ctx, "refs/remotes/origin/"+r.baseBranch())
	if err != nil {
		return "", fmt.Errorf("resolving origin/%s in %s: %w", r.baseBranch(), r.Checkout, err)
	}
	if _, err := r.checkout(local).run(ctx, "update-ref", "refs/heads/"+r.baseBranch(), base); err != nil {
		return "", err
	}
	if _, err := r.checkout(local).run(ctx, "checkout", "--quiet", "--force", "--detach", base); err != nil {
		return "", fmt.Errorf("putting the daemon checkout %s at origin/%s: %w", r.Checkout, r.baseBranch(), err)
	}
	return base, nil
}

// FreshClone makes the builder's clone on the base branch at origin's
// current commit, for a session that has no ticket (chat). Like Branch, it
// makes a new clone at a path of its own and removes the ones before it: a
// clone is never reused, because the daemon cannot bring one up to date
// without running git inside it.
func (r BuilderRepo) FreshClone(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	if _, err := r.refresh(ctx); err != nil {
		return err
	}
	return r.provision(ctx, r.baseBranch())
}

// Branch starts a ticket: it fetches origin's base branch into the daemon
// checkout, removes the clones of the builder's earlier runs, and makes this
// run's clone from the checkout with agent/<builder>/<ticket>-<slug> checked
// out at that commit. No clone's refs are ever consulted, so a local main
// that points elsewhere changes nothing. An earlier attempt at the same
// ticket starts over from the new base, and what was collected from it can
// no longer be pushed.
func (r BuilderRepo) Branch(ctx context.Context, ticket, title string) (Branch, error) {
	if err := r.validate(); err != nil {
		return Branch{}, err
	}
	name, err := BranchName(r.Builder, ticket, title)
	if err != nil {
		return Branch{}, err
	}
	base, err := r.refresh(ctx)
	if err != nil {
		return Branch{}, err
	}
	return r.branchAt(ctx, name, ticket, base, "")
}

// BranchAt is Branch without the fetch: it makes the run's clone at base,
// the commit Base returned, which must still be what the daemon checkout
// holds as origin's base branch. The run command calls Base first, checks
// what it can of the run at that commit and prefetches there, and then makes
// the clone at the same commit: what was checked is what the session starts
// from, whatever origin did in between.
func (r BuilderRepo) BranchAt(ctx context.Context, ticket, title, base string) (Branch, error) {
	if err := r.validate(); err != nil {
		return Branch{}, err
	}
	name, err := BranchName(r.Builder, ticket, title)
	if err != nil {
		return Branch{}, err
	}
	if !commitRe.MatchString(base) {
		return Branch{}, fmt.Errorf("%q is not a commit ID from Base", base)
	}
	held, err := r.revParse(ctx, "refs/remotes/origin/"+r.baseBranch())
	if err != nil {
		return Branch{}, fmt.Errorf("resolving origin/%s in %s: %w", r.baseBranch(), r.Checkout, err)
	}
	if held != base {
		return Branch{}, fmt.Errorf("the daemon checkout holds origin/%s at %s, not at %s as Base returned it; fetch the base again", r.baseBranch(), short(held), short(base))
	}
	// The checkout's local base branch is what the clone sees as
	// origin/<base>: put there again, in case anything moved it since Base.
	if _, err := r.checkout(local).run(ctx, "update-ref", "refs/heads/"+r.baseBranch(), base); err != nil {
		return Branch{}, err
	}
	return r.branchAt(ctx, name, ticket, base, "")
}

// FetchRound is the first of a round's two calls, made before the run is
// checked and prefetched for: name, the ticket's existing branch, fetched from
// origin into the daemon checkout under refs/saasy/continued/<run>/<name>, the
// run's ID being the last element of the clone's path (continued), and never
// under refs/heads/, so that no clone of the checkout carries it (a clone
// takes refs/heads alone); what origin answered held to commit, the commit an
// earlier run of the ticket left the branch at, by its ID, a branch origin
// holds anywhere else refused as a person's work; and base, the base the
// earlier run recorded, held to be an ancestor of commit and a commit of
// origin's base branch as Base left the checkout holding it
// (refs/remotes/origin/<base branch>), as the gate holds a verified commit's
// base (verified), each refusal naming both. Nothing is checked out: the
// checkout's work tree is left where Base put it, detached at origin's base
// branch as Base fetched it, so that the prefetch run in it reads a dependency
// list a person merged, never one a session wrote. The name's ownership and
// the IDs' form are held before any git. Every refusal comes before any clone,
// and leaves the earlier run's clone and the ticket's verified ref as they
// were; the ref it fetched is deleted on each, whatever became of ctx
// (dropContinued). It returns the Branch to hand ContinueAt, From set to
// commit, with no clone made. It decides nothing: the commit is the caller's,
// read from the latest record, and origin is held to it.
//
// A run refused between the two calls leaves its ref until the ticket's next
// clone, which deletes it (clearTicketRefs), whichever Builder of the
// repository makes that clone: the daemon checkout is one per repository, and
// the ticket may have gone to another of its Builders since. No later run can
// take it: ContinueAt reads the ref of its own run's ID alone, and a later run
// has another ID, so a From that run read from a record is refused, though the
// ref left holds the same commit.
//
// A caller keeps this order: Base; FetchRound; the checks at the recorded
// base (its gate settings, its protected files), which is not Base's commit for
// a round; the prefetch in the checkout as Base left it; ContinueAt.
func (r BuilderRepo) FetchRound(ctx context.Context, ticket, name, base, commit string) (Branch, error) {
	if err := r.validate(); err != nil {
		return Branch{}, err
	}
	if err := r.roundForm(ticket, name, base, commit); err != nil {
		return Branch{}, err
	}
	refused := func(err error) (Branch, error) { return Branch{}, r.dropContinued(ctx, name, err) }
	fetch, addr, err := r.toOrigin(ctx)
	if err != nil {
		return refused(err)
	}
	// --refmap= keeps git from updating refs/remotes/origin/<name> beside the
	// ref named here, as it does from the configured refspec of a remote
	// fetched by its name. The fetch starts no housekeeping (housekeepingOff),
	// and is tried again where the host refused a credential it has just made
	// (fetchTried).
	ref := r.continued(name)
	fetch.config = append(fetch.config, housekeepingOff...)
	if err := r.fetchTried(ctx, "the fetch of "+name+" from "+r.Remote+" to continue it", fetch, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--refmap=", addr, "+refs/heads/"+name+":"+ref); err != nil {
		return refused(fmt.Errorf("fetching %s from %s to continue it: %w", name, r.Remote, err))
	}
	at, err := r.revParse(ctx, ref)
	if err != nil {
		return refused(fmt.Errorf("reading %s as fetched from %s: %w", name, r.Remote, err))
	}
	if at != commit {
		return refused(fmt.Errorf("refusing to continue %s: origin holds it at %s, not at %s, the commit the run was to continue; a branch that moved since its last run is a person's work", name, short(at), short(commit)))
	}
	if err := r.holdRoundBase(ctx, name, base, commit); err != nil {
		return refused(err)
	}
	return Branch{Name: name, Ticket: ticket, Base: base, From: commit}, nil
}

// continued is the ref FetchRound fetches name into for this run, and the
// one ref ContinueAt holds a round's From to: under the run's ID, the last
// element of the clone's path as validate reads it, cleaned, which validate
// holds to a run's ID, so that the ref another run fetched is never this
// run's. A path that ends in "/." names the same run as one that does not.
func (r BuilderRepo) continued(name string) string {
	return continuedRef + filepath.Base(filepath.Clean(r.Clone)) + "/" + name
}

// ContinueAt is BranchAt for a round, the second of its two calls, made once
// the run is checked and prefetched for: the run's clone made on round.Name,
// the ticket's existing branch, at round.From, with no new branch and no name
// built from a title. Where BranchAt takes origin's base branch as the
// checkout holds it now, ContinueAt takes the base the earlier run recorded,
// which origin's branch may have moved past, held again as FetchRound holds
// it, and moves the checkout's local base branch there by reference alone, so
// that the clone's origin/<base branch> is the base the round is judged from;
// the work tree is left where it was, at origin's base branch as Base put it.
// A round's From comes from FetchRound of the same run, and never from a
// record: the ref FetchRound fetched under this run's ID must hold it, and a
// From it does not hold is refused, though a ref another run fetched holds the
// same commit. The name's ownership and the IDs' form are held before any git.
// Once they are held, the fetched ref is deleted on every refusal, on any
// error of the clone, and once the clone is made, whatever became of ctx
// (dropContinued); a refusal of the form, or of the repository's own paths
// (validate), is made before any git and deletes nothing. The clone's branchAt
// deletes the continued refs other runs left of the ticket's branches
// (clearTicketRefs). It returns the Branch with From set, as FetchRound gave
// it.
func (r BuilderRepo) ContinueAt(ctx context.Context, round Branch) (Branch, error) {
	if err := r.validate(); err != nil {
		return Branch{}, err
	}
	name := round.Name
	if err := r.roundForm(round.Ticket, name, round.Base, round.From); err != nil {
		return Branch{}, err
	}
	refused := func(err error) (Branch, error) { return Branch{}, r.dropContinued(ctx, name, err) }
	if at, err := r.revParse(ctx, r.continued(name)); err != nil || at != round.From {
		return refused(fmt.Errorf("refusing to continue %s at %s: FetchRound did not fetch it at that commit in this run, and a round continues only the commit FetchRound held origin's branch to, never one a record names", name, short(round.From)))
	}
	if err := r.holdRoundBase(ctx, name, round.Base, round.From); err != nil {
		return refused(err)
	}
	if _, err := r.checkout(local).run(ctx, "update-ref", "refs/heads/"+r.baseBranch(), round.Base); err != nil {
		return refused(err)
	}
	br, err := r.branchAt(ctx, name, round.Ticket, round.Base, round.From)
	if err := r.dropContinued(ctx, name, err); err != nil {
		return Branch{}, err
	}
	return br, nil
}

// roundForm holds a round's names and commits to their form, before any git:
// name is this Builder's branch of ticket, or the one it takes over, and base
// and commit are commit IDs.
func (r BuilderRepo) roundForm(ticket, name, base, commit string) error {
	if !r.ownsFor(name, ticket) {
		return fmt.Errorf("refusing to continue %q: it is not builder %s's branch of ticket %s; a round of its continues only %s", printable(name, 120), r.Builder, printable(ticket, 40), r.owned())
	}
	if !commitRe.MatchString(base) || !commitRe.MatchString(commit) {
		return fmt.Errorf("refusing to continue %s: its base %q and the commit %q to continue at must be commit IDs", name, printable(base, 80), printable(commit, 80))
	}
	return nil
}

// holdRoundBase holds base, the base an earlier run of the ticket recorded,
// to be an ancestor of commit, the commit the round continues name at, and a
// commit of origin's base branch as the checkout holds it, as verified holds
// a collected branch's base: a commit of the branch's own named as its base
// would have the round judged by its own gate settings.
func (r BuilderRepo) holdRoundBase(ctx context.Context, name, base, commit string) error {
	git := r.checkout(local)
	if _, err := git.run(ctx, "merge-base", "--is-ancestor", base, commit); err != nil {
		if exitCode(err) != 1 {
			return fmt.Errorf("checking %s against its base %s: %w", name, short(base), err)
		}
		return fmt.Errorf("refusing to continue %s: its base %s is not an ancestor of %s, the commit the run was to continue", name, short(base), short(commit))
	}
	return r.inBase(ctx, "continue", name, base, "a round's base is the commit of the base branch its branch was started from")
}

// inBase holds base, the base a record names, to be a commit of origin's base
// branch as the checkout holds it, refusing to do what to name otherwise, and
// saying why; the refusal is marked errNotInBase, git's own failure not.
func (r BuilderRepo) inBase(ctx context.Context, what, name, base, why string) error {
	origin := "refs/remotes/origin/" + r.baseBranch()
	if _, err := r.checkout(local).run(ctx, "merge-base", "--is-ancestor", base, origin); err != nil {
		if exitCode(err) != 1 {
			return fmt.Errorf("checking the base %s of %s against origin's %s: %w", short(base), name, r.baseBranch(), err)
		}
		return marked{fmt.Errorf("refusing to %s %s: its base %s is not a commit of origin's %s as the daemon checkout holds it (%s); %s", what, name, short(base), r.baseBranch(), origin, why), errNotInBase}
	}
	return nil
}

// ShadowAt is BranchAt for a shadow run, made after Base and the run's checks
// at base: the run's clone made on shadow/<builder>/<ticket> at base, the base
// the real run's claim recorded, which origin's base branch may have moved
// past, held to be a commit of origin's base branch as the checkout holds it
// (HoldShadowBase), as holdRoundBase holds a round's; the checkout's local
// base branch moved there by reference alone, so that the clone's
// origin/<base branch> is the base the shadow is judged from, and the work
// tree left where Base put it. The repository's Prefix is ShadowPrefix.
func (r BuilderRepo) ShadowAt(ctx context.Context, ticket, base string) (Branch, error) {
	if err := r.validate(); err != nil {
		return Branch{}, err
	}
	name, err := ShadowBranch(r.Builder, ticket)
	if err != nil {
		return Branch{}, err
	}
	if r.prefix() != ShadowPrefix {
		return Branch{}, fmt.Errorf("refusing to make %s: the repository makes %s branches", name, r.prefix())
	}
	if err := r.HoldShadowBase(ctx, ticket, base); err != nil {
		return Branch{}, err
	}
	if _, err := r.checkout(local).run(ctx, "update-ref", "refs/heads/"+r.baseBranch(), base); err != nil {
		return Branch{}, err
	}
	return r.branchAt(ctx, name, ticket, base, "")
}

// HoldShadowBase holds base, the real run's recorded base a shadow of ticket
// starts from, to be a commit ID and a commit of origin's base branch as the
// checkout holds it after Base: the run asks it before its checks at base,
// and ShadowAt again.
func (r BuilderRepo) HoldShadowBase(ctx context.Context, ticket, base string) error {
	if !commitRe.MatchString(base) {
		return fmt.Errorf("refusing to shadow ticket %s: its real run's base %q is not a commit ID", printable(ticket, 40), printable(base, 80))
	}
	return r.inBase(ctx, "shadow", "ticket "+ticket, base, "a shadow starts from the base its real run's claim recorded")
}

// dropContinued deletes the ref FetchRound fetched name into for this run,
// whatever became of ctx: under a context detached from it and bounded by
// dropTimeout, as the records' head is read after a commit
// (ticket.Service.head), so that a run cancelled once the fetch has run
// leaves no ticket's branch in the checkout. It returns err, joined with the
// deletion's own error when there is one.
func (r BuilderRepo) dropContinued(ctx context.Context, name string, err error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropTimeout)
	defer cancel()
	if _, derr := r.checkout(local).run(ctx, "update-ref", "-d", r.continued(name)); derr != nil {
		return errors.Join(err, fmt.Errorf("deleting %s, fetched to continue it, from the daemon checkout: %w", name, derr))
	}
	return err
}

// branchAt clears the ticket's refs and makes the run's clone on name at
// from, or at base when from is "". The checkout's local base branch is at
// base: refresh put it there, and BranchAt and ContinueAt again.
func (r BuilderRepo) branchAt(ctx context.Context, name, ticket, base, from string) (Branch, error) {
	git := r.checkout(local)
	if err := r.clearTicketRefs(ctx, ticket); err != nil {
		return Branch{}, err
	}
	at := base
	if from != "" {
		at = from
	}
	// The branch exists in the checkout only long enough to be cloned from.
	if _, err := git.run(ctx, "update-ref", "refs/heads/"+name, at); err != nil {
		return Branch{}, fmt.Errorf("creating %s in the daemon checkout: %w", name, err)
	}
	perr := r.provision(ctx, name)
	if _, err := git.run(ctx, "update-ref", "-d", "refs/heads/"+name); err != nil && perr == nil {
		perr = err
	}
	if perr != nil {
		return Branch{}, perr
	}
	return Branch{Name: name, Ticket: ticket, Base: base, From: from}, nil
}

// clearTicketRefs deletes every incoming and verified ref the checkout holds
// for a ticket, and every continued ref of its branches that another run
// fetched (FetchRound) and left, refused between its two calls: under any
// slug, and under the name of any Builder. The slug comes from the ticket's
// title, so a retitled ticket gets a new branch name, and a pass given to the
// old name must not stay pushable; and a ticket that goes to another Builder
// of the repository keeps its first Builder's branch, so a pass or a fetch of
// that branch by either is as stale, and either may be the one that clones
// next. A ticket has one real run going at most, so nothing another run is
// using is taken. A shadow's clone clears its own Builder's shadow of the
// ticket alone: another Builder's shadow, and the real run's branch, are other
// work, which may be going. This run's own continued ref is dropContinued's to
// delete.
func (r BuilderRepo) clearTicketRefs(ctx context.Context, ticket string) error {
	git := r.checkout(local)
	among := r.prefix()
	if among == ShadowPrefix {
		among += r.Builder + "/"
	}
	out, err := git.run(ctx, "for-each-ref", "--format=%(refname)", incomingRef+among, verifiedRef+among, continuedRef)
	if err != nil {
		return fmt.Errorf("listing collected branches of ticket %s: %w", ticket, err)
	}
	own := r.continued("")
	for _, ref := range strings.Fields(out) {
		// refs/saasy/<namespace>/<branch>, a continued one's behind the ID of the
		// run that fetched it, this run's own left alone.
		branch, ok := strings.CutPrefix(ref, continuedRef)
		if ok {
			if strings.HasPrefix(ref, own) {
				continue
			}
			_, branch, _ = strings.Cut(branch, "/")
		} else {
			branch = strings.TrimPrefix(strings.TrimPrefix(ref, incomingRef), verifiedRef)
		}
		of := ticketBranch(branch, ticket)
		if r.prefix() == ShadowPrefix {
			of = r.ownsFor(branch, ticket)
		}
		if !of {
			continue
		}
		if _, err := git.run(ctx, "update-ref", "-d", ref); err != nil {
			return err
		}
	}
	return nil
}

// sweep removes what earlier runs left in the builder's folder: their clones,
// each named for its run's ID, and the staging folder of a run that was killed
// while cloning. What a run that still goes put there stays, unsaid, and what
// one put there that cannot be asked about stays and is said (Goes); so does a
// clone Spare names a reason to keep, said in one line naming the run and why.
// A clone that cannot be removed whole is left for the next run to try again.
// Anything else in the folder is refused, but for the one file macOS leaves in
// a folder it has shown: sweep deletes what saasy put there and nothing a
// person did.
func (r BuilderRepo) sweep(parent string) error {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return fmt.Errorf("reading the builder's folder %s: %w", parent, err)
	}
	// Every name is judged before anything is deleted: a folder that holds
	// something that is not a run's is left whole.
	var remove []string
	spared, unknown := map[string]string{}, map[string]error{}
	for _, e := range entries {
		path := filepath.Join(parent, e.Name())
		if run := strings.TrimPrefix(e.Name(), stagedPrefix); r.Goes != nil && runIDRe.MatchString(run) {
			// Before Spare: a run in its gate has pushed already, so its record
			// alone would have its clone removed under it.
			goes, err := r.Goes(run)
			if err != nil {
				unknown[e.Name()] = err
			}
			if goes || err != nil {
				continue
			}
		}
		switch {
		case runIDRe.MatchString(e.Name()) && r.Spare != nil:
			if why := r.Spare(e.Name()); why != "" {
				spared[e.Name()] = why
			} else {
				remove = append(remove, path)
			}
		case runIDRe.MatchString(e.Name()), strings.HasPrefix(e.Name(), stagedPrefix):
			remove = append(remove, path)
		case e.Name() == finderFile && e.Type().IsRegular():
			// Left by macOS when the folder was opened to look at a kept
			// clone. It is nobody's work.
			remove = append(remove, path)
		default:
			return fmt.Errorf("refusing to start a run of builder %q: %s is neither a run's clone nor saasy's to delete, and the builder's folder holds the clones of its runs and nothing else. Move it away and rerun (an older saasy kept the clone itself at %s)", r.Builder, path, parent)
		}
	}
	for name, err := range unknown {
		slog.Warn("an earlier run's clone is kept, since whether the run still goes could not be told: leave it where it is, and the builder's next run asks again; "+KeptNotice, "builder", r.Builder, "clone", filepath.Join(parent, name), "error", err)
	}
	for run, why := range spared {
		slog.Warn("an earlier run's clone is kept: remove it by hand once its work is no longer wanted, or a gate-again that pushes its commit removes it; "+KeptNotice, "builder", r.Builder, "run", run, "clone", filepath.Join(parent, run), "why", why)
	}
	for _, path := range remove {
		if err := discard(path); err != nil {
			slog.Warn("an earlier run's clone was not fully removed; the next run retries", "path", path, "error", err)
		}
	}
	return nil
}

// finderFile is the file macOS's Finder leaves in a folder it has shown.
const finderFile = ".DS_Store"

// Base fetches origin's base branch into the daemon checkout and returns the
// commit a run started now would begin from. The run command asks for it
// before it makes a clone, to check what it can of a run while refusing it
// still costs nothing, and then makes the clone at this commit with
// BranchAt. A round asks for it too, before FetchRound, which holds the base
// the round's earlier run recorded to be a commit of the base branch Base
// fetched; and a round's prefetch runs in the checkout as Base left it, as a
// new run's does.
func (r BuilderRepo) Base(ctx context.Context) (string, error) {
	if err := r.validate(); err != nil {
		return "", err
	}
	return r.refresh(ctx)
}

// OnOrigin lists the branches of a ticket that origin already holds, under
// any title and any builder's name: the ticket's ID alone, or the ID and a
// slug. A branch that is there cannot be pushed to again, since a new run
// starts from the base and Push never forces; and a ticket that was retitled
// since would get a second branch and a second pull request beside the first.
func (r BuilderRepo) OnOrigin(ctx context.Context, ticket string) ([]string, error) {
	at, err := r.OriginBranches(ctx, ticket)
	if err != nil {
		return nil, err
	}
	found := make([]string, 0, len(at))
	for name := range at {
		found = append(found, name)
	}
	sort.Strings(found)
	return found, nil
}

// OriginBranches is OnOrigin with the commit origin holds each branch at. A
// run that judges a verified commit again uses it: a push that went through
// before its pull request failed left the branch on origin at that commit,
// and at no other.
func (r BuilderRepo) OriginBranches(ctx context.Context, ticket string) (map[string]string, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if !ticketRe.MatchString(ticket) {
		return nil, fmt.Errorf("ticket %q is not a ticket ID", ticket)
	}
	// Under any builder's name as well: a builder that was renamed in the
	// config since the push still has its old branches on the same remote.
	prefix := "refs/heads/" + branchPrefix + "*/" + ticket
	ls, addr, err := r.toOrigin(ctx)
	if err != nil {
		return nil, err
	}
	out, err := ls.run(ctx, "ls-remote", "--heads", addr, prefix, prefix+"-*")
	if err != nil {
		return nil, fmt.Errorf("asking %s for the branches of %s: %w", r.Remote, ticket, err)
	}
	found := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		commit, ref, ok := strings.Cut(line, "\t")
		name, isHead := strings.CutPrefix(strings.TrimSpace(ref), "refs/heads/")
		// Only names that are a ticket branch of this ticket: the answer is
		// the remote's, a pattern matches more than was meant, and neither is
		// taken at its word.
		if ok && isHead && ticketBranch(name, ticket) {
			found[name] = strings.TrimSpace(commit)
		}
	}
	return found, nil
}

// ticketBranch reports whether name is agent/<builder>/<ticket>, with or
// without a slug, for any builder's name.
func ticketBranch(name, ticket string) bool {
	_, ok := branchBuilder(name, ticket)
	return ok
}

// TicketBranchOf reports whether name is builder's branch of ticket:
// agent/<builder>/<ticket>, with or without a slug, under that builder's name
// alone, where OriginBranches takes a branch of the ticket under any builder's
// name.
func TicketBranchOf(name, builder, ticket string) bool {
	of, ok := TicketBranchBuilder(name, ticket)
	return ok && of == builder
}

// TicketBranchBuilder is the builder that name, a branch of ticket, is named
// for: the one in agent/<builder>/<ticket>, with or without a slug; ok is
// false for any other name, a shadow's among them. A caller that takes a
// ticket's branch from more than one builder (a run, the daemon's poll, and
// `saasy review`, which take it from any builder of the repository) holds the
// name to that list itself.
func TicketBranchBuilder(name, ticket string) (builder string, ok bool) {
	of, ok := branchBuilder(name, ticket)
	if !ok || !ticketRe.MatchString(ticket) {
		return "", false
	}
	return of, true
}

// branchBuilder is the builder's name in name when name is
// agent/<builder>/<ticket>, with or without a slug.
func branchBuilder(name, ticket string) (string, bool) {
	builder, leaf, ok := branchParts(name)
	return builder, ok && (leaf == ticket || strings.HasPrefix(leaf, ticket+"-"))
}

// branchParts are the builder's name and the last component, a ticket's ID
// with or without a slug, of name, a real run's ticket branch of any builder
// and ticket; ok is false for a name of any other form.
func branchParts(name string) (builder, leaf string, ok bool) {
	rest, ok := strings.CutPrefix(name, branchPrefix)
	if !ok {
		return "", "", false
	}
	builder, leaf, ok = strings.Cut(rest, "/")
	if !ok || !builderRe.MatchString(builder) || !branchLeafRe.MatchString(leaf) {
		return "", "", false
	}
	return builder, leaf, true
}

// provision makes this run's clone from the daemon checkout, on branch, after
// removing the clones of the builder's earlier runs. Nothing may be at the
// run's path: a clone is made once, at a path no run has used. It is built in
// a staging folder beside its path and moved there whole, so a path that
// exists is a finished clone.
//
// --no-local sends the objects through upload-pack instead of hardlinking
// them: a hardlinked object file is one inode in two repositories, and a
// builder that rewrote it in place would corrupt the daemon's copy.
func (r BuilderRepo) provision(ctx context.Context, branch string) error {
	parent := filepath.Dir(r.Clone)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", parent, err)
	}
	if _, err := os.Lstat(r.Clone); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("refusing to make a clone at %s: something is already there (%v). A run's clone is made once, at a path no run has used; a new attempt is a new run", r.Clone, err)
	}
	if err := r.sweep(parent); err != nil {
		return err
	}

	tmp := filepath.Join(parent, stagedPrefix+filepath.Base(r.Clone))
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return fmt.Errorf("creating a staging directory for the builder clone: %w", err)
	}
	if _, err := r.checkout(local).run(ctx, "clone", "--quiet", "--no-local", "--template=", "--branch", branch, "--", r.Checkout, tmp); err != nil {
		_ = discard(tmp)
		return fmt.Errorf("cloning the daemon checkout into the builder clone: %w", err)
	}
	if err := osRename(tmp, r.Clone); err != nil {
		_ = discard(tmp)
		return fmt.Errorf("moving the new builder clone into place at %s: %w", r.Clone, err)
	}
	return nil
}

// RemoveClone deletes this run's clone. The run command calls it once a run
// has opened its pull request, and a gate-again once the commit it took up is
// at origin; a failed run's clone is left for the Chief to look at, and goes
// when the builder's next run starts, unless Spare keeps it. A clone that is
// not there is not an error.
func (r BuilderRepo) RemoveClone() error {
	if err := r.validate(); err != nil {
		return err
	}
	if _, err := os.Lstat(r.Clone); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return discard(r.Clone)
}

// discard deletes a tree a builder session may have left with read-only
// directories, which RemoveAll alone cannot empty. Only real directories
// are made writable; a symlink is removed, never followed, even one a
// process that outlived its session puts there while the tree is deleted
// (safefs.RemoveTree).
func discard(dir string) error { return safefs.RemoveTree(dir) }

// Push sends a collected branch to origin from the daemon checkout: one of
// this Builder's, or the one of another Builder's it takes over (TakesOver),
// which it only ever continues, so one with no commit it was continued from is
// refused, and one of another ticket than the branch's. It pushes the commit
// by ID, and only when it is the one Collect last verified for that branch, so
// nothing unchecked can ride along. No force:
// a new run's branch that already exists on origin with other commits is
// refused by the remote, and a shadow's new branch that exists at all, under a
// lease on its absence. A round's branch, a shadow's continued one among
// them, whose From names the commit it continued, the branch's last pushed
// commit, is pushed under a lease on that commit (--force-with-lease=<ref>:<From>, the
// form the records' refs are moved by, lease.go), which lets git move the ref
// only from From, whatever else it would allow, after the checkout has said
// that the tip descends from From (merge-base --is-ancestor), as Collect
// holds it to, so that the lease never forces: a tip that does not is refused
// and nothing pushed. The branch moves forward from From or not at all, and a
// branch deleted or moved at origin since refuses it, a *LeaseRefusedError:
// told by git's words where leaseLost knows them, and otherwise, on any
// failure of the push, by origin asked once where the branch is (movedFrom),
// anywhere but at From or at the tip, since the server's words in a refusal
// are its own and leaseLost may not know them; any other refusal keeps git's
// words.
func (r BuilderRepo) Push(ctx context.Context, c Collected) error {
	if err := r.validate(); err != nil {
		return err
	}
	name := c.Branch.Name
	if !r.owns(name) {
		return fmt.Errorf("refusing to push %q: the daemon pushes only %s, and everything else reaches origin through a pull request", printable(name, 120), r.owned())
	}
	if r.takesOver(name) && (c.Branch.From == "" || !r.ownsFor(name, c.Branch.Ticket)) {
		return fmt.Errorf("refusing to push %s for ticket %q from commit %q: it is another builder's branch, which builder %s pushes only as a branch of the ticket it was opened for and from the commit it continued", name, printable(c.Branch.Ticket, 40), printable(c.Branch.From, 80), r.Builder)
	}
	// A shadow's new branch: one its run started at its base, continuing no
	// commit, which origin must not hold at all.
	shadow := r.prefix() == ShadowPrefix && c.Branch.From == ""
	if !commitRe.MatchString(c.Tip) {
		return fmt.Errorf("refusing to push %s: %q is not a commit ID from Collect", name, c.Tip)
	}
	if c.Branch.From != "" && !commitRe.MatchString(c.Branch.From) {
		return fmt.Errorf("refusing to push %s: %q is not the commit ID of a round's From", name, printable(c.Branch.From, 80))
	}
	verified, err := r.revParse(ctx, verifiedRef+name)
	if err != nil {
		return fmt.Errorf("refusing to push %s: Collect has not verified it since the branch was created; collect the branch first", name)
	}
	if verified != c.Tip {
		return fmt.Errorf("refusing to push %s at %s: Collect verified %s; collect the branch again", name, short(c.Tip), short(verified))
	}
	if c.Branch.From != "" {
		if _, err := r.checkout(local).run(ctx, "merge-base", "--is-ancestor", c.Branch.From, c.Tip); err != nil {
			if exitCode(err) != 1 {
				return fmt.Errorf("checking %s at %s against the commit the round continued, %s: %w", name, short(c.Tip), short(c.Branch.From), err)
			}
			return fmt.Errorf("refusing to push %s at %s: it does not descend from %s, the commit the round continued, and a round's push moves its branch forward from there or not at all; collect the branch again", name, short(c.Tip), short(c.Branch.From))
		}
	}
	// The global config is read for a URL's credentials when there is no
	// Origin; what else it says about a push is not taken: one commit goes to
	// one branch, with no tags, no submodule check, and no signing that would
	// ask for a key. An Origin that has no credential to give pushes nothing.
	push, addr, err := r.toOrigin(ctx)
	if err != nil {
		return fmt.Errorf("pushing %s: %w", name, err)
	}
	push.config = []string{"push.recurseSubmodules=no", "push.gpgSign=false", "push.followTags=false"}
	heldAlready := marked{fmt.Errorf("refusing to push %s: origin has that branch already, and a shadow's new branch is pushed only where origin has none; a run that continues it pushes from the commit it continued", name), ErrBranchAtOrigin}
	if shadow {
		// Asked first: git pushes nothing, and says nothing failed, where
		// origin holds the branch at the very commit already.
		out, err := push.run(ctx, "ls-remote", "--heads", addr, "refs/heads/"+name)
		switch {
		case err != nil:
			return fmt.Errorf("asking %s for %s before its push: %w", r.Remote, name, err)
		case strings.TrimSpace(out) != "":
			return heldAlready
		}
	}
	args := []string{"push", "--quiet"}
	switch {
	case c.Branch.From != "":
		args = append(args, "--force-with-lease=refs/heads/"+name+":"+c.Branch.From)
	case shadow:
		// A shadow's new branch: the lease's empty value holds origin to
		// having no such branch, so a push over one is refused, whatever its
		// commit.
		args = append(args, "--force-with-lease=refs/heads/"+name+":")
	}
	if _, err := push.run(ctx, append(args, addr, c.Tip+":refs/heads/"+name)...); err != nil {
		// The whole of git's stderr: a rejected push explains itself over
		// several lines, and the first alone only names the remote.
		var ge *gitError
		switch {
		case shadow && errors.As(err, &ge) && leaseLost(ge.Stderr):
			return heldAlready
		case errors.As(err, &ge) && c.Branch.From != "" && leaseLost(ge.Stderr):
			return &LeaseRefusedError{Branch: name, From: c.Branch.From}
		case c.Branch.From != "" && r.movedFrom(ctx, c):
			return &LeaseRefusedError{Branch: name, From: c.Branch.From}
		case errors.As(err, &ge) && strings.TrimSpace(ge.Stderr) != "":
			return fmt.Errorf("pushing %s to %s: %s", name, r.Remote, strings.TrimSpace(ge.Stderr))
		}
		return fmt.Errorf("pushing %s to %s: %w", name, r.Remote, err)
	}
	return nil
}

// ErrBranchAtOrigin marks Push's refusal of a shadow's new branch, one that
// continues no commit, where origin holds that branch already: its push's
// lease on the branch's absence, as a round's on the commit it continued
// (LeaseRefusedError), and nothing is pushed.
var ErrBranchAtOrigin = errors.New("origin holds the branch already")

// BranchAtOrigin is the commit origin holds name at, one of the branches this
// repository goes on with (owns), asked by name alone, "" where origin
// holds no such branch: a run that judges a shadow's verified commit again
// asks it before its push and before its gate, as a real run's reads its
// ticket's branches (OriginBranches), whose namespace is agent/ alone.
func (r BuilderRepo) BranchAtOrigin(ctx context.Context, name string) (string, error) {
	if err := r.validate(); err != nil {
		return "", err
	}
	if !r.owns(name) {
		return "", fmt.Errorf("refusing to ask origin for %q: not one of builder %s's %s", printable(name, 80), r.Builder, r.owned())
	}
	ls, addr, err := r.toOrigin(ctx)
	if err != nil {
		return "", err
	}
	out, err := ls.run(ctx, "ls-remote", "--heads", addr, "refs/heads/"+name)
	if err != nil {
		return "", fmt.Errorf("asking %s for %s: %w", r.Remote, name, err)
	}
	for _, line := range strings.Split(out, "\n") {
		commit, ref, ok := strings.Cut(line, "\t")
		// The answer is the remote's, and only the exact ref is taken.
		if ok && strings.TrimSpace(ref) == "refs/heads/"+name && commitRe.MatchString(strings.TrimSpace(commit)) {
			return strings.TrimSpace(commit), nil
		}
	}
	return "", nil
}

// LeaseRefusedError is a round's push that origin did not take under its
// lease (Push): origin no longer holds the branch at the commit the round
// continued, From, deleted or moved on the code host since the round's
// claim, a person's act. Nothing is pushed.
type LeaseRefusedError struct {
	Branch, From string
}

func (e *LeaseRefusedError) Error() string {
	return fmt.Sprintf("origin no longer holds %s at %s, the commit the round continued: the branch was deleted or moved on the code host since the round's claim, a person's act, so nothing is pushed", e.Branch, short(e.From))
}

// movedFrom reports whether origin, asked once after a leased push of c
// failed, holds c's branch anywhere but at From or at the tip: not at all, or
// at another commit, which a lease refused in words leaseLost does not know
// leaves. A ticket branch is asked among its ticket's (OriginBranches); a
// shadow's, which that list does not hold, by its own name (BranchAtOrigin).
// An ask that fails says nothing, and the push's own error stands.
func (r BuilderRepo) movedFrom(ctx context.Context, c Collected) bool {
	if r.prefix() == ShadowPrefix {
		at, err := r.BranchAtOrigin(ctx, c.Branch.Name)
		return err == nil && at != c.Branch.From && at != c.Tip
	}
	on, err := r.OriginBranches(ctx, c.Branch.Ticket)
	if err != nil {
		return false
	}
	at, ok := on[c.Branch.Name]
	return !ok || (at != c.Branch.From && at != c.Tip)
}

// leaseLost reports whether git's stderr for a push of one ref says its lease
// did not hold, Push's fast path, which asks origin where it does not:
// "[rejected] ... (stale info)" where origin advertised the ref at another
// commit or not at all, the client's own check, or "[remote rejected] ...
// (incorrect old value provided)" where it moved between the advertisement
// and the update, the server's words as git's own server says them (lease.go
// reads the same in its porcelain form); another server may word either its
// own way.
func leaseLost(stderr string) bool {
	for _, line := range strings.Split(stderr, "\n") {
		if (strings.Contains(line, "[rejected]") && strings.Contains(line, "stale info")) ||
			(strings.Contains(line, "[remote rejected]") && strings.Contains(line, "incorrect old value")) {
			return true
		}
	}
	return false
}

func short(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}

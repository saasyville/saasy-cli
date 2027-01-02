package codehost

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Host is what the run command, the daemon's poll, and `saasy review` need
// from a code host. GitHub is the one implementation.
type Host interface {
	// Identity says who the run is on the host for repo, resolved once per
	// run before the claim: refused when the host will not have the run there
	// at all (an App not installed on the repository, a key or a token the
	// host refuses).
	Identity(ctx context.Context, repo Repo) (Identity, error)
	// Credential is a credential for repo, good for the stage about to use
	// it. It is asked for at each stage that calls the host, never once per
	// run: a run outlasts an App's token. What the adapter minted it keeps and
	// hands out again while it is good; the caller keeps nothing across a
	// stage.
	Credential(ctx context.Context, repo Repo) (Credential, error)
	// CheckAccess reports whether the host knows the repository and lets
	// cred see it. The run command asks before it claims a ticket: a
	// credential that is refused, or that cannot see the repository, would
	// fail the pull request after the session was paid for.
	CheckAccess(ctx context.Context, repo Repo, cred Credential) error
	// OpenPR opens a pull request for a branch that is already on the host,
	// and answers the head commit the host says it opened it at. A refusal
	// that says a pull request exists for the head already is a
	// *PullExistsError.
	OpenPR(ctx context.Context, cred Credential, pr PullRequest) (Opened, error)
	// OpenPullFor is the open pull request of repo whose head is the branch
	// head and whose base is base, as the host lists it, with the credential
	// of the moment: one held as PullRequest holds one, into base, its URL in
	// the one shape OpenPR takes it in; Number 0 where none is open; an error
	// for a person where more than one is.
	OpenPullFor(ctx context.Context, repo Repo, head, base string) (PullState, error)
	// PullsFor is every pull request of repo whose head is the branch head
	// and whose base is base, in any state, as the host lists them, with the
	// credential of the moment: each held as OpenPullFor holds one, its state
	// open, merged, or closed; none is an empty list, and a list longer than
	// one read an error for a person. A run asks it where none is open after
	// a gate that passed, before it opens one, so that it opens no second of
	// a branch whose pull request was merged or closed during its gate.
	PullsFor(ctx context.Context, repo Repo, head, base string) ([]PullState, error)
	// Comment says text on pull request number of repo, with the credential
	// of the moment, as a run says on the pull request it opened that the
	// host answered its head as a commit the gate did not judge.
	Comment(ctx context.Context, repo Repo, number int, text string) error
	// RequestReview asks login to review pull request number of repo, with the
	// credential of the moment: a run, again, after a round that answered
	// login's request for changes, since the host keeps a request for changes
	// in force across pushes and tells the reviewer nothing; and the daemon,
	// once the pull request is said to be ready to merge. It answers when the
	// host took the ask, by the host's own clock, as the times of its reviews
	// are, and the zero time where the answer gives none that reads: this
	// machine's clock never stands in for it, since a review is held to this
	// time. A second ask for one login does no harm, but the host may notify
	// them again. A login that is not one is refused before the host is asked.
	// An answer that refuses is an *AnswerError, or a *ThrottledError for the
	// host's rate limit, and no answer is neither; the caller takes any refusal
	// as a warning, never a failure.
	RequestReview(ctx context.Context, repo Repo, number int, login string) (time.Time, error)
	// CheckRule says whether the host will stop the run's identity from
	// merging into base without a person's approval: held, not held, or not
	// confirmed, read where the host lets the identity read it, with the
	// credential of the moment. A rule missing or unread is the answer, never
	// an error. A run asks once, before its claim, and the daemon at each
	// merge by an approval, which the same rule then lets through.
	CheckRule(ctx context.Context, repo Repo, base string) (Rule, error)
	// GitRemote is where git reaches repo on the host and the HTTP header that
	// carries cred there: the URL is built from the parsed remote, never from
	// the remote as written.
	GitRemote(repo Repo, cred Credential) (url string, header runner.Secret, err error)
	// PullRequest is pull request number of repo as the host has it: open,
	// merged, or closed, its title, its head commit and branch, its base
	// branch, whether it is a draft, and its merge. Each read below asks the credential of the moment itself, and
	// none carries what the host's conditional request needs: the adapter
	// keeps that.
	PullRequest(ctx context.Context, repo Repo, number int) (PullState, error)
	// Reviews are the reviews on pull request number after the mark after (a
	// review's ID, "" for all): those whose submission time and ID come after
	// the mark's own review's, in that order, each with its author's standing
	// as the host confirms it and its inline comments. A review not yet
	// submitted is never returned, so it is never the mark, and a review is
	// returned only once it is a minute old by the host's clock. A mark the
	// host's list does not hold is not guessed: the answer is for a person.
	// Every login, path, and text in them is the host's data.
	Reviews(ctx context.Context, repo Repo, number int, after string) (ReviewList, error)
	// Diff is the pull request's diff as the host renders it, at most
	// MaxAnswer bytes.
	Diff(ctx context.Context, repo Repo, number int) (PullDiff, error)
}

// PullState is a pull request as the host has it (PullRequest, OpenPullFor,
// PullsFor).
type PullState struct {
	Number int `json:"number"`
	// URL is the pull request's page in the one shape OpenPR takes it in,
	// https://<host>/<owner>/<name>/pull/<n>, set by OpenPullFor and PullsFor;
	// "" from PullRequest, whose caller named the pull request already.
	URL string `json:"url,omitempty"`
	// State is PullOpen, PullMerged, or PullClosed.
	State string `json:"state"`
	// Head is the commit the pull request's branch is at on the host.
	Head string `json:"head"`
	// HeadBranch is the branch's name as the host has it (head.ref, with no
	// refs/heads/), kept by the host after the branch's repository is gone.
	// It is the host's data: compared exactly, and said only through the
	// one-line filter.
	HeadBranch string `json:"head_branch"`
	// BaseBranch is the branch the pull request is into as the host has it
	// (base.ref), "" where the answer names none: the host's data, compared
	// exactly by a run that keeps the pull request and by the daemon before
	// it merges one. It is not in
	// `saasy review --json`, which says each text of the host's it carries
	// through the one-line filter by name.
	BaseBranch string `json:"-"`
	// Title and Draft are set by PullRequest alone, for the daemon's merge,
	// and are not in `saasy review --json` either. Title is the host's text,
	// as anyone who may edit the pull request left it.
	Title string `json:"-"`
	Draft bool   `json:"-"`
	// HeadRepo is the repository the branch lives in, owner/name as the host
	// gives it (head.repo.full_name): the pull request's own, or a fork's. It
	// is "" when the host gives none, as GitHub does once that repository is
	// deleted. It is the host's data, as HeadBranch is.
	HeadRepo string `json:"head_repo"`
	// HeadRepoID and BaseRepoID are the host's IDs of the head's repository
	// and of the pull request's own (head.repo.id, base.repo.id), which a
	// repository keeps when it is renamed or transferred: the head is in the
	// pull request's own repository when the two are one, and in a fork's
	// when they are not. An adapter gives a head repository's name and ID
	// together, or neither: HeadRepoID is 0 when the host gives no head
	// repository, as HeadRepo is "", and a head named in part is left alone by
	// the poll and `saasy review` (ticket.LatestPull.OtherHead).
	HeadRepoID int64 `json:"head_repo_id"`
	BaseRepoID int64 `json:"base_repo_id"`
	// MergeCommit, MergedAt, and MergedBy are the commit it merged as, when,
	// and by whom; set when State is PullMerged and the host said them.
	MergeCommit string    `json:"merge_commit,omitempty"`
	MergedAt    time.Time `json:"merged_at,omitzero"`
	MergedBy    string    `json:"merged_by,omitempty"`
	// ClosedBy is who closed it without merging, "" when the host does not
	// say: GitHub says it on the issue, which an App does not read.
	ClosedBy string `json:"closed_by,omitempty"`
}

// The states of a pull request.
const (
	PullOpen   = "open"
	PullMerged = "merged"
	PullClosed = "closed"
)

// ReviewList is what Reviews read.
type ReviewList struct {
	// Reviews are those after the mark, by submission time and then ID: none
	// not yet submitted, and none younger than a minute by the host's clock.
	Reviews []Review `json:"reviews"`
	// ForAPerson is true when which reviews come after the mark, or what they
	// hold, cannot be known from one call, so the caller does not act on the
	// pull request until a person looks: the host holds more reviews, or more
	// inline comments, than are read in one call, or a page of them was longer
	// than the client keeps (too many, either way); or the mark is not among
	// the reviews the host listed. Reviews then holds what was read before it
	// was known, and no review when the mark was not found.
	ForAPerson bool `json:"for_a_person"`
	// MarkGone is true, with ForAPerson, when the host listed every review on
	// the pull request and the mark is none of them: a mark left by another
	// pull request, which the daemon's poll clears.
	MarkGone bool `json:"mark_gone,omitempty"`
	// Young is true when the host listed a review after the mark that is under
	// a minute old and so not in Reviews: the next call gives it.
	Young bool `json:"young,omitempty"`
}

// Review is one review on a pull request. Its author, its text, and its
// comments are the host's data: they reach a log, a comment, or a session
// only through the run's redaction and its framing.
type Review struct {
	// ID is the host's own, as text.
	ID string `json:"id"`
	// Author is the reviewer's login, "" when the host gave none that reads
	// as a login, and AuthorID the account's numeric user ID, 0 when the host
	// gave none above zero: an App's bot is told by both, as the charter's
	// [reviewer] names it.
	Author   string `json:"author"`
	AuthorID int64  `json:"author_id"`
	// Standing is true when the host confirms the author may write to the
	// repository; Permission is what it answered, as it gave it. The daemon's
	// poll sets Standing on its own copy of a review for saasy's reviewer
	// App's post of a ticket's request too, which the charter and the request
	// vouch for where the host confirms no App's (internal/daemon/poll.go).
	Standing   bool   `json:"standing"`
	Permission string `json:"permission"`
	// Verdict is VerdictChangesRequested, VerdictApproved, VerdictCommented,
	// or VerdictOther.
	Verdict     string    `json:"verdict"`
	Body        string    `json:"body"`
	SubmittedAt time.Time `json:"submitted_at,omitzero"`
	// Commit is the commit the review was made on.
	Commit   string          `json:"commit"`
	Comments []InlineComment `json:"comments"`
}

// InlineComment is a review's comment on a line of the diff.
type InlineComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

// The verdicts of a review. VerdictOther is a dismissed review, or one in a
// state the host does not call a verdict, which moves a mark like any review
// and is never acted on.
const (
	VerdictChangesRequested = "changes_requested"
	VerdictApproved         = "approved"
	VerdictCommented        = "commented"
	VerdictOther            = "other"
)

// PullDiff is a pull request's diff.
type PullDiff struct {
	Body []byte `json:"-"`
	// Cut is true when the host's diff was longer than MaxAnswer and only its
	// first MaxAnswer bytes are in Body.
	Cut bool `json:"cut"`
}

// ThrottledError is an answer that says the host's rate limit was reached:
// the caller asks again at At, not before.
type ThrottledError struct {
	Status int
	At     time.Time
}

func (e *ThrottledError) Error() string {
	return fmt.Sprintf("the host answered %d for its rate limit, and may be asked again at %s", e.Status, e.At.UTC().Format(time.RFC3339))
}

// AnswerError is an answer that is not the one a call wants, of a call that
// gives this type. Its text is a person's, and repeats nothing the host said
// but the status.
type AnswerError struct {
	Status int
	text   string
}

func (e *AnswerError) Error() string { return e.text }

// PullExistsError is OpenPR's refusal of a pull request whose head has one
// open already (GitHub's 422 whose errors say so): two writers raced, and the
// caller asks OpenPullFor once more. It repeats nothing the host said but the
// status.
type PullExistsError struct {
	Repo   Repo
	Head   string
	Status int
}

func (e *PullExistsError) Error() string {
	return fmt.Sprintf("opening a pull request for %s on %s: the host answered %d, that a pull request is open for the head already", e.Head, e.Repo, e.Status)
}

// Identity is who a run is on a code host.
type Identity struct {
	// Mode is config.IdentityApp or config.IdentityToken.
	Mode string `json:"mode"`
	// Login is the account's login as the host gives it: an App's bot,
	// <slug>[bot], or the user a token belongs to.
	Login string `json:"login"`
	// Weaker is true when the mode is one the host cannot fence from merging
	// its own work without another's approval: a user's own token, always. An
	// App is in the weaker mode too where its rule is not held (CheckRule).
	Weaker bool `json:"weaker"`
}

// Credential is what a call to the host carries for one stage.
type Credential struct {
	// Token is sent as a bearer token. It is a secret of the run that holds
	// it, searched for and scrubbed as the others are.
	Token runner.Secret
	// Expires is when the host stops taking Token; zero for a token whose end
	// the host does not say.
	Expires time.Time
	// Minted is when the host made Token, for a token it may refuse for a
	// short while after it is made, as GitHub may an App's installation token
	// until every server of its has it; zero for one that is not new, as a
	// user's own token is not.
	Minted time.Time
}

// redacted is what a value that holds a secret prints as, as a
// runner.Secret does.
const redacted = "[redacted]"

// Format prints the credential as redacted under every verb, whatever its
// fields are and however they print.
func (Credential) Format(f fmt.State, verb rune) { fmt.Fprint(f, redacted) }

// Repo is a repository on a code host.
type Repo struct {
	// Host is the host's name, such as github.com.
	Host  string
	Owner string
	Name  string
}

// String is OWNER/NAME, the form the host's API paths take.
func (r Repo) String() string { return r.Owner + "/" + r.Name }

// PullRequest is one pull request to open.
type PullRequest struct {
	Repo Repo
	// Head is the branch that holds the commits, Base the branch they are to
	// be merged into. Both are in Repo.
	Head string
	Base string
	// Title and Body are text for people. Both hold a ticket's and a
	// Builder's words, which are data: they travel in the request's body and
	// never on a command line.
	Title string
	Body  string
}

// Opened is a pull request the host created. Head is the commit the host
// answers its head branch is at, "" when its answer named none that reads as
// a commit: the run holds it to the commit its gate judged. Base is the
// branch the host answers it is into (base.ref), "" where the answer names
// none: the host's data, compared exactly by the run before it copies the
// commit for the reads.
type Opened struct {
	URL    string `json:"url"`
	Number int    `json:"number"`
	Head   string `json:"head,omitempty"`
	Base   string `json:"-"`
}

// Rule is whether the host will stop the run's identity from merging into a
// base branch without a person's approval (CheckRule), and what the branch's
// rules were found to hold.
type Rule struct {
	// State is RuleHeld, RuleNotHeld, or RuleNotConfirmed; Reason the line
	// that says why.
	State  string `json:"state"`
	Reason string `json:"reason"`
	// PullRequest is true when a change needs a pull request; NoForcePush
	// when a force push is refused.
	PullRequest bool `json:"pull_request"`
	NoForcePush bool `json:"no_force_push"`
	// Protected is true when the host says the branch is protected and the
	// rules that would say how could not all be read.
	Protected bool `json:"protected"`
	// Warnings are one line for each of the two that is missing, or one line
	// for a protected branch whose rules could not be confirmed.
	Warnings []string `json:"warnings"`
}

// The answers of CheckRule: a rule by which the identity merges nothing
// without a person's approval; none that the host showed it, or a user's own
// token, which no rule stops for sure; the host would not say.
const (
	RuleHeld         = "held"
	RuleNotHeld      = "not_held"
	RuleNotConfirmed = "not_confirmed"
)

// Lines are the rule's reason, then its warnings.
func (r Rule) Lines() []string { return append([]string{r.Reason}, r.Warnings...) }

// MaxBody is the longest pull request body GitHub accepts, in characters.
const MaxBody = 65536

var (
	ownerRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`)
	nameRe  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	// refRe is a branch name as it is put into an API path and a request:
	// the characters saasy's own branches use, and no "..".
	refRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	// userRe is a user's login as a host's answer is carried with it: an
	// account's name, as ownerRe holds one, or an Enterprise Managed User's,
	// <name>_<shortcode>, with its one underscore.
	userRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,98}[A-Za-z0-9])?(_[A-Za-z0-9]{1,100})?$`)
	// loginRe is an account's login as a host's answer is carried with it: a
	// user's, which userRe holds, or an App's bot, <slug>[bot].
	loginRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,98}[A-Za-z0-9])?(_[A-Za-z0-9]{1,100}|\[bot\])?$`)
	// shaRe is a commit's ID as a host answers it, SHA-1 or SHA-256.
	shaRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

	// pullURLRe is a pull request's URL in the one shape OpenPR takes it in.
	pullURLRe = regexp.MustCompile(`^https://([^/]+)/([^/]+)/([^/]+)/pull/([1-9][0-9]{0,9})$`)
)

// ParsePullURL reads the repository and the number out of a pull request's
// URL in the one shape OpenPR held it to, https://<host>/<owner>/<name>/pull/<n>,
// the host as the hosts table names one and the owner and the name as a
// remote's. Anything else is refused, and the refusal repeats none of it.
func ParsePullURL(u string) (Repo, int, error) {
	m := pullURLRe.FindStringSubmatch(u)
	if m == nil {
		return Repo{}, 0, fmt.Errorf("a pull request's URL is https://<host>/<owner>/<name>/pull/<number>, and this one, %d characters, is not", len(u))
	}
	repo := Repo{Host: strings.ToLower(m[1]), Owner: m[2], Name: m[3]}
	number, err := strconv.Atoi(m[4])
	if err != nil || !config.ValidHostName(repo.Host) || !ownerRe.MatchString(repo.Owner) || !nameRe.MatchString(repo.Name) || repo.Name == "." || repo.Name == ".." {
		return Repo{}, 0, fmt.Errorf("a pull request's URL is https://<host>/<owner>/<name>/pull/<number>, and this one, %d characters, does not name a host, an owner, and a repository", len(u))
	}
	return repo, number, nil
}

// ParseRemote reads the host, owner, and name out of a Builder's remote:
// "git@github.com:org/api.git", "ssh://git@github.com/org/api.git", and
// "https://github.com/org/api" all give github.com, org, api. A remote that is
// a path on this machine names no code host and is refused.
func ParseRemote(remote string) (Repo, error) {
	// The one reading of a remote, which a repository's key folds too
	// (vcs.RepoKey).
	host, path, ok := vcs.SplitRemote(remote)
	if !ok {
		return Repo{}, fmt.Errorf("remote %q names no code host: a pull request needs a remote of the form git@<host>:<owner>/<repo>.git or https://<host>/<owner>/<repo>", remote)
	}
	owner, name, ok := strings.Cut(path, "/")
	repo := Repo{Host: strings.ToLower(host), Owner: owner, Name: name}
	// The host's name is held to the form the machine's hosts table names
	// a host by, so every host a remote can name is one the table can.
	if !ok || !config.ValidHostName(repo.Host) || !ownerRe.MatchString(owner) || !nameRe.MatchString(name) || name == "." || name == ".." {
		return Repo{}, fmt.Errorf("remote %q does not read as <host>, <owner>, <repo>: the path after the host must be exactly an owner and a repository name", remote)
	}
	return repo, nil
}

// validRef reports whether name can be a branch in a request.
func validRef(name string) bool {
	return refRe.MatchString(name) && !strings.Contains(name, "..") && !strings.HasSuffix(name, "/")
}

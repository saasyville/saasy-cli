package config

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// CodeRepoLanesRefused is of a number of repo Builder lanes that a table names
// and this saasy does not take.
const CodeRepoLanesRefused cli.ErrorCode = "repo-builder-lanes-refused"

const DefaultRepoLanes = 1

// The harnesses saasy can launch builders in, the program a session runs in:
// Claude Code and Codex. The names keep the word vendor, which the run
// record's field still uses.
const (
	VendorClaudeCode = "claudecode"
	VendorCodex      = "codex"
)

// Builder kinds. The kind picks two things of saasy's own: the words of the
// Builder's instructions written for it, and, with the harness, the model, and
// the effort, the roster entry the Builder runs as. A project's own templates
// are rendered with it too, and may read it for more.
const (
	// KindCode is an ordinary builder, whose instructions have no section of
	// their own.
	KindCode = "code"
	// KindIntegration builds the project's integration suite. No merge sends it
	// anything by itself: it works the tickets it is given, as any other does.
	KindIntegration = "integration"
	// KindContracts keeps the contracts other repos depend on. What notifies
	// their Builders is the table's contract_paths and consumers, which a
	// Builder of any kind may have.
	KindContracts = "contracts"
)

var builderKinds = map[string]bool{KindCode: true, KindIntegration: true, KindContracts: true}

// modelRe is what a model alias or ID may look like. It starts with a letter
// or digit, so a model can never be read as a flag by the vendor CLI.
var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]*$`)

// ValidModel reports whether s can be a model alias or ID. Which models
// saasy knows is its list's to say (models.go), and the roster's.
func ValidModel(s string) bool { return modelRe.MatchString(s) }

var (
	ticketPrefixRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,7}$`)
	// builderNameRe matches what vcs accepts: the name becomes the clone's
	// directory and a component of every ticket branch. Unique within its
	// project, free to repeat across projects.
	builderNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	// reviewerRe is a user's login as the code host's adapter carries one
	// (codehost's userRe): an account's name, or an Enterprise Managed User's
	// with its one underscore. An App's bot is no reviewer: the host confirms
	// no standing for one.
	reviewerRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,98}[A-Za-z0-9])?(_[A-Za-z0-9]{1,100})?$`)
)

// PersonsLoginForm is the form IsPersonsLogin holds a login to, for a refusal.
const PersonsLoginForm = "letters, digits, and dashes, as GitHub names its users, or an Enterprise Managed User's name with its _<shortcode>"

// IsPersonsLogin is false for an App's bot's login too.
func IsPersonsLogin(login string) bool { return reviewerRe.MatchString(login) }

// CheckTicketPrefix holds a project's ticket ID prefix to its form.
func CheckTicketPrefix(prefix string) error {
	if !ticketPrefixRe.MatchString(prefix) {
		return fmt.Errorf("ticket_prefix %q must be 2 to 8 lowercase letters or digits, starting with a letter", prefix)
	}
	return nil
}

// Builder is one repo-owning agent. A builder owns its repo for its whole
// life and is the only agent that writes there. It is registered in its
// project's charter, as a table of charter.toml. Use omitzero in the TOML
// tag of a numeric key. With omitempty the charter's encoder writes an
// unset number as 0, which the parser refuses.
type Builder struct {
	Remote string `toml:"remote"`
	// Harness is the program the Builder's sessions run in, claudecode or
	// codex. Its key was once vendor, which a charter is refused for and a
	// config from before the charter is still read with (load).
	Harness string `toml:"harness"`
	// Kind is code (default), integration, or contracts.
	Kind string `toml:"kind"`
	// Model and Effort are what the builder runs on unless a ticket
	// overrides one. Both are required: saasy has no default of its own, so
	// what a builder costs and how hard it thinks is always a choice someone
	// made for this repo.
	Model  string `toml:"model"`
	Effort string `toml:"effort"`
	// Policy names a command preset from the templates.
	Policy string `toml:"policy"`
	// ContractPaths are the files and folders of the repo that other repos
	// depend on (a proto directory, an OpenAPI file), and ContractCheck the
	// breaking-change command the gate runs, or ContractJSONSchema, the gate's
	// own comparison of the JSON Schema files under them, which runs no
	// command. With both the repo's contracts are enforced; the level is
	// derived, never set.
	ContractPaths []string `toml:"contract_paths,omitempty"`
	ContractCheck string   `toml:"contract_check,omitempty"`
	// Consumers are the project's Builders whose repos depend on this one:
	// the dependency map. Each is sent a note when a run changes a contract
	// path.
	Consumers []string `toml:"consumers,omitempty"`
	// OutsideTestPaths are the folders of the repo that hold the tests of its
	// outside, written as ContractPaths are: a new file there is added freely,
	// and a change or a deletion needs the ticket's test_allowance, held by the
	// gate and closed in the session as a protected test is.
	OutsideTestPaths []string `toml:"outside_test_paths,omitempty"`
	// UnattendedInWeakerMode lets the daemon start the Builder's runs where
	// the code host does not hold the rule that keeps the run's identity from
	// merging into the base branch without a person's approval: the project's
	// decision, false when absent. A run started by hand goes on either way,
	// with a warning.
	UnattendedInWeakerMode bool `toml:"unattended_in_weaker_mode,omitempty"`
	// AppleBuildTools opens to a Claude Builder's sessions and gate stages the
	// folders of five patterns under the user's temp folder that Apple's build
	// tools write (policy.AppleTools), which every other run has closed, and
	// gives each a Foundation's home of its own: the project's decision, false
	// when absent, and a weaker boundary, said on every run. A Codex Builder
	// takes no such key, and a machine that is not macOS refuses a charter
	// that turns it on.
	AppleBuildTools bool `toml:"apple_build_tools,omitempty"`
	// KeptForShadowing, the table's shadow, keeps the Builder for shadowing:
	// it runs shadows of other Builders' tasks and is never addressed a task
	// of its own, and the tier rule does not count it among its repository's
	// Builders. false when absent, and the Builder's own: two tables on one
	// repository may differ in it. A shadow runs on its real run's limits, so
	// the charter refuses limits or caps on such a Builder's table.
	KeptForShadowing bool `toml:"shadow,omitempty"`
	// Reviewers are the logins whose request for changes on the Builder's
	// pull request sends it back, each still confirmed by the host to hold
	// write or more on the repository; none means any login the host confirms
	// so. The run's own login never does, whether it is named here or not.
	// saasy's reviewer App's post of a ticket's request, by the bot the
	// charter's [reviewer] names, sends it back whatever these name, since
	// they name no App's bot.
	Reviewers []string `toml:"reviewers,omitempty"`
	// RoundsBeforeApproval is how many rounds of a ticket start on their own
	// after a request for changes, round 1 its opening pull request: a later
	// round waits, blocked, for the Chief's `saasy ticket approve`, one round
	// at a time. The charter's alone, so that no ticket raises it for itself;
	// 0 when left out, read as DefaultRoundsBeforeApproval (Threshold).
	RoundsBeforeApproval int `toml:"rounds_before_approval,omitzero"`
	// MaxBuilderLanesPerRepo is how many tickets of the Builder's repository may
	// be under way at once, from a ticket's claim until it is merged, closed, or
	// parked: the same in every table on one repository. 0 when left out, read
	// as DefaultRepoLanes (RepoLanes).
	MaxBuilderLanesPerRepo int `toml:"max_builder_lanes_per_repo,omitzero"`
	// Limits bound every run of the Builder; a key left out takes its default.
	Limits Limits `toml:"limits,omitempty"`
	// Caps are the most a ticket's own limits, laid over the Builder's, may
	// reach: the limits table's keys, a key left out uncapped. The Builder's
	// limits, the defaults laid in, are held to them too.
	Caps Limits `toml:"caps,omitempty"`
	// Account names the machine's [accounts.<server>.<name>] the Builder's
	// runs spend, looked up on its harness's server (ServerOf, AccountKey):
	// required of every Builder by the charter's check (CheckAccounts).
	// Whether this machine has the account is its own config's to say, at the
	// pick and before the claim.
	Account string `toml:"account,omitempty"`
	// Tags are the repository's tags, its rows' default: each saasy's or the
	// project's own, held to the list by the charter's check.
	Tags []string `toml:"tags,omitempty"`
}

// DefaultRoundsBeforeApproval is the rounds that start on their own where a
// Builder's table leaves rounds_before_approval out.
const DefaultRoundsBeforeApproval = 2

// Threshold is the rounds of the Builder's tickets that start on their own
// (RoundsBeforeApproval), the default where its table leaves the key out.
func (b Builder) Threshold() int {
	if b.RoundsBeforeApproval == 0 {
		return DefaultRoundsBeforeApproval
	}
	return b.RoundsBeforeApproval
}

// RepoLanes is how many repo Builder lanes the Builder's repository has
// (MaxBuilderLanesPerRepo).
func (b Builder) RepoLanes() int {
	if b.MaxBuilderLanesPerRepo == 0 {
		return DefaultRepoLanes
	}
	return b.MaxBuilderLanesPerRepo
}

// RepoLanesRefused refuses n, written as max_builder_lanes_per_repo, unless it
// is the default: a second unmerged ticket of a repository would be built on a
// base that the first is about to move, and nothing orders the two yet. A
// table read already holds 0 for the key left out, so its reader asks of a zero
// that is written.
func RepoLanesRefused(n int) error {
	var why error
	switch {
	case n == DefaultRepoLanes:
		return nil
	case n == 0:
		why = errors.New("max_builder_lanes_per_repo is zero; it is a whole number of 1 or more, the tickets of the repository that may be unmerged at once")
	case n < 0:
		why = fmt.Errorf("max_builder_lanes_per_repo is %d; it is a whole number of 1 or more, the tickets of the repository that may be unmerged at once", n)
	default:
		why = fmt.Errorf("max_builder_lanes_per_repo is %d, and this saasy takes %d alone: several unmerged tickets on one repository need their pull requests merged in order, which saasy cannot do yet", n, DefaultRepoLanes)
	}
	return cli.WithHint(CodeRepoLanesRefused, why, "; ", fmt.Sprintf("write %d, or remove the line, which gives the same", DefaultRepoLanes))
}

// Key is the roster entry the Builder's table names: the builder's role, its
// kind (code when left out), harness, model, and effort.
func (b Builder) Key() Key {
	kind := b.Kind
	if kind == "" {
		kind = KindCode
	}
	return Key{Role: RoleBuilder, Kind: kind, Harness: b.Harness, Model: b.Model, Effort: b.Effort}
}

// Builders are a project's Builders by name, as its charter registers them.
// A name like "api" repeats across projects and is unique within one, the
// same reason the disk layout is project-scoped.
type Builders map[string]Builder

// Names lists the Builders, sorted.
func (bs Builders) Names() []string {
	names := make([]string, 0, len(bs))
	for n := range bs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Described lists the Builders' names for a message, or "none".
func (bs Builders) Described() string {
	names := bs.Names()
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// KeptForShadowing are the names of the Builders kept for shadowing
// (Builder.KeptForShadowing), each true; none where no Builder is.
func (bs Builders) KeptForShadowing() map[string]bool {
	kept := map[string]bool{}
	for name, b := range bs {
		if b.KeptForShadowing {
			kept[name] = true
		}
	}
	return kept
}

// OnRepository are the Builders whose remotes name the repository of the
// Builder named, by its key (vcs.RepoKey), that Builder among them, sorted;
// none for a name the Builders do not hold.
func (bs Builders) OnRepository(name string) []string {
	b, ok := bs[name]
	if !ok {
		return nil
	}
	key := vcs.RepoKey(b.Remote)
	var on []string
	for _, other := range bs.Names() {
		if vcs.RepoKey(bs[other].Remote) == key {
			on = append(on, other)
		}
	}
	return on
}

// Repository is "" for a name that the Builders do not hold.
func (bs Builders) Repository(name string) string {
	b, ok := bs[name]
	if !ok {
		return ""
	}
	return vcs.RepoKey(b.Remote)
}

// Validate checks the invariants the rest of the code relies on for a
// project's Builders. Every message names the Builder and says what would be
// accepted.
func (bs Builders) Validate() error {
	// folders maps the daemon's checkout folder, checkouts/<repo>, its name in
	// letter case folded as macOS's default disk reads it, to the first
	// Builder whose remote names it. Several Builders may share a repository,
	// one key, and so its checkout; two on different repositories whose
	// remotes end in one name would share one folder, and so would one
	// repository whose name two remotes spell in two cases on a disk that
	// minds it, which would then hold two.
	type held struct{ builder, key, folder string }
	folders := map[string]held{}
	for _, bname := range bs.Names() {
		b := bs[bname]
		who := fmt.Sprintf("builder %q", bname)
		if !builderNameRe.MatchString(bname) {
			return fmt.Errorf("builder name %q must be 1 to 32 lowercase letters, digits, or dashes, starting with a letter (it becomes a directory and a branch name)", bname)
		}
		if bname == ActorSaasy {
			return fmt.Errorf("%q is the name the run command writes its own records under and cannot be a builder's", bname)
		}
		if Reserved(bname) {
			return fmt.Errorf("%q is a role name (%s) and cannot be a builder's: of those names, a note reaches the role at %s alone", bname, strings.Join(ReservedNames, ", "), strings.Join(NoteAddressees, " or "))
		}
		if b.Remote == "" {
			return fmt.Errorf("%s: remote must be the git URL the daemon clones and pushes to", who)
		}
		repo, err := vcs.RepoName(b.Remote)
		if err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
		key := vcs.RepoKey(b.Remote)
		switch was, taken := folders[strings.ToLower(repo)]; {
		case !taken:
			folders[strings.ToLower(repo)] = held{builder: bname, key: key, folder: repo}
		case was.key != key:
			return fmt.Errorf("builders %q and %q are on different repositories, %s and %s, whose remotes end in one name, %s: the daemon keeps one checkout per repository, in a folder of that name (checkouts/%s), so the two would share it; give one of them a repository of another name", was.builder, bname, bs[was.builder].Remote, b.Remote, repo, repo)
		case was.folder != repo:
			return fmt.Errorf("builders %q and %q are on one repository, and their remotes, %s and %s, spell its name %s and %s: the daemon's checkout of it is a folder of that name, which a disk that minds the letter case would hold twice; spell it one way in both", was.builder, bname, bs[was.builder].Remote, b.Remote, was.folder, repo)
		}
		if b.Harness != VendorClaudeCode && b.Harness != VendorCodex {
			return fmt.Errorf("%s: harness %q must be %q or %q", who, b.Harness, VendorClaudeCode, VendorCodex)
		}
		if b.Kind != "" && !builderKinds[b.Kind] {
			return fmt.Errorf("%s: kind %q must be %q, %q, or %q", who, b.Kind, KindCode, KindIntegration, KindContracts)
		}
		if b.Model == "" {
			return fmt.Errorf("%s: model must be set, the exact model ID such as \"claude-fable-5-1\". saasy has no default: without one the run would take whatever the account defaults to", who)
		}
		if err := CheckModel(b.Harness, b.Model); err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
		if b.Effort == "" {
			return fmt.Errorf("%s: effort must be set%s. saasy has no default", who, effortHint(b.Harness))
		}
		if err := CheckEffort(b.Harness, b.Model, b.Effort); err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
		switch {
		case b.Harness == VendorCodex && b.Account == "":
			return fmt.Errorf("%s: %w", who, b.noAccount())
		case b.Account != "" && !ValidAccountName(b.Account):
			return fmt.Errorf("%s: account %q must be 1 to 32 lower-case letters, digits, or dashes, starting with a letter", who, b.Account)
		}
		if err := b.checkAppleBuildTools(); err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
		if b.RoundsBeforeApproval < 0 {
			return fmt.Errorf("%s: rounds_before_approval is %d; it is a whole number of 1 or more, the rounds of a ticket that start on their own, %d when left out", who, b.RoundsBeforeApproval, DefaultRoundsBeforeApproval)
		}
		if err := RepoLanesRefused(b.RepoLanes()); err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
		if err := b.Limits.Check(); err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
		if err := b.Caps.checkCaps(); err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
		if err := b.Limits.CheckCaps(b.Caps); err != nil {
			return fmt.Errorf("%s: %w in its caps. A Builder's limits are where its tickets' start, and are held to its caps as a ticket's are: lower the limit, or raise the cap", who, err)
		}
		if err := checkReviewers(b.Reviewers); err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
		if err := bs.checkContract(bname, b); err != nil {
			return fmt.Errorf("%s: %w", who, err)
		}
	}
	return nil
}

// OnMacOS is whether this machine is macOS, the one platform Apple's build
// tools run on. A test replaces it.
var OnMacOS = runtime.GOOS == "darwin"

// checkAppleBuildTools holds apple_build_tools to a Claude Builder on a
// macOS machine: only the Claude launcher and its gate open the folders, and
// only macOS has them.
func (b Builder) checkAppleBuildTools() error {
	switch {
	case !b.AppleBuildTools:
		return nil
	case b.Harness != VendorClaudeCode:
		return fmt.Errorf("apple_build_tools is a key of a Builder whose harness is %q alone, and this one's is %q: no boundary of a %s session opens Apple's build tools' folders. Leave the key out", VendorClaudeCode, b.Harness, b.Harness)
	case !OnMacOS:
		return fmt.Errorf("apple_build_tools is true, and this machine is %s: the key opens folders of macOS's own temp folder to the Builder's runs, which no other system has. A charter that turns it on is read on macOS alone", runtime.GOOS)
	}
	return nil
}

// noAccount is the refusal of a Builder that names no account.
func (b Builder) noAccount() error {
	return fmt.Errorf("a Builder names its account, account = \"<name>\", which each machine's config maps in [accounts.%s.<name>] to a login on server %q", ServerOf(b.Harness), ServerOf(b.Harness))
}

// CheckAccounts refuses a Builder of either harness that names no account:
// the charter's check, where Validate takes a legacy config's Claude
// Builders, written before accounts, as they are. Which login an account is
// is each machine's config's to say, at the pick and before the claim.
func (bs Builders) CheckAccounts() error {
	for _, name := range bs.Names() {
		if b := bs[name]; b.Account == "" {
			return fmt.Errorf("builder %q: %w", name, b.noAccount())
		}
	}
	return nil
}

// checkReviewers holds a Builder's reviewers to logins a host's user can
// have, each named once: a host compares logins without regard to case.
func checkReviewers(reviewers []string) error {
	seen := map[string]bool{}
	for _, login := range reviewers {
		if !IsPersonsLogin(login) {
			return fmt.Errorf("reviewers entry %q is not a user's login on a code host: %s; an App's bot is never a reviewer", login, PersonsLoginForm)
		}
		if seen[strings.ToLower(login)] {
			return fmt.Errorf("reviewers names %q twice; a host takes a login whatever its case", login)
		}
		seen[strings.ToLower(login)] = true
	}
	return nil
}

// effortHint lists the harness's effort levels for an error message, or
// nothing for a harness whose list is not settled.
func effortHint(harness string) string {
	levels := HarnessEfforts(harness)
	if levels == nil {
		return ""
	}
	return ", one of " + strings.Join(levels, ", ")
}

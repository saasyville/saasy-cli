package runner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// Runner launches one headless builder session and reports what happened.
// Implementations: claudecode.Launcher and codex.Launcher. A Runner decides
// nothing about policy: it translates the RunSpec it is given into the
// vendor's flags and files, and reads the result back.
type Runner interface {
	Launch(ctx context.Context, spec RunSpec) (RunResult, error)
}

// Limits bound one run. All three are required: a run with no cap is not
// started, so that no session runs or spends without an end.
type Limits struct {
	MaxTurns     int
	MaxBudgetUSD float64
	// Timeout is the longest the session may run before it is stopped.
	Timeout time.Duration
}

// LimitsFrom takes a session's limits from a Builder's config, with the
// default for every key the config leaves out.
func LimitsFrom(l config.Limits) Limits {
	l = l.WithDefaults()
	return Limits{MaxTurns: l.MaxTurns, MaxBudgetUSD: l.MaxBudgetUSD, Timeout: l.Timeout.Std()}
}

// DefaultLimits takes the session ceilings from config to guard against
// runaway runs. A session has no target for turns, spending or duration.
var DefaultLimits = LimitsFrom(config.Limits{})

// EnvAnthropicKey is the variable Claude Code reads an API key from: the one
// login variable a Claude session is handed, on an api_key account.
const EnvAnthropicKey = "ANTHROPIC_API_KEY"

// RunSpec is one launch.
type RunSpec struct {
	// RunID is the run's ID and the session's: a UUID.
	RunID string
	// Ticket is the ticket ID; the guard hook checks commit trailers
	// against it.
	Ticket string
	// Root is the saasy config root; RunDir is this run's directory under
	// it, where the generated files, the output stream, and caches go.
	Root   string
	RunDir string
	// Clone is the builder's clone, the session's working directory.
	Clone string
	// Cache is the project's own dependency cache, which presets name as
	// {cache}: the prefetch fills it and the session reads it.
	Cache string
	// DenyRead are folders the session may not read beyond the roots every
	// run closes: the machine's own list, from the config.
	DenyRead []string
	// Credentials is the machine's credentials folder, which the session's
	// boundary closes whatever its preset says, since it holds the accounts'
	// logins; "" names none.
	Credentials string
	// Prompt is the ticket prompt.
	Prompt string
	// Instructions is the Builder's instructions, rendered for this builder
	// from saasy's own template or the project's (templates.BuilderInstructions).
	// They open what the session is given as its instructions; they never come
	// from the repo, which the Builder can write.
	Instructions string
	// Rules are the rules the run is given, for this run's role alone.
	Rules Rules
	// Shortens is which parts of the instructions the project can shorten, for
	// the refusal of ones past InstructionsMax.
	Shortens Shortens
	// RepoFiles are the repository's own instruction files, which the
	// instructions pass before the safety rules (RepoRules), as the base branch's
	// commit the run fetched holds them, or a shadow's real run fetched, read
	// through the daemon's checkout before the clone is made (ReadRepoFiles):
	// never the clone's, whose branch a round's earlier session wrote.
	RepoFiles []RepoFile
	// Preset is the builder's command preset, as loaded.
	Preset policy.Preset
	// ReadOnly are directories the session may read beyond the clone and
	// the preset's own: the project's blueprints, templates, skills.
	ReadOnly []string
	// Hooks is the hooks settings fragment from the templates.
	Hooks []byte
	// Budgets is the size-budget table the session's hook reads, the project's
	// own or saasy's: the launcher writes it into the run directory and names
	// the copy in the hook's command. Empty, the hook reads saasy's own.
	Budgets []byte
	// SkillDirs are folders of skills handed to the session: the builder's
	// and the shared ones, the built-in ones as the run wrote them into its
	// run directory and the project's (config.Paths.SkillDirs). Each skill is
	// a folder holding a SKILL.md.
	SkillDirs []string
	// SkillList is the list of the run's skills as its instructions hold it,
	// written for the harness by the launcher (Instructor) before the run's
	// claim and checked with the other parts of them there: the launch
	// passes this text, and refuses one whose skills it would list otherwise.
	SkillList string
	// RunWrites are the paths in RunDir the harness's boundary opens to
	// writing for the harness's own state and the bridge's calls, which the
	// instructions' bounds name (Bounds). Foundation's home, opened beside them
	// with Apple's build tools on, is not among them: the bounds name it with
	// the tools' folders.
	// RunClosed are the paths in them the boundary closes again, which the
	// bounds name too: a Codex run's closed names of its Codex folder. Both are
	// the launcher's own, said before the claim (Instructor) and set again at
	// the launch.
	RunWrites []string
	RunClosed []string
	// Account is the Builder's named account (config.Builder.Account): a
	// Codex Builder's whose key is BrokerKey or whose sign-in BrokerTokens
	// reads, a Claude Builder's whose secret is LoginToken, or on a
	// subscription account whose folder is LoginDir.
	Account string
	// Model and Effort are already resolved (see Resolve); both are set.
	Model  string
	Effort string
	// AuthorName and AuthorEmail are the git identity of the builder's
	// commits. The session cannot read the user's git config and may not
	// set its own, so without these git would invent one from the login
	// and host name, or refuse to commit.
	AuthorName  string
	AuthorEmail string
	// BridgeToken is the per-run token; empty runs without the bridge.
	BridgeToken Secret
	// LoginToken is a Claude session's login on an api_key account, its
	// account's API key, and LoginVar the variable the session gets it in,
	// EnvAnthropicKey and no other. The session runs inside a sandbox the
	// user's keychain cannot be reached from, so it logs in with this, passed
	// in its environment and written nowhere. A Codex run, whose login is its
	// broker's, has neither, nor has a run with a LoginDir.
	LoginToken Secret
	LoginVar   string
	// BrokerKey is a Codex run's login, its api_key account's OpenAI API key,
	// which the launcher hands its run's broker in memory alone: no session
	// holds it, in its environment or in a file. BrokerTokens is a Codex run's
	// login on a subscription account in its place, where its broker reads
	// the account's current access token. A Codex run has one of the two, a
	// Claude run neither.
	BrokerKey    Secret
	BrokerTokens AccountTokens
	// LoginDir is a subscription account's folder (config.Paths.Login), for a
	// Claude Builder on one: Claude Code keeps its own login there, and the
	// session runs with the folder as its config directory and no login
	// variable at all. saasy never reads the login.
	LoginDir string
	// ExtraEnv are variables the builder's config declares beyond the
	// preset's. A name the run fixes itself is refused (ReservedEnv).
	ExtraEnv map[string]string
	Limits   Limits
	// Protected are the repo's protected test files the session may not
	// change, by their paths in the clone with forward slashes: the files the
	// base commit's `protected` patterns cover, and those under the Builder's
	// outside_test_paths, less those the ticket's allowance names. The gate
	// decides on the branch's diff; this is what tells the Builder during the
	// session.
	Protected []string
	// OutsideTests are the Builder's outside_test_paths, the folders of the
	// tests of the repository's outside, which the run's bounds name.
	OutsideTests []string
	// ContractPaths are the Builder's contract_paths, whose files the gate
	// lets a branch change only by the ticket's allowance; the run's bounds
	// name them.
	ContractPaths []string
	// Apple is the user's temp folder, resolved before the claim, for a
	// Claude Builder whose charter turns on Apple's build tools: the launch
	// opens the folders of their five patterns (policy.AppleTools) and gives
	// the session a home of its own for Foundation, and the run's bounds name
	// both. The zero value for every other run.
	Apple policy.AppleTools
}

// AccountTokens is where a Codex run's broker reads its openai subscription
// account's current access token, Sign in with ChatGPT's, afresh at each call
// (credentials.ChatGPTAccess): the daemon renews the sign-in, and the run's
// process holds the credentials folder's key from its pipe. It never renews.
type AccountTokens interface {
	AccessToken(ctx context.Context) (string, error)
}

// Action is one thing a session did, for whoever watches the run while it
// goes: a tool it called, and the part of the call's input that says what the
// call was for (a command, a file, a pattern), or "" when no part does. Both
// are the session's own words, unbounded and untrusted: whoever shows them
// takes the run's secrets out, makes them printable, and bounds them.
type Action struct {
	Tool string
	What string
}

// Follower is a launcher whose sessions can be watched. Follow reads what
// the session of the run directory reports while it runs and calls emit for
// each action, in order, until ctx is done; it then looks once more, so the
// session's last actions are not lost. It only reads: it decides nothing
// about the session and changes no file. The run directory may be empty when
// it starts.
type Follower interface {
	Follow(ctx context.Context, runDir, session string, emit func(Action))
}

// GroupFile is the file in a run directory that holds the process group of
// the run's session while it is going: one number and a newline. A session is
// started in a group of its own, and stopped by signalling the group.
const GroupFile = "session.pgid"

// Secret is a value that must not reach a log line, an error message, or a
// file by accident: printed or marshalled it is "[redacted]". Reveal is the
// one way to the value, so every place a secret is used can be found by name.
type Secret string

const redacted = "[redacted]"

// Reveal returns the secret itself.
func (s Secret) Reveal() string { return string(s) }

func (Secret) String() string                { return redacted }
func (Secret) GoString() string              { return redacted }
func (Secret) MarshalText() ([]byte, error)  { return []byte(redacted), nil }
func (Secret) LogValue() slog.Value          { return slog.StringValue(redacted) }
func (Secret) Format(f fmt.State, verb rune) { fmt.Fprint(f, redacted) }

// ReservedEnv reports whether a variable name belongs to the run and cannot
// be set by a preset or a builder's config. The list is policy's
// (policy.ReservedEnv), so that the charter's check of a preset runs it
// before a launch does.
func ReservedEnv(name string) bool { return policy.ReservedEnv(name) }

// CheckEnv refuses a variable map, from the named source, that holds a name
// that is not a variable name or that the run reserves (policy.CheckEnv).
func CheckEnv(source string, env map[string]string) error { return policy.CheckEnv(source, env) }

// Denial is one tool call the vendor refused.
type Denial struct {
	Tool      string `json:"tool"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	// Input is the refused call's input as the vendor reported it: for
	// Bash, the command.
	Input string `json:"input,omitempty"`
	// Reason is the refusal's reason, where the refuser gave one: the
	// guard's own record does under Codex.
	Reason string `json:"reason,omitempty"`
}

// RunResult is what a finished session reported.
type RunResult struct {
	// ExitStatus is the vendor CLI's exit status.
	ExitStatus int `json:"exit_status"`
	// SessionID is the vendor's session ID; for Claude Code, the RunID.
	SessionID string `json:"session_id"`
	// Outcome is the vendor's own result label, such as "success" or
	// "error_max_turns". Failed is true when the vendor marked the result
	// an error or the CLI exited non-zero.
	Outcome string `json:"outcome"`
	Failed  bool   `json:"failed"`
	// What the vendor said of how the session ended, beside Outcome, from
	// which a failure that was not the work's is told apart: TerminalReason is
	// the result's own ("completed", "api_error", ...); APIErrorStatus the
	// HTTP status of the request that ended it, 0 for none; APIError the error
	// the CLI put on its last assistant line in place of the model's answer,
	// one of the vendor's names ("overloaded", "authentication_failed", ...);
	// APIRetries how many times the CLI retried a request. A name is as the
	// vendor gave it, whole: the run cuts it short once the secrets are out of
	// it.
	TerminalReason string `json:"terminal_reason,omitempty"`
	APIErrorStatus int    `json:"api_error_status,omitempty"`
	APIError       string `json:"api_error,omitempty"`
	APIRetries     int    `json:"api_retries,omitempty"`
	// LoginFolder is the launcher's own finding, kept apart from the vendor's
	// words: the subscription account's folder held what Claude Code does not
	// write there, or the run's history could not be moved out of it
	// (LoginFolderError). APIError then keeps the vendor's error where the
	// session ended on one, and is LoginFolderError where it did not.
	LoginFolder bool `json:"login_folder,omitempty"`
	// UsageBefore and UsageAfter are the account's usage windows as the
	// session's first and last report of them gave them: the Claude stream's
	// rate-limit lines. A Codex run has none: its account is an API key, whose
	// answers the broker reads no window from.
	UsageBefore *Usage `json:"usage_before,omitempty"`
	UsageAfter  *Usage `json:"usage_after,omitempty"`
	// Tokens are the session's five token counts, nil where none was
	// reported; CostFrom is how CostUSD was reckoned (CostHarness,
	// CostBroker, CostEstimate).
	Tokens   *Tokens `json:"tokens,omitempty"`
	CostFrom string  `json:"cost_from,omitempty"`
	// Stopped is true when the run stopped the session: at its time limit, or
	// because the run itself was cancelled. A session that had already
	// printed its result when it was stopped still has that result, and this
	// says it did not end by itself.
	Stopped bool `json:"stopped,omitempty"`
	// End is the launcher's own verdict on what ended a session that ran,
	// made where it judged each proof and each stop: EndUntrusted, EndStopped,
	// EndSessionLimit, EndCancelled, EndSuccess, or EndVendor; "" when no
	// session ran. The run names the record's session_end from it, and keeps
	// no field of it.
	End string `json:"end,omitempty"`
	// Leftover is how many processes the session had started and left
	// running when it was over, in whatever process group or session of
	// their own, which were then stopped from inside its boundary.
	// Unswept says why that could not be done, or is not known to have been;
	// empty when it was.
	Leftover int    `json:"leftover,omitempty"`
	Unswept  string `json:"unswept,omitempty"`
	// CLIVersion is the vendor CLI's version, as the session reported it in
	// its first message.
	CLIVersion string `json:"cli_version,omitempty"`
	// Summary is the session's final message.
	Summary string  `json:"summary,omitempty"`
	CostUSD float64 `json:"cost_usd"`
	Turns   int     `json:"turns"`
	// Model is the model the session reported at start; Models are those
	// it billed, which also shows a fallback partway through.
	// ModelSubstituted is true when a full model ID was asked for and the
	// session started on a different one: the vendor replaces a retired or
	// disallowed model and only warns. An alias names no one ID, so a run
	// asked for by alias is never flagged; compare Model with what was
	// expected.
	Model            string   `json:"model,omitempty"`
	Models           []string `json:"models,omitempty"`
	ModelSubstituted bool     `json:"model_substituted,omitempty"`
	Denials          []Denial `json:"denials"`
	// DenialsIn names where every refused call is, past those the record
	// lists: the session's stream where empty (Claude's), the guard's own
	// record under Codex. DenialNotes are what that record held that is no
	// refused call, which Denials does not count.
	DenialsIn   string   `json:"denials_in,omitempty"`
	DenialNotes []string `json:"denial_notes,omitempty"`
	// TranscriptPath is the vendor's transcript; StreamPath and StderrPath
	// are the session's raw output, kept in the run directory.
	TranscriptPath string        `json:"transcript_path,omitempty"`
	StreamPath     string        `json:"stream_path"`
	StderrPath     string        `json:"stderr_path"`
	Duration       time.Duration `json:"duration"`
}

// The launcher's verdicts on what ended a session (RunResult.End).
const (
	// EndUntrusted: a proof of the launcher's own failed after the session
	// ran, with a result or none: its tools or its settings found wrong once
	// it had ended, a session too short for the watch, a result with no
	// first message.
	EndUntrusted = "untrusted"
	// EndStopped: a session stopped for breaking the run's rules as it ran,
	// while the run's context was alive: by the launcher's watch, or under
	// Codex by the broker's refusal of a request the run's rules refuse. It
	// stands whatever came first, the session's own time limit passing too.
	EndStopped = "stopped"
	// EndSessionLimit: the session's own time limit stopped it, while the
	// run's context was alive, and nothing stopped it for breaking the run's
	// rules.
	EndSessionLimit = "session_time_limit"
	// EndCancelled: the run's context ended the session.
	EndCancelled = "cancelled"
	// EndSuccess: a result in hand, whatever the result says.
	EndSuccess = "success"
	// EndVendor: anything else, the login the vendor refused, or no result
	// and no stop.
	EndVendor = "vendor"
)

// LoginFolderError is saasy's own name for the finding RunResult.LoginFolder
// marks, a cause of the account's that no new run mends, whatever else ended
// the launch: a launch on a subscription account whose folder, before the
// launch or once the launch had made the run's history folder and its config
// folder, held at its top a name Claude Code does not write there, or one of
// its names of another kind, or a link, or a lock folder holding anything, or
// whose history could not be moved out of it. It is the result's APIError
// where the vendor gave none, beside the vendor's names for a refused login.
const LoginFolderError = "login_folder"

// FoundLoginFolder marks res with the finding LoginFolderError names: failed,
// LoginFolder set, and APIError LoginFolderError where the vendor's own error
// is not there.
func FoundLoginFolder(res *RunResult) {
	res.Failed, res.LoginFolder = true, true
	if res.APIError == "" {
		res.APIError = LoginFolderError
	}
}

// RateLimit is one of the account's usage windows as the vendor reported it
// during a session: its status ("allowed", "allowed_warning", "rejected"),
// which window it is, how much of it is used (0 to 1), and when it resets,
// as a Unix time in seconds.
type RateLimit struct {
	Status      string  `json:"status,omitempty"`
	Type        string  `json:"type,omitempty"`
	Utilization float64 `json:"utilization,omitempty"`
	ResetsAt    int64   `json:"resets_at,omitempty"`
}

// Usage is the account's usage at one report of a session: each window with
// its used share (0 to 1), its length in minutes, and its reset, a Unix time
// in seconds; and where the vendor said one, its word on the account
// ("allowed", "allowed_warning", "rejected") and the window that word is of.
type Usage struct {
	Status  string        `json:"status,omitempty"`
	Window  string        `json:"window,omitempty"`
	Windows []UsageWindow `json:"windows"`
}

// UsageWindow is one of an account's usage windows.
type UsageWindow struct {
	Name     string  `json:"name"`
	Used     float64 `json:"used"`
	Minutes  int     `json:"minutes,omitempty"`
	ResetsAt int64   `json:"resets_at,omitempty"`
}

// Tokens are a session's five token counts, by the run record's names.
type Tokens struct {
	Input       int64 `json:"input"`
	Cached      int64 `json:"cached"`
	CacheWrites int64 `json:"cache_writes"`
	Output      int64 `json:"output"`
	Reasoning   int64 `json:"reasoning"`
}

// How a session's dollars were reckoned (RunResult.CostFrom): the harness's
// own figure, a Claude run's; the broker's at API rates, a Codex run's; and
// the broker's with some of it estimated from a stream cut short.
const (
	CostHarness  = "harness"
	CostBroker   = "broker"
	CostEstimate = "estimate"
)

var (
	uuidRe   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	ticketRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,7}-[0-9a-f]{7}$`)
	// authorEmailRe is loose on purpose: something@something, no spaces or
	// angle brackets.
	authorEmailRe = regexp.MustCompile(`^[^\s<>@]+@[^\s<>@]+$`)
)

// Validate checks what every vendor adapter relies on, before any file is
// written or process started.
func (s RunSpec) Validate() error {
	if !uuidRe.MatchString(s.RunID) {
		return fmt.Errorf("run ID %q must be a lowercase UUID; the vendor uses it as the session ID", s.RunID)
	}
	if !ticketRe.MatchString(s.Ticket) {
		return fmt.Errorf("ticket %q is not a ticket ID", s.Ticket)
	}
	for name, dir := range map[string]string{"config root": s.Root, "run directory": s.RunDir, "clone": s.Clone, "project cache": s.Cache} {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("%s %q must be an absolute path", name, dir)
		}
	}
	for _, dir := range s.DenyRead {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("denied folder %q must be an absolute path", dir)
		}
	}
	if info, err := os.Stat(s.Clone); err != nil || !info.IsDir() {
		return fmt.Errorf("builder clone %s is not a directory; Branch creates it before a launch", s.Clone)
	}
	if strings.TrimSpace(s.Prompt) == "" {
		return fmt.Errorf("the run has no prompt")
	}
	switch {
	case strings.TrimSpace(s.Instructions) == "":
		return fmt.Errorf("the run has no Builder's instructions; they are rendered for every run, from saasy's own template or the project's, and a session is not started without them")
	case len(s.Instructions) > InstructionsMax:
		return fmt.Errorf("the Builder's instructions are %d bytes, over the %d they may be", len(s.Instructions), InstructionsMax)
	case !utf8.ValidString(s.Instructions) || strings.ContainsRune(s.Instructions, 0):
		return fmt.Errorf("the Builder's instructions are not plain text")
	case strings.TrimSpace(s.Rules.Safety) == "":
		return fmt.Errorf("the run has no safety rules; saasy gives them to every run, nothing turns them off, and a session is not started without them")
	}
	if !config.ValidModel(s.Model) {
		return fmt.Errorf("model %q is not a model alias or ID; Resolve picks one, a run never takes the account's default", s.Model)
	}
	if s.Effort == "" {
		return fmt.Errorf("the run has no effort level; Resolve picks one")
	}
	if strings.TrimSpace(s.AuthorName) == "" || !authorEmailRe.MatchString(s.AuthorEmail) || strings.ContainsAny(s.AuthorName, "<>\n") {
		return fmt.Errorf("the run needs a commit author name and email, got %q <%s>", s.AuthorName, s.AuthorEmail)
	}
	switch {
	case s.LoginDir != "" && !filepath.IsAbs(s.LoginDir):
		return fmt.Errorf("the account's folder %q must be an absolute path", s.LoginDir)
	case s.LoginDir != "" && (s.LoginVar != "" || s.LoginToken != ""):
		return fmt.Errorf("the run names both its account's folder and a login in %q: a subscription account's login is Claude Code's own, in its folder, and a session on one is handed no login variable", s.LoginVar)
	case s.LoginVar != "" && s.LoginVar != EnvAnthropicKey:
		return fmt.Errorf("the run's login is handed in %q, and a Claude session is handed its account's API key in %s alone", s.LoginVar, EnvAnthropicKey)
	case s.LoginVar != "" && (s.LoginToken == "" || strings.ContainsAny(s.LoginToken.Reveal(), " \t\r\n\x00")):
		return fmt.Errorf("the run has no API key, or one with white space in it; a builder session cannot use the keychain login, so saasy needs its account's secret in its environment")
	case s.BrokerKey != "" && s.BrokerTokens != nil:
		return fmt.Errorf("the run names both a key for its broker and its account's sign-in: a Codex run's broker takes the one its account's kind gives, an api_key account's key or a subscription account's sign-in")
	case (s.BrokerKey != "" || s.BrokerTokens != nil) && (s.LoginDir != "" || s.LoginVar != ""):
		return fmt.Errorf("the run names both a key for its broker and a login of its session's: a Codex run's key is its broker's alone, and its session is handed no login")
	case strings.ContainsAny(s.BrokerKey.Reveal(), " \t\r\n\x00"):
		return fmt.Errorf("the run's key for its broker has white space in it")
	}
	if strings.ContainsAny(s.BridgeToken.Reveal(), " \t\r\n\x00") {
		return fmt.Errorf("the run's bridge token has white space in it")
	}
	// A spec that was printed or marshalled and read back holds the word a
	// secret prints as, not the secret.
	if s.LoginToken == redacted || s.BridgeToken == redacted || s.BrokerKey == redacted {
		return fmt.Errorf("the run's API key, its broker's key, or its bridge token is the text %q, which is what a secret prints as: the spec was copied through its printed form and the secret was lost on the way", redacted)
	}
	if err := CheckEnv("the builder's extra environment", s.ExtraEnv); err != nil {
		return err
	}
	// The budget is passed to the vendor in cents; anything smaller would
	// be written as zero.
	if s.Limits.MaxTurns <= 0 || s.Limits.MaxBudgetUSD < 0.01 || s.Limits.Timeout <= 0 {
		return fmt.Errorf("a run needs a turn cap, a budget cap of at least one cent, and a timeout, all above zero; got %+v", s.Limits)
	}
	return nil
}

// Resolve picks the model and effort for one run: the ticket's when it sets
// one, else the builder's. There is no third choice: a builder's config must
// name both, so a run with neither is refused rather than given a default
// nobody chose. An effort the Builder's harness does not list, or that saasy's
// list says the model lacks, is refused here; the harness itself would quietly
// run a lower one (config.CheckEffort).
func Resolve(harness, builderModel, builderEffort, ticketModel, ticketEffort string) (model, effort string, err error) {
	levels := config.HarnessEfforts(harness)
	if levels == nil {
		return "", "", fmt.Errorf("harness %q has no runner yet", harness)
	}
	model = firstSet(ticketModel, builderModel)
	effort = firstSet(ticketEffort, builderEffort)
	if model == "" {
		return "", "", fmt.Errorf("neither the ticket nor the builder's config names a model; set model under the builder in the config")
	}
	if err := config.CheckModel(harness, model); err != nil {
		return "", "", err
	}
	if effort == "" {
		return "", "", fmt.Errorf("neither the ticket nor the builder's config names an effort; set effort under the builder in the config, one of %s", strings.Join(levels, ", "))
	}
	if err := config.CheckEffort(harness, model, effort); err != nil {
		return "", "", err
	}
	return model, effort, nil
}

// BaseEnv is the environment every launched process starts from: the three
// variables a process cannot do without, taken from saasy's own
// environment, and nothing else. GH_TOKEN, SSH_AUTH_SOCK, and whatever else
// saasy was started with stay behind: a session gets no token, agent, or
// setting of the user's that the run did not hand it.
func BaseEnv() map[string]string {
	env := map[string]string{}
	for _, k := range []string{"PATH", "HOME", "TMPDIR"} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

// GitEnv is what git runs with inside a builder session, whatever the
// vendor. The user's global git config is under the home directory, which a
// sandboxed command may not read, and git stops when it cannot read it; a
// builder has no business with the Chief's aliases, signing setup, or
// credential helper either. So git gets no global and no system config, no
// user-level ignore or attributes file, and never waits at a prompt. The
// commit identity comes from the author and committer variables.
func GitEnv() map[string]string {
	return map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_TERMINAL_PROMPT": "0",
		"GIT_CONFIG_COUNT":    "2",
		"GIT_CONFIG_KEY_0":    "core.excludesFile",
		"GIT_CONFIG_VALUE_0":  os.DevNull,
		"GIT_CONFIG_KEY_1":    "core.attributesFile",
		"GIT_CONFIG_VALUE_1":  os.DevNull,
	}
}

// shimDir is where macOS keeps its stand-ins for the developer tools: git,
// make, clang and the rest there are one small program that looks the real
// tool up through xcrun on every call.
const shimDir = "/usr/bin"

// xcrun is the lookup tool itself; a variable so a test can stand one in.
var xcrun = "/usr/bin/xcrun"

// DeveloperBin returns the directory that holds the real developer tools on
// macOS. Inside a sandbox the stand-ins in /usr/bin cannot keep their lookup
// cache, which lives in the temp directory every session of the user
// shares: each git or make call then prints errors and repeats the lookup.
// With this directory ahead of /usr/bin on the PATH a session runs the real
// tools and the stand-ins are never reached. It is asked for outside the
// sandbox, where the lookup works.
func DeveloperBin(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, xcrun, "--find", "git")
	cmd.Env = EnvList(BaseEnv())
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("finding the developer tools with %s --find git: %w", xcrun, err)
	}
	dir := filepath.Dir(strings.TrimSpace(string(out)))
	if info, err := os.Stat(dir); !filepath.IsAbs(dir) || err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s --find git answered %q, which is not a tool in a directory", xcrun, strings.TrimSpace(string(out)))
	}
	return dir, nil
}

// PathAheadOfShims returns the PATH list with dir put just ahead of
// /usr/bin, so a tool found earlier on the PATH (a package manager's git)
// still wins and only the stand-ins are passed over. The list is returned
// unchanged when dir is empty, is the stand-ins' own directory, already
// comes first, or the list has no /usr/bin.
func PathAheadOfShims(list, dir string) string {
	if dir == "" || dir == shimDir {
		return list
	}
	parts := filepath.SplitList(list)
	for i, p := range parts {
		switch filepath.Clean(p) {
		case dir:
			return list
		case shimDir:
			out := append(append(append([]string{}, parts[:i]...), dir), parts[i:]...)
			return strings.Join(out, string(os.PathListSeparator))
		}
	}
	return list
}

// AbsolutePath keeps the entries of a PATH list that are absolute paths. An
// empty or relative entry is looked up in the working directory, which for a
// session is the clone and for a gate command the branch's checkout.
func AbsolutePath(list string) string {
	var keep []string
	for _, dir := range filepath.SplitList(list) {
		if filepath.IsAbs(dir) {
			keep = append(keep, dir)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

// EnvList renders an environment map as sorted KEY=value pairs.
func EnvList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// Prefetch runs a preset's dependency fetch in dir, unsandboxed and with the
// network, so the builder never needs either. dir is the daemon's checkout at
// origin's base branch, the commit Base fetched, for a round as for a new run:
// the list fetched outside the boundary is one a person merged, never one a
// session wrote, as the repository's own instruction files a new run's and a
// round's session is handed are read at that commit (ReadRepoFiles). The
// preset is expanded with the run's own variables first, so
// the fetch fills the same cache the builder will read. Each command is split
// on spaces and run directly, with BaseEnv plus the preset's prefetch_env;
// output goes to prefetch.log in the run directory.
func Prefetch(ctx context.Context, preset policy.Preset, vars policy.Vars, dir string) error {
	if len(preset.Prefetch) == 0 {
		return nil
	}
	preset, err := preset.Expand(vars)
	if err != nil {
		return err
	}
	runDir := vars.Run
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(runDir, "prefetch.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	env := BaseEnv()
	for k, v := range preset.PrefetchEnv {
		env[k] = v
	}
	for _, line := range preset.Prefetch {
		argv := strings.Fields(line)
		if len(argv) == 0 {
			continue
		}
		fmt.Fprintf(log, "$ %s\n", line)
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Dir = dir
		cmd.Env = EnvList(env)
		cmd.Stdout = log
		cmd.Stderr = log
		cmd.WaitDelay = 10 * time.Second
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("prefetch %q in %s: %w (output in %s); the builder cannot fetch dependencies itself, so the run does not start", line, dir, err, log.Name())
		}
	}
	return nil
}

func firstSet(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

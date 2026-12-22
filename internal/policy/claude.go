package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// BridgeServer is the name the bridge is registered under in the MCP
// config; its tools reach the builder as mcp__saasy__<tool>.
const BridgeServer = "saasy"

// BridgeTokenEnv carries the per-run token to the bridge process: it is set in
// the MCP server's own environment, never in the session's. That keeps it out
// of every command's environment, not out of the session's reach: the MCP
// config that names it is a file the session can read while the run lasts. The
// token is the session's own credential, and the broker outside the boundary
// enforces what it may do with it.
const BridgeTokenEnv = "SAASY_RUN_TOKEN"

// BridgeDirEnv carries the run's bridge folder to the bridge process, the one
// path it writes calls into and reads answers from.
const BridgeDirEnv = "SAASY_BRIDGE_DIR"

// The bridge folders' names under a run directory: <run>/bridge, with calls/
// written by the session and answers/ by the broker. The bridge package builds
// its paths from these. BridgeTokenFile is the name of the file beside the
// bridge folder that holds a Codex run's token for `saasy bridge`, at
// BridgeTokenPath.
const (
	BridgeFolder        = "bridge"
	BridgeCallsFolder   = "calls"
	BridgeAnswersFolder = "answers"
	BridgeTokenFile     = "bridge-token"
)

// BridgeTokenPath is the run token's file of the run directory run,
// <run>/bridge-token: the one place a Codex run's launcher writes it, readable
// inside the boundary and closed to writes, and `saasy bridge` reads it on
// every call.
func BridgeTokenPath(run string) string {
	return filepath.Join(run, BridgeTokenFile)
}

// AgentFolders are the folders of a repository that configure an agent
// harness, at any depth, which no Builder writes: Claude Code's, Codex's, and
// the one Codex and others read skills from. The list is vcs.AgentFolders,
// where Collect, which imports no policy, refuses a branch whose commits touch
// one. The guard and Collect match the names in any letter case; a Claude
// Builder's settings deny them as written, and the boundary, on macOS, in
// every case (cloneClosed).
var AgentFolders = vcs.AgentFolders

// Policy is everything a Claude Code builder run is allowed, decided before
// launch. ClaudeSettings turns it into the per-run settings file; nothing in
// it comes from the builder's clone.
type Policy struct {
	// Home is the user's home directory, Root the saasy config root, Clone
	// the builder's clone (the session's working directory), RunDir this
	// run's directory.
	Home   string
	Root   string
	Clone  string
	RunDir string
	// Tmp is the run's own temp directory. The vendor's default temp
	// directory is shared by every session of the user on the machine.
	Tmp string
	// RuntimeTmp is the temp directory of the sandbox runtime itself, the
	// process that sets the boundary up and stays outside it. The runtime
	// keeps files of its own there, among them the socket its proxy passes
	// every request through, and it opens them by path with the user's
	// rights. So it is a folder of its own that nothing inside the boundary
	// may read or write: in a folder the session could write, the session
	// could put a link to any socket on the machine in that socket's place.
	RuntimeTmp string
	// Preset is the builder's command preset, already expanded.
	Preset Preset
	// ReadOnly are further directories the session may read: the project's
	// blueprints, the installed templates and skills.
	ReadOnly []string
	// DenyRead are further folders the session may not read: the machine's
	// own list, from the config.
	DenyRead []string
	// Credentials is the machine's credentials folder, canonical, which the
	// boundary closes whatever the preset says (Confine).
	Credentials string
	// Hooks is the hooks settings fragment (templates' hooks.json).
	Hooks []byte
	// Budgets is the absolute path of the run's copy of the size budgets,
	// which the size-budget hook's command is given; "" hands the hook none,
	// and it reads saasy's own.
	Budgets string
	// Saasy is the absolute path of the saasy binary, which hook commands
	// and the bridge are run from. A bare "saasy" in a hook command would
	// be whatever the session's PATH finds first.
	Saasy string
	// Bridge is true when the run has a bridge; its tools are then allowed.
	Bridge bool
	// BridgeCalls is the bridge folder the session writes its calls into,
	// inside the run directory, opened for writing when the run has a bridge.
	// The answers folder beside it stays readable only.
	BridgeCalls string
	// Marker is the file the session-start hook leaves when the vendor has
	// loaded these settings; the launcher refuses a run without it.
	Marker string
	// GuardRecord, set for a Codex run, is the file its guard keeps its own
	// record of refusals in (GuardRecordFile), opened to writing.
	GuardRecord string
	// ConfigDir is the vendor CLI's config directory of the run's own: its
	// login state, its transcript, its shell snapshot. On a subscription
	// account (Login) the load proof alone runs on it. The Chief's own is
	// never opened to a builder session.
	ConfigDir string
	// Login, for a Builder on a subscription account, is the account's folder
	// in the config root's logins/claude/, which the session runs on: the
	// boundary opens in it only the names LoginOpening gives, never the folder
	// whole (Confine). Session is the session's ID, the run's, whose own
	// folder of the account's session-env/ is among them.
	Login   string
	Session string
	// VendorRead are the vendor's own files the session must read to run:
	// the CLI binary, the link it is found through, its install folder.
	VendorRead []string
	// VendorHosts are the hosts the vendor CLI itself must reach: its model
	// API and its login.
	VendorHosts []string
	// Skills are the skills handed to the session, by the name the model calls
	// each with. Each is allowed by name; no other is.
	Skills []string
	// StartDir is the empty folder the sandbox runtime is started in, inside
	// the run directory: the runtime runs with the user's rights, outside the
	// boundary it sets up, and is given no folder of the repo's files to
	// start in. What it starts changes into the clone itself (StartIn).
	StartDir string
	// Protected are the repo's protected test files this run may not change:
	// files of the clone, by their paths in it, already without those the
	// ticket's allowance names. Each is closed to writing for every process of
	// the session, and to the vendor's file tools by a rule the model can
	// read.
	Protected []string
	// A Codex run's: CodexClosedFiles and CodexClosedDirs are the names of its
	// Codex folder (ConfigDir) closed to writes inside the boundary, files and
	// folders, by their absolute paths; BrokerSocket is its broker's socket,
	// which the runtime routes the vendor's hosts to (Confinement.Mitm), and
	// BrokerCA the broker's CA certificate, readable.
	CodexClosedFiles []string
	CodexClosedDirs  []string
	BrokerSocket     string
	BrokerCA         string
	// Apple is the user's temp folder where the Builder's charter turns on
	// Apple's build tools, whose openings the boundary adds, and
	// FoundationHome then the run's own <run>/foundation-home
	// (FoundationHomeFolder), opened to writing and read as the run directory
	// is; both empty for every other run.
	Apple          AppleTools
	FoundationHome string
}

// MaxProtected is how many protected files a session's boundary closes one by
// one. Each is a rule of the sandbox's profile, which is handed over as one
// argument, and a rule the vendor checks on every file call. A run with more
// is not given the rules, and says so: the gate, which reads the diff, is what
// decides, and it has no such bound.
const MaxProtected = 500

// protectedPaths returns the absolute paths of the policy's protected files,
// or an error for one that is not a plain path inside the clone.
func (p Policy) protectedPaths() ([]string, error) {
	if len(p.Protected) > MaxProtected {
		return nil, fmt.Errorf("policy: %d protected files, and a session's boundary closes at most %d one by one", len(p.Protected), MaxProtected)
	}
	clone := filepath.Clean(p.Clone)
	out := make([]string, 0, len(p.Protected))
	for _, rel := range p.Protected {
		if err := ProtectedName(rel); err != nil {
			return nil, fmt.Errorf("policy: %w", err)
		}
		out = append(out, filepath.Join(clone, filepath.FromSlash(rel)))
	}
	return out, nil
}

// ProtectedName says whether a file of the repo, named by its path with
// forward slashes, can be closed in a session by its path: a plain path
// inside the clone with no control character in it. A rule is written into
// the sandbox's profile and the boundary check's report, line by line, and a
// name with a line break or another control character in it would be
// another rule, or another line. Whoever hands a launch its protected files
// leaves such a name out and says so; the gate guards it all the same.
func ProtectedName(rel string) error {
	clean := filepath.Clean(filepath.FromSlash(rel))
	if rel == "" || filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.ToSlash(clean) != rel {
		return fmt.Errorf("protected file %q is not a plain path inside the clone", rel)
	}
	for _, r := range rel {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return fmt.Errorf("protected file %q has a control character, or bytes that are not text, in its name, which no rule can carry", rel)
		}
	}
	return nil
}

// ruleSafe is the text a path may consist of to be written into a vendor
// permission rule as it is. The rule syntax gives brackets, stars, and more
// a meaning, and has no way to take it from them.
var ruleSafe = regexp.MustCompile(`^[A-Za-z0-9._/@+=,-]+$`)

// sandboxLiteral writes a path for the sandbox runtime's write rules so that
// it names the file whatever its name holds. The runtime reads `*`, `?`, `[`,
// and `]` as a pattern and has no escape for them (a folder named `[slug]`
// would be read as one letter out of four), so each becomes `?`, which stands
// for any one character but a slash: the rule then covers the file, and at
// most a few names of the same length beside it.
func sandboxLiteral(path string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '*', '?', '[', ']':
			return '?'
		}
		return r
	}, path)
}

// skillCallRe is the shape of a skill's call name: plugin, colon, skill.
var skillCallRe = regexp.MustCompile(`^[a-z][a-z0-9-]*:[a-z][a-z0-9-]*$`)

// LoadedHook is the hook subcommand that leaves the marker.
const LoadedHook = "hook loaded"

// LoadedCommand is the session-start hook's command that leaves the marker:
// the saasy binary and the marker, each quoted for the shell the vendor runs
// a hook's command in.
func LoadedCommand(saasy, marker string) string {
	return shellQuote(saasy) + " " + LoadedHook + " " + shellQuote(marker)
}

// The guard's flags under Codex: the run's ticket, its preset's file
// (GuardPresetFile), and the file it keeps its own record of its refusals in
// (GuardRecordFile) are on its command line, since Codex clears a hook's
// environment before it runs it.
const (
	GuardCodexFlag  = "--codex"
	GuardTicketFlag = "--ticket"
	GuardPresetFlag = "--preset"
	GuardRecordFlag = "--record"
)

// GuardRecordFile is the file in a Codex run's directory the guard appends
// each refusal to, one JSON line, which the launcher reads into the run's
// denials: the boundary opens it to writing, so it shows the guard at work,
// and is no proof against a session that removes its own refusals.
const GuardRecordFile = "guard-refusals.jsonl"

// GuardRefusal is one line of the guard's record: the tool, the command or
// the patch's paths, and the reason, at most GuardRefusalMax bytes.
type GuardRefusal struct {
	Tool    string   `json:"tool"`
	Command string   `json:"command,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Reason  string   `json:"reason"`
}

// GuardRefusalMax bounds one line of the guard's record, its command and
// reason clipped to fit, so that a line is one write the file takes whole.
const GuardRefusalMax = 4 << 10

// CodexGuardCommand is the guard's command in a Codex run's hooks.json: the
// saasy binary, the guard in its Codex form, the ticket, the preset's file,
// and the guard's record, each quoted as LoadedCommand quotes.
func CodexGuardCommand(saasy, ticket, preset, record string) string {
	return shellQuote(saasy) + " " + GuardHook + " " + GuardCodexFlag + " " + GuardTicketFlag + " " + shellQuote(ticket) + " " + GuardPresetFlag + " " + shellQuote(preset) + " " + GuardRecordFlag + " " + shellQuote(record)
}

// SizeBudgetCommand is the size-budget hook's command, with the run's
// budgets where it has its own.
func SizeBudgetCommand(saasy, budgets string) string {
	cmd := shellQuote(saasy) + " " + SizeBudgetHook
	if budgets != "" {
		cmd += " " + SizeBudgetFlag + " " + shellQuote(budgets)
	}
	return cmd
}

// secretPaths are the home-relative locations where credentials commonly live.
// dir entries deny the whole tree.
var secretPaths = []struct {
	path string
	dir  bool
}{
	{".ssh", true}, {".gnupg", true}, {".config", true}, {".aws", true},
	{".docker", true}, {".infisical", true}, {".codex", true}, {"Library", true},
	// The Chief's own vendor login and every transcript of the Chief's
	// sessions. A builder session has a config directory of its own, and on a
	// subscription account runs on its account's folder, opened by name.
	{".claude", true}, {".claude.json", false},
	{".git-credentials", false}, {".netrc", false}, {".npmrc", false},
}

type claudeSettings struct {
	Permissions       claudePermissions        `json:"permissions"`
	Sandbox           claudeSandbox            `json:"sandbox"`
	Hooks             map[string][]hookMatcher `json:"hooks"`
	AutoMemoryEnabled bool                     `json:"autoMemoryEnabled"`
	// CrossSessionInbound is what the session does with messages from
	// other Claude Code sessions on the machine: accept, hold, or refuse.
	CrossSessionInbound string `json:"crossSessionInbound"`
	// Attribution turns off the trailer and the PR line the vendor asks the
	// model to add. The ticket trailer is the only one a builder commit
	// carries, and the builder opens no PR.
	Attribution claudeAttribution `json:"attribution"`
	// Both true, both proven to load as booleans against the real CLI.
	DisableSkillShellExecution bool `json:"disableSkillShellExecution"`
	DisableBundledSkills       bool `json:"disableBundledSkills"`
	// DisableClaudeAiConnectors keeps claude.ai's connectors out of the
	// session, whatever the account's kind: a plan's own login can fetch the
	// account's connectors.
	DisableClaudeAiConnectors bool `json:"disableClaudeAiConnectors"`
	// DisableRemoteControl turns Remote Control off wherever it can start, and
	// RemoteControlAtStartup, false, keeps a session from connecting to it as
	// it starts, whatever the account's kind: a plan's own login can open it.
	// The session's environment makes it unavailable already
	// (CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC); the settings say it too.
	DisableRemoteControl   bool `json:"disableRemoteControl"`
	RemoteControlAtStartup bool `json:"remoteControlAtStartup"`
	// SwitchModelsOnFlag, false, keeps a session on the model it was started
	// on when the vendor's safeguards flag a request: the turn ends with a
	// refusal rather than the session moving to another model. Any other
	// model the vendor puts in its place is still flagged by the runner's
	// check of the model the session reports. A boolean, as the vendor
	// documents it.
	SwitchModelsOnFlag bool `json:"switchModelsOnFlag"`
}

// claudeAttribution holds the vendor's two attribution texts. Each is a
// string, and the empty string is how it is switched off. Any other type is a
// value the vendor's schema rejects, and in a headless run a settings file
// with a rejected value is skipped whole and without an error: a run with
// `false` here loses its allow rules, its hooks, and its sandbox.
type claudeAttribution struct {
	Commit string `json:"commit"`
	PR     string `json:"pr"`
}

type claudePermissions struct {
	DefaultMode string   `json:"defaultMode"`
	Allow       []string `json:"allow"`
	Deny        []string `json:"deny"`
}

// claudeSandbox is the vendor's own per-command sandbox, which a builder
// session does not use.
type claudeSandbox struct {
	Enabled bool `json:"enabled"`
}

type hookFile struct {
	Hooks map[string][]hookMatcher `json:"hooks"`
}

type hookMatcher struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookCommand `json:"hooks"`
}

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

// rulePath writes an absolute path in permission-rule syntax, where a single
// leading slash would mean "relative to the settings file".
func rulePath(abs string) string { return "/" + filepath.ToSlash(abs) }

// ClaudeSettings renders the per-run settings file for a Claude Code
// builder session. The posture, each line of it deliberate:
//
//   - dontAsk: a command runs only if the preset allows it, and nothing
//     prompts.
//   - The vendor's own sandbox is off. What the session may read, write,
//     and reach is held by the outer sandbox around the whole CLI, which
//     Confine describes; these settings are the rules inside it.
//   - File tools are held by rules as well as by the outer sandbox: edits
//     only inside the clone, reads only inside the clone and the read-only
//     directories, and the secret locations denied outright. The vendor
//     itself refuses file-tool writes under .git and .claude in this mode.
//   - No web tools, no tools that act outside the session, no messages
//     from other sessions, no auto memory, no claude.ai connectors, no
//     Remote Control: a builder has no network, and what it knows lives in
//     files.
//   - No vendor attribution on commits: the ticket trailer is the only one.
//   - No switch to another model on a flagged request: the turn ends with a
//     refusal instead.
func ClaudeSettings(p Policy) ([]byte, error) {
	for name, dir := range map[string]string{"home": p.Home, "config root": p.Root, "clone": p.Clone, "run directory": p.RunDir, "run temp directory": p.Tmp, "saasy binary": p.Saasy, "settings marker": p.Marker} {
		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("policy: %s %q must be an absolute path", name, dir)
		}
	}
	for _, dir := range p.ReadOnly {
		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("policy: read-only directory %q must be an absolute path", dir)
		}
	}
	for _, rule := range p.Preset.Allow {
		if err := checkAllowRule(rule); err != nil {
			return nil, fmt.Errorf("preset %s: %w", p.Preset.Name, err)
		}
	}
	home, clone := filepath.Clean(p.Home), filepath.Clean(p.Clone)

	var s claudeSettings
	s.Permissions.DefaultMode = "dontAsk"
	s.Permissions.Allow = append([]string{}, p.Preset.Allow...)
	s.Permissions.Allow = append(s.Permissions.Allow, "Edit("+rulePath(clone)+"/**)")
	readable := dedupe(append(append([]string{}, p.Preset.ReadPaths...), p.ReadOnly...))
	for _, dir := range readable {
		s.Permissions.Allow = append(s.Permissions.Allow, "Read("+rulePath(dir)+"/**)")
	}
	if p.Bridge {
		s.Permissions.Allow = append(s.Permissions.Allow, "mcp__"+BridgeServer)
	}
	for _, call := range p.Skills {
		if !skillCallRe.MatchString(call) {
			return nil, fmt.Errorf("policy: skill %q is not a plugin:skill name", call)
		}
		s.Permissions.Allow = append(s.Permissions.Allow, "Skill("+call+")")
	}

	s.Permissions.Deny = []string{}
	for _, sp := range secretPaths {
		rule := "Read(" + rulePath(filepath.Join(home, sp.path))
		if sp.dir {
			rule += "/**"
		}
		s.Permissions.Deny = append(s.Permissions.Deny, rule+")")
	}
	// The .git deny names only what a commit never writes; Confine denies the
	// same paths to every process in the session. The agent folders, every
	// harness's, are no Builder's to edit.
	s.Permissions.Deny = append(s.Permissions.Deny,
		"Read(//**/.env)", "Read(//**/.env.*)",
		"Edit("+rulePath(clone)+"/.git/hooks/**)", "Edit("+rulePath(clone)+"/.git/config)",
	)
	// And the git folder's names that send git elsewhere.
	for _, name := range vcs.RedirectFiles {
		s.Permissions.Deny = append(s.Permissions.Deny, "Edit("+rulePath(clone)+"/.git/"+name+")")
	}
	for _, name := range vcs.RedirectDirs {
		s.Permissions.Deny = append(s.Permissions.Deny, "Edit("+rulePath(clone)+"/.git/"+name+"/**)")
	}
	for _, dir := range AgentFolders {
		s.Permissions.Deny = append(s.Permissions.Deny, "Edit("+rulePath(clone)+"/"+dir+"/**)")
	}
	// The protected tests, so that the model is told no in words it can read.
	// A name the rule syntax cannot carry gets no rule here: the boundary
	// closes it all the same, for the file tools too.
	protected, err := p.protectedPaths()
	if err != nil {
		return nil, err
	}
	for _, file := range protected {
		if ruleSafe.MatchString(file) {
			s.Permissions.Deny = append(s.Permissions.Deny, "Edit("+rulePath(file)+")")
		}
	}
	s.Permissions.Deny = append(s.Permissions.Deny, DeniedTools...)

	// Off, and said so: the session runs inside the outer sandbox the launcher
	// puts around the whole CLI (Confine), and on macOS a sandbox cannot start
	// another inside itself.
	s.Sandbox.Enabled = false

	hooks, err := parseHooks(p.Hooks, p.Saasy, p.Budgets)
	if err != nil {
		return nil, err
	}
	// The policy's own hook, not the template's (parseHooks has refused a
	// fragment that sets one): a headless run skips a settings file it
	// rejects, whole and silently, and then runs none of its hooks. The marker
	// is how the launcher knows this file was read.
	hooks["SessionStart"] = []hookMatcher{{Hooks: []hookCommand{{
		Type: "command", Command: LoadedCommand(p.Saasy, p.Marker), Timeout: 10,
	}}}}
	s.Hooks = hooks
	// A skill never runs a shell block when it loads, and the vendor's own
	// bundled skills are not a builder's: its skills are the run's.
	s.DisableSkillShellExecution = true
	s.DisableBundledSkills = true
	s.DisableClaudeAiConnectors = true
	s.DisableRemoteControl, s.RemoteControlAtStartup = true, false
	s.AutoMemoryEnabled = false
	s.CrossSessionInbound = "refuse"
	s.SwitchModelsOnFlag = false
	return marshal(s)
}

// allowRuleRe is the only shape a preset allow rule may have: Bash, a
// literal command word, and either nothing, ":*", or a space and a pattern.
var allowRuleRe = regexp.MustCompile(`^Bash\([A-Za-z0-9_./-]+(:\*| [^()]+)?\)$`)

// checkAllowRule holds a preset to command rules that name their command.
// The preset is the allowlist: a rule that matches any command makes it
// none, and a rule for another tool would reach past it (a WebFetch rule
// opens the sandbox network, a file rule opens paths).
func checkAllowRule(rule string) error {
	if !allowRuleRe.MatchString(rule) {
		return fmt.Errorf("allow rule %q must be a Bash rule that names its command, such as Bash(go:*) or Bash(git status:*); file access comes from the clone and the preset's read_paths and write_paths, network access from hosts", rule)
	}
	return nil
}

// Tools are the built-in tools a builder session is offered. Everything
// else the vendor ships is left out at launch, because some tools need no
// permission at all and reach outside the run: scheduled cloud routines
// that act on the operator's account, messages to other sessions on the
// machine.
var Tools = []string{"Bash", "Read", "Edit", "Write", "Glob", "Grep"}

// DeniedTools are removed from the session by bare deny rules, the second
// layer under the Tools list: the web tools, and the permission-free tools
// that act outside the session.
var DeniedTools = []string{
	"WebFetch", "WebSearch",
	"RemoteTrigger", "SendMessage", "ListAgents", "CronCreate", "CronDelete", "CronList",
	"ScheduleWakeup", "PushNotification", "SendUserFile", "Monitor", "Agent",
	"Artifact", "Workflow", "EnterWorktree", "ExitWorktree",
}

// CheckForLaunch holds a preset and a rendered hooks fragment to everything a
// launch does with them, for the check a project's own files get before
// anything uses them: the preset expands against absolute paths, its variables
// pass CheckEnv, none of its paths lies in the clone, the settings a session
// would start with render from both, which holds every allow rule and the
// hooks to the same code the launcher runs, and the boundary is built from
// them (Confine), which holds the preset's paths to where a run may read and
// write. A file that passes here cannot refuse a run at its launch, after the
// ticket is claimed. home and root are this machine's, so that a path written
// out in full is judged against them as the launch would; the run's own paths
// are stand-ins, since what is judged is the files' own content.
func CheckForLaunch(preset Preset, hooks []byte, home, root string) error {
	home, root = filepath.Clean(home), filepath.Clean(root)
	if !filepath.IsAbs(home) || !filepath.IsAbs(root) {
		return fmt.Errorf("policy: the check needs the home directory and the config root as absolute paths, got %q and %q", home, root)
	}
	run := filepath.Join(root, "runs", "check")
	vars := Vars{Home: home, Run: run, Clone: filepath.Join(root, "projects", "check", "builders", "api", "check"), Cache: filepath.Join(root, "projects", "check", "cache")}
	expanded, err := preset.Expand(vars)
	if err != nil {
		return err
	}
	if err := CheckEnv("preset "+preset.Name, expanded.Env); err != nil {
		return err
	}
	if err := CheckEnv("preset "+preset.Name+", prefetch_env", expanded.PrefetchEnv); err != nil {
		return err
	}
	if err := expanded.OutsideClone(vars.Clone); err != nil {
		return err
	}
	// The stand-ins for what the launcher fills in from the machine, shaped
	// as it shapes them: the run's temp directories under the machine's temp
	// root, which the boundary closes, the vendor's files under the root.
	pol := Policy{
		Home: home, Root: root, Clone: vars.Clone, RunDir: run, Tmp: "/tmp/sv-check", RuntimeTmp: "/tmp/sr-check",
		Preset: expanded, Hooks: hooks, Budgets: filepath.Join(run, "budgets.toml"),
		Saasy: filepath.Join(root, "tools", "saasy"), Marker: filepath.Join(run, "settings-loaded"),
		ConfigDir:   filepath.Join(run, "claude-config"),
		VendorRead:  []string{filepath.Join(root, "tools", "claude", "check", "claude")},
		VendorHosts: []string{"api.anthropic.com"},
	}
	if _, err := ClaudeSettings(pol); err != nil {
		return err
	}
	_, err = Confine(pol)
	return err
}

// CheckHooks is CheckForLaunch for a hooks fragment alone, with a preset
// that allows nothing.
func CheckHooks(raw []byte) error {
	return CheckForLaunch(Preset{Name: "none"}, raw, "/home/chief", "/home/chief/.saasy")
}

// SizeBudgetFlag is the flag the size-budget hook takes the run's budgets
// file by (hook.RegisterCommands); parseHooks adds it to the hook's command.
const SizeBudgetFlag = "--budgets"

// The two saasy commands a hooks fragment may run, exactly. GuardHook is the
// guard, the first wall against git mutations; a hook that names anything else
// of saasy's, a flag included, would start and do nothing, and a hook that
// does nothing blocks nothing.
const (
	GuardHook      = "hook guard"
	SizeBudgetHook = "hook size-budget"
)

// guardTimeout is the fewest seconds the guard may be given: the built-in
// fragment's own. A timed-out hook does not block, so a short timeout would be
// a guard that is there and never holds. maxHookTimeout is the most any hook
// may be given: an hour, where the vendor's default is ten minutes.
const (
	guardTimeout   = 10
	maxHookTimeout = 3600
)

// hookEvents are the events the vendor documents, as this saasy knows them: a
// fragment that names another is refused here, where the vendor would refuse
// the settings file at the launch, after the claim.
var hookEvents = []string{
	"PreToolUse", "PostToolUse", "PermissionRequest", "Notification", "UserPromptSubmit", "Stop",
	"SubagentStart", "SubagentStop", "PreCompact", "PostCompact", "SessionStart", "SessionEnd", "PreModelSwitch",
}

// matcherRe is the shape of a hook matcher this code accepts: tool names
// joined by |, or empty for every tool. The vendor reads a matcher as a
// regular expression, so a space or any other character in one would match
// something else than it reads as.
var matcherRe = regexp.MustCompile(`^(\*|[A-Za-z_][A-Za-z0-9_]*(\|[A-Za-z_][A-Za-z0-9_]*)*)?$`)

// parseHooks reads the hooks fragment and pins every "saasy ..." command to
// the given binary; with budgets, the size-budget hook is given that file.
// Unknown fields are an error, so a hook type this code does not carry over
// is reported instead of dropped. A fragment passes only when a session
// started with it would run the guard: the command exactly, on a matcher
// that names Bash plainly, with no timeout under the built-in's.
func parseHooks(raw []byte, saasy, budgets string) (map[string][]hookMatcher, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("policy: no hooks fragment; the guard hook is part of every builder run")
	}
	var f hookFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("policy: hooks fragment: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("policy: hooks fragment: more follows the JSON object")
	}
	if _, taken := f.Hooks["SessionStart"]; taken {
		return nil, fmt.Errorf("policy: hooks fragment sets a SessionStart hook; that event is the runner's own, for the proof that the settings were loaded")
	}
	guarded := false
	for event, matchers := range f.Hooks {
		if !slices.Contains(hookEvents, event) {
			return nil, fmt.Errorf("policy: hooks fragment: %q is not a hook event this saasy knows (%s)", event, strings.Join(hookEvents, ", "))
		}
		if len(matchers) == 0 {
			return nil, fmt.Errorf("policy: hooks fragment: %s has no matcher", event)
		}
		for i := range matchers {
			if !matcherRe.MatchString(matchers[i].Matcher) {
				return nil, fmt.Errorf("policy: hooks fragment: %s matcher %q is not tool names joined by |", event, matchers[i].Matcher)
			}
			if len(matchers[i].Hooks) == 0 {
				return nil, fmt.Errorf("policy: hooks fragment: a %s matcher has no hooks", event)
			}
			for j := range matchers[i].Hooks {
				h := &matchers[i].Hooks[j]
				if h.Type != "command" {
					return nil, fmt.Errorf("policy: hooks fragment: %s hook of type %q; only command hooks are generated", event, h.Type)
				}
				if h.Timeout < 0 || h.Timeout > maxHookTimeout {
					return nil, fmt.Errorf("policy: hooks fragment: %s hook with a timeout of %d seconds; 0 is the vendor's default, and %d the most this saasy writes", event, h.Timeout, maxHookTimeout)
				}
				rest, ok := strings.CutPrefix(h.Command, "saasy ")
				if !ok {
					continue
				}
				switch rest {
				case GuardHook:
					if event == "PreToolUse" && matches(matchers[i].Matcher, "Bash") {
						if h.Timeout != 0 && h.Timeout < guardTimeout {
							return nil, fmt.Errorf("policy: hooks fragment: the guard's timeout is %d seconds, and a hook that times out blocks nothing; the built-in gives it %d", h.Timeout, guardTimeout)
						}
						guarded = true
					}
				case SizeBudgetHook:
					// The hook runs through a shell (shell form); the path is
					// quoted as the binary's is, so a space in it is still one
					// word.
					if budgets != "" {
						rest += " " + SizeBudgetFlag + " " + shellQuote(budgets)
					}
				default:
					// The command is the fragment's text, a charter's draft's
					// among them, so it is quoted.
					return nil, fmt.Errorf("policy: hooks fragment: %s hook runs the saasy command %q, which is no hook of saasy's; the hooks are `saasy %s` and `saasy %s`, exactly", event, h.Command, GuardHook, SizeBudgetHook)
				}
				// The vendor runs a hook command through a shell, and a hook
				// that fails to start does not block. Quoted, a path with a
				// space is still one word.
				h.Command = shellQuote(saasy) + " " + rest
			}
		}
	}
	if !guarded {
		return nil, fmt.Errorf("policy: hooks fragment has no PreToolUse `saasy %s` whose matcher covers Bash; it is the first wall against git mutations", GuardHook)
	}
	return f.Hooks, nil
}

// matches reports whether a hook matcher of the form "A|B|C" names tool.
// An empty matcher matches every tool. The matcher has passed matcherRe.
func matches(matcher, tool string) bool {
	if matcher == "" || matcher == "*" {
		return true
	}
	return slices.Contains(strings.Split(matcher, "|"), tool)
}

// shellQuote quotes s as one POSIX shell word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

type mcpFile struct {
	Servers map[string]mcpServer `json:"mcpServers"`
}

type mcpServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// Bridge is what the MCP config needs to start the bridge's proxy for one run.
type Bridge struct {
	// Saasy is the absolute path of the saasy binary.
	Saasy string
	// Dir is the run's bridge folder, which holds calls/ and answers/.
	Dir string
	// Token is the per-run token.
	Token string
}

// MCPConfig renders the per-run MCP config, loaded exclusively: the bridge
// when the run has one, and nothing else either way. The proxy is handed the
// bridge folder and the token, and nothing of the config root: inside the
// boundary it could read neither the config nor the records.
func MCPConfig(b *Bridge) ([]byte, error) {
	f := mcpFile{Servers: map[string]mcpServer{}}
	if b != nil {
		if !filepath.IsAbs(b.Saasy) || !filepath.IsAbs(b.Dir) || b.Token == "" {
			return nil, fmt.Errorf("policy: the bridge needs the absolute saasy path, the absolute bridge folder, and a run token")
		}
		f.Servers[BridgeServer] = mcpServer{
			Command: b.Saasy,
			Args:    []string{"mcp-bridge"},
			Env:     map[string]string{BridgeDirEnv: b.Dir, BridgeTokenEnv: b.Token},
		}
	}
	return marshal(f)
}

func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// dedupe keeps the first occurrence of each entry and never returns nil, so
// an empty list is written as [] and not null.
func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

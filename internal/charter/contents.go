package charter

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The files of a charter this saasy reads.
const (
	// File is the one file every charter has.
	File = "charter.toml"
	// Readme may sit beside it. saasy never reads it.
	Readme = "README.md"
)

// SchemaVersion is the charter.toml format this binary reads.
const SchemaVersion = 1

// maxFile bounds one file read from a charter.
const maxFile = 1 << 20

// Contents is the whole of charter.toml.
type Contents struct {
	SchemaVersion int `toml:"schema_version"`
	// TicketPrefix is the project's ticket ID prefix.
	TicketPrefix string `toml:"ticket_prefix"`
	// ThreatLevel is the highest risk level the project's riskiest code
	// reaches, 1 to 5, required: the bar the Architect's entry's tier is held
	// to at its start.
	ThreatLevel int `toml:"threat_level"`
	// Tags are the project's own tag words, by group.
	Tags config.ProjectTags `toml:"tags,omitempty"`
	// Builders are the project's Builders by name.
	Builders config.Builders `toml:"builders,omitempty"`
	// Architect is the Architect's table: its model and effort required,
	// which name its roster entry.
	Architect Architect `toml:"architect,omitempty"`
	// ShadowsPerWindow is how many tickets a shadowing entry is shadowed on in
	// its window, since its roster since, and ShadowUsageMax the share of each
	// of an account's usage windows, in percent, past which no shadow starts
	// on it: DefaultShadows and DefaultShadowUsage left out.
	ShadowsPerWindow int `toml:"shadows_per_window,omitempty"`
	ShadowUsageMax   int `toml:"shadow_usage_max,omitempty"`
	// PrivateWords are the words the leak scan refuses in the project's public
	// text, whole and in any letter case (package scan): the Chief's list,
	// which stays in the charter so that it never goes public itself.
	PrivateWords []string `toml:"private_words,omitempty"`
	// OldIDForms turns on the leak scan's old numbered forms, a decision
	// number, a spec or statement number with its parts, and a test name
	// opening with either, which it does not look for where left out.
	OldIDForms bool `toml:"old_id_forms,omitempty"`
	// Mirror is the public repository the project's code is published to,
	// and the Builder whose repository's base branch is published there; a
	// charter without it publishes nothing.
	Mirror Mirror `toml:"mirror,omitempty"`
	// Reviewer names saasy's reviewer App's bot, and whether the daemon may
	// post the Architect's requests with no person's look; a charter without
	// it names none.
	Reviewer Reviewer `toml:"reviewer,omitempty"`
}

// Reviewer is charter.toml's [reviewer]: Login and UserID, the reviewer
// App's bot as GitHub gives it, <slug>[bot], and its user's numeric ID, which
// the daemon's log names at its start; and UnseenRequests, the opt-in by
// which the daemon posts the Architect's request for changes as that App with
// no person's look, on a private repository, in rounds 1 and 2. It is no
// Builder's reviewers entry: an App's bot is never one, and the App's review
// of the request the ticket's review_post names sends a Builder back
// whatever its reviewers name (Is).
type Reviewer struct {
	Login          string `toml:"login,omitempty"`
	UserID         int64  `toml:"user_id,omitempty"`
	UnseenRequests bool   `toml:"unseen_requests,omitempty"`
}

// check holds [reviewer] to a bot's login and a user ID above zero, given
// together or not at all, and unseen_requests to naming them. A user_id
// written as 0, which only the file tells from one left out, Parse refuses.
func (r Reviewer) check() error {
	switch {
	case r.Login != "" && !codehost.ValidBotLogin(r.Login):
		return fmt.Errorf("[reviewer] login %q is not an App's bot's login: it is <slug>[bot], as the daemon's log names saasy's reviewer App at its start", printable(r.Login))
	case r.UserID < 0:
		return userIDRefused(r.UserID)
	case (r.Login == "") != (r.UserID == 0):
		return fmt.Errorf("[reviewer] names login, the reviewer App's bot, and user_id, its user's numeric ID, together: give both, or leave both out")
	case r.UnseenRequests && r.Login == "":
		return fmt.Errorf("[reviewer] unseen_requests = true lets the daemon post as saasy's reviewer App, and needs the App named: give login and user_id, as the daemon's log names them at its start")
	}
	return nil
}

// userIDRefused is the refusal of a [reviewer] user_id of id, 0 or below.
func userIDRefused(id int64) error {
	return fmt.Errorf("[reviewer] user_id is %d; it is the bot's numeric user ID, a whole number above 0, as the daemon's log names it at its start", id)
}

// Warning is the line every command that shows the charter's state says
// where unseen_requests is set, naming the project, the key, and what it
// allows; "" where it is not.
func (r Reviewer) Warning(project string) string {
	if !r.UnseenRequests {
		return ""
	}
	return fmt.Sprintf("project %s: the charter's [reviewer] sets unseen_requests = true, an opt-in: the daemon posts the Architect's request for changes as saasy's reviewer App %s with no person's look at it, on a private repository, in rounds 1 and 2", project, r.Login)
}

// Is reports whether an account of login and user ID id is the bot r names:
// its login in any letter case, as GitHub matches one, and its user ID
// exactly; false for a [reviewer] that names none.
func (r Reviewer) Is(login string, id int64) bool {
	return r.Login != "" && r.UserID > 0 && strings.EqualFold(login, r.Login) && id == r.UserID
}

// Mirror is charter.toml's [mirror]: Remote, the public repository, on
// github.com alone, since the publishing App is a GitHub App, and never a
// Builder's own; and Builder, the Builder whose repository's base branch
// `saasy publish` publishes there.
type Mirror struct {
	Remote  string `toml:"remote,omitempty"`
	Builder string `toml:"builder,omitempty"`
}

// check holds [mirror] to a public repository on github.com that is no
// Builder's, and a Builder the charter names; a charter with neither key has
// no mirror.
func (m Mirror) check(builders config.Builders) error {
	if m == (Mirror{}) {
		return nil
	}
	if m.Remote == "" || m.Builder == "" {
		return fmt.Errorf("[mirror] names remote, the public repository, and builder, the Builder whose repository is published there: give both, or leave the table out")
	}
	repo, err := codehost.ParseRemote(m.Remote)
	if err != nil {
		return fmt.Errorf("[mirror] remote: %w", err)
	}
	if repo.Host != codehost.GitHubHost {
		return fmt.Errorf("[mirror] remote %q is on %s: the publishing App is a GitHub App, so the public repository is on %s", m.Remote, repo.Host, codehost.GitHubHost)
	}
	if _, ok := builders[m.Builder]; !ok {
		return fmt.Errorf("[mirror] builder %q is not a Builder of this charter (%s)", m.Builder, builders.Described())
	}
	for _, name := range builders.Names() {
		if vcs.RepoKey(builders[name].Remote) == vcs.RepoKey(m.Remote) {
			return fmt.Errorf("[mirror] remote %q is builder %q's own repository: the public repository is one of its own, which only the publishing App writes", m.Remote, name)
		}
	}
	return nil
}

// Publishes reports whether the charter's [mirror] publishes the repository
// of Builder name: the repository of the Builder [mirror] names, told by its
// remote (vcs.RepoKey), so that every Builder on that repository is held the
// same. A charter with no [mirror], or a name it does not register,
// publishes none.
func (ch *Charter) Publishes(name string) bool {
	b, ok := ch.Builders[name]
	m, named := ch.Builders[ch.Mirror.Builder]
	return ok && named && vcs.RepoKey(b.Remote) == vcs.RepoKey(m.Remote)
}

// The shadows' limits where the charter sets none.
const (
	DefaultShadows     = 10
	DefaultShadowUsage = 50
)

// Shadows are the charter's shadows_per_window and shadow_usage_max, each its
// default where left out.
func (c *Contents) Shadows() (perWindow, usageMax int) {
	perWindow, usageMax = c.ShadowsPerWindow, c.ShadowUsageMax
	if perWindow == 0 {
		perWindow = DefaultShadows
	}
	if usageMax == 0 {
		usageMax = DefaultShadowUsage
	}
	return perWindow, usageMax
}

// The threat levels a project may be at.
const (
	MinThreatLevel = 1
	MaxThreatLevel = 5
)

// Architect is charter.toml's [architect]: which of saasy's built-in default
// groups the charter does not carry, and the commands it denies beside them
// (policy.ArchitectDefaults); the harness the session runs, its model, its
// effort, and the mode it starts in, which `saasy architect` passes at the
// launch; and the version of saasy's built-in instructions the charter's own
// follow. The keys name no harness's rule, tool, or flag: each harness renders
// the groups and the commands in its own form, and takes the rest by its own
// flags. A key left out is held here as left out, so a later saasy's default
// reaches a charter that set none (SessionHarness, SessionMode).
type Architect struct {
	// DropDefaults are the names of the groups dropped; a name saasy does not
	// know is refused, naming the groups there are.
	DropDefaults []string `toml:"drop_defaults,omitempty"`
	// DenyCommands are commands by their words (mvn, git lfs), every
	// word a plain command name.
	DenyCommands []string `toml:"deny_commands,omitempty"`
	// Harness is the program the session runs in, by a Builder's names;
	// claudecode when left out. One saasy has built no floor for is refused.
	Harness string `toml:"harness,omitempty"`
	// Model and Effort are the session's, required and held to a Builder's
	// rules for the harness: with the kind design, saasy's, they name the
	// Architect's roster entry.
	Model  string `toml:"model,omitempty"`
	Effort string `toml:"effort,omitempty"`
	// Mode is the permission mode the session starts in, one of the
	// harness's; auto when left out, bypassPermissions refused.
	Mode string `toml:"mode,omitempty"`
	// InstructionsVersion is the version of saasy's built-in instructions
	// the charter's own architect/AGENTS.md was made from or last brought up
	// to, a whole number, 0 where it is left out; ignored where the charter
	// has no such file. Where the built-in's version is above it, the
	// workspace's instructions carry a notice (instructions.go).
	InstructionsVersion int `toml:"instructions_version,omitzero"`
}

// SessionHarness is the harness the Architect's session runs in: the
// charter's, or claudecode.
func (a Architect) SessionHarness() string {
	if a.Harness == "" {
		return config.VendorClaudeCode
	}
	return a.Harness
}

// SessionMode is the mode the Architect's session starts in: the charter's,
// or auto.
func (a Architect) SessionMode() string {
	if a.Mode == "" {
		return policy.DefaultArchitectMode
	}
	return a.Mode
}

// Key is the roster entry the table names: the architect's role, saasy's
// kind design, the session's harness, model, and effort.
func (a Architect) Key() config.Key {
	return config.Key{Role: config.RoleArchitect, Kind: config.KindDesign, Harness: a.SessionHarness(), Model: a.Model, Effort: a.Effort}
}

// check holds the session's keys to what a launch can start: a harness saasy
// has built the floor for, and a model, an effort, and a mode that harness
// takes, each refusal with the value written out.
func (a Architect) check() error {
	switch harness := a.SessionHarness(); harness {
	case config.VendorClaudeCode:
	case config.VendorCodex:
		return fmt.Errorf("[architect] harness %q: saasy has not built the Architect's floor for %s yet, so no session can be started in it; leave harness out, or write %q", harness, harness, config.VendorClaudeCode)
	default:
		return fmt.Errorf("[architect] harness %q is not one saasy knows; it is %q or %q", harness, config.VendorClaudeCode, config.VendorCodex)
	}
	if a.Model == "" || a.Effort == "" {
		return fmt.Errorf("[architect] needs model and effort, the exact model ID and its effort, such as model = %q and effort = %q: with the kind design they name the Architect's roster entry", "claude-opus-5-5", "xhigh")
	}
	if err := config.CheckModel(a.SessionHarness(), a.Model); err != nil {
		return fmt.Errorf("[architect] %w", err)
	}
	if err := config.CheckEffort(a.SessionHarness(), a.Model, a.Effort); err != nil {
		return fmt.Errorf("[architect] %w", err)
	}
	if err := policy.CheckArchitectMode(a.SessionMode()); err != nil {
		return fmt.Errorf("[architect] %w", err)
	}
	if a.InstructionsVersion < 0 {
		return fmt.Errorf("[architect] instructions_version is %d; it is a whole number of 0 or more, the version of saasy's built-in instructions the charter's %s was made from or last brought up to", a.InstructionsVersion, ArchitectInstructions)
	}
	return nil
}

// machineKeys are the top-level keys of a machine's config.toml but
// schema_version, which both files carry, and a project's keys there, which
// a charter might be written with at its top. One of them written in a
// charter is refused by name: no key lives in both files.
var machineKeys = map[string]bool{
	"log_level": true, "deny_read": true, "architect_tmux": true, "projects": true, "pin": true, "daemon": true, "hosts": true,
	"credentials_dir": true, "accounts": true, "prices": true,
	"records_remote": true, "studio_remote": true, "charter_remote": true, "architect_grants": true, "architect_reads": true,
}

// Parse reads and checks the text of a charter.toml. A key saasy does not
// know is an error, so a typo is reported instead of silently ignored.
func Parse(raw []byte) (*Contents, error) {
	var c Contents
	md, err := toml.Decode(string(raw), &c)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read: %w", File, err)
	}
	// First, so that a charter written for a newer saasy is called that, and
	// not a file full of unknown keys.
	if c.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("%s is schema_version %d, and this saasy reads version %d: this saasy is older than the charter. Upgrade saasy on this machine", File, c.SchemaVersion, SchemaVersion)
	}
	// A machine's key before the keys' case, so that one is told where it
	// belongs whatever the names under it are: a host's has dots.
	undecoded := md.Undecoded()
	keys := make([]string, 0, len(undecoded))
	for _, k := range undecoded {
		keys = append(keys, k.String())
	}
	sort.Strings(keys)
	for _, k := range keys {
		if top, _, _ := strings.Cut(k, "."); machineKeys[top] {
			return nil, fmt.Errorf("%s sets %s, which is a fact about one machine: it belongs in that machine's config.toml, and a charter is the same on every machine. Remove it from the charter", File, k)
		}
	}
	if err := config.CheckKeyCase(md); err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	if len(undecoded) > 0 {
		// A Builder's harness by its key's old name, vendor, which a charter
		// written before the key's rename holds.
		for _, k := range undecoded {
			if len(k) == 3 && k[0] == "builders" && k[2] == "vendor" {
				return nil, fmt.Errorf("%s: builder %q writes vendor, which this saasy reads as harness, the program its sessions run in: write harness in its place, with the same value (%s or %s). Draft the charter.toml with harness into the workspace's charter-draft/ and run `saasy charter apply`, or edit %s in the charter's folder and run `saasy charter sync`", File, k[1], config.VendorClaudeCode, config.VendorCodex, File)
			}
			// The rounds' old cap, in the table that held it.
			if len(k) == 4 && k[0] == "builders" && (k[2] == "limits" || k[2] == "caps") && k[3] == config.OldRoundsKey {
				return nil, fmt.Errorf("%s: builder %q: %w", File, k[1], config.OldRoundsRefused(k[2]+"."+k[3]))
			}
		}
		return nil, fmt.Errorf("%s has keys saasy does not know: %s (a typo, or a charter written for a newer saasy)", File, strings.Join(keys, ", "))
	}
	if c.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("%s: schema_version is %d; this saasy reads version %d, and the key is required", File, c.SchemaVersion, SchemaVersion)
	}
	if c.Builders == nil {
		c.Builders = config.Builders{}
	}
	for name, b := range c.Builders {
		// A limit written as zero is not a limit left out: only the file can
		// tell the two apart, so it is checked here.
		if key, zero := b.Limits.WrittenAsZero(func(key string) bool {
			return md.IsDefined("builders", name, "limits", key)
		}); zero {
			return nil, fmt.Errorf("%s: builder %q: %s", File, name, config.ZeroLimit(key))
		}
		if key, zero := b.Caps.WrittenAsZero(func(key string) bool {
			return md.IsDefined("builders", name, "caps", key)
		}); zero {
			return nil, fmt.Errorf("%s: builder %q: %s", File, name, config.ZeroCap(key))
		}
		if b.RoundsBeforeApproval == 0 && md.IsDefined("builders", name, "rounds_before_approval") {
			return nil, fmt.Errorf("%s: builder %q: rounds_before_approval is zero; it is a whole number of 1 or more, the rounds of a ticket that start on their own. Remove the line to get the default, %d", File, name, config.DefaultRoundsBeforeApproval)
		}
		// A Builder kept for shadowing runs no task of its own, and each of its
		// shadows runs on its real run's limits, so a limits or a caps table on
		// it, an empty one among them, would bound nothing: only the file tells
		// an empty table from none.
		for _, table := range []string{"limits", "caps"} {
			if b.KeptForShadowing && md.IsDefined("builders", name, table) {
				return nil, fmt.Errorf("%s: builder %q is kept for shadowing (shadow = true), and its table holds [builders.%s.%s]: a shadow runs on its real run's recorded limits and never on its own Builder's limits or caps, and such a Builder runs nothing else, so the table would bound nothing. Remove it", File, name, name, table)
			}
		}
		if b.Kind == "" {
			b.Kind = config.KindCode
			c.Builders[name] = b
		}
	}
	if c.Reviewer.UserID == 0 && md.IsDefined("reviewer", "user_id") {
		return nil, fmt.Errorf("%s: %w", File, userIDRefused(0))
	}
	if err := c.check(); err != nil {
		return nil, err
	}
	return &c, nil
}

// check holds the contents to the rules a charter's keys have.
func (c *Contents) check() error {
	if err := config.CheckTicketPrefix(c.TicketPrefix); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if c.TicketPrefix == scan.ExamplePrefix {
		return fmt.Errorf("%s: ticket_prefix %q is the reserved examples' prefix, which tests and documents use for a ticket ID that is no project's; give the project another", File, c.TicketPrefix)
	}
	if err := scan.CheckWords(c.PrivateWords); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if c.ThreatLevel < MinThreatLevel || c.ThreatLevel > MaxThreatLevel {
		return fmt.Errorf("%s: threat_level is %d, and it is required, %d to %d: the highest risk level the project's riskiest code reaches, 5 for code that contains hostile actors or keeps secrets (the header's table)", File, c.ThreatLevel, MinThreatLevel, MaxThreatLevel)
	}
	if c.ShadowsPerWindow < 0 || c.ShadowUsageMax < 0 || c.ShadowUsageMax > 100 {
		return fmt.Errorf("%s: shadows_per_window is %d and shadow_usage_max %d: the first is a count of tickets, 1 or more (%d left out), and the second a share of each usage window in percent, 1 to 100 (%d left out)", File, c.ShadowsPerWindow, c.ShadowUsageMax, DefaultShadows, DefaultShadowUsage)
	}
	if err := c.checkTags(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.checkOutsideKeys(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.Builders.Validate(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.Builders.CheckAccounts(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := policy.CheckArchitectDefaults(c.Architect.DropDefaults, c.Architect.DenyCommands); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.Architect.check(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.Mirror.check(c.Builders); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.Reviewer.check(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	return nil
}

// checkTags holds the project's own words to the list's rules, and each
// Builder's tags to saasy's words and the project's: an alias is read as its
// word, and two tables on one repository, whose remotes give one key however
// each spells it (vcs.RepoKey), carry the same tags. It comes before the
// Builders' own check, which refuses two Builders on different repositories
// whose checkouts would be one folder.
func (c *Contents) checkTags() error {
	if err := c.Tags.Check(); err != nil {
		return err
	}
	byRepo := map[string]string{}
	tagsOf := map[string][]string{}
	for _, name := range c.Builders.Names() {
		b := c.Builders[name]
		tags, err := c.Tags.Canonical(b.Tags)
		if err != nil {
			return fmt.Errorf("builder %q: %w", name, err)
		}
		repo := vcs.RepoKey(b.Remote)
		slices.Sort(tags)
		if other, ok := byRepo[repo]; ok && !slices.Equal(tagsOf[other], tags) {
			return fmt.Errorf("builders %q and %q are on one repository, %s, and carry different tags (%s and %s): a repository's tags are its rows' default, the same in every table of it", other, name, repo, described(tagsOf[other]), described(tags))
		}
		byRepo[repo], tagsOf[name] = name, tags
	}
	return nil
}

// checkOutsideKeys holds two tables on one repository, as checkTags tells
// one, to the same keys of the repository's outside: contract_paths,
// contract_check, consumers, and outside_test_paths; and to the same
// apple_build_tools, which opens folders to its gate's stages. The gate reads
// them from the table of the Builder whose run it judges, so a repository
// whose tables differed would guard its outside, and run its commands, by
// whichever Builder ran. A list is read as a set, and a path's trailing slash,
// which means nothing more, is left out.
func (c *Contents) checkOutsideKeys() error {
	set := func(items []string, trim string) []string {
		out := make([]string, 0, len(items))
		for _, s := range items {
			out = append(out, strings.TrimSuffix(s, trim))
		}
		slices.Sort(out)
		return out
	}
	keysOf := func(b config.Builder) [][]string {
		var check []string
		if c := strings.TrimSpace(b.ContractCheck); c != "" {
			check = []string{c}
		}
		return [][]string{set(b.ContractPaths, "/"), check, set(b.Consumers, ""), set(b.OutsideTestPaths, "/"), {strconv.FormatBool(b.AppleBuildTools)}}
	}
	names := []string{"contract_paths", "contract_check", "consumers", "outside_test_paths", "apple_build_tools"}
	byRepo := map[string]string{}
	for _, name := range c.Builders.Names() {
		repo := vcs.RepoKey(c.Builders[name].Remote)
		other, ok := byRepo[repo]
		if !ok {
			byRepo[repo] = name
			continue
		}
		was, now := keysOf(c.Builders[other]), keysOf(c.Builders[name])
		for i, key := range names {
			if !slices.Equal(was[i], now[i]) {
				return fmt.Errorf("builders %q and %q are on one repository, %s, and differ in %s (%s and %s): the gate reads a repository's contract, its outside's tests, and whether its stages open Apple's build tools' folders from the table of the Builder whose run it judges, so every table of one repository names the same", other, name, repo, key, described(was[i]), described(now[i]))
			}
		}
	}
	return nil
}

const header = `# The charter of a saasy project (schema_version %d): who its Builders are and
# what they may do. It is the same on every machine, and only the Chief
# writes it. saasy reads it from the commit this repo is on, and from the
# file on disk only where saasy publish learns [mirror] and its Builder there
# first, refusing where the file's private_words, ticket_prefix,
# old_id_forms, or [mirror] differ from the commit's, or the commit's Builder
# is on another host: after an edit, run ` + "`saasy charter sync`" + `, which
# checks it, commits it, and pushes it. A key saasy does not know is refused.
#
# ticket_prefix = "ab"           # required: 2 to 8 lowercase letters or
#                                # digits, the first a letter, and
#                                # never ex, the reserved examples'
# private_words = ["a-host"]     # optional: words the project's public text
#                                # may not hold, whole and in any letter case,
#                                # each on one line and none twice: the gate's
#                                # leak scan and saasy scan refuse them
# old_id_forms = true            # optional, false when left out: the leak
#                                # scan refuses the old numbered IDs too, D-
#                                # or S- and three digits, a spec's with its
#                                # parts, and a test name opening with either
#
# [mirror]                       # optional: where saasy publish publishes
#   remote = "https://github.com/<org>/<public repo>"   # on github.com, and
#                                # never a Builder's own
#   builder = "<name>"           # whose repository's base branch it publishes
#
# [reviewer]                     # optional: saasy's reviewer App, as the
#                                # daemon's log names it at its start
#   login = "<slug>[bot]"        # the App's bot's login, given with user_id
#   user_id = 123456789          # its bot's numeric user ID, above 0
#   unseen_requests = true       # an opt-in, false when left out, which
#                                # needs login and user_id: the daemon posts
#                                # the Architect's request for changes as the
#                                # App with no person's look at it, on a
#                                # private repository, in rounds 1 and 2;
#                                # charter status, sync, and apply, saasy
#                                # architect, and serve status say so
#
# threat_level = 5               # required, 1 to 5: the highest level the
#                                # project's riskiest code reaches:
#                                #   1  content, with no behaviour that matters
#                                #   2  simple behaviour on someone else's platform
#                                #   3  its own behaviour, with mistakes that show
#                                #   4  core state, where mistakes corrupt data or history
#                                #   5  containing hostile actors or keeping secrets
#                                # saasy architect warns when the Architect's
#                                # entry's tier is below it
#
# [tags]                         # optional: the project's own tag words, by
#   area = ["embedded"]          # group (language, area, task), none of them
#                                # saasy's (saasy tags prints its list)
#
# shadows_per_window = 10        # optional: the tickets a shadowing entry is
#                                # shadowed on since its roster since
# shadow_usage_max = 50          # optional: no shadow starts on an account past
#                                # this share, in percent, of a usage window
#
# Every table names an entry of roster.toml, beside this file, by its role,
# kind, harness, model, and effort: one not there, inactive, or at tier 0 is
# refused. saasy roster prints saasy's list beside it, saasy roster add
# turns an entry on.
#
# [builders.<name>]              # unique within the project, and named
#                                # <repository>-<harness>, as
#                                # example-claudecode: the harness as
#                                # harness below writes it, never its model,
#                                # effort, or provider. A second Builder of
#                                # one harness on one repository takes one
#                                # word more. A Builder kept for shadowing
#                                # is named <repository>-<harness>-shadow-<N>,
#                                # as example-claudecode-shadow-1, and
#                                # carries shadow = true: N counts from 1 on
#                                # its repository and harness and is never
#                                # used again there, since its records and
#                                # branches keep its name. A Builder's whole
#                                # name, in every form, is at most 32
#                                # characters, its <repository> part
#                                # shortened where the whole would pass them.
#   remote = "git@github.com:<org>/<repo>.git"
#   harness = "claudecode" | "codex"
#   kind = "code" | "integration" | "contracts"
#   shadow = true                # shadows alone: no task, limits, or caps
#   model = "claude-sonnet-5-5"  # required: the exact model ID, never an alias
#   effort = "medium"            # required: one the model takes
#   tags = ["go", "cli"]         # optional: the repository's tags, at most 10,
#                                # saasy's words or the project's own
#   policy = "go"                # a command preset
#   contract_paths = ["proto"]   # optional, with contract_check; a file
#                                # under them changes only where the
#                                # ticket's contract_allowance names it
#   contract_check = "make contract"   # the breaking-change command, or
#                                # "json-schema", the gate's own check of
#                                # the JSON Schema files under the paths
#   consumers = ["web"]          # the Builders whose repos depend on this one
#   outside_test_paths = ["e2e"] # optional: folders of the tests of the
#                                # repository's outside, changed or deleted
#                                # only with the ticket's test_allowance
#                                # (these four keys are the same in every
#                                # table on one repository)
#   unattended_in_weaker_mode = true   # the daemon may run it where the host
#                                # does not hold the rule against merging
#   apple_build_tools = true     # claudecode on macOS alone, false when left
#                                # out, the same in every table on one
#                                # repository: its sessions and gate stages
#                                # may read and write the folders of five
#                                # patterns, each matching many, in the
#                                # user's temp folder that Apple's build
#                                # tools use: TemporaryDirectory.*,
#                                # swbuild.tmp.*, and the NSIRD_* folders in
#                                # TemporaryItems of xcodebuild, the swift-*
#                                # tools, and SWBBuildService. It weakens two
#                                # promises: a run reaches only its own
#                                # folders, and a gate stage's temp folders
#                                # are its own. Said on every run
#   reviewers = ["octocat"]      # who may send it back with a request for
#                                # changes; any login with write when absent.
#                                # The App [reviewer] names sends it back
#                                # too, by the request the daemon posted,
#                                # whatever this names
#   rounds_before_approval = 2   # the rounds of a ticket that start on their
#                                # own, 2 when left out; a later round waits
#                                # for the Chief's saasy ticket approve, and no
#                                # ticket carries its own
#   account = "plan"             # required: each machine's
#                                # [accounts.<server>.<name>] says which login
#                                # it is, on the harness's server (anthropic
#                                # or openai)
#
# [builders.<name>.limits]       # optional; a key left out takes its default
#   max_turns, max_budget_usd, timeout, max_diff_lines,
#   tasks_per_run, notes_per_run, calls_per_run, check_timeout, run_timeout,
#   runs_per_round
#
# [builders.<name>.caps]         # optional; the same keys, each the most a
#                                # ticket's own limits may reach, a run past
#                                # one refused before its claim; a key left
#                                # out is uncapped, and the limits above,
#                                # defaults included, must be within them
#
# [architect]                    # its model and effort required
#   harness = "claudecode"       # the session's harness, claudecode when
#                                # left out; codex has no floor yet
#   model = "claude-opus-5-5"    # the session's model and effort, held to a
#   effort = "xhigh"             # Builder's rules: with the kind design they
#                                # name the Architect's roster entry
#   mode = "auto"                # the mode it starts in, auto when left
#                                # out; bypassPermissions is refused
#   drop_defaults = ["interpreters"]   # saasy's default groups not carried
#   deny_commands = ["mvn", "git lfs"]   # denied beside them, each
#                                # by its words, every word a plain name
#   instructions_version = 1     # the version of saasy's built-in
#                                # instructions architect/AGENTS.md was made
#                                # from or last brought up to; 0 when left
#                                # out, and ignored without that file
# ` + "`saasy architect`" + ` starts the session in the project's workspace with
# these, and with the folders it works in, which come from its launch alone.
#
# Beside this file, architect/AGENTS.md and
# architect/claudecode/settings.json.tmpl, each optional, are the Architect's
# instructions and settings; the built-ins are used where they are absent.
# The instructions file replaces saasy's built-in instructions whole, and
# saasy renders its safety part after it whatever it says, with a notice
# where the built-in's version is above instructions_version:
# ` + "`saasy charter status --instructions`" + ` prints saasy's change since.
# The settings are in three parts. The floor is saasy's and every template
# carries it: what a saasy promise rests on, what the session may never
# write or read, the git writes, the code hosts' tools, the shells and the
# shell's ways to run a string, the programs that run another command, the
# keychain's readers, and the sandbox's and the read fence's keys; a
# template that lifts any of it, allows or asks a rule wider than the floor's
# own spellings (Bash(git:*), a bare Bash), or one spelled past them (a
# program word that is not a plain command name, a quote, or a backslash),
# is refused. A Bash(...) rule holds its own spelling alone: the git writes
# are denied written plainly and after git -C or git -c, each verb whole, so
# its read forms (git tag -l, git stash list, git worktree list, git clean
# -n) are denied with it; a closing * matches the bare command only where it
# is the rule's only wildcard, so beside Bash(git -C * push *) the floor
# writes Bash(git -C * push), for the verb with nothing after it; and the
# vendor strips timeout, time, nice, nohup, stdbuf, command, builtin, and
# zsh's noglob before it matches a rule, so none is on the floor (it does not
# strip command -v, and it strips a bare xargs too, which the floor denies
# with an option); the check cannot see every spelling (git --no-pager or
# git -P before a write verb is neither caught nor refused), and the rest is
# held by the sandbox for a write outside the session's folders, the session
# having no credentials, and the mode's prompt or its classifier (a hook that
# checks commands is a later option). saasy's defaults, by group, are what
# else is worth denying, rm and the interpreters among them: a template
# renders them through .Defaults, and drop_defaults above drops a group
# (` + "`saasy charter status`" + ` notes a group the settings leave out). The
# person's own settings hold no deny; the mode the session starts in is
# [architect] mode, a launch flag, since a project file's auto does not take
# effect. The settings name no folder: a session's folders come from its
# launch, which ` + "`saasy architect`" + ` makes.
# ` + "`saasy templates show workspace/claudecode/settings.json.tmpl`" + `
# prints the built-in with each part marked.

`

// Encode writes the contents as the text of a charter.toml, under a header
// that says what the file is.
func (c *Contents) Encode() ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, header, SchemaVersion)
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return nil, fmt.Errorf("encoding %s: %w", File, err)
	}
	return buf.Bytes(), nil
}

// differences says how what a machine's config holds differs from what a
// charter holds, one line each; none when they agree.
func differences(machine, held *Contents) []string {
	var out []string
	if machine.TicketPrefix != held.TicketPrefix {
		out = append(out, fmt.Sprintf("ticket_prefix is %q in the config and %q in the charter", machine.TicketPrefix, held.TicketPrefix))
	}
	names := map[string]bool{}
	for n := range machine.Builders {
		names[n] = true
	}
	for n := range held.Builders {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		here, inConfig := machine.Builders[n]
		there, inCharter := held.Builders[n]
		switch {
		case !inCharter:
			out = append(out, fmt.Sprintf("builder %q is in the config and not in the charter", n))
		case !inConfig:
			out = append(out, fmt.Sprintf("builder %q is in the charter and not in the config", n))
		default:
			if keys := differingKeys(here, there); len(keys) > 0 {
				out = append(out, fmt.Sprintf("builder %q differs in %s", n, strings.Join(keys, ", ")))
			}
		}
	}
	return out
}

// differingKeys names the keys of a Builder's table in which a and b differ.
func differingKeys(a, b any) []string {
	var keys []string
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	for i := 0; i < va.NumField(); i++ {
		fa, fb := va.Field(i).Interface(), vb.Field(i).Interface()
		// An empty list and no list are the same thing in the file.
		if va.Field(i).Kind() == reflect.Slice && va.Field(i).Len() == 0 && vb.Field(i).Len() == 0 {
			continue
		}
		if !reflect.DeepEqual(fa, fb) {
			name, _, _ := strings.Cut(va.Type().Field(i).Tag.Get("toml"), ",")
			keys = append(keys, name)
		}
	}
	return keys
}

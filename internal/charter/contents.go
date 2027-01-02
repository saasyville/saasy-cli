package charter

import (
	"bytes"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// CodeRepoLanesDiffer is of two tables of one repository that name two numbers
// of repo Builder lanes.
const CodeRepoLanesDiffer cli.ErrorCode = "repo-builder-lanes-differ"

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
	// Rules is the [rules] table: which of saasy's default rules the project
	// turns off.
	Rules Rules `toml:"rules,omitempty"`
	// ShadowUsageMax is the share of each of an account's usage windows, in
	// percent, past which no shadow starts on it: DefaultShadowUsage left out.
	// ShadowsPerWindow limits nothing: a charter that still writes it, from
	// when it counted an entry's shadowed tickets, is read and warned of
	// (warnings), its batches doing what it did.
	ShadowsPerWindow int `toml:"shadows_per_window,omitempty"`
	ShadowUsageMax   int `toml:"shadow_usage_max,omitempty"`
	// ShadowBatches are the [[shadow_batch]] tables, the only shadows the
	// daemon owes.
	ShadowBatches []ShadowBatch `toml:"shadow_batch,omitempty"`
	// AfterHours are the [[after_hours]] tables, a job each: what the project
	// has done after hours, and nothing where it lists none (Jobs).
	AfterHours []AfterHours `toml:"after_hours,omitempty"`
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
	// MergeQueue names the person whose approval of a pull request counts; a
	// charter without it names nobody.
	MergeQueue MergeQueue `toml:"merge_queue,omitempty"`

	// perWindowWritten is set where the file writes shadows_per_window, 0
	// among the values, which only the file tells from one left out (Parse).
	perWindowWritten bool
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

// DefaultShadowUsage is shadow_usage_max where the charter sets none.
const DefaultShadowUsage = 50

// ShadowUsage is the charter's shadow_usage_max, its default where left out
// or written as 0.
func (c *Contents) ShadowUsage() int {
	if c.ShadowUsageMax == 0 {
		return DefaultShadowUsage
	}
	return c.ShadowUsageMax
}

// warnings are what every load of the charter that says the roster's
// warnings says of charter.toml itself: a shadows_per_window still written,
// which limits nothing.
func (c *Contents) warnings() []string {
	if !c.perWindowWritten {
		return nil
	}
	return []string{fmt.Sprintf("%s holds shadows_per_window = %d, which no longer limits shadows: [[shadow_batch]] tables do, and the line can be removed", File, c.ShadowsPerWindow)}
}

// ShadowBatch is one of charter.toml's [[shadow_batch]] tables, the Chief's
// okay for a set of shadows: Builder's shadows of the real runs whose records
// hold a level among Levels and started on or after the day From and, where
// Ended is set, before the day Ended, Count tickets of them at most. The
// daemon owes a marked ticket's shadow only inside an open batch of its
// Builder with room (internal/daemon/shadows.go), its tickets counted by
// ticket.CountedUnder, the daemon's with the shadows it has started and not
// yet recorded, the tally's from the records alone; the charter's check holds
// the tables to their keys and keeps two of one Builder at one level apart by
// their dates (checkShadowBatches), reading the charter alone.
type ShadowBatch struct {
	Builder string `toml:"builder"`
	Levels  []int  `toml:"levels"`
	Count   int    `toml:"count"`
	From    Day    `toml:"from"`
	Ended   Day    `toml:"ended,omitempty"`
	// wrong is what the table's read found wrong in it, which the charter's
	// check refuses with the table named, as a refusal of the decoder's could
	// not name it.
	wrong []string
}

// batchKeys are the keys a [[shadow_batch]] table takes, all but the last
// required.
var batchKeys = []string{"builder", "levels", "count", "from", "ended"}

// UnmarshalTOML reads one [[shadow_batch]] table, taking any value and
// keeping what is wrong with it (wrong): a required key missing, a value of
// another type, a date that is no TOML local date, and a key the table does
// not take, which the decoder, handing the table over whole, counts as read.
func (b *ShadowBatch) UnmarshalTOML(v any) error {
	table, _ := v.(map[string]any)
	var missing, unknown []string
	for _, key := range batchKeys[:len(batchKeys)-1] {
		if _, ok := table[key]; !ok {
			missing = append(missing, key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(table)) {
		value, ok := table[key], false
		switch key {
		case "builder":
			if b.Builder, ok = value.(string); !ok {
				b.wrong = append(b.wrong, "writes builder as no name: it is the name of a Builder of this charter, written in quotes")
			}
		case "levels":
			if b.Levels, ok = LevelsOf(value); !ok {
				b.wrong = append(b.wrong, fmt.Sprintf("writes levels as no list of whole numbers: it is a list of risk levels, each %d to %d, such as levels = [3, 4]", MinThreatLevel, MaxThreatLevel))
			}
		case "count":
			var n int64
			if n, ok = value.(int64); !ok {
				b.wrong = append(b.wrong, "writes count as no whole number: it is 1 or more, the tickets the batch shadows")
			}
			b.Count = int(n)
		case "from", "ended":
			day, ok := LocalDay(value)
			if !ok {
				b.wrong = append(b.wrong, "writes "+key+" as no date: a date is written as 2026-10-29, with no quotes and no time")
			} else if key == "from" {
				b.From = day
			} else {
				b.Ended = day
			}
		default:
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		b.wrong = append(b.wrong, fmt.Sprintf("has keys saasy does not know: %s (a typo, or a charter written for a newer saasy); a [[shadow_batch]] takes %s", strings.Join(unknown, ", "), strings.Join(batchKeys, ", ")))
	}
	if len(missing) > 0 {
		b.wrong = append(b.wrong, fmt.Sprintf("has no %s: every [[shadow_batch]] holds builder, levels, count, and from, and may hold ended", strings.Join(missing, ", ")))
	}
	return nil
}

// LevelsOf is a TOML list of whole numbers as levels, false for any other
// value: a [[shadow_batch]]'s, and a reader batch's in the studio.
func LevelsOf(v any) ([]int, bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, false
	}
	levels := make([]int, 0, len(list))
	for _, item := range list {
		n, ok := item.(int64)
		if !ok {
			return nil, false
		}
		levels = append(levels, int(n))
	}
	return levels, true
}

// Holds reports whether the batch holds a real run of level that started at
// at, by its levels and its dates alone: the level among its levels, and the
// start on or after its from's day and, where it has an ended, before that
// day's start. Whether its Builder's entry moved past its from, and whether it
// has room, are the daemon's to judge, and the tally's, which says the batch's
// state.
func (b ShadowBatch) Holds(level int, at time.Time) bool {
	return slices.Contains(b.Levels, level) && !at.Before(b.From.Start()) && (b.Ended.IsZero() || at.Before(b.Ended.Start()))
}

// String names the batch by its Builder and its from, which a check has read
// in every batch of a charter that loads.
func (b ShadowBatch) String() string {
	return fmt.Sprintf("[[shadow_batch]] of builder %q from %s", b.Builder, b.From)
}

// named names the batch, the i-th of the charter's from 0, for a refusal: by
// its Builder and its from where both were read, and else by its place among
// the tables.
func (b ShadowBatch) named(i int) string {
	if b.Builder != "" && !b.From.IsZero() {
		return "the " + b.String()
	}
	return "the " + ordinal(i+1) + " [[shadow_batch]]"
}

// ordinal is n, from 1, as a place: the first to the tenth in words, and a
// number past them.
func ordinal(n int) string {
	if words := []string{"first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth"}; n >= 1 && n <= len(words) {
		return words[n-1]
	}
	return "number " + strconv.Itoa(n)
}

// checkShadowBatches holds each [[shadow_batch]] table to its keys, its
// Builder to one the charter registers, and its ended to no day before its
// from; and refuses two tables of one Builder that share a level unless one's
// ended is on or before the other's from, so that no real run is held by two.
// It reads the charter alone, never the records, so it never judges whether a
// batch is full.
func (c *Contents) checkShadowBatches() error {
	for i, b := range c.ShadowBatches {
		name := b.named(i)
		if len(b.wrong) > 0 {
			return fmt.Errorf("%s %s", name, strings.Join(b.wrong, "; "))
		}
		if _, ok := c.Builders[b.Builder]; !ok {
			return fmt.Errorf("%s names builder %q, which is not a Builder of this charter (%s): give its [builders.%s] table back, or remove the batch", name, b.Builder, c.Builders.Described(), b.Builder)
		}
		if len(b.Levels) == 0 {
			return fmt.Errorf("%s holds no level: levels names at least one, each %d to %d", name, MinThreatLevel, MaxThreatLevel)
		}
		seen := map[int]bool{}
		for _, level := range b.Levels {
			switch {
			case level < MinThreatLevel || level > MaxThreatLevel:
				return fmt.Errorf("%s holds level %d: a level is a risk level, %d to %d", name, level, MinThreatLevel, MaxThreatLevel)
			case seen[level]:
				return fmt.Errorf("%s holds level %d twice: name each level once", name, level)
			}
			seen[level] = true
		}
		if b.Count < 1 {
			return fmt.Errorf("%s has count %d: it is a whole number of 1 or more, the tickets the batch shadows; a batch that is to shadow no more takes an ended", name, b.Count)
		}
		if !b.Ended.IsZero() && b.Ended.Start().Before(b.From.Start()) {
			return fmt.Errorf("%s has ended %s, before its from: a batch closes on or after the day it opens, and an ended equal to its from cancels it before it opens", name, b.Ended)
		}
	}
	for i, a := range c.ShadowBatches {
		for j := i + 1; j < len(c.ShadowBatches); j++ {
			b := c.ShadowBatches[j]
			shared := slices.IndexFunc(a.Levels, func(level int) bool { return slices.Contains(b.Levels, level) })
			if a.Builder != b.Builder || shared < 0 || endedBy(a, b) || endedBy(b, a) {
				continue
			}
			first, second, earlier, later := a.named(i), b.named(j), a, b
			if first == second {
				first, second = fmt.Sprintf("%s, the %s,", first, ordinal(i+1)), fmt.Sprintf("the %s", ordinal(j+1))
			}
			if b.From.Start().Before(a.From.Start()) {
				earlier, later = b, a
			}
			return fmt.Errorf("%s and %s share level %d, and neither has an ended on or before the other's from, so a real run could fall inside both: write ended on the one from %s, on or before %s", first, second, a.Levels[shared], earlier.From, later.From)
		}
	}
	return nil
}

// endedBy reports whether batch a has an ended on or before b's from, which
// keeps the two apart whatever their levels.
func endedBy(a, b ShadowBatch) bool {
	return !a.Ended.IsZero() && !a.Ended.Start().After(b.From.Start())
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
		return fmt.Errorf("[architect] needs model and effort, the exact model ID and its effort, such as model = %q and effort = %q: with the kind design they name the Architect's roster entry", "claude-opus-5-6", "xhigh")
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

// machineKeys are the top-level keys of a machine's config.toml, and a
// project's keys there, which a charter might be written with at its top. One
// of them written in a charter is refused by name. Two keys are left out,
// because both files carry them: schema_version, and after_hours, which holds
// a machine's hours there and a project's jobs here (AfterHours).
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
	if err != nil && oneAfterHoursTable(raw) {
		return nil, fmt.Errorf("%s: %w", File, errNoTables)
	}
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
		if b.MaxBuilderLanesPerRepo == 0 && md.IsDefined("builders", name, "max_builder_lanes_per_repo") {
			return nil, fmt.Errorf("%s: builder %q: %w", File, name, config.RepoLanesRefused(0))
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
	if md.IsDefined("merge_queue") {
		if err := c.MergeQueue.check(md.IsDefined("merge_queue", "approver")); err != nil {
			return nil, fmt.Errorf("%s: %w", File, err)
		}
	}
	c.perWindowWritten = md.IsDefined("shadows_per_window")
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
	if c.ShadowsPerWindow < 0 {
		return fmt.Errorf("%s: shadows_per_window is %d, and the key limits nothing now: [[shadow_batch]] tables limit shadows, so the line can be removed", File, c.ShadowsPerWindow)
	}
	if c.ShadowUsageMax < 0 || c.ShadowUsageMax > 100 {
		return fmt.Errorf("%s: shadow_usage_max is %d: it is a share of each usage window in percent, 1 to 100 (%d left out)", File, c.ShadowUsageMax, DefaultShadowUsage)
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
	if err := c.Rules.check(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.Mirror.check(c.Builders); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.Reviewer.check(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.checkShadowBatches(); err != nil {
		return fmt.Errorf("%s: %w", File, err)
	}
	if err := c.checkAfterHours(); err != nil {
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
// which means nothing more, is left out. The two tables name one
// max_builder_lanes_per_repo too, a key left out read as its default: the
// lanes are the repository's, whichever Builder's ticket asks for one.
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
		if was, now := c.Builders[other].RepoLanes(), c.Builders[name].RepoLanes(); was != now {
			return cli.WithHint(CodeRepoLanesDiffer, fmt.Errorf("builders %q and %q are on one repository, %s, and differ in max_builder_lanes_per_repo (%d and %d, %d when left out): the lanes are the repository's, whichever Builder each ticket is for", other, name, repo, was, now, config.DefaultRepoLanes), "; ", "write the same number in every table of that repository")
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
# [merge_queue]                  # optional: whose approval of a pull request
#                                # counts. Once the Architect says that one is
#                                # ready to merge, the daemon asks that person
#                                # for their review, on a host where saasy
#                                # works as its own App, and merges it once
#                                # they have approved it, where the host holds
#                                # a rule on main that asks for an approval,
#                                # which saasy asks it for at each merge;
#                                # charter status says what else a repository
#                                # lacks. Without the table a person merges by
#                                # hand, as they may at any time with it
#   approver = "octocat"         # required in the table: one login on the code
#                                # host for the whole project, a person's and
#                                # never an App's bot's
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
# shadow_usage_max = 50          # optional: no shadow starts on an account past
#                                # this share, in percent, of a usage window
#
# [[shadow_batch]]               # optional, any number: a marked ticket is
#                                # owed its shadow only inside an open batch
#                                # of its mark's Builder with room, at its
#                                # real run's level, so with none no shadow
#                                # runs; a move of the Builder's roster
#                                # entry past from closes it. Two batches of
#                                # one Builder sharing a level need an ended
#                                # on one on or before the other's from
#   builder = "<name>"           # the Builder the tickets' mark names
#   levels = [3, 4]              # the real runs' levels it takes, 1 to 5
#   count = 10                   # the tickets it shadows at most, 1 or more
#   from = 2026-11-02            # the day it opens, a date with no quotes,
#                                # a day in UTC from its first moment, which
#                                # a real run's start is set against, so it
#                                # is written by UTC in every time zone
#   ended = 2026-11-30           # optional: the day it closes, not before
#                                # from, a day in UTC from its first moment
#
# [[after_hours]]                # optional, a table for each job, none twice:
#                                # what a daemon that serves the project does
#                                # for it after hours, one piece at a time,
#                                # while the project's other runs wait; with
#                                # none it does nothing then. The hours are
#                                # each machine's own, in its config.toml
#   job = "fail-to-pass"         # after a merge: whether one of the tests the
#                                # ticket added fails without the ticket's
#                                # change, told in a comment on the ticket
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
#   max_builder_lanes_per_repo = 1   # the tickets of the repository that may
#                                # be unmerged at once, whichever Builder each
#                                # is for: one holds a repo Builder lane from
#                                # its claim until it is merged, closed, or
#                                # parked. 1 when left out, the same in every
#                                # table on one repository; more than 1 is
#                                # refused, since saasy cannot order several
#                                # pull requests yet
#   account = "plan"             # required: each machine's
#                                # [accounts.<server>.<name>] says which login
#                                # it is, on the harness's server (anthropic
#                                # or openai)
#
# [builders.<name>.limits]       # optional; a key left out takes its default
#   max_turns, max_budget_usd, timeout, max_diff_lines,
#   tasks_per_run, notes_per_run, calls_per_run, check_timeout, run_timeout,
#   ci_wait_timeout, runs_per_round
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
#   model = "claude-opus-5-6"    # the session's model and effort, held to a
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
# [rules]                        # optional: saasy's default rules, which it
#                                # gives to the Architect, in its AGENTS.md,
#                                # and to each Builder's run
#   off = ["saasy-steps"]        # the default rules turned off for both, each
#                                # by its ID and each once; a safety rule is
#                                # never turned off
#
# Beside this file, architect/AGENTS.md and
# architect/claudecode/settings.json.tmpl, each optional, are the Architect's
# instructions and settings; the built-ins are used where they are absent.
# The instructions file replaces saasy's built-in instructions whole. After
# the charter's own instructions saasy writes its default rules, but those
# that off above names and those the file itself holds by their IDs; then
# the project's own rules, from the studio, but those the file holds too;
# then its safety rules, whatever the charter says; then a notice where the
# built-in's version is above instructions_version:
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

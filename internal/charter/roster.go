package charter

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/config"
)

// RosterFile is the charter's roster: the entries the project's tables
// name, each with its tier, a file of its own beside charter.toml, the
// Chief's.
const RosterFile = "roster.toml"

// Where an entry's key comes from.
const (
	// BySaasy is a key of saasy's list (config.Models).
	BySaasy = "saasy"
	// ByProject is a model too new for the list, warned at every load.
	ByProject = "project"
)

// MaxTier is the top tier; 0 is retired.
const MaxTier = 5

// retireWarning is how long before its model's retirement an entry is warned
// of at every load.
const retireWarning = 60

// Entry is one entry of the roster: its key, and the project's tier for it.
type Entry struct {
	config.Key
	Tier   int    `json:"tier"`
	Since  Day    `json:"since"`
	Reason string `json:"reason"`
	// Active is false for an entry not used now, its tier kept. Neither an
	// inactive entry nor a retired one takes work.
	Active bool   `json:"active"`
	By     string `json:"by"`
}

// takes reports whether the entry takes work: active, and not retired.
func (e Entry) takes() bool { return e.Active && e.Tier > 0 }

// Roster is roster.toml, read.
type Roster struct {
	Entries []Entry
	// missing is true for a charter that holds no roster.toml.
	missing bool
}

// Find is the entry of key k; a nil roster holds none.
func (r *Roster) Find(k config.Key) (Entry, bool) {
	if r == nil {
		return Entry{}, false
	}
	for _, e := range r.Entries {
		if e.Key == k {
			return e, true
		}
	}
	return Entry{}, false
}

// Day is a date as a roster writes one: a TOML local date, 2026-10-29.
type Day struct{ t time.Time }

// DayOf is the day t falls on, where t is.
func DayOf(t time.Time) Day {
	y, m, d := t.Date()
	return Day{time.Date(y, m, d, 0, 0, 0, 0, time.UTC)}
}

func (d Day) String() string { return d.t.Format(time.DateOnly) }

// Start is the day's first moment, in UTC, on every machine: a shadow
// batch's from and ended are set against a real run's start there, and the
// since of its Builder's entry against the batch's from.
func (d Day) Start() time.Time { return d.t }

// IsZero reports whether the day was never set.
func (d Day) IsZero() bool { return d.t.IsZero() }

// UnmarshalTOML takes a TOML local date and nothing else (LocalDay).
func (d *Day) UnmarshalTOML(v any) error {
	day, ok := LocalDay(v)
	if !ok {
		return errors.New("since is a date, written as 2026-10-29 with no quotes and no time")
	}
	*d = day
	return nil
}

// LocalDay is v as a Day where it is a TOML local date, which TOML's parser
// reads into its own local zone, "date-local"; false for any other value.
func LocalDay(v any) (Day, bool) {
	t, ok := v.(time.Time)
	if !ok || t.Location().String() != "date-local" {
		return Day{}, false
	}
	return DayOf(t), true
}

// MarshalTOML writes the day as a TOML local date.
func (d Day) MarshalTOML() ([]byte, error) { return []byte(d.String()), nil }

// MarshalJSON writes the day as YYYY-MM-DD.
func (d Day) MarshalJSON() ([]byte, error) { return []byte(`"` + d.String() + `"`), nil }

// UnmarshalJSON reads the day MarshalJSON writes.
func (d *Day) UnmarshalJSON(raw []byte) error {
	t, err := time.Parse(`"`+time.DateOnly+`"`, string(raw))
	if err == nil {
		*d = DayOf(t)
	}
	return err
}

// entryFile is an entry as roster.toml holds it: a key left out is held as
// left out, so the load can refuse it.
type entryFile struct {
	Role    string `toml:"role"`
	Kind    string `toml:"kind"`
	Harness string `toml:"harness"`
	Model   string `toml:"model"`
	Effort  string `toml:"effort"`
	Tier    *int   `toml:"tier"`
	Since   Day    `toml:"since"`
	Reason  string `toml:"reason"`
	Active  *bool  `toml:"active"`
	By      string `toml:"by"`
}

type rosterFile struct {
	Entries []entryFile `toml:"entry"`
}

// ParseRoster reads the text of a roster.toml, nil for a charter that holds
// none, and holds every entry to the roster's rules, naming the entry it
// refuses. It returns, beside the roster, what is warned at every load: an
// entry of the project's own, and one whose model saasy's list dates to
// retire within 60 days of today.
func ParseRoster(raw []byte, today time.Time) (*Roster, []string, error) {
	r := &Roster{missing: raw == nil}
	var f rosterFile
	md, err := toml.Decode(string(raw), &f)
	if err != nil {
		return nil, nil, fmt.Errorf("%s cannot be read: %w", RosterFile, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		return nil, nil, fmt.Errorf("%s has keys saasy does not know: %s; an entry is [[entry]] with role, kind, harness, model, effort, tier, since, reason, active, and by", RosterFile, strings.Join(keys, ", "))
	}
	if err := config.CheckKeyCase(md); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", RosterFile, err)
	}
	var warnings []string
	seen := map[config.Key]int{}
	for i, ef := range f.Entries {
		e, err := ef.read()
		name := fmt.Sprintf("%s: entry %d (%s)", RosterFile, i+1, e.Key)
		if err != nil {
			return nil, nil, fmt.Errorf("%s %w", name, err)
		}
		if first, twice := seen[e.Key]; twice {
			return nil, nil, fmt.Errorf("%s has the key of entry %d: an entry is named by its key alone, once", name, first)
		}
		seen[e.Key] = i + 1
		r.Entries = append(r.Entries, e)
		// An entry that takes no work, inactive or retired, is warned of
		// nothing.
		if !e.takes() {
			continue
		}
		if e.By == ByProject {
			warnings = append(warnings, fmt.Sprintf("%s entry %s is the project's own line (by = %q), a model too new for saasy's list: its tier is the project's estimate, and saasy knows nothing of the model", RosterFile, e.Key, ByProject))
		}
		if m, ok := config.ListedModel(e.Harness, e.Model); ok && m.Retires != "" {
			when, err := time.Parse(time.DateOnly, m.Retires)
			switch day := DayOf(today).t; {
			case err != nil:
			case !day.Before(when):
				warnings = append(warnings, fmt.Sprintf("%s entry %s: its model %s is retired, its vendor's page dating it no sooner than %s, which has passed: a run on it may fail at its first request, so move its tables to another entry, and set this one inactive or at tier 0", RosterFile, e.Key, m.ID, m.Retires))
			case !day.AddDate(0, 0, retireWarning).Before(when):
				warnings = append(warnings, fmt.Sprintf("%s entry %s: its model %s retires no sooner than %s, by its vendor's page, which is within %d days: move its tables to another entry before then", RosterFile, e.Key, m.ID, m.Retires, retireWarning))
			}
		}
	}
	return r, warnings, nil
}

// read holds one entry to the roster's rules.
func (ef entryFile) read() (Entry, error) {
	e := Entry{Key: config.Key{Role: ef.Role, Kind: ef.Kind, Harness: ef.Harness, Model: ef.Model, Effort: ef.Effort}, Since: ef.Since, Reason: ef.Reason, By: ef.By}
	var missing []string
	for _, f := range []struct {
		key  string
		left bool
	}{
		{"role", ef.Role == ""}, {"kind", ef.Kind == ""}, {"harness", ef.Harness == ""}, {"model", ef.Model == ""}, {"effort", ef.Effort == ""},
		{"tier", ef.Tier == nil}, {"since", ef.Since.IsZero()}, {"reason", strings.TrimSpace(ef.Reason) == ""}, {"active", ef.Active == nil}, {"by", ef.By == ""},
	} {
		if f.left {
			missing = append(missing, f.key)
		}
	}
	if len(missing) > 0 {
		return e, fmt.Errorf("has no %s: every entry holds role, kind, harness, model, effort, tier, since, reason (never empty), active, and by", strings.Join(missing, ", "))
	}
	e.Tier, e.Active = *ef.Tier, *ef.Active
	if err := config.CheckKey(e.Key); err != nil {
		return e, err
	}
	_, _, listed := config.StartingTier(e.Key)
	switch {
	case e.Tier < 0 || e.Tier > MaxTier:
		return e, fmt.Errorf("has tier %d; a tier is 0 to %d, 0 retired", e.Tier, MaxTier)
	case e.By != BySaasy && e.By != ByProject:
		return e, fmt.Errorf("has by = %q; it is %q, a key of saasy's list, or %q, a model too new for it", e.By, BySaasy, ByProject)
	case e.By == BySaasy && !listed:
		return e, fmt.Errorf("is by = %q, and its key is not in saasy's list (`saasy roster` prints it): a model too new for the list is the project's own line, by = %q", BySaasy, ByProject)
	}
	return e, nil
}

// Takes refuses a key no table or override may name: one saasy does not
// know, an alias, an effort its model lacks, or one the roster does not
// hold, holds inactive, or holds retired, naming the nearest listed key.
func (r *Roster) Takes(k config.Key) error {
	if err := config.CheckKey(k); err != nil {
		return err
	}
	e, ok := r.Find(k)
	switch {
	case !ok:
		where := RosterFile
		if r == nil || r.missing {
			where = "the charter, which holds no " + RosterFile
		}
		return fmt.Errorf("its entry %s is not in %s%s. %s", k, where, r.nearest(k), turnOn(k))
	case !e.Active:
		return fmt.Errorf("its entry %s is inactive in %s, and an inactive entry takes no work%s. `saasy roster add '%s'` turns it on", k, RosterFile, r.nearest(k), k)
	case e.Tier == 0:
		return fmt.Errorf("its entry %s is retired in %s (tier 0), and a retired entry takes no work%s", k, RosterFile, r.nearest(k))
	}
	return nil
}

// turnOn says how an entry not in the roster is put there, both ways for a
// key of saasy's list: `saasy roster add` with no other change to the
// charter pending, and the entry's block beside a change that is, which a
// refused check prints (missingBlocks).
func turnOn(k config.Key) string {
	if _, _, listed := config.StartingTier(k); listed {
		return fmt.Sprintf("`saasy roster add '%s'` turns it on with saasy's starting tier where no other change to the charter is pending; where one is, its [[entry]] block, at saasy's starting tier and reason, goes into %s beside that change, synced or applied with it", k, RosterFile)
	}
	return fmt.Sprintf("A model saasy's list does not hold is the project's own line, by = %q, written into %s through `saasy charter apply` or `sync`", ByProject, RosterFile)
}

// Block is the entry as roster.toml holds it, one [[entry]] block of its ten
// keys, each on a line of its own, as `saasy roster add` writes it.
func (e Entry) Block() string {
	return fmt.Sprintf("[[entry]]\nrole = %q\nkind = %q\nharness = %q\nmodel = %q\neffort = %q\ntier = %d\nsince = %s\nreason = %q\nactive = %v\nby = %q\n",
		e.Role, e.Kind, e.Harness, e.Model, e.Effort, e.Tier, e.Since, e.Reason, e.Active, e.By)
}

// missingBlocks are the blocks of the entries of saasy's list the tables
// name and the roster lacks, at saasy's starting tier, since today, for a
// refused check to print whole after its problems (CheckError.Fix).
func missingBlocks(c *Contents, r *Roster, today time.Time) string {
	keys := []config.Key{c.Architect.Key()}
	for _, name := range c.Builders.Names() {
		keys = append(keys, c.Builders[name].Key())
	}
	var blocks []string
	for _, k := range keys {
		if _, there := r.Find(k); there {
			continue
		}
		if e, ok := StartingEntry(k, DayOf(today)); ok && !slices.Contains(blocks, e.Block()) {
			blocks = append(blocks, e.Block())
		}
	}
	if len(blocks) == 0 {
		return ""
	}
	return fmt.Sprintf("\n\nThe block of each entry the tables name that %s lacks, at saasy's starting tier and reason, to write into it beside the change (or `saasy roster add` each, with no other change pending):\n\n%s", RosterFile, strings.Join(blocks, "\n"))
}

// nearest names the key closest to k among the entries that take work of k's
// role and kind, or among saasy's list of them where none does: an
// [architect]'s refusal names an Architect's key, a Builder's a Builder's of
// its kind.
func (r *Roster) nearest(k config.Key) string {
	var keys []string
	for _, e := range r.sortedEntries() {
		if e.takes() && e.Key != k && e.Role == k.Role && e.Kind == k.Kind {
			keys = append(keys, e.Key.String())
		}
	}
	from := "in the roster"
	if len(keys) == 0 {
		from = "in saasy's list"
		for _, l := range config.ListedKeys() {
			if l != k && l.Role == k.Role && l.Kind == k.Kind {
				keys = append(keys, l.String())
			}
		}
	}
	if near := config.Nearest(k.String(), keys); near != "" {
		return fmt.Sprintf("; the nearest listed %s is %s", from, near)
	}
	return ""
}

// saasysMark ends the reason of an entry saasy wrote: the starting tier of
// the release that wrote it, so that an entry whose tier is still saasy's is
// told from one the project moved.
var saasysMark = regexp.MustCompile(` \(saasy's starting tier ([0-5])\)$`)

// saasysReason is the reason saasy writes for a starting tier.
func saasysReason(tier int, reason string) string {
	return fmt.Sprintf("%s (saasy's starting tier %d)", reason, tier)
}

// saasys reports whether the entry's tier is still saasy's: by saasy, its
// reason one saasy wrote, and its tier the one that reason names.
func (e Entry) saasys() bool {
	m := saasysMark.FindStringSubmatch(e.Reason)
	return e.By == BySaasy && m != nil && m[1] == fmt.Sprint(e.Tier)
}

// StartingEntry is the entry saasy writes for a key of its list: its starting
// tier and reason, since day, active, by saasy.
func StartingEntry(k config.Key, day Day) (Entry, bool) {
	tier, reason, ok := config.StartingTier(k)
	if !ok {
		return Entry{}, false
	}
	return Entry{Key: k, Tier: tier, Since: day, Reason: saasysReason(tier, reason), Active: true, By: BySaasy}, true
}

// StartingRoster is the roster a new project's first commit writes: saasy's
// starting entries (config.SaasyvilleEntries), turned on, and the entries of
// keys, each turned on at saasy's starting tier where the list holds it.
func StartingRoster(day Day, keys ...config.Key) *Roster {
	var all []config.Key
	for _, s := range config.SaasyvilleEntries {
		k, _ := config.ParseKey(s)
		all = append(all, k)
	}
	return (&Roster{}).with(day, append(all, keys...))
}

// with adds an entry for each key it lacks, at saasy's starting tier.
func (r *Roster) with(day Day, keys []config.Key) *Roster {
	for _, k := range keys {
		if _, there := r.Find(k); there {
			continue
		}
		if e, ok := StartingEntry(k, day); ok {
			r.Entries = append(r.Entries, e)
		}
	}
	return r
}

const rosterHeader = `# The roster of a saasy project: the entries its Builders, its Architect,
# and its readers are named by, each with the project's tier for it. Every
# table of charter.toml names one by its role, kind, harness, model, and
# effort; one not here, inactive, or at tier 0 is refused.
#
# [[entry]]
#   role = "builder"             # builder (kinds code, integration,
#   kind = "code"                # contracts), architect (design), or
#                                # inspector (review)
#   harness = "claudecode"       # claudecode or codex
#   model = "claude-opus-5-6"    # the exact model ID, never an alias
#   effort = "xhigh"             # one the model takes
#   tier = 5                     # 0 to 5, 0 retired
#   since = 2026-12-21           # a date: when the tier was set
#   reason = "our starting tier for its earlier version, claude-opus-5-5 (saasy's starting tier 5)"
#                                # why, never empty
#   active = true                # false: not used now, its tier kept
#   by = "saasy"                 # saasy: a key of saasy's list; project: a
#                                # model too new for it, warned at every load
#
# ` + "`saasy roster`" + ` prints saasy's list beside these entries; ` + "`saasy roster add <key>...`" + `
# turns entries on at saasy's starting tier, and ` + "`saasy roster update`" + ` takes saasy's
# newer starting tiers where an entry's tier is still saasy's, its reason
# ending "(saasy's starting tier N)" with N its tier. Any other change is
# yours, through ` + "`saasy charter apply`" + ` or ` + "`sync`" + `.

`

// Encode writes the roster as the text of a roster.toml, under a header that
// says what the file is.
func (r *Roster) Encode() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(rosterHeader)
	f := rosterFile{Entries: make([]entryFile, 0, len(r.Entries))}
	for _, e := range r.Entries {
		tier, active := e.Tier, e.Active
		f.Entries = append(f.Entries, entryFile{Role: e.Role, Kind: e.Kind, Harness: e.Harness, Model: e.Model, Effort: e.Effort, Tier: &tier, Since: e.Since, Reason: e.Reason, Active: &active, By: e.By})
	}
	// Each entry's keys flat under its [[entry]], as a person writes them.
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(f); err != nil {
		return nil, fmt.Errorf("encoding %s: %w", RosterFile, err)
	}
	return buf.Bytes(), nil
}

// errNotInPlace refuses a roster.toml that inPlace cannot change line by
// line.
var errNotInPlace = fmt.Errorf("%s is not written as `saasy roster add` and `update` change it in place, each entry one [[entry]] block with each of its keys on a line of its own: make this change through `saasy charter apply` or `sync`", RosterFile)

// inPlace is roster.toml's text was with the roster's entries changed from
// old to now, in place: for an entry changed, the value of each key that
// changed alone, its line's indentation, its spacing, and any comment after
// it kept; an entry added, one [[entry]] block at the end; every other line
// as it was, the person's comments and layout among them. A text it cannot
// change so is refused, and so is one that does not read back as now.
func inPlace(was []byte, old, now []Entry) ([]byte, error) {
	text := string(was)
	if was == nil {
		text = rosterHeader
	}
	lines := strings.SplitAfter(text, "\n")
	var starts []int
	for i, l := range lines {
		if tomlHeader(l) == "[[entry]]" {
			starts = append(starts, i)
		}
	}
	if len(starts) != len(old) || len(now) < len(old) {
		return nil, errNotInPlace
	}
	for i := range old {
		if old[i] == now[i] {
			continue
		}
		if old[i].Key != now[i].Key {
			return nil, errNotInPlace
		}
		end := len(lines)
		for j := starts[i] + 1; j < len(lines); j++ {
			if tomlHeader(lines[j]) != "" {
				end = j
				break
			}
		}
		for _, f := range []struct{ key, from, to string }{
			{"tier", fmt.Sprint(old[i].Tier), fmt.Sprint(now[i].Tier)},
			{"since", old[i].Since.String(), now[i].Since.String()},
			{"reason", fmt.Sprintf("%q", old[i].Reason), fmt.Sprintf("%q", now[i].Reason)},
			{"active", fmt.Sprint(old[i].Active), fmt.Sprint(now[i].Active)},
			{"by", fmt.Sprintf("%q", old[i].By), fmt.Sprintf("%q", now[i].By)},
		} {
			if f.from != f.to && !setValue(lines[starts[i]+1:end], f.key, f.to) {
				return nil, errNotInPlace
			}
		}
	}
	out := strings.Join(lines, "")
	for _, e := range now[len(old):] {
		switch {
		case out == "":
		case !strings.HasSuffix(out, "\n"):
			out += "\n\n"
		case !strings.HasSuffix(out, "\n\n"):
			out += "\n"
		}
		out += e.Block()
	}
	back, _, err := ParseRoster([]byte(out), time.Now())
	if err != nil || !slices.Equal(back.Entries, now) {
		return nil, errNotInPlace
	}
	return []byte(out), nil
}

// tomlHeader is the table header a line of TOML is, [[entry]] or [x] with
// any comment after it taken off, or "" for a line that is none.
func tomlHeader(line string) string {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "[") {
		return ""
	}
	if i := strings.IndexByte(t, '#'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	return t
}

// setValue writes value as the value of key on the one line of block that
// sets it, and reports whether there was one such line, its value on that
// line alone.
func setValue(block []string, key, value string) bool {
	at := -1
	var start, end int
	for i, l := range block {
		if s, e, ok := valueSpan(l, key); ok {
			if at >= 0 {
				return false
			}
			at, start, end = i, s, e
		}
	}
	if at < 0 {
		return false
	}
	block[at] = block[at][:start] + value + block[at][end:]
	return true
}

// valueSpan is where the value of key starts and ends on a line `key =
// value`, a comment or nothing after it; ok is false for a line of another
// key, and for a value that runs past its line (a multi-line string, an
// array).
func valueSpan(line, key string) (start, end int, ok bool) {
	i := len(line) - len(strings.TrimLeft(line, " \t"))
	if !strings.HasPrefix(line[i:], key) {
		return 0, 0, false
	}
	i += len(key)
	skip := func() {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
	}
	skip()
	if i >= len(line) || line[i] != '=' {
		return 0, 0, false
	}
	i++
	skip()
	start, end = i, i
	switch rest := line[i:]; {
	case strings.HasPrefix(rest, `"""`), strings.HasPrefix(rest, "'''"), strings.HasPrefix(rest, "["), strings.HasPrefix(rest, "{"):
		return 0, 0, false
	case strings.HasPrefix(rest, `"`):
		for end = i + 1; end < len(line) && line[end] != '"'; end++ {
			if line[end] == '\\' {
				end++
			}
		}
		if end >= len(line) {
			return 0, 0, false
		}
		end++
	case strings.HasPrefix(rest, "'"):
		j := strings.IndexByte(rest[1:], '\'')
		if j < 0 {
			return 0, 0, false
		}
		end = i + j + 2
	default:
		for end < len(line) && !strings.ContainsRune(" \t#\r\n", rune(line[end])) {
			end++
		}
	}
	return start, end, end > start
}

// checkEntries holds every table of the contents to the roster: each
// Builder's entry and the Architect's, one problem each.
func (c *Contents) checkEntries(r *Roster) []string {
	var problems []string
	for _, name := range c.Builders.Names() {
		if err := r.Takes(c.Builders[name].Key()); err != nil {
			problems = append(problems, fmt.Sprintf("%s: builder %q: %v", File, name, err))
		}
	}
	if err := r.Takes(c.Architect.Key()); err != nil {
		problems = append(problems, fmt.Sprintf("%s: [architect]: %v", File, err))
	}
	return problems
}

// sortedEntries are the roster's entries in saasy's list's order, the
// project's own after them by key.
func (r *Roster) sortedEntries() []Entry {
	if r == nil {
		return nil
	}
	order := map[config.Key]int{}
	for i, k := range config.ListedKeys() {
		order[k] = i
	}
	out := slices.Clone(r.Entries)
	sort.SliceStable(out, func(i, j int) bool {
		a, aok := order[out[i].Key]
		b, bok := order[out[j].Key]
		switch {
		case aok && bok:
			return a < b
		case aok != bok:
			return aok
		}
		return out[i].Key.String() < out[j].Key.String()
	})
	return out
}

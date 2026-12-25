package config

import (
	"fmt"
	"slices"
	"strings"
)

// saasy's model list: per harness, the models by exact ID, the efforts each
// takes, its maker, and the date the vendor publishes it retires no sooner
// than; the harness's aliases, each with the exact IDs it could mean; and a
// starting tier for every role and kind. It is built in and changed in this
// file alone, at each release. The efforts per model are the only guard
// against a wrong pairing: Claude Code runs a level a model lacks at the
// highest level below it without an error, and Codex runs a model it does not
// know on default settings.

// The efforts a harness takes, lowest first. Codex's stops at max: for ultra
// Codex sends a level the model's list picks, which the broker could not hold
// a request to.
var harnessEfforts = map[string][]string{
	VendorClaudeCode: {"low", "medium", "high", "xhigh", "max"},
	VendorCodex:      {"low", "medium", "high", "xhigh", "max"},
}

// The reasons a starting tier is given for.
const (
	ReasonResults  = "our results"
	ReasonEarly    = "our estimate, early results"
	ReasonChief    = "our estimate, no results yet"
	ReasonBoard    = "our estimate from Terminal-Bench 4.0, no results yet"
	ReasonEstimate = "our estimate, no results yet"
)

// Model is one model of a harness's list.
type Model struct {
	ID    string `json:"id"`
	Maker string `json:"maker"`
	// Efforts are the levels it takes, lowest first.
	Efforts []string `json:"efforts"`
	// Retires is the date, YYYY-MM-DD, its vendor publishes it is retired no
	// sooner than, read from the vendor's page when the list was written; ""
	// where none is published.
	Retires string `json:"retires,omitempty"`
	// ContextWindow is a Codex model's largest context window, in tokens: the
	// pinned Codex's bundled max_context_window, read when the list was
	// written, which a Codex run's config.toml sets. 0 for a Claude model,
	// whose window saasy sets nothing of.
	ContextWindow int `json:"context_window,omitempty"`
	// tier is its starting tier at high and above, one lower at low and
	// medium and never below 1, with the reason for it; none for a model
	// whose keys take their tiers from another's (from).
	tier   int
	reason string
	// from is the listed model of the same harness whose key at the same
	// role, kind, and effort gives each key of this one its starting tier,
	// and taken says how this model stands to it.
	from  string
	taken taking
}

// taking is how a model's keys take their starting tiers from another
// model's keys.
type taking int

const (
	// laterVersion: the model is a later version of the one it takes from,
	// and starts where its earlier version does.
	laterVersion taking = iota + 1
	// counterpart: the model is of another family, and starts where its
	// counterpart does, by our educated guess.
	counterpart
)

// reason is the reason of a key whose starting tier is taken from the key of
// model, the words `saasy roster` prints beside it.
func (t taking) reason(model string) string {
	switch t {
	case laterVersion:
		return "our starting tier for its earlier version, " + model
	case counterpart:
		return "our educated guess, its counterpart's starting tier, " + model
	}
	return ""
}

var (
	allFive = []string{"low", "medium", "high", "xhigh", "max"}
	noXhigh = []string{"low", "medium", "high", "max"}
)

// Models are saasy's list, by harness, in the order `saasy roster` prints:
// claude-fable-5-2 just before claude-fable-5-1, and claude-opus-5-6 just
// before claude-opus-5-5.
var Models = map[string][]Model{
	VendorClaudeCode: {
		{ID: "claude-fable-5-2", Maker: "anthropic", Efforts: allFive, Retires: "2027-11-09", from: "claude-opus-5-6", taken: counterpart},
		{ID: "claude-fable-5-1", Maker: "anthropic", Efforts: allFive, Retires: "2027-09-01", tier: 3, reason: ReasonBoard},
		{ID: "claude-opus-5-6", Maker: "anthropic", Efforts: allFive, Retires: "2027-12-21", from: "claude-opus-5-5", taken: laterVersion},
		{ID: "claude-opus-5-5", Maker: "anthropic", Efforts: allFive, Retires: "2027-09-22", tier: 3, reason: ReasonBoard},
		{ID: "claude-sonnet-5-5", Maker: "anthropic", Efforts: allFive, Retires: "2027-09-28", tier: 3, reason: ReasonBoard},
		{ID: "claude-haiku-5-5", Maker: "anthropic", Efforts: allFive, Retires: "2027-10-07", tier: 2, reason: ReasonEstimate},
		{ID: "claude-fable-5", Maker: "anthropic", Efforts: allFive, Retires: "2027-06-09", tier: 2, reason: ReasonEstimate},
		{ID: "claude-opus-5", Maker: "anthropic", Efforts: allFive, Retires: "2027-07-24", tier: 2, reason: ReasonEstimate},
		{ID: "claude-opus-4-8", Maker: "anthropic", Efforts: allFive, Retires: "2027-05-28", tier: 2, reason: ReasonEstimate},
		{ID: "claude-opus-4-7", Maker: "anthropic", Efforts: allFive, Retires: "2027-04-16", tier: 2, reason: ReasonEstimate},
		{ID: "claude-sonnet-5", Maker: "anthropic", Efforts: allFive, Retires: "2027-06-30", tier: 2, reason: ReasonEstimate},
		{ID: "claude-opus-4-6", Maker: "anthropic", Efforts: noXhigh, Retires: "2027-02-05", tier: 2, reason: ReasonEstimate},
		{ID: "claude-sonnet-4-6", Maker: "anthropic", Efforts: noXhigh, Retires: "2027-02-17", tier: 2, reason: ReasonEstimate},
	},
	// The windows are the bundled models.json's max_context_window: Codex
	// 0.164.0's, read 2026-10-29; gpt-6.3-astra's is Codex 0.177.4's, whose
	// catalog gives gpt-6-astra the same.
	VendorCodex: {
		{ID: "gpt-6.3-astra", Maker: "openai", Efforts: allFive, ContextWindow: 872000, tier: 3, reason: ReasonBoard},
		{ID: "gpt-6-astra", Maker: "openai", Efforts: allFive, ContextWindow: 872000, tier: 3, reason: ReasonBoard},
		{ID: "gpt-6.1-sol", Maker: "openai", Efforts: allFive, ContextWindow: 872000, tier: 3, reason: ReasonBoard},
		{ID: "gpt-6-luna", Maker: "openai", Efforts: allFive, ContextWindow: 872000, tier: 1, reason: ReasonBoard},
	},
}

// Alias is a name a harness documents for whichever model it points to now.
type Alias struct {
	Name string `json:"name"`
	// Means are the exact IDs of saasy's list it could mean; none for an
	// alias saasy cannot read as any listed model, and Why then says what it
	// is instead.
	Means []string `json:"means,omitempty"`
	Why   string   `json:"why,omitempty"`
}

// The two kinds of alias that mean no listed model.
const (
	aliasAccounts = "the account's own choice of model, which saasy cannot know"
	aliasOlder    = "the API's name for a model before 4.6, which saasy's list leaves out, so that it means none of the list's"
)

// Aliases are the aliases each harness documents, each refused by name: an
// alias moves to the vendor's next model by itself, so a row keyed by one
// pools two models. Claude Code's own, its default the account's own choice,
// and the API's names for its models before 4.6, which the list leaves out
// (no effort in Claude Code, and near retirement); Codex documents none. An
// alias means every listed model it can resolve to, by the vendor's pages, on
// every Claude Code version saasy has been tested on: fable's claude-fable-5
// among them, the model it gives in a Claude apps gateway session.
var Aliases = map[string][]Alias{
	VendorClaudeCode: {
		{Name: "default", Why: aliasAccounts},
		{Name: "best", Means: []string{"claude-fable-5-1", "claude-opus-5-5", "claude-opus-5-6"}},
		{Name: "fable", Means: []string{"claude-fable-5", "claude-fable-5-1", "claude-fable-5-2"}},
		{Name: "opus", Means: []string{"claude-opus-5-5", "claude-opus-5-6"}},
		{Name: "sonnet", Means: []string{"claude-sonnet-5-5"}},
		{Name: "haiku", Means: []string{"claude-haiku-5-5"}},
		{Name: "opusplan", Means: []string{"claude-opus-5-5", "claude-opus-5-6", "claude-sonnet-5-5"}},
		{Name: "sonnet[1m]", Means: []string{"claude-sonnet-5-5"}},
		{Name: "opus[1m]", Means: []string{"claude-opus-5-5", "claude-opus-5-6"}},
		{Name: "claude-opus-4-5", Why: aliasOlder},
		{Name: "claude-haiku-4-5", Why: aliasOlder},
		{Name: "claude-sonnet-4-5", Why: aliasOlder},
	},
	VendorCodex: {},
}

// startingResults holds results and estimates for individual keys. Other
// keys use their model's estimate or inherit a tier through Model.from.
var startingResults = map[string]struct {
	tier   int
	reason string
}{
	"builder;code;claudecode;claude-opus-5-5;xhigh":     {5, ReasonResults},
	"inspector;review;claudecode;claude-opus-5-5;max":   {5, ReasonResults},
	"inspector;review;claudecode;claude-opus-5-5;xhigh": {5, ReasonResults},
	"inspector;review;claudecode;claude-opus-5-5;high":  {4, ReasonResults},
	"inspector;review;claudecode;claude-fable-5-1;high": {4, ReasonResults},
	"inspector;review;codex;gpt-6-astra;max":            {3, ReasonResults},
	"architect;design;claudecode;claude-opus-5-5;xhigh": {5, ReasonResults},
	"builder;code;codex;gpt-6-astra;max":                {3, ReasonChief},
	"builder;code;claudecode;claude-opus-5-5;high":      {4, ReasonEarly},
	"builder;code;codex;gpt-6.3-astra;high":             {4, ReasonEarly},
	"builder;code;codex;gpt-6.3-astra;xhigh":            {5, ReasonEarly},
	"inspector;review;codex;gpt-6.3-astra;high":         {4, ReasonEarly},
	"inspector;review;codex;gpt-6.3-astra;xhigh":        {5, ReasonEarly},
	"inspector;review;codex;gpt-6.3-astra;max":          {5, ReasonEarly},
}

// SaasyvilleEntries are the keys a new project's first commit turns on, the
// seven saasy's own results cover, Opus's through its earlier version's.
var SaasyvilleEntries = []string{
	"builder;code;claudecode;claude-opus-5-6;xhigh",
	"inspector;review;claudecode;claude-opus-5-6;max",
	"inspector;review;claudecode;claude-opus-5-6;xhigh",
	"inspector;review;claudecode;claude-opus-5-6;high",
	"inspector;review;claudecode;claude-fable-5-1;high",
	"inspector;review;codex;gpt-6-astra;max",
	"architect;design;claudecode;claude-opus-5-6;xhigh",
}

// The kinds the roles other than the Builder's take (the Builder's are
// KindCode and the rest).
const (
	KindDesign = "design"
	KindReview = "review"
)

// Roles are the roles saasy takes now, in order, and RoleKinds the kinds
// each takes: the one list the roster's check reads.
var (
	Roles     = []string{RoleBuilder, RoleArchitect, RoleInspector}
	RoleKinds = map[string][]string{
		RoleBuilder:   {KindCode, KindIntegration, KindContracts},
		RoleArchitect: {KindDesign},
		RoleInspector: {KindReview},
	}
)

// RolesNotBuilt are the roles saasy plans that no roster may hold until each
// is built; the role at outside services has no name yet, and is refused as
// any other role saasy does not know.
var RolesNotBuilt = []string{"researcher", "wrecker", "surveyor"}

// Key is an entry's key: role, kind, harness, the exact model, and effort.
type Key struct {
	Role    string `json:"role"`
	Kind    string `json:"kind"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
}

// String is the key as it is printed, its five fields after one another with
// a semicolon between: for printing only.
func (k Key) String() string {
	return strings.Join([]string{k.Role, k.Kind, k.Harness, k.Model, k.Effort}, ";")
}

// ParseKey reads a key as String prints it.
func ParseKey(s string) (Key, error) {
	f := strings.Split(s, ";")
	if len(f) != 5 || slices.Contains(f, "") {
		return Key{}, fmt.Errorf("%q is not an entry's key: role;kind;harness;model;effort, such as builder;code;claudecode;claude-opus-5-6;xhigh (quoted, since a shell reads ; itself)", s)
	}
	return Key{Role: f[0], Kind: f[1], Harness: f[2], Model: f[3], Effort: f[4]}, nil
}

// HarnessEfforts are the efforts the harness takes, nil for one saasy does
// not know.
func HarnessEfforts(harness string) []string { return harnessEfforts[harness] }

// ListedModel is the model of the harness's list, by its exact ID with any
// [variant] after it.
func ListedModel(harness, model string) (Model, bool) {
	base, _, _ := strings.Cut(model, "[")
	for _, m := range Models[harness] {
		if m.ID == base {
			return m, true
		}
	}
	return Model{}, false
}

// ContextWindow is the largest context window of the harness's listed model,
// 0 where the list gives none.
func ContextWindow(harness, model string) int {
	m, _ := ListedModel(harness, model)
	return m.ContextWindow
}

// CheckModel refuses a model that is not an ID's shape (ValidModel) or that
// is an alias the harness documents, in any letter case and with any
// [variant] after it, naming it and the exact IDs it could mean; a harness
// saasy does not know is held to every harness's aliases. A model the list
// does not hold is the roster's to judge (a line by = "project").
func CheckModel(harness, model string) error {
	if !ValidModel(model) {
		return fmt.Errorf("model %q is not a model ID (letters, digits, and . _ : - [ ] only, starting with a letter or digit)", model)
	}
	lower := strings.ToLower(model)
	base, _, _ := strings.Cut(lower, "[")
	for _, h := range []string{VendorClaudeCode, VendorCodex} {
		if harness != "" && h != harness && Aliases[harness] != nil {
			continue
		}
		for _, a := range Aliases[h] {
			if lower != a.Name && base != a.Name {
				continue
			}
			if len(a.Means) == 0 {
				return fmt.Errorf("model %q is an alias %s documents, %s: write the exact model ID of the model you mean, one of saasy's list (`saasy roster` prints it)", model, h, a.Why)
			}
			return fmt.Errorf("model %q is an alias %s documents, which moves to its next model by itself: write the exact model ID it means, %s", model, h, strings.Join(a.Means, " or "))
		}
	}
	return nil
}

// CheckEffort refuses an effort the harness does not take, and one the
// model, where the list holds it, lacks.
func CheckEffort(harness, model, effort string) error {
	levels := harnessEfforts[harness]
	if !slices.Contains(levels, effort) {
		return fmt.Errorf("effort %q is not one %s accepts; use one of %s", effort, harness, strings.Join(levels, ", "))
	}
	if m, ok := ListedModel(harness, model); ok && !slices.Contains(m.Efforts, effort) {
		return fmt.Errorf("effort %q is not one %s takes; it takes %s. %s runs a level a model lacks at a lower one without a word, so saasy refuses it", effort, m.ID, strings.Join(m.Efforts, ", "), harness)
	}
	return nil
}

// CheckKey refuses a key whose role, kind, harness, or effort saasy does not
// know, whose role is not built yet, or whose model is an alias or an effort
// the model lacks. Whether the model is listed is the caller's to judge.
func CheckKey(k Key) error {
	kinds, known := RoleKinds[k.Role]
	switch {
	case slices.Contains(RolesNotBuilt, k.Role):
		return fmt.Errorf("role %q is not built yet, and no roster holds it until it is", k.Role)
	case !known:
		return fmt.Errorf("role %q is not one saasy takes; it takes %s", k.Role, strings.Join(Roles, ", "))
	case !slices.Contains(kinds, k.Kind):
		return fmt.Errorf("kind %q is not one the %s takes; it takes %s", k.Kind, k.Role, strings.Join(kinds, ", "))
	case harnessEfforts[k.Harness] == nil:
		return fmt.Errorf("harness %q is not one saasy knows; it is %s or %s", k.Harness, VendorClaudeCode, VendorCodex)
	}
	if err := CheckModel(k.Harness, k.Model); err != nil {
		return err
	}
	return CheckEffort(k.Harness, k.Model, k.Effort)
}

// StartingTier is saasy's starting tier for a key of its list, with its
// reason; ok is false, with no tier and no reason, for a key the list does
// not hold. A key of a model that takes its tiers from another takes the tier
// of that model's key at the same role, kind, and effort, with a reason
// naming that model; where that key has no starting tier, or the models taken
// from run on past the list's length, as a chain that comes back on itself
// does, the key has none either.
func StartingTier(k Key) (tier int, reason string, ok bool) {
	return startingTier(k, len(Models[k.Harness]))
}

// startingTier is StartingTier with at most takes more models to take a tier
// from, so that no chain of them is followed for ever.
func startingTier(k Key, takes int) (tier int, reason string, ok bool) {
	m, listed := ListedModel(k.Harness, k.Model)
	if !listed || m.ID != k.Model || CheckKey(k) != nil {
		return 0, "", false
	}
	if r, ok := startingResults[k.String()]; ok {
		return r.tier, r.reason, true
	}
	if m.from != "" {
		if takes == 0 {
			return 0, "", false
		}
		from := k
		from.Model = m.from
		tier, _, ok = startingTier(from, takes-1)
		if reason = m.taken.reason(m.from); !ok || reason == "" {
			return 0, "", false
		}
		return tier, reason, true
	}
	tier = m.tier
	if k.Effort == "low" || k.Effort == "medium" {
		tier = max(tier-1, 1)
	}
	return tier, m.reason, true
}

// ListedKeys are every key of saasy's list, by role, kind, harness, model,
// and effort in the list's order.
func ListedKeys() []Key {
	var keys []Key
	for _, role := range Roles {
		for _, kind := range RoleKinds[role] {
			for _, harness := range []string{VendorClaudeCode, VendorCodex} {
				for _, m := range Models[harness] {
					for _, effort := range m.Efforts {
						keys = append(keys, Key{Role: role, Kind: kind, Harness: harness, Model: m.ID, Effort: effort})
					}
				}
			}
		}
	}
	return keys
}

// Nearest is the candidate closest to s by edit distance, the first of the
// closest; "" for none.
func Nearest(s string, candidates []string) string {
	best, bestD := "", -1
	for _, c := range candidates {
		if d := distance(s, c); bestD < 0 || d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

// distance is the Levenshtein distance of a and b, by bytes.
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

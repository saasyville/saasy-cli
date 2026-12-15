package config

import (
	"slices"
	"strings"
	"testing"
)

// saasy's model list holds each model with its efforts, maker, and retirement
// date; each alias is refused by name, in any letter case and with any
// [variant], naming the exact IDs it could mean; an effort a model lacks is
// refused for a Builder's table (xhigh on claude-opus-4-6, ultra on
// gpt-6-astra); and the starting tiers and reasons are those below. The
// [architect] table's, a ticket's override's, and an unknown model's rows are
// the charter's test of this name.
func TestSaasysModelListRefusesWhatItDoesNotHold(t *testing.T) {
	five := "low medium high xhigh max"
	for _, m := range []struct{ harness, id, maker, efforts, retires string }{
		{VendorClaudeCode, "claude-fable-5-1", "anthropic", five, "2027-09-01"},
		{VendorClaudeCode, "claude-opus-5-5", "anthropic", five, "2027-09-22"},
		{VendorClaudeCode, "claude-sonnet-5-5", "anthropic", five, "2027-09-28"},
		{VendorClaudeCode, "claude-haiku-5-5", "anthropic", five, "2027-10-07"},
		{VendorClaudeCode, "claude-fable-5", "anthropic", five, "2027-06-09"},
		{VendorClaudeCode, "claude-opus-5", "anthropic", five, "2027-07-24"},
		{VendorClaudeCode, "claude-opus-4-8", "anthropic", five, "2027-05-28"},
		{VendorClaudeCode, "claude-opus-4-7", "anthropic", five, "2027-04-16"},
		{VendorClaudeCode, "claude-sonnet-5", "anthropic", five, "2027-06-30"},
		{VendorClaudeCode, "claude-opus-4-6", "anthropic", "low medium high max", "2027-02-05"},
		{VendorClaudeCode, "claude-sonnet-4-6", "anthropic", "low medium high max", "2027-02-17"},
		{VendorCodex, "gpt-6.3-astra", "openai", five, ""},
		{VendorCodex, "gpt-6-astra", "openai", five, ""},
		{VendorCodex, "gpt-6.1-sol", "openai", five, ""},
		{VendorCodex, "gpt-6-luna", "openai", five, ""},
	} {
		got, ok := ListedModel(m.harness, m.id)
		if !ok || got.Maker != m.maker || strings.Join(got.Efforts, " ") != m.efforts || got.Retires != m.retires {
			t.Errorf("%s %s: %+v, %v", m.harness, m.id, got, ok)
		}
	}
	if n := len(Models[VendorClaudeCode]) + len(Models[VendorCodex]); n != 15 {
		t.Errorf("the list holds %d models, and the rows above 15", n)
	}
	// Codex's models in the order `saasy roster` prints them, gpt-6.3-astra
	// first, each at its largest context window.
	var codex []string
	for _, m := range Models[VendorCodex] {
		codex = append(codex, m.ID)
		if m.ContextWindow != 872000 {
			t.Errorf("%s's context window is %d", m.ID, m.ContextWindow)
		}
	}
	if got := strings.Join(codex, " "); got != "gpt-6.3-astra gpt-6-astra gpt-6.1-sol gpt-6-luna" {
		t.Errorf("Codex's models, in order: %s", got)
	}
	for _, left := range []string{"gpt-6.1-terra", "claude-opus-4-5", "claude-haiku-4-5", "claude-sonnet-4-5"} {
		if _, ok := ListedModel(VendorCodex, left); ok {
			t.Errorf("%s is listed", left)
		}
		if _, ok := ListedModel(VendorClaudeCode, left); ok {
			t.Errorf("%s is listed", left)
		}
	}

	// Each alias, by name, in any letter case and with any [variant], naming
	// what it could mean; Codex documents none. default is the account's own
	// choice, and the names before 4.6 are offered no listed model as their
	// meaning.
	means := map[string]string{
		"default": "", "best": "claude-fable-5-1 or claude-opus-5-5", "fable": "claude-fable-5-1",
		"opus": "claude-opus-5-5", "sonnet": "claude-sonnet-5-5", "haiku": "claude-haiku-5-5", "opusplan": "claude-opus-5-5 or claude-sonnet-5-5",
		"sonnet[1m]": "claude-sonnet-5-5", "opus[1m]": "claude-opus-5-5",
		"claude-opus-4-5": "", "claude-haiku-4-5": "", "claude-sonnet-4-5": "",
	}
	for alias, what := range means {
		for _, written := range []string{alias, strings.ToUpper(alias), alias + "[200k]"} {
			err := CheckModel(VendorClaudeCode, written)
			switch {
			case err == nil || !strings.Contains(err.Error(), `model "`+written+`" is an alias claudecode documents`) || !strings.Contains(err.Error(), "exact model ID"):
				t.Errorf("%s: %v", written, err)
			case what != "" && !strings.HasSuffix(err.Error(), "it means, "+what):
				t.Errorf("%s does not name what it could mean, %s: %v", written, what, err)
			case alias == "default" && (!strings.Contains(err.Error(), "the account's own choice of model, which saasy cannot know") || strings.Contains(err.Error(), "claude-opus-5-5")):
				t.Errorf("default is not said to be the account's own choice: %v", err)
			case what == "" && alias != "default" && (!strings.Contains(err.Error(), "a model before 4.6, which saasy's list leaves out") || strings.Contains(err.Error(), "claude-opus-4-6")):
				t.Errorf("%s is not said to be a model the list leaves out, with no listed model as its meaning: %v", written, err)
			}
		}
		if err := (Builders{"api": {Remote: "git@example.invalid:org/api.git", Harness: VendorClaudeCode, Model: alias, Effort: "high"}}).Validate(); err == nil || !strings.Contains(err.Error(), "is an alias") {
			t.Errorf("a Builder's table naming %s: %v", alias, err)
		}
	}
	if len(Aliases[VendorClaudeCode]) != len(means) || len(Aliases[VendorCodex]) != 0 {
		t.Errorf("the aliases: %+v", Aliases)
	}
	for _, exact := range []string{"claude-opus-5-5", "claude-opus-5-5[1m]", "claude-opus-4-6", "gpt-6-astra"} {
		if err := CheckModel(VendorClaudeCode, exact); err != nil {
			t.Errorf("%s: %v", exact, err)
		}
	}

	// An effort a model lacks, for a Builder's table: the harness would run
	// a lower one without a word.
	for _, c := range []struct{ harness, model, effort, want string }{
		{VendorClaudeCode, "claude-opus-4-6", "xhigh", `effort "xhigh" is not one claude-opus-4-6 takes; it takes low, medium, high, max`},
		{VendorClaudeCode, "claude-sonnet-4-6", "xhigh", `effort "xhigh" is not one claude-sonnet-4-6 takes`},
		{VendorCodex, "gpt-6-astra", "ultra", `effort "ultra" is not one codex accepts; use one of low, medium, high, xhigh, max`},
	} {
		b := Builder{Remote: "git@example.invalid:org/api.git", Harness: c.harness, Model: c.model, Effort: c.effort, Account: "plan"}
		if err := (Builders{"api": b}).Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s at %s: %v", c.model, c.effort, err)
		}
		b.Effort = "max"
		if err := (Builders{"api": b}).Validate(); err != nil {
			t.Errorf("%s at max: %v", c.model, err)
		}
	}

	// The starting tiers: our results, our own estimate, and every other
	// key an estimate, none above 3, one lower at low and medium, never below
	// 1, the same for every role and kind.
	key := func(s string) Key {
		k, err := ParseKey(s)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	for s, want := range map[string]struct {
		tier   int
		reason string
	}{
		"builder;code;claudecode;claude-opus-5-5;xhigh":       {5, ReasonResults},
		"inspector;review;claudecode;claude-opus-5-5;max":     {5, ReasonResults},
		"inspector;review;claudecode;claude-opus-5-5;xhigh":   {5, ReasonResults},
		"inspector;review;claudecode;claude-opus-5-5;high":    {4, ReasonResults},
		"inspector;review;claudecode;claude-fable-5-1;high":   {4, ReasonResults},
		"inspector;review;codex;gpt-6-astra;max":              {3, ReasonResults},
		"architect;design;claudecode;claude-opus-5-5;xhigh":   {5, ReasonResults},
		"builder;code;codex;gpt-6-astra;max":                  {3, "our estimate, no results yet"},
		"builder;code;claudecode;claude-opus-5-5;max":         {3, "our estimate from Terminal-Bench 4.0, no results yet"},
		"builder;integration;claudecode;claude-opus-5-5;high": {3, ReasonBoard},
		"architect;design;claudecode;claude-opus-5-5;high":    {3, ReasonBoard},
		"builder;code;claudecode;claude-sonnet-5-5;medium":    {2, ReasonBoard},
		"builder;code;claudecode;claude-fable-5-1;low":        {2, ReasonBoard},
		"builder;contracts;codex;gpt-6.1-sol;xhigh":           {3, ReasonBoard},
		"builder;code;codex;gpt-6-astra;low":                  {2, ReasonBoard},
		"builder;code;codex;gpt-6.3-astra;max":                {3, ReasonBoard},
		"builder;code;codex;gpt-6.3-astra;low":                {2, ReasonBoard},
		"inspector;review;codex;gpt-6.3-astra;max":            {3, ReasonBoard},
		"inspector;review;codex;gpt-6.3-astra;medium":         {2, ReasonBoard},
		"builder;code;claudecode;claude-haiku-5-5;high":       {2, "our estimate, no results yet"},
		"builder;code;claudecode;claude-haiku-5-5;low":        {1, ReasonEstimate},
		"inspector;review;claudecode;claude-opus-4-6;max":     {2, ReasonEstimate},
		"builder;code;claudecode;claude-sonnet-4-6;medium":    {1, ReasonEstimate},
		"builder;code;codex;gpt-6-luna;low":                   {1, ReasonBoard},
		"builder;code;codex;gpt-6-luna;max":                   {1, ReasonBoard},
		"inspector;review;codex;gpt-6-luna;medium":            {1, ReasonBoard},
	} {
		if tier, reason, ok := StartingTier(key(s)); !ok || tier != want.tier || reason != want.reason {
			t.Errorf("%s: tier %d (%s), %v; want %d (%s)", s, tier, reason, ok, want.tier, want.reason)
		}
	}
	keys := ListedKeys()
	for _, k := range keys {
		tier, _, ok := StartingTier(k)
		_, results := startingResults[k.String()]
		if !ok || tier < 1 || tier > 3 && !results {
			t.Errorf("%s: tier %d, %v", k, tier, ok)
		}
	}
	// 5 roles and kinds, each over 9 models at five efforts, 2 at four, and 4
	// of Codex's at five.
	if len(keys) != 5*(9*5+2*4+4*5) {
		t.Errorf("saasy's list holds %d keys", len(keys))
	}
	// No key of gpt-6.3-astra is of our results or our own estimate, nor
	// among a first commit's entries: each takes the model's tier.
	for _, k := range keys {
		if _, results := startingResults[k.String()]; k.Model == "gpt-6.3-astra" && (results || slices.Contains(SaasyvilleEntries, k.String())) {
			t.Errorf("%s has a starting tier of its own", k)
		}
	}
	if len(startingResults) != 8 {
		t.Errorf("our results and our own estimate hold %d keys", len(startingResults))
	}
	for _, s := range []string{"builder;code;claudecode;claude-opus-4-6;xhigh", "builder;code;codex;gpt-6-astra;ultra", "builder;design;claudecode;claude-opus-5-5;high", "builder;code;codex;claude-opus-5-5;high", "researcher;code;claudecode;claude-opus-5-5;high", "builder;code;claudecode;opus;high"} {
		if tier, _, ok := StartingTier(key(s)); ok {
			t.Errorf("%s has a starting tier, %d", s, tier)
		}
	}
	for _, s := range SaasyvilleEntries {
		if tier, reason, ok := StartingTier(key(s)); !ok || reason != ReasonResults || tier < 3 {
			t.Errorf("a first commit's entry %s: %d %s %v", s, tier, reason, ok)
		}
	}
	if len(SaasyvilleEntries) != 7 {
		t.Errorf("a first commit turns on %d entries", len(SaasyvilleEntries))
	}
	if _, err := ParseKey("builder;code;claudecode;claude-opus-5-5"); err == nil || !strings.Contains(err.Error(), "role;kind;harness;model;effort") {
		t.Errorf("a key of four fields: %v", err)
	}
}

// Every starting tier's reason, the results' and each estimate's, is saasy's
// own: `saasy roster` prints it beside the tier, and a key with no results
// reads as an estimate of saasy's, never a person's.
func TestEveryStartingReasonIsSaasysOwn(t *testing.T) {
	for _, k := range ListedKeys() {
		if _, reason, ok := StartingTier(k); !ok || !strings.HasPrefix(reason, "our ") || strings.Contains(reason, "Chief") {
			t.Errorf("%s: the reason %q, %v", k, reason, ok)
		}
	}
}

// Each listed model's starting tier at high, for a key our results do not
// hold, is pinned with its reason, one row a model: 3 by Terminal-Bench 4.0
// for six, 1 for gpt-6-luna, and 2 by our estimate for the other eight; at
// medium and low it is one lower, never below 1.
func TestEachListedModelsStartingTierIsPinned(t *testing.T) {
	const board, estimate = "our estimate from Terminal-Bench 4.0, no results yet", "our estimate, no results yet"
	// Each model's tier at high, then at medium and low.
	rows := []struct {
		harness, model string
		high, lower    int
		reason         string
	}{
		{VendorClaudeCode, "claude-fable-5-1", 3, 2, board},
		{VendorClaudeCode, "claude-opus-5-5", 3, 2, board},
		{VendorClaudeCode, "claude-sonnet-5-5", 3, 2, board},
		{VendorCodex, "gpt-6.3-astra", 3, 2, board},
		{VendorCodex, "gpt-6-astra", 3, 2, board},
		{VendorCodex, "gpt-6.1-sol", 3, 2, board},
		{VendorCodex, "gpt-6-luna", 1, 1, board},
		{VendorClaudeCode, "claude-haiku-5-5", 2, 1, estimate},
		{VendorClaudeCode, "claude-fable-5", 2, 1, estimate},
		{VendorClaudeCode, "claude-opus-5", 2, 1, estimate},
		{VendorClaudeCode, "claude-opus-4-8", 2, 1, estimate},
		{VendorClaudeCode, "claude-opus-4-7", 2, 1, estimate},
		{VendorClaudeCode, "claude-sonnet-5", 2, 1, estimate},
		{VendorClaudeCode, "claude-opus-4-6", 2, 1, estimate},
		{VendorClaudeCode, "claude-sonnet-4-6", 2, 1, estimate},
	}
	if n := len(Models[VendorClaudeCode]) + len(Models[VendorCodex]); n != len(rows) {
		t.Errorf("saasy's list holds %d models, and %d are pinned", n, len(rows))
	}
	for _, row := range rows {
		for effort, want := range map[string]int{"high": row.high, "medium": row.lower, "low": row.lower} {
			k := Key{Role: RoleBuilder, Kind: KindCode, Harness: row.harness, Model: row.model, Effort: effort}
			if tier, reason, ok := StartingTier(k); !ok || tier != want || reason != row.reason {
				t.Errorf("%s: tier %d (%s), %v; want %d (%s)", k, tier, reason, ok, want, row.reason)
			}
		}
	}
}

// saasy's tag list holds each word in one group, no word or alias twice; an
// alias is written as its word; a word outside the format, or more than 10,
// is refused; the nearest listed word is suggested; a project's own word is
// taken and one already saasy's refused. `saasy tags` is the charter's test
// of this name.
func TestSaasysTagListIsCheckedAndPrinted(t *testing.T) {
	seen := map[string]string{}
	count := map[string]int{}
	for _, g := range TagGroups {
		for _, w := range Tags[g] {
			count[g]++
			for _, s := range append([]string{w.Word}, w.Aliases...) {
				if other, twice := seen[s]; twice {
					t.Errorf("%s stands twice, in %s and in %s", s, other, g)
				}
				seen[s] = g
				if !ValidTag(s) {
					t.Errorf("%s is not in the tags' format", s)
				}
			}
		}
	}
	if count[TagLanguage] != 22 || count[TagArea] != 17 || count[TagTask] != 11 {
		t.Errorf("the groups' sizes: %v", count)
	}
	for word, group := range map[string]string{"go": TagLanguage, "objective-c": TagLanguage, "hcl": TagLanguage, "systems": TagArea, "infrastructure-as-code": TagArea, "bug-fix": TagTask, "revert": TagTask} {
		if w, g, ok := SaasysTag(word); !ok || w != word || g != group {
			t.Errorf("%s: %s in %s, %v", word, w, g, ok)
		}
	}
	if _, _, ok := SaasysTag("node"); ok {
		t.Error("node, which the two sources give different meanings, is listed")
	}

	own := ProjectTags{Area: []string{"embedded"}, Language: []string{"zig"}}
	if err := own.Check(); err != nil {
		t.Fatalf("a project's own words: %v", err)
	}
	got, err := own.Canonical([]string{"golang", "fix", "cli", "embedded", "terraform", "php-74", "testing", "feat"})
	if want := []string{"go", "bug-fix", "cli", "embedded", "hcl", "php", "test", "feature"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("aliases written as their words: %q, %v; want %q", got, err, want)
	}
	for name, c := range map[string]struct {
		tags []string
		want string
	}{
		"a capital letter":   {[]string{"Go"}, `tag "Go" is not a tag: lowercase letters, digits, and hyphens, at most 50 characters`},
		"a space":            {[]string{"bug fix"}, `tag "bug fix" is not a tag`},
		"a hyphen first":     {[]string{"-go"}, `tag "-go" is not a tag`},
		"51 characters":      {[]string{strings.Repeat("a", 51)}, "is not a tag"},
		"more than 10":       {[]string{"go", "cli", "web", "api", "test", "docs", "ci", "perf", "build", "chore", "style"}, "tags names 11 tags, and a row carries at most 10"},
		"a word of neither":  {[]string{"golnag"}, `tag "golnag" is neither saasy's (` + "`saasy tags`" + ` lists them) nor the project's own ([tags] in charter.toml); the nearest listed is "go"`},
		"near an alias":      {[]string{"refactorin"}, `the nearest listed is "refactor"`},
		"near the project's": {[]string{"embeded"}, `the nearest listed is "embedded"`},
		"one word twice":     {[]string{"go", "golang"}, `tags names go twice, as "golang"`},
	} {
		if _, err := own.Canonical(c.tags); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
	if got, err := own.Canonical(make([]string, 0)); err != nil || len(got) != 0 {
		t.Errorf("no tags: %v, %v", got, err)
	}
	for name, c := range map[string]struct {
		own  ProjectTags
		want string
	}{
		"saasy's word":     {ProjectTags{Language: []string{"go"}}, `[tags] language: "go" is saasy's own, in its language group`},
		"saasy's alias":    {ProjectTags{Area: []string{"golang"}}, `[tags] area: "golang" is saasy's own, an alias of go in its language group`},
		"a word not a tag": {ProjectTags{Task: []string{"Spike"}}, `[tags] task: "Spike" is not a tag`},
		"one word in two":  {ProjectTags{Area: []string{"embedded"}, Task: []string{"embedded"}}, `[tags] declares "embedded" twice`},
	} {
		if err := c.own.Check(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
}

// Every account's secret is one a start takes out and reads, whatever its
// server, an openai api_key account's among them. The commands' halves are
// run's, daemon's, review's, and architect's tests of this name.
func TestNoProgramSaasyStartsHoldsAnAccountsSecret(t *testing.T) {
	cfg := Default()
	cfg.Accounts = Accounts{
		ServerAnthropic: {"team": {Kind: AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}, "again": {Kind: AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}, "plan": {Kind: AccountSubscription}},
		ServerOpenAI:    {"okey": {Kind: AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}},
	}
	if got := strings.Join(cfg.AccountSecrets(), " "); got != "TEAM_CLAUDE_KEY TEAM_OPENAI_KEY" {
		t.Errorf("the secrets taken out and read: %s", got)
	}
}

package config

import (
	"slices"
	"strings"
	"testing"
)

// saasy's model list holds each model with its efforts, maker, and retirement
// date, claude-fable-5-2 and claude-opus-5-6 each just before its earlier
// version, and no Sonnet 5.6; each alias is refused by name, in any letter
// case and with any [variant], naming the exact IDs it could mean, and holds
// those IDs and its reason in its own row; an effort a model lacks is
// refused for a Builder's table (xhigh on claude-opus-4-6, ultra on
// gpt-6-astra); and the starting tiers and reasons are those below. The
// [architect] table's, a ticket's override's, and an unknown model's rows are
// the charter's test of this name.
func TestSaasysModelListRefusesWhatItDoesNotHold(t *testing.T) {
	five := "low medium high xhigh max"
	for _, m := range []struct{ harness, id, maker, efforts, retires string }{
		{VendorClaudeCode, "claude-fable-5-2", "anthropic", five, "2027-11-09"},
		{VendorClaudeCode, "claude-fable-5-1", "anthropic", five, "2027-09-01"},
		{VendorClaudeCode, "claude-opus-5-6", "anthropic", five, "2027-12-21"},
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
	if n := len(Models[VendorClaudeCode]) + len(Models[VendorCodex]); n != 17 {
		t.Errorf("the list holds %d models, and the rows above 17", n)
	}
	// Claude Code's models in the order `saasy roster` prints them,
	// claude-fable-5-2 and claude-opus-5-6 each just before its earlier
	// version.
	var claude []string
	for _, m := range Models[VendorClaudeCode] {
		claude = append(claude, m.ID)
	}
	if got := strings.Join(claude, " "); got != "claude-fable-5-2 claude-fable-5-1 claude-opus-5-6 claude-opus-5-5 claude-sonnet-5-5 claude-haiku-5-5 claude-fable-5 claude-opus-5 claude-opus-4-8 claude-opus-4-7 claude-sonnet-5 claude-opus-4-6 claude-sonnet-4-6" {
		t.Errorf("Claude Code's models, in order: %s", got)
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
	for _, left := range []string{"gpt-6.1-terra", "claude-opus-4-5", "claude-haiku-4-5", "claude-sonnet-4-5", "claude-sonnet-5-6"} {
		if _, ok := ListedModel(VendorCodex, left); ok {
			t.Errorf("%s is listed", left)
		}
		if _, ok := ListedModel(VendorClaudeCode, left); ok {
			t.Errorf("%s is listed", left)
		}
	}

	// Each alias, by name, in any letter case and with any [variant], naming
	// the models it could mean on every Claude Code version saasy has been
	// tested on, fable's Fable 5 in a Claude apps gateway session among them;
	// Codex documents none. default is the account's own choice, and the names
	// before 4.6 are offered no listed model as their meaning.
	means := map[string]string{
		"default": "", "best": "claude-fable-5-1 or claude-opus-5-5 or claude-opus-5-6", "fable": "claude-fable-5 or claude-fable-5-1 or claude-fable-5-2",
		"opus": "claude-opus-5-5 or claude-opus-5-6", "sonnet": "claude-sonnet-5-5", "haiku": "claude-haiku-5-5", "opusplan": "claude-opus-5-5 or claude-opus-5-6 or claude-sonnet-5-5",
		"sonnet[1m]": "claude-sonnet-5-5", "opus[1m]": "claude-opus-5-5 or claude-opus-5-6",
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
	// Each alias's own row, by its name: exactly what it means, and why it
	// means none where it means none. A refusal alone cannot show it, since
	// CheckModel matches a name's part before its [variant] too, and opus
	// and sonnet stand before opus[1m] and sonnet[1m].
	for _, a := range Aliases[VendorClaudeCode] {
		what, listed := means[a.Name]
		why := ""
		switch {
		case a.Name == "default":
			why = aliasAccounts
		case what == "":
			why = aliasOlder
		}
		if !listed || strings.Join(a.Means, " or ") != what || a.Why != why {
			t.Errorf("the alias %s's row: %+v", a.Name, a)
		}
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

	// A key can have its own results or estimate. A model's estimate is
	// at most 3 for every role and kind, one lower at low and medium and
	// never below 1. A key of claude-opus-5-6 or claude-fable-5-2 takes
	// the tier of the key it comes from
	// (TestEveryKeyOfOpus56AndFable52StartsAtTheKeyItComesFrom).
	key := func(s string) Key {
		k, err := ParseKey(s)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	const early = "our estimate, early results"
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
		"builder;code;claudecode;claude-opus-5-5;high":        {4, early},
		"builder;integration;claudecode;claude-opus-5-5;high": {3, ReasonBoard},
		"architect;design;claudecode;claude-opus-5-5;high":    {3, ReasonBoard},
		"builder;code;claudecode;claude-sonnet-5-5;medium":    {2, ReasonBoard},
		"builder;code;claudecode;claude-fable-5-1;low":        {2, ReasonBoard},
		"builder;contracts;codex;gpt-6.1-sol;xhigh":           {3, ReasonBoard},
		"builder;code;codex;gpt-6-astra;low":                  {2, ReasonBoard},
		"builder;code;codex;gpt-6.3-astra;max":                {3, ReasonBoard},
		"builder;code;codex;gpt-6.3-astra;xhigh":              {5, early},
		"builder;code;codex;gpt-6.3-astra;high":               {4, early},
		"builder;code;codex;gpt-6.3-astra;low":                {2, ReasonBoard},
		"builder;integration;codex;gpt-6.3-astra;high":        {3, ReasonBoard},
		"inspector;review;codex;gpt-6.3-astra;max":            {5, early},
		"inspector;review;codex;gpt-6.3-astra;xhigh":          {5, early},
		"inspector;review;codex;gpt-6.3-astra;high":           {4, early},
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
	// Each model's chain of the models it takes its tiers through ends at
	// one with tiers of its own.
	for harness, models := range Models {
		for _, m := range models {
			if chain, ends := takenThrough(harness, m.ID); !ends {
				t.Errorf("%s takes its tiers through %s, a chain that does not end", m.ID, strings.Join(chain, ", "))
			}
		}
	}
	// None above 3 but a key of our results or our own estimate, or one whose
	// tier is taken, through each model it comes from, from such a key.
	comesFrom := func(k Key) Key {
		chain, _ := takenThrough(k.Harness, k.Model)
		k.Model = chain[len(chain)-1]
		return k
	}
	keys := ListedKeys()
	for _, k := range keys {
		tier, _, ok := StartingTier(k)
		_, results := startingResults[comesFrom(k).String()]
		if !ok || tier < 1 || tier > 3 && !results {
			t.Errorf("%s: tier %d, %v", k, tier, ok)
		}
	}
	// 5 roles and kinds, each over 11 models at five efforts, 2 at four, and
	// 4 of Codex's at five.
	if len(keys) != 5*(11*5+2*4+4*5) {
		t.Errorf("saasy's list holds %d keys", len(keys))
	}
	// Only the five gpt-6.3-astra keys with early results have their own tiers.
	// A first commit leaves every gpt-6.3-astra key off.
	for _, k := range keys {
		if k.Model != "gpt-6.3-astra" {
			continue
		}
		s := k.String()
		if slices.Contains(SaasyvilleEntries, s) {
			t.Errorf("a first commit turns on %s", s)
		}
		highOrXhigh := k.Effort == "high" || k.Effort == "xhigh"
		wantOwn := k.Role == RoleBuilder && k.Kind == KindCode && highOrXhigh ||
			k.Role == RoleInspector && k.Kind == KindReview && (highOrXhigh || k.Effort == "max")
		if _, own := startingResults[s]; own != wantOwn {
			t.Errorf("startingResults contains %s = %v, want %v", s, own, wantOwn)
		}
		if wantOwn {
			continue
		}
		want := 3
		if k.Effort == "low" || k.Effort == "medium" {
			want = 2
		}
		if tier, reason, ok := StartingTier(k); !ok || tier != want || reason != ReasonBoard {
			t.Errorf("%s: tier %d (%s), %v, want %d (%s)", s, tier, reason, ok, want, ReasonBoard)
		}
	}
	if len(startingResults) != 14 {
		t.Errorf("our results and estimates hold %d keys, want 14", len(startingResults))
	}
	for _, s := range []string{"builder;code;claudecode;claude-opus-4-6;xhigh", "builder;code;codex;gpt-6-astra;ultra", "builder;design;claudecode;claude-opus-5-5;high", "builder;code;codex;claude-opus-5-5;high", "researcher;code;claudecode;claude-opus-5-5;high", "builder;code;claudecode;opus;high"} {
		if tier, _, ok := StartingTier(key(s)); ok {
			t.Errorf("%s has a starting tier, %d", s, tier)
		}
	}
	// A first commit's entries each start at a tier of our results, 3 or
	// above: their own, or their earlier version's, whose tier they take.
	for _, s := range SaasyvilleEntries {
		k := key(s)
		tier, reason, ok := StartingTier(k)
		results := reason == ReasonResults
		if m, _ := ListedModel(k.Harness, k.Model); !results && m.taken == laterVersion {
			earlier := k
			earlier.Model = m.from
			was, why, _ := StartingTier(earlier)
			results = reason == laterVersion.reason(m.from) && why == ReasonResults && was == tier
		}
		if !ok || !results || tier < 3 {
			t.Errorf("a first commit's entry %s: %d %s %v", s, tier, reason, ok)
		}
	}
	if len(SaasyvilleEntries) != 7 {
		t.Errorf("a first commit turns on %d entries", len(SaasyvilleEntries))
	}
	// Opus's on claude-opus-5-6, Fable's and Astra's as they were.
	if want := []string{
		"builder;code;claudecode;claude-opus-5-6;xhigh",
		"inspector;review;claudecode;claude-opus-5-6;max",
		"inspector;review;claudecode;claude-opus-5-6;xhigh",
		"inspector;review;claudecode;claude-opus-5-6;high",
		"inspector;review;claudecode;claude-fable-5-1;high",
		"inspector;review;codex;gpt-6-astra;max",
		"architect;design;claudecode;claude-opus-5-6;xhigh",
	}; !slices.Equal(SaasyvilleEntries, want) {
		t.Errorf("a first commit turns on %q", SaasyvilleEntries)
	}
	if _, err := ParseKey("builder;code;claudecode;claude-opus-5-5"); err == nil || !strings.Contains(err.Error(), "role;kind;harness;model;effort") {
		t.Errorf("a key of four fields: %v", err)
	}
}

// Every key of claude-opus-5-6 starts at its claude-opus-5-5 twin's tier, and
// every key of claude-fable-5-2 at its claude-opus-5-6 counterpart's, effort
// for effort. Each reason names the source model and the counterpart's
// reason says it is an educated guess. No key of either has a tier of its
// own. The examples cover Opus 5.5's results, its estimate from early
// results, and its model tier.
func TestEveryKeyOfOpus56AndFable52StartsAtTheKeyItComesFrom(t *testing.T) {
	for model, from := range map[string]struct{ model, reason string }{
		"claude-opus-5-6":  {"claude-opus-5-5", laterVersion.reason("claude-opus-5-5")},
		"claude-fable-5-2": {"claude-opus-5-6", counterpart.reason("claude-opus-5-6")},
	} {
		n := 0
		for _, k := range ListedKeys() {
			if k.Model != model {
				continue
			}
			n++
			twin := k
			twin.Model = from.model
			want, _, _ := StartingTier(twin)
			if tier, reason, ok := StartingTier(k); !ok || tier != want || reason != from.reason {
				t.Errorf("%s: tier %d (%s), %v; want %d (%s), %s's", k, tier, reason, ok, want, from.reason, twin)
			}
			if _, own := startingResults[k.String()]; own {
				t.Errorf("%s has a starting tier of its own", k)
			}
		}
		// 5 roles and kinds at five efforts.
		if n != 5*5 {
			t.Errorf("%s has %d keys", model, n)
		}
	}
	for _, model := range []string{"claude-opus-5-6", "claude-fable-5-2"} {
		for s, want := range map[string]int{
			"builder;code;claudecode;<model>;xhigh":      5,
			"inspector;review;claudecode;<model>;max":    5,
			"inspector;review;claudecode;<model>;xhigh":  5,
			"inspector;review;claudecode;<model>;high":   4,
			"architect;design;claudecode;<model>;xhigh":  5,
			"builder;code;claudecode;<model>;high":       4,
			"inspector;review;claudecode;<model>;medium": 2,
		} {
			k, err := ParseKey(strings.Replace(s, "<model>", model, 1))
			if err != nil {
				t.Fatal(err)
			}
			if tier, _, ok := StartingTier(k); !ok || tier != want {
				t.Errorf("%s: tier %d, %v; want %d", k, tier, ok, want)
			}
		}
	}
	// claude-fable-5-1's key of our results keeps its tier.
	if tier, reason, ok := StartingTier(Key{Role: RoleInspector, Kind: KindReview, Harness: VendorClaudeCode, Model: "claude-fable-5-1", Effort: "high"}); !ok || tier != 4 || reason != ReasonResults {
		t.Errorf("claude-fable-5-1 at high: tier %d (%s), %v", tier, reason, ok)
	}
}

// The words of each way a model takes its tiers from another's begin as every
// starting reason does, name the model, and say how: an earlier version's, or
// a counterpart's by our educated guess.
func TestEachWayATierIsTakenSaysItAndNamesTheModel(t *testing.T) {
	for how, says := range map[taking][]string{
		laterVersion: {"earlier version"},
		counterpart:  {"educated guess", "counterpart"},
	} {
		reason := how.reason("claude-example-1")
		if !strings.HasPrefix(reason, "our ") || !strings.HasSuffix(reason, ", claude-example-1") {
			t.Errorf("%d: %q", how, reason)
		}
		for _, s := range says {
			if !strings.Contains(reason, s) {
				t.Errorf("%d: %q does not say %q", how, reason, s)
			}
		}
	}
	// Every model that takes its tiers from another names a listed model of
	// its harness, which takes every effort it does, in one of the ways above.
	for harness, models := range Models {
		for _, m := range models {
			if m.from == "" {
				continue
			}
			from, listed := ListedModel(harness, m.from)
			if !listed || m.taken.reason(m.from) == "" {
				t.Errorf("%s takes its tiers from %s, %v, by %d", m.ID, m.from, listed, m.taken)
			}
			for _, e := range m.Efforts {
				if !slices.Contains(from.Efforts, e) {
					t.Errorf("%s takes %s, and %s does not", m.ID, e, m.from)
				}
			}
		}
	}
}

// takenThrough is the chain of models a model's keys take their starting
// tiers through, the model first, and whether it ends at a listed model with
// tiers of its own; where it names a model the list does not hold, names one
// twice, or runs longer than its harness's list, it is the chain as far as it
// was walked, and false.
func takenThrough(harness, model string) ([]string, bool) {
	chain := []string{model}
	for range Models[harness] {
		m, listed := ListedModel(harness, model)
		if !listed {
			return chain, false
		}
		if m.from == "" {
			return chain, true
		}
		model = m.from
		chain = append(chain, model)
		if slices.Contains(chain[:len(chain)-1], model) {
			return chain, false
		}
	}
	return chain, false
}

// A key whose model takes its tiers through a chain that comes back on
// itself, or from a model the list does not hold, that lacks the key's
// effort, or by no way saasy names, has no starting tier and no reason, the
// chain followed no further than the list is long, and the list's test's walk
// of a chain (takenThrough) says the loops and the model not held do not end;
// and a chain of two takes that ends gives the tier at its end, with the
// reason of the first take.
func TestATakenTierWhoseChainBreaksHasNoTierAndNoReason(t *testing.T) {
	was := Models[VendorClaudeCode]
	t.Cleanup(func() { Models[VendorClaudeCode] = was })
	k := Key{Role: RoleBuilder, Kind: KindCode, Harness: VendorClaudeCode, Model: "claude-example-3", Effort: "xhigh"}
	for name, c := range map[string]struct {
		list []Model
		ends bool
	}{
		"a loop of two": {[]Model{
			{ID: "claude-example-3", Efforts: allFive, from: "claude-example-2", taken: laterVersion},
			{ID: "claude-example-2", Efforts: allFive, from: "claude-example-3", taken: counterpart},
		}, false},
		"a model that takes from itself": {[]Model{
			{ID: "claude-example-3", Efforts: allFive, from: "claude-example-3", taken: laterVersion},
		}, false},
		"a loop the chain runs into": {[]Model{
			{ID: "claude-example-3", Efforts: allFive, from: "claude-example-2", taken: laterVersion},
			{ID: "claude-example-2", Efforts: allFive, from: "claude-example-1", taken: laterVersion},
			{ID: "claude-example-1", Efforts: allFive, from: "claude-example-2", taken: laterVersion},
		}, false},
		"a model the list does not hold": {[]Model{
			{ID: "claude-example-3", Efforts: allFive, from: "claude-example-1", taken: laterVersion},
		}, false},
		"a model that lacks the effort": {[]Model{
			{ID: "claude-example-3", Efforts: allFive, from: "claude-example-1", taken: laterVersion},
			{ID: "claude-example-1", Efforts: noXhigh, tier: 3, reason: ReasonEstimate},
		}, true},
		"a take by no way saasy names": {[]Model{
			{ID: "claude-example-3", Efforts: allFive, from: "claude-example-1"},
			{ID: "claude-example-1", Efforts: allFive, tier: 3, reason: ReasonEstimate},
		}, true},
	} {
		Models[VendorClaudeCode] = c.list
		if tier, reason, ok := StartingTier(k); ok || tier != 0 || reason != "" {
			t.Errorf("%s: tier %d (%q), %v", name, tier, reason, ok)
		}
		if chain, ends := takenThrough(VendorClaudeCode, k.Model); ends != c.ends {
			t.Errorf("%s: the chain %s, said to end %v", name, strings.Join(chain, ", "), ends)
		}
	}
	Models[VendorClaudeCode] = []Model{
		{ID: "claude-example-3", Efforts: allFive, from: "claude-example-2", taken: counterpart},
		{ID: "claude-example-2", Efforts: allFive, from: "claude-example-1", taken: laterVersion},
		{ID: "claude-example-1", Efforts: allFive, tier: 3, reason: ReasonEstimate},
	}
	if tier, reason, ok := StartingTier(k); !ok || tier != 3 || reason != counterpart.reason("claude-example-2") {
		t.Errorf("a chain of two takes: tier %d (%q), %v", tier, reason, ok)
	}
}

// Every starting tier's reason is saasy's own, `saasy roster` printing it
// beside the tier, and reads as saasy's, never a person's, whichever it is:
// our results, our estimate, our tier for an earlier version taken by a later
// one, or our educated guess taken from a counterpart.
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
// medium and low it is one lower, never below 1. claude-opus-5-6's and
// claude-fable-5-2's are claude-opus-5-5's, each with a reason naming the
// model it comes from.
func TestEachListedModelsStartingTierIsPinned(t *testing.T) {
	const board, estimate = "our estimate from Terminal-Bench 4.0, no results yet", "our estimate, no results yet"
	earlier, guess := laterVersion.reason("claude-opus-5-5"), counterpart.reason("claude-opus-5-6")
	// Each model's tier at high, then at medium and low.
	rows := []struct {
		harness, model string
		high, lower    int
		reason         string
	}{
		{VendorClaudeCode, "claude-opus-5-6", 3, 2, earlier},
		{VendorClaudeCode, "claude-fable-5-2", 3, 2, guess},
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
			// At high these code keys have or inherit an estimate of their
			// own. Their integration keys still use the model's tier.
			if effort == "high" {
				switch row.model {
				case "claude-opus-5-5", "claude-opus-5-6", "claude-fable-5-2", "gpt-6.3-astra":
					k.Kind = KindIntegration
				}
			}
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

package charter

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// shadowingBuilder is a Builder kept for shadowing on api's repository, named
// as the header names one.
const shadowingBuilder = "[builders.api-claudecode-shadow-1]\nremote = \"git@example.invalid:org/api.git\"\nharness = \"claudecode\"\nmodel = \"claude-opus-5-5\"\neffort = \"high\"\naccount = \"claude\"\nshadow = true\n"

// A Builder's table takes shadow, true or false, false where left out, and
// written back only where set; a value that is no boolean is refused, naming
// the key; and two tables on one repository, one kept for shadowing and one
// not, load, the key being each Builder's own.
func TestABuildersTableTakesShadow(t *testing.T) {
	if parse(t, builderHead).Builders["api"].KeptForShadowing {
		t.Error("a table without the key keeps its Builder for shadowing")
	}
	if parse(t, builderHead+"shadow = false\n").Builders["api"].KeptForShadowing {
		t.Error("shadow = false keeps its Builder for shadowing")
	}
	kept := parse(t, builderHead+"shadow = true\n")
	if !kept.Builders["api"].KeptForShadowing {
		t.Error("shadow = true does not keep its Builder for shadowing")
	}
	if raw, err := kept.Encode(); err != nil || !parse(t, string(raw)).Builders["api"].KeptForShadowing {
		t.Errorf("the key is lost in a round trip: %s, %v", raw, err)
	}
	if raw, _ := parse(t, builderHead+"shadow = false\n").Encode(); strings.Contains(string(raw)[strings.Index(string(raw), "schema_version = 1"):], "shadow =") {
		t.Errorf("a key that is false is written:\n%s", raw)
	}
	for _, value := range []string{`"yes"`, "1", "[true]"} {
		if _, err := Parse([]byte(builderHead + "shadow = " + value + "\n")); err == nil || !strings.Contains(err.Error(), "shadow") {
			t.Errorf("shadow = %s: %v", value, err)
		}
	}
	two := parse(t, head+apiBuilder+shadowingBuilder)
	if two.Builders["api"].KeptForShadowing || !two.Builders["api-claudecode-shadow-1"].KeptForShadowing {
		t.Errorf("two tables on one repository: %+v", two.Builders)
	}
}

// A Builder kept for shadowing holds no [builders.<name>.limits] nor
// [builders.<name>.caps], each alone and an empty table among them, the
// refusal naming the table and saying a shadow runs on its real run's limits;
// the same tables on a Builder not kept for shadowing load.
func TestABuilderKeptForShadowingHoldsNoLimitsOrCaps(t *testing.T) {
	for name, table := range map[string]string{
		"limits":                 "[builders.api.limits]\nmax_turns = 200\n",
		"caps":                   "[builders.api.caps]\nmax_turns = 400\n",
		"an empty limits table":  "[builders.api.limits]\n",
		"an empty caps table":    "[builders.api.caps]\n",
		"an inline empty limits": "limits = {}\n",
	} {
		t.Run(name, func(t *testing.T) {
			parse(t, builderHead+table)
			want := "[builders.api.limits]"
			if strings.Contains(name, "caps") {
				want = "[builders.api.caps]"
			}
			_, err := Parse([]byte(builderHead + "shadow = true\n" + table))
			if err == nil || !strings.Contains(err.Error(), `builder "api" is kept for shadowing`) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "a shadow runs on its real run's recorded limits") {
				t.Errorf("%s on a Builder kept for shadowing: %v", name, err)
			}
		})
	}
	parse(t, builderHead+"shadow = true\n")
}

// The lookup's view of a repository: a Builder kept for shadowing on api's
// repository, at tier 5, stays among the repository's tiers, which the shadow
// rule reads, and is marked kept; it raises no top and reaches no level, which
// the tier rule reads, while ops, at tier 4 and not kept, does both.
func TestPlaceLeavesABuilderKeptForShadowingOutOfTheTierRule(t *testing.T) {
	low := "builder;code;claudecode;claude-sonnet-5-5;high"
	text := head + testutil.CharterBuilder("api", "git@example.invalid:org/api.git", "go") +
		strings.Replace(testutil.CharterBuilder("ops", "https://example.invalid/Org/api", "go"), `model = "claude-fable-5-1"`, `model = "claude-sonnet-5-5"`, 1) +
		"\n" + shadowingBuilder + "policy = \"go\"\n"
	entry := func(key, from, to string) string { return strings.Replace(testutil.RosterEntry(key), from, to, 1) }
	roster := testutil.RosterEntry(architectKey) + entry(builderKey, "tier = 5", "tier = 2") + entry(low, "tier = 5", "tier = 4") + testutil.RosterEntry("builder;code;claudecode;claude-opus-5-5;high")
	ch := charterWith(t, text, roster)
	p, err := ch.Place("api", "", "")
	if err != nil || p.Entry.Tier != 2 || !maps.Equal(p.Tiers, map[string]int{"api": 2, "ops": 4, "api-claudecode-shadow-1": 5}) || !maps.Equal(p.KeptForShadowing, map[string]bool{"api-claudecode-shadow-1": true}) {
		t.Fatalf("the placement: %+v, %v", p, err)
	}
	if p.Top != 4 {
		t.Errorf("the top counts the Builder kept for shadowing: %d", p.Top)
	}
	if got := p.Reaching(4); !slices.Equal(got, []string{"ops"}) || len(p.Reaching(5)) != 0 {
		t.Errorf("the Builders reaching tier 4: %v; tier 5: %v", got, p.Reaching(5))
	}
	// Its own placement, as a shadow's start reads it, is refused nothing.
	if own, err := ch.Place("api-claudecode-shadow-1", "", ""); err != nil || own.Entry.Tier != 5 {
		t.Errorf("the placement of the Builder kept for shadowing: %+v, %v", own, err)
	}
}

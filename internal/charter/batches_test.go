package charter

import (
	"slices"
	"strings"
	"testing"
)

// batch is the text of a [[shadow_batch]] table holding lines, one a line.
func batch(lines ...string) string {
	return "\n[[shadow_batch]]\n" + strings.Join(lines, "\n") + "\n"
}

// apiBatch is a [[shadow_batch]] of api's at levels, from the day from, with
// room for two tickets, and the lines more besides.
func apiBatch(levels, from string, more ...string) string {
	return batch(append([]string{`builder = "api"`, "levels = " + levels, "count = 2", "from = " + from}, more...)...)
}

// A charter takes [[shadow_batch]] tables, each its builder, levels, count,
// from, and ended, the last written back only where set, and the loaded
// charter carries them; two tables of one Builder sharing a level load where
// one's ended is on or before the other's from, an ended equal to its own
// from among them, and two tables of one Builder on separate levels, or of
// two Builders on one level, load whatever their dates.
func TestACharterTakesShadowBatchTables(t *testing.T) {
	two := parse(t, builderHead+apiBatch("[3, 4]", "2026-11-02", "ended = 2026-11-20")+apiBatch("[4]", "2026-11-20"))
	if len(two.ShadowBatches) != 2 {
		t.Fatalf("the batches read: %+v", two.ShadowBatches)
	}
	first, second := two.ShadowBatches[0], two.ShadowBatches[1]
	if first.Builder != "api" || !slices.Equal(first.Levels, []int{3, 4}) || first.Count != 2 || first.From.String() != "2026-11-02" || first.Ended.String() != "2026-11-20" || !second.Ended.IsZero() {
		t.Errorf("the batches read: %+v and %+v", first, second)
	}
	raw, err := two.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if again := parse(t, string(raw)); len(again.ShadowBatches) != 2 || again.ShadowBatches[0].Ended != first.Ended || again.ShadowBatches[1].From != second.From {
		t.Errorf("the batches lost in a round trip:\n%s", raw)
	}
	if written := string(raw)[strings.Index(string(raw), "schema_version = 1"):]; strings.Count(written, "ended =") != 1 || strings.Count(written, "[[shadow_batch]]") != 2 {
		t.Errorf("an ended is written where none is set, or a table is lost:\n%s", written)
	}
	if bare, _ := parse(t, builderHead).Encode(); strings.Contains(string(bare)[strings.Index(string(bare), "schema_version = 1"):], "shadow_batch") {
		t.Errorf("a charter with no batch is written with one:\n%s", bare)
	}
	for name, text := range map[string]string{
		"the earlier one ended on the later one's from":     apiBatch("[3]", "2026-11-02", "ended = 2026-11-10") + apiBatch("[3]", "2026-11-10"),
		"the earlier one ended before the later one's from": apiBatch("[3]", "2026-11-02", "ended = 2026-11-05") + apiBatch("[3]", "2026-11-10"),
		"the later one first in the file":                   apiBatch("[3]", "2026-11-10") + apiBatch("[3]", "2026-11-02", "ended = 2026-11-10"),
		"one cancelled before it opened, on its own from":   apiBatch("[3]", "2026-11-02", "ended = 2026-11-02") + apiBatch("[3]", "2026-11-02"),
		"separate levels on the same dates":                 apiBatch("[1, 2]", "2026-11-02") + apiBatch("[3, 4, 5]", "2026-11-02"),
		"two Builders on one level":                         apiBatch("[3]", "2026-11-02") + strings.Replace(apiBatch("[3]", "2026-11-02"), `"api"`, `"web"`, 1),
		"three on one level, chained by their dates":        apiBatch("[3]", "2026-11-02", "ended = 2026-11-10") + apiBatch("[3]", "2026-11-10", "ended = 2026-11-20") + apiBatch("[3]", "2026-11-20"),
	} {
		if _, err := Parse([]byte(builderHead + webBuilder + text)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The charter's header shows a [[shadow_batch]] table, a key a line in its
// column form, and says that its from and ended are each a day in UTC from
// its first moment, the time a real run's start is set against.
func TestTheHeaderSaysAShadowBatchsDaysAreDaysInUTC(t *testing.T) {
	for _, want := range []string{
		"# [[shadow_batch]]               # optional, any number",
		`#   builder = "<name>"           # the Builder the tickets' mark names`,
		"#   levels = [3, 4]              # the real runs' levels it takes, 1 to 5",
		"#   count = 10                   # the tickets it shadows at most, 1 or more",
		"#   from = 2026-11-02            # the day it opens, a date with no quotes,\n#                                # a day in UTC from its first moment, which\n#                                # a real run's start is set against, so it\n#                                # is written by UTC in every time zone\n",
		"#   ended = 2026-11-30           # optional: the day it closes, not before\n#                                # from, a day in UTC from its first moment\n",
	} {
		if !strings.Contains(header, want) {
			t.Errorf("the charter's header lacks %q", want)
		}
	}
}

// Each refusal of a [[shadow_batch]] table says why and how to mend it, and
// names the table by its builder and its from where both were read, and else
// by its place among the tables; a date's names from or ended, never since.
func TestAShadowBatchIsHeldToItsKeys(t *testing.T) {
	named := `the [[shadow_batch]] of builder "api" from 2026-11-02 `
	for name, row := range map[string]struct{ text, want string }{
		"no count":          {batch(`builder = "api"`, "levels = [3]", "from = 2026-11-02"), named + "has no count: every [[shadow_batch]] holds builder, levels, count, and from"},
		"no builder":        {batch("levels = [3]", "count = 1", "from = 2026-11-02"), "the first [[shadow_batch]] has no builder"},
		"the second":        {apiBatch("[3]", "2026-11-02") + batch("levels = [4]", "count = 1"), "the second [[shadow_batch]] has no builder, from"},
		"no from":           {batch(`builder = "api"`, "levels = [3]", "count = 1"), "the first [[shadow_batch]] has no from"},
		"a Builder gone":    {strings.Replace(apiBatch("[3]", "2026-11-02"), `"api"`, `"web"`, 1), `the [[shadow_batch]] of builder "web" from 2026-11-02 names builder "web", which is not a Builder of this charter (api): give its [builders.web] table back, or remove the batch`},
		"a level of 0":      {apiBatch("[0, 3]", "2026-11-02"), named + "holds level 0: a level is a risk level, 1 to 5"},
		"a level of 6":      {apiBatch("[6]", "2026-11-02"), named + "holds level 6: a level is a risk level, 1 to 5"},
		"a level twice":     {apiBatch("[3, 4, 3]", "2026-11-02"), named + "holds level 3 twice: name each level once"},
		"no level":          {apiBatch("[]", "2026-11-02"), named + "holds no level: levels names at least one, each 1 to 5"},
		"levels no list":    {apiBatch("3", "2026-11-02"), named + "writes levels as no list of whole numbers"},
		"a level quoted":    {apiBatch(`["3"]`, "2026-11-02"), named + "writes levels as no list of whole numbers"},
		"a count of 0":      {strings.Replace(apiBatch("[3]", "2026-11-02"), "count = 2", "count = 0", 1), named + "has count 0: it is a whole number of 1 or more, the tickets the batch shadows; a batch that is to shadow no more takes an ended"},
		"a count below":     {strings.Replace(apiBatch("[3]", "2026-11-02"), "count = 2", "count = -2", 1), named + "has count -2"},
		"a count quoted":    {strings.Replace(apiBatch("[3]", "2026-11-02"), "count = 2", `count = "2"`, 1), named + "writes count as no whole number"},
		"from quoted":       {apiBatch("[3]", `"2026-11-02"`), "the first [[shadow_batch]] writes from as no date: a date is written as 2026-10-29, with no quotes and no time"},
		"from a time":       {apiBatch("[3]", "2026-11-02T09:00:00"), "the first [[shadow_batch]] writes from as no date"},
		"ended quoted":      {apiBatch("[3]", "2026-11-02", `ended = "2026-11-20"`), named + "writes ended as no date: a date is written as 2026-10-29, with no quotes and no time"},
		"ended a number":    {apiBatch("[3]", "2026-11-02", "ended = 20"), named + "writes ended as no date"},
		"ended early":       {apiBatch("[3]", "2026-11-02", "ended = 2026-11-01"), named + "has ended 2026-11-01, before its from: a batch closes on or after the day it opens"},
		"a key it lacks":    {apiBatch("[3]", "2026-11-02", `graders = "both"`), named + "has keys saasy does not know: graders (a typo, or a charter written for a newer saasy); a [[shadow_batch]] takes builder, levels, count, from, ended"},
		"a key in capitals": {strings.Replace(apiBatch("[3]", "2026-11-02"), "count = 2", "Count = 2", 1), "the key shadow_batch.Count is written with a capital letter"},
		"two keys wrong":    {batch(`builder = 3`, "levels = [3]", "count = 1", "from = 2026-11-02", "size = 3"), "the first [[shadow_batch]] writes builder as no name: it is the name of a Builder of this charter, written in quotes; has keys saasy does not know: size"},
		"an overlap": {apiBatch("[3, 4]", "2026-11-02") + apiBatch("[4, 5]", "2026-11-10"),
			`the [[shadow_batch]] of builder "api" from 2026-11-02 and the [[shadow_batch]] of builder "api" from 2026-11-10 share level 4, and neither has an ended on or before the other's from, so a real run could fall inside both: write ended on the one from 2026-11-02, on or before 2026-11-10`},
		"an ended after the other's from": {apiBatch("[3]", "2026-11-02", "ended = 2026-11-11") + apiBatch("[3]", "2026-11-10"), "share level 3, and neither has an ended on or before the other's from"},
		"the later one first":             {apiBatch("[3]", "2026-11-10") + apiBatch("[3]", "2026-11-02"), "write ended on the one from 2026-11-02, on or before 2026-11-10"},
		"one from twice": {apiBatch("[3]", "2026-11-02") + apiBatch("[2, 3]", "2026-11-02"),
			`the [[shadow_batch]] of builder "api" from 2026-11-02, the first, and the second share level 3`},
		"an ended before its own from, on the other's": {apiBatch("[3]", "2026-11-02") + apiBatch("[3]", "2026-11-10", "ended = 2026-11-02"), `the [[shadow_batch]] of builder "api" from 2026-11-10 has ended 2026-11-02, before its from`},
		"from an offset date-time":                     {apiBatch("[3]", "2026-11-02T09:00:00Z"), "the first [[shadow_batch]] writes from as no date: a date is written as 2026-10-29, with no quotes and no time"},
		"a float among levels":                         {apiBatch("[3, 4.0]", "2026-11-02"), named + "writes levels as no list of whole numbers"},
		"a count a float":                              {strings.Replace(apiBatch("[3]", "2026-11-02"), "count = 2", "count = 2.0", 1), named + "writes count as no whole number"},
		"three chained, the middle one's ended past the third's from": {apiBatch("[3]", "2026-11-02", "ended = 2026-11-10") + apiBatch("[3]", "2026-11-10", "ended = 2026-11-21") + apiBatch("[3]", "2026-11-20"),
			`the [[shadow_batch]] of builder "api" from 2026-11-10 and the [[shadow_batch]] of builder "api" from 2026-11-20 share level 3, and neither has an ended on or before the other's from, so a real run could fall inside both: write ended on the one from 2026-11-10, on or before 2026-11-20`},
	} {
		_, err := Parse([]byte(builderHead + row.text))
		if err == nil || !strings.Contains(err.Error(), row.want) || strings.Contains(err.Error(), "since") {
			t.Errorf("%s: want %q, got %v", name, row.want, err)
		}
	}
}

// Batches written as an inline array, shadow_batch = [{ ... }], are read as
// the [[shadow_batch]] tables are: loaded where whole, and refused where a
// required key is missing, the table named by its builder and its from, or
// else by its place.
func TestShadowBatchesWrittenAsAnInlineArrayAreReadAsTheTablesAre(t *testing.T) {
	c := parse(t, head+`shadow_batch = [{ builder = "api", levels = [3, 4], count = 2, from = 2026-11-02, ended = 2026-11-20 }]`+"\n"+apiBuilder)
	if len(c.ShadowBatches) != 1 {
		t.Fatalf("the batches read: %+v", c.ShadowBatches)
	}
	if b := c.ShadowBatches[0]; b.Builder != "api" || !slices.Equal(b.Levels, []int{3, 4}) || b.Count != 2 || b.From.String() != "2026-11-02" || b.Ended.String() != "2026-11-20" {
		t.Errorf("the batch read: %+v", b)
	}
	for name, row := range map[string]struct{ text, want string }{
		"no count": {`shadow_batch = [{ builder = "api", levels = [3], from = 2026-11-02 }]`,
			`the [[shadow_batch]] of builder "api" from 2026-11-02 has no count: every [[shadow_batch]] holds builder, levels, count, and from`},
		"the second with no builder": {`shadow_batch = [{ builder = "api", levels = [3], count = 2, from = 2026-11-02 }, { levels = [4], count = 1, from = 2026-11-10 }]`,
			"the second [[shadow_batch]] has no builder: every [[shadow_batch]] holds builder, levels, count, and from"},
	} {
		if _, err := Parse([]byte(head + row.text + "\n" + apiBuilder)); err == nil || !strings.Contains(err.Error(), row.want) {
			t.Errorf("%s: want %q, got %v", name, row.want, err)
		}
	}
}

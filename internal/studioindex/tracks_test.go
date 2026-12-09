package studioindex

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// track is a track.md of status, with the fields every track takes and the
// more given.
func trackMD(status string, more ...string) string {
	fields := []string{"title: A track", "status: " + status, "owner: person", "created: 2026-01-02"}
	if status == "opened" {
		fields = append(fields, "opened: 2026-01-03")
	}
	return "---\n" + strings.Join(append(fields, more...), "\n") + "\n---\n"
}

// ids is a TOML list of track IDs.
func ids(list ...string) string {
	q := make([]string, len(list))
	for i, id := range list {
		q[i] = strconv.Quote(id)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// stageOf is a plan's top-level stage, titled, with a goal and a gate, its
// tracks the IDs given.
func stageOf(title string, tracks ...string) string {
	return "[[stage]]\ntitle = " + strconv.Quote(title) + "\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = " + ids(tracks...) + "\n"
}

// sectionOf is one of the plan's fixed sections, by its table's name, its
// tracks the IDs given.
func sectionOf(name string, tracks ...string) string {
	return "[" + name + "]\ntracks = " + ids(tracks...) + "\n"
}

// ended is an ended list of entries.
func ended(entries ...string) string { return strings.Join(entries, "\n") }

// endedAs is an entry of an ended list, a merged one taken over by later.
func endedAs(id, how string) string {
	entry := "[[track]]\nid = " + strconv.Quote(id) + "\ntitle = \"A track\"\nhow = " + strconv.Quote(how) + "\ndate = 2026-01-05\nnote = \"a note\"\n"
	if how == "merged" {
		entry += "into = \"later\"\n"
	}
	return entry
}

// tracksCase is a tracks folder, by each file's path in it, what synced
// holds, and the problems the check finds; mend, where given, is in the
// first one's mend, and says in its words.
type tracksCase struct {
	name   string
	files  map[string]string
	synced TracksAt
	want   []found
	mend   string
	says   string
}

func (tc tracksCase) run(t *testing.T) Result {
	t.Helper()
	studio := t.TempDir()
	for file, text := range tc.files {
		writeEntry(t, filepath.Join(studio, "tracks", file), text)
	}
	res := Tracks(studio, tc.synced)
	var got []found
	for _, p := range res.Problems {
		got = append(got, found{p.Kind, strings.TrimPrefix(p.File, "tracks/")})
		if p.Text == "" || p.Mend == "" {
			t.Errorf("a problem without its words or its mend: %+v", p)
		}
	}
	switch {
	case !slices.Equal(got, tc.want):
		t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
	case tc.mend != "" && !strings.Contains(res.Problems[0].Mend, tc.mend):
		t.Errorf("mend %q; want it to say %q", res.Problems[0].Mend, tc.mend)
	case tc.says != "" && !strings.Contains(res.Problems[0].Text, tc.says):
		t.Errorf("problem %q; want it to say %q", res.Problems[0].Text, tc.says)
	}
	return res
}

func runTracks(t *testing.T, cases []tracksCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { tc.run(t) })
	}
}

var doing = stageOf("Doing", "one")

func TestTracksFindEveryTrackThatBreaksItsForm(t *testing.T) {
	long := strings.Repeat("a", 64)
	runTracks(t, []tracksCase{
		{name: "a good track", files: map[string]string{"one/track.md": trackMD("opened"), "plan.toml": doing}},
		{name: "a folder's name that is no ID", files: map[string]string{"One/track.md": trackMD("opened"), "plan.toml": stageOf("Doing", "One")}, want: []found{{NotAnID, "One/track.md"}}},
		{name: "64 characters", files: map[string]string{long + "/track.md": trackMD("opened"), "plan.toml": stageOf("Doing", long)}},
		{name: "65 characters", files: map[string]string{long + "a/track.md": trackMD("opened"), "plan.toml": stageOf("Doing", long+"a")}, want: []found{{NotAnID, long + "a/track.md"}}},
		{name: "two hyphens", files: map[string]string{"one--two/track.md": trackMD("opened"), "plan.toml": stageOf("Doing", "one--two")}, want: []found{{NotAnID, "one--two/track.md"}}},
		{name: "an unknown field", files: map[string]string{"one/track.md": trackMD("opened", "rank: 1"), "plan.toml": doing}, want: []found{{UnknownField, "one/track.md"}}},
		{name: "no created", files: map[string]string{"one/track.md": strings.Replace(trackMD("opened"), "created: 2026-01-02\n", "", 1), "plan.toml": doing}, want: []found{{MissingField, "one/track.md"}}},
		{name: "no owner", files: map[string]string{"one/track.md": strings.Replace(trackMD("opened"), "owner: person\n", "", 1), "plan.toml": doing}, want: []found{{MissingField, "one/track.md"}}},
		{name: "opened with no opened date", files: map[string]string{"one/track.md": strings.Replace(trackMD("opened"), "opened: 2026-01-03\n", "", 1), "plan.toml": doing}, want: []found{{MissingField, "one/track.md"}}},
		{name: "an unknown status", files: map[string]string{"one/track.md": trackMD("paused"), "plan.toml": doing}, want: []found{{UnknownValue, "one/track.md"}}},
		{name: "standing neither yes nor no", files: map[string]string{"one/track.md": trackMD("opened", "standing: true"), "plan.toml": doing}, want: []found{{UnknownValue, "one/track.md"}}},
		{name: "a standing track not opened", files: map[string]string{"one/track.md": trackMD("staged", "standing: yes"), "plan.toml": doing}, want: []found{{UnknownValue, "one/track.md"}}},
		{name: "a date that is no day", files: map[string]string{"one/track.md": strings.Replace(trackMD("opened"), "2026-01-02", "2026-02-30", 1), "plan.toml": doing}, want: []found{{UnknownValue, "one/track.md"}}},
		{name: "a date in another form", files: map[string]string{"one/track.md": strings.Replace(trackMD("opened"), "2026-01-03", "2026-1-03", 1), "plan.toml": doing}, want: []found{{UnknownValue, "one/track.md"}}},
		{name: "depends-on not a list", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: two"), "plan.toml": doing}, want: []found{{NotPlain, "one/track.md"}}},
	})
}

func TestTracksFindEveryLinkBetweenTracksThatDoesNotHold(t *testing.T) {
	staged := trackMD("staged")
	twoThenOne := stageOf("Doing", "two", "one")
	runTracks(t, []tracksCase{
		{name: "a dependency placed above", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: [two]"), "two/track.md": staged, "plan.toml": twoThenOne}},
		{name: "its own ID", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: [one]"), "plan.toml": doing}, want: []found{{NamesItself, "one/track.md"}}},
		{name: "no track", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: [ghost]"), "plan.toml": doing}, want: []found{{BadDependency, "one/track.md"}}},
		{name: "a track that ended", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: [old]"), "plan.toml": doing, "ended.toml": ended(endedAs("old", "closed"))},
			want: []found{{BadDependency, "one/track.md"}}, mend: "take old out of depends-on"},
		{name: "a track merged into another", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: [old]"), "plan.toml": doing, "ended.toml": ended(endedAs("old", "merged"))},
			want: []found{{BadDependency, "one/track.md"}}, mend: "name later, the track that took old over", says: `merged into "later"`},
		{name: "a dropped folder waiting for its deletion", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: [old]"), "old/track.md": trackMD("dropped"), "plan.toml": doing, "ended.toml": ended(endedAs("old", "dropped"))},
			want: []found{{WaitingDeletion, "old/track.md"}, {BadDependency, "one/track.md"}}},
		{name: "a cycle", files: map[string]string{"one/track.md": trackMD("exploratory", "depends-on: [two]"), "two/track.md": trackMD("exploratory", "depends-on: [one]"), "plan.toml": sectionOf("explorations", "one", "two")},
			want: []found{{Cycle, "one/track.md"}, {Cycle, "two/track.md"}}},
		{name: "an opened track with a dependency left", files: map[string]string{"one/track.md": trackMD("opened", "depends-on: [two]"), "two/track.md": staged, "plan.toml": twoThenOne},
			want: []found{{OpenedDependsOn, "one/track.md"}}},
		{name: "builds-on with no ended entry", files: map[string]string{"one/track.md": trackMD("staged", "builds-on: old"), "plan.toml": doing}, want: []found{{NoEndedRow, "one/track.md"}}},
		{name: "builds-on an ended track", files: map[string]string{"one/track.md": trackMD("staged", "builds-on: old"), "plan.toml": doing, "ended.toml": ended(endedAs("old", "closed"))}},
		{name: "a closed folder with no entry", files: map[string]string{"old/track.md": trackMD("closed"), "plan.toml": ""}, want: []found{{NoEndedRow, "old/track.md"}}},
		{name: "a dropped folder with a closed entry", files: map[string]string{"old/track.md": trackMD("dropped"), "ended.toml": ended(endedAs("old", "closed")), "plan.toml": ""}, want: []found{{NoEndedRow, "old/track.md"}}},
		{name: "a closed folder with a dropped entry", files: map[string]string{"old/track.md": trackMD("closed"), "ended.toml": ended(endedAs("old", "dropped")), "plan.toml": ""}, want: []found{{NoEndedRow, "old/track.md"}}},
		{name: "a closed folder with a merged entry", files: map[string]string{"old/track.md": trackMD("closed"), "ended.toml": ended(endedAs("old", "merged")), "plan.toml": ""}, want: []found{{WaitingDeletion, "old/track.md"}}},
	})
}

// An ended list that does not read as its TOML is its one problem: no
// closed or dropped folder, no builds-on, and nothing the last synced commit
// holds, a folder or an entry, is judged by entries nobody can know. Read,
// the same tracks are judged by it.
func TestAnEndedListThatDoesNotReadIsItsOneProblem(t *testing.T) {
	files := func(list string) map[string]string {
		return map[string]string{"old/track.md": trackMD("closed"), "gone/track.md": trackMD("dropped"), "one/track.md": trackMD("staged", "builds-on: old"),
			"plan.toml": doing, "ended.toml": list}
	}
	synced := TracksAt{IDs: []string{"lost", "old", "one"}, Ended: []string{"older", "oldest"}}
	runTracks(t, []tracksCase{
		{name: "not TOML", files: files("| ID | Title | How it ended | Date | Note |\n"), synced: synced, want: []found{{Shape, "ended.toml"}}},
		{name: "read", files: files(""), synced: synced,
			want: []found{{Removed, "ended.toml"}, {Removed, "ended.toml"}, {NoEndedRow, "gone/track.md"}, {Removed, "lost/track.md"}, {NoEndedRow, "old/track.md"}, {NoEndedRow, "one/track.md"}}},
	})
}

func TestThePlanIsReadInItsForm(t *testing.T) {
	staged := trackMD("staged")
	full := "[[release]]\ntitle = \"Version 1\"\n\n[[release.stage]]\ntitle = \"People can run a ticket\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\"one\"]\n\n" +
		"[[release.stage]]\ntitle = \"A stage before its turn\"\ngoal = \"Later.\"\ngate = \"Later still.\"\n\n" +
		sectionOf("standing", "bugs") + sectionOf("roadmap", "two") + sectionOf("explorations", "alpha", "idea")
	fullTracks := func(plan string) map[string]string {
		return map[string]string{"one/track.md": staged, "two/track.md": trackMD("roadmapped"), "bugs/track.md": trackMD("opened", "standing: yes"),
			"idea/track.md": trackMD("exploratory"), "alpha/track.md": trackMD("exploratory"), "plan.toml": plan}
	}
	one := func(plan string) map[string]string {
		return map[string]string{"one/track.md": staged, "plan.toml": plan}
	}
	runTracks(t, []tracksCase{
		{name: "releases, stages, and the fixed sections", files: fullTracks(full)},
		{name: "stages with no release, one before its turn", files: one(doing + "[[stage]]\ntitle = \"Next\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\n")},
		{name: "the fixed sections alone", files: map[string]string{"bugs/track.md": trackMD("opened", "standing: yes"), "plan.toml": sectionOf("standing", "bugs")}},
		{name: "no plan while a live track exists", files: map[string]string{"one/track.md": staged}, want: []found{{MissingFile, "plan.toml"}}},
		{name: "no plan and no live track", files: map[string]string{"old/track.md": trackMD("dropped"), "ended.toml": ended(endedAs("old", "dropped"))}, want: []found{{WaitingDeletion, "old/track.md"}, {MissingFile, "plan.toml"}}},
		{name: "no plan and no track", files: map[string]string{"ended.toml": ""}, want: []found{{MissingFile, "plan.toml"}}},
		{name: "an empty plan and no track", files: map[string]string{"plan.toml": ""}},
		{name: "not TOML", files: one("[[stage]\ntitle = \"Doing\"\n"), want: []found{{Shape, "plan.toml"}}},
		{name: "a fixed section twice", files: one(doing + sectionOf("standing") + sectionOf("standing")), want: []found{{Shape, "plan.toml"}}},
		{name: "releases and stages at its top at once", files: one("[[release]]\ntitle = \"Version 1\"\n[[release.stage]]\ntitle = \"Doing\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\"one\"]\n\n" + stageOf("Loose")),
			want: []found{{Shape, "plan.toml"}}},
		{name: "a release with no stage", files: one("[[release]]\ntitle = \"Version 1\"\n\n" + doing), want: []found{{Shape, "plan.toml"}, {MissingField, "plan.toml"}}},
		{name: "a release with no title", files: one("[[release]]\n[[release.stage]]\ntitle = \"Doing\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\"one\"]\n"), want: []found{{MissingField, "plan.toml"}}, says: "release 1 has no title"},
		{name: "a stage with no title", files: one(strings.Replace(doing, "title = \"Doing\"\n", "", 1)), want: []found{{MissingField, "plan.toml"}}, says: "stage 1 has no title"},
		{name: "a stage with no goal", files: one(strings.Replace(doing, "goal = \"A goal.\"\n", "", 1)), want: []found{{MissingField, "plan.toml"}}, says: `stage "Doing" has no goal`},
		{name: "a stage with an empty gate", files: one(strings.Replace(doing, "A gate.", " ", 1)), want: []found{{MissingField, "plan.toml"}}, says: `stage "Doing" has no gate`},
		{name: "a goal over two lines", files: one(strings.Replace(doing, "\"A goal.\"", "\"\"\"A goal\nover two lines.\"\"\"", 1)), want: []found{{NotPlain, "plan.toml"}}, says: `stage "Doing"'s goal`},
		{name: "a gate with a line break written as an escape", files: one(strings.Replace(doing, "A gate.", `A gate.\rMore.`, 1)), want: []found{{NotPlain, "plan.toml"}}},
		{name: "a stage's title with a tab", files: one(strings.Replace(doing, "\"Doing\"", `"Do\ting"`, 1)), want: []found{{NotPlain, "plan.toml"}}},
		{name: "a release's title over two lines", files: one("[[release]]\ntitle = \"Version\\n1\"\n[[release.stage]]\ntitle = \"Doing\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\"one\"]\n"),
			want: []found{{NotPlain, "plan.toml"}}, says: "release 1's title"},
		{name: "a key the plan does not have", files: one(doing + "rank = 1\n"), want: []found{{UnknownField, "plan.toml"}}, says: `"stage.rank"`},
		{name: "tracks on a release", files: one("[[release]]\ntitle = \"Version 1\"\ntracks = [\"one\"]\n[[release.stage]]\ntitle = \"Doing\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\"one\"]\n"),
			want: []found{{UnknownField, "plan.toml"}}},
		{name: "a key in capitals", files: one(strings.Replace(doing, "title =", "Title =", 1)), want: []found{{UnknownField, "plan.toml"}}, says: "not in lower case"},
		{name: "Explorations out of ID order", files: map[string]string{"alpha/track.md": trackMD("exploratory"), "zeta/track.md": trackMD("exploratory"), "plan.toml": sectionOf("explorations", "zeta", "alpha")},
			want: []found{{OutOfOrder, "plan.toml"}}, says: `[explorations], item 2: "alpha" comes after "zeta"`},
		{name: "a placement naming no folder", files: one(stageOf("Doing", "one", "ghost")), want: []found{{PlacesNothing, "plan.toml"}}, says: `stage "Doing", item 2: "ghost" names no track's folder`},
		{name: "a track placed twice", files: one(doing + sectionOf("roadmap", "one")), want: []found{{Twice, "plan.toml"}}, says: `[roadmap], item 1: "one" is placed again, after stage "Doing", item 1`},
		{name: "a track placed twice in a release", files: one("[[release]]\ntitle = \"Version 1\"\n[[release.stage]]\ntitle = \"Doing\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\"one\", \"one\"]\n"),
			want: []found{{Twice, "plan.toml"}}, says: `release "Version 1", stage "Doing", item 2`},
		{name: "a live track not placed", files: one(stageOf("Doing")), want: []found{{NotPlaced, "plan.toml"}}},
	})
}

func TestEachSectionTakesTheStatusesItsFormatGivesIt(t *testing.T) {
	runTracks(t, []tracksCase{
		{name: "staged in Roadmap", files: map[string]string{"one/track.md": trackMD("staged"), "plan.toml": sectionOf("roadmap", "one")}, want: []found{{WrongSection, "plan.toml"}}, mend: "the tracks of a stage"},
		{name: "roadmapped in a stage", files: map[string]string{"one/track.md": trackMD("roadmapped"), "plan.toml": doing}, want: []found{{WrongSection, "plan.toml"}}, mend: "[roadmap]"},
		{name: "standing in a stage", files: map[string]string{"one/track.md": trackMD("opened", "standing: yes"), "plan.toml": doing}, want: []found{{WrongSection, "plan.toml"}}, mend: "[standing]"},
		{name: "opened in Standing", files: map[string]string{"one/track.md": trackMD("opened"), "plan.toml": sectionOf("standing", "one")}, want: []found{{WrongSection, "plan.toml"}}},
		{name: "exploratory in Roadmap", files: map[string]string{"one/track.md": trackMD("exploratory"), "plan.toml": sectionOf("roadmap", "one")}, want: []found{{WrongSection, "plan.toml"}}, mend: "[explorations]"},
		{name: "roadmapped in Explorations", files: map[string]string{"one/track.md": trackMD("roadmapped"), "plan.toml": sectionOf("explorations", "one")}, want: []found{{WrongSection, "plan.toml"}}},
		{name: "an ended track placed", files: map[string]string{"old/track.md": trackMD("closed"), "ended.toml": ended(endedAs("old", "closed")), "plan.toml": stageOf("Doing", "old")},
			want: []found{{WaitingDeletion, "old/track.md"}, {WrongSection, "plan.toml"}}},
		{name: "above a track it depends on", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: [two]"), "two/track.md": trackMD("roadmapped"), "plan.toml": doing + sectionOf("roadmap", "two")},
			want: []found{{OutOfOrder, "plan.toml"}}, says: `stage "Doing", item 1: "one" is placed above "two", at [roadmap], item 1`},
		{name: "above a track it depends on, both in Explorations", files: map[string]string{"alpha/track.md": trackMD("exploratory", "depends-on: [beta]"), "beta/track.md": trackMD("exploratory"), "plan.toml": sectionOf("explorations", "alpha", "beta")}},
	})
}

func TestTheEndedListIsReadInItsForm(t *testing.T) {
	with := func(list string) map[string]string {
		return map[string]string{"one/track.md": trackMD("staged"), "plan.toml": doing, "ended.toml": list}
	}
	entry := func(id string, lines ...string) string {
		return "[[track]]\nid = " + strconv.Quote(id) + "\n" + strings.Join(lines, "\n") + "\n"
	}
	runTracks(t, []tracksCase{
		{name: "every ending, a pipe in a note, a note empty or left out", files: with(ended(endedAs("alpha", "dropped"), endedAs("beta", "merged"),
			entry("delta-two", `title = "A track"`, `how = "closed"`, "date = 2026-01-05", `note = ""`), entry("delta2", `title = "A track"`, `how = "closed"`, "date = 2026-01-05"),
			entry("gamma", `title = "A track"`, `how = "closed"`, "date = 2026-01-05", `note = "taken | further by two"`)))},
		{name: "an empty list", files: with("")},
		{name: "not TOML", files: with("| ID | Title | How it ended | Date | Note |\n"), want: []found{{Shape, "ended.toml"}}},
		{name: "a date that is no day", files: with(strings.Replace(endedAs("old", "dropped"), "2026-01-05", "2026-02-30", 1)), want: []found{{Shape, "ended.toml"}}},
		{name: "a key the list does not have", files: with(endedAs("old", "dropped") + "ending = \"dropped\"\n"), want: []found{{UnknownField, "ended.toml"}}},
		{name: "a key in capitals", files: with(strings.Replace(endedAs("old", "dropped"), "title =", "Title =", 1)), want: []found{{UnknownField, "ended.toml"}}},
		{name: "no id", files: with(strings.Replace(endedAs("old", "dropped"), "id = \"old\"\n", "", 1)), want: []found{{MissingField, "ended.toml"}}, says: "entry 1: it has no id"},
		{name: "an ID that is no track's", files: with(ended(endedAs("Old", "dropped"))), want: []found{{NotAnID, "ended.toml"}}},
		{name: "no title", files: with(strings.Replace(endedAs("old", "dropped"), "title = \"A track\"\n", "", 1)), want: []found{{MissingField, "ended.toml"}}},
		{name: "no how", files: with(strings.Replace(endedAs("old", "dropped"), "how = \"dropped\"\n", "", 1)), want: []found{{MissingField, "ended.toml"}}},
		{name: "an unknown ending", files: with(ended(endedAs("old", "paused"))), want: []found{{UnknownValue, "ended.toml"}}},
		{name: "no date", files: with(strings.Replace(endedAs("old", "dropped"), "date = 2026-01-05\n", "", 1)), want: []found{{MissingField, "ended.toml"}}},
		{name: "a quoted date", files: with(strings.Replace(endedAs("old", "dropped"), "2026-01-05", `"2026-01-05"`, 1)), want: []found{{UnknownValue, "ended.toml"}}},
		{name: "a date and time", files: with(strings.Replace(endedAs("old", "dropped"), "2026-01-05", "2026-01-05T10:00:00", 1)), want: []found{{UnknownValue, "ended.toml"}}},
		{name: "a date and time with its offset", files: with(strings.Replace(endedAs("old", "dropped"), "2026-01-05", "2026-01-05T10:00:00Z", 1)), want: []found{{UnknownValue, "ended.toml"}}},
		{name: "a time alone", files: with(strings.Replace(endedAs("old", "dropped"), "2026-01-05", "10:00:00", 1)), want: []found{{UnknownValue, "ended.toml"}}},
		{name: "a dropped track with no note", files: with(strings.Replace(endedAs("old", "dropped"), "note = \"a note\"\n", "", 1)), want: []found{{MissingField, "ended.toml"}}, says: "has no note"},
		{name: "a dropped track with an empty note", files: with(strings.Replace(endedAs("old", "dropped"), "a note", " ", 1)), want: []found{{MissingField, "ended.toml"}}},
		{name: "a note over two lines", files: with(strings.Replace(endedAs("old", "closed"), `"a note"`, "\"\"\"a note\nover two lines\"\"\"", 1)), want: []found{{NotPlain, "ended.toml"}}},
		{name: "a merged track with no into", files: with(strings.Replace(endedAs("old", "merged"), "into = \"later\"\n", "", 1)), want: []found{{MissingField, "ended.toml"}}},
		{name: "a merged track into no track's ID", files: with(strings.Replace(endedAs("old", "merged"), "\"later\"", "\"Later track\"", 1)), want: []found{{NotAnID, "ended.toml"}}},
		{name: "into on a track not merged", files: with(endedAs("old", "closed") + "into = \"later\"\n"), want: []found{{UnknownField, "ended.toml"}}},
		{name: "into empty on a track not merged", files: with(endedAs("old", "dropped") + "into = \"\"\n"), want: []found{{UnknownField, "ended.toml"}}},
		{name: "one ID in two entries", files: with(ended(endedAs("old", "dropped"), endedAs("old", "closed"))), want: []found{{Twice, "ended.toml"}}, says: "entry 2"},
		{name: "entries out of order", files: with(ended(endedAs("zeta", "dropped"), endedAs("alpha", "dropped"))), want: []found{{OutOfOrder, "ended.toml"}}},
		{name: "entries out of byte order", files: with(ended(endedAs("track2", "dropped"), endedAs("track-b", "dropped"))), want: []found{{OutOfOrder, "ended.toml"}}},
		{name: "a live track's ID", files: with(ended(endedAs("one", "dropped"))), want: []found{{NameTaken, "ended.toml"}}},
	})
}

func TestTracksFindWhatTheLastSyncedCommitHoldsAndTheFolderLacks(t *testing.T) {
	files := map[string]string{"one/track.md": trackMD("staged"), "plan.toml": doing, "ended.toml": ended(endedAs("old", "dropped"))}
	runTracks(t, []tracksCase{
		{name: "nothing synced", files: files},
		{name: "a synced folder kept", files: files, synced: TracksAt{IDs: []string{"one"}, Ended: []string{"old"}}},
		{name: "a synced folder gone with its entry", files: files, synced: TracksAt{IDs: []string{"one", "old"}}},
		{name: "a synced folder gone with no entry", files: files, synced: TracksAt{IDs: []string{"one", "gone"}}, want: []found{{Removed, "gone/track.md"}}},
		{name: "a synced entry gone", files: files, synced: TracksAt{Ended: []string{"lost", "old"}}, want: []found{{Removed, "ended.toml"}}},
		{name: "a synced name that is no track's ID", files: files, synced: TracksAt{IDs: []string{"notes.md", "One"}}},
		{name: "a synced ended list that does not read", files: files, synced: TracksAt{IDs: []string{"one"}, EndedUnread: true}, want: []found{{SyncedUnread, "ended.toml"}},
			says: "nothing of it is compared", mend: "the next sync compares against it"},
		{name: "a synced plan that does not read", files: files, synced: TracksAt{Plan: []byte("[[stage]\n")}, want: []found{{SyncedUnread, "plan.toml"}},
			says: "nothing of it is compared", mend: "the next sync compares against it"},
		{name: "the folder removed whole", synced: TracksAt{IDs: []string{"one", "two"}, Ended: []string{"old"}},
			want: []found{{Removed, "ended.toml"}, {Removed, "one/track.md"}, {Removed, "two/track.md"}}},
	})
}

// The moves named since the last synced commit's plan: each track whose
// section changed, each placement added or removed, and inside a section
// the fewest tracks whose moves explain its new order; none where nothing
// moved, or where that commit holds no plan, or one that is no plan's TOML.
func TestTheMovesNamedAreTheFewestThatExplainThePlan(t *testing.T) {
	old := stageOf("Doing", "a", "b", "c", "d") + sectionOf("roadmap", "e")
	for _, tc := range []struct {
		name, now string
		want      []Move
	}{
		{"nothing moved", old, nil},
		{"a section changed", stageOf("Doing", "a", "b", "c") + sectionOf("roadmap", "d", "e"), []Move{{"d", "Doing", "Roadmap"}}},
		{"one to the end", stageOf("Doing", "b", "c", "d", "a") + sectionOf("roadmap", "e"), []Move{{"a", "Doing", "Doing"}}},
		{"one to the top", stageOf("Doing", "d", "a", "b", "c") + sectionOf("roadmap", "e"), []Move{{"d", "Doing", "Doing"}}},
		{"two swapped", stageOf("Doing", "b", "a", "c", "d") + sectionOf("roadmap", "e"), []Move{{"a", "Doing", "Doing"}}},
		{"added and removed", stageOf("Doing", "a", "b", "c", "d", "f"), []Move{{"f", "", "Doing"}, {"e", "Roadmap", ""}}},
		{"into a stage of a release", "[[release]]\ntitle = \"Version 1\"\n" + strings.Replace(stageOf("Next", "a"), "[[stage]]", "[[release.stage]]", 1) +
			"[[release.stage]]\ntitle = \"Doing\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\"b\", \"c\", \"d\"]\n" + sectionOf("roadmap", "e"), []Move{{"a", "Doing", "Next"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			was, _, _ := planOf([]byte(old))
			now, _, _ := planOf([]byte(tc.now))
			if got := moves(was.placed, now.placed); !slices.Equal(got, tc.want) {
				t.Errorf("moves %v; want %v", got, tc.want)
			}
		})
	}
	files := map[string]string{"one/track.md": trackMD("staged"), "two/track.md": trackMD("staged"), "plan.toml": stageOf("Doing", "two", "one")}
	if res := (tracksCase{name: "no plan synced", files: files}).run(t); res.Moves != nil {
		t.Errorf("moves with no plan synced: %v", res.Moves)
	}
	if res := (tracksCase{name: "a synced plan that is no TOML", files: files, synced: TracksAt{Plan: []byte("## Doing\n- [One](./one/)\n")}, want: []found{{SyncedUnread, "plan.toml"}}}).run(t); res.Moves != nil {
		t.Errorf("moves since a plan that is no TOML: %v", res.Moves)
	}
	res := (tracksCase{name: "a plan synced", files: files, synced: TracksAt{Plan: []byte(stageOf("Doing", "one", "two"))}}).run(t)
	if !slices.Equal(res.Moves, []Move{{"one", "Doing", "Doing"}}) {
		t.Errorf("moves since the plan synced: %v", res.Moves)
	}
}

// What a check of the tracks reads is held after staging: each track's
// track.md, the plan, and the ended list, with their object IDs.
func TestTheTracksCheckReadsThePlanAndTheEndedList(t *testing.T) {
	files := map[string]string{"one/track.md": trackMD("staged"), "plan.toml": doing, "ended.toml": ended(endedAs("old", "dropped"))}
	res := (tracksCase{name: "read", files: files}).run(t)
	want := []File{{"tracks/one/track.md", blobID([]byte(files["one/track.md"]))}, {"tracks/ended.toml", blobID([]byte(files["ended.toml"]))}, {"tracks/plan.toml", blobID([]byte(doing))}}
	if !slices.Equal(res.Read, want) {
		t.Errorf("read %v; want %v", res.Read, want)
	}
	if ids := EndedIDs([]byte(ended(endedAs("alpha", "dropped"), endedAs("Bad", "dropped"), endedAs("beta", "merged")))); !slices.Equal(ids, []string{"alpha", "beta"}) {
		t.Errorf("the ended entries' IDs: %v", ids)
	}
	if ids := EndedIDs([]byte("| ID | Title | How it ended | Date | Note |\n| --- | --- | --- | --- | --- |\n| old | Old | dropped | 2026-01-05 | |\n")); len(ids) != 0 {
		t.Errorf("the IDs of a list that is no TOML: %v", ids)
	}
}

// The board is the plan as people read it, written whole from the plan and
// each track's fields: releases with their stages, or stages alone, each
// stage's goal and gate, then Standing, Roadmap, and Explorations in ID
// order; each track an item linking its folder, with its title, ID, status,
// and owner, every text escaped as an index's cell is. Write puts it in
// place over a board edited by hand, names it changed, and the check judges
// it; none is made of a plan that is no TOML, or of a missing folder.
func TestTheBoardIsWrittenWholeFromThePlanAndTheTracks(t *testing.T) {
	const intro = "# Plan\n\n`saasy studio sync` writes this board from plan.toml and each track's track.md; edits by hand are lost.\n"
	tracks := map[string]string{
		"one/track.md":  strings.Replace(trackMD("staged"), "A track", "One *and* [two] | three", 1),
		"bugs/track.md": strings.Replace(trackMD("opened", "standing: yes"), "owner: person", "owner: some_one", 1),
		"idea/track.md": trackMD("exploratory"), "alpha/track.md": trackMD("exploratory"), "two/track.md": trackMD("roadmapped"),
	}
	for _, tc := range []struct {
		name, plan, want string
	}{
		{"releases", "[[release]]\ntitle = \"Version 1\"\n\n[[release.stage]]\ntitle = \"People can run a ticket #\"\ngoal = \"A goal | with a pipe.\"\ngate = \"A gate, `code`.\"\ntracks = [\"one\"]\n\n" +
			"[[release.stage]]\ntitle = \"C#\"\ngoal = \"Later.\"\ngate = \"Later still.\"\n\n" + sectionOf("standing", "bugs") + sectionOf("roadmap", "two") + sectionOf("explorations", "alpha", "idea"),
			intro + "\n## Version 1\n\n### People can run a ticket \\#\n\nGoal: A goal \\| with a pipe.\n\nGate: A gate, `code`.\n\n- [One \\*and\\* \\[two\\] \\| three](./one/) `one`: staged, person\n" +
				"\n### C#\n\nGoal: Later.\n\nGate: Later still.\n" +
				"\n## Standing\n\n- [A track](./bugs/) `bugs`: opened, some\\_one\n\n## Roadmap\n\n- [A track](./two/) `two`: roadmapped, person\n\n## Explorations\n\n- [A track](./alpha/) `alpha`: exploratory, person\n- [A track](./idea/) `idea`: exploratory, person\n"},
		{"stages alone, the fixed sections empty", stageOf("Doing", "one", "two"),
			intro + "\n## Doing\n\nGoal: A goal.\n\nGate: A gate.\n\n- [One \\*and\\* \\[two\\] \\| three](./one/) `one`: staged, person\n- [A track](./two/) `two`: roadmapped, person\n\n## Standing\n\n## Roadmap\n\n## Explorations\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			for file, text := range tracks {
				writeEntry(t, filepath.Join(studio, "tracks", file), text)
			}
			writeEntry(t, filepath.Join(studio, "tracks/plan.toml"), tc.plan)
			writeEntry(t, filepath.Join(studio, "tracks/plan.md"), "edited by hand\n")
			res := written(func(s string) Result { return Tracks(s, TracksAt{}) })(studio)
			raw, err := os.ReadFile(filepath.Join(studio, "tracks/plan.md"))
			if err != nil || string(raw) != tc.want {
				t.Errorf("board %v:\n%s\nwant:\n%s", err, raw, tc.want)
			}
			if res.Board != "tracks/plan.md" || !slices.Contains(res.Changed, "tracks/plan.md") || !judgesTracks(res.Board) {
				t.Errorf("board %q, changed %v", res.Board, res.Changed)
			}
			if got := res.Unchecked(map[string]string{}); !slices.Contains(got, Unchecked{"tracks/plan.md", "removed"}) {
				t.Errorf("the board is not among the files held after staging: %v", got)
			}
		})
	}
	studio := t.TempDir()
	writeEntry(t, filepath.Join(studio, "tracks/one/track.md"), trackMD("staged"))
	writeEntry(t, filepath.Join(studio, "tracks/plan.toml"), "not = [toml\n")
	if res := Tracks(studio, TracksAt{}); res.Board != "" || res.Index == "" {
		t.Errorf("a plan that is no TOML made a board: %+v", res)
	}
	if res := Tracks(t.TempDir(), TracksAt{}); res.Board != "" {
		t.Errorf("a missing folder made a board: %+v", res)
	}
}

// A tracks' folder with no plan is refused, and the missing plan is not read
// as an empty one: no board is made of it, and no move is named since the
// last synced commit's plan.
func TestATracksFolderWithNoPlanGivesNoBoard(t *testing.T) {
	res := (tracksCase{name: "no plan", files: map[string]string{"one/track.md": trackMD("staged")},
		synced: TracksAt{Plan: []byte(doing)}, want: []found{{MissingFile, "plan.toml"}}}).run(t)
	if res.Index == "" || res.Board != "" || res.board != nil || res.Moves != nil {
		t.Errorf("index %q, board %q (%d bytes), moves %v", res.Index, res.Board, len(res.board), res.Moves)
	}
}

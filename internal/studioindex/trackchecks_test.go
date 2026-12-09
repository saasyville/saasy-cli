package studioindex

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// foundIn is each problem of res by its kind and its file, from the studio's
// top.
func foundIn(res Result) []found {
	var got []found
	for _, p := range res.Problems {
		got = append(got, found{p.Kind, p.File})
	}
	return got
}

// A folder whose name is no track's ID is refused, its track.md still read
// for its own problems; one whose name holds a character that draws nothing
// is refused alone, its track.md unread.
func TestAMisnamedTrackIsReadForItsOwnProblemsAndAnUnseenNameIsNot(t *testing.T) {
	unseen := "one" + string(rune(0x200b))
	runTracks(t, []tracksCase{
		{name: "a name that is no ID, its track.md lacking created", files: map[string]string{
			"One/track.md": strings.Replace(trackMD("staged"), "created: 2026-01-02\n", "", 1), "plan.toml": ""},
			want: []found{{NotAnID, "One/track.md"}, {MissingField, "One/track.md"}}},
		{name: "a name that draws nothing, its track.md lacking every field", files: map[string]string{unseen + "/track.md": "---\n---\n", "plan.toml": ""},
			want: []found{{UnprintableName, unseen + "/track.md"}}},
	})
}

// A track's folder whose track.md is missing, a folder, or a named pipe is
// unreadable, the pipe never opened; a plain file and a named pipe directly
// in tracks/ are passed over, with no problem and no row.
func TestATrackFileThatIsNoRegularFileIsUnreadable(t *testing.T) {
	studio := t.TempDir()
	tracks := filepath.Join(studio, "tracks")
	writeEntry(t, filepath.Join(tracks, "plan.toml"), "")
	writeEntry(t, filepath.Join(tracks, "notes.md"), "notes\n")
	for _, dir := range []string{"empty", "folder/track.md", "piped"} {
		if err := os.MkdirAll(filepath.Join(tracks, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, pipe := range []string{"piped/track.md", "pipe"} {
		if err := syscall.Mkfifo(filepath.Join(tracks, pipe), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res := Tracks(studio, TracksAt{})
	if want := []found{{Unreadable, "tracks/empty/track.md"}, {Unreadable, "tracks/folder/track.md"}, {Unreadable, "tracks/piped/track.md"}}; !slices.Equal(foundIn(res), want) {
		t.Errorf("found %v; want %v\n%s", foundIn(res), want, strings.Join(warnings(res), "\n"))
	}
	if index := string(res.content); strings.Contains(index, "| [") {
		t.Errorf("the index holds a row:\n%s", index)
	}
}

// A track.md is read as a regular file of one name, within 1 MiB: one with a
// second name is unreadable, saying it has 2 names; one of 1,048,576 bytes is
// read, and one of 1,048,577 refused.
func TestATrackFileIsReadAsAFileOfOneNameWithin1MiB(t *testing.T) {
	sized := func(n int) string {
		md := trackMD("staged")
		return md + strings.Repeat("x", n-len(md)-1) + "\n"
	}
	runTracks(t, []tracksCase{
		{name: "1,048,576 bytes", files: map[string]string{"one/track.md": sized(1048576), "plan.toml": doing}},
		{name: "1,048,577 bytes", files: map[string]string{"one/track.md": sized(1048577), "plan.toml": doing},
			want: []found{{Unreadable, "one/track.md"}}, says: "it is 1048577 bytes, over the 1048576 allowed"},
	})
	studio := t.TempDir()
	writeEntry(t, filepath.Join(studio, "tracks/one/track.md"), trackMD("staged"))
	writeEntry(t, filepath.Join(studio, "tracks/plan.toml"), doing)
	if err := os.Link(filepath.Join(studio, "tracks/one/track.md"), filepath.Join(studio, "tracks/one/copy.md")); err != nil {
		t.Fatal(err)
	}
	res := Tracks(studio, TracksAt{})
	if got := foundIn(res); !slices.Equal(got, []found{{Unreadable, "tracks/one/track.md"}}) || !strings.Contains(res.Problems[0].Text, "it has 2 names") {
		t.Errorf("a track.md of two names: %v\n%s", got, strings.Join(warnings(res), "\n"))
	}
}

// A track.md lacking title or status is refused for the missing field, and so
// is one giving title, status, owner, or created empty.
func TestATracksRequiredFieldsAreGivenAndNotEmpty(t *testing.T) {
	var cases []tracksCase
	for name, change := range map[string][2]string{
		"no title": {"title: A track\n", ""}, "no status": {"status: staged\n", ""},
		"title empty": {"title: A track", "title:"}, "status empty": {"status: staged", "status:"},
		"owner empty": {"owner: person", "owner:"}, "created empty": {"created: 2026-01-02", "created:"},
	} {
		cases = append(cases, tracksCase{name: name, files: map[string]string{"one/track.md": strings.Replace(trackMD("staged"), change[0], change[1], 1), "plan.toml": doing},
			want: []found{{MissingField, "one/track.md"}}})
	}
	runTracks(t, cases)
}

// A track's depends-on naming a folder whose track.md has problems of its own
// passes, that folder refused for its own alone; and each track of a cycle of
// three is refused.
func TestADependencyWithProblemsOfItsOwnPassesAndACycleOfThreeIsRefused(t *testing.T) {
	runTracks(t, []tracksCase{
		{name: "a dependency with a field of its own", files: map[string]string{
			"one/track.md": trackMD("staged", "depends-on: [two]"), "two/track.md": trackMD("staged", "rank: 1"), "plan.toml": stageOf("Doing", "two", "one")},
			want: []found{{UnknownField, "two/track.md"}}},
		{name: "a cycle of three", files: map[string]string{
			"one/track.md": trackMD("exploratory", "depends-on: [two]"), "two/track.md": trackMD("exploratory", "depends-on: [three]"),
			"three/track.md": trackMD("exploratory", "depends-on: [one]"), "plan.toml": sectionOf("explorations", "one", "three", "two")},
			want: []found{{Cycle, "one/track.md"}, {Cycle, "three/track.md"}, {Cycle, "two/track.md"}}},
	})
}

// A track with a problem of its own is held to no section and its links are
// not judged: with an unknown field, a depends-on and a builds-on naming no
// track, and its ID in the ended list, unplaced it is refused for the field
// alone; placed twice, for the second placement too; placed once, the
// placement passes.
func TestATrackWithAProblemOfItsOwnIsJudgedForItAndATwicePlacementAlone(t *testing.T) {
	files := func(plan string) map[string]string {
		return map[string]string{"one/track.md": trackMD("staged", "rank: 1", "depends-on: [ghost]", "builds-on: ghost"),
			"ended.toml": ended(endedAs("one", "dropped")), "plan.toml": plan}
	}
	runTracks(t, []tracksCase{
		{name: "unplaced", files: files(""), want: []found{{UnknownField, "one/track.md"}}},
		{name: "placed twice", files: files(stageOf("Doing", "one", "one")), want: []found{{UnknownField, "one/track.md"}, {Twice, "plan.toml"}}},
		{name: "placed once", files: files(doing), want: []found{{UnknownField, "one/track.md"}}},
	})
}

// An ended list that does not read is its own problem, and a depends-on is
// still judged, naming an ID with no folder no track of the folder; a link at
// the ended list is its one problem, a closed folder and a builds-on then not
// judged.
func TestAnEndedListUnreadLeavesTheDependsOnJudgedAndALinkIsItsOneProblem(t *testing.T) {
	res := (tracksCase{name: "not TOML", files: map[string]string{"one/track.md": trackMD("staged", "depends-on: [ghost]"), "ended.toml": "not toml", "plan.toml": doing},
		want: []found{{Shape, "ended.toml"}, {BadDependency, "one/track.md"}}}).run(t)
	if len(res.Problems) == 2 && !strings.HasSuffix(res.Problems[1].Text, `its depends-on names "ghost", which is no track of the folder`) {
		t.Errorf("the dependency's problem %q", res.Problems[1].Text)
	}
	studio := t.TempDir()
	for file, text := range map[string]string{
		"old/track.md": trackMD("closed"), "one/track.md": trackMD("staged", "builds-on: gone"), "plan.toml": doing,
		"kept.toml": ended(endedAs("gone", "closed"), endedAs("old", "closed")),
	} {
		writeEntry(t, filepath.Join(studio, "tracks", file), text)
	}
	if err := os.Symlink("kept.toml", filepath.Join(studio, "tracks/ended.toml")); err != nil {
		t.Fatal(err)
	}
	res = Tracks(studio, TracksAt{})
	if got := foundIn(res); !slices.Equal(got, []found{{Link, "tracks/ended.toml"}}) {
		t.Errorf("a link at the ended list: %v\n%s", got, strings.Join(warnings(res), "\n"))
	}
}

// A track placed twice in the last synced commit's plan moves by its first
// placement: from Doing, where it was first, to Roadmap; a synced plan that
// reads beside a current one that does not names no move.
func TestATrackPlacedTwiceMovesByItsFirstPlacement(t *testing.T) {
	was, _, _ := planOf([]byte(stageOf("Doing", "a") + sectionOf("roadmap", "a")))
	now, _, _ := planOf([]byte(sectionOf("roadmap", "a")))
	if got := moves(was.placed, now.placed); !slices.Equal(got, []Move{{"a", "Doing", "Roadmap"}}) {
		t.Errorf("moves %v", got)
	}
	res := (tracksCase{name: "a current plan that does not read", files: map[string]string{"one/track.md": trackMD("staged"), "plan.toml": "[[stage]\n"},
		synced: TracksAt{Plan: []byte(stageOf("Doing", "one"))}, want: []found{{Shape, "plan.toml"}}}).run(t)
	if res.Moves != nil {
		t.Errorf("moves since a synced plan, the current one unread: %v", res.Moves)
	}
}

// A track's owner is held to nothing but being given, words that are no
// handle among them, and files beside a track's track.md are passed over.
func TestATracksOwnerIsAnyTextAndFilesBesideItsFilePass(t *testing.T) {
	runTracks(t, []tracksCase{{name: "owners that are no handle, and files beside", files: map[string]string{
		"one/track.md": strings.Replace(trackMD("staged"), "owner: person", "owner: the Chief", 1), "one/notes.md": "notes\n", "one/steps.md": "steps\n",
		"two/track.md": strings.Replace(trackMD("staged"), "owner: person", "owner: someone", 1), "plan.toml": stageOf("Doing", "one", "two"),
	}}})
}

// The ended list is read within 1 MiB: one of 1,048,576 bytes of good
// entries is read, and one of 1,048,577 refused, naming the bound.
func TestTheEndedListIsReadWithin1MiB(t *testing.T) {
	// sized is an ended list of good entries, n bytes whole, its last entry's
	// title the padding.
	sized := func(n int) string {
		var b strings.Builder
		for i := 0; b.Len() < n-200; i++ {
			fmt.Fprintf(&b, "[[track]]\nid = \"t%06d\"\ntitle = \"A track\"\nhow = \"closed\"\ndate = 2026-01-05\n", i)
		}
		last := "[[track]]\nid = \"zz\"\ntitle = \"\"\nhow = \"closed\"\ndate = 2026-01-05\n"
		return b.String() + strings.Replace(last, `""`, `"`+strings.Repeat("a", n-b.Len()-len(last))+`"`, 1)
	}
	if len(sized(1048576)) != 1048576 || len(sized(1048577)) != 1048577 {
		t.Fatalf("the lists are %d and %d bytes", len(sized(1048576)), len(sized(1048577)))
	}
	res := (tracksCase{name: "1,048,576 bytes", files: map[string]string{"ended.toml": sized(1048576), "plan.toml": ""}}).run(t)
	if !slices.ContainsFunc(res.Read, func(f File) bool { return f.Path == "tracks/ended.toml" }) {
		t.Errorf("the ended list was not read: %v", res.Read)
	}
	(tracksCase{name: "1,048,577 bytes", files: map[string]string{"ended.toml": sized(1048577), "plan.toml": ""},
		want: []found{{Unreadable, "ended.toml"}}, says: "it is 1048577 bytes, over the 1048576 allowed"}).run(t)
}

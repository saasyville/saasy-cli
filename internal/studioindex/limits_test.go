package studioindex

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// builtinBudgets are saasy's own budgets, read as the sync reads them.
func builtinBudgets() (templates.Budgets, error) {
	raw, _, err := templates.Read(templates.Set{}, templates.BudgetsFile)
	if err != nil {
		return templates.Budgets{}, err
	}
	return templates.ParseBudgets(raw)
}

// lines is n lines of text.
func lines(n int) string { return strings.Repeat("A line.\n", n) }

func skillHeader(name string) string {
	return "---\nname: " + name + "\ndescription: Check the plan\n---\n"
}

func TestChangedSkillsAreHeldToTheParsersBytesFormAndFolder(t *testing.T) {
	head := skillHeader("plan")
	sized := func(n int) string { return head + strings.Repeat("a", n-len(head)) }
	for _, tc := range []struct {
		row, role, text string
		kind            Kind
		facts           []string
		mend            string
	}{
		{"at the byte limit", "builder", sized(16384), "", nil, ""},
		{"one byte over", "builder", sized(16385), PastLimit, []string{"16385", "bytes", "16384"}, "shorten"},
		{"fewer characters but more bytes", "shared", head + strings.Repeat("é", 8200), PastLimit, []string{"bytes", "16384"}, "shorten"},
		{"past both sizes", "architect", sized(20001), PastLimit, []string{"20001", "bytes", "16384"}, "files beside"},
		{"past the read bound too", "builder", sized(maxJudged + 1), PastLimit, []string{"bytes", "16384"}, "shorten"},
		{"shell block", "builder", head + "Read !`date`", NotPlain, []string{"shell block"}, "shell"},
		{"unknown key", "architect", strings.Replace(head, "name:", "hooks: a\nname:", 1), NotPlain, []string{"hooks", "not allowed"}, "description"},
		{"another name", "shared", skillHeader("read"), Shape, []string{"plan", "read"}, "match"},
		{"no session", "unused", "no front matter", "", nil, ""},
	} {
		t.Run(tc.row, func(t *testing.T) {
			studio := t.TempDir()
			file := "skills/" + tc.role + "/plan/SKILL.md"
			writeEntry(t, filepath.Join(studio, file), tc.text)
			res := Limits(studio, Change{Paths: []string{file}}, builtinBudgets)
			if tc.kind == "" {
				if len(res.Problems) != 0 || len(res.Read) != 1 || res.Read[0].Path != file {
					t.Errorf("expected the tier to take %s, got %+v", file, res)
				}
				return
			}
			if len(res.Problems) != 1 || res.Problems[0].File != file || res.Problems[0].Kind != tc.kind {
				t.Fatalf("want one %s for %s, got %+v", tc.kind, file, res.Problems)
			}
			p := res.Problems[0]
			testutil.SaysEach(t, file, p.Text, tc.facts...)
			testutil.SaysEach(t, file, p.Mend, tc.mend)
			if tc.kind == PastLimit && tc.role != "architect" {
				testutil.SaysEach(t, file, p.Mend, "two")
				if strings.Contains(p.Mend, "beside") {
					t.Errorf("a Builder only gets SKILL.md: %s", p.Mend)
				}
			}
		})
	}
}

func TestChangedLinksInPlaceOfSkillsAreRefusedAtEveryDepth(t *testing.T) {
	for _, file := range []string{"skills", "skills/architect", "skills/shared/plan", "skills/builder/plan/SKILL.md"} {
		t.Run(file, func(t *testing.T) {
			studio := t.TempDir()
			link := filepath.Join(studio, file)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("missing", link); err != nil {
				t.Fatal(err)
			}
			res := Limits(studio, Change{Paths: []string{file}}, builtinBudgets)
			if len(res.Problems) != 1 || res.Problems[0].File != file || res.Problems[0].Kind != Link {
				t.Fatalf("link: %+v", res.Problems)
			}
			testutil.SaysEach(t, file, res.Problems[0].Text, "link")
			testutil.SaysEach(t, file, res.Problems[0].Mend, "plain")
		})
	}
}

func TestSkillNamesMustBeUniqueWithinEachRolesFoldersIncludingBuiltIns(t *testing.T) {
	const (
		architect = "skills/architect/plan/SKILL.md"
		builder   = "skills/builder/plan/SKILL.md"
		shared    = "skills/shared/plan/SKILL.md"
		builtin   = "skills/shared/saasy-ticket/SKILL.md"
	)
	for _, tc := range []struct {
		row, changed, other string
		both, conflict      bool
	}{
		{"architect changed", architect, shared, false, true},
		{"shared changed", shared, architect, false, true},
		{"both changed", builder, shared, true, true},
		{"separate roles", architect, builder, true, false},
		{"built-in", builtin, "", false, true},
	} {
		t.Run(tc.row, func(t *testing.T) {
			studio := t.TempDir()
			change := Change{Paths: []string{tc.changed}}
			writeEntry(t, filepath.Join(studio, tc.changed), skillHeader(filepath.Base(filepath.Dir(tc.changed))))
			if tc.other != "" {
				writeEntry(t, filepath.Join(studio, tc.other), skillHeader("plan"))
			}
			if tc.both {
				change.Paths = append(change.Paths, tc.other)
			}
			res := Limits(studio, change, builtinBudgets)
			if !tc.conflict {
				if len(res.Problems) != 0 {
					t.Errorf("separate roles: %+v", res.Problems)
				}
				return
			}
			if len(res.Problems) != 1 || res.Problems[0].Kind != NameTaken {
				t.Fatalf("want one name conflict, got %+v", res.Problems)
			}
			p := res.Problems[0]
			if tc.other == "" {
				tc.other = "built-in " + builtin
			}
			// The built-in skill's path holds the studio's, so each is looked
			// for apart from the other.
			testutil.SaysEach(t, tc.row, p.Text, tc.other)
			testutil.SaysEach(t, tc.row, strings.Replace(p.Text, tc.other, "", 1), tc.changed)
			if p.File != tc.changed {
				t.Errorf("the problem is at %s, want %s", p.File, tc.changed)
			}
			testutil.SaysEach(t, tc.row, p.Mend, "rename")
		})
	}
}

// The size limits refuse a file the change adds or changes past its tier's
// lines, or past its characters, each a Unicode code point, naming its size,
// its tier and the tier's two limits, and the mend for the file's kind; one
// line of 41,000 characters in a living spec of 30 lines is past its
// characters. A file past its limit that the change leaves alone, a path no
// tier matches, an index the sync writes, a copy a pull kept, and a file
// removed are not judged; Read holds each file judged by its size or as a
// skill and no other.
func TestTheSizeLimitsRefuseAFileChangedPastItsLinesOrItsCharacters(t *testing.T) {
	studio := t.TempDir()
	oneLong := lines(29) + strings.Repeat("x", 41000) + "\n"
	files := map[string]string{
		"blueprints/index.md":                  lines(101),
		"blueprints/specs/runner.md":           oneLong,
		"blueprints/decisions/2026-01-02-a.md": strings.Repeat("é", 99999) + "\n",
		"blueprints/domain/glossary.md":        strings.Repeat("é", 100001),
		"blueprints/gotchas.md":                lines(500),
		"blueprints/knowledge/architecture.md": lines(500),
		"blueprints/decisions/index.md":        lines(500),
		"blueprints/specs/index.md":            lines(500),
		"tracks/index.md":                      lines(500),
		"blueprints/index.md.remote":           lines(500),
		"skills/architect/plan/SKILL.md":       skillHeader("plan") + lines(496),
	}
	for name, text := range files {
		writeEntry(t, filepath.Join(studio, filepath.FromSlash(name)), text)
	}
	change := Change{
		Paths: append(slices.Sorted(func(yield func(string) bool) {
			for name := range files {
				if !yield(name) {
					return
				}
			}
		}), "blueprints/removed.md"),
		// The gotchas are past their tier, and the last synced commit holds
		// them as they stand.
		Held: map[string]string{"blueprints/gotchas.md": blobID([]byte(lines(500)))},
	}
	res := Limits(studio, change, builtinBudgets)
	got := map[string]Problem{}
	for _, p := range res.Problems {
		if p.Kind != PastLimit {
			t.Errorf("a problem of another kind: %+v", p)
		}
		got[p.File] = p
	}
	for file, text := range map[string]string{
		"blueprints/index.md":           "it is 101 lines and 808 characters, past the always-loaded tier's 100 lines and 10000 characters",
		"blueprints/specs/runner.md":    "it is 30 lines and 41233 characters, past the living-specs tier's 400 lines and 40000 characters",
		"blueprints/domain/glossary.md": "it is 1 line and 100001 characters, past the reference tier's 400 lines and 100000 characters",
	} {
		if got[file].Text != text {
			t.Errorf("%s: %q, want %q", file, got[file].Text, text)
		}
		delete(got, file)
	}
	for file := range got {
		t.Errorf("%s was refused: %+v", file, got[file])
	}
	mends := map[string]string{
		"blueprints/index.md":           "move detail into the files it points to, keeping it a page of pointers, then sync again",
		"blueprints/specs/runner.md":    "split its area into two areas, each a living spec of its own name and code: a statement the last synced commit holds keeps its ID as it moves, and one new since then is numbered in the code of the spec it lands in; where the last synced commit holds the spec, list its old code in blueprints/specs/retired.toml, and where it does not, write the spec as two areas, each numbering its own, then sync again",
		"blueprints/domain/glossary.md": "split it into a folder of the same name beside it, glossary/, holding its index.md and its parts, then sync again",
	}
	for _, p := range res.Problems {
		if want := mends[p.File]; p.Mend != want {
			t.Errorf("%s: the mend %q, want %q", p.File, p.Mend, want)
		}
	}
	var read []string
	for _, f := range res.Read {
		read = append(read, f.Path)
		if f.Object != blobID([]byte(files[f.Path])) {
			t.Errorf("%s read as %s", f.Path, f.Object)
		}
	}
	if want := []string{"blueprints/decisions/2026-01-02-a.md", "blueprints/domain/glossary.md", "blueprints/index.md", "blueprints/specs/runner.md", "skills/architect/plan/SKILL.md"}; !slices.Equal(read, want) {
		t.Errorf("judged %q, want %q", read, want)
	}
}

func TestHandoffsHaveWorkingLimitsButNoCitationWarnings(t *testing.T) {
	const cites = "PR 12 at abc1234\n"
	for _, tc := range []struct {
		name, text, past string
	}{
		{"200 lines", cites + lines(199), ""},
		{"201 lines", cites + lines(200), "201 lines"},
		{"40000 characters", cites + strings.Repeat("é", 40000-len(cites)), ""},
		{"40001 characters", cites + strings.Repeat("é", 40001-len(cites)), "40001 characters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			for _, file := range []string{"handoff.md", "tracks/one/handoff.md"} {
				writeEntry(t, filepath.Join(studio, file), tc.text)
				res := Limits(studio, Change{Paths: []string{file}}, builtinBudgets)
				if len(res.Read) != 1 || res.Read[0].Path != file {
					t.Errorf("%s was not judged by size", file)
				}
				if tc.past == "" {
					if len(res.Problems) != 0 {
						t.Errorf("%s at the limit: %+v", file, res.Problems)
					}
					continue
				}
				if len(res.Problems) != 1 || res.Problems[0].Kind != PastLimit || res.Problems[0].File != file {
					t.Errorf("%s past the limit: %+v", file, res.Problems)
					continue
				}
				testutil.SaysEach(t, file, res.Problems[0].Text, tc.past, "working", "200 lines", "40000 characters")
			}
			if got := Citations(studio, Change{}); len(got.Hits) != 0 || len(got.Problems) != 0 {
				t.Errorf("citations in handoffs: %+v", got)
			}
		})
	}
}

// Each kind of file past its tier is refused naming its kind's mend
// (config.SizeMend, whose test holds each one's words), the kinds' mends
// each their own; a part of a split gotchas or criteria file is held to the
// reference tier, as the file was, and one within it is not refused; a living
// spec is held to its own tier's 400 lines and the project's handoff and
// track files to the working tier's 200. A path only an override's tier
// matches takes the split into a folder.
func TestTheSizeLimitsNameTheMendForEachKindOfFile(t *testing.T) {
	studio := t.TempDir()
	past := map[string]int{
		"blueprints/index.md":                  101,
		"tracks/plan.toml":                     401,
		"blueprints/specs/runner.md":           401,
		"blueprints/specs/S-" + "002-thing.md": 401,
		"tracks/first/steps.md":                201,
		"handoff.md":                           201,
		"blueprints/decisions/2026-01-02-a.md": 401,
		"blueprints/gotchas.md":                401,
		"blueprints/gotchas/git.md":            401,
		"criteria/tiers.md":                    401,
		"criteria/marks/levels.md":             401,
		"blueprints/domain/glossary.md":        401,
		"skills/builder/testing/SKILL.md":      501,
		"skills/builder/testing/examples.md":   501,
	}
	within := []string{"blueprints/gotchas/index.md", "criteria/marks/index.md", "blueprints/specs/within.md"}
	var paths []string
	for name, n := range past {
		text := lines(n)
		if name == "skills/builder/testing/SKILL.md" {
			text = skillHeader("testing") + lines(n-4)
		}
		writeEntry(t, filepath.Join(studio, filepath.FromSlash(name)), text)
		paths = append(paths, name)
	}
	for _, name := range within {
		writeEntry(t, filepath.Join(studio, filepath.FromSlash(name)), lines(400))
		paths = append(paths, name)
	}
	res := Limits(studio, Change{Paths: paths}, builtinBudgets)
	refused, mends := map[string]bool{}, map[string]bool{}
	for _, p := range res.Problems {
		if p.Kind != PastLimit || p.Mend != config.SizeMend(p.File, false)+", then sync again" {
			t.Errorf("%s: %+v", p.File, p)
		}
		refused[p.File] = true
		mends[p.Mend] = true
	}
	for name := range past {
		if !refused[name] {
			t.Errorf("%s, past its tier, was not refused", name)
		}
	}
	if len(res.Problems) != len(past) {
		t.Errorf("refused %d, want %d: %+v", len(res.Problems), len(past), res.Problems)
	}
	// The index, the plan, a living spec, the project's handoff, a track's
	// file, a decision, a SKILL.md, and a skill's other file. Six split into folders,
	// each naming its own: the old spec, the gotchas and their part, the two
	// criteria files, and the glossary.
	if want := 8 + 6; len(mends) != want {
		t.Errorf("%d mends, want %d: %v", len(mends), want, mends)
	}
	for name, tier := range map[string]string{
		"blueprints/gotchas/git.md": "past the reference tier's 400 lines", "criteria/marks/levels.md": "past the reference tier's 400 lines",
		"blueprints/specs/runner.md": "it is 401 lines and 3208 characters, past the living-specs tier's 400 lines and 40000 characters",
		"tracks/first/steps.md":      "it is 201 lines and 1608 characters, past the working tier's 200 lines and 40000 characters",
	} {
		for _, p := range res.Problems {
			if p.File == name && !strings.Contains(p.Text, tier) {
				t.Errorf("%s: %q, want it to hold %q", name, p.Text, tier)
			}
		}
	}

	override := func() (templates.Budgets, error) {
		return templates.ParseBudgets([]byte("[[tier]]\nname = \"notes\"\nlines = 2\npaths = [\"blueprints/notes/**\"]\n"))
	}
	writeEntry(t, filepath.Join(studio, "blueprints", "notes", "kept.md"), lines(3))
	res = Limits(studio, Change{Paths: []string{"blueprints/notes/kept.md"}}, override)
	if len(res.Problems) != 1 || res.Problems[0].Mend != "split it into a folder of the same name beside it, kept/, holding its index.md and its parts, then sync again" {
		t.Errorf("a path an override's tier matches: %+v", res.Problems)
	}
}

// A tier with no characters key is held to its lines alone; budgets that
// cannot be read refuse the sync at the first file to judge, and are not read
// where no file is.
func TestTheSizeLimitsReadTheBudgetsWhereAFileIsJudged(t *testing.T) {
	studio := t.TempDir()
	writeEntry(t, filepath.Join(studio, "blueprints", "index.md"), strings.Repeat("x", 50000)+"\n")
	writeEntry(t, filepath.Join(studio, "blueprints", "index.md.remote"), lines(500))
	linesOnly := func() (templates.Budgets, error) {
		return templates.ParseBudgets([]byte("[[tier]]\nname = \"small\"\nlines = 2\npaths = [\"blueprints/index.md\"]\n"))
	}
	if res := Limits(studio, Change{Paths: []string{"blueprints/index.md"}}, linesOnly); len(res.Problems) != 0 {
		t.Errorf("one line of 50,000 characters under a tier with no characters: %v", res.Problems)
	}
	writeEntry(t, filepath.Join(studio, "blueprints", "index.md"), lines(3))
	res := Limits(studio, Change{Paths: []string{"blueprints/index.md"}}, linesOnly)
	if len(res.Problems) != 1 || res.Problems[0].Text != "it is 3 lines and 24 characters, past the small tier's 2 lines (it has no limit in characters)" {
		t.Errorf("three lines under a tier of two: %v", res.Problems)
	}
	calls := 0
	broken := func() (templates.Budgets, error) {
		calls++
		return templates.Budgets{}, errors.New("the charter does not open")
	}
	res = Limits(studio, Change{Paths: []string{"blueprints/index.md", "blueprints/index.md.remote", "blueprints/gone.md"}}, broken)
	if calls != 1 || len(res.Problems) != 1 || res.Problems[0].Kind != Unreadable || res.Problems[0].File != "blueprints/index.md" ||
		!strings.Contains(res.Problems[0].Text, "the size limits it is held to could not be read: the charter does not open") {
		t.Errorf("budgets that cannot be read, %d call(s): %v", calls, res.Problems)
	}
	calls = 0
	if res := Limits(studio, Change{Paths: []string{"blueprints/index.md.remote", "blueprints/gone.md"}}, broken); calls != 0 || len(res.Problems) != 0 {
		t.Errorf("no file to judge, %d call(s): %v", calls, res.Problems)
	}
}

// A name the last synced commit does not hold, a file's without its
// extension and a folder's whole, is refused past 64 characters, each a
// Unicode code point, naming the path and the rename; one it holds is not
// judged, however long, nor a name within 64.
func TestTheNameLimitRefusesANewNamePast64Characters(t *testing.T) {
	studio := t.TempDir()
	long, within := strings.Repeat("a", 65), strings.Repeat("é", 64)
	paths := []string{
		"research/" + long + ".md",
		"research/" + within + ".md",
		"research/" + strings.Repeat("b", 64) + ".markdown",
		"blueprints/" + long + "/index.md",
		"tracks/" + long + "/track.md",
		"tracks/" + long + "/handoff.md",
		"skills/" + strings.Repeat("c", 65),
	}
	for _, p := range paths {
		writeEntry(t, filepath.Join(studio, filepath.FromSlash(p)), "text\n")
	}
	change := Change{Paths: paths,
		// The last synced commit holds the skill and the track's folder:
		// a file changed in it is judged by its own name alone.
		Held:    map[string]string{"skills": "", "skills/" + strings.Repeat("c", 65): "0", "tracks": "", "tracks/" + long: ""},
		Folders: map[string]bool{"skills": true, "tracks": true, "tracks/" + long: true},
	}
	res := Limits(studio, change, builtinBudgets)
	var got []string
	for _, p := range res.Problems {
		if p.Kind != LongName || p.Mend != "rename it within 64 characters, then sync again" {
			t.Errorf("%+v", p)
		}
		got = append(got, p.File+": "+p.Text)
	}
	want := []string{
		"research/" + long + ".md: its file's name, counted without its extension, is 65 characters, past the 64 a name new to the studio may hold",
		"blueprints/" + long + ": its folder's name, counted whole, is 65 characters, past the 64 a name new to the studio may hold",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("refused:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The board is judged as the tracks' builder made it, where it holds other
// bytes than the last synced commit's: past its tier, the problem names the
// plan, the board's size and its tier's limits, and the mend in the plan.
func TestTheBoardIsJudgedByThePlanItIsMadeFrom(t *testing.T) {
	big := []byte(lines(401))
	tracks := Result{Board: boardFile, board: big}
	found := BoardLimit(tracks, Change{}, builtinBudgets)
	if len(found) != 1 || found[0].Kind != PastLimit || found[0].File != "tracks/plan.toml" ||
		found[0].Text != "the board the sync writes from it, tracks/plan.md, is 401 lines and 3208 characters, past the board tier's 400 lines and 40000 characters" ||
		found[0].Mend != "shrink it by ending, dropping, or merging tracks, then sync again" {
		t.Errorf("a board past its tier: %+v", found)
	}
	if found := BoardLimit(tracks, Change{Held: map[string]string{boardFile: blobID(big)}}, builtinBudgets); len(found) != 0 {
		t.Errorf("a board the last synced commit holds as it is: %+v", found)
	}
	if found := BoardLimit(Result{Board: boardFile, board: []byte(lines(400))}, Change{}, builtinBudgets); len(found) != 0 {
		t.Errorf("a board at its tier: %+v", found)
	}
	if found := BoardLimit(Result{}, Change{}, builtinBudgets); len(found) != 0 {
		t.Errorf("no board: %+v", found)
	}
}

// The board passes unjudged where its budgets cannot be read; a board of 400
// lines and 40,000 characters is within its tier, and one of 40,001
// characters is past it.
func TestTheBoardIsHeldToItsTiersCharactersOnlyWhereItsBudgetsRead(t *testing.T) {
	line := strings.Repeat("b", 99) + "\n"
	board := func(more string) Result {
		return Result{Board: boardFile, board: []byte(strings.Repeat(line, 399) + strings.Repeat("b", 99) + more + "\n")}
	}
	if n := len(board("").board); n != 40000 {
		t.Fatalf("the board is %d characters", n)
	}
	broken := func() (templates.Budgets, error) { return templates.Budgets{}, errors.New("the charter does not open") }
	if found := BoardLimit(board("b"), Change{}, broken); len(found) != 0 {
		t.Errorf("a board past its tier, its budgets unread: %+v", found)
	}
	if found := BoardLimit(board(""), Change{}, builtinBudgets); len(found) != 0 {
		t.Errorf("a board of 400 lines and 40,000 characters: %+v", found)
	}
	if found := BoardLimit(board("b"), Change{}, builtinBudgets); len(found) != 1 ||
		found[0].Text != "the board the sync writes from it, tracks/plan.md, is 400 lines and 40001 characters, past the board tier's 400 lines and 40000 characters" {
		t.Errorf("a board of 40,001 characters: %+v", found)
	}
}

// A folder the sync reads back from the last synced commit is crowded past
// 65,536 entries as it stands, the top's .git uncounted: tracks/ holding
// 65,536 is not and holding 65,537 is; the top holding 65,536 and its .git is
// not, and holding 65,537 is, named ".". The sync passes the same bound.
func TestAFolderIsCrowdedPast65536Entries(t *testing.T) {
	if vcs.MaxFolderEntries != 65536 {
		t.Errorf("the bound the sync passes is %d", vcs.MaxFolderEntries)
	}
	studio := t.TempDir()
	tracks := filepath.Join(studio, "tracks")
	if err := os.MkdirAll(filepath.Join(tracks, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	add := func(from, to int) {
		for i := from; i < to; i++ {
			if err := os.WriteFile(filepath.Join(tracks, strconv.Itoa(i)), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(0, 65535)
	if found := Crowded(studio, []string{"tracks"}, 65536); len(found) != 0 {
		t.Errorf("tracks/ holding 65,536 entries: %+v", found)
	}
	add(65535, 65536)
	if found := Crowded(studio, []string{"tracks"}, 65536); len(found) != 1 || found[0].Kind != TooManyEntries || found[0].File != "tracks" {
		t.Errorf("tracks/ holding 65,537 entries: %+v", found)
	}
	// tracks/ as a studio's top: 65,536 entries beside its .git.
	if found := Crowded(tracks, []string{""}, 65536); len(found) != 0 {
		t.Errorf("the top holding 65,536 entries and its .git: %+v", found)
	}
	add(65536, 65537)
	if found := Crowded(tracks, []string{""}, 65536); len(found) != 1 || found[0].Kind != TooManyEntries || found[0].File != "." ||
		!strings.Contains(found[0].Text, "more than 65536 entries") {
		t.Errorf("the top holding 65,537 entries and its .git: %+v", found)
	}
}

// Under a tier of lines alone, a one-line file of 8,388,608 bytes is read and
// passes; one of 8,388,609 is past its tier unread, as more than the bytes
// the sync reads of a file.
func TestAFilePast8MiBIsPastItsTierUnread(t *testing.T) {
	studio := t.TempDir()
	linesOnly := func() (templates.Budgets, error) {
		return templates.ParseBudgets([]byte("[[tier]]\nname = \"small\"\nlines = 2\npaths = [\"blueprints/index.md\"]\n"))
	}
	file, change := filepath.Join(studio, "blueprints", "index.md"), Change{Paths: []string{"blueprints/index.md"}}
	writeEntry(t, file, strings.Repeat("x", 8388607)+"\n")
	if res := Limits(studio, change, linesOnly); len(res.Problems) != 0 || len(res.Read) != 1 {
		t.Errorf("one line of 8,388,608 bytes: %+v, read %v", res.Problems, res.Read)
	}
	writeEntry(t, file, strings.Repeat("x", 8388608)+"\n")
	if res := Limits(studio, change, linesOnly); len(res.Problems) != 1 || res.Problems[0].Kind != PastLimit || len(res.Read) != 0 ||
		res.Problems[0].Text != "it is 8388609 bytes, more than the 8388608 the sync reads of a file, and so past the small tier's limits" {
		t.Errorf("one line of 8,388,609 bytes: %+v, read %v", res.Problems, res.Read)
	}
}

// The staging is held to the files the size limits judged and to no other:
// one changed since is named, one the limits did not read is not.
func TestTheSizeLimitsHoldTheStagingToTheFilesTheyJudged(t *testing.T) {
	studio := t.TempDir()
	writeEntry(t, filepath.Join(studio, "blueprints", "index.md"), "# Index\n")
	writeEntry(t, filepath.Join(studio, "blueprints", "plan.md"), "the plan\n")
	res := Limits(studio, Change{Paths: []string{"blueprints/index.md", "blueprints/plan.md"}}, builtinBudgets)
	staged := map[string]string{"blueprints/index.md": blobID([]byte("# Index, edited\n")), "blueprints/plan.md": blobID([]byte("another plan\n")), "skills/new.md": "0"}
	if got := res.Unchecked(staged); len(got) != 1 || got[0] != (Unchecked{Path: "blueprints/index.md", How: "changed"}) {
		t.Errorf("unchecked %v", got)
	}
	staged["blueprints/index.md"] = blobID([]byte("# Index\n"))
	if got := res.Unchecked(staged); len(got) != 0 {
		t.Errorf("staged as judged: %v", got)
	}
}

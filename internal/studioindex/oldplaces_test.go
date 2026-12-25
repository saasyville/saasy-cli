package studioindex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

const (
	oldCriteriaFolder = "blueprints/criteria"
	handbookFile      = "blueprints/domain/layers/handbook.md"
	handbookParts     = "blueprints/domain/layers/handbook"
)

// A studio that keeps a file at any depth of the criteria's old folder is
// refused once for the folder, and one whose handbook has a level-two heading
// Rules, in any letter case, once for each file that has one, the handbook in
// one file, in parts, or in both. Nothing else in either is refused: folders
// that hold no file, a heading of another level or one in code or a quote, and
// an item of a list, with an ID or without, whatever its form. A studio that
// has moved, or that never had either, is refused nothing. Each file of the
// handbook, and none other, is among those read.
func TestAStudioThatKeepsAnOldPlaceIsRefused(t *testing.T) {
	const ruled = "# Handbook\n\n## Rules\n\n- **One** (`one`). A rule.\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []found
	}{
		{"neither", map[string]string{"blueprints/index.md": "# Studio\n"}, nil},
		{"moved", map[string]string{"criteria/tiers.md": "# Tiers\n", "rules/project.md": "# Rules\n\n## Rules\n\n" + ruleItem("one"), "rules/roles.toml": ruleRow("one", "architect"), handbookFile: "# Handbook\n\nHow we work.\n"}, nil},
		{"criteria", map[string]string{oldCriteriaFolder + "/tiers.md": "# Tiers\n", oldCriteriaFolder + "/reader-shadows.toml": ""}, []found{{OldPlace, oldCriteriaFolder}}},
		{"criteria in a folder below, no Markdown", map[string]string{oldCriteriaFolder + "/marks/deep/notes.txt": ""}, []found{{OldPlace, oldCriteriaFolder}}},
		{"a hidden file there", map[string]string{oldCriteriaFolder + "/.keep": ""}, []found{{OldPlace, oldCriteriaFolder}}},
		{"a file beside the folder, of its name", map[string]string{oldCriteriaFolder + ".md": "# Criteria\n"}, nil},

		{"the heading in one file", map[string]string{handbookFile: ruled}, []found{{OldPlace, handbookFile}}},
		{"with no rule under it", map[string]string{handbookFile: "## Rules\n"}, []found{{OldPlace, handbookFile}}},
		{"in another letter case", map[string]string{handbookFile: "# H\n\n## RULES\n"}, []found{{OldPlace, handbookFile}}},
		{"underlined", map[string]string{handbookFile: "Rules\n-----\n\nWords.\n"}, []found{{OldPlace, handbookFile}}},
		{"twice in one file", map[string]string{handbookFile: ruled + "\n## rules\n"}, []found{{OldPlace, handbookFile}}},
		{"in two parts of three", map[string]string{handbookParts + "/a.md": ruled, handbookParts + "/b.md": "# B\n", handbookParts + "/c.md": "## rules\n"}, []found{{OldPlace, handbookParts + "/a.md"}, {OldPlace, handbookParts + "/c.md"}}},
		{"in the one file and in a part", map[string]string{handbookFile: ruled, handbookParts + "/a.md": ruled}, []found{{OldPlace, handbookFile}, {OldPlace, handbookParts + "/a.md"}}},
		{"in files that are none of the handbook's", map[string]string{"blueprints/domain/layers/other.md": ruled, handbookParts + "/notes.txt": ruled, handbookParts + "/deep/a.md": ruled}, nil},

		{"one file and parts, with no such heading", map[string]string{handbookFile: "# H\n", handbookParts + "/a.md": "# A\n"}, nil},
		{"a heading of another level or other words", map[string]string{handbookFile: "# Rules\n\n### Rules\n\n## Rules of thumb\n\n## The Rules\n"}, nil},
		{"the heading in code, a comment, and a quote", map[string]string{handbookFile: "```\n## Rules\n```\n\n<!--\n## Rules\n-->\n\n> ## Rules\n"}, nil},
		{"items of every form", map[string]string{handbookFile: "# H\n\n- **One** (`one`). An ID.\n- **Again** (`one`). Twice.\n- **Two**. None.\n- plain\n- **Tight**(`tight`). x\n- **Bad** (`Bad_ID`). x\n- **Ours** (`saasy-steps`). x\n- **Old** (`the-codes-way`). x\n"}, nil},

		{"both", map[string]string{oldCriteriaFolder + "/tiers.md": "# Tiers\n", handbookFile: ruled}, []found{{OldPlace, oldCriteriaFolder}, {OldPlace, handbookFile}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := OldPlaces(studioOf(t, tc.files))
			if got := foundIn(res); !slices.Equal(got, tc.want) {
				t.Errorf("refused %v, want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
			var read, handbook []string
			for _, f := range res.Read {
				read = append(read, f.Path)
				if f.Object != blobID([]byte(tc.files[f.Path])) {
					t.Errorf("%s was read as other bytes", f.Path)
				}
			}
			for name := range tc.files {
				if name == handbookFile || filepath.Dir(name) == handbookParts && strings.HasSuffix(name, ".md") {
					handbook = append(handbook, name)
				}
			}
			slices.Sort(read)
			slices.Sort(handbook)
			if !slices.Equal(read, handbook) || res.Index != "" {
				t.Errorf("read %q, want %q; index %q", read, handbook, res.Index)
			}
		})
	}
}

// Each refusal says where what it found goes: the criteria's names a file that
// still stands there and the folder at the top; the handbook's names the
// heading as written and its line, and the two files a rule goes into.
func TestAnOldPlacesRefusalSaysWhereItsFilesGo(t *testing.T) {
	res := OldPlaces(studioOf(t, map[string]string{
		oldCriteriaFolder + "/marks/levels.md": "# Levels\n",
		handbookFile:                           "# Handbook\n\n```\n## Rules\n```\n\n## RULES\n\n- **One** (`one`).\n",
	}))
	if len(res.Problems) != 2 {
		t.Fatalf("refused %v", res.Problems)
	}
	criteria, rules := res.Problems[0], res.Problems[1]
	testutil.SaysEach(t, "the criteria's refusal", criteria.Text, `"marks/levels.md"`, "criteria/")
	testutil.SaysEach(t, "its mend", criteria.Mend, "move the folder to criteria/", "the studio's top")
	testutil.SaysEach(t, "the handbook's refusal", rules.Text, "line 7:", `"RULES"`, "no rule from the handbook")
	testutil.SaysEach(t, "its mend", rules.Mend, "rules/project.md", "its table in rules/roles.toml", "take the heading out")
}

// A folder of the criteria's old place that holds no file, or only folders
// that hold none, is refused nothing. A link in it is a file git keeps, and so
// is refused; one in the folder's own place, or a file there, is refused as no
// plain folder, its mend saying where the criteria go.
func TestTheCriteriasOldFolderIsRefusedForWhatItHolds(t *testing.T) {
	empty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(empty, oldCriteriaFolder, "marks", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if res := OldPlaces(empty); len(res.Problems) > 0 {
		t.Errorf("a folder with no file: %v", res.Problems)
	}
	link := func(studio, target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(studio, name)); err != nil {
			t.Fatal(err)
		}
	}
	link(empty, "elsewhere", oldCriteriaFolder+"/marks/linked")
	if res := OldPlaces(empty); !slices.Equal(foundIn(res), []found{{OldPlace, oldCriteriaFolder}}) {
		t.Errorf("a link in the folder: %v", res.Problems)
	}

	linked := studioOf(t, map[string]string{"blueprints/index.md": "# Studio\n", "criteria/tiers.md": "# Tiers\n"})
	link(linked, "../criteria", oldCriteriaFolder)
	for name, studio := range map[string]string{"a link": linked, "a file": studioOf(t, map[string]string{oldCriteriaFolder: "x\n"})} {
		res := OldPlaces(studio)
		if !slices.Equal(foundIn(res), []found{{Unreadable, oldCriteriaFolder}}) {
			t.Fatalf("%s in the folder's place: %v", name, res.Problems)
		}
		testutil.SaysEach(t, "its mend", res.Problems[0].Mend, "take it out", "criteria/", "the studio's top")
	}
}

// A file of the handbook that cannot be read as a plain one is refused as it
// stands, since a heading in it would go unsaid: a link, one whose name holds
// a character that draws nothing, and the handbook's folder where it is a
// link. The parts beside it are judged all the same.
func TestAHandbookFileThatCannotBeReadIsRefused(t *testing.T) {
	unseen := "a" + string(rune(0x200b)) + ".md"
	studio := studioOf(t, map[string]string{
		"elsewhere.md":               "# H\n",
		handbookParts + "/b.md":      "## Rules\n",
		handbookParts + "/" + unseen: "# H\n",
	})
	if err := os.Symlink("../../../elsewhere.md", filepath.Join(studio, handbookFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../../elsewhere.md", filepath.Join(studio, handbookParts, "c.md")); err != nil {
		t.Fatal(err)
	}
	want := []found{{Link, handbookFile}, {UnprintableName, handbookParts + "/" + unseen}, {OldPlace, handbookParts + "/b.md"}, {Link, handbookParts + "/c.md"}}
	if res := OldPlaces(studio); !slices.Equal(foundIn(res), want) {
		t.Errorf("refused %v, want %v", res.Problems, want)
	}

	folder := studioOf(t, map[string]string{"elsewhere/a.md": "# H\n", "blueprints/domain/layers/other.md": "# O\n"})
	if err := os.Symlink("../../../elsewhere", filepath.Join(folder, handbookParts)); err != nil {
		t.Fatal(err)
	}
	if res := OldPlaces(folder); !slices.Equal(foundIn(res), []found{{Unreadable, handbookParts}}) {
		t.Errorf("a link in the folder's place: %v", res.Problems)
	}
}

// What the check read is held to what is staged: a handbook that takes the old
// heading back, a part added, and a file put in the criteria's old folder,
// each since the check, are named; a file beside the handbook is not its own.
func TestTheOldPlacesAreHeldToWhatIsStaged(t *testing.T) {
	for p, want := range map[string]bool{
		handbookFile:                         true,
		handbookParts + "/rules.md":          true,
		oldCriteriaFolder:                    true,
		oldCriteriaFolder + "/tiers.md":      true,
		oldCriteriaFolder + "/marks/deep.md": true,
		oldCriteriaFolder + ".md":            false,
		"criteria/tiers.md":                  false,
		"blueprints/domain/layers/other.md":  false,
		handbookParts + "/notes.txt":         false,
		handbookParts + "/deep/one.md":       false,
	} {
		if got := judgesOldPlaces(p); got != want {
			t.Errorf("judges %s: %v; want %v", p, got, want)
		}
	}
	studio := studioOf(t, map[string]string{handbookFile: "# H\n"})
	res := OldPlaces(studio)
	if found := res.Compare(studio, map[string]string{handbookFile: blobID([]byte("# H\n"))}); len(found) > 0 {
		t.Errorf("staged as read: %v", found)
	}
	staged := map[string]string{handbookFile: blobID([]byte("## Rules\n")), handbookParts + "/a.md": blobID([]byte("## Rules\n")), oldCriteriaFolder + "/tiers.md": blobID([]byte("x\n"))}
	for file := range staged {
		writeEntry(t, filepath.Join(studio, file), map[bool]string{true: "x\n", false: "## Rules\n"}[strings.HasPrefix(file, oldCriteriaFolder)])
	}
	var since []string
	for _, p := range res.Compare(studio, staged) {
		if p.Kind != ChangedSince {
			t.Errorf("%v", p)
		}
		since = append(since, p.File)
	}
	slices.Sort(since)
	if want := []string{oldCriteriaFolder + "/tiers.md", handbookFile, handbookParts + "/a.md"}; !slices.Equal(since, want) {
		t.Errorf("changed since the check: %q, want %q", since, want)
	}
}

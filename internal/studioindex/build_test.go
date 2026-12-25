package studioindex

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// indexFixture is a builder's folder holding one good entry, file, and the
// files beside it the format needs, by their names in the folder.
type indexFixture struct {
	name, dir, file, text, field, value string
	build                               func(string) Result
	beside                              map[string]string
}

var indexFixtures = []indexFixture{
	{"decisions", "blueprints/decisions", "2026-01-02-example-first-choice.md", "---\nlayer: framework\nkeeps-guarantee: yes\nstatus: intact\n---\n# First choice\n", "layer", "framework", written(func(s string) Result { return Decisions(s, nil) }), nil},
	{"tracks", "tracks", "first/track.md", "---\ntitle: First track\nstatus: opened\nowner: person\ncreated: 2026-01-02\nopened: 2026-01-03\n---\n", "title", "First track", written(func(s string) Result { return Tracks(s, TracksAt{}) }),
		map[string]string{"plan.toml": stageOf("People can run a ticket", "first")}},
	{"research", "research", "first.md", "---\ntrack: first\ndate: 2026-01-02\nignored: anything\n---\n# First report\n", "track", "first", written(Research), nil},
}

// write puts the fixture's entry, and the files beside it, in studio.
func (f indexFixture) write(t *testing.T, studio string) {
	t.Helper()
	writeEntry(t, filepath.Join(studio, f.dir, f.file), f.text)
	for file, text := range f.beside {
		writeEntry(t, filepath.Join(studio, f.dir, file), text)
	}
}

// writes are the files the fixture's builder writes, by their paths from the
// studio's top: its index, and the tracks' board beside it.
func (f indexFixture) writes() []string {
	if f.name == "tracks" {
		return []string{f.dir + "/index.md", f.dir + "/plan.md"}
	}
	return []string{f.dir + "/index.md"}
}

// written is a builder whose index is written once it is built, as the sync
// writes it.
func written(build func(string) Result) func(string) Result {
	return func(studio string) Result {
		res := build(studio)
		res.Write(studio)
		return res
	}
}

// warnings are a result's problems as the sync says them.
func warnings(res Result) []string {
	var said []string
	for _, p := range res.Problems {
		said = append(said, p.String())
	}
	return said
}

func writeEntry(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readIndex(t *testing.T, studio, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(studio, dir, "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestIndexesListSortedEntries(t *testing.T) {
	for _, tc := range []struct {
		indexFixture
		entries map[string]string
		want    string
	}{
		{indexFixtures[0], map[string]string{
			"2026-01-03-example-second-choice.md": "---\nlayer: handbook\nstatus: revised\nrevises: [2026-01-01-example-old-choice]\n---\n## Second choice\n\n*Revised by 2026-01-04-example-third-choice.*\n\n# Later heading\n",
			"2026-01-01-example-old-choice.md":    "---\nlayer: built | in\nstatus: superseded\n---\n# Old | choice\n\n*Superseded by 2026-01-03-example-second-choice.*\n",
			"2026-01-04-example-third-choice.md":  "---\nlayer: handbook\nstatus: intact\nrevises: [2026-01-03-example-second-choice]\n---\n# Third choice\n",
		}, "# Decisions\n\n`saasy studio sync` writes this index from the files; edits by hand are lost.\n\n| ID | Title | Layer | Status |\n| --- | --- | --- | --- |\n| [2026-01-01-example-old-choice](./2026-01-01-example-old-choice.md) | Old \\| choice | built \\| in | superseded |\n| [2026-01-02-example-first-choice](./2026-01-02-example-first-choice.md) | First choice | framework | intact |\n| [2026-01-03-example-second-choice](./2026-01-03-example-second-choice.md) | Second choice | handbook | revised |\n| [2026-01-04-example-third-choice](./2026-01-04-example-third-choice.md) | Third choice | handbook | intact |\n"},
		{indexFixtures[1], map[string]string{
			"zebra/track.md":  "---\ntitle: Zebra | track\nstatus: staged\nowner: one | two\ncreated: 2026-01-01\n---\n",
			"alpha/track.md":  "---\ntitle: Alpha\nstatus: exploratory\nowner: person\ncreated: 2026-01-01\n---\n",
			"middle/track.md": "---\ntitle: Middle\nstatus: roadmapped\nowner: person\ncreated: 2026-01-01\n---\n",
			"closed/track.md": "---\ntitle: Closed\nstatus: closed\nowner: person\ncreated: 2026-01-01\n---\n",
			"gone/track.md":   "---\ntitle: Gone\nstatus: dropped\nowner: person\ncreated: 2026-01-01\n---\n",
			"plan.toml":       stageOf("People can run a ticket", "first", "zebra") + sectionOf("roadmap", "middle") + sectionOf("explorations", "alpha"),
			"ended.toml":      "[[track]]\nid = \"closed\"\ntitle = \"Closed\"\nhow = \"closed\"\ndate = 2026-01-05\n\n[[track]]\nid = \"gone\"\ntitle = \"Gone\"\nhow = \"dropped\"\ndate = 2026-01-06\nnote = \"too early\"\n",
		}, "# Tracks\n\n`saasy studio sync` writes this index from the files; edits by hand are lost.\n\n| ID | Title | Status | Owner |\n| --- | --- | --- | --- |\n| [alpha](./alpha/track.md) | Alpha | exploratory | person |\n| [first](./first/track.md) | First track | opened | person |\n| [middle](./middle/track.md) | Middle | roadmapped | person |\n| [zebra](./zebra/track.md) | Zebra \\| track | staged | one \\| two |\n"},
		{indexFixtures[2], map[string]string{
			"zebra.md": "---\ntrack: next | track\ndate: yesterday | today\n---\n## Zebra | report\n# Later heading\n",
			"alpha.md": "---\ntrack: other\ndate: 2026-01-01\n---\n# Alpha report\n",
		}, "# Research\n\n`saasy studio sync` writes this index from the files; edits by hand are lost.\n\n| Name | Title | Track | Date |\n| --- | --- | --- | --- |\n| [alpha](./alpha.md) | Alpha report | other | 2026-01-01 |\n| [first](./first.md) | First report | first | 2026-01-02 |\n| [zebra](./zebra.md) | Zebra \\| report | next \\| track | yesterday \\| today |\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			tc.write(t, studio)
			for file, text := range tc.entries {
				writeEntry(t, filepath.Join(studio, tc.dir, file), text)
			}
			writeEntry(t, filepath.Join(studio, tc.dir, "index.md"), "old hand-kept index")
			writeEntry(t, filepath.Join(studio, tc.dir, ".DS_Store"), "ignored")
			writeEntry(t, filepath.Join(studio, tc.dir, "notes.txt"), "ignored")
			if tc.name != "tracks" {
				writeEntry(t, filepath.Join(studio, tc.dir, "nested.md", "ignore.md"), "ignored")
			}
			res := tc.build(studio)
			// An ended track's folder, its row in the ended list, waits for
			// its deletion: a warning, and no other problem.
			var waiting []string
			for _, p := range res.Problems {
				if p.Kind == WaitingDeletion {
					waiting = append(waiting, p.File)
				}
			}
			if !slices.Equal(res.Changed, tc.writes()) || len(warnings(res)) != len(waiting) {
				t.Fatalf("build = %+v", res)
			}
			if tc.name == "tracks" && (!slices.Equal(res.Skipped, []string{"tracks/closed/track.md", "tracks/gone/track.md"}) || !slices.Equal(waiting, res.Skipped)) {
				t.Errorf("ended tracks = %v, waiting %v", res.Skipped, waiting)
			}
			if got := readIndex(t, studio, tc.dir); got != tc.want {
				t.Errorf("index:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestUnchangedIndexesKeepTheirBytesAndFile(t *testing.T) {
	for _, tc := range indexFixtures {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			tc.write(t, studio)
			if res := tc.build(studio); !slices.Equal(res.Changed, tc.writes()) || len(warnings(res)) != 0 {
				t.Fatal(res)
			}
			before := readIndex(t, studio, tc.dir)
			file := filepath.Join(studio, tc.dir, "index.md")
			info, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			if res := tc.build(studio); len(res.Changed) != 0 || len(warnings(res)) != 0 {
				t.Errorf("unchanged index = %+v", res)
			}
			after, err := os.Stat(file)
			if err != nil || !os.SameFile(info, after) || before != readIndex(t, studio, tc.dir) {
				t.Errorf("unchanged index was rewritten: %v", err)
			}
		})
	}
}

func TestIndexesSortByIDsWithoutExtensions(t *testing.T) {
	for _, tc := range indexFixtures {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			id := strings.TrimSuffix(tc.file, ".md")
			longer := id + "-more.md"
			if tc.name == "tracks" {
				id, longer = "first", "first-more/track.md"
			}
			tc.write(t, studio)
			writeEntry(t, filepath.Join(studio, tc.dir, longer), tc.text)
			if tc.name == "tracks" {
				writeEntry(t, filepath.Join(studio, tc.dir, "plan.toml"), stageOf("Doing", "first", "first-more"))
			}
			if res := tc.build(studio); len(warnings(res)) != 0 {
				t.Fatal(res)
			}
			index := readIndex(t, studio, tc.dir)
			short, long := strings.Index(index, "["+id+"]"), strings.Index(index, "["+id+"-more]")
			if short < 0 || long < 0 || short >= long {
				t.Errorf("ID order:\n%s", index)
			}
		})
	}
}

func TestMissingFormatsAreSkipped(t *testing.T) {
	for _, tc := range indexFixtures {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			writeEntry(t, filepath.Join(studio, "blueprints/knowledge/decisions/older.md"), "old layout")
			writeEntry(t, filepath.Join(studio, "results/research/older.md"), "old layout")
			res := tc.build(studio)
			if len(res.Changed)+len(res.Skipped)+len(warnings(res)) != 0 {
				t.Errorf("absent format = %+v", res)
			}
			if _, err := os.Lstat(filepath.Join(studio, tc.dir)); !os.IsNotExist(err) {
				t.Errorf("absent folder was made: %v", err)
			}
		})
	}
}

func TestUnreadableEntriesAreOmittedWithReasons(t *testing.T) {
	for _, fixture := range indexFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			field := fixture.field + ": " + fixture.value
			cases := []struct{ name, text, reason string }{
				{"no front matter", "# Missing fields\n", "front matter"},
				{"unclosed", strings.Replace(fixture.text, "\n---\n", "\n", 1), "not closed"},
				{"missing field", strings.ReplaceAll(fixture.text, field+"\n", ""), "missing field"},
				{"empty field", strings.ReplaceAll(fixture.text, field, fixture.field+":"), "missing field"},
				{"quoted", strings.ReplaceAll(fixture.text, field, fixture.field+": \"words\""), "YAML syntax"},
				{"leading comma", strings.ReplaceAll(fixture.text, field, fixture.field+": ,words"), "YAML syntax"},
				{"mapping", strings.ReplaceAll(fixture.text, field, field+": more"), "YAML syntax"},
				{"comment", strings.ReplaceAll(fixture.text, field, field+" # comment"), "YAML syntax"},
				{"too large", fixture.text + strings.Repeat("x", maxEntry), "over"},
			}
			if fixture.name != "research" {
				text := strings.ReplaceAll(strings.ReplaceAll(fixture.text, "status: intact", "status: unknown"), "status: opened", "status: unknown")
				cases = append(cases, struct{ name, text, reason string }{"unknown status", text, "unknown"})
			}
			if fixture.name != "tracks" {
				text, _, _ := strings.Cut(fixture.text, "# First")
				cases = append(cases, struct{ name, text, reason string }{"missing heading", text + "plain body", "no first heading"})
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					studio := t.TempDir()
					fixture.write(t, studio)
					bad := "2026-01-03-example-bad-choice.md"
					if fixture.name == "tracks" {
						bad = "bad/track.md"
					}
					writeEntry(t, filepath.Join(studio, fixture.dir, bad), tc.text)
					res := fixture.build(studio)
					if !slices.Equal(res.Changed, fixture.writes()) || len(warnings(res)) != 1 || !strings.Contains(warnings(res)[0], fixture.dir+"/"+bad) || !strings.Contains(warnings(res)[0], tc.reason) || !slices.Equal(res.Skipped, []string{fixture.dir + "/" + bad}) {
						t.Fatalf("unreadable entry = %+v; want %s", res, tc.reason)
					}
					index := readIndex(t, studio, fixture.dir)
					if strings.Contains(index, "bad") || !strings.Contains(index, "First") {
						t.Errorf("unreadable entry or lost good entry:\n%s", index)
					}
				})
			}
		})
	}
}

func TestIndexesRefuseLinks(t *testing.T) {
	for _, fixture := range indexFixtures {
		for _, place := range []string{"studio", "folder", "entry", "track file", "blueprints"} {
			if place == "track file" && fixture.name != "tracks" || place == "blueprints" && fixture.name != "decisions" {
				continue
			}
			t.Run(fixture.name+"/"+place, func(t *testing.T) {
				studio := t.TempDir()
				file := filepath.Join(studio, fixture.dir, fixture.file)
				fixture.write(t, studio)
				link := file
				switch place {
				case "studio":
					link = studio
				case "folder":
					link = filepath.Join(studio, fixture.dir)
				case "blueprints":
					link = filepath.Join(studio, "blueprints")
				case "entry":
					if fixture.name == "tracks" {
						link = filepath.Dir(file)
					}
				}
				target := filepath.Join(t.TempDir(), "target")
				if err := os.Rename(link, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
				res := fixture.build(studio)
				if len(warnings(res)) != 1 || !strings.Contains(warnings(res)[0], "link") || len(res.Skipped) != 1 {
					t.Fatalf("link at %s = %+v", place, res)
				}
				// A folder that is a link is one that cannot be opened as a
				// plain one; an entry that is one is a link.
				if want := map[bool]Kind{true: Link, false: Unreadable}[place == "entry" || place == "track file"]; res.Problems[0].Kind != want {
					t.Errorf("link at %s is a problem of kind %s, not %s", place, res.Problems[0].Kind, want)
				}
				if place == "entry" || place == "track file" {
					if strings.Contains(readIndex(t, studio, fixture.dir), "First") {
						t.Error("read through a link")
					}
				} else if len(res.Changed) != 0 {
					t.Errorf("wrote through a folder link: %+v", res)
				}
			})
		}
	}
}

// A studio whose own folder cannot be opened, as one that is a link, is the
// studio's one problem in every builder, whatever folders it holds: its
// file the studio's own, ".", and its mend naming the studio's folder.
func TestAStudioThatCannotBeOpenedIsTheStudiosOwnProblem(t *testing.T) {
	target := t.TempDir()
	for _, fixture := range indexFixtures {
		fixture.write(t, target)
	}
	writeEntry(t, filepath.Join(target, "blueprints/domain/layers/handbook.md"), "## Rules\n\n- **One** (`one`).\n")
	writeEntry(t, filepath.Join(target, "blueprints/criteria/tiers.md"), "# Tiers\n")
	writeEntry(t, filepath.Join(target, "rules/project.md"), "- no ID\n")
	studio := filepath.Join(t.TempDir(), "studio")
	if err := os.Symlink(target, studio); err != nil {
		t.Fatal(err)
	}
	for name, build := range map[string]func(string) Result{
		"decisions":  func(s string) Result { return Decisions(s, []string{"2026-01-02-example-gone-choice"}) },
		"tracks":     func(s string) Result { return Tracks(s, TracksAt{IDs: []string{"gone"}, Ended: []string{"old"}}) },
		"old places": OldPlaces,
		"rules":      func(s string) Result { return Rules(s, nil) },
		"research":   Research,
	} {
		res := build(studio)
		if len(res.Problems) != 1 || res.Problems[0].Kind != Unreadable || res.Problems[0].File != "." || !strings.Contains(res.Problems[0].Mend, "the studio's folder, "+studio+",") {
			t.Errorf("%s: %+v", name, res.Problems)
		}
	}
}

func TestIndexReplacementDoesNotFollowLinks(t *testing.T) {
	for _, tc := range indexFixtures {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			tc.write(t, studio)
			target := filepath.Join(t.TempDir(), "keep.md")
			writeEntry(t, target, "keep this file")
			index := filepath.Join(studio, tc.dir, "index.md")
			if err := os.Symlink(target, index); err != nil {
				t.Fatal(err)
			}
			res := tc.build(studio)
			if !slices.Equal(res.Changed, tc.writes()) || len(warnings(res)) != 0 {
				t.Fatal(res)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "keep this file" {
				t.Errorf("link target changed: %q, %v", got, err)
			}
			if info, err := os.Lstat(index); err != nil || !info.Mode().IsRegular() {
				t.Errorf("index link was not replaced: %v, %v", info, err)
			}
			if !strings.Contains(readIndex(t, studio, tc.dir), "First") {
				t.Error("replacement omitted the entry")
			}
		})
	}
}

// An index that cannot be written is a problem of its own kind, which the
// caller decides on, and the place is left as it was; the tracks' board
// beside it is written all the same.
func TestAnIndexThatCannotBeWrittenIsAProblemAndChangesNothing(t *testing.T) {
	for _, tc := range indexFixtures {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			tc.write(t, studio)
			kept := filepath.Join(studio, tc.dir, "index.md", "keep")
			writeEntry(t, kept, "keep this file")
			res := tc.build(studio)
			if !slices.Equal(res.Changed, tc.writes()[1:]) || len(warnings(res)) != 1 || !strings.Contains(warnings(res)[0], strconv.Quote(tc.dir+"/index.md")+": could not write index") || res.Problems[0].Kind != WriteFailed ||
				!strings.Contains(res.Problems[0].Mend, "make "+tc.dir+"/index.md a plain file or nothing") {
				t.Fatalf("failed write = %+v", res)
			}
			if got, err := os.ReadFile(kept); err != nil || string(got) != "keep this file" {
				t.Errorf("obstructing folder changed: %q, %v", got, err)
			}
			entries, err := os.ReadDir(filepath.Join(studio, tc.dir))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".tmp") {
					t.Errorf("temporary index left behind: %s", e.Name())
				}
			}
		})
	}
}

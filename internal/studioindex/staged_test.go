package studioindex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A file's object ID is git's: the IDs of an empty file and of "hello\n" are
// the ones every git gives them.
func TestAFilesObjectIDIsGits(t *testing.T) {
	for content, want := range map[string]string{
		"":        "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391",
		"hello\n": "ce013625030ba8dba906f756967f9e9ca394464a",
	} {
		if got := blobID([]byte(content)); got != want {
			t.Errorf("blobID(%q) = %s; want %s", content, got, want)
		}
	}
}

// Each builder returns, beside its index and its problems, every file it read
// with the object ID of the bytes it read, one it refused for its content
// among them, and no file it did not read: its index, a file of another
// kind, a nested one, a link.
func TestABuilderReturnsEachFileItReadWithItsObjectID(t *testing.T) {
	for _, fixture := range indexFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			studio := t.TempDir()
			bad := "2026-01-03-example-bad-choice.md"
			if fixture.name == "tracks" {
				bad = "bad/track.md"
			}
			fixture.write(t, studio)
			writeEntry(t, filepath.Join(studio, fixture.dir, bad), "no front matter")
			writeEntry(t, filepath.Join(studio, fixture.dir, "index.md"), "old index")
			writeEntry(t, filepath.Join(studio, fixture.dir, "notes.txt"), "not read")
			writeEntry(t, filepath.Join(studio, fixture.dir, "nested.md", "inner.md"), "not read")
			writeEntry(t, filepath.Join(studio, fixture.dir, "first", "handoff.md"), "not read")
			if err := os.Symlink(fixture.file, filepath.Join(studio, fixture.dir, "2026-01-04-example-linked.md")); err != nil {
				t.Fatal(err)
			}
			res := fixture.build(studio)
			want := []File{
				{Path: fixture.dir + "/" + fixture.file, Object: blobID([]byte(fixture.text))},
				{Path: fixture.dir + "/" + bad, Object: blobID([]byte("no front matter"))},
			}
			for file, text := range fixture.beside {
				want = append(want, File{Path: fixture.dir + "/" + file, Object: blobID([]byte(text))})
			}
			slices.SortFunc(want, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
			got := slices.SortedFunc(slices.Values(res.Read), func(a, b File) int { return strings.Compare(a.Path, b.Path) })
			if !slices.Equal(got, want) || res.Folder != fixture.dir {
				t.Errorf("read %+v in %q; want %+v in %q", got, res.Folder, want, fixture.dir)
			}
		})
	}
}

// What git staged in a builder's folder is held to the files it read and the
// ones it wrote: a file it judges staged and not read, read and not staged,
// staged with other bytes or as no regular file, is named, sorted, the
// tracks' plan, ended list, and board among them; other files of the folder
// are not judged, and an index Write could not put in place is none the
// builder wrote, so one staged there is named.
func TestEachFileStagedOtherwiseThanItWasCheckedIsNamed(t *testing.T) {
	for _, fixture := range indexFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			studio := t.TempDir()
			fixture.write(t, studio)
			res := fixture.build(studio)
			if len(res.Problems) != 0 {
				t.Fatal(res.Problems)
			}
			entry, index := fixture.dir+"/"+fixture.file, fixture.dir+"/index.md"
			added := fixture.dir + "/2026-01-03-example-added-choice.md"
			if fixture.name == "tracks" {
				added = fixture.dir + "/added/track.md"
			}
			raw, err := os.ReadFile(filepath.Join(studio, fixture.dir, "index.md"))
			if err != nil {
				t.Fatal(err)
			}
			checked := map[string]string{entry: blobID([]byte(fixture.text)), index: blobID(raw)}
			for file, text := range fixture.beside {
				checked[fixture.dir+"/"+file] = blobID([]byte(text))
			}
			board := fixture.dir + "/plan.md"
			if fixture.name == "tracks" {
				raw, err := os.ReadFile(filepath.Join(studio, board))
				if err != nil {
					t.Fatal(err)
				}
				checked[board] = blobID(raw)
			}
			with := func(changes map[string]string) map[string]string {
				staged := map[string]string{}
				for p, id := range checked {
					staged[p] = id
				}
				for p, id := range changes {
					if id == "gone" {
						delete(staged, p)
					} else {
						staged[p] = id
					}
				}
				return staged
			}
			other := blobID([]byte("other bytes"))
			type row struct {
				name   string
				staged map[string]string
				want   []Unchecked
			}
			var tracks []row
			if fixture.name == "tracks" {
				plan, ended := fixture.dir+"/plan.toml", fixture.dir+"/ended.toml"
				tracks = []row{
					{"the plan changed", with(map[string]string{plan: other}), []Unchecked{{plan, "changed"}}},
					{"the ended list added", with(map[string]string{ended: other}), []Unchecked{{ended, "added"}}},
					{"the board changed", with(map[string]string{board: other}), []Unchecked{{board, "changed"}}},
					{"the board removed", with(map[string]string{board: "gone"}), []Unchecked{{board, "removed"}}},
					{"the list of another form added", with(map[string]string{fixture.dir + "/ended.md": other}), nil},
					{"a file of a track's folder the builder does not read", with(map[string]string{fixture.dir + "/first/deeper/track.md": other}), nil},
				}
			}
			for _, tc := range append([]row{
				{"as checked", with(nil), nil},
				{"files the builder does not read", with(map[string]string{
					fixture.dir + "/notes.txt": other, fixture.dir + "/nested.md/inner.md": other, fixture.dir + "/first/handoff.md": other, "elsewhere/x.md": other,
				}), nil},
				{"a file added", with(map[string]string{added: other}), []Unchecked{{added, "added"}}},
				{"a file removed", with(map[string]string{entry: "gone"}), []Unchecked{{entry, "removed"}}},
				{"a file changed", with(map[string]string{entry: other}), []Unchecked{{entry, "changed"}}},
				{"a file staged as a link", with(map[string]string{entry: ""}), []Unchecked{{entry, "changed"}}},
				{"the index changed", with(map[string]string{index: other}), []Unchecked{{index, "changed"}}},
				{"the index removed", with(map[string]string{index: "gone"}), []Unchecked{{index, "removed"}}},
				{"several, sorted", with(map[string]string{index: other, entry: "gone", added: other}),
					slices.SortedFunc(slices.Values([]Unchecked{{index, "changed"}, {entry, "removed"}, {added, "added"}}), func(a, b Unchecked) int { return strings.Compare(a.Path, b.Path) })},
			}, tracks...) {
				if got := res.Unchecked(tc.staged); !slices.Equal(got, tc.want) {
					t.Errorf("%s: %v; want %v", tc.name, got, tc.want)
				}
			}

			// An index that could not be written is none the sync wrote:
			// whatever is staged there is named.
			failed := t.TempDir()
			fixture.write(t, failed)
			writeEntry(t, filepath.Join(failed, fixture.dir, "index.md", "keep"), "in the way")
			res = fixture.build(failed)
			if len(res.Problems) != 1 || res.Problems[0].Kind != WriteFailed {
				t.Fatal(res.Problems)
			}
			checked[index] = other
			if got := res.Unchecked(checked); !slices.Equal(got, []Unchecked{{index, "added"}}) {
				t.Errorf("an index not written: %v", got)
			}
		})
	}
}

// The compare's problem for each file named says why: one that still holds
// the bytes the check read is one git stages otherwise than it stands, by a
// rule of .gitattributes where its staged bytes differ and an ignore rule
// where it is left out, its mend that rule; any other changed since the
// check, its mend to sync again.
func TestTheCompareSaysWhetherGitStagesAFileOtherwiseOrItChangedSince(t *testing.T) {
	fixture := indexFixtures[0]
	studio := t.TempDir()
	fixture.write(t, studio)
	second := fixture.dir + "/2026-01-03-example-second-choice.md"
	writeEntry(t, filepath.Join(studio, second), fixture.text)
	res := fixture.build(studio)
	if len(res.Problems) != 0 {
		t.Fatal(res.Problems)
	}
	entry, index := fixture.dir+"/"+fixture.file, fixture.dir+"/index.md"
	raw, err := os.ReadFile(filepath.Join(studio, index))
	if err != nil {
		t.Fatal(err)
	}
	read := blobID([]byte(fixture.text))
	// The entry staged with other bytes and the second left out, both as the
	// check read them; the index staged as written.
	staged := map[string]string{entry: blobID([]byte("other bytes")), index: blobID(raw)}
	got := res.Compare(studio, staged)
	if len(got) != 2 || got[0].Kind != StagedOtherwise || got[0].File != entry || !strings.Contains(got[0].Text, ".gitattributes") || !strings.Contains(got[0].Mend, "remove the rule") ||
		got[1].Kind != StagedOtherwise || got[1].File != second || !strings.Contains(got[1].Text, "ignore rule") || !strings.Contains(got[1].Mend, ".gitignore") {
		t.Fatalf("as the check read them: %+v", got)
	}
	// Changed since the check, the same staging is the studio's change.
	writeEntry(t, filepath.Join(studio, entry), "written after the check")
	if err := os.Remove(filepath.Join(studio, second)); err != nil {
		t.Fatal(err)
	}
	staged[fixture.dir+"/2026-01-04-example-added-choice.md"] = read
	for _, p := range res.Compare(studio, staged) {
		if p.Kind != ChangedSince || !strings.Contains(p.Mend, "sync again") {
			t.Errorf("changed since the check: %+v", p)
		}
	}
	if n := len(res.Compare(studio, staged)); n != 3 {
		t.Errorf("%d problems; want the entry, the second, and the one added", n)
	}
}

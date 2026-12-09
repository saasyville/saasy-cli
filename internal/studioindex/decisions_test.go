package studioindex

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// found is a problem by what a caller reads of it without its words.
type found struct {
	kind Kind
	file string
}

func decisionsFound(t *testing.T, files map[string]string, committed []string) ([]found, Result) {
	t.Helper()
	studio := t.TempDir()
	for name, text := range files {
		writeEntry(t, filepath.Join(studio, "blueprints/decisions", name), text)
	}
	res := Decisions(studio, committed)
	var got []found
	for _, p := range res.Problems {
		got = append(got, found{p.Kind, strings.TrimPrefix(p.File, "blueprints/decisions/")})
		if p.Text == "" || p.Mend == "" {
			t.Errorf("a problem without its words or its mend: %+v", p)
		}
	}
	return got, res
}

func TestDecisionsFindEveryFileThatBreaksTheirFormat(t *testing.T) {
	const good = "---\nlayer: handbook\nstatus: intact\n---\n# Choice\n"
	front := func(fields string) string { return "---\n" + fields + "---\n# Choice\n" }
	long := "2026-01-02-example-" + strings.Repeat("a", 64-len("2026-01-02-example-"))
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []found
	}{
		{"no date", map[string]string{"example-choice.md": good}, []found{{NotAnID, "example-choice.md"}}},
		{"a date that is no day", map[string]string{"2026-02-30-example-choice.md": good}, []found{{NotAnID, "2026-02-30-example-choice.md"}}},
		{"a date in another form", map[string]string{"2026-1-02-example-choice.md": good}, []found{{NotAnID, "2026-1-02-example-choice.md"}}},
		{"no short name", map[string]string{"2026-01-02.md": good, "2026-01-03-.md": good}, []found{{NotAnID, "2026-01-02.md"}, {NotAnID, "2026-01-03-.md"}}},
		{"a capital", map[string]string{"2026-01-02-Example-choice.md": good}, []found{{NotAnID, "2026-01-02-Example-choice.md"}}},
		{"two hyphens", map[string]string{"2026-01-02-example--choice.md": good}, []found{{NotAnID, "2026-01-02-example--choice.md"}}},
		{"a hyphen at the end", map[string]string{"2026-01-02-example-choice-.md": good}, []found{{NotAnID, "2026-01-02-example-choice-.md"}}},
		{"an underscore", map[string]string{"2026-01-02-example_choice.md": good}, []found{{NotAnID, "2026-01-02-example_choice.md"}}},
		{"64 characters", map[string]string{long + ".md": good}, nil},
		{"65 characters", map[string]string{long + "a.md": good}, []found{{NotAnID, long + "a.md"}}},
		{"a misnamed file's own problems", map[string]string{"example-choice.md": front("status: intact\n")}, []found{{NotAnID, "example-choice.md"}, {MissingField, "example-choice.md"}}},
		{"an unknown field", map[string]string{"2026-01-02-example-choice.md": front("layer: handbook\nstatus: intact\nowner: someone\n")}, []found{{UnknownField, "2026-01-02-example-choice.md"}}},
		{"no status", map[string]string{"2026-01-02-example-choice.md": front("layer: handbook\n")}, []found{{MissingField, "2026-01-02-example-choice.md"}}},
		{"no layer", map[string]string{"2026-01-02-example-choice.md": front("status: intact\n")}, []found{{MissingField, "2026-01-02-example-choice.md"}}},
		{"a framework decision that does not say whether it keeps the guarantee", map[string]string{"2026-01-02-example-choice.md": front("layer: framework\nstatus: intact\n")}, []found{{MissingField, "2026-01-02-example-choice.md"}}},
		{"keeps-guarantee neither yes nor no", map[string]string{"2026-01-02-example-choice.md": front("layer: framework\nkeeps-guarantee: true\nstatus: intact\n")}, []found{{UnknownValue, "2026-01-02-example-choice.md"}}},
		{"keeps-guarantee said", map[string]string{"2026-01-02-example-choice.md": front("layer: framework\nkeeps-guarantee: no\nstatus: intact\n")}, nil},
		{"an unknown status", map[string]string{"2026-01-02-example-choice.md": front("layer: handbook\nstatus: active\n")}, []found{{UnknownValue, "2026-01-02-example-choice.md"}}},
		{"no first heading", map[string]string{"2026-01-02-example-choice.md": "---\nlayer: handbook\nstatus: intact\n---\nno title\n"}, []found{{NoHeading, "2026-01-02-example-choice.md"}}},
		{"a value that is not plain", map[string]string{"2026-01-02-example-choice.md": front("layer: ~\nstatus: intact\n")}, []found{{NotPlain, "2026-01-02-example-choice.md"}}},
		{"a file too large to read", map[string]string{"2026-01-02-example-choice.md": good + strings.Repeat("x", maxEntry)}, []found{{Unreadable, "2026-01-02-example-choice.md"}}},
		{"one short name twice", map[string]string{"2026-01-02-example-choice.md": good, "2026-01-05-example-choice.md": good, "2026-01-05-example-other.md": good},
			[]found{{NameTaken, "2026-01-02-example-choice.md"}, {NameTaken, "2026-01-05-example-choice.md"}}},
		{"a name with a format character", map[string]string{"2026-01-02-example" + string(rune(0x200b)) + "choice.md": good}, []found{{UnprintableName, "2026-01-02-example" + string(rune(0x200b)) + "choice.md"}}},
		{"files that are not decisions", map[string]string{"notes.txt": "x", ".DS_Store": "x", "nested.md/inner.md": "x"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, res := decisionsFound(t, tc.files, nil); !slices.Equal(got, tc.want) {
				t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
		})
	}
}

// A decision's layer is required, and its keeps-guarantee is yes or no on a
// decision of any layer: maybe on a handbook decision is refused, and yes on
// one taken.
func TestADecisionsLayerIsRequiredAndKeepsGuaranteeIsYesOrNoOnAny(t *testing.T) {
	const name = "2026-01-02-example-choice.md"
	for _, tc := range []struct {
		name, fields string
		want         []found
	}{
		{"no layer", "status: intact\n", []found{{MissingField, name}}},
		{"maybe on a handbook decision", "layer: handbook\nkeeps-guarantee: maybe\nstatus: intact\n", []found{{UnknownValue, name}}},
		{"yes on a handbook decision", "layer: handbook\nkeeps-guarantee: yes\nstatus: intact\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, res := decisionsFound(t, map[string]string{name: "---\n" + tc.fields + "---\n# Choice\n"}, nil); !slices.Equal(got, tc.want) {
				t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
		})
	}
}

func TestDecisionsFindEveryRevisionWhoseEndsDoNotMatch(t *testing.T) {
	const (
		old     = "2026-01-02-example-old-choice"
		reviser = "2026-01-05-example-new-choice"
	)
	decision := func(status, revises, statusLine string) string {
		front := "---\nlayer: handbook\nstatus: " + status + "\n"
		if revises != "" {
			front += "revises: [" + revises + "]\n"
		}
		return front + "---\n# Choice\n\n" + statusLine + "\n\nMore text naming " + reviser + ".\n"
	}
	named := fmt.Sprintf("*Status: revised by %s.*", reviser)
	for _, tc := range []struct {
		name               string
		oldText, newText   string
		want               []found
		extraName, extraTx string
	}{
		{"both ends", decision("revised", "", named), decision("intact", old, ""), nil, "", ""},
		{"superseded, its status line in two lines", decision("superseded", "", "*Superseded\nby "+reviser+"*"), decision("intact", old, ""), nil, "", ""},
		{"revises names no decision", decision("intact", "", ""), decision("intact", "2026-01-03-example-gone", ""), []found{{RevisesNothing, reviser + ".md"}}, "", ""},
		{"revises names a decision marked intact", decision("intact", "", named), decision("intact", old, ""), []found{{NotMarkedRevised, old + ".md"}}, "", ""},
		{"the status line does not name the reviser", decision("revised", "", "*Revised.*"), decision("intact", old, ""), []found{{ReviserUnnamed, old + ".md"}}, "", ""},
		{"the status line names a longer ID", decision("revised", "", "*Revised by "+reviser+"-two.*"), decision("intact", old, ""), []found{{ReviserUnnamed, old + ".md"}}, "", ""},
		{"a revised decision nothing revises", decision("revised", "", named), decision("intact", "", ""), []found{{NoReviser, old + ".md"}}, "", ""},
		{"a superseded decision nothing revises", decision("superseded", "", named), decision("intact", "", ""), []found{{NoReviser, old + ".md"}}, "", ""},
		{"two revisers, one named", decision("revised", "", named), decision("intact", old, ""),
			[]found{{ReviserUnnamed, old + ".md"}}, "2026-01-06-example-third-choice.md", decision("intact", old, "")},
		{"a reviser of a file that cannot be read", "no front matter", decision("intact", old, ""), []found{{NotPlain, old + ".md"}}, "", ""},
		{"revises names its own decision", decision("intact", "", ""), decision("intact", reviser, ""), []found{{NamesItself, reviser + ".md"}}, "", ""},
		{"a cycle of revisions", decision("revised", reviser, "*Revised by "+reviser+".*"), decision("revised", old, "*Revised by "+old+".*"),
			[]found{{Cycle, old + ".md"}, {Cycle, reviser + ".md"}}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{old + ".md": tc.oldText, reviser + ".md": tc.newText}
			if tc.extraName != "" {
				files[tc.extraName] = tc.extraTx
			}
			if got, res := decisionsFound(t, files, nil); !slices.Equal(got, tc.want) {
				t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
		})
	}
}

func TestDecisionsFindAnIDTheLastCommitHoldsAndTheFolderLacks(t *testing.T) {
	const good = "---\nlayer: handbook\nstatus: intact\n---\n# Choice\n"
	kept, gone := "2026-01-02-example-kept-choice", "2026-01-03-example-gone-choice"
	for _, tc := range []struct {
		name      string
		files     map[string]string
		committed []string
		want      []found
	}{
		{"one kept, one gone", map[string]string{kept + ".md": good}, []string{kept, gone}, []found{{Removed, gone + ".md"}}},
		{"renamed", map[string]string{"2026-01-03-example-new-name.md": good}, []string{gone}, []found{{Removed, gone + ".md"}}},
		{"kept under another form", map[string]string{kept + ".md": "no front matter"}, []string{kept}, []found{{NotPlain, kept + ".md"}}},
		{"a committed name that is no ID", map[string]string{kept + ".md": good}, []string{kept, "notes", "index"}, nil},
		{"nothing committed", map[string]string{kept + ".md": good}, nil, nil},
		{"the folder removed whole", nil, []string{kept, gone}, []found{{Removed, kept + ".md"}, {Removed, gone + ".md"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, res := decisionsFound(t, tc.files, tc.committed)
			slices.SortFunc(got, func(a, b found) int { return strings.Compare(a.file, b.file) })
			want := slices.SortedFunc(slices.Values(tc.want), func(a, b found) int { return strings.Compare(a.file, b.file) })
			if !slices.Equal(got, want) {
				t.Errorf("found %v; want %v\n%s", got, want, strings.Join(warnings(res), "\n"))
			}
			for _, p := range res.Problems {
				if p.Kind == Removed && !strings.Contains(p.Mend, "setting its status to superseded and naming it in the revises of the decision that replaces it") {
					t.Errorf("the mend of a decision the folder lacks: %q", p.Mend)
				}
			}
			if tc.files == nil && res.Index != "" {
				t.Errorf("a missing folder was given an index: %+v", res)
			}
		})
	}
}

// Of two decisions sharing a short name, the mend names the one to rename:
// the one not synced yet, since a synced ID the folder lacks is refused; and
// where both are synced, the rename the sync cannot take is made by hand.
func TestASharedShortNameIsMendedByRenamingTheDecisionNotSynced(t *testing.T) {
	const good = "---\nlayer: handbook\nstatus: intact\n---\n# Choice\n"
	older, newer := "2026-01-02-example-choice", "2026-01-05-example-choice"
	files := map[string]string{older + ".md": good, newer + ".md": good}
	for _, tc := range []struct {
		name         string
		synced       []string
		older, newer string
	}{
		{"one synced", []string{older}, `rename "` + newer + `", not synced yet`, "it is not synced yet, so it may still be renamed"},
		{"none synced", nil, "it is not synced yet, so it may still be renamed", "it is not synced yet, so it may still be renamed"},
		{"both synced", []string{older, newer}, "commit the rename by hand with git", "commit the rename by hand with git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, res := decisionsFound(t, files, tc.synced)
			mends := map[string]string{}
			for _, p := range res.Problems {
				if p.Kind != NameTaken {
					t.Errorf("a problem other than the shared name: %+v", p)
				}
				mends[strings.TrimSuffix(strings.TrimPrefix(p.File, "blueprints/decisions/"), ".md")] = p.Mend
			}
			if !strings.Contains(mends[older], tc.older) || !strings.Contains(mends[newer], tc.newer) {
				t.Errorf("mends %q", mends)
			}
			// Renamed as the mend says, the folder breaks no format.
			if tc.name == "one synced" {
				renamed := map[string]string{older + ".md": good, "2026-01-05-example-other-choice.md": good}
				if got, res := decisionsFound(t, renamed, tc.synced); len(got) != 0 {
					t.Errorf("the decision not synced renamed: %v\n%s", got, strings.Join(warnings(res), "\n"))
				}
			}
		})
	}
}

// A name holding a character that draws nothing, by the repo's one test of
// it (cli.Unseen), is left out of every index, and said quoted, its
// characters written out, never raw.
func TestAnEntryWithAnUnprintableNameIsLeftOutAndSaidQuoted(t *testing.T) {
	for _, fixture := range indexFixtures {
		for _, char := range []rune{0x1b, 0x202e, 0x2800, 0xa0} {
			t.Run(fmt.Sprintf("%s/%U", fixture.name, char), func(t *testing.T) {
				studio := t.TempDir()
				fixture.write(t, studio)
				name := "2026-01-03-example-bad" + string(char) + "choice.md"
				if fixture.name == "tracks" {
					name = "bad" + string(char) + "track/track.md"
				}
				writeEntry(t, filepath.Join(studio, fixture.dir, name), fixture.text)
				res := fixture.build(studio)
				said := warnings(res)
				if len(res.Problems) != 1 || res.Problems[0].Kind != UnprintableName || len(res.Skipped) != 1 {
					t.Fatalf("an unprintable name = %+v", res)
				}
				if strings.ContainsRune(said[0], char) || !strings.Contains(said[0], cli.WrittenOut(fmt.Sprintf("%q", fixture.dir+"/"+name))) {
					t.Errorf("the name was not said quoted: %q", said[0])
				}
				if index := readIndex(t, studio, fixture.dir); strings.Contains(index, "bad") || !strings.Contains(index, "First") {
					t.Errorf("index:\n%s", index)
				}
			})
		}
	}
}

func TestCellsShowTheTextTheirFileHolds(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"plain words", "plain words"},
		{"a | b", `a \| b`},
		{`a\b [c] <d> *e* _f_ ~g~ &h;`, `a\\b \[c\] \<d> \*e\* \_f\_ \~g\~ \&h;`},
		{"`a | b`", "`a \\| b`"},
		{"`a[b]\\c*d_e<f`", "`a[b]\\c*d_e<f`"},
		{"x `[y]` and [z]", "x `[y]` and \\[z\\]"},
		{"``a ` b``", "``a ` b``"},
		{"one ` tick", "one \\` tick"},
		{"`a`` b", "\\`a\\`\\` b"},
		{"a\x1bb" + string(rune(0x200b)) + "c\nd\te" + string(rune(0x2028)) + "f", "a b c d e f"},
	} {
		if got := cell(tc.text); got != tc.want {
			t.Errorf("cell(%q) = %q; want %q", tc.text, got, tc.want)
		}
	}
}

func TestIndexLinksBeginWithDotSlash(t *testing.T) {
	for file, want := range map[string]string{
		"a:b.md":            "./a:b.md",
		"mailto:x.md":       "./mailto:x.md",
		"one two/track.md":  "./one%20two/track.md",
		"https:x/track.md":  "./https:x/track.md",
		"plain-name.md":     "./plain-name.md",
		"a(b)?c#d/track.md": "./a%28b%29%3Fc%23d/track.md",
	} {
		if got := linkPath(file); got != want {
			t.Errorf("linkPath(%q) = %q; want %q", file, got, want)
		}
	}
	studio := t.TempDir()
	writeEntry(t, filepath.Join(studio, "research/https:example.md"), "---\ntrack: first\ndate: 2026-01-02\n---\n# Report\n")
	if res := written(Research)(studio); len(res.Problems) != 0 {
		t.Fatal(res)
	}
	if index := readIndex(t, studio, "research"); !strings.Contains(index, "| [https:example](./https:example.md) |") {
		t.Errorf("index:\n%s", index)
	}
}

func TestReplaceRenamesANewFileOverItsPlace(t *testing.T) {
	studio := t.TempDir()
	outside := filepath.Join(t.TempDir(), "keep.md")
	writeEntry(t, outside, "keep this file")
	place := filepath.Join(studio, "blueprints/plan.md.remote")
	writeEntry(t, filepath.Join(studio, "blueprints/plan.md"), "the plan")
	if err := os.Symlink(outside, place); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"blueprints/plan.md.remote", "top.md.remote"} {
		changed, err := Replace(studio, file, []byte("origin's copy"))
		if err != nil || !changed {
			t.Fatalf("%s: %v, %v", file, changed, err)
		}
		if info, err := os.Lstat(filepath.Join(studio, file)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s is not a plain file: %v, %v", file, info, err)
		}
		if got, err := os.ReadFile(filepath.Join(studio, file)); err != nil || string(got) != "origin's copy" {
			t.Errorf("%s holds %q, %v", file, got, err)
		}
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "keep this file" {
		t.Errorf("written through the link: %q, %v", got, err)
	}
	if changed, err := Replace(studio, "top.md.remote", []byte("origin's copy")); err != nil || changed {
		t.Errorf("an unchanged copy was rewritten: %v, %v", changed, err)
	}
	// A folder on the way that is a link is refused, and nothing is written
	// where it leads.
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(studio, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := Replace(studio, "linked/plan.md.remote", []byte("x")); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("a folder link on the way: %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("written through a folder link: %v", entries)
	}
}

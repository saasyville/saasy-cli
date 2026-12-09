package studioindex

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/saasyville/saasy-cli/internal/scan"
)

// The decisions the list is to hold are made up and built from parts at run
// time, so that no line of this file is one.
var (
	firstChoice  = "2026-01-31" + "-the-first-choice"
	secondChoice = "2026-02-01" + "-the-second-choice"
)

// studioOf is a studio folder holding files, by their paths from its top.
func studioOf(t *testing.T, files map[string]string) string {
	t.Helper()
	studio := t.TempDir()
	for name, text := range files {
		writeEntry(t, filepath.Join(studio, filepath.FromSlash(name)), text)
	}
	return studio
}

// The list holds each decision file's name that is a decision's ID, as it
// stands on disk, the living specs' codes, and the retired codes, each once;
// what the sync does not read as a decision or a living spec, and the
// examples' decisions and code, are not in it.
func TestTheScanListHoldsTheStudiosDecisionIDsAndCodesAsTheyStandOnDisk(t *testing.T) {
	const decisions, specs = "blueprints/decisions/", "blueprints/specs/"
	studio := studioOf(t, map[string]string{
		decisions + secondChoice + ".md":               "# Second\n",
		decisions + firstChoice + ".md":                "no front matter at all",
		decisions + "index.md":                         "# Decisions\n",
		decisions + "2026-01-02-example-choice.md":     "# An example\n",
		decisions + "2026-02-30-no-such-day.md":        "# No day\n",
		decisions + firstChoice + ".md.remote":         "# A conflict's copy\n",
		decisions + "2026-03-01" + "-half":             "a half-written name\n",
		decisions + "notes.txt":                        "x\n",
		decisions + "2026-03-02" + "-a-folder.md/x.md": "x\n",
		specs + "alpha.md":                             specText("EXA", 0),
		specs + "beta.md":                              livingHead("EXB", 0),
		specs + "example.md":                           specText("EX", 0),
		specs + "index.md":                             "# Specs\n",
		specs + "S-" + "001-old.md":                    "# An old spec\n",
		specs + "S-" + "002-old/index.md":              "# An old spec's folder\n",
		specs + "notes.txt":                            "x\n",
		specs + "retired.toml":                         "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\ninto = [\"alpha\"]\n\n[[retired]]\ncode = \"EXA\"\n",
	})
	list, p := ScanList(studio)
	want := scan.List{Decisions: []string{firstChoice, secondChoice}, Codes: []string{"EXA", "EXB", "EXC"}}
	if p != nil || !reflect.DeepEqual(list, want) {
		t.Errorf("the list %+v, %v; want %+v", list, p, want)
	}

	for name, files := range map[string]map[string]string{
		"an empty studio":                      {"README.md": "x\n"},
		"empty folders":                        {decisions + "index.md": "# Decisions\n", specs + "index.md": "# Specs\n"},
		"old specs alone":                      {specs + "S-" + "001-old.md": "# An old spec\n"},
		"a decision of the examples' alone":    {decisions + "2026-01-02-example.md": "# An example\n"},
		"a living spec of the examples' alone": {specs + "example.md": specText("EX", 0)},
	} {
		if list, p := ScanList(studioOf(t, files)); p != nil || list.Len() != 0 {
			t.Errorf("%s: %+v, %v", name, list, p)
		}
	}
	if list, p := ScanList(studioOf(t, map[string]string{specs + "retired.toml": "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\ninto = [\"alpha\"]\n"})); p != nil || !reflect.DeepEqual(list, scan.List{Codes: []string{"EXC"}}) {
		t.Errorf("a retired list alone: %+v, %v", list, p)
	}
}

// A studio whose own folder is missing, or a link that leads nowhere, and
// each part of it there that cannot be read, fail, naming the file.
func TestAScanListThatCannotBeReadNamesItsFile(t *testing.T) {
	const decisions, specs = "blueprints/decisions", "blueprints/specs/"
	for _, c := range []struct {
		name  string
		files map[string]string
		// make changes the studio before the read.
		make func(studio string) string
		file string
	}{
		{name: "a missing studio", make: func(studio string) string { return filepath.Join(studio, "gone") }, file: "."},
		{name: "a link to no studio", make: func(studio string) string {
			link := filepath.Join(studio, "link")
			if err := os.Symlink(filepath.Join(studio, "gone"), link); err != nil {
				t.Fatal(err)
			}
			return link
		}, file: "."},
		{name: "a decisions' folder that is a file", files: map[string]string{decisions: "x\n"}, file: decisions},
		{name: "a decisions' folder that is a link", make: func(studio string) string {
			if err := os.MkdirAll(filepath.Join(studio, "blueprints"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), filepath.Join(studio, "blueprints", "decisions")); err != nil {
				t.Fatal(err)
			}
			return studio
		}, file: decisions},
		{name: "a living spec with no code", files: map[string]string{specs + "alpha.md": livingHead("", 0)}, file: specs + "alpha.md"},
		{name: "a living spec whose front matter does not read", files: map[string]string{specs + "alpha.md": "# No front matter\n"}, file: specs + "alpha.md"},
		{name: "a living spec too large to read", files: map[string]string{specs + "alpha.md": specText("EXA", 0) + string(make([]byte, maxEntry))}, file: specs + "alpha.md"},
		{name: "a living spec that is a link", make: func(studio string) string {
			writeEntry(t, filepath.Join(studio, "blueprints", "specs", "beta.md"), specText("EXB", 0))
			if err := os.Symlink("beta.md", filepath.Join(studio, "blueprints", "specs", "alpha.md")); err != nil {
				t.Fatal(err)
			}
			return studio
		}, file: specs + "alpha.md"},
		{name: "a retired list that does not parse", files: map[string]string{specs + "retired.toml": "[[retired]\n"}, file: specs + "retired.toml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			studio := studioOf(t, c.files)
			if c.make != nil {
				studio = c.make(studio)
			}
			list, p := ScanList(studio)
			if p == nil || p.File != c.file || p.Text == "" || p.Mend == "" || list.Len() != 0 {
				t.Errorf("want a problem naming %q, got %+v and the list %+v", c.file, p, list)
			}
		})
	}
}

package studioindex

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// specText is a living spec of the code and the last-number given, whose
// statements, under Behaviours, are those of the IDs given, each tested.
func specText(code string, last int, ids ...string) string {
	var b strings.Builder
	b.WriteString(livingHead(code, last))
	b.WriteString("## What failure looks like here\n\nX.\n\n## Scope\n\nX.\n\n## Behaviours\n\n")
	for _, id := range ids {
		b.WriteString("- **" + id + "** A statement.\n  - Test: internal/run TestIt\n")
	}
	b.WriteString("\n## Invariants\n\n## Interfaces\n\n## Failure handling\n\n## Decisions\n\n## Open questions\n")
	return b.String()
}

// specsFound builds the specs of a studio holding files, by their names in
// the specs' folder, against the built-in form and synced, and returns what
// it found, a statement's test owed left out, and the result.
func specsFound(t *testing.T, files map[string]string, synced ...Held) ([]found, Result) {
	t.Helper()
	return specsFoundAt(t, files, SpecsAt{Specs: synced})
}

// specsFoundAt is specsFound against all the last synced commit holds of the
// living specs, its retired codes among it.
func specsFoundAt(t *testing.T, files map[string]string, synced SpecsAt) ([]found, Result) {
	t.Helper()
	studio := t.TempDir()
	for name, text := range files {
		writeEntry(t, filepath.Join(studio, "blueprints/specs", name), text)
	}
	res := Specs(studio, func() (SpecForm, error) { return builtinForm(t), nil }, synced)
	var got []found
	for _, p := range res.Problems {
		if p.Text == "" || p.Mend == "" {
			t.Errorf("a problem without its words or its mend: %+v", p)
		}
		if p.Kind != TestOwed {
			got = append(got, found{p.Kind, strings.TrimPrefix(p.File, "blueprints/specs/")})
		}
	}
	return got, res
}

// The sync writes the living specs' index, sorted by name, each its name, its
// title, its code, and its layer, a spec whose test is owed among them; an
// old spec, a folder or a file named by its S-number, is neither listed nor
// judged, and the spec template is read only where a living spec stands: a
// folder of old specs alone, or none, writes no index and reads no template.
func TestTheSpecsIndexListsTheLivingSpecsAlone(t *testing.T) {
	old := "S-" + "001"
	studio := t.TempDir()
	for name, text := range map[string]string{
		"zeta.md": strings.Replace(living("EXB"), "# Starting a session", "# Zeta | area", 1), "alpha.md": specText("EXA", 1, "EXA-1"),
		old + "-old/index.md": "# Old\n", old + ".2-thing.md": "# Old\n", "notes.txt": "x", "index.md": "old hand-kept index",
	} {
		writeEntry(t, filepath.Join(studio, "blueprints/specs", name), text)
	}
	reads := 0
	form := func() (SpecForm, error) { reads++; return builtinForm(t), nil }
	res := Specs(studio, form, SpecsAt{})
	res.Write(studio)
	if reads != 1 || len(res.Problems) != 1 || res.Problems[0].Kind != TestOwed || !slices.Equal(res.Changed, []string{"blueprints/specs/index.md"}) {
		t.Fatalf("the template read %d times; %+v", reads, res)
	}
	const want = "# Specs\n\n`saasy studio sync` writes this index from the files; edits by hand are lost.\n\n| Name | Title | Code | Layer |\n| --- | --- | --- | --- |\n" +
		"| [alpha](./alpha.md) | Starting a session | EXA | framework |\n| [zeta](./zeta.md) | Zeta \\| area | EXB | framework |\n"
	if got := readIndex(t, studio, "blueprints/specs"); got != want {
		t.Errorf("index:\n%s\nwant:\n%s", got, want)
	}
	for _, files := range []map[string]string{{old + "-old/index.md": "# Old\n", old + ".2-thing.md": "# Old\n"}, nil} {
		studio := t.TempDir()
		for name, text := range files {
			writeEntry(t, filepath.Join(studio, "blueprints/specs", name), text)
		}
		reads = 0
		res := Specs(studio, form, SpecsAt{})
		res.Write(studio)
		if reads != 0 || len(res.Problems)+len(res.Changed)+len(res.Skipped) != 0 || res.Index != "" {
			t.Errorf("old specs alone, %v: the template read %d times; %+v", files, reads, res)
		}
		if _, err := os.Lstat(filepath.Join(studio, "blueprints/specs/index.md")); !os.IsNotExist(err) {
			t.Errorf("old specs alone, %v: an index was written: %v", files, err)
		}
	}
	// A template that cannot be read is said once.
	res = Specs(studio, func() (SpecForm, error) { return SpecForm{}, errors.New("the charter is broken") }, SpecsAt{})
	if len(res.Problems) != 1 || res.Problems[0].Kind != Unreadable || !strings.Contains(res.Problems[0].Text, "the spec template it is held to could not be read: the charter is broken") {
		t.Errorf("a template that cannot be read: %+v", res.Problems)
	}
}

// A retired codes' list that does not read holds no code, so a spec taking a
// code such a list names is refused for nothing.
func TestARetiredListThatDoesNotReadHoldsNoCode(t *testing.T) {
	naming := "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\ninto = [\"alpha\"]\nnot toml\n"
	for _, list := range []string{"not toml", naming} {
		if codes := RetiredCodes([]byte(list)); len(codes) != 0 {
			t.Errorf("%q holds the codes %v", list, codes)
		}
	}
	if got, res := specsFoundAt(t, map[string]string{"gamma.md": specText("EXC", 0)}, SpecsAt{Retired: RetiredCodes([]byte(naming))}); len(got) != 0 {
		t.Errorf("a spec of a code a list that does not read names: %v\n%s", got, strings.Join(warnings(res), "\n"))
	}
	// Read, the same list retires the code.
	if got, _ := specsFoundAt(t, map[string]string{"gamma.md": specText("EXC", 0)}, SpecsAt{Retired: RetiredCodes([]byte(strings.TrimSuffix(naming, "not toml\n")))}); !slices.Contains(got, found{NameTaken, "gamma.md"}) {
		t.Errorf("a spec of a code the list retires: %v", got)
	}
}

// The specs' check whose spec template cannot be read is one unreadable
// problem, on the first spec by name, naming `saasy charter status`, and
// makes none of its other checks: two specs of one code and one statement
// are not said twice.
func TestASpecTemplateThatCannotBeReadIsTheFirstSpecsOneProblem(t *testing.T) {
	files := map[string]string{"beta.md": specText("EXA", 1, "EXA-1"), "alpha.md": specText("EXA", 1, "EXA-1")}
	if got, _ := specsFound(t, files); !slices.Contains(got, found{Twice, "beta.md"}) {
		t.Fatalf("the two specs, the template read: %v", got)
	}
	studio := t.TempDir()
	for name, text := range files {
		writeEntry(t, filepath.Join(studio, "blueprints/specs", name), text)
	}
	res := Specs(studio, func() (SpecForm, error) { return SpecForm{}, errors.New("the charter does not open") }, SpecsAt{})
	if len(res.Problems) != 1 || res.Problems[0].Kind != Unreadable || res.Problems[0].File != "blueprints/specs/alpha.md" || !strings.Contains(res.Problems[0].Mend, "`saasy charter status`") {
		t.Errorf("a template that cannot be read: %+v", res.Problems)
	}
}

// Across the studio a statement ID and a code stand once, a retired code is
// taken by no spec, and a statement of another code stands only where it
// moved at a split, its code a spec's or retired.
func TestTheSpecsAreCheckedAgainstEachOther(t *testing.T) {
	retired := "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\ninto = [\"alpha\"]\n"
	for _, tc := range []struct {
		name   string
		files  map[string]string
		synced []Held
		want   []found
	}{
		{"one ID in two specs", map[string]string{"alpha.md": specText("EXA", 1, "EXA-1"), "beta.md": specText("EXB", 0, "EXA-1")},
			[]Held{{Name: "alpha", Code: "EXA", LastNumber: 1, IDs: []string{"EXA-1"}}}, []found{{Twice, "beta.md"}}},
		{"one code in two specs", map[string]string{"alpha.md": specText("EXA", 1, "EXA-1"), "beta.md": specText("EXA", 0)}, nil, []found{{NameTaken, "beta.md"}}},
		{"one code in two specs, the synced one sorting last", map[string]string{"alpha.md": specText("EXA", 0), "beta.md": specText("EXA", 1, "EXA-1")},
			[]Held{{Name: "beta", Code: "EXA", LastNumber: 1, IDs: []string{"EXA-1"}}}, []found{{NameTaken, "alpha.md"}}},
		{"a retired code taken", map[string]string{"alpha.md": specText("EXA", 0), "gamma.md": specText("EXC", 0), "retired.toml": retired}, nil, []found{{NameTaken, "gamma.md"}}},
		{"another code's statement the synced commit lacks", map[string]string{"alpha.md": specText("EXA", 0, "EXB-9"), "beta.md": specText("EXB", 9)}, nil, []found{{OtherCode, "alpha.md"}}},
		{"another code's statement that moved", map[string]string{"alpha.md": specText("EXA", 0, "EXB-9"), "beta.md": specText("EXB", 9)},
			[]Held{{Name: "beta", Code: "EXB", LastNumber: 9, IDs: []string{"EXB-9"}}}, nil},
		{"a statement of a code no spec's and not retired", map[string]string{"alpha.md": specText("EXA", 0, "EXF-1")},
			[]Held{{Name: "alpha", Code: "EXA", IDs: []string{"EXF-1"}}}, []found{{OtherCode, "alpha.md"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, res := specsFound(t, tc.files, tc.synced...); !slices.Equal(got, tc.want) {
				t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
		})
	}
}

// A living spec is final once synced, against the last synced commit's: its
// last-number is never lowered and a number at or below it never given to a
// new statement; its name and its code never change; and it is removed only
// where every statement it held stands in another spec and its code is
// retired, a retired code never taken again.
func TestALivingSpecIsFinalOnceSynced(t *testing.T) {
	synced := HeldIn("alpha", []byte(specText("EXA", 3, "EXA-1", "EXA-3")))
	old := HeldIn("old", []byte(specText("EXC", 2, "EXC-1", "EXC-2")))
	retired := "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\ninto = [\"alpha\"]\n"
	for _, tc := range []struct {
		name   string
		files  map[string]string
		synced []Held
		want   []found
	}{
		{"as synced, a statement added above", map[string]string{"alpha.md": specText("EXA", 4, "EXA-1", "EXA-3", "EXA-4")}, []Held{synced}, nil},
		{"its last-number lowered", map[string]string{"alpha.md": specText("EXA", 2, "EXA-1")}, []Held{synced}, []found{{NumberReused, "alpha.md"}}},
		{"a number given again", map[string]string{"alpha.md": specText("EXA", 3, "EXA-1", "EXA-2", "EXA-3")}, []Held{synced}, []found{{NumberReused, "alpha.md"}}},
		{"its file renamed", map[string]string{"beta.md": specText("EXA", 3, "EXA-1", "EXA-3")}, []Held{synced}, []found{{Renamed, "alpha.md"}}},
		{"its code changed", map[string]string{"alpha.md": specText("EXB", 3, "EXA-1", "EXA-3")}, []Held{synced},
			[]found{{OtherCode, "alpha.md"}, {OtherCode, "alpha.md"}, {Renamed, "alpha.md"}}},
		{"removed", nil, []Held{synced}, []found{{Removed, "alpha.md"}, {Removed, "alpha.md"}}},
		{"split, its code retired", map[string]string{"alpha.md": specText("EXA", 3, "EXA-1", "EXA-3", "EXC-1", "EXC-2"), "retired.toml": retired}, []Held{synced, old}, nil},
		{"split, its code not retired", map[string]string{"alpha.md": specText("EXA", 3, "EXA-1", "EXA-3", "EXC-1", "EXC-2")}, []Held{synced, old},
			[]found{{OtherCode, "alpha.md"}, {OtherCode, "alpha.md"}, {Removed, "old.md"}}},
		{"split, a statement left behind", map[string]string{"alpha.md": specText("EXA", 3, "EXA-1", "EXA-3", "EXC-1"), "retired.toml": retired}, []Held{synced, old}, []found{{Removed, "old.md"}}},
		{"a retired code taken again", map[string]string{"alpha.md": specText("EXA", 3, "EXA-1", "EXA-3", "EXC-1", "EXC-2"), "again.md": specText("EXC", 0), "retired.toml": retired},
			[]Held{synced, old}, []found{{NameTaken, "again.md"}}},
		{"a synced spec that cannot be read", map[string]string{"alpha.md": "no front matter\n"}, []Held{synced}, []found{{NotPlain, "alpha.md"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, res := specsFound(t, tc.files, tc.synced...); !slices.Equal(got, tc.want) {
				t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
		})
	}
}

// A code the last synced commit's retired codes' list holds stays retired:
// an entry it holds that the list now lacks is refused, the list missing
// too, and the code is never taken again; a list that does not read is its
// own problem alone.
func TestARetiredCodeIsFinalOnceSynced(t *testing.T) {
	entry := "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\ninto = [\"alpha\"]\n"
	other := strings.ReplaceAll(entry, "EXC", "EXE")
	synced := SpecsAt{Specs: []Held{{Name: "alpha", Code: "EXA"}}, Retired: []string{"EXC"}}
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []found
	}{
		{"kept", map[string]string{"alpha.md": specText("EXA", 0), "retired.toml": entry + other}, nil},
		{"an entry taken off", map[string]string{"alpha.md": specText("EXA", 0), "retired.toml": other}, []found{{Removed, "retired.toml"}}},
		{"the list taken out", map[string]string{"alpha.md": specText("EXA", 0)}, []found{{Removed, "retired.toml"}}},
		{"taken off and its code taken", map[string]string{"alpha.md": specText("EXA", 0), "gamma.md": specText("EXC", 0), "retired.toml": other},
			[]found{{NameTaken, "gamma.md"}, {Removed, "retired.toml"}}},
		{"a list that does not read", map[string]string{"alpha.md": specText("EXA", 0), "retired.toml": "not toml"}, []found{{Shape, "retired.toml"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, res := specsFoundAt(t, tc.files, synced); !slices.Equal(got, tc.want) {
				t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
		})
	}
	if got := RetiredCodes([]byte(other + entry)); !slices.Equal(got, []string{"EXC", "EXE"}) {
		t.Errorf("the retired codes read with no check: %q", got)
	}
}

// A folder of the specs' folder is an old spec only where an S-number names
// it, which is neither listed nor judged; any other folder is refused, its
// mend that a living spec is one Markdown file.
func TestAFolderOfTheSpecsFolderIsAnOldSpecOnlyByItsName(t *testing.T) {
	got, res := specsFound(t, map[string]string{"alpha.md": specText("EXA", 0), "S-" + "001-old/index.md": "# Old\n", "runner/index.md": specText("EXB", 0)})
	if !slices.Equal(got, []found{{Shape, "runner"}}) {
		t.Fatalf("found %v\n%s", got, strings.Join(warnings(res), "\n"))
	}
	if p := res.Problems[0]; !strings.HasPrefix(p.Mend, "a living spec is one Markdown file, specs/<name>.md") {
		t.Errorf("the folder's mend: %q", p.Mend)
	}
}

// The mends of a statement's number say to raise last-number with it, so
// that the number given passes the next check: one ID twice across the
// studio, and a statement of another code that did not move there.
func TestTheNumberingMendsRaiseLastNumber(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"one ID in two specs":             {"alpha.md": specText("EXA", 1, "EXA-1"), "beta.md": specText("EXB", 0, "EXA-1")},
		"another code's that never moved": {"alpha.md": specText("EXA", 0, "EXB-9"), "beta.md": specText("EXB", 9)},
		"of a code no spec's":             {"alpha.md": specText("EXA", 0, "EXF-1")},
	} {
		synced := []Held{{Name: "alpha", Code: "EXA", LastNumber: 1, IDs: []string{"EXA-1", "EXF-1"}}}
		_, res := specsFound(t, files, synced...)
		var mends []string
		for _, p := range res.Problems {
			if p.Kind == Twice || p.Kind == OtherCode {
				mends = append(mends, p.Mend)
			}
		}
		if len(mends) != 1 || !strings.Contains(mends[0], "raise last-number to it") {
			t.Errorf("%s: the mends %q", name, mends)
		}
	}
}

// The retired codes' list is TOML: one [[retired]] table per code, its code,
// its date, and into, the specs it split into; a file that does not read, a
// key it does not have, a code listed twice, and an entry missing a part are
// refused.
func TestTheRetiredCodesAreReadInTheirForm(t *testing.T) {
	entry := func(code, more string) string {
		return "[[retired]]\ncode = \"" + code + "\"\ndate = 2026-01-02\ninto = [\"alpha\"]\n" + more
	}
	for _, tc := range []struct {
		name, text string
		want       []found
	}{
		{"two codes", entry("EXC", "") + entry("EXE", ""), nil},
		{"no TOML", "not toml", []found{{Shape, "retired.toml"}}},
		{"a key it does not have", entry("EXC", "why = \"split\"\n"), []found{{UnknownField, "retired.toml"}}},
		{"a code twice", entry("EXC", "") + entry("EXC", ""), []found{{Twice, "retired.toml"}}},
		{"no code", "[[retired]]\ndate = 2026-01-02\ninto = [\"alpha\"]\n", []found{{MissingField, "retired.toml"}}},
		{"a code in small letters", entry("exc", ""), []found{{NotAnID, "retired.toml"}}},
		{"a quoted date", "[[retired]]\ncode = \"EXC\"\ndate = \"2026-01-02\"\ninto = [\"alpha\"]\n", []found{{UnknownValue, "retired.toml"}}},
		{"no into", "[[retired]]\ncode = \"EXC\"\ndate = 2026-01-02\n", []found{{MissingField, "retired.toml"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"alpha.md": specText("EXA", 0), "retired.toml": tc.text}
			if got, res := specsFound(t, files); !slices.Equal(got, tc.want) {
				t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
		})
	}
}

// The specs' check judges its own files alone, the living specs, the retired
// codes' list, and the index it writes, and none of the old specs beside
// them.
func TestTheSpecsCheckJudgesItsOwnFilesAlone(t *testing.T) {
	_, res := specsFound(t, map[string]string{"alpha.md": specText("EXA", 0), "retired.toml": ""})
	for p, want := range map[string]bool{
		"blueprints/specs/alpha.md": true, "blueprints/specs/retired.toml": true, "blueprints/specs/index.md": true, "blueprints/specs/later.md": true,
		"blueprints/specs/S-" + "001.2-thing.md": false, "blueprints/specs/S-" + "001-old/index.md": false, "blueprints/specs/notes.txt": false, "blueprints/index.md": false,
	} {
		if res.judges(p) != want {
			t.Errorf("judges(%q) = %v", p, !want)
		}
	}
	if _, none := specsFound(t, nil); none.judges("blueprints/specs/index.md") {
		t.Error("a folder with no living spec judges an index it does not write")
	}
}

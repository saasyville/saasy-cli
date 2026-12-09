package gate

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/scan"
)

// repositoryTop is this repository's top folder, from this package's.
var repositoryTop = filepath.Join("..", "..")

// This repository's gate settings are its gate.toml, read from disk as a
// commit's are, and the file names every key the gate knows, so that a key
// left out never narrows a later gate unseen, each key starting its line
// with a comment above it. test_tiers alone may go, as a tier that cannot
// run in the gate's sandbox is taken off by hand.
func TestThisRepositorysGateFileNamesEveryKey(t *testing.T) {
	read, err := ReadTesting(t.Context(), onDisk(repositoryTop), "HEAD")
	if err != nil || !read.Found || read.File != File {
		t.Fatalf("this repository's gate settings are read from %s: %+v, %v", File, read, err)
	}
	raw, err := os.ReadFile(filepath.Join(repositoryTop, filepath.FromSlash(File)))
	if err != nil {
		t.Fatal(err)
	}
	md, err := toml.Decode(string(raw), &Testing{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range slices.Concat(scalarKeys, listKeys) {
		if !md.IsDefined(key) && key != "test_tiers" {
			t.Errorf("%s leaves out the key %s", File, key)
		}
	}
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		key, _, ok := strings.Cut(line, " = ")
		if !ok || !slices.Contains(slices.Concat(scalarKeys, listKeys), key) {
			continue
		}
		if i == 0 || !strings.HasPrefix(lines[i-1], "# ") {
			t.Errorf("%s's key %s has no comment above it", File, key)
		}
	}
}

// riskAreasFile is where a repository lists its risk areas, beside File at
// the top of saasy's folder.
const riskAreasFile = ".saasy/risk-areas.toml"

// riskAreas are a risk-areas file's two lists of path patterns.
type riskAreas struct {
	Boundary []string `toml:"boundary"`
	Core     []string `toml:"core"`
}

// readRiskAreas holds a risk-areas file to its form: the two lists and no
// other key, each key lowercase, and each item a path pattern the gate parses
// (parsePattern) that names a file of files. A settings file saasy reads at
// the top of its folder is excepted from naming one, since a repository may
// hold none of it yet.
func readRiskAreas(raw []byte, files []string) (riskAreas, error) {
	var areas riskAreas
	md, err := toml.Decode(string(raw), &areas)
	if err != nil {
		return areas, fmt.Errorf("it does not parse as two lists of path patterns: %w", err)
	}
	for _, k := range md.Keys() {
		if k[len(k)-1] != strings.ToLower(k[len(k)-1]) {
			return areas, fmt.Errorf("it writes the key %s in capitals; every key is lowercase", k)
		}
	}
	if und := md.Undecoded(); len(und) > 0 {
		return areas, fmt.Errorf("key %q is neither boundary nor core", und[0].String())
	}
	settings := []string{File, riskAreasFile, scan.AllowFile}
	for _, list := range []struct {
		key   string
		items []string
	}{{"boundary", areas.Boundary}, {"core", areas.Core}} {
		for _, src := range list.items {
			p, err := parsePattern(src)
			if err != nil {
				return areas, fmt.Errorf("%s: %w", list.key, err)
			}
			if !slices.Contains(settings, src) && !slices.ContainsFunc(files, p.match) {
				return areas, fmt.Errorf("%s: pattern %q matches no file of the repository", list.key, src)
			}
		}
	}
	return areas, nil
}

// repositoryFiles lists the files under top, its git folder left out, each by
// its path from top with forward slashes, as a pattern matches it.
func repositoryFiles(t *testing.T, top string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(top, path)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil || len(files) == 0 {
		t.Fatalf("this repository's files: %d, %v", len(files), err)
	}
	return files
}

// This repository's risk areas, read from disk: two lists of path patterns
// in the gate's form, each naming a file the repository holds or a settings
// file saasy reads at the top of its folder, the file itself under boundary
// and the gate's settings and the leak scan's allow-list at core or above.
// The check refuses another key, a pattern that does not parse, and one that
// matches no file.
func TestThisRepositorysRiskAreasNameItsOwnFiles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repositoryTop, filepath.FromSlash(riskAreasFile)))
	if err != nil {
		t.Fatal(err)
	}
	areas, err := readRiskAreas(raw, repositoryFiles(t, repositoryTop))
	if err != nil {
		t.Fatalf("this repository's %s: %v", riskAreasFile, err)
	}
	boundary, err := parsePatterns(areas.Boundary)
	if err != nil {
		t.Fatal(err)
	}
	core, err := parsePatterns(areas.Core)
	if err != nil {
		t.Fatal(err)
	}
	if !boundary.match(riskAreasFile) {
		t.Errorf("%s does not list itself under boundary: %v", riskAreasFile, areas.Boundary)
	}
	for _, f := range []string{File, scan.AllowFile} {
		if !core.match(f) && !boundary.match(f) {
			t.Errorf("%s lists %s neither under core nor under boundary", riskAreasFile, f)
		}
	}

	// The check, on a repository of its own.
	held := []string{"internal/a/a.go", "internal/b/b.go", "README.md"}
	for name, c := range map[string]struct{ raw, want string }{
		"another key":                       {"boundary = []\ncore = []\nelsewhere = [\"internal/a/\"]\n", `key "elsewhere" is neither boundary nor core`},
		"a key in capitals":                 {"Boundary = [\"internal/a/\"]\n", "writes the key Boundary in capitals"},
		"a pattern where a list goes":       {"core = \"internal/a/\"\n", "does not parse as two lists"},
		"a list of no patterns":             {"core = [1]\n", "does not parse as two lists"},
		"a pattern that does not parse":     {"core = [\"internal/[a/\"]\n", `pattern "internal/[a/" is malformed`},
		"a pattern of the whole repository": {"boundary = [\"/\"]\n", "names the whole repo"},
		"a pattern that matches no file":    {"boundary = [\"internal/a/\"]\ncore = [\"internal/c/\"]\n", `core: pattern "internal/c/" matches no file`},
		"a folder written as a file":        {"core = [\"internal/b\"]\n", `core: pattern "internal/b" matches no file`},
		"a settings file of another name":   {"core = [\".saasy/settings.toml\"]\n", `pattern ".saasy/settings.toml" matches no file`},
	} {
		if _, err := readRiskAreas([]byte(c.raw), held); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error containing %q, got %v", name, c.want, err)
		}
	}
	// The settings saasy reads at the top of its folder pass whether the
	// repository holds them or not; every other pattern names a file.
	ok := "boundary = [\n  \".saasy/risk-areas.toml\",\n  \"internal/a/\",\n]\ncore = [\".saasy/gate.toml\", \".saasy/scan-allowed.toml\", \"internal/b/b.go\", \"*.md\"]\n"
	if areas, err := readRiskAreas([]byte(ok), held); err != nil || len(areas.Boundary) != 2 || len(areas.Core) != 4 {
		t.Errorf("a file of the two lists: %+v, %v", areas, err)
	}
	if areas, err := readRiskAreas([]byte("boundary = []\ncore = []\n"), held); err != nil || len(areas.Boundary)+len(areas.Core) != 0 {
		t.Errorf("two empty lists: %+v, %v", areas, err)
	}
}

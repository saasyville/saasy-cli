package config

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A project's architect_reads, folders its Architect session reads and never
// writes, are read beside its grants, the session handed the grants and then
// the reads; each is held to a grant's rules with a grant's words, naming the
// folder, through a link too; and a folder is opened one way: a read that is
// a grant too, lies inside one, or holds one, as written or by where it
// leads, is refused naming both, in either loader.
func TestAReadIsHeldToTheGrantsRulesAndOpenedOneWay(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".saasy")
	code, library := filepath.Join(home, "code"), filepath.Join(home, "library")
	for _, dir := range []string{filepath.Join(root, "projects"), filepath.Join(code, "sub"), library} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	inside, toCode := filepath.Join(home, "inside"), filepath.Join(home, "to-code")
	if err := os.Symlink(filepath.Join(root, "projects"), inside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(code, toCode); err != nil {
		t.Fatal(err)
	}
	list := func(dirs []string) string {
		quoted := make([]string, 0, len(dirs))
		for _, dir := range dirs {
			quoted = append(quoted, strconv.Quote(dir))
		}
		return "[" + strings.Join(quoted, ", ") + "]"
	}
	load := func(grants, reads []string) (*Config, []error) {
		path := filepath.Join(root, "config.toml")
		body := "schema_version = 1\n[projects.p]\nrecords_remote = \"\"\nstudio_remote = \"\"\ncharter_remote = \"\"\narchitect_grants = " + list(grants) + "\narchitect_reads = " + list(reads) + "\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadFile(path)
		_, initErr := loadForInit(path)
		return cfg, []error{err, initErr}
	}
	cfg, errs := load([]string{code}, []string{library})
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("a read beside a grant: %v", errs)
	}
	if got := cfg.Projects["p"].ArchitectReads; !slices.Equal(got, []string{library}) {
		t.Errorf("the reads read are %q", got)
	}
	if got := cfg.Projects["p"].Grants(); !slices.Equal(got, []Grant{{Folder: code}, {Folder: library, ReadOnly: true}}) {
		t.Errorf("the project's grants and reads are %+v", got)
	}

	for _, bad := range []struct{ read, want string }{
		{root, "is the config root"},
		{filepath.Join(root, "projects"), "lies inside the config root"},
		{home, "holds the config root"},
		{"/", "not the whole disk"},
		{"relative/path", "absolute path"},
		{root + "/", "written plainly"},
		{home + "/code/../.saasy", "written plainly"},
		{inside, "lies inside the config root"},
	} {
		_, errs := load(nil, []string{bad.read})
		for _, err := range errs {
			if err == nil || !strings.Contains(err.Error(), bad.want) || !strings.Contains(err.Error(), "architect_reads") || !strings.Contains(err.Error(), strconv.Quote(bad.read)) {
				t.Errorf("read %q: want %q naming it, got %v", bad.read, bad.want, err)
			}
		}
	}

	for _, c := range []struct {
		grants, reads []string
		how           string
	}{
		{[]string{code}, []string{code}, "is the same folder as"},
		{[]string{code}, []string{filepath.Join(code, "sub")}, "lies inside"},
		{[]string{filepath.Join(code, "sub")}, []string{code}, "holds"},
		{[]string{code}, []string{toCode}, "is the same folder as"},
		{[]string{toCode}, []string{filepath.Join(code, "sub")}, "lies inside"},
		{[]string{library, filepath.Join(code, "sub")}, []string{toCode}, "holds"},
	} {
		_, errs := load(c.grants, c.reads)
		want := "architect_reads entry " + strconv.Quote(c.reads[0]) + " " + c.how + " the architect_grants entry " + strconv.Quote(c.grants[len(c.grants)-1])
		for _, err := range errs {
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "a folder is opened one way") {
				t.Errorf("grants %q, reads %q: want %q, got %v", c.grants, c.reads, want, err)
			}
		}
	}

	// A Config built in code knows no root, so a read cannot be judged.
	built := Default()
	built.Projects["p"] = Project{ArchitectReads: []string{library}}
	if err := built.Validate(); err == nil || !strings.Contains(err.Error(), "architect_reads") || !strings.Contains(err.Error(), "not known") {
		t.Errorf("want a read refused with no root to judge it against, got %v", err)
	}
}

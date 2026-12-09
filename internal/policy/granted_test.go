package policy

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// grantedMachine is a home folder with a config root in it and the folders
// of project p the session writes, and real, a path's real location.
func grantedMachine(t *testing.T) (home string, p config.Paths, real func(string) string) {
	t.Helper()
	home = t.TempDir()
	p = config.Paths{Root: filepath.Join(home, ".saasy")}
	for _, dir := range []string{p.Workspace("p"), p.Studio("p"), p.Architect("p")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home, p, func(path string) string {
		t.Helper()
		got, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
}

// floorSettings is a settings file that carries floor whole, its denyWrite
// and deny lists given, with the folders lists a charter's template may add.
func floorSettings(t *testing.T, floor templates.Floor, denyWrite, deny []string, folders map[string][]string) []byte {
	t.Helper()
	permissions := map[string]any{"deny": deny, "blockReadsOutsideWorkingDirectories": true, "disableBypassPermissionsMode": "disable"}
	filesystem := map[string]any{"denyWrite": denyWrite, "denyRead": floor.DenyRead}
	for key, list := range folders {
		switch key {
		case "additionalDirectories", "allow":
			permissions[key] = list
		default:
			filesystem[key] = list
		}
	}
	return asJSON(t, map[string]any{
		"permissions": permissions,
		"sandbox": map[string]any{
			"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false,
			"filesystem": filesystem,
		},
	})
}

// Each read is closed to writes whole, in both layers, by its real location,
// as the charter's folder is: its path in denyWrite, Edit(//<folder>/**) in
// deny, once however many entries lead to it, and named in the floor's
// Reads; it gains no agent folder's entries, which are the grants'; one that
// is not there adds nothing. Settings that leave out either entry are
// refused, naming it; and so is a charter's template that opens a read to
// writing, by additionalDirectories or allowWrite at it, inside it, above it,
// or through a link, or by an Edit allow rule over it, while allowRead may
// open it to reading.
func TestTheFloorClosesEachReadToWritesInBothLayers(t *testing.T) {
	home, p, real := grantedMachine(t)
	read := filepath.Join(home, "code", "library")
	if err := os.MkdirAll(read, 0o755); err != nil {
		t.Fatal(err)
	}
	via := filepath.Join(home, "library-link")
	if err := os.Symlink(read, via); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(home, "gone")
	plain, err := ArchitectFloor(p, "p", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	floor, err := ArchitectFloor(p, "p", nil, "", config.Grant{Folder: via, ReadOnly: true}, config.Grant{Folder: read, ReadOnly: true}, config.Grant{Folder: gone, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	at, rule := real(read), "Edit(/"+real(read)+"/**)"
	if !slices.Equal(floor.Reads, []string{at}) {
		t.Errorf("the floor's reads are %q, want %q", floor.Reads, at)
	}
	if !slices.Contains(floor.DenyWrite, at) || !slices.Contains(floor.Deny, rule) {
		t.Errorf("the read %s is not closed in both layers: %v", at, floor)
	}
	if len(floor.DenyWrite) != len(plain.DenyWrite)+1 || len(floor.Deny) != len(plain.Deny)+1 {
		t.Errorf("the reads added %d write paths and %d rules, want the one read's one each", len(floor.DenyWrite)-len(plain.DenyWrite), len(floor.Deny)-len(plain.Deny))
	}
	for _, path := range floor.DenyWrite {
		if strings.HasPrefix(path, at+"/") || strings.HasPrefix(path, gone) {
			t.Errorf("the floor writes %s, under a read or one that is not there", path)
		}
	}
	// As a grant, the same folder is open to writes, its agent folders
	// closed: a folder is one or the other.
	granted, err := ArchitectFloor(p, "p", nil, "", config.Grant{Folder: read})
	if err != nil || slices.Contains(granted.DenyWrite, at) || !slices.Contains(granted.DenyWrite, at+"/**/"+caseClasses(".claude")) || len(granted.Reads) != 0 {
		t.Errorf("the folder as a grant: %v, %v", granted.Reads, err)
	}

	if err := check(floorSettings(t, floor, floor.DenyWrite, floor.Deny, nil), floor, home); err != nil {
		t.Fatalf("the whole floor is refused: %v", err)
	}
	without := func(list []string, drop string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == drop })
	}
	if err := check(floorSettings(t, floor, without(floor.DenyWrite, at), floor.Deny, nil), floor, home); err == nil || !strings.Contains(err.Error(), at) || !strings.Contains(err.Error(), "sandbox.filesystem.denyWrite") {
		t.Errorf("a sandbox that may write the read: %v", err)
	}
	if err := check(floorSettings(t, floor, floor.DenyWrite, without(floor.Deny, rule), nil), floor, home); err == nil || !strings.Contains(err.Error(), rule) {
		t.Errorf("file tools that may edit the read: %v", err)
	}

	for row, c := range map[string]struct {
		key, entry, want string
	}{
		"additionalDirectories at it":   {"additionalDirectories", read, "opens " + at + " to writing"},
		"additionalDirectories by link": {"additionalDirectories", via, "opens " + at + " to writing"},
		"allowWrite inside it":          {"allowWrite", filepath.Join(read, "sub"), "opens " + at + " to writing"},
		"allowWrite above it":           {"allowWrite", filepath.Join(home, "code"), "opens " + at + " to writing"},
		"allowWrite with a wildcard":    {"allowWrite", filepath.Join(read, "*"), "opens " + at + " to writing"},
		"an Edit allow over it":         {"allow", "Edit(/" + at + "/**)", "which the floor's rule " + rule + " denies"},
		"an Edit allow inside it":       {"allow", "Edit(/" + at + "/notes.md)", "which the floor's rule " + rule + " denies"},
		"allowRead at it":               {"allowRead", read, ""},
		"allowWrite beside it":          {"allowWrite", filepath.Join(home, "code", "other"), ""},
	} {
		err := check(floorSettings(t, floor, floor.DenyWrite, floor.Deny, map[string][]string{c.key: {c.entry}}), floor, home)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", row, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: want a refusal saying %q, got %v", row, c.want, err)
		}
	}
}

// The temp folder the session's commands write, /tmp by its real location,
// /private/tmp on macOS and never the user's own TMPDIR, is among the
// folders whose agent folders the floor closes, in both layers, each letter a
// bracket class of both cases, and found so where this process may not look
// at /tmp; settings that leave out any one of its entries are refused,
// naming it.
func TestTheFloorClosesTheTempFoldersAgentFolders(t *testing.T) {
	home, p, _ := grantedMachine(t)
	tmp := tempFolder()
	if real, err := filepath.EvalSymlinks("/tmp"); err == nil && real != tmp {
		t.Errorf("the temp folder is %s, and /tmp leads to %s", tmp, real)
	}
	if runtime.GOOS == "darwin" {
		if tmp != "/private/tmp" {
			t.Errorf("the temp folder is %s on macOS, want /private/tmp", tmp)
		}
		if own, err := filepath.EvalSymlinks(os.TempDir()); err == nil && own == tmp {
			t.Errorf("the floor's temp folder is the user's TMPDIR, %s", own)
		}
	}
	floor, err := ArchitectFloor(p, "p", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	var entries []string
	for _, name := range []string{".[cC][lL][aA][uU][dD][eE]", ".[cC][oO][dD][eE][xX]", ".[aA][gG][eE][nN][tT][sS]"} {
		entries = append(entries, tmp+"/**/"+name, tmp+"/**/"+name+"/**")
	}
	for _, path := range entries {
		if !slices.Contains(floor.DenyWrite, path) || !slices.Contains(floor.Deny, "Edit(/"+path+")") {
			t.Errorf("the floor does not close %s in both layers", path)
		}
	}
	for _, path := range floor.DenyWrite {
		if path == tmp || strings.HasPrefix(path, tmp+"/**") && !slices.Contains(entries, path) {
			t.Errorf("the floor writes %s of the temp folder, beyond its agent folders", path)
		}
	}
	without := func(list []string, drop string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == drop })
	}
	for _, path := range entries {
		rule := "Edit(/" + path + ")"
		if err := check(floorSettings(t, floor, without(floor.DenyWrite, path), floor.Deny, nil), floor, home); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s left out of the sandbox: %v", path, err)
		}
		if err := check(floorSettings(t, floor, floor.DenyWrite, without(floor.Deny, rule), nil), floor, home); err == nil || !strings.Contains(err.Error(), rule) {
			t.Errorf("%s left out of the rules: %v", rule, err)
		}
	}
}

// A grant or a read whose real location holds a character a rule cannot
// carry, an accent, a parenthesis, &, #, or ~, named as written or through a
// link, is left out of the floor as one that is not there is, by the one
// judgement the session's folders take (GrantedAt), which names each such
// character once; one of saasy's own written folders led to such a place by
// a link, the workspace, the studio, or the architect folder, is refused,
// naming the characters and the link, and a config root at such a place is
// refused naming the root; each mend is true for it.
func TestAFolderARuleCannotCarryIsLeftOutOrRefused(t *testing.T) {
	home, p, real := grantedMachine(t)
	plain, err := ArchitectFloor(p, "p", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for name, chars := range map[string]string{"café": "é", "lib (old)": "()", "a&b#c~d": "&#~", "x((y))": "()"} {
		dir := filepath.Join(home, "odd", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(home, "plain-"+strings.Map(func(r rune) rune {
			if Uncarried(string(r)) != "" {
				return 'x'
			}
			return r
		}, name))
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		if at, uncarried := GrantedAt(link); at != real(dir) || uncarried != chars {
			t.Errorf("%s: GrantedAt = %q, %q; want %q, %q", name, at, uncarried, real(dir), chars)
		}
		for _, g := range []config.Grant{{Folder: dir}, {Folder: link}, {Folder: dir, ReadOnly: true}, {Folder: link, ReadOnly: true}} {
			floor, err := ArchitectFloor(p, "p", nil, "", g)
			if err != nil || !slices.Equal(floor.DenyWrite, plain.DenyWrite) || !slices.Equal(floor.Deny, plain.Deny) || len(floor.Reads) != 0 {
				t.Errorf("%+v: the floor changed: %v", g, err)
			}
		}
	}
	if at, uncarried := GrantedAt(filepath.Join(home, "gone")); at != "" || uncarried != "" {
		t.Errorf("a folder not there: %q, %q", at, uncarried)
	}
	if got := Characters("(é\x1b"); got != `'(', 'é', '\x1b'` {
		t.Errorf("Characters = %s", got)
	}

	odd := filepath.Join(home, "odd", "a&b#c~d")
	for _, dir := range []string{p.Workspace("p"), p.Studio("p"), p.Architect("p")} {
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(odd, dir); err != nil {
			t.Fatal(err)
		}
		_, err := ArchitectFloor(p, "p", nil, "")
		for _, want := range []string{real(odd), `'&', '#', '~'`, "which a permission rule cannot carry as written", dir + " is a link that leads there: put the folder itself at " + dir + " in its place"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s led to %s: want a refusal saying %q, got %v", dir, odd, want, err)
			}
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	root := config.Paths{Root: filepath.Join(home, "odd", "lib (old)", ".saasy")}
	if err := os.MkdirAll(root.Workspace("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = ArchitectFloor(root, "p", nil, "")
	for _, want := range []string{`'(', ')'`, "the config root " + root.Root + " holds them: put the config root at a plainer path"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a config root a rule cannot carry: want a refusal saying %q, got %v", want, err)
		}
	}
}

package policy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// The floor closes the credentials folder by its real location in both layers,
// to reads and writes, under the config root, outside it, and named in other
// letters; a Builder's boundary and the gate's deny it outside the root and
// refuse a preset path, a read-only folder, or an opening at, above, or inside
// it wherever it is, the gate's check trying it; and every form of saasy login
// is denied by the floor's rules, the template's own Bash(saasy *) still
// allowable (repo gotchas).
func TestTheCredentialsFolderIsClosedToEverySession(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: filepath.Join(base, ".saasy")}
	if err := os.MkdirAll(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	plain, err := ArchitectFloor(p, "p", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	closes := func(floor templates.Floor, real string) bool {
		return slices.Contains(floor.DenyWrite, real) && slices.Contains(floor.DenyRead, real) && slices.Contains(floor.Deny, "Edit(/"+real+"/**)") && slices.Contains(floor.Deny, "Read(/"+real+"/**)")
	}
	under, err := ArchitectFloor(p, "p", nil, p.Credentials())
	if err != nil || !closes(under, p.Credentials()) {
		t.Errorf("the default folder: %+v, %v", under, err)
	}
	// In other letters, on a disk that does not mind the case of a name: by
	// the letters the disk gives it.
	if other := filepath.Join(p.Root, "CONFIG"); sameFolder(other, p.ConfigDir()) {
		if floor, err := ArchitectFloor(p, "p", nil, filepath.Join(other, "credentials")); err != nil || !closes(floor, filepath.Join(p.ConfigDir(), "credentials")) {
			t.Errorf("a folder in other letters: %+v, %v", floor, err)
		}
		// In a folder that cannot be listed, as a session's temp root cannot
		// (repo gotchas): spelled all the same, nothing listed.
		unlisted := filepath.Join(base, "unlisted")
		if err := os.MkdirAll(filepath.Join(unlisted, "Creds"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(unlisted, 0o300); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(unlisted, 0o700) })
		if got, err := TrueLocation(filepath.Join(unlisted, "creds")); err != nil || got != filepath.Join(unlisted, "Creds") {
			t.Errorf("a name in a folder that cannot be listed: %q, %v", got, err)
		}
	}
	// Outside the root, through a link to its parent: by its real location.
	if err := os.MkdirAll(filepath.Join(base, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "real"), filepath.Join(base, "via")); err != nil {
		t.Fatal(err)
	}
	outside, err := ArchitectFloor(p, "p", nil, filepath.Join(base, "via", "creds"))
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "real", "creds")
	if !closes(outside, real) {
		t.Errorf("the floor does not close %s: %+v", real, outside)
	}
	if len(outside.Deny) != len(plain.Deny)+2 || len(outside.DenyWrite) != len(plain.DenyWrite)+1 || len(outside.DenyRead) != len(plain.DenyRead)+1 {
		t.Errorf("the outside folder added more than itself: %d, %d, %d", len(outside.Deny), len(outside.DenyWrite), len(outside.DenyRead))
	}

	// saasy login, in every form, denied; Bash(saasy *) still allowed.
	rules := readFloor(plain)
	for _, command := range []string{"saasy login", "saasy login claude plan", "saasy login claude plan --remove", "saasy --json login claude plan", "saasy --root /x login claude plan", "/Users/mayor/go/bin/saasy login claude plan", "~/go/bin/saasy --json login claude plan"} {
		if !slices.ContainsFunc(rules, func(f floorRule) bool { return f.tool == "Bash" && f.commands.MatchString(command) }) {
			t.Errorf("no floor rule denies %q", command)
		}
	}
	if err := liftsNoFloor("Bash(saasy *)", "allow", rules); err != nil {
		t.Errorf("the template's own allow is refused: %v", err)
	}
	if err := liftsNoFloor("Bash(saasy login *)", "allow", rules); err == nil || !strings.Contains(err.Error(), "Bash(saasy login*)") {
		t.Errorf("an allow of saasy login: %v", err)
	}

	// A Builder's boundary.
	pol := fixture(t)
	c, err := Confine(pol)
	if err != nil {
		t.Fatal(err)
	}
	pol.Credentials = testRoot + "/credentials"
	if got, err := Confine(pol); err != nil || !slices.Equal(got.DenyRead, c.DenyRead) || !slices.Equal(got.DenyWrite, c.DenyWrite) {
		t.Errorf("the default folder, which the root's closure holds: %v", err)
	}
	pol.Credentials = "/srv/creds"
	got, err := Confine(pol)
	if err != nil || !slices.Contains(got.DenyRead, "/srv/creds") || !slices.Contains(got.DenyWrite, "/srv/creds") {
		t.Errorf("a folder outside the root: %+v, %v", got, err)
	}
	for name, change := range map[string]func(p *Policy){
		"a preset read path at it":     func(p *Policy) { p.Preset.ReadPaths = append(p.Preset.ReadPaths, "/srv/creds") },
		"a preset read path above it":  func(p *Policy) { p.Preset.ReadPaths = append(p.Preset.ReadPaths, "/srv") },
		"a preset read path inside it": func(p *Policy) { p.Preset.ReadPaths = append(p.Preset.ReadPaths, "/srv/creds/codex") },
		"a read-only folder above it":  func(p *Policy) { p.ReadOnly = append(p.ReadOnly, "/srv") },
		"a folder under the root":      func(p *Policy) { p.Credentials = testRun + "/creds" },
	} {
		pol := fixture(t)
		pol.Credentials = "/srv/creds"
		change(&pol)
		if _, err := Confine(pol); err == nil || !strings.Contains(err.Error(), "credentials folder "+pol.Credentials) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// The gate's boundary: a folder outside the home and the root denied to
	// its commands and tried by its check, and a preset path above it
	// refused.
	g := gateFixture(t)
	g.Credentials = real
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	gc, err := ConfineGate(g)
	if err != nil || !slices.Contains(gc.DenyRead, real) || !slices.Contains(gc.DenyWrite, real) {
		t.Errorf("the gate's boundary: %+v, %v", gc, err)
	}
	if s, err := g.SelfTest(testRoot + "/canary"); err != nil || !slices.Contains(s.DeniedRead, real) {
		t.Errorf("the gate's check: %+v, %v", s.DeniedRead, err)
	}
	g.Preset.ReadPaths = append(g.Preset.ReadPaths, filepath.Dir(real))
	if _, err := ConfineGate(g); err == nil || !strings.Contains(err.Error(), "credentials folder "+real) {
		t.Errorf("a gate's preset path above the folder: %v", err)
	}
}

// Every Builder session's check, under either harness, lists the credentials
// folder where it is a folder, wherever it lies: outside the config root and
// under it. A path that is no folder, or none, is not listed. Listed with no
// boundary around the test, the folder is reported open, and the report then
// refuses the launch, naming it.
func TestEveryBuilderSessionsCheckListsTheCredentialsFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, ".saasy")
	outside, under, file := filepath.Join(base, "creds"), filepath.Join(root, "config", "credentials"), filepath.Join(base, "creds.txt")
	for _, dir := range []string{outside, under} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, harness := range []struct {
		name   string
		policy func(*testing.T) Policy
	}{{"Claude Code", fixture}, {"Codex", codexFixture}} {
		for _, c := range []struct {
			name, credentials string
			listed            bool
		}{
			{"a folder outside the config root", outside, true},
			{"a folder under the config root", under, true},
			{"a file", file, false},
			{"a path where nothing is", filepath.Join(base, "absent"), false},
			{"none", "", false},
		} {
			p := harness.policy(t)
			p.Root, p.Credentials = root, c.credentials
			s, err := p.SelfTest(root + "/.boundary-canary-x")
			if err != nil {
				t.Fatalf("%s, %s: %v", harness.name, c.name, err)
			}
			listed := slices.Contains(s.DeniedRead, c.credentials) && slices.Contains(s.Expected(), probeDeniedRead+c.credentials) &&
				strings.Contains(strings.Join(s.Args(), "\n")+"\n", "--denied-read\n"+c.credentials+"\n")
			if listed != c.listed {
				t.Errorf("%s, %s: the check lists %s: %v, want %v: %v", harness.name, c.name, c.credentials, listed, c.listed, s.DeniedRead)
			}
			if !c.listed && c.credentials != "" && slices.ContainsFunc(s.Expected(), func(p string) bool { return strings.Contains(p, c.credentials) }) {
				t.Errorf("%s, %s: a probe names %s: %v", harness.name, c.name, c.credentials, s.Expected())
			}
		}
	}

	// With no boundary the folder lists, and the launch is refused for it.
	scratch := t.TempDir()
	s := SelfTest{
		ReadOutside: filepath.Join(scratch, "canary"), DeniedRead: []string{outside}, RunDir: scratch, GitDir: filepath.Join(scratch, ".git"),
		CloneSettings: filepath.Join(scratch, ".claude"), Temp: scratch, Connect: SelfTestLoopback, ProxyHost: SelfTestProxyHost,
	}
	var results []ProbeResult
	for _, r := range s.Run() {
		if r.Probe == probeDeniedRead+outside {
			results = append(results, r)
		}
	}
	if len(results) != 1 || results[0].Held {
		t.Fatalf("the credentials folder, listed with no boundary: %+v", results)
	}
	if err := CheckReport(FormatReport(results), []string{probeDeniedRead + outside}); err == nil || !strings.Contains(err.Error(), "the boundary did not hold: "+probeDeniedRead+outside+" (listed "+outside+")") {
		t.Errorf("a report with the credentials folder open: %v", err)
	}
}

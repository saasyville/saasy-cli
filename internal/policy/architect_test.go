package policy

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// The floor under the Architect's settings is held in both of the vendor's
// layers, the sandbox's own list and the file tools' rules, each entry as the
// floor writes it, and the sandbox is on and stays on. Leaving any one entry
// or key out refuses the file.
func TestTheFloorIsHeldInBothLayers(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".saasy")
	project := filepath.Join(root, "projects", "p")
	workspace := filepath.Join(project, "workspace")
	for _, dir := range []string{filepath.Join(project, "charter"), filepath.Join(project, "studio", ".git"), filepath.Join(project, "records"), workspace} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	floor, err := ArchitectFloor(config.Paths{Root: root}, "p", []string{"p", "q"}, "")
	if err != nil {
		t.Fatal(err)
	}
	// Fifty-nine write paths: fifteen folders (the charter, the studio's
	// git folder, the workspace's vendor folder, the records, the Builders'
	// clones, the checkouts, the mirror's copy of the public repository, the
	// cache, the run locks, the pause flags, the fail-to-pass check's folder,
	// the runs, the pinned tools, the config's own folder, and the machine's
	// other project whole), then the config's old place, the two workspace
	// files saasy writes, the two it never writes and the vendor would load,
	// the project's three locks, the machine's lock of the fail-to-pass check
	// and its pause flag for after hours, the index and its three side files,
	// the daemon's log and socket, the folder of the machine's places for runs,
	// the project's pulls
	// folder, closed whole as a read, the twenty-four
	// patterns of the agent folders in the four folders the session writes,
	// the temp folder among them, its name's and its twin's for each of the
	// three names (the patterns' own test,
	// TestTheFloorClosesEveryAgentFolderTheSessionCouldWrite, holds them), the
	// brokers' sockets' folder, and last the logins folder. The folders' rules
	// end in /**, the files' do not; every rule is an Edit rule on an absolute
	// path, which the vendor spells with two slashes. The write paths' 59 Edit
	// rules come first of the 288 in Deny, then the read floor's 68, a Read
	// rule and an Edit rule for each of its 34 paths, the logins folder last,
	// then the command floor's 161: the git writes and the git keychain
	// readers each in the three spellings a session uses, a twin with no
	// closing * beside each of the 38 after an option, and saasy login's and
	// saasy records migrate's four patterns each, which the floor's other
	// tests, here and in architect_floor_test.go and credentials_test.go, hold
	// one by one.
	if len(floor.DenyWrite) != 59 || len(floor.Deny) != 288 || len(floor.DenyRead) != 34 {
		t.Fatalf("floor (%d, %d, %d): %+v", len(floor.DenyWrite), len(floor.Deny), len(floor.DenyRead), floor)
	}
	// The paths are real: the temp folder on macOS is reached through a link.
	realProject, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	realRoot := filepath.Dir(filepath.Dir(realProject))
	realWorkspace := filepath.Join(realProject, "workspace")
	wantPaths := []string{
		filepath.Join(realProject, "charter"), filepath.Join(realProject, "studio", ".git"), filepath.Join(realWorkspace, ".claude"), filepath.Join(realProject, "records"),
		filepath.Join(realProject, "builders"), filepath.Join(realProject, "checkouts"), filepath.Join(realProject, "mirror"), filepath.Join(realProject, "cache"), filepath.Join(realProject, "locks"), filepath.Join(realProject, "paused"),
		filepath.Join(realProject, "fail-to-pass"), filepath.Join(realRoot, "runs"), filepath.Join(realRoot, "tools"), filepath.Join(realRoot, "config"), filepath.Join(realRoot, "projects", "q"),
		filepath.Join(realRoot, "config.toml"), filepath.Join(realWorkspace, "AGENTS.md"), filepath.Join(realWorkspace, "CLAUDE.md"),
		filepath.Join(realWorkspace, "CLAUDE.local.md"), filepath.Join(realWorkspace, ".mcp.json"),
		filepath.Join(realProject, "serve.lock"), filepath.Join(realProject, "charter.lock"), filepath.Join(realProject, "records.lock"),
		filepath.Join(realRoot, "fail-to-pass.lock"), filepath.Join(realRoot, "after-hours-paused.json"),
		filepath.Join(realRoot, "index.db"), filepath.Join(realRoot, "index.db-wal"), filepath.Join(realRoot, "index.db-shm"), filepath.Join(realRoot, "index.db-journal"),
		filepath.Join(realRoot, "daemon.log"), filepath.Join(realRoot, "daemon.sock"),
		filepath.Join(realRoot, "run-places"), filepath.Join(realProject, "pulls"),
	}
	for i, want := range wantPaths {
		if floor.DenyWrite[i] != want {
			t.Errorf("denyWrite[%d] = %q, want %q", i, floor.DenyWrite[i], want)
		}
		rule := "Edit(/" + want + ")"
		if i < 15 || i >= len(wantPaths)-2 {
			rule = "Edit(/" + want + "/**)"
		}
		if floor.Deny[i] != rule {
			t.Errorf("deny[%d] = %q, want %q", i, floor.Deny[i], rule)
		}
	}

	// A file that carries the whole floor passes, whatever else it holds.
	type settings struct {
		Permissions map[string]any `json:"permissions"`
		Sandbox     map[string]any `json:"sandbox"`
		Other       string         `json:"someVendorKey"`
	}
	good := func() settings {
		return settings{
			Permissions: map[string]any{
				"allow": []string{"Bash(ls:*)"}, "deny": append([]string{"Read(~/.ssh/**)"}, floor.Deny...), "additionalDirectories": []string{"/Users/mayor/go"},
				"blockReadsOutsideWorkingDirectories": true, "disableBypassPermissionsMode": "disable",
			},
			Sandbox: map[string]any{
				"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false,
				"filesystem": map[string]any{"denyWrite": append([]string{"/Users/mayor/other"}, floor.DenyWrite...), "allowWrite": []string{"/Users/mayor/go"}, "denyRead": floor.DenyRead},
			},
			Other: "kept",
		}
	}
	raw, _ := json.Marshal(good())
	if err := check(raw, floor, home); err != nil {
		t.Fatalf("a file with the whole floor is refused: %v", err)
	}

	// Each way of falling below it.
	cases := []struct {
		name string
		edit func(s *settings) []byte
		want string
	}{
		{"sandbox off", func(s *settings) []byte { s.Sandbox["enabled"] = false; return asJSON(t, s) }, "turn the sandbox on"},
		{"sandbox key missing", func(s *settings) []byte { delete(s.Sandbox, "enabled"); return asJSON(t, s) }, "turn the sandbox on"},
		{"no failIfUnavailable", func(s *settings) []byte { delete(s.Sandbox, "failIfUnavailable"); return asJSON(t, s) }, "failIfUnavailable"},
		{"retry allowed", func(s *settings) []byte { s.Sandbox["allowUnsandboxedCommands"] = true; return asJSON(t, s) }, "retried outside"},
		{"retry asks", func(s *settings) []byte { s.Sandbox["allowUnsandboxedCommands"] = "ask"; return asJSON(t, s) }, "retried outside"},
		{"retry unsaid", func(s *settings) []byte { delete(s.Sandbox, "allowUnsandboxedCommands"); return asJSON(t, s) }, "retried outside"},
		{"an excluded command", func(s *settings) []byte { s.Sandbox["excludedCommands"] = []string{"cp *"}; return asJSON(t, s) }, "out of the sandbox"},
		{"filesystem off", func(s *settings) []byte {
			s.Sandbox["filesystem"].(map[string]any)["disabled"] = true
			return asJSON(t, s)
		}, "filesystem isolation off"},
		{"one path dropped", func(s *settings) []byte {
			s.Sandbox["filesystem"].(map[string]any)["denyWrite"] = floor.DenyWrite[1:]
			return asJSON(t, s)
		}, "sandbox.filesystem.denyWrite"},
		{"a path respelled", func(s *settings) []byte {
			paths := append([]string{}, floor.DenyWrite...)
			paths[15] = "~/.saasy/config.toml"
			s.Sandbox["filesystem"].(map[string]any)["denyWrite"] = paths
			return asJSON(t, s)
		}, "config.toml"},
		{"one rule dropped", func(s *settings) []byte { s.Permissions["deny"] = floor.Deny[:5]; return asJSON(t, s) }, "permissions.deny"},
		{"a rule written as Write", func(s *settings) []byte {
			rules := append([]string{}, floor.Deny...)
			rules[12] = strings.Replace(rules[12], "Edit(", "Write(", 1)
			s.Permissions["deny"] = rules
			return asJSON(t, s)
		}, "permissions.deny"},
		{"a rule with one slash", func(s *settings) []byte {
			rules := append([]string{}, floor.Deny...)
			rules[0] = strings.Replace(rules[0], "Edit(//", "Edit(/", 1)
			s.Permissions["deny"] = rules
			return asJSON(t, s)
		}, "permissions.deny"},
		{"a Write rule beside the floor", func(s *settings) []byte {
			s.Permissions["deny"] = append(append([]string{}, floor.Deny...), "Write(//Users/mayor/notes/**)")
			return asJSON(t, s)
		}, "never consults"},
		{"no deny list at all", func(s *settings) []byte { delete(s.Permissions, "deny"); return asJSON(t, s) }, "permissions.deny"},
		{"trailing JSON", func(s *settings) []byte { return append(asJSON(t, s), []byte(" {}")...) }, "not one JSON value"},
		{"a trailing brace", func(s *settings) []byte { return append(asJSON(t, s), '}') }, "not one JSON value"},
		{"a trailing bracket", func(s *settings) []byte { return append(asJSON(t, s), []byte(" ]")...) }, "not one JSON value"},
		{"not JSON", func(s *settings) []byte { return []byte("{{.Floor}}") }, "not one JSON value"},
		{"a list, not an object", func(s *settings) []byte { return []byte("[1]") }, "not a JSON object"},
		// The vendor reads a name by its exact spelling, and keeps the last of
		// two members with one name; a file Go would read otherwise is
		// refused.
		{"sandbox by another case", func(s *settings) []byte {
			return bytes.Replace(asJSON(t, s), []byte(`"sandbox":`), []byte(`"Sandbox":`), 1)
		}, `no "sandbox" object`},
		{"permissions by another case", func(s *settings) []byte {
			return bytes.Replace(asJSON(t, s), []byte(`"permissions":`), []byte(`"Permissions":`), 1)
		}, `no "permissions" object`},
		{"denyWrite by another case", func(s *settings) []byte {
			return bytes.Replace(asJSON(t, s), []byte(`"denyWrite":`), []byte(`"DenyWrite":`), 1)
		}, "sandbox.filesystem.denyWrite"},
		{"enabled by another case", func(s *settings) []byte {
			return bytes.Replace(asJSON(t, s), []byte(`"enabled":`), []byte(`"Enabled":`), 1)
		}, "turn the sandbox on"},
		{"a second sandbox object", func(s *settings) []byte {
			raw := asJSON(t, s)
			return append(raw[:len(raw)-1], []byte(`,"sandbox":{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false}}`)...)
		}, `"sandbox" twice`},
		{"a second permissions object", func(s *settings) []byte {
			raw := asJSON(t, s)
			return append(raw[:len(raw)-1], []byte(`,"permissions":{"allow":["Bash"]}}`)...)
		}, `"permissions" twice`},
		{"a second filesystem object", func(s *settings) []byte {
			return bytes.Replace(asJSON(t, s), []byte(`"filesystem":`), []byte(`"filesystem":{"allowWrite":["/x"]},"filesystem":`), 1)
		}, `"filesystem" twice`},
		{"a name twice deep in a list", func(s *settings) []byte {
			s.Permissions["allow"] = []map[string]any{{"a": 1}}
			raw := asJSON(t, s)
			return bytes.Replace(raw, []byte(`{"a":1}`), []byte(`{"a":1,"a":2}`), 1)
		}, `"a" twice`},
		{"disabled as a string", func(s *settings) []byte {
			s.Sandbox["filesystem"].(map[string]any)["disabled"] = "false"
			return asJSON(t, s)
		}, "filesystem isolation off"},
		{"excludedCommands null", func(s *settings) []byte { s.Sandbox["excludedCommands"] = nil; return asJSON(t, s) }, "is null"},
		{"denyWrite not a list", func(s *settings) []byte {
			s.Sandbox["filesystem"].(map[string]any)["denyWrite"] = "all"
			return asJSON(t, s)
		}, "not a list of strings"},
		{"empty", func(s *settings) []byte { return []byte(" \n") }, "empty"},
		{"a string where a bool goes", func(s *settings) []byte { s.Sandbox["enabled"] = "true"; return asJSON(t, s) }, "turn the sandbox on"},
	}
	for _, c := range cases {
		s := good()
		err := check(c.edit(&s), floor, home)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", c.name, c.want, err)
		}
	}
}

// check is CheckArchitectSettings's refusal alone.
func check(raw []byte, floor templates.Floor, home string) error {
	_, err := CheckArchitectSettings(raw, floor, home)
	return err
}

func asJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A floor path that does not exist yet is still resolved as far as it does.
func TestTheFloorResolvesLinksOnTheWay(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	got, err := realPath(filepath.Join(link, "not", "yet", "there.md"))
	if err != nil {
		t.Fatal(err)
	}
	realDir, _ := filepath.EvalSymlinks(real)
	if want := filepath.Join(realDir, "not", "yet", "there.md"); got != want {
		t.Fatalf("realPath = %q, want %q", got, want)
	}
	if _, err := ArchitectFloor(config.Paths{Root: "relative"}, "p", nil, ""); err == nil {
		t.Fatal("a relative floor path is accepted")
	}
	// The name itself is kept as written, link or not, where saasy replaces
	// what is there: the workspace's CLAUDE.md that is a link is closed by
	// its own name. A link at a name saasy does not write is refused.
	p := config.Paths{Root: dir}
	workspace := p.Workspace("p")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(real, "elsewhere.md"), filepath.Join(workspace, WorkspaceImport)); err != nil {
		t.Fatal(err)
	}
	floor, err := ArchitectFloor(p, "p", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(realDir, "..", "projects", "p", "workspace", WorkspaceImport); floor.DenyWrite[16] != filepath.Clean(want) {
		t.Errorf("the import's floor path is %q, want its own name %q", floor.DenyWrite[16], filepath.Clean(want))
	}
	if err := os.Symlink(filepath.Join(real, "other.toml"), p.OldConfig()); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchitectFloor(p, "p", nil, ""); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Fatalf("a link at config.toml: want a refusal, got %v", err)
	}
	if err := os.Remove(p.OldConfig()); err != nil {
		t.Fatal(err)
	}
	// A link at a lock's name, at the index's, or at the config's own folder
	// is refused the same: the lock is opened with no link followed, and a
	// deny on the link's name would hold the link.
	for _, name := range []string{p.ServeLock("p"), p.RecordsLock("p"), p.Index(), p.Records("p"), p.ConfigDir()} {
		if err := os.Symlink(filepath.Join(real, "other"), name); err != nil {
			t.Fatal(err)
		}
		if _, err := ArchitectFloor(p, "p", nil, ""); err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Fatalf("a link at %s: want a refusal, got %v", name, err)
		}
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	// And at the config in its folder, which the folder's rules close and a
	// read follows.
	if err := os.Mkdir(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(real, "other.toml"), p.Config()); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchitectFloor(p, "p", nil, ""); err == nil || !strings.Contains(err.Error(), p.Config()+" is a link") {
		t.Fatalf("a link at the config in its folder: want a refusal, got %v", err)
	}
}

// The mirror's copy of the public repository is closed to the session's
// writes as the checkouts are, in both of the vendor's layers, by its real
// location, whether or not it is there yet; a settings file that leaves it
// out of either layer is refused, and so is a link at its name.
func TestTheFloorClosesTheMirrorFolder(t *testing.T) {
	home := t.TempDir()
	p := config.Paths{Root: filepath.Join(home, ".saasy")}
	if err := os.MkdirAll(p.Project("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	realProject, err := filepath.EvalSymlinks(p.Project("town"))
	if err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(realProject, "mirror")
	for _, there := range []bool{false, true} {
		if there {
			if err := os.Mkdir(p.Mirror("town"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		floor, err := ArchitectFloor(p, "town", []string{"town"}, "")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(floor.DenyWrite, mirror)
		if i < 0 || i != slices.Index(floor.DenyWrite, filepath.Join(realProject, "checkouts"))+1 {
			t.Fatalf("there %v: the mirror's folder is not closed beside the checkouts: %v", there, floor.DenyWrite)
		}
		if floor.Deny[i] != "Edit(/"+mirror+"/**)" {
			t.Errorf("there %v: deny[%d] = %q, want the mirror's folder's Edit rule", there, i, floor.Deny[i])
		}
		settings := func(denyWrite, deny []string) []byte {
			return asJSON(t, map[string]any{
				"permissions": map[string]any{"deny": deny, "blockReadsOutsideWorkingDirectories": true, "disableBypassPermissionsMode": "disable"},
				"sandbox": map[string]any{
					"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false,
					"filesystem": map[string]any{"denyWrite": denyWrite, "denyRead": floor.DenyRead},
				},
			})
		}
		if err := check(settings(floor.DenyWrite, floor.Deny), floor, home); err != nil {
			t.Fatalf("there %v: the whole floor is refused: %v", there, err)
		}
		without := func(list []string, drop string) []string {
			return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == drop })
		}
		if err := check(settings(without(floor.DenyWrite, mirror), floor.Deny), floor, home); err == nil || !strings.Contains(err.Error(), mirror) {
			t.Errorf("there %v: a sandbox that may write the mirror's folder: %v", there, err)
		}
		if err := check(settings(floor.DenyWrite, without(floor.Deny, floor.Deny[i])), floor, home); err == nil || !strings.Contains(err.Error(), floor.Deny[i]) {
			t.Errorf("there %v: file tools that may edit the mirror's folder: %v", there, err)
		}
	}
	if err := os.Remove(p.Mirror("town")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), p.Mirror("town")); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchitectFloor(p, "town", []string{"town"}, ""); err == nil || !strings.Contains(err.Error(), p.Mirror("town")+" is a link") {
		t.Errorf("a link at the mirror's folder: want a refusal, got %v", err)
	}
}

// The project's pulls folder, the copies the session reads, is closed to its
// writes whole in both layers, there or not, and gains no agent folder's
// rules; where it is there it is the first of the floor's reads, and a
// settings file that opens it to writing is refused, as one that leaves it
// out of either layer is; a link at its name is refused.
func TestTheFloorClosesThePullsFolderAsARead(t *testing.T) {
	home := t.TempDir()
	p := config.Paths{Root: filepath.Join(home, ".saasy")}
	if err := os.MkdirAll(p.Project("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	realProject, err := filepath.EvalSymlinks(p.Project("town"))
	if err != nil {
		t.Fatal(err)
	}
	pulls := filepath.Join(realProject, "pulls")
	for _, there := range []bool{false, true} {
		if there {
			if err := os.Mkdir(p.Pulls("town"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		floor, err := ArchitectFloor(p, "town", []string{"town"}, "")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(floor.DenyWrite, pulls)
		if i < 0 || floor.Deny[i] != "Edit(/"+pulls+"/**)" {
			t.Fatalf("there %v: the pulls folder is not closed in both layers: %v", there, floor.DenyWrite)
		}
		for _, path := range floor.DenyWrite {
			if strings.HasPrefix(path, pulls+"/") {
				t.Errorf("there %v: the pulls folder gains %s", there, path)
			}
		}
		if got := slices.Index(floor.Reads, pulls); (there && got != 0) || (!there && got >= 0) {
			t.Errorf("there %v: the floor's reads are %q", there, floor.Reads)
		}
		settings := func(denyWrite, deny, allowWrite []string) []byte {
			return asJSON(t, map[string]any{
				"permissions": map[string]any{"deny": deny, "blockReadsOutsideWorkingDirectories": true, "disableBypassPermissionsMode": "disable"},
				"sandbox": map[string]any{
					"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false,
					"filesystem": map[string]any{"denyWrite": denyWrite, "denyRead": floor.DenyRead, "allowWrite": allowWrite},
				},
			})
		}
		without := func(list []string, drop string) []string {
			return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == drop })
		}
		if err := check(settings(floor.DenyWrite, floor.Deny, []string{}), floor, home); err != nil {
			t.Fatalf("there %v: the whole floor is refused: %v", there, err)
		}
		if err := check(settings(without(floor.DenyWrite, pulls), floor.Deny, []string{}), floor, home); err == nil || !strings.Contains(err.Error(), pulls) {
			t.Errorf("there %v: a sandbox that may write the pulls folder: %v", there, err)
		}
		if err := check(settings(floor.DenyWrite, without(floor.Deny, floor.Deny[i]), []string{}), floor, home); err == nil || !strings.Contains(err.Error(), floor.Deny[i]) {
			t.Errorf("there %v: file tools that may edit the pulls folder: %v", there, err)
		}
		if err := check(settings(floor.DenyWrite, floor.Deny, []string{p.Pulls("town")}), floor, home); there && (err == nil || !strings.Contains(err.Error(), "opens "+pulls+" to writing")) {
			t.Errorf("a settings file that opens the pulls folder to writing: %v", err)
		}
	}
	if err := os.Remove(p.Pulls("town")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), p.Pulls("town")); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchitectFloor(p, "town", []string{"town"}, ""); err == nil || !strings.Contains(err.Error(), p.Pulls("town")+" is a link") {
		t.Errorf("a link at the pulls folder: want a refusal, got %v", err)
	}
}

// architectFixture is a home folder with a config root in it, the floor of
// project town there, and the data the built-in settings render with: every
// default group, as for a charter.toml with no [architect].
func architectFixture(t *testing.T) (home string, floor templates.Floor, data templates.Data) {
	t.Helper()
	home = t.TempDir()
	p := config.Paths{Root: filepath.Join(home, ".saasy")}
	floor, err := ArchitectFloor(p, "town", []string{"town", "village"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := ArchitectDefaults(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	data = templates.Data{
		Project: "town", TicketPrefix: "tw", Chief: "mayor", Home: home, Root: p.Root,
		Studio: p.Studio("town"), Workspace: p.Workspace("town"), Charter: p.Charter("town"),
		Records: p.ArchitectRecords("town"), DaemonRecords: p.Records("town"),
		Grants: []string{filepath.Join(home, "code")}, Floor: floor, Defaults: defaults,
	}
	return home, floor, data
}

// renderBuiltIn renders the built-in settings template with data, as a
// charter with none of its own has it rendered (charter.renderWorkspace).
func renderBuiltIn(t *testing.T, data templates.Data) []byte {
	t.Helper()
	out, err := templates.Render(templates.Set{}, "workspace/claudecode/settings.json.tmpl", data)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The floor fences reads as well as writes, and carries the command denies of
// git's writes, the code hosts' tools, the shells, and the programs that run
// another command, with automatic approval off and bypass mode closed; no
// settings file passes that leaves any of it out, turns a key the other way,
// lists under allow or ask what it denies, or opens what it closes to reading.
func TestTheFloorFencesReadsAndCarriesTheDenies(t *testing.T) {
	home, floor, _ := architectFixture(t)
	// The read floor, by name and in the vendor's home form, in both layers,
	// each rule after the write floor's own and in the order of the paths, its
	// Edit rule beside it, so that the session's file tools may neither read
	// nor write there.
	for _, path := range []string{
		"~/.ssh", "~/.aws", "~/.gnupg", "~/.config", "~/.netrc", "~/.credentials", "~/Library",
		"~/.bash_history", "~/.zsh_history", "~/.zsh_sessions", "~/.bash_sessions",
		"~/.claude/.credentials.json", "~/.claude/settings.json", "~/.claude.json",
	} {
		if !slices.Contains(floor.DenyRead, path) {
			t.Errorf("denyRead lacks %s: %v", path, floor.DenyRead)
		}
	}
	writes := len(floor.DenyWrite)
	for i, path := range floor.DenyRead {
		rule := floor.Deny[writes+2*i]
		// A path written out in full, the logins folder's, is spelled in a rule
		// with two slashes.
		if filepath.IsAbs(path) {
			path = rulePath(path)
		}
		if rule != "Read("+path+")" && rule != "Read("+path+"/**)" {
			t.Errorf("deny[%d] = %s, want the read rule of %s", writes+2*i, rule, path)
		}
	}
	for _, rule := range []string{
		"Read(~/.ssh/**)", "Read(~/.config/**)", "Read(~/Library/**)", "Read(~/.netrc)", "Read(~/.zsh_history)",
		"Bash(git add *)", "Bash(git commit *)", "Bash(git push *)", "Bash(git fetch *)", "Bash(git checkout *)",
		"Bash(git merge *)", "Bash(git rebase *)", "Bash(git reset *)", "Bash(gh *)",
		"Bash(find * -exec*)",
		"Bash(xargs *)", "Bash(env *)", "Bash(awk *)",
		"Bash(sh *)", "Bash(bash *)", "Bash(zsh *)",
	} {
		if !slices.Contains(floor.Deny, rule) {
			t.Errorf("deny lacks %s", rule)
		}
	}

	// A file with the whole floor passes, with what the floor leaves to a
	// charter: git's reads allowed beside its denied writes, other folders
	// opened to reading, any mode but bypass, and auto mode closed or not.
	good := func() map[string]any {
		return map[string]any{
			"permissions": map[string]any{
				"allow":                               []string{"Bash(ls:*)", "Bash(git status:*)", "Bash(git log:*)", "Bash(rmdir:*)", "Bash(find:*)", "Read(~/notes/**)"},
				"deny":                                append([]string{}, floor.Deny...),
				"blockReadsOutsideWorkingDirectories": true, "disableBypassPermissionsMode": "disable",
				"additionalDirectories": []string{"~/code", filepath.Join(home, "go"), "/opt/data"},
			},
			"sandbox": map[string]any{
				"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false,
				"filesystem": map[string]any{"denyWrite": floor.DenyWrite, "denyRead": floor.DenyRead, "allowRead": []string{"~/notes"}},
			},
		}
	}
	perms := func(s map[string]any) map[string]any { return s["permissions"].(map[string]any) }
	sandbox := func(s map[string]any) map[string]any { return s["sandbox"].(map[string]any) }
	fs := func(s map[string]any) map[string]any { return sandbox(s)["filesystem"].(map[string]any) }
	without := func(rule string) []string {
		return slices.DeleteFunc(append([]string{}, floor.Deny...), func(r string) bool { return r == rule })
	}
	if err := check(asJSON(t, good()), floor, home); err != nil {
		t.Fatalf("a file with the whole floor is refused: %v", err)
	}
	for _, mode := range []string{"default", "acceptEdits", "plan", "auto", "dontAsk"} {
		s := good()
		perms(s)["defaultMode"] = mode
		perms(s)["disableAutoMode"] = "disable"
		if err := check(asJSON(t, s), floor, home); err != nil {
			t.Errorf("starting in %s is refused: %v", mode, err)
		}
	}

	// A link to a closed folder, opened by the link's name.
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "keys")
	if err := os.Symlink(filepath.Join(home, ".ssh"), link); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		edit func(s map[string]any)
		want string
	}{
		{"autoAllowBashIfSandboxed unsaid", func(s map[string]any) { delete(sandbox(s), "autoAllowBashIfSandboxed") }, "autoAllowBashIfSandboxed"},
		{"autoAllowBashIfSandboxed on", func(s map[string]any) { sandbox(s)["autoAllowBashIfSandboxed"] = true }, "autoAllowBashIfSandboxed"},
		{"autoAllowBashIfSandboxed as a string", func(s map[string]any) { sandbox(s)["autoAllowBashIfSandboxed"] = "false" }, "autoAllowBashIfSandboxed"},
		{"denyRead unsaid", func(s map[string]any) { delete(fs(s), "denyRead") }, "sandbox.filesystem.denyRead"},
		{"one read path dropped", func(s map[string]any) { fs(s)["denyRead"] = floor.DenyRead[1:] }, "a read of ~/.ssh: it must be listed in sandbox.filesystem.denyRead"},
		{"the read rules dropped", func(s map[string]any) {
			perms(s)["deny"] = append(append([]string{}, floor.Deny[:writes]...), floor.Deny[writes+2*len(floor.DenyRead):]...)
		}, "the floor's rule Read(~/.ssh/**)"},
		{"one read rule dropped", func(s map[string]any) { perms(s)["deny"] = without("Read(~/.netrc)") }, "the floor's rule Read(~/.netrc)"},
		{"one edit rule beside a read dropped", func(s map[string]any) { perms(s)["deny"] = without("Edit(~/.netrc)") }, "the floor's rule Edit(~/.netrc)"},
		{"exec dropped", func(s map[string]any) { perms(s)["deny"] = without("Bash(exec *)") }, "the floor's rule Bash(exec *)"},
		{"a git write dropped", func(s map[string]any) { perms(s)["deny"] = without("Bash(git push *)") }, "the floor's rule Bash(git push *)"},
		{"gh dropped", func(s map[string]any) { perms(s)["deny"] = without("Bash(gh *)") }, "the floor's rule Bash(gh *)"},
		{"a find form dropped", func(s map[string]any) { perms(s)["deny"] = without("Bash(find * -exec*)") }, "the floor's rule Bash(find * -exec*)"},
		{"a wrapper dropped", func(s map[string]any) { perms(s)["deny"] = without("Bash(xargs *)") }, "the floor's rule Bash(xargs *)"},
		{"a shell dropped", func(s map[string]any) { perms(s)["deny"] = without("Bash(bash *)") }, "the floor's rule Bash(bash *)"},
		{"the keychain's reader dropped", func(s map[string]any) { perms(s)["deny"] = without("Bash(security *)") }, "the floor's rule Bash(security *)"},
		{"a floor rule in the other form", func(s map[string]any) {
			perms(s)["deny"] = append(without("Bash(git push *)"), "Bash(git push:*)")
		}, "the floor's rule Bash(git push *)"},
		{"the read fence unsaid", func(s map[string]any) { delete(perms(s), "blockReadsOutsideWorkingDirectories") }, "blockReadsOutsideWorkingDirectories"},
		{"the read fence off", func(s map[string]any) { perms(s)["blockReadsOutsideWorkingDirectories"] = false }, "blockReadsOutsideWorkingDirectories"},
		{"bypass open", func(s map[string]any) { delete(perms(s), "disableBypassPermissionsMode") }, "disableBypassPermissionsMode"},
		{"bypass closed by another word", func(s map[string]any) { perms(s)["disableBypassPermissionsMode"] = "enable" }, "disableBypassPermissionsMode"},
		{"bypass closed by a bool", func(s map[string]any) { perms(s)["disableBypassPermissionsMode"] = true }, "disableBypassPermissionsMode"},
		{"starting in bypass", func(s map[string]any) { perms(s)["defaultMode"] = "bypassPermissions" }, "start the session in bypassPermissions"},
		{"a mode the vendor would refuse", func(s map[string]any) { perms(s)["defaultMode"] = "yolo" }, "not one of the modes"},
		{"a mode that is no string", func(s map[string]any) { perms(s)["defaultMode"] = 1 }, "not one of the modes"},
		{"bash allowed", func(s map[string]any) { perms(s)["allow"] = []string{"Bash(bash:*)"} }, `"Bash(bash:*)" under permissions.allow, which the floor's rule Bash(bash *) denies`},
		{"bash allowed in the other form", func(s map[string]any) { perms(s)["allow"] = []string{"Bash(bash *)"} }, "the floor's rule Bash(bash *)"},
		{"bash allowed with its arguments", func(s map[string]any) { perms(s)["allow"] = []string{"Bash(bash -c x)"} }, "the floor's rule Bash(bash *)"},
		{"a push allowed", func(s map[string]any) { perms(s)["allow"] = []string{"Bash(git push origin main)"} }, "the floor's rule Bash(git push *)"},
		{"a find form asked", func(s map[string]any) { perms(s)["ask"] = []string{"Bash(find * -exec*)"} }, "under permissions.ask"},
		{"a key allowed", func(s map[string]any) { perms(s)["allow"] = []string{"Read(~/.ssh/id_ed25519)"} }, "the floor's rule Read(~/.ssh/**)"},
		{"a floor write allowed", func(s map[string]any) {
			perms(s)["allow"] = []string{strings.Replace(floor.Deny[0], "/**)", "/charter.toml)", 1)}
		}, "the floor's rule " + floor.Deny[0]},
		{"the home folder opened", func(s map[string]any) { perms(s)["additionalDirectories"] = []string{"~"} }, "holds the home folder"},
		{"the home folder opened in full", func(s map[string]any) { perms(s)["additionalDirectories"] = []string{home} }, "holds the home folder"},
		{"the disk opened", func(s map[string]any) { perms(s)["additionalDirectories"] = []string{"/"} }, "holds the home folder"},
		{"a closed folder opened", func(s map[string]any) { perms(s)["additionalDirectories"] = []string{"~/.aws"} }, "opens ~/.aws"},
		{"a folder in a closed one opened", func(s map[string]any) {
			perms(s)["additionalDirectories"] = []string{filepath.Join(home, ".config", "gh")}
		}, "opens ~/.config"},
		{"a closed folder opened through a link", func(s map[string]any) { perms(s)["additionalDirectories"] = []string{link} }, "opens ~/.ssh"},
		{"a relative folder", func(s map[string]any) { perms(s)["additionalDirectories"] = []string{"../../.."} }, "neither an absolute path nor one from ~"},
		{"a closed folder reopened to commands", func(s map[string]any) { fs(s)["allowRead"] = []string{"~/.gnupg"} }, "sandbox.filesystem.allowRead holds \"~/.gnupg\", which opens ~/.gnupg"},
		{"the home folder reopened to commands", func(s map[string]any) { fs(s)["allowRead"] = []string{"~/"} }, "holds the home folder"},
	}
	for _, c := range cases {
		s := good()
		c.edit(s)
		err := check(asJSON(t, s), floor, home)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", c.name, c.want, err)
		}
	}
	if err := check(asJSON(t, good()), floor, "home"); err == nil || !strings.Contains(err.Error(), "not an absolute path") {
		t.Errorf("a relative home folder: got %v", err)
	}
}

// The built-in template carries the whole floor and saasy's defaults, which a
// charter may change: auto mode is not closed, and the network, privilege,
// credential, and disk tools are denied; the mode the session starts in is not
// the template's (TestTheStartingModeIsTheVendors). A copy with a default
// changed still holds the floor; the same copy with a floor key turned is
// refused.
func TestTheDefaultsRenderAndACharterMayChangeThem(t *testing.T) {
	home, floor, data := architectFixture(t)
	out := renderBuiltIn(t, data)
	if err := check(out, floor, home); err != nil {
		t.Fatalf("the built-in falls below the floor: %v\n%s", err, out)
	}
	var got struct {
		Permissions map[string]json.RawMessage `json:"permissions"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if mode, set := got.Permissions["defaultMode"]; set {
		t.Errorf("the built-in starts the session in %s; the mode is the user's own or the vendor's default", mode)
	}
	if _, set := got.Permissions["disableAutoMode"]; set {
		t.Error("the built-in closes auto mode, which is each Chief's own choice")
	}
	var deny []string
	if err := json.Unmarshal(got.Permissions["deny"], &deny); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(deny[:len(floor.Deny)], floor.Deny) {
		t.Errorf("the deny list does not open with the floor, in its order:\n%v", deny)
	}
	defaults := deny[len(floor.Deny):]
	for _, rule := range []string{"Bash(curl *)", "Bash(ssh *)", "Bash(sudo *)", "Bash(chmod *)", "Bash(op *)", "Bash(gpg *)", "Bash(dd *)", "Bash(diskutil *)"} {
		if !slices.Contains(defaults, rule) {
			t.Errorf("the defaults lack %s: %v", rule, defaults)
		}
	}

	// A charter's own template, the built-in with its first default, rm, let
	// through (the defaults are .Defaults', not the template's text) and the
	// session started in default mode: rendered, held to the floor, passed.
	raw, _, err := templates.Read(templates.Set{}, "workspace/claudecode/settings.json.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(strings.Replace(string(raw), `paths .Floor.Deny .Defaults.Deny`, `paths .Floor.Deny (slice .Defaults.Deny 1)`, 1), `"blockReadsOutsideWorkingDirectories": true,`, `"defaultMode": "default", "blockReadsOutsideWorkingDirectories": true,`, 1)
	if changed == string(raw) || !strings.Contains(changed, "(slice .Defaults.Deny 1)") || !strings.Contains(changed, `"defaultMode": "default"`) || data.Defaults.Deny[0] != "Bash(rm *)" {
		t.Fatal("the built-in no longer has the default this row changes")
	}
	out, err = templates.RenderText("architect/claudecode/settings.json.tmpl", []byte(changed), data)
	if err != nil {
		t.Fatal(err)
	}
	if err := check(out, floor, home); err != nil {
		t.Errorf("a charter's change of a default is refused: %v", err)
	}
	if bytes.Contains(out, []byte("Bash(rm *)")) || !bytes.Contains(out, []byte("Bash(curl *)")) || !bytes.Contains(out, []byte(`"defaultMode": "default"`)) {
		t.Errorf("the change did not render:\n%s", out)
	}
	// The same copy with a floor key turned is not a default changed.
	turned := strings.Replace(changed, `"autoAllowBashIfSandboxed": false`, `"autoAllowBashIfSandboxed": true`, 1)
	if out, err = templates.RenderText("architect/claudecode/settings.json.tmpl", []byte(turned), data); err != nil {
		t.Fatal(err)
	}
	if err := check(out, floor, home); err == nil || !strings.Contains(err.Error(), "autoAllowBashIfSandboxed") {
		t.Errorf("a floor key turned in a charter's copy: got %v", err)
	}
}

// The built-in settings as the workspace gets them, whole, for a reader to see
// the three parts in one file. The paths of the machine are the fixture's,
// written as the home folder /home/mayor, and /tmp's real location, the
// floor's temp folder, as /tmp.
func TestTheArchitectSettingsMatchGolden(t *testing.T) {
	home, floor, data := architectFixture(t)
	out := renderBuiltIn(t, data)
	if err := check(out, floor, home); err != nil {
		t.Fatalf("the built-in falls below the floor: %v", err)
	}
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	// The real path first: on macOS the temp folder's given path is a part of
	// its real one.
	out = bytes.ReplaceAll(out, []byte(real), []byte("/home/mayor"))
	out = bytes.ReplaceAll(out, []byte(home), []byte("/home/mayor"))
	out = bytes.ReplaceAll(out, []byte(tempFolder()+"/**/"), []byte("/tmp/**/"))
	golden(t, "architect-settings.golden.json", out)
}

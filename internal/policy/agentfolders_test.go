package policy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The floor closes every agent folder, at any depth and in any letter case,
// in each folder the Architect's session writes that it does not close
// whole: the workspace, the studio, the project's architect folder, the temp
// folder /tmp, and each grant, each by its real location, in both layers,
// each letter of the name a bracket class of both cases. Settings that leave
// out any one entry, or carry one in a single letter case, are refused,
// naming it; a grant that is not there adds nothing, nor one whose real
// location a rule cannot carry; one of saasy's own written folders a rule
// cannot carry is refused, naming it and its mend; the folders the floor
// closes whole gain nothing.
func TestTheFloorClosesEveryAgentFolderTheSessionCouldWrite(t *testing.T) {
	home := t.TempDir()
	p := config.Paths{Root: filepath.Join(home, ".saasy")}
	for _, dir := range []string{p.Workspace("p"), p.Studio("p"), p.Architect("p"), p.Charter("p"), p.Records("p"), p.Pulls("p"), p.ConfigDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A grant named through a link, closed where it leads, and one that is not
	// there.
	grant := filepath.Join(home, "code")
	if err := os.Mkdir(grant, 0o755); err != nil {
		t.Fatal(err)
	}
	via := filepath.Join(home, "via")
	if err := os.Symlink(grant, via); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(home, "gone")
	floor, err := ArchitectFloor(p, "p", nil, "", config.Grant{Folder: via}, config.Grant{Folder: gone})
	if err != nil {
		t.Fatal(err)
	}
	real := func(path string) string {
		t.Helper()
		got, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	spelled := map[string]string{".claude": ".[cC][lL][aA][uU][dD][eE]", ".codex": ".[cC][oO][dD][eE][xX]", ".agents": ".[aA][gG][eE][nN][tT][sS]"}
	if len(AgentFolders) != len(spelled) {
		t.Fatalf("the agent folders are %v, and this row spells %d", AgentFolders, len(spelled))
	}
	var entries []string
	for _, dir := range []string{real(p.Workspace("p")), real(p.Studio("p")), real(p.Architect("p")), tempFolder(), real(grant)} {
		for _, name := range AgentFolders {
			pattern := dir + "/**/" + spelled[name]
			entries = append(entries, pattern, pattern+"/**")
		}
	}
	for _, path := range entries {
		if !slices.Contains(floor.DenyWrite, path) {
			t.Errorf("denyWrite lacks %s", path)
		}
		if rule := "Edit(/" + path + ")"; !slices.Contains(floor.Deny, rule) {
			t.Errorf("deny lacks %s", rule)
		}
	}
	// Nothing else is a pattern: no grant that is not there, and nothing in the
	// charter's, the records', the pulls, or the config's folder, which the
	// floor closes whole.
	var patterns []string
	for _, path := range floor.DenyWrite {
		if strings.Contains(path, "**") {
			patterns = append(patterns, path)
		}
	}
	if len(patterns) != len(entries) {
		t.Errorf("the floor writes %d patterns, want the %d of the written folders: %v", len(patterns), len(entries), patterns)
	}
	for _, closed := range []string{real(p.Charter("p")), real(p.Records("p")), real(p.Pulls("p")), real(p.ConfigDir()), gone} {
		for _, path := range patterns {
			if strings.HasPrefix(path, closed+"/") {
				t.Errorf("%s gains %s", closed, path)
			}
		}
	}
	without, err := ArchitectFloor(p, "p", nil, "", config.Grant{Folder: via})
	if err != nil || !slices.Equal(without.DenyWrite, floor.DenyWrite) || !slices.Equal(without.Deny, floor.Deny) {
		t.Errorf("a grant that is not there changes the floor: %v", err)
	}

	// The check requires each entry in its own layer, as written.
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
		t.Fatalf("the whole floor is refused: %v", err)
	}
	// A list with one entry replaced, or left out where with is "".
	swap := func(list []string, entry, with string) []string {
		out := slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == entry })
		if with != "" {
			out = append(out, with)
		}
		return out
	}
	plain := func(path string) string {
		for name, classes := range spelled {
			path = strings.ReplaceAll(path, classes, name)
		}
		return path
	}
	for _, path := range entries {
		rule := "Edit(/" + path + ")"
		for _, c := range []struct {
			row             string
			denyWrite, deny []string
			want            string
		}{
			{"left out of the sandbox", swap(floor.DenyWrite, path, ""), floor.Deny, path},
			{"in one letter case in the sandbox", swap(floor.DenyWrite, path, plain(path)), floor.Deny, path},
			{"left out of the rules", floor.DenyWrite, swap(floor.Deny, rule, ""), rule},
			{"in one letter case in the rules", floor.DenyWrite, swap(floor.Deny, rule, plain(rule)), rule},
		} {
			if err := check(settings(c.denyWrite, c.deny), floor, home); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s %s: want a refusal naming it, got %v", path, c.row, err)
			}
		}
	}

	// A grant whose real location a rule cannot carry is left out, as one
	// that is not there is; the architect folder led to one is refused,
	// naming it and its mend.
	odd := filepath.Join(home, "co[de]")
	if err := os.Mkdir(odd, 0o755); err != nil {
		t.Fatal(err)
	}
	if left, err := ArchitectFloor(p, "p", nil, "", config.Grant{Folder: via}, config.Grant{Folder: odd}); err != nil || !slices.Equal(left.DenyWrite, floor.DenyWrite) || !slices.Equal(left.Deny, floor.Deny) {
		t.Errorf("a grant at a path a rule cannot carry changes the floor: %v", err)
	}
	if err := os.Remove(p.Architect("p")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(odd, p.Architect("p")); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchitectFloor(p, "p", nil, ""); err == nil || !strings.Contains(err.Error(), real(odd)) || !strings.Contains(err.Error(), "the Architect's session writes") {
		t.Errorf("the architect folder led to a path a rule cannot carry: %v", err)
	}
}

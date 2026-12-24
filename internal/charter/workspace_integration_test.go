//go:build integration

package charter

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// workspaceFile reads one of the three written files of the machine's
// workspace, "" when it is not a plain file.
func (m *machine) workspaceFile(name string) string {
	m.t.Helper()
	path := filepath.Join(m.p.Workspace("town"), filepath.FromSlash(name))
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		m.t.Fatal(err)
	}
	return string(raw)
}

// settingsOf decodes the written settings.
func (m *machine) settingsOf() (deny, denyWrite, additional []string) {
	m.t.Helper()
	var got struct {
		Permissions struct {
			Deny                  []string `json:"deny"`
			AdditionalDirectories []string `json:"additionalDirectories"`
		} `json:"permissions"`
		Sandbox struct {
			Filesystem struct {
				DenyWrite []string `json:"denyWrite"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal([]byte(m.workspaceFile(policy.WorkspaceSettings)), &got); err != nil {
		m.t.Fatalf("the written settings are not JSON: %v", err)
	}
	return got.Permissions.Deny, got.Sandbox.Filesystem.DenyWrite, got.Permissions.AdditionalDirectories
}

// The three files are written from the commit, with the machine's paths
// filled in, and a link at a name is replaced.
func TestTheWorkspaceIsWrittenFromTheCommit(t *testing.T) {
	m, _ := seeded(t, base+api)
	// A grant of this machine's, and the workspace as an older project add
	// left it: the studio link, and a link where CLAUDE.md was.
	grant := filepath.Join(t.TempDir(), "code")
	if err := os.Mkdir(grant, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Read(m.p)
	if err != nil {
		t.Fatal(err)
	}
	proj := cfg.Projects["town"]
	proj.ArchitectGrants = []string{grant}
	cfg.Projects["town"] = proj
	if err := config.Save(m.p, cfg); err != nil {
		t.Fatal(err)
	}
	m.c = At(m.p, "town", proj)
	workspace := m.p.Workspace("town")
	if err := os.MkdirAll(filepath.Join(m.p.Studio("town"), "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../studio", filepath.Join(workspace, "studio")); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(m.p.Studio("town"), "workspace", "CLAUDE.md")
	if err := os.WriteFile(elsewhere, []byte("the old file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(workspace, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("studio/workspace/CLAUDE.md", filepath.Join(workspace, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}

	ch := m.open()
	res, err := ch.WriteWorkspace(t.Context())
	if err != nil {
		t.Fatalf("WriteWorkspace: %v", err)
	}
	if len(res.Written) != 3 || len(res.FromCharter) != 0 {
		t.Fatalf("written %v from %v", res.Written, res.FromCharter)
	}
	// The import, a plain file where the link was, and the old target
	// untouched: nothing was written through the link.
	if got := m.workspaceFile("CLAUDE.md"); got != "@AGENTS.md\n" {
		t.Errorf("CLAUDE.md = %q", got)
	}
	if raw, _ := os.ReadFile(elsewhere); string(raw) != "the old file\n" {
		t.Errorf("the link's target was written: %q", raw)
	}
	// The instructions, with this machine's paths.
	agents := m.workspaceFile("AGENTS.md")
	for _, want := range []string{"You are the Architect", m.p.Studio("town"), m.p.Records("town"), m.p.ArchitectRecords("town"), m.p.Charter("town"), "charter-draft/"} {
		if !strings.Contains(agents, want) {
			t.Errorf("AGENTS.md lacks %q:\n%s", want, agents)
		}
	}
	// The settings: the floor in both layers, by real path, and no folder,
	// the grant's among them: a session's folders come from its launch. The
	// grant is named where the floor closes the agent folders in it alone.
	floor, err := policy.ArchitectFloor(m.p, "town", []string{"town"}, "")
	if err != nil {
		t.Fatal(err)
	}
	deny, denyWrite, additional := m.settingsOf()
	for _, path := range floor.DenyWrite {
		if !contains(denyWrite, path) {
			t.Errorf("denyWrite lacks %s: %v", path, denyWrite)
		}
	}
	for _, rule := range floor.Deny {
		if !contains(deny, rule) {
			t.Errorf("deny lacks %s: %v", rule, deny)
		}
	}
	if settings := m.workspaceFile(policy.WorkspaceSettings); len(additional) != 0 || strings.Contains(outsideTheFloor(t, settings, m.p, grant), grant) || strings.Contains(settings, `"allowWrite"`) {
		t.Errorf("the settings name a folder: additionalDirectories %v\n%s", additional, settings)
	}
	if _, err := policy.CheckArchitectSettings([]byte(m.workspaceFile(policy.WorkspaceSettings)), floor, m.c.here().home); err != nil {
		t.Errorf("the written settings fall below the floor: %v", err)
	}
	// The skills are installed beside them.
	if res.Skills == nil || len(res.Skills.Installed) == 0 {
		t.Errorf("the Architect's skills were not installed: %+v", res.Skills)
	}
	// The charter's own AGENTS.md wins, whole and first in place of the
	// built-in; saasy's default rules follow it, then its safety rules, with
	// this machine's paths, and the notice of an update after those, the file
	// following version 0; and the record says the file is the charter's.
	own := "# Town\n\nThe project's own instructions.\n"
	m.write(ArchitectInstructions, own)
	m.commit("architect")
	res, err = m.open().WriteWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	version, err := templates.InstructionsVersion()
	if err != nil {
		t.Fatal(err)
	}
	got := m.workspaceFile("AGENTS.md")
	first, rest, _ := cutAt(got, defaultHeading)
	_, rest, _ = cutAt(rest, safetyHeading)
	safety, notice, cut := cutAt(rest, noticeHeading)
	if first != own+"\n" || !cut || strings.Contains(got, "You are the Architect") || !strings.HasSuffix(notice, fmt.Sprintf("reaches %d.\n", version)) {
		t.Errorf("AGENTS.md is not the charter's file, the default rules, the safety rules, and the notice: %q", got)
	}
	testutil.SaysEach(t, "the safety rules", safety, "saasy-within-the-boundary", m.p.Charter("town"), m.p.ArchitectRecords("town"))
	testutil.SaysEach(t, "the notice", notice, fmt.Sprintf("are at version %d", version), "follow version 0", fmt.Sprintf("until the key reaches %d", version))
	if strings.Join(res.FromCharter, ",") != ArchitectInstructions {
		t.Errorf("from the charter: %v", res.FromCharter)
	}
	// Nothing reads the file on disk: an edit of the charter's AGENTS.md left
	// uncommitted changes nothing the workspace gets.
	m.write(ArchitectInstructions, "# Town\n\nEdited and not committed.\n")
	if _, err := m.open().WriteWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := m.workspaceFile("AGENTS.md"); !strings.Contains(got, "The project's own") {
		t.Errorf("the uncommitted edit reached the workspace: %q", got)
	}
}

// outsideTheFloor is the settings' text with each entry of the floor that
// closes the agent folders in grant taken out, as the settings quote it, each
// required there: what is left names the grant only where it opens it.
func outsideTheFloor(t *testing.T, settings string, p config.Paths, grant string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(grant)
	if err != nil {
		t.Fatal(err)
	}
	floor, err := policy.ArchitectFloor(p, "town", nil, "", config.Grant{Folder: grant})
	if err != nil {
		t.Fatal(err)
	}
	closing := 0
	for _, entry := range slices.Concat(floor.DenyWrite, floor.Deny) {
		if !strings.Contains(entry, real+"/") {
			continue
		}
		closing++
		if quoted := `"` + entry + `"`; !strings.Contains(settings, quoted) {
			t.Errorf("the settings lack the floor's %s", entry)
		} else {
			settings = strings.ReplaceAll(settings, quoted, "")
		}
	}
	if closing == 0 {
		t.Errorf("the floor closes nothing in the grant %s", grant)
	}
	return settings
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Settings that leave out any one entry of the floor are refused, in the
// commit and before a commit, and the file on disk is unchanged.
func TestSettingsBelowTheFloorAreRefused(t *testing.T) {
	m, _ := seeded(t, base+api)
	workspace := m.p.Workspace("town")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.open().WriteWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := m.workspaceFile(policy.WorkspaceSettings)
	if before == "" {
		t.Fatal("no settings written")
	}
	good := `{"permissions": {"deny": {{json .Floor.Deny}}, "blockReadsOutsideWorkingDirectories": true, "disableBypassPermissionsMode": "disable"}, "sandbox": {"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false, "filesystem": {"denyWrite": {{json .Floor.DenyWrite}}, "denyRead": {{json .Floor.DenyRead}}}}}`
	bad := []struct{ name, text, want string }{
		{"the sandbox off", strings.Replace(good, `"enabled": true`, `"enabled": false`, 1), "turn the sandbox on"},
		{"no failIfUnavailable", strings.Replace(good, `"failIfUnavailable": true, `, "", 1), "failIfUnavailable"},
		{"a retry outside", strings.Replace(good, `"allowUnsandboxedCommands": false`, `"allowUnsandboxedCommands": true`, 1), "retried outside"},
		{"an excluded command", strings.Replace(good, `"enabled": true`, `"enabled": true, "excludedCommands": ["cp *"]`, 1), "out of the sandbox"},
		{"the rules dropped", strings.Replace(good, `{{json .Floor.Deny}}`, `[]`, 1), "permissions.deny"},
		{"one path dropped", strings.Replace(good, `{{json .Floor.DenyWrite}}`, `{{json (slice .Floor.DenyWrite 1)}}`, 1), "sandbox.filesystem.denyWrite"},
		{"a rule respelled", strings.Replace(good, `{{json .Floor.Deny}}`, `["Edit(/Users/example/.saasy/config.toml)"]`, 1), "permissions.deny"},
		{"not JSON", `{{.Floor}}`, "not one JSON value"},
		{"not a template", `{{.NoSuchField}}`, "can't evaluate"},
		{"empty", "", "empty"},
	}
	for _, c := range bad {
		m.write(ArchitectSettings, c.text)
		// Before a commit: the folder does not check, and status says so.
		st := m.c.Status(t.Context())
		if !strings.Contains(strings.Join(st.Problems, "\n"), c.want) || !strings.Contains(strings.Join(st.Problems, "\n"), ArchitectSettings) {
			t.Errorf("%s: status does not name the file and the reason: %v", c.name, st.Problems)
		}
		// In the commit: nothing is read from the charter.
		m.commit(c.name)
		_, err := m.c.Open(t.Context())
		wantErr(t, err, ArchitectSettings+" cannot be used", c.want)
		if got := m.workspaceFile(policy.WorkspaceSettings); got != before {
			t.Fatalf("%s: the settings on disk changed", c.name)
		}
	}
	// The good template is accepted and written, and the charter supplied it.
	m.write(ArchitectSettings, good)
	m.commit("good settings")
	res, err := m.open().WriteWorkspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.FromCharter, ",") != ArchitectSettings {
		t.Errorf("from the charter: %v", res.FromCharter)
	}
	if got := m.workspaceFile(policy.WorkspaceSettings); got == before || !strings.Contains(got, `"enabled":true`) && !strings.Contains(got, `"enabled": true`) {
		t.Errorf("the good settings were not written: %q", got)
	}

	// The Architect's instructions are held to being text, and to no budget;
	// a vendor folder saasy has no runner for is refused.
	m.write(ArchitectInstructions, strings.Repeat("a line\n", 101))
	m.commit("long")
	if err := must(m.c.Open(t.Context())); err != nil {
		t.Errorf("instructions of 101 lines are refused: %v", err)
	}
	m.write(ArchitectInstructions, " \n")
	m.commit("empty")
	wantErr(t, must(m.c.Open(t.Context())), ArchitectInstructions+" cannot be used", "it is empty")
	m.write(ArchitectInstructions, "\xff\xfe")
	m.commit("binary")
	wantErr(t, must(m.c.Open(t.Context())), ArchitectInstructions+" cannot be used", "UTF-8")
	m.write(ArchitectInstructions, "# Town\n")
	m.write("architect/codex/settings.json.tmpl", "{}")
	m.commit("codex")
	wantErr(t, must(m.c.Open(t.Context())), "architect/codex/settings.json.tmpl is not a file this saasy reads")
}

func must(_ *Charter, err error) error { return err }

// A charter's own settings template, the built-in with one part of the floor
// taken out or turned, or with a floor rule let through, is refused by
// `charter apply` with the rule or the key named and nothing changed, and at
// every open once committed; the built-in with a default changed is applied
// and written.
func TestAChartersSettingsCannotLiftTheFloor(t *testing.T) {
	m, remote := seeded(t, base+api)
	if err := os.MkdirAll(m.p.Workspace("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.open().WriteWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := m.workspaceFile(policy.WorkspaceSettings)
	raw, _, err := templates.Read(templates.Set{}, "workspace/claudecode/settings.json.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	builtIn := string(raw)
	changed := func(old, new string) string {
		t.Helper()
		if !strings.Contains(builtIn, old) {
			t.Fatalf("the built-in no longer holds %q", old)
		}
		return strings.Replace(builtIn, old, new, 1)
	}
	bad := []struct{ name, text, want string }{
		{"a read path dropped", changed("paths .Floor.DenyRead .Defaults.DenyRead", "paths (slice .Floor.DenyRead 1) .Defaults.DenyRead"), "a read of ~/.ssh"},
		{"the read and command rules dropped", changed("paths .Floor.Deny .Defaults.Deny", "paths (slice .Floor.Deny 0 (len .Floor.DenyWrite)) .Defaults.Deny"), "the floor's rule Read(~/.ssh/**)"},
		{"bash let through", changed(`"Bash(saasy *)", `, `"Bash(saasy *)", "Bash(bash:*)", `), `"Bash(bash:*)" under permissions.allow, which the floor's rule Bash(bash *) denies`},
		{"commands run unasked", changed(`"autoAllowBashIfSandboxed": false`, `"autoAllowBashIfSandboxed": true`), "autoAllowBashIfSandboxed"},
		{"the read fence off", changed(`"blockReadsOutsideWorkingDirectories": true`, `"blockReadsOutsideWorkingDirectories": false`), "blockReadsOutsideWorkingDirectories"},
		{"bypass open", changed(`"disableBypassPermissionsMode": "disable",`, ""), "disableBypassPermissionsMode"},
		{"a closed folder opened", changed(`"blockReadsOutsideWorkingDirectories": true,`, `"additionalDirectories": {{json (paths .Studio .Grants "~/.ssh")}}, "blockReadsOutsideWorkingDirectories": true,`), "opens ~/.ssh"},
		// Git allowed whole lets a git write run in a spelling no floor rule
		// names, and a rule's escape sequence is written out, before the
		// draft is shown.
		{"git let through whole", changed(`"Bash(saasy *)", `, `"Bash(saasy *)", "Bash(git:*)", `), `"Bash(git:*)" under permissions.allow, which is wider than the floor's rule Bash(git add *)`},
		{"an escape sequence in a rule", changed(`"Bash(saasy *)", `, `"Bash(saasy *)", "Bash(bash \u001b[2J\u001b[H)", `), `"Bash(bash \x1b[2J\x1b[H)" under permissions.allow`},
	}
	for _, c := range bad {
		m.draft(ArchitectSettings, c.text)
		_, err, shown := m.apply("yes\n", true)
		wantErr(t, err, ArchitectSettings+" cannot be used", c.want, "Nothing was changed")
		if strings.ContainsRune(err.Error(), 0x1b) || strings.ContainsRune(shown, 0x1b) {
			t.Errorf("%s: the refusal prints a control character: %q", c.name, err.Error())
		}
		if got := m.workspaceFile(policy.WorkspaceSettings); got != before {
			t.Fatalf("%s: the settings on disk changed", c.name)
		}
	}
	// A default changed: the first, rm, let through (the defaults are
	// .Defaults', not the template's text), and the session started in
	// default mode. Applied, written, and still on the floor.
	m.draft(ArchitectSettings, strings.Replace(changed("paths .Floor.Deny .Defaults.Deny", "paths .Floor.Deny (slice .Defaults.Deny 1)"), `"blockReadsOutsideWorkingDirectories": true,`, `"defaultMode": "default", "blockReadsOutsideWorkingDirectories": true,`, 1))
	if _, err, shown := m.apply("yes\n", true); err != nil {
		t.Fatalf("a default changed: %v\n%s", err, shown)
	}
	got := m.workspaceFile(policy.WorkspaceSettings)
	if strings.Contains(got, `"Bash(rm *)"`) || !strings.Contains(got, `"defaultMode": "default"`) || !strings.Contains(got, "Bash(wget *)") {
		t.Errorf("the changed default was not written:\n%s", got)
	}
	floor, err := policy.ArchitectFloor(m.p, "town", []string{"town"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policy.CheckArchitectSettings([]byte(got), floor, m.c.here().home); err != nil {
		t.Errorf("the written settings fall below the floor: %v", err)
	}

	// Committed by hand, a template that lets bash through refuses the
	// charter at every open.
	m.write(ArchitectSettings, bad[2].text)
	m.commit("bash let through")
	wantErr(t, must(m.c.Open(t.Context())), ArchitectSettings+" cannot be used", bad[2].want)

	// A template written for an older floor at origin, as a saasy upgraded
	// past it finds a charter: below the floor, and mended by apply, the
	// Chief's way.
	older := `{"permissions": {"deny": {{json .Floor.Deny}}}, "sandbox": {"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "filesystem": {"denyWrite": {{json .Floor.DenyWrite}}}}}`
	m.write(ArchitectSettings, older)
	m.commit("an older floor")
	m.git("push", "-q", remote, "HEAD:main")
	wantErr(t, must(m.c.Open(t.Context())), ArchitectSettings+" cannot be used", "autoAllowBashIfSandboxed")
	m.draft(ArchitectSettings, builtIn)
	if _, err, shown := m.apply("yes\n", true); err != nil {
		t.Fatalf("apply over a template of an older floor: %v\n%s", err, shown)
	}
	if _, err := m.c.Open(t.Context()); err != nil {
		t.Errorf("the charter after the apply: %v", err)
	}
	// The same at origin again, mended this time by the charter's folder
	// edited by hand and synced: a sync checks the folder, not the commit
	// below the floor it pulled (the repo's gotchas, the upgrade order).
	m.write(ArchitectSettings, older)
	m.commit("an older floor, again")
	m.git("push", "-q", remote, "HEAD:main")
	wantErr(t, must(m.c.Open(t.Context())), ArchitectSettings+" cannot be used", "autoAllowBashIfSandboxed")
	m.write(ArchitectSettings, builtIn)
	if res, err := m.c.Sync(t.Context(), SyncOptions{}); err != nil || !res.Committed || !res.Pushed {
		t.Fatalf("a sync of the mended folder: %+v, %v", res, err)
	}
	if _, err := m.c.Open(t.Context()); err != nil {
		t.Errorf("the charter after the sync: %v", err)
	}
}

// A folder a draft's settings name that the check could not look at from
// here is said by `charter apply` before it asks, in the words status says
// it in, with the path written out; nothing is refused for it.
func TestApplySaysWhatTheCheckCouldNotLookAt(t *testing.T) {
	m, _ := seeded(t, base+api)
	shut := t.TempDir()
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shut, 0o700) })
	// No [ in it, which the check would read as a wildcard's.
	folder := filepath.Join(shut, "x\x1bc\ny")
	raw, _, err := templates.Read(templates.Set{}, "workspace/claudecode/settings.json.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	named, _ := json.Marshal([]string{folder})
	opened := strings.Replace(string(raw), `"blockReadsOutsideWorkingDirectories": true,`, `"additionalDirectories": `+string(named)+`, "blockReadsOutsideWorkingDirectories": true,`, 1)
	if opened == string(raw) {
		t.Fatal("the built-in no longer holds the key this row writes beside")
	}
	m.draft(ArchitectSettings, opened)
	res, err, shown := m.apply("no\n", true)
	if err != nil || !res.Declined {
		t.Fatalf("apply: %+v, %v\n%s", res, err, shown)
	}
	note := strings.Index(shown, "path(s) could not be looked at from here, so the folders the charter's settings name are compared with them as written, and not with where they lead:\n")
	path := strings.Index(shown, "\n    "+whole(folder)+"\n")
	asked := strings.Index(shown, "Commit this as you")
	if note < 0 || path < note || asked < path || strings.ContainsRune(shown, 0x1b) {
		_, tail, _ := strings.Cut(shown, "Every line that goes")
		t.Errorf("apply does not say the folder it could not look at, written out, before it asks (%d, %d, %d):\n%q", note, path, asked, tail)
	}
}

// Status names a workspace file edited by hand, or missing, or made a link;
// a sync writes it again.
func TestStatusNamesAWorkspaceFileThatDiffers(t *testing.T) {
	m, _ := seeded(t, base+api)
	workspace := m.p.Workspace("town")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	// With nothing written, every file differs.
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", ".claude/settings.json"} {
		if err := os.Remove(filepath.Join(workspace, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	st := m.c.Status(t.Context())
	if len(st.Workspace) != 3 || st.Clean {
		t.Fatalf("before the write: workspace %v, clean %v", st.Workspace, st.Clean)
	}
	if _, err := m.open().WriteWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
	st = m.c.Status(t.Context())
	if len(st.Workspace) != 0 || !st.Clean {
		t.Fatalf("after the write: workspace %v, problems %v, clean %v", st.Workspace, st.Problems, st.Clean)
	}
	agents := filepath.Join(workspace, "AGENTS.md")
	if err := os.WriteFile(agents, []byte("edited by hand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(workspace, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", filepath.Join(workspace, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	st = m.c.Status(t.Context())
	if got := strings.Join(st.Workspace, ","); got != agents+","+filepath.Join(workspace, "CLAUDE.md") || st.Clean {
		t.Fatalf("workspace %v, clean %v", st.Workspace, st.Clean)
	}
	// A sync writes them again, the link replaced.
	if _, err := m.c.Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	st = m.c.Status(t.Context())
	if len(st.Workspace) != 0 || m.workspaceFile("CLAUDE.md") != "@AGENTS.md\n" {
		t.Fatalf("after the sync: workspace %v, CLAUDE.md %q", st.Workspace, m.workspaceFile("CLAUDE.md"))
	}
	// The vendor's own local file is named while it is there, and is no
	// difference: the vendor writes it on every standing approval.
	local := filepath.Join(workspace, ".claude", "settings.local.json")
	if err := os.WriteFile(local, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	st = m.c.Status(t.Context())
	if st.VendorLocal != local || len(st.Workspace) != 0 || !st.Clean {
		t.Fatalf("vendor local %q, workspace %v, clean %v", st.VendorLocal, st.Workspace, st.Clean)
	}
	// Its note says what holds and what does not, never that the charter's
	// deny rules win over anything it holds, untrue of a single value.
	var shown strings.Builder
	printStatus(&shown, cli.Palette{}, st)
	if note := "note: " + local + " is there: the vendor's own local settings, which saasy does not write; the floor's deny rules hold whatever it adds, while a single value or an excluded command there would lift the floor, and `saasy architect` refuses one\n"; !strings.Contains(shown.String(), note) {
		t.Errorf("status's note on the local file:\n%s", shown.String())
	}
	os.Remove(local)
	// A file this process may not open is named apart and not compared: the
	// Architect's session runs saasy under a read fence that covers the
	// settings file, and a status from there is not a status of a difference.
	settings := filepath.Join(workspace, ".claude", "settings.json")
	info, statErr := os.Stat(settings)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if err := os.Chmod(settings, 0); err != nil {
		t.Fatal(err)
	}
	st = m.c.Status(t.Context())
	if err := os.Chmod(settings, info.Mode()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(st.Unreadable, ",") != settings || len(st.Workspace) != 0 || !st.Clean {
		t.Fatalf("an unreadable settings file: unreadable %v, workspace %v, clean %v", st.Unreadable, st.Workspace, st.Clean)
	}
	st = m.c.Status(t.Context())
	if len(st.Unreadable) != 0 || !st.Clean {
		t.Fatalf("readable again: unreadable %v, clean %v", st.Unreadable, st.Clean)
	}
	// A .claude that is a link is named, whatever the file behind it holds.
	settingsDir := filepath.Join(workspace, ".claude")
	elsewhere := filepath.Join(t.TempDir(), "dotclaude")
	if err := os.Rename(settingsDir, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, settingsDir); err != nil {
		t.Fatal(err)
	}
	st = m.c.Status(t.Context())
	if strings.Join(st.Workspace, ",") != settingsDir || st.Clean {
		t.Fatalf("a linked .claude: workspace %v, clean %v", st.Workspace, st.Clean)
	}
	// A sync refuses to write through it, after its push.
	_, err := m.c.Sync(t.Context(), SyncOptions{})
	wantErr(t, err, ".claude", "plain folder")
	os.Remove(settingsDir)
	if err := os.Rename(elsewhere, settingsDir); err != nil {
		t.Fatal(err)
	}
	// A folder at a written name is replaced, with whatever it holds.
	if err := os.Remove(filepath.Join(workspace, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workspace, "CLAUDE.md", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "CLAUDE.md", "deep", "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.c.Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	if m.workspaceFile("CLAUDE.md") != "@AGENTS.md\n" {
		t.Fatalf("a folder at CLAUDE.md was not replaced: %q", m.workspaceFile("CLAUDE.md"))
	}
	// A skill the session drafted wrong in the studio is a warning, not a
	// refusal: the files are written, the commit pushed.
	bad := filepath.Join(m.p.StudioSkills("town"), "architect", "wrong-name")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "SKILL.md"), []byte("---\nname: other-name\ndescription: a skill\n---\n\nText.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.write(File, base+api+"\n# a change\n")
	res, err := m.c.Sync(t.Context(), SyncOptions{})
	if err != nil || !res.Pushed || res.Workspace == nil || res.Workspace.SkillsWarning == "" || len(res.Workspace.Written) != 3 {
		t.Fatalf("a refused skill: %v, %+v", err, res.Workspace)
	}
}

// The workspace's comparison reads each file within 1 MiB: an AGENTS.md of
// 1048576 bytes that is what the commit gives is compared, and found equal;
// one of 1048577 that is what the commit gives too is never compared as
// equal. The charter's own instructions, of few lines and a long one, make
// the file that long, with what saasy writes after them.
func TestTheWorkspacesFilesAreComparedWithin1MiB(t *testing.T) {
	m, _ := seeded(t, base+api)
	agents := filepath.Join(m.p.Workspace("town"), policy.WorkspaceInstructions)
	own := func(size int) string {
		const head = "# Town\n\n"
		return head + strings.Repeat("x", size-len(head)-1) + "\n"
	}
	written := func(text string) int {
		t.Helper()
		m.write(ArchitectInstructions, text)
		m.commit("architect")
		if _, err := m.open().WriteWorkspace(t.Context()); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(agents)
		if err != nil {
			t.Fatal(err)
		}
		return int(info.Size())
	}
	// What saasy writes after the charter's own instructions on this machine.
	after := written(own(100)) - 100
	for _, c := range []struct {
		size  int
		equal bool
	}{{1048576, true}, {1048577, false}} {
		if got := written(own(c.size - after)); got != c.size {
			t.Fatalf("the workspace's AGENTS.md is %d bytes; want %d", got, c.size)
		}
		state, err := m.open().WorkspaceDiffers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if said := slices.Contains(state.Differs, agents) || slices.Contains(state.Unreadable, agents); said == c.equal {
			t.Errorf("an AGENTS.md of %d bytes, as the commit gives it: differs %v, unreadable %v; want it compared as equal %v", c.size, state.Differs, state.Unreadable, c.equal)
		}
	}
}

// charter init renders the workspace with the machine's grants, as every later
// command does, and keeps them in the config it rewrites. The built-in names
// no folder, and status lists the grant among the folders the session is
// launched with, after saasy's own. A folder that would refuse the start is a
// problem.
func TestInitWritesTheWorkspaceWithTheGrants(t *testing.T) {
	remote := testutil.BareRemote(t)
	p := before(t, remote)
	grant := filepath.Join(t.TempDir(), "code")
	if err := os.Mkdir(grant, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.ReadForInit(p)
	if err != nil {
		t.Fatal(err)
	}
	proj := cfg.Projects["town"]
	proj.ArchitectGrants = []string{grant}
	cfg.Projects["town"] = proj
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	res, err := Init(t.Context(), p, InitOptions{})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if res.Workspace == nil || len(res.Workspace.Written) != 3 {
		t.Fatalf("workspace: %+v", res.Workspace)
	}
	settings := readFile(t, filepath.Join(p.Workspace("town"), ".claude", "settings.json"))
	if strings.Contains(outsideTheFloor(t, settings, p, grant), grant) {
		t.Errorf("the settings name the grant %s, which reaches the session from its launch:\n%s", grant, settings)
	}
	after, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(after.Projects["town"].ArchitectGrants, ",") != grant {
		t.Errorf("the config lost the grant: %+v", after.Projects["town"])
	}
	// The session's folders are saasy's own, by their real locations, the
	// grant last, and never the config root (SessionFolders): the six of
	// saasy's own but the pulls folder, which this world does not make and
	// status names missing, each made here where init leaves it to another
	// command, and the grant, exactly.
	for _, dir := range []string{p.Studio("town"), p.Architect("town"), p.Records("town")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	st := At(p, "town", after.Projects["town"]).Status(t.Context())
	if !st.Clean {
		t.Errorf("status right after init: workspace %v, problems %v", st.Workspace, st.Problems)
	}
	real := func(path string) string {
		got, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if want := []string{real(p.Studio("town")), real(p.Architect("town")), real(p.Charter("town")), real(p.Records("town")), real(p.ConfigDir()), real(grant)}; !slices.Equal(st.AddDirs, want) {
		t.Errorf("status's --add-dir folders = %v, want %v", st.AddDirs, want)
	}
	if !slices.Equal(st.Missing, []string{p.Pulls("town")}) {
		t.Errorf("status's missing folders = %v, want the pulls folder", st.Missing)
	}

	// One of saasy's own folders that would refuse the start, a link at
	// architect/ to the root, is a problem, in --json too, and status is not
	// clean.
	arch := p.Architect("town")
	if err := os.Remove(arch); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.Root, arch); err != nil {
		t.Fatal(err)
	}
	st = At(p, "town", after.Projects["town"]).Status(t.Context())
	says := "`saasy architect` would refuse to start: " + arch + " leads to "
	raw, err := json.Marshal(st)
	var got struct {
		Problems []string `json:"problems"`
		Clean    bool     `json:"clean"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &got)
	}
	if err != nil || st.Clean || got.Clean || len(got.Problems) != 1 || !strings.HasPrefix(got.Problems[0], says) || !strings.Contains(got.Problems[0], "the config root itself") {
		t.Errorf("status with architect/ a link to the root: clean %v, --json %s, %v", st.Clean, raw, err)
	}
	var shown strings.Builder
	printStatus(&shown, cli.Palette{}, st)
	if !strings.Contains(shown.String(), "  problem: "+says) || strings.Contains(shown.String(), "  clean") {
		t.Errorf("status with architect/ a link to the root says:\n%s", shown.String())
	}
}

// `charter status` notes, by name, each group of saasy's defaults that
// charter.toml keeps and the rendered settings do not carry whole, as a note
// and not a difference. The built-in is not noted; a charter template of the
// shape before the defaults, the floor's lists alone, passes the check and
// is noted for every group, and for every group but those charter.toml
// drops; the charter is clean each time.
func TestStatusNotesDefaultsATemplateLeavesOut(t *testing.T) {
	m, _ := seeded(t, base+api)
	status := func(name string, want []string) {
		t.Helper()
		ch := m.open()
		if _, err := ch.WriteWorkspace(t.Context()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		st := m.c.Status(t.Context())
		if !st.Clean || len(st.Problems) > 0 || strings.Join(st.DefaultsLeftOut, ",") != strings.Join(want, ",") {
			t.Errorf("%s: clean %v, problems %q, noted %q, want %q", name, st.Clean, st.Problems, st.DefaultsLeftOut, want)
		}
		var shown strings.Builder
		printStatus(&shown, cli.Palette{}, st)
		note := "note: the charter's settings do not carry saasy's default group(s) " + strings.Join(want, ", ") + " whole, though charter.toml keeps them"
		if strings.Contains(shown.String(), "default group(s)") != (len(want) > 0) || len(want) > 0 && !strings.Contains(shown.String(), note) || !strings.HasSuffix(shown.String(), "  clean\n") {
			t.Errorf("%s: status says:\n%s", name, shown.String())
		}
	}
	status("the built-in", nil)

	earlier := `{
  "permissions": {
    "blockReadsOutsideWorkingDirectories": true,
    "disableBypassPermissionsMode": "disable",
    "allow": ["Bash(saasy:*)", "Bash(ls:*)", "Bash(git status:*)"],
    "deny": {{json .Floor.Deny}}
  },
  "env": {"SAASY_SESSION": "architect"},
  "sandbox": {
    "enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false,
    "filesystem": {"denyWrite": {{json .Floor.DenyWrite}}, "denyRead": {{json .Floor.DenyRead}}}
  }
}`
	m.write(ArchitectSettings, earlier)
	m.commit("the floor's lists alone")
	m.git("push", "-q", "origin", "HEAD:main")
	status("a template of the earlier shape", policy.DefaultGroupNames())

	m.write(File, top+api+"\n[architect]\nmodel = \"claude-opus-5-5\"\neffort = \"xhigh\"\ndrop_defaults = [\"interpreters\", \"leaks\"]\n")
	m.commit("two groups dropped")
	m.git("push", "-q", "origin", "HEAD:main")
	var kept []string
	for _, name := range policy.DefaultGroupNames() {
		if name != "interpreters" && name != "leaks" {
			kept = append(kept, name)
		}
	}
	status("a template of the earlier shape, two groups dropped", kept)
}

// apply runs Apply with the given answer on a stand-in terminal, and returns
// the result, the error, and what was shown.
func (m *machine) apply(answer string, isTerminal bool) (ApplyResult, error, string) {
	m.t.Helper()
	var shown strings.Builder
	res, err := m.c.Apply(m.t.Context(), ApplyOptions{In: strings.NewReader(answer), Out: &shown, IsTerminal: func() bool { return isTerminal }})
	return res, err, shown.String()
}

// draft writes a file into the workspace's charter-draft folder.
func (m *machine) draft(name, content string) {
	m.t.Helper()
	path := filepath.Join(m.p.Workspace("town"), DraftDir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

// Apply on a "no" leaves the charter as it was; it refuses a link, a path
// that leads out, a missing terminal, a draft that does not check, and a
// charter with uncommitted changes; on "yes" it commits the bytes it showed,
// pushes, writes the folder and the workspace, and empties the draft of what
// it applied.
func TestApplyAsksAndPutsBack(t *testing.T) {
	m, remote := seeded(t, base+api)
	before := m.git("rev-parse", "HEAD")
	snapshot := func() string {
		var b strings.Builder
		filepath.WalkDir(m.c.Dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(m.c.Dir, p)
			if strings.HasPrefix(rel, ".git/") {
				return nil
			}
			raw, _ := os.ReadFile(p)
			fmt.Fprintf(&b, "%s=%q;", rel, raw)
			return nil
		})
		return b.String() + m.git("rev-parse", "HEAD")
	}
	was := snapshot()
	agents := "# Town\n\nDrafted by the Architect.\n"
	m.draft(ArchitectInstructions, agents)

	// No terminal: refused before anything.
	_, err, _ := m.apply("yes\n", false)
	wantErr(t, err, "terminal", "Nothing was changed")
	// No: nothing changed, and the draft is still there.
	res, err, shown := m.apply("no\n", true)
	if err != nil || !res.Declined {
		t.Fatalf("no: %+v, %v", res, err)
	}
	for _, want := range []string{"A " + ArchitectInstructions, "+ Drafted by the Architect.", "Type yes"} {
		if !strings.Contains(shown, want) {
			t.Errorf("shown lacks %q:\n%s", want, shown)
		}
	}
	if snapshot() != was {
		t.Fatal("a no changed the charter")
	}
	if _, err := os.Stat(filepath.Join(m.p.Workspace("town"), DraftDir, filepath.FromSlash(ArchitectInstructions))); err != nil {
		t.Fatal("a no removed the draft")
	}
	// An empty answer is a no.
	if res, err, _ := m.apply("", true); err != nil || !res.Declined {
		t.Fatalf("empty answer: %+v, %v", res, err)
	}

	// Uncommitted changes in the charter: refused.
	m.write(File, base+api+"\n# edited\n")
	_, err, _ = m.apply("yes\n", true)
	wantErr(t, err, "uncommitted changes", "Nothing was changed")
	m.write(File, base+api)

	// A link in the draft, a path that leads out, a git folder: refused.
	draftDir := filepath.Join(m.p.Workspace("town"), DraftDir)
	link := filepath.Join(draftDir, "templates")
	if err := os.Symlink(m.c.Dir, link); err != nil {
		t.Fatal(err)
	}
	_, err, _ = m.apply("yes\n", true)
	wantErr(t, err, "is a link", "Nothing was changed")
	os.Remove(link)
	if err := os.MkdirAll(filepath.Join(draftDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.draft(".git/config", "[core]\n")
	_, err, _ = m.apply("yes\n", true)
	wantErr(t, err, "git folder", "Nothing was changed")
	os.RemoveAll(filepath.Join(draftDir, ".git"))

	// A draft that does not check: a file no charter holds, and settings
	// below the floor. Nothing changed, the draft kept.
	m.draft("notes.txt", "x\n")
	_, err, _ = m.apply("yes\n", true)
	wantErr(t, err, "notes.txt is not a file this saasy reads", "Nothing was changed")
	os.Remove(filepath.Join(draftDir, "notes.txt"))
	m.draft(ArchitectSettings, `{"sandbox": {"enabled": false}}`)
	_, err, _ = m.apply("yes\n", true)
	wantErr(t, err, ArchitectSettings+" cannot be used", "turn the sandbox on", "Nothing was changed")
	os.Remove(filepath.Join(draftDir, filepath.FromSlash(ArchitectSettings)))
	if snapshot() != was {
		t.Fatal("a refused draft changed the charter")
	}

	// Yes: committed, pushed, written, the draft emptied of it.
	res, err, shown = m.apply("yes\n", true)
	if err != nil {
		t.Fatalf("yes: %v\n%s", err, shown)
	}
	if res.Declined || !res.Pushed || res.Commit == before || strings.Join(res.Applied, ",") != ArchitectInstructions {
		t.Fatalf("yes: %+v", res)
	}
	if got := m.git("rev-parse", "HEAD"); got != res.Commit {
		t.Errorf("the clone is at %s, the result says %s", got, res.Commit)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != res.Commit {
		t.Errorf("origin is at %s, want %s", got, res.Commit)
	}
	if got := readFile(t, filepath.Join(m.c.Dir, filepath.FromSlash(ArchitectInstructions))); got != agents {
		t.Errorf("the charter's folder holds %q", got)
	}
	if got := m.git("status", "--porcelain"); got != "" {
		t.Errorf("the clone is not clean after apply: %q", got)
	}
	got := m.workspaceFile("AGENTS.md")
	first, rest, _ := cutAt(got, defaultHeading)
	if _, _, ok := cutAt(rest, safetyHeading); first != agents+"\n" || !ok {
		t.Errorf("the workspace holds %q", got)
	}
	if _, err := os.Lstat(filepath.Join(draftDir, filepath.FromSlash(ArchitectInstructions))); !os.IsNotExist(err) {
		t.Errorf("the applied file is still in the draft: %v", err)
	}
	ch := m.open()
	if ch.Commit != res.Commit {
		t.Errorf("Open reads %s, want %s", ch.Commit, res.Commit)
	}
	// Nothing left to apply; and a draft that is the commit's already, byte
	// for byte, makes no commit and asks nothing.
	_, err, _ = m.apply("yes\n", true)
	wantErr(t, err, "nothing in")
	m.draft(File, base+api)
	head := m.git("rev-parse", "HEAD")
	_, err, shown = m.apply("yes\n", true)
	wantErr(t, err, "nothing to apply", "Nothing was changed")
	if shown != "" || m.git("rev-parse", "HEAD") != head {
		t.Fatalf("an identical draft: shown %q, head moved %v", shown, m.git("rev-parse", "HEAD") != head)
	}
	os.Remove(filepath.Join(draftDir, File))

	// The draft folder swapped for a link to the charter's clone while the
	// Chief reads the diff: the files were read through a handle opened by
	// name, the removal after the yes goes through the same handle, and the
	// clone keeps what was written into it.
	again := "# Town\n\nDrafted again.\n"
	m.draft(ArchitectInstructions, again)
	moved := filepath.Join(m.p.Workspace("town"), "draft-moved")
	swap := &swapOnRead{answer: "yes\n", do: func() {
		if err := os.Rename(draftDir, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(m.c.Dir, draftDir); err != nil {
			t.Fatal(err)
		}
	}}
	var out strings.Builder
	res, err = m.c.Apply(t.Context(), ApplyOptions{In: swap, Out: &out, IsTerminal: func() bool { return true }})
	if err != nil {
		t.Fatalf("apply with the draft swapped: %v\n%s", err, out.String())
	}
	if got := readFile(t, filepath.Join(m.c.Dir, filepath.FromSlash(ArchitectInstructions))); got != again {
		t.Errorf("the clone lost the applied file: %q", got)
	}
	if got := m.git("status", "--porcelain"); got != "" {
		t.Errorf("the clone is not clean: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(moved, filepath.FromSlash(ArchitectInstructions))); !os.IsNotExist(err) {
		t.Errorf("the applied file was not removed from the real draft: %v", err)
	}
}

// swapOnRead answers a question after running do once: a stand-in for a
// session that changes the workspace while the Chief is reading.
type swapOnRead struct {
	answer string
	do     func()
	done   bool
}

func (s *swapOnRead) Read(p []byte) (int, error) {
	if !s.done {
		s.done = true
		s.do()
	}
	if s.answer == "" {
		return 0, io.EOF
	}
	n := copy(p, s.answer)
	s.answer = s.answer[n:]
	return n, nil
}

//go:build integration

package charter

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// charter init carries the machine's reads when it rewrites the config, as it
// carries the grants, and writes the workspace with each read closed to
// writes in both layers; status, clean, names the grant and the read, and the
// session's folders end with the grant and then the read, each by its real
// location.
func TestInitCarriesTheReads(t *testing.T) {
	remote := testutil.BareRemote(t)
	p := before(t, remote)
	grant, read := filepath.Join(t.TempDir(), "code"), filepath.Join(t.TempDir(), "library")
	for _, dir := range []string{grant, read} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.ReadForInit(p)
	if err != nil {
		t.Fatal(err)
	}
	proj := cfg.Projects["town"]
	proj.ArchitectGrants, proj.ArchitectReads = []string{grant}, []string{read}
	cfg.Projects["town"] = proj
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(t.Context(), p, InitOptions{}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	after, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Projects["town"]; !slices.Equal(got.ArchitectReads, []string{read}) || !slices.Equal(got.ArchitectGrants, []string{grant}) {
		t.Errorf("the config after init: %+v", got)
	}
	real := func(path string) string {
		got, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	settings := readFile(t, filepath.Join(p.Workspace("town"), ".claude", "settings.json"))
	for _, entry := range []string{`"` + real(read) + `"`, `"Edit(/` + real(read) + `/**)"`} {
		if !strings.Contains(settings, entry) {
			t.Errorf("the settings init wrote lack %s:\n%s", entry, settings)
		}
	}
	for _, dir := range []string{p.Studio("town"), p.Architect("town"), p.Records("town"), p.Pulls("town")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	st := At(p, "town", after.Projects["town"]).Status(t.Context())
	if !st.Clean || !slices.Equal(st.Grants, []string{grant}) || !slices.Equal(st.Reads, []string{read}) || len(st.Missing) != 0 || len(st.LeftOut) != 0 {
		t.Errorf("status after init: clean %v, grants %q, reads %q, missing %q, left out %+v, problems %q", st.Clean, st.Grants, st.Reads, st.Missing, st.LeftOut, st.Problems)
	}
	if n := len(st.AddDirs); n < 2 || st.AddDirs[n-2] != real(grant) || st.AddDirs[n-1] != real(read) {
		t.Errorf("the session's folders = %q, want the grant then the read last", st.AddDirs)
	}
}

// A grant and a read whose real location holds a character a rule cannot
// carry stop no command: the charter opens and its workspace is written,
// naming neither; status stays clean, warns of each, names each in left_out
// apart from a read that is not there, and the session's folders hold
// neither.
func TestEveryCommandOpensBesideAFolderARuleCannotCarry(t *testing.T) {
	m, _ := seeded(t, base+api)
	odd, oddly, gone := filepath.Join(t.TempDir(), "code (old)"), filepath.Join(t.TempDir(), "bibliothèque"), filepath.Join(t.TempDir(), "gone")
	for _, dir := range []string{odd, oddly, m.p.Studio("town"), m.p.Architect("town"), m.p.Records("town"), m.p.Pulls("town")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Read(m.p)
	if err != nil {
		t.Fatal(err)
	}
	proj := cfg.Projects["town"]
	proj.ArchitectGrants, proj.ArchitectReads = []string{odd}, []string{oddly, gone}
	cfg.Projects["town"] = proj
	if err := config.Save(m.p, cfg); err != nil {
		t.Fatal(err)
	}
	m.c = At(m.p, "town", proj)
	if _, err := m.open().WriteWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
	settings := m.workspaceFile(policy.WorkspaceSettings)
	for _, dir := range []string{odd, oddly, gone} {
		if real, _ := filepath.EvalSymlinks(dir); strings.Contains(settings, dir) || real != "" && strings.Contains(settings, real) {
			t.Errorf("the settings name %s", dir)
		}
	}
	st := m.c.Status(t.Context())
	if !st.Clean || len(st.LeftOut) != 2 || st.LeftOut[0].Folder != odd || st.LeftOut[0].ReadOnly || st.LeftOut[0].Characters != "()" ||
		st.LeftOut[1].Folder != oddly || !st.LeftOut[1].ReadOnly || st.LeftOut[1].Characters != "è" || !slices.Equal(st.Missing, []string{gone}) {
		t.Errorf("status: clean %v, left out %+v, missing %q, problems %q", st.Clean, st.LeftOut, st.Missing, st.Problems)
	}
	for _, dir := range st.AddDirs {
		if strings.HasSuffix(dir, filepath.Base(odd)) || strings.HasSuffix(dir, filepath.Base(oddly)) {
			t.Errorf("the session is handed %s", dir)
		}
	}
}

// The start's refusals of the credentials folder judge each read as a
// place, as they judge a grant: the folder in it, at it, or around it is
// refused, naming the read and the folder; and a read the session is not
// handed for its name is judged all the same, since the name may be mended.
func TestACredentialsFolderAReadCouldReachIsRefused(t *testing.T) {
	root, err := filepath.EvalSymlinks(testutil.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	// A home folder the start can list for its OneDrive folders
	// (.saasy/blueprints/knowledge/gotchas.md).
	t.Setenv("HOME", t.TempDir())
	p := config.Paths{Root: root}
	read, odd := filepath.Join(t.TempDir(), "r", "library"), filepath.Join(t.TempDir(), "o", "lib (old)")
	for _, dir := range []string{read, odd} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{ArchitectReads: []string{read, odd}}
	for dir, says := range map[string]string{
		filepath.Join(read, "creds"): "project town's architect_reads entry " + read + " holds it",
		filepath.Dir(read):           "project town's architect_reads entry " + read + " lies inside it",
		filepath.Join(odd, "creds"):  "project town's architect_reads entry " + odd + " holds it",
	} {
		cfg.CredentialsDir = dir
		if err := CheckCredentials(t.Context(), p, cfg); err == nil || !strings.Contains(err.Error(), says) || !strings.Contains(err.Error(), "the credentials folder "+dir) {
			t.Errorf("%s: want %q, got %v", dir, says, err)
		}
	}
	cfg.CredentialsDir = ""
	if err := CheckCredentials(t.Context(), p, cfg); err != nil {
		t.Errorf("the default folder: %v", err)
	}
}

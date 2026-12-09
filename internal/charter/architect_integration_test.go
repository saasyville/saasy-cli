//go:build integration

package charter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The commands that write the workspace make the session's records clone when
// it is missing and the machine's records are a repository; one that is there
// is left alone, whatever it holds; and a machine whose records are no
// repository gets none and no warning.
func TestTheWorkspaceWriteMakesTheArchitectsRecords(t *testing.T) {
	m, _ := seeded(t, base+api)
	// No records repository yet: nothing made, nothing said.
	res, err := m.open().WriteWorkspace(t.Context())
	if err != nil || res.Records != "" || res.RecordsWarning != "" {
		t.Fatalf("with no records: %+v, %v", res, err)
	}
	if _, err := os.Lstat(m.p.Architect("town")); err == nil {
		t.Error("an architect folder was made with no records to clone")
	}
	// The records, as project add and a first ticket leave them.
	records := m.p.Records("town")
	testutil.Git(t, m.p.Project("town"), "init", "-q", "-b", "main", records)
	if err := os.MkdirAll(filepath.Join(records, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(records, "tickets", ".keep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "records")
	res, err = m.open().WriteWorkspace(t.Context())
	if err != nil || res.Records != m.p.ArchitectRecords("town") || res.RecordsWarning != "" {
		t.Fatalf("with records: %+v, %v", res, err)
	}
	clone := m.p.ArchitectRecords("town")
	if got := testutil.GitOut(t, clone, "config", "--get", "remote.origin.url"); got != records {
		t.Errorf("the clone's origin is %q, want %s", got, records)
	}
	if got := testutil.GitOut(t, clone, "rev-parse", "HEAD"); got != testutil.GitOut(t, records, "rev-parse", "HEAD") {
		t.Errorf("the clone is at %s, not at the records' commit", got)
	}
	// A clone that is there is left as it is: a commit in it survives the
	// next write.
	if err := os.WriteFile(filepath.Join(clone, "tickets", "x.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, clone, "add", "-A")
	testutil.Git(t, clone, "commit", "-q", "-m", "the session's")
	mine := testutil.GitOut(t, clone, "rev-parse", "HEAD")
	res, err = m.open().WriteWorkspace(t.Context())
	if err != nil || res.Records != "" || res.RecordsWarning != "" {
		t.Fatalf("the second write: %+v, %v", res, err)
	}
	if got := testutil.GitOut(t, clone, "rev-parse", "HEAD"); got != mine {
		t.Errorf("the clone was remade: at %s, was at %s", got, mine)
	}
	// Something that is not a repository at the clone's place is a warning,
	// and the files are written all the same.
	if err := os.RemoveAll(clone); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clone, []byte("in the way\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = m.open().WriteWorkspace(t.Context())
	if err != nil || res.RecordsWarning == "" || len(res.Written) != 3 {
		t.Fatalf("with a file in the clone's place: %+v, %v", res, err)
	}
	// A link at the architect folder's name, which the session can write,
	// is refused: the clone is made through the project's folder opened as
	// a root, and no link decides where it goes.
	if err := os.Remove(clone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(m.p.Architect("town")); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Mkdir(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, m.p.Architect("town")); err != nil {
		t.Fatal(err)
	}
	res, err = m.open().WriteWorkspace(t.Context())
	if err != nil || res.Records != "" || !strings.Contains(res.RecordsWarning, "link is refused") {
		t.Fatalf("with a link at the architect folder: %+v, %v", res, err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("the clone was made through the link: %v", entries)
	}
	if err := os.Remove(m.p.Architect("town")); err != nil {
		t.Fatal(err)
	}
	// The settings close the records folder and the two locks (the floor),
	// and name no folder to write: the clone reaches the session from its
	// launch, the config root that holds it.
	_, denyWrite, _ := m.settingsOf()
	realProject, err := filepath.EvalSymlinks(m.p.Project("town"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{filepath.Join(realProject, "records"), filepath.Join(realProject, "serve.lock"), filepath.Join(realProject, "charter.lock")} {
		if !contains(denyWrite, want) {
			t.Errorf("denyWrite lacks %s: %v", want, denyWrite)
		}
	}
	var got struct {
		Env     map[string]string `json:"env"`
		Sandbox struct {
			Filesystem struct {
				AllowWrite []string `json:"allowWrite"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal([]byte(m.workspaceFile(policy.WorkspaceSettings)), &got); err != nil {
		t.Fatalf("the written settings are not JSON: %v", err)
	}
	if len(got.Sandbox.Filesystem.AllowWrite) != 0 {
		t.Errorf("allowWrite = %v, want no folder named", got.Sandbox.Filesystem.AllowWrite)
	}
	if got.Env["SAASY_SESSION"] != "architect" {
		t.Errorf("env = %v, want SAASY_SESSION=architect", got.Env)
	}
}

// A clone made while the records folder's branch is ahead of what its
// origin holds (a claim whose push is not settled) starts at the commit the
// folder knows origin to hold, so the unsettled claim is never in the
// session's history; and it is staged under the runs' folder, which the
// floor closes to the session.
func TestANewCloneStartsAtWhatOriginIsKnownToHold(t *testing.T) {
	m, _ := seeded(t, base+api)
	remote := testutil.BareRemote(t)
	cfg, err := config.Read(m.p)
	if err != nil {
		t.Fatal(err)
	}
	proj := cfg.Projects["town"]
	proj.RecordsRemote = remote
	cfg.Projects["town"] = proj
	// A second project on the machine: closed whole to town's session.
	cfg.Projects["village"] = config.Project{}
	if err := config.Save(m.p, cfg); err != nil {
		t.Fatal(err)
	}
	records := m.p.Records("town")
	if err := vcs.Clone(t.Context(), remote, records); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(records, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(records, "tickets", ".keep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "records")
	testutil.Git(t, records, "push", "-q", "origin", "main")
	pushed := testutil.GitOut(t, records, "rev-parse", "HEAD")
	// The folder's branch moves on with a claim whose push has not landed.
	if err := os.WriteFile(filepath.Join(records, "tickets", "ex-1111111.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, records, "add", "-A")
	testutil.Git(t, records, "commit", "-q", "-m", "a claim under way")
	res, err := m.open().WriteWorkspace(t.Context())
	if err != nil || res.Records == "" || res.RecordsWarning != "" {
		t.Fatalf("WriteWorkspace: %+v, %v", res, err)
	}
	clone := m.p.ArchitectRecords("town")
	if got := testutil.GitOut(t, clone, "rev-parse", "HEAD"); got != pushed {
		t.Errorf("the clone starts at %s; want origin's %s, not the folder's unsettled branch", got, pushed)
	}
	if _, err := os.Lstat(filepath.Join(clone, "tickets", "ex-1111111.json")); err == nil {
		t.Error("the unsettled claim is in the clone's tree")
	}
	if entries, _ := os.ReadDir(m.p.Runs()); len(entries) != 0 {
		t.Errorf("the staging folder was left under runs/: %v", entries)
	}
	// The written settings close the other project's folder whole, by its
	// real location.
	deny, denyWrite, _ := m.settingsOf()
	realProjects, err := filepath.EvalSymlinks(m.p.Projects())
	if err != nil {
		t.Fatal(err)
	}
	village := filepath.Join(realProjects, "village")
	if !contains(denyWrite, village) || !contains(deny, "Edit(/"+village+"/**)") {
		t.Errorf("the other project is not on the floor: denyWrite %v, deny %v", denyWrite, deny)
	}
}

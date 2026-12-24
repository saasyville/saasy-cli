package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// gitRecorder stands in for the vcs package: it records calls and creates
// a .git directory so the result looks like a repository.
type gitRecorder struct {
	clones  []string // "remote -> dir"
	inits   []string
	failOn  string // substring of a dir that makes the call fail
	failErr error
}

func (g *gitRecorder) Clone(_ context.Context, remote, dir string) error {
	g.clones = append(g.clones, remote+" -> "+dir)
	return g.materialise(dir)
}

func (g *gitRecorder) Init(_ context.Context, dir string) error {
	g.inits = append(g.inits, dir)
	return g.materialise(dir)
}

func (g *gitRecorder) materialise(dir string) error {
	if g.failOn != "" && strings.Contains(dir, g.failOn) {
		return g.failErr
	}
	return os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
}

func initialisedRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "saasy")
	if _, err := Init(root); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAddProjectRequiresInit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saasy")
	_, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{})
	if err == nil || !strings.Contains(err.Error(), "saasy init") {
		t.Fatalf("want an error pointing at init, got %v", err)
	}
}

func TestAddProjectInitialisesLocalReposByDefault(t *testing.T) {
	root := initialisedRoot(t)
	git := &gitRecorder{}

	res, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, git)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	p := Paths{Root: root}
	if len(git.clones) != 0 {
		t.Errorf("no remotes given, but cloned: %v", git.clones)
	}
	if want := []string{p.Records("town"), p.Studio("town"), p.Charter("town")}; strings.Join(git.inits, ",") != strings.Join(want, ",") {
		t.Errorf("inits = %v, want %v", git.inits, want)
	}
	if res.RecordsCloned || res.StudioCloned || res.CharterCloned {
		t.Errorf("result claims a clone: %+v", res)
	}
	if res.TicketPrefix != DefaultTicketPrefix || res.Charter != p.Charter("town") {
		t.Errorf("result = %+v, want the default prefix and the charter's place", res)
	}
	for _, dir := range []string{p.Builders("town"), p.Checkouts("town")} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("project dir %s missing", dir)
		}
	}
	cfg, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	// The config holds where the project's repos come from, and nothing of
	// the project's own.
	if got := cfg.Projects["town"]; got.RecordsRemote != "" || got.StudioRemote != "" || got.CharterRemote != "" || got.Legacy() {
		t.Errorf("projects.town = %+v, want three empty remotes and nothing else", got)
	}
}

func TestAddProjectClonesGivenRemotes(t *testing.T) {
	root := initialisedRoot(t)
	git := &gitRecorder{}
	opts := AddProjectOptions{
		Name:          "town",
		TicketPrefix:  "tw",
		RecordsRemote: "git@example.invalid:org/town-records.git",
		StudioRemote:  "git@example.invalid:org/town-docs.git",
		CharterRemote: "git@example.invalid:org/town-charter.git",
	}
	res, err := AddProject(context.Background(), root, opts, git)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	p := Paths{Root: root}
	want := []string{
		opts.RecordsRemote + " -> " + p.Records("town"),
		opts.StudioRemote + " -> " + p.Studio("town"),
		opts.CharterRemote + " -> " + p.Charter("town"),
	}
	if strings.Join(git.clones, ",") != strings.Join(want, ",") {
		t.Errorf("clones = %v, want %v", git.clones, want)
	}
	if len(git.inits) != 0 {
		t.Errorf("remotes given, but initialised: %v", git.inits)
	}
	if !res.RecordsCloned || !res.StudioCloned || !res.CharterCloned || res.TicketPrefix != "tw" {
		t.Errorf("result should report the three clones and the prefix asked for: %+v", res)
	}
	cfg, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Projects["town"]; got.RecordsRemote != opts.RecordsRemote || got.StudioRemote != opts.StudioRemote || got.CharterRemote != opts.CharterRemote || got.Legacy() {
		t.Errorf("projects.town = %+v", got)
	}
}

// The charter's first commit is made by the charter package, which registers
// itself; the prefix the charter holds is the project's, and a charter that
// cannot be set up undoes the registration.
func TestAddProjectHandsTheCharterItsFirstCommit(t *testing.T) {
	root := initialisedRoot(t)
	p := Paths{Root: root}
	var got []string
	SetCharterSetup(func(_ context.Context, r, project, remote, prefix string) (string, error) {
		got = []string{r, project, remote, prefix}
		if !exists(filepath.Join(p.Charter(project), ".git")) {
			t.Error("the charter must be cloned or initialised before its first commit is asked for")
		}
		return "held", nil
	})
	t.Cleanup(func() { SetCharterSetup(nil) })
	var rendered []string
	SetWorkspaceRenderer(func(_ context.Context, r, project string, proj Project) ([]string, string, error) {
		rendered = []string{r, project, proj.CharterRemote, proj.StudioRemote}
		if _, err := os.Lstat(p.WorkspaceStudioLink(project)); err != nil {
			t.Error("the workspace is rendered after its link to the studio is made")
		}
		return []string{"a rule is left out"}, "a skill was refused", nil
	})
	t.Cleanup(func() { SetWorkspaceRenderer(nil) })

	res, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town", CharterRemote: "/srv/git/c.git", StudioRemote: "/srv/git/s.git"}, &gitRecorder{})
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	if want := []string{root, "town", "/srv/git/c.git", ""}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the setup was called with %v, want %v", got, want)
	}
	if res.TicketPrefix != "held" {
		t.Errorf("the prefix is the charter's: result %q", res.TicketPrefix)
	}
	if want := []string{root, "town", "/srv/git/c.git", "/srv/git/s.git"}; strings.Join(rendered, "|") != strings.Join(want, "|") {
		t.Errorf("the workspace renderer was called with %v, want %v", rendered, want)
	}
	if res.Warning != "a skill was refused" {
		t.Errorf("the renderer's warning is not carried: %q", res.Warning)
	}
	if !slices.Equal(res.Notes, []string{"a rule is left out"}) {
		t.Errorf("the renderer's notes are not carried: %q", res.Notes)
	}

	SetCharterSetup(func(context.Context, string, string, string, string) (string, error) {
		return "", errors.New("the prefixes differ")
	})
	_, err = AddProject(context.Background(), root, AddProjectOptions{Name: "shop", TicketPrefix: "sh"}, &gitRecorder{})
	if err == nil || !strings.Contains(err.Error(), "charter: the prefixes differ") {
		t.Fatalf("want the charter's refusal, got %v", err)
	}
	if exists(p.Project("shop")) {
		t.Error("project directory must be removed after a failed add")
	}
	if cfg, _ := Read(p); cfg == nil || len(cfg.Projects) != 1 {
		t.Errorf("config must not gain the project after a failed add: %+v", cfg)
	}
}

func TestAddProjectRejectsBadNames(t *testing.T) {
	root := initialisedRoot(t)
	for _, name := range []string{"", "Town", "-town", "town_hall", "a-name-that-is-far-too-long-for-a-directory"} {
		_, err := AddProject(context.Background(), root, AddProjectOptions{Name: name}, &gitRecorder{})
		if err == nil || !strings.Contains(err.Error(), "project name") {
			t.Errorf("name %q: want the name error, got %v", name, err)
		}
	}
}

func TestAddProjectRejectsBadPrefix(t *testing.T) {
	root := initialisedRoot(t)
	_, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town", TicketPrefix: "T"}, &gitRecorder{})
	if err == nil || !strings.Contains(err.Error(), "ticket prefix") {
		t.Fatalf("want the prefix error, got %v", err)
	}
	if exists(Paths{Root: root}.Project("town")) {
		t.Error("nothing should be created when validation fails")
	}
}

func TestAddProjectRefusesDuplicate(t *testing.T) {
	root := initialisedRoot(t)
	git := &gitRecorder{}
	if _, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, git); err != nil {
		t.Fatal(err)
	}
	_, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, git)
	if err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("want the duplicate error, got %v", err)
	}
	if exists(filepath.Join(Paths{Root: root}.Records("town"), ".git")) == false {
		t.Error("the existing project must be left intact")
	}
}

func TestAddProjectRefusesStrayDirectory(t *testing.T) {
	root := initialisedRoot(t)
	p := Paths{Root: root}
	if err := os.MkdirAll(p.Project("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{})
	if err == nil || !strings.Contains(err.Error(), "not in the config") {
		t.Fatalf("want the stray directory error, got %v", err)
	}
	if !exists(p.Project("town")) {
		t.Error("a directory that was not ours must never be removed")
	}
}

func TestAddProjectCleansUpOnFailure(t *testing.T) {
	root := initialisedRoot(t)
	p := Paths{Root: root}
	git := &gitRecorder{failOn: "studio", failErr: errors.New("boom")}

	_, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town", RecordsRemote: "/srv/git/r.git"}, git)
	if err == nil || !strings.Contains(err.Error(), "studio: boom") {
		t.Fatalf("want the studio failure, got %v", err)
	}
	if exists(p.Project("town")) {
		t.Error("project directory must be removed after a failed add")
	}
	cfg, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, present := cfg.Projects["town"]; present {
		t.Error("config must not gain the project after a failed add")
	}
}

// A subfolder that cannot be made, once the project's folder is, takes the
// folder back, so that a retry is not refused as a folder not in the config.
func TestAddProjectTakesItsFolderBackWhenASubfolderFails(t *testing.T) {
	root := initialisedRoot(t)
	p := Paths{Root: root}
	before, err := os.ReadFile(p.Config())
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("no space left on device")
	prev := mkdirAll
	mkdirAll = func(dir string, perm os.FileMode) error {
		if dir == p.Workspace("town") {
			return boom
		}
		return prev(dir, perm)
	}
	t.Cleanup(func() { mkdirAll = prev })

	_, err = AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{})
	if !errors.Is(err, boom) {
		t.Fatalf("want the subfolder's failure, got %v", err)
	}
	if exists(p.Project("town")) {
		t.Error("project directory must be removed after a subfolder fails")
	}
	after, err := os.ReadFile(p.Config())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, before) {
		t.Errorf("a failed add changed the config:\n%s", after)
	}

	mkdirAll = prev
	if _, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{}); err != nil {
		t.Errorf("a retry once the subfolder can be made: %v", err)
	}
}

func TestListProjectsSorted(t *testing.T) {
	root := initialisedRoot(t)
	git := &gitRecorder{}
	for _, name := range []string{"zeta", "alpha"} {
		if _, err := AddProject(context.Background(), root, AddProjectOptions{Name: name}, git); err != nil {
			t.Fatal(err)
		}
	}
	list, err := ListProjects(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "zeta" {
		t.Errorf("list = %+v", list)
	}
	if want := (Paths{Root: root}).Project("alpha"); list[0].Dir != want {
		t.Errorf("dir = %q", list[0].Dir)
	}
}

func TestAddProjectCreatesWorkspaceWithStudioLink(t *testing.T) {
	root := initialisedRoot(t)
	p := Paths{Root: root}
	if _, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{p.Workspace("town"), filepath.Join(p.Workspace("town"), ".claude")} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("workspace dir %s missing", dir)
		}
	}
	target, err := os.Readlink(p.WorkspaceStudioLink("town"))
	if err != nil {
		t.Fatalf("studio link missing: %v", err)
	}
	if target != WorkspaceStudioTarget {
		t.Errorf("studio link -> %q, want %q (relative, so the project directory can move)", target, WorkspaceStudioTarget)
	}
	if _, err := os.Stat(filepath.Join(p.WorkspaceStudioLink("town"), ".git")); err != nil {
		t.Errorf("studio link does not resolve to the studio repo: %v", err)
	}
}

// A project's folder that is a link, and not in the config, is refused and
// left as it is, its target untouched; a ticket prefix that starts with a
// digit is refused, and nothing is made for it.
func TestProjectAddRefusesALinkAtItsFolderAndAPrefixStartingWithADigit(t *testing.T) {
	root := initialisedRoot(t)
	p := Paths{Root: root}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "notes"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.Project("town")); err != nil {
		t.Fatal(err)
	}
	_, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{})
	if err == nil || !strings.Contains(err.Error(), p.Project("town")+" exists but project \"town\" is not in the config") {
		t.Fatalf("a link at the project's folder: %v", err)
	}
	if got, err := os.Readlink(p.Project("town")); err != nil || got != target {
		t.Errorf("the link was not left as it was: %q, %v", got, err)
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 1 || entries[0].Name() != "notes" {
		t.Errorf("the link's target was touched: %v, %v", entries, err)
	}
	if body, err := os.ReadFile(filepath.Join(target, "notes")); err != nil || string(body) != "mine" {
		t.Errorf("the target's file was changed: %q, %v", body, err)
	}
	if cfg, err := Read(p); err != nil || len(cfg.Projects) != 0 {
		t.Errorf("the config gained a project: %+v, %v", cfg, err)
	}

	_, err = AddProject(context.Background(), root, AddProjectOptions{Name: "shop", TicketPrefix: "1a"}, &gitRecorder{})
	if err == nil || !strings.Contains(err.Error(), `ticket prefix "1a" must be 2 to 8 lowercase letters or digits, starting with a letter`) {
		t.Errorf("a prefix starting with a digit: %v", err)
	}
	if exists(p.Project("shop")) {
		t.Error("a refused prefix made the project's folder")
	}
}

// With no project registered, the pick names `saasy project add`; a name not
// registered is refused, listing those that are; the one registered is
// picked with no name, and a name registered by its name.
func TestPickingAProjectNamesProjectAddOrTheRegisteredNames(t *testing.T) {
	cfg := Default()
	if _, _, err := ProjectFor(cfg, ""); err == nil || !strings.Contains(err.Error(), "saasy project add") {
		t.Errorf("with no project registered: %v", err)
	}
	cfg.Projects["town"] = Project{}
	if name, _, err := ProjectFor(cfg, ""); err != nil || name != "town" {
		t.Errorf("with one project and no name: %q, %v", name, err)
	}
	cfg.Projects["shop"] = Project{}
	if _, _, err := ProjectFor(cfg, "ghost"); err == nil || !strings.Contains(err.Error(), `project "ghost" is not registered; registered: shop, town`) {
		t.Errorf("a name not registered: %v", err)
	}
	if name, _, err := ProjectFor(cfg, "shop"); err != nil || name != "shop" {
		t.Errorf("a name registered: %q, %v", name, err)
	}
}

// runCommand runs one of this package's commands with the root at root, its
// output going where the command's Output says.
func runCommand(t *testing.T, root string, cmd *cobra.Command, args ...string) error {
	t.Helper()
	t.Setenv(EnvHome, root)
	cmd.SetArgs(append([]string{}, args...))
	cmd.SetContext(t.Context())
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	return cmd.Execute()
}

// newOut is an Output that captures, with --json as given.
func newOut(stdout *bytes.Buffer, asJSON bool) *cli.Output {
	return &cli.Output{Stdout: stdout, Stderr: &bytes.Buffer{}, JSON: asJSON}
}

// project list prints each project with its three remotes, "(local only)"
// for an empty one; --json gives each project's name, folder, and three
// remotes; with no project, it names `saasy project add`.
func TestProjectListPrintsEachProjectsThreeRemotes(t *testing.T) {
	root := initialisedRoot(t)
	p := Paths{Root: root}
	list := func(asJSON bool) string {
		t.Helper()
		var stdout bytes.Buffer
		if err := runCommand(t, root, newProjectListCmd(newOut(&stdout, asJSON))); err != nil {
			t.Fatal(err)
		}
		return stdout.String()
	}
	if got := list(false); !strings.Contains(got, "run: saasy project add <name>") {
		t.Errorf("with no project: %q", got)
	}

	cfg, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects["town"] = Project{RecordsRemote: "git@example.invalid:org/town-records.git", CharterRemote: "/srv/git/town-charter.git"}
	cfg.Projects["alpha"] = Project{StudioRemote: "https://example.invalid/org/alpha-studio.git"}
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(list(false)), "\n")
	want := []string{
		"NAME RECORDS REMOTE STUDIO REMOTE CHARTER REMOTE",
		"alpha (local only) https://example.invalid/org/alpha-studio.git (local only)",
		"town git@example.invalid:org/town-records.git (local only) /srv/git/town-charter.git",
	}
	if len(rows) != len(want) {
		t.Fatalf("project list printed %q, want %d lines", rows, len(want))
	}
	for i, row := range rows {
		if got := strings.Join(strings.Fields(row), " "); got != want[i] {
			t.Errorf("line %d: %q, want %q", i, got, want[i])
		}
	}

	var got []map[string]string
	if err := json.Unmarshal([]byte(list(true)), &got); err != nil {
		t.Fatal(err)
	}
	wantJSON := []map[string]string{
		{"name": "alpha", "dir": p.Project("alpha"), "records_remote": "", "studio_remote": "https://example.invalid/org/alpha-studio.git", "charter_remote": ""},
		{"name": "town", "dir": p.Project("town"), "records_remote": "git@example.invalid:org/town-records.git", "studio_remote": "", "charter_remote": "/srv/git/town-charter.git"},
	}
	if !reflect.DeepEqual(got, wantJSON) {
		t.Errorf("project list --json: %v, want %v", got, wantJSON)
	}
}

// project add prints the project's folder, each repository cloned or made
// locally, the charter with its prefix, the workspace, and the next step;
// --json gives each of those.
func TestProjectAddPrintsWhatItMadeAndTheNextStep(t *testing.T) {
	root := initialisedRoot(t)
	p := Paths{Root: root}
	var stdout bytes.Buffer
	if err := runCommand(t, root, newProjectAddCmd(newOut(&stdout, false), &gitRecorder{}), "town", "--records-remote", "/srv/git/town-records.git"); err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	want := []string{
		"registered project town at " + p.Project("town"),
		"records " + p.Records("town") + " (cloned)",
		"studio " + p.Studio("town") + " (local only)",
		"charter " + p.Charter("town") + " (local only, ticket prefix sv)",
		"workspace " + p.Workspace("town"),
		"next: add builders as [builders.<builder>] in " + p.Charter("town") + "/charter.toml, then run `saasy charter sync`",
	}
	if len(got) != len(want) {
		t.Fatalf("project add printed %q, want %d lines", got, len(want))
	}
	for i, line := range got {
		if line := strings.Join(strings.Fields(line), " "); line != want[i] {
			t.Errorf("line %d: %q, want %q", i, line, want[i])
		}
	}

	stdout.Reset()
	if err := runCommand(t, root, newProjectAddCmd(newOut(&stdout, true), &gitRecorder{}), "shop", "--studio-remote", "/srv/git/shop-studio.git", "--ticket-prefix", "sh"); err != nil {
		t.Fatal(err)
	}
	var res map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("project add --json: %v\n%s", err, stdout.String())
	}
	wantJSON := map[string]any{
		"name": "shop", "dir": p.Project("shop"),
		"records": p.Records("shop"), "records_cloned": false,
		"studio": p.Studio("shop"), "studio_cloned": true,
		"charter": p.Charter("shop"), "charter_cloned": false, "ticket_prefix": "sh",
		"workspace": p.Workspace("shop"), "config": p.Config(),
	}
	if !reflect.DeepEqual(res, wantJSON) {
		t.Errorf("project add --json: %v, want %v", res, wantJSON)
	}
}

// project add on a machine with no config makes nothing: no project folder,
// and no root, is there after the refusal.
func TestProjectAddBeforeInitMakesNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saasy")
	p := Paths{Root: root}
	_, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{})
	if err == nil || !strings.Contains(err.Error(), "saasy init") {
		t.Fatalf("project add before init: %v", err)
	}
	for _, path := range []string{p.Project("town"), p.Projects(), root} {
		if exists(path) {
			t.Errorf("a refused project add made %s", path)
		}
	}
}

// A shadow's copies for its grade are under the pulls folder's shadows
// folder, a folder per shadowed ticket named by its ID.
func TestAShadowsCopiesAreInThePullsFoldersShadowsFolder(t *testing.T) {
	p := Paths{Root: "/r"}
	if got := filepath.ToSlash(p.ShadowPulls("p")); got != "/r/projects/p/pulls/shadows" {
		t.Errorf("ShadowPulls = %q", got)
	}
	if got := filepath.ToSlash(p.ShadowPullsOf("p", "ex-3f9a1c2")); got != "/r/projects/p/pulls/shadows/ex-3f9a1c2" {
		t.Errorf("ShadowPullsOf = %q", got)
	}
}

// The copies for the reads are under the project's pulls folder, a folder per
// ticket named by its ID, and project add makes the pulls folder empty with
// the project's other folders.
func TestProjectAddMakesThePullsFolderOfAFolderPerTicket(t *testing.T) {
	p := Paths{Root: "/r"}
	if got := filepath.ToSlash(p.Pulls("p")); got != "/r/projects/p/pulls" {
		t.Errorf("Pulls = %q", got)
	}
	if got := filepath.ToSlash(p.PullsOf("p", "ex-3f9a1c2")); got != "/r/projects/p/pulls/ex-3f9a1c2" {
		t.Errorf("PullsOf = %q", got)
	}
	root := initialisedRoot(t)
	if _, err := AddProject(context.Background(), root, AddProjectOptions{Name: "town"}, &gitRecorder{}); err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	pulls := Paths{Root: root}.Pulls("town")
	entries, err := os.ReadDir(pulls)
	if err != nil || len(entries) != 0 {
		t.Errorf("project add's pulls folder %s: %v, %v; want one there and empty", pulls, entries, err)
	}
}

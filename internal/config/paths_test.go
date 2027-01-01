package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRootPrefersEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvHome, dir)
	got, err := Root()
	if err != nil {
		t.Fatal(err)
	}
	if got != dir {
		t.Errorf("Root() = %q, want %q", got, dir)
	}
}

func TestRootMakesEnvAbsolute(t *testing.T) {
	t.Setenv(EnvHome, "relative-root")
	got, err := Root()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) {
		t.Errorf("Root() = %q, want absolute", got)
	}
}

func TestRootDefaultsToHome(t *testing.T) {
	t.Setenv(EnvHome, "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	got, err := Root()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".saasy"); got != want {
		t.Errorf("Root() = %q, want %q", got, want)
	}
}

func TestPathsDeriveFromRoot(t *testing.T) {
	p := Paths{Root: "/r"}
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"ConfigDir", p.ConfigDir(), "/r/config"},
		{"Config", p.Config(), "/r/config/config.toml"},
		{"OldConfig", p.OldConfig(), "/r/config.toml"},
		{"Skills", p.Skills(), "/r/skills"},
		{"Templates", p.Templates(), "/r/templates"},
		{"Index", p.Index(), "/r/index.db"},
		{"Projects", p.Projects(), "/r/projects"},
		{"Project", p.Project("p"), "/r/projects/p"},
		{"Records", p.Records("p"), "/r/projects/p/records"},
		{"Tickets", p.Tickets("p"), "/r/projects/p/records/tickets"},
		{"RunRecords", p.RunRecords("p"), "/r/projects/p/records/runs"},
		{"ServeLock", p.ServeLock("p"), "/r/projects/p/serve.lock"},
		{"CharterLock", p.CharterLock("p"), "/r/projects/p/charter.lock"},
		{"RecordsLock", p.RecordsLock("p"), "/r/projects/p/records.lock"},
		{"IndexFiles", strings.Join(p.IndexFiles(), " "), "/r/index.db /r/index.db-wal /r/index.db-shm /r/index.db-journal"},
		{"Architect", p.Architect("p"), "/r/projects/p/architect"},
		{"ArchitectRecords", p.ArchitectRecords("p"), "/r/projects/p/architect/records"},
		{"ArchitectIndex", p.ArchitectIndex("p"), "/r/projects/p/architect/index.db"},
		{"Studio", p.Studio("p"), "/r/projects/p/studio"},
		{"Blueprints", p.Blueprints("p"), "/r/projects/p/studio/blueprints"},
		{"Workspace", p.Workspace("p"), "/r/projects/p/workspace"},
		{"WorkspaceStudioLink", p.WorkspaceStudioLink("p"), "/r/projects/p/workspace/studio"},
		{"Builders", p.Builders("p"), "/r/projects/p/builders"},
		{"BuilderClones", p.BuilderClones("p", "o"), "/r/projects/p/builders/o"},
		{"RunClone", p.RunClone("p", "o", "run-1"), "/r/projects/p/builders/o/run-1"},
		{"BuilderLock", p.BuilderLock("p", "o"), "/r/projects/p/locks/o.lock"},
		{"RunLock", p.RunLock("p", "o", "run-1"), "/r/projects/p/locks/o.run-1.lock"},
		{"TicketLock", p.TicketLock("p", "ex-0000001"), "/r/projects/p/locks/tickets/ex-0000001.lock"},
		{"TicketShadowLock", p.TicketShadowLock("p", "ex-0000001"), "/r/projects/p/locks/tickets/ex-0000001.shadow.lock"},
		{"Checkouts", p.Checkouts("p"), "/r/projects/p/checkouts"},
		{"Checkout", p.Checkout("p", "repo"), "/r/projects/p/checkouts/repo"},
		{"Runs", p.Runs(), "/r/runs"},
		{"Run", p.Run("id"), "/r/runs/id"},
		{"DaemonSocket", p.DaemonSocket(), "/r/daemon.sock"},
		{"DaemonLog", p.DaemonLog(), "/r/daemon.log"},
		{"Logins", p.Logins(), "/r/logins"},
		{"ClaudeLogins", p.ClaudeLogins(), "/r/logins/claude"},
		{"Login", p.Login("plan"), "/r/logins/claude/plan"},
		{"SignedIn", p.SignedIn("plan"), "/r/logins/claude/plan.signed-in"},
		{"SignedOut", p.SignedOut("plan"), "/r/logins/claude/plan.signed-out"},
		{"LoginLock", p.LoginLock("plan"), "/r/logins/claude/plan.saasy-lock"},
		{"StudioSkills", p.StudioSkills("p"), "/r/projects/p/studio/skills"},
		{"WorkspaceSkills", p.WorkspaceSkills("p"), "/r/projects/p/workspace/.claude/skills"},
	}
	for _, c := range cases {
		if filepath.ToSlash(c.got) != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	// A session is handed its own role's skills and the shared ones, the
	// built-in ones as written for it and the project's, and no other role's;
	// nothing under the root.
	want := []string{"/run/skills/builder", "/run/skills/shared", "/r/projects/p/studio/skills/builder", "/r/projects/p/studio/skills/shared"}
	got := p.SkillDirs("/run/skills", "p", RoleBuilder)
	for i := range got {
		got[i] = filepath.ToSlash(got[i])
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("SkillDirs = %v, want %v", got, want)
	}
}

// A lock file's name is read back as what named it: a run's own lock as its
// Builder and its run, an older saasy's as its Builder with no run, and no
// other file, nor the tickets' folder, as a run's lock.
func TestARunLocksNameIsReadBackAsItsBuilderAndItsRun(t *testing.T) {
	p := Paths{Root: "/r"}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"
	for name, want := range map[string]struct {
		builder, run string
		ok           bool
	}{
		filepath.Base(p.RunLock("p", "web-2", runID)):                {"web-2", runID, true},
		filepath.Base(p.BuilderLock("p", "web-2")):                   {"web-2", "", true},
		filepath.Base(filepath.Dir(p.TicketLock("p", "ex-0000001"))): {},
		".lock":     {},
		".DS_Store": {},
		"web-2":     {},
	} {
		builder, run, ok := LockOfRun(name)
		if ok != want.ok || ok && (builder != want.builder || run != want.run) {
			t.Errorf("%q: builder %q, run %q, %v, want %+v", name, builder, run, ok, want)
		}
	}
}

// The folders a role is handed, the roles handed a folder, and the folders any
// role is handed are one list seen three ways, and the paths a session is given
// follow it: a role the list leaves out is handed nothing at either tier.
func TestTheFoldersOfSkillsARoleIsHandedAreSaidOnce(t *testing.T) {
	p := Paths{Root: "/r"}
	if got, want := HandedSkillFolders(), []string{"architect", "builder", "shared"}; !slices.Equal(got, want) {
		t.Errorf("the folders handed to some role: %v, want %v", got, want)
	}
	for folder, want := range map[string][]string{
		"architect": {RoleArchitect}, "builder": {RoleBuilder}, "shared": {RoleArchitect, RoleBuilder}, "inspector": nil, "": nil,
	} {
		if got := SkillRoles(folder); !slices.Equal(got, want) {
			t.Errorf("the roles handed %q: %v, want %v", folder, got, want)
		}
	}
	for role, want := range map[string][]string{RoleArchitect: {"architect", "shared"}, RoleBuilder: {"builder", "shared"}, RoleInspector: nil} {
		if got := SkillFolders(role); !slices.Equal(got, want) {
			t.Errorf("the folders of the %s: %v, want %v", role, got, want)
		}
		if n := len(p.SkillDirs("/run/skills", "p", role)); n != 2*len(want) {
			t.Errorf("the %s is given %d folders, want %d at each of two tiers", role, n, len(want))
		}
	}
}

// The copy of the public repository is a folder of the project's own, beside
// the daemon's checkouts and the Builders' clones: under neither, and holding
// neither, nor any other folder of the project's that git works in, so that
// no clone that fetches from a private repository shares a folder with it.
func TestTheMirrorFolderIsBesideTheCheckoutsAndTheClones(t *testing.T) {
	p := Paths{Root: "/r"}
	mirror := p.Mirror("p")
	if filepath.ToSlash(mirror) != "/r/projects/p/mirror" {
		t.Errorf("Mirror = %q, want /r/projects/p/mirror", mirror)
	}
	inside := func(path, dir string) bool {
		rel, err := filepath.Rel(dir, path)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if !inside(mirror, p.Project("p")) || inside(mirror, p.Project("q")) {
		t.Errorf("Mirror %q is not the project's own", mirror)
	}
	for name, other := range map[string]string{
		"the checkouts": p.Checkouts("p"), "a checkout": p.Checkout("p", "mirror"), "the Builders' clones": p.Builders("p"),
		"a Builder's clones": p.BuilderClones("p", "mirror"), "a run's clone": p.RunClone("p", "mirror", "run-1"),
		"the records": p.Records("p"), "the studio": p.Studio("p"), "the charter": p.Charter("p"), "the workspace": p.Workspace("p"),
		"the Architect's folder": p.Architect("p"), "the cache": p.Cache("p"), "the locks": p.Locks("p"),
	} {
		if inside(mirror, other) || inside(other, mirror) {
			t.Errorf("Mirror %q and %s %q are one inside the other", mirror, name, other)
		}
	}
}

// --root wins over SAASY_HOME, and SAASY_HOME over the home folder; with
// neither set and no home folder found, the refusal says to set SAASY_HOME.
func TestTheRootFlagWinsOverTheVariableAndNoHomeSaysToSetIt(t *testing.T) {
	flag, env := t.TempDir(), t.TempDir()
	t.Cleanup(func() { RootOverride = "" })
	RootOverride = flag
	t.Setenv(EnvHome, env)
	if got, err := Root(); err != nil || got != flag {
		t.Errorf("with --root and SAASY_HOME both set: %q, %v; want --root's %q", got, err, flag)
	}
	RootOverride = ""
	if got, err := Root(); err != nil || got != env {
		t.Errorf("with SAASY_HOME alone: %q, %v; want %q", got, err, env)
	}
	t.Setenv(EnvHome, "")
	t.Setenv("HOME", "")
	got, err := Root()
	if err == nil || !strings.Contains(err.Error(), "cannot locate the home directory") || !strings.Contains(err.Error(), "set SAASY_HOME to choose a root") {
		t.Errorf("with no home folder and neither set: %q, %v; want a refusal saying to set SAASY_HOME", got, err)
	}
}

// The folders and files at the top of the root: the pinned tools, the
// brokers' sockets, the credentials folder, the daemon's log and socket, the
// pause flag for after hours, and the machine's places for runs.
func TestTheRootsLayoutNamesItsToolsSocketsCredentialsAndDaemonFiles(t *testing.T) {
	p := Paths{Root: "/r"}
	for name, c := range map[string]struct{ got, want string }{
		"Tools":         {p.Tools(), "/r/tools"},
		"BrokerSockets": {p.BrokerSockets(), "/r/b"},
		"Credentials":   {p.Credentials(), "/r/credentials"},
		"DaemonLog":     {p.DaemonLog(), "/r/daemon.log"},
		"DaemonSocket":  {p.DaemonSocket(), "/r/daemon.sock"},

		"AfterHoursPause": {p.AfterHoursPause(), "/r/after-hours-paused.json"},
		"RunPlaces":       {p.RunPlaces(), "/r/run-places"},
		"RunPlace":        {p.RunPlace(12), "/r/run-places/12.lock"},
		"RunPlacesLock":   {p.RunPlacesLock(), "/r/run-places/count.lock"},
	} {
		if filepath.ToSlash(c.got) != c.want {
			t.Errorf("%s = %q, want %q", name, c.got, c.want)
		}
	}
	// A place's file is read back as its number, and no other file as a place.
	for name, want := range map[string]int{
		filepath.Base(p.RunPlace(12)): 12, filepath.Base(p.RunPlacesLock()): 0,
		"0.lock": 0, "-1.lock": 0, "+1.lock": 0, "01.lock": 0, "1": 0, "1.lock.old": 0, ".DS_Store": 0,
	} {
		if n, ok := PlaceNumber(name); ok != (want != 0) || ok && n != want {
			t.Errorf("%q: place %d, %v; want %d", name, n, ok, want)
		}
	}
}

// The CI lanes and their queue have a folder of their own inside the machine
// Builder lanes' folder, no file of which is read as a place, nor one of its own
// that is no lane's as a lane, and a queue entry's name alone says its rank and
// its number.
func TestTheCILanesHaveAFolderOfTheirOwnInTheMachinesBuilderLanes(t *testing.T) {
	p := Paths{Root: "/r"}
	for name, c := range map[string]struct{ got, want string }{
		"CILanes":      {p.CILanes(), "/r/run-places/ci-lanes"},
		"CILane":       {p.CILane(2), "/r/run-places/ci-lanes/2.lock"},
		"CIEveryLane":  {p.CIEveryLane(), "/r/run-places/ci-lanes/every.lock"},
		"CILanesLock":  {p.CILanesLock(), "/r/run-places/ci-lanes/count.lock"},
		"CIQueue":      {p.CIQueue(), "/r/run-places/ci-lanes/queue"},
		"CIQueueEntry": {p.CIQueueEntry(30, 7), "/r/run-places/ci-lanes/queue/30-7.lock"},
	} {
		if filepath.ToSlash(c.got) != c.want {
			t.Errorf("%s = %q, want %q", name, c.got, c.want)
		}
	}
	if n, ok := PlaceNumber(filepath.Base(p.CILanes())); ok {
		t.Errorf("the CI lanes' folder is read as place %d", n)
	}
	for _, path := range []string{p.CIEveryLane(), p.CILanesLock()} {
		if n, ok := PlaceNumber(filepath.Base(path)); ok {
			t.Errorf("%s is read as CI lane %d", path, n)
		}
	}
	if rank, n, ok := CIQueueNumbers(filepath.Base(p.CIQueueEntry(30, 7))); !ok || rank != 30 || n != 7 {
		t.Errorf("an entry's name reads back as %d, %d, %v", rank, n, ok)
	}
	for _, name := range []string{"7.lock", "30-.lock", "-7.lock", "30-07.lock", "30-7", "30-7-1.lock", "x-7.lock", ".DS_Store"} {
		if rank, n, ok := CIQueueNumbers(name); ok {
			t.Errorf("%q is read as entry %d, %d", name, rank, n)
		}
	}
}

// A project's checkout locks are in a folder of their own under its locks,
// beside the runs' own; its holds and its pause flags are under the
// project's folder.
func TestAProjectsLayoutNamesItsCheckoutLocksHoldsAndPauseFlags(t *testing.T) {
	p := Paths{Root: "/r"}
	for name, c := range map[string]struct{ got, want string }{
		"CheckoutLock": {p.CheckoutLock("p", "api"), "/r/projects/p/locks/checkouts/api.lock"},
		"Holds":        {p.Holds("p"), "/r/projects/p/holds.json"},
		"Paused":       {p.Paused("p"), "/r/projects/p/paused"},
		"Pause":        {p.Pause("p", "api"), "/r/projects/p/paused/api.json"},
	} {
		if filepath.ToSlash(c.got) != c.want {
			t.Errorf("%s = %q, want %q", name, c.got, c.want)
		}
	}
}

// The fail-to-pass check keeps its verdicts and its tries in one
// folder under the project's, which neither init nor project add makes.
func TestTheFailToPassFolderIsUnderTheProjectAndMadeByNoLayout(t *testing.T) {
	p := Paths{Root: "/r"}
	for name, c := range map[string]struct{ got, want string }{
		"FailToPass":        {p.FailToPass("p"), "/r/projects/p/fail-to-pass"},
		"FailToPassVerdict": {p.FailToPassVerdict("p", "ex-3f9a1c2"), "/r/projects/p/fail-to-pass/ex-3f9a1c2.json"},
		"FailToPassTries":   {p.FailToPassTries("p", "ex-3f9a1c2"), "/r/projects/p/fail-to-pass/tries/ex-3f9a1c2"},
		"FailToPassTry":     {p.FailToPassTry("p", "ex-3f9a1c2", "try"), "/r/projects/p/fail-to-pass/tries/ex-3f9a1c2/try"},

		"FailToPassMachineTests": {p.FailToPassMachineTests("p", "0a1b"), "/r/projects/p/fail-to-pass/machine/0a1b"},
		"FailToPassMachineTest":  {p.FailToPassMachineTest("p", "0a1b", "test"), "/r/projects/p/fail-to-pass/machine/0a1b/test"},
		"FailToPassNights":       {p.FailToPassNights("p"), "/r/projects/p/fail-to-pass/nights.json"},
		"AfterHoursRequest":      {p.AfterHoursRequest("p"), "/r/projects/p/fail-to-pass/requested.json"},
		// The machine's, and no one project's.
		"FailToPassLock": {p.FailToPassLock(), "/r/fail-to-pass.lock"},
	} {
		if filepath.ToSlash(c.got) != c.want {
			t.Errorf("%s = %q, want %q", name, c.got, c.want)
		}
	}
	for _, d := range append(p.layoutDirs(), p.projectDirs("p")...) {
		if strings.HasPrefix(d, p.FailToPass("p")) {
			t.Errorf("the layout makes %q", d)
		}
	}
}

func TestLayoutDirsAreUnderRoot(t *testing.T) {
	p := Paths{Root: "/r"}
	for _, d := range append(p.layoutDirs(), p.projectDirs("p")...) {
		if !strings.HasPrefix(filepath.ToSlash(d), "/r") {
			t.Errorf("layout dir %q escapes the root", d)
		}
	}
}

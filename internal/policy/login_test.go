package policy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// testLogin is a subscription account's folder under the fixture's root.
const testLogin = testRoot + "/logins/claude/plan"

// subscription is the fixture's policy for a Builder on a subscription
// account: the session on the account's folder, its ID the run's, and the
// fixture's config directory of the run's own, which its load proof runs on.
func subscription(t *testing.T) Policy {
	t.Helper()
	p := fixture(t)
	p.Login, p.Session = testLogin, filepath.Base(testRun)
	return p
}

// A Builder on a subscription account has its account's folder opened by
// name: the login file, the renewal's two locks, and the lock's owner file,
// each with a trailing *, its own history folder, and its own session's
// folder of session-env/, to read and write, and the state file to read
// alone; nothing else of the folder,
// neither the folders every session of the account shares nor session-env/
// whole; and every other entry of the boundary as the other kinds have it,
// the run's own config folder, which its load proof runs on, opened to
// reading and writing among them. The rendered settings show it, beside the
// golden of the other kinds, which is unchanged. A config folder that is,
// holds, or lies in the account's folder is refused, and so is a folder that
// is not one of logins/claude/ by its own name: one of the logins folder
// itself, where the layout before kept it, or logins/claude/ itself. Its
// boundary check tries a new file at the folder's top and a list of
// projects/, the folder the launch makes where backups/ is not there.
func TestASubscriptionRunOpensItsAccountsFolderByName(t *testing.T) {
	defer func(was bool) { SpellEveryCase = was }(SpellEveryCase)
	SpellEveryCase = false
	c, err := Confine(subscription(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := SandboxRuntimeSettings(c)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "sandbox-runtime-subscription.golden.json", got)

	history := testLogin + "/projects/-home-mayor--saasy-projects-town-builders-api"
	write := []string{
		testLogin + "/.credentials.json", testLogin + "/.credentials.json*",
		testLogin + "/.oauth_refresh.lock", testLogin + "/.oauth_refresh.lock*",
		testLogin + "/.oauth_refresh.lock.owner", testLogin + "/.oauth_refresh.lock.owner*",
		testLogin + "/.storage-write.lock", testLogin + "/.storage-write.lock*",
		history, testLogin + "/session-env/" + filepath.Base(testRun),
	}
	read := append(slices.Clone(write), testLogin+"/.claude.json")
	in := func(list []string) []string {
		var out []string
		for _, path := range list {
			if within(testRoot+"/logins", path) {
				out = append(out, path)
			}
		}
		return out
	}
	if !slices.Equal(in(c.AllowWrite), write) || !slices.Equal(in(c.AllowRead), read) {
		t.Errorf("the account's folder is opened as:\nread %v\nwrite %v", in(c.AllowRead), in(c.AllowWrite))
	}
	if !slices.Contains(c.AllowRead, testRun+"/claude-config") || !slices.Contains(c.AllowWrite, testRun+"/claude-config") {
		t.Error("a subscription run does not open its own config folder, which its load proof runs on")
	}
	// Everything else as the other kinds have it.
	other, err := Confine(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	outside := func(list []string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(p string) bool { return within(testLogin, p) })
	}
	if !slices.Equal(other.AllowRead, outside(c.AllowRead)) || !slices.Equal(other.AllowWrite, outside(c.AllowWrite)) || !slices.Equal(other.DenyRead, c.DenyRead) || !slices.Equal(other.DenyWrite, c.DenyWrite) {
		t.Errorf("a subscription run's boundary differs from the others' beyond its folder:\n%v\n%v\n%v\n%v", other.AllowRead, c.AllowRead, other.AllowWrite, c.AllowWrite)
	}

	for name, c := range map[string]struct {
		change func(*Policy)
		want   string
	}{
		"the account's folder as the run's config directory": {func(p *Policy) { p.ConfigDir = testLogin }, "is, holds, or lies in the account's folder " + testLogin},
		"a config directory in the account's folder":         {func(p *Policy) { p.ConfigDir = testLogin + "/projects" }, "is, holds, or lies in the account's folder"},
		"a config directory around the account's folder":     {func(p *Policy) { p.ConfigDir = testRoot + "/logins" }, "is, holds, or lies in the account's folder"},
		"a config directory at the Claude logins folder":     {func(p *Policy) { p.ConfigDir = testRoot + "/logins/claude" }, "is, holds, or lies in the account's folder"},
		"a folder outside the logins folder":                 {func(p *Policy) { p.Login = testRoot + "/plan" }, "must be a folder of " + testRoot + "/logins/claude,"},
		"a folder of the logins folder itself":               {func(p *Policy) { p.Login = testRoot + "/logins/plan" }, "must be a folder of " + testRoot + "/logins/claude,"},
		"the Claude logins folder itself":                    {func(p *Policy) { p.Login = testRoot + "/logins/claude" }, "must be a folder of " + testRoot + "/logins/claude,"},
		"a folder below an account's":                        {func(p *Policy) { p.Login = testLogin + "/x" }, "must be a folder of"},
		"a folder whose name is a pattern":                   {func(p *Policy) { p.Login = testRoot + "/logins/claude/p*" }, "a character the sandbox reads as a pattern"},
		"a folder given by a relative path":                  {func(p *Policy) { p.Login = "logins/claude/plan" }, "must be given as an absolute path"},
		"a preset path in another account's folder":          {func(p *Policy) { p.Preset.ReadPaths = append(p.Preset.ReadPaths, testRoot+"/logins/claude/other") }, "lies in the logins folder"},
		"a preset path at the Claude logins folder":          {func(p *Policy) { p.Preset.ReadPaths = append(p.Preset.ReadPaths, testRoot+"/logins/claude") }, "lies in the logins folder"},
		"a preset path in another tool's logins":             {func(p *Policy) { p.Preset.ReadPaths = append(p.Preset.ReadPaths, testRoot+"/logins/plan") }, "lies in the logins folder"},
		"no session":                                         {func(p *Policy) { p.Session = "" }, "is not one name"},
		"a session that is a path":                           {func(p *Policy) { p.Session = "../x" }, "is not one name"},
	} {
		p := subscription(t)
		c.change(&p)
		if _, err := Confine(p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}

	s, err := subscription(t).SelfTest(testRoot + "/.boundary-canary-x")
	if err != nil || !slices.Contains(s.ClosedWrite, testLogin) || !slices.Contains(s.DeniedRead, testLogin+"/projects") {
		t.Errorf("the boundary check of a subscription run: closed %v, denied %v (%v)", s.ClosedWrite, s.DeniedRead, err)
	}
}

// The logins folder is closed to every session: the Architect's floor closes
// it to reads and writes in both layers, as it closes the credentials folder;
// a Builder's boundary and the gate's refuse a preset path or a read-only
// folder at it or in it, whatever the account's kind.
func TestTheLoginsFolderIsClosedToEverySession(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: filepath.Join(base, ".saasy")}
	if err := os.MkdirAll(p.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, credentials := range []string{"", p.Credentials()} {
		floor, err := ArchitectFloor(p, "p", nil, credentials)
		if err != nil {
			t.Fatal(err)
		}
		logins := p.Logins()
		if !slices.Contains(floor.DenyWrite, logins) || !slices.Contains(floor.DenyRead, logins) || !slices.Contains(floor.Deny, "Edit(/"+logins+"/**)") || !slices.Contains(floor.Deny, "Read(/"+logins+"/**)") {
			t.Errorf("the floor, credentials folder %q: the logins folder is not closed in both layers: %+v", credentials, floor)
		}
	}
	if err := os.Symlink(base, p.Logins()); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchitectFloor(p, "p", nil, ""); err == nil || !strings.Contains(err.Error(), p.Logins()+" is a link") {
		t.Errorf("a link at the logins folder: %v", err)
	}

	for name, change := range map[string]func(p *Policy){
		"a preset read path at it":   func(p *Policy) { p.Preset.ReadPaths = append(p.Preset.ReadPaths, testRoot+"/logins") },
		"a preset read path in it":   func(p *Policy) { p.Preset.ReadPaths = append(p.Preset.ReadPaths, testLogin) },
		"a read-only folder in it":   func(p *Policy) { p.ReadOnly = append(p.ReadOnly, testLogin+"/projects") },
		"a subscription run's other": func(p *Policy) { *p = subscription(t); p.ReadOnly = append(p.ReadOnly, testLogin+"/backups") },
	} {
		pol := fixture(t)
		change(&pol)
		if _, err := Confine(pol); err == nil || !strings.Contains(err.Error(), "lies in the logins folder "+testRoot+"/logins") {
			t.Errorf("%s: %v", name, err)
		}
	}
	g := gateFixture(t)
	g.Preset.ReadPaths = append(g.Preset.ReadPaths, testLogin)
	if _, err := ConfineGate(g); err == nil || !strings.Contains(err.Error(), "lies in the logins folder") {
		t.Errorf("a gate's preset path in the logins folder: %v", err)
	}
}

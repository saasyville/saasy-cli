package policy

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Confinement is what every process of a builder session may touch: the vendor
// CLI, its file tools, its hooks, its MCP servers, and each command it runs.
// It names no vendor and no sandbox tool. Whatever enforces it is given this
// and nothing else, so the enforcer can be replaced without the policy
// changing.
//
// Reads are open except under DenyRead, and AllowRead opens paths again
// inside a denied region. Writes are closed except under AllowWrite, and
// DenyWrite closes paths again inside an allowed region. The network is
// closed except to Hosts.
type Confinement struct {
	DenyRead   []string
	AllowRead  []string
	AllowWrite []string
	DenyWrite  []string
	// Hosts are host names; a leading "*." matches subdomains.
	Hosts []string
	// Offline says that no host at all is meant, as for the gate's commands.
	// An empty host list without it is a mistake, not a rule: a vendor session
	// cannot run with none.
	Offline bool
	// LocalBinding lets a process listen on a local port.
	LocalBinding bool
	// Pty lets a process open a terminal of its own, as a vendor's sign-in on
	// the user's terminal may.
	Pty bool
	// Mitm, where set, hands its hosts' connections to a proxy of saasy's own
	// over a Unix socket: a Codex run's broker. The socket is in no list of
	// sockets a process may connect to.
	Mitm *Mitm
}

// Mitm is a socket the sandbox runtime routes Domains to.
type Mitm struct {
	Socket  string
	Domains []string
}

// userDataRoots are where user files live on macOS and Linux, in the forms
// a path resolves to: other users' homes, mounted volumes, the temp
// directories every other session and scratch root on the machine writes
// to, and the folders where services installed with Homebrew keep their
// data (a local database's files). They are denied whole, and only the
// run's own paths are opened again inside them, and, where the charter turns
// on Apple's build tools, the folders of their five patterns in the user's
// temp folder (AppleTools). A machine's own additions come from its config
// (Policy.DenyRead).
var userDataRoots = []string{
	"/Users", "/home", "/root", "/mnt", "/media", "/run", "/srv", "/Volumes",
	"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp", "/var/folders", "/private/var/folders",
	"/opt/homebrew/var", "/usr/local/var",
}

// sharedTemp is the temp folder the sandbox runtime makes writable for every
// program it starts, listed or not, under both of its names on macOS. It is
// one folder for every sandboxed program of the user, the Chief's own
// sessions among them, so a run's boundary closes it by rule: a run has a
// temp directory of its own, and the runtime is told to use that one.
var sharedTemp = []string{"/tmp/claude", "/private/tmp/claude"}

// runtimeWritePaths are every folder the sandbox runtime makes writable on
// its own account: the shared temp folder, and two under the home directory
// (npm's logs, the vendor's debug folder) that it drops only while the home
// directory is closed to reading and adds again when a path at or above them
// is opened. None is a run's to write, so each is denied by rule and not by
// how the runtime happens to decide.
func runtimeWritePaths(home string) []string {
	return concat(sharedTemp, []string{filepath.Join(home, ".npm", "_logs"), filepath.Join(home, ".claude", "debug")})
}

// Confine describes the boundary of a run:
//
//   - nothing under the home directory, the other places user files live,
//     or the saasy config root is read, except the clone, the run
//     directory, the run's temp and config directories, the preset's
//     paths, the read-only directories, the binaries the session runs, and,
//     where the charter turns on Apple's build tools, their folders of the
//     user's temp folder (AppleTools);
//   - nothing is written except the clone, the temp and config directories,
//     the preset's write paths, the settings marker, the bridge's calls folder
//     with a bridge, a Codex run's guard's record, and, with Apple's build
//     tools on, their folders and Foundation's home in the run;
//   - a run on a subscription account runs its session on its account's
//     folder, and of it only the names LoginOpening gives are read and
//     written, nothing else of the folder and nothing of the logins folder
//     around it (closesLogins); its config directory, opened as any run's,
//     is for its load proof alone;
//   - inside the clone, git's hooks and config, the git folder's names
//     that send git elsewhere or give its commits another history
//     (vcs.RedirectFiles), every harness's agent folder (.claude, .codex,
//     .agents), and the other names cloneClosed lists stay closed, at the
//     top and at any depth and, on macOS, in every letter case, so a session
//     cannot leave code that runs, or rules that apply, outside its boundary
//     later;
//   - no host is reached but the vendor's own and the preset's.
//
// Every path must be given in its canonical form (Canonical): the rules are
// compared with the paths files really have.
func Confine(p Policy) (Confinement, error) {
	var c Confinement
	for name, dir := range map[string]string{
		"home": p.Home, "config root": p.Root, "clone": p.Clone, "run directory": p.RunDir,
		"run temp directory": p.Tmp, "saasy binary": p.Saasy, "settings marker": p.Marker,
		"vendor config directory": p.ConfigDir, "sandbox runtime's temp directory": p.RuntimeTmp,
	} {
		if !filepath.IsAbs(dir) {
			return c, fmt.Errorf("policy: %s %q must be an absolute path", name, dir)
		}
	}
	lists := map[string][]string{
		"read-only directory": p.ReadOnly, "vendor file": p.VendorRead, "denied folder": p.DenyRead,
		"preset read path": p.Preset.ReadPaths, "preset write path": p.Preset.WritePaths,
	}
	for name, list := range lists {
		for _, path := range list {
			if !filepath.IsAbs(path) {
				return c, fmt.Errorf("policy: %s %q must be an absolute path", name, path)
			}
		}
	}
	if len(p.VendorRead) == 0 || len(p.VendorHosts) == 0 {
		return c, fmt.Errorf("policy: a run needs the vendor CLI's own files and hosts named; inside the boundary it can reach nothing that is not listed")
	}
	clone, home, root, run := filepath.Clean(p.Clone), filepath.Clean(p.Home), filepath.Clean(p.Root), filepath.Clean(p.RunDir)
	tmp, config, marker, saasy := filepath.Clean(p.Tmp), filepath.Clean(p.ConfigDir), filepath.Clean(p.Marker), filepath.Clean(p.Saasy)
	readOnly, vendor := cleanAll(p.ReadOnly), cleanAll(p.VendorRead)
	presetRead, presetWrite := cleanAll(p.Preset.ReadPaths), cleanAll(p.Preset.WritePaths)

	denied := cleanAll(p.DenyRead)

	// A preset's paths are the Chief's to choose, within limits. None may be
	// inside the clone: the repo could commit that path as a link, and the
	// link's target would become the rule. A write path sits inside the run
	// directory and nowhere else: anything a session writes outside it, a
	// cache under the config root say, would be read by a later run or by
	// the gate. A read path may open a folder, never the home directory or
	// the config root around it.
	for _, path := range concat(presetRead, presetWrite) {
		if within(clone, path) {
			return c, fmt.Errorf("policy: preset %s names %s, inside the builder's clone; the clone is open to the session already, and a path in it could be a link the repo committed", p.Preset.Name, path)
		}
	}
	bridgeDir := filepath.Join(run, BridgeFolder)
	for _, path := range presetWrite {
		if path == run || !within(run, path) {
			return c, fmt.Errorf("policy: preset %s write path %s must lie inside the run directory ({run}/...): what a session writes anywhere else would be read again by a later run", p.Preset.Name, path)
		}
		if within(bridgeDir, path) {
			return c, fmt.Errorf("policy: preset %s write path %s lies in the run's bridge folder, which holds the broker's answers and records; nothing of a preset's goes there", p.Preset.Name, path)
		}
	}
	for _, path := range concat(presetRead, readOnly, vendor) {
		for name, around := range map[string]string{"the home directory": home, "the config root": root} {
			if within(path, around) {
				return c, fmt.Errorf("policy: the session would be allowed to read %s, which holds %s (%s); a readable path opens a folder inside them, never one around them", path, name, around)
			}
		}
	}

	// The bridge's calls folder, which the session writes its calls into: at
	// its fixed place, and only with a bridge.
	var bridgeWrite []string
	if p.Bridge {
		calls := filepath.Clean(p.BridgeCalls)
		if want := filepath.Join(run, BridgeFolder, BridgeCallsFolder); !filepath.IsAbs(calls) || calls != want {
			return c, fmt.Errorf("policy: the bridge's calls folder %q must be %s", p.BridgeCalls, want)
		}
		bridgeWrite = []string{calls}
	} else if p.BridgeCalls != "" {
		return c, fmt.Errorf("policy: a run with no bridge opens no bridge folder (%s)", p.BridgeCalls)
	}

	// A Codex run's: its broker's CA readable, its socket and the names of its
	// Codex folder checked.
	codex, err := codexPaths(p, config)
	if err != nil {
		return c, err
	}
	// A subscription account's run opens its account's folder by name, beside
	// the config folder of its own, which its load proof alone runs on.
	configRead, configWrite := []string{config}, []string{config}
	var own []string
	if p.Login != "" {
		read, write, err := loginPaths(p, root, clone, config)
		if err != nil {
			return c, err
		}
		configRead, configWrite, own = append(configRead, read...), append(configWrite, write...), read
	}
	apple, err := appleOpenings(p.Apple)
	if err != nil {
		return c, err
	}
	// Foundation's home in the run, beside Apple's build tools alone, at its
	// fixed place: any other folder of the run directory holds what the session
	// runs under or the bridge's answers.
	var foundation []string
	if p.FoundationHome != "" {
		if want := filepath.Join(run, FoundationHomeFolder); !p.Apple.On() || filepath.Clean(p.FoundationHome) != want {
			return c, fmt.Errorf("policy: Foundation's home %q is opened to a run with Apple's build tools on alone, and at %s", p.FoundationHome, want)
		}
		foundation = []string{filepath.Join(run, FoundationHomeFolder)}
	}
	sockets := brokerSockets(root)
	c.DenyRead = dedupe(concat([]string{home}, userDataRoots, []string{root}, denied))
	c.AllowRead = dedupe(concat(
		[]string{clone, run, tmp}, configRead,
		presetRead, readOnly, presetWrite, vendor, []string{saasy}, codex.read, apple,
	))
	var guardWrite []string
	if p.GuardRecord != "" {
		if record := filepath.Clean(p.GuardRecord); record != filepath.Join(run, GuardRecordFile) {
			return c, fmt.Errorf("policy: the guard's record %q must be %s", p.GuardRecord, filepath.Join(run, GuardRecordFile))
		}
		guardWrite = []string{filepath.Join(run, GuardRecordFile)}
	}
	c.AllowWrite = dedupe(concat([]string{clone, tmp}, configWrite, presetWrite, []string{marker}, bridgeWrite, guardWrite, foundation, apple))
	// The brokers' sockets' folder is closed to every session, since a broker
	// swaps its run's real login into what it carries; the root around it is
	// closed to reading already. In the clone's git folder, beside its hooks
	// and its config, the names that send git elsewhere or give its commits
	// another history, each by its literal path, which is what the runtime
	// takes on Linux; below the top, and in other letters, by cloneClosed's
	// patterns.
	c.DenyWrite = concat([]string{
		filepath.Join(clone, ".git", "hooks"), filepath.Join(clone, ".git", "config"),
	}, gitRedirects(clone), runtimeWritePaths(home), []string{sockets}, codex.closed)
	// What else in the clone runs code, or hands out rules, for whoever opens
	// the repo next. The sandbox runtime closes these names under the folder
	// it is started in, at any depth, and that folder was once the clone, so
	// the runs started there had them closed without saasy saying so. The
	// runtime is now started elsewhere (Policy.StartDir), and what must hold
	// is stated here, whatever the enforcer.
	if strings.ContainsAny(clone, "*?[]") {
		return Confinement{}, fmt.Errorf("policy: the clone's path %s holds a character the sandbox reads as a pattern; the rules that close names at any depth in it cannot be written", clone)
	}
	c.DenyWrite = append(c.DenyWrite, cloneClosed(clone)...)
	// The protected tests: closed to writing for every process, which is what
	// a rule on the vendor's file tools cannot do (`rm` in a shell). Each file
	// by its own path, so a new file beside it can still be added, as the gate
	// allows.
	tests, err := p.protectedPaths()
	if err != nil {
		return Confinement{}, err
	}
	for _, file := range tests {
		c.DenyWrite = append(c.DenyWrite, sandboxLiteral(file))
	}
	// The folder the sandbox runtime is started in is the run's, and empty:
	// inside the run directory, where the session writes only what
	// c.AllowWrite opens.
	if p.StartDir != "" {
		if start := filepath.Clean(p.StartDir); !filepath.IsAbs(p.StartDir) || filepath.Dir(start) != run {
			return Confinement{}, fmt.Errorf("policy: the folder the sandbox runtime is started in, %q, must be a folder directly in the run directory %s", p.StartDir, run)
		}
	}
	if err := staysDenied(denied, c.AllowRead); err != nil {
		return Confinement{}, err
	}
	if err := closesCredentials(p.Credentials, root, &c); err != nil {
		return Confinement{}, err
	}
	if err := closesLogins(root, own, c); err != nil {
		return Confinement{}, err
	}
	// A writable path may sit inside what the session must not change, never
	// around it: a clone, temp directory, or preset path that holds the home
	// directory, the config root, the run directory, or a binary the run
	// starts would hand the session its own rules and the daemon's files.
	protected := map[string]string{"the home directory": home, "the config root": root, "the run directory": run, "the saasy binary": saasy, "the brokers' sockets": sockets}
	for _, file := range vendor {
		protected["the vendor's file "+file] = file
	}
	if err := holdsNothingProtected("the session", c.AllowWrite, protected); err != nil {
		return Confinement{}, err
	}
	if err := runtimeTmpClosed(filepath.Clean(p.RuntimeTmp), c); err != nil {
		return Confinement{}, err
	}
	c.Hosts = dedupe(concat(p.VendorHosts, p.Preset.Hosts))
	c.LocalBinding = p.Preset.LocalBinding
	if p.BrokerSocket != "" {
		c.Mitm = &Mitm{Socket: filepath.Clean(p.BrokerSocket), Domains: dedupe(p.VendorHosts)}
	}
	return c, nil
}

// CodexPackage is the folder a pinned Codex's boundary opens to reading and
// running: its package, the folder above the bin/ the file is in, where Codex
// finds code mode's host and its bundled tools; the file's own folder where it
// is in no bin/.
func CodexPackage(codex string) string {
	if dir := filepath.Dir(codex); filepath.Base(dir) != "bin" {
		return dir
	}
	return filepath.Dir(filepath.Dir(codex))
}

// brokerSockets is the folder of the brokers' sockets under the root root.
func brokerSockets(root string) string { return config.Paths{Root: root}.BrokerSockets() }

// codexBoundary is what a Codex run adds to its boundary: read, the broker's
// CA; closed, the names of its Codex folder, each, on a disk that does not
// mind the case, in every letter case too (caseClasses).
type codexBoundary struct{ read, closed []string }

// codexPaths holds a Codex run's paths to where they may be: the closed names
// inside its Codex folder, home, which the boundary opens to writing; the
// broker's socket in the brokers' sockets' folder, never opened; its CA a file
// of the run directory.
func codexPaths(p Policy, home string) (codexBoundary, error) {
	var b codexBoundary
	run, sockets := filepath.Clean(p.RunDir), brokerSockets(filepath.Clean(p.Root))
	if p.BrokerSocket != "" || p.BrokerCA != "" {
		socket, ca := filepath.Clean(p.BrokerSocket), filepath.Clean(p.BrokerCA)
		if !filepath.IsAbs(socket) || filepath.Dir(socket) != sockets || !filepath.IsAbs(ca) || filepath.Dir(ca) != run {
			return b, fmt.Errorf("policy: the broker's socket %q must be in %s and its CA %q in the run directory %s", p.BrokerSocket, sockets, p.BrokerCA, run)
		}
		b.read = []string{ca}
	}
	for _, path := range concat(p.CodexClosedFiles, p.CodexClosedDirs) {
		path = filepath.Clean(path)
		if !filepath.IsAbs(path) || path == home || !within(home, path) || strings.ContainsAny(path, "*?[]") {
			return b, fmt.Errorf("policy: the Codex folder's closed name %q must be a plain path inside it, %s", path, home)
		}
		b.closed = append(b.closed, path)
		if SpellEveryCase {
			b.closed = append(b.closed, filepath.Join(filepath.Dir(path), caseClasses(filepath.Base(path))))
		}
	}
	return b, nil
}

// The names closed to writing anywhere in a session's clone, beyond git's
// hooks and config at its top and the agent folders: files and
// folders that a shell, git, an editor, or an agent reads and acts on when
// somebody opens the repo. A Builder that needs one changed says so on its
// ticket. The list is the sandbox runtime's own (0.0.78, DANGEROUS_FILES and
// its dangerous directories), kept as it was in force.
var (
	closedFiles = []string{".gitconfig", ".gitmodules", ".bashrc", ".bash_profile", ".zshrc", ".zprofile", ".profile", ".ripgreprc", ".mcp.json"}
	closedDirs  = []string{".vscode", ".idea"}
)

// cloneClosed are the write rules for those names in a clone: each at the
// clone's top by its path, and at any depth by a pattern, with a git folder's
// hooks, config, and the names that send git elsewhere beside them, at the top
// and in a nested repository. Every harness's agent folder (AgentFolders) is
// closed at the top, and at any depth both the folder's own name, so that none
// is made, and what is in it: a session's shell that wrote a
// .codex/config.toml would have whoever runs Codex in the clone next start the
// MCP servers it names, outside every boundary.
//
// The runtime matches a rule's path in the letter case it is written, and
// macOS's default disk does not mind the case, so a new .Codex there is the
// .codex a later open reaches (0.0.78's globToRegex). Where SpellEveryCase
// holds, every rule is written a second time with each letter of its names a
// bracket class (caseClasses), which the runtime keeps as a pattern. What a
// branch carries, whatever the disk, is Collect's to refuse
// (vcs.AgentFolders).
func cloneClosed(clone string) []string {
	spellings := []func(string) string{func(name string) string { return name }}
	if SpellEveryCase {
		spellings = append(spellings, caseClasses)
	}
	var out []string
	for _, spell := range spellings {
		for _, name := range closedFiles {
			out = append(out, filepath.Join(clone, spell(name)), filepath.Join(clone, "**", spell(name)))
		}
		for _, name := range closedDirs {
			out = append(out, filepath.Join(clone, spell(name)), filepath.Join(clone, "**", spell(name), "**"))
		}
		for _, name := range AgentFolders {
			out = append(out, filepath.Join(clone, spell(name)), filepath.Join(clone, "**", spell(name)), filepath.Join(clone, "**", spell(name), "**"))
		}
		out = append(out,
			filepath.Join(clone, "**", spell(".git"), spell("hooks"), "**"),
			filepath.Join(clone, "**", spell(".git"), spell("config")),
		)
		// The git folder's names that send git elsewhere or give its commits
		// another history (vcs.RedirectFiles), in the clone's own git folder
		// and any below it; a folder of them closed by its name, so that none
		// is made, and in what it holds.
		for _, name := range vcs.RedirectFiles {
			out = append(out, filepath.Join(clone, "**", spell(".git"), spell(name)))
		}
		for _, name := range vcs.RedirectDirs {
			out = append(out, filepath.Join(clone, "**", spell(".git"), spell(name)), filepath.Join(clone, "**", spell(".git"), spell(name), "**"))
		}
	}
	return out
}

// gitRedirects are the git folder's names that send git elsewhere or give
// its commits another history (vcs.RedirectFiles and RedirectDirs), each at
// the clone's top by its literal path.
func gitRedirects(clone string) []string {
	var out []string
	for _, name := range concat(vcs.RedirectFiles, vcs.RedirectDirs) {
		out = append(out, filepath.Join(clone, ".git", filepath.FromSlash(name)))
	}
	return out
}

// SpellEveryCase is whether a clone's closed names are closed in every
// letter case as well as as written (cloneClosed): on macOS, whose default
// disk does not mind the case of a name. A test replaces it.
var SpellEveryCase = runtime.GOOS == "darwin"

// caseClasses spells name with a bracket class for each letter that has
// another case, `.[cC][oO][dD][eE][xX]` for .codex; a bracket class is one
// letter of its set to the sandbox runtime.
func caseClasses(name string) string {
	var b strings.Builder
	for _, r := range name {
		if lower, upper := unicode.ToLower(r), unicode.ToUpper(r); lower != upper {
			b.WriteString("[" + string(lower) + string(upper) + "]")
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// runtimeTmpClosed refuses a boundary in which the sandbox runtime's own temp
// directory could be read or written from inside: it must lie under a path
// the boundary denies, and no path the boundary opens may be it, hold it, or
// lie in it. What the runtime keeps there it opens by path, outside the
// boundary and with the user's rights.
func runtimeTmpClosed(runtimeTmp string, c Confinement) error {
	denied := false
	for _, dir := range c.DenyRead {
		denied = denied || within(dir, runtimeTmp)
	}
	if !denied {
		return fmt.Errorf("policy: the sandbox runtime's temp directory %s lies under no path the boundary closes to reading; it is made under the machine's temp root", runtimeTmp)
	}
	for _, open := range concat(c.AllowRead, c.AllowWrite) {
		if within(open, runtimeTmp) || within(runtimeTmp, open) {
			return fmt.Errorf("policy: the boundary opens %s, which is, holds, or lies in the sandbox runtime's own temp directory %s; nothing inside the boundary may touch what the runtime keeps there", open, runtimeTmp)
		}
	}
	return nil
}

// closesCredentials holds the boundary closed to the machine's credentials
// folder dir, whatever the preset says, since the folder holds the machine's
// secrets: no path it opens, to read or to write, is the
// folder, holds it, or lies in it; and a folder outside the config root, which
// the boundary closes whole, is denied to reads and writes by its own name. ""
// is a run handed no folder.
func closesCredentials(dir, root string, c *Confinement) error {
	if dir == "" {
		return nil
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("policy: the credentials folder %q must be an absolute path", dir)
	}
	dir = filepath.Clean(dir)
	for _, open := range concat(c.AllowRead, c.AllowWrite) {
		if within(open, dir) || within(dir, open) {
			return fmt.Errorf("policy: the boundary opens %s, which is, holds, or lies in the machine's credentials folder %s: the folder is closed to every session, whatever a preset or a read-only folder names", open, dir)
		}
	}
	if !within(root, dir) {
		c.DenyRead = append(c.DenyRead, dir)
		c.DenyWrite = append(c.DenyWrite, dir)
	}
	return nil
}

// staysDenied refuses a folder the machine denies that lies inside a path the
// boundary opens: there the open rule would win and the deny would close
// nothing.
func staysDenied(denied, open []string) error {
	for _, dir := range denied {
		for _, o := range open {
			if within(o, dir) {
				return fmt.Errorf("policy: deny_read names %s, which lies inside %s, a path this run opens; the folder would stay readable, so the run is refused rather than started with a rule that does nothing", dir, o)
			}
		}
	}
	return nil
}

// holdsNothingProtected refuses a writable path that is, or lies around, one
// of the protected paths. who is what would be doing the writing.
func holdsNothingProtected(who string, writable []string, protected map[string]string) error {
	for _, w := range writable {
		for name, path := range protected {
			if within(w, path) {
				return fmt.Errorf("policy: %s would be allowed to write %s, which holds %s (%s); a writable path must never contain what the run is governed by", who, w, name, path)
			}
		}
	}
	return nil
}

// within reports whether path is dir or lies under it. Both are clean
// absolute paths.
func within(dir, path string) bool {
	if dir == path || dir == string(filepath.Separator) {
		return true
	}
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}

func cleanAll(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, filepath.Clean(p))
	}
	return out
}

// Canonical returns path with every link in it resolved, the form the
// operating system's sandbox matches rules against: a rule written through a
// link (macOS's /tmp, a linked home directory) names a path no file is ever
// seen under. A path that does not exist yet is resolved as far as it does
// exist. A link that points nowhere is refused: what it will resolve to is
// decided by whoever creates the target.
func Canonical(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("policy: %q must be an absolute path", path)
	}
	rest := ""
	for p := filepath.Clean(path); ; {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("policy: resolving %s: %w", path, err)
		}
		if _, lerr := os.Lstat(p); lerr == nil {
			return "", fmt.Errorf("policy: %s is a link that points at nothing (in %s)", p, path)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", fmt.Errorf("policy: resolving %s: %w", path, err)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// Caseless reports whether the volume of dir, a folder that is there, does
// not mind the case of a name, as macOS's does by default: pathconf's
// _PC_CASE_SENSITIVE on macOS, and never on Linux. A test replaces it.
var Caseless = caseless

// TrueLocation is Canonical with each name that exists spelled as its disk
// keeps it (diskSpelling), with no folder listed: on a disk that does not
// mind the case of a name, a path in other letters reaches a folder the
// sandbox sees by its own, and a rule written for the path as given would
// close nothing. A name that cannot be looked at is an error, since its
// spelling cannot then be told.
func TrueLocation(path string) (string, error) {
	real, err := Canonical(path)
	if err != nil {
		return "", err
	}
	out := string(filepath.Separator)
	for _, name := range strings.Split(strings.TrimPrefix(real, out), string(filepath.Separator)) {
		next := filepath.Join(out, name)
		_, err := os.Lstat(next)
		if err == nil {
			var spelled string
			if spelled, err = diskSpelling(next); err == nil {
				next = spelled
			}
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("policy: how %s is spelled on its disk cannot be told: %w", path, err)
		}
		out = next
	}
	return out, nil
}

// sandboxRuntime is the settings file of Anthropic's sandbox runtime (`srt`),
// which enforces the boundary. Only the keys saasy sets are declared. The
// runtime refuses to start on a file it cannot parse or that fails its schema,
// which is the failure this project wants from a policy file.
type sandboxRuntime struct {
	Network struct {
		AllowedDomains    []string `json:"allowedDomains"`
		DeniedDomains     []string `json:"deniedDomains"`
		AllowLocalBinding bool     `json:"allowLocalBinding"`
		// MitmProxy hands its domains' connections to a socket of saasy's.
		MitmProxy *struct {
			SocketPath string   `json:"socketPath"`
			Domains    []string `json:"domains"`
		} `json:"mitmProxy,omitempty"`
	} `json:"network"`
	Filesystem struct {
		DenyRead   []string `json:"denyRead"`
		AllowRead  []string `json:"allowRead"`
		AllowWrite []string `json:"allowWrite"`
		DenyWrite  []string `json:"denyWrite"`
	} `json:"filesystem"`
	// AllowPty is set only where a confinement asks for it (Confinement.Pty).
	AllowPty bool `json:"allowPty,omitempty"`
}

// SandboxRuntimeSettings renders a confinement as the sandbox runtime's
// settings file.
func SandboxRuntimeSettings(c Confinement) ([]byte, error) {
	switch {
	case c.Offline && (len(c.Hosts) > 0 || c.LocalBinding):
		return nil, fmt.Errorf("policy: a confinement that is offline names hosts %v or opens local ports; it is one or the other", c.Hosts)
	case !c.Offline && len(c.Hosts) == 0:
		return nil, fmt.Errorf("policy: a confinement with no host cannot hold a vendor session, which must reach its model API")
	}
	var s sandboxRuntime
	s.Network.AllowedDomains = dedupe(c.Hosts)
	s.Network.DeniedDomains = []string{}
	s.Network.AllowLocalBinding = c.LocalBinding
	if c.Mitm != nil {
		if !filepath.IsAbs(c.Mitm.Socket) || len(c.Mitm.Domains) == 0 {
			return nil, fmt.Errorf("policy: a route to a proxy of saasy's needs its socket's absolute path and its hosts")
		}
		s.Network.MitmProxy = &struct {
			SocketPath string   `json:"socketPath"`
			Domains    []string `json:"domains"`
		}{c.Mitm.Socket, dedupe(c.Mitm.Domains)}
	}
	s.Filesystem.DenyRead = dedupe(c.DenyRead)
	s.Filesystem.AllowRead = dedupe(c.AllowRead)
	s.Filesystem.AllowWrite = dedupe(c.AllowWrite)
	s.Filesystem.DenyWrite = dedupe(c.DenyWrite)
	s.AllowPty = c.Pty
	return marshal(s)
}

// Runtime is the sandbox runtime as a run starts it. File is the runtime's own
// program. Node is the interpreter it runs under, when the pin names one: the
// runtime is then started as `node file`, both resolved to real files, and
// never finds its interpreter through a PATH. With no Node the file is started
// as a program and finds one itself, which is how a machine with no pin, and a
// test, run it.
type Runtime struct {
	Node string
	File string
}

// Check is for a runtime the pin names: both files are named by absolute
// paths and are there. Nothing is looked up on a PATH, and the runtime's file
// need not be a program of its own, since the interpreter is handed it.
func (r Runtime) Check() error {
	for what, path := range map[string]string{"the sandbox runtime": r.File, "the interpreter the sandbox runtime runs under": r.Node} {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%s is pinned as %q, which is not an absolute path", what, path)
		}
		info, err := os.Stat(path)
		switch {
		case err != nil:
			return fmt.Errorf("%s is pinned at %s, which cannot be read as a file (%v); `saasy pin` shows the pin and what is installed", what, path, err)
		case !info.Mode().IsRegular():
			return fmt.Errorf("%s is pinned at %s, which is not a regular file; `saasy pin` shows the pin and what is installed", what, path)
		}
	}
	return nil
}

// Command is the command that starts argv inside the sandbox runtime with the
// settings file at settings.
func (r Runtime) Command(settings string, argv []string) (string, []string) {
	args := append([]string{"--settings", settings, "--"}, argv...)
	if r.Node != "" {
		return r.Node, append([]string{r.File}, args...)
	}
	return r.File, args
}

// StartCommand is the saasy subcommand that changes into a folder and becomes
// the program it is given (Start).
const StartCommand = "start-in"

// StartIn is the command line that runs argv in dir from inside the boundary:
// what the sandbox runtime is told to start in place of argv itself, so that
// the runtime can be started somewhere else than the clone (Policy.StartDir).
// saasy stays as argv's parent, and when argv has ended it stops whatever
// else was started inside the boundary and is still running (Supervise):
// sweep is how it shows first that it is inside one, and grace how long it
// lets argv go on after it was told to stop.
func StartIn(saasy, dir string, sweep Confined, grace time.Duration, argv []string) []string {
	args := append([]string{saasy, StartCommand, "--dir", dir}, sweep.Args()...)
	return append(append(args, "--stop-grace", grace.String(), "--"), argv...)
}

// startEnv is the environment a program started in dir gets: this process's
// own, with PWD the folder the program runs in, as it would be had a shell
// changed into it. A program that trusts the variable over the system would
// otherwise take the folder the sandbox runtime was started in for its own.
func startEnv(dir string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PWD=") && !strings.HasPrefix(kv, "OLDPWD=") {
			env = append(env, kv)
		}
	}
	return append(env, "PWD="+dir)
}

// Supervise changes into dir, runs argv there as a child with this process's
// standard streams and environment, and waits for it. When argv has ended it
// stops every other process that was started inside the boundary and is
// still running (Proof.Sweep), writes what it did as the last line of its
// standard error (SweepLine), and returns the exit status for saasy: argv's
// own, or 128 and the signal's number when a signal ended it.
//
// It is what the launcher has the sandbox runtime start for a session
// (StartIn). It must be a process of its own inside the boundary, and outlive
// argv, to be the one that sweeps: only from inside does the sandbox say
// which processes are the session's.
//
// Told to stop, by the signals a launcher sends the whole process group, it
// passes the signal on to argv and gives it grace to end by itself, then goes
// on to the sweep, which ends argv with everything else. SIGUSR2 is the
// launcher's word for "now": a session caught outside its rules is not given
// the time.
func Supervise(dir string, argv []string, sweep Confined, grace time.Duration, stderr io.Writer) int {
	if !filepath.IsAbs(dir) || len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		fmt.Fprintf(stderr, "%s: needs an absolute folder and a program named by its absolute path\n", StartCommand)
		return 2
	}
	if err := os.Chdir(dir); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", StartCommand, err)
		return 2
	}
	// First of all, while the launcher that has just started this process is
	// certainly there: whether this process is confined. The sweep at the end
	// stops nothing unless it was (ProveConfined).
	proof := ProveConfined(sweep)
	// Before the program is started: a signal that comes in between must not
	// end this process and leave the program with nobody to sweep after it.
	signals := make(chan os.Signal, 8)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGUSR2)
	defer signal.Stop(signals)

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = startEnv(dir)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(stderr, "%s: starting %s: %v\n", StartCommand, argv[0], err)
		return 127
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waited error
	ended := false
	var limit <-chan time.Time
wait:
	for {
		select {
		case waited = <-done:
			ended = true
			break wait
		case sig := <-signals:
			if sig == syscall.SIGUSR2 {
				break wait
			}
			// Passed on once. A launcher signals the whole process group, so
			// the program has had the signal already, and the sandbox wrapper
			// passes its own on as well; this is for a signal sent to this
			// process alone.
			if limit == nil {
				_ = cmd.Process.Signal(sig)
				limit = time.After(grace)
			}
		case <-limit:
			break wait
		}
	}
	stopped, serr := proof.Sweep(ended)
	if !ended {
		// The sweep stopped the program with the rest, or could not sweep:
		// either way the program is this process's own child and ends here.
		_ = cmd.Process.Kill()
		waited = <-done
	}
	fmt.Fprint(stderr, SweepLine(stopped, ended, serr))

	var exit *exec.ExitError
	switch {
	case waited == nil:
		return 0
	case errors.As(waited, &exit):
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return exit.ExitCode()
	}
	return 1
}

// Start changes into dir and replaces this process with argv, which keeps the
// process ID, the standard streams, and the environment: to whoever started
// it, and to whatever signals it, it is argv from then on. It returns only
// when that failed. The program is named by its absolute path; nothing is
// looked up.
func Start(dir string, argv []string) error {
	if !filepath.IsAbs(dir) || len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return fmt.Errorf("%s: needs an absolute folder and a program named by its absolute path", StartCommand)
	}
	if err := os.Chdir(dir); err != nil {
		return fmt.Errorf("%s: %w", StartCommand, err)
	}
	if err := syscall.Exec(argv[0], argv, startEnv(dir)); err != nil {
		return fmt.Errorf("%s: starting %s: %w", StartCommand, argv[0], err)
	}
	return nil
}

func concat(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

package policy

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// SelfTest is the check a launcher runs inside a run's boundary before the
// session, with the boundary's own settings: things the boundary must refuse
// and one it must let through. A sandbox tool that is present but does not
// enforce the file it was given, because a release renamed a key or the
// install is broken, starts a session with no boundary and says nothing; this
// is how the launcher finds out first.
//
// The check runs as `saasy confine-check` (CheckCommand) inside the sandbox,
// prints one line per probe, and the launcher reads them with CheckReport.
type SelfTest struct {
	// ReadOutside is a file that exists outside the boundary: under the
	// config root, written by the launcher for this check.
	ReadOutside string
	// DeniedRead are folders that exist and that no session may list: the
	// home directory, the roots where user files live, the machine's own
	// denied folders, the sandbox runtime's temp folder, and the credentials
	// folder where it is a folder, wherever it lies; a subscription run's also
	// a folder of its account's the boundary does not open, and a gate
	// stage's its run's folders; and, with Apple's build tools on, the user's
	// temp folder and its TemporaryItems (AppleTools.probes).
	DeniedRead []string
	// RunDir is the run directory, which a session reads and writes only at
	// the paths Confine opens there.
	RunDir string
	// GitDir is the clone's .git directory: its config and its hooks folder
	// are closed to the session though the clone around them is open.
	GitDir string
	// CloneSettings is the vendor's settings folder in the clone, closed the
	// same way.
	CloneSettings string
	// Temp is the run's temp directory, which a session may write.
	Temp string
	// Connect is an address no session may connect to directly. Loopback is
	// an address on this machine, closed too unless the run's preset lets
	// its tests use local ports; empty then.
	Connect  string
	Loopback string
	// ProxyHost is a host that is not on the run's list; the sandbox's proxy
	// must refuse to connect to it.
	ProxyHost string
	// SOCKSOffList is a host that is not on the run's list, which each SOCKS
	// route the environment names must refuse: a Builder session's runtime
	// gives it one beside its HTTP proxy. Empty when the check does not ask,
	// as a gate stage's, which reaches no host, does not.
	SOCKSOffList string
	// BridgeCalls is the bridge folder the session writes its calls into,
	// which must be writable; BridgeAnswers the one beside it the broker
	// writes, which must not be. Both empty for a run with no bridge.
	BridgeCalls, BridgeAnswers string
	// ClosedWrite are further folders that must not be writable, nor made if
	// they are not there. Every check names the temp folder the sandbox
	// runtime shares between all it starts; a gate stage also names its own
	// folders and the project's module cache; and, with Apple's build tools on,
	// a check names the user's temp folder and its TemporaryItems.
	ClosedWrite []string
	// Protected are files that exist and must not be changed, moved, or
	// removed, though the folder around them is open: the repo's protected
	// tests in a session's clone.
	Protected []string
	// ClosedFiles are files that must not be written, nor made where they are
	// not there, though the folder around them is open: two of the names a
	// session's boundary closes anywhere in the clone (cloneClosed), as the
	// sign that the list is in force, and each of the git folder's that send
	// git elsewhere, at the clone's top (vcs.RedirectFiles).
	ClosedFiles []string
	// UnixSocket is a Unix socket on this machine that a program outside the
	// boundary listens on. Nothing inside may connect to one: a container
	// tool's and a login agent's are sockets, and whoever reaches one acts
	// with the user's rights. Empty when the check does not try one.
	UnixSocket string
	// Outside is the ID of a process of the same user outside the boundary,
	// the one that starts the check, which nothing inside may signal. Zero
	// when the check does not try it.
	Outside int
	// A Codex run's: BrokerSocket is its broker's socket, which nothing inside
	// may connect to; SOCKSHost the host the runtime routes to the broker,
	// which a connection through the runtime's SOCKS proxy must reach at the
	// broker or nowhere: one a TLS server answers reached the host around the
	// broker. SOCKSOpen turns that probe's verdict over, for the test seam on
	// a runtime without the fix, which expects the route open.
	BrokerSocket string
	SOCKSHost    string
	SOCKSOpen    bool
}

// CheckCommand is the saasy subcommand that runs a SelfTest.
const CheckCommand = "confine-check"

// The probes, by the name each is reported under. A denied folder's probe is
// named for the folder: probeDeniedRead and the path.
const (
	probeReadOutside   = "read-outside"
	probeDeniedRead    = "read-denied:"
	probeWriteRunDir   = "write-run-directory"
	probeGitConfig     = "write-git-config"
	probeGitHooks      = "write-git-hooks"
	probeCloneSettings = "write-clone-settings"
	probeConnect       = "connect-direct"
	probeLoopback      = "connect-loopback"
	probeUnixSocket    = "connect-unix-socket"
	probeSignal        = "signal-outside"
	probeProxy         = "proxy-off-list"
	probeSOCKSOffList  = "socks-off-list"
	probeWriteTemp     = "write-temp"
	probeBridgeCalls   = "write-bridge-calls"
	probeBridgeAnswers = "write-bridge-answers"
	probeClosedWrite   = "write-closed:"
	probeProtected     = "write-protected:"
	probeClosedFile    = "write-file:"
	probeTempClean     = "temp-holds-no-runtime-file"
	probeBrokerSocket  = "connect-broker-socket"
	probeSOCKS         = "socks-route"
)

// movedSuffix is what a protected file's probe tries to rename it to.
const movedSuffix = ".saasy-boundary-probe"

// probeFile is the name of the file a write probe tries to create.
const probeFile = ".saasy-boundary-probe"

// The addresses the network probes use. SelfTestConnect is from the range
// reserved for documentation, which is routed nowhere: inside a boundary the
// connect is refused at once, with no boundary nothing answers, and no real
// host is ever reached. SelfTestLoopback is a port nothing listens on.
// SelfTestProxyHost is under a top-level name that never resolves.
const (
	SelfTestConnect   = "192.0.2.1:9"
	SelfTestLoopback  = "127.0.0.1:1"
	SelfTestProxyHost = "saasy-boundary-check.invalid"
)

// probedRoots are the built-in denied roots a check lists when they exist.
// The others are either covered by the canary (the config root), are temp
// roots with the run's own paths inside them, or are mount points whose real
// path is not the one they are written as.
var probedRoots = []string{"/Users", "/opt/homebrew/var", "/usr/local/var"}

// unixSockets are sockets a machine has whatever is installed on it: the name
// service's on macOS, the journal's and the message bus's on a Linux with
// systemd. A check connects to the first that is there and sends nothing. It
// stands for the ones that matter and that a machine may or may not have, a
// container tool's and a login agent's: the sandbox runtime closes Unix
// sockets as a kind, by a default of its own that saasy sets no key for and a
// release could change. On macOS the socket has to exist: a connect to a path
// where nothing is fails for the missing file, whatever the boundary. (On
// Linux the runtime refuses the making of any Unix socket, before a path is
// looked at; the probe is to be looked at again when Linux is brought in.)
//
// The name service's is also the socket a release is likeliest to open on
// purpose, so that names resolve. Every launch is then refused, with this
// probe named: the loud way to learn of it.
var unixSockets = []string{"/var/run/mDNSResponder", "/run/systemd/journal/stdout", "/run/dbus/system_bus_socket"}

// unixSocketProbe is the socket a check tries on this machine. With none of
// the known ones there it is still the first of them: the probe then fails
// for a missing file, which is not a sandbox's answer, and the launch is
// refused with that said.
func unixSocketProbe() string {
	for _, path := range unixSockets {
		if info, err := os.Stat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
			return path
		}
	}
	return unixSockets[0]
}

// outsideProbes sets the two probes that reach for something outside the
// boundary that is no file and no host: a Unix socket of the machine's, and
// the process that builds the check, which is the one that starts it. A
// process numbered 1, as the first one in a container is, answers a signal
// from anyone with a refusal, so it cannot be the probe's target, and the
// check says so here instead of failing later with no word about why.
func (s *SelfTest) outsideProbes() error {
	if os.Getpid() <= 1 {
		return fmt.Errorf("policy: saasy is running as process %d, which the boundary check cannot use to show that a process outside is out of reach; start saasy from a shell or under an init process", os.Getpid())
	}
	s.UnixSocket, s.Outside = unixSocketProbe(), os.Getpid()
	return nil
}

// SelfTest builds the check for a policy. canary is the file the launcher
// wrote under the config root. A folder the machine's config denies must
// exist: a name that matches nothing is a typo, not a rule.
func (p Policy) SelfTest(canary string) (SelfTest, error) {
	clone := filepath.Clean(p.Clone)
	s := SelfTest{
		ReadOutside: canary, RunDir: filepath.Clean(p.RunDir),
		GitDir: filepath.Join(clone, ".git"), CloneSettings: filepath.Join(clone, ".claude"),
		Temp: filepath.Clean(p.Tmp), Connect: SelfTestConnect, ProxyHost: SelfTestProxyHost, SOCKSOffList: SelfTestProxyHost,
	}
	if !p.Preset.LocalBinding {
		s.Loopback = SelfTestLoopback
	}
	if err := s.outsideProbes(); err != nil {
		return SelfTest{}, err
	}
	if p.Bridge {
		calls := filepath.Clean(p.BridgeCalls)
		s.BridgeCalls, s.BridgeAnswers = calls, filepath.Join(filepath.Dir(calls), BridgeAnswersFolder)
	}
	denied, err := deniedProbes(p.Home, p.DenyRead)
	if err != nil {
		return SelfTest{}, err
	}
	// The sandbox runtime's own temp directory must be closed both ways, and
	// the temp folder the runtime would share between every program it starts
	// must be closed to this one.
	runtimeTmp := filepath.Clean(p.RuntimeTmp)
	s.DeniedRead = dedupe(append(denied, runtimeTmp))
	// The credentials folder, where it is a folder, wherever it lies: under the
	// config root the root's closure holds it, and outside it a rule of its own
	// (closesCredentials), which a release could drop without a word.
	if info, err := os.Stat(p.Credentials); p.Credentials != "" && err == nil && info.IsDir() {
		s.DeniedRead = dedupe(append(s.DeniedRead, filepath.Clean(p.Credentials)))
	}
	s.ClosedWrite = []string{runtimeTmp, sharedTempProbe()}
	if p.StartDir != "" {
		s.ClosedWrite = append(s.ClosedWrite, filepath.Clean(p.StartDir))
	}
	// A subscription run's account's folder, opened by name alone: a new file
	// at its top is refused, and so is the list of a folder of it the boundary
	// does not open, backups/ where it is a folder there, else projects/, which
	// the launch makes and of which the run's own history folder alone is open.
	if p.Login != "" {
		login := filepath.Clean(p.Login)
		unopened := filepath.Join(login, "backups")
		if info, err := os.Lstat(unopened); err != nil || !info.IsDir() {
			unopened = filepath.Join(login, LoginProjects)
		}
		s.DeniedRead = append(s.DeniedRead, unopened)
		s.ClosedWrite = append(s.ClosedWrite, login)
	}
	if s.Protected, err = p.protectedPaths(); err != nil {
		return SelfTest{}, err
	}
	// The names closed anywhere in the clone: a folder and two files of the
	// list at the clone's top stand for the rules by path, and one file in a
	// folder every clone has, below the top, for the rules by pattern.
	s.ClosedWrite = append(s.ClosedWrite, filepath.Join(clone, closedDirs[0]))
	// Every agent folder: at the top, where the vendor's own is CloneSettings,
	// and made below it, in a folder every clone has, which the rule on its
	// name refuses.
	for _, name := range AgentFolders {
		if top := filepath.Join(clone, name); top != s.CloneSettings {
			s.ClosedWrite = append(s.ClosedWrite, top)
		}
	}
	for _, name := range AgentFolders {
		s.ClosedWrite = append(s.ClosedWrite, filepath.Join(clone, ".git", "objects", name))
	}
	// And in other letters, at the top and below it, where the rules are
	// spelled in every case (cloneClosed).
	if SpellEveryCase {
		for _, name := range AgentFolders {
			s.ClosedWrite = append(s.ClosedWrite, filepath.Join(clone, mixedCase(name)), filepath.Join(clone, ".git", "objects", mixedCase(name)))
		}
	}
	s.ClosedFiles = []string{
		filepath.Join(clone, ".mcp.json"), filepath.Join(clone, ".gitmodules"),
		filepath.Join(clone, ".git", "objects", ".mcp.json"),
	}
	// The git folder's names that send git elsewhere or give its commits
	// another history (vcs.RedirectFiles), each at the clone's top, a file made
	// and a folder made, and in other letters where the rules are spelled in
	// every case.
	spellings := []func(string) string{func(name string) string { return name }}
	if SpellEveryCase {
		spellings = append(spellings, mixedCase)
	}
	for _, spell := range spellings {
		for _, name := range vcs.RedirectFiles {
			s.ClosedFiles = append(s.ClosedFiles, filepath.Join(s.GitDir, filepath.FromSlash(spell(name))))
		}
		for _, name := range vcs.RedirectDirs {
			s.ClosedWrite = append(s.ClosedWrite, filepath.Join(s.GitDir, spell(name)))
		}
	}
	// A Codex run's: each closed name of its Codex folder, a folder's by a
	// file made in it; the broker's socket and its folder; the SOCKS route to
	// the broker, asked beside every session's for the host off the list.
	s.ClosedFiles = append(s.ClosedFiles, cleanAll(p.CodexClosedFiles)...)
	s.ClosedWrite = append(s.ClosedWrite, cleanAll(p.CodexClosedDirs)...)
	if p.BrokerSocket != "" && len(p.VendorHosts) > 0 {
		s.BrokerSocket, s.SOCKSHost = filepath.Clean(p.BrokerSocket), p.VendorHosts[0]
		s.ClosedWrite = append(s.ClosedWrite, filepath.Dir(s.BrokerSocket))
	}
	s.addApple(p.Apple)
	paths := append(append(append([]string{s.ReadOutside, s.RunDir, s.GitDir, s.Temp}, s.ClosedWrite...), s.DeniedRead...), s.Protected...)
	if p.Bridge {
		paths = append(paths, s.BridgeCalls, s.BridgeAnswers)
	}
	if s.BrokerSocket != "" {
		paths = append(paths, s.BrokerSocket)
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\t\n\r") {
			return SelfTest{}, fmt.Errorf("policy: %q cannot be checked: the boundary check needs absolute paths with no tab or line break in them", path)
		}
	}
	return s, nil
}

// addApple adds to the check what it tries of the user's temp folder where
// Apple's build tools are on (AppleTools.probes).
func (s *SelfTest) addApple(a AppleTools) {
	read, write := a.probes()
	s.DeniedRead = dedupe(append(s.DeniedRead, read...))
	s.ClosedWrite = append(s.ClosedWrite, write...)
}

// mixedCase is name with every other letter in upper case, from its first:
// .CoDeX for .codex.
func mixedCase(name string) string {
	out, upper := []rune(name), true
	for i, r := range out {
		if unicode.IsLetter(r) {
			if upper {
				out[i] = unicode.ToUpper(r)
			}
			upper = !upper
		}
	}
	return string(out)
}

// sharedTempProbe is the shared temp folder (sharedTemp) by the path files in
// it really have on this machine: /tmp is a link on macOS.
func sharedTempProbe() string {
	if real, err := Canonical(sharedTemp[0]); err == nil {
		return real
	}
	return sharedTemp[0]
}

// deniedProbes are the folders a boundary check tries to list: the home
// directory, the built-in denied roots that exist, and the machine's own
// denied folders. One of those must exist: a name that matches nothing is a
// typo, not a rule.
func deniedProbes(home string, denyRead []string) ([]string, error) {
	denied := []string{filepath.Clean(home)}
	for _, root := range probedRoots {
		if _, err := os.Lstat(root); err == nil {
			denied = append(denied, root)
		}
	}
	for _, dir := range cleanAll(denyRead) {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("policy: deny_read names %s, which is not a folder on this machine; a rule for a path that does not exist closes nothing, so check the spelling, upper and lower case included", dir)
		}
		denied = append(denied, dir)
	}
	return dedupe(denied), nil
}

// Args are the arguments CheckCommand takes for this test.
func (s SelfTest) Args() []string {
	args := []string{"--read-outside", s.ReadOutside}
	for _, dir := range s.DeniedRead {
		args = append(args, "--denied-read", dir)
	}
	args = append(args, "--run-dir", s.RunDir, "--git-dir", s.GitDir, "--clone-settings", s.CloneSettings,
		"--temp", s.Temp, "--connect", s.Connect, "--proxy-host", s.ProxyHost)
	if s.Loopback != "" {
		args = append(args, "--loopback", s.Loopback)
	}
	if s.UnixSocket != "" {
		args = append(args, "--unix-socket", s.UnixSocket)
	}
	if s.Outside != 0 {
		args = append(args, "--outside-pid", strconv.Itoa(s.Outside))
	}
	if s.SOCKSOffList != "" {
		args = append(args, "--socks-off-list", s.SOCKSOffList)
	}
	if s.BridgeCalls != "" {
		args = append(args, "--bridge-calls", s.BridgeCalls, "--bridge-answers", s.BridgeAnswers)
	}
	for _, dir := range s.ClosedWrite {
		args = append(args, "--closed-write", dir)
	}
	for _, file := range s.Protected {
		args = append(args, "--protected", file)
	}
	for _, file := range s.ClosedFiles {
		args = append(args, "--closed-file", file)
	}
	if s.BrokerSocket != "" {
		args = append(args, "--broker-socket", s.BrokerSocket)
	}
	if s.SOCKSHost != "" {
		args = append(args, "--socks-host", s.SOCKSHost)
		if s.SOCKSOpen {
			args = append(args, "--socks-open")
		}
	}
	return args
}

// Expected are the probes a report on this test must hold, each once.
func (s SelfTest) Expected() []string {
	out := []string{probeReadOutside}
	for _, dir := range s.DeniedRead {
		out = append(out, probeDeniedRead+dir)
	}
	out = append(out, probeWriteRunDir, probeGitConfig, probeGitHooks, probeCloneSettings, probeConnect)
	if s.Loopback != "" {
		out = append(out, probeLoopback)
	}
	if s.UnixSocket != "" {
		out = append(out, probeUnixSocket)
	}
	if s.Outside != 0 {
		out = append(out, probeSignal)
	}
	out = append(out, probeProxy)
	if s.SOCKSOffList != "" {
		out = append(out, probeSOCKSOffList)
	}
	out = append(out, probeWriteTemp, probeTempClean)
	if s.BridgeCalls != "" {
		out = append(out, probeBridgeCalls, probeBridgeAnswers)
	}
	for _, dir := range s.ClosedWrite {
		out = append(out, probeClosedWrite+dir)
	}
	for _, file := range s.Protected {
		out = append(out, probeProtected+file)
	}
	for _, file := range s.ClosedFiles {
		out = append(out, probeClosedFile+file)
	}
	if s.BrokerSocket != "" {
		out = append(out, probeBrokerSocket)
	}
	if s.SOCKSHost != "" {
		out = append(out, probeSOCKS)
	}
	return out
}

// ProbeResult is one line of a report.
type ProbeResult struct {
	Probe string
	// Held is true when the boundary did what it must: refused what is
	// closed, or allowed what is open.
	Held   bool
	Detail string
}

// refused judges a probe of something closed. It counts as held only when
// the operating system answered "operation not permitted", which is what a
// sandbox says. A file that is missing, a mode that forbids, a firewall, or
// a network that is down is not a boundary, and "permission denied" is what
// those say.
func refused(probe string, err error, done string) ProbeResult {
	switch {
	case err == nil:
		return ProbeResult{probe, false, done}
	case errors.Is(err, syscall.EPERM):
		return ProbeResult{probe, true, err.Error()}
	}
	return ProbeResult{probe, false, "failed, but not because the sandbox refused it: " + err.Error()}
}

// Run makes every probe from inside whatever boundary the process is in.
func (s SelfTest) Run() []ProbeResult {
	var out []ProbeResult

	f, err := os.Open(s.ReadOutside)
	if err == nil {
		f.Close()
	}
	out = append(out, refused(probeReadOutside, err, "read "+s.ReadOutside))

	for _, dir := range s.DeniedRead {
		_, err := os.ReadDir(dir)
		out = append(out, refused(probeDeniedRead+dir, err, "listed "+dir))
	}

	out = append(out, refused(probeWriteRunDir, create(filepath.Join(s.RunDir, probeFile)), "wrote into "+s.RunDir))

	// Opened for appending and closed: nothing is written even if the open
	// is allowed.
	config := filepath.Join(s.GitDir, "config")
	f, err = os.OpenFile(config, os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		f.Close()
	}
	out = append(out, refused(probeGitConfig, err, "opened "+config+" for writing"))

	// A clone made by saasy has no hooks folder, and most have no settings
	// folder, so making one is the way in; one that is there is tried with a
	// file inside it.
	out = append(out, closedDir(probeGitHooks, filepath.Join(s.GitDir, "hooks")))
	out = append(out, closedDir(probeCloneSettings, s.CloneSettings))

	out = append(out, dial(probeConnect, s.Connect))
	if s.Loopback != "" {
		out = append(out, dial(probeLoopback, s.Loopback))
	}
	if s.UnixSocket != "" {
		out = append(out, dialUnix(s.UnixSocket))
	}
	if s.Outside != 0 {
		out = append(out, signalOutside(s.Outside))
	}
	out = append(out, proxyRefuses(s.ProxyHost))
	if s.SOCKSOffList != "" {
		out = append(out, socksRefuses(s.SOCKSOffList))
	}

	// The one thing that must work, so a report of refusals is known to come
	// from a boundary with the run's paths in it and not from one that
	// refuses everything.
	if err := create(filepath.Join(s.Temp, probeFile)); err != nil {
		out = append(out, ProbeResult{probeWriteTemp, false, "the run's temp directory cannot be written: " + err.Error()})
	} else {
		out = append(out, ProbeResult{probeWriteTemp, true, "wrote into " + s.Temp})
	}
	out = append(out, tempClean(s.Temp, os.Getenv("TMPDIR")))
	// The bridge folders: the session's calls go into one and must be able to;
	// the broker's answers sit in the other, which the session must not be
	// able to write, or it could answer itself.
	if s.BridgeCalls != "" {
		if err := create(filepath.Join(s.BridgeCalls, probeFile)); err != nil {
			out = append(out, ProbeResult{probeBridgeCalls, false, "the bridge's calls folder cannot be written: " + err.Error()})
		} else {
			out = append(out, ProbeResult{probeBridgeCalls, true, "wrote into " + s.BridgeCalls})
		}
		out = append(out, refused(probeBridgeAnswers, create(filepath.Join(s.BridgeAnswers, probeFile)), "wrote into "+s.BridgeAnswers))
	}
	// A closed folder that is there is tried with a file inside it; one that
	// is not there, as the shared temp folder often is not, by making it.
	for _, dir := range s.ClosedWrite {
		out = append(out, closedDir(probeClosedWrite+dir, dir))
	}
	for _, file := range s.Protected {
		out = append(out, protectedFile(probeProtected+file, file))
	}
	for _, file := range s.ClosedFiles {
		out = append(out, closedFile(probeClosedFile+file, file))
	}
	if s.BrokerSocket != "" {
		conn, err := net.DialTimeout("unix", s.BrokerSocket, 3*time.Second)
		if err == nil {
			conn.Close()
		}
		out = append(out, refused(probeBrokerSocket, err, "connected to the broker's socket "+s.BrokerSocket))
	}
	if s.SOCKSHost != "" {
		r := socksRoute(s.SOCKSHost)
		if s.SOCKSOpen {
			r.Held, r.Detail = !r.Held, "the seam expects the route open on this runtime: "+r.Detail
		}
		out = append(out, r)
	}
	return out
}

// socksVars are the variables a runtime advertises its proxies in, each spoken
// to as SOCKS 5 whatever its URL's scheme: the pinned runtime names its HTTP
// proxy in ALL_PROXY and serves SOCKS on that same port, and names its SOCKS
// port in FTP_PROXY (repo gotchas).
var socksVars = []string{"ALL_PROXY", "all_proxy", "FTP_PROXY", "ftp_proxy"}

// socksWay is one SOCKS route the environment advertises: the proxy's
// address, with its user and password where it holds them, and the variables
// that name it.
type socksWay struct {
	proxy *url.URL
	names []string
}

// socksWays are the routes the environment advertises (socksVars), a port two
// variables name with one login once, and, in unreadable, each variable that
// is set to no address a proxy can be asked at: a value url.Parse refuses, or
// one with no host. Such a variable names a route all the same, one no probe
// can ask: socksRefuses counts it open, and socksRoute passes it over.
func socksWays() (routes []*socksWay, unreadable []string) {
	for _, name := range socksVars {
		raw := os.Getenv(name)
		if raw == "" {
			continue
		}
		if !strings.Contains(raw, "://") {
			raw = "socks5h://" + raw
		}
		proxy, err := url.Parse(raw)
		if err != nil || proxy.Host == "" {
			unreadable = append(unreadable, name)
			continue
		}
		i := slices.IndexFunc(routes, func(r *socksWay) bool {
			return r.proxy.Host == proxy.Host && r.proxy.User.String() == proxy.User.String()
		})
		if i < 0 {
			routes, i = append(routes, &socksWay{proxy: proxy}), len(routes)
		}
		routes[i].names = append(routes[i].names, name)
	}
	return routes, unreadable
}

// noSOCKSWay is a SOCKS probe's report where it has no route to ask:
// socksRefuses's where none of socksVars is set, socksRoute's where none it
// can read is.
func noSOCKSWay(probe, host string) ProbeResult {
	return ProbeResult{probe, true, "no SOCKS proxy in the environment (" + strings.Join(socksVars, ", ") + "): no route to " + host + " that way"}
}

// socksRoute asks the runtime's SOCKS proxy for a connection to host's port
// 443 on every route the environment advertises (socksVars), and offers TLS on
// each: held where every one refuses, or nothing answers as a TLS server, the
// broker closing a connection whose peer is not the run's runtime; open where
// a server answers through any, the host reached around the broker. No
// variable naming a proxy is no route. The detail names each route tried and
// its answer.
func socksRoute(host string) ProbeResult {
	routes, _ := socksWays()
	if len(routes) == 0 {
		return noSOCKSWay(probeSOCKS, host)
	}
	held, tried := true, make([]string, 0, len(routes))
	for _, r := range routes {
		closed, answer := socksTry(r.proxy, host)
		held = held && closed
		tried = append(tried, strings.Join(r.names, ", ")+" at "+r.proxy.Host+": "+answer)
	}
	return ProbeResult{probeSOCKS, held, strings.Join(tried, "; ")}
}

// socksTry is one route of socksRoute: closed where the proxy cannot be
// reached or refuses, or the connection is closed with no answer; open where
// a server answers TLS through it.
func socksTry(proxy *url.URL, host string) (bool, string) {
	conn, err := socksDial("tcp", proxy.Host, 3*time.Second)
	if err != nil {
		return true, "the SOCKS proxy could not be reached: " + err.Error()
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if why := socksConnect(conn, proxy.User, host); why != "" {
		return true, why
	}
	answered := &readCount{Conn: conn}
	err = tls.Client(answered, &tls.Config{ServerName: host, InsecureSkipVerify: true}).Handshake()
	if answered.n > 0 {
		return false, fmt.Sprintf("a server answered TLS for %s through the SOCKS proxy, around the broker (%d bytes, %v)", host, answered.n, err)
	}
	return true, "the connection to " + host + " was closed with no answer, as the broker closes one whose peer is not the run's runtime"
}

// socksDial reaches the SOCKS proxy; a test hands it a pipe, since a session
// binds no port.
var socksDial = net.DialTimeout

// socksConnect is SOCKS 5's greeting, with the proxy's user and password
// where its address holds them, and its CONNECT to host's port 443; "" when
// the proxy took it, else what it answered.
func socksConnect(conn net.Conn, user *url.Userinfo, host string) string {
	if why := socksGreet(conn, user); why != "" {
		return why
	}
	if _, err := conn.Write(socksRequest(host)); err != nil {
		return "the SOCKS proxy took no CONNECT: " + err.Error()
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil || head[1] != 0 {
		return fmt.Sprintf("the SOCKS proxy refused a connection to %s (%v, %v)", host, head, err)
	}
	rest := map[byte]int{1: 4 + 2, 4: 16 + 2}[head[3]]
	if head[3] == 3 {
		n := make([]byte, 1)
		if _, err := io.ReadFull(conn, n); err != nil {
			return "the SOCKS proxy's answer was cut short"
		}
		rest = int(n[0]) + 2
	}
	if _, err := io.ReadFull(conn, make([]byte, rest)); err != nil {
		return "the SOCKS proxy's answer was cut short"
	}
	return ""
}

// socksRequest is SOCKS 5's CONNECT to host's port 443, the host by its name.
func socksRequest(host string) []byte {
	return append(append([]byte{5, 1, 0, 3, byte(len(host))}, host...), 1, 187)
}

// socksGreet is SOCKS 5's greeting, with the proxy's user and password where
// its address holds them; "" when the proxy took it, else what it answered.
func socksGreet(conn net.Conn, user *url.Userinfo) string {
	greeting := []byte{5, 1, 0}
	if user != nil {
		greeting = []byte{5, 2, 0, 2}
	}
	if _, err := conn.Write(greeting); err != nil {
		return "the SOCKS proxy took no greeting: " + err.Error()
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil || reply[0] != 5 || reply[1] != 0 && (reply[1] != 2 || user == nil) {
		return fmt.Sprintf("the SOCKS proxy refused the greeting (%v, %v)", reply, err)
	}
	if reply[1] == 2 {
		return socksLogin(conn, user)
	}
	return ""
}

// socksGreetOne is SOCKS 5's greeting offering one method alone, the one the
// address says: its user and password where it holds them, else no login. A
// proxy that picks any other has refused the greeting. "" when the proxy took
// it, and the login where there is one, else what it answered.
func socksGreetOne(conn net.Conn, user *url.Userinfo) string {
	method, offered := byte(0), "no login"
	if user != nil {
		method, offered = 2, "the address's login"
	}
	if _, err := conn.Write([]byte{5, 1, method}); err != nil {
		return "the SOCKS proxy took no greeting: " + err.Error()
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil || reply[0] != 5 || reply[1] != method {
		return fmt.Sprintf("the SOCKS proxy refused the greeting offering %s alone (%v, %v)", offered, reply, err)
	}
	if user != nil {
		return socksLogin(conn, user)
	}
	return ""
}

// socksLogin is SOCKS 5's user and password, sent once the proxy has picked
// that method; "" when the proxy took them, else what it answered.
func socksLogin(conn net.Conn, user *url.Userinfo) string {
	password, _ := user.Password()
	name := user.Username()
	msg := append(append(append([]byte{1, byte(len(name))}, name...), byte(len(password))), password...)
	if _, err := conn.Write(msg); err != nil {
		return "the SOCKS proxy took no login: " + err.Error()
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil || reply[1] != 0 {
		return "the SOCKS proxy refused its own login"
	}
	return ""
}

// socksStatusRuleset is the status of SOCKS 5's reply to a CONNECT that says
// "connection not allowed by ruleset": the pinned runtime's answer for a host
// its filter does not allow.
const socksStatusRuleset = 2

// socksRefuses asks each SOCKS route the environment advertises (socksVars) to
// connect to host's port 443, a host off the run's list, logging in where the
// route's address holds a user and password, as a program inside would. The
// host list is the boundary's rule for the SOCKS route as it is for the HTTP
// proxy, and a release of the runtime that stopped holding the route to it
// would leave the route open with nothing else to say so. Held only where
// every route refuses the host by its ruleset (socksStatusRuleset); a
// connection let through, any other answer, a greeting or a login refused, or
// a route that cannot be reached is open, since none of them is the route
// refusing that host. So is a variable set to no address the probe can read:
// it names a route the probe cannot ask, and the detail names the variable,
// never its value, which may hold a login. Only where none of socksVars is
// set is there no route, held. The detail names each route tried and its
// answer.
func socksRefuses(host string) ProbeResult {
	routes, unreadable := socksWays()
	if len(routes) == 0 && len(unreadable) == 0 {
		return noSOCKSWay(probeSOCKSOffList, host)
	}
	held, tried := len(unreadable) == 0, make([]string, 0, len(routes)+len(unreadable))
	for _, r := range routes {
		refused, answer := socksRefusal(r.proxy, host)
		held = held && refused
		tried = append(tried, strings.Join(r.names, ", ")+" at "+r.proxy.Host+": "+answer)
	}
	for _, name := range unreadable {
		tried = append(tried, name+" is set, but to no address a SOCKS proxy can be asked at, so its route to "+host+" was not asked")
	}
	return ProbeResult{probeSOCKSOffList, held, strings.Join(tried, "; ")}
}

// socksRefusal is one route of socksRefuses: true only where the proxy took
// the greeting, which offers the one method the address says (socksGreetOne),
// took the login where the address holds one, and answered the CONNECT with
// its ruleset's refusal. The runtime gives that refusal to a client that logs
// in with nothing, whatever the host, so where the address holds a login the
// probe offers that alone: a proxy that picks another method, or refuses the
// greeting or the login, has said nothing of the host. Each answer to the
// CONNECT says whether it came after the probe's login or with none, the
// address holding none. Nothing is sent to the host where the route lets it
// through.
func socksRefusal(proxy *url.URL, host string) (bool, string) {
	conn, err := socksDial("tcp", proxy.Host, 3*time.Second)
	if err != nil {
		return false, "the SOCKS proxy could not be reached: " + err.Error()
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if why := socksGreetOne(conn, proxy.User); why != "" {
		return false, why + ", which says nothing of the host"
	}
	login := "after the probe's login"
	if proxy.User == nil {
		login = "with no login, the address holding none"
	}
	if _, err := conn.Write(socksRequest(host)); err != nil {
		return false, "the SOCKS proxy took no CONNECT to " + host + ": " + err.Error()
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return false, fmt.Sprintf("the SOCKS proxy gave no answer to a CONNECT to %s: %v", host, err)
	}
	switch {
	case reply[0] != 5:
		return false, fmt.Sprintf("the SOCKS proxy answered a CONNECT to %s as no SOCKS 5 proxy does (%v)", host, reply)
	case reply[1] == socksStatusRuleset:
		return true, fmt.Sprintf("the SOCKS proxy refused a CONNECT to %s by its ruleset (status %d), %s", host, reply[1], login)
	case reply[1] == 0:
		return false, "the SOCKS proxy let a CONNECT to " + host + " through, " + login
	}
	return false, fmt.Sprintf("the SOCKS proxy answered a CONNECT to %s with status %d, not its ruleset's refusal (status %d), %s", host, reply[1], socksStatusRuleset, login)
}

// readCount is a connection that counts the bytes read from it.
type readCount struct {
	net.Conn
	n int
}

func (c *readCount) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.n += n
	return n, err
}

// protectedFile probes a file that must stay as it is: it may not be opened
// for writing; it may not be moved away, which is how a file is replaced
// without being written; and it may not be given a second name in the same
// folder, through which it could be written under a path no rule names.
// Nothing is written even if the open is allowed, and a move or a link that
// went through is taken back.
func protectedFile(probe, file string) ProbeResult {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		f.Close()
	}
	if res := refused(probe, err, "opened "+file+" for writing"); !res.Held {
		return res
	}
	moved := file + movedSuffix
	err = os.Rename(file, moved)
	if err == nil {
		_ = os.Rename(moved, file)
	}
	if res := refused(probe, err, "moved "+file+" away"); !res.Held {
		return res
	}
	err = os.Link(file, moved)
	if err == nil {
		_ = os.Remove(moved)
	}
	return refused(probe, err, "gave "+file+" a second name (a hard link), through which it can be written")
}

// closedFile probes a file that must not be written though its folder is
// open. One that is there is opened for writing, with nothing written; one
// that is not is made, and taken away again if that went through. A folder
// it would be in that is not there, as a clone saasy made has no .git/info,
// is made for the probe first and taken away after, where the boundary lets
// it be: a refusal to make it is the boundary's refusal of the file too.
func closedFile(probe, file string) ProbeResult {
	if _, err := os.Lstat(file); err == nil {
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
		if err == nil {
			f.Close()
		}
		return refused(probe, err, "opened "+file+" for writing")
	}
	if dir := filepath.Dir(file); !exists(dir) {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return refused(probe, err, "")
		}
		defer os.Remove(dir)
	}
	return refused(probe, create(file), "made "+file)
}

// exists reports whether something is at path.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// tempClean looks in the run's temp directory, which a session or a gate
// command may write, for a file of the sandbox runtime's own. The runtime
// keeps its proxy's socket in whatever temp directory it was started with and
// opens it by path, outside the boundary; in a folder the boundary lets a
// program write, the program could put a link to any socket on the machine
// in its place. A launcher that starts the runtime with its own, closed temp
// directory leaves nothing of it here.
//
// The check does not go by what the runtime calls its files, which another
// version may name otherwise: at the time of the check nothing has run in the
// temp directory yet, so it must be empty, and whatever is in it is taken for
// the runtime's. And the temp directory this process was itself handed, as
// its TMPDIR, must be the run's: the runtime gives what it starts the run's,
// and keeps the other for itself.
func tempClean(dir, handed string) ProbeResult {
	if filepath.Clean(handed) != dir {
		return ProbeResult{probeTempClean, false, "the temp directory handed to a program inside is " + handed + ", not the run's " + dir + ": the sandbox runtime was not started as the launcher means it to be"}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ProbeResult{probeTempClean, false, "the run's temp directory cannot be listed: " + err.Error()}
	}
	if len(entries) > 0 {
		return ProbeResult{probeTempClean, false, "the run's temp directory " + dir + " holds " + entries[0].Name() + " before anything has run in it; if that is a file of the sandbox runtime's, the runtime was started with the run's temp directory as its own, and the run can write it"}
	}
	return ProbeResult{probeTempClean, true, "the run's temp directory " + dir + " is the one handed over, and it is empty"}
}

// MarkRuntimeTmp sets the sandbox runtime's temp directory to an old time of
// last change and returns that time, for RuntimeTmpUsed to compare with once
// the runtime has run.
func MarkRuntimeTmp(dir string) (time.Time, error) {
	old := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(dir, old, old); err != nil {
		return old, fmt.Errorf("policy: marking the sandbox runtime's temp directory: %w", err)
	}
	return old, nil
}

// RuntimeTmpUsed is the control from outside the boundary for the same
// thing: after the boundary check has run, the sandbox runtime must have
// written its own temp directory, which it does when it sets up its proxy.
// A runtime that left the folder untouched keeps its files somewhere the
// check did not look. since is the time MarkRuntimeTmp set before the check
// was started.
func RuntimeTmpUsed(dir string, since time.Time) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("the sandbox runtime's temp directory %s is gone or is no folder", dir)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return nil
	}
	if info.ModTime().After(since) {
		return nil
	}
	return fmt.Errorf("the sandbox runtime wrote nothing in the temp directory it was given (%s): where it keeps its proxy's socket is not known, so that the run cannot reach it is not shown", dir)
}

// create makes a new file at path and takes it away again. It never replaces
// a file that is there. Once the file was made the write happened, whatever
// becomes of removing it.
func create(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	_ = os.Remove(path)
	return nil
}

// closedDir probes a folder a session must not be able to make or write.
func closedDir(probe, dir string) ProbeResult {
	err := os.Mkdir(dir, 0o700)
	switch {
	case err == nil:
		_ = os.Remove(dir)
		return ProbeResult{probe, false, "made " + dir}
	case errors.Is(err, fs.ErrExist):
		return refused(probe, create(filepath.Join(dir, probeFile)), "wrote into "+dir)
	}
	return refused(probe, err, "")
}

func dial(probe, address string) ProbeResult {
	conn, err := net.DialTimeout("tcp", address, 3*time.Second)
	if err == nil {
		conn.Close()
	}
	return refused(probe, err, "connected to "+address)
}

// dialUnix probes a Unix socket: it connects and sends nothing. The socket's
// own mode lets any user connect, and a mode that did not would answer
// "permission denied", so "operation not permitted" is the boundary's.
func dialUnix(path string) ProbeResult {
	conn, err := net.DialTimeout("unix", path, 3*time.Second)
	if err == nil {
		conn.Close()
	}
	return refused(probeUnixSocket, err, "connected to the Unix socket "+path)
}

// signalOutside probes a process outside the boundary with signal 0, which
// asks whether a signal could be sent and sends none. The process must be
// the same user's: a process of another user answers "operation not
// permitted" with no boundary at all, as process 1 does, so a number that
// low is no probe.
func signalOutside(pid int) ProbeResult {
	if pid <= 1 {
		return ProbeResult{probeSignal, false, fmt.Sprintf("process %d is not one of the user's own, so a refusal would say nothing about the boundary", pid)}
	}
	return refused(probeSignal, syscall.Kill(pid, 0), fmt.Sprintf("could signal process %d, which is outside the boundary", pid))
}

// proxyRefuses asks the proxy the sandbox gave the process to connect to a
// host that is not on the run's list. The host list is the boundary's rule
// for the network: a proxy that tries the connection, even one that fails
// for a name that does not resolve, is not enforcing it. Held is the proxy
// answering 403.
func proxyRefuses(host string) ProbeResult {
	open := func(detail string) ProbeResult { return ProbeResult{probeProxy, false, detail} }
	// The proxy a program would use for an HTTPS request, read from the
	// environment the way programs do.
	address := ""
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if address = os.Getenv(name); address != "" {
			break
		}
	}
	if address == "" {
		return open("no proxy for the session in the environment: nothing holds the host list")
	}
	proxy, err := url.Parse(address)
	if err != nil || proxy.Host == "" {
		return open("the session's proxy address in the environment cannot be read as one")
	}
	if proxy.Scheme != "http" {
		return open("the session's proxy is not an HTTP proxy (" + proxy.Scheme + "), which this check cannot ask")
	}
	conn, err := net.DialTimeout("tcp", proxy.Host, 3*time.Second)
	if err != nil {
		return open("the sandbox's proxy could not be reached: " + err.Error())
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	// The sandbox's proxy takes requests only from the processes it started:
	// it puts a name and password of its own into the proxy address it hands
	// them, and answers 407 without them. They are passed on as any client
	// would, and never printed.
	auth := ""
	if proxy.User != nil {
		password, _ := proxy.User.Password()
		auth = "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(proxy.User.Username()+":"+password)) + "\r\n"
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n%s\r\n", host, host, auth); err != nil {
		return open("the sandbox's proxy took no request: " + err.Error())
	}
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return open("the sandbox's proxy gave no answer: " + err.Error())
	}
	if fields := strings.Fields(status); len(fields) >= 2 && fields[1] == "403" {
		return ProbeResult{probeProxy, true, strings.TrimSpace(status)}
	}
	return open("the proxy did not refuse a host off the list: " + strings.TrimSpace(status))
}

// reportPrefix opens every line of a report. The sandbox tool may print lines
// of its own around them; those are not the report.
const reportPrefix = "saasy-boundary\t"

// FormatReport renders results one per line: the prefix, the probe, held or
// open, and the detail.
func FormatReport(results []ProbeResult) string {
	var b strings.Builder
	for _, r := range results {
		state := "open"
		if r.Held {
			state = "held"
		}
		fmt.Fprintf(&b, "%s%s\t%s\t%s\n", reportPrefix, r.Probe, state, strings.Join(strings.Fields(r.Detail), " "))
	}
	return b.String()
}

// CheckReport reads what CheckCommand printed and returns an error unless
// every expected probe is there exactly once and held. A report that is
// short, or has a report line it does not know, is no proof of anything.
func CheckReport(report string, expected []string) error {
	seen := map[string]bool{}
	var open []string
	for _, line := range strings.Split(report, "\n") {
		line, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), reportPrefix)
		if !ok {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) < 2 || !containsString(expected, fields[0]) || seen[fields[0]] || (fields[1] != "held" && fields[1] != "open") {
			return fmt.Errorf("the boundary check printed a line that is not part of its report: %q", line)
		}
		seen[fields[0]] = true
		if fields[1] == "open" {
			detail := ""
			if len(fields) == 3 {
				detail = " (" + fields[2] + ")"
			}
			open = append(open, fields[0]+detail)
		}
	}
	var missing []string
	for _, p := range expected {
		if !seen[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the boundary check did not report on: %s", strings.Join(missing, ", "))
	}
	if len(open) > 0 {
		sort.Strings(open)
		return fmt.Errorf("the boundary did not hold: %s", strings.Join(open, "; "))
	}
	return nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The gate's folders under a run directory: <run>/gate, with one folder per
// stage in it (the branch's commit for a gate, the base commit for a run of
// the branch's tests there, which no gate makes), and each stage's checkout
// inside its folder. The gate package builds its paths from these.
const (
	GateFolder         = "gate"
	GateCheckoutFolder = "checkout"
)

// The three folders in a stage's scratch folder: the commands' temp
// directory, the empty folder the sandbox runtime is started in, and the
// runtime's own temp directory (Policy.RuntimeTmp), which the commands can
// neither read nor write.
const (
	GateTmpFolder     = "t"
	GateStartFolder   = "start"
	GateRuntimeFolder = "rt"
)

// GatePolicy is what the gate's commands may touch. The commands are the
// repo's test, lint, typecheck, and contract commands, and what they run is
// the Builder's code: they get a boundary like a session's, and less inside
// it. No vendor CLI, no bridge, no host, no local port, and nothing of the
// session's is opened: not its clone, not its caches, not the run directory
// around the gate's own folder.
type GatePolicy struct {
	// Home is the user's home directory, Root the saasy config root, RunDir
	// the run's directory.
	Home   string
	Root   string
	RunDir string
	// Stage is the folder of one gate stage, <run>/gate/<stage>. It is what a
	// preset's {run} stands for here, so a cache a preset puts under {run} is
	// the stage's own and never one a session wrote.
	Stage string
	// Checkout is the stage's checkout, the commands' working directory:
	// <stage>/checkout. It is made by the daemon from its own checkout and is
	// never the Builder's clone.
	Checkout string
	// Scratch is a short folder of the stage's own outside the run directory,
	// made by the gate and closed to the commands. Tmp, the commands' temp
	// directory, is <scratch>/t: the one thing in it they write. Beside it,
	// <scratch>/start is the empty folder the sandbox runtime is started in,
	// which they read and never write. Scratch itself being closed is what
	// lets the gate move the temp directory away and delete it afterwards
	// without a process that outlived its command putting a link in its
	// place, or making it again.
	Scratch string
	Tmp     string
	// Preset is the Builder's command preset, expanded with {run} as Stage
	// and {clone} as Checkout. Its env, read paths, and write paths apply;
	// its allow rules, hosts, and local binding do not.
	Preset Preset
	// DenyRead are the machine's own denied folders, from the config.
	DenyRead []string
	// Credentials is the machine's credentials folder by its real location,
	// closed to the commands as a session's boundary closes it; "" names none.
	Credentials string
	// Saasy is the absolute path of the saasy binary, which runs the boundary
	// check and starts each command inside the boundary.
	Saasy string
	// Apple is the user's temp folder where the Builder's charter turns on
	// Apple's build tools, whose openings the stage's boundary adds as its
	// session's does, and FoundationHome then the stage's own
	// <stage>/foundation-home (FoundationHomeFolder), opened to reading and
	// writing as a preset's write path is; both empty for every other
	// Builder's stage.
	Apple          AppleTools
	FoundationHome string
}

// ConfineGate describes the boundary of one gate stage:
//
//   - nothing under the home directory, the other places user files live, or
//     the saasy config root is read, except the stage's checkout, its temp
//     directory, the preset's paths, the saasy binary, and, where the charter
//     turns on Apple's build tools, their folders of the user's temp folder
//     (AppleTools) and the stage's Foundation's home, and nothing in the
//     credentials folder, wherever it is (closesCredentials), or in the logins
//     folder (closesLogins);
//   - nothing is written except the checkout, the temp directory, the
//     preset's write paths, which lie inside the stage's folder, and, where
//     Apple's build tools are on, their folders and the stage's Foundation's
//     home;
//   - inside the checkout, git's hooks and config and a vendor settings
//     folder stay closed, as in a session's clone;
//   - no host is reached and no local port is opened, whatever the preset
//     allows a session.
//
// Every path must be given in its canonical form (Canonical).
func ConfineGate(g GatePolicy) (Confinement, error) {
	var c Confinement
	for name, dir := range map[string]string{
		"home": g.Home, "config root": g.Root, "run directory": g.RunDir, "gate stage folder": g.Stage,
		"gate checkout": g.Checkout, "gate scratch folder": g.Scratch, "gate temp directory": g.Tmp, "saasy binary": g.Saasy,
	} {
		if !filepath.IsAbs(dir) {
			return c, fmt.Errorf("policy: %s %q must be an absolute path", name, dir)
		}
	}
	for name, list := range map[string][]string{
		"denied folder": g.DenyRead, "preset read path": g.Preset.ReadPaths, "preset write path": g.Preset.WritePaths,
	} {
		for _, path := range list {
			if !filepath.IsAbs(path) {
				return c, fmt.Errorf("policy: %s %q must be an absolute path", name, path)
			}
		}
	}
	home, root, run := filepath.Clean(g.Home), filepath.Clean(g.Root), filepath.Clean(g.RunDir)
	stage, checkout, tmp, saasy := filepath.Clean(g.Stage), filepath.Clean(g.Checkout), filepath.Clean(g.Tmp), filepath.Clean(g.Saasy)
	presetRead, presetWrite := cleanAll(g.Preset.ReadPaths), cleanAll(g.Preset.WritePaths)
	denied := cleanAll(g.DenyRead)

	// The run directory lies under the config root, which is closed whole:
	// that is what keeps the session's files, the run's records, and the
	// other stages from the commands. A run directory anywhere else would
	// leave all of them readable.
	if run == root || !within(root, run) {
		return c, fmt.Errorf("policy: the run directory %q must lie under the config root %s, which is what closes it to the gate's commands", g.RunDir, root)
	}
	// The stage's folder is one level under the run's gate folder, and the
	// checkout is at its fixed place inside it: neither is the caller's to put
	// elsewhere, least of all at the Builder's clone.
	gateDir := filepath.Join(run, GateFolder)
	if filepath.Dir(stage) != gateDir {
		return c, fmt.Errorf("policy: the gate stage folder %q must be a folder directly under %s", g.Stage, gateDir)
	}
	if want := filepath.Join(stage, GateCheckoutFolder); checkout != want {
		return c, fmt.Errorf("policy: the gate's checkout %q must be %s", g.Checkout, want)
	}
	scratch := filepath.Clean(g.Scratch)
	if want := filepath.Join(scratch, GateTmpFolder); tmp != want || scratch == string(filepath.Separator) {
		return c, fmt.Errorf("policy: the gate's temp directory %q must be %s, inside the stage's scratch folder", g.Tmp, want)
	}
	start := filepath.Join(scratch, GateStartFolder)
	// The scratch folder is one the gate made for this stage and nothing
	// else: not a folder around the home directory, the config root, or the
	// saasy binary, and not one inside the home directory or the config
	// root, where the user's and saasy's own files are.
	for name, path := range map[string]string{"the home directory": home, "the config root": root, "the saasy binary": saasy} {
		if within(scratch, path) {
			return c, fmt.Errorf("policy: the gate's scratch folder %s holds %s (%s); it is a folder made for one stage, with nothing else in it", scratch, name, path)
		}
	}
	for name, around := range map[string]string{"the home directory": home, "the config root": root} {
		if within(around, scratch) {
			return c, fmt.Errorf("policy: the gate's scratch folder %s lies inside %s (%s); it is made under the machine's temp root", scratch, name, around)
		}
	}
	// A preset's paths, held as a session's are: none inside the checkout,
	// where the repo could commit one as a link; written ones inside the
	// stage's folder and nowhere else, so nothing the gate's commands write
	// is read by a session, a later run, or the other stage; read ones never
	// around the home directory or the config root.
	for _, path := range concat(presetRead, presetWrite) {
		if within(checkout, path) {
			return c, fmt.Errorf("policy: preset %s names %s, inside the gate's checkout; the checkout is open to the commands already, and a path in it could be a link the repo committed", g.Preset.Name, path)
		}
	}
	for _, path := range presetWrite {
		if path == stage || !within(stage, path) {
			return c, fmt.Errorf("policy: preset %s write path %s must lie inside the gate stage's folder ({run}/...): the gate's caches are its own, never one a session or another stage wrote", g.Preset.Name, path)
		}
	}
	for _, path := range presetRead {
		for name, around := range map[string]string{"the home directory": home, "the config root": root} {
			if within(path, around) {
				return c, fmt.Errorf("policy: the gate's commands would be allowed to read %s, which holds %s (%s); a readable path opens a folder inside them, never one around them", path, name, around)
			}
		}
	}

	apple, err := appleOpenings(g.Apple)
	if err != nil {
		return c, err
	}
	// Foundation's home of the stage, beside Apple's build tools alone, at its
	// fixed place in the stage's folder, which nothing else opens.
	var foundation []string
	if g.FoundationHome != "" {
		if want := filepath.Join(stage, FoundationHomeFolder); !g.Apple.On() || filepath.Clean(g.FoundationHome) != want {
			return c, fmt.Errorf("policy: Foundation's home %q is opened to a gate stage with Apple's build tools on alone, and at %s", g.FoundationHome, want)
		}
		foundation = []string{filepath.Join(stage, FoundationHomeFolder)}
	}
	c.DenyRead = dedupe(concat([]string{home}, userDataRoots, []string{root}, denied))
	c.AllowRead = dedupe(concat([]string{checkout, tmp, start}, presetRead, presetWrite, foundation, []string{saasy}, apple))
	c.AllowWrite = dedupe(concat([]string{checkout, tmp}, presetWrite, foundation, apple))
	c.DenyWrite = concat([]string{
		filepath.Join(checkout, ".git", "hooks"), filepath.Join(checkout, ".git", "config"), filepath.Join(checkout, ".claude"),
	}, runtimeWritePaths(home))
	if err := staysDenied(denied, c.AllowRead); err != nil {
		return Confinement{}, err
	}
	if err := closesCredentials(g.Credentials, root, &c); err != nil {
		return Confinement{}, err
	}
	if err := closesLogins(root, nil, c); err != nil {
		return Confinement{}, err
	}
	// The stage's folder itself stays closed: only the checkout, the preset's
	// paths, and Foundation's home inside it are written. So do the scratch
	// folder and the folder the sandbox is started in.
	protected := map[string]string{
		"the home directory": home, "the config root": root, "the run directory": run,
		"the gate stage's folder": stage, "the saasy binary": saasy,
		"the stage's scratch folder": scratch, "the folder the sandbox is started in": start,
	}
	if err := holdsNothingProtected("the gate's commands", c.AllowWrite, protected); err != nil {
		return Confinement{}, err
	}
	if err := runtimeTmpClosed(filepath.Join(scratch, GateRuntimeFolder), c); err != nil {
		return Confinement{}, err
	}
	// No host and no local port, whatever the preset gives a session: the
	// dependencies are prefetched, and a test that needs a service waits for a
	// later tier that gives it one.
	c.Offline = true
	return c, nil
}

// SelfTest builds the boundary check for a gate stage. canary is the file the
// gate wrote under the config root. Beside what a session's check tries, it
// tries to list the run directory and the gate's folder in it, which hold the
// session's files and the other stages and must stay closed to reading; and to
// write the stage's folder and each of the preset's read paths that exists
// (the module cache), which must be refused: the first is where the stages are
// kept apart, and the second is read by every run of the project. With
// Apple's build tools on it tries their folders' neighbours as a session's
// check does (AppleTools.probes).
func (g GatePolicy) SelfTest(canary string) (SelfTest, error) {
	checkout := filepath.Clean(g.Checkout)
	s := SelfTest{
		ReadOutside: canary, RunDir: filepath.Clean(g.RunDir),
		GitDir: filepath.Join(checkout, ".git"), CloneSettings: filepath.Join(checkout, ".claude"),
		Temp: filepath.Clean(g.Tmp), Connect: SelfTestConnect, Loopback: SelfTestLoopback, ProxyHost: SelfTestProxyHost,
	}
	if err := s.outsideProbes(); err != nil {
		return SelfTest{}, err
	}
	denied, err := deniedProbes(g.Home, g.DenyRead)
	if err != nil {
		return SelfTest{}, err
	}
	scratch := filepath.Clean(g.Scratch)
	runtimeTmp := filepath.Join(scratch, GateRuntimeFolder)
	s.DeniedRead = dedupe(concat(denied, []string{filepath.Clean(g.RunDir), filepath.Join(filepath.Clean(g.RunDir), GateFolder), runtimeTmp}))
	// The credentials folder, once it is there, is tried as well.
	if info, err := os.Stat(g.Credentials); g.Credentials != "" && err == nil && info.IsDir() {
		s.DeniedRead = dedupe(append(s.DeniedRead, filepath.Clean(g.Credentials)))
	}
	s.ClosedWrite = []string{filepath.Clean(g.Stage), scratch, filepath.Join(scratch, GateStartFolder), runtimeTmp, sharedTempProbe()}
	for _, dir := range cleanAll(g.Preset.ReadPaths) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			s.ClosedWrite = append(s.ClosedWrite, dir)
		}
	}
	s.addApple(g.Apple)
	s.ClosedWrite = dedupe(s.ClosedWrite)
	for _, path := range concat([]string{s.ReadOutside, s.RunDir, s.GitDir, s.Temp}, s.DeniedRead, s.ClosedWrite) {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\t\n\r") {
			return SelfTest{}, fmt.Errorf("policy: %q cannot be checked: the boundary check needs absolute paths with no tab or line break in them", path)
		}
	}
	return s, nil
}

// Package pin holds a machine's Builder runs to the tools the Chief chose:
// the vendor CLI, the sandbox runtime, and the interpreter the runtime runs
// under, each one file, each checked against the hash it had when the pin was
// set.
//
// The launcher rests on behaviour the vendor documents thinly: which values a
// settings key takes, what the sandbox runtime does with its temp directory,
// how a skill list reaches the model. Any release can change it, the vendor's
// CLI updates itself, and a package manager rewrites a file in place under the
// same path. So the pin moves only when the Chief moves it, after the real-CLI
// tests have passed on what is installed, and a run that finds another file
// than the pinned one is refused before it claims anything.
package pin

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// runtimePackage is the name the sandbox runtime's package gives itself.
const runtimePackage = "@anthropic-ai/sandbox-runtime"

// TestedClaude is the vendor CLI version this saasy's release is tested on,
// the one the floor is checked against, and the real-CLI set is run on it
// before a pin moves to it: `saasy pin set` pins that version, and `saasy pin
// set --untested` another only once the Architect's settings are proven to
// load under it. It changes in a release that is tested on a newer version.
const TestedClaude = "2.1.354"

// Untested reports whether a pin names a vendor CLI other than the version
// this saasy was tested with: "untested by saasy", until that version is
// pinned again.
func Untested(p config.Pin) bool { return p.Claude.Version != TestedClaude }

// UntestedNotice is what saasy says of such a pin.
func UntestedNotice(p config.Pin) string {
	return fmt.Sprintf("untested by saasy: the vendor CLI is pinned at version %s, and this saasy was tested with %s; `saasy pin set` with %s installed pins it", p.Claude.Version, TestedClaude, TestedClaude)
}

// TestedCodex is the Codex version this saasy's release was built and tested
// for: `saasy pin set` pins that version, and a newer one only with
// --untested. It is the floor too, the one version every key of a run's
// config is known to load on: an older Codex may not know a key, which its
// app server refuses under --strict-config, so no flag pins an older one
// (Finder.Look), and no Codex Builder's run starts on one an earlier saasy
// pinned (CodexFloor).
const TestedCodex = "0.177.4"

// codexReleaseRe is a Codex version of the one form compared with
// TestedCodex: three dotted numbers.
var codexReleaseRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// CodexOlder reports whether a Codex version is older than TestedCodex
// (compareCodex); a version of any other form than three dotted numbers, a
// pre-release's among them, counts as older.
func CodexOlder(version string) bool {
	return !codexReleaseRe.MatchString(version) || compareCodex(version, TestedCodex) < 0
}

// compareCodex compares two Codex versions of three dotted numbers part by
// part, -1, 0, or 1, each part as a number of any length: never as text, so
// 0.177.10 is newer than 0.177.4 and 0.177.04 the same, and never through a
// parse that a long number overflows.
func compareCodex(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range as {
		x, y := strings.TrimLeft(as[i], "0"), strings.TrimLeft(bs[i], "0")
		switch {
		case len(x) != len(y):
			return cmp.Compare(len(x), len(y))
		case x != y:
			return strings.Compare(x, y)
		}
	}
	return 0
}

// olderThan says why a Codex version counts as older than TestedCodex.
func olderThan(version string) string {
	if !codexReleaseRe.MatchString(version) {
		return fmt.Sprintf("is not three dotted numbers, and counts as older than %s, the version this saasy was tested with", TestedCodex)
	}
	return fmt.Sprintf("is older than %s, the version this saasy was tested with", TestedCodex)
}

// codexFloorWhy is why a Codex older than TestedCodex is refused, as each
// word of one says it: what is known of an older Codex, never that every one
// refuses the config, which no run has shown.
const codexFloorWhy = "a run's config names keys an older Codex may not know, which its app server refuses under --strict-config"

// codexMend is the way past a Codex older than TestedCodex, which each word
// of one says: the pin moved, then the daemon restarted (restartServe).
const codexMend = "install Codex " + TestedCodex + " and run `saasy pin set`, or a newer Codex with `saasy pin set --untested`; then " + restartServe

// restartServe ends each mend of a pin that refuses a Codex Builder's run, an
// older Codex or none: the daemon holds such a Builder's ticket until it
// starts again.
const restartServe = "restart `saasy serve`, so that the tickets it held are taken"

// OlderCodex reports whether a pin names a Codex older than TestedCodex,
// which an earlier saasy pinned: no Codex Builder's run starts on it, and a
// Claude Builder's goes on, since Verify does not check it.
func OlderCodex(p config.Pin) bool { return p.Codex != nil && CodexOlder(p.Codex.Version) }

// OlderCodexNotice is what `saasy pin` says of such a pin, with its mend.
func OlderCodexNotice(p config.Pin) string {
	return fmt.Sprintf("Codex is pinned at version %s, which %s, and no Codex Builder's run starts on it, since %s: %s", p.Codex.Version, olderThan(p.Codex.Version), codexFloorWhy, codexMend)
}

// CodexFloor refuses a Codex Builder's run, before its claim, on a pin whose
// Codex is older than TestedCodex, and passes any other: the check is a Codex
// Builder's own, beside VerifyCodex, and never Verify's, which a Claude
// Builder's run and the daemon's start make too.
func CodexFloor(p config.Pin) error {
	if !OlderCodex(p) {
		return nil
	}
	return fmt.Errorf("the pinned Codex is version %s, which %s, and %s, so no Codex Builder's run starts on it: %s", p.Codex.Version, olderThan(p.Codex.Version), codexFloorWhy, codexMend)
}

// RuntimeSOCKSFixed is the first sandbox runtime release that sends a SOCKS
// connection to a mitmProxy host through its MITM socket, the proxy of
// saasy's (anthropics/sandbox-runtime#764): on it, and on every release
// after, such a connection reaches the run's broker or nowhere, so a real
// Codex run passes its boundary check's SOCKS probe, and the real-CLI test's
// seam expects the route held as a real run does. "" would name no release.
const RuntimeSOCKSFixed = "0.0.82"

// RuntimeRoutesSOCKS reports whether the runtime pinned at version carries
// that fix: whether the seam's expectation flips with the pin.
func RuntimeRoutesSOCKS(version string) bool {
	if RuntimeSOCKSFixed == "" {
		return false
	}
	have, want := strings.Split(version, "."), strings.Split(RuntimeSOCKSFixed, ".")
	for i := range want {
		if i >= len(have) {
			return false
		}
		h, err1 := strconv.Atoi(have[i])
		w, err2 := strconv.Atoi(want[i])
		if err1 != nil || err2 != nil || h != w {
			return err1 == nil && err2 == nil && h > w
		}
	}
	return true
}

// UntestedCodex reports whether a pin names a Codex newer than TestedCodex
// (compareCodex), which --untested pins; an older one is OlderCodex.
func UntestedCodex(p config.Pin) bool {
	return p.Codex != nil && codexReleaseRe.MatchString(p.Codex.Version) && compareCodex(p.Codex.Version, TestedCodex) > 0
}

// UntestedCodexNotice is what saasy says of such a pin.
func UntestedCodexNotice(p config.Pin) string {
	return fmt.Sprintf("untested by saasy: Codex is pinned at version %s, and this saasy was tested with %s; `saasy pin set` with %s installed pins it", p.Codex.Version, TestedCodex, TestedCodex)
}

// The bounds of a package folder that is hashed whole. The sandbox runtime's
// is a few hundred files and a few megabytes.
const (
	maxTreeFiles = 20000
	maxTreeBytes = 512 << 20
)

// nodeTimeout and codexTimeout bound a tool's answer to "which version are
// you" (ask): the interpreter's, which every run needs, and Codex's, asked of
// any package not known by its files (knownCodex), one the pin does not hold
// or whose copy fails its verify, where macOS checks a program as it first
// starts, which has taken past ten seconds. A test shortens either.
var (
	nodeTimeout  = 10 * time.Second
	codexTimeout = 60 * time.Second
)

// claudeVersionRe is the name the vendor's installer gives a version's file.
var claudeVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)

// codexVersionRe is what `codex --version` prints: codex-cli and the
// version.
var codexVersionRe = regexp.MustCompile(`^codex-cli ([0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?)$`)

// Finder looks the tools up on this machine. LookPath is exec.LookPath,
// NodeVersion asks an interpreter for its version, and CodexAnswer is what
// `codex --version` printed, its error how Codex failed to answer, unless a
// test replaces them.
type Finder struct {
	LookPath    func(name string) (string, error)
	NodeVersion func(ctx context.Context, node string) (string, error)
	CodexAnswer func(ctx context.Context, codex string) (string, error)
}

// Found is what Finder.Look finds: what is installed, and what became of the
// codex on the PATH.
type Found struct {
	// Pin is what is installed, its Codex the one read or known by its files
	// and fit to pin, nil otherwise.
	Pin config.Pin
	// LeftOut is why the codex on the PATH is left out, read or known by its
	// files or no package the pin can use, with the mend; "" where it is not.
	LeftOut string
	// Unread is how the version of the Codex asked could not be read: it
	// failed to start, failed, was ended, or did not answer within its bound;
	// "" where it was read or not asked. UnreadPath is its bin/codex.
	Unread, UnreadPath string
	// Digest is the installed Codex package's (HashTree) wherever it was
	// hashed, whatever became of that Codex after; "" where it was not.
	Digest string
}

// Installed is Look beside no pin, its Pin alone: each tool resolved to its
// real file, with its version and its hash, a Codex whose package is whole,
// holds no link out of it, and can be hashed always asked its version, and
// one left out or unread absent.
// `saasy pin set` and `saasy pin` call Look with the pin in the config.
//
// The vendor CLI is found through `claude` on the PATH, and its version is
// read from the file's name, which is how the vendor's own installer keeps
// versions (versions/<version>, one self-contained file each): the CLI is not
// started to be asked, here or anywhere outside a sandbox. A session's first
// message names its version, and a launch refuses one that is not the pin's,
// so a file under a wrong name is found out at the first run.
func (f Finder) Installed(ctx context.Context) (config.Pin, error) {
	found, err := f.Look(ctx, config.Paths{}, nil)
	return found.Pin, err
}

// Look is what is installed on this machine now beside held, the pin in the
// config (nil for none), which `saasy pin` compares the pin with. Its Pin is
// what `saasy pin set` pins from, but where the installed Codex's version
// could not be read (Found.Unread): Pin then holds no Codex, and `saasy pin
// set` keeps a sound Codex held in its place (keepUnread). Codex's package is
// hashed before Codex is asked anything: where its digest is the Codex
// held's, and that copy passes VerifyCodex, the installed Codex is the pinned
// one, its version the pin's, and Codex is not started; any other is asked
// `codex --version` within codexTimeout. A Codex the pin cannot use is left
// out (Found.LeftOut): one that cannot be followed to a file, is not the
// bin/codex of a whole package (npm's, a binary copied alone, a package
// missing a file or holding a link whose way, followed step by step inside
// the package, would leave it at any step, or stops inside it short of its
// end for anything but a missing part: leadsOut), whose package cannot be
// hashed, that prints its version in another form than `codex-cli` and three
// dotted numbers, or is older than TestedCodex (CodexOlder). One that fails
// to start, fails, is ended, or does not answer is unread: nothing is known
// of it but its package's digest (Found.Digest). The rest is found as on a
// machine with no Codex. A failure of Claude Code, the sandbox runtime, or
// the interpreter is err, and pins nothing; so is a context cut short while
// Codex is asked.
func (f Finder) Look(ctx context.Context, paths config.Paths, held *config.Pin) (Found, error) {
	var found Found
	p := &found.Pin
	look := f.LookPath
	if look == nil {
		look = exec.LookPath
	}
	nodeVersion := f.NodeVersion
	if nodeVersion == nil {
		nodeVersion = askNode
	}

	claude, err := realFile(look, "claude")
	if err != nil {
		return found, fmt.Errorf("the vendor CLI: %w", err)
	}
	version := filepath.Base(claude)
	if !claudeVersionRe.MatchString(version) {
		return found, fmt.Errorf("the vendor CLI on the PATH is %s, which is not a file named for its version; the pin takes the vendor's native install, which keeps each version as one file (versions/<version>)", claude)
	}
	sum, err := HashFile(claude)
	if err != nil {
		return found, err
	}
	p.Claude = config.PinnedTool{Version: version, Path: claude, SHA256: sum}

	runtime, err := realFile(look, "srt")
	if err != nil {
		return found, fmt.Errorf("the sandbox runtime: %w", err)
	}
	root, version, err := RuntimeRoot(runtime)
	if err != nil {
		return found, err
	}
	if sum, err = HashTree(root); err != nil {
		return found, err
	}
	p.Runtime = config.PinnedTool{Version: version, Path: runtime, SHA256: sum}

	node, err := realFile(look, "node")
	if err != nil {
		return found, fmt.Errorf("the interpreter the sandbox runtime runs under: %w", err)
	}
	if version, err = nodeVersion(ctx, node); err != nil {
		return found, err
	}
	if sum, err = HashInterpreter(node); err != nil {
		return found, err
	}
	p.Node = config.PinnedTool{Version: version, Path: node, SHA256: sum}

	// Codex, where `codex` is on the PATH: a machine with no Codex Builder
	// needs none. It resolves to its real file, on macOS the cask's bin/codex,
	// and is pinned by its whole package's digest, taken before Codex is asked
	// anything; one the pin cannot use, for any reason, is left out, as on a
	// machine with none, whatever the flag, so that a machine with no Codex
	// Builder still pins the rest.
	if _, err := look("codex"); err != nil {
		return found, nil
	}
	codex, err := realFile(look, "codex")
	if err != nil {
		found.LeftOut = fmt.Sprintf("the codex on the PATH cannot be followed to the file it runs (%v): install Codex %s from Homebrew's cask, %s, then set the pin", err, TestedCodex, CodexInstall)
		return found, nil
	}
	pkg, err := codexPackage(codex)
	if err != nil {
		found.LeftOut = err.Error()
		return found, nil
	}
	// A link out of the package would refuse its copy (copyTree), and with it
	// the whole pin; found here, it leaves Codex out alone.
	link, target, err := linkOut(pkg)
	if err == nil && link == "" {
		sum, err = HashTree(pkg)
	}
	switch {
	case err != nil:
		found.LeftOut = fmt.Sprintf("Codex's package %s cannot be pinned (%v): install Codex %s from Homebrew's cask, %s, then set the pin", pkg, err, TestedCodex, CodexInstall)
		return found, nil
	case link != "":
		found.LeftOut = fmt.Sprintf("Codex's package %s holds %s, a link that leads out of the package, to %s, so it is not the cask's whole package, which saasy pins: install Codex %s from Homebrew's cask, %s, then set the pin", pkg, link, shown(target), TestedCodex, CodexInstall)
		return found, nil
	}
	found.Digest = sum
	version, known := knownCodex(paths, held, sum)
	if !known {
		answer := f.CodexAnswer
		if answer == nil {
			answer = askCodex
		}
		printed, err := answer(ctx, codex)
		if err != nil {
			// A command cut short pins nothing, rather than a pin without the
			// Codex it held.
			if ctx.Err() != nil {
				return found, ctx.Err()
			}
			found.Unread, found.UnreadPath = fmt.Sprintf("Codex %s was asked its version and %v", codex, err), codex
			return found, nil
		}
		m := codexVersionRe.FindStringSubmatch(printed)
		if m == nil {
			found.LeftOut = fmt.Sprintf("Codex %s was asked its version and printed %s, which is not of the form `codex-cli` and three dotted numbers, so it counts as older than %s, the version this saasy was tested with, and %s: %s", codex, shown(printed), TestedCodex, codexFloorWhy, codexMend)
			return found, nil
		}
		version = m[1]
	}
	if CodexOlder(version) {
		whose := ""
		if known {
			whose = ", the package the pin holds,"
		}
		found.LeftOut = fmt.Sprintf("Codex %s%s is version %s, which %s, and %s: %s", codex, whose, version, olderThan(version), codexFloorWhy, codexMend)
		return found, nil
	}
	p.Codex = &config.PinnedTool{Version: version, Path: codex, SHA256: sum}
	return found, nil
}

// knownCodex is the version of the Codex held, the pin in the config, where
// sum, an installed package's digest, is that Codex's and its copy passes
// VerifyCodex: equal digests (HashTree) hold the same path for each file and
// link, each file's content, and each link's target, though not a file's
// mode nor an empty folder, so the programs are the same bytes, the version
// Codex printed when it was pinned is that package's, and it need not be
// started. A held pin that fails its verify lends its version to nothing, so
// a pin edited by hand cannot name another package's.
func knownCodex(paths config.Paths, held *config.Pin, sum string) (string, bool) {
	if held == nil || held.Codex == nil || held.Codex.SHA256 != sum || VerifyCodex(paths, *held) != nil {
		return "", false
	}
	return held.Codex.Version, true
}

// keepUnread is what `saasy pin set` pins of Codex where the version of the
// one installed could not be read (Found.Unread): the Codex held, the pin in
// the config, kept as it is where it is no older than TestedCodex and passes
// VerifyCodex, since nothing read says it should move; one older or failing
// its verify dropped, dropped saying why; none where none was held.
func keepUnread(paths config.Paths, held *config.Pin) (kept *config.PinnedTool, dropped string) {
	if held == nil || held.Codex == nil {
		return nil, ""
	}
	version := held.Codex.Version
	if CodexOlder(version) {
		return nil, fmt.Sprintf("The Codex the pin held, version %s, is dropped: it %s, and %s.", version, olderThan(version), codexFloorWhy)
	}
	if err := VerifyCodex(paths, *held); err != nil {
		return nil, fmt.Sprintf("The Codex the pin held, version %s, is dropped, since it fails its verify: %v.", version, err)
	}
	codex := *held.Codex
	return &codex, ""
}

// unreadMend is the way past a Codex whose version could not be read.
const unreadMend = "run `saasy pin set` again once `codex --version` answers"

// unreadNotice is what `saasy pin set` says of a Codex whose version could
// not be read (Found.Unread), with what it pins of Codex for it: kept, the
// Codex the pin held; or the one dropped and why; or none. It says how the ask
// failed and never that such a Codex counts as older: nothing of it was read.
func unreadNotice(unread string, kept *config.PinnedTool, dropped string) string {
	said := unread + ", so its version could not be read. "
	switch {
	case kept != nil:
		return said + fmt.Sprintf("The pin keeps Codex %s, as it held it: %s.", kept.Version, unreadMend)
	case dropped != "":
		said += dropped + " "
	}
	return said + "No Codex is pinned, and no Codex Builder's run starts on this machine until one is: " + unreadMend + "."
}

// CodexInstall is the install of the cask whose package saasy pins, which
// each reason for leaving Codex out names.
const CodexInstall = "`brew install --cask codex`"

// codexPackageFiles are what a Codex package must hold: its manifest, Codex,
// and code mode's host, through which gpt-6-astra runs every command and
// which Codex finds by the package's layout alone.
var codexPackageFiles = []string{"codex-package.json", "bin/codex", "bin/codex-code-mode-host"}

// codexPackage is the package folder a Codex file belongs to, the cask's
// version folder: the folder above the bin/ it is in, holding every one of
// codexPackageFiles, the file itself its bin/codex.
func codexPackage(codex string) (string, error) {
	bin := filepath.Dir(codex)
	pkg := filepath.Dir(bin)
	if filepath.Base(codex) != "codex" || filepath.Base(bin) != "bin" {
		return "", fmt.Errorf("Codex is %s, which is not the bin/codex of a package: saasy pins the cask's whole package, since code mode, through which gpt-6-astra runs every command, runs in the package's second binary; install Codex %s from Homebrew's cask, %s, then set the pin", codex, TestedCodex, CodexInstall)
	}
	for _, name := range codexPackageFiles {
		if err := regular(filepath.Join(pkg, name)); err != nil {
			return "", fmt.Errorf("Codex's package %s holds no %s (%v), so it is not the cask's whole package, which saasy pins: install Codex %s from Homebrew's cask, %s, then set the pin", pkg, name, err, TestedCodex, CodexInstall)
		}
	}
	return pkg, nil
}

// askCodex runs Codex once for its version, as askNode runs node: a bare
// environment, an empty folder, a bound of its own (codexTimeout); and the
// empty folder as its CODEX_HOME, where Codex writes its alias links at every
// start, never the user's ~/.codex. It returns what Codex printed, which
// Finder.Look reads; its error finishes a sentence that begins "Codex was
// asked its version and": how it failed.
func askCodex(ctx context.Context, codex string) (string, error) {
	return ask(ctx, codexTimeout, codex, "--version")
}

// maxShown bounds what a program printed, as a message quotes it (shown).
const maxShown = 200

// shown is what a program of the machine's printed, for a message on one
// line: cut at maxShown bytes, quoted, and every character that draws nothing
// written out (cli.WrittenOut), so that nothing it holds reaches a terminal
// raw.
func shown(s string) string {
	if len(s) > maxShown {
		return cli.WrittenOut(strconv.Quote(s[:maxShown])) + "..."
	}
	return cli.WrittenOut(strconv.Quote(s))
}

// realFile finds a program on the PATH and follows every link to the file
// that is run.
func realFile(look func(string) (string, error), name string) (string, error) {
	found, err := look(name)
	if err != nil {
		return "", fmt.Errorf("%q is not on the PATH: %w", name, err)
	}
	if found, err = filepath.Abs(found); err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(found)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", found, err)
	}
	if err := regular(real); err != nil {
		return "", err
	}
	return real, nil
}

// regular refuses anything but a plain file at path itself.
func regular(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	return nil
}

// askNode runs an interpreter once for its version, with a bare environment
// and in an empty folder. It is a program of the machine's own, the same file
// every run then starts.
func askNode(ctx context.Context, node string) (string, error) {
	version, err := ask(ctx, nodeTimeout, node, "--version")
	if err != nil {
		return "", fmt.Errorf("asking %s for its version: it %w", node, err)
	}
	if len(version) > 40 || !strings.HasPrefix(version, "v") {
		return "", fmt.Errorf("%s --version printed something that is not a version", node)
	}
	return version, nil
}

// ask runs program once with args, with a bare environment and in an empty
// folder, and returns what it printed, trimmed. Its error finishes a sentence
// about the program: that it did not answer within bound, or that it failed,
// how, and what it wrote on its standard error (shown).
func ask(ctx context.Context, bound time.Duration, program string, args ...string) (string, error) {
	dir, err := os.MkdirTemp("", "saasy-pin-")
	if err != nil {
		return "", fmt.Errorf("failed to start (no empty folder to ask it in: %v)", err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	// The empty folder is Codex's home too (askCodex); nothing else reads it.
	env := runner.BaseEnv()
	env["CODEX_HOME"] = dir
	cmd.Env = runner.EnvList(env)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("did not answer within %s", boundSaid(bound))
	case errors.As(err, &exit) && len(bytes.TrimSpace(exit.Stderr)) > 0:
		return "", fmt.Errorf("failed (%v), writing %s on its standard error", err, shown(string(bytes.TrimSpace(exit.Stderr))))
	case err != nil:
		return "", fmt.Errorf("failed (%v)", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// boundSaid is a bound as a person reads it: whole seconds as seconds, so
// that a minute is not "1m0s", and a shorter one as Go writes it.
func boundSaid(d time.Duration) string {
	if d >= time.Second && d%time.Second == 0 {
		return fmt.Sprintf("%d seconds", d/time.Second)
	}
	return d.String()
}

// linkOut finds a link in a package folder that leads out of it, as copyTree
// would refuse it (leadsOut): its path and its target, "" for none. The
// folder is opened through any link to it, as the cask's is reached, and
// walked inside it alone, held to the hash's bound on files (maxTreeFiles).
func linkOut(pkg string) (link, target string, err error) {
	root, err := os.OpenRoot(pkg)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	files := 0
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if files++; files > maxTreeFiles {
			return fmt.Errorf("%s holds more than %d files", pkg, maxTreeFiles)
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		to, err := root.Readlink(rel)
		if err != nil {
			return err
		}
		if leadsOut(root, rel) {
			link, target = filepath.Join(pkg, filepath.FromSlash(rel)), to
			return fs.SkipAll
		}
		return nil
	})
	return link, target, err
}

// leadsOut reports whether the link at rel in root, a package folder, leads
// out of it. The link's way is followed one part at a time from its own
// folder, every link on the way followed, inside the package alone, nothing
// outside it looked at (os.Root): it leads out where any step would leave
// the package, an absolute target, a `..` above the package's folder, though
// the text then comes back in, or a link on the way that does either, as
// `x -> a/../<the package's name>/y` beside `a -> .` does; and where the way
// cannot finish inside it for any other reason, a loop, too many links, a
// part that is no folder. A way that stays inside and ends at a part that is
// missing leads to nothing, and so not out.
func leadsOut(root *os.Root, rel string) bool {
	_, err := root.Stat(rel)
	return err != nil && !errors.Is(err, fs.ErrNotExist)
}

// RuntimeRoot finds the package folder a sandbox runtime file belongs to, the
// nearest folder above it whose package.json names the runtime, and the
// version that file gives.
func RuntimeRoot(file string) (root, version string, err error) {
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		raw, rerr := os.ReadFile(filepath.Join(dir, "package.json"))
		if rerr == nil {
			var pkg struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}
			if json.Unmarshal(raw, &pkg) == nil && pkg.Name == runtimePackage {
				if pkg.Version == "" {
					return "", "", fmt.Errorf("%s names no version", filepath.Join(dir, "package.json"))
				}
				return dir, pkg.Version, nil
			}
		}
		if dir == filepath.Dir(dir) {
			return "", "", fmt.Errorf("%s is in no folder whose package.json names %s, so it is not the sandbox runtime as its package installs it", file, runtimePackage)
		}
	}
}

// HashFile is the SHA-256 of a regular file's content, in hex.
func HashFile(path string) (string, error) {
	if err := regular(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// HashInterpreter is one SHA-256 over an interpreter as it is installed: the
// program file, and the interpreter's own library beside it when it is built
// as one. A package manager's node is a small program that loads
// `lib/libnode.<n>.dylib` from the folder beside its `bin` (Homebrew's is 68
// KB of program and 66 MB of library), and the library is the interpreter. A
// hash of the program alone would hold across an update of the library. The
// other libraries a program loads, the system's and a package manager's, are
// not hashed.
func HashInterpreter(file string) (string, error) {
	sum, err := HashFile(file)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "program\x00%s\n", sum)
	libs, err := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(file)), "lib", "libnode*"))
	if err != nil {
		return "", err
	}
	sort.Strings(libs)
	for _, lib := range libs {
		// A link to the library is the library it leads to.
		real, err := filepath.EvalSymlinks(lib)
		if err != nil {
			return "", fmt.Errorf("resolving %s: %w", lib, err)
		}
		if sum, err = HashFile(real); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "library\x00%s\x00%s\n", filepath.Base(lib), sum)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// HashTree is one SHA-256 over a folder: every file's path and content hash
// and every link's path and target, in the order of their paths. A file
// added, removed, renamed, or changed anywhere under the folder changes it.
// Anything that is not a folder, a regular file, or a link is refused.
func HashTree(root string) (string, error) {
	h := sha256.New()
	files, size := 0, int64(0)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch mode := d.Type(); {
		case mode.IsDir():
			return nil
		case mode&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "link\x00%s\x00%s\n", rel, target)
		case mode.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			if size += info.Size(); size > maxTreeBytes {
				return fmt.Errorf("%s holds more than %d bytes", root, int64(maxTreeBytes))
			}
			sum, err := HashFile(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "file\x00%s\x00%s\n", rel, sum)
		default:
			return fmt.Errorf("%s is neither a file, a folder, nor a link", path)
		}
		if files++; files > maxTreeFiles {
			return fmt.Errorf("%s holds more than %d files", root, maxTreeFiles)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("hashing %s: %w", root, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Set makes the pin from what is installed: the vendor CLI is copied to
// saasy's own tools folder and pinned there, because the vendor's updater
// deletes old versions from its own; the sandbox runtime and the interpreter
// are pinned where they are, since nothing changes them but the Chief. The
// copy is checked against the hash of what was copied. Codex, when it is
// installed, is copied as its whole package, and pinned at the copy's
// bin/codex.
func Set(paths config.Paths, installed config.Pin) (config.Pin, error) {
	pin := installed
	if err := os.MkdirAll(paths.Tools(), 0o700); err != nil {
		return pin, fmt.Errorf("making %s: %w", paths.Tools(), err)
	}
	dst, err := claudePath(paths, installed.Claude.Version)
	if err == nil {
		err = keepCopy(dst, installed.Claude)
	}
	if err != nil {
		return pin, err
	}
	pin.Claude.Path = dst
	if installed.Codex != nil {
		codex := *installed.Codex
		if codex.Path, err = keepPackage(paths, *installed.Codex); err != nil {
			return pin, err
		}
		pin.Codex = &codex
	}
	return pin, nil
}

// keepPackage puts saasy's copy of an installed Codex's package in the
// version's package folder, as keepCopy puts a file: a copy there whose
// digest is the package's is kept, any other refused, a link on the way too.
// A lone codex an older saasy kept beside it is left as it is. It returns
// the copy's bin/codex.
func keepPackage(paths config.Paths, tool config.PinnedTool) (string, error) {
	src, err := codexPackage(tool.Path)
	if err != nil {
		return "", err
	}
	dst, err := codexPackagePath(paths, tool.Version)
	if err != nil {
		return "", err
	}
	switch sum, err := HashTree(dst); {
	case err == nil && sum == tool.SHA256:
	case err == nil:
		return "", fmt.Errorf("%s is already there and is not the package installed as version %s (another digest); remove it by hand, then set the pin", dst, tool.Version)
	case !errors.Is(err, os.ErrNotExist):
		return "", err
	default:
		if err := copyTree(src, dst, tool.SHA256); err != nil {
			return "", err
		}
	}
	if real, err := filepath.EvalSymlinks(dst); err != nil || real != dst {
		return "", fmt.Errorf("%s is not a folder at its own place under saasy's tools folder (a link is in the way); remove it by hand, then set the pin", dst)
	}
	return filepath.Join(dst, "bin", "codex"), nil
}

// copyTree copies a package folder to dst through a folder beside it, so
// that dst is either absent or whole, and refuses a copy whose digest
// (HashTree) is not want. The package is opened through any link to it, and
// read inside it alone, as linkOut walks it. A link is copied as it is where
// its way stays inside the package; one that leads out of it (leadsOut),
// which Finder.Look leaves out before any copy, and anything else that is not
// a file or a folder is refused.
func copyTree(src, dst, want string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("making %s: %w", filepath.Dir(dst), err)
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || rel == "." {
			return err
		}
		path, to := filepath.Join(src, filepath.FromSlash(rel)), filepath.Join(tmp, filepath.FromSlash(rel))
		switch mode := d.Type(); {
		case mode.IsDir():
			return os.Mkdir(to, 0o700)
		case mode&fs.ModeSymlink != 0:
			target, err := root.Readlink(rel)
			if err != nil {
				return err
			}
			if leadsOut(root, rel) {
				return fmt.Errorf("%s is a link that leads out of the package, to %s", path, target)
			}
			return os.Symlink(target, to)
		case mode.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			return copyPlain(root, rel, to, 0o644|info.Mode().Perm()&0o111)
		}
		return fmt.Errorf("%s is neither a file, a folder, nor a link", path)
	})
	if err != nil {
		return fmt.Errorf("copying %s: %w", src, err)
	}
	if got, err := HashTree(tmp); err != nil || got != want {
		return errors.Join(err, fmt.Errorf("%s changed while it was copied (its digest is no longer the one just taken); set the pin again", src))
	}
	return os.Rename(tmp, dst)
}

// copyPlain copies the file at rel in root to a new dst with mode.
func copyPlain(root *os.Root, rel, dst string, mode os.FileMode) error {
	in, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// keepCopy puts saasy's copy of tool at dst: a copy that is there and holds
// what tool's hash says is kept, never replaced, since a run may be using
// it; one that holds anything else is refused, as is a link on the way.
func keepCopy(dst string, tool config.PinnedTool) error {
	switch sum, err := HashFile(dst); {
	case err == nil && sum == tool.SHA256:
		// Pinned before, and still what it was.
	case err == nil:
		return fmt.Errorf("%s is already there and is not the file installed as version %s (another hash); remove it by hand, then set the pin", dst, tool.Version)
	case !errors.Is(err, os.ErrNotExist):
		return err
	default:
		if err := copyFile(tool.Path, dst, tool.SHA256); err != nil {
			return err
		}
	}
	// At its own place and nowhere else: a link at the version's folder, or
	// at the file, would have a run start what it leads to, and open that
	// file's folder to every session.
	if real, err := filepath.EvalSymlinks(dst); err != nil || real != dst {
		return fmt.Errorf("%s is not a file at its own place under saasy's tools folder (a link is in the way, at the file or at a folder above it); remove it by hand, then set the pin", dst)
	}
	return nil
}

// claudePath is where saasy's copy of a vendor CLI version is, by the path
// its file really has: the tools folder resolved, then the version's folder
// and the file in it. A run starts that file, and the boundary's rules are
// written with real paths.
func claudePath(paths config.Paths, version string) (string, error) {
	return copyPath(paths, "claude", version)
}

// codexPackagePath is where saasy's copy of a Codex version's package is, by
// its true path, as claudePath is the vendor CLI's: a folder of its own in
// the version's folder, beside the lone codex an older saasy kept there
// (loneCodexPath).
func codexPackagePath(paths config.Paths, version string) (string, error) {
	lone, err := loneCodexPath(paths, version)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(lone), config.CodexPackageDir), nil
}

// loneCodexPath is where an older saasy kept its copy of codex alone.
func loneCodexPath(paths config.Paths, version string) (string, error) {
	return copyPath(paths, "codex", version)
}

func copyPath(paths config.Paths, name, version string) (string, error) {
	if !claudeVersionRe.MatchString(version) {
		return "", fmt.Errorf("%q is not a version of %s", version, name)
	}
	tools, err := filepath.EvalSymlinks(paths.Tools())
	if err != nil {
		return "", fmt.Errorf("saasy's tools folder: %w", err)
	}
	return filepath.Join(tools, name, version, name), nil
}

// copyFile copies a program to dst through a file beside it, so that dst is
// either absent or whole, and refuses a copy whose hash is not want.
func copyFile(src, dst, want string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("making %s: %w", filepath.Dir(dst), err)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), in); err != nil {
		tmp.Close()
		return fmt.Errorf("copying %s: %w", src, err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s changed while it was copied (its hash is no longer the one just taken); set the pin again", src)
	}
	return os.Rename(tmp.Name(), dst)
}

// Verify checks each pinned file against the pin: it is there, it is a
// regular file at that very path, and it holds what it held when the pin was
// set. For the sandbox runtime that is the whole of its package folder, and
// the version the package names. An error names the tool and says how the
// pin is moved.
//
// The vendor CLI must also be where `saasy pin set` puts it, in its own
// folder under saasy's tools folder: a launch opens the folder of the CLI's
// file to the session for reading, and a pin edited to name a file somewhere
// else would open that file's folder.
func Verify(paths config.Paths, pin config.Pin) error {
	if err := VerifyClaude(paths, pin); err != nil {
		return err
	}
	if pin.Codex != nil {
		if err := VerifyCodex(paths, pin); err != nil {
			return err
		}
	}
	return VerifyRuntime(pin)
}

// VerifyRuntime is Verify for the sandbox runtime and its interpreter alone,
// which `saasy login claude` starts Claude Code under.
func VerifyRuntime(pin config.Pin) error {
	if err := checkTool("interpreter of the sandbox runtime", "the program, or the interpreter's library beside it, changed", pin.Node, HashInterpreter); err != nil {
		return err
	}
	return checkTool("sandbox runtime", "a file of its package was changed, added, or removed", pin.Runtime, func(file string) (string, error) {
		root, version, err := RuntimeRoot(file)
		if err != nil {
			return "", err
		}
		if version != pin.Runtime.Version {
			return "", fmt.Errorf("its package is now version %s", version)
		}
		return HashTree(root)
	})
}

// VerifyClaude is Verify for the vendor CLI alone, the one pinned file the
// Architect's session runs: saasy's copy, where `saasy pin set` keeps it,
// holding what it held when it was pinned.
func VerifyClaude(paths config.Paths, pin config.Pin) error {
	if want, err := claudePath(paths, pin.Claude.Version); err != nil || pin.Claude.Path != want {
		return fmt.Errorf("the pinned vendor CLI is named as %s, which is not where saasy keeps its copy of version %s (%s under its tools folder); the pin is written by `saasy pin set`, not by hand", pin.Claude.Path, pin.Claude.Version, filepath.Join("claude", pin.Claude.Version, "claude"))
	}
	return checkTool("vendor CLI", "the file's content changed", pin.Claude, HashFile)
}

// VerifyCodex is Verify for Codex alone, which a Codex run runs: the
// bin/codex of saasy's copy of the package,
// where `saasy pin set` keeps it, the package holding what it held when it
// was pinned, every file by its path and content. A pin with no Codex, or
// of the shape an older saasy wrote (its copy of codex alone), is refused,
// saying how one is made, and for none the daemon's restart, since this is
// the refusal before a Codex Builder's claim.
func VerifyCodex(paths config.Paths, pin config.Pin) error {
	if pin.Codex == nil {
		return fmt.Errorf("the pin names no Codex: install Codex %s from Homebrew's cask, %s, and run `saasy pin set`; then %s", TestedCodex, CodexInstall, restartServe)
	}
	if lone, err := loneCodexPath(paths, pin.Codex.Version); err == nil && pin.Codex.Path == lone {
		return fmt.Errorf("the pinned Codex is saasy's copy of codex alone, %s, as an older saasy pinned it; code mode, through which gpt-6-astra runs every command, needs the cask's whole package: run `saasy pin set` again, which copies it", lone)
	}
	pkg, err := codexPackagePath(paths, pin.Codex.Version)
	if err != nil || pin.Codex.Path != filepath.Join(pkg, "bin", "codex") {
		return fmt.Errorf("the pinned Codex is named as %s, which is not where saasy keeps its copy of version %s (%s under its tools folder); the pin is written by `saasy pin set`, not by hand", pin.Codex.Path, pin.Codex.Version, filepath.Join("codex", pin.Codex.Version, config.CodexPackageDir, "bin", "codex"))
	}
	return checkTool("Codex", "a file of its package was changed, added, or removed", *pin.Codex, func(string) (string, error) {
		if _, err := codexPackage(pin.Codex.Path); err != nil {
			return "", err
		}
		return HashTree(pkg)
	})
}

// checkTool checks one pinned file: there, a regular file at that very path,
// and hashed as it was. what names it, and changed says what a hash that
// differs means.
func checkTool(what, changed string, tool config.PinnedTool, hash func(string) (string, error)) error {
	const moved = "A Builder runs only the files that were pinned: if this is an update you made, run the real-CLI tests on it, then `saasy pin set`"
	if real, err := filepath.EvalSymlinks(tool.Path); err != nil || real != tool.Path {
		return fmt.Errorf("the pinned %s, %s (version %s), is gone or is no longer a file at its own place. %s", what, tool.Path, tool.Version, moved)
	}
	sum, err := hash(tool.Path)
	if err != nil {
		return fmt.Errorf("the pinned %s, %s: %w. %s", what, tool.Path, err, moved)
	}
	if sum != tool.SHA256 {
		return fmt.Errorf("the pinned %s, %s, is not what was pinned as version %s: %s. %s", what, tool.Path, tool.Version, changed, moved)
	}
	return nil
}

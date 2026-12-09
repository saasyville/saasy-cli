package policy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// appleBuildTools are the names under the user's temp folder that a run's
// boundary opens to reading and writing where its Builder's charter turns on
// Apple's build tools (config.Builder.AppleBuildTools), and nothing else
// there: the Swift driver's temporary folders, Swift Build's, and the folders
// Foundation's atomic saves go through, TemporaryItems/NSIRD_<process>_<…>,
// for xcodebuild, the swift-* tools, and Swift Build's service alone. The
// save folders of xcodebuild and of the swift-* tools were not seen needed,
// and are kept for a build path not yet tried: those two may be wider than
// the tools need (.saasy/blueprints/knowledge/gotchas.md). Each is written
// name.**, never name.*/**: the sandbox runtime strips a write rule's
// trailing /** before it builds its profile, so name.*/** would open the
// folder's name and not what it holds, where name.** is a pattern matching
// the folder and everything in it. The list is saasy's own; no preset or
// charter adds to it.
var appleBuildTools = []string{
	"TemporaryDirectory.**",
	"swbuild.tmp.**",
	"TemporaryItems/NSIRD_xcodebuild_**",
	"TemporaryItems/NSIRD_swift-**",
	"TemporaryItems/NSIRD_SWBBuildService_**",
}

// appleSaves is the folder of the user's temp folder Foundation's saves go
// through, which the run makes where nothing stands (MakeTemporaryItems), of
// which three tools' folders alone are opened, and which the boundary check
// tries beside the temp folder itself.
const appleSaves = "TemporaryItems"

// FoundationHomeFolder is the folder of a run directory a session with
// Apple's build tools on has as Foundation's home (FoundationHomeEnv), and of
// a gate stage's folder each of its stages has, opened to reading and
// writing: what Foundation would keep under the user's home, closed to every
// session and stage, goes there instead.
const FoundationHomeFolder = "foundation-home"

// FoundationHomeEnv is the variable Foundation takes its home folder from,
// before the user's own (.saasy/blueprints/knowledge/gotchas.md).
const FoundationHomeEnv = "CFFIXED_USER_HOME"

// AppleTools is the user's temp folder, by its real path under UserFolders,
// for a run whose Builder's charter turns on Apple's build tools; the zero
// value is a run without. Its gate's stages, and its session where it starts
// one, read and write the patterns of appleBuildTools under Temp, and nothing
// else of the folder.
type AppleTools struct {
	Temp string
}

// On reports whether the run has Apple's build tools on.
func (a AppleTools) On() bool { return a != AppleTools{} }

// Openings are the paths the boundary opens under the temp folder, as the
// sandbox runtime's rules write them; none for a run without.
func (a AppleTools) Openings() []string {
	if !a.On() {
		return nil
	}
	out := make([]string, 0, len(appleBuildTools))
	for _, name := range appleBuildTools {
		out = append(out, filepath.Join(filepath.Clean(a.Temp), filepath.FromSlash(name)))
	}
	return out
}

// UserFolders is where macOS keeps each user's temp folder, by its real
// path: /var is a link to /private/var. A test replaces it.
var UserFolders = "/private/var/folders"

// check holds the temp folder to the user's own: absolute, clean, strictly
// inside UserFolders, and with no character the sandbox runtime reads as a
// pattern, which would make the rules mean other folders.
func (a AppleTools) check() error {
	if dir := a.Temp; !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == UserFolders || !within(UserFolders, dir) || strings.ContainsAny(dir, "*?[]") {
		return fmt.Errorf("policy: the user's temp folder for Apple's build tools, %q, must be a plain absolute path inside %s, as macOS keeps it", dir, UserFolders)
	}
	return nil
}

// appleOpenings are what a boundary opens for a, held to check first; none
// for a run without.
func appleOpenings(a AppleTools) ([]string, error) {
	if !a.On() {
		return nil, nil
	}
	if err := a.check(); err != nil {
		return nil, err
	}
	return a.Openings(), nil
}

// probes are what a boundary check tries of the user's temp folder, beside
// its other probes: listing and writing the folder itself and the folder
// Foundation's saves go through, which the run made where nothing stood
// (MakeTemporaryItems). Every one of them lies outside the openings, and each
// must be refused as a closed path is.
func (a AppleTools) probes() (deniedRead, closedWrite []string) {
	if !a.On() {
		return nil, nil
	}
	saves := filepath.Join(a.Temp, appleSaves)
	return []string{a.Temp, saves}, []string{a.Temp, saves}
}

// MakeTemporaryItems makes TemporaryItems in the user's temp folder where
// nothing stands at the name: a folder of the user's own that the user alone
// reads, made in the folder as it was opened, through no link, and never
// removed. The boundary opens three tools' folders inside it and never the
// folder itself, so no tool inside a run could make it. A folder of the
// user's own already there is taken as it is; anything else at the name, a
// file, a link, or a folder of another owner, refuses the run, since the
// tools' saves would go through it.
func (a AppleTools) MakeTemporaryItems() error {
	if !a.On() {
		return nil
	}
	saves := filepath.Join(a.Temp, appleSaves)
	temp, err := os.OpenRoot(a.Temp)
	if err != nil {
		return fmt.Errorf("policy: Apple's build tools are on, and the user's temp folder cannot be opened to make %s in it: %w", appleSaves, err)
	}
	defer temp.Close()
	if err := temp.Mkdir(appleSaves, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("policy: Apple's build tools are on, and %s cannot be made: %w", saves, err)
	}
	info, err := temp.Lstat(appleSaves)
	if err != nil {
		return fmt.Errorf("policy: Apple's build tools are on, and %s cannot be looked at: %w", saves, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("policy: Apple's build tools are on, and %s is a link: their saves go through it, which is a folder of the user's own or nothing, for the run to make. Remove the link", saves)
	case !info.IsDir():
		return fmt.Errorf("policy: Apple's build tools are on, and %s is no folder (mode %s): their saves go through it, which is a folder of the user's own or nothing, for the run to make. Remove what is there", saves, info.Mode())
	case !ok || st.Uid != uint32(userID()):
		return fmt.Errorf("policy: Apple's build tools are on, and %s is a folder of another user's, not of user %d, whom saasy runs as: their saves go through it, which is a folder of the user's own or nothing, for the run to make", saves, userID())
	}
	return nil
}

// userID is the user saasy runs as, whose own TemporaryItems must be. A test
// replaces it.
var userID = os.Getuid

// Warning is what a run, a gate-again, and a shadow, and each stage of their
// gates, say at their start with Apple's build tools on: the paths opened,
// and appleWeakens.
func (a AppleTools) Warning() string {
	return "apple_build_tools is on: " + strings.Join(a.Openings(), ", ") + " " + appleWeakens
}

// AppleToolsSaid is what a run's comment at in_review and its pull request's
// body say of a run with Apple's build tools on, a gate-again's as a run's:
// the names opened, each written by name, under the user's temp folder,
// which is a place on the machine and named in neither, and appleWeakens.
func AppleToolsSaid(name func(string) string) string {
	names := make([]string, 0, len(appleBuildTools))
	for _, n := range appleBuildTools {
		names = append(names, name(n))
	}
	return "apple_build_tools is on: " + strings.Join(names, ", ") + " under the user's temp folder " + appleWeakens
}

// appleWeakens is what Warning and AppleToolsSaid say after the paths, one
// wording for the four places, true wherever it is said: of the Builder's
// sessions and gate stages, since a gate-again has no session of its own;
// the two promises the openings weaken; that the folders are the ones the
// user's own builds with Apple's tools use, outside any boundary; and the
// Xcode the openings are known to work with (appleKnownXcode).
const appleWeakens = "are open to reading and writing, for Apple's build tools, to this Builder's sessions and gate stages, which weakens two promises: a run reaches only its own folders, and a gate stage's temp folders are its own; the folders are shared with the user's own Apple builds, which run outside any boundary, and are known to work with Xcode " + appleKnownXcode + ", another Xcode possibly needing a newer saasy"

// appleKnownXcode is the Xcode whose builds were seen to pass with these
// openings alone in the user's temp folder: another may need a folder
// appleBuildTools does not hold.
const appleKnownXcode = "27.2"

// ResolveAppleTools asks macOS for the user's temp folder
// (DARWIN_USER_TEMP_DIR), outside every boundary, with its links resolved,
// as its rules must name it: a folder that cannot be found, or is not one,
// refuses the run, as one that check refuses does.
func ResolveAppleTools() (AppleTools, error) {
	said, err := userTemp()
	if err != nil {
		return AppleTools{}, fmt.Errorf("policy: Apple's build tools are on, and the user's temp folder, DARWIN_USER_TEMP_DIR, cannot be asked for: %w", err)
	}
	said = strings.TrimSpace(said)
	if !filepath.IsAbs(said) {
		return AppleTools{}, fmt.Errorf("policy: Apple's build tools are on, and the user's temp folder, DARWIN_USER_TEMP_DIR, is %q, no absolute path", said)
	}
	var a AppleTools
	if a.Temp, err = filepath.EvalSymlinks(said); err != nil {
		return AppleTools{}, fmt.Errorf("policy: Apple's build tools are on, and the user's temp folder, %s, cannot be resolved: %w", said, err)
	}
	if info, err := os.Stat(a.Temp); err != nil || !info.IsDir() {
		return AppleTools{}, fmt.Errorf("policy: Apple's build tools are on, and the user's temp folder, %s, is no folder", a.Temp)
	}
	if err := a.check(); err != nil {
		return AppleTools{}, err
	}
	return a, nil
}

// userTemp is macOS's answer for the user's temp folder, by getconf at its
// fixed place, nothing looked up. A test replaces it.
var userTemp = func() (string, error) {
	out, err := exec.Command("/usr/bin/getconf", "DARWIN_USER_TEMP_DIR").Output()
	return string(out), err
}

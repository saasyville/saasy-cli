package claudecode

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// The names Claude Code writes at the top of a subscription account's folder,
// as the pinned CLI was seen to, each of its kind: loginFiles are plain files,
// its login file and state file, the renewal's lock's owner file, and its
// cleanup's mark, and the renewal's two locks, loginLocks, which may be
// folders too; loginFolders are folders, the state file's backups, the
// sessions' history and the per-session folders. A plain file whose name
// begins with one of policy.LoginFiles is the CLI's too: it saves the login
// through such files beside it, and another live run's renewal may hold one
// at the moment a run's check lists the folder.
var (
	loginFiles   = append(slices.Clone(policy.LoginFiles), ".claude.json", ".last-cleanup")
	loginFolders = []string{"backups", policy.LoginProjects, policy.LoginSessionEnv, "sessions", "shell-snapshots"}
)

// loginLocks are the two locks among policy.LoginFiles that the CLI takes by
// making a folder at the name and gives back by removing it: each is its own
// as a plain file or as a folder that holds nothing, which another live run's
// renewal may hold at the moment a run's check lists the folder, and a
// renewal stopped midway leaves. A lock folder that holds anything is not:
// the boundary opens what lies beneath the name to every run of the account,
// so a session could leave a file there for the next run.
var loginLocks = []string{".oauth_refresh.lock", ".storage-write.lock"}

// prepareLoginFolder makes the folders of a subscription account's folder
// login that hold each session's history, projects/ and session-env/, where
// they are not there, before the boundary opens a folder inside each: a
// session cannot make a folder above the one it is opened, and without
// projects/ it writes no history. Each is made a plain folder, 0700, outside
// the boundary; one that is there must be a folder and no link. Nothing in
// the folder is opened or read.
func prepareLoginFolder(login string) error {
	for _, name := range []string{policy.LoginProjects, policy.LoginSessionEnv} {
		path := filepath.Join(login, name)
		err := os.Mkdir(path, 0o700)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("making %s in the account's folder %s: %w", name, login, err)
		}
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return fmt.Errorf("the account's folder %s holds %s as something other than a folder, so the session's history has no place in it: a person looks at the folder", login, name)
		}
	}
	return nil
}

// moveHistory moves a run's own history out of its subscription account's
// folder login into history, a folder of the run directory, at the same
// places: its history folder under projects/, named for the clone
// (policy.HistoryFolder), and session-env/<run ID>/. Each is renamed whole, so
// a link among them is moved as the link it is and nothing in them is
// followed, opened, or read: the folder is the session's to write. The folder
// each sits in must be a folder there, no link, or what a link points at
// would be moved. One not there is nothing to move.
func moveHistory(login, history, clone, runID string) error {
	for _, rel := range [][2]string{{policy.LoginProjects, policy.HistoryFolder(clone)}, {policy.LoginSessionEnv, runID}} {
		parent := filepath.Join(login, rel[0])
		info, err := os.Lstat(parent)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return fmt.Errorf("the run's history in the account's folder %s could not be looked at: %w", login, err)
		case !info.IsDir():
			return fmt.Errorf("the account's folder %s holds %s as something else than a folder, so the run's history in it is not moved out", login, rel[0])
		}
		from, to := filepath.Join(parent, rel[1]), filepath.Join(history, rel[0], rel[1])
		if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return fmt.Errorf("the run's history could not be moved out of the account's folder %s: %w", login, err)
		}
		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("the run's history could not be moved out of the account's folder %s: %w", login, err)
		}
	}
	return nil
}

// checkLoginFolder holds a subscription account's folder to the names Claude
// Code writes at its top, each of its kind (loginFiles, loginLocks,
// loginFolders, and the plain files beside a login name), by the folder's own
// listing, which gives each entry's kind without a look inside, and a lock
// folder's listing (lockHolds): no file in it is opened or read. A link, a
// name the sandbox would read as a pattern, a listed name of another kind,
// what a lock folder holds, or any other name is named, at most a few, and is
// the account's to mend, by a person who looks at the folder. The launch runs
// it before the boundary is written over the folder, and again once the run's
// history has left it.
func checkLoginFolder(login string) error {
	entries, err := os.ReadDir(login)
	if err != nil {
		return fmt.Errorf("the account's folder %s could not be listed: %w", login, err)
	}
	const shown = 5
	var odd []string
	for _, e := range entries {
		name, kind := e.Name(), e.Type()
		switch {
		case strings.ContainsAny(name, "*?[]"):
			odd = append(odd, strconv.Quote(name)+" (a name the sandbox reads as a pattern)")
		case kind&fs.ModeSymlink != 0:
			odd = append(odd, strconv.Quote(name)+" (a link)")
		case kind.IsDir() && slices.Contains(loginLocks, name):
			odd = append(odd, lockHolds(login, name, shown)...)
		case slices.Contains(loginFolders, name):
			if !kind.IsDir() {
				odd = append(odd, strconv.Quote(name)+" (not a folder)")
			}
		case slices.Contains(loginFiles, name) || slices.ContainsFunc(policy.LoginFiles, func(login string) bool { return strings.HasPrefix(name, login) }):
			if !kind.IsRegular() {
				odd = append(odd, strconv.Quote(name)+" (not a plain file)")
			}
		default:
			odd = append(odd, strconv.Quote(name))
		}
	}
	if len(odd) == 0 {
		return nil
	}
	said := strings.Join(odd[:min(len(odd), shown)], ", ")
	if len(odd) > shown {
		said += fmt.Sprintf(", and %d more", len(odd)-shown)
	}
	return fmt.Errorf("the account's folder %s holds %s at its top, which Claude Code does not write there: the account is held until a person has looked at the folder, since it holds the account's login, and taken out what is not Claude Code's", login, said)
}

// lockListed is called between the account's folder's listing and the open of
// a lock folder it listed, with the folder's path; a test stands in for it to
// change what stands at the name meanwhile.
var lockListed = func(string) {}

// lockHolds names what the lock folder name at the top of the account's
// folder login holds, at most limit of its names, as checkLoginFolder names an
// entry, or none for an empty one. The names are read through a handle of the
// folder itself that follows no link, and nothing in it is opened. A lock
// gone since the folder was listed, as another run's renewal gives it back,
// holds nothing, and whatever stands at the name in its place is held to the
// lock's kinds (lockSwapped).
func lockHolds(login, name string, limit int) []string {
	unlisted := []string{strconv.Quote(name) + " (a lock folder that could not be listed)"}
	path := filepath.Join(login, name)
	lockListed(path)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return lockSwapped(path, name, err, unlisted)
	}
	defer f.Close()
	names, err := f.Readdirnames(limit)
	if err != nil && !errors.Is(err, io.EOF) {
		return unlisted
	}
	var odd []string
	for _, held := range names {
		odd = append(odd, strconv.Quote(name+"/"+held)+" (in a lock folder, which Claude Code leaves empty)")
	}
	return odd
}

// lockSwapped is what lockHolds says of the lock name at path, listed as a
// folder, that its open as a folder refused with err: nothing where the name
// is gone, or holds a plain file, a lock taken as a file; a link, or anything
// but a plain file or a folder, named as checkLoginFolder names it; and
// unlisted for a folder that still could not be opened, or a name that could
// not be looked at.
func lockSwapped(path, name string, err error, unlisted []string) []string {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil, info.IsDir():
		return unlisted
	case info.Mode()&fs.ModeSymlink != 0:
		return []string{strconv.Quote(name) + " (a link)"}
	case !info.Mode().IsRegular():
		return []string{strconv.Quote(name) + " (not a plain file)"}
	}
	return nil
}

package policy

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The names of a subscription account's folder that a Builder's boundary
// opens, as the pinned CLI was seen to use them. LoginFiles are the login
// file, the renewal's two locks, each a plain file or a folder, and the lock's
// owner file, opened to reading and writing, each also with a trailing * for
// the files the CLI saves through beside them: a renewal the boundary cannot
// save goes through at the vendor all the same, which revokes the old login,
// and every Builder on the account then fails until the person signs in
// again, so none may be left out. The CLI's own state file is opened to
// reading alone, and the run's own history (LoginOpening): its folder under
// LoginProjects and its session's under LoginSessionEnv. The folders every
// session of the account shares, shell-snapshots/ and sessions/, are not
// opened: a command of one run could write a file there that another live run
// runs before each of its commands. The CLI carries on without them.
var (
	LoginFiles    = []string{".credentials.json", ".oauth_refresh.lock", ".oauth_refresh.lock.owner", ".storage-write.lock"}
	loginReadOnly = ".claude.json"
)

// The folders of an account's folder that hold each session's history: its
// transcripts under projects/, in a folder per work folder (HistoryFolder),
// and its environment under session-env/, in a folder per session, named by
// the session's ID, which is the run's. A session cannot make either where it
// is opened only a folder inside it, so the launch makes both first.
const (
	LoginProjects   = "projects"
	LoginSessionEnv = "session-env"
)

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// HistoryFolder is the name Claude Code gives a work folder's history folder
// under its config folder's projects/: the folder's path with every character
// but a letter or a digit made a dash. A run's clone is a folder no other
// run's is, so its history folder is the run's alone.
func HistoryFolder(clone string) string { return nonAlnum.ReplaceAllString(clone, "-") }

// LoginOpening is what a Builder's boundary opens in the subscription
// account's folder login for the session session in the clone clone: each
// name joined to the folder as it is written. Where a session leaves a link at
// one of them, the runtime keeps the link's own spelling for a target outside
// what it opens, so the link opens no file elsewhere to the next session; and
// the launch refuses a folder holding a link at its top (claudecode's
// checkLoginFolder).
func LoginOpening(login, clone, session string) (read, write []string) {
	write = loginWrites(login)
	write = append(write, filepath.Join(login, LoginProjects, HistoryFolder(clone)), filepath.Join(login, LoginSessionEnv, session))
	return append(slices.Clone(write), filepath.Join(login, loginReadOnly)), write
}

// loginWrites are LoginFiles joined to the account's folder login, each also
// with its trailing *.
func loginWrites(login string) []string {
	var write []string
	for _, name := range LoginFiles {
		write = append(write, filepath.Join(login, name), filepath.Join(login, name)+"*")
	}
	return write
}

// ClaudeSignIn is the boundary `saasy login claude` runs the pinned Claude
// Code's sign-in in: every root a session's boundary closes to reading, the
// home folder and the config root among them, and the credentials folder;
// the account's folder login opened again whole, to read and write, since the
// sign-in writes the login and the state file there; the CLI's own folder,
// cli, to read; the sign-in's temporary folder, tmp, to read and write, and
// the empty folder it is started in, start, to read; every folder the
// runtime would make writable on its own account closed to writes; hosts; and
// a terminal of its own and local listening, which the vendor's sign-in may
// use for its browser's callback. Every path is canonical.
func ClaudeSignIn(home, root, credentials, login, cli, tmp, start string, hosts []string) Confinement {
	return Confinement{
		DenyRead:     dedupe(concat([]string{home}, userDataRoots, []string{root, credentials})),
		AllowRead:    []string{login, cli, tmp, start},
		AllowWrite:   []string{login, tmp},
		DenyWrite:    runtimeWritePaths(home),
		Hosts:        hosts,
		Pty:          true,
		LocalBinding: true,
	}
}

// ClaudeSignOut is the boundary `saasy login claude` runs the pinned Claude
// Code's sign-out in, before a sign-in over a login and with --remove:
// ClaudeSignIn's, but the account's folder login
// opened by the names a Builder's boundary opens of its login (LoginFiles,
// each with its trailing *, to read and write, and the state file to read
// alone) and nothing else of it, with no terminal of its own and no local
// listening.
func ClaudeSignOut(home, root, credentials, login, cli, tmp, start string, hosts []string) Confinement {
	write := loginWrites(login)
	return Confinement{
		DenyRead:   dedupe(concat([]string{home}, userDataRoots, []string{root, credentials})),
		AllowRead:  concat(write, []string{filepath.Join(login, loginReadOnly), cli, tmp, start}),
		AllowWrite: append(write, tmp),
		DenyWrite:  runtimeWritePaths(home),
		Hosts:      hosts,
	}
}

// loginPaths holds a subscription account's run to where its folder may be,
// and returns what the boundary opens in it: the folder is a folder of the
// config root's Claude logins folder, logins/claude/, by a path no name of
// which the sandbox reads as a pattern; it neither is, holds, nor lies in the
// run's own config folder, config, which the boundary opens whole; and the
// session's ID is one name of the same kind.
func loginPaths(p Policy, root, clone, config string) (read, write []string, err error) {
	login := filepath.Clean(p.Login)
	switch {
	case !filepath.IsAbs(p.Login):
		return nil, nil, fmt.Errorf("policy: the account's folder %q must be given as an absolute path", p.Login)
	case filepath.Dir(login) != claudeLoginsOf(root):
		return nil, nil, fmt.Errorf("policy: the account's folder %s must be a folder of %s, by its own name and through no link: the floor closes the logins folder around it to every session", login, claudeLoginsOf(root))
	case within(login, config) || within(config, login):
		return nil, nil, fmt.Errorf("policy: the run's vendor config directory %s is, holds, or lies in the account's folder %s, which the boundary opens by name alone: the config directory is the run's own, the one its load proof runs on", config, login)
	case strings.ContainsAny(login, "*?[]"):
		return nil, nil, fmt.Errorf("policy: the account's folder %s holds a character the sandbox reads as a pattern; the names it opens in it cannot be written", login)
	case p.Session == "" || p.Session == "." || p.Session == ".." || strings.ContainsAny(p.Session, "/*?[]"):
		return nil, nil, fmt.Errorf("policy: the session's ID %q is not one name with no character the sandbox reads as a pattern; its folder in the account's folder's %s cannot be opened", p.Session, LoginSessionEnv)
	}
	read, write = LoginOpening(login, clone, p.Session)
	return read, write, nil
}

// loginsOf is the logins folder under the root root, and claudeLoginsOf the
// folder of it that holds the subscription accounts' folders.
func loginsOf(root string) string       { return config.Paths{Root: root}.Logins() }
func claudeLoginsOf(root string) string { return config.Paths{Root: root}.ClaudeLogins() }

// closesLogins holds the boundary c closed to the logins folder under root
// but for own, the names a run opens in its own account's folder: no other
// path it opens, to read or to write, is the folder, holds it, or lies in it,
// whatever a preset or a read-only folder names. The root around it is
// closed whole already.
func closesLogins(root string, own []string, c Confinement) error {
	logins := loginsOf(root)
	for _, open := range concat(c.AllowRead, c.AllowWrite) {
		if !slices.Contains(own, open) && (within(open, logins) || within(logins, open)) {
			return fmt.Errorf("policy: the boundary opens %s, which is, holds, or lies in the logins folder %s: the accounts' folders are closed to every session, and a Builder on a subscription account is opened its own folder's names alone", open, logins)
		}
	}
	return nil
}

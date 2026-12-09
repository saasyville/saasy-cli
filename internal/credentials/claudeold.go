package credentials

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// The layout before the Claude logins folder had a folder of its own kept
// each subscription account's folder, and the files beside it, directly in
// the logins folder. saasy moves none of it to the new place: a login is
// signed out and removed with the saasy that made it, and signed in afresh
// at the new place. What is left is found by name and by what a folder holds
// at its top, looked at and never opened, and is refused by `saasy login
// claude` and warned of by the lists.

// claudeOwnFiles are the files Claude Code writes at the top of an account's
// folder that tell a folder of the old layout: its state file and its login.
var claudeOwnFiles = []string{".claude.json", policy.LoginFiles[0]}

// OldLogin is one thing the old layout left in the logins folder: a folder
// that holds Claude Code's own files at its top, logins/claude/ itself among
// them where its own top holds them, or a file of an account's sign-in time,
// sign-out time, or lock.
type OldLogin struct {
	Path   string
	Folder bool
}

// Warning says what o is and how to clear it, which saasy leaves to a person:
// a folder removed by hand and its login removed on claude.ai, where it stays
// live until it is signed out, and a file removed.
func (o OldLogin) Warning(p config.Paths) string {
	if o.Folder {
		return fmt.Sprintf("%s is a Claude account's folder of the layout before this saasy's, which kept each one directly in %s, where this saasy keeps it in %s, and nothing moves it there: remove it by hand (`rm -r %s`), and remove its login on claude.ai (Settings > Account, \"Where you're logged in\"), since a login left in it stays live at Anthropic until it is signed out; then `saasy login claude <account>` signs the account in at its new place", written(o.Path), written(p.Logins()), written(p.ClaudeLogins()), shellWord(o.Path))
	}
	return fmt.Sprintf("%s is a Claude account's sign-in time, sign-out time, or lock of the layout before this saasy's, which kept them directly in %s, where this saasy keeps them in %s: remove it (`rm %s`)", written(o.Path), written(p.Logins()), written(p.ClaudeLogins()), shellWord(o.Path))
}

// OldLogins are what the old layout left directly in p's logins folder, in
// the order of their names: none where the folder is not there.
func OldLogins(p config.Paths) ([]OldLogin, error) {
	entries, err := os.ReadDir(p.Logins())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the logins folder %s could not be listed, so whether it holds a Claude login of the layout before this saasy's is not known: %w", written(p.Logins()), err)
	}
	var old []OldLogin
	for _, e := range entries {
		path := filepath.Join(p.Logins(), e.Name())
		switch {
		case e.IsDir() && holdsClaudeFiles(path):
			old = append(old, OldLogin{Path: path, Folder: true})
		case e.IsDir():
		case strings.HasSuffix(e.Name(), config.SignedInSuffix), strings.HasSuffix(e.Name(), config.SignedOutSuffix), strings.HasSuffix(e.Name(), config.LoginLockSuffix):
			old = append(old, OldLogin{Path: path})
		}
	}
	return old, nil
}

// OldLoginWarnings are the warnings of OldLogins, or the one line that says
// the logins folder could not be looked at, for the lists.
func OldLoginWarnings(p config.Paths) []string {
	old, err := OldLogins(p)
	if err != nil {
		return []string{err.Error()}
	}
	said := []string{}
	for _, o := range old {
		said = append(said, o.Warning(p))
	}
	return said
}

// RefuseOldLogins refuses a sign-in or a removal while the logins folder holds
// a folder of the old layout, or cannot be looked at: the new account's
// folder would be made beside or inside a login that is still live.
func RefuseOldLogins(p config.Paths) error {
	old, err := OldLogins(p)
	if err != nil {
		return fmt.Errorf("%w; nothing was signed in or out", err)
	}
	for _, o := range old {
		if o.Folder {
			return fmt.Errorf("%s. Nothing was signed in or out: saasy login claude runs once no folder of that layout is left", o.Warning(p))
		}
	}
	return nil
}

// holdsClaudeFiles reports whether dir holds one of Claude Code's own files
// at its top, by its entry alone: nothing in it is opened.
func holdsClaudeFiles(dir string) bool {
	for _, name := range claudeOwnFiles {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

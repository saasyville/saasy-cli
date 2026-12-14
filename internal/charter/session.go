package charter

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// What saasy says of the Architect's session on this machine beside the
// charter: the folders `saasy architect` launches the session with, the
// user's instructions file the read fence withholds, and the files of git's
// own that the floor hides from it. `charter status` prints each, and `saasy
// architect` passes the folders and warns of the instructions file.

// Folders are the folders of a project's Architect session on this machine,
// as SessionFolders finds them.
type Folders struct {
	// Add are the folders the session is launched with, one --add-dir each.
	Add []string
	// Missing are those not there, which a launch leaves out, since the
	// vendor is handed no folder that does not exist.
	Missing []string
	// LeftOut are the grants and reads that are there and whose real location
	// holds a character a permission rule cannot carry, which the launch and
	// the floor leave out.
	LeftOut []LeftOut
}

// LeftOut is a grant or a read the session is not handed, nor its floor
// names, since a permission rule cannot carry where it leads
// (policy.GrantedAt). Folder is as the config names it, Real where it leads,
// and Characters what of Real a rule cannot carry.
type LeftOut struct {
	Folder     string `json:"folder"`
	Real       string `json:"real"`
	ReadOnly   bool   `json:"read_only"`
	Characters string `json:"characters"`
}

// Warning is what `saasy architect` and `charter status` say of a folder left
// out, with what mends it, written out.
func (l LeftOut) Warning() string {
	what, key := "grant", "architect_grants"
	if l.ReadOnly {
		what, key = "read", "architect_reads"
	}
	at := l.Folder
	if l.Real != l.Folder {
		at += ", which leads to " + l.Real + ","
	}
	return cli.WrittenOut(fmt.Sprintf("the %s %s holds %s, which a permission rule cannot carry as written: the Architect's session is not handed it. Move the folder to a plainer path, or take it out of the project's %s in the machine's config", what, at, policy.Characters(l.Characters), key))
}

// SessionFolders are the folders the project's Architect session is launched
// with, one --add-dir each, beside the workspace it starts in: under the
// floor's read fence the vendor counts no folder the workspace's settings
// name, so a session's folders come from its launch alone. They are the
// studio, the project's architect folder (the session's records clone and
// its index), the charter's folder, the machine's records folder, the
// project's pulls folder (the copies of the pull requests' commits for the
// reads, config.Paths.Pulls), the config's own folder, then each of the
// machine's grants, then each of its reads (config.Project.Grants), each by
// its real location, none twice. The floor closes the studio's git folder,
// the charter's, the records', the pulls folder, the config's, and each read
// to writes; nothing else under the config root is opened. A grant or a read
// is judged as the floor judges it (policy.GrantedAt): one that is not there
// is missing, and one whose real location a rule cannot carry is left out.
//
// saasy's own six are held by where they lead, as a grant is: err names
// each that leads anywhere under the config root but its own place (its path
// under the root, the root's own links resolved), or outside the root to the
// root or a folder that holds it, so that a link at one cannot open the root
// whole; and each name there that is no folder. Such a folder is not among
// Add.
func SessionFolders(p config.Paths, project string, grants []config.Grant) (Folders, error) {
	f := Folders{Add: []string{}}
	add := func(real string) {
		if !slices.Contains(f.Add, real) {
			f.Add = append(f.Add, real)
		}
	}
	realRoot, _ := filepath.EvalSymlinks(p.Root)
	var refused []string
	for _, dir := range []string{p.Studio(project), p.Architect(project), p.Charter(project), p.Records(project), p.Pulls(project), p.ConfigDir()} {
		real, err := filepath.EvalSymlinks(filepath.Clean(dir))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			f.Missing = append(f.Missing, dir)
		case err != nil:
			refused = append(refused, fmt.Sprintf("%s cannot be looked at (%v)", dir, err))
		default:
			if why := ownPlace(p.Root, realRoot, dir, real); why != "" {
				refused = append(refused, why)
				continue
			}
			add(real)
		}
	}
	for _, g := range grants {
		switch real, uncarried := policy.GrantedAt(g.Folder); {
		case real == "":
			f.Missing = append(f.Missing, g.Folder)
		case uncarried != "":
			f.LeftOut = append(f.LeftOut, LeftOut{Folder: g.Folder, Real: real, ReadOnly: g.ReadOnly, Characters: uncarried})
		default:
			add(real)
		}
	}
	if len(refused) > 0 {
		return f, fmt.Errorf("%s: each of saasy's own folders of the session is its own place under the config root, or a folder outside it that does not hold it, so that the session reaches nothing else of the root. Put the folder itself there", cli.WrittenOut(strings.Join(refused, "; ")))
	}
	return f, nil
}

// ownPlace says why one of saasy's own folders, dir, which leads to real, is
// not handed to the session, "" when it may be.
func ownPlace(root, realRoot, dir, real string) string {
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return dir + " is not a folder"
	}
	if rel, err := filepath.Rel(root, dir); err == nil && realRoot != "" && real == filepath.Join(realRoot, rel) {
		return ""
	}
	switch config.RootRelation(real, root) {
	case "is":
		return dir + " leads to " + real + ", the config root itself"
	case "inside":
		return dir + " leads to " + real + ", under the config root and not its own place"
	case "holds":
		return dir + " leads to " + real + ", which holds the config root"
	}
	return ""
}

// under reports whether path is dir or lies in it. Both are clean.
func under(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// HarnessUserDir is the harness's user folder, whose settings file and
// instructions file it loads: configDir, CLAUDE_CONFIG_DIR's value, where
// that is set, and otherwise ~/.claude under home.
func HarnessUserDir(home, configDir string) string {
	if configDir != "" {
		return configDir
	}
	return filepath.Join(home, ".claude")
}

// InstructionsOutside reports the user's instructions file, CLAUDE.md in the
// harness's user folder dir (HarnessUserDir), and where it leads, when a link
// on its way, the file itself or the folder, leads it outside the folders the
// session reads (the workspace and SessionFolders), a chain of links followed
// to its end: the vendor withholds such a file under the read fence, and the
// session starts without it. "" for a regular file in a folder that is no
// link, for no file, and for one this process may not look at, as from the
// Architect's own session, and for a link that leads nowhere, which no
// session loads.
func InstructionsOutside(dir string, folders []string) (file, target string) {
	file = filepath.Join(dir, "CLAUDE.md")
	linked := false
	for _, path := range []string{file, dir} {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			linked = true
		}
	}
	target, err := filepath.EvalSymlinks(file)
	if !linked || err != nil {
		return "", ""
	}
	for _, dir := range folders {
		if real, err := filepath.EvalSymlinks(dir); err == nil && under(target, real) {
			return "", ""
		}
	}
	return file, target
}

// InstructionsWarning is what saasy says of a file InstructionsOutside found,
// with its fix: the file itself in place of the link. saasy hands the session
// no instructions of its own.
func InstructionsWarning(file, target string) string {
	return fmt.Sprintf("%s leads to %s through a link, outside the folders the Architect's session reads, and the harness withholds it under the read fence: the session starts without your own instructions. Put a regular file there, in a folder that is no link, a copy of what it leads to, to have it loaded", printable(file), printable(target))
}

// plainWord is a word a shell reads as it is.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9._/@%+=:,-]+$`)

// ShellWord is a path as a shell word: as it is when it is plain, in single
// quotes when every character of it prints, and otherwise in ANSI-C quoting,
// $'...', which bash and zsh both read back byte for byte: every byte of a
// character that does not print (cli.Unseen, a variation selector and a
// Hangul filler among them) written as an escape (\t, \x1b), a quote and a
// backslash escaped, and a ! written \x21, since interactive bash before 4.4
// (macOS's /bin/bash) expands a ! after \' from its history, so that no
// control character reaches the terminal and the word is the folder.
func ShellWord(path string) string {
	if plainWord.MatchString(path) {
		return path
	}
	if utf8.ValidString(path) && strings.IndexFunc(path, cli.Unseen) < 0 {
		return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(path); {
		r, size := utf8.DecodeRuneInString(path[i:])
		switch {
		case r == '\'' || r == '\\':
			b.WriteString(`\` + string(r))
		case r == '!':
			b.WriteString(`\x21`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case (r != utf8.RuneError || size > 1) && !cli.Unseen(r):
			b.WriteString(path[i : i+size])
		default:
			for _, c := range []byte(path[i : i+size]) {
				fmt.Fprintf(&b, `\x%02x`, c)
			}
		}
		i += size
	}
	return b.String() + "'"
}

// gitConfigFiles are the files git reads in ~/.config/git by default.
var gitConfigFiles = []string{"config", "ignore", "attributes"}

// hiddenGitFiles lists the files git reads that the home folder's
// .config/git holds. The floor closes ~/.config whole to the session's
// commands, and a denyRead over a file wins over the vendor's own reopening
// of these three, so git in the session stops on a config it cannot read
// and may warn on the others; git's config at ~/.gitconfig mends it.
// unchecked is that folder when this process could not look in it, as from
// the Architect's own session under the floor, and nothing is listed then.
func hiddenGitFiles(home string) (found []string, unchecked string) {
	dir := filepath.Join(home, ".config", "git")
	found = []string{}
	for _, name := range gitConfigFiles {
		path := filepath.Join(dir, name)
		_, err := os.Lstat(path)
		switch {
		case err == nil:
			found = append(found, path)
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		default:
			return []string{}, dir
		}
	}
	return found, ""
}

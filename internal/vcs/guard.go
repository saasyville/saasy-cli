package vcs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// A repository saasy syncs is a folder somebody else can write: the Chief,
// and for the records and the studio the Architect's session too. Hooks, the
// file monitor, and the system and global config are off on every call
// (call). The repository's own config file is not, and it can name a command
// git runs: a filter, an ssh command, a signing program, a file to include.
// It can also point origin somewhere else. git has no switch that ignores
// that file, and a list of the keys that are dangerous would have to be kept
// complete. So the file is held to the keys git and saasy write there, and a
// repository whose config holds anything else is refused before any other
// git call is made in it.

// standardFetch is the fetch refspec git writes for a clone's origin.
const standardFetch = "+refs/heads/*:refs/remotes/origin/*"

// OwnConfigError is the refusal of a repository whose own git config, or
// whose git folder, is not what saasy runs git in.
type OwnConfigError struct {
	// Dir is the repository.
	Dir string
	// What is what was found, and Fix what puts it right.
	What string
	Fix  string
}

func (e *OwnConfigError) Error() string {
	return fmt.Sprintf("%s: %s. saasy runs git in this folder with your rights, and its own git config can name a command git then runs, or send a fetch somewhere else, so no git command was run there. If you did not put this there yourself, read %s before anything else. %s", e.Dir, e.What, filepath.Join(e.Dir, ".git", "config"), e.Fix)
}

// Guard is what a command does in a held repository before anything else:
// its git folder and its own git config are held to what saasy expects
// (CheckOwnConfig, with the repository's Origin), which every later git call
// does again, and its index must hold no repository inside it (noSubmodules).
//
// None of this makes a git folder somebody else can write a safe place to
// run git in: git does not claim to be safe there, and such a folder can
// hold more than any list of checks names. What makes it safe is that nobody
// else can write it. This is the second line.
func (r Repo) Guard(ctx context.Context) error {
	if err := r.CheckOwnConfig(ctx, r.Origin); err != nil {
		return err
	}
	return r.noSubmodules(ctx, "")
}

// noRedirects refuses a repository whose git folder holds one of the files
// that send git somewhere else, or give it another history, with no key in
// the config.
//
// A grafts file or a shallow file gives commits other parents than they
// have, and git's answer to "which side has commits the other lacks" follows
// them: with one, a clone that holds a commit origin does not was counted
// level with origin. A commondir file sends git to another folder for its
// config, its objects, and its refs, and a commit then writes there. An
// alternates file has git read another folder's objects as this
// repository's. A file under remotes/ or branches/ is git's oldest way of
// naming a remote. saasy makes full clones that hold their own objects and
// writes none of these.
func (r Repo) noRedirects() error {
	gitDir := filepath.Join(r.Dir, ".git")
	for name, why := range map[string]string{
		filepath.Join("info", "grafts"): "which gives commits other parents than they have",
		"shallow":                       "which gives commits other parents than they have",
		filepath.Join("objects", "info", "alternates"):      "which has git read another folder's objects as this repository's",
		filepath.Join("objects", "info", "http-alternates"): "which has git read another place's objects as this repository's",
	} {
		path := filepath.Join(gitDir, name)
		if info, err := os.Lstat(path); err == nil && (!info.Mode().IsRegular() || info.Size() > 0) {
			return &OwnConfigError{Dir: r.Dir, What: "its git folder holds " + name + ", " + why, Fix: "A repository saasy syncs is a full clone that holds its own objects: read " + path + ", then remove it."}
		}
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "commondir")); err == nil {
		return &OwnConfigError{Dir: r.Dir, What: "its git folder holds a commondir file, which sends git to another folder for its config, objects, and refs", Fix: "A repository saasy syncs holds its own: remove " + filepath.Join(gitDir, "commondir") + "."}
	}
	// saasy fetches from and pushes to the URL the machine's config names and
	// no other (fetchArgs, PushCommit); a repository that names a remote in a
	// file is refused, so that a git command typed by hand does not go
	// somewhere else either.
	for _, name := range []string{"remotes", "branches"} {
		path := filepath.Join(gitDir, name)
		if entries, err := os.ReadDir(path); err == nil && len(entries) > 0 {
			return &OwnConfigError{Dir: r.Dir, What: "its git folder names a remote in a file under " + name + "/, where no key of the config shows it", Fix: "Read what is in " + path + ", then remove it: a repository saasy syncs has the one origin its config names."}
		} else if info, lerr := os.Lstat(path); err != nil && lerr == nil && !info.IsDir() {
			return &OwnConfigError{Dir: r.Dir, What: "its git folder holds " + name + ", which is not a folder", Fix: "Remove " + path + "."}
		}
	}
	return nil
}

// symrefRe is a symbolic ref as saasy runs git with one: it names a ref
// under refs/, each part of whose name is a plain one. headRe is the same
// for HEAD, which names a branch. idRe is a ref that holds a commit.
var (
	symrefRe = regexp.MustCompile(`^ref: refs(/[A-Za-z0-9_][A-Za-z0-9._-]*)+\n?$`)
	headRe   = regexp.MustCompile(`^ref: refs/heads(/[A-Za-z0-9_][A-Za-z0-9._-]*)+\n?$`)
	idRe     = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?\n?$`)
)

// maxRef bounds what is read of a file that holds a ref.
const maxRef = 4096

// looseRe is the name of a folder of loose objects.
var looseRe = regexp.MustCompile(`^[0-9a-f]{2}$`)

// plainRef refuses a file that holds a symbolic ref naming anything but a
// ref with a plain name. A symbolic ref is a plain file that names a path,
// and git writes the path it names: with HEAD as
// "ref: refs/heads/../../../../x", a commit made the file x four folders up.
// HEAD must name a branch, or hold a commit. A file that is gone is another
// git's lock, and is passed over.
func (r Repo) plainRef(path string, head bool) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !head {
			return nil
		}
		return fmt.Errorf("%s is not a git repository: %w", r.Dir, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxRef+1))
	if err != nil {
		return err
	}
	content := string(raw)
	switch {
	case head && (headRe.MatchString(content) || idRe.MatchString(content)):
		return nil
	case !head && (!strings.HasPrefix(content, "ref:") || symrefRe.MatchString(content)):
		return nil
	}
	shown := printable(strings.TrimSpace(content), 160)
	if head {
		return &OwnConfigError{Dir: r.Dir, What: "its HEAD, " + path + ", holds " + shown + ", which names no branch by a plain name and is no commit; git writes the path a ref names", Fix: "Read the file, then put back what belongs there: `ref: refs/heads/main`."}
	}
	return &OwnConfigError{Dir: r.Dir, What: "its git folder holds at " + path + " a ref that names " + shown + ", which is no ref with a plain name, and git writes the path a ref names", Fix: "Read the file, then remove it or put back the commit it held."}
}

// SubmoduleError is the refusal of a repository that holds another one
// inside it.
type SubmoduleError struct {
	Dir string
	// Path is the folder inside Dir; Where says what holds it.
	Path  string
	Where string
}

func (e *SubmoduleError) Error() string {
	return fmt.Sprintf("%s: %s holds a repository inside this one, at %s (a submodule). git runs inside such a folder under that folder's own git config, which nothing has checked, and a repository saasy syncs holds none, so no further git command was run there. If you did not put it there yourself, look at the folder before anything else. %s", e.Dir, e.Where, printable(e.Path, 160), e.fix())
}

func (e *SubmoduleError) fix() string {
	if e.Where == "its index" {
		return fmt.Sprintf("Take it out of the index with `git -C %s rm --cached -- %s`, and move the folder away.", e.Dir, printable(e.Path, 160))
	}
	return "It is not pulled: remove it from the branch on origin."
}

// noSubmodules refuses the repository when rev's tree, or its index when
// rev is empty, holds a repository inside it: an entry of git's mode 160000.
// With one in the index and a repository in the folder it names, `git add`
// and a merge start git inside that folder, under that folder's own config,
// which can name a command. The flags and the environment of the outer call
// do not reach it, and CheckOwnConfig reads the outer config only. Listing
// the index or a tree reads names and enters nothing.
func (r Repo) noSubmodules(ctx context.Context, rev string) error {
	args, where := []string{"ls-files", "--stage", "-z"}, "its index"
	if rev != "" {
		args, where = []string{"ls-tree", "-r", "-z", rev}, "origin's branch"
	}
	out, err := r.git(ctx, args...)
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(out, "\x00") {
		if strings.HasPrefix(entry, "160000 ") {
			_, path, _ := strings.Cut(entry, "\t")
			return &SubmoduleError{Dir: r.Dir, Path: path, Where: where}
		}
	}
	return nil
}

// CheckOwnConfig refuses the repository unless its own config file holds
// only the keys git writes when it makes a repository or a clone, with the
// values saasy expects, and a commit identity. remote is the URL the
// machine's config names for the repository's origin, or "" for a repository
// with none: the origin's URL must be that one.
//
// It is the first git call a command makes in a repository, and for a held
// repository it comes before every later one as well (Repo.Held). Listing a
// config runs nothing the config names.
func (r Repo) CheckOwnConfig(ctx context.Context, remote string) error {
	gitDir := filepath.Join(r.Dir, ".git")
	info, err := os.Lstat(gitDir)
	if err != nil {
		return fmt.Errorf("%s is not a git repository: %w", r.Dir, err)
	}
	if !info.IsDir() {
		return &OwnConfigError{Dir: r.Dir, What: "its .git is not a folder (a link or a file is there), so its git folder is somewhere else", Fix: "saasy runs git only in a repository that holds its own git folder: put the repository's own .git folder back."}
	}
	// Nothing in the git folder may be a link, of either kind: git writes
	// its own files there by name, and through a link it writes a file
	// somewhere else. Nor may a file there send git to another folder, or a
	// ref name a path.
	if err := r.noLinks(); err != nil {
		return err
	}
	if err := r.noRedirects(); err != nil {
		return err
	}
	if err := r.plainRef(filepath.Join(gitDir, "HEAD"), true); err != nil {
		return err
	}
	// The ceiling keeps git from taking a repository further up for this one
	// when the folder's own .git is not a repository.
	out, err := call{profile: local, dir: r.Dir, env: []string{ceiling(r.Dir)}}.
		run(ctx, "config", "--local", "--no-includes", "--null", "--list")
	if err != nil {
		return fmt.Errorf("reading the git config of %s: %w", r.Dir, err)
	}
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		// A key with no value is a boolean written in short: true.
		key, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			value = "true"
		}
		if err := r.checkOwnKey(key, value, remote); err != nil {
			return err
		}
	}
	return nil
}

// checkOwnKey holds one key of a repository's own config to what is
// expected there. git prints a section and a variable in lower case and a
// subsection as written.
func (r Repo) checkOwnKey(key, value, remote string) error {
	shown := printable(key, 120) + " = " + printable(value, 200)
	// By editing the file, not by a git command: a git command typed in this
	// folder runs under the very config that is being refused.
	unset := fmt.Sprintf("Remove the line for %s from %s with an editor.", printable(key, 120), filepath.Join(r.Dir, ".git", "config"))
	refuse := func(why string) error {
		return &OwnConfigError{Dir: r.Dir, What: "its own git config holds " + shown + ", " + why, Fix: unset}
	}
	switch key {
	case "core.filemode", "core.ignorecase", "core.precomposeunicode", "core.symlinks":
		if !isBool(value) {
			return refuse("which is not the true or false git writes there")
		}
	case "core.logallrefupdates":
		if !isBool(value) && strings.ToLower(value) != "always" {
			return refuse("which is not a value git writes there")
		}
	case "core.repositoryformatversion":
		// Version 1 is what turns on a repository's extensions.
		if value != "0" {
			return refuse("and saasy runs git only in a repository of format 0, which has no extensions")
		}
	case "core.bare":
		if !isFalse(value) {
			return refuse("and a repository saasy syncs has a work tree")
		}
	case "user.name", "user.email":
		// A person's identity for commits made by hand. saasy passes its own
		// on every call.
	case "remote.origin.url":
		if remote == "" {
			return &OwnConfigError{Dir: r.Dir, What: "its own git config holds " + shown + ", and this machine's config.toml names no remote for this repository", Fix: "If the repository is to have this origin, name it in config.toml; otherwise remove the [remote \"origin\"] section from " + filepath.Join(r.Dir, ".git", "config") + " with an editor."}
		}
		if value != remote {
			return &OwnConfigError{Dir: r.Dir, What: "its origin is " + printable(value, 200) + ", and this machine's config.toml names " + remote + " for this repository", Fix: "Make the two agree: the url under [remote \"origin\"] in " + filepath.Join(r.Dir, ".git", "config") + ", or the remote in config.toml."}
		}
	case "remote.origin.fetch":
		if value != standardFetch {
			return refuse("which is not the refspec git writes for a clone (" + standardFetch + ")")
		}
	default:
		// Which branch of origin a branch follows, as git writes it for a
		// clone and for a branch made from one of origin's: for any branch,
		// since a clone of an empty remote names its first branch as the
		// remote or the user's config says. Neither key can name a command.
		name, isBranch := strings.CutPrefix(key, "branch.")
		if tracked, ok := strings.CutSuffix(name, ".remote"); isBranch && ok && tracked != "" {
			if value != "origin" {
				return refuse("and a branch of a repository saasy syncs follows origin and no other remote")
			}
			return nil
		}
		if tracked, ok := strings.CutSuffix(name, ".merge"); isBranch && ok && tracked != "" {
			if !strings.HasPrefix(value, "refs/heads/") {
				return refuse("which is not a branch of origin")
			}
			return nil
		}
		return refuse("a key saasy does not expect there")
	}
	return nil
}

func isBool(value string) bool {
	switch strings.ToLower(value) {
	case "true", "yes", "on", "1":
		return true
	}
	return isFalse(value)
}

func isFalse(value string) bool {
	switch strings.ToLower(value) {
	case "false", "no", "off", "0":
		return true
	}
	return false
}

// A remote is one of three things, told apart by how it is written and never
// by what is on the disk: a URL with a scheme (https://host/org/repo.git), an
// address in ssh's short form (git@host:org/repo.git), or a folder on this
// machine, written as an absolute path. Were it asked of the disk, at every
// use, relative to wherever saasy was started, a folder named like the URL,
// under the folder the Chief happened to be in, would take the place of
// origin.

// scpLikeRe is ssh's short form: a host, with a user or without, a colon,
// and a path, with no slash before the colon.
var scpLikeRe = regexp.MustCompile(`^[A-Za-z0-9._~-]+(@[A-Za-z0-9._-]+)?:[^/:].*$|^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:.+$`)

// schemeRe is a URL with one of the schemes git fetches over.
var schemeRe = regexp.MustCompile(`^(https|http|ssh|git|file)://[^\s]+$`)

// CheckRemote holds a remote, as a config keeps it, to one of the three
// forms. An empty one is a repository with no remote.
func CheckRemote(remote string) error {
	switch {
	case remote == "":
		return nil
	case strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, "\x00\n\r\t "):
		return fmt.Errorf("the remote %q is not a git URL or a path", printable(remote, 200))
	case filepath.IsAbs(remote):
		if filepath.Clean(remote) != remote {
			return fmt.Errorf("the remote %q is a path that is not written plainly (a dot-dot, a doubled or a trailing slash)", printable(remote, 200))
		}
		return nil
	case schemeRe.MatchString(remote), scpLikeRe.MatchString(remote):
		return nil
	}
	return fmt.Errorf("the remote %q is neither a URL (https://host/org/repo.git, git@host:org/repo.git) nor the absolute path of a folder on this machine. A folder is named by its absolute path: a relative one would mean another folder from wherever saasy is started", printable(remote, 200))
}

// NormalizeRemote is CheckRemote for a remote a person has just typed: one
// written as a relative path, opening with ./ or ../, is made absolute from
// the folder the command was started in, once, here. Nothing is asked of the
// disk.
func NormalizeRemote(typed string) (string, error) {
	if strings.HasPrefix(typed, "./") || strings.HasPrefix(typed, "../") {
		abs, err := filepath.Abs(typed)
		if err != nil {
			return "", err
		}
		typed = abs
	}
	if err := CheckRemote(typed); err != nil {
		return "", fmt.Errorf("%w. On the command line, a folder under the one you are in can be written with ./ in front", err)
	}
	return typed, nil
}

// noLinks refuses a repository whose git folder holds anything but folders
// and plain files that are nobody else's. git writes its index, its refs,
// and its own bookkeeping files by their names, and several of them it
// writes in place: a ref's log is added to, the file a commit's message is
// kept in is written over. Through a symbolic link at such a name it writes
// the file the link leads to, and through a hard link the file that shares
// its content, wherever that one is. So every name in the git folder must be
// a folder, or a plain file with that one name.
//
// The whole folder is walked, before every git call. In the object store, a
// file may have more names than one: a clone of a folder shares its objects
// with that folder by hard links, and git does not write into an object that
// exists (it sets its time, and so the time of whatever shares it). That
// holds for the folders of loose objects, named by two hexadecimal digits,
// and for objects/info and objects/pack, by those very names: on a disk that
// takes Info for info, a folder objects/Info is the one git opens, and it is
// walked like any other.
//
// A file under refs/ that is a symbolic ref must name a ref (plainRef).
//
// A file that goes away while the folder is walked is another git's lock or
// temporary file, and is passed over.
func (r Repo) noLinks() error {
	gitDir := filepath.Join(r.Dir, ".git")
	var found error
	refuse := func(path, what, why string) error {
		found = &OwnConfigError{Dir: r.Dir, What: "its git folder holds " + what + " at " + path + why, Fix: "Look at what it is and where it leads, then remove it."}
		return filepath.SkipAll
	}
	err := filepath.WalkDir(gitDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if path != gitDir && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, rerr := filepath.Rel(gitDir, path)
		if rerr != nil {
			return rerr
		}
		parts := strings.Split(rel, string(filepath.Separator))
		// The part of the object store whose files may have several names.
		shared := len(parts) >= 3 && parts[0] == "objects" && (parts[1] == "info" || parts[1] == "pack" || looseRe.MatchString(parts[1]))
		switch {
		case d.IsDir():
			return nil
		case d.Type()&os.ModeSymlink != 0:
			return refuse(path, "a link", ", and git would write through it to wherever it leads")
		case !d.Type().IsRegular():
			return refuse(path, "something that is neither a folder nor a plain file", "")
		case shared:
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		// A second name for a file elsewhere is a link by another means.
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
			return refuse(path, fmt.Sprintf("a file with %d names", st.Nlink), " (a hard link: it is also a file somewhere else, and git would write into both)")
		}
		if parts[0] == "refs" {
			if err := r.plainRef(path, false); err != nil {
				found = err
				return filepath.SkipAll
			}
		}
		return nil
	})
	if found != nil {
		return found
	}
	if err != nil {
		return fmt.Errorf("%s is not a git repository: %w", r.Dir, err)
	}
	return nil
}

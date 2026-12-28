// Package credentials is the machine's credentials folder: where it is, the
// refusals every start makes for it, and the fixed secrets it may hold as
// files, sealed or plain; and Claude Code's own sign-in into a subscription
// account's folder under saasy's root. The credentials folder is closed to
// every session (the Architect's floor, a Builder's boundary, the gate's), and
// saasy never mends it: a folder or file of another owner, a wider mode, or a
// link, at the folder or anywhere in it, is refused, naming it. Each name in
// it is looked at before it is opened and held to be what was opened, so no
// file is read or written through a link.
package credentials

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// Folder is the credentials folder at Dir, a clean absolute path. Key is its
// key, opened by the caller (OpenKey), which a read of a sealed file takes;
// nil leaves a sealed folder closed. Sealing a file needs the public half
// alone. holding is how this value holds the folder's lock (Share, Alone).
type Folder struct {
	Dir     string
	Key     *Key
	turning turn
	holding hold
}

// For is the machine's folder: the config's credentials_dir, or the folder
// under the root.
func For(p config.Paths, cfg *config.Config) Folder { return Folder{Dir: cfg.Credentials(p)} }

// darwin says whether this machine keeps Time Machine's exclusions, uid is
// the user saasy runs as, and owner a name's owner as held reads it; a test
// sets them.
var (
	darwin = runtime.GOOS == "darwin"
	uid    = os.Getuid
	owner  = func(path string, st *syscall.Stat_t) uint32 { return st.Uid }
)

// written is a path or a name as a refusal says it (cli.WrittenOut).
func written(s string) string { return cli.WrittenOut(s) }

// plainWord is a word a shell reads as it is.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9._/@%+=:,-]+$`)

// shellWord is a path as a command a refusal suggests writes it: as it is
// when it is plain, else in single quotes, and written out (written).
func shellWord(path string) string {
	if plainWord.MatchString(path) {
		return path
	}
	return written("'" + strings.ReplaceAll(path, "'", `'\''`) + "'")
}

// writtenErr is an error as a refusal shows it, written out whole (written),
// so that no path inside it, a wrapped *fs.PathError's among them, reaches
// the terminal raw; errors.Is and errors.As still find what it wraps.
type writtenErr struct{ err error }

func (e writtenErr) Error() string { return written(e.err.Error()) }
func (e writtenErr) Unwrap() error { return e.err }

// Check holds the folder, when it is there, and everything in it to the
// folder's rules (held), and its parent to one no other user can write
// (parentHeld), and says whether it is there. A name a rename took away
// during the walk is gone, not a refusal. Its error is written out.
func (f Folder) Check() (bool, error) {
	there, err := f.check()
	if err != nil {
		err = writtenErr{err}
	}
	return there, err
}

func (f Folder) check() (bool, error) {
	info, err := os.Lstat(f.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("the credentials folder %s cannot be looked at: %w", written(f.Dir), err)
	}
	if err := f.held(f.Dir, info); err != nil {
		return true, err
	}
	if !info.IsDir() {
		return true, fmt.Errorf("the credentials folder %s is not a folder; put the folder itself there, or name another in credentials_dir", written(f.Dir))
	}
	if err := f.parentHeld(); err != nil {
		return true, err
	}
	return true, filepath.WalkDir(f.Dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || path == f.Dir {
			return err
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return f.held(path, info)
	})
}

// held refuses what the folder may not hold at path: a link, anything but a
// folder or a regular file, a mode wider than 0700 for a folder or 0600 for a
// file, an owner other than the user saasy runs as, or a file of more than
// one name. Each refusal names the path and what mends it, which is the
// user's to do: saasy mends nothing there.
func (f Folder) held(path string, info fs.FileInfo) error {
	where := "the credentials folder " + written(f.Dir)
	if path != f.Dir {
		where += " holds " + written(path) + ", which"
	}
	if filepath.Base(path) == ".DS_Store" {
		where += " is Finder's own file, written when the folder is opened in Finder (open it there no more), and"
	}
	mode := info.Mode()
	switch {
	case mode&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a link, and saasy never follows one there: put the file or folder itself in its place (saasy mends nothing in the folder)", where)
	case !mode.IsDir() && !mode.IsRegular():
		return fmt.Errorf("%s is neither a file nor a folder (mode %s); remove it", where, mode)
	case mode.IsDir() && mode.Perm()&^0o700 != 0:
		return fmt.Errorf("%s has mode %#o, wider than 0700: `chmod 700 %s` (saasy mends nothing in the folder)", where, uint32(mode.Perm()), shellWord(path))
	case mode.IsRegular() && mode.Perm()&^0o600 != 0:
		return fmt.Errorf("%s has mode %#o, wider than 0600: `chmod 600 %s`, or remove it (saasy mends nothing in the folder)", where, uint32(mode.Perm()), shellWord(path))
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !ok:
		return fmt.Errorf("%s cannot be told its owner", where)
	case owner(path, st) != uint32(uid()):
		return fmt.Errorf("%s is owned by user %d, not by %d, the user saasy runs as; only its owner's own may be there", where, owner(path, st), uid())
	case mode.IsRegular() && st.Nlink > 1:
		return fmt.Errorf("%s has %d names (hard links), and a file there has one: a second name is a copy by another means", where, st.Nlink)
	}
	return nil
}

// parentHeld refuses a folder whose parent, by its real location, another
// user can write, and so could put another folder in its place: one of
// another owner than the user or root, or one its group or every user may
// write, unless its sticky bit keeps each user to their own names (/tmp's).
func (f Folder) parentHeld() error {
	parent := filepath.Dir(f.Dir)
	info, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("the folder %s, which holds the credentials folder, cannot be looked at: %w", written(parent), err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !ok || st.Uid != uint32(uid()) && st.Uid != 0:
		return fmt.Errorf("the credentials folder %s is in %s, a folder of another user's, who could put another folder in its place: name a folder of your own in credentials_dir", written(f.Dir), written(parent))
	case info.Mode().Perm()&0o022 != 0 && info.Mode()&fs.ModeSticky == 0:
		return fmt.Errorf("the credentials folder %s is in %s, mode %#o, which other users can write, and so put another folder in its place: `chmod go-w %s`, or name another folder in credentials_dir", written(f.Dir), written(parent), uint32(info.Mode().Perm()), shellWord(parent))
	}
	return nil
}

// Make makes the folder where it is not there, mode 0700, with any folder
// above it that is missing, and on macOS excludes it from Time Machine
// (`tmutil addexclusion`, a sticky exclusion that needs no administrator),
// saying so: under a lock on the folder above it, so that a second maker
// waits for the first's exclusion. A folder that is there is checked, and on
// macOS refused when it is not excluded, before anything is written in it.
func (f Folder) Make(say func(string)) error {
	there, err := f.Check()
	if err != nil {
		return err
	}
	if !there {
		if err := mkdirAll(filepath.Dir(f.Dir)); err != nil {
			return writtenErr{fmt.Errorf("making the folder the credentials folder %s is in: %w", f.Dir, err)}
		}
		if there, err = f.makeHeld(say); err != nil {
			return writtenErr{err}
		}
	}
	if !darwin || !there {
		return nil
	}
	return f.excluded(context.Background())
}

// makeHeld is Make's making, under an operating-system lock on the folder
// above: false when it made the folder, true when another maker had.
func (f Folder) makeHeld(say func(string)) (bool, error) {
	parent, err := os.Open(filepath.Dir(f.Dir))
	if err != nil {
		return false, err
	}
	defer parent.Close()
	if err := syscall.Flock(int(parent.Fd()), syscall.LOCK_EX); err != nil {
		return false, fmt.Errorf("locking %s to make the credentials folder in it: %w", written(filepath.Dir(f.Dir)), err)
	}
	if there, err := f.Check(); err != nil || there {
		return there, err
	}
	if err := f.parentHeld(); err != nil {
		return false, err
	}
	if err := os.Mkdir(f.Dir, 0o700); err != nil {
		return false, fmt.Errorf("making the credentials folder %s: %w", written(f.Dir), err)
	}
	if err := os.Chmod(f.Dir, 0o700); err != nil {
		return false, err
	}
	if !darwin {
		say(fmt.Sprintf("made the credentials folder %s, mode 0700", written(f.Dir)))
		return false, nil
	}
	if err := TimeMachine.Exclude(f.Dir); err != nil {
		return false, fmt.Errorf("made the credentials folder %s, and `tmutil addexclusion %s` failed (%v): run it yourself, then again what you ran", written(f.Dir), shellWord(f.Dir), err)
	}
	say(fmt.Sprintf("made the credentials folder %s, mode 0700, and excluded it from Time Machine (`tmutil addexclusion %s`)", written(f.Dir), shellWord(f.Dir)))
	return false, nil
}

// mkdirAll makes dir and each folder above it that is missing, mode 0700
// whatever the umask, and leaves each folder that is there as it was.
func mkdirAll(dir string) error {
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := mkdirAll(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		return err
	}
	return os.Chmod(dir, 0o700)
}

// open opens the folder as a root, the folder itself held first: every name
// under it is then opened by dirIn and readIn, none through a link.
func (f Folder) open() (*os.Root, error) {
	info, err := os.Lstat(f.Dir)
	if err != nil {
		return nil, err
	}
	if err := f.held(f.Dir, info); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(f.Dir)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, fmt.Errorf("the credentials folder %s changed while it was being opened", written(f.Dir))
	}
	return root, nil
}

// mkdirIn makes the folder name in dir, mode 0700 whatever the umask.
func mkdirIn(dir *os.Root, name string) error {
	if err := dir.Mkdir(name, 0o700); err != nil {
		return err
	}
	return dir.Chmod(name, 0o700)
}

// dirIn opens the folder rel under the credentials folder's root, one name
// at a time, each held as the folder is (held) and opened only as the folder
// that was looked at; with create, a name that is missing is made 0700. The
// caller closes the result.
func (f Folder) dirIn(root *os.Root, rel string, create bool) (*os.Root, error) {
	cur, path := root, f.Dir
	for _, name := range strings.Split(rel, "/") {
		info, err := cur.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) && create {
			if err = mkdirIn(cur, name); err == nil || errors.Is(err, fs.ErrExist) {
				info, err = cur.Lstat(name)
			}
		}
		path = filepath.Join(path, name)
		if err == nil {
			err = f.held(path, info)
		}
		if err == nil && !info.IsDir() {
			err = fmt.Errorf("the credentials folder %s holds %s, which is not a folder", written(f.Dir), written(path))
		}
		var next *os.Root
		if err == nil {
			next, err = cur.OpenRoot(name)
		}
		if err == nil {
			if opened, serr := next.Stat("."); serr != nil || !os.SameFile(info, opened) {
				next.Close()
				err = fmt.Errorf("%s changed while it was being opened", written(path))
			}
		}
		if cur != root {
			cur.Close()
		}
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

// openIn opens the file of path's name in dir with flag, held as the
// folder's are (held): the name looked at first and refused as a link, since
// a root follows a link that stays inside it whatever O_NOFOLLOW says, and
// the file opened held to be the one looked at.
func (f Folder) openIn(dir *os.Root, path string, flag int) (*os.File, fs.FileInfo, error) {
	name := filepath.Base(path)
	looked, err := dir.Lstat(name)
	if err == nil {
		err = f.held(path, looked)
	}
	if err != nil {
		return nil, nil, err
	}
	file, err := dir.OpenFile(name, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !os.SameFile(looked, info) {
		err = fmt.Errorf("%s changed while it was being opened", written(path))
	}
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

// readIn reads the file of path's name in dir, at most max bytes (openIn).
func (f Folder) readIn(dir *os.Root, path string, max int64) ([]byte, fs.FileInfo, error) {
	file, info, err := f.openIn(dir, path, os.O_RDONLY)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	if info.Size() > max {
		return nil, nil, fmt.Errorf("%s is %d bytes, over the %d it may be", written(path), info.Size(), max)
	}
	raw, err := io.ReadAll(io.LimitReader(file, max+1))
	if err == nil && int64(len(raw)) > max {
		err = fmt.Errorf("%s grew past the %d bytes it may be while it was read", written(path), max)
	}
	return raw, info, err
}

// stage writes content to a new temporary file beside name in dir, mode
// 0600 whatever the umask, synced, and returns the file's name and what it is
// on disk, its device and inode among it, which a rename keeps.
func stage(dir *os.Root, name string, content []byte) (string, fs.FileInfo, error) {
	tmp := "." + name + ".tmp-" + randomHex(8)
	file, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", nil, err
	}
	err = file.Chmod(0o600)
	if err == nil {
		_, err = file.Write(content)
	}
	if err == nil {
		err = file.Sync()
	}
	var info fs.FileInfo
	if err == nil {
		info, err = file.Stat()
	}
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = dir.Remove(tmp)
		return "", nil, err
	}
	return tmp, info, nil
}

// renameIn renames from to name in dir and syncs the folder; from is left
// as it is when the rename fails, for the caller to remove or keep.
func renameIn(dir *os.Root, from, name string) error {
	if err := dir.Rename(from, name); err != nil {
		return err
	}
	if d, err := dir.Open("."); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// writeIn writes the file name of dir by a temporary file beside it, a sync,
// and a rename (stage, renameIn), the temporary file removed when the rename
// fails.
func writeIn(dir *os.Root, name string, content []byte) error {
	tmp, _, err := stage(dir, name, content)
	if err == nil {
		if err = renameIn(dir, tmp, name); err != nil {
			_ = dir.Remove(tmp)
		}
	}
	return err
}

// removeStaged removes from dir, the folder at, each file of the temporary
// names stage gives (".<name>.tmp-…") whose name what says is one of saasy's
// own, each said in a line (say, the log when it is nil) as what says it.
func removeStaged(dir *os.Root, at string, say func(string), what func(of, path string) string) {
	if say == nil {
		say = func(s string) { slog.Info(s) }
	}
	file, err := dir.Open(".")
	if err != nil {
		return
	}
	names, _ := file.Readdirnames(-1)
	file.Close()
	sort.Strings(names)
	for _, name := range names {
		rest, dot := strings.CutPrefix(name, ".")
		i := strings.LastIndex(rest, ".tmp-")
		if !dot || i <= 0 {
			continue
		}
		path := filepath.Join(at, name)
		said := what(rest[:i], path)
		if said == "" {
			continue
		}
		if err := dir.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			say(fmt.Sprintf("%s could not be removed (%s): it is %s", written(path), written(err.Error()), said))
			continue
		}
		say(fmt.Sprintf("removed %s, %s", written(path), said))
	}
}

// randomHex is n random bytes in hex.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// maxSecret bounds a fixed secret's file: a PEM key of 4096 bits is under
// four kibibytes.
const maxSecret = 64 << 10

// Secret is the fixed secret name as the folder's secrets/ holds it, a file
// of that name, opened with the key where it is sealed (readPlain), with the
// white space around it taken off; found is false when the folder, secrets/,
// or the file is not there. A sealed one read with no key is ErrClosed.
func (f Folder) Secret(name string) (value string, found bool, err error) {
	if !config.SecretNameRe.MatchString(name) {
		return "", false, fmt.Errorf("%q is not a secret's name", name)
	}
	root, err := f.open()
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	dir, err := f.dirIn(root, "secrets", false)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer dir.Close()
	raw, _, err := f.readPlain(dir, filepath.Join(f.Dir, "secrets", name), maxSecret)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer clear(raw)
	return strings.TrimSpace(string(raw)), true, nil
}

// lockWait is how long a share of the folder's lock waits for a turn's hold.
var lockWait = 30 * time.Second

// lockNow and lockAfter are the clock a wait for the folder's lock goes by
// and its pause between looks (flockWait); a test sets them.
var (
	lockNow   = time.Now
	lockAfter = time.After
)

// folderLock is the lock over the whole folder, a plain file at its top: held
// alone by a turn (Encrypt, Decrypt) for its whole run, and shared by
// everything else while it reads or writes a secret or the key, and by serve
// for as long as it runs.
const folderLock = "lock"

// hold is how a Folder holds the folder's lock.
type hold int

const (
	unheld hold = iota
	shared
	alone
)

// Share takes the folder's lock shared, waiting up to lockWait while a turn
// holds it alone, and returns f holding it and what lets it go. With f
// holding it already, or no folder there, nothing is taken.
func (f Folder) Share(ctx context.Context) (Folder, func(), error) {
	if f.holding != unheld {
		return f, func() {}, nil
	}
	file, err := f.lockFile()
	if errors.Is(err, fs.ErrNotExist) {
		return f, func() {}, nil
	}
	if err == nil {
		err = flockWait(ctx, file, syscall.LOCK_SH, "another saasy holds the credentials folder "+written(f.Dir)+" alone (`saasy credentials encrypt` or `decrypt`)")
	}
	if err != nil {
		return f, nil, err
	}
	f.holding = shared
	return f, func() { file.Close() }, nil
}

// Alone takes the folder's lock alone, and never waits: held elsewhere,
// shared or alone, it is refused at once, saying who may hold it.
func (f Folder) Alone() (Folder, func(), error) {
	switch f.holding {
	case alone:
		return f, func() {}, nil
	case shared:
		return f, nil, errors.New("the credentials folder's lock is held shared here, and is not taken alone over it")
	case unheld:
	}
	file, err := f.lockFile()
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil, fmt.Errorf("the credentials folder %s is not there, so nothing in it is sealed", written(f.Dir))
	}
	if err != nil {
		return f, nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = fmt.Errorf("the credentials folder %s is in use: saasy serve, which holds its lock for as long as it runs, or another saasy command reading or writing it holds the lock, and turning encryption on or off waits for none. Stop the daemon, or let the command end, then run this again", written(f.Dir))
		}
		return f, nil, err
	}
	f.holding = alone
	return f, func() { file.Close() }, nil
}

// lockFile opens the folder's lock (folderLock), made where it is not there.
func (f Folder) lockFile() (*os.File, error) {
	root, err := f.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := f.lockIn(root, filepath.Join(f.Dir, folderLock))
	if err != nil {
		return nil, writtenErr{fmt.Errorf("opening the credentials folder's lock: %w", err)}
	}
	return file, nil
}

// lockIn opens the lock of path's name in dir, read-write and held as the
// folder's files are (openIn), made 0600 where it is not there.
func (f Folder) lockIn(dir *os.Root, path string) (*os.File, error) {
	name := filepath.Base(path)
	if _, err := dir.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		if file, err := dir.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600); err == nil {
			err = file.Chmod(0o600)
			file.Close()
			if err != nil {
				return nil, err
			}
		}
	}
	file, _, err := f.openIn(dir, path, os.O_RDWR)
	return file, err
}

// flockWait takes the lock how (LOCK_SH or LOCK_EX) on file, trying again
// for lockWait while another holds it, as busy says, or until ctx ends; a
// file whose lock is not taken is closed.
func flockWait(ctx context.Context, file *os.File, how int, busy string) error {
	end := lockNow().Add(lockWait)
	for {
		err := syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB)
		switch {
		case err == nil:
			return nil
		case !errors.Is(err, syscall.EWOULDBLOCK):
		case lockNow().After(end):
			err = fmt.Errorf("%s, and held it past %s: try again in a minute", busy, lockWait)
		default:
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-lockAfter(100 * time.Millisecond):
				continue
			}
		}
		file.Close()
		return err
	}
}

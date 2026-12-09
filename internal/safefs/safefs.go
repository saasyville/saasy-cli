// Package safefs reads, writes, and removes files at paths somebody else
// controls, each as what it is and nothing else. Launch code reads files a
// session, a repo, or a studio can write: a skill, the settings marker.
// Whoever writes such a path can put a link, a pipe, or a very large file
// there instead, or a link in a folder on the way.
package safefs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// OpenDir opens the folder rel under root as a root of its own, walking
// rel one name at a time: each name must be a plain folder, never a link,
// and the folder that was looked at must be the one that was opened. With
// create, a name that is missing is made. Code that writes with the user's
// rights into a tree a session can write (a workspace's skills folder, a
// checkout's .saasy) opens its target this way, so that no link in the
// tree, whenever it was planted, decides where the writes go. The caller
// closes the result.
func OpenDir(root *os.Root, rel string, create bool) (*os.Root, error) {
	cur := root
	closeCur := func() {
		if cur != root {
			cur.Close()
		}
	}
	for _, name := range strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/") {
		if name == "" || name == "." || name == ".." {
			closeCur()
			return nil, fmt.Errorf("%q is not a path below %s", rel, root.Name())
		}
		info, err := cur.Lstat(name)
		if errors.Is(err, os.ErrNotExist) && create {
			if err = cur.Mkdir(name, 0o755); err == nil || errors.Is(err, os.ErrExist) {
				info, err = cur.Lstat(name)
			}
		}
		if err != nil {
			closeCur()
			return nil, err
		}
		if !info.IsDir() {
			closeCur()
			return nil, fmt.Errorf("%s in %s is not a plain folder (a link is refused)", name, cur.Name())
		}
		next, err := cur.OpenRoot(name)
		if err != nil {
			closeCur()
			return nil, err
		}
		opened, err := next.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			next.Close()
			closeCur()
			return nil, fmt.Errorf("%s in %s changed while it was being opened", name, cur.Name())
		}
		closeCur()
		cur = next
	}
	return cur, nil
}

// Create writes a new file under root. Nothing may be at the name: not a
// file, and not a link of either kind, which a write would go through to
// whatever it names. A caller that replaces a file removes it first.
func Create(root *os.Root, name string, content []byte, perm os.FileMode) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// RemoveTree deletes the tree at path: a folder a session's or a gate's
// commands could write, a clone or a checkout. Such a tree can hold read-only
// folders, which are made writable first, and links, which are removed and
// never followed. Every step is taken relative to the open parent folder, so
// neither a link in the tree nor a link put in the place of path itself,
// whenever it was planted, leads a change of mode or a delete to a file
// outside: a process that outlived its run can still be writing there. A
// path that is not there is not an error.
func RemoveTree(path string) error {
	parent, name := filepath.Dir(path), filepath.Base(path)
	if name == "." || name == ".." || name == string(filepath.Separator) {
		return fmt.Errorf("%q is not a tree that can be removed", path)
	}
	root, err := os.OpenRoot(parent)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Anything but a real folder at the path, a link above all, is removed
	// as the one entry it is: a link to a folder beside the tree is still a
	// link, and nothing it points at is this function's to touch.
	if !info.IsDir() {
		return root.Remove(name)
	}
	// The tree is opened as a root of its own, and only if what was opened
	// is the folder that was looked at. The walk and the deletes then stay
	// inside it whatever is put at the path afterwards.
	tree, err := root.OpenRoot(name)
	if err != nil {
		// A top folder nobody may open: opened up by its name in the parent,
		// which whoever wrote the tree cannot write, and tried once more.
		_ = root.Chmod(name, 0o700)
		if tree, err = root.OpenRoot(name); err != nil {
			return err
		}
	}
	defer tree.Close()
	if opened, err := tree.Stat("."); err != nil || !os.SameFile(info, opened) {
		return fmt.Errorf("%s changed while it was being opened for removal", path)
	}
	// The top folder itself may have been left read-only, with files in it.
	_ = tree.Chmod(".", 0o700)
	var tag [6]byte
	if _, err := rand.Read(tag[:]); err != nil {
		return err
	}
	rm := &remover{top: tree, tag: ".removing-" + hex.EncodeToString(tag[:]) + "-"}
	// A folder too deep to go into is moved to the top of the tree and
	// emptied from there on the next pass; a pass that moves none is the
	// last. The moves are counted and capped: a process still writing deep
	// chains into the tree would otherwise give every pass something to
	// move, and the removal would last as long as that process does.
	for {
		moved := rm.moved
		rm.errs, rm.dropped = nil, 0
		rm.empty(tree, "", 0)
		if rm.moved == moved {
			break
		}
		if rm.moved > maxMoves {
			rm.fail(fmt.Errorf("%s is still being written, or is deeper than a tree is ever made: gave up after moving %d folders", path, rm.moved))
			break
		}
	}
	// The emptied folder goes last, by its name in the parent: if a link
	// stands there by now, the link is what is removed.
	if err := root.Remove(name); err != nil {
		rm.fail(err)
	}
	if rm.dropped > 0 {
		rm.errs = append(rm.errs, fmt.Errorf("and %d more errors of the same removal", rm.dropped))
	}
	return errors.Join(rm.errs...)
}

// maxDepth is how far down a removal goes with one folder held open per
// level. Whoever wrote the tree chose its depth, and a chain of folders can
// be made deeper than a process has descriptors, or than a path may be long.
const maxDepth = 64

// maxMoves caps how many folders one removal moves to the top: enough for a
// chain millions of folders deep, which no toolchain makes.
const maxMoves = 100_000

// maxErrors is how many errors a removal keeps. A tree can hold a million
// entries that cannot be removed, and the caller logs what it is returned.
const maxErrors = 8

// remover empties a tree one folder at a time, each through a root opened on
// that folder itself, so the work for an entry does not grow with how deep
// it lies.
type remover struct {
	top   *os.Root
	tag   string
	moved int
	// errs are the first errors of the pass, dropped the count of the rest.
	errs    []error
	dropped int
}

func (rm *remover) fail(err error) {
	if len(rm.errs) < maxErrors {
		rm.errs = append(rm.errs, err)
		return
	}
	rm.dropped++
}

// empty removes everything in dir, which lies at rel under the top of the
// tree, depth folders down. A folder is opened up before it is read, and
// opened only if it is still the folder that was looked at; a link is removed
// as the one entry it is.
func (rm *remover) empty(dir *os.Root, rel string, depth int) {
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		rm.fail(err)
		return
	}
	remove := func(name string) {
		if err := dir.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			rm.fail(err)
		}
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() {
			remove(name)
			continue
		}
		// By its one name in a folder already open: a link put there since
		// leads no change of mode out of the tree.
		_ = dir.Chmod(name, 0o700)
		if depth >= maxDepth {
			if rm.moved > maxMoves {
				continue
			}
			to := rm.tag + strconv.Itoa(rm.moved+1)
			if err := rm.top.Rename(path.Join(rel, name), to); err != nil {
				rm.fail(err)
				continue
			}
			rm.moved++
			continue
		}
		sub, err := openSame(dir, name)
		if err != nil {
			// No longer a folder, or gone: whatever is there goes as an entry.
			remove(name)
			continue
		}
		rm.empty(sub, path.Join(rel, name), depth+1)
		sub.Close()
		remove(name)
	}
}

// openSame opens the folder name in dir as a root, and only if what was
// opened is the plain folder that was looked at.
func openSame(dir *os.Root, name string) (*os.Root, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", name)
	}
	sub, err := dir.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if opened, err := sub.Stat("."); err != nil || !os.SameFile(info, opened) {
		sub.Close()
		return nil, fmt.Errorf("%s changed while it was being opened", name)
	}
	return sub, nil
}

// Read reads a regular file of at most max bytes, never through a link, and
// judges the file it opened, not the path.
func Read(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("it cannot be opened as a plain file (a link is refused): %w", err)
	}
	defer f.Close()
	return readOpened(f, max, false)
}

// ReadPrivate is Read for a file that must be its owner's alone, as ssh holds
// a private key: one whose mode gives its group or others any access is
// refused, judged on the file it opened, before anything of it is read.
func ReadPrivate(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("it cannot be opened as a plain file (a link is refused): %w", err)
	}
	defer f.Close()
	return readOpened(f, max, true)
}

// ReadIn is Read for a file under an open root, by its path relative to it.
// The root holds every step inside it: a link on the way, or at the name,
// that leads out of the root is refused whenever it was put there, so a
// folder a session keeps writing while saasy reads it (the charter draft) is
// read as files it holds. A link that stays inside the root is followed by
// the root's own rules; what is read is then another file of the same
// folder, judged as this one is (regular, one name, bounded).
func ReadIn(root *os.Root, rel string, max int64) ([]byte, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("it cannot be opened as a plain file (a link is refused): %w", err)
	}
	defer f.Close()
	return readOpened(f, max, false)
}

// readOpened judges and reads an open file as Read does, and as ReadPrivate
// does when private.
func readOpened(f *os.File, max int64, private bool) ([]byte, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("it is not a regular file (mode %s)", info.Mode())
	}
	// A second name for a file elsewhere is a link by another means.
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return nil, fmt.Errorf("it has %d names (hard links); a file with one name is read", st.Nlink)
	}
	if perm := info.Mode().Perm(); private && perm&0o077 != 0 {
		return nil, fmt.Errorf("its mode is %#o, which opens it to its group or others: a private key's file is its owner's alone, as ssh refuses one that is not; chmod 600 it", uint32(perm))
	}
	if info.Size() > max {
		return nil, fmt.Errorf("it is %d bytes, over the %d allowed", info.Size(), max)
	}
	raw, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > max {
		return nil, fmt.Errorf("it grew past the %d bytes allowed while it was read", max)
	}
	return raw, nil
}

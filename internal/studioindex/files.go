package studioindex

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strings"

	"github.com/saasyville/saasy-cli/internal/safefs"
)

// maxEntry bounds a document read, including its body, before parsing.
const maxEntry = 1 << 20

func openStudio(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a plain folder; a link is refused", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, fmt.Errorf("%s changed while it was being opened", dir)
	}
	return root, nil
}

func readEntry(folder *os.Root, file string, track bool) ([]byte, *Problem) {
	if track {
		sub, err := safefs.OpenDir(folder, path.Dir(file), false)
		if err != nil {
			// Its own words name the folder raw; the problem names it quoted.
			if !errors.As(err, new(*fs.PathError)) {
				return nil, problem(Unreadable, "make it a plain folder", "its folder could not be opened as a plain folder; a link is refused")
			}
			return nil, unreadable(err)
		}
		defer sub.Close()
		folder, file = sub, path.Base(file)
	}
	info, err := folder.Lstat(file)
	if err != nil {
		return nil, unreadable(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, problem(Link, "use a plain file", "a link is refused")
	}
	if !info.Mode().IsRegular() {
		return nil, problem(Unreadable, "use a plain file", "not a plain file; special files are refused")
	}
	// Read by one name under the held folder, so replacing any parent in
	// the studio cannot redirect the read after the folder was checked.
	raw, err := safefs.ReadIn(folder, file, maxEntry)
	if err != nil {
		return nil, unreadable(err)
	}
	return raw, nil
}

// openFolder opens dir, a path from the studio's top, every folder on the
// way a plain one: missing where it is not there, with no problem; a studio
// whose own folder cannot be opened is the studio's problem.
func openFolder(studio, dir string) (*os.Root, *Problem, bool) {
	root, err := openStudio(studio)
	if err != nil {
		return nil, unopened(studio, err), false
	}
	// A top-level file's parent is the studio itself. OpenDir accepts
	// only paths below it, so hand the caller the root to close.
	if dir == "." {
		return root, nil, false
	}
	defer root.Close()
	folder, err := safefs.OpenDir(root, dir, false)
	switch {
	case os.IsNotExist(err):
		return nil, nil, true
	case err != nil && !errors.As(err, new(*fs.PathError)):
		// Its own words name the folder raw; the problem names it quoted.
		p := problem(Unreadable, "make it a plain folder", "it could not be opened as a plain folder; a link is refused")
		p.File = dir
		return nil, p, false
	case err != nil:
		p := unreadable(err)
		p.File = dir
		return nil, p, false
	}
	return folder, nil, false
}

// readFile reads file, a path from the studio's top, as an entry is read:
// every folder on the way opened as a plain one, the file a plain one. One
// that is not there is missing, with no problem.
func readFile(studio, file string) ([]byte, *Problem, bool) {
	folder, p, missing := openFolder(studio, path.Dir(file))
	if folder == nil {
		return nil, p, missing
	}
	defer folder.Close()
	if _, err := folder.Lstat(path.Base(file)); os.IsNotExist(err) {
		return nil, nil, true
	}
	raw, p := readEntry(folder, path.Base(file), false)
	if p != nil {
		p.File = file
	}
	return raw, p, false
}

// Crowded is a problem of kind TooManyEntries for each of folders, paths from
// the studio's top ("" the top itself), that holds more than max entries as
// it stands, the top's git folder left out: a commit made of it would hold
// as many or fewer, never more, and a read bounded by max of a commit that
// holds more cannot read the folder back. Every folder on the way is opened
// as a plain one; a folder that is missing, or cannot be opened so, is left
// to the checks, which open it too.
func Crowded(studio string, folders []string, max int) []Problem {
	var found []Problem
	for _, dir := range folders {
		file, folder := dir, (*os.Root)(nil)
		if dir == "" {
			file = "."
			folder, _ = openStudio(studio)
		} else {
			folder, _, _ = openFolder(studio, dir)
		}
		if folder == nil {
			continue
		}
		n, err := entries(folder, dir == "", max)
		folder.Close()
		if err != nil || n <= max {
			continue
		}
		found = append(found, Problem{Kind: TooManyEntries, File: file,
			Text: fmt.Sprintf("it holds more than %d entries, the most the sync reads of a folder of a commit: committed so, no later sync could read it back", max),
			Mend: fmt.Sprintf("move entries out of it, into folders of their own, until it holds %d or fewer, then sync again", max)})
	}
	return found
}

// entries counts what folder holds, up to one past max, the git folder left
// out where top.
func entries(folder *os.Root, top bool, max int) (int, error) {
	f, err := folder.Open(".")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n := 0
	for n <= max {
		names, err := f.Readdirnames(1024)
		for _, name := range names {
			if !top || name != ".git" {
				n++
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return n, err
		}
	}
	return n, nil
}

// holds reports whether file, a path from the studio's top, holds the bytes
// whose git object ID is object, read as readFile reads it.
func holds(studio, file, object string) bool {
	raw, p, missing := readFile(studio, file)
	return p == nil && !missing && blobID(raw) == object
}

// Replace puts content at file, a path from the studio's top, in place of
// whatever is there, as an index is written: a new file beside it renamed
// over it, so that a link at the place is replaced and never written
// through, and every folder on the way opened as a plain folder, never
// through a link. It reports whether the file's bytes changed.
func Replace(studio, file string, content []byte) (bool, error) {
	root, err := openStudio(studio)
	if err != nil {
		return false, err
	}
	defer root.Close()
	folder := root
	if dir := path.Dir(file); dir != "." {
		if folder, err = safefs.OpenDir(root, dir, false); err != nil {
			return false, err
		}
		defer folder.Close()
	}
	return replace(folder, path.Base(file), content)
}

func replace(folder *os.Root, name string, content []byte) (bool, error) {
	if old, err := safefs.ReadIn(folder, name, int64(len(content))); err == nil && bytes.Equal(old, content) {
		return false, nil
	}
	// A fresh exclusive file avoids changing anything already at a temporary
	// name. Rename replaces a link at the name itself, never its target.
	tmp := ".replace-" + rand.Text() + ".tmp"
	if err := safefs.Create(folder, tmp, content, 0o644); err != nil {
		if !os.IsExist(err) {
			// Create may have opened the file before a write or close failed.
			_ = folder.Remove(tmp)
		}
		return false, err
	}
	defer folder.Remove(tmp)
	if err := folder.Rename(tmp, name); err != nil {
		return false, err
	}
	return true, nil
}

// linkPath is an index's link to file, relative to the index's folder. It
// begins with ./ so that a name holding a colon is never read as a scheme.
func linkPath(file string) string {
	parts := strings.Split(file, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "./" + strings.Join(parts, "/")
}

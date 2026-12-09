package skill

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/saasyville/saasy-cli/internal/safefs"
)

// manifestName lists, one name per line, the skills Install put into a
// folder, so that the next call can take away one that is gone from its
// source and leave alone whatever someone else put there.
const manifestName = ".saasy-installed"

// manifestMax bounds the manifest that is read back.
const manifestMax = 64 << 10

// InstallResult reports what Install did.
type InstallResult struct {
	Installed []string `json:"installed"`
	Removed   []string `json:"removed"`
}

// Install writes the skills under dirs into the folder sub of base, a
// session's own skills folder: the Architect's, in its workspace. The files
// are the ones Load generates, so a skill there grants no tools and runs
// nothing.
//
// The folder is brought in line with its sources: a skill installed earlier
// and no longer in dirs is removed. A folder there that Install did not put
// there is someone's own and is never replaced or removed; a skill of the
// same name is refused. Nothing is written when a skill is refused.
//
// Install runs with the Chief's rights, on a folder a session may have been
// able to write, so nothing in that folder can lead it elsewhere: base is
// opened as a root that no path, through a link or otherwise, leaves, and
// every read, write, and removal is made inside the skills folder opened
// under it. The list of what was installed is read as a plain file of
// modest size and replaced by renaming a new file over it.
func Install(dirs []string, base, sub string) (*InstallResult, error) {
	files, err := Load(dirs)
	if err != nil {
		return nil, err
	}
	res := &InstallResult{Installed: []string{}, Removed: []string{}}
	dst := filepath.Join(base, sub)
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, fmt.Errorf("installing skills: %w", err)
	}
	defer root.Close()
	// Every folder on the way is a plain one: a link, even one that stays
	// inside the workspace, would have the skills written somewhere else.
	folder, err := safefs.OpenDir(root, sub, len(files) > 0)
	if errors.Is(err, os.ErrNotExist) && len(files) == 0 {
		return res, nil
	}
	if err != nil {
		return nil, fmt.Errorf("installing skills into %s: %w", dst, err)
	}
	defer folder.Close()

	mine, err := readManifest(folder)
	if err != nil {
		return nil, fmt.Errorf("installing skills: %s: %w", filepath.Join(dst, manifestName), err)
	}
	if len(files) == 0 && len(mine) == 0 {
		return res, nil
	}
	want := map[string]bool{}
	for _, f := range files {
		want[f.Name] = true
		if _, err := folder.Lstat(f.Name); err == nil && !mine[f.Name] {
			return nil, fmt.Errorf("%s is already there and saasy did not put it there; rename the skill %s, or move that folder away", filepath.Join(dst, f.Name), f.Source)
		}
	}
	// The list first, holding what was there and what is about to be: if a
	// step below fails, the next call still knows every folder that is its
	// own. The cost: a name is claimed before its folder exists, so a folder
	// of that name someone makes after a failed install is taken for saasy's
	// by the next one.
	both := make([]string, 0, len(mine)+len(files))
	for name := range mine {
		both = append(both, name)
	}
	for _, f := range files {
		if !mine[f.Name] {
			both = append(both, f.Name)
		}
	}
	if err := writeManifest(folder, both); err != nil {
		return nil, err
	}
	for name := range mine {
		if want[name] {
			continue
		}
		if err := folder.RemoveAll(name); err != nil {
			return nil, err
		}
		res.Removed = append(res.Removed, name)
	}
	sort.Strings(res.Removed)
	for _, f := range files {
		if err := folder.RemoveAll(f.Name); err != nil {
			return nil, err
		}
		if err := folder.Mkdir(f.Name, 0o755); err != nil {
			return nil, err
		}
		// A new file in a folder just made: anything already at the name was
		// put there since, and is not written through.
		if err := safefs.Create(folder, filepath.Join(f.Name, FileName), f.Content, 0o644); err != nil {
			return nil, err
		}
		res.Installed = append(res.Installed, f.Name)
	}
	if err := writeManifest(folder, res.Installed); err != nil {
		return nil, err
	}
	return res, nil
}

// readManifest returns the names an earlier Install wrote. The file is read
// only as a plain one: not through a link, not waiting on a pipe, and not
// past its bound. A line that is not a skill name is dropped: a name becomes
// a path that is removed.
func readManifest(folder *os.Root) (map[string]bool, error) {
	names := map[string]bool{}
	f, err := folder.OpenFile(manifestName, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, fmt.Errorf("it cannot be opened as a plain file (a link is refused): %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > manifestMax {
		return nil, fmt.Errorf("it is not a plain file of at most %d bytes; remove it, and the folders saasy installed, by hand", manifestMax)
	}
	raw, err := io.ReadAll(io.LimitReader(f, manifestMax))
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if name := strings.TrimSpace(line); ValidName(name) {
			names[name] = true
		}
	}
	return names, nil
}

// writeManifest replaces the list by renaming a new file over it, so that
// whatever sits at the list's name, a link included, is replaced and never
// written through.
func writeManifest(folder *os.Root, names []string) error {
	names = append([]string{}, names...)
	sort.Strings(names)
	list := strings.Join(names, "\n")
	if list != "" {
		list += "\n"
	}
	tmp := manifestName + ".new"
	if err := folder.RemoveAll(tmp); err != nil {
		return err
	}
	if err := safefs.Create(folder, tmp, []byte(list), 0o644); err != nil {
		return err
	}
	return folder.Rename(tmp, manifestName)
}

package studioindex

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/skill"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// onDisk looks paths from the studio's top up as they stand, each folder on
// their way once.
type onDisk struct {
	root    *os.Root
	folders map[string]error
}

// lstat finds file, never through a link. A path below anything that is no
// plain folder is not there: git lists the files of a folder that a link or a
// file has replaced as removed, and a lookup through the link would find
// whatever it leads to in their place.
func (d onDisk) lstat(file string) (fs.FileInfo, error) {
	if dir := path.Dir(file); dir != "." {
		if err := d.folder(dir); err != nil {
			return nil, err
		}
	}
	return d.root.Lstat(file)
}

func (d onDisk) folder(dir string) error {
	err, known := d.folders[dir]
	if !known {
		var info fs.FileInfo
		if info, err = d.lstat(dir); err == nil && !info.IsDir() {
			err = fs.ErrNotExist
		}
		d.folders[dir] = err
	}
	return err
}

// spelled is file with each of its names as the disk lists it, which on a
// disk that folds letter case can be other than the letters that reach it. It
// is false where file is not there.
func (d onDisk) spelled(file string) (string, bool) {
	at := "."
	for _, name := range strings.Split(file, "/") {
		info, err := d.lstat(path.Join(at, name))
		if err != nil {
			return "", false
		}
		entries, _ := fs.ReadDir(d.root.FS(), at)
		if !slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name }) {
			for _, e := range entries {
				if other, err := e.Info(); err == nil && os.SameFile(info, other) {
					name = e.Name()
					break
				}
			}
		}
		at = path.Join(at, name)
	}
	return at, true
}

// loaded is the path by which the skill loader would reach file: a skills
// folder, a folder handed to some role in it, whatever stands in that, or a
// SKILL.md one deeper. It is "" where the loader opens nothing there. The
// loader's own letters are exact, so a path in others is one of its places
// only where the disk leads both to the same file.
func (d onDisk) loaded(file string) string {
	parts := strings.Split(file, "/")
	if len(parts) > 4 {
		return ""
	}
	places := [][]string{{config.StudioSkillsDir}, config.HandedSkillFolders(), nil, {skill.FileName}}
	exact := slices.Clone(parts)
	for i, part := range parts {
		if places[i] == nil {
			continue
		}
		j := slices.IndexFunc(places[i], func(name string) bool { return strings.EqualFold(name, part) })
		if j < 0 {
			return ""
		}
		exact[i] = places[i][j]
	}
	at := path.Join(exact...)
	if at != file && !d.same(at, file) {
		return ""
	}
	return at
}

// same reports whether two paths lead to one file, a link being one itself.
func (d onDisk) same(a, b string) bool {
	left, err := d.lstat(a)
	if err != nil {
		return false
	}
	right, err := d.lstat(b)
	return err == nil && os.SameFile(left, right)
}

// changedSkill is a skill's SKILL.md that a change holds.
type changedSkill struct {
	// file is its path as git spells it, and at as the loader opens it, the
	// skill's own folder named as the disk names it, which the loader holds
	// the skill's name to.
	file, at string
	// folder is the folder of skills it is filed under.
	folder string
	name   string
}

// skillAt returns the skill whose SKILL.md is file, nil where file is none,
// or why the loader would refuse what stands there. Any other file, a template
// beside a SKILL.md among them, has its ordinary tier alone.
func (d onDisk) skillAt(file string, mode fs.FileMode) (*changedSkill, *skill.Refusal) {
	at := d.loaded(file)
	if at == "" {
		return nil, nil
	}
	parts := strings.Split(at, "/")
	if len(parts) < 4 {
		return nil, skill.CheckFolder(mode, len(parts) == 3)
	}
	if why := skill.CheckPlain(mode); why != nil {
		return nil, why
	}
	if dir, ok := d.spelled(path.Dir(at)); ok {
		parts[2] = path.Base(dir)
	}
	return &changedSkill{file: file, at: path.Join(parts...), folder: parts[1]}, nil
}

// skillFolderAbove returns the SKILL.md above file that is a folder on the
// disk, and why the loader would refuse it, or nil: git lists the files in
// such a folder alone, never the folder.
func (d onDisk) skillFolderAbove(file string) (string, *skill.Refusal) {
	parts := strings.Split(file, "/")
	if len(parts) < 5 {
		return "", nil
	}
	above := path.Join(parts[:4]...)
	if d.loaded(above) == "" {
		return "", nil
	}
	info, err := d.lstat(above)
	if err != nil {
		return "", nil
	}
	return above, skill.CheckPlain(info.Mode())
}

func (c Change) heldLink(root *os.Root, file string) bool {
	if !c.links[file] {
		return false
	}
	target, err := root.Readlink(file)
	return err == nil && c.Held[file] == blobID([]byte(target))
}

// skillProblem is why the loader would refuse a skill filed under folder, with
// the mend for its cause. The folder is "" for a refusal of a place, whose
// mend is the same for every role.
func skillProblem(folder string, why *skill.Refusal) *Problem {
	p := &Problem{Text: why.Err.Error()}
	roles := config.SkillRoles(folder)
	switch why.Cause {
	case skill.TooLarge:
		p.Kind, p.Mend = PastLimit, "shorten the skill or make it two skills"
		// A Builder's session is handed the SKILL.md alone, and could not open
		// a file beside it.
		if slices.Equal(roles, []string{config.RoleArchitect}) {
			p.Mend += ", or move detail into files beside it"
		}
	case skill.BadForm:
		p.Kind, p.Mend = NotPlain, fmt.Sprintf("give in the front matter only a name (lower-case letters, digits, and dashes, starting with a letter, at most %d characters) and a one-line description in plain words, and below it plain text without shell blocks", skill.MaxName)
	case skill.WrongFolder:
		p.Kind, p.Mend = Shape, "make the name and the folder match"
	case skill.LinkedDir:
		p.Kind, p.Mend = Link, "replace the link with a plain folder"
	case skill.LinkedSkill:
		p.Kind, p.Mend = Link, "replace the link with a plain folder where it stands for a skill, or with a plain file where it stands for a file beside the skills, such as a README.md"
	case skill.LinkedFile:
		p.Kind, p.Mend = Link, "replace the link with a plain file"
	case skill.NotAFile:
		p.Kind, p.Mend = Unreadable, fmt.Sprintf("make %s a plain file, or take it out", skill.FileName)
	case skill.Duplicate:
		p.Kind, p.Mend = NameTaken, fmt.Sprintf("rename the skill and its folder to a name that no other skill handed to the %s has", strings.Join(roles, " or the "))
	case skill.Causes:
		// The count is a sentinel, never a refusal.
	}
	p.Mend += ", then sync again"
	return p
}

// checkSkillNames holds the name of each changed skill, by the path the loader
// opens it at, to those of the skills handed to a role beside it. Only a
// skill in a folder of the same name can have the name and be valid, so it
// looks at those alone. One that is not valid and that the change leaves alone
// stays the install's or the launcher's to report, but is kept in r.peers with
// the bytes read, since mended before the staging it would take the name.
func (r *Result) checkSkillNames(d onDisk, studio string, changed map[string]changedSkill) {
	r.peers = map[string]string{}
	for _, at := range slices.Sorted(maps.Keys(changed)) {
		s := changed[at]
		names := skill.Names{}
		names.Add(s.file, s.name)
		check := func(other, name string) {
			if why := names.Add(other, name); why != nil {
				r.skip(s.file, skillProblem(s.folder, why))
			}
		}
		checkBytes := func(other string, raw []byte) {
			if peer, _, why := skill.CheckFile(other, raw); why == nil {
				check(other, peer.Name)
			}
		}
		var folders []string
		for _, role := range config.SkillRoles(s.folder) {
			folders = append(folders, config.SkillFolders(role)...)
		}
		slices.Sort(folders)
		for _, folder := range slices.Compact(folders) {
			rel := path.Join(folder, s.name, skill.FileName)
			// The embedded tree has no overrides for skills. Its paths
			// stay meaningful after the install's temporary copy is gone.
			builtin := templates.SkillsDir + rel
			if raw, _, err := templates.Read(templates.Set{}, builtin); err == nil {
				checkBytes("built-in "+builtin, raw)
			}
			other, there := d.spelled(path.Join(config.StudioSkillsDir, rel))
			if !there {
				continue
			}
			peerAt := path.Join(config.StudioSkillsDir, folder, path.Base(path.Dir(other)), skill.FileName)
			if peer, ok := changed[peerAt]; ok {
				// A pair in the change is one problem, in path order.
				if at < peerAt {
					check(peer.file, peer.name)
				}
				continue
			}
			raw, p, missing := readFile(studio, other)
			if missing {
				continue
			}
			object := ""
			if p == nil {
				object = blobID(raw)
				checkBytes(other, raw)
			}
			if !r.judges(other) {
				r.peers[other] = object
			}
		}
	}
}

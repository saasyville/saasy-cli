package charter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// maxDiskFiles bounds the files of a charter's folder that are looked at.
const maxDiskFiles = 1000

// passedOver are the file names the walk of a charter's folder passes over:
// what macOS's Finder leaves in any folder it has shown. Refusing a run over
// one would protect nothing. The list is this one name; a commit that holds
// such a file is refused like any other file a charter may not hold.
var passedOver = map[string]bool{".DS_Store": true}

// checked is a charter as a check found it: in a commit, or in the folder.
type checked struct {
	// contents is charter.toml, nil when anything is wrong, and templates
	// the templates the charter overrides, and roster its roster.toml, set
	// with it; warnings are what the load warns of, the roster's and then
	// charter.toml's own.
	contents  *Contents
	templates templates.Set
	roster    *Roster
	warnings  []string
	// problems is everything that is wrong, one line each; unexamined are the
	// paths the check of the Architect's settings could not look at from
	// here, none of them a problem (workspaceFiles).
	problems   []string
	unexamined []string
	// blocks are the [[entry]] blocks of the entries of saasy's list the
	// tables name and the roster lacks, which a refusal prints after its
	// problems (missingBlocks); "" for none.
	blocks string
	// entries are a commit's files by path.
	entries map[string]vcs.Entry
	// files are the folder's files by path, each with the bytes that were
	// read and checked: what a commit of the folder is made from.
	files map[string][]byte
	// nodes are everything the folder holds, by path, and executable the
	// files of it that are marked so.
	nodes      map[string]nodeKind
	executable map[string]bool
}

// checkCommit checks a commit as a charter: its layout, and its
// charter.toml. Every object it reads is held to its ID (vcs.Repo.TreeAt,
// Blob). The error is for a commit that could not be read as what its ID
// says it is; everything else is a problem in the result.
func (c Clone) checkCommit(ctx context.Context, commit string) (checked, error) {
	var got checked
	entries, err := c.repo.TreeAt(ctx, commit)
	if err != nil {
		return got, err
	}
	got.entries = map[string]vcs.Entry{}
	nodes := make([]node, 0, len(entries))
	for _, e := range entries {
		kind := other
		switch {
		case e.Regular():
			kind = regular
		case e.Mode == "120000":
			kind = link
		case e.Mode == "160000":
			kind = submodule
		}
		nodes = append(nodes, node{Path: e.Path, Kind: kind})
		got.entries[e.Path] = e
	}
	got.problems = checkLayout(nodes)
	// charter.toml and the project's own templates, each held to its ID. What
	// is no regular file, or no file a charter may hold, the layout has named.
	files := map[string][]byte{}
	for _, e := range entries {
		if !e.Regular() || !mayHold(e.Path) || e.Path == Readme {
			continue
		}
		raw, err := c.repo.Blob(ctx, e, maxFile)
		if err != nil {
			var mismatch *vcs.ObjectError
			if errors.As(err, &mismatch) {
				return got, err
			}
			if e.Path == File {
				got.problems = append(got.problems, err.Error())
			} else {
				got.problems = append(got.problems, printable(e.Path)+": "+err.Error())
			}
			continue
		}
		files[e.Path] = raw
	}
	got.judge(c.here(), files)
	return got, nil
}

// judge reads charter.toml out of the files of a charter, by path, and holds
// every template the charter overrides to what its reader needs
// (checkOverrides). contents and templates are set only when nothing at all
// is wrong: nothing is read from a charter that does not check. It is the
// last step of every check (checkCommit, checkDisk, checkFiles), and the one
// place their problems are written out, the layout's and the reads' before
// it among them (writtenOut): what charter.toml's library, a template's
// engine, or a preset's or the hooks' reader quotes of a file is printed by
// `saasy charter apply` before the draft is shown, and at every open.
func (got *checked) judge(where place, files map[string][]byte) {
	defer func() { got.problems = writtenOut(got.problems) }()
	raw, found := files[File]
	if !found {
		// The layout has said so, or the read has.
		return
	}
	contents, err := Parse(raw)
	if err != nil {
		got.problems = append(got.problems, err.Error())
		return
	}
	// Every table names an entry of the roster: a charter with no
	// roster.toml has none.
	roster, warnings, err := ParseRoster(files[RosterFile], rosterToday())
	if err != nil {
		got.problems = append(got.problems, err.Error())
		return
	}
	got.problems = append(got.problems, contents.checkEntries(roster)...)
	got.blocks = missingBlocks(contents, roster, rosterToday())
	set, problems, unexamined := checkOverrides(where, contents, files)
	got.problems, got.unexamined = append(got.problems, problems...), unexamined
	if len(got.problems) == 0 {
		got.contents, got.templates, got.roster, got.warnings = contents, set, roster, writtenOut(append(warnings, contents.warnings()...))
	}
}

// rosterToday is the day a roster is loaded on, which its retirement warnings
// count from; a test's seam.
var rosterToday = time.Now

// checkFiles checks a charter's files laid out as nodes, as `saasy charter
// apply` has them with the draft laid over the commit: the layout, then what
// judge reads. files are every regular file of nodes that a charter may
// hold, by path.
func checkFiles(where place, nodes []node, files map[string][]byte) checked {
	got := checked{problems: checkLayout(nodes)}
	got.judge(where, files)
	return got
}

// checkDisk checks the files in the clone's folder as a charter, and returns
// with them the bytes it read: a commit of the folder is made from those
// bytes and from nothing else (commit), so what is committed is what was
// checked. It is the one place the files on disk are read, and it is for a
// person: before `sync` commits them, and for `status`. git is not asked
// anything: the folder is walked, and what a charter may hold is every file
// in it.
func (c Clone) checkDisk() (checked, error) {
	got := checked{files: map[string][]byte{}}
	var nodes []node
	var executable []string
	err := filepath.WalkDir(c.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(c.Dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			// A folder with a git folder of its own is a repository inside
			// the charter, and is not looked into.
			if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
				nodes = append(nodes, node{Path: rel, Kind: submodule})
				return filepath.SkipDir
			}
			return nil
		}
		// The one file that turns up in a folder without anyone putting it
		// there: it is not read, not committed, and not counted as a
		// difference from the commit. Only as a plain file of that name; a
		// link or a folder called so is looked at like any other.
		if d.Type().IsRegular() && passedOver[d.Name()] {
			return nil
		}
		kind := other
		switch {
		case d.Type().IsRegular():
			kind = regular
			// A charter's files are committed as plain files. One marked
			// executable would be a change git keeps listing and a sync
			// never commits.
			if info, err := d.Info(); err == nil && info.Mode().Perm()&0o111 != 0 {
				executable = append(executable, rel)
			}
		case d.Type()&fs.ModeSymlink != 0:
			kind = link
		}
		nodes = append(nodes, node{Path: rel, Kind: kind})
		if len(nodes) > maxDiskFiles {
			return fmt.Errorf("%s holds more than %d files, and a charter is a handful", c.Dir, maxDiskFiles)
		}
		return nil
	})
	if err != nil {
		// Written out as every problem is (judge): what the walk names is a
		// path in the clone, whatever somebody put there, and status, sync,
		// and apply print it.
		return got, writtenOutError{err}
	}
	got.nodes, got.executable = map[string]nodeKind{}, map[string]bool{}
	for _, n := range nodes {
		got.nodes[n.Path] = n.Kind
	}
	got.problems = checkLayout(nodes)
	for _, rel := range executable {
		got.executable[rel] = true
		got.problems = append(got.problems, fmt.Sprintf("%s is marked executable, and a charter's files are plain ones: `chmod 644 %s`", printable(rel), filepath.Join(c.Dir, filepath.FromSlash(rel))))
	}
	for _, n := range nodes {
		if n.Kind != regular || !mayHold(n.Path) {
			continue
		}
		// Read as a plain file: never through a link, and one name only.
		raw, err := safefs.Read(filepath.Join(c.Dir, filepath.FromSlash(n.Path)), maxFile)
		if err != nil {
			got.problems = append(got.problems, n.Path+": "+err.Error())
			continue
		}
		got.files[n.Path] = raw
	}
	got.judge(c.here(), got.files)
	return got, nil
}

// differing lists the paths in which the clone's folder is not the commit: a
// file only one of them holds, a file whose bytes differ, one that is not a
// plain file on one side. It is what "uncommitted" means for a charter. saasy
// works it out itself, from the folder as it walked it and the commit as it
// read it, each object held to its ID. `git status` is not asked: what it
// lists follows the index, whose entries can be told to ignore their files,
// and the ignore rules of the git folder, and neither is something anybody
// committed.
func (c Clone) differing(ctx context.Context, commit checked, disk checked) ([]string, error) {
	differs := map[string]bool{}
	for path, kind := range disk.nodes {
		e, held := commit.entries[path]
		if !held || kind != regular || e.Mode != "100644" || disk.executable[path] {
			differs[path] = true
			continue
		}
		raw, read := disk.files[path]
		if !read {
			// A file of a charter that could not be read differs. Any other
			// is a file saasy does not read: it is in the commit under the
			// same name, and a commit that holds one does not check, so
			// nothing more needs saying of it here.
			if mayHold(path) {
				differs[path] = true
			}
			continue
		}
		was, err := c.repo.Blob(ctx, e, maxFile)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(was, raw) {
			differs[path] = true
		}
	}
	for path := range commit.entries {
		if _, there := disk.nodes[path]; !there {
			differs[path] = true
		}
	}
	paths := make([]string, 0, len(differs))
	for path := range differs {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths, nil
}

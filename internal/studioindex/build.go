// Package studioindex checks the studio's files against saasy's formats and
// writes the indexes of the folders that have one. Each builder reads its
// files alone, with no command and no git, given what it compares with
// origin's last commit, and returns the index it made with what it found,
// each problem by its kind: the caller decides what refuses before it writes
// the index.
package studioindex

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// Result is what a builder found in its folder, by paths from the studio's
// top: the index it made, which Write puts in place, and the entries it left
// out, with the problems that say why. An ended track is left out of its
// index. Index is "" where the folder is missing or could not be read, or
// the builder writes none. Read is each file the builder read, with the git
// object ID of the bytes it read, so that a caller can hold what git stages
// to them (Unchecked); Folder is the folder those files are under. Board and
// Moves are the tracks' builder's alone: the board it made from the plan,
// which Write puts in place beside the index, "" where it made none; and
// each move in the plan since origin's.
type Result struct {
	Folder   string
	Index    string
	Board    string
	Changed  []string
	Skipped  []string
	Problems []Problem
	Read     []File
	Moves    []Move
	content  []byte
	board    []byte
	// judges reports whether a path from the studio's top is one of the
	// files the builder judges, where the studio holds one: the ones it
	// reads and the ones it writes.
	judges func(p string) bool
	// peers is each skill that is no part of the change and was read to see
	// whether it has a changed skill's name, by its path as the disk spells
	// it, mapped to the object ID of the bytes read, "" where it could not be
	// read as a plain file.
	peers map[string]string
	// written is each file Write put in place, by its path, mapped to the
	// git object ID of its bytes.
	written map[string]string
}

// File is a file a builder read: its path from the studio's top, and the
// git object ID of the bytes it read.
type File struct {
	Path   string `json:"path"`
	Object string `json:"object"`
}

// blobID is git's object ID of a file that holds content: the SHA-1 of the
// object's header and its bytes, as a repository of format 0 makes it. The
// studio is one: saasy runs git in no repository of another format
// (vcs.Repo.CheckOwnConfig).
func blobID(content []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

func (r *Result) skip(file string, p *Problem) {
	r.Skipped = append(r.Skipped, file)
	if p != nil {
		p.File = file
		r.Problems = append(r.Problems, *p)
	}
}

// Write puts the index and the board in their places, as Replace writes a
// file, and names each in Changed where its bytes changed. A write that
// fails is a WriteFailed problem, the file left as it was.
func (r *Result) Write(studio string) {
	r.put(studio, r.Index, r.content, "index")
	r.put(studio, r.Board, r.board, "board")
}

func (r *Result) put(studio, file string, content []byte, what string) {
	if file == "" {
		return
	}
	changed, err := Replace(studio, file, content)
	if err != nil {
		r.Problems = append(r.Problems, Problem{Kind: WriteFailed, File: file, Text: fmt.Sprintf("could not write %s: %v", what, err), Mend: fmt.Sprintf("make %s a plain file or nothing, in a plain folder, and sync again", file)})
		return
	}
	if r.written == nil {
		r.written = map[string]string{}
	}
	r.written[file] = blobID(content)
	if changed {
		r.Changed = append(r.Changed, file)
	}
}

// Unchecked is a file of a builder's folder whose copy git staged is not
// the one the builder read or wrote, by its path from the studio's top: How
// is added, removed, or changed since.
type Unchecked struct {
	Path string `json:"path"`
	How  string `json:"how"`
}

func (u Unchecked) String() string { return fmt.Sprintf("%q was %s", u.Path, u.How) }

// Unchecked holds staged, what the index of the studio's repository holds
// under Folder once every change is staged, each path mapped to its git
// object ID and a path staged as anything but a regular file mapped to "",
// to the files the builder read and the ones Write put in place. Of the
// files the builder judges, it returns each one staged that it did not read
// or write, each it read or wrote that is not staged, and each staged with
// other bytes, sorted by path; none where they agree. Other files under
// Folder are not its to judge. A file Write did not put in place is none the
// builder wrote, so one staged there is named as added. A skill read for its
// name alone (peers) is named where it is staged with other bytes, and never
// where it is not staged: the commit then holds no such skill.
func (r Result) Unchecked(staged map[string]string) []Unchecked {
	want := r.checked()
	var found []Unchecked
	for p, id := range staged {
		if r.judges == nil || !r.judges(p) {
			continue
		}
		switch read, ok := want[p]; {
		case !ok:
			found = append(found, Unchecked{Path: p, How: "added"})
		case id != read:
			found = append(found, Unchecked{Path: p, How: "changed"})
		}
	}
	for p := range want {
		if _, ok := staged[p]; !ok {
			found = append(found, Unchecked{Path: p, How: "removed"})
		}
	}
	for p, read := range r.peers {
		if id, ok := staged[p]; ok && id != read {
			found = append(found, Unchecked{Path: p, How: "changed"})
		}
	}
	slices.SortFunc(found, func(a, b Unchecked) int { return strings.Compare(a.Path, b.Path) })
	return found
}

// checked is each file the builder read and each it wrote, by its path,
// mapped to the object ID of its bytes.
func (r Result) checked() map[string]string {
	want := map[string]string{}
	for _, f := range r.Read {
		want[f.Path] = f.Object
	}
	maps.Copy(want, r.written)
	return want
}

// Compare is Unchecked as problems, each file it names read again from the
// studio as it stands: one that still holds the bytes the check read, or the
// file the sync wrote, is one git stages otherwise than it stands, its mend
// the rule that does so, to remove; any other changed since the check, its
// mend to sync again. A skill read for its name that could not be read then is
// a problem only once it can be.
func (r Result) Compare(studio string, staged map[string]string) []Problem {
	want := r.checked()
	maps.Copy(want, r.peers)
	staged, kept := r.asRead(studio, staged)
	var found []Problem
	for _, u := range r.Unchecked(staged) {
		if read, peer := r.peers[u.Path]; peer && read == "" {
			if _, p, missing := readFile(studio, u.Path); p != nil || missing {
				continue
			}
		}
		p := Problem{Kind: ChangedSince, File: u.Path, Text: fmt.Sprintf("it was %s since the check", u.How), Mend: "sync again, so that it is checked as it stands"}
		switch read, ok := want[u.Path]; {
		case !ok || !holds(studio, u.Path, read):
		case u.How == "removed":
			p = Problem{Kind: StagedOtherwise, File: u.Path,
				Text: "git stages it otherwise than it stands, leaving it out of the commit as the check read it: an ignore rule is over it",
				Mend: "remove the rule over it from the studio's .gitignore files, its .git/info/exclude, or your global ignore file (git's core.excludesFile, by default ~/.config/git/ignore), then sync again"}
		default:
			p = Problem{Kind: StagedOtherwise, File: u.Path,
				Text: "git stages it otherwise than it stands, with other bytes than the ones the check read and it holds: a rule of the studio's .gitattributes changes them",
				Mend: "remove the rule that matches it from the studio's .gitattributes files (a text, eol, ident, working-tree-encoding, or filter attribute), then sync again"}
		}
		if git, ok := kept[u.Path]; ok {
			p.File = git
		}
		found = append(found, p)
	}
	return found
}

// asRead is staged with each file the builder read in the letters it was read
// by, and those files mapped to the letters git stages them by, where the two
// differ: on a disk that folds letter case, git keeps a folder in the letters
// it first had, whatever the disk lists it by since. Only a path the disk
// leads to the same file is taken for one in other letters.
func (r Result) asRead(studio string, staged map[string]string) (as, kept map[string]string) {
	var unstaged []string
	for _, f := range r.Read {
		if _, ok := staged[f.Path]; !ok {
			unstaged = append(unstaged, f.Path)
		}
	}
	for p := range r.peers {
		if _, ok := staged[p]; !ok {
			unstaged = append(unstaged, p)
		}
	}
	if len(unstaged) == 0 {
		return staged, nil
	}
	root, err := openStudio(studio)
	if err != nil {
		return staged, nil
	}
	defer root.Close()
	disk := onDisk{root: root, folders: map[string]error{}}
	as, kept = maps.Clone(staged), map[string]string{}
	read := r.checked()
	for _, p := range unstaged {
		for q, id := range staged {
			if strings.EqualFold(p, q) && disk.same(p, q) {
				// Read in both letters, it is held to the staging in both.
				if _, both := read[q]; !both {
					delete(as, q)
				}
				as[p], kept[p] = id, q
				break
			}
		}
	}
	return as, kept
}

// judgesMarkdown is the files a builder of a folder of .md files judges: each
// directly in dir, its index among them.
func judgesMarkdown(dir string) func(string) bool {
	return func(p string) bool {
		rest, ok := strings.CutPrefix(p, dir+"/")
		return ok && !strings.Contains(rest, "/") && strings.HasSuffix(rest, ".md")
	}
}

type format struct {
	dir, heading, columns string
	tracks                bool
	lists                 []string
	// name judges an entry's ID before its file is read: a problem leaves
	// the entry out, its file still read for problems of its own.
	name func(id string) *Problem
	// skip names a file of the folder that is none of the format's, read and
	// judged by nothing: the specs' folder's old specs.
	skip func(file string) bool
	// folder judges a folder of a folder of files, which is no entry, nil
	// passing it by: the specs' folder refuses one that is no old spec.
	folder func(name string) *Problem
	// lined is whether a problem of an entry's front matter names its line,
	// as a living spec's does.
	lined bool
	// row reads an entry into its cells after its ID, nil leaving it out
	// with no problem; an entry with a problem is left out.
	row func(id string, doc document) ([]string, []Problem)
}

// Research makes the reports' index, sorted by file name.
func Research(studio string) Result {
	res, _, _ := build(studio, format{
		dir: config.StudioResearchDir, heading: "Research", columns: "Name | Title | Track | Date",
		row: func(_ string, doc document) ([]string, []Problem) {
			found := missing(doc, "track", "date")
			title, ok := markdown.Parse([]byte(doc.body)).FirstHeading()
			if !ok {
				found = append(found, *noHeading())
			}
			return []string{title.Text, doc.fields["track"], doc.fields["date"]}, found
		},
	})
	return res
}

// missing is a problem for each of the required keys doc lacks or leaves
// empty.
func missing(doc document, required ...string) []Problem {
	var found []Problem
	for _, key := range required {
		if doc.fields[key] == "" {
			found = append(found, *problem(MissingField, fmt.Sprintf("add %s: <value> to the front matter", key), "missing field %q", key))
		}
	}
	return found
}

// build reads f's folder into an index. It returns the ID of every entry
// the folder holds that its format reads, a .md file but the index or, for
// the tracks, a folder, a link in either place, one whose name draws nothing,
// and one that could not be read among them; and whether the folder was
// listed or is missing, which one that could not be read is not. A studio
// whose own folder cannot be opened is the studio's problem, not the
// folder's.
func build(studio string, f format) (res Result, ids []string, listed bool) {
	res.Folder, res.judges = f.dir, judgesMarkdown(f.dir)
	root, err := openStudio(studio)
	if err != nil {
		res.skip(".", unopened(studio, err))
		return res, nil, false
	}
	defer root.Close()
	folder, err := safefs.OpenDir(root, f.dir, false)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil, true
		}
		res.skip(f.dir, unreadable(err))
		return res, nil, false
	}
	defer folder.Close()
	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		res.skip(f.dir, unreadable(err))
		return res, nil, false
	}
	var content strings.Builder
	fmt.Fprintf(&content, "# %s\n\n`saasy studio sync` writes this index from the files; edits by hand are lost.\n\n| %s |\n| --- | --- | --- | --- |\n", f.heading, f.columns)
	// Removing the extension changes the order of an ID and a longer ID
	// that starts with it: the shorter ID belongs first.
	slices.SortFunc(entries, func(a, b fs.DirEntry) int {
		left, right := a.Name(), b.Name()
		if !f.tracks {
			left, right = strings.TrimSuffix(left, ".md"), strings.TrimSuffix(right, ".md")
		}
		return strings.Compare(left, right)
	})
	for _, entry := range entries {
		name := entry.Name()
		// The plan, the board, and the ended list stand beside the tracks'
		// folders, read or written as files of their own.
		if name == config.StudioIndexFile || f.tracks && (name == config.StudioPlanFile || name == config.StudioBoardFile || name == config.StudioEndedFile) ||
			f.skip != nil && f.skip(name) {
			continue
		}
		if !f.tracks && entry.IsDir() && f.folder != nil {
			if p := f.folder(name); p != nil {
				res.skip(path.Join(f.dir, name), p)
			}
		}
		if !f.tracks && (!strings.HasSuffix(name, ".md") || entry.IsDir()) {
			continue
		}
		link := entry.Type()&os.ModeSymlink != 0
		if f.tracks && !entry.IsDir() && !link {
			continue
		}
		file, id := name, strings.TrimSuffix(name, ".md")
		if f.tracks {
			file, id = path.Join(name, config.StudioTrackFile), name
		}
		ids = append(ids, id)
		if link {
			res.skip(path.Join(f.dir, name), problem(Link, "use a plain file or folder", "a link is refused"))
			continue
		}
		src := path.Join(f.dir, file)
		if strings.IndexFunc(name, cli.Unseen) >= 0 {
			res.skip(src, problem(UnprintableName, "rename it with no character that draws nothing: no control, format, or blank character but a plain space", "its name holds a character that draws nothing"))
			continue
		}
		var named *Problem
		if f.name != nil {
			named = f.name(id)
		}
		var row []string
		var found []Problem
		if raw, p := readEntry(folder, file, f.tracks); p != nil {
			found = []Problem{*p}
		} else {
			res.Read = append(res.Read, File{Path: src, Object: blobID(raw)})
			if doc, p, line := frontMatterAt(raw, f.lists...); p != nil {
				if f.lined {
					p.Text = lineText(line, p.Text)
				}
				found = []Problem{*p}
			} else {
				row, found = f.row(id, doc)
			}
		}
		if named != nil {
			found = append([]Problem{*named}, found...)
		}
		for i := range found {
			found[i].File = src
		}
		res.Problems = append(res.Problems, found...)
		if row == nil || len(found) > 0 {
			res.Skipped = append(res.Skipped, src)
			continue
		}
		fmt.Fprintf(&content, "| [%s](%s) | %s |\n", cell(id), linkPath(file), strings.Join(escaped(row), " | "))
	}
	res.Index = path.Join(f.dir, config.StudioIndexFile)
	res.content = []byte(content.String())
	return res, ids, true
}

func escaped(values []string) []string {
	for i, v := range values {
		values[i] = cell(v)
	}
	return values
}

// markdownPunct are the characters a cell escapes outside a code span: the
// table's pipe, the backslash, a link's brackets, and what Markdown acts on
// in a plain value, HTML, emphasis, strikethrough, an entity, and a backtick
// that opens no span.
const markdownPunct = "\\|[]<*_~&`"

// cell is text in one cell of an index's table, showing the text its file
// holds: a code span stays one, its pipes alone escaped, which the table
// would split at; outside one, every character Markdown or the table acts on
// is escaped. A character that draws nothing (cli.Unseen), a line end among
// them, is a space.
func cell(s string) string {
	s = strings.Map(func(r rune) rune {
		if cli.Unseen(r) {
			return ' '
		}
		return r
	}, s)
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '`' {
			if strings.IndexByte(markdownPunct, s[i]) >= 0 {
				b.WriteByte('\\')
			}
			b.WriteByte(s[i])
			i++
			continue
		}
		n := backticks(s, i)
		if end := closing(s, i+n, n); end >= 0 {
			b.WriteString(s[i : i+n])
			b.WriteString(strings.ReplaceAll(s[i+n:end], "|", "\\|"))
			b.WriteString(s[end : end+n])
			i = end + n
			continue
		}
		b.WriteString(strings.Repeat("\\`", n))
		i += n
	}
	return b.String()
}

// backticks is the length of the run of backticks at s[i:].
func backticks(s string, i int) int {
	n := 0
	for i+n < len(s) && s[i+n] == '`' {
		n++
	}
	return n
}

// closing is where the run of exactly n backticks that closes a code span
// begins, the first such run from from on, -1 where there is none and the
// opening run is text.
func closing(s string, from, n int) int {
	for i := from; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		run := backticks(s, i)
		if run == n {
			return i
		}
		i += run
	}
	return -1
}

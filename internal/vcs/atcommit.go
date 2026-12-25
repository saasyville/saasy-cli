package vcs

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Reading a synced repository at a commit, through git and never from its
// work tree: what a file holds on disk and what the commit holds are two
// things, and only the commit is something somebody committed.
//
// Every object read here is hashed and held to its ID: the commit, each tree
// under it, and each file. git does not do that on an ordinary read, so
// whoever can write a repository's git folder could put other bytes under an
// ID, and a commit with origin's own ID would be read with content origin
// never held. With each object held to its ID, what is read under a commit's
// ID is what that ID was made from, wherever it is read.

// Bounds on what is read of one commit. The entries bound holds a records
// repository of some thousands of tickets, whose commits are read this way;
// in the walk of a whole tree, a tree object of a million bytes is the bound a
// folder meets first, at some 15,000 entries. A tree on the path of a
// one-folder or one-file read is bounded by its entries alone (pathTreeMax).
const (
	maxCommitObject = 1 << 20
	maxTreeObject   = 1 << 20
	maxTreeEntries  = 1 << 16
	maxTreeDepth    = 16
	// maxName is the longest name, in bytes, a folder on macOS or Linux holds.
	maxName = 255
)

// MaxFolderEntries is the most entries a folder may hold for a one-folder or
// one-file read (FolderAt, FileAt) to take it: a writer whose commits are
// read so keeps each folder on the path within it.
const MaxFolderEntries = maxTreeEntries

// pathTreeMax bounds the tree whose ID is tree, on the path of a one-folder
// or one-file read, by the bytes MaxFolderEntries entries of the longest name
// come to, each its mode, a space, the name, a NUL, and an ID in the tree's
// own hash: such a tree is refused by its count of entries, and never by its
// bytes before that count.
func pathTreeMax(tree string) int64 {
	return int64(maxTreeEntries) * int64(len("100644 ")+maxName+1+len(tree)/2)
}

// TreeBoundError is a folder of a commit, on the path of a one-folder or
// one-file read, that the read does not take: its tree holds more than Max
// entries, or, where Bytes is set, more bytes than that many entries of the
// longest name a folder holds come to.
type TreeBoundError struct {
	// Folder is the folder's path from the repository's top, "" the top.
	Commit, Folder string
	Max            int
	Bytes          int64
}

func (e *TreeBoundError) Error() string {
	folder := "the top folder"
	if e.Folder != "" {
		folder = "the folder " + quoted(e.Folder)
	}
	if e.Bytes > 0 {
		return fmt.Sprintf("%s at %s is a tree of %d bytes, more than %d entries of %d-byte names come to, the most a folder is read with", folder, short(e.Commit), e.Bytes, e.Max, maxName)
	}
	return fmt.Sprintf("%s at %s holds more than %d entries, the most a folder is read with", folder, short(e.Commit), e.Max)
}

// TooLargeError is an object larger than its read takes. Path is the file's
// path where the object was read as one (Blob).
type TooLargeError struct {
	Type, ID, Path string
	Size, Max      int64
}

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("the %s %s is %d bytes, over the %d allowed", e.Type, short(e.ID), e.Size, e.Max)
}

// errTreeEntries is a tree past maxTreeEntries entries, which readTree stops
// at.
var errTreeEntries = errors.New("more entries than a tree is read with")

// Entry is one entry of a commit's tree, as git holds it.
type Entry struct {
	// Mode is git's own, in six digits: 100644 and 100755 are regular files,
	// 120000 is a link, 160000 a submodule.
	Mode string
	// Type is blob, commit for a submodule, or tree for a folder FolderAt
	// lists unopened.
	Type string
	// Object is the ID of the entry's object.
	Object string
	// Path is relative to the repository's top folder, with forward slashes.
	Path string
}

// Regular reports whether the entry is a regular file.
func (e Entry) Regular() bool {
	return e.Type == "blob" && (e.Mode == "100644" || e.Mode == "100755")
}

// objectID is git's ID of an object: the hash of its type, its length, and
// its bytes, in the hash the ID it is held to was made with.
func objectID(typ string, body []byte, like string) string {
	h := objectHasher(typ, int64(len(body)), like)
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// objectHasher is objectID for an object read as a stream: the hash with its
// type and its size written, which takes the object's bytes next.
func objectHasher(typ string, size int64, like string) hash.Hash {
	var h hash.Hash = sha1.New()
	if len(like) == sha256.Size*2 {
		h = sha256.New()
	}
	fmt.Fprintf(h, "%s %d\x00", typ, size)
	return h
}

// WrongTypeError is an object that is not of the type it was read as: a
// blob where a commit was expected, a tag where a blob was.
type WrongTypeError struct {
	ID, Want, Got string
}

func (e *WrongTypeError) Error() string {
	return fmt.Sprintf("the object %s is a %s, not a %s", short(e.ID), e.Got, e.Want)
}

// MissingError is an object the repository does not hold, as git answers for
// it: a commit made elsewhere and not fetched here, or one that was lost. Its
// ID is said whole, since a person looks for it in another clone.
type MissingError struct{ Type, ID string }

func (e *MissingError) Error() string {
	return fmt.Sprintf("the %s %s is not in the repository", e.Type, e.ID)
}

// object reads one object of the repository and holds its bytes to its ID.
// Its type and size are asked first, of the object itself: `cat-file
// <type>` given an object of another type reads through it (a tag to what
// it tags, a commit to its tree) and would hand back another object's
// bytes, which the hash would then refuse with a message about a corrupt
// store, after reading them whole.
func (r Repo) object(ctx context.Context, typ, id string, max int64) ([]byte, error) {
	if !commitRe.MatchString(id) {
		return nil, fmt.Errorf("%q is not an object ID", printable(id, 80))
	}
	out, err := r.gitIn(ctx, []byte(id+"\n"), "cat-file", "--batch-check")
	if err != nil {
		return nil, fmt.Errorf("looking up the %s %s: %w", typ, short(id), err)
	}
	// "<id> <type> <size>", or "<id> missing".
	fields := strings.Fields(out)
	if len(fields) == 2 && fields[0] == id && fields[1] == "missing" {
		return nil, &MissingError{Type: typ, ID: id}
	}
	if len(fields) != 3 || fields[0] != id {
		return nil, fmt.Errorf("the %s %s is not in the repository: %s", typ, short(id), printable(strings.TrimSpace(out), 120))
	}
	if fields[1] != typ {
		return nil, &WrongTypeError{ID: id, Want: typ, Got: fields[1]}
	}
	n, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("sizing the %s %s: %w", typ, short(id), err)
	}
	if n > max {
		return nil, &TooLargeError{Type: typ, ID: id, Size: n, Max: max}
	}
	body, err := r.git(ctx, "cat-file", typ, id)
	if err != nil {
		return nil, fmt.Errorf("reading the %s %s: %w", typ, short(id), err)
	}
	if got := objectID(typ, []byte(body), id); got != id {
		return nil, &ObjectError{Dir: r.Dir, Type: typ, ID: id, Got: got}
	}
	return []byte(body), nil
}

// ObjectError is an object whose bytes are not the ones its ID was made
// from.
type ObjectError struct {
	Dir     string
	Type    string
	ID, Got string
}

func (e *ObjectError) Error() string {
	return fmt.Sprintf("the %s read under the ID %s does not hash to that ID (its bytes hash to %s): the object store of %s holds other content under this name, or git was told to read another object in its place. Nothing read from this repository can be taken as what was committed; move it away and make a fresh clone", e.Type, short(e.ID), short(e.Got), e.Dir)
}

// commitObject reads a commit, held to its ID, and returns its tree and its
// parents.
func (r Repo) commitObject(ctx context.Context, commit string) (tree string, parents []string, err error) {
	tree, parents, _, err = r.commitRead(ctx, commit)
	return tree, parents, err
}

// commitRead is commitObject with the commit's committer date, in seconds,
// read as git reads it to order merge bases (commit.c, parse_commit_date):
// the line after the parents is the author's and the next the committer's,
// whose date is the number after its last '>'; 0 where any of it is not so.
func (r Repo) commitRead(ctx context.Context, commit string) (tree string, parents []string, date int64, err error) {
	body, err := r.object(ctx, "commit", commit, maxCommitObject)
	if err != nil {
		return "", nil, 0, err
	}
	// Read the way git reads it, and nothing looser: the tree is the first
	// line, the parents are the lines right after it, and neither may come
	// again further down. A commit with a second tree line is one git reads
	// one way and a looser reader another.
	head, _, _ := bytes.Cut(body, []byte("\n\n"))
	lines := strings.Split(string(head), "\n")
	first, ok := strings.CutPrefix(lines[0], "tree ")
	if !ok || !commitRe.MatchString(first) {
		return "", nil, 0, fmt.Errorf("the commit %s does not open with its tree", short(commit))
	}
	tree = first
	i := 1
	for ; i < len(lines); i++ {
		parent, ok := strings.CutPrefix(lines[i], "parent ")
		if !ok {
			break
		}
		if !commitRe.MatchString(parent) {
			return "", nil, 0, fmt.Errorf("the commit %s names a parent that is no commit ID", short(commit))
		}
		parents = append(parents, parent)
	}
	if i+1 < len(lines) && strings.HasPrefix(lines[i], "author") && strings.HasPrefix(lines[i+1], "committer") {
		if at := strings.LastIndexByte(lines[i+1], '>'); at >= 0 {
			digits := strings.TrimLeft(lines[i+1][at+1:], " \t")
			if end := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
				digits = digits[:end]
			}
			date, _ = strconv.ParseInt(digits, 10, 64)
		}
	}
	for ; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "tree ") || strings.HasPrefix(lines[i], "parent ") {
			return "", nil, 0, fmt.Errorf("the commit %s names a tree or a parent a second time, further down: it is not read", short(commit))
		}
	}
	return tree, parents, date, nil
}

// TreeAt lists every entry of a commit's tree, folders opened, links and
// submodules included: the caller decides what it accepts. The commit and
// each tree are held to their IDs; a file's bytes are held to the entry's
// Object when they are read (Blob).
func (r Repo) TreeAt(ctx context.Context, commit string) ([]Entry, error) {
	tree, _, err := r.commitObject(ctx, commit)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	if err := r.walkTree(ctx, tree, "", 0, &entries); err != nil {
		return nil, fmt.Errorf("listing the files of %s: %w", short(commit), err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

// FolderAt lists the entries directly in folder, a path from the repository's
// top, at a commit: its files, links, and submodules, and the folders in it
// unopened, of Type tree; "" lists the top. Only the trees on the folder's
// path are read, each held to its ID and refused past MaxFolderEntries
// entries (TreeBoundError), so a commit TreeAt would refuse for a folder
// elsewhere, too deep or too large, is read all the same. A commit that holds
// no folder there is no error, and lists nothing.
func (r Repo) FolderAt(ctx context.Context, commit, folder string) ([]Entry, error) {
	var names []string
	if folder != "" {
		names = strings.Split(folder, "/")
	}
	for _, name := range names {
		if name == "" || name == "." || name == ".." {
			return nil, fmt.Errorf("%q is not a folder's path from the repository's top", printable(folder, 120))
		}
	}
	if len(names) > maxTreeDepth {
		return nil, fmt.Errorf("%s is nested more than %d deep", printable(folder, 120), maxTreeDepth)
	}
	tree, _, err := r.commitObject(ctx, commit)
	if err != nil {
		return nil, err
	}
	read := func(at, tree string) ([]treeEntry, error) {
		entries, err := r.pathTree(ctx, commit, at, tree)
		if err != nil && !errors.As(err, new(*TreeBoundError)) {
			err = fmt.Errorf("listing %s at %s: %w", printable(folder, 120), short(commit), err)
		}
		return entries, err
	}
	for i, name := range names {
		entries, err := read(strings.Join(names[:i], "/"), tree)
		if err != nil {
			return nil, err
		}
		j := slices.IndexFunc(entries, func(e treeEntry) bool { return e.name == name })
		if j < 0 || entries[j].mode != "40000" {
			return nil, nil
		}
		tree = entries[j].id
	}
	raw, err := read(folder, tree)
	if err != nil {
		return nil, err
	}
	prefix := ""
	if folder != "" {
		prefix = folder + "/"
	}
	entries := make([]Entry, 0, len(raw))
	for _, e := range raw {
		typ := "blob"
		switch e.mode {
		case "40000":
			typ = "tree"
		case "160000":
			typ = "commit"
		}
		entries = append(entries, Entry{Mode: e.mode, Type: typ, Object: e.id, Path: prefix + e.name})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

// treeEntry is one entry of a tree object as git stores it: the mode, the
// name, and the object's ID.
type treeEntry struct {
	mode, name, id string
}

// pathTree reads tree, the folder at of commit on the path of a one-folder
// or one-file read: held to its ID, at most pathTreeMax bytes, and refused
// past maxTreeEntries entries, both by a TreeBoundError naming the folder.
func (r Repo) pathTree(ctx context.Context, commit, at, tree string) ([]treeEntry, error) {
	entries, err := r.readTree(ctx, tree, pathTreeMax(tree))
	var big *TooLargeError
	switch {
	case errors.Is(err, errTreeEntries):
		return nil, &TreeBoundError{Commit: commit, Folder: at, Max: maxTreeEntries}
	case errors.As(err, &big):
		return nil, &TreeBoundError{Commit: commit, Folder: at, Max: maxTreeEntries, Bytes: big.Size}
	}
	return entries, err
}

// readTree reads one tree object of at most max bytes, held to its ID, into
// its entries, each name once: a tree that holds one twice is read one way
// by git and another by whoever keeps the last. One past maxTreeEntries
// entries is errTreeEntries, read no further.
func (r Repo) readTree(ctx context.Context, tree string, max int64) ([]treeEntry, error) {
	body, err := r.object(ctx, "tree", tree, max)
	if err != nil {
		return nil, err
	}
	rawID := len(tree) / 2
	seen := map[string]bool{}
	var entries []treeEntry
	for len(body) > 0 {
		if len(entries) == maxTreeEntries {
			return nil, errTreeEntries
		}
		// One entry: the mode, a space, the name, a NUL, and the ID as bytes.
		space := bytes.IndexByte(body, ' ')
		nul := bytes.IndexByte(body, 0)
		if space <= 0 || nul <= space+1 || len(body) < nul+1+rawID {
			return nil, fmt.Errorf("the tree %s cannot be read", short(tree))
		}
		mode, name := string(body[:space]), string(body[space+1:nul])
		id := hex.EncodeToString(body[nul+1 : nul+1+rawID])
		body = body[nul+1+rawID:]
		if name == "." || name == ".." || strings.Contains(name, "/") {
			return nil, fmt.Errorf("the tree %s holds an entry named %q", short(tree), printable(name, 80))
		}
		if seen[name] {
			return nil, fmt.Errorf("the tree %s holds the name %q twice", short(tree), printable(name, 80))
		}
		seen[name] = true
		entries = append(entries, treeEntry{mode: mode, name: name, id: id})
	}
	return entries, nil
}

func (r Repo) walkTree(ctx context.Context, tree, prefix string, depth int, entries *[]Entry) error {
	if depth > maxTreeDepth {
		return fmt.Errorf("folders nested more than %d deep", maxTreeDepth)
	}
	raw, err := r.readTree(ctx, tree, maxTreeObject)
	if err != nil {
		return err
	}
	for _, e := range raw {
		if e.mode == "40000" {
			if err := r.walkTree(ctx, e.id, prefix+e.name+"/", depth+1, entries); err != nil {
				return err
			}
			continue
		}
		typ := "blob"
		if e.mode == "160000" {
			typ = "commit"
		}
		*entries = append(*entries, Entry{Mode: e.mode, Type: typ, Object: e.id, Path: prefix + e.name})
		if len(*entries) > maxTreeEntries {
			return fmt.Errorf("more than %d files", maxTreeEntries)
		}
	}
	return nil
}

// Blob reads the file an entry names: at most max bytes, held to the entry's
// object ID. A link or a submodule is an error.
func (r Repo) Blob(ctx context.Context, e Entry, max int64) ([]byte, error) {
	if !e.Regular() {
		return nil, fmt.Errorf("%s is not a regular file (git mode %s)", printable(e.Path, 120), e.Mode)
	}
	body, err := r.object(ctx, "blob", e.Object, max)
	if err != nil {
		if big := (*TooLargeError)(nil); errors.As(err, &big) {
			big.Path = e.Path
		}
		return nil, fmt.Errorf("%s: %w", printable(e.Path, 120), err)
	}
	return body, nil
}

// Content reads what an entry names, a regular file's bytes or the path a
// link points to, at most max bytes, held to the entry's object ID. A
// submodule, or an entry of another mode, is an error.
func (r Repo) Content(ctx context.Context, e Entry, max int64) ([]byte, error) {
	if e.Type != "blob" || (e.Mode != "100644" && e.Mode != "100755" && e.Mode != "120000") {
		return nil, fmt.Errorf("%s is not a regular file or a link (git mode %s)", printable(e.Path, 120), e.Mode)
	}
	body, err := r.object(ctx, "blob", e.Object, max)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", printable(e.Path, 120), err)
	}
	return body, nil
}

// TreeOf is the tree a commit names, the commit held to its ID.
func (r Repo) TreeOf(ctx context.Context, commit string) (string, error) {
	tree, _, err := r.commitObject(ctx, commit)
	return tree, err
}

// FirstParents lists tip and each commit before it by its first parent,
// newest first: the commits a branch has stood at, one for each merge into it.
func (r Repo) FirstParents(ctx context.Context, tip string) ([]string, error) {
	if !commitRe.MatchString(tip) {
		return nil, fmt.Errorf("%q is not a commit ID", printable(tip, 80))
	}
	out, err := r.git(ctx, "rev-list", "--first-parent", tip)
	if err != nil {
		return nil, err
	}
	commits := lines(out)
	for _, c := range commits {
		if !commitRe.MatchString(c) {
			return nil, fmt.Errorf("git answered %q for a commit of %s's history", printable(c, 80), short(tip))
		}
	}
	return commits, nil
}

// TicketTrailers are the values of a commit's ticket trailers (TicketTrailer),
// each one, in its message's order, as git's own trailer parser reads them and
// a branch's commits are read at collect (commitTickets); none for a commit
// that carries none.
func (r Repo) TicketTrailers(ctx context.Context, commit string) ([]string, error) {
	if !commitRe.MatchString(commit) {
		return nil, fmt.Errorf("%q is not a commit ID", printable(commit, 80))
	}
	out, err := r.git(ctx, "log", "-1", "-z", "--no-show-signature", "--format=%H%n%(trailers:key="+TicketTrailer+",valueonly,unfold)", commit)
	if err != nil {
		return nil, fmt.Errorf("reading the trailers of %s: %w", short(commit), err)
	}
	commits := parseTrailerLog(out)
	if len(commits) != 1 || commits[0].ID != commit {
		return nil, fmt.Errorf("git answered %q for the trailers of %s", printable(out, 80), short(commit))
	}
	return commits[0].Tickets, nil
}

// fileAt reads the file at path in a commit's tree, the commit, each tree on
// the way, and the file held to their IDs, at most max bytes, each tree
// refused past MaxFolderEntries entries (TreeBoundError) as FolderAt refuses
// it; nil when the tree holds nothing there, and empty, not nil, when it
// holds something that is no regular file (a link, a folder, a submodule): a
// merge base that holds the path so holds no record there, and does not lack
// the path either.
func (r Repo) fileAt(ctx context.Context, commit, path string, max int64) ([]byte, error) {
	tree, _, err := r.commitObject(ctx, commit)
	if err != nil {
		return nil, err
	}
	names := strings.Split(path, "/")
	for i, name := range names {
		entries, err := r.pathTree(ctx, commit, strings.Join(names[:i], "/"), tree)
		if err != nil {
			return nil, err
		}
		j := slices.IndexFunc(entries, func(e treeEntry) bool { return e.name == name })
		switch {
		case j < 0:
			return nil, nil
		case i < len(names)-1 && entries[j].mode != "40000":
			return nil, nil
		case i < len(names)-1:
			tree = entries[j].id
			continue
		}
		e := Entry{Mode: entries[j].mode, Type: "blob", Object: entries[j].id, Path: path}
		if !e.Regular() {
			return []byte{}, nil
		}
		return r.Blob(ctx, e, max)
	}
	return nil, nil
}

// FileAt is fileAt for a caller outside the package: a file of a commit's
// tree, each object on the way held to its ID.
func (r Repo) FileAt(ctx context.Context, commit, path string, max int64) ([]byte, error) {
	return r.fileAt(ctx, commit, path, max)
}

// AddedIn is the oldest commit of HEAD's history that adds path, a literal
// path from the repository's top folder, "" where none does: for a run's
// record in the records, the commit of the run's claim, which wrote the
// record and the ticket together.
func (r Repo) AddedIn(ctx context.Context, path string) (string, error) {
	out, err := r.git(ctx, "log", "--diff-filter=A", "--format=%H", "--reverse", "--", ":(literal)"+path)
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if first != "" && !commitRe.MatchString(first) {
		return "", fmt.Errorf("git answered %q for the commit that added %s", printable(first, 80), printable(path, 120))
	}
	return first, nil
}

// ChangedBetween lists the paths that differ between two commits, from to
// to, sorted by path: A for a path only to has, D for one only from has, M
// for one whose object or mode differs. An empty from stands for no commit
// at all: every file of to is then an addition. It compares the two trees as
// TreeAt reads them, each object held to its ID, and asks git for no diff.
func (r Repo) ChangedBetween(ctx context.Context, from, to string) ([]Change, error) {
	entries, err := r.ChangedEntries(ctx, from, to)
	if err != nil {
		return nil, err
	}
	changes := make([]Change, 0, len(entries))
	for _, e := range entries {
		changes = append(changes, Change{Path: e.Path, Status: e.Status})
	}
	return changes, nil
}

// ChangedEntry is one path that differs between two commits, with the entry
// the later commit holds at it, or, for a deleted path, the one the earlier
// held.
type ChangedEntry struct {
	// Status is A, M, or D, as ChangedBetween gives it.
	Status string
	Entry
}

// ChangedEntries is ChangedBetween with each path's entry, for a reader that
// goes on to hold the file to its ID (Blob).
func (r Repo) ChangedEntries(ctx context.Context, from, to string) ([]ChangedEntry, error) {
	before := map[string]Entry{}
	if from != "" {
		entries, err := r.TreeAt(ctx, from)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			before[e.Path] = e
		}
	}
	after, err := r.TreeAt(ctx, to)
	if err != nil {
		return nil, err
	}
	changes := []ChangedEntry{}
	for _, e := range after {
		was, had := before[e.Path]
		switch {
		case !had:
			changes = append(changes, ChangedEntry{Status: "A", Entry: e})
		case was.Object != e.Object || was.Mode != e.Mode:
			changes = append(changes, ChangedEntry{Status: "M", Entry: e})
		}
		delete(before, e.Path)
	}
	for _, e := range before {
		changes = append(changes, ChangedEntry{Status: "D", Entry: e})
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	return changes, nil
}

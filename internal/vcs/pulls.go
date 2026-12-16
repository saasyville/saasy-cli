package vcs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// What a run leaves for the reads of its pull request, in a ticket's folder
// under the project's pulls folder (config.Paths.PullsOf): a copy of each
// verified commit, in a folder named by the commit, holding the commit's files
// in tree/ and the pull request's text; and the ticket's history in git/. The
// Architect's session and its readers read them and write neither, and no
// code host's credential is in either: they read the change from here in
// place of a person's checkout of the branch. A shadow that ends done leaves
// the same, a copy of its verified commit and a history of its own, in its
// ticket's folder under the pulls folder's ShadowsDir, apart from the
// ticket's own folder, which the reads of the real pull request read.

// The names in a ticket's folder and in a commit's copy.
const (
	// ShadowsDir is the folder at the pulls folder's top that holds a folder
	// per shadowed ticket, named by its ID, as the pulls folder does per
	// ticket: no ticket's ID is this name, since every ID holds a hyphen.
	ShadowsDir = "shadows"
	// HistoryDir is the ticket's history, a bare repository.
	HistoryDir = "git"
	// CopyTree is the commit's files in a copy, CopyText the pull request's
	// title and body.
	CopyTree = "tree"
	CopyText = "pull-request.md"
)

// historyBaseRef keeps each base commit in a history, by its ID; each
// verified commit is kept under verifiedRef by its ID.
const historyBaseRef = "refs/saasy/base/"

// historyAttributes is a history's info/attributes, which git reads over any
// .gitattributes a commit holds, attribute by attribute: it returns to
// unspecified every attribute that changes what a read prints, binary's parts
// (diff, merge, text) among them, so that no committed file marks another
// binary, names a diff driver, or has its ends or encoding read otherwise. A
// diff driver, a filter, and a textconv are defined in git's config alone,
// and the history's names none.
const historyAttributes = "* !diff !merge !text !eol !working-tree-encoding !whitespace\n"

// historyConfig are the keys a history's own config holds besides what init
// writes: no mailmap, which in a bare repository is read from HEAD's .mailmap
// by default and would rename the authors log and show print; and no rename
// detection, so that a moved file reads as a deletion and an addition.
var historyConfig = [][2]string{{"log.mailmap", "false"}, {"mailmap.blob", ""}, {"diff.renames", "false"}}

// copyLeftOut are the names whose folders a copy leaves out, at any depth and
// in any letter case: git's own folder, which a reader's git or harness takes
// up by its name, and the agent folders (AgentFolders), with .gemini, each
// once. A folder git takes for a repository by what it holds is refused
// instead (repositoryLike).
func copyLeftOut() []string {
	var names []string
	for _, name := range append([]string{".git", ".gemini"}, AgentFolders...) {
		if !slices.Contains(names, foldName(name)) {
			names = append(names, foldName(name))
		}
	}
	return names
}

// foldName is a name as a disk that ignores case, the form of an accent, and
// the code points HFS+ passes over sees it: a Mac's by default, and the one
// git guards its own folder's name against (utf8.c, is_hfs_dotgit).
func foldName(name string) string {
	folded := norm.NFC.String(cases.Fold().String(norm.NFD.String(name)))
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0x200c && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x206a && r <= 0x206f, r == 0xfeff:
			return -1
		}
		return r
	}, folded)
}

// leftOutOfCopy reports whether a part of path, with forward slashes, is one
// of copyLeftOut.
func leftOutOfCopy(path string, out []string) bool {
	for _, part := range strings.Split(path, "/") {
		if slices.Contains(out, foldName(part)) {
			return true
		}
	}
	return false
}

// ForReads is what BuilderRepo.ForReads did of a verified commit. Refused is
// set where nothing was made, and then alone; History and Copy are why the
// history was not made or grown and why the copy was not made, each nil
// where it was; Kept says a copy of the commit was there already and was left
// as it was.
type ForReads struct {
	Refused, History, Copy error
	Kept                   bool
}

// ForReads writes, in dir, a ticket's folder under the project's pulls
// folder, the copy of a collected branch's verified commit and grows the
// ticket's history with it, text being the pull request's title and body,
// left out where nil. It reads the daemon checkout and nothing of the
// Builder's clone, and only the commit Collect verified, built on its base
// (verified). A shadow's repository, its Prefix ShadowPrefix, writes in its
// ticket's folder under the pulls folder's ShadowsDir, and no other writes
// there. Nothing is made unless the pulls folder, dir's parent or a shadow's
// grandparent, is a folder of its own, no link; ShadowsDir and the ticket's
// folder are made where they are missing, and must be ones too. The check of
// the commit, the history, and the copy are made within readsBound, held by
// the wall clock as well as by the process's clock (wallBound), past which
// nothing more is made and nothing is left staged; a context that ends by its
// caller's cause leaves what it stops unmade for ErrStopped, as the commit is
// checked the history and the copy both.
//
// The history is a bare repository saasy alone writes, made at the ticket's
// first copy, its config set then (historyAttributes, historyConfig) with no
// hooks and no remote, and grown by a local fetch from the daemon checkout
// that writes no FETCH_HEAD and starts no housekeeping: the base commit kept
// by historyBaseRef and the verified commit by verifiedRef, each under its
// ID, and HEAD the verified commit.
//
// The copy is written whole under a staging name in dir and renamed to the
// commit's ID, so a reader never meets half of one, and a copy already there
// is left as it is (Kept). Its tree/ holds the commit's files as git stores
// them, read by their IDs and held to them, with no attribute, filter, or
// end-of-line rule applied: a link as a regular file holding its target, a
// submodule's entry as an empty folder, no file a link or executable, and no
// path in git's own folder or an agent folder (copyLeftOut). A commit two of
// whose paths are one name to a disk that ignores case and the form of an
// accent (foldName), one holding a folder git would take for a repository
// (repositoryLike), or one past TreeAt's bounds, is not copied.
func (r BuilderRepo) ForReads(ctx context.Context, c Collected, dir string, text []byte) ForReads {
	if err := r.validate(); err != nil {
		return ForReads{Refused: err}
	}
	until := readsNow().Round(0).Add(readsBound)
	ctx, cancel := context.WithTimeoutCause(ctx, readsBound, errReadsBound)
	defer cancel()
	inner, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	ctx = wallBound{Context: inner, until: until, stop: stop}
	if err := r.verified(ctx, c); err != nil {
		// A context ended as the commit was checked is said in place of the
		// check's words, which would blame the branch.
		if ctx.Err() != nil {
			err = bounded(ctx, context.Cause(ctx))
			return ForReads{History: err, Copy: err}
		}
		return ForReads{Refused: err}
	}
	shadow := r.prefix() == ShadowPrefix
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || filepath.Base(dir) != c.Branch.Ticket || shadow != (filepath.Base(filepath.Dir(dir)) == ShadowsDir) {
		whose := "ticket " + c.Branch.Ticket + "'s folder for the reads"
		if shadow {
			whose = "the folder for the reads of ticket " + c.Branch.Ticket + "'s shadow, in the pulls folder's " + ShadowsDir
		}
		return ForReads{Refused: fmt.Errorf("%q is not the absolute path of %s", dir, whose)}
	}
	folders := []string{dir}
	if shadow {
		folders = []string{filepath.Dir(dir), dir}
	}
	// A link on the way would have the copy written, and later removed,
	// wherever it leads.
	if err := ownFolder(filepath.Dir(folders[0])); err != nil {
		return ForReads{Refused: err}
	}
	for _, folder := range folders {
		if err := os.Mkdir(folder, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return ForReads{Refused: err}
		}
		if err := ownFolder(folder); err != nil {
			return ForReads{Refused: err}
		}
	}
	var f ForReads
	f.History = bounded(ctx, r.growHistory(ctx, c, dir))
	f.Kept, f.Copy = r.copyCommit(ctx, c.Tip, dir, text)
	f.Copy = bounded(ctx, f.Copy)
	return f
}

// readsBound bounds the check of a commit and the making of its ticket's
// history and copy together, well under the hour after which the daemon's
// sweep takes a staging folder, which it judges by the wall clock against the
// folder's own time of change, for a half-made one (internal/daemon/pulls.go):
// so that none is taken while it is written. It is held by the wall clock too
// (wallBound), since the context's deadline stretches while a Mac sleeps.
// Past it, nothing more is made and the staging folder is removed. A test
// sets it, and readsNow, the wall clock it is read by.
var (
	readsBound = 30 * time.Minute
	readsNow   = time.Now
)

// errReadsBound is the cause of the end of a copy's context at readsBound.
var errReadsBound = errors.New("the bound of a copy for the reads passed")

// wallBound is a copy's context with its bound held by the wall clock as well
// as by its deadline: Go's timers on macOS stand still while the Mac sleeps
// and the wall clock does not. Each check of the bound, a call of Err, that
// finds the wall clock at or past until, a time with no monotonic reading,
// ends the context with errReadsBound, as the deadline would.
type wallBound struct {
	context.Context
	until time.Time
	stop  context.CancelCauseFunc
}

func (w wallBound) Err() error {
	if !readsNow().Before(w.until) {
		w.stop(errReadsBound)
	}
	return w.Context.Err()
}

// ErrStopped is why a copy for the reads, or its history, was not made where
// the context ForReads was handed ended first, by a cause of its caller's,
// which the caller says in its own words: Go's would name no stop.
var ErrStopped = errors.New("stopped before it was made")

// bounded is err, said as the bound's where the copy's context ended at
// readsBound, and ErrStopped where it ended by its caller's cause. The cause
// is asked only of an err: a context not ended gives its Err for it, which
// reads the wall clock (wallBound.Err).
func bounded(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	switch cause := context.Cause(ctx); {
	case cause == nil:
		return err
	case errors.Is(cause, errReadsBound):
		return fmt.Errorf("not made within its bound of %s: %w", readsBound, err)
	}
	return ErrStopped
}

// ownFolder refuses path unless Lstat finds a folder there, no link.
func ownFolder(path string) error {
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a folder of its own: %v", path, describeMode(info, err))
	}
	return nil
}

// describeMode says what Lstat found at a path that is no plain folder.
func describeMode(info fs.FileInfo, err error) string {
	if err != nil {
		return err.Error()
	}
	return "it is " + info.Mode().Type().String()
}

// growHistory makes the ticket's history in dir where it is missing and
// fetches c's verified commit into it from the daemon checkout.
func (r BuilderRepo) growHistory(ctx context.Context, c Collected, dir string) error {
	history := filepath.Join(dir, HistoryDir)
	switch info, err := os.Lstat(history); {
	case errors.Is(err, fs.ErrNotExist):
		if err := makeHistory(ctx, dir, history); err != nil {
			return fmt.Errorf("making the history: %w", err)
		}
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder: %s", history, describeMode(info, nil))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// GIT_DIR names the history itself, so that no repository above it is
	// ever found in its place.
	git := call{profile: local, dir: history, env: []string{"GIT_DIR=" + history}, group: r.OwnGroup}
	fetch := git
	fetch.config = slices.Clone(housekeepingOff)
	tip := verifiedRef + c.Tip
	if _, err := fetch.run(ctx, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", r.Checkout, verifiedRef+c.Branch.Name+":"+tip); err != nil {
		return fmt.Errorf("fetching %s from the daemon checkout: %w", short(c.Tip), err)
	}
	if got, err := git.run(ctx, "rev-parse", "--verify", "--quiet", tip+"^{commit}"); err != nil || strings.TrimSpace(got) != c.Tip {
		_, _ = git.run(ctx, "update-ref", "-d", tip)
		return fmt.Errorf("the history holds %s, not the verified commit %s (%v)", short(strings.TrimSpace(got)), short(c.Tip), err)
	}
	if _, err := git.run(ctx, "merge-base", "--is-ancestor", c.Branch.Base, c.Tip); err != nil {
		return fmt.Errorf("%s is not built on the base commit %s in the history", short(c.Tip), short(c.Branch.Base))
	}
	if _, err := git.run(ctx, "update-ref", historyBaseRef+c.Branch.Base, c.Branch.Base); err != nil {
		return err
	}
	if _, err := git.run(ctx, "update-ref", "--no-deref", "HEAD", c.Tip); err != nil {
		return err
	}
	return nil
}

// makeHistory makes the bare repository at history, under a staging name in
// dir moved there once its config is written: with no template, so with no
// hooks folder, and with no remote.
func makeHistory(ctx context.Context, dir, history string) error {
	staged, err := os.MkdirTemp(dir, stagedPrefix)
	if err != nil {
		return err
	}
	made := false
	defer func() {
		if !made {
			_ = discard(staged)
		}
	}()
	if err := os.Chmod(staged, 0o755); err != nil {
		return err
	}
	if _, err := (call{profile: local, dir: dir}).run(ctx, "init", "--quiet", "--bare", "--template=", "-b", "main", "--", staged); err != nil {
		return err
	}
	git := call{profile: local, dir: staged, env: []string{"GIT_DIR=" + staged}}
	for _, kv := range historyConfig {
		if _, err := git.run(ctx, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	info := filepath.Join(staged, "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(info, "attributes"), []byte(historyAttributes), 0o644); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := osRename(staged, history); err != nil {
		return err
	}
	made = true
	return nil
}

// copyCommit writes the copy of commit in dir, under a staging name renamed
// to the commit's ID once whole; kept where a copy of it is there already,
// which is left as it is.
func (r BuilderRepo) copyCommit(ctx context.Context, commit, dir string, text []byte) (kept bool, err error) {
	final := filepath.Join(dir, commit)
	if _, err := os.Lstat(final); err == nil {
		return true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	staged, err := os.MkdirTemp(dir, stagedPrefix)
	if err != nil {
		return false, err
	}
	made := false
	defer func() {
		if !made {
			_ = discard(staged)
		}
	}()
	if err := os.Chmod(staged, 0o755); err != nil {
		return false, err
	}
	read := r.checkout(local)
	if err := writeTree(ctx, Repo{Dir: r.Checkout}, read, commit, filepath.Join(staged, CopyTree)); err != nil {
		return false, err
	}
	if text != nil {
		if err := writeNew(filepath.Join(staged, CopyText), bytes.NewReader(text), int64(len(text))); err != nil {
			return false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := osRename(staged, final); err != nil {
		// Another run made it meanwhile: the first copy stands.
		if _, lerr := os.Lstat(final); lerr == nil {
			return true, nil
		}
		return false, err
	}
	made = true
	return false, nil
}

// NameClashError is a commit two of whose paths are one name to a disk that
// ignores case and the form of an accent (foldName): written out, one would
// be read for the other.
type NameClashError struct {
	Commit, A, B string
}

func (e *NameClashError) Error() string {
	return fmt.Sprintf("the commit %s holds %s and %s, which a disk that ignores case and the form of an accent takes for one name", short(e.Commit), quoted(printable(e.A, 120)), quoted(printable(e.B, 120)))
}

// writeTree writes the files of commit, as src holds them, at dest, which it
// makes, each held to its ID, read through read in one git call.
func writeTree(ctx context.Context, src Repo, read call, commit, dest string) error {
	entries, err := src.TreeAt(ctx, commit)
	if err != nil {
		return err
	}
	out := copyLeftOut()
	var kept []Entry
	for _, e := range entries {
		if !leftOutOfCopy(e.Path, out) {
			kept = append(kept, e)
		}
	}
	if err := nameClash(commit, kept); err != nil {
		return err
	}
	if err := repositoryLike(commit, kept); err != nil {
		return err
	}
	if err := os.Mkdir(dest, 0o755); err != nil {
		return err
	}
	var blobs []Entry
	for _, e := range kept {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dest, filepath.FromSlash(e.Path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if e.Type == "commit" {
			// A submodule's entry: nothing of it is in this repository.
			if err := os.Mkdir(path, 0o755); err != nil {
				return err
			}
			continue
		}
		blobs = append(blobs, e)
	}
	return writeBlobs(ctx, read, dest, blobs)
}

// nameClash refuses entries two of whose paths, or of the folders on their
// way, are one name to foldName but are written apart.
func nameClash(commit string, entries []Entry) error {
	seen := map[string]string{}
	for _, e := range entries {
		for i := 0; i <= len(e.Path); i++ {
			if i < len(e.Path) && e.Path[i] != '/' {
				continue
			}
			name := e.Path[:i]
			key := foldName(name)
			if was, ok := seen[key]; ok && was != name {
				return &NameClashError{Commit: commit, A: was, B: name}
			}
			seen[key] = name
		}
	}
	return nil
}

// RepositoryLikeError is a commit one of whose folders, its top included,
// git would take for a repository by what it holds (repositoryLike).
type RepositoryLikeError struct {
	Commit, Folder string
}

func (e *RepositoryLikeError) Error() string {
	where := "the top folder"
	if e.Folder != "" {
		where = "the folder " + quoted(printable(e.Folder, 120))
	}
	return fmt.Sprintf("%s of the commit %s holds a HEAD beside an objects and a refs, or beside a commondir, which git takes for a repository", where, short(e.Commit))
}

// repositoryLike refuses entries any folder of which, its top included, git
// would take for a repository by what it holds, whatever its name: a HEAD
// beside an objects and a refs, or beside a commondir through which git finds
// them (setup.c, is_git_directory), by names folded as foldName folds them.
// git's discovery takes such a folder for a bare repository wherever
// safe.bareRepository is all, its default, and a reader's git run there
// would read the branch's own config, a diff driver's command among it.
func repositoryLike(commit string, entries []Entry) error {
	held := map[string]map[string]bool{}
	var folders []string
	for _, e := range entries {
		parts := strings.Split(e.Path, "/")
		for i, part := range parts {
			folder := strings.Join(parts[:i], "/")
			if held[folder] == nil {
				held[folder] = map[string]bool{}
				folders = append(folders, folder)
			}
			held[folder][foldName(part)] = true
		}
	}
	for _, folder := range folders {
		if names := held[folder]; names["head"] && (names["objects"] && names["refs"] || names["commondir"]) {
			return &RepositoryLikeError{Commit: commit, Folder: folder}
		}
	}
	return nil
}

// writeBlobs writes each of blobs at its path under dest, a regular file of
// the blob's bytes as git stores them, read by one `cat-file --batch`, which
// applies no attribute and no filter, and held to the entry's ID as it is
// written.
func writeBlobs(ctx context.Context, read call, dest string, blobs []Entry) error {
	if len(blobs) == 0 {
		return nil
	}
	var ids bytes.Buffer
	for _, e := range blobs {
		ids.WriteString(e.Object + "\n")
	}
	read.stdin = ids.Bytes()
	return read.pipe(ctx, func(out io.Reader) error {
		answers := bufio.NewReader(out)
		for _, e := range blobs {
			if err := ctx.Err(); err != nil {
				return err
			}
			// "<id> <type> <size>", the bytes, and a newline; "<id> missing".
			header, err := answers.ReadString('\n')
			if err != nil {
				return fmt.Errorf("reading %s: %w", printable(e.Path, 120), err)
			}
			fields := strings.Fields(header)
			if len(fields) != 3 || fields[0] != e.Object {
				return fmt.Errorf("git answered %q for %s", printable(strings.TrimSpace(header), 120), printable(e.Path, 120))
			}
			if fields[1] != "blob" {
				return &WrongTypeError{ID: e.Object, Want: "blob", Got: fields[1]}
			}
			size, err := strconv.ParseInt(fields[2], 10, 64)
			if err != nil || size < 0 {
				return fmt.Errorf("git answered %q for the size of %s", printable(fields[2], 40), printable(e.Path, 120))
			}
			h := objectHasher("blob", size, e.Object)
			if err := writeNew(filepath.Join(dest, filepath.FromSlash(e.Path)), io.TeeReader(answers, h), size); err != nil {
				return err
			}
			if got := hex.EncodeToString(h.Sum(nil)); got != e.Object {
				return &ObjectError{Dir: read.dir, Type: "blob", ID: e.Object, Got: got}
			}
			if end, err := answers.ReadByte(); err != nil || end != '\n' {
				return fmt.Errorf("git's answer for %s is cut short", printable(e.Path, 120))
			}
		}
		return nil
	}, "cat-file", "--batch")
}

// writeNew writes size bytes of from to a new regular file at path, readable
// and never executable, never through a link.
func writeNew(path string, from io.Reader, size int64) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	_, err = io.CopyN(file, from, size)
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// maxPullText bounds the pull request's text a later copy takes from an
// earlier one: a body the host takes is at most 65,536 characters.
const maxPullText = 1 << 20

// PullText is the pull request's text of the ticket's newest copy in dir, a
// ticket's folder for the reads, which a later round's copy carries since a
// round writes none; nil where no copy holds one.
func PullText(dir string) []byte {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var newest []byte
	var at time.Time
	for _, e := range entries {
		if !commitRe.MatchString(e.Name()) || !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name(), CopyText)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxPullText || (newest != nil && !info.ModTime().After(at)) {
			continue
		}
		if text, err := os.ReadFile(path); err == nil {
			newest, at = text, info.ModTime()
		}
	}
	return newest
}

// RemovePulls removes a ticket's folder for the reads whole, dir, under the
// pulls folder or under its ShadowsDir, a link in it removed and never
// followed; one that is not there is no error. Nothing is removed unless the
// pulls folder, and for a shadow's folder ShadowsDir too, is a folder of its
// own, since through a link at either the removal would reach wherever it
// leads.
func RemovePulls(dir string) error {
	parents := []string{filepath.Dir(dir)}
	if filepath.Base(parents[0]) == ShadowsDir {
		parents = []string{filepath.Dir(parents[0]), parents[0]}
	}
	for _, parent := range parents {
		if _, err := os.Lstat(parent); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err := ownFolder(parent); err != nil {
			return fmt.Errorf("nothing is removed: %w", err)
		}
	}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return discard(dir)
}

// SweepHalfMade removes each half-made copy or history in a ticket's folder
// for the reads, dir, its own or its shadow's, last changed before before:
// what a run stopped while it wrote one left under its staging name. It
// returns the names removed.
func SweepHalfMade(dir string, before time.Time) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), stagedPrefix) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(before) {
			continue
		}
		if err := discard(filepath.Join(dir, e.Name())); err != nil {
			return removed, err
		}
		removed = append(removed, e.Name())
	}
	return removed, nil
}

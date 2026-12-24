package charter

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// DraftDir is the folder of the workspace the Architect's session writes what
// it proposes for the charter into: files at the paths they would have in the
// charter. `saasy charter apply`, the Chief's, lays them over the charter's.
const DraftDir = "charter-draft"

// maxDraftDepth bounds how deep a draft's folders go: a charter's own files
// are at most two folders down.
const maxDraftDepth = 4

// ApplyOptions are the flags and the terminal of `saasy charter apply`.
type ApplyOptions struct {
	// Message is the commit's; a default names the machine.
	Message string
	// In and Out are the terminal the question is asked on. IsTerminal says
	// whether they are one; with none, apply refuses, since nothing could
	// answer for the Chief.
	In         io.Reader
	Out        io.Writer
	IsTerminal func() bool
}

// ApplyResult is what `saasy charter apply` did.
type ApplyResult struct {
	Project string `json:"project"`
	Charter string `json:"charter"`
	Draft   string `json:"draft"`
	// Applied are the draft's files, by their paths in the charter.
	Applied []string `json:"applied"`
	// Declined is true when the Chief answered no: nothing was changed.
	Declined bool `json:"declined"`
	// Commit is the commit made, Pushed whether origin has it; PushWarning
	// says why not.
	Commit      string `json:"commit,omitempty"`
	Pushed      bool   `json:"pushed"`
	PushWarning string `json:"push_warning,omitempty"`
	// Workspace is what was written into the workspace from the new commit.
	Workspace *WorkspaceResult `json:"workspace,omitempty"`
	// UnseenRequests is the warning of [reviewer] unseen_requests in the
	// charter as the draft would leave it, where it is set, said before the
	// question (Reviewer.Warning).
	UnseenRequests string `json:"unseen_requests,omitempty"`
}

// Apply is the Chief's command: it reads the draft, lays it over the
// charter's commit in memory, checks the result as a charter, shows what
// changes, asks yes or no on the terminal, and on yes commits as the Chief,
// pushes, writes the files into the charter's folder and the workspace, and
// removes the applied files from the draft. Nothing on disk changes before
// the yes, so a no, or a draft that does not check, leaves the charter as it
// was. A charter with uncommitted changes is refused first: the draft is
// laid over the commit, and a folder that is not the commit would be two
// sets of changes nobody read together.
func (c Clone) Apply(ctx context.Context, opts ApplyOptions) (ApplyResult, error) {
	p := config.Paths{Root: c.root}
	draft := filepath.Join(p.Workspace(c.Project), DraftDir)
	res := ApplyResult{Project: c.Project, Charter: c.Dir, Draft: draft, Applied: []string{}}
	if opts.IsTerminal == nil || !opts.IsTerminal() {
		return res, fmt.Errorf("`saasy charter apply` asks yes or no on a terminal before it changes the charter, and there is none here. Nothing was changed; run it from your own terminal")
	}
	if err := c.guard(ctx); err != nil {
		return res, err
	}
	head, err := c.repo.Head(ctx)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if head == "" {
		return res, fmt.Errorf("the charter of project %s, at %s, has no commit; `saasy charter init --project %s` writes its first one, and a draft is applied over a commit", c.Project, c.Dir, c.Project)
	}
	held, err := c.checkCommit(ctx, head)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	uncommitted, err := c.uncommitted(ctx, held)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if len(uncommitted) > 0 {
		return res, fmt.Errorf("the charter of project %s has uncommitted changes (%s), and a draft is laid over the commit: commit them first with `saasy charter sync`, or put the files in %s back as the commit has them. Nothing was changed", c.Project, paths(uncommitted), c.Dir)
	}
	pull, err := c.pull(ctx)
	if err != nil {
		return res, fmt.Errorf("nothing was changed: %w", err)
	}
	if pull.HasRemote && pull.To != "" && !pull.Level() {
		return res, fmt.Errorf("the charter of project %s holds %d commit(s) its origin does not have, and a draft is applied over what origin holds: `saasy charter sync` lists them and pushes them when told to. Nothing was changed", c.Project, pull.Ahead)
	}
	before, err := c.repo.Head(ctx)
	if err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}
	if held, err = c.checkCommit(ctx, before); err != nil {
		return res, fmt.Errorf("the charter of project %s: %w", c.Project, err)
	}

	// The draft, as plain files, through one open handle on the folder that
	// is used again when the applied files are removed: the session that
	// writes the workspace may swap the folder for a link while the Chief
	// reads the diff, and a handle opened once by name follows no link, then
	// or later.
	drafted, draftRoot, err := readDraft(p.Workspace(c.Project))
	if err != nil {
		return res, err
	}
	if draftRoot != nil {
		defer draftRoot.Close()
	}
	if len(drafted) == 0 {
		return res, fmt.Errorf("there is nothing in %s to apply: the Architect's session writes what it proposes for the charter there, at the paths the files have in the charter (%s, %s<name>, %s<name>)", draft, File, TemplatesDir, ArchitectDir)
	}
	for p := range drafted {
		res.Applied = append(res.Applied, p)
	}
	sort.Strings(res.Applied)

	// The commit's files with the draft laid over, checked as a charter.
	// Every regular file of the commit is read, the README too: the new
	// commit is built from these bytes and no other.
	all := map[string][]byte{}
	nodes := make([]node, 0, len(held.entries)+len(drafted))
	for path, e := range held.entries {
		kind := other
		switch {
		case e.Regular():
			kind = regular
		case e.Mode == "120000":
			kind = link
		case e.Mode == "160000":
			kind = submodule
		}
		if _, replaced := drafted[path]; replaced {
			continue
		}
		nodes = append(nodes, node{Path: path, Kind: kind})
		if kind != regular || !mayHold(path) {
			continue
		}
		raw, err := c.repo.Blob(ctx, e, maxFile)
		if err != nil {
			return res, fmt.Errorf("the charter of project %s: %s: %w", c.Project, printable(path), err)
		}
		all[path] = raw
	}
	for path, raw := range drafted {
		nodes = append(nodes, node{Path: path, Kind: regular})
		all[path] = raw
	}
	// judge wants the files saasy reads: every file of all is one.
	got := checkFiles(c.here(), nodes, all)
	if len(got.problems) > 0 {
		return res, &CheckError{Project: c.Project, What: "the commit " + short(before) + " with " + draft + " laid over it", Problems: got.problems, Fix: "Nothing was changed. Mend the draft and run `saasy charter apply` again." + got.blocks}
	}

	// What changes, line by line, for the Chief to decide on. A draft file
	// that is the commit's already, byte for byte, changes nothing and is
	// not applied; a draft of only such files stops here.
	var shown, applied []string
	for _, path := range res.Applied {
		was, found := held.entries[path]
		var a []byte
		var head string
		switch {
		case !found:
			head = "  A " + whole(path)
		case !was.Regular():
			head = fmt.Sprintf("  M %s  (was not a regular file: git mode %s)", whole(path), was.Mode)
		default:
			if a, err = c.repo.Blob(ctx, was, maxFile); err != nil {
				return res, fmt.Errorf("the charter of project %s: %s: %w", c.Project, printable(path), err)
			}
			if bytes.Equal(a, drafted[path]) {
				continue
			}
			head = "  M " + whole(path)
		}
		applied = append(applied, path)
		shown = append(shown, head)
		for _, line := range lineDiff(a, drafted[path]) {
			shown = append(shown, "    "+line)
		}
	}
	res.Applied = applied
	if len(res.Applied) == 0 {
		return res, fmt.Errorf("every file in %s is already what the charter's commit %s holds, byte for byte: there is nothing to apply. Nothing was changed; remove the draft's files by hand", draft, short(before))
	}
	fmt.Fprintf(opts.Out, "charter %s, at %s, with %s laid over it:\n", c.Dir, short(before), draft)
	for _, line := range shown {
		fmt.Fprintln(opts.Out, line)
	}
	fmt.Fprintln(opts.Out, "  Every line that goes (-) and comes (+) is shown, whole.")
	// What the check of the Architect's settings could not look at, said as
	// `charter status` says it, before the question.
	if n := len(got.unexamined); n > 0 {
		fmt.Fprintf(opts.Out, "  note: %s:\n", unexaminedNote(n))
		for _, path := range got.unexamined {
			fmt.Fprintf(opts.Out, "    %s\n", whole(path))
		}
	}
	if res.UnseenRequests = got.contents.Reviewer.Warning(c.Project); res.UnseenRequests != "" {
		fmt.Fprintf(opts.Out, "  warning: %s\n", res.UnseenRequests)
	}
	fmt.Fprint(opts.Out, "Commit this as you, push it, and write the workspace from it? Type yes to apply, anything else to stop: ")
	answer, err := bufio.NewReader(opts.In).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return res, fmt.Errorf("reading the answer: %w; nothing was changed", err)
	}
	if strings.TrimSpace(answer) != "yes" {
		res.Declined = true
		fmt.Fprintln(opts.Out, "Nothing was changed.")
		return res, nil
	}

	// Yes: the commit, from the bytes that were checked.
	message := opts.Message
	if message == "" {
		message = "charter apply from " + config.Machine()
	}
	commit, err := c.repo.CommitFiles(ctx, before, all, message)
	if err != nil {
		return res, fmt.Errorf("committing the charter of project %s: %w", c.Project, err)
	}
	res.Commit = commit
	// The folder follows the commit: the draft's files written into it, as
	// plain files, through the clone opened as a root.
	done := landed{project: c.Project, commit: commit, made: true, remote: pull.HasRemote}
	if err := c.writeInto(drafted); err != nil {
		return res, fmt.Errorf("%s; its folder could not be brought in line with it, and the draft was left as it is: %w. `saasy charter status` says what differs: put those files in %s back as the commit has them, then run %s", done, err, c.Dir, done.sync())
	}
	// The applied files leave the draft now, before the push and the
	// workspace: what is in the commit is not a draft any more, whatever a
	// later step does. Folders are left as they are.
	if err := removeFromDraft(draftRoot, res.Applied); err != nil {
		return res, fmt.Errorf("%s; %w. Every file of the draft that was applied is in the commit: remove by hand those still in %s, then run %s", done, err, draft, done.sync())
	}
	done.drafted = res.Applied
	if pull.HasRemote {
		var sync SyncResult
		if err := c.push(ctx, &sync, pull.Origin, commit); err != nil {
			return res, done.pushStopped(err)
		}
		res.Pushed, res.PushWarning = sync.Pushed, sync.PushWarning
		done.atOrigin = res.PushWarning == ""
	}
	ch, err := c.read(ctx)
	if err != nil {
		return res, done.stopped(err)
	}
	if res.Workspace, err = ch.WriteWorkspace(ctx); err != nil {
		return res, done.stopped(err)
	}
	return res, nil
}

// removeFromDraft takes the applied files out of the draft, through the
// handle readDraft opened on it.
func removeFromDraft(root *os.Root, applied []string) error {
	for _, path := range applied {
		if err := root.Remove(filepath.FromSlash(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing %s from the draft: %w", path, err)
		}
	}
	return nil
}

// readDraft reads the workspace's draft folder: regular files only, each by
// a path a charter could hold (inside the folder, not under .git), read as
// plain files. A link anywhere, a file of another kind, or a folder too deep
// is refused. An absent folder is an empty draft, with a nil root. The
// folder is opened under the workspace by its name, as a plain folder and
// never through a link (safefs.OpenDir), and everything under it goes
// through that one handle: a link the session puts in the folder's place, or
// on the way to a file, between the walk and a read, or between the read and
// the removal after the Chief's yes, leads nowhere outside it (os.Root). The
// caller closes the root.
func readDraft(workspace string) (map[string][]byte, *os.Root, error) {
	files := map[string][]byte{}
	dir := filepath.Join(workspace, DraftDir)
	ws, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, nil, err
	}
	defer ws.Close()
	if _, err := ws.Lstat(DraftDir); errors.Is(err, os.ErrNotExist) {
		return files, nil, nil
	}
	root, err := safefs.OpenDir(ws, DraftDir, false)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w; the draft is a plain folder of files at the paths they have in the charter", dir, err)
	}
	count := 0
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if strings.Count(rel, "/") >= maxDraftDepth {
			return fmt.Errorf("%s is deeper than any file of a charter", filepath.Join(dir, rel))
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link, and a draft holds plain files and folders only: nothing is followed", filepath.Join(dir, rel))
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fmt.Errorf("%s holds a git folder, which no draft may carry into the charter", filepath.Join(dir, rel))
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", filepath.Join(dir, rel))
		}
		if passedOver[d.Name()] {
			return nil
		}
		if !fs.ValidPath(rel) || rel == ".git" || strings.HasPrefix(rel, ".git/") || path.Clean(rel) != rel {
			return fmt.Errorf("%s is not a path a charter holds", filepath.Join(dir, rel))
		}
		count++
		if count > maxDiskFiles {
			return fmt.Errorf("%s holds more than %d files, and a charter is a handful", dir, maxDiskFiles)
		}
		raw, err := safefs.ReadIn(root, filepath.FromSlash(rel), maxFile)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(dir, rel), err)
		}
		files[rel] = raw
		return nil
	})
	if err != nil {
		root.Close()
		// The walk names a draft's file by whatever name the session gave it,
		// so what it says is written out, as the check's problems are.
		return nil, nil, fmt.Errorf("the draft at %s cannot be applied: %s. Nothing was changed", dir, cli.WrittenOut(err.Error()))
	}
	return files, root, nil
}

// writeInto writes files into the clone's folder at their paths, as plain
// files, through the folder opened as a root: a link at a name or on the way
// is replaced or refused, never written through.
func (c Clone) writeInto(files map[string][]byte) error {
	root, err := os.OpenRoot(c.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for p, raw := range files {
		dir := root
		if parent := path.Dir(p); parent != "." {
			sub, err := safefs.OpenDir(root, filepath.FromSlash(parent), true)
			if err != nil {
				return fmt.Errorf("%s: %w", filepath.Join(c.Dir, filepath.FromSlash(parent)), err)
			}
			dir = sub
		}
		name := path.Base(p)
		if err := dir.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s: %w", filepath.Join(c.Dir, filepath.FromSlash(p)), err)
		}
		err := safefs.Create(dir, name, raw, 0o644)
		if dir != root {
			dir.Close()
		}
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(c.Dir, filepath.FromSlash(p)), err)
		}
	}
	return nil
}

// terminal reports whether stdin and stdout are a terminal.
func terminal() bool {
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		info, err := f.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice == 0 {
			return false
		}
	}
	return true
}

package vcs

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// Written is one thing a collected branch holds that its base does not: a
// commit's own text, or a file a commit adds or changes.
type Written struct {
	// Commit is the commit that wrote it.
	Commit string `json:"commit"`
	// Path is the file's path in the repo, Builder-written text; "" for the
	// commit's own text: its author, its committer, and its message.
	Path string `json:"path,omitempty"`
}

// gitlinkMode is the mode of a tree entry that names a commit of another
// repository (a submodule): it has no content in this one.
const gitlinkMode = "160000"

// EachWritten calls visit for everything a push of the collected branch would
// send to origin beyond the base: each commit from the base to the verified
// commit, with its text as git stores it, and each file a commit adds or
// changes, with its content as a stream. The run command looks there for the
// secrets it holds before it pushes.
//
// Everything is read in the daemon checkout, from the commit Collect
// verified; nothing of the Builder's clone is touched. A merge commit is
// compared with each of its parents, so a file that enters through a merge is
// visited too. A file is visited once per path, however many commits carry
// the same content there. visit's error ends the walk and is returned.
func (r BuilderRepo) EachWritten(ctx context.Context, c Collected, visit func(w Written, content io.Reader) error) error {
	if err := r.validate(); err != nil {
		return err
	}
	if err := r.verified(ctx, c); err != nil {
		return fmt.Errorf("reading what a branch wrote: %w", err)
	}
	git := r.checkout(local)
	out, err := git.run(ctx, "rev-list", "--reverse", c.Branch.Base+".."+c.Tip)
	if err != nil {
		return fmt.Errorf("listing the commits of %s: %w", c.Branch.Name, err)
	}
	seen := map[string]bool{}
	for _, commit := range strings.Fields(out) {
		if !commitRe.MatchString(commit) {
			return fmt.Errorf("git's list of the commits of %s holds %q, which is not a commit ID", c.Branch.Name, printable(commit, 80))
		}
		w := Written{Commit: commit}
		if err := git.pipe(ctx, func(content io.Reader) error { return visit(w, content) }, "cat-file", "commit", commit); err != nil {
			return fmt.Errorf("reading commit %s: %w", short(commit), err)
		}
		raw, err := git.run(ctx, "diff-tree", "-r", "-m", "--root", "--no-renames", "--no-ext-diff", "--no-commit-id", "--raw", "-z", commit)
		if err != nil {
			return fmt.Errorf("listing the files commit %s changes: %w", short(commit), err)
		}
		fields := strings.Split(raw, "\x00")
		if n := len(fields); n > 0 && fields[n-1] == "" {
			fields = fields[:n-1]
		}
		if len(fields)%2 != 0 {
			return fmt.Errorf("git's list of the files commit %s changes is cut short", short(commit))
		}
		for i := 0; i < len(fields); i += 2 {
			// ":<old mode> <new mode> <old id> <new id> <status>", then the path.
			meta, path := strings.Fields(strings.TrimPrefix(fields[i], ":")), fields[i+1]
			if len(meta) != 5 || !commitRe.MatchString(meta[3]) || path == "" {
				return fmt.Errorf("git's entry for a file of commit %s cannot be read: %q", short(commit), printable(fields[i], 120))
			}
			mode, blob, status := meta[1], meta[3], meta[4]
			if status == "D" || strings.Trim(blob, "0") == "" {
				continue
			}
			if seen[blob+"\x00"+path] {
				continue
			}
			seen[blob+"\x00"+path] = true
			w := Written{Commit: commit, Path: path}
			if mode == gitlinkMode {
				// Nothing to read but the name it was given.
				if err := visit(w, strings.NewReader("")); err != nil {
					return err
				}
				continue
			}
			if err := git.pipe(ctx, func(content io.Reader) error { return visit(w, content) }, "cat-file", "blob", blob); err != nil {
				return fmt.Errorf("reading %s of commit %s: %w", printable(path, 120), short(commit), err)
			}
		}
	}
	return nil
}

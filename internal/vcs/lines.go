package vcs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// AddedLine is one line a diff adds, as the commit it reaches holds it: Path
// from the repository's top folder, Number counted from 1 in that commit's
// file. A line the diff edits is added whole.
type AddedLine struct {
	Path   string
	Number int
	Text   string
}

// AddedLines hands visit each line a collected branch adds against its base,
// read in the daemon checkout as Changes reads the branch: a binary file adds
// none, and which file is binary is said by the base commit's attributes.
func (r BuilderRepo) AddedLines(ctx context.Context, c Collected, visit func(AddedLine) error) error {
	if err := r.validate(); err != nil {
		return err
	}
	if err := r.verified(ctx, c); err != nil {
		return fmt.Errorf("reading the lines of a branch: %w", err)
	}
	git := call{profile: local, dir: r.Checkout, env: []string{"GIT_ATTR_SOURCE=" + c.Branch.Base}, group: r.OwnGroup}
	return addedLines(ctx, git, c.Branch.Base, c.Tip, visit)
}

// AddedLines hands visit each line the diff from one commit of the repository
// to another adds, a binary file none, by the attributes of the commit attr.
// from "" is the tree with nothing in it, so every line of to is added.
func (r Repo) AddedLines(ctx context.Context, from, to, attr string, visit func(AddedLine) error) error {
	if from == "" {
		var err error
		if from, err = r.emptyTree(ctx); err != nil {
			return err
		}
	}
	for _, id := range []string{from, to, attr} {
		if !commitRe.MatchString(id) {
			return fmt.Errorf("%q is not an object ID", printable(id, 80))
		}
	}
	if err := r.held(ctx); err != nil {
		return err
	}
	return addedLines(ctx, call{profile: local, dir: r.Dir, env: []string{"GIT_ATTR_SOURCE=" + attr}}, from, to, visit)
}

// CommitOf is the commit a name of the repository's (a branch, a tag, an
// ID) is at.
func (r Repo) CommitOf(ctx context.Context, name string) (string, error) {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "\x00\n") {
		return "", fmt.Errorf("%q is not the name of a commit", printable(name, 80))
	}
	out, err := r.git(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", name+"^{commit}")
	if err != nil {
		if exitCode(err) == 1 {
			return "", fmt.Errorf("%s names no commit in %s", printable(name, 80), r.Dir)
		}
		return "", err
	}
	id := strings.TrimSpace(out)
	if !commitRe.MatchString(id) {
		return "", fmt.Errorf("git answered %q for the commit %s", printable(id, 80), printable(name, 80))
	}
	return id, nil
}

// ForkPoint is where the histories of two commits meet, a commit both reach;
// "" where they share none.
func (r Repo) ForkPoint(ctx context.Context, a, b string) (string, error) {
	bases, err := r.mergeBasesOf(ctx, a, b)
	if err != nil || len(bases) == 0 {
		return "", err
	}
	return bases[0], nil
}

// addedLines runs the diff of two trees as a patch with no context and reads
// its added lines. The patch is git's plumbing, with no rename detection, no
// external diff program, no text conversion, and the prefixes and the quoting
// of a path pinned, whatever a config says.
func addedLines(ctx context.Context, git call, from, to string, visit func(AddedLine) error) error {
	git.config = append(git.config, "core.quotePath=true")
	err := git.pipe(ctx, func(out io.Reader) error { return readPatch(bufio.NewReader(out), visit) },
		"diff-tree", "-r", "-p", "-U0", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", from, to)
	if err != nil {
		return fmt.Errorf("reading the lines %s adds against %s: %w", short(to), short(from), err)
	}
	return nil
}

// readPatch reads a patch with no context lines: each file's header, which
// names the file the lines go to in its `+++ b/<path>` line, then hunks,
// each opened by `@@ -a,b +c,d @@` and holding b deleted lines and d added
// ones. A line is read by the counts its hunk gave, never by its first
// character alone, so an added line that looks like a header is a line.
func readPatch(in *bufio.Reader, visit func(AddedLine) error) error {
	file, deleted, added, number := "", 0, 0, 0
	for {
		line, err := in.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if line == "" && err != nil {
			break
		}
		body := strings.TrimSuffix(line, "\n")
		switch {
		case deleted > 0 || added > 0:
			switch {
			case strings.HasPrefix(body, "-") && deleted > 0:
				deleted--
			case strings.HasPrefix(body, "+") && deleted == 0:
				if file == "" {
					return fmt.Errorf("git's patch adds lines to no file it named")
				}
				if verr := visit(AddedLine{Path: file, Number: number, Text: body[1:]}); verr != nil {
					return verr
				}
				number++
				added--
			case strings.HasPrefix(body, `\`):
				// "\ No newline at end of file", after the line it is about.
			default:
				return fmt.Errorf("git's patch holds a line its hunk does not count: %q", printable(body, 120))
			}
		case strings.HasPrefix(body, "@@ "):
			var ok bool
			if deleted, added, number, ok = hunk(body); !ok {
				return fmt.Errorf("git's patch holds a hunk header that cannot be read: %q", printable(body, 120))
			}
		case strings.HasPrefix(body, "diff --git "):
			file = ""
		case strings.HasPrefix(body, "+++ "):
			name := strings.TrimSuffix(body[4:], "\t")
			if strings.HasPrefix(name, `"`) {
				unquoted, qerr := strconv.Unquote(name)
				if qerr != nil {
					return fmt.Errorf("git's patch names a file that cannot be read: %q", printable(body, 120))
				}
				name = unquoted
			}
			if name == "/dev/null" {
				file = ""
				break
			}
			if file = strings.TrimPrefix(name, "b/"); file == name || file == "" {
				return fmt.Errorf("git's patch names a file that cannot be read: %q", printable(body, 120))
			}
		}
		if err != nil {
			break
		}
	}
	if deleted > 0 || added > 0 {
		return fmt.Errorf("git's patch ends inside a hunk")
	}
	return nil
}

// hunk reads `@@ -a,b +c,d @@`, a count left out being one, into the lines
// the hunk deletes and adds and the number its first added line has.
func hunk(header string) (deleted, added, first int, ok bool) {
	fields := strings.Fields(header)
	if len(fields) < 4 || fields[3] != "@@" || !strings.HasPrefix(fields[1], "-") || !strings.HasPrefix(fields[2], "+") {
		return 0, 0, 0, false
	}
	span := func(s string) (start, count int, ok bool) {
		at, n, cut := strings.Cut(s, ",")
		start, err := strconv.Atoi(at)
		count, cerr := 1, error(nil)
		if cut {
			count, cerr = strconv.Atoi(n)
		}
		return start, count, err == nil && cerr == nil && start >= 0 && count >= 0
	}
	_, deleted, okOld := span(fields[1][1:])
	first, added, okNew := span(fields[2][1:])
	return deleted, added, first, okOld && okNew
}

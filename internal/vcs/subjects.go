package vcs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SubjectsMax bounds how many commits Subjects lists, and SubjectMax the runes
// of a subject it gives.
const (
	SubjectsMax = 100
	SubjectMax  = 200
)

// subjectRead bounds the bytes of one commit's line Subjects holds: its ID, a
// space, and a subject of SubjectMax runes of four bytes each fit with room
// to spare. A longer line is read through and not held.
const subjectRead = 4 << 10

// Subject is one commit's subject as Subjects reads it.
type Subject struct {
	Commit string
	// Text is the subject through the one-line filter, whole. It is "" and
	// Long true for a subject of more than SubjectMax runes, which is not given
	// at all: the caller takes its secrets out of what it shows before it cuts
	// anything, and a cut here, before that, could leave a secret's prefix.
	Text string
	Long bool
}

// Subjects are a branch's commits since its base, by subject.
type Subjects struct {
	// Listed are the newest SubjectsMax commits of base..tip, oldest first.
	Listed []Subject
	// Earlier is how many commits of base..tip come before Listed and are not
	// listed.
	Earlier int
}

// Subjects lists the subjects of the commits in base..tip, read in the daemon
// checkout, which holds both: for a round's input, the branch's commits since
// its base. At most SubjectsMax are listed, the newest, oldest first, and the
// rest counted; each subject is through the one-line filter and never cut
// (Subject). Both ends are commits' IDs, held to that form before any git
// runs. The Builder's clone is not read.
func (r BuilderRepo) Subjects(ctx context.Context, base, tip string) (Subjects, error) {
	return r.subjects(ctx, base, tip, SubjectsMax)
}

// subjects is Subjects listing at most most commits.
func (r BuilderRepo) subjects(ctx context.Context, base, tip string, most int) (Subjects, error) {
	if err := r.validate(); err != nil {
		return Subjects{}, err
	}
	if !commitRe.MatchString(base) || !commitRe.MatchString(tip) {
		return Subjects{}, fmt.Errorf("refusing to list the commits of %q..%q: each end must be a commit's ID", printable(base, 80), printable(tip, 80))
	}
	span := base + ".." + tip
	git := r.checkout(local)
	out, err := git.run(ctx, "rev-list", "--count", span)
	if err != nil {
		return Subjects{}, fmt.Errorf("counting the commits %s..%s: %w", short(base), short(tip), err)
	}
	count, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return Subjects{}, fmt.Errorf("counting the commits %s..%s: git answered %q", short(base), short(tip), printable(out, 40))
	}
	var s Subjects
	// --reverse orders what --max-count chose, the newest.
	err = git.pipe(ctx, func(out io.Reader) error {
		var err error
		s.Listed, err = readSubjects(out)
		return err
	}, "log", "-z", "--reverse", "--max-count="+strconv.Itoa(most), "--format=%H %s", span)
	if err != nil {
		return Subjects{}, fmt.Errorf("listing the commits %s..%s: %w", short(base), short(tip), err)
	}
	s.Earlier = max(count-len(s.Listed), 0)
	return s, nil
}

// readSubjects reads `log -z --format=%H %s`: one record a commit, its ID, a
// space, and its subject, the records apart by NUL, which no commit message
// holds. A record longer than subjectRead is read through and not held: its
// subject is Long.
func readSubjects(out io.Reader) ([]Subject, error) {
	var listed []Subject
	in := bufio.NewReaderSize(out, subjectRead)
	for {
		rec, err := in.ReadSlice(0)
		long := errors.Is(err, bufio.ErrBufferFull)
		if long {
			// The ID is at the start of what was read; the rest is skipped.
			rec = []byte(string(rec[:min(len(rec), 80)]))
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = in.ReadSlice(0)
			}
		}
		if err != nil && err != io.EOF {
			return nil, err
		}
		line := strings.TrimLeft(strings.TrimSuffix(string(rec), "\x00"), "\n")
		if line != "" {
			id, subject, _ := strings.Cut(line, " ")
			if !commitRe.MatchString(id) {
				return nil, fmt.Errorf("the log holds a line that does not start with a commit's ID: %q", printable(line, 80))
			}
			text := whole(subject)
			if long || utf8.RuneCountInString(text) > SubjectMax {
				listed = append(listed, Subject{Commit: id, Long: true})
			} else {
				listed = append(listed, Subject{Commit: id, Text: text})
			}
		}
		if err == io.EOF {
			return listed, nil
		}
	}
}

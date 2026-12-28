package run

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// failToPassVersion is the version of each file the check keeps, a ticket's
// verdict and the nights; failToPassMax bounds one.
const (
	failToPassVersion = 1
	failToPassMax     = 4 << 20
)

// FailToPassVerdict holds what the fail-to-pass check found for a merged
// ticket. Its file (config.Paths.FailToPassVerdict) holds one JSON object
// that saasy writes and decides by.
type FailToPassVerdict struct {
	Version int    `json:"version"`
	Ticket  string `json:"ticket"`
	// Run is the run that made the merged commit, by Builder, and Base and
	// Verified its two commits. All are empty where no run is known to have
	// made it (CannotMergedUnknown, CannotNoRunMade).
	Run      string `json:"run,omitempty"`
	Builder  string `json:"builder,omitempty"`
	Base     string `json:"base_commit,omitempty"`
	Verified string `json:"verified_commit,omitempty"`
	// Pull is the pull request's address, as the records' run that names the
	// merge has it, made one line that prints; empty where it has none.
	Pull string `json:"pull_request,omitempty"`
	// Verdict is FailToPassMet, FailToPassFinding, FailToPassSkipped, or
	// FailToPassNotJudged.
	Verdict FailToPassEnd `json:"verdict"`
	// Skip explains a skipped check. Cannot gives the cause where no
	// command ran, or CannotMachine when the last allowed night left
	// no answer that fits in a valid verdict with its marks.
	Skip   gate.BaseSkip    `json:"skipped_for,omitempty"`
	Cannot FailToPassCannot `json:"cannot_judge,omitempty"`
	// Reason is the last night's explanation for CannotMachine, whole
	// (FailToPassRedact.kept), or ReasonTooLong.
	Reason        string `json:"reason,omitempty"`
	ReasonTooLong bool   `json:"reason_too_long,omitempty"`
	// LaidOver are the test files laid over the base, and Commands each test
	// command with how it ended there.
	LaidOver []string            `json:"laid_over,omitempty"`
	Commands []FailToPassCommand `json:"commands,omitempty"`
	BeganAt  time.Time           `json:"began_at"`
	EndedAt  time.Time           `json:"ended_at"`
	// AppleBuildTools are the paths opened for Apple's build tools, and Folder
	// the try's folder or, after an interruption, the ticket's folder of tries.
	// A verdict of met names no folder. Its folder is removed once the file
	// is written, and a failed removal is reported separately.
	AppleBuildTools []string `json:"apple_build_tools,omitempty"`
	Folder          string   `json:"folder,omitempty"`
	// CommentedAt is when the comment the verdict brings was written on the
	// ticket, NotedAt when its note to the Architect was, and Note that note's
	// ID. Each is absent until then (Untold), and for good where the verdict
	// brings none.
	CommentedAt time.Time `json:"commented_at,omitzero"`
	NotedAt     time.Time `json:"noted_at,omitzero"`
	Note        string    `json:"note,omitempty"`
}

// FailToPassCommand is one test command, how it ended on the base, and who can
// mend that end (gate.BaseCommand).
type FailToPassCommand struct {
	Line string `json:"line"`
	// LineTooLong is set, and Line is none, for a failed machine test's line
	// that was too long to keep (FailToPassRedact.kept).
	LineTooLong bool         `json:"line_too_long,omitempty"`
	End         gate.BaseEnd `json:"end"`
	Mend        gate.Mender  `json:"mend,omitempty"`
}

// isOf names in the verdict the run a look found, its two commits, and the
// pull request.
func (v *FailToPassVerdict) isOf(look FailToPassLook) {
	v.Pull = oneLine(look.pull)
	if rec := look.run; rec != nil {
		v.Run, v.Builder = rec.RunID, rec.Builder
		if ticket.IsCommit(rec.BaseCommit) && ticket.IsCommit(rec.VerifiedCommit) {
			v.Base, v.Verified = rec.BaseCommit, rec.VerifiedCommit
		}
	}
}

// found names in the verdict what a check's run on the base laid over it, ran,
// and opened.
func (v *FailToPassVerdict) found(c FailToPassChecked) {
	v.AppleBuildTools = c.Opened
	for _, name := range c.Report.LaidOver {
		// A path in git is any bytes, and JSON's text is not: what it cannot
		// hold is written as the mark for it, as a reader gets it back.
		v.LaidOver = append(v.LaidOver, strings.ToValidUTF8(name, string(utf8.RuneError)))
	}
	v.Commands = commandsOf(c.Report.Commands)
}

// ReadFailToPassVerdict reads a ticket's verdict, nil where no file stands for
// it. A file that cannot be read, or that does not hold what a verdict must, is
// an error that names the file: never no verdict, which would have the ticket
// checked again, and never a verdict.
func ReadFailToPassVerdict(p config.Paths, project, id string) (*FailToPassVerdict, error) {
	path := p.FailToPassVerdict(project, id)
	raw, err := safefs.Read(path, failToPassMax)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the verdict's file %s: %w", path, err)
	}
	v, err := decodeFailToPassVerdict(raw, id)
	if err != nil {
		return nil, fmt.Errorf("the verdict's file %s: %w", path, err)
	}
	return v, nil
}

// encode is the verdict as its file holds it.
func (v *FailToPassVerdict) encode() ([]byte, error) { return encodeKept(v) }

// encodeKept is what the check keeps in a file, v, as the file holds it.
func encodeKept(v any) ([]byte, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	return append(raw, '\n'), err
}

// decodeKept reads what the check keeps in a file into v from the file's
// bytes, which must be those the writer gives for it, and holds it to check.
// Go's reader of JSON takes a key it does not know, a key in other letters,
// and a key written twice, the last one's value winning, and writing v again
// shows each of them.
func decodeKept(raw []byte, v any, check func() error) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("it does not hold what saasy keeps there: %w", err)
	}
	if err := check(); err != nil {
		return err
	}
	switch again, err := encodeKept(v); {
	case err != nil:
		return err
	case !bytes.Equal(again, raw):
		return errors.New("it is not as saasy writes it: a key is unknown, in other letters, or written twice, or its text was changed")
	}
	return nil
}

// decodeFailToPassVerdict reads ticket id's verdict from its file's bytes.
func decodeFailToPassVerdict(raw []byte, id string) (*FailToPassVerdict, error) {
	var v FailToPassVerdict
	if err := decodeKept(raw, &v, func() error { return v.check(id) }); err != nil {
		return nil, err
	}
	return &v, nil
}

// write writes the verdict to its file whole, or leaves none: one the reader
// would refuse is not written.
func (v *FailToPassVerdict) write(p config.Paths, project string) error {
	return v.writeWithin(p, project, failToPassMax)
}

func (f *FailToPass) maxVerdict() int {
	if f.verdictLimit > 0 {
		return f.verdictLimit
	}
	return failToPassMax
}

func (f *FailToPass) writeVerdict(v *FailToPassVerdict) error {
	return v.writeWithin(f.Paths, f.Charter.Project, f.maxVerdict())
}

// fits reserves the longest JSON timestamps and ticket ID for every mark
// still to come. Re-encoding includes the exact punctuation and indentation.
func (v FailToPassVerdict) fits(limit int) error {
	at := time.Date(2000, 1, 1, 1, 1, 1, 999999999, time.FixedZone("", 3600))
	comment, note := v.tells()
	if comment && v.CommentedAt.IsZero() {
		v.CommentedAt = at
	}
	if note && v.NotedAt.IsZero() {
		v.NotedAt, v.Note = at, "abcdefgh-0000000"
	}
	raw, err := v.encode()
	if err == nil && len(raw) > limit {
		return fmt.Errorf("with its marks it needs %d bytes, over the limit of %d", len(raw), limit)
	}
	return err
}

func (v *FailToPassVerdict) writeWithin(p config.Paths, project string, limit int) error {
	path := p.FailToPassVerdict(project, v.Ticket)
	if err := v.fits(limit); err != nil {
		return fmt.Errorf("the verdict for %s is not written: %w", path, err)
	}
	raw, err := v.encode()
	if err == nil {
		_, err = decodeFailToPassVerdict(raw, v.Ticket)
	}
	if err != nil {
		return fmt.Errorf("the verdict for %s is not written: %w", path, err)
	}
	return writeKept(path, raw)
}

// writeKept writes raw to the file at path whole, under a name of its own
// first.
func writeKept(path string, raw []byte) error {
	if len(raw) > failToPassMax {
		return fmt.Errorf("%s is not written: it is %d bytes, over the %d a reader takes", path, len(raw), failToPassMax)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".kept-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// check holds a verdict of ticket id to what one holds.
func (v *FailToPassVerdict) check(id string) error {
	ends, machines := map[gate.BaseEnd]int{}, 0
	for i, c := range v.Commands {
		if c.Line == "" || c.LineTooLong || !c.End.MendedBy(c.Mend) {
			return fmt.Errorf("its command %d is not one with an end and who can mend it", i+1)
		}
		ends[c.End]++
		if c.Mend == gate.MenderMachine {
			machines++
		}
	}
	for i, name := range v.LaidOver {
		// A path as git holds one: inside the repository, with no step that
		// leads nowhere or up.
		if !filepath.IsLocal(name) || filepath.Clean(name) != name || name == "." {
			return fmt.Errorf("its test file %d, %q, is no file's path in the repository", i+1, printable(name))
		}
	}
	run := runIDRe.MatchString(v.Run) && v.Builder != ""
	commits := ticket.IsCommit(v.Base) && ticket.IsCommit(v.Verified)
	ran := run && commits && len(v.Commands) > 0 && len(v.LaidOver) > 0 && v.Skip == "" && v.Cannot == ""
	none := len(v.Commands) == 0 && len(v.LaidOver) == 0 && v.Folder == "" && len(v.AppleBuildTools) == 0
	whole := false
	switch v.Verdict {
	case FailToPassMet:
		whole = ran && ends[gate.BaseFailed] > 0 && v.Folder == ""
	case FailToPassFinding:
		whole = ran && ends[gate.BasePassed] == len(v.Commands) && v.Folder != ""
	case FailToPassSkipped:
		whole = run && commits && none && v.Cannot == "" && slices.Contains([]gate.BaseSkip{gate.SkipNoTestCommand, gate.SkipNoTestFile, gate.SkipOnlyTests}, v.Skip)
	case FailToPassNotJudged:
		switch v.Cannot {
		case "":
			whole = ran && machines == 0 && ends[gate.BaseFailed] == 0 && ends[gate.BasePassed] < len(v.Commands) && v.Folder != ""
		case CannotMergedUnknown, CannotNoRunMade:
			whole = none && v.Skip == "" && v.Run+v.Builder+v.Base+v.Verified == ""
		case CannotEarlierMerged, CannotUngatedMerged, CannotCopyGone, CannotNotHeld, CannotNoBuilder:
			// The run's record may name no commit.
			whole = run && none && v.Skip == "" && (commits || v.Base+v.Verified == "")
		case CannotSettings:
			// Read at the base, for a run whose record names both commits.
			whole = run && commits && none && v.Skip == ""
		case CannotMachine:
			// The last night's check may have run nothing, or any part of it.
			whole = run && commits && v.Skip == ""
		}
	case FailToPassMachine, FailToPassBound, FailToPassCaller, FailToPassNone:
	}
	comment, note := v.tells()
	switch {
	case v.Version != failToPassVersion:
		return fmt.Errorf("its version is %d, and this saasy reads %d", v.Version, failToPassVersion)
	case !comment && !v.CommentedAt.IsZero() || !note && !v.NotedAt.IsZero():
		return fmt.Errorf("it says that the verdict %q was told where such a one is not", printable(string(v.Verdict)))
	case v.NotedAt.IsZero() != (v.Note == "") || v.Note != "" && !ticket.ValidID(v.Note):
		return errors.New("it does not say both when its note was written and which it is")
	case !ticket.ValidID(v.Ticket) || v.Ticket != id:
		return fmt.Errorf("it is of ticket %q, not of %q", printable(v.Ticket), id)
	case (v.Cannot == CannotMachine) != (v.Reason != "" || v.ReasonTooLong) || !isKept(v.Reason, v.ReasonTooLong):
		return fmt.Errorf("only a verdict due to the machine has a reason, which prints and is %d characters at most", keptRunes)
	case !whole:
		return fmt.Errorf("it does not hold what the verdict %q must, or holds more", printable(string(v.Verdict)))
	case v.Pull != oneLine(v.Pull):
		return fmt.Errorf("its pull request %q is not one line that prints", printable(v.Pull))
	case v.BeganAt.IsZero() || v.EndedAt.IsZero():
		return errors.New("it does not say when the check began and ended")
	case v.EndedAt.Before(v.BeganAt):
		return errors.New("it says that the check ended before it began")
	case v.Folder != "" && !filepath.IsAbs(v.Folder):
		return fmt.Errorf("its folder %q is no absolute path", printable(v.Folder))
	}
	return nil
}

package run

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// failToPassVersion is the version of a verdict's file; failToPassMax bounds it.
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
	// Run is the run whose commit was judged, by Builder, and Base and Verified
	// its two commits. All are empty where no run here could be judged
	// (CannotNoRun).
	Run      string `json:"run,omitempty"`
	Builder  string `json:"builder,omitempty"`
	Base     string `json:"base_commit,omitempty"`
	Verified string `json:"verified_commit,omitempty"`
	// Verdict is FailToPassMet, FailToPassFinding, FailToPassSkipped, or
	// FailToPassNotJudged.
	Verdict FailToPassEnd `json:"verdict"`
	// Skip is why the check was skipped, and Cannot why nothing could be judged
	// with no command run.
	Skip   gate.BaseSkip    `json:"skipped_for,omitempty"`
	Cannot FailToPassCannot `json:"cannot_judge,omitempty"`
	// LaidOver are the test files laid over the base, and Commands each test
	// command with how it ended there.
	LaidOver []string            `json:"laid_over,omitempty"`
	Commands []FailToPassCommand `json:"commands,omitempty"`
	BeganAt  time.Time           `json:"began_at"`
	EndedAt  time.Time           `json:"ended_at"`
	// AppleBuildTools are the paths opened for Apple's build tools, and Folder
	// the try's folder, kept for a person to read. A verdict of met keeps none
	// and names none: its folder is removed once the file is written, and one
	// that could not be removed then is not named here.
	AppleBuildTools []string `json:"apple_build_tools,omitempty"`
	Folder          string   `json:"folder,omitempty"`
}

// FailToPassCommand is one test command, how it ended on the base, and who can
// mend that end (gate.BaseCommand).
type FailToPassCommand struct {
	Line string       `json:"line"`
	End  gate.BaseEnd `json:"end"`
	Mend gate.Mender  `json:"mend,omitempty"`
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
func (v *FailToPassVerdict) encode() ([]byte, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	return append(raw, '\n'), err
}

// decodeFailToPassVerdict reads ticket id's verdict from its file's bytes, which
// must be those the writer gives for it. Go's reader of JSON takes a key it
// does not know, a key in other letters, and a key written twice, the last
// one's value winning, and writing the verdict again shows each of them.
func decodeFailToPassVerdict(raw []byte, id string) (*FailToPassVerdict, error) {
	var v FailToPassVerdict
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("it is not a verdict: %w", err)
	}
	if err := v.check(id); err != nil {
		return nil, err
	}
	switch again, err := v.encode(); {
	case err != nil:
		return nil, err
	case !bytes.Equal(again, raw):
		return nil, errors.New("it is not as saasy writes a verdict: a key is unknown, in other letters, or written twice, or its text was changed")
	}
	return &v, nil
}

// write writes the verdict to its file whole, under a name of its own first,
// or leaves none: one the reader would refuse is not written.
func (v *FailToPassVerdict) write(p config.Paths, project string) error {
	path := p.FailToPassVerdict(project, v.Ticket)
	raw, err := v.encode()
	if err == nil {
		_, err = decodeFailToPassVerdict(raw, v.Ticket)
	}
	if err == nil && len(raw) > failToPassMax {
		err = fmt.Errorf("it is %d bytes, over the %d a reader takes", len(raw), failToPassMax)
	}
	if err != nil {
		return fmt.Errorf("the verdict for %s is not written: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".verdict-*")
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
		if c.Line == "" || !c.End.MendedBy(c.Mend) {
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
		case CannotNoRun:
			whole = none && v.Skip == "" && v.Run+v.Builder+v.Base+v.Verified == ""
		case CannotCopyGone, CannotNotHeld, CannotNoBuilder:
			// The run's record may name no commit.
			whole = run && none && v.Skip == "" && (commits || v.Base+v.Verified == "")
		case CannotSettings:
			// Read at the base, for a run whose record names both commits.
			whole = run && commits && none && v.Skip == ""
		}
	}
	switch {
	case v.Version != failToPassVersion:
		return fmt.Errorf("its version is %d, and this saasy reads %d", v.Version, failToPassVersion)
	case !ticket.ValidID(v.Ticket) || v.Ticket != id:
		return fmt.Errorf("it is of ticket %q, not of %q", printable(v.Ticket), id)
	case !whole:
		return fmt.Errorf("it does not hold what the verdict %q must, or holds more", printable(string(v.Verdict)))
	case v.BeganAt.IsZero() || v.EndedAt.IsZero():
		return errors.New("it does not say when the check began and ended")
	case v.EndedAt.Before(v.BeganAt):
		return errors.New("it says that the check ended before it began")
	case v.Folder != "" && !filepath.IsAbs(v.Folder):
		return fmt.Errorf("its folder %q is no absolute path", printable(v.Folder))
	}
	return nil
}

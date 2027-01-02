package ticket

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// The project's pause: pause.json at the root of the records repo, beside
// tickets/ and runs/. While the file is there no daemon of the project picks
// a ticket, on any machine; what it holds only says who paused it, where,
// when, and why. It is written from a terminal, or by the daemon after a merge
// of its own that is not what it asked for, and lifted from a terminal alone,
// through the one write path the records have (lock, file, commit, push),
// never from a session: the daemon's take from the Architect's clone refuses any path
// outside the three folders, this one with them (take.go). The store's scan
// reads tickets/ and runs/ only, so the index never sees it.

// PauseFile is the project's pause, relative to the records folder.
const PauseFile = "pause.json"

// maxPauseReason bounds the reason, in characters, as a Builder's flag's is.
const maxPauseReason = 500

// maxPauseFile bounds the file as it is read back.
const maxPauseFile = 16 << 10

// ProjectPause is the project's pause record.
type ProjectPause struct {
	SchemaVersion int       `json:"schema_version"`
	By            string    `json:"by"`
	Machine       string    `json:"machine"`
	At            time.Time `json:"at"`
	Reason        string    `json:"reason"`
}

// String is the pause as a refusal and a listing name it, by this shell's
// clock.
func (p ProjectPause) String() string { return p.Said(p.At.Local().Format("2006-01-02 15:04")) }

// Said is String with the pause's time as the caller writes it, for a command
// that goes by another clock than the shell's.
func (p ProjectPause) Said(at string) string {
	return fmt.Sprintf("paused by %s@%s on %s: %s", p.By, p.Machine, at, p.Reason)
}

// PausePath is the project's pause record.
func (s Store) PausePath() string { return filepath.Join(s.Dir, PauseFile) }

// ReadPause returns the project's pause, or nil when the project is not
// paused. A pause.json that is there and cannot be read, or is not a pause by
// the schema, is still a pause: the file being there is the pause, and what
// it holds only explains it, as with a Builder's flag. It is read as a plain
// file of bounded size, never through a link.
func (s Store) ReadPause() (*ProjectPause, error) {
	path := s.PausePath()
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the project's pause: %w", err)
	}
	unread := func(why error) *ProjectPause {
		reason := line(fmt.Sprintf("%s is there and could not be read: %v", PauseFile, why))
		if runes := []rune(reason); len(runes) > maxPauseReason {
			reason = string(runes[:maxPauseReason]) + "..."
		}
		return &ProjectPause{SchemaVersion: SchemaVersion, By: "unknown", Machine: "unknown", At: info.ModTime().UTC(), Reason: reason}
	}
	raw, err := safefs.Read(path, maxPauseFile)
	if err != nil {
		return unread(err), nil
	}
	pause, err := ValidatePauseJSON(raw)
	if err != nil {
		return unread(err), nil
	}
	return pause, nil
}

// PausedError is a pause refused because the project is paused already; the
// pause in place stays as it was.
type PausedError struct {
	Project string
	Pause   ProjectPause
}

func (e *PausedError) Error() string {
	return fmt.Sprintf("project %s is already %s. `%s` lifts it", e.Project, e.Pause, UnpauseCommand(e.Project))
}

// UnpauseCommand names the project even on a machine that has only one.
func UnpauseCommand(project string) string {
	return "saasy unpause --project " + charter.ShellWord(project)
}

// Pause pauses the project: pause.json written as the service's actor and
// machine, committed as "pause: <reason>", and pushed, under the records lock
// as every write. A push that fails is a warning, as a ticket write's is. The
// reason is one line of at most 500 characters, and is required: the pause
// holds every machine's daemon, and the Chief reading it on another machine
// is told why. A project already paused is refused with a PausedError naming
// the pause in place, which is left as it was. The caller pulls first
// (Refresh), so a pause another machine pushed is the one named.
func (s *Service) Pause(ctx context.Context, reason string) (*ProjectPause, error) {
	reason = line(reason)
	if reason == "" {
		return nil, errors.New("the project's pause says why: give --reason \"<text>\", in a line")
	}
	if utf8.RuneCountInString(reason) > maxPauseReason {
		return nil, fmt.Errorf("the reason is longer than %d characters; say it in a line", maxPauseReason)
	}
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	was, err := s.Store.ReadPause()
	if err != nil {
		return nil, err
	}
	if was != nil {
		return nil, &PausedError{Project: s.Project, Pause: *was}
	}
	pause := &ProjectPause{SchemaVersion: SchemaVersion, By: s.Actor, Machine: s.Machine, At: s.now(), Reason: reason}
	raw, err := Encode(pause)
	if err != nil {
		return nil, err
	}
	// Round-trip through the schema, as a ticket is, so that what lands is
	// what every machine reads as a pause with its words.
	if _, err := ValidatePauseJSON(raw); err != nil {
		return nil, fmt.Errorf("refusing to write %s: %w", PauseFile, err)
	}
	path := s.Store.PausePath()
	if err := writeAtomic(path, raw); err != nil {
		return nil, err
	}
	undo := func() error {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := s.commitOrUndo(ctx, "pause: "+reason, PauseFile, PauseFile+" is as it was", undo, path); err != nil {
		return nil, err
	}
	return pause, nil
}

// Unpause lifts the project's pause: pause.json removed, the removal
// committed as "unpause", and pushed, under the records lock. It returns the
// pause it lifted, or nil when the project was not paused. A pause.json that
// cannot be read is lifted as one that can.
func (s *Service) Unpause(ctx context.Context) (*ProjectPause, error) {
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	was, err := s.Store.ReadPause()
	if err != nil || was == nil {
		return nil, err
	}
	path := s.Store.PausePath()
	old, readErr := safefs.Read(path, maxPauseFile)
	if err := os.Remove(path); err != nil {
		return nil, err
	}
	undo := func() error {
		if readErr != nil {
			return fmt.Errorf("what it held could not be read before it was removed: %w", readErr)
		}
		return writeAtomic(path, old)
	}
	if err := s.commitOrUndo(ctx, "unpause", PauseFile, PauseFile+" is as it was", undo, path); err != nil {
		return nil, err
	}
	return was, nil
}

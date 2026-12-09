package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// Pause is a Builder's pause flag: who paused it, when, and why.
// While the flag file is there, `saasy run` starts no run of that Builder;
// the Chief pauses a Builder to work in its repo by hand.
type Pause struct {
	Builder string    `json:"builder"`
	Reason  string    `json:"reason,omitempty"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
}

// String is the pause as a refusal names it.
func (p Pause) String() string {
	s := fmt.Sprintf("paused by %s on %s", p.By, p.At.Local().Format("2006-01-02 15:04"))
	if p.Reason != "" {
		s += ": " + p.Reason
	}
	return s
}

// maxPause bounds the flag file as it is read back.
const maxPause = 16 << 10

// SetPause writes the Builder's flag file. A Builder that is already paused
// stays as it was, and the error names the pause in place.
func SetPause(p config.Paths, project string, pause Pause) error {
	pause.Reason = strings.Join(strings.Fields(pause.Reason), " ")
	if len(pause.Reason) > 500 {
		return errors.New("the reason is longer than 500 characters; say it in a line")
	}
	if err := os.MkdirAll(p.Paused(project), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(pause, "", "  ")
	if err != nil {
		return err
	}
	path := p.Pause(project, pause.Builder)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		if was, rerr := ReadPause(p, project, pause.Builder); rerr == nil && was != nil {
			return fmt.Errorf("builder %s is already %s; `saasy unpause %s` lifts it", pause.Builder, was, pause.Builder)
		}
		return fmt.Errorf("builder %s is already paused (%s is there); `saasy unpause %s` lifts it", pause.Builder, path, pause.Builder)
	}
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}

// ReadPause returns the Builder's pause, or nil when it is not paused. A flag
// file that is there and cannot be read is still a pause: the file's presence
// is the flag, and what it holds only explains it.
func ReadPause(p config.Paths, project, builder string) (*Pause, error) {
	path := p.Pause(project, builder)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the pause flag of %s: %w", builder, err)
	}
	unread := &Pause{Builder: builder, By: "unknown", At: info.ModTime(), Reason: "the flag file " + filepath.Base(path) + " could not be read"}
	raw, err := safefs.Read(path, maxPause)
	if err != nil {
		return unread, nil
	}
	var pause Pause
	if err := json.Unmarshal(raw, &pause); err != nil || pause.By == "" {
		return unread, nil
	}
	pause.Builder = builder
	pause.Reason = printable(pause.Reason)
	pause.By = printable(pause.By)
	return &pause, nil
}

// ListPauses returns the pauses of the named Builders, sorted by name, and
// never nil. A flag file in the folder for a Builder that is not named is not
// a pause of the project. It reads each flag through ReadPause and changes
// nothing on disk.
func ListPauses(p config.Paths, project string, builders []string) ([]Pause, error) {
	names := append([]string(nil), builders...)
	sort.Strings(names)
	pauses := []Pause{}
	for _, builder := range names {
		pause, err := ReadPause(p, project, builder)
		if err != nil {
			return nil, err
		}
		if pause != nil {
			pauses = append(pauses, *pause)
		}
	}
	return pauses, nil
}

// ClearPause removes the Builder's flag file and reports whether there was
// one.
func ClearPause(p config.Paths, project, builder string) (bool, error) {
	err := os.Remove(p.Pause(project, builder))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// flagsClosed is err, from a write, a removal, or a read of the pause flags
// in dir, said in saasy's own words where the file system refused it. A
// Builder's pause looks at no SAASY_SESSION, so in the Architect's session,
// whose floor closes the flags, that refusal is the first the command meets;
// at a terminal the same refusal comes of a folder's owner or mode, so the
// words name what mends each. what says what was refused, and command is the
// command to run from a terminal; the file system's error stays after the
// words. Any other error is err as it is.
func flagsClosed(err error, what, command, dir string) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	return fmt.Errorf("%s: the file system refused it. In the Architect's session the floor closes the pause flags, so run `saasy %s` from a terminal; from a terminal, look at the owner and mode of %s and of the folders above it: %w", what, command, dir, err)
}

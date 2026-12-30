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

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

const (
	// CodeBuilderPaused is of a Builder that a person paused on this machine.
	CodeBuilderPaused cli.ErrorCode = "builder-paused"
	// CodeProjectPaused is of a project that a person paused on every machine,
	// which holds the runs a daemon starts and no other.
	CodeProjectPaused cli.ErrorCode = "project-paused"
	// CodePauseUnreadable is of a run refused because nothing tells whether its
	// Builder or its project is paused: the pause cannot be looked for.
	CodePauseUnreadable cli.ErrorCode = "pause-unreadable"
)

// Pause is a pause flag on this machine: who paused, when, and why. While a
// Builder's is there, `saasy run` starts no run of that Builder; the Chief
// pauses a Builder to work in its repo by hand. While the machine's own for
// after hours is there, which names no Builder, no after-hours work starts
// for any project, and every run goes on.
type Pause struct {
	Builder string    `json:"builder,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	// Until is when a pause for after hours ends by itself, zero for one that
	// stands until it is lifted. A Builder's has no end.
	Until time.Time `json:"until,omitzero"`
}

// unpaused refuses a run of builder while its pause flag is on this machine,
// and an unattended one while the project is paused, as the records on this
// machine have it: the project's pause holds the daemons, and a run that a
// person starts goes on under it. A pause that cannot be looked for is taken
// for one, as the daemon takes it, or the ticket would be held for it.
func (d *Driver) unpaused(builder string) error {
	pause, err := ReadPause(d.Paths, d.Project, builder)
	if err != nil {
		return &NotNowError{cli.WithHint(CodePauseUnreadable, fmt.Errorf("builder %s is taken for paused, since its pause could not be looked for: %w", builder, err), "; ", lanes.MendTheRead)}
	}
	if pause != nil {
		return &NotNowError{cli.WithHint(CodeBuilderPaused, fmt.Errorf("builder %s is paused (%s)", builder, pause), "; ", fmt.Sprintf("`saasy unpause %s` lifts it", builder))}
	}
	if !d.Unattended {
		return nil
	}
	project, err := d.Service.Store.ReadPause()
	if err != nil {
		return &NotNowError{cli.WithHint(CodePauseUnreadable, fmt.Errorf("project %s is taken for paused, since its pause could not be looked for: %w", d.Project, err), "; ", lanes.MendTheRead)}
	}
	if project != nil {
		return &NotNowError{cli.WithHint(CodeProjectPaused, fmt.Errorf("project %s is paused (%s), and a run that its daemon started does not go on under the pause", d.Project, project), "; ", "`"+ticket.UnpauseCommand(d.Project)+"` lifts it")}
	}
	return nil
}

// minuteLayout is a moment as a Builder's pause says it, by this shell's clock.
const minuteLayout = "2006-01-02 15:04"

// String is a Builder's pause as a refusal names it.
func (p Pause) String() string { return p.said(p.At.Local().Format(minuteLayout)) }

// byTheMachine is the machine's pause for after hours as a refusal names it,
// its times by the machine's clock, which its end is of.
func (p Pause) byTheMachine() string {
	// Beside an error is the process's own zone, and the command warned of that.
	zone, _ := machineZone()
	at := p.At.In(zone).Format(config.ClockLayout)
	if !p.Until.IsZero() {
		at += " until " + p.Until.In(zone).Format(config.ClockLayout)
	}
	return p.said(at)
}

func (p Pause) said(at string) string {
	s := fmt.Sprintf("paused by %s on %s", p.By, at)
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
	if err := os.MkdirAll(p.Paused(project), 0o755); err != nil {
		return err
	}
	path := p.Pause(project, pause.Builder)
	err := writeFlag(path, pause)
	if errors.Is(err, fs.ErrExist) {
		if was, rerr := ReadPause(p, project, pause.Builder); rerr == nil && was != nil {
			return fmt.Errorf("builder %s is already %s; `saasy unpause %s` lifts it", pause.Builder, was, pause.Builder)
		}
		return fmt.Errorf("builder %s is already paused (%s is there); `saasy unpause %s` lifts it", pause.Builder, path, pause.Builder)
	}
	return err
}

// SetAfterHoursPause writes the machine's flag file for after hours. A pause
// with no end that is there stays as it was, and the error names it. One with
// an end, over or not, gives way to the new one, which takes its place in one
// step: in between, a daemon would find none and start the work.
func SetAfterHoursPause(p config.Paths, pause Pause) error {
	path := p.AfterHoursPause()
	err := writeFlag(path, pause)
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	switch was, rerr := readFlag(path); {
	case rerr != nil || was == nil:
		return fmt.Errorf("after hours is already paused (%s is there); `saasy after-hours unpause` lifts it", path)
	case was.Until.IsZero():
		return fmt.Errorf("after hours is already %s; `saasy after-hours unpause` lifts it", was.byTheMachine())
	}
	return replaceFlag(path, pause)
}

// flagText is what a pause's flag file holds, its reason on one line.
func flagText(pause Pause) ([]byte, error) {
	pause.Reason = strings.Join(strings.Fields(pause.Reason), " ")
	if len(pause.Reason) > 500 {
		return nil, errors.New("the reason is longer than 500 characters; say it in a line")
	}
	raw, err := json.MarshalIndent(pause, "", "  ")
	return append(raw, '\n'), err
}

// writeFlag writes a pause's flag file at path. One that is there is never
// written over: the error is then fs.ErrExist.
func writeFlag(path string, pause Pause) error {
	raw, err := flagText(pause)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}

// replaceFlag puts a pause's flag file in the place of the one at path, which
// is there whole, the old one or the new, at every moment.
func replaceFlag(path string, pause Pause) error {
	raw, err := flagText(pause)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".paused-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Chmod(0o644), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ReadPause returns the Builder's pause, or nil when it is not paused. A flag
// file that is there and cannot be read is still a pause: the file's presence
// is the flag, and what it holds only explains it.
func ReadPause(p config.Paths, project, builder string) (*Pause, error) {
	pause, err := readFlag(p.Pause(project, builder))
	if err != nil {
		return nil, fmt.Errorf("reading the pause flag of %s: %w", builder, err)
	}
	if pause != nil {
		pause.Builder, pause.Until = builder, time.Time{}
	}
	return pause, nil
}

// ReadAfterHoursPause returns the machine's pause for after hours that stands
// at now, or nil when none does. A flag file whose pause has ended by then is
// none, and stays where it is. As with a Builder's, one that is there and
// cannot be read is a pause, with no end; the error is of one that could not be
// looked for at all, which starts no work either.
func ReadAfterHoursPause(p config.Paths, now time.Time) (*Pause, error) {
	pause, err := readFlag(p.AfterHoursPause())
	if err != nil {
		return nil, fmt.Errorf("reading the pause flag for after hours: %w", err)
	}
	if pause != nil && !pause.Until.IsZero() && !now.Before(pause.Until) {
		return nil, nil
	}
	return pause, nil
}

// readFlag is the pause the flag file at path holds, naming no Builder, nil
// with no file there. What a file holds only explains the pause, so one that
// cannot be read gives a pause by nobody known.
func readFlag(path string) (*Pause, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	unread := &Pause{By: "unknown", At: info.ModTime(), Reason: "the flag file " + filepath.Base(path) + " could not be read"}
	raw, err := safefs.Read(path, maxPause)
	if err != nil {
		return unread, nil
	}
	var pause Pause
	if err := json.Unmarshal(raw, &pause); err != nil || pause.By == "" {
		return unread, nil
	}
	return &Pause{Reason: printable(pause.Reason), By: printable(pause.By), At: pause.At, Until: pause.Until}, nil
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
	return clearFlag(p.Pause(project, builder))
}

// ClearAfterHoursPause removes the machine's flag file for after hours and
// reports whether there was one.
func ClearAfterHoursPause(p config.Paths) (bool, error) { return clearFlag(p.AfterHoursPause()) }

func clearFlag(path string) (bool, error) {
	err := os.Remove(path)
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

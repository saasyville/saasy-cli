package run

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// AfterHoursRequest is a person's request that a project's daemon on this
// machine begin a night's after-hours work now. While it stands the daemon
// takes the time as inside that night's hours. `saasy after-hours start` writes
// its file, and only that command and the daemon remove it.
type AfterHoursRequest struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
	// Night is when the hours of the night asked for start, which may be still
	// to come. Its date names the night.
	Night time.Time `json:"night"`
	// Until is when those hours end, and the request with them.
	Until time.Time `json:"until"`
}

// maxRequest bounds the request's file as it is read back.
const maxRequest = 16 << 10

// Is says whether two requests are the same one, so that one asked again is
// told from the one before it.
func (r AfterHoursRequest) Is(other AfterHoursRequest) bool {
	return r.By == other.By && r.At.Equal(other.At) && r.Night.Equal(other.Night) && r.Until.Equal(other.Until)
}

// check holds a request to what its file holds.
func (r *AfterHoursRequest) check() error {
	switch {
	case r.By == "" || r.At.IsZero():
		return errors.New("it does not say who asked, and when")
	case r.Night.IsZero() || !r.Until.After(r.Night):
		return errors.New("it does not say which night's work it asks for, and until when")
	}
	return nil
}

// ReadAfterHoursRequest is the request that a project's file holds, over or
// not, and nil with no file there. A file that does not hold one whole is an
// error.
func ReadAfterHoursRequest(p config.Paths, project string) (*AfterHoursRequest, error) {
	path := p.AfterHoursRequest(project)
	raw, err := safefs.Read(path, maxRequest)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var r AfterHoursRequest
	if err == nil {
		err = decodeKept(raw, &r, r.check)
	}
	if err != nil {
		return nil, fmt.Errorf("the request for after-hours work %s: %w", path, err)
	}
	r.By = printable(r.By)
	return &r, nil
}

// SetAfterHoursRequest writes the request to the project's file whole, in the
// place of one that is there.
func SetAfterHoursRequest(p config.Paths, project string, r AfterHoursRequest) error {
	path := p.AfterHoursRequest(project)
	raw, err := encodeKept(r)
	if err == nil {
		var again AfterHoursRequest
		err = decodeKept(raw, &again, again.check)
	}
	if err != nil {
		return fmt.Errorf("the request for after-hours work %s is not written: %w", path, err)
	}
	return writeKept(path, raw)
}

// ClearAfterHoursRequest removes the project's request, and does nothing where
// there is none.
func ClearAfterHoursRequest(p config.Paths, project string) error {
	if err := os.Remove(p.AfterHoursRequest(project)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the request for after-hours work could not be removed: %w", err)
	}
	return nil
}

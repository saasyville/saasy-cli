package ticket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
)

// Migrated is what `saasy records migrate` rewrote, by kind.
type Migrated struct {
	Tickets int `json:"tickets"`
	Runs    int `json:"runs"`
	Pauses  int `json:"pauses"`
}

// Total is every file rewritten.
func (m Migrated) Total() int { return m.Tickets + m.Runs + m.Pauses }

// Migrate rewrites every version 1 file of the project's records as the
// version this binary writes, in one commit, pushed, under the records lock:
// each ticket and run record read as it and written as it is read, and the
// pause. A file of version 2 to the one before SchemaVersion is left as it
// is, read as SchemaVersion's where it is read, with no rewrite pass. It is
// refused while the project is not paused, where going, asked under the
// lock, says a run goes on this machine, and where any file is of a version
// this binary does not know or is not a valid record of its version, naming
// each, before anything is written. Run again, it finds nothing to rewrite
// and writes nothing. A commit that fails puts every file back as it was.
func (s *Service) Migrate(ctx context.Context, going func() error) (Migrated, error) {
	var m Migrated
	release, err := s.lock(ctx)
	if err != nil {
		return m, err
	}
	defer release()
	if err := going(); err != nil {
		return m, err
	}
	pause, err := s.Store.ReadPause()
	if err != nil {
		return m, err
	}
	if pause == nil {
		return m, fmt.Errorf("project %s is not paused. The records' version 1 files are rewritten as version %d under the project's pause, every machine's daemon held and every machine on a saasy that reads version %d, and a file of version 2 to %d is left as it is. `saasy pause --reason \"records migrate\" --project %s` pauses it, and `%s` lifts it after", s.Project, SchemaVersion, SchemaVersion, SchemaVersion-1, charter.ShellWord(s.Project), UnpauseCommand(s.Project))
	}
	type file struct {
		path, kind string
		raw        []byte
	}
	var files []file
	var refused []string
	paths := map[string][]string{kindTicket: listJSON(s.Store.Tickets()), kindRun: listJSON(s.Store.Runs())}
	if _, err := os.Lstat(s.Store.PausePath()); err == nil {
		paths[kindPause] = []string{s.Store.PausePath()}
	}
	for _, kind := range []string{kindTicket, kindRun, kindPause} {
		for _, path := range paths[kind] {
			raw, err := os.ReadFile(path)
			if err == nil {
				var v int
				if v, err = VersionOf(raw); err == nil && v > 1 && v <= SchemaVersion {
					continue
				}
				if err == nil {
					err = s.readable(kind, raw)
				}
			}
			if err != nil {
				refused = append(refused, s.Store.Rel(path)+": "+err.Error())
				continue
			}
			files = append(files, file{path: path, kind: kind, raw: raw})
		}
	}
	if len(refused) > 0 {
		sort.Strings(refused)
		return m, fmt.Errorf("the records are not rewritten, since %d file(s) cannot be read as version %d: %s. Nothing was written; `saasy doctor-state` lists what is wrong", len(refused), SchemaVersion, strings.Join(refused, "; "))
	}
	if len(files) == 0 {
		return m, nil
	}
	undo := func() error {
		var errs []error
		for _, f := range files {
			errs = append(errs, writeAtomic(f.path, f.raw))
		}
		return errors.Join(errs...)
	}
	var written []string
	for _, f := range files {
		if err := s.rewrite(f.kind, f.raw); err != nil {
			return m, s.putBack(fmt.Errorf("%s: %w", s.Store.Rel(f.path), err), "the records' migration", "every file is as it was", undo)
		}
		written = append(written, f.path)
		switch f.kind {
		case kindTicket:
			m.Tickets++
		case kindRun:
			m.Runs++
		default:
			m.Pauses++
		}
	}
	msg := fmt.Sprintf("records migrate: version 1 to %d (%d tickets, %d runs, %d pauses)", SchemaVersion, m.Tickets, m.Runs, m.Pauses)
	return m, s.commitOrUndo(ctx, msg, "the records' migration", "every file is as it was", undo, written...)
}

// readable checks a file's bytes read as the version this binary writes, as
// rewrite reads them.
func (s *Service) readable(kind string, raw []byte) error {
	var err error
	switch kind {
	case kindTicket:
		_, err = ValidateTicketJSON(raw)
	case kindRun:
		_, err = validateRunJSON(raw, s.Store.Kinds)
	default:
		_, err = ValidatePauseJSON(raw)
	}
	return err
}

// rewrite writes a file's bytes read as the version this binary writes in
// its place, by the store's own writes, each checked against that version's
// schema.
func (s *Service) rewrite(kind string, raw []byte) error {
	switch kind {
	case kindTicket:
		t, err := ValidateTicketJSON(raw)
		if err != nil {
			return err
		}
		return s.Store.WriteTicket(t)
	case kindRun:
		r, err := validateRunJSON(raw, s.Store.Kinds)
		if err != nil {
			return err
		}
		return s.Store.WriteRun(r)
	}
	p, err := ValidatePauseJSON(raw)
	if err != nil {
		return err
	}
	p.SchemaVersion = SchemaVersion
	out, err := Encode(p)
	if err == nil {
		_, err = ValidatePauseJSON(out)
	}
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.Store.Dir, PauseFile), out)
}

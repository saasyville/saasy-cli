package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"syscall"
)

// The daemon's log: JSON lines to the daemon log file through slog, the file
// reopened on SIGHUP so newsyslog can rotate it, and the same said in text on
// standard error when that is a terminal. Every line passes through the run's
// scrubber first: the daemon holds the two secrets for its children, and a
// line it logs of a child's output could otherwise carry one.

// logFile is a file that can be closed and opened again under the same path
// while it is written to.
type logFile struct {
	path string
	mu   sync.Mutex
	f    *os.File
}

// openLogFile opens path for appending, made by nobody but this user.
func openLogFile(path string) (*logFile, error) {
	lf := &logFile{path: path}
	if err := lf.Reopen(); err != nil {
		return nil, err
	}
	return lf, nil
}

func (lf *logFile) open() (*os.File, error) {
	// Never through a link: the file is written to.
	f, err := os.OpenFile(lf.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the daemon log %s: %w", lf.path, err)
	}
	return f, nil
}

// Reopen closes the file and opens the path again: after a rotation the
// path is a new file, and the lines go there.
func (lf *logFile) Reopen() error {
	f, err := lf.open()
	if err != nil {
		return err
	}
	lf.mu.Lock()
	defer lf.mu.Unlock()
	if lf.f != nil {
		_ = lf.f.Close()
	}
	lf.f = f
	return nil
}

// Write appends to whichever file is open now.
func (lf *logFile) Write(p []byte) (int, error) {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	if lf.f == nil {
		return 0, errors.New("the daemon log is closed")
	}
	return lf.f.Write(p)
}

// Close closes the file; later writes fail.
func (lf *logFile) Close() error {
	lf.mu.Lock()
	defer lf.mu.Unlock()
	if lf.f == nil {
		return nil
	}
	err := lf.f.Close()
	lf.f = nil
	return err
}

// scrubHandler passes every record through redact before the handlers
// under it see it: the message, and every attribute whose value is text.
type scrubHandler struct {
	redact func(string) string
	next   []slog.Handler
}

// newScrubHandler fans records out to next, each scrubbed with redact. A
// nil redact scrubs nothing.
func newScrubHandler(redact func(string) string, next ...slog.Handler) *scrubHandler {
	if redact == nil {
		redact = func(s string) string { return s }
	}
	return &scrubHandler{redact: redact, next: next}
}

func (h *scrubHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, n := range h.next {
		if n.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (h *scrubHandler) Handle(ctx context.Context, r slog.Record) error {
	clean := slog.NewRecord(r.Time, r.Level, h.redact(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(h.scrub(a))
		return true
	})
	var errs []error
	for _, n := range h.next {
		if n.Enabled(ctx, r.Level) {
			if err := n.Handle(ctx, clean); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// scrub is one attribute with its text scrubbed, groups opened.
func (h *scrubHandler) scrub(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, h.redact(a.Value.String()))
	case slog.KindGroup:
		inner := a.Value.Group()
		out := make([]slog.Attr, 0, len(inner))
		for _, ga := range inner {
			out = append(out, h.scrub(ga))
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	case slog.KindAny:
		// Bytes as the text they are, so a secret in them is found as
		// written; an error, or anything else, as it prints.
		if b, ok := a.Value.Any().([]byte); ok {
			return slog.String(a.Key, h.redact(string(b)))
		}
		return slog.String(a.Key, h.redact(a.Value.String()))
	}
	return a
}

func (h *scrubHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, 0, len(attrs))
	for _, a := range attrs {
		clean = append(clean, h.scrub(a))
	}
	next := make([]slog.Handler, 0, len(h.next))
	for _, n := range h.next {
		next = append(next, n.WithAttrs(clean))
	}
	return &scrubHandler{redact: h.redact, next: next}
}

func (h *scrubHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := make([]slog.Handler, 0, len(h.next))
	for _, n := range h.next {
		next = append(next, n.WithGroup(name))
	}
	return &scrubHandler{redact: h.redact, next: next}
}

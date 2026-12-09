package cli

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
)

// LogHandler renders slog records for a person at a terminal, in the same
// shape and colors as Warnf and Errorf: a level prefix, the message, then
// key=value pairs dimmed. Diagnostics from any package reach the terminal
// through it, so they look like the rest of saasy's output.
type LogHandler struct {
	w     io.Writer
	level slog.Leveler
	color Palette
	// prefix is the open group path, attrs the pairs added by WithAttrs,
	// already rendered.
	prefix string
	attrs  string
	mu     *sync.Mutex
}

// NewLogHandler writes to w at level and above. Color follows DetectColor(w).
func NewLogHandler(w io.Writer, level slog.Leveler) *LogHandler {
	return &LogHandler{w: w, level: level, color: Palette{On: DetectColor(w)}, mu: &sync.Mutex{}}
}

// Enabled reports whether a record at level is printed.
func (h *LogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level.Level()
}

// Handle prints one record as a single line.
func (h *LogHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(h.label(r.Level))
	b.WriteByte(' ')
	b.WriteString(r.Message)
	pairs := h.attrs
	r.Attrs(func(a slog.Attr) bool {
		pairs += h.pair(a)
		return true
	})
	if pairs != "" {
		b.WriteString(h.color.Dim(pairs))
	}
	b.WriteByte('\n')
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.w, b.String())
	return err
}

// WithAttrs returns a handler that adds attrs to every record.
func (h *LogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	for _, a := range attrs {
		next.attrs += h.pair(a)
	}
	return &next
}

// WithGroup returns a handler that prefixes later keys with name.
func (h *LogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := *h
	next.prefix += name + "."
	return &next
}

// label is the level prefix, in the palette's convention: red for errors,
// yellow for warnings, dim for the rest.
func (h *LogHandler) label(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return h.color.Red("error:")
	case level >= slog.LevelWarn:
		return h.color.Yellow("warning:")
	case level >= slog.LevelInfo:
		return h.color.Dim("info:")
	}
	return h.color.Dim("debug:")
}

// pair renders one attribute as " key=value", quoting a value with spaces.
func (h *LogHandler) pair(a slog.Attr) string {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return ""
	}
	if a.Value.Kind() == slog.KindGroup {
		inner := *h
		if a.Key != "" {
			inner.prefix += a.Key + "."
		}
		var s string
		for _, ga := range a.Value.Group() {
			s += inner.pair(ga)
		}
		return s
	}
	v := a.Value.String()
	if v == "" || strings.ContainsAny(v, " \t\n\"=") {
		v = strconv.Quote(v)
	}
	return " " + h.prefix + a.Key + "=" + v
}

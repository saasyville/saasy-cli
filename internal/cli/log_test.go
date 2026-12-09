package cli

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestLogHandlerPrintsLikeWarnf(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewLogHandler(&buf, slog.LevelInfo))

	log.Debug("hidden below the level")
	log.Info("fetched", "commits", 3)
	log.Warn("previous builder clone not fully removed", "path", "/x/builders/api", "error", errors.New("permission denied"))
	log.Error("gate failed", "check", "")
	log.With("run", "r1").WithGroup("git").Warn("slow", "ms", 900, slog.Group("remote", "name", "origin"))

	want := strings.Join([]string{
		`info: fetched commits=3`,
		`warning: previous builder clone not fully removed path=/x/builders/api error="permission denied"`,
		`error: gate failed check=""`,
		`warning: slow run=r1 git.ms=900 git.remote.name=origin`,
		``,
	}, "\n")
	if got := buf.String(); got != want {
		t.Errorf("log output:\n%s\nwant:\n%s", got, want)
	}
}

func TestLogHandlerColorsByLevel(t *testing.T) {
	var buf bytes.Buffer
	h := NewLogHandler(&buf, slog.LevelDebug)
	if h.color.On {
		t.Fatal("a buffer is not a terminal; color must be off")
	}
	h.color = Palette{On: true}
	log := slog.New(h)
	log.Warn("careful", "k", "v")
	log.Error("broken")

	got := buf.String()
	for _, want := range []string{
		"\x1b[33mwarning:\x1b[0m careful\x1b[2m k=v\x1b[0m\n",
		"\x1b[31merror:\x1b[0m broken\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %q", want, got)
		}
	}
}

func TestPaletteIsANoOpWhenOff(t *testing.T) {
	off, on := Palette{}, Palette{On: true}
	for name, style := range map[string]func(Palette, string) string{
		"bold": Palette.Bold, "dim": Palette.Dim, "red": Palette.Red,
		"yellow": Palette.Yellow, "green": Palette.Green, "cyan": Palette.Cyan,
	} {
		if got := style(off, "text"); got != "text" {
			t.Errorf("%s with color off = %q, want the text unchanged", name, got)
		}
		if got := style(on, "text"); !strings.HasPrefix(got, "\x1b[") || !strings.HasSuffix(got, "text\x1b[0m") {
			t.Errorf("%s with color on = %q, want the text wrapped in one escape", name, got)
		}
		if got := style(on, ""); got != "" {
			t.Errorf("%s of nothing = %q, want nothing", name, got)
		}
	}
}

func TestWarnfAndErrorfStayPlainOffATerminal(t *testing.T) {
	var stderr bytes.Buffer
	out := &Output{Stdout: &bytes.Buffer{}, Stderr: &stderr}
	out.Warnf("push failed: %s", "offline")
	out.Errorf("no config at %s", "/x")
	if got, want := stderr.String(), "warning: push failed: offline\nerror: no config at /x\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

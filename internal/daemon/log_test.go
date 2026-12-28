package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// The daemon's log: JSON lines to the daemon log, reopened on demand so a
// rotated file is left behind and the lines go to the new one; and the same
// in text to a second handler.
func TestTheDaemonLogIsJSONLinesReopenedOnDemand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	lf, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	var text bytes.Buffer
	level := slog.LevelInfo
	log := slog.New(newScrubHandler(nil, slog.NewJSONHandler(lf, &slog.HandlerOptions{Level: level}), cli.NewLogHandler(&text, level)))
	log.Info("serving", "project", "p", "pid", 12)
	log.Debug("hidden")

	// Rotated: the file moved away, the path reopened.
	if err := os.Rename(path, path+".0"); err != nil {
		t.Fatal(err)
	}
	log.Warn("still the old file")
	if err := lf.Reopen(); err != nil {
		t.Fatal(err)
	}
	log.Info("the new file", "error", errors.New("plain"))

	old, _ := os.ReadFile(path + ".0")
	lines := strings.Split(strings.TrimSpace(string(old)), "\n")
	if len(lines) != 2 {
		t.Fatalf("the rotated file holds %d lines: %s", len(lines), old)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("not a JSON line: %s", lines[0])
	}
	if rec["msg"] != "serving" || rec["project"] != "p" || rec["pid"] != float64(12) || rec["level"] != "INFO" || rec["time"] == nil {
		t.Errorf("the JSON line: %v", rec)
	}
	if !strings.Contains(lines[1], "still the old file") {
		t.Errorf("the line before the reopen went elsewhere: %s", lines[1])
	}
	fresh, _ := os.ReadFile(path)
	if !strings.Contains(string(fresh), `"msg":"the new file"`) || !strings.Contains(string(fresh), `"error":"plain"`) || strings.Contains(string(fresh), "serving") {
		t.Errorf("the new file holds: %s", fresh)
	}
	if got := text.String(); !strings.Contains(got, "info: serving project=p pid=12\n") || strings.Contains(got, "hidden") {
		t.Errorf("the text handler got: %q", got)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the log file's mode: %v, %v", info.Mode(), err)
	}
}

// The daemon's log, with the run's own scrubber: a token in a child's line as
// written, in base64, and broken over two lines, and as bytes, is taken out
// before the line is written.
func TestTheRunsScrubberCoversTheDaemonsLog(t *testing.T) {
	// Made of two parts, so that this file holds no token as written.
	const login = "sk-ant-" + "oat01-aVeryLongLoginTokenValue0123456789"
	const github = "ghp_aGitHubTokenValue0123456789abcdefghij"
	secrets := run.Secrets{Login: login, GitHub: github}
	var out bytes.Buffer
	log := slog.New(newScrubHandler(secrets.Redact, slog.NewJSONHandler(&out, nil)))
	log.Info("child said "+login, "github", github)
	log.Info("encoded", "line", base64.StdEncoding.EncodeToString([]byte("token="+login+"\n")))
	log.Info("wrapped", "lines", login[:20]+"\n"+login[20:])
	log.Info("bytes", "raw", []byte(github))
	got := out.String()
	for _, secret := range []string{login, github, login[:20] + "\n" + login[20:], base64.StdEncoding.EncodeToString([]byte(login))[4:30]} {
		if strings.Contains(got, secret) {
			t.Errorf("the log holds %q:\n%s", secret, got)
		}
	}
	if strings.Count(got, "removed") < 5 {
		t.Errorf("want each place scrubbed:\n%s", got)
	}
}

// Every line the daemon logs passes through the run's scrubber, message and
// attributes alike, groups and the attributes added up front included.
func TestEveryLoggedLineIsScrubbed(t *testing.T) {
	var out bytes.Buffer
	redact := func(s string) string { return strings.ReplaceAll(s, "hunter2hunter2hunter2", "[removed]") }
	log := slog.New(newScrubHandler(redact, slog.NewJSONHandler(&out, nil)))
	log.With("token", "hunter2hunter2hunter2").Info("child said hunter2hunter2hunter2", "line", "x hunter2hunter2hunter2 y", "err", errors.New("hunter2hunter2hunter2"), slog.Group("g", "k", "hunter2hunter2hunter2"), "n", 3)
	log.WithGroup("child").Warn("hunter2hunter2hunter2", "v", "hunter2hunter2hunter2")
	if got := out.String(); strings.Contains(got, "hunter2") || strings.Count(got, "[removed]") != 7 || !strings.Contains(got, `"n":3`) || !strings.Contains(got, `"child":{"v":"[removed]"}`) {
		t.Errorf("the scrubbed log: %s", got)
	}
}

// A link planted at the daemon log's path is refused, at the open and at a
// reopen after a rotation, and what it points at is left as it was, or not
// made: the lines go on to the file that was open.
func TestALinkAtTheDaemonLogsPathIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	elsewhere := t.TempDir()
	kept, missing := filepath.Join(elsewhere, "kept"), filepath.Join(elsewhere, "missing")
	if err := os.WriteFile(kept, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := func(target string) {
		t.Helper()
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []string{kept, missing} {
		link(target)
		if lf, err := openLogFile(path); err == nil {
			lf.Close()
			t.Errorf("the daemon log was opened through a link to %s", target)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	lf, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := os.Rename(path, path+".0"); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{kept, missing} {
		link(target)
		if err := lf.Reopen(); err == nil || !strings.Contains(err.Error(), "opening the daemon log") {
			t.Errorf("a reopen through a link to %s: %v", target, err)
		}
	}
	if _, err := lf.Write([]byte("after the refused reopen\n")); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(kept); err != nil || string(raw) != "kept\n" {
		t.Errorf("the link's target holds %q, %v", raw, err)
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the link's target was made: %v", err)
	}
	if raw, _ := os.ReadFile(path + ".0"); string(raw) != "after the refused reopen\n" {
		t.Errorf("the file that was open holds %q", raw)
	}
}

// A line a child writes on its standard error is a line of the daemon's log
// saying the run says it, with the ticket and the run as its attributes. An
// error written as JSON is one only as the last line.
func TestAChildsLineOnItsStandardErrorIsALineOfTheLog(t *testing.T) {
	const escaped, broken = `a-key"with\both-0123456789`, "first-half-0123\nsecond-half-4567"
	const said = `{"error":{"code":"a-cause","message":"the gate failed"}}`
	for name, row := range map[string]struct {
		stderr string
		texts  []string
		reason string
		code   cli.ErrorCode
	}{
		"a line":                                 {"error: the gate failed\n", []string{"error: the gate failed"}, "error: the gate failed", ""},
		"an error":                               {said + "\n", []string{"the gate failed"}, "the gate failed", "a-cause"},
		"an error after a line":                  {"it starts\n" + said + "\n", []string{"it starts", "the gate failed"}, "the gate failed", "a-cause"},
		"an error with no code":                  {`{"error":{"message":"the gate failed"}}` + "\n", []string{"the gate failed"}, "the gate failed", ""},
		"an error of several lines":              {`{"error":{"code":"a-cause","message":"the gate failed\n\n  at its tests\n"}}` + "\n", []string{"the gate failed", "at its tests"}, "at its tests", "a-cause"},
		"an error with a hint":                   {`{"error":{"code":"a-cause","message":"the gate\nfailed","hint":"mend the tests"}}` + "\n", []string{"the gate", "failed", "mend the tests"}, "failed", "a-cause"},
		"a panic":                                {"panic: it broke\n\ngoroutine 1 [running]:\n\t/main.go:7\n", []string{"panic: it broke", "goroutine 1 [running]:", "/main.go:7"}, "/main.go:7", ""},
		"an error that a panic follows":          {said + "\npanic: it broke\n", []string{said, "panic: it broke"}, "panic: it broke", ""},
		"JSON that is no error":                  {`{"level":"info"}` + "\n", []string{`{"level":"info"}`}, `{"level":"info"}`, ""},
		"a secret that JSON escapes":             {`{"error":{"message":"it said a-key\"with\\both-0123456789","hint":"take a-key\"with\\both-0123456789 out"}}` + "\n", []string{"it said [removed]", "take [removed] out"}, "it said [removed]", ""},
		"a secret over two lines of the message": {`{"error":{"message":"it said first-half-0123\nsecond-half-4567"}}` + "\n", []string{"it said [removed]"}, "it said [removed]", ""},
		"a secret over the message and the hint": {`{"error":{"message":"it said first-half-0123","hint":"second-half-4567"}}` + "\n", []string{"it said [removed]"}, "it said [removed]", ""},
		"a secret in an error a line follows":    {`{"error":{"message":"it said a-key\"with\\both-0123456789"}}` + "\nmore\n", []string{`{"error":{"message":"it said [removed]"}}`, "more"}, "more", ""},
	} {
		t.Run(name, func(t *testing.T) {
			p, svc := recordsWithoutGit(t)
			s, _, logged := daemonOver(t, p, svc)
			s.children.redact = strings.NewReplacer(escaped, "[removed]", broken, "[removed]").Replace
			record := t.TempDir()
			if err := os.WriteFile(filepath.Join(record, "stderr"), []byte(row.stderr), 0o644); err != nil {
				t.Fatal(err)
			}
			script := `#!/bin/sh
echo "run ` + backstopRun + `"
while [ ! -f '` + record + `/go' ]; do sleep 0.05; done
cat '` + record + `/stderr' >&2
`
			program := filepath.Join(t.TempDir(), "saasy")
			if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			c := &child{Ticket: "ex-0000001", Builder: "b"}
			if err := s.children.launch(program, c, nil, nil, nil, t.TempDir(), s.log, func(*child) {}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-c.PID, syscall.SIGKILL) })
			await(t, logged, "the child's run ID", func() bool { return c.RunID() == backstopRun })
			if err := os.WriteFile(filepath.Join(record, "go"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			select {
			case <-c.ended:
			case <-time.After(20 * time.Second):
				t.Fatalf("the child did not end\n%s", logged.String())
			}
			var want strings.Builder
			for _, text := range row.texts {
				if strings.ContainsAny(text, " \"=") {
					text = strconv.Quote(text)
				}
				want.WriteString(`level=INFO msg="run says" ticket=ex-0000001 run=` + backstopRun + ` text=` + text + "\n")
			}
			var got strings.Builder
			for line := range strings.Lines(logged.String()) {
				if _, says, is := strings.Cut(line, " "); is && strings.Contains(says, `msg="run says"`) {
					got.WriteString(says)
				}
			}
			if got.String() != want.String() {
				t.Errorf("the log says\n%s\nwant\n%s", got.String(), want.String())
			}
			if c.lastErr != row.reason || c.errCode != row.code {
				t.Errorf("the child's end: %q, code %q, want %q, %q", c.lastErr, c.errCode, row.reason, row.code)
			}
		})
	}
}

// An account's secret, held by its name as serve's start read it, is taken
// out of the daemon's log, in a message and in an attribute alike. It has no
// Anthropic token's form, so that its value alone is what finds it.
func TestAnAccountsSecretIsScrubbedFromTheLog(t *testing.T) {
	const key = "a-team-accounts-own-secret-0123456789abcdef"
	secrets := run.Secrets{Accounts: map[string]runner.Secret{"TEAM_CLAUDE_KEY": key}}
	var out bytes.Buffer
	log := slog.New(newScrubHandler(secrets.Redact, slog.NewJSONHandler(&out, nil)))
	log.Info("the run said " + key)
	log.Warn("a line", "text", "the key is "+key, "error", errors.New("refused "+key))
	if got := out.String(); strings.Contains(got, key) || strings.Contains(got, key[10:30]) || strings.Count(got, "removed") < 3 {
		t.Errorf("the account's secret in the log:\n%s", got)
	}
}

package testutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// harnessScript is a stand-in for Claude Code in the calls of the proof that
// a settings file loads. For `--settings <file> --init-only` it does what the
// harness does with a file it accepts: it runs the file's session-start hook,
// here by leaving the marker the hook's command names, and exits. For
// `--settings <file> doctor` it prints the checker's header, and for the copy
// with a rule broken on purpose it names that rule. Files in the record
// folder change it: skip stands for a file the harness skips whole (no
// marker), doctor-says for the checker's findings of the file ({settings} its
// path), blind for a checker that names nothing in the broken copy, and
// init-says for what the --init-only start prints. Every call appends its
// arguments to calls, one per line after a line "call", and leaves the file
// it was started as in started-as, its folder in cwd, and its environment in
// env; the checker leaves a copy of the file it was asked about in
// checked.json.
const harnessScript = `#!/bin/sh
settings=; init=; doctor=; prev=
for a in "$@"; do
  case "$a" in --init-only) init=1;; doctor) doctor=1;; esac
  if [ "$prev" = "--settings" ]; then settings="$a"; fi
  prev="$a"
done
{ echo call; for a in "$@"; do printf '%s\n' "$a"; done; } >> '{record}/calls'
printf '%s\n' "$0" > '{record}/started-as'
pwd > '{record}/cwd'
env > '{record}/env'
marker=
if [ -n "$settings" ]; then marker=$(sed -n "s/.*hook loaded '\([^']*\)'.*/\1/p" "$settings" | head -n 1); fi
if [ -n "$doctor" ] && grep -q 'saasy-control-rule' "$settings"; then
  echo "Claude Code doctor"
  if [ ! -f '{record}/blind' ]; then
    printf '\nInvalid settings\n- %s › permissions.deny: Invalid permission rule "Read(//saasy-control-rule-the-checker-must-name" was skipped: Malformed Tool(content) rule\n' "$settings"
  fi
  exit 0
fi
if [ -n "$doctor" ]; then
  cp "$settings" '{record}/checked.json'
  echo "Claude Code doctor"
  if [ -f '{record}/doctor-says' ]; then sed "s|{settings}|$settings|" '{record}/doctor-says'; fi
  exit 0
fi
if [ -n "$init" ]; then
  if [ -f '{record}/init-says' ]; then cat '{record}/init-says'; fi
  if [ -n "$marker" ] && [ ! -f '{record}/skip' ]; then echo loaded > "$marker"; fi
  exit 0
fi
exit 0
`

// FakeHarness writes harnessScript as a program named name in a folder of
// its own, and returns it and its record folder.
func FakeHarness(t *testing.T, name string) (binary, record string) {
	t.Helper()
	record = t.TempDir()
	binary = filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(binary, []byte(strings.ReplaceAll(harnessScript, "{record}", record)), 0o755); err != nil {
		t.Fatal(err)
	}
	return binary, record
}

// HarnessFlag puts the file of the record folder that changes how the fake
// harness answers (FakeHarness), holding content.
func HarnessFlag(t *testing.T, record, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(record, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// HarnessCalls are the calls the fake harness was started with, each its
// arguments; none when it was never started.
func HarnessCalls(t *testing.T, record string) [][]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(record, "calls"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "call" {
			calls = append(calls, []string{})
			continue
		}
		calls[len(calls)-1] = append(calls[len(calls)-1], line)
	}
	return calls
}

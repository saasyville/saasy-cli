package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// A Codex Builder's session finds `saasy bridge` as the running binary's
// own file, the launcher given none, never as a saasy saasy's own PATH finds:
// with another first on that PATH, the first saasy on the session's commands'
// PATH is a link to the test binary's file, in the run's folder put first;
// and each hook of the run's hooks.json names that file. The other is never
// run.
func TestACodexSessionsSaasyBridgeIsTheRunningBinarysOwnFile(t *testing.T) {
	l, spec, _, _ := fixture(t)
	bin, mark := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(bin, "saasy"), []byte("#!/bin/sh\n: > '"+mark+"'\nexit 64\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		t.Fatal(err)
	}
	isSelf := func(path string) bool {
		real, err := filepath.EvalSymlinks(path)
		return filepath.IsAbs(path) && err == nil && real == self
	}
	l.Saasy = ""
	w, err := l.prepare(t.Context(), &spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.cleanup)

	read := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(w.codexHome, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	var set struct {
		Policy struct{ Set map[string]string } `toml:"shell_environment_policy"`
	}
	if _, err := toml.Decode(read(configFile), &set); err != nil {
		t.Fatal(err)
	}
	found := ""
	for _, dir := range strings.Split(set.Policy.Set["PATH"], string(os.PathListSeparator)) {
		if _, err := os.Stat(filepath.Join(dir, "saasy")); err == nil {
			found = filepath.Join(dir, "saasy")
			break
		}
	}
	if found != filepath.Join(spec.RunDir, binDirName, "saasy") || !isSelf(found) {
		t.Errorf("saasy bridge: the session's commands find saasy at %s", found)
	}
	var hooks struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if err := json.Unmarshal([]byte(read(hooksFile)), &hooks); err != nil {
		t.Fatal(err)
	}
	n := 0
	for event, groups := range hooks.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				n++
				word, _, _ := strings.Cut(strings.TrimPrefix(h.Command, "'"), "'")
				if !strings.HasPrefix(h.Command, "'") || !isSelf(word) {
					t.Errorf("a hook: the %s hook runs %q", event, h.Command)
				}
			}
		}
	}
	if n == 0 {
		t.Errorf("hooks.json holds no hook:\n%s", read(hooksFile))
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the saasy first on the PATH was run")
	}
}

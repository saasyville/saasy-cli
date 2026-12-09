package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The session-start hook leaves the marker that tells the launcher the vendor
// loaded the run's settings file.
func TestMarkLoadedLeavesTheMarker(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "settings-loaded")
	read := func() string {
		t.Helper()
		raw, err := os.ReadFile(marker)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	if err := MarkLoaded(strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"}`), marker); err != nil {
		t.Fatalf("MarkLoaded: %v", err)
	}
	if got := read(); got != "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10\n" {
		t.Errorf("marker = %q, want the session ID the vendor reported", got)
	}
	if info, err := os.Stat(marker); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("marker mode: %v, %v", info, err)
	}

	// The marker matters more than what is on stdin: input that cannot be
	// read still leaves it, and a second start replaces the first one's.
	for name, stdin := range map[string]string{"no input": "", "input that is not JSON": "not json"} {
		if err := MarkLoaded(strings.NewReader(stdin), marker); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := read(); got != "\n" {
			t.Errorf("%s: marker = %q", name, got)
		}
	}

	if err := MarkLoaded(strings.NewReader("{}"), "settings-loaded"); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("a relative marker must be refused, got %v", err)
	}

	// The hook runs outside the sandbox: it never writes through a link.
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(outside, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := MarkLoaded(strings.NewReader("{}"), link); err == nil {
		t.Error("a marker that is a link must be refused")
	}
	if raw, _ := os.ReadFile(outside); string(raw) != "keep\n" {
		t.Errorf("the hook wrote through the link: %q", raw)
	}
}

package studio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAge(t *testing.T) {
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		20 * time.Second:   "under a minute",
		time.Minute:        "1 minute",
		59 * time.Minute:   "59 minutes",
		time.Hour:          "1 hour",
		47 * time.Hour:     "47 hours",
		48 * time.Hour:     "2 days",
		9 * 24 * time.Hour: "9 days",
	} {
		if got := age(now, now.Add(-d)); got != want {
			t.Errorf("age(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestRemoteFilesSkipsGitAndFollowsNoLink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	for _, path := range []string{
		filepath.Join(dir, "blueprints", "a.md.remote"),
		filepath.Join(dir, "b.remote"),
		filepath.Join(dir, "blueprints", "a.md"),
		filepath.Join(dir, ".git", "refs", "x.remote"),
		filepath.Join(outside, "elsewhere.remote"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	got, err := remoteFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "b.remote,blueprints/a.md.remote" {
		t.Errorf("remote files = %q", got)
	}
}

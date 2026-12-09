package safefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// OpenDir is how code with the user's rights opens a folder in a tree a
// session can write: every name on the way is a plain folder.
func TestOpenDirWalksPlainFoldersOnly(t *testing.T) {
	open := func(t *testing.T, base, rel string, create bool) (*os.Root, error) {
		t.Helper()
		root, err := os.OpenRoot(base)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		return OpenDir(root, rel, create)
	}
	sub := filepath.Join(".claude", "skills")

	t.Run("made when asked, missing when not", func(t *testing.T) {
		base := t.TempDir()
		if _, err := open(t, base, sub, false); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("want not-exist, got %v", err)
		}
		dir, err := open(t, base, sub, true)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		if err := Create(dir, "note", []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(base, sub, "note")); err != nil {
			t.Errorf("the opened folder is not the one asked for: %v", err)
		}
	})
	t.Run("a link on the way, inside the tree or out of it", func(t *testing.T) {
		for _, target := range []string{"elsewhere", t.TempDir()} {
			base := t.TempDir()
			if err := os.Mkdir(filepath.Join(base, "elsewhere"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(base, ".claude")); err != nil {
				t.Fatal(err)
			}
			if _, err := open(t, base, sub, true); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
				t.Errorf("link to %s: want it refused, got %v", target, err)
			}
			if entries, _ := os.ReadDir(filepath.Join(base, "elsewhere")); len(entries) != 0 {
				t.Errorf("link to %s: a folder was made through the link: %v", target, entries)
			}
		}
	})
	t.Run("a path that climbs out", func(t *testing.T) {
		if _, err := open(t, t.TempDir(), filepath.Join("..", "x"), true); err == nil {
			t.Error("want a path with .. refused")
		}
	})
}

// Create makes a new file and writes through nothing that is already there.
func TestCreateWritesThroughNoLink(t *testing.T) {
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	victim := filepath.Join(t.TempDir(), "zshenv")
	if err := os.WriteFile(victim, []byte("export PATH\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(base, "kept")
	if err := os.WriteFile(inside, []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(base, "soft")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("kept", filepath.Join(base, "soft-inside")); err != nil {
		t.Fatal(err)
	}
	planted := []string{"soft", "soft-inside", "kept"}
	if err := os.Link(inside, filepath.Join(base, "hard")); err == nil {
		planted = append(planted, "hard")
	}
	for _, name := range planted {
		if err := Create(root, name, []byte("skill text\n"), 0o644); err == nil {
			t.Errorf("%s: something was there and Create wrote anyway", name)
		}
	}
	if got, _ := os.ReadFile(victim); string(got) != "export PATH\n" {
		t.Errorf("the file outside was written: %q", got)
	}
	if got, _ := os.ReadFile(inside); string(got) != "kept\n" {
		t.Errorf("the file inside was written through a link: %q", got)
	}
	if err := Create(root, "new", []byte("skill text\n"), 0o644); err != nil {
		t.Errorf("a name nothing is at: %v", err)
	}
}

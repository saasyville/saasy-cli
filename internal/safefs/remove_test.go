package safefs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A tree the Builder's code wrote is removed without a link in it, or in its
// place, leading a delete or a change of mode outside it.
func TestRemoveTreeNeverLeavesTheTree(t *testing.T) {
	// outside stands for the Chief's own files: a folder nobody else may list,
	// with a file in it.
	newOutside := func(t *testing.T) (dir, file string) {
		t.Helper()
		dir = filepath.Join(t.TempDir(), "mayors")
		file = filepath.Join(dir, "private", "notes.txt")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{filepath.Dir(file), dir} {
			if err := os.Chmod(d, 0o500); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			_ = os.Chmod(dir, 0o700)
			_ = os.Chmod(filepath.Dir(file), 0o700)
		})
		return dir, file
	}
	untouched := func(t *testing.T, dir, file string) {
		t.Helper()
		if raw, err := os.ReadFile(file); err != nil || string(raw) != "keep\n" {
			t.Errorf("the file outside the tree was touched: %q, %v", raw, err)
		}
		for _, d := range []string{dir, filepath.Dir(file)} {
			if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o500 {
				t.Errorf("the mode of %s outside the tree was changed: %v, %v", d, info.Mode().Perm(), err)
			}
		}
	}

	t.Run("read-only folders and links inside", func(t *testing.T) {
		outside, file := newOutside(t)
		tree := filepath.Join(t.TempDir(), "checkout")
		locked := filepath.Join(tree, "cache", "locked")
		if err := os.MkdirAll(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(locked, "entry"), []byte("x"), 0o400); err != nil {
			t.Fatal(err)
		}
		for link, target := range map[string]string{
			filepath.Join(tree, "to-folder"):          outside,
			filepath.Join(tree, "to-file"):            file,
			filepath.Join(tree, "cache", "to-nested"): filepath.Join(outside, "private"),
			filepath.Join(tree, "dangling"):           filepath.Join(tree, "nothing"),
		} {
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
		}
		for _, d := range []string{locked, filepath.Join(tree, "cache")} {
			if err := os.Chmod(d, 0o500); err != nil {
				t.Fatal(err)
			}
		}
		if err := RemoveTree(tree); err != nil {
			t.Fatalf("RemoveTree: %v", err)
		}
		if _, err := os.Lstat(tree); err == nil {
			t.Error("the tree is still there")
		}
		untouched(t, outside, file)
	})
	t.Run("a link in the place of the tree itself", func(t *testing.T) {
		outside, file := newOutside(t)
		link := filepath.Join(t.TempDir(), "checkout")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		if err := RemoveTree(link); err != nil {
			t.Fatalf("RemoveTree: %v", err)
		}
		if _, err := os.Lstat(link); err == nil {
			t.Error("the link is still there")
		}
		untouched(t, outside, file)
	})
	t.Run("a link to a folder beside the tree, or to the folder around it", func(t *testing.T) {
		// A relative link stays inside the parent folder, so the parent's own
		// guard does not refuse it: the link must be removed as a link, and
		// no folder it leads to opened up or emptied.
		for _, target := range []string{"sibling", ".", "sibling/inner"} {
			parent := t.TempDir()
			inner := filepath.Join(parent, "sibling", "inner")
			if err := os.MkdirAll(inner, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(inner, "notes.txt"), []byte("keep\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, d := range []string{inner, filepath.Join(parent, "sibling")} {
				if err := os.Chmod(d, 0o500); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				_ = os.Chmod(filepath.Join(parent, "sibling"), 0o700)
				_ = os.Chmod(inner, 0o700)
			})
			link := filepath.Join(parent, "checkout")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if err := RemoveTree(link); err != nil {
				t.Fatalf("link to %s: RemoveTree: %v", target, err)
			}
			if _, err := os.Lstat(link); err == nil {
				t.Errorf("link to %s: the link is still there", target)
			}
			for _, d := range []string{inner, filepath.Join(parent, "sibling")} {
				if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o500 {
					t.Errorf("link to %s: the mode of %s was changed: %v, %v", target, d, info.Mode().Perm(), err)
				}
			}
			if raw, err := os.ReadFile(filepath.Join(inner, "notes.txt")); err != nil || string(raw) != "keep\n" {
				t.Errorf("link to %s: the file beside the tree was touched: %q, %v", target, raw, err)
			}
		}
	})
	t.Run("a link inside the tree to a folder inside the tree", func(t *testing.T) {
		tree := filepath.Join(t.TempDir(), "checkout")
		if err := os.MkdirAll(filepath.Join(tree, "a", "b"), 0o755); err != nil {
			t.Fatal(err)
		}
		for link, target := range map[string]string{filepath.Join(tree, "up"): "..", filepath.Join(tree, "a", "self"): ".", filepath.Join(tree, "a", "b", "top"): "../.."} {
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
		}
		if err := RemoveTree(tree); err != nil {
			t.Fatalf("RemoveTree: %v", err)
		}
		if _, err := os.Lstat(tree); err == nil {
			t.Error("the tree is still there")
		}
		if _, err := os.Stat(filepath.Dir(tree)); err != nil {
			t.Errorf("the folder around the tree is gone: %v", err)
		}
	})
	t.Run("a chain of folders deeper than a path can be long", func(t *testing.T) {
		// Whoever wrote the tree chose its depth. The removal takes each level
		// through a root opened on that level, so its own work does not grow
		// with the depth, and it holds no more folders open than maxDepth.
		// Kept to a depth this test can also build quickly: under a sandbox
		// that works out a file's whole path for every call, as the one these
		// tests often run in does, each call costs more the deeper it is.
		const depth = 1200
		tree := filepath.Join(t.TempDir(), "checkout")
		if err := os.Mkdir(tree, 0o755); err != nil {
			t.Fatal(err)
		}
		cur, err := os.OpenRoot(tree)
		if err != nil {
			t.Fatal(err)
		}
		var above *os.Root // the folder cur is the "d" of
		for i := 0; i < depth; i++ {
			if err := cur.Mkdir("d", 0o755); err != nil {
				t.Fatalf("making level %d: %v", i, err)
			}
			if i%100 == 0 {
				if err := cur.WriteFile("file", []byte("x"), 0o400); err != nil {
					t.Fatal(err)
				}
			}
			next, err := cur.OpenRoot("d")
			if err != nil {
				t.Fatalf("opening level %d: %v", i, err)
			}
			// Now that it is filled, a level is now and then made one that
			// cannot be written, as a toolchain's cache has them.
			if above != nil {
				if i%300 == 0 {
					if err := above.Chmod("d", 0o500); err != nil {
						t.Fatal(err)
					}
				}
				above.Close()
			}
			above, cur = cur, next
		}
		above.Close()
		cur.Close()
		started := time.Now()
		if err := RemoveTree(tree); err != nil {
			t.Fatalf("RemoveTree: %v", err)
		}
		t.Logf("removing a chain %d folders deep took %s", depth, time.Since(started))
		if _, err := os.Lstat(tree); err == nil {
			t.Error("the tree is still there")
		}
	})
	t.Run("a top folder left read-only, or closed to everyone", func(t *testing.T) {
		// A session can do this to its own clone; the next run must still be
		// able to take the old clone away.
		for _, mode := range []os.FileMode{0o500, 0o300, 0o000} {
			tree := filepath.Join(t.TempDir(), "clone")
			if err := os.MkdirAll(filepath.Join(tree, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "file"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(tree, mode); err != nil {
				t.Fatal(err)
			}
			if err := RemoveTree(tree); err != nil {
				t.Errorf("a top folder of mode %o: RemoveTree: %v", mode, err)
				_ = os.Chmod(tree, 0o700)
			}
			if _, err := os.Lstat(tree); err == nil {
				t.Errorf("a top folder of mode %o is still there", mode)
			}
		}
	})
	t.Run("a file at the path", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "checkout")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := RemoveTree(file); err != nil {
			t.Fatalf("RemoveTree: %v", err)
		}
		if _, err := os.Lstat(file); err == nil {
			t.Error("the file is still there")
		}
	})
	t.Run("a path that is not there, and one that is no tree", func(t *testing.T) {
		if err := RemoveTree(filepath.Join(t.TempDir(), "absent")); err != nil {
			t.Errorf("a missing path is not an error: %v", err)
		}
		if err := RemoveTree(filepath.Join(t.TempDir(), "no-parent", "absent")); err != nil {
			t.Errorf("a missing parent is not an error: %v", err)
		}
		for _, bad := range []string{"/", ".", ".."} {
			if err := RemoveTree(bad); err == nil {
				t.Errorf("RemoveTree(%q) must be refused", bad)
			}
		}
	})
}

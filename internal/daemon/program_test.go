package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// The program file is remembered by path and hash; a changed, replaced, or
// missing file is stale, and the same bytes back are not.
func TestTheStaleProgramFileIsNoticed(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "saasy")
	if err := os.WriteFile(path, []byte("program one"), 0o755); err != nil {
		t.Fatal(err)
	}
	prog, err := rememberProgram(path)
	if err != nil {
		t.Fatal(err)
	}
	if prog.Path != path || len(prog.SHA256) != 64 {
		t.Errorf("remembered %+v", prog)
	}
	if stale, err := prog.Stale(); stale || err != nil {
		t.Errorf("fresh after being read: stale %v, %v", stale, err)
	}
	// Changed in place, as a package manager does.
	if err := os.WriteFile(path, []byte("program two"), 0o755); err != nil {
		t.Fatal(err)
	}
	if stale, err := prog.Stale(); !stale || err != nil {
		t.Errorf("after a change in place: stale %v, %v", stale, err)
	}
	// Put back.
	if err := os.WriteFile(path, []byte("program one"), 0o755); err != nil {
		t.Fatal(err)
	}
	if stale, _ := prog.Stale(); stale {
		t.Error("the same bytes back are stale")
	}
	// Replaced by a link, as `make install` through a link would leave.
	if err := os.Rename(path, path+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".real", path); err != nil {
		t.Fatal(err)
	}
	if stale, err := prog.Stale(); !stale || err == nil {
		t.Errorf("a link at the program's path: stale %v, %v", stale, err)
	}
	// Gone.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if stale, err := prog.Stale(); !stale || err == nil {
		t.Errorf("a program file that is gone: stale %v, %v", stale, err)
	}
	// The running program itself can be remembered.
	if self, err := RememberProgram(); err != nil || self.Path == "" {
		t.Errorf("RememberProgram: %+v, %v", self, err)
	}
}

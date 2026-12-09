package safefs

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A path that launch code reads may hold anything its writer chose to put
// there. Only a regular file with one name and a modest size is read.
func TestReadTakesAPlainFileAndNothingElse(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(plain, 5); err != nil || string(got) != "text\n" {
		t.Fatalf("a plain file at its bound: %q, %v", got, err)
	}
	if _, err := Read(plain, 4); err == nil || !strings.Contains(err.Error(), "over the 4 allowed") {
		t.Errorf("a file over its bound: %v", err)
	}
	if _, err := Read(filepath.Join(dir, "absent"), 5); err == nil {
		t.Error("a missing file should be an error")
	}

	secret := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(secret, []byte("PRIVATE KEY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(link, 64); err == nil || !strings.Contains(err.Error(), "a link is refused") {
		t.Errorf("a link: %q, %v", got, err)
	}
	if _, err := Read(dir, 64); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a folder: %v", err)
	}

	// A second name for the same file reaches it without a link.
	hard := filepath.Join(dir, "hard")
	if err := os.Link(secret, hard); err != nil {
		t.Skipf("cannot make a hard link here: %v", err)
	}
	if got, err := Read(hard, 64); err == nil || !strings.Contains(err.Error(), "hard links") {
		t.Errorf("a hard link: %q, %v", got, err)
	}
}

func TestReadDoesNotWaitOnAPipe(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Skipf("cannot make a pipe here: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Read(pipe, 64)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("want the pipe refused, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Read waited on a pipe with no writer")
	}
}

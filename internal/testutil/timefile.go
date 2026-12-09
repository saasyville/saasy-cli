package testutil

import (
	"iter"
	"os"
	"syscall"
	"testing"
)

// UnreadTimeFiles puts at path, in turn and each in place of the last, the
// forms a file that holds one time alone can be found in that do not read as
// one: empty, holding what is no time, a link to a file that holds a time
// years ahead, a folder, and a named pipe no one writes. It yields each
// form's name once it is there, and takes the last away after.
func UnreadTimeFiles(t *testing.T, path string) iter.Seq[string] {
	t.Helper()
	linked := path + ".linked"
	forms := []struct {
		name  string
		plant func() error
	}{
		{"empty", func() error { return os.WriteFile(path, nil, 0o600) }},
		{"holding no time", func() error { return os.WriteFile(path, []byte("yesterday\n"), 0o600) }},
		{"a link", func() error {
			if err := os.WriteFile(linked, []byte("2099-01-01T00:00:00Z\n"), 0o600); err != nil {
				return err
			}
			return os.Symlink(linked, path)
		}},
		{"a folder", func() error { return os.Mkdir(path, 0o700) }},
		{"a named pipe", func() error { return syscall.Mkfifo(path, 0o600) }},
	}
	return func(yield func(string) bool) {
		defer os.Remove(linked)
		defer os.RemoveAll(path)
		for _, form := range forms {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			if err := form.plant(); err != nil {
				t.Fatal(err)
			}
			if !yield(form.name) {
				return
			}
		}
	}
}

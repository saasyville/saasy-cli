package locks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A held lock whose line cannot be read is held all the same, and a refusal
// says why the line names nobody, as it says of an empty one that nothing was
// said yet.
func TestAHeldLockWhoseLineCannotBeReadSaysWhy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.lock")
	holds, _, err := Take(path, "the lock", func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	defer holds.Close()
	if err := Write(holds, "its holder\n"); err != nil {
		t.Fatal(err)
	}
	unread, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unread.Close()
	look := Try(unread)
	if look.State != Held || look.Err == nil || !strings.Contains(look.Holder(), look.Err.Error()) {
		t.Errorf("a held lock's line that cannot be read: %+v, its holder %q", look, look.Holder())
	}
	if who := (Look{State: Held}).Holder(); who == "" || strings.Contains(who, "read") {
		t.Errorf("a held lock's empty line: its holder %q", who)
	}
}

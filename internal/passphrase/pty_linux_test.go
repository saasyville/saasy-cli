package passphrase

import (
	"fmt"
	"os"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// unreadReq asks how much a descriptor holds to read (FIONREAD).
const unreadReq = unix.TIOCINQ

// openPTY is a new pseudo-terminal's two ends, by /dev/ptmx: unlocked
// (TIOCSPTLCK), its terminal end /dev/pts/<n> (TIOCGPTN). It skips where the
// machine gives none.
func openPTY(t *testing.T) (master *os.File, tty string) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal can be opened here: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	conn, err := m.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var ierr error
	if err := conn.Control(func(fd uintptr) {
		if ierr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); ierr == nil {
			n, ierr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		}
	}); err != nil || ierr != nil {
		t.Skipf("the pseudo-terminal's other end cannot be named here: %v %v", err, ierr)
	}
	return m, fmt.Sprintf("/dev/pts/%d", n)
}

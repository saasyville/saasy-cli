package passphrase

import (
	"bytes"
	"os"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// unreadReq asks how much a descriptor holds to read: FIONREAD,
// _IOR('f', 127, int), which x/sys names for darwin nowhere.
const unreadReq = 0x4004667f

// openPTY is a new pseudo-terminal's two ends, by /dev/ptmx: grant, unlock,
// and the name of its terminal end (TIOCPTYGNAME, 128 bytes). It skips where
// the machine gives none.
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
	var name [128]byte
	var ierr error
	if err := conn.Control(func(fd uintptr) {
		if ierr = unix.IoctlSetInt(int(fd), unix.TIOCPTYGRANT, 0); ierr != nil {
			return
		}
		if ierr = unix.IoctlSetInt(int(fd), unix.TIOCPTYUNLK, 0); ierr != nil {
			return
		}
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
			ierr = errno
		}
	}); err != nil || ierr != nil {
		t.Skipf("the pseudo-terminal's other end cannot be named here: %v %v", err, ierr)
	}
	return m, string(name[:bytes.IndexByte(name[:], 0)])
}

package broker

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// sunPathMax is the room a Unix socket's path has on macOS, its NUL within.
const sunPathMax = 104

// peerOf is the process ID and the user of a Unix socket's peer:
// LOCAL_PEERPID and LOCAL_PEERCRED.
func peerOf(c syscall.RawConn) (pid, uid int, err error) {
	if cerr := c.Control(func(fd uintptr) {
		if pid, err = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID); err != nil {
			return
		}
		var cred *unix.Xucred
		if cred, err = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED); err == nil {
			uid = int(cred.Uid)
		}
	}); cerr != nil {
		return 0, 0, cerr
	}
	return pid, uid, err
}

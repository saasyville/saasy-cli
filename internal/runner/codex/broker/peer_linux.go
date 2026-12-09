package broker

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// sunPathMax is the room a Unix socket's path has on Linux, its NUL within.
const sunPathMax = 108

// peerOf is the process ID and the user of a Unix socket's peer:
// SO_PEERCRED.
func peerOf(c syscall.RawConn) (pid, uid int, err error) {
	if cerr := c.Control(func(fd uintptr) {
		var cred *unix.Ucred
		if cred, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED); err == nil {
			pid, uid = int(cred.Pid), int(cred.Uid)
		}
	}); cerr != nil {
		return 0, 0, cerr
	}
	return pid, uid, err
}

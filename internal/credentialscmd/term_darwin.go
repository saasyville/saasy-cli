package credentialscmd

import "golang.org/x/sys/unix"

// getTermios is the request that asks a terminal for its settings.
const getTermios = unix.TIOCGETA

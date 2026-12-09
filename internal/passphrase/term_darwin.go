package passphrase

import "golang.org/x/sys/unix"

// The requests that read a terminal's settings and set them, dropping what
// was typed and not yet read: the prompt's one set, made each time.
const (
	getAttr  = unix.TIOCGETA
	setFlush = unix.TIOCSETAF
)

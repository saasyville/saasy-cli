//go:build darwin

package policy

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// pcCaseSensitive is _PC_CASE_SENSITIVE of macOS's unistd.h, which x/sys
// does not name: pathconf answers 0 for a volume that does not mind case.
const pcCaseSensitive = 11

func caseless(dir string) (bool, error) {
	sensitive, err := unix.Pathconf(dir, pcCaseSensitive)
	return err == nil && sensitive == 0, err
}

// diskSpelling is path, a name that is there in a folder spelled as its disk
// keeps it, spelled as its disk keeps it too: a volume's root by the path it
// is mounted on, and every other name by the name getattrlist gives it
// (ATTR_CMN_NAME, not following a link), as macOS's realpath(3) spells one.
// Neither lists the folder that holds it, which a sandbox may close.
func diskSpelling(path string) (string, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return "", &os.PathError{Op: "statfs", Path: path, Err: err}
	}
	if mount := unix.ByteSliceToString(fs.Mntonname[:]); strings.EqualFold(mount, path) {
		return mount, nil
	}
	p, err := unix.BytePtrFromString(path)
	if err != nil {
		return "", err
	}
	// The answer: its length, then the name's attrreference (its offset from
	// the reference and its length with the closing NUL), then the name.
	list := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_NAME}
	var buf [12 + 4*unix.PathMax]byte
	if _, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), unix.FSOPT_NOFOLLOW, 0); errno != 0 {
		return "", &os.PathError{Op: "getattrlist", Path: path, Err: errno}
	}
	start := 4 + int(int32(binary.LittleEndian.Uint32(buf[4:8])))
	end := start + int(binary.LittleEndian.Uint32(buf[8:12]))
	name := ""
	if start >= 12 && end <= len(buf) && end > start {
		name = strings.TrimRight(string(buf[start:end]), "\x00")
	}
	if name == "" || !strings.EqualFold(name, filepath.Base(path)) {
		return "", fmt.Errorf("getattrlist %s: answered no name of its own", path)
	}
	return filepath.Join(filepath.Dir(path), name), nil
}

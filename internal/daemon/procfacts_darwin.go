//go:build darwin

package daemon

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"time"

	"golang.org/x/sys/unix"
)

// sZomb is the state of a process that has ended and is not yet reaped
// (SZOMB in XNU's sys/proc.h), which x/sys does not name.
const sZomb = 5

// ptrSize is a pointer's size in a process of this machine, a word's on
// darwin, which the strings of kern.procargs2 are padded to after the
// executable's path.
const ptrSize = bits.UintSize / 8

// kernelProcs reads the process table through sysctl, kern.proc.pid,
// kern.proc.pgrp, and kern.procargs2, as the repo's gotchas have it
// (.saasy/blueprints/knowledge/gotchas.md): the kernel answers a process ID
// with no process with nothing, which x/sys returns as EIO.
type kernelProcs struct{}

func (kernelProcs) facts(pid int) (procFacts, error) {
	if pid <= 0 {
		return procFacts{}, errNoProcess
	}
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if errors.Is(err, unix.EIO) {
		return procFacts{}, errNoProcess
	}
	if err != nil {
		return procFacts{}, fmt.Errorf("reading process %d in the kernel's process table: %w", pid, err)
	}
	if int(k.Proc.P_pid) != pid {
		return procFacts{}, fmt.Errorf("the kernel's process table answered for process %d when asked for %d", k.Proc.P_pid, pid)
	}
	return factsOf(k), nil
}

func (kernelProcs) group(pgid int) ([]procFacts, error) {
	if pgid <= 0 {
		return nil, nil
	}
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return nil, fmt.Errorf("reading process group %d in the kernel's process table: %w", pgid, err)
	}
	members := make([]procFacts, 0, len(ks))
	for i := range ks {
		f := factsOf(&ks[i])
		if f.PGID != pgid {
			return nil, fmt.Errorf("the kernel's process table answered for process %d of group %d when asked for group %d", f.PID, f.PGID, pgid)
		}
		members = append(members, f)
	}
	return members, nil
}

func (kernelProcs) args(pid int) ([]string, error) {
	if pid <= 0 {
		return nil, errNoProcess
	}
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, fmt.Errorf("reading the command line of process %d: %w", pid, err)
	}
	args, err := procArgs(raw)
	if err != nil {
		return nil, fmt.Errorf("reading the command line of process %d: %w", pid, err)
	}
	return args, nil
}

func factsOf(k *unix.KinfoProc) procFacts {
	start := k.Proc.P_starttime
	return procFacts{
		PID: int(k.Proc.P_pid), PPID: int(k.Eproc.Ppid), PGID: int(k.Eproc.Pgid),
		RUID: int(k.Eproc.Pcred.P_ruid), EUID: int(k.Eproc.Ucred.Uid),
		Started: time.Unix(int64(start.Sec), int64(start.Usec)*int64(time.Microsecond)).UTC(),
		Zombie:  k.Proc.P_stat == sZomb,
	}
}

// procArgs reads kern.procargs2's answer: the count of arguments, four bytes
// in the machine's order; the executable's path, its NUL, and the NULs that
// pad the strings to a pointer's size from the path's start (XNU's
// exec_extract_strings); then the arguments, each ended by a NUL, and the
// environment after them, which is not read. The padding is skipped to that
// boundary and no further: an empty argument is a NUL of its own there.
func procArgs(raw []byte) ([]string, error) {
	if len(raw) < 4 {
		return nil, errors.New("the kernel's answer is too short to hold a count of arguments")
	}
	argc := int(binary.NativeEndian.Uint32(raw))
	rest := raw[4:]
	path := bytes.IndexByte(rest, 0)
	if path < 0 {
		return nil, errors.New("the kernel's answer ends inside the executable's path")
	}
	start := path + 1
	for start < len(rest) && start%ptrSize != 0 && rest[start] == 0 {
		start++
	}
	rest = rest[start:]
	var args []string
	for len(args) < argc {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			return nil, fmt.Errorf("the kernel's answer ends inside argument %d of %d", len(args)+1, argc)
		}
		args = append(args, string(rest[:end]))
		rest = rest[end+1:]
	}
	return args, nil
}

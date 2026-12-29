//go:build !darwin

package daemon

import (
	"fmt"
	"runtime"
)

// kernelProcs on a system whose process table saasy does not read yet
// confirms no process: a held run lock is an unknown, its Builder's repository
// busy until it frees, and nothing is adopted; a session's group is never
// signalled.
// Linux's form, from /proc, is not built yet, nor is the launch there.
type kernelProcs struct{}

func (kernelProcs) facts(pid int) (procFacts, error) { return procFacts{}, unsupported() }

func (kernelProcs) group(pgid int) ([]procFacts, error) { return nil, unsupported() }

func (kernelProcs) args(pid int) ([]string, error) { return nil, unsupported() }

func unsupported() error {
	return fmt.Errorf("reading the kernel's process table is not supported on %s yet", runtime.GOOS)
}

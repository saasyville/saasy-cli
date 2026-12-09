//go:build !darwin && !linux

package policy

// On a system saasy knows no way to name the processes of, a sweep finds
// none.
func eachPID(func(pid int)) {}

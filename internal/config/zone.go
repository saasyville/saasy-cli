package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// ZoneFile holds the machine's time zone. Tests replace it.
var ZoneFile = "/etc/localtime"

// MachineZone reads the zone that the machine's clock is in now, from the
// machine's own file. Go reads it once, as a process starts, and lets a TZ of
// that process decide, so that a daemon and a command, each from a shell of its
// own, could end one night at two times; and a daemon goes on for weeks on a
// machine that may be carried to another zone. A TZ decides only where that file
// is not there. Beside an error stands the process's own zone.
func MachineZone() (*time.Location, error) {
	raw, err := os.ReadFile(ZoneFile)
	if errors.Is(err, fs.ErrNotExist) {
		if _, given := os.LookupEnv("TZ"); given {
			return time.Local, nil
		}
	}
	if err != nil {
		return time.Local, err
	}
	zone, err := time.LoadLocationFromTZData("Local", raw)
	if err != nil {
		return time.Local, fmt.Errorf("%s: %w", ZoneFile, err)
	}
	return zone, nil
}

// ClockLayout is a moment by the machine's clock as the commands on after hours
// say it, with its offset from UTC, since the shell that reads it may be in
// another zone than the machine.
const ClockLayout = "2006-01-02 15:04 -07:00"

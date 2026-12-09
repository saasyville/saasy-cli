package config

import (
	"os"
	"os/user"
)

// currentUser and hostname are the system's lookups of the user and the
// host: seams for the tests whose lookups fail, the system's own otherwise.
var (
	currentUser = user.Current
	hostname    = os.Hostname
)

// Actor returns the handle saasy records as the author of what a person, or
// the Architect's session, does on this machine: SAASY_ACTOR when set, which
// saasy's built-in settings for the Architect's session set to `architect`,
// else the OS username.
func Actor() string {
	if v := os.Getenv("SAASY_ACTOR"); v != "" {
		return v
	}
	if u, err := currentUser(); err == nil && u.Username != "" {
		return u.Username
	}
	return "unknown"
}

// Machine returns the hostname, or "unknown".
func Machine() string {
	h, err := hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

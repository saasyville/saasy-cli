package config

import (
	"errors"
	"os"
	"os/user"
	"testing"
)

// The actor is SAASY_ACTOR, else the user the system names, else "unknown";
// the machine is the host's name, else "unknown". With the lookups as they
// are, the two are the system's own.
func TestTheActorAndTheMachineFallBackToUnknown(t *testing.T) {
	t.Setenv("SAASY_ACTOR", "")
	if u, err := user.Current(); err == nil && u.Username != "" {
		if got := Actor(); got != u.Username {
			t.Errorf("Actor() = %q, want the system's user %q", got, u.Username)
		}
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		if got := Machine(); got != h {
			t.Errorf("Machine() = %q, want the system's host %q", got, h)
		}
	}

	prevUser, prevHost := currentUser, hostname
	t.Cleanup(func() { currentUser, hostname = prevUser, prevHost })
	currentUser = func() (*user.User, error) { return &user.User{Username: "system-user"}, nil }
	t.Setenv("SAASY_ACTOR", "on-call")
	if got := Actor(); got != "on-call" {
		t.Errorf("with SAASY_ACTOR set: %q, want on-call", got)
	}
	t.Setenv("SAASY_ACTOR", "")
	if got := Actor(); got != "system-user" {
		t.Errorf("with SAASY_ACTOR empty: %q, want the system's user", got)
	}
	for name, lookup := range map[string]func() (*user.User, error){
		"a lookup that fails": func() (*user.User, error) { return &user.User{Username: "half-read"}, errors.New("no such user") },
		"a user with no name": func() (*user.User, error) { return &user.User{}, nil },
	} {
		currentUser = lookup
		if got := Actor(); got != "unknown" {
			t.Errorf("%s: Actor() = %q, want unknown", name, got)
		}
	}

	hostname = func() (string, error) { return "build-host", nil }
	if got := Machine(); got != "build-host" {
		t.Errorf("Machine() = %q, want the host's name", got)
	}
	for name, lookup := range map[string]func() (string, error){
		"a lookup that fails": func() (string, error) { return "half-read", errors.New("no host name") },
		"an empty host name":  func() (string, error) { return "", nil },
	} {
		hostname = lookup
		if got := Machine(); got != "unknown" {
			t.Errorf("%s: Machine() = %q, want unknown", name, got)
		}
	}
}

//go:build integration

package vcs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Asking a remote which commit its branch is on is bounded at two minutes: a
// remote that does not answer is given up on at the bound, which names it.
// The remote that does not answer is a stand-in git first on the PATH, which
// runs the real one for every call but the question, where it waits; the
// bound is shortened to show it.
func TestAskingARemoteForItsCommitIsBoundedAtTwoMinutes(t *testing.T) {
	if remoteHeadTimeout != 2*time.Minute {
		t.Errorf("the bound on asking a remote is %s, want 2m0s", remoteHeadTimeout)
	}
	remote, _, commit := seededRemote(t)
	if id, err := RemoteHead(t.Context(), remote, "main"); err != nil || id != commit {
		t.Fatalf("the control, a remote that answers: %q, %v", id, err)
	}

	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	stand := "#!/bin/sh\ncase \" $* \" in\n*\" ls-remote \"*) exec sleep 600 ;;\nesac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stand), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	was := remoteHeadTimeout
	remoteHeadTimeout = time.Second
	t.Cleanup(func() { remoteHeadTimeout = was })

	// The test's own deadline, well past the bound, ends a question the bound
	// does not.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err = RemoteHead(ctx, remote, "main")
	if err == nil || !strings.Contains(err.Error(), "asking "+remote+" for its main: no answer in 1s") {
		t.Errorf("a remote that does not answer: %v", err)
	}
}

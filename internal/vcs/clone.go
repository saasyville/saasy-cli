// Package vcs is the daemon's git adapter. Every call runs git with hooks
// disabled and the system config ignored, and never inside a builder's
// clone.
//
// Three things live here. Clone and Init set up a project's records and
// studio repos. Repo syncs them (sync.go). BuilderRepo is the run path:
// the daemon's checkout, the builder's clone, Branch, Collect, and Push
// (builder.go, collect.go). All of them start git through call (git.go).
package vcs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// hardenedArgs go before every git subcommand: no hooks, no filesystem
// monitor daemon. GIT_CONFIG_NOSYSTEM drops /etc/gitconfig as well.
//
// advice.graftFileDeprecated is off because gitEnv points git at no grafts
// file, and git answers that with a hint on the first line of its standard
// error, in front of the reason for a failure.
var hardenedArgs = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "advice.graftFileDeprecated=false"}

// CLI runs the real git binary. It satisfies the small interfaces other
// packages declare for what they need from git.
type CLI struct{}

// Clone clones remote into dir. dir must not exist.
func (CLI) Clone(ctx context.Context, remote, dir string) error { return Clone(ctx, remote, dir) }

// Init creates an empty repository at dir on branch main.
func (CLI) Init(ctx context.Context, dir string) error { return Init(ctx, dir) }

// Clone clones remote into dir. dir must not exist; its parent must. The
// remote is a URL or an absolute path (CheckRemote).
//
// git runs in an empty folder of its own. Before `git clone` takes its
// argument for a URL it looks for a folder of that name, from the folder it
// runs in, and clones that one when it is there: run anywhere else, a folder
// named like the URL would be cloned in origin's place. A remote that is a
// folder is cloned with no global config (remoteProfile).
func Clone(ctx context.Context, remote, dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("git clone %s: %w", remote, err)
	}
	if remote == "" {
		return ErrNoRemote
	}
	if err := CheckRemote(remote); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Dir(dir)); err != nil {
		return fmt.Errorf("git clone %s into %s: %w", remote, dir, err)
	}
	from, err := emptyDir()
	if err != nil {
		return err
	}
	defer os.RemoveAll(from)
	if _, err := (call{profile: remoteProfile(remote), dir: from, env: []string{ceiling(from)}}).run(ctx, "clone", "--", remote, dir); err != nil {
		return fmt.Errorf("git clone %s into %s: %w", remote, dir, err)
	}
	return nil
}

// CloneNoLocal clones the repository at the folder src into dir, which must
// not exist, with no object file shared between the two: --no-local sends
// the objects through upload-pack instead of linking them, since a file
// with two names is one file, and whoever may write the clone could then
// rewrite an object of src in place. It is how the Architect's records clone
// is made from the machine's records folder. The clone's one remote is src,
// by its absolute path, and no sample hooks are copied.
//
// git runs in an empty folder of its own, with no global config: nothing
// of the Chief's own git config, and no filter of theirs, has a part in
// what the clone holds.
func CloneNoLocal(ctx context.Context, src, dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("git clone %s: %w", src, err)
	}
	if !filepath.IsAbs(src) || filepath.Clean(src) != src {
		return fmt.Errorf("%q is not the absolute path of a folder, written plainly", printable(src, 200))
	}
	if _, err := os.Stat(filepath.Dir(dir)); err != nil {
		return fmt.Errorf("git clone %s into %s: %w", src, dir, err)
	}
	from, err := emptyDir()
	if err != nil {
		return err
	}
	defer os.RemoveAll(from)
	if _, err := (call{profile: local, dir: from, env: []string{ceiling(from)}}).run(ctx, "clone", "--quiet", "--no-local", "--template=", "--", src, dir); err != nil {
		return fmt.Errorf("git clone %s into %s: %w", src, dir, err)
	}
	return nil
}

// Init creates an empty repository at dir on branch main. dir's parent must
// exist. --template= with an empty value copies no sample hooks: a saasy
// repo never runs hooks, and the sandbox refuses writes under .git/hooks
// anyway.
func Init(ctx context.Context, dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("git init %s: %w", dir, err)
	}
	if _, err := (call{profile: local, dir: filepath.Dir(dir)}).run(ctx, "init", "-q", "-b", "main", "--template=", "--", dir); err != nil {
		return fmt.Errorf("git init %s: %w", dir, err)
	}
	return nil
}

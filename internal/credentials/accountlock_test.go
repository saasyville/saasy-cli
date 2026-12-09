package credentials

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// An account's lock is shared by any number of runs at once, and held alone
// by a sign-in or a removal: a sign-in is refused while any run shares it, a
// run while a sign-in holds it, and a second sign-in beside the first; the
// daemon's look (SignInGoing) sees a sign-in alone and makes nothing where
// there is no lock; a lock let go, by every holder, is free, and a release
// called twice lets go once. Another account's lock is its own.
func TestAnAccountsLockIsSharedByRunsAndHeldAloneByASignIn(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	if going, err := SignInGoing(p, "plan"); going || err != nil {
		t.Errorf("with no lock: %v, %v", going, err)
	}
	if _, err := os.Lstat(p.Logins()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the daemon's look made the logins folder: %v", err)
	}
	one, err := ShareAccount(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	two, err := ShareAccount(p, "plan")
	if err != nil {
		t.Fatalf("a second run on the account: %v", err)
	}
	if info, err := os.Lstat(p.LoginLock("plan")); err != nil || info.Mode() != 0o600 || mode(t, p.Logins()) != os.ModeDir|0o700 || mode(t, p.ClaudeLogins()) != os.ModeDir|0o700 {
		t.Errorf("the lock made: %v, %v", info, err)
	}
	if going, err := SignInGoing(p, "plan"); going || err != nil {
		t.Errorf("with runs going, a sign-in is said to be: %v, %v", going, err)
	}
	if _, err := LockAccount(p, "plan"); !errors.Is(err, ErrAccountLocked) {
		t.Errorf("a sign-in beside two runs: %v", err)
	}
	one()
	one()
	if _, err := LockAccount(p, "plan"); !errors.Is(err, ErrAccountLocked) {
		t.Errorf("a sign-in beside the second run: %v", err)
	}
	two()
	signIn, err := LockAccount(p, "plan")
	if err != nil {
		t.Fatalf("a sign-in once the runs have ended: %v", err)
	}
	if _, err := ShareAccount(p, "plan"); !errors.Is(err, ErrAccountLocked) {
		t.Errorf("a run during a sign-in: %v", err)
	}
	if _, err := LockAccount(p, "plan"); !errors.Is(err, ErrAccountLocked) {
		t.Errorf("a second sign-in: %v", err)
	}
	if going, err := SignInGoing(p, "plan"); !going || err != nil {
		t.Errorf("a sign-in going is not seen: %v, %v", going, err)
	}
	other, err := ShareAccount(p, "team")
	if err != nil {
		t.Errorf("a run on another account during the sign-in: %v", err)
	} else {
		other()
	}
	signIn()
	if run, err := ShareAccount(p, "plan"); err != nil {
		t.Errorf("a run once the sign-in has ended: %v", err)
	} else {
		run()
	}
}

// What is at the lock's name and is no plain file, a link, whether it leads
// anywhere or not, a folder, or a named pipe, is refused by a run, a sign-in,
// and the daemon's look, named and left as it is, and nothing is opened or
// made through it.
func TestAnAccountsLockIsAPlainFileAtItsOwnPlace(t *testing.T) {
	for name, plant := range map[string]func(p config.Paths) error{
		"a link to nothing": func(p config.Paths) error {
			return os.Symlink(filepath.Join(p.Root, "made-through-the-link"), p.LoginLock("plan"))
		},
		"a link to a file": func(p config.Paths) error {
			if err := os.WriteFile(filepath.Join(p.Root, "a-file"), []byte("kept"), 0o644); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(p.Root, "a-file"), p.LoginLock("plan"))
		},
		"a folder":     func(p config.Paths) error { return os.Mkdir(p.LoginLock("plan"), 0o700) },
		"a named pipe": func(p config.Paths) error { return syscall.Mkfifo(p.LoginLock("plan"), 0o600) },
	} {
		p := config.Paths{Root: t.TempDir()}
		if err := os.MkdirAll(p.ClaudeLogins(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := plant(p); err != nil {
			t.Fatal(err)
		}
		before, err := os.Lstat(p.LoginLock("plan"))
		if err != nil {
			t.Fatal(err)
		}
		_, shared := ShareAccount(p, "plan")
		_, alone := LockAccount(p, "plan")
		_, looked := SignInGoing(p, "plan")
		for how, err := range map[string]error{"a run": shared, "a sign-in": alone, "the daemon's look": looked} {
			if err == nil || errors.Is(err, ErrAccountLocked) || !strings.Contains(err.Error(), "the account's lock "+p.LoginLock("plan")) {
				t.Errorf("%s, by %s: %v", name, how, err)
			}
		}
		if after, err := os.Lstat(p.LoginLock("plan")); err != nil || after.Mode() != before.Mode() {
			t.Errorf("%s was changed: %v, %v", name, after, err)
		}
		if _, err := os.Lstat(filepath.Join(p.Root, "made-through-the-link")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: a file was made through it: %v", name, err)
		}
		if raw, err := os.ReadFile(filepath.Join(p.Root, "a-file")); err == nil && string(raw) != "kept" {
			t.Errorf("%s: the file it leads to was changed: %q", name, raw)
		}
	}
}

// A lock two levels under saasy's root, an account's at its place, on a root
// that holds neither folder, is taken with each folder made 0700; a link on
// the way is refused, named, and nothing is made through it.
func TestALocksFoldersAreMadeFromTheRootDown(t *testing.T) {
	root := t.TempDir()
	lock := filepath.Join(root, "logins", "claude", "plan.saasy-lock")
	if lock != (config.Paths{Root: root}).LoginLock("plan") {
		t.Errorf("an account's lock is at %s", config.Paths{Root: root}.LoginLock("plan"))
	}
	release, err := takeLock(root, lock, syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if mode(t, filepath.Join(root, "logins")) != os.ModeDir|0o700 || mode(t, filepath.Dir(lock)) != os.ModeDir|0o700 || !mode(t, lock).IsRegular() {
		t.Errorf("the lock's folders and the lock: %v, %v, %v", mode(t, filepath.Join(root, "logins")), mode(t, filepath.Dir(lock)), mode(t, lock))
	}
	elsewhere := t.TempDir()
	err = os.Remove(lock)
	if err == nil {
		err = os.Remove(filepath.Dir(lock))
	}
	if err == nil {
		err = os.Symlink(elsewhere, filepath.Dir(lock))
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := takeLock(root, lock, syscall.LOCK_SH); err == nil || !strings.Contains(err.Error(), filepath.Join(root, "logins", "claude")+" is a link") {
		t.Errorf("a link on the lock's way: %v", err)
	}
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
		t.Errorf("made through the link: %v, %v", entries, err)
	}
}

// holdingChild is the variable that makes the test binary the holder of an
// account's lock, under the root it names, until it is killed.
const holdingChild = "SAASY_TEST_ACCOUNT_LOCK_HOLDER"

// The system lets an account's lock go when its holder's process ends,
// however it ends: a sign-in killed with -9 holds it no more, and a run on
// the account takes it. The holder keeps its release reachable to its end
// and has the garbage collected before it says it holds the lock, so that no
// collection closes the lock's file before the kill.
func TestAnAccountsLockIsLetGoWhenItsHolderDies(t *testing.T) {
	if root := os.Getenv(holdingChild); root != "" {
		release, err := LockAccount(config.Paths{Root: root}, "plan")
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		runtime.GC()
		fmt.Println("held")
		time.Sleep(time.Minute)
		release()
		os.Exit(0)
	}
	p := config.Paths{Root: t.TempDir()}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAnAccountsLockIsLetGoWhenItsHolderDies$")
	cmd.Env = append(os.Environ(), holdingChild+"="+p.Root)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "held\n" {
		t.Fatalf("the holder did not take the lock: %q, %v", line, err)
	}
	if _, err := ShareAccount(p, "plan"); !errors.Is(err, ErrAccountLocked) {
		t.Errorf("a run while the holder lives: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	run, err := ShareAccount(p, "plan")
	if err != nil {
		t.Fatalf("a run once the holder is dead: %v", err)
	}
	run()
}

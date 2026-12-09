package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
)

// sweepLock is the brokers' sockets' folder's lock, held while a launch
// sweeps it and starts its broker.
const sweepLock = "sweep.lock"

// sweptStart starts a run's broker in the sockets' folder of root, swept of
// the sockets a killed run left there: each launch holds a lock beside its
// socket, <hex>.lock, for as long as its broker lives, and a socket whose lock
// no process holds is a killed run's, removed with its lock. The sweep and the
// start are made under the folder's lock, so that no launch takes another's
// socket, just made, for a killed run's. release lets the broker's lock go,
// after its Stop.
func sweptStart(ctx context.Context, root string, start func(context.Context, broker.Setup) (proxy, error), s broker.Setup) (proxy, func(), error) {
	dir := config.Paths{Root: root}.BrokerSockets()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	folder, err := lockFile(filepath.Join(dir, sweepLock), true)
	if err != nil {
		return nil, nil, fmt.Errorf("the brokers' sockets' folder %s cannot be locked: %w", dir, err)
	}
	defer folder.Close()
	if err := sweep(dir); err != nil {
		return nil, nil, err
	}
	p, err := start(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	own := strings.TrimSuffix(p.Socket(), ".sock") + ".lock"
	held, err := lockFile(own, false)
	if err != nil {
		p.Stop()
		return nil, nil, fmt.Errorf("the broker's socket's lock %s: %w", own, err)
	}
	return p, func() { _ = os.Remove(own); held.Close() }, nil
}

// sweep removes each socket of dir whose lock no process holds, with its
// lock.
func sweep(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".sock")
		if !ok {
			continue
		}
		lock := filepath.Join(dir, name+".lock")
		f, err := lockFile(lock, false)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			continue
		}
		if err != nil {
			return fmt.Errorf("the lock of %s cannot be looked at: %w", e.Name(), err)
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			f.Close()
			return fmt.Errorf("a killed run's socket %s cannot be swept: %w", e.Name(), err)
		}
		_ = os.Remove(lock)
		f.Close()
	}
	return nil
}

// lockFile opens path, made 0600 where it is not there, through no link, and
// takes its flock alone: waiting for it, or refused at once with
// EWOULDBLOCK.
func lockFile(path string, wait bool) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

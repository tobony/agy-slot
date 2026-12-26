package store

import (
	"errors"
	"fmt"
	"time"
)

// ErrLockTimeout is returned when another agy-slot process keeps the state
// lock for longer than LockTimeout.
var ErrLockTimeout = errors.New("timed out waiting for the agy-slot state lock (another agy-slot process is running)")

// LockTimeout bounds how long AcquireLock waits. A switch can hold the lock
// while it waits for the desktop app to exit, so this is deliberately longer
// than that window. It is a variable so tests can shorten it.
var LockTimeout = 60 * time.Second

const lockPollInterval = 50 * time.Millisecond

// AcquireLock takes the exclusive, cross-process state lock. The lock is tied
// to the open file handle, so the OS drops it if the process dies. It is not
// re-entrant: never call it while already holding the lock.
func (p Paths) AcquireLock() (*Lock, error) {
	if err := p.EnsureDataDir(); err != nil {
		return nil, err
	}
	f, err := openLockFile(p.LockPath())
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	deadline := time.Now().Add(LockTimeout)
	for {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("lock: %w", err)
		}
		if ok {
			return &Lock{f: f}, nil
		}
		if !time.Now().Before(deadline) {
			f.Close()
			return nil, ErrLockTimeout
		}
		time.Sleep(lockPollInterval)
	}
}

func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	unlock(l.f)
	err := l.f.Close()
	l.f = nil
	return err
}

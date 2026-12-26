//go:build !windows

package store

import (
	"os"
	"syscall"
)

type Lock struct {
	f *os.File
}

func (p Paths) AcquireLock() (*Lock, error) {
	if err := p.EnsureDataDir(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p.LockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return &Lock{f: f}, nil
}

func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	err := l.f.Close()
	l.f = nil
	return err
}

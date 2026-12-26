//go:build windows

package store

import (
	"os"
	"time"
)

type Lock struct {
	f *os.File
}

func (p Paths) AcquireLock() (*Lock, error) {
	if err := p.EnsureDataDir(); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		f, err := os.OpenFile(p.LockPath(), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil {
			return &Lock{f: f}, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	name := l.f.Name()
	_ = l.f.Close()
	l.f = nil
	return os.Remove(name)
}

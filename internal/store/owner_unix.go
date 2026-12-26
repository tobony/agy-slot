//go:build !windows

package store

import (
	"fmt"
	"os"
	"syscall"
)

func checkOwner(path string, st os.FileInfo) error {
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if uid := os.Geteuid(); int(sys.Uid) != uid {
		return fmt.Errorf("data directory %q is owned by uid %d, not the current user (uid %d); refusing to use it", path, sys.Uid, uid)
	}
	return nil
}

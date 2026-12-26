//go:build windows

package store

import "os"

func checkOwner(path string, st os.FileInfo) error { return nil }

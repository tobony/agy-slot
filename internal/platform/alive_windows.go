//go:build windows

package platform

func PIDAlive(pid int) bool { return false }

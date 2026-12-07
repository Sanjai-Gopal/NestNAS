//go:build !windows

package main

import (
	"os"
	"syscall"
)

// restartSelf replaces this process with the (updated) program file. The process ID stays the
// same, so systemd and launchd keep tracking it.
func restartSelf(exe string) error {
	return syscall.Exec(exe, os.Args, os.Environ())
}

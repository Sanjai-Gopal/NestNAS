//go:build windows

package main

import (
	"os"
	"os/exec"
)

// restartSelf starts the (updated) program file with the same arguments and exits this one.
// The ports are already released by the caller.
func restartSelf(exe string) error {
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

//go:build !windows

package main

// windowLooks is only needed on Windows (icon, dark menu bar); Linux gets the icon through
// Wails' Linux options.
func windowLooks([]byte) {}

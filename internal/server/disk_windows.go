//go:build windows

package server

import "os"

// fileKey: hard links are not tracked on Windows; linked files are copied.
func fileKey(fi os.FileInfo) ([2]uint64, bool) { return [2]uint64{}, false }

// Disk space checks are not implemented on Windows yet; quotas still apply.
func diskFree(path string) (uint64, bool)  { return 0, false }
func diskTotal(path string) (uint64, bool) { return 0, false }

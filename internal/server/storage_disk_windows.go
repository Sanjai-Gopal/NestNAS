//go:build windows

package server

import (
	"os"
	"syscall"
	"unsafe"
)

// fileKey: hard links are not tracked on Windows; linked files are copied.
func fileKey(fi os.FileInfo) ([2]uint64, bool) { return [2]uint64{}, false }

var procGetDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// diskSpace returns the bytes available to this user and the total size of the volume holding path.
func diskSpace(path string) (free, total uint64, ok bool) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, false
	}
	var avail, tot, totFree uint64
	r, _, _ := procGetDiskFreeSpaceEx.Call(uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&tot)), uintptr(unsafe.Pointer(&totFree)))
	if r == 0 {
		return 0, 0, false
	}
	return avail, tot, true
}

// diskFree returns free bytes (available to this user) on the volume holding path.
func diskFree(path string) (uint64, bool) {
	f, _, ok := diskSpace(path)
	return f, ok
}

func diskTotal(path string) (uint64, bool) {
	_, t, ok := diskSpace(path)
	return t, ok
}

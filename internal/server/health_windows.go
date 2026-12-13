//go:build windows

package server

import (
	"encoding/binary"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Health readings on Windows come from the system itself (kernel32 calls and storage
// queries that need no administrator rights), the counterpart of /proc and /sys on Linux.
// The processor temperature is only offered to administrators on Windows, so it is not shown.

var (
	kernel32dll              = syscall.NewLazyDLL("kernel32.dll")
	procGetSystemTimes       = kernel32dll.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx = kernel32dll.NewProc("GlobalMemoryStatusEx")
	procGetSystemPowerStatus = kernel32dll.NewProc("GetSystemPowerStatus")
	procGetTickCount64       = kernel32dll.NewProc("GetTickCount64")
	procGetProcessMemoryInfo = kernel32dll.NewProc("K32GetProcessMemoryInfo")
	procGetVolumePathName    = kernel32dll.NewProc("GetVolumePathNameW")
	procGetVolumeNameForMP   = kernel32dll.NewProc("GetVolumeNameForVolumeMountPointW")
	procGetVolumeInformation = kernel32dll.NewProc("GetVolumeInformationW")
	procGetDriveType         = kernel32dll.NewProc("GetDriveTypeW")
)

const (
	ioctlStorageGetDeviceNumber = 0x2D1080
	ioctlStorageQueryProperty   = 0x2D1400
	ioctlDiskPerformance        = 0x70020
	fileReadOnlyVolume          = 0x00080000
	driveRemovable              = 2
	busUSB, busSD, busMMC       = 7, 12, 13
	busNVMe                     = 17
)

func osCPU() (busy, total uint64, ok bool) {
	var idle, kernel, user syscall.Filetime
	r, _, _ := procGetSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	if r == 0 {
		return 0, 0, false
	}
	ft := func(f syscall.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }
	total = ft(kernel) + ft(user) // kernel time includes idle time
	return total - ft(idle), total, true
}

func osMem() (total, avail uint64, ok bool) {
	var m [64]byte // MEMORYSTATUSEX
	binary.LittleEndian.PutUint32(m[0:], uint32(len(m)))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m[0]))); r == 0 {
		return 0, 0, false
	}
	return binary.LittleEndian.Uint64(m[8:]), binary.LittleEndian.Uint64(m[16:]), true
}

func osRSS() (uint64, bool) {
	type counters struct {
		cb, faults                       uint32
		peakWS, ws                       uintptr
		qPeakPaged, qPaged               uintptr
		qPeakNonPaged, qNonPaged         uintptr
		pagefileUsage, peakPagefileUsage uintptr
	}
	var c counters
	c.cb = uint32(unsafe.Sizeof(c))
	h, _ := syscall.GetCurrentProcess()
	if r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.cb)); r == 0 {
		return 0, false
	}
	return uint64(c.ws), true
}

func osUptime() (float64, bool) {
	ms, _, _ := procGetTickCount64.Call()
	return float64(ms) / 1000, ms > 0
}

func osBattery() (batteryInfo, bool) {
	var s [12]byte // SYSTEM_POWER_STATUS
	if r, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s[0]))); r == 0 {
		return batteryInfo{}, false
	}
	ac, flag, pct := s[0], s[1], s[2]
	var b batteryInfo
	b.OnAC = ac == 1
	if flag == 128 || flag == 255 || pct == 255 { // no system battery, or unknown
		return b, true
	}
	b.Present, b.Percent = true, int(pct)
	switch {
	case flag&8 != 0:
		b.Status = "Charging"
	case b.OnAC && pct >= 100:
		b.Status = "Full"
	case b.OnAC:
		b.Status = "Not charging"
	default:
		b.Status = "Discharging"
	}
	return b, true
}

// ---------- the storage drive ----------

func utf16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

// volumeOf returns the root (e.g. C:\ or a mounted folder) and the volume device of path.
func volumeOf(path string) (root, volume string, ok bool) {
	var buf [syscall.MAX_PATH + 1]uint16
	if r, _, _ := procGetVolumePathName.Call(uintptr(unsafe.Pointer(utf16(path))), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == 0 {
		return "", "", false
	}
	root = syscall.UTF16ToString(buf[:])
	var vol [64]uint16
	if r, _, _ := procGetVolumeNameForMP.Call(uintptr(unsafe.Pointer(utf16(root))), uintptr(unsafe.Pointer(&vol[0])), uintptr(len(vol))); r == 0 {
		return root, "", false // e.g. a network share
	}
	return root, strings.TrimSuffix(syscall.UTF16ToString(vol[:]), `\`), true
}

// ioctl opens a device without read or write access (no administrator rights needed) and
// runs one query on it.
func ioctl(device string, code uint32, in []byte, outSize int) ([]byte, bool) {
	h, err := syscall.CreateFile(utf16(device), 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, false
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	out := make([]byte, outSize)
	var n uint32
	var inP *byte
	if len(in) > 0 {
		inP = &in[0]
	}
	if err := syscall.DeviceIoControl(h, code, inP, uint32(len(in)), &out[0], uint32(len(out)), &n, nil); err != nil {
		return nil, false
	}
	return out[:n], true
}

func physicalDrive(dev string) string {
	return `\\.\PhysicalDrive` + strings.TrimPrefix(dev, "pd")
}

var winDevCache struct {
	sync.Mutex
	path, dev string
	at        time.Time
}

// osDriveDev names the physical disk holding path as "pd<N>" (smartctl understands /dev/pdN).
// The sampler asks every second, so the answer is cached briefly.
func osDriveDev(path string) (string, bool) {
	winDevCache.Lock()
	defer winDevCache.Unlock()
	if winDevCache.path == path && time.Since(winDevCache.at) < 10*time.Second {
		return winDevCache.dev, true
	}
	dev := ""
	if _, vol, ok := volumeOf(path); ok {
		if out, ok := ioctl(vol, ioctlStorageGetDeviceNumber, nil, 12); ok && len(out) >= 8 {
			dev = "pd" + strconv.FormatUint(uint64(binary.LittleEndian.Uint32(out[4:])), 10)
		}
	}
	winDevCache.path, winDevCache.dev, winDevCache.at = path, dev, time.Now()
	return dev, true
}

// osDescribeDrive fills in what Windows tells about the drive holding path.
func osDescribeDrive(path string, d *driveReport) bool {
	root, _, ok := volumeOf(path)
	if !ok {
		return true // nothing more to learn, but don't fall back to /proc
	}
	var fsName [64]uint16
	var flags uint32
	if r, _, _ := procGetVolumeInformation.Call(uintptr(unsafe.Pointer(utf16(root))), 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&fsName[0])), uintptr(len(fsName))); r != 0 {
		d.FS = syscall.UTF16ToString(fsName[:])
		d.ReadOnly = flags&fileReadOnlyVolume != 0
	}
	if t, _, _ := procGetDriveType.Call(uintptr(unsafe.Pointer(utf16(root)))); t == driveRemovable {
		d.Removable = true
	}
	dev, _ := osDriveDev(path)
	if dev == "" {
		return true
	}
	d.Device = dev
	pd := physicalDrive(dev)
	query := func(property uint32) ([]byte, bool) {
		in := make([]byte, 12) // STORAGE_PROPERTY_QUERY: property, standard query
		binary.LittleEndian.PutUint32(in[0:], property)
		return ioctl(pd, ioctlStorageQueryProperty, in, 1024)
	}
	if desc, ok := query(0); ok && len(desc) >= 32 { // STORAGE_DEVICE_DESCRIPTOR
		str := func(off uint32) string {
			if off == 0 || int(off) >= len(desc) {
				return ""
			}
			end := int(off)
			for end < len(desc) && desc[end] != 0 {
				end++
			}
			return strings.TrimSpace(string(desc[off:end]))
		}
		vendor, product := str(binary.LittleEndian.Uint32(desc[12:])), str(binary.LittleEndian.Uint32(desc[16:]))
		d.Model = strings.TrimSpace(strings.TrimSpace(vendor + " " + product))
		if desc[10] != 0 {
			d.Removable = true
		}
		switch binary.LittleEndian.Uint32(desc[28:]) {
		case busUSB:
			d.USB = true
		case busNVMe:
			d.Kind = "NVMe SSD"
		case busSD, busMMC:
			d.Kind = "Memory card"
		}
	}
	if d.Kind == "" {
		if seek, ok := query(7); ok && len(seek) >= 9 { // DEVICE_SEEK_PENALTY_DESCRIPTOR
			if seek[8] != 0 {
				d.Kind = "HDD"
			} else {
				d.Kind = "SSD"
			}
		}
	}
	return true
}

// osDiskStat reads the disk's I/O counters: bytes read and written, and time spent busy.
func osDiskStat(dev string) (diskStat, bool) {
	if !strings.HasPrefix(dev, "pd") {
		return diskStat{}, false
	}
	out, ok := ioctl(physicalDrive(dev), ioctlDiskPerformance, nil, 128)
	if !ok || len(out) < 64 { // DISK_PERFORMANCE
		return diskStat{}, false
	}
	read, written := binary.LittleEndian.Uint64(out[0:]), binary.LittleEndian.Uint64(out[8:])
	idle, now := binary.LittleEndian.Uint64(out[32:]), binary.LittleEndian.Uint64(out[56:])
	var busyMs uint64
	if now > idle {
		busyMs = (now - idle) / 10000 // 100 ns units; grows only while the disk is busy
	}
	return diskStat{rSect: read / 512, wSect: written / 512, ioMs: busyMs}, true
}

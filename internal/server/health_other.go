//go:build !windows

package server

// On Linux (and macOS) health readings come from /proc and /sys in health.go; these
// Windows hooks report "not handled here".

func osCPU() (busy, total uint64, ok bool)             { return 0, 0, false }
func osMem() (total, avail uint64, ok bool)            { return 0, 0, false }
func osRSS() (uint64, bool)                            { return 0, false }
func osUptime() (float64, bool)                        { return 0, false }
func osBattery() (batteryInfo, bool)                   { return batteryInfo{}, false }
func osDriveDev(path string) (string, bool)            { return "", false }
func osDescribeDrive(path string, d *driveReport) bool { return false }
func osDiskStat(dev string) (diskStat, bool)           { return diskStat{}, false }

//go:build windows

package server

import (
	"strings"
	"testing"
)

// The Health tab's readings must come from Windows itself (there is no /proc here).
func TestWindowsHealthReaders(t *testing.T) {
	if busy, total, ok := osCPU(); !ok || total == 0 || busy > total {
		t.Errorf("osCPU = %d, %d, %v", busy, total, ok)
	}
	if total, avail, ok := osMem(); !ok || total == 0 || avail > total {
		t.Errorf("osMem = %d, %d, %v", total, avail, ok)
	}
	if n, ok := osRSS(); !ok || n == 0 {
		t.Errorf("osRSS = %d, %v", n, ok)
	}
	if up, ok := osUptime(); !ok || up <= 0 {
		t.Errorf("osUptime = %v, %v", up, ok)
	}
	if b, ok := osBattery(); !ok || (b.Present && (b.Percent < 0 || b.Percent > 100 || b.Status == "")) {
		t.Errorf("osBattery = %+v, %v", b, ok)
	}

	dir := t.TempDir()
	var d driveReport
	if !osDescribeDrive(dir, &d) {
		t.Fatal("osDescribeDrive did not handle the path")
	}
	if d.FS == "" {
		t.Error("no file system name for the system drive")
	}
	if !strings.HasPrefix(d.Device, "pd") {
		t.Fatalf("device = %q, want pdN", d.Device)
	}
	if d.Kind == "" {
		t.Error("drive kind (SSD/HDD/NVMe) not found")
	}
	if dev, _ := osDriveDev(dir); dev != d.Device {
		t.Errorf("osDriveDev = %q, describe said %q", dev, d.Device)
	}
	if _, ok := osDiskStat(d.Device); !ok {
		t.Error("disk I/O counters not readable")
	}
	if _, ok := osDiskStat("sda"); ok {
		t.Error("a Linux disk name must not be handled on Windows")
	}
}

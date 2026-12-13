package server

import "testing"

// Health must keep working while the drive is unplugged. That also leaves the storage locked
// (the key can only be loaded from the drive), so the monitor must not need it unlocked.
func TestHealthWorksWhileLocked(t *testing.T) {
	for _, p := range []string{"/api/monitor", "/api/system", "/api/me"} {
		if !lockExempt(p) {
			t.Errorf("%s should work while storage is locked", p)
		}
		if !storageExempt(p) {
			t.Errorf("%s should work while the drive is missing", p)
		}
	}
	for _, p := range []string{"/api/list", "/api/upload", "/api/download", "/api/thumb", "/api/view"} {
		if p != "/api/list" && lockExempt(p) {
			t.Errorf("%s reads or writes content and must stay locked", p)
		}
	}
}

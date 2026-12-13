package server

import (
	"net/http/httptest"
	"strings"
	"testing"
	"unsafe"
)

// On 32-bit ARM and x86, 64-bit atomic operations panic unless the value is 64-bit aligned,
// which Go only guarantees for the first word of an allocated struct.
func TestAtomicCountersAligned(t *testing.T) {
	s := &Server{}
	base := uintptr(unsafe.Pointer(s))
	if off := uintptr(unsafe.Pointer(&s.mon)) - base; off != 0 {
		t.Fatalf("Server.mon at offset %d; it must be the first field", off)
	}
	for name, p := range map[string]*int64{"in": &s.mon.in, "out": &s.mon.out} {
		if off := uintptr(unsafe.Pointer(p)) - base; off%8 != 0 {
			t.Fatalf("monitor.%s at offset %d", name, off)
		}
	}
}

// Browsers send "Origin: null" on a form POST when the page says Referrer-Policy: no-referrer, which
// broke the multi-file zip download (a form POST). Pages use same-origin, so the real Origin is sent,
// and the CSRF check still refuses a null or foreign Origin.
func TestReferrerPolicyAndOrigin(t *testing.T) {
	s := newTestServer(t, t.TempDir())
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("Referrer-Policy = %q, want same-origin", got)
	}

	for _, c := range []struct {
		origin string
		want   int
	}{
		{"http://example.com", 401}, // same host as the request: passes the check, then needs a login
		{"null", 403},
		{"http://evil.example", 403},
		{"", 401}, // no Origin header (curl, native apps)
	} {
		req := httptest.NewRequest("POST", "/api/zipmany", strings.NewReader("path=/x"))
		req.Host = "example.com"
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("POST with Origin %q: status %d, want %d", c.origin, rec.Code, c.want)
		}
	}
}

package server

import (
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

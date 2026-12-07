package server

import "testing"

// Free and total space must be readable on every OS: the health tab, settings and the
// free-space reserve on uploads depend on them.
func TestDiskSpace(t *testing.T) {
	dir := t.TempDir()
	free, ok := diskFree(dir)
	if !ok || free == 0 {
		t.Fatalf("diskFree(%q) = %d, %v", dir, free, ok)
	}
	total, ok := diskTotal(dir)
	if !ok || total < free {
		t.Fatalf("diskTotal(%q) = %d, %v (free %d)", dir, total, ok, free)
	}
	if _, ok := diskFree(dir + "/does/not/exist"); ok {
		t.Fatal("diskFree on a missing path should fail")
	}
}

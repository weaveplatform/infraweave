package resources

import (
	"path/filepath"
	"runtime"
	"testing"
)

// TestUnitThisHostsResources reads the machine the test runs on, which has
// some of each on Linux and reports none elsewhere.
func TestUnitThisHostsResources(t *testing.T) {
	got, err := New(t.TempDir()).Read()
	if runtime.GOOS != "linux" {
		if got != nil || err != nil {
			t.Errorf("read %+v, %v on %s", got, err, runtime.GOOS)
		}
		return
	}
	if err != nil || got.MemoryTotalBytes <= 0 || got.DiskTotalBytes <= 0 || got.DiskUsedBytes > got.DiskTotalBytes ||
		got.MemoryUsedBytes > got.MemoryTotalBytes || got.CpuUtilization < 0 || got.CpuUtilization > 1 {
		t.Errorf("read %+v, %v", got, err)
	}
	if got, err := New(filepath.Join(t.TempDir(), "missing")).Read(); err == nil || got != nil {
		t.Errorf("a missing directory: read %+v, %v", got, err)
	}
}

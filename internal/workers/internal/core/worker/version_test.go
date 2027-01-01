package worker_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/workers/internal/core/worker"
)

func TestUnitVersionStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		server, launcher string
		want             worker.VersionStatus
	}{
		{"v1.4.2", "1.4.0", worker.VersionCurrent},
		{"v1.4.2", "v1.4.9", worker.VersionCurrent},
		{"1.4.2", "1.5.0", worker.VersionCurrent},
		{"1.4.2", "2.0.0", worker.VersionCurrent},
		{"1.4.2", "1.3.9", worker.VersionBehind},
		{"1.10.0", "1.9.4", worker.VersionBehind},
		{"1.4.2", "1.2.9", worker.VersionUnsupported},
		{"2.0.0", "1.9.0", worker.VersionUnsupported},
		{"1.4.2", "devel", worker.VersionUnsupported},
		{"1.4.2", "", worker.VersionUnsupported},
		{"devel", "0.0.1", worker.VersionCurrent},
		{"devel", "devel", worker.VersionCurrent},
	} {
		if got := worker.ParseRelease(tc.server).Status(tc.launcher); got != tc.want {
			t.Errorf("a %q launcher of a %q server is %s, want %s", tc.launcher, tc.server, got, tc.want)
		}
	}
}

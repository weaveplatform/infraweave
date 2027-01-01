package resources

import (
	"errors"
	"io/fs"
	"maps"
	"testing"
	"testing/fstest"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
)

// host is a host of four CPUs that has been busy for 100 of 1000 ticks, and
// uses 6 GiB of 8 GiB.
var host = map[string]string{
	"proc/self/cgroup": "0::/launcher.service\n",
	"proc/stat":        "cpu  60 0 30 800 100 5 5 0 0 0\ncpu0 1 1 1 1\n",
	"proc/meminfo":     "MemTotal:        8388608 kB\nMemFree:          100 kB\nMemAvailable:    2097152 kB\n",
}

// limited is host with a launcher whose cgroup may use half a CPU and 1 GiB,
// 100 MiB of its use being file pages the kernel can drop.
var limited = with(host, map[string]string{
	"sys/fs/cgroup/launcher.service/cpu.max":        "50000 100000\n",
	"sys/fs/cgroup/launcher.service/cpu.stat":       "usage_usec 1000000\nuser_usec 1\n",
	"sys/fs/cgroup/launcher.service/memory.max":     "1073741824\n",
	"sys/fs/cgroup/launcher.service/memory.current": "209715200\n",
	"sys/fs/cgroup/launcher.service/memory.stat":    "anon 1\ninactive_file 104857600\n",
})

func with(base, more map[string]string) map[string]string {
	out := maps.Clone(base)
	maps.Copy(out, more)
	return out
}

func TestUnitResourceReader(t *testing.T) {
	const mib = 1 << 20
	for name, tc := range map[string]struct {
		before, after map[string]string
		want          wire.Resources
	}{
		"a host": {
			before: host,
			after:  with(host, map[string]string{"proc/stat": "cpu  90 0 40 850 105 10 5 0 0 0\n"}),
			want:   wire.Resources{CpuUtilization: 0.45, MemoryUsedBytes: 6144 * mib, MemoryTotalBytes: 8192 * mib},
		},
		"a cgroup with limits": {
			before: limited,
			after:  with(limited, map[string]string{"sys/fs/cgroup/launcher.service/cpu.stat": "usage_usec 2250000\n"}),
			want:   wire.Resources{CpuUtilization: 0.25, MemoryUsedBytes: 100 * mib, MemoryTotalBytes: 1024 * mib},
		},
		"a cgroup that used more than its share in a burst": {
			before: limited,
			after:  with(limited, map[string]string{"sys/fs/cgroup/launcher.service/cpu.stat": "usage_usec 9000000\n"}),
			want:   wire.Resources{CpuUtilization: 1, MemoryUsedBytes: 100 * mib, MemoryTotalBytes: 1024 * mib},
		},
		"a cgroup without limits": {
			before: with(limited, map[string]string{
				"sys/fs/cgroup/launcher.service/cpu.max": "max 100000\n", "sys/fs/cgroup/launcher.service/memory.max": "max\n",
			}),
			after: with(limited, map[string]string{
				"sys/fs/cgroup/launcher.service/cpu.max": "max 100000\n", "sys/fs/cgroup/launcher.service/memory.max": "max\n",
				"proc/stat": "cpu  90 0 40 850 105 10 5 0 0 0\n",
			}),
			want: wire.Resources{CpuUtilization: 0.45, MemoryUsedBytes: 6144 * mib, MemoryTotalBytes: 8192 * mib},
		},
		"no time passed": {
			before: host, after: host,
			want: wire.Resources{MemoryUsedBytes: 6144 * mib, MemoryTotalBytes: 8192 * mib},
		},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Unix(1000, 0)
			r := &Reader{dir: "/cache", now: func() time.Time { return now }, disk: func(dir string) (int64, int64, error) {
				if dir != "/cache" {
					t.Errorf("the disk of %s", dir)
				}
				return 3, 7, nil
			}}
			r.files = files(tc.before)
			if _, err := r.Read(); err != nil {
				t.Fatal(err)
			}
			now, r.files = now.Add(10*time.Second), files(tc.after)
			tc.want.DiskUsedBytes, tc.want.DiskTotalBytes = 3, 7
			got, err := r.Read()
			if err != nil || got == nil || *got != tc.want {
				t.Errorf("read %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestUnitAFigureThatCannotBeReadGivesNone(t *testing.T) {
	disk := func(string) (int64, int64, error) { return 1, 2, nil }
	for name, broken := range map[string]map[string]string{
		"no stat":          {"proc/meminfo": host["proc/meminfo"]},
		"no meminfo":       {"proc/stat": host["proc/stat"]},
		"a stat of words":  with(host, map[string]string{"proc/stat": "cpu a b c d e\n"}),
		"a short stat":     with(host, map[string]string{"proc/stat": "cpu 1\n"}),
		"an empty meminfo": with(host, map[string]string{"proc/meminfo": "\n"}),
		"a limit of words": with(limited, map[string]string{"sys/fs/cgroup/launcher.service/memory.max": "lots\n"}),
		"a quota of words": with(limited, map[string]string{"sys/fs/cgroup/launcher.service/cpu.max": "half\n"}),
		"a limit without its use": with(host, map[string]string{
			"sys/fs/cgroup/launcher.service/memory.max": "1\n",
		}),
		"a quota without its use": with(host, map[string]string{
			"sys/fs/cgroup/launcher.service/cpu.max": "1 1\n",
		}),
	} {
		r := &Reader{now: time.Now, disk: disk, files: files(broken)}
		if got, err := r.Read(); err == nil || got != nil {
			t.Errorf("%s: read %+v, %v", name, got, err)
		}
	}
	gone := errors.New("gone") //nolint:err113 // told once
	r := &Reader{now: time.Now, files: files(host), disk: func(string) (int64, int64, error) { return 0, 0, gone }}
	if got, err := r.Read(); !errors.Is(err, gone) || got != nil {
		t.Errorf("no disk: read %+v, %v", got, err)
	}
}

func files(content map[string]string) fs.FS {
	out := fstest.MapFS{}
	for name, data := range content {
		out[name] = &fstest.MapFile{Data: []byte(data)}
	}
	return out
}

package resources

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
)

// errFormat reports a kernel file that does not hold what it documents.
var errFormat = errors.New("unexpected content")

// Reader reads the host's figures. One goroutine at a time may use it: each
// CPU figure is the share used since the read before.
type Reader struct {
	// files is the root file system, nil where the figures are not read.
	files fs.FS
	dir   string
	now   func() time.Time
	// disk answers the bytes used and held by the file system of a
	// directory.
	disk func(dir string) (used, total int64, err error)
	last cpu
}

// cpu is a reading of the CPU counters, which only grow.
type cpu struct {
	// cores is how many CPUs the cgroup's quota allows, 0 without one.
	cores float64
	// used is CPU time in the counter's own unit: microseconds for a cgroup,
	// clock ticks for the host, whose total counts the idle time too.
	used, total float64
	at          time.Time
}

// New is a reader whose disk is the file system that holds dir.
func New(dir string) *Reader {
	r := &Reader{files: root(), dir: dir, now: time.Now, disk: disk}
	if r.files != nil {
		// A failure shows again, and is told, at the first read.
		r.last, _ = r.cpu(r.group())
	}
	return r
}

// Read answers the figures, or nil on an operating system other than Linux.
// It answers none when any of them cannot be read.
func (r *Reader) Read() (*wire.Resources, error) {
	if r.files == nil {
		return nil, nil //nolint:nilnil // no figures is an answer
	}
	group := r.group()
	current, err := r.cpu(group)
	if err != nil {
		return nil, err
	}
	out := wire.Resources{CpuUtilization: current.since(r.last)}
	r.last = current
	if out.MemoryUsedBytes, out.MemoryTotalBytes, err = r.memory(group); err != nil {
		return nil, err
	}
	if out.DiskUsedBytes, out.DiskTotalBytes, err = r.disk(r.dir); err != nil {
		return nil, fmt.Errorf("read the disk of %s: %w", r.dir, err)
	}
	return &out, nil
}

// since is the share of the CPU time available after before that was used:
// 0 when there is nothing to compare, as when the quota came or went.
func (c cpu) since(before cpu) float64 {
	if before.at.IsZero() || (c.cores == 0) != (before.cores == 0) {
		return 0
	}
	available := c.total - before.total
	if c.cores > 0 {
		available = float64(c.at.Sub(before.at).Microseconds()) * c.cores
	}
	if available <= 0 {
		return 0
	}
	// A cgroup may pass its quota in a burst.
	return min(max((c.used-before.used)/available, 0), 1)
}

// group is the directory of the launcher's own cgroup. In a container it is
// the root of what the container sees.
func (r *Reader) group() string {
	const mount = "sys/fs/cgroup"
	own, err := fs.ReadFile(r.files, "proc/self/cgroup")
	if err != nil {
		return mount
	}
	for line := range strings.Lines(string(own)) {
		if at, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return path.Join(mount, path.Clean("/"+at))
		}
	}
	return mount
}

// limit reads a cgroup's limit file, whose first word is max for none.
// Without the file there is no limit: the root group has none, and nor does a
// host of cgroup version 1.
func (r *Reader) limit(file string) (words []string, err error) {
	data, err := fs.ReadFile(r.files, file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the limit: %w", err)
	}
	words = strings.Fields(string(data))
	if len(words) > 0 && words[0] == "max" {
		return nil, nil
	}
	return words, nil
}

func (r *Reader) cpu(group string) (cpu, error) {
	out := cpu{at: r.now()}
	file := path.Join(group, "cpu.max")
	quota, err := r.limit(file)
	if err != nil {
		return cpu{}, err
	}
	if quota != nil {
		n, err := numbers(file, quota)
		if err != nil || len(n) != 2 || n[0] <= 0 || n[1] <= 0 {
			return cpu{}, fmt.Errorf("%w in %s: %q", errFormat, file, quota)
		}
		used, err := r.value(path.Join(group, "cpu.stat"), "usage_usec")
		if err != nil {
			return cpu{}, err
		}
		out.cores, out.used = float64(n[0])/float64(n[1]), float64(used)
		return out, nil
	}
	const stat = "proc/stat"
	words, err := r.line(stat, "cpu")
	if err != nil {
		return cpu{}, err
	}
	// user, nice, system, idle, iowait, irq, softirq and steal; the guest
	// times after them are counted in user and nice already.
	ticks, err := numbers(stat, words[:min(len(words), 8)])
	if err != nil {
		return cpu{}, err
	}
	if len(ticks) < 5 {
		return cpu{}, fmt.Errorf("%w in %s: %q", errFormat, stat, words)
	}
	for i, n := range ticks {
		out.total += float64(n)
		if i != 3 && i != 4 {
			out.used += float64(n)
		}
	}
	return out, nil
}

func (r *Reader) memory(group string) (used, total int64, err error) {
	file := path.Join(group, "memory.max")
	limit, err := r.limit(file)
	if err != nil {
		return 0, 0, err
	}
	if limit == nil {
		const meminfo, kib = "proc/meminfo", 1024
		total, err = r.value(meminfo, "MemTotal:")
		if err != nil {
			return 0, 0, err
		}
		available, err := r.value(meminfo, "MemAvailable:")
		if err != nil {
			return 0, 0, err
		}
		return max(total-available, 0) * kib, total * kib, nil
	}
	n, err := numbers(file, limit)
	if err != nil || len(n) != 1 {
		return 0, 0, fmt.Errorf("%w in %s: %q", errFormat, file, limit)
	}
	current := path.Join(group, "memory.current")
	data, err := fs.ReadFile(r.files, current)
	if err != nil {
		return 0, 0, fmt.Errorf("read the memory: %w", err)
	}
	held, err := numbers(current, strings.Fields(string(data)))
	if err != nil || len(held) != 1 {
		return 0, 0, fmt.Errorf("%w in %s: %q", errFormat, current, data)
	}
	// The kernel drops inactive file pages before it runs out of memory.
	cached, err := r.value(path.Join(group, "memory.stat"), "inactive_file")
	if err != nil {
		return 0, 0, err
	}
	return min(max(held[0]-cached, 0), n[0]), n[0], nil
}

// line answers the words after key on the line of file that key begins.
func (r *Reader) line(file, key string) ([]string, error) {
	f, err := r.files.Open(file)
	if err != nil {
		return nil, fmt.Errorf("read the host's figures: %w", err)
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if words := strings.Fields(s.Text()); len(words) > 1 && words[0] == key {
			return words[1:], nil
		}
	}
	return nil, errors.Join(fmt.Errorf("%w: %s has no %s", errFormat, file, key), s.Err())
}

// value is the number after key.
func (r *Reader) value(file, key string) (int64, error) {
	words, err := r.line(file, key)
	if err != nil {
		return 0, err
	}
	n, err := numbers(file, words[:1])
	if err != nil {
		return 0, err
	}
	return n[0], nil
}

func numbers(file string, words []string) ([]int64, error) {
	out := make([]int64, len(words))
	for i, w := range words {
		n, err := strconv.ParseInt(w, 10, 64)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("%w in %s: %q", errFormat, file, w)
		}
		out[i] = n
	}
	return out, nil
}

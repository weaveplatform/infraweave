package coverflush

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
)

// The prefixes of the files a -cover binary writes to GOCOVERDIR. Go
// writes each under a temporary name that begins "tmp." and renames it
// when it is complete, so a name with one of these prefixes is a whole
// file.
const (
	MetaPrefix     = "covmeta."
	CountersPrefix = "covcounters."
)

// The defaults of the commands' waits: how long upload waits for the
// counters after SIGTERM, and how long archive waits for the signalled
// process to write them. The server's own shutdown takes up to its
// ready delay and timeout, 5 and 30 seconds by default.
const (
	DefaultUploadWait  = 20 * time.Second
	DefaultArchiveWait = 30 * time.Second
)

// uploadBound bounds the uploads that follow the wait, so a store that
// never answers ends the sidecar before its stop timeout does.
const uploadBound = 30 * time.Second

// poll is the interval between two looks at the coverage directory.
const poll = 100 * time.Millisecond

var (
	// ErrCoverage is returned for coverage that cannot be found, uploaded
	// or archived.
	ErrCoverage = errors.New("coverflush")
	// ErrSettings is returned for settings a command cannot run with.
	ErrSettings = errors.New("coverflush settings")
)

// The object store drivers upload writes through.
const (
	DriverS3        = "s3"
	DriverGCS       = "gcs"
	DriverAzureBlob = "azureblob"
)

// UploadSettings are upload's settings; the keys are its flags.
type UploadSettings struct {
	// Dir is the GOCOVERDIR the server writes to.
	Dir string `mapstructure:"dir"`
	// Driver is s3, gcs or azureblob; Bucket the bucket, or the Blob
	// Storage container; Region the S3 bucket's region; AccountURL the
	// Blob Storage account's URL.
	Driver     string `mapstructure:"driver"`
	Bucket     string `mapstructure:"bucket"`
	Region     string `mapstructure:"region"`
	AccountURL string `mapstructure:"account-url"`
	// Prefix is the key prefix every object goes under, before the host
	// name.
	Prefix string `mapstructure:"prefix"`
	// Wait is how long upload waits for a counters file after SIGTERM.
	Wait time.Duration `mapstructure:"wait"`
}

// check refuses settings that name no directory, prefix or bucket, an
// unknown driver, an azureblob driver without its account URL and a
// negative wait.
func (s UploadSettings) check() error {
	var problems []string
	if s.Dir == "" || s.Prefix == "" || s.Bucket == "" {
		problems = append(problems, "--dir, --prefix and --bucket need a value")
	}
	switch s.Driver {
	case DriverS3, DriverGCS:
	case DriverAzureBlob:
		if s.AccountURL == "" {
			problems = append(problems, "--driver azureblob needs --account-url")
		}
	default:
		problems = append(problems, fmt.Sprintf("--driver %q is none of %s, %s and %s", s.Driver, DriverS3, DriverGCS, DriverAzureBlob))
	}
	if s.Wait < 0 {
		problems = append(problems, "--wait must not be negative")
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", ErrSettings, strings.Join(problems, "; "))
	}
	return nil
}

// Upload waits until term is closed, by the SIGTERM the server's runtime
// sends both containers, then until a counters file is in s.Dir or s.Wait
// passes, and uploads every meta and counters file to
// <s.Prefix>/<host>/<file name> in b. It never deletes, from the
// directory or the bucket. It fails when the directory holds no meta
// file, which a -cover binary writes as it starts, and when any upload
// fails; one that waited in vain still uploads the meta file and reports
// the missing counters on log. ctx bounds the uploads, so it must outlive
// term.
func Upload(ctx context.Context, term <-chan struct{}, s UploadSettings, b objectstore.Bucket, host string, log io.Writer) error {
	select {
	case <-term:
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrCoverage, ctx.Err())
	}
	if !waitFor(ctx, s.Wait, func() bool { return len(matching(s.Dir, CountersPrefix, nil)) > 0 }) {
		_, _ = fmt.Fprintf(log, "coverflush: no %s* file in %s after %s; the server did not exit cleanly\n", CountersPrefix, s.Dir, s.Wait)
	}
	meta := matching(s.Dir, MetaPrefix, nil)
	if len(meta) == 0 {
		return fmt.Errorf("%w: %s holds no %s* file: the binary is no -cover build or writes elsewhere", ErrCoverage, s.Dir, MetaPrefix)
	}
	ctx, cancel := context.WithTimeout(ctx, uploadBound)
	defer cancel()
	var errs []error
	files := slices.Concat(meta, matching(s.Dir, CountersPrefix, nil))
	for _, name := range files {
		errs = append(errs, put(ctx, b, filepath.Join(s.Dir, name), path.Join(s.Prefix, host, name)))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(log, "coverflush: uploaded %d files to %s/%s\n", len(files), s.Prefix, host)
	return nil
}

func put(ctx context.Context, b objectstore.Bucket, file, key string) error {
	f, err := os.Open(file) //nolint:gosec // a coverage file of the directory the caller names
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	if _, err := b.Put(ctx, key, f, info.Size()); err != nil {
		return fmt.Errorf("%w: upload %s: %w", ErrCoverage, key, err)
	}
	return nil
}

// Hold waits until term is done and returns: the container a Pod's
// coverage volume is shared from, which archive is run in.
func Hold(term context.Context) { <-term.Done() }

// ArchiveSettings are archive's settings; the keys are its flags.
type ArchiveSettings struct {
	// Dir is the GOCOVERDIR the signalled process writes to.
	Dir string `mapstructure:"dir"`
	// Process is the command name, as /proc/<pid>/comm holds it, of every
	// process to signal.
	Process string `mapstructure:"process"`
	// Wait is how long archive waits for a new counters file.
	Wait time.Duration `mapstructure:"wait"`
}

func (s ArchiveSettings) check() error {
	if s.Dir == "" || s.Process == "" || s.Wait < 0 {
		return fmt.Errorf("%w: --dir and --process need a value and --wait must not be negative", ErrSettings)
	}
	return nil
}

// Processes are the processes archive can see and signal: /proc's on
// Linux, which a Pod that shares its process namespace shows every
// container's processes in.
type Processes struct {
	// Proc is the proc file system's root.
	Proc string
	// Self is the archiving process's ID, never signalled.
	Self int
	// Signal sends SIGTERM to pid.
	Signal func(pid int) error
}

// LinuxProcesses are /proc and os.Process's SIGTERM.
func LinuxProcesses() Processes {
	return Processes{Proc: "/proc", Self: os.Getpid(), Signal: func(pid int) error {
		p, err := os.FindProcess(pid)
		if err != nil {
			return err //nolint:wrapcheck // archive names the process
		}
		return p.Signal(syscall.SIGTERM) //nolint:wrapcheck // archive names the process
	}}
}

// Archive sends SIGTERM to every process of ps whose command name is
// s.Process, other than ps.Self, waits until a counters file that was not
// in s.Dir when it started is there, and writes to w a tar of s.Dir's meta
// files and those new counters files. The counters already there were
// archived before, since the directory outlives the process the kubelet
// restarts. It fails when no process has the name, a signal fails, or no
// new counters file appears within s.Wait.
func Archive(ctx context.Context, s ArchiveSettings, ps Processes, w io.Writer) error {
	before := map[string]bool{}
	for _, name := range matching(s.Dir, CountersPrefix, nil) {
		before[name] = true
	}
	pids, err := named(ps, s.Process)
	if err != nil {
		return err
	}
	if len(pids) == 0 {
		return fmt.Errorf("%w: no process is named %s", ErrCoverage, s.Process)
	}
	for _, pid := range pids {
		if err := ps.Signal(pid); err != nil {
			return fmt.Errorf("%w: signal %s (%d): %w", ErrCoverage, s.Process, pid, err)
		}
	}
	fresh := func(name string) bool { return !before[name] }
	if !waitFor(ctx, s.Wait, func() bool { return len(matching(s.Dir, CountersPrefix, fresh)) > 0 }) {
		return fmt.Errorf("%w: %s wrote no new %s* file to %s within %s; it did not exit cleanly", ErrCoverage, s.Process, CountersPrefix, s.Dir, s.Wait)
	}
	tw := tar.NewWriter(w)
	for _, name := range append(matching(s.Dir, MetaPrefix, nil), matching(s.Dir, CountersPrefix, fresh)...) {
		if err := addFile(tw, s.Dir, name); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	return nil
}

// named are the IDs of ps's processes whose comm is process, but Self.
func named(ps Processes, process string) ([]int, error) {
	entries, err := os.ReadDir(ps.Proc)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == ps.Self {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(ps.Proc, e.Name(), "comm")) //nolint:gosec // /proc's own files
		if err != nil {
			// A process that exited since the listing has no comm.
			continue
		}
		if strings.TrimSuffix(string(comm), "\n") == process {
			out = append(out, pid)
		}
	}
	slices.Sort(out)
	return out, nil
}

func addFile(tw *tar.Writer, dir, name string) error {
	raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // a coverage file of the directory the caller names
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(raw)), Typeflag: tar.TypeReg}); err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	if _, err := tw.Write(raw); err != nil {
		return fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	return nil
}

// Extract writes each regular file of the tar r into dir, created when
// missing, refusing any entry that is not a meta or counters file named
// at the archive's top level: what archive writes and nothing else.
func Extract(r io.Reader, dir string) ([]string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCoverage, err)
	}
	tr := tar.NewReader(r)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names, nil
		}
		if err != nil {
			return names, fmt.Errorf("%w: the archive: %w", ErrCoverage, err)
		}
		if h.Typeflag != tar.TypeReg || !CoverageFile(h.Name) {
			return names, fmt.Errorf("%w: the archive holds %q, which is no coverage file", ErrCoverage, h.Name)
		}
		f, err := os.OpenFile(filepath.Join(dir, h.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // a checked base name below dir
		if err != nil {
			return names, fmt.Errorf("%w: %w", ErrCoverage, err)
		}
		_, err = io.Copy(f, io.LimitReader(tr, h.Size)) //nolint:gosec // the size the header declares
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return names, fmt.Errorf("%w: %w", ErrCoverage, err)
		}
		names = append(names, h.Name)
	}
}

// CoverageFile reports whether name is the base name of a meta or
// counters file, with no directory part.
func CoverageFile(name string) bool {
	return fs.ValidPath(name) && !strings.Contains(name, "/") && !strings.Contains(name, `\`) &&
		(strings.HasPrefix(name, MetaPrefix) || strings.HasPrefix(name, CountersPrefix))
}

// matching are the sorted names of dir's regular files that begin with
// prefix and that keep accepts; nil keeps every one.
func matching(dir, prefix string, keep func(string) bool) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(e.Name(), prefix) && (keep == nil || keep(e.Name())) {
			out = append(out, e.Name())
		}
	}
	return out
}

// waitFor polls done until it holds, wait passes or ctx ends, and
// reports whether it held.
func waitFor(ctx context.Context, wait time.Duration, done func() bool) bool {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		if done() {
			return true
		}
		select {
		case <-ctx.Done():
			return done()
		case <-deadline.C:
			return done()
		case <-tick.C:
		}
	}
}

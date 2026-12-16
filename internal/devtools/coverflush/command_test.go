package coverflush

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
)

// stopped is a Terminated seam whose context is done at once, as after
// SIGTERM.
func stopped(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	return ctx, cancel
}

func run(t *testing.T, seams Seams, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(t.Context(), args, &out, &errOut, seams)
	return code, out.String(), errOut.String()
}

func TestUnitTheUploadCommandUploadsUnderTheHostName(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, meta, "meta")
	write(t, dir, counters, "counters")
	b := newBucket()
	var opened UploadSettings
	seams := Seams{
		Open: func(_ context.Context, s UploadSettings) (objectstore.Bucket, error) {
			opened = s
			return b, nil
		},
		Hostname:   func() (string, error) { return "task-9", nil },
		Terminated: stopped,
	}
	t.Setenv(EnvPrefix+"_UPLOAD_REGION", "eu-west-1")
	code, _, errOut := run(t, seams, "upload", "--dir", dir, "--driver", "s3", "--bucket", "objects", "--prefix", "coverage", "--wait", "1s")
	if code != 0 {
		t.Fatalf("upload exited %d: %s", code, errOut)
	}
	if opened.Region != "eu-west-1" || opened.Bucket != "objects" || opened.Wait != time.Second {
		t.Errorf("opened %+v", opened)
	}
	if got := b.keys(); !slices.Equal(got, []string{"coverage/task-9/" + counters, "coverage/task-9/" + meta}) {
		t.Errorf("uploaded %v", got)
	}
}

func TestUnitTheCommandsRefuseBadSettings(t *testing.T) {
	never := Seams{
		Open: func(context.Context, UploadSettings) (objectstore.Bucket, error) {
			t.Error("opened a bucket for refused settings")
			return nil, errors.New("unreachable")
		},
		Terminated: stopped,
	}
	config := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(config, []byte("upload:\n  bukket: objects\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"no bucket":           {[]string{"upload", "--dir", "d", "--driver", "s3", "--prefix", "p"}, "--bucket need a value"},
		"an unknown driver":   {[]string{"upload", "--dir", "d", "--driver", "ftp", "--bucket", "b", "--prefix", "p"}, `"ftp" is none of`},
		"azure without a URL": {[]string{"upload", "--dir", "d", "--driver", "azureblob", "--bucket", "b", "--prefix", "p"}, "needs --account-url"},
		"a negative wait":     {[]string{"upload", "--dir", "d", "--driver", "gcs", "--bucket", "b", "--prefix", "p", "--wait", "-1s"}, "must not be negative"},
		"an unknown key":      {[]string{"upload", "--config", config}, "bukket"},
		"a missing config":    {[]string{"hold", "--config", filepath.Join(t.TempDir(), "absent.yaml")}, "read"},
		"archive without dir": {[]string{"archive", "--process", "infraweave"}, "--dir and --process"},
	} {
		t.Run(name, func(t *testing.T) {
			code, _, errOut := run(t, never, tt.args...)
			if code != 1 || !strings.Contains(errOut, "infraweave-coverflush:") || !strings.Contains(errOut, tt.want) {
				t.Errorf("exit %d, %q; want 1 naming %q", code, errOut, tt.want)
			}
		})
	}
}

func TestUnitTheUploadCommandReportsItsHostAndBucketFailures(t *testing.T) {
	args := []string{"upload", "--dir", t.TempDir(), "--driver", "s3", "--bucket", "b", "--prefix", "p"}
	noHost := Seams{Hostname: func() (string, error) { return "", errors.New("no host name") }, Terminated: stopped}
	if code, _, errOut := run(t, noHost, args...); code != 1 || !strings.Contains(errOut, "no host name") {
		t.Errorf("exit %d, %q", code, errOut)
	}
	noBucket := Seams{
		Open: func(context.Context, UploadSettings) (objectstore.Bucket, error) {
			return nil, errors.New("no credentials")
		},
		Hostname: func() (string, error) { return "h", nil }, Terminated: stopped,
	}
	if code, _, errOut := run(t, noBucket, args...); code != 1 || !strings.Contains(errOut, "open the bucket: no credentials") {
		t.Errorf("exit %d, %q", code, errOut)
	}
}

func TestUnitHoldReturnsOnceAskedToStop(t *testing.T) {
	if code, _, errOut := run(t, Seams{Terminated: stopped}, "hold"); code != 0 {
		t.Errorf("hold exited %d: %s", code, errOut)
	}
}

func TestUnitTheArchiveCommandWritesTheTarToStandardOutput(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, meta, "meta")
	seams := Seams{Processes: Processes{
		Proc: procs(t, map[int]string{3: "infraweave"}),
		Signal: func(int) error {
			write(t, dir, counters, "counters")
			return nil
		},
	}}
	code, out, errOut := run(t, seams, "archive", "--dir", dir, "--process", "infraweave")
	if code != 0 {
		t.Fatalf("archive exited %d: %s", code, errOut)
	}
	names, err := Extract(strings.NewReader(out), t.TempDir())
	if err != nil || !slices.Equal(names, []string{meta, counters}) {
		t.Errorf("archived %v, %v", names, err)
	}
}

func TestUnitOpenNamesEachDriver(t *testing.T) {
	if _, err := Open(t.Context(), UploadSettings{Driver: "ftp"}); !errors.Is(err, ErrSettings) {
		t.Errorf("open of ftp = %v", err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	if b, err := Open(t.Context(), UploadSettings{Driver: DriverS3, Bucket: "objects", Region: "eu-west-1"}); err != nil || b == nil {
		t.Errorf("open of s3 = %v, %v", b, err)
	}
	if b, err := Open(t.Context(), UploadSettings{Driver: DriverAzureBlob, Bucket: "objects", AccountURL: "https://account.blob.core.windows.net"}); err != nil || b == nil {
		t.Errorf("open of azureblob = %v, %v", b, err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "absent.json"))
	// A credentials file that does not exist fails the client at once.
	if _, err := Open(t.Context(), UploadSettings{Driver: DriverGCS, Bucket: "objects"}); err == nil || !strings.Contains(err.Error(), "gcs") {
		t.Errorf("open of gcs without its credentials file = %v", err)
	}
}

func TestUnitLinuxProcessesSignalThroughTheOperatingSystem(t *testing.T) {
	ps := LinuxProcesses()
	if ps.Proc != "/proc" || ps.Self != os.Getpid() {
		t.Errorf("LinuxProcesses = %+v", ps)
	}
	if err := ps.Signal(-1 << 30); err == nil {
		t.Error("a signal to no process succeeded")
	}
}

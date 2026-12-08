package deps

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestUnitKubernetesAPIKubeconfigNamesTheHostEndpoint(t *testing.T) {
	got, err := serving([]byte("clusters:\n- cluster:\n    server: https://127.0.0.1:6443\n"), "https://127.0.0.1:32768")
	if err != nil || string(got) != "clusters:\n- cluster:\n    server: https://127.0.0.1:32768\n" {
		t.Fatalf("serving = %q, %v", got, err)
	}
	for _, config := range []string{
		"", "server: https://10.0.0.1:6443\n",
		"server: https://127.0.0.1:6443\nserver: https://127.0.0.1:6443\n",
	} {
		if _, err := serving([]byte(config), "https://127.0.0.1:1"); !errors.Is(err, ErrKubernetesAPI) {
			t.Errorf("serving(%q) = %v, want ErrKubernetesAPI", config, err)
		}
	}
}

func TestUnitKubernetesAPITerminateWithoutContainer(t *testing.T) {
	var none *KubernetesAPI
	if err := none.Terminate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := (&KubernetesAPI{}).Terminate(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// stalledLogs is a container whose daemon has stopped answering: its Logs
// call or its stream's Read blocks until release closes, whatever the
// context says.
type stalledLogs struct {
	release  chan struct{}
	inStream bool
}

func (s stalledLogs) Logs(context.Context) (io.ReadCloser, error) {
	if !s.inStream {
		<-s.release
		return nil, errors.New("released")
	}
	return stalledStream{s.release}, nil
}

type stalledStream struct{ release chan struct{} }

func (s stalledStream) Read([]byte) (int, error) { <-s.release; return 0, io.EOF }
func (stalledStream) Close() error               { return nil }

func TestUnitKubernetesLogsGiveUpAfterTheirBound(t *testing.T) {
	const bound = 50 * time.Millisecond
	for name, inStream := range map[string]bool{"in the call": false, "in the stream": true} {
		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			start := time.Now()
			logs, err := readLogs(t.Context(), stalledLogs{release, inStream}, bound)
			if elapsed := time.Since(start); elapsed > 10*bound {
				t.Errorf("returned after %s, want about %s", elapsed, bound)
			}
			if logs != nil || !errors.Is(err, ErrKubernetesLogsTimeout) || !strings.Contains(err.Error(), "the read timed out") {
				t.Fatalf("readLogs = %q, %v; want the read timed out", logs, err)
			}
		})
	}
}

type fixedLogs struct {
	body string
	err  error
}

func (f fixedLogs) Logs(context.Context) (io.ReadCloser, error) {
	if f.err != nil {
		return nil, f.err
	}
	return io.NopCloser(strings.NewReader(f.body)), nil
}

type brokenStream struct{}

func (brokenStream) Logs(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(iotest.ErrReader(errors.New("stream broke"))), nil
}

func TestUnitKubernetesLogsReturnWhatTheStreamHolds(t *testing.T) {
	got, err := readLogs(t.Context(), fixedLogs{body: "line\n"}, time.Second)
	if err != nil || string(got) != "line\n" {
		t.Fatalf("readLogs = %q, %v", got, err)
	}
	if _, err := readLogs(t.Context(), fixedLogs{err: errors.New("no container")}, time.Second); err == nil || !strings.Contains(err.Error(), "no container") {
		t.Errorf("a failed call = %v", err)
	}
	if _, err := readLogs(t.Context(), brokenStream{}, time.Second); err == nil || !strings.Contains(err.Error(), "stream broke") {
		t.Errorf("a failed stream = %v", err)
	}
}

func TestUnitKubernetesLogsOfNoControlPlane(t *testing.T) {
	var none *KubernetesAPI
	if b, err := none.Logs(t.Context()); b != nil || err != nil {
		t.Fatalf("Logs = %q, %v", b, err)
	}
	if b, err := (&KubernetesAPI{}).Logs(t.Context()); b != nil || err != nil {
		t.Fatalf("Logs = %q, %v", b, err)
	}
}

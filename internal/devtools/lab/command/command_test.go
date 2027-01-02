package command

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func TestUnitExecStreamsAndCapturesOutput(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exit     string
		combined bool
		want     error
	}{
		{name: "separate streams", exit: "0"},
		{name: "one writer for both", exit: "0", combined: true},
		{name: "a failed command", exit: "3", want: &ExitError{Code: 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := helper(t, "print")
			s.Env = append(s.Env, "INFRAWEAVE_LAB_COMMAND_EXIT="+tc.exit)
			var stdout, stderr bytes.Buffer
			s.Stdout, s.Stderr = &stdout, &stderr
			if tc.combined {
				s.Stderr = &stdout
			}
			err := Run(t.Context(), Exec{}, s)
			if tc.want == nil && err != nil {
				t.Fatalf("Run = %v", err)
			}
			if tc.want != nil {
				var exit *ExitError
				if !errors.As(err, &exit) || exit.Code != 3 || !errors.Is(err, ErrExit) || err.Error() != "exit status 3" {
					t.Fatalf("Run = %v, want exit status 3", err)
				}
			}
			if tc.combined {
				if got := stdout.String(); got != "out\nerr\n" && got != "err\nout\n" {
					t.Errorf("combined output = %q", got)
				}
				return
			}
			if stdout.String() != "out\n" || stderr.String() != "err\n" {
				t.Errorf("stdout, stderr = %q, %q", stdout.String(), stderr.String())
			}
		})
	}
}

func TestUnitOutputEndsAFailureWithWhatTheCommandWroteToStandardError(t *testing.T) {
	for exit, want := range map[string]string{"0": "", "3": "exit status 3: err"} {
		s := helper(t, "print")
		s.Env = append(s.Env, "INFRAWEAVE_LAB_COMMAND_EXIT="+exit)
		out, err := Output(t.Context(), Exec{}, s)
		if string(out) != "out\n" || (want == "") != (err == nil) {
			t.Fatalf("exit %s: Output = %q, %v", exit, out, err)
		}
		if want == "" {
			continue
		}
		var failed *ExitError
		if err.Error() != want || !errors.As(err, &failed) || failed.Code != 3 {
			t.Errorf("exit %s: Output's error = %v, want %q as an *ExitError", exit, err, want)
		}
	}
}

func TestUnitExecGivesTheCommandItsStandardInput(t *testing.T) {
	s := helper(t, "echo")
	var stdout bytes.Buffer
	s.Stdin, s.Stdout = strings.NewReader(`{"kind":"Namespace"}`), &stdout
	if err := Run(t.Context(), Exec{}, s); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != `{"kind":"Namespace"}` {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestUnitExecWritesFilesAndDiscards(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "command.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	s := helper(t, "print")
	s.Stderr = log
	if err := Run(t.Context(), Exec{}, s); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, log.Name())
	if err != nil || string(raw) != "err\n" {
		t.Errorf("log = %q, %v", raw, err)
	}
}

func TestUnitExecTerminatesACommandPastItsBound(t *testing.T) {
	s := helper(t, "sleep")
	s.Label, s.Bound, s.Grace, s.KillGrace = "cluster apply", 500*time.Millisecond, 5*time.Second, 5*time.Second
	started := time.Now()
	err := Run(t.Context(), Exec{}, s)
	if !errors.Is(err, ErrBound) || !strings.Contains(err.Error(), "cluster apply timed out after 0.5 seconds") {
		t.Fatalf("Run = %v, want the bound named", err)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Errorf("Run returned after %s", elapsed)
	}
}

func TestUnitExecTerminatesACancelledCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	s := helper(t, "sleep")
	s.Stdout = w
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Exec{}, s); _ = w.Close() }()
	ready(t, r)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), filepath.Base(os.Args[0])) {
		t.Fatalf("Run = %v, want the cancellation", err)
	}
}

// failing is a writer that refuses every write, as a cancelled stream does.
type failing struct{}

var errStream = errors.New("cancelled test stream")

func (failing) Write([]byte) (int, error) { return 0, errStream }

func TestUnitCancelledStreamTerminatesItsCommand(t *testing.T) {
	s := helper(t, "sleep")
	s.Stdout, s.Grace = failing{}, 5*time.Second
	started := time.Now()
	err := Run(t.Context(), Exec{}, s)
	if !errors.Is(err, errStream) {
		t.Fatalf("Run = %v, want the stream's error", err)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Errorf("Run returned after %s", elapsed)
	}
}

func TestUnitRunRefusesWhatCannotStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Run(ctx, Exec{}, helper(t, "print")); !errors.Is(err, context.Canceled) {
		t.Errorf("Run after cancellation = %v", err)
	}
	missing := Spec{Path: filepath.Join(t.TempDir(), "missing")}
	if err := Run(t.Context(), Exec{}, missing); err == nil || !strings.Contains(err.Error(), "start missing") {
		t.Errorf("Run of a missing executable = %v", err)
	}
	if same(failing{}, nil) || same(func() writer { return writer{} }(), writer{}) {
		t.Error("an absent or uncomparable writer is the same as another")
	}
}

// writer is a writer of a type that cannot be compared.
type writer struct{ _ []byte }

func (writer) Write(b []byte) (int, error) { return len(b), nil }

// fake is a process whose end the test controls.
type fake struct {
	done       chan struct{}
	err        error
	terminate  error
	mu         sync.Mutex
	terminated []time.Duration
}

func newFake() *fake { return &fake{done: make(chan struct{})} }

func (f *fake) Done() <-chan struct{} { return f.done }
func (f *fake) Wait() error           { <-f.done; return f.err }
func (f *fake) Terminate(grace, kill time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminated = append(f.terminated, grace, kill)
	select {
	case <-f.done:
	default:
		close(f.done)
	}
	return f.terminate
}

// runner starts its process, or fails with err.
type runner struct {
	process Process
	err     error
	specs   []Spec
}

func (r *runner) Start(s Spec) (Process, error) {
	r.specs = append(r.specs, s)
	return r.process, r.err
}

func TestUnitHeartbeatReportsASilentLongRunningCommand(t *testing.T) {
	log := filepath.Join(t.TempDir(), "terraform.log")
	if err := os.WriteFile(log, []byte("module.workers.helm_release.workers: Still creating... [10s elapsed]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		var printed bytes.Buffer
		progress := evidence.NewProgress(&printed, nil)
		p := newFake()
		go func() { <-time.After(11 * time.Minute); close(p.done) }()
		s := Spec{Path: "terraform", Label: "deployment apply", Where: "azure", Progress: progress, ActivityLog: log}
		if err := Run(t.Context(), &runner{process: p}, s); err != nil {
			t.Fatal(err)
		}
		want := "[+00:05:00] azure    deployment apply still running after 5m00s (module.workers.helm_release.workers: still creating)\n" +
			"[+00:10:00] azure    deployment apply still running after 10m00s (module.workers.helm_release.workers: still creating)\n"
		if printed.String() != want {
			t.Errorf("printed %q, want %q", printed.String(), want)
		}

		stuck := newFake()
		printed.Reset()
		s.Bound, s.Heartbeat = 690*time.Second, time.Minute
		err := Run(t.Context(), &runner{process: stuck}, s)
		if !errors.Is(err, ErrBound) || !strings.Contains(err.Error(), "deployment apply timed out after 690 seconds") {
			t.Fatalf("Run = %v, want the bound", err)
		}
		if len(stuck.terminated) != 2 || stuck.terminated[0] != Grace || stuck.terminated[1] != KillGrace {
			t.Errorf("terminated with %v, want the default graces", stuck.terminated)
		}
		if n := strings.Count(printed.String(), "still running"); n != 11 {
			t.Errorf("%d heartbeat lines in %q, want 11", n, printed.String())
		}
	})
}

func TestUnitRunReportsWhatStoppedTheOutput(t *testing.T) {
	stopped := errors.New("disk full")
	p := newFake()
	p.err, p.terminate = stopped, ErrNotTerminated
	close(p.done)
	err := Run(t.Context(), &runner{process: p}, Spec{Path: "/bin/terraform"})
	if !errors.Is(err, stopped) || !errors.Is(err, ErrNotTerminated) || !strings.Contains(err.Error(), "terraform output") {
		t.Errorf("Run = %v", err)
	}
	if err := Run(t.Context(), &runner{err: stopped}, Spec{Path: "terraform"}); !errors.Is(err, stopped) {
		t.Errorf("Run of a runner that fails = %v", err)
	}
}

func TestUnitLastActivity(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, tc := range []struct {
		name, path, want string
	}{
		{name: "no log", path: "", want: ""},
		{name: "missing", path: filepath.Join(dir, "missing.log"), want: ""},
		{name: "a directory", path: dir, want: ""},
		{name: "no activity", path: write("quiet.log", "Initializing the backend...\n"), want: ""},
		{
			name: "the last activity",
			path: write("busy.log", "aws_eks_cluster.this: Creating...\n"+
				"module.vpc.aws_subnet.private[\"a\"]: Destroying... [id=subnet-1]\r\nPlan: 1 to add\n"),
			want: " (module.vpc.aws_subnet.private[\"a\"]: destroying)",
		},
		{
			name: "beyond the tail",
			path: write("long.log", "terraform_data.old: Modifying...\n"+strings.Repeat("x", activityTail)+"\n"),
			want: "",
		},
		{
			name: "within the tail",
			path: write("tail.log", strings.Repeat("x\n", 3000)+"data.aws_caller_identity.this: Reading...\n"),
			want: " (data.aws_caller_identity.this: reading)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := LastActivity(tc.path); got != tc.want {
				t.Errorf("LastActivity = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUnitProcessesStopTogetherAndRefuseNewCommands(t *testing.T) {
	synctest.Test(t, processesStopTogether)
}

func processesStopTogether(t *testing.T) {
	running, finished := newFake(), newFake()
	close(finished.done)
	r := &runner{process: running}
	ps := NewProcesses(r)
	s := Spec{Path: "terraform", Grace: time.Second, KillGrace: 2 * time.Second}
	if _, err := ps.Start(s); err != nil {
		t.Fatal(err)
	}
	r.process = finished
	if _, err := ps.Start(Spec{Path: "terraform"}); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	ps.mu.Lock()
	n := len(ps.active)
	ps.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d commands tracked, want the running one", n)
	}
	running.terminate = ErrNotTerminated
	if err := ps.Cancel(); !errors.Is(err, ErrNotTerminated) {
		t.Errorf("Cancel = %v", err)
	}
	if len(running.terminated) != 2 || running.terminated[0] != time.Second || running.terminated[1] != 2*time.Second {
		t.Errorf("terminated with %v, want the Spec's graces", running.terminated)
	}
	if len(finished.terminated) != 0 {
		t.Error("Cancel terminated a finished command")
	}
	if _, err := ps.Start(s); !errors.Is(err, ErrInterrupted) || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("Start after Cancel = %v", err)
	}
	failed := errors.New("no such file")
	if _, err := NewProcesses(&runner{err: failed}).Start(s); !errors.Is(err, failed) {
		t.Errorf("Start through a failing runner = %v", err)
	}
}

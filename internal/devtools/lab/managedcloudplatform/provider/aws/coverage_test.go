package aws_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

var (
	ecsCluster = arn("ecs", "cluster/iwlab-0123456789")
	ecsService = arn("ecs", "service/iwlab-0123456789/infraweave")
	taskA      = arn("ecs", "task/iwlab-0123456789/aaaa")
	taskB      = arn("ecs", "task/iwlab-0123456789/bbbb")
	bucket     = "iwlab-0123456789-210987654321-eu-west-1"
)

// coverageDeployment is an aws hosting deployment as the journal holds it.
func coverageDeployment(t *testing.T) provider.Deployment {
	t.Helper()
	platform, err := json.Marshal(map[string]any{"service": ecsService, "bucket": map[string]any{"name": bucket, "region": "eu-west-1"}})
	if err != nil {
		t.Fatal(err)
	}
	entry := func(kind, id string) json.RawMessage {
		raw, err := json.Marshal(map[string]any{"kind": kind, "id": id, "scope": "eu-west-1", "owned": true, "owner": "iw-lab-owner", "lifecycle": "run"})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	return provider.Deployment{
		Owner:       "iw-lab-owner",
		Identifiers: ids,
		Platform:    platform,
		Inventory: []json.RawMessage{
			entry("s3:bucket", "arn:aws:s3:::"+bucket),
			entry("ecs:cluster", ecsCluster),
			entry("ecs:service", ecsService),
			entry("ecs:service", arn("ecs", "service/iwlab-0123456789/dex")),
		},
	}
}

// ecs answers the aws CLI as an ECS service of two tasks and a bucket do:
// answer maps a call's verb and the rest of its arguments to its answer,
// whose count is how many times the verb was called with the same
// arguments before. It records every call.
type ecs struct {
	mu     sync.Mutex
	calls  []string
	counts map[string]int
	answer func(verb string, args []string, count int) (string, int)
}

func (e *ecs) Start(s command.Spec) (command.Process, error) {
	e.mu.Lock()
	line := strings.Join(s.Args, " ")
	e.calls = append(e.calls, line)
	if e.counts == nil {
		e.counts = map[string]int{}
	}
	count := e.counts[line]
	e.counts[line]++
	e.mu.Unlock()
	verb := s.Args[0] + " " + s.Args[1]
	out, code := e.answer(verb, s.Args, count)
	if s.Stdout != nil {
		_, _ = io.WriteString(s.Stdout, out)
	}
	return finished(code), nil
}

func (e *ecs) verbs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.calls))
	for _, c := range e.calls {
		f := strings.Fields(c)
		v := f[0] + " " + f[1]
		for i, a := range f {
			if a == "--task" || a == "--tasks" || a == "--key" {
				v += " " + filepath.Base(f[i+1])
			}
		}
		if f[0] == "s3" {
			v += " " + filepath.Base(f[2])
		}
		out = append(out, v)
	}
	return out
}

// finished is a command that has exited with code.
type finished int

func (finished) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func (f finished) Wait() error {
	if f != 0 {
		return &command.ExitError{Code: int(f)}
	}
	return nil
}

func (finished) Terminate(time.Duration, time.Duration) error { return nil }

func coverageAdapter(e *ecs) *aws.Provider {
	p := aws.New(provider.CLI{Commands: e}, "")
	p.SetPollInterval(time.Millisecond)
	return p
}

func task(status string, sidecarExit *int) string {
	raw, _ := json.Marshal(map[string]any{"tasks": []any{map[string]any{
		"lastStatus": status,
		"containers": []any{
			map[string]any{"name": "infraweave", "exitCode": 0},
			map[string]any{"name": "coverage", "exitCode": sidecarExit},
		},
	}}})
	return string(raw)
}

func service(running int) string {
	raw, _ := json.Marshal(map[string]any{"services": []any{map[string]any{
		"desiredCount": 2, "runningCount": running, "pendingCount": 0, "deployments": []any{map[string]any{}},
	}}})
	return string(raw)
}

func TestUnitFlushStopsEachTaskAndWaitsForTheService(t *testing.T) {
	zero := 0
	stable := 0
	e := &ecs{answer: func(verb string, args []string, count int) (string, int) {
		switch verb {
		case "ecs list-tasks":
			if !slices.Contains(args, "infraweave") || !slices.Contains(args, ecsCluster) || !slices.Contains(args, "RUNNING") {
				t.Errorf("list-tasks %v", args)
			}
			return `{"taskArns":["` + taskA + `","` + taskB + `"]}`, 0
		case "ecs stop-task":
			return `{"task":{}}`, 0
		case "ecs describe-tasks":
			if count == 0 {
				return task("DEPROVISIONING", nil), 0
			}
			return task("STOPPED", &zero), 0
		case "ecs describe-services":
			stable++
			if stable%2 == 1 {
				return service(1), 0
			}
			return service(2), 0
		}
		t.Errorf("unexpected aws %v", args)
		return "", 2
	}}
	if err := coverageAdapter(e).FlushCoverage(t.Context(), coverageDeployment(t)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ecs list-tasks",
		"ecs stop-task aaaa", "ecs describe-tasks aaaa", "ecs describe-tasks aaaa", "ecs describe-services", "ecs describe-services",
		"ecs stop-task bbbb", "ecs describe-tasks bbbb", "ecs describe-tasks bbbb", "ecs describe-services", "ecs describe-services",
	}
	if got := e.verbs(); !slices.Equal(got, want) {
		t.Errorf("aws ran\n%v\nwant\n%v", got, want)
	}
}

func TestUnitFlushIsWiredAndFailsWhatItCannotFlush(t *testing.T) {
	none := &ecs{answer: func(string, []string, int) (string, int) {
		t.Error("the zero Deployment reached the cloud")
		return "", 2
	}}
	if err := coverageAdapter(none).FlushCoverage(t.Context(), provider.Deployment{}); err != nil {
		t.Errorf("FlushCoverage of the zero Deployment = %v, want wired", err)
	}
	failed := 1
	for name, tc := range map[string]struct {
		deployment func(provider.Deployment) provider.Deployment
		answer     func(verb string, args []string, count int) (string, int)
		want       error
		text       string
	}{
		"no service": {
			deployment: func(d provider.Deployment) provider.Deployment {
				d.Platform = json.RawMessage(`{"bucket":{"name":"` + bucket + `"}}`)
				return d
			},
			want: aws.ErrCoverageDeployment,
		},
		"no platform output": {
			deployment: func(d provider.Deployment) provider.Deployment { d.Platform = nil; return d },
			want:       aws.ErrCoverageDeployment,
		},
		"no task": {
			answer: func(string, []string, int) (string, int) { return `{"taskArns":[]}`, 0 },
			want:   aws.ErrCoverageNoTask,
		},
		"a refused stop": {
			answer: func(verb string, _ []string, _ int) (string, int) {
				if verb == "ecs stop-task" {
					return "", 254
				}
				return `{"taskArns":["` + taskA + `"]}`, 0
			},
			want: provider.ErrUnavailable,
		},
		"a sidecar that failed": {
			answer: func(verb string, _ []string, _ int) (string, int) {
				switch verb {
				case "ecs describe-tasks":
					return task("STOPPED", &failed), 0
				case "ecs stop-task":
					return `{}`, 0
				}
				return `{"taskArns":["` + taskA + `"]}`, 0
			},
			want: aws.ErrCoverageLost,
		},
		"a sidecar that never ran": {
			answer: func(verb string, _ []string, _ int) (string, int) {
				switch verb {
				case "ecs describe-tasks":
					return task("STOPPED", nil), 0
				case "ecs stop-task":
					return `{}`, 0
				}
				return `{"taskArns":["` + taskA + `"]}`, 0
			},
			want: aws.ErrCoverageLost,
		},
		"a service that is gone": {
			answer: func(verb string, _ []string, _ int) (string, int) {
				zero := 0
				switch verb {
				case "ecs describe-tasks":
					return task("STOPPED", &zero), 0
				case "ecs describe-services":
					return `{"services":[]}`, 0
				case "ecs stop-task":
					return `{}`, 0
				}
				return `{"taskArns":["` + taskA + `"]}`, 0
			},
			want: provider.ErrUnavailable,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := coverageDeployment(t)
			if tc.deployment != nil {
				d = tc.deployment(d)
			}
			answer := tc.answer
			if answer == nil {
				answer = func(string, []string, int) (string, int) {
					t.Error("an incomplete deployment reached the cloud")
					return "", 2
				}
			}
			err := coverageAdapter(&ecs{answer: answer}).FlushCoverage(t.Context(), d)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) || !strings.Contains(err.Error(), tc.text) {
				t.Errorf("FlushCoverage = %v; want %v %q", err, tc.want, tc.text)
			}
		})
	}
}

func TestUnitFetchDownloadsAndDeletesEveryCoverageObject(t *testing.T) {
	objects := map[string]string{
		"coverage/ip-10-0-1-17.eu-west-1.compute.internal/covmeta.f2665e63":         "meta",
		"coverage/ip-10-0-1-17.eu-west-1.compute.internal/covcounters.f2665e63.1.2": "counters a",
		"coverage/ip-10-0-2-31.eu-west-1.compute.internal/covcounters.f2665e63.1.3": "counters b",
	}
	e := &ecs{answer: func(verb string, args []string, _ int) (string, int) {
		switch verb {
		case "s3api list-objects-v2":
			if !slices.Contains(args, bucket) || !slices.Contains(args, "coverage/") {
				t.Errorf("list-objects-v2 %v", args)
			}
			contents := make([]map[string]string, 0, len(objects))
			for _, k := range slices.Sorted(maps.Keys(objects)) {
				contents = append(contents, map[string]string{"Key": k})
			}
			raw, _ := json.Marshal(map[string]any{"Contents": contents})
			return string(raw), 0
		case "s3 cp":
			key := strings.TrimPrefix(args[2], "s3://"+bucket+"/")
			if args[3] != "-" {
				t.Errorf("s3 cp %v writes no standard output", args)
			}
			return objects[key], 0
		case "s3api delete-object":
			return "", 0
		}
		t.Errorf("unexpected aws %v", args)
		return "", 2
	}}
	dir := filepath.Join(t.TempDir(), "server")
	if err := coverageAdapter(e).FetchCoverage(t.Context(), coverageDeployment(t), dir); err != nil {
		t.Fatal(err)
	}
	for key, body := range objects {
		got, err := repofiles.Read(t, filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(key, "coverage/"))))
		if err != nil || string(got) != body {
			t.Errorf("%s = %q, %v", key, got, err)
		}
	}
	want := []string{
		"s3api list-objects-v2",
		"s3 cp covcounters.f2665e63.1.2", "s3api delete-object covcounters.f2665e63.1.2",
		"s3 cp covmeta.f2665e63", "s3api delete-object covmeta.f2665e63",
		"s3 cp covcounters.f2665e63.1.3", "s3api delete-object covcounters.f2665e63.1.3",
	}
	if got := e.verbs(); !slices.Equal(got, want) {
		t.Errorf("aws ran\n%v\nwant\n%v", got, want)
	}
}

func TestUnitFetchRefusesWhatIsNoCoverageOfATask(t *testing.T) {
	for name, key := range map[string]string{
		"no host":         "coverage/covmeta.f2665e63",
		"a parent":        "coverage/../covmeta.f2665e63",
		"a nested file":   "coverage/ip-a/nested/covmeta.f2665e63",
		"no coverage":     "coverage/ip-a/server.log",
		"an empty host":   "coverage//covmeta.f2665e63",
		"a backslash":     `coverage/ip\a/covmeta.f2665e63`,
		"a relative host": "coverage/./covmeta.f2665e63",
	} {
		t.Run(name, func(t *testing.T) {
			e := &ecs{answer: func(verb string, _ []string, _ int) (string, int) {
				if verb != "s3api list-objects-v2" {
					t.Errorf("aws %s ran for a refused key", verb)
				}
				raw, _ := json.Marshal(map[string]any{"Contents": []any{map[string]string{"Key": key}}})
				return string(raw), 0
			}}
			if err := coverageAdapter(e).FetchCoverage(t.Context(), coverageDeployment(t), t.TempDir()); !errors.Is(err, aws.ErrCoverageObject) {
				t.Errorf("FetchCoverage = %v", err)
			}
		})
	}
	empty := &ecs{answer: func(string, []string, int) (string, int) { return "", 0 }}
	dir := filepath.Join(t.TempDir(), "server")
	if err := coverageAdapter(empty).FetchCoverage(t.Context(), coverageDeployment(t), dir); err != nil {
		t.Errorf("FetchCoverage of an empty prefix = %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("FetchCoverage of an empty prefix wrote %s: %v", dir, err)
	}
	for name, answer := range map[string]func(string, []string, int) (string, int){
		"a refused listing": func(string, []string, int) (string, int) { return "", 254 },
		"a refused download": func(verb string, _ []string, _ int) (string, int) {
			if verb == "s3 cp" {
				return "", 1
			}
			return `{"Contents":[{"Key":"coverage/ip-a/covmeta.f2665e63"}]}`, 0
		},
		"a refused delete": func(verb string, _ []string, _ int) (string, int) {
			switch verb {
			case "s3 cp":
				return "meta", 0
			case "s3api delete-object":
				return "", 254
			}
			return `{"Contents":[{"Key":"coverage/ip-a/covmeta.f2665e63"}]}`, 0
		},
	} {
		if err := coverageAdapter(&ecs{answer: answer}).FetchCoverage(t.Context(), coverageDeployment(t), t.TempDir()); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("%s: FetchCoverage = %v", name, err)
		}
	}
}

func TestUnitFlushGivesUpOnATaskOrServiceThatDoesNotSettle(t *testing.T) {
	zero := 0
	for name, settled := range map[string]func(verb string) (string, int){
		"a task that does not stop": func(verb string) (string, int) {
			if verb == "ecs describe-tasks" {
				return task("DEPROVISIONING", nil), 0
			}
			return "", -1
		},
		"a service that does not recover": func(verb string) (string, int) {
			switch verb {
			case "ecs describe-tasks":
				return task("STOPPED", &zero), 0
			case "ecs describe-services":
				return service(1), 0
			}
			return "", -1
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := &ecs{answer: func(verb string, _ []string, _ int) (string, int) {
				if out, code := settled(verb); code >= 0 {
					return out, code
				}
				if verb == "ecs stop-task" {
					return `{}`, 0
				}
				return `{"taskArns":["` + taskA + `"]}`, 0
			}}
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			if err := coverageAdapter(e).FlushCoverage(ctx, coverageDeployment(t)); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("FlushCoverage = %v", err)
			}
		})
	}
}

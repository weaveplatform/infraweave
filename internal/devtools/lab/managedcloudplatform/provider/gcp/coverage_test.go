package gcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	runService = "iw-platform-0123abcd"
	runBucket  = project + "-iw-0123abcd"
	oldRev     = runService + "-00001-abc"
	newRev     = runService + "-00002-def"
	noMatch    = "ERROR: (gcloud.storage.objects.list) One or more URLs matched no objects."
)

// coverageDeployment is a gcp hosting deployment as the journal holds it.
func coverageDeployment(t *testing.T) provider.Deployment {
	t.Helper()
	platform, err := json.Marshal(map[string]any{
		"service": "projects/" + project + "/locations/" + where + "/services/" + runService,
		"bucket":  runBucket,
	})
	if err != nil {
		t.Fatal(err)
	}
	return provider.Deployment{Owner: "iw-lab-owner", Identifiers: ids, Platform: platform}
}

// cloudRun answers gcloud as a Cloud Run service and its bucket do: answer
// maps a call's arguments to its answer, given how many times the same
// arguments were called before. It records every call.
type cloudRun struct {
	mu     sync.Mutex
	calls  [][]string
	counts map[string]int
	answer func(args []string, count int) (stdout, stderr string, exit int)
}

func (c *cloudRun) Start(s command.Spec) (command.Process, error) {
	c.mu.Lock()
	c.calls = append(c.calls, s.Args)
	if c.counts == nil {
		c.counts = map[string]int{}
	}
	line := strings.Join(s.Args, " ")
	count := c.counts[line]
	c.counts[line]++
	c.mu.Unlock()
	out, errOut, code := c.answer(s.Args, count)
	if s.Stdout != nil {
		_, _ = io.WriteString(s.Stdout, out)
	}
	if s.Stderr != nil {
		_, _ = io.WriteString(s.Stderr, errOut)
	}
	return exited(code), nil
}

// verbs are the calls, each its first three arguments, the last made the
// base name of an object it names.
func (c *cloudRun) verbs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.calls))
	for _, a := range c.calls {
		v := a[:3]
		if a[0] == "storage" && a[1] != "objects" {
			v = []string{a[0], a[1], path.Base(a[2])}
		}
		out = append(out, strings.Join(v, " "))
	}
	return out
}

// verb is a call's first two arguments.
func verb(args []string) string { return args[0] + " " + args[1] + " " + args[2] }

// exited is a command that has exited with its code.
type exited int

func (exited) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func (e exited) Wait() error {
	if e != 0 {
		return &command.ExitError{Code: int(e)}
	}
	return nil
}

func (exited) Terminate(time.Duration, time.Duration) error { return nil }

func coverageAdapter(c *cloudRun) *gcp.Provider {
	p := gcp.New(provider.CLI{Commands: c})
	p.PollInterval = time.Millisecond
	return p
}

// described is the service gcloud describes: latest is ready and created,
// and traffic maps revisions to their percent.
func described(latest string, traffic map[string]int) string {
	routes := make([]map[string]any, 0, len(traffic))
	for _, r := range slices.Sorted(maps.Keys(traffic)) {
		routes = append(routes, map[string]any{"revisionName": r, "percent": traffic[r]})
	}
	raw, _ := json.Marshal(map[string]any{
		"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
			"annotations": map[string]string{"autoscaling.knative.dev/minScale": "2", "autoscaling.knative.dev/maxScale": "2"},
		}}},
		"status": map[string]any{"latestReadyRevisionName": latest, "latestCreatedRevisionName": latest, "traffic": routes},
	})
	return string(raw)
}

// listing is the objects gcloud storage objects list answers with.
func listing(names ...string) string {
	out := make([]map[string]string, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]string{"bucket": runBucket, "name": n})
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

func TestUnitFlushReplacesTheRevisionAndWaitsForTheOldOneToDrain(t *testing.T) {
	var generation string
	c := &cloudRun{answer: func(args []string, count int) (string, string, int) {
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "--project "+project) {
			t.Errorf("gcloud %v names another project", args)
		}
		switch verb(args) {
		case "storage objects list":
			if args[3] != "gs://"+runBucket+"/coverage/**" {
				t.Errorf("list %v", args)
			}
			switch count {
			case 0:
				return "", noMatch, 1
			case 1:
				return listing("coverage/localhost/covmeta.f2665e63", "coverage/localhost/covcounters.f2665e63.1.2"), "", 0
			}
			return listing("coverage/localhost/covmeta.f2665e63", "coverage/localhost/covcounters.f2665e63.1.2",
				"coverage/localhost/covcounters.f2665e63.1.3"), "", 0
		case "run services describe":
			if args[3] != runService || !strings.Contains(joined, "--region "+where) {
				t.Errorf("describe %v", args)
			}
			switch count {
			case 0:
				return described(oldRev, map[string]int{oldRev: 100}), "", 0
			case 1:
				return described(oldRev, map[string]int{oldRev: 100}), "", 0
			case 2:
				return described(newRev, map[string]int{oldRev: 50, newRev: 50}), "", 0
			}
			return described(newRev, map[string]int{newRev: 100}), "", 0
		case "run services update":
			generation = joined
			return "", "", 0
		case "run revisions delete":
			if args[3] != oldRev {
				t.Errorf("delete %v", args)
			}
			return "", "", 0
		case "run revisions describe":
			if count == 0 {
				return `{"metadata":{"name":"` + oldRev + `"}}`, "", 0
			}
			return "", "ERROR: (gcloud.run.revisions.describe) Cannot find revision [" + oldRev + "].", 1
		}
		t.Errorf("unexpected gcloud %v", args)
		return "", "", 2
	}}
	if err := coverageAdapter(c).FlushCoverage(t.Context(), coverageDeployment(t)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(generation, "--container infraweave --update-env-vars COVERAGE_GENERATION=") {
		t.Errorf("update %s sets no COVERAGE_GENERATION of the server container", generation)
	}
	// gcloud takes every flag after --container for the container's own.
	if _, own, _ := strings.Cut(generation, "--container"); strings.Count(own, "--") != 1 {
		t.Errorf("update %s gives the container a flag of the service", generation)
	}
	want := []string{
		"storage objects list",
		"run services describe",
		"run services update",
		"run services describe", "run services describe", "run services describe",
		"run revisions delete",
		"run revisions describe", "run revisions describe",
		"storage objects list", "storage objects list",
	}
	if got := c.verbs(); !slices.Equal(got, want) {
		t.Errorf("gcloud ran\n%v\nwant\n%v", got, want)
	}
}

func TestUnitFlushIsWiredAndFailsWhatItCannotFlush(t *testing.T) {
	none := &cloudRun{answer: func([]string, int) (string, string, int) {
		t.Error("the zero Deployment reached the cloud")
		return "", "", 2
	}}
	if err := coverageAdapter(none).FlushCoverage(t.Context(), provider.Deployment{}); err != nil {
		t.Errorf("FlushCoverage of the zero Deployment = %v, want wired", err)
	}
	served := func(args []string, count int, then func(args []string, count int) (string, string, int)) (string, string, int) {
		switch verb(args) {
		case "storage objects list":
			return "[]", "", 0
		case "run services describe":
			if count == 0 {
				return described(oldRev, map[string]int{oldRev: 100}), "", 0
			}
			return described(newRev, map[string]int{newRev: 100}), "", 0
		}
		return then(args, count)
	}
	for name, tc := range map[string]struct {
		deployment func(provider.Deployment) provider.Deployment
		answer     func(args []string, count int) (string, string, int)
		want       error
	}{
		"no platform output": {
			deployment: func(d provider.Deployment) provider.Deployment { d.Platform = nil; return d },
			want:       gcp.ErrCoverageDeployment,
		},
		"a service of another project": {
			deployment: func(d provider.Deployment) provider.Deployment { d.Identifiers = other; return d },
			want:       gcp.ErrCoverageDeployment,
		},
		"no bucket": {
			deployment: func(d provider.Deployment) provider.Deployment {
				d.Platform = json.RawMessage(`{"service":"projects/` + project + `/locations/` + where + `/services/` + runService + `"}`)
				return d
			},
			want: gcp.ErrCoverageDeployment,
		},
		"a refused listing": {
			answer: func([]string, int) (string, string, int) { return "", "AccessDenied", 1 },
			want:   provider.ErrUnavailable,
		},
		"a refused describe": {
			answer: func(args []string, _ int) (string, string, int) {
				if verb(args) == "storage objects list" {
					return "[]", "", 0
				}
				return "", "PERMISSION_DENIED", 1
			},
			want: provider.ErrUnavailable,
		},
		"no ready revision": {
			answer: func(args []string, _ int) (string, string, int) {
				if verb(args) == "storage objects list" {
					return "[]", "", 0
				}
				return described("", nil), "", 0
			},
			want: gcp.ErrCoverageRevision,
		},
		"a refused update": {
			answer: func(args []string, count int) (string, string, int) {
				return served(args, count, func([]string, int) (string, string, int) { return "", "PERMISSION_DENIED", 1 })
			},
			want: provider.ErrUnavailable,
		},
		"a service that cannot be read back": {
			answer: func(args []string, count int) (string, string, int) {
				if verb(args) == "run services describe" && count > 0 {
					return "", "PERMISSION_DENIED", 1
				}
				return served(args, count, func([]string, int) (string, string, int) { return "", "", 0 })
			},
			want: provider.ErrUnavailable,
		},
		"a refused revision delete": {
			answer: func(args []string, count int) (string, string, int) {
				return served(args, count, func(args []string, _ int) (string, string, int) {
					if verb(args) == "run revisions delete" {
						return "", "PERMISSION_DENIED", 1
					}
					return "", "", 0
				})
			},
			want: provider.ErrUnavailable,
		},
		"an old revision that cannot be read back": {
			answer: func(args []string, count int) (string, string, int) {
				return served(args, count, func(args []string, _ int) (string, string, int) {
					if verb(args) == "run revisions describe" {
						return "", "PERMISSION_DENIED", 1
					}
					return "", "", 0
				})
			},
			want: provider.ErrUnavailable,
		},
		"a bucket that cannot be read back": {
			answer: func(args []string, count int) (string, string, int) {
				if verb(args) == "storage objects list" && count > 0 {
					return "", "AccessDenied", 1
				}
				return served(args, count, func(args []string, _ int) (string, string, int) {
					if verb(args) == "run revisions describe" {
						return "", "Cannot find revision", 1
					}
					return "", "", 0
				})
			},
			want: gcp.ErrCoverageLost,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := coverageDeployment(t)
			if tc.deployment != nil {
				d = tc.deployment(d)
			}
			answer := tc.answer
			if answer == nil {
				answer = func([]string, int) (string, string, int) {
					t.Error("an incomplete deployment reached the cloud")
					return "", "", 2
				}
			}
			if err := coverageAdapter(&cloudRun{answer: answer}).FlushCoverage(t.Context(), d); !errors.Is(err, tc.want) {
				t.Errorf("FlushCoverage = %v; want %v", err, tc.want)
			}
		})
	}
}

func TestUnitFlushGivesUpOnARevisionOrCoverageThatDoesNotSettle(t *testing.T) {
	for name, tc := range map[string]struct {
		settled func(args []string, count int) (string, string, int, bool)
		want    error
	}{
		"traffic that stays on the old revision": {
			settled: func(args []string, count int) (string, string, int, bool) {
				if verb(args) == "run services describe" {
					return described(newRev, map[string]int{oldRev: 100}), "", 0, count > 0
				}
				return "", "", 0, false
			},
			want: context.DeadlineExceeded,
		},
		"an old revision that is not deleted": {
			settled: func(args []string, _ int) (string, string, int, bool) {
				if verb(args) == "run revisions describe" {
					return "{}", "", 0, true
				}
				return "", "", 0, false
			},
			want: context.DeadlineExceeded,
		},
		"counters that never arrive": {
			settled: func(args []string, _ int) (string, string, int, bool) {
				if verb(args) == "storage objects list" {
					return listing("coverage/localhost/covmeta.f2665e63"), "", 0, true
				}
				return "", "", 0, false
			},
			want: gcp.ErrCoverageLost,
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := &cloudRun{answer: func(args []string, count int) (string, string, int) {
				if out, errOut, code, ok := tc.settled(args, count); ok {
					return out, errOut, code
				}
				switch verb(args) {
				case "storage objects list":
					return "[]", "", 0
				case "run services describe":
					if count == 0 {
						return described(oldRev, map[string]int{oldRev: 100}), "", 0
					}
					return described(newRev, map[string]int{newRev: 100}), "", 0
				case "run revisions describe":
					return "", "Cannot find revision", 1
				}
				return "", "", 0
			}}
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			err := coverageAdapter(c).FlushCoverage(ctx, coverageDeployment(t))
			if !errors.Is(err, tc.want) || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("FlushCoverage = %v", err)
			}
		})
	}
}

// bucket answers gcloud storage as the deployment's bucket holding
// objects does: cat writes an object and rm removes it.
func bucket(t *testing.T, objects map[string]string) func(args []string, count int) (string, string, int) {
	t.Helper()
	var mu sync.Mutex
	return func(args []string, _ int) (string, string, int) {
		mu.Lock()
		defer mu.Unlock()
		if args[0] != "storage" || !slices.Contains(args, project) {
			t.Errorf("unexpected gcloud %v", args)
			return "", "", 2
		}
		switch args[1] {
		case "objects":
			if len(objects) == 0 {
				return "", noMatch, 1
			}
			return listing(slices.Sorted(maps.Keys(objects))...), "", 0
		case "cat":
			body, ok := objects[strings.TrimPrefix(args[2], "gs://"+runBucket+"/")]
			if !ok {
				return "", "NotFoundError", 1
			}
			return body, "", 0
		case "rm":
			delete(objects, strings.TrimPrefix(args[2], "gs://"+runBucket+"/"))
			return "", "", 0
		}
		t.Errorf("unexpected gcloud %v", args)
		return "", "", 2
	}
}

func TestUnitFetchDownloadsAndDeletesEveryCoverageObject(t *testing.T) {
	objects := map[string]string{
		"coverage/localhost/covmeta.f2665e63":         "meta",
		"coverage/localhost/covcounters.f2665e63.1.2": "counters a",
		"coverage/localhost/covcounters.f2665e63.1.3": "counters b",
	}
	want := maps.Clone(objects)
	c := &cloudRun{answer: bucket(t, objects)}
	dir := filepath.Join(t.TempDir(), "server")
	if err := coverageAdapter(c).FetchCoverage(t.Context(), coverageDeployment(t), dir); err != nil {
		t.Fatal(err)
	}
	for key, body := range want {
		got, err := repofiles.Read(t, filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(key, "coverage/"))))
		if err != nil || string(got) != body {
			t.Errorf("%s = %q, %v", key, got, err)
		}
	}
	if len(objects) != 0 {
		t.Errorf("FetchCoverage left %v", slices.Sorted(maps.Keys(objects)))
	}
	verbs := []string{
		"storage objects list",
		"storage cat covcounters.f2665e63.1.2", "storage rm covcounters.f2665e63.1.2",
		"storage cat covcounters.f2665e63.1.3", "storage rm covcounters.f2665e63.1.3",
		"storage cat covmeta.f2665e63", "storage rm covmeta.f2665e63",
	}
	if got := c.verbs(); !slices.Equal(got, verbs) {
		t.Errorf("gcloud ran\n%v\nwant\n%v", got, verbs)
	}
}

func TestUnitFetchRefusesWhatIsNoCoverageOfAnInstance(t *testing.T) {
	for name, key := range map[string]string{
		"no host":         "coverage/covmeta.f2665e63",
		"a parent":        "coverage/../covmeta.f2665e63",
		"a nested file":   "coverage/a/nested/covmeta.f2665e63",
		"no coverage":     "coverage/a/server.log",
		"an empty host":   "coverage//covmeta.f2665e63",
		"a backslash":     `coverage/a\b/covmeta.f2665e63`,
		"a relative host": "coverage/./covmeta.f2665e63",
		"another prefix":  "other/a/covmeta.f2665e63",
	} {
		t.Run(name, func(t *testing.T) {
			c := &cloudRun{answer: func(args []string, _ int) (string, string, int) {
				if args[1] != "objects" {
					t.Errorf("gcloud %v ran for a refused object", args)
				}
				return listing(key), "", 0
			}}
			if err := coverageAdapter(c).FetchCoverage(t.Context(), coverageDeployment(t), t.TempDir()); !errors.Is(err, gcp.ErrCoverageObject) {
				t.Errorf("FetchCoverage = %v", err)
			}
		})
	}
	empty := &cloudRun{answer: bucket(t, map[string]string{})}
	dir := filepath.Join(t.TempDir(), "server")
	if err := coverageAdapter(empty).FetchCoverage(t.Context(), coverageDeployment(t), dir); err != nil {
		t.Errorf("FetchCoverage of an empty prefix = %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("FetchCoverage of an empty prefix wrote %s: %v", dir, err)
	}
	if err := coverageAdapter(empty).FetchCoverage(t.Context(), provider.Deployment{Owner: "iw-lab-owner"}, dir); !errors.Is(err, gcp.ErrCoverageDeployment) {
		t.Errorf("FetchCoverage of no deployment = %v", err)
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	one := map[string]string{"coverage/a/covmeta.f2665e63": "meta"}
	for name, c := range map[string]struct {
		answer func(args []string, count int) (string, string, int)
		dir    string
	}{
		"malformed listing": {answer: func([]string, int) (string, string, int) { return "{", "", 0 }},
		"a refused listing": {answer: func([]string, int) (string, string, int) { return "", "AccessDenied", 1 }},
		"a refused download": {answer: func(args []string, n int) (string, string, int) {
			if args[1] == "cat" {
				return "", "AccessDenied", 1
			}
			return bucket(t, maps.Clone(one))(args, n)
		}},
		"a refused delete": {answer: func(args []string, n int) (string, string, int) {
			if args[1] == "rm" {
				return "", "AccessDenied", 1
			}
			return bucket(t, maps.Clone(one))(args, n)
		}},
		"a directory that cannot be made": {answer: bucket(t, maps.Clone(one)), dir: filepath.Join(blocked, "server")},
	} {
		d := c.dir
		if d == "" {
			d = t.TempDir()
		}
		err := coverageAdapter(&cloudRun{answer: c.answer}).FetchCoverage(t.Context(), coverageDeployment(t), d)
		if err == nil || (c.dir == "" && !errors.Is(err, provider.ErrUnavailable)) {
			t.Errorf("%s: FetchCoverage = %v", name, err)
		}
	}
}

// A Cloud Run service whose replaced revision's instances upload their
// coverage holds to the providers' coverage contract.
func TestUnitCoverageContract(t *testing.T) {
	objects := map[string]string{}
	objectStore := bucket(t, objects)
	var mu sync.Mutex
	latest, deleted := oldRev, false
	c := &cloudRun{answer: func(args []string, count int) (string, string, int) {
		if args[0] == "storage" {
			return objectStore(args, count)
		}
		mu.Lock()
		defer mu.Unlock()
		switch verb(args) {
		case "run services describe":
			return described(latest, map[string]int{latest: 100}), "", 0
		case "run services update":
			latest = newRev
			return "", "", 0
		case "run revisions delete":
			deleted = true
			for _, n := range []string{"1", "2"} {
				objects["coverage/localhost/covmeta.f2665e63"] = "meta"
				objects["coverage/localhost/covcounters.f2665e63."+n+".1"] = "counters"
			}
			return "", "", 0
		case "run revisions describe":
			if deleted {
				return "", "Cannot find revision", 1
			}
			return "{}", "", 0
		}
		t.Errorf("unexpected gcloud %v", args)
		return "", "", 2
	}}
	providertest.RunCoverage(t, providertest.CoverageSubject{Provider: coverageAdapter(c), Deployment: coverageDeployment(t)})
}

package azure_test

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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	appGroup      = "infraweave-workers-platform-rg"
	storageAcct   = "iwp0123456789abcdef"
	blobContainer = "infraweave"
	activeRev     = "infraweave--0000002"
	denied        = "ErrorCode:AuthorizationPermissionMismatch"
)

var appID = "/subscriptions/" + subscription + "/resourceGroups/" + appGroup + "/providers/Microsoft.App/containerApps/infraweave"

// coverageDeployment is an azure hosting deployment as the journal holds
// it.
func coverageDeployment(t *testing.T) provider.Deployment {
	t.Helper()
	platform, err := json.Marshal(map[string]any{"service": appID, "storage": map[string]any{
		"account_url": "https://" + storageAcct + ".blob.core.windows.net/", "container": blobContainer,
	}})
	if err != nil {
		t.Fatal(err)
	}
	entry := func(kind, id string) json.RawMessage {
		raw, err := json.Marshal(map[string]any{"kind": kind, "id": id, "owned": true, "owner": "iw-lab-owner", "lifecycle": "deployment"})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	return provider.Deployment{
		Owner: "iw-lab-owner", Identifiers: ids, Platform: platform,
		Inventory: []json.RawMessage{
			entry("Microsoft.Storage/storageAccounts", "/subscriptions/"+subscription+"/resourceGroups/"+appGroup+"/providers/Microsoft.Storage/storageAccounts/"+storageAcct),
			entry("Microsoft.App/containerApps", appID),
			entry("Microsoft.App/containerApps", strings.TrimSuffix(appID, "infraweave")+"dex"),
		},
	}
}

// apps answers az as a container app and its storage account do: answer
// maps a call's arguments to its answer, given how many times the same
// arguments were called before. It records every call.
type apps struct {
	mu     sync.Mutex
	calls  [][]string
	counts map[string]int
	answer func(args []string, count int) (stdout, stderr string, exit int)
}

func (a *apps) Start(s command.Spec) (command.Process, error) {
	a.mu.Lock()
	a.calls = append(a.calls, s.Args)
	if a.counts == nil {
		a.counts = map[string]int{}
	}
	line := strings.Join(s.Args, " ")
	count := a.counts[line]
	a.counts[line]++
	a.mu.Unlock()
	out, errOut, code := a.answer(s.Args, count)
	if s.Stdout != nil {
		_, _ = io.WriteString(s.Stdout, out)
	}
	if s.Stderr != nil {
		_, _ = io.WriteString(s.Stderr, errOut)
	}
	return exited(code), nil
}

// verbs are the calls, each its verbs, then the revision or the base name
// of the blob it names.
func (a *apps) verbs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.calls))
	for _, c := range a.calls {
		v := strings.Join(c[:3], " ")
		if r := flag(c, "--revision"); r != "" {
			v += " " + r
		}
		if n := flag(c, "--name"); c[0] == "storage" && n != "" {
			v += " " + path.Base(n)
		}
		out = append(out, v)
	}
	return out
}

// flag is the value of name in args, or "".
func flag(args []string, name string) string {
	for i, a := range args[:len(args)-1] {
		if a == name {
			return args[i+1]
		}
	}
	return ""
}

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

func coverageAdapter(a *apps) *azure.Provider {
	return &azure.Provider{Commands: a, Environ: func() []string { return []string{"PATH=/bin"} }, PollInterval: time.Millisecond}
}

func revisions(active ...bool) string {
	out := make([]any, 0, len(active))
	for i, a := range active {
		name := activeRev
		if !a {
			name = "infraweave--000000" + string(rune('a'+i))
		}
		out = append(out, map[string]any{"name": name, "properties": map[string]any{
			"active": a, "replicas": 2, "runningState": "RunningAtMaxScale",
			"template": map[string]any{"scale": map[string]any{"minReplicas": 2, "maxReplicas": 2}},
		}})
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

func shownRevision(state string, replicas int) string {
	raw, _ := json.Marshal(map[string]any{"name": activeRev, "properties": map[string]any{
		"active": true, "replicas": replicas, "runningState": state,
		"template": map[string]any{"scale": map[string]any{"minReplicas": 2, "maxReplicas": 2}},
	}})
	return string(raw)
}

// replicas lists replicas as name@createdTime, each running unless the
// name ends in "!".
func replicas(entries ...string) string {
	out := make([]any, 0, len(entries))
	for _, e := range entries {
		state := "Running"
		if strings.HasSuffix(e, "!") {
			state, e = "NotRunning", strings.TrimSuffix(e, "!")
		}
		name, created, _ := strings.Cut(e, "@")
		out = append(out, map[string]any{"name": name, "properties": map[string]any{"createdTime": created, "runningState": state}})
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

func TestUnitFlushRestartsTheActiveRevisionAndWaitsForItsReplicas(t *testing.T) {
	a := &apps{answer: func(args []string, count int) (string, string, int) {
		if flag(args, "--subscription") != subscription || flag(args, "--resource-group") != appGroup || flag(args, "--name") != "infraweave" {
			t.Errorf("az %v names another app", args)
		}
		switch strings.Join(args[:3], " ") {
		case "containerapp revision list":
			return revisions(false, true), "", 0
		case "containerapp replica list":
			switch count {
			case 0:
				return replicas("infraweave--0000002-5d8f-a@t1", "infraweave--0000002-5d8f-b@t1"), "", 0
			case 1:
				return replicas("infraweave--0000002-5d8f-a@t1", "infraweave--0000002-5d8f-c@t2"), "", 0
			case 2:
				return replicas("infraweave--0000002-5d8f-b@t3", "infraweave--0000002-5d8f-c@t2!"), "", 0
			}
			return replicas("infraweave--0000002-5d8f-b@t3", "infraweave--0000002-5d8f-c@t2"), "", 0
		case "containerapp revision restart":
			if flag(args, "--revision") != activeRev {
				t.Errorf("restart %v", args)
			}
			return "", "", 0
		case "containerapp revision show":
			switch count {
			case 0:
				return shownRevision("Processing", 1), "", 0
			case 1:
				return shownRevision("RunningAtMaxScale", 1), "", 0
			}
			return shownRevision("RunningAtMaxScale", 2), "", 0
		}
		t.Errorf("unexpected az %v", args)
		return "", "", 2
	}}
	if err := coverageAdapter(a).FlushCoverage(t.Context(), coverageDeployment(t)); err != nil {
		t.Fatal(err)
	}
	r := " " + activeRev
	want := []string{
		"containerapp revision list",
		"containerapp replica list" + r,
		"containerapp revision restart" + r,
		"containerapp revision show" + r, "containerapp revision show" + r,
		"containerapp revision show" + r, "containerapp replica list" + r,
		"containerapp revision show" + r, "containerapp replica list" + r,
		"containerapp revision show" + r, "containerapp replica list" + r,
	}
	if got := a.verbs(); !slices.Equal(got, want) {
		t.Errorf("az ran\n%v\nwant\n%v", got, want)
	}
}

func TestUnitFlushIsWiredAndFailsWhatItCannotFlush(t *testing.T) {
	none := &apps{answer: func([]string, int) (string, string, int) {
		t.Error("the zero Deployment reached the cloud")
		return "", "", 2
	}}
	if err := coverageAdapter(none).FlushCoverage(t.Context(), provider.Deployment{}); err != nil {
		t.Errorf("FlushCoverage of the zero Deployment = %v, want wired", err)
	}
	for name, tc := range map[string]struct {
		deployment func(provider.Deployment) provider.Deployment
		answer     func(args []string) (string, string, int)
		want       error
	}{
		"no container app": {
			deployment: func(d provider.Deployment) provider.Deployment {
				d.Platform = json.RawMessage(strings.Replace(string(d.Platform), "/containerApps/", "/jobs/", 1))
				return d
			},
			want: azure.ErrCoverageDeployment,
		},
		"an app in another subscription": {
			deployment: func(d provider.Deployment) provider.Deployment {
				d.Identifiers = other
				return d
			},
			want: azure.ErrCoverageDeployment,
		},
		"no platform output": {
			deployment: func(d provider.Deployment) provider.Deployment { d.Platform = nil; return d },
			want:       azure.ErrCoverageDeployment,
		},
		"an account URL that is not HTTPS": {
			deployment: func(d provider.Deployment) provider.Deployment {
				d.Platform = json.RawMessage(`{"storage":{"account_url":"http://` + storageAcct + `.blob.core.windows.net/","container":"infraweave"}}`)
				return d
			},
			want: azure.ErrCoverageDeployment,
		},
		"no active revision": {
			answer: func([]string) (string, string, int) { return revisions(false, false), "", 0 },
			want:   azure.ErrCoverageRevision,
		},
		"two active revisions": {
			answer: func([]string) (string, string, int) { return revisions(true, true), "", 0 },
			want:   azure.ErrCoverageRevision,
		},
		"a refused listing": {
			answer: func([]string) (string, string, int) { return "", "AuthorizationFailed", 1 },
			want:   provider.ErrUnavailable,
		},
		"a refused replica listing": {
			answer: func(args []string) (string, string, int) {
				if args[1] == "replica" {
					return "", "AuthorizationFailed", 1
				}
				return revisions(true), "", 0
			},
			want: provider.ErrUnavailable,
		},
		"a refused restart": {
			answer: func(args []string) (string, string, int) {
				switch args[1] + " " + args[2] {
				case "revision restart":
					return "", "AuthorizationFailed", 1
				case "replica list":
					return replicas(), "", 0
				}
				return revisions(true), "", 0
			},
			want: provider.ErrUnavailable,
		},
		"a revision that cannot be read back": {
			answer: func(args []string) (string, string, int) {
				switch args[1] + " " + args[2] {
				case "revision show":
					return "", "ResourceNotFound", 3
				case "replica list":
					return replicas(), "", 0
				case "revision restart":
					return "", "", 0
				}
				return revisions(true), "", 0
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
				answer = func([]string) (string, string, int) {
					t.Error("an incomplete deployment reached the cloud")
					return "", "", 2
				}
			}
			a := &apps{answer: func(args []string, _ int) (string, string, int) { return answer(args) }}
			if err := coverageAdapter(a).FlushCoverage(t.Context(), d); !errors.Is(err, tc.want) {
				t.Errorf("FlushCoverage = %v; want %v", err, tc.want)
			}
		})
	}
}

func TestUnitFlushGivesUpOnReplicasThatDoNotReturn(t *testing.T) {
	for name, after := range map[string]string{
		"the old replicas":   replicas("a@t1", "b@t1"),
		"too few replicas":   replicas("c@t2"),
		"a replica not runs": replicas("c@t2", "d@t2!"),
	} {
		t.Run(name, func(t *testing.T) {
			a := &apps{answer: func(args []string, count int) (string, string, int) {
				switch args[1] + " " + args[2] {
				case "revision list":
					return revisions(true), "", 0
				case "replica list":
					if count == 0 {
						return replicas("a@t1", "b@t1"), "", 0
					}
					return after, "", 0
				case "revision restart":
					return "", "", 0
				}
				return shownRevision("Running", 2), "", 0
			}}
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			if err := coverageAdapter(a).FlushCoverage(ctx, coverageDeployment(t)); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("FlushCoverage = %v", err)
			}
		})
	}
	unreadable := &apps{answer: func(args []string, count int) (string, string, int) {
		switch args[1] + " " + args[2] {
		case "revision list":
			return revisions(true), "", 0
		case "replica list":
			if count == 0 {
				return replicas("a@t1", "b@t1"), "", 0
			}
			return "", "AuthorizationFailed", 1
		case "revision restart":
			return "", "", 0
		}
		return shownRevision("Running", 2), "", 0
	}}
	if err := coverageAdapter(unreadable).FlushCoverage(t.Context(), coverageDeployment(t)); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("FlushCoverage with replicas that cannot be read back = %v", err)
	}
}

// store answers az storage blob as the deployment's container holding
// objects does: a download writes the blob to the file it names and a
// delete removes it. A command whose verb is in refuse is refused for
// want of a role as many times as refuse says.
func store(t *testing.T, objects map[string]string, refuse map[string]int) func(args []string, count int) (string, string, int) {
	t.Helper()
	var mu sync.Mutex
	return func(args []string, _ int) (string, string, int) {
		mu.Lock()
		defer mu.Unlock()
		if args[0] != "storage" || flag(args, "--account-name") != storageAcct || flag(args, "--container-name") != blobContainer || flag(args, "--auth-mode") != "login" {
			t.Errorf("unexpected az %v", args)
			return "", "", 2
		}
		if refuse[args[2]] > 0 {
			refuse[args[2]]--
			return "", "You do not have the required permissions needed to perform this operation. " + denied, 1
		}
		switch args[2] {
		case "list":
			if flag(args, "--prefix") != "coverage/" || flag(args, "--num-results") != "*" {
				t.Errorf("list %v", args)
			}
			listed := make([]map[string]string, 0, len(objects))
			for _, k := range slices.Sorted(maps.Keys(objects)) {
				listed = append(listed, map[string]string{"name": k})
			}
			raw, _ := json.Marshal(listed)
			return string(raw), "", 0
		case "download":
			body, ok := objects[flag(args, "--name")]
			if !ok {
				return "", "BlobNotFound", 3
			}
			if err := os.WriteFile(flag(args, "--file"), []byte(body), 0o600); err != nil {
				t.Error(err)
			}
			return "", "", 0
		case "delete":
			delete(objects, flag(args, "--name"))
			return "", "", 0
		}
		t.Errorf("unexpected az %v", args)
		return "", "", 2
	}
}

func TestUnitFetchDownloadsAndDeletesEveryCoverageBlob(t *testing.T) {
	objects := map[string]string{
		"coverage/infraweave--0000002-5d8f-a/covmeta.f2665e63":         "meta",
		"coverage/infraweave--0000002-5d8f-a/covcounters.f2665e63.1.2": "counters a",
		"coverage/infraweave--0000002-5d8f-b/covcounters.f2665e63.1.3": "counters b",
	}
	want := maps.Clone(objects)
	// The first listing is refused, as it is while a new role assignment
	// has not reached the data plane yet.
	a := &apps{answer: store(t, objects, map[string]int{"list": 1})}
	dir := filepath.Join(t.TempDir(), "server")
	if err := coverageAdapter(a).FetchCoverage(t.Context(), coverageDeployment(t), dir); err != nil {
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
		"storage blob list", "storage blob list",
		"storage blob download covcounters.f2665e63.1.2", "storage blob delete covcounters.f2665e63.1.2",
		"storage blob download covmeta.f2665e63", "storage blob delete covmeta.f2665e63",
		"storage blob download covcounters.f2665e63.1.3", "storage blob delete covcounters.f2665e63.1.3",
	}
	if got := a.verbs(); !slices.Equal(got, verbs) {
		t.Errorf("az ran\n%v\nwant\n%v", got, verbs)
	}
}

func TestUnitFetchRefusesWhatIsNoCoverageOfAReplica(t *testing.T) {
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
			a := &apps{answer: func(args []string, _ int) (string, string, int) {
				if args[2] != "list" {
					t.Errorf("az %v ran for a refused blob", args)
				}
				raw, _ := json.Marshal([]map[string]string{{"name": key}})
				return string(raw), "", 0
			}}
			if err := coverageAdapter(a).FetchCoverage(t.Context(), coverageDeployment(t), t.TempDir()); !errors.Is(err, azure.ErrCoverageObject) {
				t.Errorf("FetchCoverage = %v", err)
			}
		})
	}
	empty := &apps{answer: func([]string, int) (string, string, int) { return "", "", 0 }}
	dir := filepath.Join(t.TempDir(), "server")
	if err := coverageAdapter(empty).FetchCoverage(t.Context(), coverageDeployment(t), dir); err != nil {
		t.Errorf("FetchCoverage of an empty prefix = %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("FetchCoverage of an empty prefix wrote %s: %v", dir, err)
	}
	if err := coverageAdapter(empty).FetchCoverage(t.Context(), provider.Deployment{Owner: "iw-lab-owner"}, dir); !errors.Is(err, azure.ErrCoverageDeployment) {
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
		"a refused listing": {answer: func([]string, int) (string, string, int) { return "", "AuthorizationFailed", 1 }},
		"a refused download": {answer: func(args []string, n int) (string, string, int) {
			if args[2] == "download" {
				return "", "BlobNotFound", 3
			}
			return store(t, maps.Clone(one), nil)(args, n)
		}},
		"a refused delete": {answer: func(args []string, n int) (string, string, int) {
			if args[2] == "delete" {
				return "", "AuthorizationFailed", 1
			}
			return store(t, maps.Clone(one), nil)(args, n)
		}},
		"a directory that cannot be made": {answer: store(t, maps.Clone(one), nil), dir: filepath.Join(blocked, "server")},
	} {
		d := c.dir
		if d == "" {
			d = t.TempDir()
		}
		err := coverageAdapter(&apps{answer: c.answer}).FetchCoverage(t.Context(), coverageDeployment(t), d)
		if err == nil || (c.dir == "" && !errors.Is(err, provider.ErrUnavailable)) {
			t.Errorf("%s: FetchCoverage = %v", name, err)
		}
	}
}

func TestUnitFetchRetriesARefusalOnlyWhileARoleMayStillArrive(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	var calls int
	a := &apps{answer: func([]string, int) (string, string, int) {
		calls++
		return "", denied, 1
	}}
	p := coverageAdapter(a)
	p.Now = func() time.Time {
		now = now.Add(30 * time.Second)
		return now
	}
	err := p.FetchCoverage(t.Context(), coverageDeployment(t), t.TempDir())
	if !errors.Is(err, provider.ErrUnavailable) || !strings.Contains(err.Error(), "AuthorizationPermissionMismatch") {
		t.Errorf("FetchCoverage = %v", err)
	}
	if calls < 2 || calls > 4 {
		t.Errorf("az storage ran %d times; want it retried until two minutes passed", calls)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := coverageAdapter(a).FetchCoverage(ctx, coverageDeployment(t), t.TempDir()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("FetchCoverage after its context ended = %v", err)
	}
}

// A container app whose restart uploads each replica's coverage holds to
// the providers' coverage contract.
func TestUnitCoverageContract(t *testing.T) {
	objects := map[string]string{}
	blobs := store(t, objects, nil)
	var mu sync.Mutex
	generation := 1
	a := &apps{answer: func(args []string, count int) (string, string, int) {
		if args[0] == "storage" {
			return blobs(args, count)
		}
		mu.Lock()
		defer mu.Unlock()
		g := string(rune('0' + generation))
		switch args[1] + " " + args[2] {
		case "revision list":
			return revisions(true), "", 0
		case "revision restart":
			for _, host := range []string{"a" + g, "b" + g} {
				objects["coverage/"+host+"/covmeta.f2665e63"] = "meta"
				objects["coverage/"+host+"/covcounters.f2665e63.1."+g] = "counters"
			}
			generation++
			return "", "", 0
		case "revision show":
			return shownRevision("Running", 2), "", 0
		case "replica list":
			return replicas("a"+g+"@"+g, "b"+g+"@"+g), "", 0
		}
		t.Errorf("unexpected az %v", args)
		return "", "", 2
	}}
	providertest.RunCoverage(t, providertest.CoverageSubject{Provider: coverageAdapter(a), Deployment: coverageDeployment(t)})
}
